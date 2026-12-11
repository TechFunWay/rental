package rental

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
)

func setDeleteTestStorage(t *testing.T) {
	t.Helper()
	oldAttachments := attachmentsDirOverride
	oldContracts := contractsDirOverride
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	contractsDirOverride = filepath.Join(t.TempDir(), "contracts")
	t.Cleanup(func() {
		attachmentsDirOverride = oldAttachments
		contractsDirOverride = oldContracts
	})
}

func writeDeleteTestFile(t *testing.T, abs string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte("evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func countDeleteRows(t *testing.T, db *gorm.DB, model interface{}, query string, args ...interface{}) int64 {
	t.Helper()
	var count int64
	q := db.Model(model)
	if query != "" {
		q = q.Where(query, args...)
	}
	if err := q.Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func injectDeleteFailure(t *testing.T, env *testEnv, table string) func() {
	t.Helper()
	name := "test:fail-delete:" + table
	if err := env.db.Callback().Delete().Before("gorm:delete").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == table {
			tx.AddError(errors.New("injected delete failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	return func() { env.db.Callback().Delete().Remove(name) }
}

func TestDeleteTransactionRollbackPreservesFilesAndOutbox(t *testing.T) {
	for _, tc := range []struct {
		name      string
		room      bool
		itemPhoto bool
		failTable string
	}{
		{name: "tenant attachment delete fails", failTable: "tenant_attachments"},
		{name: "room photo delete fails", room: true, failTable: "room_photos"},
		{name: "room item photo hook fails", room: true, itemPhoto: true, failTable: "room_item_photos"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupEnv(t)
			setDeleteTestStorage(t)
			roomID := env.seedRoom("DEL-ROLLBACK", 1000, 0)
			tenantID := env.seedTenant(roomID, "回滚租户")
			base := fmt.Sprintf("/api/rental/tenants/%d/attachments", tenantID)
			if w := uploadAttachment(t, env, base, "files", "evidence.png", pngBytes(t)); w.Code != http.StatusOK {
				t.Fatalf("upload attachment: %d %s", w.Code, w.Body.String())
			}
			var attachment TenantAttachment
			if err := env.db.Where("tenant_id = ?", tenantID).First(&attachment).Error; err != nil {
				t.Fatal(err)
			}
			attachmentAbs, ok := attachmentResolve(attachment.LedgerID, attachment.FilePath)
			if !ok {
				t.Fatal("resolve attachment")
			}

			targetPath := fmt.Sprintf("/api/rental/tenants/%d", tenantID)
			var roomPhotoAbs string
			if tc.room {
				if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout", tenantID), map[string]interface{}{}); w.Code != http.StatusOK {
					t.Fatalf("checkout: %d %s", w.Code, w.Body.String())
				}
				if w := uploadRoomPhotos(t, env, env.token, fmt.Sprintf("/api/rental/rooms/%d/photos", roomID), map[string][]byte{"room.png": pngBytes(t)}); w.Code != http.StatusOK {
					t.Fatalf("upload room photo: %d %s", w.Code, w.Body.String())
				}
				var roomPhoto RoomPhoto
				if err := env.db.Where("room_id = ?", roomID).First(&roomPhoto).Error; err != nil {
					t.Fatal(err)
				}
				roomPhotoAbs, ok = attachmentResolve(roomPhoto.LedgerID, roomPhoto.FilePath)
				if !ok {
					t.Fatal("resolve room photo")
				}
				targetPath = fmt.Sprintf("/api/rental/rooms/%d", roomID)
			}
			var itemPhoto RoomItemPhoto
			var itemPhotoAbs string
			if tc.itemPhoto {
				item := RoomItem{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Name: "回滚物品", Quantity: 1}
				if err := env.db.Create(&item).Error; err != nil {
					t.Fatal(err)
				}
				rel := attachmentLedgerRel(env.personalLedger, time.Now(), "item.png")
				itemPhotoAbs = attachmentAbsPath(rel)
				writeDeleteTestFile(t, itemPhotoAbs)
				itemPhoto = RoomItemPhoto{UserID: env.adminID, LedgerID: env.personalLedger, RoomItemID: item.ID,
					FileName: "item.png", FilePath: rel, MimeType: "image/png"}
				if err := env.db.Create(&itemPhoto).Error; err != nil {
					t.Fatal(err)
				}
			}

			restore := injectDeleteFailure(t, env, tc.failTable)
			w := env.do(http.MethodDelete, targetPath, nil)
			restore()
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("delete = %d %s, want 500", w.Code, w.Body.String())
			}
			if countDeleteRows(t, env.db, &Tenant{}, "id = ?", tenantID) != 1 {
				t.Fatal("tenant row was not rolled back")
			}
			if countDeleteRows(t, env.db, &TenantAttachment{}, "id = ?", attachment.ID) != 1 {
				t.Fatal("attachment row was not rolled back")
			}
			if countDeleteRows(t, env.db, &FileCleanupOutbox{}, "") != 0 {
				t.Fatal("outbox rows were not rolled back")
			}
			if !fileExists(attachmentAbs) {
				t.Fatal("attachment file was removed before transaction commit")
			}
			if tc.room {
				if countDeleteRows(t, env.db, &Room{}, "id = ?", roomID) != 1 {
					t.Fatal("room row was not rolled back")
				}
				if countDeleteRows(t, env.db, &RoomPhoto{}, "room_id = ?", roomID) != 1 {
					t.Fatal("room photo row was not rolled back")
				}
				if !fileExists(roomPhotoAbs) {
					t.Fatal("room photo file was removed before transaction commit")
				}
				if tc.itemPhoto {
					if countDeleteRows(t, env.db, &RoomItemPhoto{}, "id = ?", itemPhoto.ID) != 1 {
						t.Fatal("room item photo row was not rolled back")
					}
					if !fileExists(itemPhotoAbs) {
						t.Fatal("room item photo file was removed before transaction commit")
					}
				}
			}
		})
	}
}

func TestDeleteFileFailureKeepsJournalAndRetries(t *testing.T) {
	env := setupEnv(t)
	setDeleteTestStorage(t)
	roomID := env.seedRoom("DEL-RETRY", 1000, 0)
	tenantID := env.seedTenant(roomID, "重试租户")
	if w := uploadAttachment(t, env, fmt.Sprintf("/api/rental/tenants/%d/attachments", tenantID), "files", "evidence.png", pngBytes(t)); w.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	var attachment TenantAttachment
	if err := env.db.Where("tenant_id = ?", tenantID).First(&attachment).Error; err != nil {
		t.Fatal(err)
	}
	abs, ok := attachmentResolve(attachment.LedgerID, attachment.FilePath)
	if !ok {
		t.Fatal("resolve attachment")
	}
	if err := os.Remove(abs); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		t.Fatal(err)
	}
	writeDeleteTestFile(t, filepath.Join(abs, "child"))

	w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", tenantID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete = %d %s, want 200", w.Code, w.Body.String())
	}
	if countDeleteRows(t, env.db, &Tenant{}, "id = ?", tenantID) != 0 {
		t.Fatal("tenant row should be deleted")
	}
	if countDeleteRows(t, env.db, &TenantAttachment{}, "id = ?", attachment.ID) != 0 {
		t.Fatal("attachment row should be deleted")
	}
	if countDeleteRows(t, env.db, &FileCleanupOutbox{}, "") != 1 {
		t.Fatal("failed file cleanup must remain in outbox")
	}
	var job FileCleanupOutbox
	if err := env.db.First(&job).Error; err != nil {
		t.Fatal(err)
	}
	if job.Attempts != 1 || job.LastError == "" || !job.NextAttemptAt.After(time.Now()) {
		t.Fatalf("unexpected retry state: %+v", job)
	}

	if err := os.RemoveAll(abs); err != nil {
		t.Fatal(err)
	}
	writeDeleteTestFile(t, abs)
	cleaned, err := processFileCleanupOutbox(env.db, job.NextAttemptAt)
	if err != nil {
		t.Fatal(err)
	}
	if cleaned != 1 {
		t.Fatalf("cleaned = %d, want 1", cleaned)
	}
	if countDeleteRows(t, env.db, &FileCleanupOutbox{}, "") != 0 {
		t.Fatal("outbox should be empty after successful retry")
	}
	if fileExists(abs) {
		t.Fatal("file should be removed by retry")
	}
}

