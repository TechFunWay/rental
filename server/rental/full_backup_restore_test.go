package rental

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"smallgo/server/auth"
	"smallgo/server/config"
	"smallgo/server/database"
	"smallgo/server/logger"
	ginserver "smallgo/server/server"
	"smallgo/server/sysconfig"
	"smallgo/server/version"
)

func TestFullBackupRestoreRoundTripAndPreSnapshot(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(fullBackupsDir(), name)

	if err := sysconfig.UpdateConfig(db, "site_title", "changed-before-restore", 0); err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(attachmentsDir(), "ledger-1", "2026", "12", "05", "deposit.png")
	contract := filepath.Join(contractsDir(), "ledger-1", "2026", "12", "05", "lease.pdf")
	upload := filepath.Join(fullBackupUploadsDir(), "2026", "12", "05", "avatar.png")
	exported := filepath.Join(fullBackupExportsDir(), "export_20261205_000000.db")
	if err := os.WriteFile(attachment, []byte("changed-photo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(contract, []byte("changed-contract"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(upload, []byte("changed-upload"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exported, []byte("changed-export"), 0o600); err != nil {
		t.Fatal(err)
	}

	staging, err := prepareFullBackupRestore(source)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/"+name+"/restore", nil)
	c.Set("userID", uint(1))
	c.Set("username", "admin")
	preBackup, err := executeFullBackupRestore(c, db, staging, name)
	if err != nil {
		t.Fatalf("executeFullBackupRestore: %v", err)
	}
	resetFullBackupMaintenanceForTest()

	restored, err := database.InitDB(config.C.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.CloseDB(restored)
	title, err := sysconfig.GetConfig(restored, "site_title", 0)
	if err != nil || title != "full-backup-original" {
		t.Fatalf("restored site_title = %q, %v", title, err)
	}
	if got, err := os.ReadFile(attachment); err != nil || string(got) != "deposit-photo-bytes" {
		t.Fatalf("restored attachment = %q, %v", got, err)
	}
	if got, err := os.ReadFile(contract); err != nil || string(got) != "%PDF-1.4 contract bytes" {
		t.Fatalf("restored contract = %q, %v", got, err)
	}
	if got, err := os.ReadFile(upload); err != nil || string(got) != "uploaded-file-bytes" {
		t.Fatalf("restored upload = %q, %v", got, err)
	}
	if got, err := os.ReadFile(exported); err != nil || string(got) != "exported-db-bytes" {
		t.Fatalf("restored export = %q, %v", got, err)
	}

	items, err := listFullBackups()
	if err != nil {
		t.Fatal(err)
	}
	foundPre := false
	for _, item := range items {
		if item.Name == preBackup && item.Reason == "pre_restore" && item.Valid {
			foundPre = true
		}
	}
	if !foundPre {
		t.Fatalf("pre-restore snapshot missing: %+v", items)
	}
	if _, err := verifyFullBackupArchive(filepath.Join(fullBackupsDir(), preBackup)); err != nil {
		t.Fatalf("pre-restore snapshot invalid: %v", err)
	}
}

func TestFullBackupRestoreV1ArchiveCompatibility(t *testing.T) {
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
		manifest.FormatVersion = 1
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
		missing := manifest.MissingFiles[:0]
		for _, item := range manifest.MissingFiles {
			if item.Tree == fullBackupAttachmentsPath || item.Tree == fullBackupContractsPath {
				missing = append(missing, item)
			}
		}
		manifest.MissingFiles = missing
	})
	manifest, err := verifyFullBackupArchive(archivePath)
	if err != nil {
		t.Fatalf("verify v1 archive: %v", err)
	}
	if manifest.FormatVersion != 1 || len(manifest.Trees) != 2 {
		t.Fatalf("v1 manifest = %+v", manifest)
	}

	for _, path := range []string{
		filepath.Join(fullBackupUploadsDir(), "after-backup.png"),
		filepath.Join(fullBackupExportsDir(), "export_20261206_000000.db"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("new-tree-data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	staging, err := prepareFullBackupRestore(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	defer resetFullBackupMaintenanceForTest()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/"+name+"/restore", nil)
	c.Set("userID", uint(1))
	c.Set("username", "admin")
	if _, err := executeFullBackupRestore(c, db, staging, name); err != nil {
		t.Fatalf("restore v1 archive: %v", err)
	}
	resetFullBackupMaintenanceForTest()
	for _, dir := range []string{fullBackupUploadsDir(), fullBackupExportsDir()} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("v1 restore should install empty %s tree, got %+v", filepath.Base(dir), entries)
		}
	}
	if got, err := os.ReadFile(filepath.Join(attachmentsDir(), "ledger-1", "2026", "12", "05", "deposit.png")); err != nil || string(got) != "deposit-photo-bytes" {
		t.Fatalf("v1 restored attachment = %q, %v", got, err)
	}
}

