package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openUpgradeGuardTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return openUpgradeGuardTestDBAt(t, filepath.Join(t.TempDir(), "guard.db"))
}

func openUpgradeGuardTestDBAt(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func createUpgradeGuardTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range upgradeGuardTables {
		if err := db.Exec("CREATE TABLE " + table + " (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatalf("create %s: %v", table, err)
		}
	}
}

func TestCountUpgradeTablesAndVerifyBaseline(t *testing.T) {
	db := openUpgradeGuardTestDB(t)
	createUpgradeGuardTables(t, db)
	for _, statement := range []string{
		"INSERT INTO users(id) VALUES (1)",
		"INSERT INTO rooms(id) VALUES (1), (2)",
		"INSERT INTO bills(id) VALUES (1), (2), (3)",
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}

	counts, err := countUpgradeTables(db, true)
	if err != nil {
		t.Fatal(err)
	}
	if counts["users"] != 1 || counts["rooms"] != 2 || counts["bills"] != 3 {
		t.Fatalf("unexpected counts: %#v", counts)
	}
	baseline := map[string]int64{"users": 1, "rooms": 2, "bills": 3}
	if err := verifyUpgradeGuardCounts(counts, baseline); err != nil {
		t.Fatalf("equal baseline rejected: %v", err)
	}
	baseline["bills"] = 4
	if err := verifyUpgradeGuardCounts(counts, baseline); err == nil || !strings.Contains(err.Error(), "bills") {
		t.Fatalf("degraded baseline not rejected: %v", err)
	}
}

func TestCountUpgradeTablesStrictRequiresMigratedSchema(t *testing.T) {
	db := openUpgradeGuardTestDB(t)
	if err := db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO users(id) VALUES (1)").Error; err != nil {
		t.Fatal(err)
	}

	counts, err := countUpgradeTables(db, false)
	if err != nil {
		t.Fatal(err)
	}
	if counts["users"] != 1 || counts["rooms"] != 0 {
		t.Fatalf("unexpected pre-migration counts: %#v", counts)
	}
	if _, err := countUpgradeTables(db, true); err == nil {
		t.Fatal("strict count accepted a schema missing business tables")
	}
}

func TestBusinessConfigsUpgradeGuardCompatibility(t *testing.T) {
	if !isUpgradeGuardTable("rental_business_configs") {
		t.Fatal("rental_business_configs 必须纳入升级守卫核心表")
	}
	if !upgradeGuardV1OptionalTables["rental_business_configs"] {
		t.Fatal("旧 fnOS v1 元数据缺少 rental_business_configs 时必须按无基线兼容")
	}
}

func TestUpgradeGuardStatusEndpointIsLoopbackOnly(t *testing.T) {
	db := openUpgradeGuardTestDB(t)
	createUpgradeGuardTables(t, db)
	if err := db.Exec("INSERT INTO users(id) VALUES (1)").Error; err != nil {
		t.Fatal(err)
	}
	counts, err := countUpgradeTables(db, true)
	if err != nil {
		t.Fatal(err)
	}
	handler := upgradeGuardStatusHandler(db, &upgradeGuardMetadata{Counts: counts}, nil)
	router := gin.New()
	router.GET("/api/upgrade-guard/status", handler)

	local := httptest.NewRequest(http.MethodGet, "/api/upgrade-guard/status", nil)
	local.RemoteAddr = "127.0.0.1:34567"
	localRecorder := httptest.NewRecorder()
	router.ServeHTTP(localRecorder, local)
	if localRecorder.Code != http.StatusOK {
		t.Fatalf("local status = %d, body=%s", localRecorder.Code, localRecorder.Body.String())
	}

	remote := httptest.NewRequest(http.MethodGet, "/api/upgrade-guard/status", nil)
	remote.RemoteAddr = "192.0.2.10:34567"
	remoteRecorder := httptest.NewRecorder()
	router.ServeHTTP(remoteRecorder, remote)
	if remoteRecorder.Code != http.StatusNotFound {
		t.Fatalf("remote status = %d, want 404", remoteRecorder.Code)
	}
}

