package rental

import (
	"testing"
	"time"

	"smallgo/server/database"
)

func TestBackfillBillTenantIDsExactNameAndIdempotent(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "MIG-T1", 1000, 0, 0)
	var exact Tenant
	if err := env.db.Where("room_id = ?", room.ID).First(&exact).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-10", RoomNo: room.RoomNo, TenantName: exact.Name, TotalAmount: 1000, Payable: 1000}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := backfillBillTenantIDs(env.db); err != nil {
			t.Fatalf("backfill run %d: %v", i, err)
		}
	}
	var got Bill
	if err := env.db.First(&got, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.TenantID != exact.ID {
		t.Fatalf("tenant_id = %d, want %d", got.TenantID, exact.ID)
	}
}

func TestBackfillBillTenantIDsAmbiguousKeepsZero(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "MIG-T2", 1000, 0, 0)
	for _, name := range []string{"同住甲", "同住乙"} {
		tenant := Tenant{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Name: name, Active: true, MoveInDate: "2026-01-01"}
		if err := env.db.Create(&tenant).Error; err != nil {
			t.Fatal(err)
		}
	}
	bill := Bill{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-10", RoomNo: room.RoomNo, TenantName: "同住甲、同住乙", TotalAmount: 1000, Payable: 1000}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if err := backfillBillTenantIDs(env.db); err != nil {
		t.Fatal(err)
	}
	var got Bill
	if err := env.db.First(&got, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.TenantID != 0 {
		t.Fatalf("ambiguous tenant_id = %d, want 0", got.TenantID)
	}
}

func TestBackfillBillTenantIDsSameNameRequiresOverlappingLease(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "MIG-SAME-NAME"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	former := Tenant{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Name: "同名租客", MoveInDate: "2025-01-01", MoveOutDate: "2026-09-30"}
	current := Tenant{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Name: "同名租客", MoveInDate: "2026-10-01"}
	if err := env.db.Create(&former).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&current).Error; err != nil {
		t.Fatal(err)
	}
	formerBill := Bill{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-09", RoomNo: room.RoomNo, TenantName: former.Name}
	currentBill := Bill{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-10", RoomNo: room.RoomNo, TenantName: current.Name}
	if err := env.db.Create(&formerBill).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&currentBill).Error; err != nil {
		t.Fatal(err)
	}
	if err := backfillBillTenantIDs(env.db); err != nil {
		t.Fatal(err)
	}
	var gotFormer, gotCurrent Bill
	if err := env.db.First(&gotFormer, formerBill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.First(&gotCurrent, currentBill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if gotFormer.TenantID != former.ID || gotCurrent.TenantID != current.ID {
		t.Fatalf("same-name bills attached to %d/%d, want %d/%d", gotFormer.TenantID, gotCurrent.TenantID, former.ID, current.ID)
	}
}

func TestBackfillBillTenantIDsTreatsNullAsUnassigned(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "MIG-NULL"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenant := Tenant{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Name: "空值租客", MoveInDate: "2026-01-01"}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-10", RoomNo: room.RoomNo, TenantName: tenant.Name}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Bill{}).Where("id = ?", bill.ID).UpdateColumn("tenant_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	if err := backfillBillTenantIDs(env.db); err != nil {
		t.Fatal(err)
	}
	var got Bill
	if err := env.db.First(&got, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.TenantID != tenant.ID {
		t.Fatalf("NULL tenant_id backfilled to %d, want %d", got.TenantID, tenant.ID)
	}
}

func TestBackfillBillTenantIDsProcessesMultipleKeysetBatches(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "MIG-BATCH"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenant := Tenant{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Name: "分批租客", MoveInDate: "2000-01-01"}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	bills := make([]Bill, 0, 501)
	for i := 0; i < 501; i++ {
		period := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, i, 0).Format("2006-01")
		bills = append(bills, Bill{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: period, RoomNo: room.RoomNo, TenantName: tenant.Name})
	}
	if err := env.db.CreateInBatches(&bills, 100).Error; err != nil {
		t.Fatal(err)
	}
	if err := backfillBillTenantIDs(env.db); err != nil {
		t.Fatal(err)
	}
	var unmatched int64
	if err := env.db.Model(&Bill{}).Where("room_id = ? AND COALESCE(tenant_id, 0) = 0", room.ID).Count(&unmatched).Error; err != nil {
		t.Fatal(err)
	}
	if unmatched != 0 {
		t.Fatalf("%d bills remained unassigned after keyset batches", unmatched)
	}
}

func TestTenantBillingBackfillRerunsAs0914Upgrade(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "MIG-0914"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenant := Tenant{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Name: "重跑租客", MoveInDate: "2026-01-01"}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-10", RoomNo: room.RoomNo, TenantName: tenant.Name}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&database.UpgradeRecord{Version: "0.9.13", Name: "already-applied"}).Error; err != nil {
		t.Fatal(err)
	}
	var upgrade database.Upgrade
	found := false
	for _, candidate := range database.Upgrades {
		if candidate.Version == "0.9.14" {
			upgrade, found = candidate, true
			break
		}
	}
	if !found {
		t.Fatal("0.9.14 tenant billing backfill upgrade is not registered")
	}
	if err := database.RunUpgrades(env.db, "0.9.14", []database.Upgrade{upgrade}); err != nil {
		t.Fatal(err)
	}
	var got Bill
	if err := env.db.First(&got, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.TenantID != tenant.ID {
		t.Fatalf("0.9.14 rerun tenant_id = %d, want %d", got.TenantID, tenant.ID)
	}
	var records int64
	if err := env.db.Model(&database.UpgradeRecord{}).Where("version = ?", "0.9.14").Count(&records).Error; err != nil {
		t.Fatal(err)
	}
	if records != 1 {
		t.Fatalf("0.9.14 upgrade records = %d, want 1", records)
	}
}

func TestTenantBillingRecheckCorrectsWrongNonzeroTenant(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "MIG-REPAIR"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	wrong := Tenant{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Name: "旧租客", MoveInDate: "2025-01-01", MoveOutDate: "2025-12-31"}
	correct := Tenant{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Name: "当前租客", MoveInDate: "2026-01-01"}
	if err := env.db.Create(&wrong).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&correct).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-10", RoomNo: room.RoomNo, TenantName: correct.Name, TenantID: wrong.ID}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if err := recheckBillTenantIDs(env.db); err != nil {
		t.Fatal(err)
	}
	var got Bill
	if err := env.db.First(&got, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.TenantID != correct.ID {
		t.Fatalf("recheck tenant_id = %d, want %d", got.TenantID, correct.ID)
	}
}

func TestOverlappingTenantMatchCountsAmbiguity(t *testing.T) {
	tenants := []Tenant{{ID: 1, MoveInDate: "2026-01-01"}, {ID: 2, MoveInDate: "2026-02-01"}}
	if id, count := overlappingTenantMatch(tenants, "2026-10-01", "2026-10-31"); id != 0 || count != 2 {
		t.Fatalf("overlap match = %d/%d, want 0/2", id, count)
	}
	if id, count := overlappingTenantMatch(tenants[:1], "2026-10-01", "2026-10-31"); id != 1 || count != 1 {
		t.Fatalf("overlap match = %d/%d, want 1/1", id, count)
	}
}
