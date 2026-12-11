package backup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
	"smallgo/server/database"
)

func setupUpgradeSnapshotTest(t *testing.T) (*gorm.DB, string, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "db", "rental.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := database.InitDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB(db) })
	if err := db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO users(id, name) VALUES (1, 'admin')").Error; err != nil {
		t.Fatal(err)
	}
	return db, dir, dbPath
}

func writeUpgradeTestFile(t *testing.T, dir, relPath, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCreateUpgradeSnapshotCopiesRequiredTreesAndExcludesNoise(t *testing.T) {
	db, dir, _ := setupUpgradeSnapshotTest(t)
	roots := []string{"attachments", "contracts", "uploads", "exports"}
	wantFiles := map[string]string{
		"attachments/ledger-1/photo.png": "photo-bytes",
		"contracts/ledger-1/lease.pdf":   "contract-bytes",
		"uploads/avatar.png":             "avatar-bytes",
		"exports/export_20260101.db":     "export-bytes",
	}
	for relPath, content := range wantFiles {
		writeUpgradeTestFile(t, dir, relPath, content)
	}
	for _, relPath := range []string{
		"backups/old.db",
		"logs/app.log",
		"full-backups/old.zip",
		"tmp/scratch.txt",
		"attachments/room-apply-tmp/pending.png",
		"uploads/.upload-partial.tmp",
	} {
		writeUpgradeTestFile(t, dir, relPath, "excluded")
	}

	snapshot, err := CreateUpgradeSnapshot(db, dir, roots)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.DatabasePath == "" || snapshot.FilesRoot == "" || snapshot.FilesManifest == "" {
		t.Fatalf("incomplete snapshot: %#v", snapshot)
	}
	if got, err := upgradeFileSHA256(snapshot.DatabasePath); err != nil || got != snapshot.DatabaseSHA256 {
		t.Fatalf("database snapshot hash = %q, %v", got, err)
	}
	for relPath := range wantFiles {
		if _, err := os.Stat(filepath.Join(snapshot.FilesRoot, filepath.FromSlash(relPath))); err != nil {
			t.Fatalf("snapshot missing %s: %v", relPath, err)
		}
	}
	for _, relPath := range []string{
		"backups/old.db",
		"logs/app.log",
		"full-backups/old.zip",
		"tmp/scratch.txt",
		"attachments/room-apply-tmp/pending.png",
		"uploads/.upload-partial.tmp",
	} {
		if _, err := os.Stat(filepath.Join(snapshot.FilesRoot, filepath.FromSlash(relPath))); !os.IsNotExist(err) {
			t.Fatalf("excluded path was copied: %s (err=%v)", relPath, err)
		}
	}
	manifest, err := os.ReadFile(snapshot.FilesManifest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(manifest), "\n") != len(wantFiles) {
		t.Fatalf("manifest lines = %d, want %d: %s", strings.Count(string(manifest), "\n"), len(wantFiles), manifest)
	}
	for _, excluded := range []string{"backups/", "logs/", "full-backups/", "room-apply-tmp/", ".upload-partial"} {
		if strings.Contains(string(manifest), excluded) {
			t.Fatalf("manifest contains excluded path %q: %s", excluded, manifest)
		}
	}
	if err := ValidateUpgradeFiles(snapshot.FilesRoot, snapshot.FilesManifest, roots, true); err != nil {
		t.Fatalf("snapshot files invalid: %v", err)
	}
	if err := ValidateUpgradeFiles(dir, snapshot.FilesManifest, roots, false); err != nil {
		t.Fatalf("live files invalid: %v", err)
	}
}

func TestCreateUpgradeSnapshotCopyFailureCleansPartialAndPreservesSource(t *testing.T) {
	db, dir, _ := setupUpgradeSnapshotTest(t)
	roots := []string{"attachments", "contracts", "uploads", "exports"}
	writeUpgradeTestFile(t, dir, "attachments/photo.png", "original-bytes")

	previous := upgradeSnapshotCopyFile
	upgradeSnapshotCopyFile = func(string, string) error { return errors.New("copy boom") }
	t.Cleanup(func() { upgradeSnapshotCopyFile = previous })

	if _, err := CreateUpgradeSnapshot(db, dir, roots); err == nil || !strings.Contains(err.Error(), "复制升级前文件失败") {
		t.Fatalf("CreateUpgradeSnapshot error = %v", err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "attachments", "photo.png"))
	if err != nil || string(content) != "original-bytes" {
		t.Fatalf("source changed after copy failure: %q, %v", content, err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("partial snapshot was not cleaned: %v", entries)
	}
}

func TestCreateUpgradeSnapshotRejectsExternalWrite(t *testing.T) {
	db, dir, dbPath := setupUpgradeSnapshotTest(t)
	roots := []string{"attachments", "contracts", "uploads", "exports"}
	writeUpgradeTestFile(t, dir, "contracts/lease.pdf", "contract-bytes")

	previous := upgradeSnapshotBeforeLock
	upgradeSnapshotBeforeLock = func() error {
		external, err := database.InitDB(dbPath)
		if err != nil {
			return err
		}
		defer database.CloseDB(external)
		return external.Exec("INSERT INTO users(id, name) VALUES (2, 'external')").Error
	}
	t.Cleanup(func() { upgradeSnapshotBeforeLock = previous })

	if _, err := CreateUpgradeSnapshot(db, dir, roots); err == nil || !strings.Contains(err.Error(), "外部连接修改") {
		t.Fatalf("external write error = %v", err)
	}
	var count int64
	if err := db.Raw("SELECT COUNT(*) FROM users").Scan(&count).Error; err != nil || count != 2 {
		t.Fatalf("external write was not preserved: count=%d err=%v", count, err)
	}
}
