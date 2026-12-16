package server

import (
	"os"
	"path/filepath"
	"testing"
)

// TestUpgradeSnapshotReadOnlyDSNHandlesRelativePath 复现 0.11.1 升级启动失败：
// 默认 -data-dir ./data 是相对路径，url.URL{Scheme:"file",Path:"data/…db"} 会
// 生成 file:data/…（host=authority）→ invalid uri authority: data。
func TestUpgradeSnapshotReadOnlyDSNHandlesRelativePath(t *testing.T) {
	dir := t.TempDir()
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.MkdirAll("rel", 0o700); err != nil {
		t.Fatal(err)
	}
	db := openUpgradeGuardTestDBAt(t, filepath.Join("rel", "guard.db"))
	createUpgradeGuardTables(t, db)
	if err := db.Exec("INSERT INTO users(id) VALUES (1)").Error; err != nil {
		t.Fatal(err)
	}
	counts, err := countUpgradeTablesFromSnapshot(filepath.Join("rel", "guard.db"))
	if err != nil {
		t.Fatalf("相对路径快照读取失败: %v", err)
	}
	if counts["users"] != 1 {
		t.Errorf("users 行数应为 1，实得 %d", counts["users"])
	}
	sha, err := fileSHA256(filepath.Join("rel", "guard.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyUpgradeGuardSnapshotFile(filepath.Join("rel", "guard.db"), sha); err != nil {
		t.Errorf("相对路径快照完整性校验失败: %v", err)
	}
}

// TestUpgradeGuardSnapshotWithRelativeDataDir 走一遍 0.11.0→0.11.1 用默认
// -data-dir ./data 升级时的完整快照与校验链路（两处相对路径坑）。
func TestUpgradeGuardSnapshotWithRelativeDataDir(t *testing.T) {
	dir := t.TempDir()
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.MkdirAll(filepath.Join("data", "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join("data", "attachments", "ledger-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("data", "attachments", "ledger-1", "photo.png"), []byte("photo"), 0o600); err != nil {
		t.Fatal(err)
	}
	db := openUpgradeGuardTestDBAt(t, filepath.Join("data", "db", "rental.db"))
	createUpgradeGuardTables(t, db)
	if err := db.Exec("INSERT INTO users(id) VALUES (1)").Error; err != nil {
		t.Fatal(err)
	}
	meta, _, err := preUpgradeSnapshotWithMetadata(db, "data", filepath.Join("data", "db", "rental.db"), "test")
	if err != nil {
		t.Fatalf("相对数据目录的升级前快照失败: %v", err)
	}
	loaded, err := loadUpgradeGuardMetadata("data")
	if err != nil {
		t.Fatal(err)
	}
	if loaded == nil || loaded.FilesManifest != meta.FilesManifest {
		t.Fatalf("metadata 读取不一致: %#v", loaded)
	}
	if err := validateUpgradeGuardSnapshot("data", loaded); err != nil {
		t.Fatalf("相对数据目录的升级前快照校验失败: %v", err)
	}
}
