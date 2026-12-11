package rental

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

type expandedMoveFixture struct {
	roomID, tenantID, billID                           uint
	roomItemID, roomItemPhotoID                        uint
	renewalID, meterID, readingID                      uint
	allocationID, shareID                              uint
	changeID, contractID, tenantFeeItemID              uint
	tenantApplicationID, roomApplicationID             uint
	contractRel, itemPhotoRel, changePhotoRel          string
	tenantApplicationPhotoRel, roomApplicationPhotoRel string
}

func writeRoomMoveTestFile(t *testing.T, root, rel string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("mkdir test file: %v", err)
	}
	if err := os.WriteFile(abs, pngBytes(t), 0o644); err != nil {
		t.Fatalf("write test file: %v", err)
	}
}

func seedExpandedMoveCluster(t *testing.T, env *testEnv, token string, ledgerID uint, roomNo string) expandedMoveFixture {
	t.Helper()
	roomID, tenantID := moveFixture(t, env, token, ledgerID, roomNo)
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&bill).Error; err != nil {
		t.Fatalf("load source bill: %v", err)
	}
	f := expandedMoveFixture{roomID: roomID, tenantID: tenantID, billID: bill.ID}
	tenantFee := TenantFeeItem{
		UserID: env.adminID, LedgerID: ledgerID, TenantID: tenantID,
		FeeKey: "move_fee", Name: "迁移特殊费用", Amount: 25, Cycle: "monthly", Enabled: true,
	}
	if err := env.db.Create(&tenantFee).Error; err != nil {
		t.Fatalf("seed tenant fee item: %v", err)
	}
	f.tenantFeeItemID = tenantFee.ID

	item := RoomItem{UserID: env.adminID, LedgerID: ledgerID, RoomID: roomID, Name: "迁移物品", Quantity: 1, Builtin: true}
	if err := env.db.Create(&item).Error; err != nil {
		t.Fatalf("seed room item: %v", err)
	}
	f.roomItemID = item.ID
	f.itemPhotoRel = fmt.Sprintf("ledger-%d/2026/09/01/item.png", ledgerID)
	writeRoomMoveTestFile(t, attachmentsDir(), f.itemPhotoRel)
	itemPhoto := RoomItemPhoto{UserID: env.adminID, LedgerID: ledgerID, RoomItemID: item.ID, FileName: "物品.png", FilePath: f.itemPhotoRel, MimeType: "image/png"}
	if err := env.db.Create(&itemPhoto).Error; err != nil {
		t.Fatalf("seed room item photo: %v", err)
	}
	f.roomItemPhotoID = itemPhoto.ID

	renewal := LeaseRenewal{UserID: env.adminID, LedgerID: ledgerID, TenantID: tenantID, RoomID: roomID, Months: 12, RentBefore: 1000, RentAfter: 1100}
	if err := env.db.Create(&renewal).Error; err != nil {
		t.Fatalf("seed lease renewal: %v", err)
	}
	f.renewalID = renewal.ID

	meter := CustomMeter{UserID: env.adminID, LedgerID: ledgerID, Name: "迁移自定义表", Unit: "度", Price: 1.5, RoomID: roomID, Enabled: true}
	if err := env.db.Create(&meter).Error; err != nil {
		t.Fatalf("seed custom meter: %v", err)
	}
	f.meterID = meter.ID
	reading := CustomMeterReading{UserID: env.adminID, LedgerID: ledgerID, MeterID: meter.ID, Period: "2026-09", Last: 10, Now: 20}
	if err := env.db.Create(&reading).Error; err != nil {
		t.Fatalf("seed custom meter reading: %v", err)
	}
	f.readingID = reading.ID
	allocation := CustomMeterAllocation{UserID: env.adminID, LedgerID: ledgerID, MeterID: meter.ID, Period: "2026-09", TotalAmount: 15, Name: meter.Name, Unit: meter.Unit, RoomIDs: []uint{roomID}}
	if err := env.db.Create(&allocation).Error; err != nil {
		t.Fatalf("seed custom meter allocation: %v", err)
	}
	f.allocationID = allocation.ID
	share := CustomMeterShare{UserID: env.adminID, LedgerID: ledgerID, MeterID: meter.ID, Period: "2026-09", RoomID: roomID, Amount: 15}
	if err := env.db.Create(&share).Error; err != nil {
		t.Fatalf("seed custom meter share: %v", err)
	}
	f.shareID = share.ID

	change := TenantChangeRequest{LedgerID: ledgerID, TenantID: tenantID, ApplicantUserID: env.adminID, Status: ChangeStatusPending}
	if err := env.db.Create(&change).Error; err != nil {
		t.Fatalf("seed tenant change request: %v", err)
	}
	f.changeID = change.ID
	f.changePhotoRel = fmt.Sprintf("ledger-%d/%s/%d/change.png", ledgerID, changePhotoDir, change.ID)
	writeRoomMoveTestFile(t, attachmentsDir(), f.changePhotoRel)
	change.NewPhotos = []string{f.changePhotoRel}
	if err := env.db.Model(&change).Update("new_photos", marshalChangePhotos(change.NewPhotos)).Error; err != nil {
		t.Fatalf("seed tenant change photos: %v", err)
	}

	f.contractRel = fmt.Sprintf("ledger-%d/2026/09/01/contract.pdf", ledgerID)
	writeRoomMoveTestFile(t, contractsDir(), f.contractRel)
	contract := Contract{UserID: env.adminID, LedgerID: ledgerID, TenantID: tenantID, FileName: "合同.pdf", FilePath: f.contractRel, MimeType: "application/pdf"}
	if err := env.db.Create(&contract).Error; err != nil {
		t.Fatalf("seed contract: %v", err)
	}
	f.contractID = contract.ID

	f.tenantApplicationPhotoRel = fmt.Sprintf("apply-tmp/%d-tenant.png", roomID)
	writeRoomMoveTestFile(t, attachmentsDir(), f.tenantApplicationPhotoRel)
	tenantApplication := TenantApplication{LedgerID: ledgerID, RoomID: roomID, Name: "迁移申请", Phone: "13800002222", IdPhoto: f.tenantApplicationPhotoRel, Status: "pending"}
	if err := env.db.Create(&tenantApplication).Error; err != nil {
		t.Fatalf("seed tenant application: %v", err)
	}
	f.tenantApplicationID = tenantApplication.ID

	f.roomApplicationPhotoRel = fmt.Sprintf("room-apply-tmp/%d-room.png", roomID)
	writeRoomMoveTestFile(t, attachmentsDir(), f.roomApplicationPhotoRel)
	roomApplication := RoomApplication{LedgerID: ledgerID, RoomID: roomID, Name: "迁移登记", Phone: "13800003333", RoomNo: roomNo, Photos: fmt.Sprintf("[%q]", f.roomApplicationPhotoRel), Status: "approved"}
	if err := env.db.Create(&roomApplication).Error; err != nil {
		t.Fatalf("seed room application: %v", err)
	}
	f.roomApplicationID = roomApplication.ID
	return f
}

