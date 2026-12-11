// checkout_settlement_test.go — 退租结算单的集成测试。
package rental

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"smallgo/server/sysconfig"
)

func createCheckoutTestTenant(t *testing.T, env *testEnv, roomID uint, name string, deposit float64) uint {
	t.Helper()
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": name, "deposit": deposit, "move_in_date": "2026-01-01",
		"deposit_items": []DepositItem{{Name: "租房押金", Amount: deposit}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant %s: %d %s", name, w.Code, w.Body.String())
	}
	return uint(field(t, decodeBody(t, w), "data", "id").(float64))
}

func createCheckoutTestMember(t *testing.T, env *testEnv, tenantID uint, name string) uint {
	t.Helper()
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/members", tenantID), map[string]interface{}{
		"name": name, "relation": "家属", "move_in_date": "2026-01-01",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create member %s: %d %s", name, w.Code, w.Body.String())
	}
	return uint(field(t, decodeBody(t, w), "data", "id").(float64))
}

func createCheckoutTestBill(t *testing.T, env *testEnv, roomID uint, tenantName string, paid float64) Bill {
	t.Helper()
	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
		Period: "2026-11", RoomNo: "CS-BILL", TenantName: tenantName,
		Rent: 1000, WaterFee: 20, ElecFee: 60, GasFee: 30, DepositFee: 3000,
		TotalAmount: 4110, Payable: 4110, PaidAmount: paid, Status: billStatusUnpaid,
	}
	if paid > 0 {
		bill.Status = billStatusPartial
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatalf("create bill: %v", err)
	}
	items := []BillItem{
		{UserID: env.adminID, LedgerID: env.personalLedger, BillID: bill.ID, FeeKey: feeKeyRent, Name: "租金", Kind: feeKindFixed, Amount: 1000},
		{UserID: env.adminID, LedgerID: env.personalLedger, BillID: bill.ID, FeeKey: feeKeyWater, Name: "水费", Kind: feeKindMeter, Amount: 20},
		{UserID: env.adminID, LedgerID: env.personalLedger, BillID: bill.ID, FeeKey: feeKeyElec, Name: "电费", Kind: feeKindMeter, Amount: 60},
		{UserID: env.adminID, LedgerID: env.personalLedger, BillID: bill.ID, FeeKey: feeKeyGas, Name: "燃气费", Kind: feeKindMeter, Amount: 30},
		{UserID: env.adminID, LedgerID: env.personalLedger, BillID: bill.ID, FeeKey: feeKeyDeposit, Name: "押金", Kind: feeKindFixed, Amount: 3000},
	}
	if err := env.db.Create(&items).Error; err != nil {
		t.Fatalf("create bill items: %v", err)
	}
	if paid > 0 {
		payment := Payment{
			UserID: env.adminID, LedgerID: env.personalLedger, BillID: bill.ID, PaidAt: time.Now(), Amount: paid,
			Items: paymentItemsJSON([]PaymentItem{{Key: feeKeyDeposit, Name: "押金", Amount: paid}}),
		}
		if err := env.db.Create(&payment).Error; err != nil {
			t.Fatalf("create payment: %v", err)
		}
	}
	return bill
}

func createCheckoutEvidenceBill(t *testing.T, env *testEnv, roomID uint, bill Bill) Bill {
	t.Helper()
	bill.UserID, bill.LedgerID, bill.RoomID = env.adminID, env.personalLedger, roomID
	if bill.RoomNo == "" {
		bill.RoomNo = "CS-EVIDENCE"
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatalf("create evidence bill: %v", err)
	}
	return bill
}

func createCheckoutEvidenceRecord(t *testing.T, env *testEnv, roomID uint, record MeterRecord) MeterRecord {
	t.Helper()
	record.UserID, record.LedgerID, record.RoomID = env.adminID, env.personalLedger, roomID
	if err := env.db.Create(&record).Error; err != nil {
		t.Fatalf("create evidence meter record: %v", err)
	}
	return record
}

func getCheckoutSettlementPreview(t *testing.T, env *testEnv, tenantID uint, moveOut string) map[string]interface{} {
	t.Helper()
	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/preview?move_out_date=%s", tenantID, moveOut), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	return field(t, decodeBody(t, w), "data").(map[string]interface{})
}

