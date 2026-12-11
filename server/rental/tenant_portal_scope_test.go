// tenant_portal_scope_test.go — 门户可见范围的越权回归（v0.6.10 修复）：
// 「姓名快照为空 + 入住日期没填」这个组合曾让同房新租客看到前任的账单。
package rental

import (
	"fmt"
	"net/http"
	"testing"
)

func TestPortalBillsHidePreviousTenantWithoutMoveInDate(t *testing.T) {
	// 新租户没填入住日期（表单里是选填）
	f := newPortalFixture(t, "803", "新租客", "", "")
	ledger := f.env.personalLedger

	// 前任的账单：姓名快照为空（老库历史数据）
	legacyOthers := createBillWithTenant(t, f.env, f.roomID, ledger, "2026-01", "")
	// 自己的账单（姓名快照命中）
	mine := createBillWithTenant(t, f.env, f.roomID, ledger, "2026-04", "新租客")

	w := portalGet(f.env, f.tenant, "/api/rental/portal/bills?pageSize=50")
	if w.Code != http.StatusOK {
		t.Fatalf("读账单 = %d: %s", w.Code, w.Body.String())
	}
	ids := map[uint]bool{}
	for _, it := range f.env.items(decodeBody(t, w)) {
		ids[uint(it.(map[string]interface{})["id"].(float64))] = true
	}
	if !ids[mine] {
		t.Fatal("自己的账单必须可见")
	}
	if ids[legacyOthers] {
		t.Fatal("没有入住日期时，前任的空快照账单不该可见（下界要落到档案建立月/最早本人账单）")
	}

	// 收款记录走同一份可见范围（收款挂在账单上）：前任那张账单的收款也不能露
	pay := Payment{UserID: f.env.adminID, LedgerID: ledger, BillID: legacyOthers, Amount: 1000}
	if err := f.env.db.Create(&pay).Error; err != nil {
		t.Fatalf("seed payment: %v", err)
	}
	paid := Payment{UserID: f.env.adminID, LedgerID: ledger, BillID: mine, Amount: 1000}
	if err := f.env.db.Create(&paid).Error; err != nil {
		t.Fatalf("seed payment: %v", err)
	}
	w = portalGet(f.env, f.tenant, "/api/rental/portal/payments?pageSize=50")
	ids = map[uint]bool{}
	for _, it := range f.env.items(decodeBody(t, w)) {
		ids[uint(it.(map[string]interface{})["id"].(float64))] = true
	}
	if ids[pay.ID] {
		t.Error("前任账期的收款不该可见")
	}
	if !ids[paid.ID] {
		t.Error("自己账期的收款应可见")
	}
}

// TestPortalBillsFloorUsesFirstNamedBill：没填入住日期时，下界取「本房最早一张
// 姓名命中我的账单」——这样早于这条账单、但姓名快照为空的历史账单不会被误认为是
// 前任的（老库兼容），也不会把更早的前任账单放进来。
func TestPortalBillsFloorUsesFirstNamedBill(t *testing.T) {
	f := newPortalFixture(t, "804", "李四", "", "")
	ledger := f.env.personalLedger
	// 前任（更早的账期，空快照）
	oldOthers := createBillWithTenant(t, f.env, f.roomID, ledger, "2026-01", "")
	// 自己最早的一张（姓名命中）
	firstMine := createBillWithTenant(t, f.env, f.roomID, ledger, "2026-03", "李四")

	w := portalGet(f.env, f.tenant, "/api/rental/portal/bills?pageSize=50")
	ids := map[uint]bool{}
	for _, it := range f.env.items(decodeBody(t, w)) {
		ids[uint(it.(map[string]interface{})["id"].(float64))] = true
	}
	if !ids[firstMine] {
		t.Fatal("姓名命中的账单必须可见")
	}
	if ids[oldOthers] {
		t.Fatal("早于最早本人账单的空快照账单不该可见")
	}
}