func roomMoveLedgerIDInTable(t *testing.T, db *gorm.DB, table string, id uint) uint {
	t.Helper()
	var got uint
	if err := db.Table(table).Select("org_id").Where("id = ?", id).Scan(&got).Error; err != nil {
		t.Fatalf("read %s org_id: %v", table, err)
	}
	return got
}

func TestRoomMoveCarriesExpandedClusterAndFiles(t *testing.T) {
	env := setupEnv(t)
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	contractsDirOverride = filepath.Join(t.TempDir(), "contracts")
	t.Cleanup(func() { attachmentsDirOverride = ""; contractsDirOverride = "" })

	owner := newPersonalLedger(t, env, "expanded-move-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "扩展搬迁A")
	ledgerB := createSharedLedger(t, env, owner.token, "扩展搬迁B")
	f := seedExpandedMoveCluster(t, env, owner.token, ledgerA, "MV-EXPANDED")

	w := doJSON(env.r, http.MethodPost,
		fmt.Sprintf("/api/rental/rooms/%d/move?ledger_id=%d", f.roomID, ledgerA), owner.token,
		map[string]interface{}{"target_ledger_id": ledgerB})
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}
	counts := field(t, decodeBody(t, w), "data", "counts").(map[string]interface{})
	for key, want := range map[string]float64{
		"room_items": 1, "room_item_photos": 1, "lease_renewals": 1,
		"custom_meters": 1, "custom_meter_readings": 1, "custom_meter_allocations": 1, "custom_meter_shares": 1,
		"change_requests": 1, "contracts": 1, "applications": 1, "room_applications": 1, "tenant_fee_items": 1,
	} {
		if got := num(counts[key]); got != want {
			t.Errorf("counts[%s] = %v, want %v (all=%v)", key, got, want, counts)
		}
	}

	for _, row := range []struct {
		table string
		id    uint
	}{
		{"rooms", f.roomID}, {"tenants", f.tenantID}, {"bills", f.billID},
		{"room_items", f.roomItemID}, {"room_item_photos", f.roomItemPhotoID}, {"lease_renewals", f.renewalID},
		{"rental_custom_meters", f.meterID}, {"rental_custom_meter_readings", f.readingID},
		{"rental_custom_meter_allocations", f.allocationID}, {"rental_custom_meter_shares", f.shareID},
		{"tenant_change_requests", f.changeID}, {"contracts", f.contractID}, {"tenant_fee_items", f.tenantFeeItemID},
		{"tenant_applications", f.tenantApplicationID}, {"room_applications", f.roomApplicationID},
	} {
		if got := roomMoveLedgerIDInTable(t, env.db, row.table, row.id); got != ledgerB {
			t.Errorf("%s %d org_id = %d, want %d", row.table, row.id, got, ledgerB)
		}
	}

	var itemPhoto RoomItemPhoto
	env.db.First(&itemPhoto, f.roomItemPhotoID)
	var change TenantChangeRequest
	env.db.First(&change, f.changeID)
	var contract Contract
	env.db.First(&contract, f.contractID)
	var tenantApplication TenantApplication
	env.db.First(&tenantApplication, f.tenantApplicationID)
	var roomApplication RoomApplication
	env.db.First(&roomApplication, f.roomApplicationID)
	if len(change.NewPhotos) != 1 {
		t.Fatalf("change photos = %v", change.NewPhotos)
	}
	roomPhotos := roomApplyPhotos(roomApplication.Photos)
	if len(roomPhotos) != 1 {
		t.Fatalf("room application photos = %v", roomPhotos)
	}
	prefix := fmt.Sprintf("ledger-%d/", ledgerB)
	for _, rel := range []string{itemPhoto.FilePath, change.NewPhotos[0], tenantApplication.IdPhoto, roomPhotos[0]} {
		if !strings.HasPrefix(rel, prefix) || !fileExists(attachmentAbsPath(rel)) {
			t.Errorf("attachment path not moved: %s", rel)
		}
	}
	if !strings.HasPrefix(contract.FilePath, prefix) || !fileExists(contractAbsPath(contract.FilePath)) {
		t.Errorf("contract path not moved: %s", contract.FilePath)
	}
	for _, rel := range []string{f.itemPhotoRel, f.changePhotoRel, f.tenantApplicationPhotoRel, f.roomApplicationPhotoRel} {
		if fileExists(attachmentAbsPath(rel)) {
			t.Errorf("old attachment still exists: %s", rel)
		}
	}
	if fileExists(contractAbsPath(f.contractRel)) {
		t.Errorf("old contract still exists: %s", f.contractRel)
	}
	if _, err := os.Stat(roomMoveJournalPath()); !os.IsNotExist(err) {
		t.Errorf("successful move left journal: %v", err)
	}
}