func TestCheckoutSettlementPreviewConfirmAndIdempotent(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS1", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "结算租户", 3000)
	memberID := createCheckoutTestMember(t, env, tenantID, "同住家属")

	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-11", "read_at": "2026-11-30",
		"water": 88, "elec": 555, "gas": 26,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("seed meter: %d %s", w.Code, w.Body.String())
	}
	bill := createCheckoutTestBill(t, env, roomID, "结算租户", 500)
	bill.CoverageStart, bill.CoverageEnd = "2026-11-01", "2026-11-30"
	bill.WaterLast, bill.WaterNow = 80, 88
	bill.ElecLast, bill.ElecNow = 500, 555
	bill.GasLast, bill.GasNow = 20, 26
	bill.WaterPrice, bill.ElecPrice, bill.GasPrice = 5, 1.2, 3.5
	if err := env.db.Save(&bill).Error; err != nil {
		t.Fatalf("save bill readings: %v", err)
	}

	previewPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/preview?move_out_date=2026-11-30", tenantID)
	w = env.do(http.MethodGet, previewPath, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	preview := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if preview["confirmed"] != false {
		t.Fatalf("preview confirmed = %v, want false", preview["confirmed"])
	}
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "bill" || num(reading["water"]) != 88 || num(reading["elec"]) != 555 || num(reading["gas"]) != 26 {
		t.Fatalf("final reading = %v", reading)
	}
	bills := preview["unsettled_bills"].([]interface{})
	if len(bills) != 1 || num(bills[0].(map[string]interface{})["arrears"]) != 3610 {
		t.Fatalf("unsettled bills = %v", bills)
	}
	deposit := preview["deposit"].(map[string]interface{})
	if num(deposit["declared"]) != 3000 || num(deposit["billed"]) != 3000 || num(deposit["paid_allocated"]) != 500 {
		t.Fatalf("deposit evidence = %v", deposit)
	}
	suggested := preview["suggested"].(map[string]interface{})
	if num(suggested["rent"]) != 1000 || num(suggested["water"]) != 20 || num(suggested["electricity"]) != 60 || num(suggested["gas"]) != 30 || num(suggested["deposit_received"]) != 500 {
		t.Fatalf("suggested = %v", suggested)
	}

	confirmPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/confirm", tenantID)
	body := map[string]interface{}{
		"move_out_date": "2026-11-30", "deposit_received": 3000,
		"water_fee": 20, "electricity_fee": 60, "gas_fee": 30, "rent_fee": 1000,
		"penalty_fee": 100, "repair_fee": 50, "offset_amount": 200,
		"note": "退租核对完成",
	}
	w = env.do(http.MethodPost, confirmPath, body)
	if w.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if data["confirmed"] != true {
		t.Fatalf("confirm payload confirmed = %v", data["confirmed"])
	}
	settlementID := uint(num(data["settlement"].(map[string]interface{})["id"]))
	var settlement CheckoutSettlement
	if err := env.db.First(&settlement, settlementID).Error; err != nil {
		t.Fatalf("load settlement: %v", err)
	}
	if settlement.ChargesTotal != 1260 || settlement.CreditsTotal != 3200 || settlement.RefundAmount != 1940 || settlement.DueAmount != 0 {
		t.Fatalf("settlement totals = %+v", settlement)
	}
	if settlement.FinalReading.Source != "bill" || settlement.FinalReading.Water != 88 {
		t.Fatalf("stored final reading = %+v", settlement.FinalReading)
	}
	var itemCount int64
	env.db.Model(&CheckoutSettlementItem{}).Where("settlement_id = ?", settlementID).Count(&itemCount)
	if itemCount != 8 {
		t.Fatalf("settlement items = %d, want 8", itemCount)
	}
	var tenant Tenant
	if err := env.db.First(&tenant, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if tenant.Active || tenant.MoveOutDate != "2026-11-30" {
		t.Fatalf("tenant after checkout = %+v", tenant)
	}
	var member TenantMember
	if err := env.db.First(&member, memberID).Error; err != nil {
		t.Fatal(err)
	}
	if member.Active || member.MoveOutDate != "2026-11-30" {
		t.Fatalf("member after checkout = %+v", member)
	}

	// 历史账单与收款流水保持原样：结算不写 Payment，也不改账单金额/状态。
	var afterBill Bill
	if err := env.db.First(&afterBill, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if afterBill.TotalAmount != bill.TotalAmount || afterBill.Payable != bill.Payable ||
		afterBill.PaidAmount != bill.PaidAmount || afterBill.Status != bill.Status ||
		afterBill.Rent != bill.Rent || afterBill.WaterFee != bill.WaterFee || afterBill.ElecFee != bill.ElecFee {
		t.Fatalf("historical bill changed: before=%+v after=%+v", bill, afterBill)
	}
	var paymentCount int64
	env.db.Model(&Payment{}).Where("bill_id = ?", bill.ID).Count(&paymentCount)
	if paymentCount != 1 {
		t.Fatalf("payment count = %d, want 1", paymentCount)
	}
	var payment Payment
	env.db.Where("bill_id = ?", bill.ID).First(&payment)
	if payment.Amount != 500 {
		t.Fatalf("payment amount = %v, want 500", payment.Amount)
	}

	// 重复确认即使带不同金额，也返回同一张结算单，不覆盖原快照。
	body["deposit_received"] = 1
	body["rent_fee"] = 99999
	w = env.do(http.MethodPost, confirmPath, body)
	if w.Code != http.StatusOK {
		t.Fatalf("repeat confirm: %d %s", w.Code, w.Body.String())
	}
	repeatedID := uint(num(field(t, decodeBody(t, w), "data", "settlement", "id")))
	if repeatedID != settlementID {
		t.Fatalf("repeat settlement id = %d, want %d", repeatedID, settlementID)
	}
	env.db.Model(&CheckoutSettlement{}).Where("id = ?", settlementID).First(&settlement)
	if settlement.RentFee != 1000 || settlement.RefundAmount != 1940 {
		t.Fatalf("repeat overwrote settlement: %+v", settlement)
	}
	var settlementCount int64
	env.db.Model(&CheckoutSettlement{}).Where("tenant_id = ?", tenantID).Count(&settlementCount)
	if settlementCount != 1 {
		t.Fatalf("settlement count = %d, want 1", settlementCount)
	}
	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants?active=0"), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("checked-out tenant list: %d %s", w.Code, w.Body.String())
	}
	listed := env.items(decodeBody(t, w))
	if len(listed) != 1 || num(listed[0].(map[string]interface{})["checkout_settlement_id"]) != float64(settlementID) {
		t.Fatalf("tenant list settlement id = %v", listed)
	}
	w = env.do(http.MethodGet, previewPath, nil)
	if w.Code != http.StatusOK || field(t, decodeBody(t, w), "data", "confirmed") != true {
		t.Fatalf("confirmed preview: %d %s", w.Code, w.Body.String())
	}

	// 旧退租入口不能覆盖已确认结算单对应的退租日期。
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout", tenantID), map[string]interface{}{"move_out_date": "2026-12-01"})
	if w.Code != http.StatusOK {
		t.Fatalf("legacy checkout: %d %s", w.Code, w.Body.String())
	}
	env.db.First(&tenant, tenantID)
	if tenant.MoveOutDate != "2026-11-30" {
		t.Fatalf("legacy checkout changed move-out date to %s", tenant.MoveOutDate)
	}

	// 已确认结算单的档案不能直接删除，避免财务凭证变孤儿。
	w = env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", tenantID), nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("delete settled tenant = %d, want 400", w.Code)
	}
}

