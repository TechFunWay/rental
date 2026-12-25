package rental

// tenant_overview_test.go — 租户详情统计接口回归：
// 资料、累计入住天数、账单/收款汇总、每月水电用量、交租记录、已撤回收款排除、
// 老账单（tenant_id=0）兜底匹配与权限守卫。

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestTenantOverviewStatsAndMonthlyHistory(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "TOV01", 1000, 20, 30)
	var tenant Tenant
	if err := env.db.Where("room_id = ?", room.ID).First(&tenant).Error; err != nil {
		t.Fatalf("load tenant: %v", err)
	}
	billOct := createBillFor(t, env, room.ID, "2026-10")
	w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", uint(num(billOct["id"]))), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"water_last": 0, "water_now": 10, "water_price": 5,
		"elec_last": 100, "elec_now": 150, "elec_price": 1,
		"gas_last": 0, "gas_now": 4, "gas_price": 3,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update oct bill: %d %s", w.Code, w.Body.String())
	}
	billNov := createBillFor(t, env, room.ID, "2026-11")
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", uint(num(billNov["id"]))), map[string]interface{}{
		"room_id": room.ID, "period": "2026-11",
		"water_last": 10, "water_now": 25, "water_price": 5,
		"elec_last": 150, "elec_now": 210, "elec_price": 1,
		"gas_last": 4, "gas_now": 6, "gas_price": 3,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update nov bill: %d %s", w.Code, w.Body.String())
	}
	// 10 月收款 500（入账 500、实收 498、微信、张三），11 月未收。
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", uint(num(billOct["id"]))), map[string]interface{}{
		"amount": 500, "actual_amount": 498, "pay_method": "wechat", "payee": "张三",
		"paid_at": "2026-10-05T09:30",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pay oct: %d %s", w.Code, w.Body.String())
	}
	// 一条已撤回收款不应计入任何统计。
	revAt := time.Now().Add(-time.Hour)
	if err := env.db.Create(&Payment{
		UserID: env.adminID, LedgerID: env.personalLedger, BillID: uint(num(billOct["id"])),
		PaidAt: time.Now().Add(-2 * time.Hour), Amount: 999, Payee: "已撤回",
		Items: "[]", ReversedAt: &revAt,
	}).Error; err != nil {
		t.Fatalf("seed reversed payment: %v", err)
	}
	// 老账单 tenant_id=0：同房 + 同租户姓名仍应归入该租户。
	oldBill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, TenantID: 0,
		Period: "2026-09", RoomNo: room.RoomNo, TenantName: tenant.Name,
		Rent: 1000, TotalAmount: 1000, Payable: 1000, PaidAmount: 1000, Status: "paid",
	}
	if err := env.db.Create(&oldBill).Error; err != nil {
		t.Fatalf("seed old bill: %v", err)
	}
	// 同名但不同租户的记录不应混入（tenant_id 非本租户）。
	otherTenant := Tenant{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Name: "其他租户", Active: true}
	if err := env.db.Create(&otherTenant).Error; err != nil {
		t.Fatalf("seed other tenant: %v", err)
	}
	if err := env.db.Create(&Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, TenantID: otherTenant.ID,
		Period: "2026-11", RoomNo: room.RoomNo, TenantName: otherTenant.Name,
		Rent: 9999, TotalAmount: 9999, Payable: 9999, Status: "unpaid",
	}).Error; err != nil {
		t.Fatalf("seed other bill: %v", err)
	}

	// 固定入住 10 天（2026-10-01 ~ 2026-10-10，含首尾）方便断言累计天数；账单已建完再退租。
	if err := env.db.Model(&tenant).Updates(map[string]interface{}{
		"move_in_date": "2026-10-01", "move_out_date": "2026-10-10", "active": false,
	}).Error; err != nil {
		t.Fatalf("update tenant dates: %v", err)
	}

	if w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/overview", tenant.ID), "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous overview = %d, want 401", w.Code)
	}
	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/overview", tenant.ID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("overview: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	profile := data["tenant"].(map[string]interface{})
	if profile["name"] != tenant.Name || profile["room_no"] != "TOV01" {
		t.Fatalf("profile = %v", profile)
	}
	stats := data["stats"].(map[string]interface{})
	if num(stats["stay_days"]) != 10 || stats["stay_ongoing"] != false {
		t.Fatalf("stay = %v days / ongoing %v, want 10/false", stats["stay_days"], stats["stay_ongoing"])
	}
	// 3 张有效账单：2026-09（老单）、2026-10、2026-11；其他租户的 9999 不计入。
	if num(stats["bill_count"]) != 3 || num(stats["paid_bill_count"]) != 1 || num(stats["unpaid_bill_count"]) != 2 {
		t.Fatalf("bill counts = %v/%v/%v", stats["bill_count"], stats["paid_bill_count"], stats["unpaid_bill_count"])
	}
	if num(stats["water_usage"]) != 25 || num(stats["elec_usage"]) != 110 || num(stats["gas_usage"]) != 6 {
		t.Fatalf("usage totals = %v/%v/%v, want 25/110/6", stats["water_usage"], stats["elec_usage"], stats["gas_usage"])
	}
	if num(stats["payment_count"]) != 1 || stats["last_paid_at"] == nil {
		t.Fatalf("payment summary = %v / %v", stats["payment_count"], stats["last_paid_at"])
	}
	if num(stats["actual_received"]) < 498 {
		t.Fatalf("actual_received = %v, want at least 498 (reversed payment excluded)", stats["actual_received"])
	}
	if num(stats["arrears_total"]) <= 0 {
		t.Fatalf("arrears_total = %v, want > 0", stats["arrears_total"])
	}

	monthly := data["monthly"].([]interface{})
	if len(monthly) != 3 {
		t.Fatalf("monthly len = %d, want 3: %v", len(monthly), monthly)
	}
	nov := monthly[0].(map[string]interface{})
	if nov["period"] != "2026-11" || num(nov["water_usage"]) != 15 || num(nov["elec_usage"]) != 60 || num(nov["gas_usage"]) != 2 {
		t.Fatalf("nov row = %v", nov)
	}
	oct := monthly[1].(map[string]interface{})
	if oct["period"] != "2026-10" || num(oct["water_usage"]) != 10 || num(oct["paid_amount"]) != 500 {
		t.Fatalf("oct row = %v", oct)
	}
	if oct["paid_at"] == nil || len(oct["payees"].([]interface{})) != 1 || oct["payees"].([]interface{})[0] != "张三" {
		t.Fatalf("oct pay info = %v / %v", oct["paid_at"], oct["payees"])
	}
	sep := monthly[2].(map[string]interface{})
	if sep["period"] != "2026-09" {
		t.Fatalf("old bill not matched: %v", sep)
	}

	pays := data["payments"].([]interface{})
	if len(pays) != 1 {
		t.Fatalf("payments len = %d, want 1 (reversed excluded): %v", len(pays), pays)
	}
	pay := pays[0].(map[string]interface{})
	if pay["payee"] != "张三" || pay["pay_method_label"] != "微信转账" || num(pay["actual_amount"]) != 498 || pay["period"] != "2026-10" {
		t.Fatalf("payment row = %v", pay)
	}

	if w := env.do(http.MethodGet, "/api/rental/tenants/999999/overview", nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing tenant overview = %d, want 404", w.Code)
	}
}