func TestDeleteProtectsPaidBillsAndDepositEvidence(t *testing.T) {
	t.Run("paid bill blocks tenant delete", func(t *testing.T) {
		env := setupEnv(t)
		roomID := env.seedRoom("DEL-PAID", 1000, 0)
		tenantID := env.seedTenant(roomID, "已收款租户")
		bill := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, TenantID: tenantID,
			Period: "2026-01", RoomNo: "DEL-PAID", TenantName: "已收款租户", TotalAmount: 100, PaidAmount: 100, Status: billStatusPaid}
		if err := env.db.Create(&bill).Error; err != nil {
			t.Fatal(err)
		}
		w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", tenantID), nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "已收款") {
			t.Fatalf("delete = %d %s, want paid protection", w.Code, w.Body.String())
		}
		if countDeleteRows(t, env.db, &Tenant{}, "id = ?", tenantID) != 1 || countDeleteRows(t, env.db, &Bill{}, "id = ?", bill.ID) != 1 {
			t.Fatal("protected rows must remain")
		}
	})

	t.Run("payment row blocks even when paid amount is zero", func(t *testing.T) {
		env := setupEnv(t)
		roomID := env.seedRoom("DEL-PAYMENT", 1000, 0)
		tenantID := env.seedTenant(roomID, "流水租户")
		bill := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, TenantID: tenantID,
			Period: "2026-01", RoomNo: "DEL-PAYMENT", TenantName: "流水租户", TotalAmount: 100, Status: billStatusUnpaid}
		if err := env.db.Create(&bill).Error; err != nil {
			t.Fatal(err)
		}
		if err := env.db.Create(&Payment{UserID: env.adminID, LedgerID: env.personalLedger, BillID: bill.ID,
			PaidAt: time.Now(), Amount: 50, Items: "[]"}).Error; err != nil {
			t.Fatal(err)
		}
		w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", tenantID), nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "收款流水") {
			t.Fatalf("delete = %d %s, want payment protection", w.Code, w.Body.String())
		}
	})

	t.Run("deposit evidence blocks tenant and room delete", func(t *testing.T) {
		env := setupEnv(t)
		setDeleteTestStorage(t)
		roomID := env.seedRoom("DEL-DEPOSIT", 1000, 0)
		tenantID := env.seedTenant(roomID, "押金租户")
		if w := uploadAttachmentMulti(t, env, fmt.Sprintf("/api/rental/tenants/%d/attachments", tenantID), attachmentLabelDeposit,
			map[string][]byte{"deposit.png": pngBytes(t)}); w.Code != http.StatusOK {
			t.Fatalf("upload deposit: %d %s", w.Code, w.Body.String())
		}
		w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", tenantID), nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "押金单凭证") {
			t.Fatalf("tenant delete = %d %s, want deposit protection", w.Code, w.Body.String())
		}
		if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Update("active", false).Error; err != nil {
			t.Fatal(err)
		}
		w = env.do(http.MethodDelete, fmt.Sprintf("/api/rental/rooms/%d", roomID), nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "押金单凭证") {
			t.Fatalf("room delete = %d %s, want deposit protection", w.Code, w.Body.String())
		}
		if countDeleteRows(t, env.db, &TenantAttachment{}, "tenant_id = ?", tenantID) != 1 {
			t.Fatal("deposit evidence must remain")
		}
	})

	t.Run("housemate contact snapshot blocks referenced tenant", func(t *testing.T) {
		env := setupEnv(t)
		roomID := env.seedRoom("DEL-CONTACT", 1000, 0)
		firstID := env.seedTenant(roomID, "甲租户")
		secondID := env.seedTenant(roomID, "乙租户")
		bill := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, TenantID: firstID,
			Period: "2026-01", RoomNo: "DEL-CONTACT", TenantName: "甲租户、乙租户", TotalAmount: 100, PaidAmount: 100, Status: billStatusPaid,
			TenantContacts: []BillTenantContact{{TenantID: firstID, Name: "甲租户"}, {TenantID: secondID, Name: "乙租户"}}}
		if err := env.db.Create(&bill).Error; err != nil {
			t.Fatal(err)
		}
		w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", secondID), nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("delete = %d %s, want contact snapshot protection", w.Code, w.Body.String())
		}
	})

	t.Run("unpaid historical bill remains compatible", func(t *testing.T) {
		env := setupEnv(t)
		roomID := env.seedRoom("DEL-UNPAID", 1000, 0)
		tenantID := env.seedTenant(roomID, "未收款租户")
		bill := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, TenantID: tenantID,
			Period: "2026-01", RoomNo: "DEL-UNPAID", TenantName: "未收款租户", TotalAmount: 100, Status: billStatusUnpaid}
		if err := env.db.Create(&bill).Error; err != nil {
			t.Fatal(err)
		}
		w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", tenantID), nil)
		if w.Code != http.StatusOK {
			t.Fatalf("delete = %d %s, want 200", w.Code, w.Body.String())
		}
		if countDeleteRows(t, env.db, &Bill{}, "id = ?", bill.ID) != 1 {
			t.Fatal("historical bill must remain")
		}
	})

	t.Run("legacy paid bill uses exact name and lease overlap", func(t *testing.T) {
		env := setupEnv(t)
		roomID := env.seedRoom("DEL-LEGACY", 1000, 0)
		tenantID := env.seedTenant(roomID, "同名租户")
		if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Updates(map[string]interface{}{
			"move_in_date": "2026-01-01", "lease_end_date": "2026-12-31",
		}).Error; err != nil {
			t.Fatal(err)
		}
		bill := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
			Period: "2026-01", RoomNo: "DEL-LEGACY", TenantName: "同名租户", TotalAmount: 100, PaidAmount: 100, Status: billStatusPaid}
		if err := env.db.Create(&bill).Error; err != nil {
			t.Fatal(err)
		}
		w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", tenantID), nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("delete = %d %s, want legacy paid protection", w.Code, w.Body.String())
		}
	})

	t.Run("same name outside lease does not block", func(t *testing.T) {
		env := setupEnv(t)
		roomID := env.seedRoom("DEL-LEGACY-OLD", 1000, 0)
		tenantID := env.seedTenant(roomID, "同名租户")
		if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Update("move_in_date", "2026-01-01").Error; err != nil {
			t.Fatal(err)
		}
		bill := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
			Period: "2020-01", RoomNo: "DEL-LEGACY-OLD", TenantName: "同名租户", TotalAmount: 100, PaidAmount: 100, Status: billStatusPaid}
		if err := env.db.Create(&bill).Error; err != nil {
			t.Fatal(err)
		}
		w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", tenantID), nil)
		if w.Code != http.StatusOK {
			t.Fatalf("delete = %d %s, want 200", w.Code, w.Body.String())
		}
	})
}