func TestCheckoutSettlementMidMonthMoveOutUsesRecordBeforeMoveOut(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-MIDMONTH", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "月中退租租户", 1000)
	createCheckoutEvidenceRecord(t, env, roomID, MeterRecord{
		Period: "2026-10", ReadAt: "2026-10-31", Water: 20, Elec: 200, Gas: 10,
	})
	createCheckoutEvidenceRecord(t, env, roomID, MeterRecord{
		Period: "2026-11", ReadAt: "2026-11-10", Water: 30, Elec: 300, Gas: 20,
	})
	// 同账期账单覆盖到月末，不能作为 11 月 15 日退租的末表或上期证据。
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-01", CoverageEnd: "2026-11-30",
		WaterLast: 25, WaterNow: 35, ElecLast: 250, ElecNow: 350, GasLast: 15, GasNow: 25,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-15")
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "meter_record" || reading["period"] != "2026-11" || reading["read_at"] != "2026-11-10" {
		t.Fatalf("mid-month evidence metadata = %v", reading)
	}
	for key, want := range map[string]float64{
		"water": 30, "elec": 300, "gas": 20,
		"water_last": 20, "elec_last": 200, "gas_last": 10,
		"water_usage": 10, "elec_usage": 100, "gas_usage": 10,
	} {
		if got := num(reading[key]); got != want {
			t.Fatalf("mid-month %s = %v, want %v (reading=%v)", key, got, want, reading)
		}
	}
}

func TestCheckoutSettlementPrefersNewerBillOverOlderRecord(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-NEW-BILL", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "新账单租户", 1000)
	createCheckoutEvidenceRecord(t, env, roomID, MeterRecord{
		Period: "2026-10", ReadAt: "2026-10-31", Water: 20, Elec: 200, Gas: 10,
	})
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-01", CoverageEnd: "2026-11-30",
		WaterLast: 20, WaterNow: 30, ElecLast: 200, ElecNow: 300, GasLast: 10, GasNow: 20,
		WaterMode: waterModeMeter, WaterPrice: 5, ElecPrice: 1.2, GasPrice: 3.5,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-30")
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "bill" || reading["period"] != "2026-11" {
		t.Fatalf("newer bill was not selected: %v", reading)
	}
	for key, want := range map[string]float64{
		"water": 30, "elec": 300, "gas": 20,
		"water_last": 20, "elec_last": 200, "gas_last": 10,
		"water_usage": 10, "elec_usage": 100, "gas_usage": 10,
		"water_price": 5, "elec_price": 1.2, "gas_price": 3.5,
	} {
		if got := num(reading[key]); got != want {
			t.Fatalf("newer bill %s = %v, want %v (reading=%v)", key, got, want, reading)
		}
	}
}