func TestPortalShowsPostMoveOutCustomOrderOnlyToSourceTenant(t *testing.T) {
	f := newPortalFixture(t, "805", "甲", "2026-01-01", "2026-10-31")
	ledger := f.env.personalLedger
	source := createBillWithTenant(t, f.env, f.roomID, ledger, "2026-09", "甲")
	custom := createBillWithTenant(t, f.env, f.roomID, ledger, "2026-11", "乙")
	if err := f.env.db.Model(&Bill{}).Where("id = ?", custom).Updates(map[string]interface{}{
		"remark": customOrderRemark("甲的历史欠账", ""), "coverage_start": "2026-11-01", "coverage_end": "2026-11-30",
		"total_amount": 100, "payable": 100,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.Create(&CustomOrderSource{
		SourceBillID: source, CustomOrderBillID: custom, LedgerID: ledger, SourceSnapshot: "{}",
	}).Error; err != nil {
		t.Fatal(err)
	}
	payment := Payment{UserID: f.env.adminID, LedgerID: ledger, BillID: custom, Amount: 20}
	if err := f.env.db.Create(&payment).Error; err != nil {
		t.Fatal(err)
	}
	sourcePayment := Payment{UserID: f.env.adminID, LedgerID: ledger, BillID: source, Amount: 10}
	if err := f.env.db.Create(&sourcePayment).Error; err != nil {
		t.Fatal(err)
	}
	_, otherToken := addPortalTenantInRoom(t, f, "乙", "2026-11-01", "renter-805-other")

	ids := portalVisibleBillIDs(t, f.env, f.tenant)
	if !ids[custom] || ids[source] {
		t.Fatalf("source tenant bills = %v, want post-move-out custom order only", ids)
	}
	detail := portalGet(f.env, f.tenant, fmt.Sprintf("/api/rental/portal/bills/%d", custom))
	if detail.Code != http.StatusOK {
		t.Fatalf("source tenant custom order detail = %d: %s", detail.Code, detail.Body.String())
	}
	if got := field(t, decodeBody(t, detail), "data", "bill", "tenant_name"); got != "甲" {
		t.Fatalf("custom order tenant_name = %v, want source tenant only", got)
	}
	if got := portalVisiblePaymentIDs(t, f.env, f.tenant); !got[payment.ID] || got[sourcePayment.ID] {
		t.Fatalf("source tenant payments = %v, want custom order payment only", got)
	}

	otherIDs := portalVisibleBillIDs(t, f.env, otherToken)
	if otherIDs[custom] || otherIDs[source] {
		t.Fatalf("other tenant saw source tenant debt: %v", otherIDs)
	}
	if got := portalVisiblePaymentIDs(t, f.env, otherToken); got[payment.ID] || got[sourcePayment.ID] {
		t.Fatalf("other tenant saw source tenant payment: %v", got)
	}
	if w := portalGet(f.env, otherToken, fmt.Sprintf("/api/rental/portal/bills/%d", custom)); w.Code != http.StatusNotFound {
		t.Fatalf("other tenant custom order detail = %d, want 404", w.Code)
	}
}

func TestPortalHidesCustomOrderThatMixesTenants(t *testing.T) {
	f := newPortalFixture(t, "806", "甲", "2026-01-01", "2026-10-31")
	ledger := f.env.personalLedger
	sourceA := createBillWithTenant(t, f.env, f.roomID, ledger, "2026-09", "甲")
	sourceB := createBillWithTenant(t, f.env, f.roomID, ledger, "2026-11", "乙")
	custom := createBillWithTenant(t, f.env, f.roomID, ledger, "2026-12", "甲、乙")
	if err := f.env.db.Model(&Bill{}).Where("id = ?", custom).Update("remark", customOrderRemark("混合欠账", "")).Error; err != nil {
		t.Fatal(err)
	}
	for _, sourceID := range []uint{sourceA, sourceB} {
		if err := f.env.db.Create(&CustomOrderSource{
			SourceBillID: sourceID, CustomOrderBillID: custom, LedgerID: ledger, SourceSnapshot: "{}",
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	_, otherToken := addPortalTenantInRoom(t, f, "乙", "2026-11-01", "renter-806-other")

	for _, token := range []string{f.tenant, otherToken} {
		if ids := portalVisibleBillIDs(t, f.env, token); ids[custom] {
			t.Fatalf("mixed-tenant custom order leaked to a tenant: %v", ids)
		}
		if w := portalGet(f.env, token, fmt.Sprintf("/api/rental/portal/bills/%d", custom)); w.Code != http.StatusNotFound {
			t.Fatalf("mixed-tenant custom order detail = %d, want 404", w.Code)
		}
	}
}

func addPortalTenantInRoom(t *testing.T, f *portalFixture, name, moveIn, username string) (uint, string) {
	t.Helper()
	w := f.env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": f.roomID, "name": name, "move_in_date": moveIn,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create second tenant %s: %d %s", name, w.Code, w.Body.String())
	}
	tenantID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	uid, token := registerTenant(t, f.env, username)
	bindTenantAccount(t, f.env, f.landlord, tenantID, uid)
	return tenantID, token
}

func portalVisibleBillIDs(t *testing.T, env *testEnv, token string) map[uint]bool {
	t.Helper()
	w := portalGet(env, token, "/api/rental/portal/bills?pageSize=50")
	if w.Code != http.StatusOK {
		t.Fatalf("list portal bills: %d %s", w.Code, w.Body.String())
	}
	ids := make(map[uint]bool)
	for _, raw := range env.items(decodeBody(t, w)) {
		ids[uint(raw.(map[string]interface{})["id"].(float64))] = true
	}
	return ids
}

func portalVisiblePaymentIDs(t *testing.T, env *testEnv, token string) map[uint]bool {
	t.Helper()
	w := portalGet(env, token, "/api/rental/portal/payments?pageSize=50")
	if w.Code != http.StatusOK {
		t.Fatalf("list portal payments: %d %s", w.Code, w.Body.String())
	}
	ids := make(map[uint]bool)
	for _, raw := range env.items(decodeBody(t, w)) {
		ids[uint(raw.(map[string]interface{})["id"].(float64))] = true
	}
	return ids
}