func TestConcurrentDeleteSameTargetIsAtomic(t *testing.T) {
	for _, roomTarget := range []bool{false, true} {
		name := "tenant"
		if roomTarget {
			name = "room"
		}
		t.Run(name, func(t *testing.T) {
			env := setupEnv(t)
			setDeleteTestStorage(t)
			allowConcurrentBillingTestDB(t, env, 4)
			roomID := env.seedRoom("DEL-CONCURRENT", 1000, 0)
			tenantID := env.seedTenant(roomID, "并发租户")
			if roomTarget {
				if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Update("active", false).Error; err != nil {
					t.Fatal(err)
				}
			}
			if w := uploadAttachment(t, env, fmt.Sprintf("/api/rental/tenants/%d/attachments", tenantID), "files", "evidence.png", pngBytes(t)); w.Code != http.StatusOK {
				t.Fatalf("upload: %d %s", w.Code, w.Body.String())
			}
			var attachment TenantAttachment
			if err := env.db.Where("tenant_id = ?", tenantID).First(&attachment).Error; err != nil {
				t.Fatal(err)
			}
			abs, ok := attachmentResolve(attachment.LedgerID, attachment.FilePath)
			if !ok {
				t.Fatal("resolve attachment")
			}
			path := fmt.Sprintf("/api/rental/tenants/%d", tenantID)
			if roomTarget {
				path = fmt.Sprintf("/api/rental/rooms/%d", roomID)
			}

			start := make(chan struct{})
			results := make(chan *httptest.ResponseRecorder, 2)
			var wg sync.WaitGroup
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					results <- doJSON(env.r, http.MethodDelete, path, env.token, nil)
				}()
			}
			close(start)
			wg.Wait()
			close(results)
			codes := make([]int, 0, 2)
			for w := range results {
				codes = append(codes, w.Code)
			}
			sort.Ints(codes)
			if len(codes) != 2 || codes[0] != http.StatusOK || codes[1] != http.StatusNotFound {
				t.Fatalf("concurrent delete codes = %v, want [200 404]", codes)
			}
			if countDeleteRows(t, env.db, &Tenant{}, "id = ?", tenantID) != 0 {
				t.Fatal("tenant should be deleted once")
			}
			if roomTarget && countDeleteRows(t, env.db, &Room{}, "id = ?", roomID) != 0 {
				t.Fatal("room should be deleted once")
			}
			if countDeleteRows(t, env.db, &TenantAttachment{}, "id = ?", attachment.ID) != 0 {
				t.Fatal("attachment should be deleted once")
			}
			if countDeleteRows(t, env.db, &FileCleanupOutbox{}, "") != 0 || fileExists(abs) {
				t.Fatal("concurrent delete left outbox work or file behind")
			}
		})
	}
}