func TestCheckoutSettlementIgnoresSameMonthRecordAfterMoveOut(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-FUTURE-READ", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "退租后抄表租户", 1000)
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-10", CoverageStart: "2026-10-01", CoverageEnd: "2026-10-31",
		WaterLast: 10, WaterNow: 20, ElecLast: 100, ElecNow: 200, GasLast: 5, GasNow: 10,
	})
	createCheckoutEvidenceRecord(t, env, roomID, MeterRecord{
		Period: "2026-11", ReadAt: "2026-11-30", Water: 30, Elec: 300, Gas: 20,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-15")
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "bill" || reading["period"] != "2026-10" {
		t.Fatalf("future same-month record was selected: %v", reading)
	}
	if num(reading["water"]) != 20 || num(reading["elec"]) != 200 || num(reading["gas"]) != 10 {
		t.Fatalf("fallback bill reading = %v", reading)
	}
}

func TestCheckoutSettlementSamePeriodPrefersBillSnapshot(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-SAME-PERIOD", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "同账期租户", 1000)
	createCheckoutEvidenceRecord(t, env, roomID, MeterRecord{
		Period: "2026-11", ReadAt: "2026-11-10", Water: 25, Elec: 250, Gas: 15,
	})
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-01", CoverageEnd: "2026-11-30",
		WaterLast: 20, WaterNow: 30, ElecLast: 200, ElecNow: 300, GasLast: 10, GasNow: 20,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-30")
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "bill" || num(reading["water"]) != 30 || num(reading["elec"]) != 300 || num(reading["gas"]) != 20 {
		t.Fatalf("same-period bill priority = %v", reading)
	}
}

func TestCheckoutSettlementRecordWinsWhenBillHasNoReadingSnapshot(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-LEGACY-BILL", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "老账单租户", 1000)
	createCheckoutEvidenceRecord(t, env, roomID, MeterRecord{
		Period: "2026-11", ReadAt: "2026-11-10", Water: 25, Elec: 250, Gas: 15,
	})
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-01", CoverageEnd: "2026-11-30",
		WaterPrice: 5, ElecPrice: 1.2, GasPrice: 3.5,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-30")
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "meter_record" || num(reading["water"]) != 25 || num(reading["elec"]) != 250 || num(reading["gas"]) != 15 {
		t.Fatalf("legacy bill without readings overwrote meter record: %v", reading)
	}
}

func TestCheckoutSettlementCustomOrderWithoutReadingsStaysMissing(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-CUSTOM-NO-READING", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "合并欠账无末表租户", 1000)
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-01", CoverageEnd: "2026-11-30",
		TenantName: "合并欠账无末表租户", CalculationMode: calculationModeManual,
		Remark: customOrderRemark("历史欠账", ""), TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-30")
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "missing" || reading["missing"] != true {
		t.Fatalf("pure-fee custom order became a zero final reading: %v", reading)
	}
}

func TestCheckoutSettlementLaterPureFeeBillKeepsEarlierReadingBill(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-PURE-FEE-LATER", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "有效末表租户", 1000)
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-10", CoverageStart: "2026-10-01", CoverageEnd: "2026-10-31",
		WaterLast: 10, WaterNow: 20, ElecLast: 100, ElecNow: 200, GasLast: 5, GasNow: 10,
	})
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-01", CoverageEnd: "2026-11-30",
		WaterPrice: 5, ElecPrice: 1.2, GasPrice: 3.5,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-30")
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "bill" || reading["period"] != "2026-10" ||
		num(reading["water"]) != 20 || num(reading["elec"]) != 200 || num(reading["gas"]) != 10 {
		t.Fatalf("later pure-fee bill hid the last valid reading: %v", reading)
	}
}

func TestCheckoutSettlementUsesBillNowAsBaselineWhenRecordIsLaterInSamePeriod(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-ANCHORED-EVIDENCE", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "锚点账期租户", 1000)
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-01", CoverageEnd: "2026-11-15",
		WaterLast: 10, WaterNow: 20, ElecLast: 100, ElecNow: 200, GasLast: 5, GasNow: 10,
	})
	createCheckoutEvidenceRecord(t, env, roomID, MeterRecord{
		Period: "2026-11", ReadAt: "2026-11-20", Water: 30, Elec: 300, Gas: 20,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-30")
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "meter_record" || num(reading["water_last"]) != 20 || num(reading["elec_last"]) != 200 || num(reading["gas_last"]) != 10 {
		t.Fatalf("later same-period record baseline = %v", reading)
	}
	if num(reading["water_usage"]) != 10 || num(reading["elec_usage"]) != 100 || num(reading["gas_usage"]) != 10 {
		t.Fatalf("later same-period record usage = %v", reading)
	}
}

func TestCheckoutSettlementIgnoresEvidenceBeforeMoveIn(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-BEFORE-MOVEIN", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "租期边界租户", 1000)
	if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Update("move_in_date", "2026-11-10").Error; err != nil {
		t.Fatal(err)
	}
	createCheckoutEvidenceRecord(t, env, roomID, MeterRecord{
		Period: "2026-11", ReadAt: "2026-11-05", Water: 20, Elec: 200, Gas: 10,
	})
	createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-10", CoverageStart: "2026-10-01", CoverageEnd: "2026-10-31",
		WaterLast: 10, WaterNow: 20, ElecLast: 100, ElecNow: 200, GasLast: 5, GasNow: 10,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-15")
	reading := preview["final_reading"].(map[string]interface{})
	if reading["source"] != "missing" || reading["missing"] != true {
		t.Fatalf("pre-move-in evidence was selected: %v", reading)
	}
}

func TestCheckoutSettlementExcludesMergedSourceBillsAtCutoff(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-MERGED-CUTOFF", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "合并欠账租户", 1000)
	source := createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-10", TenantName: "合并欠账租户", TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	})
	custom := createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", TenantName: "合并欠账租户", TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	})
	if err := env.db.Create(&CustomOrderSource{
		SourceBillID: source.ID, CustomOrderBillID: custom.ID, LedgerID: env.personalLedger, SourceSnapshot: "{}",
	}).Error; err != nil {
		t.Fatal(err)
	}

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-30")
	bills := preview["unsettled_bills"].([]interface{})
	if len(bills) != 1 || num(bills[0].(map[string]interface{})["id"]) != float64(custom.ID) {
		t.Fatalf("merged source should be excluded at cutoff: %v", bills)
	}
	if num(preview["outstanding_total"]) != 100 {
		t.Fatalf("outstanding total = %v, want 100", preview["outstanding_total"])
	}
}

func TestCheckoutSettlementKeepsMergedSourceWhenCustomOrderIsAfterCutoff(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-MERGED-FUTURE", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "跨期合并租户", 1000)
	source := createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", TenantName: "跨期合并租户", TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	})
	custom := createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-12", TenantName: "跨期合并租户", TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	})
	if err := env.db.Create(&CustomOrderSource{
		SourceBillID: source.ID, CustomOrderBillID: custom.ID, LedgerID: env.personalLedger, SourceSnapshot: "{}",
	}).Error; err != nil {
		t.Fatal(err)
	}

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-30")
	bills := preview["unsettled_bills"].([]interface{})
	if len(bills) != 1 || num(bills[0].(map[string]interface{})["id"]) != float64(source.ID) {
		t.Fatalf("source should remain when custom order is after cutoff: %v", bills)
	}
	if num(preview["outstanding_total"]) != 100 {
		t.Fatalf("outstanding total = %v, want 100", preview["outstanding_total"])
	}
}

func TestCheckoutSettlementFiltersBillsByActualCoverageStart(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-COVERAGE-CUTOFF", 1000, 100)
	tenantID := createCheckoutTestTenant(t, env, roomID, "覆盖区间租户", 1000)
	current := createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-01", CoverageEnd: "2026-11-30",
		TenantName: "覆盖区间租户", TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	})
	future := createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-16", CoverageEnd: "2026-12-15",
		TenantName: "覆盖区间租户", TotalAmount: 200, Payable: 200, Status: billStatusUnpaid,
	})
	legacy := createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", TenantName: "覆盖区间租户", TotalAmount: 50, Payable: 50, Status: billStatusUnpaid,
	})
	futurePaid := createCheckoutEvidenceBill(t, env, roomID, Bill{
		Period: "2026-11", CoverageStart: "2026-11-20", CoverageEnd: "2026-12-19",
		TenantName: "覆盖区间租户", TotalAmount: 300, Payable: 300, PaidAmount: 300, Status: billStatusPaid,
	})

	preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-11-15")
	bills := preview["unsettled_bills"].([]interface{})
	ids := make(map[uint]bool, len(bills))
	for _, raw := range bills {
		ids[uint(num(raw.(map[string]interface{})["id"]))] = true
	}
	if !ids[current.ID] || !ids[legacy.ID] || ids[future.ID] || ids[futurePaid.ID] {
		t.Fatalf("coverage cutoff bills = %v, want current+legacy only", ids)
	}
	if got := num(preview["outstanding_total"]); got != 150 {
		t.Fatalf("outstanding total = %v, want 150", got)
	}
}

