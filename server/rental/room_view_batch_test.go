package rental

import (
	"fmt"

	"reflect"

	"testing"

	"gorm.io/gorm"
)

func TestBuildRoomViewsMatchesPerRoomQueries(t *testing.T) {

	env := setupEnv(t)

	otherID, _ := registerRoomDimensionUser(t, env, "batch-other")

	otherLedger := personalLedgerOf(env.db, otherID)

	if otherLedger == nil {

		t.Fatal("other ledger missing")

	}

	for key, value := range map[string]string{

		"rental_water_mode": waterModeMeter,

		"rental_water_price": "7",

		"rental_water_monthly_fee": "40",

		"rental_pay_cycle": "annual",

		"rental_pay_day": "9",

		"rental_remind_days": "4",
	} {

		if err := setLedgerConfigValue(env.db, key, value, env.personalLedger); err != nil {

			t.Fatal(err)

		}

	}

	rooms := []Room{

		{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "A", Community: "C", Building: "B", Unit: "U", Floor: "F"},

		{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "B", Community: "C"},

		{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "C", Community: "C"},
	}

	for i := range rooms {

		if err := env.db.Create(&rooms[i]).Error; err != nil {

			t.Fatal(err)

		}

	}

	tenants := []Tenant{

		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: rooms[0].ID, Name: "A1", Active: true, WaterMode: waterModeMonthly, WaterMonthlyFee: 30, WaterPrice: 6, PayCycle: payCycleQuarterly, PayDay: 5, RemindDays: 2, CycleBilling: true, ExcludedFees: []string{"gas"}},

		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: rooms[0].ID, Name: "A2", Active: true, PayDay: -1, RemindDays: -1},

		{UserID: env.adminID, LedgerID: otherLedger.ID, RoomID: rooms[0].ID, Name: "DIRTY", Active: true, WaterMode: waterModeMonthly, WaterMonthlyFee: 999},

		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: rooms[2].ID, Name: "C1", Active: true},
	}

	for i := range tenants {

		if err := env.db.Create(&tenants[i]).Error; err != nil {

			t.Fatal(err)

		}

	}

	bills := []Bill{

		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: rooms[0].ID, RoomNo: "A", Period: "2026-10"},

		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: rooms[0].ID, RoomNo: "A", Period: "2026-11"},

		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: rooms[2].ID, RoomNo: "C", Period: "2026-09"},
	}

	for i := range bills {

		if err := env.db.Create(&bills[i]).Error; err != nil {

			t.Fatal(err)

		}

	}

	got := buildRoomViews(env.db, rooms)

	if len(got) != len(rooms) {

		t.Fatalf("views = %d, want %d", len(got), len(rooms))

	}

	for i, room := range rooms {

		want := referenceRoomView(t, env.db, room)

		if !reflect.DeepEqual(got[i], want) {

			t.Fatalf("room %s view mismatch:\n got=%#v\nwant=%#v", room.RoomNo, got[i], want)

		}

	}

}

func TestBuildRoomViewsQueryCountConstantForTenThousandRooms(t *testing.T) {

	env := setupEnv(t)

	rooms := make([]Room, 10000)

	for i := range rooms {

		rooms[i] = Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: fmt.Sprintf("PERF-%05d", i), Community: "PERF"}

	}

	if err := env.db.CreateInBatches(&rooms, 500).Error; err != nil {

		t.Fatal(err)

	}

	if err := env.db.Create(&Tenant{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: rooms[0].ID, Name: "在租", Active: true}).Error; err != nil {

		t.Fatal(err)

	}

	if err := env.db.Create(&Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: rooms[0].ID, RoomNo: rooms[0].RoomNo, Period: "2026-11"}).Error; err != nil {

		t.Fatal(err)

	}

	queryCount := 0

	callbackName := "test:room_view_batch_query_count"

	if err := env.db.Callback().Query().After("gorm:query").Register(callbackName, func(tx *gorm.DB) {

		queryCount++

	}); err != nil {

		t.Fatal(err)

	}

	defer env.db.Callback().Query().Remove(callbackName)

	buildRoomViews(env.db, rooms[:10])

	smallCount := queryCount

	queryCount = 0

	views := buildRoomViews(env.db, rooms)

	largeCount := queryCount

	if len(views) != 10000 {

		t.Fatalf("views = %d, want 10000", len(views))

	}

	if smallCount != largeCount {

		t.Fatalf("query count grew with room count: 10 rooms=%d, 10000 rooms=%d", smallCount, largeCount)

	}

	if largeCount < 1 || largeCount > 6 {

		t.Fatalf("query count = %d, want constant 1-6 batches", largeCount)

	}

}

func referenceRoomView(t *testing.T, db *gorm.DB, room Room) roomView {

	t.Helper()

	view := roomView{Room: room, CurrentTenants: []tenantBrief{}}

	q := db.Model(&Tenant{}).Where("room_id = ? AND active = ?", room.ID, true)

	if ledgerColumnReady(db, "tenants") {

		q = q.Where("org_id = ?", room.LedgerID)

	}

	var tenants []Tenant

	if err := q.Order("id ASC").Limit(50).Find(&tenants).Error; err != nil {

		t.Fatal(err)

	}

	for _, tenant := range tenants {

		view.CurrentTenants = append(view.CurrentTenants, tenantBrief{ID: tenant.ID, Name: tenant.Name, Phone: tenant.Phone})

	}

	billingTenants := activeRoomTenants(db, room.ID, roomLedgerRef(&room))

	cfg := effectiveRoomBillingForTenants(db, &room, billingTenants)

	view.Billing = billingView{

		WaterMode: cfg.WaterMode,

		WaterAmount: cfg.WaterAmount,

		WaterMeterPrice: waterAmountForModeForTenants(db, &room, waterModeMeter, billingTenants),

		WaterMonthlyFee: waterAmountForModeForTenants(db, &room, waterModeMonthly, billingTenants),

		PayCycle: cfg.PayCycle,

		CycleBilling: cfg.CycleBilling,

		PayDay: cfg.PayDay,

		RemindDays: cfg.RemindDays,

		ExcludedFees: effectiveRoomExcludedFeesForTenants(billingTenants),
	}

	var count int64

	if err := db.Model(&Bill{}).Where("room_id = ?", room.ID).Count(&count).Error; err != nil {

		t.Fatal(err)

	}

	view.HasBills = count > 0

	if view.HasBills {

		if err := db.Model(&Bill{}).Where("room_id = ?", room.ID).Order("period DESC").Limit(1).Pluck("period", &view.LastBillPeriod).Error; err != nil {

			t.Fatal(err)

		}

	}

	return view

}
