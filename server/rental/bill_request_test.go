package rental

import (
	"fmt"
	"net/http"
	"testing"
)

func seedBillRequestRoom(t *testing.T, env *testEnv, roomNo string, rent, sanitation, management float64) *Room {
	t.Helper()
	room := Room{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: roomNo,
		DefaultRent: rent, DefaultSanitationFee: sanitation, DefaultManagementFee: management,
	}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed room: %v", err)
	}
	tenant := Tenant{
		UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID,
		Name: "逐单客", Phone: "13800000000", IDCard: "110101199001011234",
		Active: true, PayCycle: payCycleMonthly, PayDay: 0, RemindDays: 3, BillingAnchorDay: 1,
	}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	return &room
}

func TestBillRequestCreateOverridesAndEvidence(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "BR01", 1000, 20, 30)
	body := map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"coverage_start": "2026-10-10", "coverage_end": "2026-10-20",
		"calculation_mode": "auto",
		"sanitation_fee":   15, "management_fee": 25, "deposit_fee": 100,
		"extra_items": []map[string]interface{}{{"key": "parking", "name": "停车费", "amount": 50}},
		"statement":   "本单书面声明",
	}
	w := env.do(http.MethodPost, "/api/rental/bills", body)
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	bill := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if bill["coverage_start"] != "2026-10-10" || bill["coverage_end"] != "2026-10-20" {
		t.Fatalf("coverage = %v ~ %v", bill["coverage_start"], bill["coverage_end"])
	}
	if bill["calculation_mode"] != calculationModeAuto {
		t.Fatalf("calculation_mode = %v, want auto", bill["calculation_mode"])
	}
	if !almostEqual(num(bill["sanitation_fee"]), 15) || !almostEqual(num(bill["management_fee"]), 25) || !almostEqual(num(bill["deposit_fee"]), 100) {
		t.Fatalf("explicit fees = %v/%v/%v", bill["sanitation_fee"], bill["management_fee"], bill["deposit_fee"])
	}
	if !almostEqual(num(bill["extra_amount"]), 50) || !almostEqual(num(bill["total_amount"]), 1190) {
		t.Fatalf("extra/total = %v/%v, want 50/1190", bill["extra_amount"], bill["total_amount"])
	}
	if bill["statement"] != "本单书面声明" {
		t.Fatalf("statement = %v", bill["statement"])
	}
	id := uint(num(bill["id"]))
	detail := field(t, decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", id), nil)), "data").(map[string]interface{})
	contacts, ok := detail["bill"].(map[string]interface{})["tenant_contacts"].([]interface{})
	if !ok || len(contacts) != 1 {
		t.Fatalf("detail tenant_contacts = %#v", detail["bill"].(map[string]interface{})["tenant_contacts"])
	}
	masked := contacts[0].(map[string]interface{})["id_card_masked"].(string)
	if masked == "110101199001011234" || masked == "" {
		t.Fatalf("id card must be masked, got %q", masked)
	}
	list := env.items(decodeBody(t, env.do(http.MethodGet, "/api/rental/bills?period=2026-10", nil)))
	if _, exists := list[0].(map[string]interface{})["tenant_contacts"]; exists {
		t.Fatal("bill list must not expose tenant_contacts")
	}
}

func TestBillPreviewHonorsOverridesWithoutWrite(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "BR02", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills/preview", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"coverage_start": "2026-10-10", "coverage_end": "2026-10-20",
		"calculation_mode": "daily_actual", "sanitation_fee": 12,
		"extra_items": []map[string]interface{}{{"key": "oneoff", "name": "一次性费用", "amount": 5}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	bill := data["bill"].(map[string]interface{})
	if bill["calculation_mode"] != calculationModeDailyActual || bill["coverage_start"] != "2026-10-10" {
		t.Fatalf("preview bill = %#v", bill)
	}
	if !almostEqual(num(bill["rent"]), 354.84) || !almostEqual(num(bill["sanitation_fee"]), 12) || !almostEqual(num(bill["extra_amount"]), 5) {
		t.Fatalf("preview fees = rent %v sanitation %v extra %v", bill["rent"], bill["sanitation_fee"], bill["extra_amount"])
	}
	var count int64
	if err := env.db.Model(&Bill{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("preview must not persist bills: count=%d err=%v", count, err)
	}
}

func TestBillDailyCalculationModes(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "BR03", 1000, 20, 30)
	for _, tc := range []struct {
		mode string
		rent float64
	}{
		{calculationModeDailyActual, 354.84},
		{calculationModeDaily30, 366.67},
	} {
		bill := newBillFromRoom(env.db, room, "2026-10")
		bill.CalculationMode = tc.mode
		bill.CoverageStart, bill.CoverageEnd = "2026-10-10", "2026-10-20"
		applyDailyProration(env.db, room, bill, &billRequest{})
		bill.recalc()
		if !almostEqual(bill.Rent, tc.rent) {
			t.Fatalf("%s rent = %v, want %v", tc.mode, bill.Rent, tc.rent)
		}
	}
}

func TestBillManualTotalSurvivesRecalcAndUpdate(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "BR04", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "calculation_mode": "manual",
		"rent": 1000, "total_amount": 1234.56,
		"extra_items": []map[string]interface{}{{"key": "adjust", "name": "调整", "amount": 34.56}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create manual: %d %s", w.Code, w.Body.String())
	}
	bill := field(t, decodeBody(t, w), "data").(map[string]interface{})
	id := uint(num(bill["id"]))
	if !almostEqual(num(bill["total_amount"]), 1234.56) || !almostEqual(num(bill["payable"]), 1234.56) {
		t.Fatalf("manual total/payable = %v/%v", bill["total_amount"], bill["payable"])
	}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", id), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "calculation_mode": "manual", "rent": 2000,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update manual: %d %s", w.Code, w.Body.String())
	}
	bill = field(t, decodeBody(t, w), "data").(map[string]interface{})
	if !almostEqual(num(bill["rent"]), 2000) || !almostEqual(num(bill["total_amount"]), 1234.56) {
		t.Fatalf("manual update rent/total = %v/%v", bill["rent"], bill["total_amount"])
	}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", id), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "calculation_mode": "auto",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("switch auto: %d %s", w.Code, w.Body.String())
	}
	bill = field(t, decodeBody(t, w), "data").(map[string]interface{})
	if !almostEqual(num(bill["total_amount"]), 2084.56) {
		t.Fatalf("auto total after switch = %v, want 2084.56", bill["total_amount"])
	}
}