func TestCheckoutSettlementOutstandingUsesNetBillAmounts(t *testing.T) {
	tests := []struct {
		name            string
		janPaid         float64
		febCarryIn      float64
		febPayable      float64
		febPaid         float64
		wantOutstanding float64
	}{
		{name: "carry-in is not counted twice", janPaid: 0, febCarryIn: 100, febPayable: 200, febPaid: 0, wantOutstanding: 200},
		{name: "overpayment nets against arrears", janPaid: 150, febCarryIn: -50, febPayable: 50, febPaid: 0, wantOutstanding: 50},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := setupEnv(t)
			if err := sysconfig.UpdateConfig(env.db, carryoverConfigKey, "true", 0); err != nil {
				t.Fatal(err)
			}
			roomID := env.seedRoom("CS-CARRYOVER-NET", 1000, 100)
			tenantID := createCheckoutTestTenant(t, env, roomID, "结转净额租户", 1000)
			createCheckoutEvidenceBill(t, env, roomID, Bill{
				Period: "2026-01", TenantName: "结转净额租户", TotalAmount: 100, Payable: 100,
				PaidAmount: tt.janPaid, Status: billStatus(100, tt.janPaid),
			})
			createCheckoutEvidenceBill(t, env, roomID, Bill{
				Period: "2026-02", TenantName: "结转净额租户", TotalAmount: 100, CarryIn: tt.febCarryIn,
				Payable: tt.febPayable, PaidAmount: tt.febPaid, Status: billStatus(tt.febPayable, tt.febPaid),
			})

			preview := getCheckoutSettlementPreview(t, env, tenantID, "2026-02-28")
			if got := num(preview["outstanding_total"]); got != tt.wantOutstanding {
				t.Fatalf("outstanding total = %v, want %v", got, tt.wantOutstanding)
			}
		})
	}
}

func TestCheckoutSettlementRequiresExplicitSharedRoomConfirmation(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-SHARED", 1000, 0)
	tenantA := createCheckoutTestTenant(t, env, roomID, "甲", 1000)
	tenantB := createCheckoutTestTenant(t, env, roomID, "乙", 1000)
	createCheckoutTestBill(t, env, roomID, "甲、乙", 0)

	previewPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/preview?move_out_date=2026-11-30", tenantA)
	w := env.do(http.MethodGet, previewPath, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	preview := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if preview["shared_room"] != true || preview["requires_shared_room_confirmation"] != true {
		t.Fatalf("shared preview = %v", preview)
	}
	if got := len(preview["active_tenants"].([]interface{})); got != 2 {
		t.Fatalf("active tenants = %d, want 2", got)
	}

	confirmPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/confirm", tenantA)
	body := map[string]interface{}{"move_out_date": "2026-11-30", "deposit_received": 1000, "rent_fee": 500}
	w = env.do(http.MethodPost, confirmPath, body)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("confirm without explicit shared flag = %d, want 400", w.Code)
	}
	var a, b Tenant
	env.db.First(&a, tenantA)
	env.db.First(&b, tenantB)
	if !a.Active || !b.Active {
		t.Fatalf("failed shared confirm changed tenants: a=%+v b=%+v", a, b)
	}

	body["allow_multi_tenant"] = true
	w = env.do(http.MethodPost, confirmPath, body)
	if w.Code != http.StatusOK {
		t.Fatalf("confirm with explicit shared flag: %d %s", w.Code, w.Body.String())
	}
	env.db.First(&a, tenantA)
	env.db.First(&b, tenantB)
	if a.Active || !b.Active {
		t.Fatalf("shared confirm tenants: a.active=%v b.active=%v", a.Active, b.Active)
	}
}