func TestFullBackupV2RestoresMissingOptionalTreesAsEmpty(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	if err := os.RemoveAll(fullBackupUploadsDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(fullBackupExportsDir()); err != nil {
		t.Fatal(err)
	}
	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(fullBackupsDir(), name)
	manifest, err := verifyFullBackupArchive(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, treeName := range []string{fullBackupUploadsPath, fullBackupExportsPath} {
		found := false
		for _, tree := range manifest.Trees {
			if tree.Name == treeName {
				found = true
				if tree.FileCount != 0 || tree.TotalBytes != 0 {
					t.Fatalf("missing optional tree %s stats = %+v", treeName, tree)
				}
			}
		}
		if !found {
			t.Fatalf("manifest missing optional tree %s: %+v", treeName, manifest.Trees)
		}
	}
	for _, path := range []string{
		filepath.Join(fullBackupUploadsDir(), "later.png"),
		filepath.Join(fullBackupExportsDir(), "export_20261206_000000.db"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("later-data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	staging, err := prepareFullBackupRestore(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	defer resetFullBackupMaintenanceForTest()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/"+name+"/restore", nil)
	c.Set("userID", uint(1))
	c.Set("username", "admin")
	if _, err := executeFullBackupRestore(c, db, staging, name); err != nil {
		t.Fatalf("restore v2 archive with missing optional trees: %v", err)
	}
	resetFullBackupMaintenanceForTest()
	for _, dir := range []string{fullBackupUploadsDir(), fullBackupExportsDir()} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Fatalf("restored optional tree %s = %+v, %v", filepath.Base(dir), entries, err)
		}
	}
}

func TestFullBackupRestorePreservesCustomOrderPaymentIdempotency(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	var admin database.User
	if err := db.Where("username = ?", "backup-admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	var ledger Ledger
	if err := db.Where("owner_user_id = ?", admin.ID).First(&ledger).Error; err != nil {
		t.Fatal(err)
	}
	var room Room
	if err := db.Where("org_id = ?", ledger.ID).First(&room).Error; err != nil {
		t.Fatal(err)
	}
	perms, err := marshalPerms(fullPerms())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&LedgerMember{
		LedgerID: ledger.ID, UserID: admin.ID, Role: MemberRoleOwner,
		Status: MemberStatusActive, Perms: perms,
	}).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{
		UserID: admin.ID, LedgerID: ledger.ID, RoomID: room.ID,
		Period: "2026-12", RoomNo: room.RoomNo, CalculationMode: calculationModeManual,
		TotalAmount: 100, Payable: 100, PaidAmount: 20, Status: billStatusPartial,
		Remark: customOrderRemark("恢复测试", ""),
	}
	if err := db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&Payment{
		UserID: admin.ID, LedgerID: ledger.ID, BillID: bill.ID,
		Amount: 20, PaidAt: time.Now(), Items: "[]", Note: "恢复前收款",
	}).Error; err != nil {
		t.Fatal(err)
	}
	payReq := customOrderPayRequest{RequestID: "restore-pay", Amount: 20, Note: "恢复前收款"}
	payloadHash, err := customOrderPaymentPayloadHash(&payReq)
	if err != nil {
		t.Fatal(err)
	}
	request := CustomOrderPaymentRequest{
		UserID: admin.ID, LedgerID: ledger.ID, BillID: bill.ID,
		RequestID: payReq.RequestID, PayloadHash: payloadHash,
	}
	if err := db.Create(&request).Error; err != nil {
		t.Fatal(err)
	}

	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	staging, err := prepareFullBackupRestore(filepath.Join(fullBackupsDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	defer resetFullBackupMaintenanceForTest()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/"+name+"/restore", nil)
	c.Set("userID", admin.ID)
	c.Set("username", admin.Username)
	if _, err := executeFullBackupRestore(c, db, staging, name); err != nil {
		t.Fatalf("executeFullBackupRestore: %v", err)
	}
	resetFullBackupMaintenanceForTest()

	restored, err := database.InitDB(config.C.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.CloseDB(restored)
	var got CustomOrderPaymentRequest
	if err := restored.Where("user_id = ? AND org_id = ? AND bill_id = ? AND request_id = ?",
		admin.ID, ledger.ID, bill.ID, payReq.RequestID).First(&got).Error; err != nil {
		t.Fatalf("restored idempotency record missing: %v", err)
	}
	if got.PayloadHash != payloadHash {
		t.Fatalf("restored payload hash = %q, want %q", got.PayloadHash, payloadHash)
	}
	var paymentCount int64
	if err := restored.Model(&Payment{}).Where("bill_id = ? AND org_id = ?", bill.ID, ledger.ID).
		Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 1 {
		t.Fatalf("restored payment count = %d, want 1", paymentCount)
	}

	// 恢复后走真实专用收款入口重放同一请求，幂等键必须仍能被命中。
	secret, err := sysconfig.GetConfig(restored, "jwt_secret", 0)
	if err != nil || secret == "" {
		t.Fatalf("restored jwt secret: %v", err)
	}
	token, err := auth.GenerateToken(admin.ID, admin.Username, admin.Role, admin.AuthVersion, secret)
	if err != nil {
		t.Fatal(err)
	}
	router := ginserver.NewRouter(config.Config{CORSOrigin: "*", RateLimit: 0}, restored, secret)
	w := doJSON(router, http.MethodPost,
		fmt.Sprintf("%s?ledger_id=%d", customOrderPayPath(bill.ID), ledger.ID), token,
		map[string]interface{}{"amount": 20, "note": "恢复前收款", "request_id": "restore-pay"})
	if w.Code != http.StatusOK {
		t.Fatalf("replay payment after restore: %d %s", w.Code, w.Body.String())
	}
	var replayedBill Bill
	if err := restored.First(&replayedBill, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(replayedBill.PaidAmount, 20) {
		t.Fatalf("paid amount after restored replay = %v, want 20", replayedBill.PaidAmount)
	}
	if err := restored.Model(&Payment{}).Where("bill_id = ? AND org_id = ?", bill.ID, ledger.ID).
		Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 1 {
		t.Fatalf("payment count after restored replay = %d, want 1", paymentCount)
	}
}

func TestFullBackupRestorePreservesBillPaymentIdempotency(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	var admin database.User
	if err := db.Where("username = ?", "backup-admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	var ledger Ledger
	if err := db.Where("owner_user_id = ?", admin.ID).First(&ledger).Error; err != nil {
		t.Fatal(err)
	}
	var room Room
	if err := db.Where("org_id = ?", ledger.ID).First(&room).Error; err != nil {
		t.Fatal(err)
	}
	perms, err := marshalPerms(fullPerms())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&LedgerMember{
		LedgerID: ledger.ID, UserID: admin.ID, Role: MemberRoleOwner,
		Status: MemberStatusActive, Perms: perms,
	}).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{
		UserID: admin.ID, LedgerID: ledger.ID, RoomID: room.ID,
		Period: "2026-12", RoomNo: room.RoomNo, CalculationMode: calculationModeManual,
		TotalAmount: 100, Payable: 100, PaidAmount: 20, Status: billStatusPartial,
	}
	if err := db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&Payment{
		UserID: admin.ID, LedgerID: ledger.ID, BillID: bill.ID,
		Amount: 20, PaidAt: time.Now(), Items: "[]", Note: "恢复前收款",
	}).Error; err != nil {
		t.Fatal(err)
	}
	payReq := billPayRequest{RequestID: "restore-bill-pay", Amount: 20, Note: "恢复前收款"}
	payloadHash, err := billPaymentPayloadHash(&payReq)
	if err != nil {
		t.Fatal(err)
	}
	request := BillPaymentRequest{
		UserID: admin.ID, LedgerID: ledger.ID, BillID: bill.ID,
		RequestID: payReq.RequestID, PayloadHash: payloadHash,
	}
	if err := db.Create(&request).Error; err != nil {
		t.Fatal(err)
	}

	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	staging, err := prepareFullBackupRestore(filepath.Join(fullBackupsDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	defer resetFullBackupMaintenanceForTest()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/"+name+"/restore", nil)
	c.Set("userID", admin.ID)
	c.Set("username", admin.Username)
	if _, err := executeFullBackupRestore(c, db, staging, name); err != nil {
		t.Fatalf("executeFullBackupRestore: %v", err)
	}
	resetFullBackupMaintenanceForTest()

	restored, err := database.InitDB(config.C.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.CloseDB(restored)
	var got BillPaymentRequest
	if err := restored.Where("user_id = ? AND org_id = ? AND bill_id = ? AND request_id = ?",
		admin.ID, ledger.ID, bill.ID, payReq.RequestID).First(&got).Error; err != nil {
		t.Fatalf("restored idempotency record missing: %v", err)
	}
	if got.PayloadHash != payloadHash {
		t.Fatalf("restored payload hash = %q, want %q", got.PayloadHash, payloadHash)
	}
	var paymentCount int64
	if err := restored.Model(&Payment{}).Where("bill_id = ? AND org_id = ?", bill.ID, ledger.ID).
		Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 1 {
		t.Fatalf("restored payment count = %d, want 1", paymentCount)
	}

	secret, err := sysconfig.GetConfig(restored, "jwt_secret", 0)
	if err != nil || secret == "" {
		t.Fatalf("restored jwt secret: %v", err)
	}
	token, err := auth.GenerateToken(admin.ID, admin.Username, admin.Role, admin.AuthVersion, secret)
	if err != nil {
		t.Fatal(err)
	}
	router := ginserver.NewRouter(config.Config{CORSOrigin: "*", RateLimit: 0}, restored, secret)
	w := doJSON(router, http.MethodPost,
		fmt.Sprintf("/api/rental/bills/%d/pay?ledger_id=%d", bill.ID, ledger.ID), token,
		map[string]interface{}{"amount": 20, "note": "恢复前收款", "request_id": "restore-bill-pay"})
	if w.Code != http.StatusOK {
		t.Fatalf("replay payment after restore: %d %s", w.Code, w.Body.String())
	}
	var replayedBill Bill
	if err := restored.First(&replayedBill, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(replayedBill.PaidAmount, 20) {
		t.Fatalf("paid amount after restored replay = %v, want 20", replayedBill.PaidAmount)
	}
	if err := restored.Model(&Payment{}).Where("bill_id = ? AND org_id = ?", bill.ID, ledger.ID).
		Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 1 {
		t.Fatalf("payment count after restored replay = %d, want 1", paymentCount)
	}
}

func TestFullBackupRestoreAllowsManifestDeclaredMissingContract(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	contract := filepath.Join(contractsDir(), "ledger-1", "2026", "12", "05", "lease.pdf")
	if err := os.Remove(contract); err != nil {
		t.Fatal(err)
	}
	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(fullBackupsDir(), name)
	manifest, err := verifyFullBackupArchive(source)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.MissingFiles) != 1 || manifest.MissingFiles[0].Tree != fullBackupContractsPath {
		t.Fatalf("missing manifest = %+v", manifest.MissingFiles)
	}
	if err := os.MkdirAll(filepath.Dir(contract), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(contract, []byte("changed-after-backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	staging, err := prepareFullBackupRestore(source)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	defer resetFullBackupMaintenanceForTest()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/"+name+"/restore", nil)
	c.Set("userID", uint(1))
	c.Set("username", "admin")
	if _, err := executeFullBackupRestore(c, db, staging, name); err != nil {
		t.Fatalf("restore backup with declared missing contract: %v", err)
	}
	resetFullBackupMaintenanceForTest()
	if _, err := os.Stat(contract); !os.IsNotExist(err) {
		t.Fatalf("declared missing contract should remain absent, stat err=%v", err)
	}
	restored, err := database.InitDB(config.C.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.CloseDB(restored)
	var count int64
	if err := restored.Model(&Contract{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("restored contract rows = %d, err=%v", count, err)
	}
}

func TestFullBackupRestore0912DatabaseWithoutTenantFeeItems(t *testing.T) {
	oldVersion := version.Version
	version.Version = "0.9.12"
	t.Cleanup(func() { version.Version = oldVersion })

	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	if err := db.Exec("DROP TABLE tenant_fee_items").Error; err != nil {
		t.Fatal(err)
	}
	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatalf("create 0.9.12 backup: %v", err)
	}
	source := filepath.Join(fullBackupsDir(), name)
	if _, err := verifyFullBackupArchive(source); err != nil {
		t.Fatalf("verify 0.9.12 backup: %v", err)
	}
	staging, err := prepareFullBackupRestore(source)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	defer resetFullBackupMaintenanceForTest()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/"+name+"/restore", nil)
	c.Set("userID", uint(1))
	c.Set("username", "admin")
	if _, err := executeFullBackupRestore(c, db, staging, name); err != nil {
		t.Fatalf("restore 0.9.12 backup: %v", err)
	}
	resetFullBackupMaintenanceForTest()

	restored, err := database.InitDB(config.C.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.CloseDB(restored)
	if err := database.AutoMigrate(restored); err != nil {
		t.Fatalf("AutoMigrate restored 0.9.12 database: %v", err)
	}
	var tables int64
	if err := restored.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='tenant_fee_items'").Scan(&tables).Error; err != nil {
		t.Fatal(err)
	}
	if tables != 1 {
		t.Fatal("tenant_fee_items was not recreated after restoring a 0.9.12 backup")
	}
}

func TestFullBackupSwapFailureRollsBackOldDatabaseAndDirectories(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	if err := database.CloseDB(db); err != nil {
		t.Fatal(err)
	}
	originalDB, err := os.ReadFile(config.C.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(attachmentsDir(), "ledger-1", "2026", "12", "05", "deposit.png")
	contract := filepath.Join(contractsDir(), "ledger-1", "2026", "12", "05", "lease.pdf")
	upload := filepath.Join(fullBackupUploadsDir(), "2026", "12", "05", "avatar.png")
	exported := filepath.Join(fullBackupExportsDir(), "export_20261205_000000.db")
	originalAttachment, _ := os.ReadFile(attachment)
	originalContract, _ := os.ReadFile(contract)
	originalUpload, _ := os.ReadFile(upload)
	originalExport, _ := os.ReadFile(exported)

	staging, err := os.MkdirTemp(config.C.DataDir, ".fullbackup-restore-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	newDB := filepath.Join(staging, "database", "rental.db")
	newAttachment := filepath.Join(staging, "attachments", "new.png")
	newContract := filepath.Join(staging, "contracts", "new.pdf")
	newUpload := filepath.Join(staging, "uploads", "new.png")
	newExport := filepath.Join(staging, "exports", "new.db")
	for path, content := range map[string][]byte{
		newDB:         []byte("new-db"),
		newAttachment: []byte("new-attachment"),
		newContract:   []byte("new-contract"),
		newUpload:     []byte("new-upload"),
		newExport:     []byte("new-export"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	oldRename := fullBackupRename
	fullBackupRename = func(oldPath, newPath string) error {
		if strings.HasSuffix(oldPath, string(os.PathSeparator)+"attachments") && newPath == attachmentsDir() {
			return fmt.Errorf("injected install failure")
		}
		return os.Rename(oldPath, newPath)
	}
	defer func() { fullBackupRename = oldRename }()

	if err := swapFullBackupTargets(staging); err == nil {
		t.Fatal("expected injected swap failure")
	}
	if got, err := os.ReadFile(config.C.DBPath); err != nil || !bytes.Equal(got, originalDB) {
		t.Fatalf("database was not rolled back: %v", err)
	}
	if got, err := os.ReadFile(attachment); err != nil || !bytes.Equal(got, originalAttachment) {
		t.Fatalf("attachment was not rolled back: %q, %v", got, err)
	}
	if got, err := os.ReadFile(contract); err != nil || !bytes.Equal(got, originalContract) {
		t.Fatalf("contract was not rolled back: %q, %v", got, err)
	}
	if got, err := os.ReadFile(upload); err != nil || !bytes.Equal(got, originalUpload) {
		t.Fatalf("upload was not rolled back: %q, %v", got, err)
	}
	if got, err := os.ReadFile(exported); err != nil || !bytes.Equal(got, originalExport) {
		t.Fatalf("export was not rolled back: %q, %v", got, err)
	}
}

func TestFullBackupSwapRejectsOverlappingTargets(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	staging, err := os.MkdirTemp(config.C.DataDir, ".fullbackup-restore-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	config.C.UploadDir = config.C.DataDir
	if err := swapFullBackupTargets(staging); err == nil || !strings.Contains(err.Error(), "重叠") {
		t.Fatalf("overlapping restore targets error = %v, want overlap rejection", err)
	}
}

func TestFullBackupRollbackFailureIsAggregatedAndKeepsMaintenanceLocked(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(fullBackupsDir(), name)
	staging, err := prepareFullBackupRestore(source)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	defer resetFullBackupMaintenanceForTest()

	oldRename := fullBackupRename
	fullBackupRename = func(oldPath, newPath string) error {
		if oldPath == filepath.Join(staging, fullBackupAttachmentsPath) && newPath == attachmentsDir() {
			return fmt.Errorf("injected install failure")
		}
		if strings.Contains(oldPath, ".restore-old-") && newPath == attachmentsDir() {
			return fmt.Errorf("injected rollback failure")
		}
		return os.Rename(oldPath, newPath)
	}
	defer func() { fullBackupRename = oldRename }()

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/"+name+"/restore", nil)
	c.Set("userID", uint(1))
	c.Set("username", "admin")
	_, err = executeFullBackupRestore(c, db, staging, source)
	if err == nil {
		t.Fatal("expected rollback failure")
	}
	var rollbackErr *fullBackupRollbackError
	if !errors.As(err, &rollbackErr) {
		t.Fatalf("rollback error type = %T, %v", err, err)
	}
	if !strings.Contains(err.Error(), "未完整回滚") || !strings.Contains(err.Error(), ".restore-old-") {
		t.Fatalf("rollback error lacks scene path: %v", err)
	}
	if !fullBackupMaintenanceLocked.Load() || !fullBackupRestoring.Load() {
		t.Fatal("maintenance gate was released after incomplete rollback")
	}
	raw, readErr := os.ReadFile(fullBackupRestoreJournalPath())
	if readErr != nil {
		t.Fatalf("read rollback journal: %v", readErr)
	}
	var journal fullBackupRestoreJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		t.Fatal(err)
	}
	if journal.Phase != fullBackupRestorePhaseRollbackFailed {
		t.Fatalf("journal phase = %q, want %q", journal.Phase, fullBackupRestorePhaseRollbackFailed)
	}
	if _, err := os.Stat(fullBackupRestoreBlockedPath()); err != nil {
		t.Fatalf("rollback failure did not persist block marker: %v", err)
	}
	if err := RecoverInterruptedFullBackupRestore(); err == nil || !strings.Contains(err.Error(), "阻断标记") {
		t.Fatalf("startup after rollback failure should stay blocked: %v", err)
	}
	if _, err := os.Stat(fullBackupRestoreBlockedPath()); err != nil {
		t.Fatalf("startup removed persistent block marker: %v", err)
	}
}

func TestFullBackupMaintenanceMiddlewareBlocksNewRequests(t *testing.T) {
	fullBackupRestoring.Store(true)
	defer resetFullBackupMaintenanceForTest()
	engine := gin.New()
	engine.Use(FullBackupMaintenanceMiddleware())
	engine.GET("/api/health", func(c *gin.Context) { c.Status(http.StatusOK) })
	engine.GET("/api/other", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	engine.POST("/api/rental/backups/full/test/restore", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{method: http.MethodGet, path: "/api/health", want: http.StatusOK},
		{method: http.MethodGet, path: "/api/other", want: http.StatusServiceUnavailable},
		{method: http.MethodPost, path: "/api/rental/backups/full/test/restore", want: http.StatusNoContent},
	} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("%s %s status = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}

func TestFullBackupMaintenanceFreezeBlocksBusinessWrites(t *testing.T) {
	resetFullBackupMaintenanceForTest()
	defer resetFullBackupMaintenanceForTest()
	engine := gin.New()
	engine.Use(FullBackupMaintenanceMiddleware())
	engine.POST("/api/other", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	fullBackupWriteGate.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			fullBackupWriteGate.Unlock()
		}
	}()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/other", nil))
		done <- rec
	}()
	select {
	case <-done:
		t.Fatal("business write was not frozen")
	case <-time.After(50 * time.Millisecond):
	}
	fullBackupWriteGate.Unlock()
	unlocked = true
	select {
	case rec := <-done:
		if rec.Code != http.StatusNoContent {
			t.Fatalf("write after unfreeze status = %d", rec.Code)
		}
	case <-time.After(time.Second):
		t.Fatal("business write did not resume after unfreeze")
	}
}

func TestFullBackupRestoreWritesExternalLifecycleLog(t *testing.T) {
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	name, err := createFullBackupArchive(db, "manual")
	if err != nil {
		t.Fatal(err)
	}
	logDir := t.TempDir()
	if err := logger.Init(logDir, 0, false); err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	exited := make(chan struct{})
	oldExit := fullBackupExitHook
	fullBackupExitHook = func() { close(exited) }
	defer func() { fullBackupExitHook = oldExit }()

	engine := gin.New()
	engine.POST("/api/rental/backups/full/:name/restore", func(c *gin.Context) {
		c.Set("userID", uint(1))
		c.Set("username", "admin")
		handleRestoreFullBackup(db)(c)
	})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/"+name+"/restore", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("restore status = %d, body=%s", rec.Code, rec.Body.String())
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("restore did not request process exit")
	}
	resetFullBackupMaintenanceForTest()
	auditText := readFullBackupAuditLog(t, logDir)
	for _, want := range []string{"event=restore_started", "event=restore_succeeded", "operator=1(admin)", "source_archive=", "pre_snapshot=fullbackup_"} {
		if !strings.Contains(auditText, want) {
			t.Fatalf("audit log missing %q: %s", want, auditText)
		}
	}
}

func TestFullBackupRestoreFailureWritesExternalLifecycleLog(t *testing.T) {
	_, _ = setupFullBackupTestEnv(t)
	if err := os.WriteFile(filepath.Join(fullBackupsDir(), "fullbackup_20260101_000000.zip"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	logDir := t.TempDir()
	if err := logger.Init(logDir, 0, false); err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	engine := gin.New()
	engine.POST("/api/rental/backups/full/:name/restore", func(c *gin.Context) {
		c.Set("userID", uint(1))
		c.Set("username", "admin")
		handleRestoreFullBackup(nil)(c)
	})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/rental/backups/full/fullbackup_20260101_000000.zip/restore", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid restore status = %d", rec.Code)
	}
	auditText := readFullBackupAuditLog(t, logDir)
	for _, want := range []string{"event=restore_started", "event=restore_failed", "operator=1(admin)", "source_archive=", "pre_snapshot=none"} {
		if !strings.Contains(auditText, want) {
			t.Fatalf("audit log missing %q: %s", want, auditText)
		}
	}
}

func readFullBackupAuditLog(t *testing.T, logDir string) string {
	t.Helper()
	var text strings.Builder
	err := filepath.WalkDir(logDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "audit_") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text.Write(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return text.String()
}
