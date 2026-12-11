package rental

import (
	"path/filepath"
	"testing"

	"smallgo/server/database"
)

func TestRoomMoveChildLedgerBackfillUpgrade(t *testing.T) {
	env := setupEnv(t)
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	t.Cleanup(func() { attachmentsDirOverride = "" })
	owner := newPersonalLedger(t, env, "backfill-expanded-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "扩展回填旧台账")
	ledgerB := createSharedLedger(t, env, owner.token, "扩展回填父台账")

	roomID := env.seedRoomDirect(ledgerB, "BACKFILL-EXPANDED")
	tenant := Tenant{UserID: env.adminID, LedgerID: ledgerB, RoomID: roomID, Name: "扩展回填租户", Active: true}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{UserID: env.adminID, LedgerID: ledgerB, RoomID: roomID, Period: "2026-09", RoomNo: "BACKFILL-EXPANDED", TotalAmount: 100, Payable: 100, Status: billStatusUnpaid}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	meter := CustomMeter{UserID: env.adminID, LedgerID: ledgerB, Name: "回填自定义表", Unit: "度", RoomID: roomID, Enabled: true}
	if err := env.db.Create(&meter).Error; err != nil {
		t.Fatal(err)
	}

	member := TenantMember{UserID: env.adminID, LedgerID: ledgerA, TenantID: tenant.ID, Name: "回填成员"}
	change := TenantChangeRequest{LedgerID: ledgerA, TenantID: tenant.ID, ApplicantUserID: env.adminID, Status: ChangeStatusPending}
	contract := Contract{UserID: env.adminID, LedgerID: ledgerA, TenantID: tenant.ID, FileName: "回填合同.pdf"}
	attachment := TenantAttachment{UserID: env.adminID, LedgerID: ledgerA, TenantID: tenant.ID, FileName: "回填附件.pdf"}
	tenantApplication := TenantApplication{LedgerID: ledgerA, RoomID: roomID, Name: "回填入住申请", Phone: "13800004444"}
	roomApplication := RoomApplication{LedgerID: ledgerA, RoomID: roomID, Name: "回填房源登记", Phone: "13800005555", RoomNo: "BACKFILL-EXPANDED"}
	roomPhoto := RoomPhoto{UserID: env.adminID, LedgerID: ledgerA, RoomID: roomID, FileName: "回填房源照片.png"}
	meterPhoto := MeterPhoto{UserID: env.adminID, LedgerID: ledgerA, RoomID: roomID, Period: "2026-09", Meter: "water", FileName: "回填抄表照片.png"}
	roomItem := RoomItem{UserID: env.adminID, LedgerID: ledgerA, RoomID: roomID, Name: "回填物品"}
	for _, row := range []interface{}{&member, &change, &contract, &attachment, &tenantApplication, &roomApplication, &roomPhoto, &meterPhoto, &roomItem} {
		if err := env.db.Create(row).Error; err != nil {
			t.Fatalf("seed %T: %v", row, err)
		}
	}
	roomItemPhoto := RoomItemPhoto{UserID: env.adminID, LedgerID: ledgerA, RoomItemID: roomItem.ID, FileName: "回填物品照片.png"}
	renewal := LeaseRenewal{UserID: env.adminID, LedgerID: ledgerA, TenantID: tenant.ID, RoomID: roomID, Months: 12}
	payment := Payment{UserID: env.adminID, LedgerID: ledgerA, BillID: bill.ID, Amount: 10, Items: "[]"}
	reading := CustomMeterReading{UserID: env.adminID, LedgerID: ledgerA, MeterID: meter.ID, Period: "2026-09", Last: 1, Now: 2}
	allocation := CustomMeterAllocation{UserID: env.adminID, LedgerID: ledgerA, MeterID: meter.ID, Period: "2026-09", RoomIDs: []uint{roomID}}
	share := CustomMeterShare{UserID: env.adminID, LedgerID: ledgerA, MeterID: meter.ID, Period: "2026-09", RoomID: roomID, Amount: 1.5}
	for _, row := range []interface{}{&roomItemPhoto, &renewal, &payment, &reading, &allocation, &share} {
		if err := env.db.Create(row).Error; err != nil {
			t.Fatalf("seed %T: %v", row, err)
		}
	}

	var upgrade database.Upgrade
	found := false
	for _, candidate := range database.Upgrades {
		if candidate.Version == "0.9.9" {
			upgrade = candidate
			found = true
			break
		}
	}
	if !found {
		t.Fatal("0.9.9 room move child ledger upgrade is not registered")
	}
	if err := database.RunUpgrades(env.db, "0.9.9", []database.Upgrade{upgrade}); err != nil {
		t.Fatalf("run 0.9.9 upgrade: %v", err)
	}

	assertLedger := func(table string, id uint) {
		t.Helper()
		if got := roomMoveLedgerIDInTable(t, env.db, table, id); got != ledgerB {
			t.Errorf("%s %d org_id = %d, want %d", table, id, got, ledgerB)
		}
	}
	for _, row := range []struct {
		table string
		id    uint
	}{
		{"tenant_members", member.ID}, {"tenant_change_requests", change.ID},
		{"contracts", contract.ID}, {"tenant_attachments", attachment.ID},
		{"tenant_applications", tenantApplication.ID}, {"room_applications", roomApplication.ID},
		{"room_photos", roomPhoto.ID}, {"meter_photos", meterPhoto.ID},
		{"room_items", roomItem.ID}, {"room_item_photos", roomItemPhoto.ID},
		{"lease_renewals", renewal.ID}, {"payments", payment.ID},
		{"rental_custom_meter_readings", reading.ID}, {"rental_custom_meter_allocations", allocation.ID},
		{"rental_custom_meter_shares", share.ID},
	} {
		assertLedger(row.table, row.id)
	}

	for _, table := range []string{
		"tenant_members", "tenant_change_requests", "room_applications", "room_photos",
		"meter_photos", "room_items", "room_item_photos", "lease_renewals",
	} {
		foundTable := false
		for _, scoped := range ledgerScopedTables {
			if scoped == table {
				foundTable = true
				break
			}
		}
		if !foundTable {
			t.Errorf("ledgerScopedTables missing %s", table)
		}
	}
	for _, index := range []string{
		"idx_rental_room_item_ledger_room",
		"idx_rental_room_item_photo_ledger_item",
		"idx_rental_lease_renewal_ledger_tenant",
		"idx_rental_custom_meter_reading_ledger_meter",
		"idx_rental_custom_meter_allocation_ledger_meter",
		"idx_rental_custom_meter_share_ledger_meter",
	} {
		var count int64
		env.db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", index).Scan(&count)
		if count != 1 {
			t.Errorf("index %s count = %d, want 1", index, count)
		}
	}

	if err := upgrade.Upgrade(env.db); err != nil {
		t.Fatalf("re-run 0.9.9 upgrade: %v", err)
	}
	for _, row := range []struct {
		table string
		id    uint
	}{
		{"room_items", roomItem.ID}, {"room_item_photos", roomItemPhoto.ID},
		{"lease_renewals", renewal.ID}, {"rental_custom_meter_readings", reading.ID},
		{"rental_custom_meter_allocations", allocation.ID}, {"rental_custom_meter_shares", share.ID},
	} {
		assertLedger(row.table, row.id)
	}
}