func TestCheckoutSettlementValidationAndTransactionRollback(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-ROLLBACK", 1000, 0)
	tenantID := createCheckoutTestTenant(t, env, roomID, "回滚租户", 1000)
	memberID := createCheckoutTestMember(t, env, tenantID, "回滚家属")
	confirmPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/confirm", tenantID)

	w := env.do(http.MethodPost, confirmPath, map[string]interface{}{"move_out_date": "2026-11-30", "rent_fee": -1})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("negative amount = %d, want 400", w.Code)
	}
	var count int64
	env.db.Model(&CheckoutSettlement{}).Where("tenant_id = ?", tenantID).Count(&count)
	if count != 0 {
		t.Fatalf("negative amount created %d settlements", count)
	}

	// 强制明细插入失败，验证主单、退租状态、成员搬离必须一起回滚。
	if err := env.db.Exec("CREATE TRIGGER fail_checkout_item BEFORE INSERT ON checkout_settlement_items BEGIN SELECT RAISE(ABORT, 'forced checkout item failure'); END;").Error; err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	w = env.do(http.MethodPost, confirmPath, map[string]interface{}{"move_out_date": "2026-11-30", "deposit_received": 1000})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("forced failure = %d, want 500 (%s)", w.Code, w.Body.String())
	}
	if err := env.db.Exec("DROP TRIGGER fail_checkout_item").Error; err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	env.db.Model(&CheckoutSettlement{}).Where("tenant_id = ?", tenantID).Count(&count)
	if count != 0 {
		t.Fatalf("rollback left %d settlements", count)
	}
	var tenant Tenant
	env.db.First(&tenant, tenantID)
	if !tenant.Active || tenant.MoveOutDate != "" {
		t.Fatalf("rollback changed tenant: %+v", tenant)
	}
	var member TenantMember
	env.db.First(&member, memberID)
	if !member.Active || member.MoveOutDate != "" {
		t.Fatalf("rollback changed member: %+v", member)
	}

	// 去掉故障触发器后应能正常确认，并正确计算应补金额。
	w = env.do(http.MethodPost, confirmPath, map[string]interface{}{
		"move_out_date": "2026-11-30", "deposit_received": 100, "rent_fee": 500, "gas_fee": 50,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("confirm after rollback: %d %s", w.Code, w.Body.String())
	}
	settlementID := uint(num(field(t, decodeBody(t, w), "data", "settlement", "id")))
	var settlement CheckoutSettlement
	env.db.First(&settlement, settlementID)
	if settlement.ChargesTotal != 550 || settlement.CreditsTotal != 100 || settlement.DueAmount != 450 || settlement.RefundAmount != 0 {
		t.Fatalf("due totals = %+v", settlement)
	}
}

func TestCheckoutSettlementLedgerIsolation(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-ISOLATION", 1000, 0)
	tenantID := createCheckoutTestTenant(t, env, roomID, "隔离租户", 1000)
	other := newPersonalLedger(t, env, "checkout-other-user")

	previewPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/preview", tenantID)
	w := doJSON(env.r, http.MethodGet, previewPath, other.token, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("other ledger preview = %d, want 404", w.Code)
	}
	confirmPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/confirm", tenantID)
	w = doJSON(env.r, http.MethodPost, confirmPath, other.token, map[string]interface{}{"deposit_received": 1000})
	if w.Code != http.StatusNotFound {
		t.Fatalf("other ledger confirm = %d, want 404", w.Code)
	}
}