func TestTenantStayDaysCalculation(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	active := &Tenant{Active: true, MoveInDate: "2026-12-01"}
	if got := tenantStayDays(active, now); got != 25 {
		t.Fatalf("active stay days = %d, want 25", got)
	}
	ended := &Tenant{Active: false, MoveInDate: "2026-10-01", MoveOutDate: "2026-10-10"}
	if got := tenantStayDays(ended, now); got != 10 {
		t.Fatalf("ended stay days = %d, want 10", got)
	}
	if got := tenantStayDays(&Tenant{Active: false, MoveInDate: "2026-10-01"}, now); got != 0 {
		t.Fatalf("ended without move_out should be 0, got %d", got)
	}
	if got := tenantStayDays(&Tenant{Active: true}, now); got != 0 {
		t.Fatalf("missing move_in should be 0, got %d", got)
	}
}

// 1000 条刚好不截断、1001 条才截断；同时覆盖老账单无流水时「最近交租」按核销时间兜底。
func TestTenantOverviewTruncationBoundary(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "TOV02", 1000, 20, 30)
	var tenant Tenant
	if err := env.db.Where("room_id = ?", room.ID).First(&tenant).Error; err != nil {
		t.Fatalf("load tenant: %v", err)
	}

	bills := make([]Bill, 0, 1000)
	for i := 0; i < 1000; i++ {
		period := fmt.Sprintf("%04d-%02d", 1900+i/12, i%12+1)
		bills = append(bills, Bill{
			UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, TenantID: tenant.ID,
			Period: period, RoomNo: room.RoomNo, TenantName: tenant.Name,
			Rent: 100, TotalAmount: 100, Payable: 100, PaidAmount: 0, Status: billStatusUnpaid,
		})
	}
	if err := env.db.CreateInBatches(&bills, 200).Error; err != nil {
		t.Fatalf("seed 1000 bills: %v", err)
	}
	bills = bills[:0]
	if err := env.db.Where("org_id = ? AND tenant_id = ?", env.personalLedger, tenant.ID).Order("id ASC").Find(&bills).Error; err != nil {
		t.Fatalf("reload bills: %v", err)
	}
	if len(bills) != 1000 {
		t.Fatalf("seeded bills = %d, want 1000", len(bills))
	}

	paidAt := time.Date(2024, 6, 1, 9, 0, 0, 0, time.Local)
	if err := env.db.Model(&Bill{}).Where("id = ?", bills[len(bills)-1].ID).Update("paid_at", paidAt).Error; err != nil {
		t.Fatalf("update legacy paid_at: %v", err)
	}

	check := func(wantBills, wantPayments int, wantBillTruncated, wantPaymentTruncated bool) map[string]interface{} {
		t.Helper()
		w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/overview", tenant.ID), nil)
		if w.Code != http.StatusOK {
			t.Fatalf("overview: %d %s", w.Code, w.Body.String())
		}
		data := field(t, decodeBody(t, w), "data").(map[string]interface{})
		stats := data["stats"].(map[string]interface{})
		monthly := data["monthly"].([]interface{})
		pays := data["payments"].([]interface{})
		if len(monthly) != wantBills || int(num(stats["bill_count"])) != wantBills {
			t.Fatalf("bills = %d / stats %v, want %d", len(monthly), stats["bill_count"], wantBills)
		}
		if len(pays) != wantPayments || int(num(stats["payment_count"])) != wantPayments {
			t.Fatalf("payments = %d / stats %v, want %d", len(pays), stats["payment_count"], wantPayments)
		}
		if data["truncated_bills"] != wantBillTruncated || data["truncated_payments"] != wantPaymentTruncated {
			t.Fatalf("truncated = %v/%v, want %v/%v", data["truncated_bills"], data["truncated_payments"], wantBillTruncated, wantPaymentTruncated)
		}
		return data
	}

	// 恰好 1000 条：不能误报截断；没有收款流水时最近交租回退老账单的 paid_at。
	data := check(1000, 0, false, false)
	stats := data["stats"].(map[string]interface{})
	if stats["last_paid_at"] == nil {
		t.Fatalf("legacy last_paid_at = nil, want fallback to bill.paid_at")
	}

	// 恰好 1000 笔有效收款：同样不能误报截断。
	payments := make([]Payment, 0, 1000)
	for i := range bills {
		payments = append(payments, Payment{
			UserID: env.adminID, LedgerID: env.personalLedger, BillID: bills[i].ID,
			PaidAt: time.Date(2020, 1, 1, 0, 0, i, 0, time.Local), Amount: 100, Payee: "边界测试", Items: "[]",
		})
	}
	if err := env.db.CreateInBatches(&payments, 200).Error; err != nil {
		t.Fatalf("seed 1000 payments: %v", err)
	}
	check(1000, 1000, false, false)

	// 各再加 1 条，超过上限才置截断标记，且保留最新一条。
	extraBill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, TenantID: tenant.ID,
		Period: "2030-01", RoomNo: room.RoomNo, TenantName: tenant.Name,
		Rent: 200, TotalAmount: 200, Payable: 200, PaidAmount: 100, Status: billStatusPartial,
	}
	if err := env.db.Create(&extraBill).Error; err != nil {
		t.Fatalf("seed extra bill: %v", err)
	}
	// 最早那张账单被账单上限排除后，它的 1 笔收款也随之不计入；再补 2 笔挂到仍在
	// 最近 1000 张账单内的最后一张老账单上，使有效收款达到 1001 笔，单独验证收款截断。
	extraPaidBillID := bills[len(bills)-1].ID
	for i := 0; i < 2; i++ {
		if err := env.db.Create(&Payment{
			UserID: env.adminID, LedgerID: env.personalLedger, BillID: extraPaidBillID,
			PaidAt: time.Date(2021, 1, 1, 12+i, 0, 0, 0, time.Local), Amount: 100, Payee: "边界测试", Items: "[]",
		}).Error; err != nil {
			t.Fatalf("seed extra payment %d: %v", i, err)
		}
	}
	data = check(1000, 1000, true, true)
	monthly := data["monthly"].([]interface{})
	if monthly[0].(map[string]interface{})["period"] != "2030-01" {
		t.Fatalf("latest monthly after truncation = %v, want 2030-01", monthly[0])
	}
	pays := data["payments"].([]interface{})
	if uint(num(pays[0].(map[string]interface{})["bill_id"])) != extraPaidBillID {
		t.Fatalf("latest payment after truncation = %v, want bill %d", pays[0], extraPaidBillID)
	}
}
