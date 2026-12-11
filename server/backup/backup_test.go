package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"smallgo/server/config"
	"smallgo/server/database"
	"smallgo/server/sysconfig"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func setup(t *testing.T) (*gin.Engine, *gorm.DB, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	db, err := database.InitDB(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	if err := database.AutoMigrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := sysconfig.InitDefaultConfigs(db); err != nil {
		t.Fatalf("init configs: %v", err)
	}
	t.Cleanup(func() { database.CloseDB(db) })

	Dir(dir) // 预创建备份目录

	r := gin.New()
	RegisterRoutes(r.Group("/api"), db, dir)
	return r, db, dir
}

func TestCreateAndList(t *testing.T) {
	r, _, dir := setup(t)

	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/backups", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("create status = %d, body = %s", resp.Code, resp.Body.String())
	}

	items, err := List(dir)
	if err != nil || len(items) != 1 {
		t.Fatalf("List() = %v, %v", items, err)
	}
	info, err := os.Stat(filepath.Join(dir, dirName, items[0].Name))
	if err != nil || info.Size() == 0 {
		t.Fatalf("backup file missing or empty: %v", err)
	}

	// 快照可被当作 SQLite 数据库打开（VACUUM INTO 产物完整）
	snap, err := database.InitDB(filepath.Join(dir, dirName, items[0].Name))
	if err != nil {
		t.Fatalf("snapshot not a valid sqlite db: %v", err)
	}
	database.CloseDB(snap)
}

func TestDownloadAndDelete(t *testing.T) {
	r, _, dir := setup(t)

	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/backups", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("create status = %d", resp.Code)
	}
	items, _ := List(dir)
	name := items[0].Name

	// 下载
	resp = httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/backups/"+name+"/download", nil))
	if resp.Code != http.StatusOK || resp.Body.Len() == 0 {
		t.Fatalf("download status = %d", resp.Code)
	}

	// 非法文件名（含路径穿越形态、不匹配白名单正则）必须被拒；
	// gin 路由会把 %2F 解码后清洗为 404，这里用单段非法名验证正则防线。
	for _, bad := range []string{"evil.db", "backup_20260101_000000.db.bak", ".."} {
		resp = httptest.NewRecorder()
		r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/backups/"+bad+"/download", nil))
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("invalid name %q download status = %d, want 400", bad, resp.Code)
		}
		resp = httptest.NewRecorder()
		r.ServeHTTP(resp, httptest.NewRequest(http.MethodDelete, "/api/backups/"+bad, nil))
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("invalid name %q delete status = %d, want 400", bad, resp.Code)
		}
	}

	// 删除
	resp = httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodDelete, "/api/backups/"+name, nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("delete status = %d, body = %s", resp.Code, resp.Body.String())
	}
	items, _ = List(dir)
	if len(items) != 0 {
		t.Fatalf("backup not deleted: %d left", len(items))
	}
}

func TestPruneKeepsNewest(t *testing.T) {
	_, _, dir := setup(t)
	for _, ts := range []string{"20260101_000000", "20260102_000000", "20260103_000000", "20260104_000000"} {
		p := filepath.Join(dir, dirName, fmt.Sprintf("backup_%s.db", ts))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatalf("seed backup: %v", err)
		}
	}
	removed, err := Prune(dir, 2)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	items, _ := List(dir)
	if len(items) != 2 || items[0].Name != "backup_20260104_000000.db" || items[1].Name != "backup_20260103_000000.db" {
		t.Fatalf("kept = %+v", items)
	}
}

func TestAutoBackupDisabledByConfig(t *testing.T) {
	r, db, dir := setup(t)
	if err := sysconfig.UpdateConfig(db, "backup_auto_enabled", "false", 0); err != nil {
		t.Fatalf("disable auto backup: %v", err)
	}

	// runAutoBackup 应直接跳过：列表为空
	dbRef, dataRef = db, dir
	runAutoBackup()
	items, _ := List(dir)
	if len(items) != 0 {
		t.Fatalf("auto backup ran despite disabled config: %+v", items)
	}
	_ = r
}