func TestRoomMoveRollsBackExpandedClusterOnFailure(t *testing.T) {
	env := setupEnv(t)
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	contractsDirOverride = filepath.Join(t.TempDir(), "contracts")
	t.Cleanup(func() { attachmentsDirOverride = ""; contractsDirOverride = "" })

	owner := newPersonalLedger(t, env, "expanded-rollback-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "扩展回滚A")
	ledgerB := createSharedLedger(t, env, owner.token, "扩展回滚B")
	f := seedExpandedMoveCluster(t, env, owner.token, ledgerA, "MV-EXPANDED-RB")
	if err := env.db.Exec(`CREATE TRIGGER fail_room_move_renewal
		BEFORE UPDATE OF org_id ON lease_renewals
		BEGIN SELECT RAISE(ABORT, 'forced expanded room move failure'); END`).Error; err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	w := doJSON(env.r, http.MethodPost,
		fmt.Sprintf("/api/rental/rooms/%d/move?ledger_id=%d", f.roomID, ledgerA), owner.token,
		map[string]interface{}{"target_ledger_id": ledgerB})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("move with forced failure = %d, want 500: %s", w.Code, w.Body.String())
	}
	for _, row := range []struct {
		table string
		id    uint
	}{
		{"rooms", f.roomID}, {"tenants", f.tenantID}, {"bills", f.billID},
		{"room_items", f.roomItemID}, {"room_item_photos", f.roomItemPhotoID}, {"lease_renewals", f.renewalID},
		{"rental_custom_meters", f.meterID}, {"rental_custom_meter_readings", f.readingID},
		{"rental_custom_meter_allocations", f.allocationID}, {"rental_custom_meter_shares", f.shareID},
		{"tenant_change_requests", f.changeID}, {"contracts", f.contractID}, {"tenant_fee_items", f.tenantFeeItemID},
		{"tenant_applications", f.tenantApplicationID}, {"room_applications", f.roomApplicationID},
	} {
		if got := roomMoveLedgerIDInTable(t, env.db, row.table, row.id); got != ledgerA {
			t.Errorf("%s %d org_id = %d after rollback, want %d", row.table, row.id, got, ledgerA)
		}
	}
	var itemPhoto RoomItemPhoto
	env.db.First(&itemPhoto, f.roomItemPhotoID)
	var change TenantChangeRequest
	env.db.First(&change, f.changeID)
	var contract Contract
	env.db.First(&contract, f.contractID)
	var tenantApplication TenantApplication
	env.db.First(&tenantApplication, f.tenantApplicationID)
	var roomApplication RoomApplication
	env.db.First(&roomApplication, f.roomApplicationID)
	if len(change.NewPhotos) != 1 || len(roomApplyPhotos(roomApplication.Photos)) != 1 {
		t.Fatal("photo paths missing after rollback")
	}
	if itemPhoto.FilePath != f.itemPhotoRel || change.NewPhotos[0] != f.changePhotoRel ||
		contract.FilePath != f.contractRel || tenantApplication.IdPhoto != f.tenantApplicationPhotoRel ||
		roomApplyPhotos(roomApplication.Photos)[0] != f.roomApplicationPhotoRel {
		t.Error("file paths changed after rollback")
	}
	for _, rel := range []string{f.itemPhotoRel, f.changePhotoRel, f.tenantApplicationPhotoRel, f.roomApplicationPhotoRel} {
		if !fileExists(attachmentAbsPath(rel)) {
			t.Errorf("attachment not rolled back: %s", rel)
		}
	}
	if !fileExists(contractAbsPath(f.contractRel)) {
		t.Errorf("contract not rolled back: %s", f.contractRel)
	}
	if _, err := os.Stat(roomMoveJournalPath()); !os.IsNotExist(err) {
		t.Errorf("failed move left journal: %v", err)
	}
}