func TestDeletePermissionsAndCrossLedgerProtection(t *testing.T) {
	env := setupEnv(t)
	setDeleteTestStorage(t)
	shared := createSharedLedger(t, env, env.token, "删除权限台账")
	userID, token := mkUser(t, env, "delete-viewer", UserStatusActive)
	own := personalLedgerOf(env.db, userID)
	if own == nil {
		t.Fatal("viewer personal ledger missing")
	}
	addActiveMember(t, env, shared, userID, ModulePerms{ModuleTenants: PermEdit, ModuleRooms: PermView})

	room := Room{UserID: env.adminID, LedgerID: shared, RoomNo: "DEL-SHARED"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenant := Tenant{UserID: env.adminID, LedgerID: shared, RoomID: room.ID, Name: "共享租户", Active: false}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	rel := attachmentLedgerRel(shared, time.Now(), "evidence.png")
	abs := attachmentAbsPath(rel)
	writeDeleteTestFile(t, abs)
	attachment := TenantAttachment{UserID: env.adminID, LedgerID: shared, TenantID: tenant.ID,
		FileName: "evidence.png", FilePath: rel, MimeType: "image/png"}
	if err := env.db.Create(&attachment).Error; err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{
		fmt.Sprintf("/api/rental/tenants/%d", tenant.ID),
		fmt.Sprintf("/api/rental/attachments/%d", attachment.ID),
		fmt.Sprintf("/api/rental/rooms/%d", room.ID),
	} {
		w := doJSON(env.r, http.MethodDelete, path, token, nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("DELETE %s = %d %s, want 403", path, w.Code, w.Body.String())
		}
	}
	if countDeleteRows(t, env.db, &Tenant{}, "id = ?", tenant.ID) != 1 ||
		countDeleteRows(t, env.db, &Room{}, "id = ?", room.ID) != 1 ||
		countDeleteRows(t, env.db, &TenantAttachment{}, "id = ?", attachment.ID) != 1 {
		t.Fatal("cross-ledger delete changed protected rows")
	}
	if countDeleteRows(t, env.db, &FileCleanupOutbox{}, "") != 0 || !fileExists(abs) {
		t.Fatal("cross-ledger delete touched files or outbox")
	}
}

func TestRoomDeleteDoesNotCascadeCrossLedgerOrphans(t *testing.T) {
	env := setupEnv(t)
	setDeleteTestStorage(t)
	otherLedger := createSharedLedger(t, env, env.token, "跨台账孤儿")
	roomID := env.seedRoom("DEL-ORPHAN", 1000, 0)
	tenantID := env.seedTenant(roomID, "本台账租户")
	if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Update("active", false).Error; err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	contractRel := contractLedgerRel(otherLedger, now, "orphan-contract.png")
	contractAbs := contractAbsPath(contractRel)
	writeDeleteTestFile(t, contractAbs)
	contract := Contract{UserID: env.adminID, LedgerID: otherLedger, TenantID: tenantID,
		FileName: "orphan-contract.png", FilePath: contractRel, MimeType: "image/png"}
	if err := env.db.Create(&contract).Error; err != nil {
		t.Fatal(err)
	}

	attachmentRel := attachmentLedgerRel(otherLedger, now, "orphan-attachment.png")
	attachmentAbs := attachmentAbsPath(attachmentRel)
	writeDeleteTestFile(t, attachmentAbs)
	attachment := TenantAttachment{UserID: env.adminID, LedgerID: otherLedger, TenantID: tenantID,
		FileName: "orphan-attachment.png", FilePath: attachmentRel, MimeType: "image/png"}
	if err := env.db.Create(&attachment).Error; err != nil {
		t.Fatal(err)
	}

	roomPhotoRel := attachmentLedgerRel(otherLedger, now, "orphan-room.png")
	roomPhotoAbs := attachmentAbsPath(roomPhotoRel)
	writeDeleteTestFile(t, roomPhotoAbs)
	roomPhoto := RoomPhoto{UserID: env.adminID, LedgerID: otherLedger, RoomID: roomID,
		FileName: "orphan-room.png", FilePath: roomPhotoRel, MimeType: "image/png"}
	if err := env.db.Create(&roomPhoto).Error; err != nil {
		t.Fatal(err)
	}

	meterRel := attachmentLedgerRel(otherLedger, now, "orphan-meter.png")
	meterAbs := attachmentAbsPath(meterRel)
	writeDeleteTestFile(t, meterAbs)
	meterPhoto := MeterPhoto{UserID: env.adminID, LedgerID: otherLedger, RoomID: roomID,
		Period: "2026-01", Meter: "water", FileName: "orphan-meter.png", FilePath: meterRel, MimeType: "image/png"}
	if err := env.db.Create(&meterPhoto).Error; err != nil {
		t.Fatal(err)
	}

	item := RoomItem{UserID: env.adminID, LedgerID: otherLedger, RoomID: roomID, Name: "跨台账物品", Quantity: 1}
	if err := env.db.Create(&item).Error; err != nil {
		t.Fatal(err)
	}
	itemPhotoRel := attachmentLedgerRel(otherLedger, now, "orphan-item.png")
	itemPhotoAbs := attachmentAbsPath(itemPhotoRel)
	writeDeleteTestFile(t, itemPhotoAbs)
	itemPhoto := RoomItemPhoto{UserID: env.adminID, LedgerID: otherLedger, RoomItemID: item.ID,
		FileName: "orphan-item.png", FilePath: itemPhotoRel, MimeType: "image/png"}
	if err := env.db.Create(&itemPhoto).Error; err != nil {
		t.Fatal(err)
	}
	fee := TenantFeeItem{UserID: env.adminID, LedgerID: otherLedger, TenantID: tenantID,
		FeeKey: "parking", Name: "跨台账费用", Amount: 10, Enabled: true}
	if err := env.db.Create(&fee).Error; err != nil {
		t.Fatal(err)
	}

	w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/rooms/%d", roomID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete room = %d %s, want 200", w.Code, w.Body.String())
	}
	for _, check := range []struct {
		model interface{}
		id    uint
	}{
		{&Contract{}, contract.ID}, {&TenantAttachment{}, attachment.ID}, {&RoomPhoto{}, roomPhoto.ID},
		{&MeterPhoto{}, meterPhoto.ID}, {&RoomItem{}, item.ID}, {&RoomItemPhoto{}, itemPhoto.ID}, {&TenantFeeItem{}, fee.ID},
	} {
		if countDeleteRows(t, env.db, check.model, "id = ?", check.id) != 1 {
			t.Fatalf("cross-ledger orphan %T was deleted", check.model)
		}
	}
	for _, abs := range []string{contractAbs, attachmentAbs, roomPhotoAbs, meterAbs, itemPhotoAbs} {
		if !fileExists(abs) {
			t.Fatalf("cross-ledger orphan file was deleted: %s", abs)
		}
	}
	if countDeleteRows(t, env.db, &FileCleanupOutbox{}, "") != 0 {
		t.Fatal("cross-ledger orphan files must not enter cleanup outbox")
	}
}