func TestAutoBackupRunsAndPrunes(t *testing.T) {
	r, db, dir := setup(t)
	dbRef, dataRef = db, dir
	t.Cleanup(func() { dbRef, dataRef = nil, "" })

	if err := sysconfig.UpdateConfig(db, "backup_keep_count", "2", 0); err != nil {
		t.Fatalf("set keep count: %v", err)
	}
	for i := 0; i < 3; i++ {
		runAutoBackup()
	}
	items, _ := List(dir)
	if len(items) != 2 {
		t.Fatalf("backups kept = %d, want 2", len(items))
	}

	var listResp struct {
		Data struct {
			AutoEnabled bool   `json:"auto_enabled"`
			KeepCount   int    `json:"keep_count"`
			Items       []Item `json:"items"`
		} `json:"data"`
	}
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/backups", nil))
	if err := json.Unmarshal(resp.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if !listResp.Data.AutoEnabled || listResp.Data.KeepCount != 2 || len(listResp.Data.Items) != 2 {
		t.Fatalf("list payload = %+v", listResp.Data)
	}
}

// TestRestore 恢复流程：建库→写标记数据→备份→删数据→恢复→主库内容回到备份时点。
// exitHook 被替换以拦截 os.Exit；主库路径按 config 的布局放在 <dir>/db/test.db。
func TestRestore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	dbDir := filepath.Join(dir, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dbDir, "rental.db")
	previousDBPath := config.C.DBPath
	config.C.DBPath = dbPath
	db, err := database.InitDB(dbPath)
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	if err := database.AutoMigrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := sysconfig.InitDefaultConfigs(db); err != nil {
		t.Fatalf("init configs: %v", err)
	}

	exited := make(chan struct{})
	restoreExited := exitHook
	exitHook = func() { close(exited) }
	t.Cleanup(func() {
		exitHook = restoreExited
		database.CloseDB(db)
		config.C.DBPath = previousDBPath
	})

	Dir(dir)
	r := gin.New()
	RegisterRoutes(r.Group("/api"), db, dir)

	// 写入标记配置并备份
	if err := sysconfig.UpdateConfig(db, "site_title", "restore-marker", 0); err != nil {
		t.Fatalf("set marker: %v", err)
	}
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/backups", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("create backup status = %d", resp.Code)
	}
	items, _ := List(dir)
	if len(items) != 1 {
		t.Fatalf("backups = %d, want 1", len(items))
	}
	backupName := items[0].Name

	// 破坏现场：改成另一个值
	if err := sysconfig.UpdateConfig(db, "site_title", "damaged", 0); err != nil {
		t.Fatal(err)
	}

	// 恢复
	resp2 := httptest.NewRecorder()
	r.ServeHTTP(resp2, httptest.NewRequest(http.MethodPost, "/api/backups/"+backupName+"/restore", nil))
	if resp2.Code != http.StatusAccepted {
		t.Fatalf("restore status = %d, body = %s", resp2.Code, resp2.Body.String())
	}
	var restoreResp struct {
		Data struct {
			Accepted   bool   `json:"accepted"`
			Completed  bool   `json:"completed"`
			Status     string `json:"status"`
			Migration  string `json:"migration"`
			PreBackup  string `json:"pre_backup"`
			Restarting bool   `json:"restarting"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp2.Body.Bytes(), &restoreResp); err != nil {
		t.Fatalf("decode restore response: %v", err)
	}
	if !restoreResp.Data.Accepted || restoreResp.Data.Completed || restoreResp.Data.Status != "accepted" || restoreResp.Data.Migration != "pending_restart" || !restoreResp.Data.Restarting {
		t.Fatalf("restore response must only confirm acceptance: %+v", restoreResp.Data)
	}

	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("process did not schedule exit after restore")
	}

	// 重新打开主库，验证内容回到备份时点
	restored, err := database.InitDB(dbPath)
	if err != nil {
		t.Fatalf("reopen restored db: %v", err)
	}
	defer database.CloseDB(restored)
	v, err := sysconfig.GetConfig(restored, "site_title", 0)
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	if v != "restore-marker" {
		t.Fatalf("site_title after restore = %q, want restore-marker", v)
	}

	var resultAudit database.AuditLog
	if err := restored.Where("action = ?", "backup_restore").First(&resultAudit).Error; err != nil {
		t.Fatalf("查询恢复结果审计: %v", err)
	}
	if !strings.Contains(resultAudit.Detail, "status=installed") || !strings.Contains(resultAudit.Detail, "migration=pending_restart") {
		t.Fatalf("恢复结果审计未标明待重启迁移: %q", resultAudit.Detail)
	}

	if restoreResp.Data.PreBackup == "" {
		t.Fatal("恢复响应缺少恢复前快照名")
	}
	snapshot, err := database.InitDB(filepath.Join(Dir(dir), restoreResp.Data.PreBackup))
	if err != nil {
		t.Fatalf("打开恢复前快照: %v", err)
	}
	var intentAudit database.AuditLog
	queryErr := snapshot.Where("action = ?", "backup_restore_intent").First(&intentAudit).Error
	_ = database.CloseDB(snapshot)
	if queryErr != nil {
		t.Fatalf("恢复前快照中缺少关库前 intent 审计: %v", queryErr)
	}
	if !strings.Contains(intentAudit.Detail, "status=intent") {
		t.Fatalf("恢复 intent 审计内容异常: %q", intentAudit.Detail)
	}

	// 恢复前安全备份应已生成（列表里出现第二个备份）
	items2, _ := List(dir)
	if len(items2) != 2 {
		t.Fatalf("backups after restore = %d, want 2 (含恢复前快照)", len(items2))
	}
}

func TestRestoreRejectsBadName(t *testing.T) {
	r, _, _ := setup(t)
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/backups/evil.db/restore", nil))
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.Code)
	}
}

func setupRestoreFailureEnv(t *testing.T) (*gorm.DB, string, string, string, []byte) {
	t.Helper()
	dir := t.TempDir()
	return setupRestoreFailureEnvWithPath(t, dir, filepath.Join(dir, "db", "rental.db"))
}

func setupRestoreFailureEnvWithPath(t *testing.T, dir, dbPath string) (*gorm.DB, string, string, string, []byte) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(dbPath)); err == nil {
		dbPath = filepath.Join(resolvedDir, filepath.Base(dbPath))
	}
	previousDBPath := config.C.DBPath
	config.C.DBPath = dbPath
	db, err := database.InitDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.CloseDB(db)
		dbRef, dataRef = nil, ""
		config.C.DBPath = previousDBPath
	})
	if err := database.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.InitDefaultConfigs(db); err != nil {
		t.Fatal(err)
	}
	RegisterRoutes(gin.New().Group("/api"), db, dir)
	if err := sysconfig.UpdateConfig(db, "site_title", "restore-marker", 0); err != nil {
		t.Fatal(err)
	}
	name, err := Create(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.UpdateConfig(db, "site_title", "current-marker", 0); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error; err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	return db, dir, dbPath, name, before
}

func setRestoreHooksForTest(t *testing.T, hooks RestoreHooks) {
	t.Helper()
	previous := currentRestoreHooks()
	RegisterRestoreHooks(hooks)
	t.Cleanup(func() { RegisterRestoreHooks(previous) })
}

func interceptRestoreExit(t *testing.T) chan struct{} {
	t.Helper()
	exited := make(chan struct{})
	previous := exitHook
	exitHook = func() { close(exited) }
	t.Cleanup(func() { exitHook = previous })
	return exited
}

func waitForRestoreExit(t *testing.T, exited <-chan struct{}) {
	t.Helper()
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("restore did not schedule process exit")
	}
}

func TestRestoreValidationFailureReleasesMaintenanceAndKeepsDBOpen(t *testing.T) {
	db, dir, _, name, _ := setupRestoreFailureEnv(t)
	exited := interceptRestoreExit(t)
	released := false
	setRestoreHooksForTest(t, RestoreHooks{
		Before: func() (func(), error) {
			return func() { released = true }, nil
		},
		Validate: func(string) error { return errors.New("候选库损坏") },
	})

	pre, err := Restore(dir, name)
	if err == nil || !strings.Contains(err.Error(), "候选库损坏") {
		t.Fatalf("Restore error = %v, want validation failure", err)
	}
	if pre != "" {
		t.Fatalf("validation failure should not create snapshot, got %q", pre)
	}
	if !released {
		t.Fatal("maintenance gate was not released after validation failure")
	}
	if err := db.Exec("SELECT 1").Error; err != nil {
		t.Fatalf("database should remain open after validation failure: %v", err)
	}
	marker, err := sysconfig.GetConfig(db, "site_title", 0)
	if err != nil || marker != "current-marker" {
		t.Fatalf("validation failure changed active data: marker=%q err=%v", marker, err)
	}
	var resultAudit database.AuditLog
	if err := db.Where("action = ?", "backup_restore").First(&resultAudit).Error; err != nil {
		t.Fatalf("validation failure should record result audit: %v", err)
	}
	select {
	case <-exited:
		t.Fatal("validation failure must not schedule restart")
	default:
	}
}

func TestRestoreCheckpointFailureReturnsErrorAndPreservesMainDB(t *testing.T) {
	db, dir, _, name, _ := setupRestoreFailureEnv(t)
	exited := interceptRestoreExit(t)
	previous := restoreCheckpoint
	restoreCheckpoint = func(*gorm.DB) error { return errors.New("checkpoint boom") }
	t.Cleanup(func() { restoreCheckpoint = previous })

	pre, err := Restore(dir, name)
	if err == nil || !strings.Contains(err.Error(), "关库前检查点失败") {
		t.Fatalf("Restore error = %v, want checkpoint failure", err)
	}
	if pre == "" {
		t.Fatal("checkpoint failure should still return pre-restore snapshot")
	}
	if err := db.Exec("SELECT 1").Error; err != nil {
		t.Fatalf("database should remain open after checkpoint failure: %v", err)
	}
	marker, err := sysconfig.GetConfig(db, "site_title", 0)
	if err != nil || marker != "current-marker" {
		t.Fatalf("checkpoint failure changed active data: marker=%q err=%v", marker, err)
	}
	var resultAudit database.AuditLog
	if err := db.Where("action = ?", "backup_restore").First(&resultAudit).Error; err != nil {
		t.Fatalf("checkpoint failure should record result audit: %v", err)
	}
	select {
	case <-exited:
		t.Fatal("checkpoint failure must not schedule restart")
	default:
	}
}

func TestRestoreCopyFailureReturnsErrorAndPreservesMainDB(t *testing.T) {
	_, dir, dbPath, name, _ := setupRestoreFailureEnv(t)
	exited := interceptRestoreExit(t)
	previous := restoreCopyFile
	restoreCopyFile = func(string, string) error { return errors.New("copy boom") }
	t.Cleanup(func() { restoreCopyFile = previous })

	pre, err := Restore(dir, name)
	if err == nil || !strings.Contains(err.Error(), "复制备份文件失败") {
		t.Fatalf("Restore error = %v, want copy failure", err)
	}
	var failure *RestoreFailure
	if !errors.As(err, &failure) || !failure.RestartRequired {
		t.Fatalf("copy failure should require restart, got %#v", err)
	}
	if pre == "" {
		t.Fatal("copy failure should still return pre-restore snapshot")
	}
	waitForRestoreExit(t, exited)
	restored, err := database.InitDB(dbPath)
	if err != nil {
		t.Fatalf("reopen main database after copy failure: %v", err)
	}
	marker, err := sysconfig.GetConfig(restored, "site_title", 0)
	_ = database.CloseDB(restored)
	if err != nil || marker != "current-marker" {
		t.Fatalf("copy failure changed active data: marker=%q err=%v", marker, err)
	}
}

func TestRestoreRenameFailureRollsBackAndReturnsError(t *testing.T) {
	_, dir, dbPath, name, _ := setupRestoreFailureEnv(t)
	exited := interceptRestoreExit(t)
	previous := restoreRename
	failed := false
	restoreRename = func(oldPath, newPath string) error {
		if !failed && newPath == dbPath && strings.Contains(filepath.Base(oldPath), ".rental-restore-") {
			failed = true
			return errors.New("rename boom")
		}
		return previous(oldPath, newPath)
	}
	t.Cleanup(func() { restoreRename = previous })

	_, err := Restore(dir, name)
	if err == nil || !strings.Contains(err.Error(), "安装恢复主库失败") {
		t.Fatalf("Restore error = %v, want rename failure", err)
	}
	if !failed {
		t.Fatal("rename failure seam was not triggered")
	}
	waitForRestoreExit(t, exited)
	restored, err := database.InitDB(dbPath)
	if err != nil {
		t.Fatalf("reopen main database after rename failure: %v", err)
	}
	marker, err := sysconfig.GetConfig(restored, "site_title", 0)
	_ = database.CloseDB(restored)
	if err != nil || marker != "current-marker" {
		t.Fatalf("rename failure changed active data: marker=%q err=%v", marker, err)
	}
}

func TestRestoreReopenValidationFailureRollsBackAndReturnsError(t *testing.T) {
	_, dir, dbPath, name, _ := setupRestoreFailureEnv(t)
	exited := interceptRestoreExit(t)
	validations := 0
	setRestoreHooksForTest(t, RestoreHooks{
		Validate: func(path string) error {
			validations++
			if path == dbPath && validations > 1 {
				return errors.New("重开后的库校验失败")
			}
			return nil
		},
	})

	_, err := Restore(dir, name)
	if err == nil || !strings.Contains(err.Error(), "恢复后重开校验失败") {
		t.Fatalf("Restore error = %v, want reopen validation failure", err)
	}
	if validations < 2 {
		t.Fatalf("validation calls = %d, want source and reopened target", validations)
	}
	waitForRestoreExit(t, exited)
	restored, err := database.InitDB(dbPath)
	if err != nil {
		t.Fatalf("reopen main database after validation failure: %v", err)
	}
	marker, err := sysconfig.GetConfig(restored, "site_title", 0)
	_ = database.CloseDB(restored)
	if err != nil || marker != "current-marker" {
		t.Fatalf("reopen validation failure changed active data: marker=%q err=%v", marker, err)
	}
}

func TestRestoreUsesCustomDBPath(t *testing.T) {
	dataDir := t.TempDir()
	customPath := filepath.Join(t.TempDir(), "custom", "active.db")
	_, _, _, name, _ := setupRestoreFailureEnvWithPath(t, dataDir, customPath)
	exited := interceptRestoreExit(t)

	pre, err := Restore(dataDir, name)
	if err != nil {
		t.Fatalf("Restore with custom DB_PATH: %v", err)
	}
	if pre == "" {
		t.Fatal("custom DB_PATH restore should create a pre-restore snapshot")
	}
	waitForRestoreExit(t, exited)

	restored, err := database.InitDB(customPath)
	if err != nil {
		t.Fatalf("reopen custom DB_PATH: %v", err)
	}
	defer database.CloseDB(restored)
	marker, err := sysconfig.GetConfig(restored, "site_title", 0)
	if err != nil || marker != "restore-marker" {
		t.Fatalf("custom DB_PATH marker = %q, err=%v", marker, err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "db", "rental.db")); !os.IsNotExist(err) {
		t.Fatalf("restore unexpectedly created hardcoded default database: %v", err)
	}
}

func TestRestoreRejectsConfigDBPathMismatch(t *testing.T) {
	db, dir, _, name, _ := setupRestoreFailureEnv(t)
	config.C.DBPath = filepath.Join(dir, "wrong", "other.db")
	exited := interceptRestoreExit(t)

	_, err := Restore(dir, name)
	if err == nil || !strings.Contains(err.Error(), "恢复目标与活动数据库不一致") {
		t.Fatalf("Restore error = %v, want DB_PATH mismatch", err)
	}
	if err := db.Exec("SELECT 1").Error; err != nil {
		t.Fatalf("mismatch must be rejected before closing active database: %v", err)
	}
	marker, err := sysconfig.GetConfig(db, "site_title", 0)
	if err != nil || marker != "current-marker" {
		t.Fatalf("mismatch changed active data: marker=%q err=%v", marker, err)
	}
	select {
	case <-exited:
		t.Fatal("DB_PATH mismatch must not schedule restart")
	default:
	}
}

func TestRestoreAuditIntentFailureAbortsBeforeClose(t *testing.T) {
	db, dir, _, name, _ := setupRestoreFailureEnv(t)
	if err := db.Exec("DROP TABLE audit_logs").Error; err != nil {
		t.Fatalf("drop audit_logs: %v", err)
	}
	exited := interceptRestoreExit(t)

	_, err := Restore(dir, name)
	if err == nil || !strings.Contains(err.Error(), "写入审计 backup_restore_intent 失败") {
		t.Fatalf("Restore error = %v, want explicit audit failure", err)
	}
	if err := db.Exec("SELECT 1").Error; err != nil {
		t.Fatalf("audit failure must keep active database open: %v", err)
	}
	marker, err := sysconfig.GetConfig(db, "site_title", 0)
	if err != nil || marker != "current-marker" {
		t.Fatalf("audit failure changed active data: marker=%q err=%v", marker, err)
	}
	items, err := List(dir)
	if err != nil || len(items) != 1 {
		t.Fatalf("audit failure should not create a pre-restore snapshot: items=%+v err=%v", items, err)
	}
	logData, err := os.ReadFile(filepath.Join(dir, "logs", restoreAuditLogName))
	if err != nil {
		t.Fatalf("read persistent audit failure log: %v", err)
	}
	if !strings.Contains(string(logData), "backup_restore_audit_failure") {
		t.Fatalf("persistent audit failure log = %s", logData)
	}
	select {
	case <-exited:
		t.Fatal("audit failure must not schedule restart")
	default:
	}
}

func TestRestoreResultAuditFallsBackToPersistentFile(t *testing.T) {
	_, dir, _, name, _ := setupRestoreFailureEnv(t)
	mutateRestoreBackup(t, filepath.Join(Dir(dir), name), func(db *gorm.DB) {
		if err := db.Exec("DROP TABLE audit_logs").Error; err != nil {
			t.Fatalf("drop audit_logs from candidate: %v", err)
		}
	})
	exited := interceptRestoreExit(t)

	if _, err := Restore(dir, name); err != nil {
		t.Fatalf("Restore with result audit file fallback: %v", err)
	}
	waitForRestoreExit(t, exited)
	logData, err := os.ReadFile(filepath.Join(dir, "logs", restoreAuditLogName))
	if err != nil {
		t.Fatalf("read persistent result audit log: %v", err)
	}
	if !strings.Contains(string(logData), `"action":"backup_restore"`) || !strings.Contains(string(logData), "status=installed") {
		t.Fatalf("persistent result audit log = %s", logData)
	}
}

func TestRestoreAcceptedDoesNotClaimSuccessWhenRestartMigrationFails(t *testing.T) {
	_, dir, dbPath, name, _ := setupRestoreFailureEnv(t)
	mutateRestoreBackup(t, filepath.Join(Dir(dir), name), func(db *gorm.DB) {
		if err := db.Exec("DROP INDEX idx_users_is_super").Error; err != nil {
			t.Fatalf("drop users index: %v", err)
		}
		if err := db.Exec("CREATE TABLE idx_users_is_super (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatalf("create index-name collision: %v", err)
		}
	})

	r := gin.New()
	RegisterRoutes(r.Group("/api"), dbRef, dir)
	exited := interceptRestoreExit(t)
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/backups/"+name+"/restore", nil))
	if resp.Code != http.StatusAccepted {
		t.Fatalf("restore status = %d, body=%s", resp.Code, resp.Body.String())
	}
	var body struct {
		Message string `json:"message"`
		Data    struct {
			Accepted  bool   `json:"accepted"`
			Completed bool   `json:"completed"`
			Status    string `json:"status"`
			Migration string `json:"migration"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode restore response: %v", err)
	}
	if !body.Data.Accepted || body.Data.Completed || body.Data.Status != "accepted" || body.Data.Migration != "pending_restart" {
		t.Fatalf("restore response claimed final success before migration: %+v", body)
	}
	if !strings.Contains(body.Message, "等待重启迁移") {
		t.Fatalf("restore message = %q, want pending migration wording", body.Message)
	}
	waitForRestoreExit(t, exited)

	restored, err := database.InitDB(dbPath)
	if err != nil {
		t.Fatalf("reopen restored db: %v", err)
	}
	defer database.CloseDB(restored)
	if err := database.AutoMigrate(restored); err == nil || !strings.Contains(err.Error(), "already a table named idx_users_is_super") {
		t.Fatalf("restart migration error = %v, want deterministic index-name collision", err)
	}
}

func mutateRestoreBackup(t *testing.T, path string, mutate func(*gorm.DB)) {
	t.Helper()
	db, err := database.InitDB(path)
	if err != nil {
		t.Fatalf("open candidate backup: %v", err)
	}
	mutate(db)
	if err := database.CloseDB(db); err != nil {
		t.Fatalf("close candidate backup: %v", err)
	}
}