func TestUpgradeGuardStatusEndpointRejectsDegradedCounts(t *testing.T) {
	db := openUpgradeGuardTestDB(t)
	createUpgradeGuardTables(t, db)
	if err := db.Exec("INSERT INTO users(id) VALUES (1)").Error; err != nil {
		t.Fatal(err)
	}
	baseline := map[string]int64{"users": 1, "bills": 2}
	handler := upgradeGuardStatusHandler(db, &upgradeGuardMetadata{Counts: baseline}, nil)
	router := gin.New()
	router.GET("/api/upgrade-guard/status", handler)
	req := httptest.NewRequest(http.MethodGet, "/api/upgrade-guard/status", nil)
	req.RemoteAddr = "127.0.0.1:34567"
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("degraded status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestLoadUpgradeGuardMetadataAndSnapshotValidation(t *testing.T) {
	dir := t.TempDir()
	snapshot := filepath.Join(dir, "backups", "upgrade_test.db")
	if err := os.MkdirAll(filepath.Dir(snapshot), 0o755); err != nil {
		t.Fatal(err)
	}
	snapshotDB, err := gorm.Open(sqlite.Open(snapshot), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := snapshotDB.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	snapshotSQLDB, _ := snapshotDB.DB()
	if err := snapshotSQLDB.Close(); err != nil {
		t.Fatal(err)
	}
	snapshotHash, err := fileSHA256(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(dir, "attachments", "ledger-1", "photo.png")
	if err := os.MkdirAll(filepath.Dir(attachment), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attachment, []byte("photo-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	attachmentHash, err := fileSHA256(attachment)
	if err != nil {
		t.Fatal(err)
	}
	filesManifest := filepath.Join(dir, upgradeGuardFilesFile)
	if err := os.WriteFile(filesManifest, []byte(attachmentHash+"  attachments/ledger-1/photo.png\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	filesHash, err := fileSHA256(filesManifest)
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int64, len(upgradeGuardTables))
	for _, table := range upgradeGuardTables {
		counts[table] = 0
	}
	counts["users"] = 1
	counts["rooms"] = 2
	meta := upgradeGuardMetadata{
		Version:        1,
		Snapshot:       snapshot,
		SnapshotSHA256: snapshotHash,
		FilesManifest:  filesManifest,
		FilesSHA256:    filesHash,
		Counts:         counts,
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, upgradeGuardMetadataFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := loadUpgradeGuardMetadata(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Counts["rooms"] != 2 {
		t.Fatalf("unexpected metadata: %#v", loaded)
	}
	if err := validateUpgradeGuardSnapshot(dir, loaded); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attachment, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateUpgradeGuardSnapshot(dir, loaded); err == nil || !strings.Contains(err.Error(), "哈希不匹配") {
		t.Fatalf("changed attachment accepted: %v", err)
	}

	outside := filepath.Join(t.TempDir(), "outside.db")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded.Snapshot = outside
	if err := validateUpgradeGuardSnapshot(dir, loaded); err == nil {
		t.Fatal("snapshot outside data directory accepted")
	}
}

func TestValidateUpgradeGuardSnapshotRejectsChecksumMismatch(t *testing.T) {
	dir := t.TempDir()
	snapshot := filepath.Join(dir, "backups", "upgrade_test.db")
	if err := os.MkdirAll(filepath.Dir(snapshot), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(sqlite.Open(snapshot), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	_ = sqlDB.Close()
	snapshotHash, _ := fileSHA256(snapshot)
	filesManifest := filepath.Join(dir, upgradeGuardFilesFile)
	if err := os.WriteFile(filesManifest, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	filesHash, _ := fileSHA256(filesManifest)
	meta := &upgradeGuardMetadata{Snapshot: snapshot, SnapshotSHA256: snapshotHash, FilesManifest: filesManifest, FilesSHA256: filesHash}
	if err := os.WriteFile(snapshot, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateUpgradeGuardSnapshot(dir, meta); err == nil || !strings.Contains(err.Error(), "校验和不匹配") {
		t.Fatalf("tampered snapshot accepted: %v", err)
	}
}

func TestPreflightDatabaseDowngradeIsReadOnlyAndStrict(t *testing.T) {
	t.Run("missing upgrade table is tolerated without creating it", func(t *testing.T) {
		db := openUpgradeGuardTestDB(t)
		if err := db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatal(err)
		}
		if err := preflightDatabaseDowngrade(db, "0.9.9"); err != nil {
			t.Fatal(err)
		}
		var tables int64
		if err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='upgrade_records'").Scan(&tables).Error; err != nil {
			t.Fatal(err)
		}
		if tables != 0 {
			t.Fatal("read-only preflight created upgrade_records")
		}
	})
	t.Run("newer record is rejected", func(t *testing.T) {
		db := openUpgradeGuardTestDB(t)
		if err := db.Exec("CREATE TABLE upgrade_records (version TEXT)").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("INSERT INTO upgrade_records(version) VALUES ('9.0.0')").Error; err != nil {
			t.Fatal(err)
		}
		if err := preflightDatabaseDowngrade(db, "0.9.9"); err == nil || !strings.Contains(err.Error(), "高于当前程序") {
			t.Fatalf("newer schema accepted: %v", err)
		}
	})
	t.Run("malformed record table is not swallowed", func(t *testing.T) {
		db := openUpgradeGuardTestDB(t)
		if err := db.Exec("CREATE TABLE upgrade_records (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatal(err)
		}
		if err := preflightDatabaseDowngrade(db, "0.9.9"); err == nil {
			t.Fatal("malformed upgrade_records was tolerated")
		}
	})
}

func TestPreUpgradeSnapshotPreservesFreshInstallAndReturnsFailure(t *testing.T) {
	db := openUpgradeGuardTestDB(t)
	dir := t.TempDir()
	name, reason, err := preUpgradeSnapshot(db, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	if name != "" || !strings.Contains(reason, "全新安装") {
		t.Fatalf("fresh install snapshot = %q, %q", name, reason)
	}
	if _, err := os.Stat(filepath.Join(dir, snapshotMarkerFile)); err != nil {
		t.Fatalf("fresh install marker not written: %v", err)
	}

	if err := db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, snapshotMarkerFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backups"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := preUpgradeSnapshot(db, dir, "test"); err == nil {
		t.Fatal("snapshot failure was swallowed")
	}
}

func setupFullUpgradeSnapshotTest(t *testing.T) (*gorm.DB, string, *upgradeGuardMetadata) {
	t.Helper()
	db := openUpgradeGuardTestDB(t)
	createUpgradeGuardTables(t, db)
	for _, statement := range []string{
		"INSERT INTO users(id) VALUES (1)",
		"INSERT INTO rooms(id) VALUES (1), (2)",
		"INSERT INTO bills(id) VALUES (1), (2), (3)",
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	for relPath, content := range map[string]string{
		"attachments/ledger-1/photo.png": "photo-bytes",
		"contracts/ledger-1/lease.pdf":   "contract-bytes",
		"uploads/avatar.png":             "avatar-bytes",
		"exports/export_20260101.db":     "export-bytes",
	} {
		path := filepath.Join(dir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	meta, reason, err := preUpgradeSnapshotWithMetadata(db, dir, filepath.Join(dir, "db", "rental.db"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if meta == nil || !strings.Contains(reason, "完整快照") {
		t.Fatalf("full snapshot = %#v, reason=%q", meta, reason)
	}
	return db, dir, meta
}

func TestFullPreUpgradeSnapshotNormalUpgrade(t *testing.T) {
	db, dir, meta := setupFullUpgradeSnapshotTest(t)
	if meta.Version != 2 || meta.FilesSnapshot == "" || len(meta.Roots) != len(upgradeSnapshotRoots) {
		t.Fatalf("unexpected metadata: %#v", meta)
	}
	if meta.Counts["users"] != 1 || meta.Counts["rooms"] != 2 || meta.Counts["bills"] != 3 {
		t.Fatalf("unexpected baseline counts: %#v", meta.Counts)
	}
	loaded, err := loadUpgradeGuardMetadata(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateUpgradeGuardSnapshot(dir, loaded); err != nil {
		t.Fatalf("full snapshot validation failed: %v", err)
	}
	if err := verifyUpgradeGuardBaseline(db, loaded); err != nil {
		t.Fatalf("pre-migration baseline rejected: %v", err)
	}

	// 模拟一次正常迁移：结构变化并新增业务行，行数校验应允许增长。
	if err := db.Exec("ALTER TABLE rooms ADD COLUMN label TEXT").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO rooms(id, label) VALUES (3, 'migrated')").Error; err != nil {
		t.Fatal(err)
	}
	if err := verifyUpgradeGuardAfterMigration(db, dir, loaded); err != nil {
		t.Fatalf("normal migration rejected: %v", err)
	}
	if err := archiveUpgradeGuardMetadata(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, upgradeGuardMetadataFile)); !os.IsNotExist(err) {
		t.Fatalf("active metadata was not archived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, upgradeGuardVerifiedFile)); err != nil {
		t.Fatalf("verified metadata missing: %v", err)
	}
}

func TestFullUpgradeSnapshotRejectsMissingFileAndWritesIsolationNotice(t *testing.T) {
	db, dir, meta := setupFullUpgradeSnapshotTest(t)
	if err := os.Remove(filepath.Join(dir, "uploads", "avatar.png")); err != nil {
		t.Fatal(err)
	}
	if err := verifyUpgradeGuardAfterMigration(db, dir, meta); err == nil || !strings.Contains(err.Error(), "缺失") {
		t.Fatalf("missing file error = %v", err)
	}
	if err := writeUpgradeGuardBlocked(dir, "uploads/avatar.png 缺失", meta); err != nil {
		t.Fatal(err)
	}
	if err := checkUpgradeGuardBlocked(dir); err == nil || !strings.Contains(err.Error(), "uploads/avatar.png") {
		t.Fatalf("isolation marker not enforced: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, upgradeGuardBlockedFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{meta.Snapshot, meta.FilesSnapshot, "恢复步骤", ".upgrade_guard.json"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("isolation notice missing %q: %s", want, raw)
		}
	}
}

func TestFullUpgradeSnapshotRejectsChangedFileHash(t *testing.T) {
	db, dir, meta := setupFullUpgradeSnapshotTest(t)
	if err := os.WriteFile(filepath.Join(dir, "contracts", "ledger-1", "lease.pdf"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyUpgradeGuardAfterMigration(db, dir, meta); err == nil || !strings.Contains(err.Error(), "哈希不匹配") {
		t.Fatalf("changed file error = %v", err)
	}
}

func TestFullUpgradeSnapshotRejectsCoreTableRowCountDrop(t *testing.T) {
	db, dir, meta := setupFullUpgradeSnapshotTest(t)
	if err := db.Exec("DELETE FROM bills WHERE id = 3").Error; err != nil {
		t.Fatal(err)
	}
	if err := verifyUpgradeGuardAfterMigration(db, dir, meta); err == nil || !strings.Contains(err.Error(), "bills") {
		t.Fatalf("row count drop error = %v", err)
	}
}

func TestFullUpgradeSnapshotRejectsExternalWriteAfterSnapshot(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "db", "rental.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	db := openUpgradeGuardTestDBAt(t, dbPath)
	createUpgradeGuardTables(t, db)
	if err := db.Exec("INSERT INTO users(id) VALUES (1)").Error; err != nil {
		t.Fatal(err)
	}
	meta, _, err := preUpgradeSnapshotWithMetadata(db, dir, dbPath, "test")
	if err != nil {
		t.Fatal(err)
	}
	external, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := external.Exec("INSERT INTO users(id) VALUES (2)").Error; err != nil {
		t.Fatal(err)
	}
	externalSQLDB, _ := external.DB()
	_ = externalSQLDB.Close()
	if err := verifyUpgradeGuardBaseline(db, meta); err == nil || !strings.Contains(err.Error(), "外部连接修改") {
		t.Fatalf("post-snapshot external write error = %v", err)
	}
}

func TestUpgradeGuardNewTablesKeepV1MetadataCompatible(t *testing.T) {
	for _, table := range []string{"bill_payment_requests", "custom_order_payment_requests", "file_cleanup_outbox"} {
		if !isUpgradeGuardTable(table) {
			t.Fatalf("upgrade guard missing required table %s", table)
		}
	}

	makeCounts := func() map[string]int64 {
		counts := make(map[string]int64, len(upgradeGuardTables))
		for _, table := range upgradeGuardTables {
			counts[table] = 0
		}
		counts["users"] = 1
		for table := range upgradeGuardV1OptionalTables {
			delete(counts, table)
		}
		return counts
	}
	writeMetadata := func(t *testing.T, dir string, meta upgradeGuardMetadata) {
		t.Helper()
		raw, err := json.Marshal(meta)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, upgradeGuardMetadataFile), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("v1 fnOS metadata tolerates newly added tables", func(t *testing.T) {
		dir := t.TempDir()
		writeMetadata(t, dir, upgradeGuardMetadata{
			Version:        1,
			Snapshot:       "snapshot.db",
			SnapshotSHA256: strings.Repeat("a", 64),
			FilesManifest:  upgradeGuardFilesFile,
			FilesSHA256:    strings.Repeat("b", 64),
			Counts:         makeCounts(),
		})
		loaded, err := loadUpgradeGuardMetadata(dir)
		if err != nil {
			t.Fatalf("v1 metadata rejected: %v", err)
		}
		for table := range upgradeGuardV1OptionalTables {
			if loaded.Counts[table] != 0 {
				t.Fatalf("v1 baseline for %s = %d, want 0", table, loaded.Counts[table])
			}
		}
	})

	t.Run("v2 metadata requires new table baselines", func(t *testing.T) {
		dir := t.TempDir()
		writeMetadata(t, dir, upgradeGuardMetadata{
			Version:        2,
			Snapshot:       "snapshot.db",
			SnapshotSHA256: strings.Repeat("a", 64),
			FilesManifest:  "files.sha256",
			FilesSHA256:    strings.Repeat("b", 64),
			FilesSnapshot:  "files",
			Roots:          upgradeSnapshotRoots,
			Counts:         makeCounts(),
		})
		if _, err := loadUpgradeGuardMetadata(dir); err == nil || !strings.Contains(err.Error(), "bill_payment_requests") {
			t.Fatalf("v2 metadata without new baselines accepted: %v", err)
		}
	})
}