func TestRoomMoveJournalRecoveryBeforeAndAfterCommit(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprintf("committed_%v", committed), func(t *testing.T) {
			env := setupEnv(t)
			attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
			t.Cleanup(func() { attachmentsDirOverride = "" })
			owner := newPersonalLedger(t, env, "journal-owner")
			ledgerA := createSharedLedger(t, env, owner.token, "日志A")
			ledgerB := createSharedLedger(t, env, owner.token, "日志B")
			roomID := env.seedRoomDirect(ledgerA, "JOURNAL")
			from := fmt.Sprintf("ledger-%d/2026/09/01/journal.png", ledgerA)
			to := fmt.Sprintf("ledger-%d/2026/09/01/journal.png", ledgerB)
			writeRoomMoveTestFile(t, attachmentsDir(), from)
			if committed {
				if err := env.db.Model(&Room{}).Where("id = ?", roomID).Update("org_id", ledgerB).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Dir(attachmentAbsPath(to)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(attachmentAbsPath(from), attachmentAbsPath(to)); err != nil {
				t.Fatal(err)
			}
			journal := &roomMoveJournal{
				Version: roomMoveJournalVersion, MoveID: "test-journal", RoomID: roomID,
				OldLedgerID: ledgerA, TargetLedgerID: ledgerB,
				Files: []roomMoveJournalFile{{Root: roomMoveRootAttachments, From: from, To: to, Completed: true}},
			}
			if err := writeRoomMoveJournal(journal); err != nil {
				t.Fatal(err)
			}
			if err := recoverRoomMoveJournal(env.db); err != nil {
				t.Fatalf("recover: %v", err)
			}
			wantExists, wantMissing := to, from
			if !committed {
				wantExists, wantMissing = from, to
			}
			if !fileExists(attachmentAbsPath(wantExists)) || fileExists(attachmentAbsPath(wantMissing)) {
				t.Errorf("recovery file state wrong: exists=%s missing=%s", wantExists, wantMissing)
			}
			if _, err := os.Stat(roomMoveJournalPath()); !os.IsNotExist(err) {
				t.Errorf("journal not removed: %v", err)
			}
		})
	}
}