func TestCheckoutSettlementRequiresBillsPermission(t *testing.T) {
	env := setupEnv(t)
	ledgerID := createSharedLedger(t, env, env.token, "结算权限台账")
	userID, token := mkUser(t, env, "checkout-tenant-only", UserStatusActive)
	addActiveMember(t, env, ledgerID, userID, ModulePerms{ModuleTenants: PermEdit})

	w := doJSON(env.r, http.MethodPost, fmt.Sprintf("/api/rental/rooms?ledger_id=%d", ledgerID), env.token, map[string]interface{}{
		"room_no": "CS-PERM", "default_rent": 1000,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create shared room: %d %s", w.Code, w.Body.String())
	}
	roomID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	w = doJSON(env.r, http.MethodPost, fmt.Sprintf("/api/rental/tenants?ledger_id=%d", ledgerID), env.token, map[string]interface{}{
		"room_id": roomID, "name": "权限租户", "deposit": 1000,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create shared tenant: %d %s", w.Code, w.Body.String())
	}
	tenantID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	previewPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/preview?ledger_id=%d", tenantID, ledgerID)
	w = doJSON(env.r, http.MethodGet, previewPath, token, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("preview without bills permission = %d, want 403", w.Code)
	}
	confirmPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/confirm?ledger_id=%d", tenantID, ledgerID)
	w = doJSON(env.r, http.MethodPost, confirmPath, token, map[string]interface{}{"deposit_received": 1000})
	if w.Code != http.StatusForbidden {
		t.Fatalf("confirm without bills permission = %d, want 403", w.Code)
	}
	var tenant Tenant
	env.db.First(&tenant, tenantID)
	if !tenant.Active {
		t.Fatal("forbidden confirm changed tenant state")
	}
}

func TestCheckoutSettlementManualReadingPreviewAndAutoCalc(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-MANUAL", 1000, 0)
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	room.InitialWater, room.InitialElec, room.InitialGas = 10, 100, 5
	room.ElecTou, room.ElecPeakPrice, room.ElecValleyPrice = true, 1.5, 0.6
	if err := env.db.Save(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenantID := createCheckoutTestTenant(t, env, roomID, "手工抄表租户", 1000)

	prior := MeterRecord{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
		Period: "2026-10", ReadAt: "2026-10-30", Water: 20, Elec: 200, Gas: 10,
	}
	current := MeterRecord{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
		Period: "2026-11", ReadAt: "2026-11-29", Water: 30, Elec: 300, Gas: 20,
	}
	if err := env.db.Create(&prior).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&current).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
		Period: "2026-11", RoomNo: "CS-MANUAL", TenantName: "手工抄表租户",
		WaterLast: 20, WaterNow: 30, ElecLast: 200, ElecNow: 300, GasLast: 10, GasNow: 20,
		WaterMode: waterModeMeter, WaterPrice: 5, ElecPrice: 1.2, GasPrice: 3.5,
		ElecTou: true, ElecPeakLast: 50, ElecPeakNow: 80, ElecValleyLast: 150, ElecValleyNow: 220,
		ElecPeakPrice: 1.5, ElecValleyPrice: 0.6,
		TotalAmount: 100, Payable: 100, PaidAmount: 100, Status: billStatusPaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}

	previewPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/preview?move_out_date=2026-11-30", tenantID)
	w := env.do(http.MethodGet, previewPath, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	reading := field(t, decodeBody(t, w), "data", "final_reading").(map[string]interface{})
	if reading["source"] != "bill" || reading["elec_tou"] != true {
		t.Fatalf("preview reading source/tou = %v", reading)
	}
	for key, want := range map[string]float64{
		"water_last": 20, "elec_last": 200, "gas_last": 10,
		"water_usage": 10, "elec_usage": 100, "gas_usage": 10,
		"water_price": 5, "elec_price": 1.2, "gas_price": 3.5,
		"elec_peak_last": 50, "elec_peak": 80, "elec_peak_usage": 30, "elec_peak_price": 1.5,
		"elec_valley_last": 150, "elec_valley": 220, "elec_valley_usage": 70, "elec_valley_price": 0.6,
	} {
		if got := num(reading[key]); got != want {
			t.Fatalf("preview %s = %v, want %v (reading=%v)", key, got, want, reading)
		}
	}

	confirmPath := fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/confirm", tenantID)
	body := map[string]interface{}{
		"move_out_date": "2026-11-30", "deposit_received": 1000,
		"water_fee": 999, "electricity_fee": 999, "gas_fee": 999,
		"auto_calc_fees": true,
		"final_reading": map[string]interface{}{
			"water": 35, "elec": 320, "gas": 25, "elec_peak": 90, "elec_valley": 230,
		},
	}
	w = env.do(http.MethodPost, confirmPath, body)
	if w.Code != http.StatusOK {
		t.Fatalf("confirm manual reading: %d %s", w.Code, w.Body.String())
	}
	var settlement CheckoutSettlement
	if err := env.db.First(&settlement, uint(num(field(t, decodeBody(t, w), "data", "settlement", "id")))).Error; err != nil {
		t.Fatal(err)
	}
	if settlement.WaterFee != 75 || settlement.ElectricityFee != 108 || settlement.GasFee != 52.5 {
		t.Fatalf("auto-calculated fees = water %v / elec %v / gas %v", settlement.WaterFee, settlement.ElectricityFee, settlement.GasFee)
	}
	if settlement.ChargesTotal != 235.5 || settlement.RefundAmount != 764.5 {
		t.Fatalf("settlement totals = %+v", settlement)
	}
	stored := settlement.FinalReading
	if stored.Source != "manual" || stored.Period != "2026-11" || stored.ReadAt != "2026-11-30" || stored.Missing {
		t.Fatalf("stored manual metadata = %+v", stored)
	}
	if stored.Water != 35 || stored.Elec != 320 || stored.Gas != 25 ||
		checkoutFloatValue(stored.ElecPeak) != 90 || checkoutFloatValue(stored.ElecValley) != 230 ||
		checkoutFloatValue(stored.WaterUsage) != 15 || checkoutFloatValue(stored.ElecUsage) != 120 || checkoutFloatValue(stored.GasUsage) != 15 {
		t.Fatalf("stored manual reading = %+v", stored)
	}

	// 手工末表只进入结算快照，不覆盖历史抄表台账或账单。
	var afterMeter MeterRecord
	if err := env.db.First(&afterMeter, current.ID).Error; err != nil {
		t.Fatal(err)
	}
	if afterMeter.Water != 30 || afterMeter.Elec != 300 || afterMeter.Gas != 20 {
		t.Fatalf("historical meter changed: %+v", afterMeter)
	}
	var afterBill Bill
	if err := env.db.First(&afterBill, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if afterBill.WaterNow != 30 || afterBill.ElecNow != 300 || afterBill.GasNow != 20 || afterBill.TotalAmount != 100 {
		t.Fatalf("historical bill changed: %+v", afterBill)
	}
}

func TestCheckoutSettlementRejectsInvalidManualReading(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-INVALID-READING", 1000, 0)
	tenantID := createCheckoutTestTenant(t, env, roomID, "校验租户", 1000)
	prior := MeterRecord{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-10", Water: 20, Elec: 200, Gas: 10}
	current := MeterRecord{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-11", Water: 30, Elec: 300, Gas: 20}
	if err := env.db.Create(&prior).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&current).Error; err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		reading map[string]interface{}
	}{
		{"negative water", map[string]interface{}{"water": -1, "elec": 300, "gas": 20}},
		{"water below previous", map[string]interface{}{"water": 19, "elec": 300, "gas": 20}},
		{"electricity below previous", map[string]interface{}{"water": 30, "elec": 199, "gas": 20}},
		{"gas below previous", map[string]interface{}{"water": 30, "elec": 300, "gas": 9}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/confirm", tenantID), map[string]interface{}{
				"move_out_date": "2026-11-30", "auto_calc_fees": true, "final_reading": tt.reading,
			})
			if w.Code != http.StatusBadRequest {
				t.Fatalf("confirm = %d, want 400 (%s)", w.Code, w.Body.String())
			}
		})
	}
	var count int64
	env.db.Model(&CheckoutSettlement{}).Where("tenant_id = ?", tenantID).Count(&count)
	if count != 0 {
		t.Fatalf("invalid readings created %d settlements", count)
	}
	var tenant Tenant
	env.db.First(&tenant, tenantID)
	if !tenant.Active {
		t.Fatal("invalid reading changed tenant state")
	}
}

