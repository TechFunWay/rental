package rental

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/config"
	"smallgo/server/database"
	"smallgo/server/scheduler"
	"smallgo/server/sysconfig"
	"smallgo/server/version"
)

func setupFullBackupTestEnv(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	oldDataDir, oldDBPath := config.C.DataDir, config.C.DBPath
	oldAttachments, oldContracts := attachmentsDirOverride, contractsDirOverride
	oldUploadDir, oldExportDir := config.C.UploadDir, exportDirOverride
	dir := t.TempDir()
	config.C.DataDir = dir
	config.C.DBPath = filepath.Join(dir, "db", "rental.db")
	config.C.UploadDir = filepath.Join(dir, "uploads")
	attachmentsDirOverride = filepath.Join(dir, "attachments")
	contractsDirOverride = filepath.Join(dir, "contracts")
	exportDirOverride = filepath.Join(dir, "exports")
	if err := os.MkdirAll(filepath.Dir(config.C.DBPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := database.InitDB(config.C.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.InitDefaultConfigs(db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.CloseDB(db)
		config.C.DataDir, config.C.DBPath = oldDataDir, oldDBPath
		attachmentsDirOverride, contractsDirOverride = oldAttachments, oldContracts
		config.C.UploadDir, exportDirOverride = oldUploadDir, oldExportDir
	})
	return db, dir
}

func seedFullBackupFixture(t *testing.T, db *gorm.DB) {
	t.Helper()
	admin := database.User{Username: "backup-admin", Password: "test-password-hash", Role: "admin", IsSuper: true, Status: 1, AuthVersion: 1}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	ledger := Ledger{Name: "备份测试台账", Kind: LedgerKindPersonal, OwnerUserID: admin.ID, CreatedBy: admin.ID}
	if err := db.Create(&ledger).Error; err != nil {
		t.Fatal(err)
	}
	room := Room{UserID: admin.ID, LedgerID: ledger.ID, RoomNo: "101"}
	if err := db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenant := Tenant{UserID: admin.ID, LedgerID: ledger.ID, RoomID: room.ID, Name: "测试租户", Active: true}
	if err := db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.UpdateConfig(db, "site_title", "full-backup-original", 0); err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(attachmentsDir(), "ledger-1", "2026", "12", "05", "deposit.png")
	contract := filepath.Join(contractsDir(), "ledger-1", "2026", "12", "05", "lease.pdf")
	upload := filepath.Join(fullBackupUploadsDir(), "2026", "12", "05", "avatar.png")
	exported := filepath.Join(fullBackupExportsDir(), "export_20261205_000000.db")
	for path, content := range map[string][]byte{
		attachment: []byte("deposit-photo-bytes"),
		contract:   []byte("%PDF-1.4 contract bytes"),
		upload:     []byte("uploaded-file-bytes"),
		exported:   []byte("exported-db-bytes"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&Contract{
		UserID: admin.ID, LedgerID: ledger.ID, TenantID: tenant.ID,
		FileName: "lease.pdf", FilePath: "ledger-1/2026/12/05/lease.pdf", MimeType: "application/pdf",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&TenantAttachment{
		UserID: admin.ID, LedgerID: ledger.ID, TenantID: tenant.ID,
		FileName: "deposit.png", FilePath: "ledger-1/2026/12/05/deposit.png", MimeType: "image/png", Label: "押金单",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&TenantApplication{
		LedgerID: ledger.ID, RoomID: room.ID, Name: "申请租户", Phone: "13800000000",
		IdPhoto: "ledger-1/2026/12/05/deposit.png", Status: "pending",
	}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestFullBackupCreateIncludesDatabaseAndFourTrees(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	if err := os.WriteFile(filepath.Join(config.C.DataDir, "rental.config.json"), []byte(`{"data_dir":"/old/machine"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	name, err := CreateFullBackup(db, "manual")
	if err != nil {
		t.Fatalf("CreateFullBackup: %v", err)
	}
	if !fullBackupNamePattern.MatchString(name) {
		t.Fatalf("invalid full backup name: %s", name)
	}
	archivePath := filepath.Join(fullBackupsDir(), name)
	manifest, err := verifyFullBackupArchive(archivePath)
	if err != nil {
		t.Fatalf("verifyFullBackupArchive: %v", err)
	}
	if manifest.Database.Path != fullBackupDatabasePath || manifest.Database.SHA256 == "" {
		t.Fatalf("database manifest = %+v", manifest.Database)
	}
	if manifest.FormatVersion != fullBackupFormatVersion || len(manifest.Trees) != 4 || len(manifest.Files) != 5 {
		t.Fatalf("manifest version/trees/files = %d/%d/%d, want %d/4/5", manifest.FormatVersion, len(manifest.Trees), len(manifest.Files), fullBackupFormatVersion)
	}

	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	want := map[string][]byte{
		"attachments/ledger-1/2026/12/05/deposit.png": []byte("deposit-photo-bytes"),
		"contracts/ledger-1/2026/12/05/lease.pdf":     []byte("%PDF-1.4 contract bytes"),
		"uploads/2026/12/05/avatar.png":               []byte("uploaded-file-bytes"),
		"exports/export_20261205_000000.db":           []byte("exported-db-bytes"),
	}
	for _, entry := range reader.File {
		if entry.Name == "rental.config.json" || strings.Contains(entry.Name, "rental.config.json") {
			t.Fatalf("rental.config.json must not be packaged: %s", entry.Name)
		}
		if expected, ok := want[entry.Name]; ok {
			reader, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(reader)
			_ = reader.Close()
			if !bytes.Equal(buf.Bytes(), expected) {
				t.Errorf("entry %s content mismatch", entry.Name)
			}
			delete(want, entry.Name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing zip entries: %+v", want)
	}

	items, err := listFullBackups()
	if err != nil || len(items) != 1 || !items[0].Valid || items[0].FileCount != 5 {
		t.Fatalf("listFullBackups = %+v, %v", items, err)
	}
}

func TestFullBackupRejectsSourceChangedDuringCopy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(source string, dst io.Writer, src io.Reader) (int64, error)
	}{
		{
			name: "changed before copy",
			mutate: func(source string, dst io.Writer, src io.Reader) (int64, error) {
				if err := os.WriteFile(source, []byte("modified"), 0o600); err != nil {
					return 0, err
				}
				return io.Copy(dst, src)
			},
		},
		{
			name: "changed after copy",
			mutate: func(source string, dst io.Writer, src io.Reader) (int64, error) {
				written, err := io.Copy(dst, src)
				if err != nil {
					return written, err
				}
				return written, os.WriteFile(source, []byte("modified"), 0o600)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "source.bin")
			if err := os.WriteFile(source, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			writer := zip.NewWriter(&buf)
			_, err := addFullBackupZipFileWithCopy(writer, "attachments/source.bin", source, zip.Store, func(dst io.Writer, src io.Reader) (int64, error) {
				return tc.mutate(source, dst, src)
			})
			_ = writer.Close()
			if err == nil || !strings.Contains(err.Error(), "发生变化") {
				t.Fatalf("source change error = %v, want changed-file failure", err)
			}
		})
	}
}

func TestFullBackupRejectsTreeRootContainingProtectedFiles(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	config.C.UploadDir = config.C.DataDir
	if _, err := createFullBackupArchive(db, "manual"); err == nil || (!strings.Contains(err.Error(), "受保护文件") && !strings.Contains(err.Error(), "不能重叠")) {
		t.Fatalf("overlapping tree root error = %v, want protected-file or overlap rejection", err)
	}
}

func TestFullBackupPausesSchedulerWhileCreatingArchive(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	t.Cleanup(func() { scheduler.Resume() })

	paused := make(chan struct{})
	release := make(chan struct{})
	oldPause := pauseFullBackupScheduler
	pauseFullBackupScheduler = func() func() {
		scheduler.Pause()
		close(paused)
		<-release
		return scheduler.Resume
	}
	defer func() { pauseFullBackupScheduler = oldPause }()
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()

	done := make(chan error, 1)
	go func() {
		_, err := createFullBackupArchive(db, "manual")
		done <- err
	}()
	select {
	case <-paused:
	case <-time.After(time.Second):
		t.Fatal("backup did not enter scheduler pause barrier")
	}
	if !scheduler.Paused() {
		t.Fatal("scheduler was not frozen during backup")
	}
	close(release)
	released = true
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("createFullBackupArchive: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backup did not finish after scheduler barrier released")
	}
	if scheduler.Paused() {
		t.Fatal("scheduler was not resumed after backup")
	}
}

func TestFullBackupMissingFilesEndpointReturnsDetails(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	attachment := filepath.Join(attachmentsDir(), "ledger-1", "2026", "12", "05", "deposit.png")
	if err := os.Remove(attachment); err != nil {
		t.Fatal(err)
	}
	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	items, err := listFullBackups()
	if err != nil || len(items) != 1 || len(items[0].MissingFileDetails) != 1 {
		t.Fatalf("list missing details = %+v, %v", items, err)
	}

	engine := gin.New()
	engine.GET("/api/rental/backups/full/:name/missing-files", handleMissingFullBackupFiles())
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/rental/backups/full/"+name+"/missing-files", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("missing-files status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data struct {
			MissingFiles []fullBackupMissingReference `json:"missing_files"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data.MissingFiles) != 1 {
		t.Fatalf("missing-files details = %+v", payload.Data.MissingFiles)
	}
	got := payload.Data.MissingFiles[0]
	if got.Table != "tenant_attachments" || got.ID <= 0 || got.Tree != fullBackupAttachmentsPath || got.Path != "ledger-1/2026/12/05/deposit.png" {
		t.Fatalf("missing-files detail = %+v", got)
	}
}

func TestFullBackupV2ManifestAllowsOmittedOptionalTrees(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(fullBackupsDir(), name)
	keep := func(entryName string) bool {
		return entryName == fullBackupDatabasePath ||
			strings.HasPrefix(entryName, fullBackupAttachmentsPath+"/") ||
			strings.HasPrefix(entryName, fullBackupContractsPath+"/")
	}
	rewriteFullBackupArchive(t, archivePath, keep, func(manifest *fullBackupManifest) {
		trees := manifest.Trees[:0]
		for _, tree := range manifest.Trees {
			if tree.Name == fullBackupAttachmentsPath || tree.Name == fullBackupContractsPath {
				trees = append(trees, tree)
			}
		}
		manifest.Trees = trees
		files := manifest.Files[:0]
		for _, file := range manifest.Files {
			if keep(file.Path) {
				files = append(files, file)
			}
		}
		manifest.Files = files
	})
	manifest, err := verifyFullBackupArchive(archivePath)
	if err != nil {
		t.Fatalf("v2 archive without optional trees rejected: %v", err)
	}
	if manifest.FormatVersion != 2 || len(manifest.Trees) != 2 {
		t.Fatalf("optional-tree manifest = %+v", manifest)
	}
}

func TestFullBackupRejectsEmptyAccountsMissingCoreTablesAndMissingFiles(t *testing.T) {
	t.Run("empty accounts", func(t *testing.T) {
		db, _ := setupFullBackupTestEnv(t)
		if _, err := createFullBackupArchive(db, "manual"); err == nil || !strings.Contains(err.Error(), "没有任何账号") {
			t.Fatalf("empty accounts accepted: %v", err)
		}
	})
	t.Run("missing core table", func(t *testing.T) {
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		if err := db.Exec("DROP TABLE payments").Error; err != nil {
			t.Fatal(err)
		}
		if _, err := createFullBackupArchive(db, "manual"); err == nil || !strings.Contains(err.Error(), "payments") {
			t.Fatalf("missing core table accepted: %v", err)
		}
	})
	t.Run("missing referenced attachment is recorded", func(t *testing.T) {
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		attachment := filepath.Join(attachmentsDir(), "ledger-1", "2026", "12", "05", "deposit.png")
		if err := os.Remove(attachment); err != nil {
			t.Fatal(err)
		}
		name, err := createFullBackupArchive(db, "manual")
		if err != nil {
			t.Fatalf("missing attachment blocked backup: %v", err)
		}
		manifest, err := verifyFullBackupArchive(filepath.Join(fullBackupsDir(), name))
		if err != nil {
			t.Fatalf("verify backup with missing attachment: %v", err)
		}
		if len(manifest.MissingFiles) != 1 || manifest.MissingFiles[0].Tree != fullBackupAttachmentsPath {
			t.Fatalf("missing attachment manifest = %+v", manifest.MissingFiles)
		}
	})

	t.Run("missing referenced contract is recorded", func(t *testing.T) {
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		contract := filepath.Join(contractsDir(), "ledger-1", "2026", "12", "05", "lease.pdf")
		if err := os.Remove(contract); err != nil {
			t.Fatal(err)
		}
		name, err := createFullBackupArchive(db, "manual")
		if err != nil {
			t.Fatalf("missing contract blocked backup: %v", err)
		}
		manifest, err := verifyFullBackupArchive(filepath.Join(fullBackupsDir(), name))
		if err != nil {
			t.Fatalf("verify backup with missing contract: %v", err)
		}
		if len(manifest.MissingFiles) != 1 || manifest.MissingFiles[0].Tree != fullBackupContractsPath {
			t.Fatalf("missing contract manifest = %+v", manifest.MissingFiles)
		}
	})
}

func TestFullBackupCoreFinancialTableMatrix(t *testing.T) {
	for _, table := range []string{
		"bill_items", "fee_items", "checkout_settlement_items", "custom_order_sources",
		"custom_order_payment_requests", "bill_payment_requests", "rental_custom_meter_readings",
	} {
		t.Run(table, func(t *testing.T) {
			db, _ := setupFullBackupTestEnv(t)
			seedFullBackupFixture(t, db)
			if err := db.Exec("DROP TABLE " + table).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := createFullBackupArchive(db, "manual"); err == nil || !strings.Contains(err.Error(), table) {
				t.Fatalf("missing financial table %s accepted: %v", table, err)
			}
		})
	}
}

func TestFullBackupTenantFeeItemsRequirementFollowsBackupVersion(t *testing.T) {
	oldVersion := version.Version
	t.Cleanup(func() { version.Version = oldVersion })
	t.Run("0.9.12 may omit table", func(t *testing.T) {
		version.Version = "0.9.12"
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		if err := db.Exec("DROP TABLE tenant_fee_items").Error; err != nil {
			t.Fatal(err)
		}
		if _, err := createFullBackupArchive(db, "manual"); err != nil {
			t.Fatalf("0.9.12 backup without tenant_fee_items rejected: %v", err)
		}
	})
	t.Run("0.9.13 must include table", func(t *testing.T) {
		version.Version = "0.9.13"
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		if err := db.Exec("DROP TABLE tenant_fee_items").Error; err != nil {
			t.Fatal(err)
		}
		if _, err := createFullBackupArchive(db, "manual"); err == nil || !strings.Contains(err.Error(), "tenant_fee_items") {
			t.Fatalf("0.9.13 backup without tenant_fee_items accepted: %v", err)
		}
	})
}

func TestFullBackupCustomOrderPaymentRequestsRequirementFollowsBackupVersion(t *testing.T) {
	oldVersion := version.Version
	t.Cleanup(func() { version.Version = oldVersion })
	t.Run("0.9.30 may omit table", func(t *testing.T) {
		version.Version = "0.9.30"
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		if err := db.Exec("DROP TABLE custom_order_payment_requests").Error; err != nil {
			t.Fatal(err)
		}
		if _, err := createFullBackupArchive(db, "manual"); err != nil {
			t.Fatalf("0.9.30 backup without custom_order_payment_requests rejected: %v", err)
		}
	})
	t.Run("0.9.31 must include table", func(t *testing.T) {
		version.Version = "0.9.31"
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		if err := db.Exec("DROP TABLE custom_order_payment_requests").Error; err != nil {
			t.Fatal(err)
		}
		if _, err := createFullBackupArchive(db, "manual"); err == nil || !strings.Contains(err.Error(), "custom_order_payment_requests") {
			t.Fatalf("0.9.31 backup without custom_order_payment_requests accepted: %v", err)
		}
	})
}

func TestFullBackupBillPaymentRequestsRequirementFollowsBackupVersion(t *testing.T) {
	oldVersion := version.Version
	t.Cleanup(func() { version.Version = oldVersion })
	t.Run("0.9.30 may omit table", func(t *testing.T) {
		version.Version = "0.9.30"
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		if err := db.Exec("DROP TABLE bill_payment_requests").Error; err != nil {
			t.Fatal(err)
		}
		if _, err := createFullBackupArchive(db, "manual"); err != nil {
			t.Fatalf("0.9.30 backup without bill_payment_requests rejected: %v", err)
		}
	})
	t.Run("0.9.31 must include table", func(t *testing.T) {
		version.Version = "0.9.31"
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		if err := db.Exec("DROP TABLE bill_payment_requests").Error; err != nil {
			t.Fatal(err)
		}
		if _, err := createFullBackupArchive(db, "manual"); err == nil || !strings.Contains(err.Error(), "bill_payment_requests") {
			t.Fatalf("0.9.31 backup without bill_payment_requests accepted: %v", err)
		}
	})
}

func TestFullBackupListDistinguishesManifestFromRecoverable(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	name, err := CreateFullBackup(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(fullBackupsDir(), name)
	tamperFullBackupArchiveEntry(t, archivePath, "attachments/ledger-1/2026/12/05/deposit.png")
	items, err := listFullBackups()
	if err != nil || len(items) != 1 {
		t.Fatalf("listFullBackups = %+v, %v", items, err)
	}
	item := items[0]
	if !item.ManifestValid || item.Valid || item.Recoverable || item.ValidationErr == "" {
		t.Fatalf("tampered archive validity = %+v", item)
	}
}

func TestVerifyFullBackupDatabaseOnlyToleratesMissingUpgradeTable(t *testing.T) {
	oldVersion := version.Version
	version.Version = "0.9.9"
	t.Cleanup(func() { version.Version = oldVersion })
	t.Run("missing table tolerated", func(t *testing.T) {
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		if err := db.Exec("DROP TABLE upgrade_records").Error; err != nil {
			t.Fatal(err)
		}
		if err := verifyFullBackupDatabase(config.C.DBPath, version.Version); err != nil {
			t.Fatalf("missing upgrade_records rejected: %v", err)
		}
	})
	t.Run("query error surfaced", func(t *testing.T) {
		db, _ := setupFullBackupTestEnv(t)
		seedFullBackupFixture(t, db)
		if err := db.Exec("DROP TABLE upgrade_records").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("CREATE TABLE upgrade_records (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatal(err)
		}
		if err := verifyFullBackupDatabase(config.C.DBPath, version.Version); err == nil {
			t.Fatal("malformed upgrade_records was swallowed")
		}
	})
}

func TestFullBackupUploadAcceptsZipAndRejectsBadFiles(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	name, err := CreateFullBackup(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(fullBackupsDir(), name)
	body, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(archivePath); err != nil {
		t.Fatal(err)
	}

	engine := gin.New()
	engine.POST("/api/rental/backups/full/upload", func(c *gin.Context) {
		c.Set("userID", uint(1))
		c.Set("username", "admin")
		handleUploadFullBackup(db)(c)
	})

	rec := uploadFullBackupRequest(t, engine, "我的 全盘备份.zip", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid upload status = %d, body = %s", rec.Code, rec.Body.String())
	}
	items, _ := listFullBackups()
	if len(items) != 1 || !items[0].Valid {
		t.Fatalf("valid upload not listed: %+v", items)
	}

	badCases := []struct {
		name     string
		filename string
		body     []byte
	}{
		{name: "wrong extension", filename: "backup.db", body: body},
		{name: "junk", filename: "junk.zip", body: []byte("not a zip")},
		{name: "traversal", filename: "traversal.zip", body: makeMaliciousFullBackupZip(t, "../evil.txt", nil)},
		{name: "symlink", filename: "symlink.zip", body: makeMaliciousFullBackupZip(t, "attachments/link", fullBackupZipSymlink())},
		{name: "encrypted", filename: "encrypted.zip", body: makeMaliciousFullBackupZip(t, "attachments/encrypted.txt", fullBackupZipEncrypted())},
		{name: "duplicate", filename: "duplicate.zip", body: makeDuplicateFullBackupZip(t)},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := uploadFullBackupRequest(t, engine, tc.filename, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
			}
			items, _ := listFullBackups()
			if len(items) != 1 {
				t.Fatalf("bad upload changed list: %+v", items)
			}
			assertNoFullBackupUploadTemp(t)
		})
	}
}

func TestFullBackupRetentionUsesBackupKeepCountAndProtectsPreRestore(t *testing.T) {
	db, dir := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	if err := sysconfig.UpdateConfig(db, "backup_keep_count", "1", 0); err != nil {
		t.Fatal(err)
	}
	preRestoreName, err := createFullBackupArchive(db, "pre_restore")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(fullBackupsDir(), preRestoreName), filepath.Join(fullBackupsDir(), "fullbackup_20260101_000000.zip")); err != nil {
		t.Fatal(err)
	}
	if _, err := createFullBackupArchive(db, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := createFullBackupArchive(db, "manual"); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(fullBackupsDir(), "fullbackup_20270101_000000.zip")
	if err := os.WriteFile(corrupt, []byte("corrupt-archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "backups", "backup_20260101_000000.db")
	exported := filepath.Join(dir, "exports", "export_20260101_000000.db")
	for _, path := range []string{legacy, exported} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pruneFullBackups(db); err != nil {
		t.Fatal(err)
	}
	items, _ := listFullBackups()
	if len(items) != 3 {
		t.Fatalf("full backups after prune = %+v, want newest manual + protected pre_restore + corrupt", items)
	}
	protected := false
	validCount := 0
	manualCount := 0
	corruptKept := false
	for _, item := range items {
		if item.Recoverable {
			validCount++
		}
		if item.Reason == "manual" {
			manualCount++
		}
		if item.Reason == "pre_restore" {
			protected = true
		}
		if item.Name == filepath.Base(corrupt) && !item.Recoverable {
			corruptKept = true
		}
	}
	if !protected || validCount != 2 || manualCount != 1 || !corruptKept {
		t.Fatalf("unexpected retention result: protected=%v valid=%d manual=%d corruptKept=%v items=%+v", protected, validCount, manualCount, corruptKept, items)
	}
	for _, path := range []string{legacy, exported} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("retention touched non-full backup %s: %v", path, err)
		}
	}
}

func TestFullBackupRejectsNewerUpgradeRecords(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	oldVersion := version.Version
	version.Version = "0.9.0"
	t.Cleanup(func() { version.Version = oldVersion })
	if err := db.Create(&database.UpgradeRecord{Version: "9.0.0", Name: "future"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := createFullBackupArchive(db, "manual"); err == nil {
		t.Fatal("expected downgrade check to reject newer upgrade_records")
	}
}

func TestFullBackupArchivePathValidation(t *testing.T) {
	for _, bad := range []string{
		"../evil.txt", "/etc/passwd", "attachments/../../evil", "attachments\\evil",
		"database/other.db", "other/file.txt", "attachments//file", "attachments/file\x00",
	} {
		if err := validateFullBackupArchivePath(bad); err == nil {
			t.Errorf("expected path %q to be rejected", bad)
		}
	}
	for _, good := range []string{
		"manifest.json", "database/rental.db", "attachments/ledger-1/a.png", "contracts/lease.pdf",
		"uploads/2026/avatar.png", "exports/export_20261205_000000.db",
	} {
		if err := validateFullBackupArchivePath(good); err != nil {
			t.Errorf("expected path %q to be allowed: %v", good, err)
		}
	}
}

func rewriteFullBackupArchive(t *testing.T, archivePath string, keep func(string) bool, mutate func(*fullBackupManifest)) {
	t.Helper()
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	temporary := archivePath + ".rewritten"
	out, err := os.Create(temporary)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(out)
	copyEntry := func(entry *zip.File) {
		t.Helper()
		header := entry.FileHeader
		target, err := writer.CreateHeader(&header)
		if err != nil {
			t.Fatal(err)
		}
		source, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		_, copyErr := io.Copy(target, source)
		closeErr := source.Close()
		if copyErr != nil {
			t.Fatal(copyErr)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
	}
	for _, entry := range reader.File {
		if entry.Name == fullBackupManifestPath {
			continue
		}
		if keep != nil && !keep(entry.Name) {
			continue
		}
		copyEntry(entry)
	}
	if mutate != nil {
		manifest, err := readFullBackupManifestFile(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		mutate(manifest)
		raw, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		entry, err := writer.Create(fullBackupManifestPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temporary, archivePath); err != nil {
		t.Fatal(err)
	}
}

func uploadFullBackupRequest(t *testing.T, engine http.Handler, filename string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/upload", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func makeMaliciousFullBackupZip(t *testing.T, entryName string, mutate func(*zip.FileHeader)) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	header := &zip.FileHeader{Name: entryName, Method: zip.Store}
	if mutate != nil {
		mutate(header)
	}
	entry, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = entry.Write([]byte("evil"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeDuplicateFullBackupZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for i := 0; i < 2; i++ {
		entry, err := writer.Create("attachments/same.txt")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = entry.Write([]byte("same"))
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func fullBackupZipSymlink() func(*zip.FileHeader) {
	return func(header *zip.FileHeader) {
		header.SetMode(os.ModeSymlink | 0o777)
	}
}

func fullBackupZipEncrypted() func(*zip.FileHeader) {
	return func(header *zip.FileHeader) {
		header.Flags |= 1
	}
}

func assertNoFullBackupUploadTemp(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(fullBackupsDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".upload-full-") {
			t.Fatalf("upload temp file left behind: %s", entry.Name())
		}
	}
}

func tamperFullBackupArchiveEntry(t *testing.T, archivePath, entryName string) {
	t.Helper()
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	temporary := archivePath + ".tampered"
	out, err := os.Create(temporary)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(out)
	for _, entry := range reader.File {
		header := entry.FileHeader
		target, err := writer.CreateHeader(&header)
		if err != nil {
			t.Fatal(err)
		}
		if entry.Name == entryName {
			if _, err := io.WriteString(target, "tampered"); err != nil {
				t.Fatal(err)
			}
			continue
		}
		source, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		_, copyErr := io.Copy(target, source)
		_ = source.Close()
		if copyErr != nil {
			t.Fatal(copyErr)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temporary, archivePath); err != nil {
		t.Fatal(err)
	}
}

func TestFullBackupManifestJSONShape(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(filepath.Join(fullBackupsDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, entry := range reader.File {
		if entry.Name != fullBackupManifestPath {
			continue
		}
		file, _ := entry.Open()
		var decoded map[string]interface{}
		decoder := json.NewDecoder(file)
		if err := decoder.Decode(&decoded); err != nil {
			t.Fatal(err)
		}
		_ = file.Close()
		if decoded["format"] != fullBackupFormat {
			t.Fatalf("manifest format = %v", decoded["format"])
		}
		return
	}
	t.Fatal("manifest.json missing")
}