func TestRoomMoveJournalAmbiguousStateBlocks(t *testing.T) {
	env := setupEnv(t)
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	t.Cleanup(func() { attachmentsDirOverride = "" })
	owner := newPersonalLedger(t, env, "journal-block-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "日志阻断A")
	ledgerB := createSharedLedger(t, env, owner.token, "日志阻断B")
	roomID := env.seedRoomDirect(ledgerA, "JOURNAL-BLOCK")
	from := fmt.Sprintf("ledger-%d/2026/09/01/journal.png", ledgerA)
	to := fmt.Sprintf("ledger-%d/2026/09/01/journal.png", ledgerB)
	writeRoomMoveTestFile(t, attachmentsDir(), from)
	writeRoomMoveTestFile(t, attachmentsDir(), to)
	journal := &roomMoveJournal{
		Version: roomMoveJournalVersion, MoveID: "ambiguous", RoomID: roomID,
		OldLedgerID: ledgerA, TargetLedgerID: ledgerB,
		Files: []roomMoveJournalFile{{Root: roomMoveRootAttachments, From: from, To: to}},
	}
	if err := writeRoomMoveJournal(journal); err != nil {
		t.Fatal(err)
	}
	if err := recoverRoomMoveJournal(env.db); err == nil {
		t.Fatal("ambiguous journal should block recovery")
	}
	if _, err := os.Stat(roomMoveJournalPath()); err != nil {
		t.Errorf("ambiguous journal should be retained: %v", err)
	}
}

func TestRoomMoveRejectsSharedCustomMeter(t *testing.T) {
	env := setupEnv(t)
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	t.Cleanup(func() { attachmentsDirOverride = "" })
	owner := newPersonalLedger(t, env, "shared-meter-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "共用表A")
	ledgerB := createSharedLedger(t, env, owner.token, "共用表B")
	roomID := env.seedRoomDirect(ledgerA, "SHARED-1")
	otherRoomID := env.seedRoomDirect(ledgerA, "SHARED-2")
	meter := CustomMeter{UserID: env.adminID, LedgerID: ledgerA, Name: "共用表", Unit: "度", RoomIDs: []uint{roomID, otherRoomID}, Enabled: true}
	if err := env.db.Create(&meter).Error; err != nil {
		t.Fatal(err)
	}
	_, err := moveRoomToLedger(env.db, &Room{ID: roomID, LedgerID: ledgerA}, ledgerB)
	if !errors.Is(err, errRoomMoveSharedMeter) {
		t.Fatalf("move shared meter error = %v", err)
	}
	if got := roomMoveLedgerIDInTable(t, env.db, "rooms", roomID); got != ledgerA {
		t.Errorf("room moved despite shared meter: %d", got)
	}
}

func TestRoomMoveImmediateTransactionSerializesConcurrentInsert(t *testing.T) {
	env := setupEnv(t)
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	t.Cleanup(func() { attachmentsDirOverride = "" })
	owner := newPersonalLedger(t, env, "concurrent-move-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "并发A")
	ledgerB := createSharedLedger(t, env, owner.token, "并发B")
	roomID := env.seedRoomDirect(ledgerA, "CONCURRENT")
	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	// 生产是单连接；这里放开一条，证明即使能并读取，BEGIN IMMEDIATE 也会先拿写锁再查 ID。
	sqlDB.SetMaxOpenConns(2)

	inserted := make(chan struct{})
	release := make(chan struct{})
	externalDone := make(chan error, 1)
	var concurrentBillID uint
	go func() {
		externalDone <- withImmediateTransaction(env.db, func(tx *gorm.DB) error {
			bill := Bill{UserID: env.adminID, LedgerID: ledgerA, RoomID: roomID, Period: "2026-11", RoomNo: "CONCURRENT", TotalAmount: 10, Payable: 10, Status: billStatusUnpaid}
			if err := tx.Create(&bill).Error; err != nil {
				return err
			}
			concurrentBillID = bill.ID
			close(inserted)
			<-release
			return nil
		})
	}()
	<-inserted

	queried := make(chan struct{}, 1)
	if err := env.db.Callback().Query().Before("gorm:query").Register("test:signal_room_move_query", func(db *gorm.DB) {
		select {
		case queried <- struct{}{}:
		default:
		}
	}); err != nil {
		t.Fatal(err)
	}
	moveDone := make(chan error, 1)
	go func() {
		_, err := moveRoomToLedger(env.db, &Room{ID: roomID, LedgerID: ledgerA}, ledgerB)
		moveDone <- err
	}()

	earlyRead := false
	select {
	case <-queried:
		earlyRead = true
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-externalDone; err != nil {
		t.Fatal(err)
	}
	if err := <-moveDone; err != nil {
		t.Fatal(err)
	}
	if earlyRead {
		t.Fatal("room move queried before acquiring SQLite write lock")
	}
	if got := roomMoveLedgerIDInTable(t, env.db, "bills", concurrentBillID); got != ledgerB {
		t.Errorf("concurrent bill org_id = %d, want %d", got, ledgerB)
	}
}

func TestRoomMoveJournalAllowsLegacyZeroSourceLedger(t *testing.T) {
	journal := &roomMoveJournal{
		Version: roomMoveJournalVersion, RoomID: 1, OldLedgerID: 0, TargetLedgerID: 2,
	}
	if err := validateRoomMoveJournal(journal); err != nil {
		t.Fatalf("legacy ledger 0 journal rejected: %v", err)
	}
}

func TestRoomMoveTargetRelRejectsOtherLedger(t *testing.T) {
	if _, err := roomMoveTargetRel(1, 2, "ledger-3/2026/09/01/x.png"); err == nil {
		t.Fatal("cross-ledger attachment path should be rejected")
	}
}