func TestBillCoverageValidationAndPaidLock(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "BR05", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"coverage_start": "2026-10-01", "coverage_end": "2026-11-30",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create long coverage: %d %s", w.Code, w.Body.String())
	}
	first := field(t, decodeBody(t, w), "data").(map[string]interface{})
	firstID := uint(num(first["id"]))
	w = env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-11",
		"coverage_start": "2026-11-01", "coverage_end": "2026-11-30",
		"calculation_mode": "manual", "total_amount": 100,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("overlap create = %d, want 400: %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-11",
		"coverage_start": "2026-10-31", "coverage_end": "2026-11-05",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("period mismatch = %d, want 400: %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", firstID), map[string]interface{}{"amount": 100})
	if w.Code != http.StatusOK {
		t.Fatalf("pay first: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", firstID), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"coverage_start": "2026-10-01", "coverage_end": "2026-11-29",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("paid coverage change = %d, want 400: %s", w.Code, w.Body.String())
	}
}

func TestBillExtraItemsReplaceDefaultsAndStatementClear(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "BR06", 1000, 20, 30)
	customKey := seedCustomFee(t, env, "默认宽带", 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "extra_items": []interface{}{}, "statement": "默认声明",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create empty extra: %d %s", w.Code, w.Body.String())
	}
	bill := field(t, decodeBody(t, w), "data").(map[string]interface{})
	id := uint(num(bill["id"]))
	if !almostEqual(num(bill["extra_amount"]), 0) || bill["statement"] != "默认声明" {
		t.Fatalf("extra/statement = %v/%v", bill["extra_amount"], bill["statement"])
	}
	detail := field(t, decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", id), nil)), "data").(map[string]interface{})
	for _, raw := range detail["items"].([]interface{}) {
		if raw.(map[string]interface{})["key"] == customKey {
			t.Fatal("explicit empty extra_items must replace default custom fee")
		}
	}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", id), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "statement": "",
		"extra_items": []map[string]interface{}{{"key": "oneoff", "name": "一次性", "amount": 88}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update extra/statement: %d %s", w.Code, w.Body.String())
	}
	bill = field(t, decodeBody(t, w), "data").(map[string]interface{})
	if !almostEqual(num(bill["extra_amount"]), 88) || (bill["statement"] != nil && bill["statement"] != "") {
		t.Fatalf("updated extra/statement = %v/%v", bill["extra_amount"], bill["statement"])
	}
}

func TestBillPeriodChangeRecomputesDefaultCoverage(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "BR07", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{"room_id": room.ID, "period": "2026-10"})
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	bill := field(t, decodeBody(t, w), "data").(map[string]interface{})
	id := uint(num(bill["id"]))
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", id), map[string]interface{}{"room_id": room.ID, "period": "2026-11"})
	if w.Code != http.StatusOK {
		t.Fatalf("change period: %d %s", w.Code, w.Body.String())
	}
	bill = field(t, decodeBody(t, w), "data").(map[string]interface{})
	if bill["coverage_start"] != "2026-11" || bill["coverage_end"] != "2026-11" {
		t.Fatalf("coverage after period change = %v ~ %v", bill["coverage_start"], bill["coverage_end"])
	}
}

func TestOldBillEmptyCalculationModeUsesAuto(t *testing.T) {
	bill := Bill{Rent: 100, WaterLast: 0, WaterNow: 10, WaterPrice: 2, WaterMode: waterModeMeter}
	bill.recalc()
	if !almostEqual(bill.WaterFee, 20) || !almostEqual(bill.TotalAmount, 120) {
		t.Fatalf("old bill recalc = water %v total %v", bill.WaterFee, bill.TotalAmount)
	}
}