func TestCleanupPathRejectsCrossLedgerAndTraversal(t *testing.T) {
	setDeleteTestStorage(t)
	if _, err := cleanupFilePath(fileCleanupAttachment, 1, "ledger-2/evidence.png"); err == nil {
		t.Fatal("cross-ledger path should be rejected")
	}
	if _, err := cleanupFilePath(fileCleanupAttachment, 1, "ledger-1/../../evidence.png"); err == nil {
		t.Fatal("parent traversal should be rejected")
	}
	if _, err := cleanupFilePath(fileCleanupAttachment, 1, "evidence.png"); err == nil {
		t.Fatal("non-zero ledger path without prefix should be rejected")
	}
	if _, err := cleanupFilePath(fileCleanupAttachment, 1, "ledger-1/evidence.png"); err != nil {
		t.Fatalf("valid missing path should be accepted: %v", err)
	}
	if _, err := cleanupFilePath(fileCleanupAttachment, LegacySharedLedgerID, "2020/01/01/evidence.png"); err != nil {
		t.Fatalf("legacy shared-ledger path should be accepted: %v", err)
	}

	outside := filepath.Join(t.TempDir(), "outside")
	writeDeleteTestFile(t, outside)
	link := filepath.Join(attachmentsDir(), "ledger-1", "linked.png")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Logf("skip symlink assertion on this platform: %v", err)
	} else {
		if _, err := cleanupFilePath(fileCleanupAttachment, 1, "ledger-1/linked.png"); err == nil {
			t.Fatal("symlink cleanup path should be rejected")
		}
		if !fileExists(outside) {
			t.Fatal("symlink target should remain untouched")
		}
	}
}