func TestCheckoutSettlementManualReadingWithoutAutoCalcKeepsFees(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-MANUAL-FEE", 1000, 0)
	tenantID := createCheckoutTestTenant(t, env, roomID, "手工金额租户", 1000)
	prior := MeterRecord{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-10", Water: 20, Elec: 200, Gas: 10}
	current := MeterRecord{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-11", Water: 30, Elec: 300, Gas: 20}
	if err := env.db.Create(&prior).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&current).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/confirm", tenantID), map[string]interface{}{
		"move_out_date": "2026-11-30", "deposit_received": 1000,
		"water_fee": 12.34, "electricity_fee": 56.78, "gas_fee": 9.1,
		"auto_calc_fees": false,
		"final_reading":  map[string]interface{}{"water": 35, "elec": 320, "gas": 25},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", w.Code, w.Body.String())
	}
	var settlement CheckoutSettlement
	if err := env.db.First(&settlement, uint(num(field(t, decodeBody(t, w), "data", "settlement", "id")))).Error; err != nil {
		t.Fatal(err)
	}
	if settlement.WaterFee != 12.34 || settlement.ElectricityFee != 56.78 || settlement.GasFee != 9.1 {
		t.Fatalf("manual fees overwritten: %+v", settlement)
	}
	if settlement.FinalReading.Source != "manual" || settlement.FinalReading.Water != 35 {
		t.Fatalf("manual snapshot = %+v", settlement.FinalReading)
	}
}

func TestCheckoutSettlementRejectsInvalidTOUReading(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CS-INVALID-TOU", 1000, 0)
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	room.ElecTou = true
	if err := env.db.Save(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenantID := createCheckoutTestTenant(t, env, roomID, "峰谷校验租户", 1000)
	prior := MeterRecord{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-10", Water: 20, Elec: 200, Gas: 10}
	current := MeterRecord{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-11", Water: 30, Elec: 300, Gas: 20}
	if err := env.db.Create(&prior).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&current).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
		Period: "2026-11", RoomNo: "CS-INVALID-TOU", TenantName: "峰谷校验租户",
		WaterLast: 20, WaterNow: 30, ElecLast: 200, ElecNow: 300, GasLast: 10, GasNow: 20,
		WaterMode: waterModeMeter, WaterPrice: 5, ElecPrice: 1.2, GasPrice: 3.5,
		ElecTou: true, ElecPeakLast: 50, ElecPeakNow: 80, ElecValleyLast: 150, ElecValleyNow: 220,
		ElecPeakPrice: 1.5, ElecValleyPrice: 0.6, TotalAmount: 100, Payable: 100, PaidAmount: 100, Status: billStatusPaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/confirm", tenantID), map[string]interface{}{
		"move_out_date": "2026-11-30", "auto_calc_fees": true,
		"final_reading": map[string]interface{}{"water": 30, "elec": 280, "gas": 20, "elec_peak": 40, "elec_valley": 240},
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid TOU confirm = %d, want 400 (%s)", w.Code, w.Body.String())
	}
	var count int64
	env.db.Model(&CheckoutSettlement{}).Where("tenant_id = ?", tenantID).Count(&count)
	if count != 0 {
		t.Fatalf("invalid TOU reading created %d settlements", count)
	}
}

func TestCheckoutMeterReadingLegacyJSONCompatibility(t *testing.T) {
	var reading CheckoutMeterReading
	if err := json.Unmarshal([]byte(`{"water":88,"elec":555,"gas":26,"source":"meter_record","period":"2026-11","read_at":"2026-11-30","missing":false}`), &reading); err != nil {
		t.Fatal(err)
	}
	if reading.Water != 88 || reading.Elec != 555 || reading.Gas != 26 || reading.Source != "meter_record" {
		t.Fatalf("legacy reading = %+v", reading)
	}
	if reading.WaterLast != nil || reading.ElecLast != nil || reading.GasLast != nil || reading.WaterUsage != nil || reading.WaterPrice != nil {
		t.Fatalf("legacy JSON unexpectedly gained baseline fields: %+v", reading)
	}
}
