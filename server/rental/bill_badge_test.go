package rental

import (
	"net/http"
	"testing"
)

// 侧栏角标必须统计所有未结清账单，不能复用缴费提醒：缴费提醒会要求在租租户、
// 配置缴费日并落在提醒窗口内，这些条件都会让真实未结账单漏计。
func TestBillUnsettledCountCountsAllArrearsWithoutReminderSettings(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "BADGE-1", DefaultRent: 1000}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("create room: %v", err)
	}
	bills := []Bill{
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2026-10", RoomNo: room.RoomNo, TotalAmount: 1000, Payable: 1000, Status: billStatusUnpaid},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2026-11", RoomNo: room.RoomNo, TotalAmount: 1000, Payable: 1000, PaidAmount: 300, Status: billStatusPartial},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2026-12", RoomNo: room.RoomNo, TotalAmount: 1000, Payable: 1000, PaidAmount: 1000, Status: billStatusPaid},
	}
	if err := env.db.Create(&bills).Error; err != nil {
		t.Fatalf("create bills: %v", err)
	}

	w := env.do(http.MethodGet, "/api/rental/bills/unsettled-count", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("unsettled count: %d %s", w.Code, w.Body.String())
	}
	if got := num(field(t, decodeBody(t, w), "data", "count")); got != 2 {
		t.Fatalf("count = %v, want 2 unpaid/partial bills across periods", got)
	}
}

// 已转移来源单不再计入角标，避免自定义订单承接欠款后来源单与新单重复计数。
func TestBillUnsettledCountExcludesMergedSourceBills(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "BADGE-CO")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-02")
	body["settled_amount"] = 0
	customID, _ := createCustomOrderForTest(t, env, body)

	w := env.do(http.MethodGet, "/api/rental/bills/unsettled-count", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("unsettled count: %d %s", w.Code, w.Body.String())
	}
	if got := num(field(t, decodeBody(t, w), "data", "count")); got != 1 {
		t.Fatalf("count = %v, want only the custom order bill", got)
	}

	if err := env.db.Model(&Bill{}).Where("id = ?", customID).Update("status", billStatusPaid).Error; err != nil {
		t.Fatalf("settle custom order: %v", err)
	}
	w = env.do(http.MethodGet, "/api/rental/bills/unsettled-count", nil)
	if got := num(field(t, decodeBody(t, w), "data", "count")); got != 0 {
		t.Fatalf("count after settlement = %v, want 0", got)
	}
}

// 计数接口按台账隔离，并只要求账单查看权；不能为了角标额外要求统计分析权。
func TestBillUnsettledCountLedgerScopeAndPermission(t *testing.T) {
	env := setupEnv(t)
	other := newPersonalLedger(t, env, "badge-other")
	seedBadgeBill(t, env, env.personalLedger, env.adminID, "BADGE-A")
	seedBadgeBill(t, env, other.ledgerID, other.userID, "BADGE-B")

	if w := env.do(http.MethodGet, "/api/rental/bills/unsettled-count", nil); w.Code != http.StatusOK || num(field(t, decodeBody(t, w), "data", "count")) != 1 {
		t.Fatalf("admin count must only include visible ledger: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodGet, "/api/rental/bills/unsettled-count?ledger_id="+itoa(other.ledgerID), nil); w.Code != http.StatusForbidden {
		t.Fatalf("foreign ledger = %d, want 403", w.Code)
	}

	owner := newPersonalLedger(t, env, "badge-owner")
	shared := createSharedLedger(t, env, owner.token, "角标权限台账")
	seedBadgeBill(t, env, shared, owner.userID, "BADGE-S")
	viewer := newPersonalLedger(t, env, "badge-viewer")
	addActiveMember(t, env, shared, viewer.userID, ModulePerms{ModuleBills: PermView})
	if w := doJSON(env.r, http.MethodGet, "/api/rental/bills/unsettled-count?ledger_id="+itoa(shared), viewer.token, nil); w.Code != http.StatusOK || num(field(t, decodeBody(t, w), "data", "count")) != 1 {
		t.Fatalf("bills-only viewer count: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodGet, "/api/rental/stats?ledger_id="+itoa(shared), viewer.token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer must not need analytics permission for badge, stats = %d", w.Code)
	}

	meterOnly := newPersonalLedger(t, env, "badge-meter-only")
	addActiveMember(t, env, shared, meterOnly.userID, ModulePerms{ModuleMeters: PermView})
	if w := doJSON(env.r, http.MethodGet, "/api/rental/bills/unsettled-count?ledger_id="+itoa(shared), meterOnly.token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("meter-only member count = %d, want 403", w.Code)
	}
}

func seedBadgeBill(t *testing.T, env *testEnv, ledgerID, userID uint, roomNo string) {
	t.Helper()
	bill := Bill{
		UserID: userID, LedgerID: ledgerID, Period: "2026-12", RoomNo: roomNo,
		TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatalf("create badge bill: %v", err)
	}
}
