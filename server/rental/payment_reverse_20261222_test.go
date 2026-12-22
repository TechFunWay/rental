package rental

// payment_reverse_20261222_test.go — 收款撤回（点错收款退回未缴）回归：
//  1. 撤回一笔收款 → 已收/状态/收款时间/项目分摊/统计全部回到该笔之前；
//  2. 多次收款后只撤其中一笔 → 剩余有效收款保留；
//  3. 上期欠款被撤回到期后，后续账单 carry_in/payable/status 一起重算；
//  4. 必须填理由、长度上限、幂等重放、不能重复撤回。

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"smallgo/server/database"
)

func rentalPayItems(amount float64) []map[string]interface{} {
	return []map[string]interface{}{{"key": feeKeyRent, "name": "租金", "amount": amount}}
}

func billDetailForTest(t *testing.T, env *testEnv, billID uint) (map[string]interface{}, []interface{}) {
	t.Helper()
	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", billID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("bill detail: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	return data, data["payments"].([]interface{})
}

func reversePaymentForTest(t *testing.T, env *testEnv, paymentID uint, body map[string]interface{}) *testResp {
	t.Helper()
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/payments/%d/reverse?ledger_id=%d", paymentID, env.personalLedger), body)
	return &testResp{code: w.Code, body: w.Body.String()}
}

type testResp struct {
	code int
	body string
}

func TestPaymentReverseRestoresBillBeforeState(t *testing.T) {
	env := setupEnv(t)
	if err := env.db.Model(&database.User{}).Where("id = ?", env.adminID).Update("display_name", "房东乙").Error; err != nil {
		t.Fatal(err)
	}
	room := seedBillRequestRoom(t, env, "REV01", 1000, 0, 0)
	bill := createBillFor(t, env, room.ID, "2026-08")
	billID := uint(num(bill["id"]))

	// 第一笔 600（有实收 550 抹零、收款人张会计、收款时间 9:00），第二笔 400。
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
		"amount": 600, "items": rentalPayItems(600), "paid_at": "2026-08-05T09:00", "payee": "张会计",
		"actual_amount": 550, "pay_method": "wechat",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("first pay: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
		"amount": 400, "items": rentalPayItems(400), "paid_at": "2026-08-06T10:30", "payee": "前台小李",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("second pay: %d %s", w.Code, w.Body.String())
	}
	before, payments := billDetailForTest(t, env, billID)
	if len(payments) != 2 {
		t.Fatalf("payments = %v", payments)
	}
	if got := num(before["bill"].(map[string]interface{})["paid_amount"]); !almostEqual(got, 1000) {
		t.Fatalf("before paid_amount = %v", got)
	}
	// 取到第二笔收款 ID（倒序第一条）。
	second := payments[0].(map[string]interface{})
	secondID := uint(num(second["id"]))
	if !almostEqual(num(second["amount"]), 400) {
		t.Fatalf("second payment = %v", second)
	}

	// 撤回第二笔 400。
	resp := reversePaymentForTest(t, env, secondID, map[string]interface{}{"reason": "点错账单", "request_id": "rev-test-1"})
	if resp.code != http.StatusOK {
		t.Fatalf("reverse: %d %s", resp.code, resp.body)
	}
	after, paymentsAfter := billDetailForTest(t, env, billID)
	billAfter := after["bill"].(map[string]interface{})
	if !almostEqual(num(billAfter["paid_amount"]), 600) || billAfter["status"] != billStatusPartial {
		t.Fatalf("after reverse paid/status = %v/%v, want 600/partial", billAfter["paid_amount"], billAfter["status"])
	}
	paidAt, _ := billAfter["paid_at"].(string)
	if !strings.Contains(paidAt, "2026-08-05T09:00") {
		t.Fatalf("after reverse bill paid_at = %v, want first payment's time", billAfter["paid_at"])
	}
	var rentArrears float64
	for _, raw := range after["items"].([]interface{}) {
		it := raw.(map[string]interface{})
		if it["key"] == feeKeyRent {
			rentArrears = num(it["arrears"])
		}
	}
	if !almostEqual(rentArrears, 400) {
		t.Fatalf("after reverse rent arrears = %v, want 400", rentArrears)
	}
	if len(paymentsAfter) != 2 {
		t.Fatalf("reversed payment should be kept: %v", paymentsAfter)
	}
	rev := paymentsAfter[0].(map[string]interface{})
	if rev["reversed_at"] == nil || rev["reverse_reason"] != "点错账单" || rev["reversed_by_name"] != "房东乙" {
		t.Fatalf("reversed record = %v", rev)
	}
	if !almostEqual(num(rev["amount"]), 400) || !almostEqual(num(rev["actual_amount"]), 400) {
		t.Fatalf("reversed record amount mutated: %v", rev)
	}
	// 原收款时间保留，账单的最近有效收款时间回到第一笔。
	if !strings.Contains(fmt.Sprint(rev["paid_at"]), "2026-08-06T10:30") {
		t.Fatalf("reversed record paid_at = %v, want preserved", rev["paid_at"])
	}

	// 收款列表 / 合计：记录仍可查，但不计入合计。
	lw := env.do(http.MethodGet, "/api/rental/payments?pageSize=20", nil)
	if lw.Code != http.StatusOK {
		t.Fatalf("payment list: %d %s", lw.Code, lw.Body.String())
	}
	list := field(t, decodeBody(t, lw), "data").(map[string]interface{})
	var foundReversed bool
	for _, raw := range list["items"].([]interface{}) {
		row := raw.(map[string]interface{})
		if uint(num(row["id"])) == secondID {
			foundReversed = row["reversed_at"] != nil && row["reverse_reason"] == "点错账单"
		}
	}
	if !foundReversed {
		t.Fatalf("payment list does not expose reversed record: %v", list["items"])
	}
	if !almostEqual(num(list["summary"].(map[string]interface{})["paid"]), 600) {
		t.Fatalf("payment list summary paid = %v, want 600", list["summary"])
	}

	// 统计：本月收入只算有效收款。
	aw := env.do(http.MethodGet, "/api/rental/analytics?months=12", nil)
	if aw.Code != http.StatusOK {
		t.Fatalf("analytics: %d %s", aw.Code, aw.Body.String())
	}
	var received float64 = -1
	for _, raw := range field(t, decodeBody(t, aw), "data", "series").([]interface{}) {
		row := raw.(map[string]interface{})
		if row["period"] == "2026-08" {
			received = num(row["received"])
		}
	}
	if !almostEqual(received, 600) {
		t.Fatalf("analytics 2026-08 received = %v, want 600 (reversed excluded)", received)
	}

	// 再把第一笔也撤回 → 回到未缴：已收 0、状态 unpaid、PaidAt 清空、欠缴 1000。
	first := paymentsAfter[1].(map[string]interface{})
	firstID := uint(num(first["id"]))
	resp = reversePaymentForTest(t, env, firstID, map[string]interface{}{"reason": "金额录错"})
	if resp.code != http.StatusOK {
		t.Fatalf("reverse first: %d %s", resp.code, resp.body)
	}
	final, _ := billDetailForTest(t, env, billID)
	fb := final["bill"].(map[string]interface{})
	if !almostEqual(num(fb["paid_amount"]), 0) || fb["status"] != billStatusUnpaid {
		t.Fatalf("final paid/status = %v/%v, want 0/unpaid", fb["paid_amount"], fb["status"])
	}
	if fb["paid_at"] != nil {
		t.Fatalf("final paid_at = %v, want nil", fb["paid_at"])
	}
	for _, raw := range final["items"].([]interface{}) {
		it := raw.(map[string]interface{})
		if !almostEqual(num(it["arrears"]), 1000) {
			t.Fatalf("final item %v arrears=%v, want 1000", it["key"], it["arrears"])
		}
	}
}

func TestPaymentReverseRecomputesCarryoverChain(t *testing.T) {
	env := setupEnv(t)
	enableCarryover(t, env)
	room := seedBillRequestRoom(t, env, "REV02", 1000, 0, 0)
	jan := createBillFor(t, env, room.ID, "2026-01")
	janID := uint(num(jan["id"]))
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", janID), map[string]interface{}{
		"amount": 1000, "items": rentalPayItems(1000), "paid_at": "2026-01-05T09:00",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pay jan: %d %s", w.Code, w.Body.String())
	}
	feb := createBillFor(t, env, room.ID, "2026-02")
	if !almostEqual(num(feb["carry_in"]), 0) || !almostEqual(num(feb["payable"]), 1000) {
		t.Fatalf("feb before reverse carry/payable = %v/%v, want 0/1000", feb["carry_in"], feb["payable"])
	}
	_, payments := billDetailForTest(t, env, janID)
	payID := uint(num(payments[0].(map[string]interface{})["id"]))
	resp := reversePaymentForTest(t, env, payID, map[string]interface{}{"reason": "点错账期"})
	if resp.code != http.StatusOK {
		t.Fatalf("reverse jan: %d %s", resp.code, resp.body)
	}
	janAfter := env.fetchBill("2026-01", room.RoomNo)
	if janAfter["status"] != billStatusUnpaid || !almostEqual(num(janAfter["paid_amount"]), 0) {
		t.Fatalf("jan after reverse = %v/%v", janAfter["paid_amount"], janAfter["status"])
	}
	febAfter := env.fetchBill("2026-02", room.RoomNo)
	if !almostEqual(num(febAfter["carry_in"]), 1000) || !almostEqual(num(febAfter["payable"]), 2000) {
		t.Fatalf("feb after reverse carry/payable = %v/%v, want 1000/2000", febAfter["carry_in"], febAfter["payable"])
	}
	if febAfter["status"] != billStatusUnpaid {
		t.Fatalf("feb after reverse status = %v", febAfter["status"])
	}
}

func TestPaymentReverseValidationAndIdempotency(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "REV03", 1000, 0, 0)
	bill := createBillFor(t, env, room.ID, "2026-08")
	billID := uint(num(bill["id"]))
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
		"amount": 1000, "items": rentalPayItems(1000),
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pay: %d %s", w.Code, w.Body.String())
	}
	_, payments := billDetailForTest(t, env, billID)
	payID := uint(num(payments[0].(map[string]interface{})["id"]))

	for _, body := range []map[string]interface{}{
		{"reason": ""},
		{"reason": "   "},
		{"reason": strings.Repeat("理", 201)},
	} {
		resp := reversePaymentForTest(t, env, payID, body)
		if resp.code != http.StatusBadRequest {
			t.Fatalf("invalid reason %v should 400: %d %s", body, resp.code, resp.body)
		}
	}

	// 第一次撤回 + 同 request_id 重放：不能再减一次。
	body := map[string]interface{}{"reason": "重复登记", "request_id": "idem-reverse-1"}
	resp := reversePaymentForTest(t, env, payID, body)
	if resp.code != http.StatusOK {
		t.Fatalf("reverse: %d %s", resp.code, resp.body)
	}
	resp = reversePaymentForTest(t, env, payID, body)
	if resp.code != http.StatusOK || !strings.Contains(resp.body, "\"replayed\":true") {
		t.Fatalf("replay should 200 replayed=true: %d %s", resp.code, resp.body)
	}
	d, _ := billDetailForTest(t, env, billID)
	if !almostEqual(num(d["bill"].(map[string]interface{})["paid_amount"]), 0) {
		t.Fatalf("replay changed paid_amount: %v", d["bill"])
	}
	// 不同请求再撤同一笔 → 明确拒绝。
	resp = reversePaymentForTest(t, env, payID, map[string]interface{}{"reason": "再撤一次", "request_id": "idem-reverse-2"})
	if resp.code != http.StatusBadRequest || !strings.Contains(resp.body, "已撤回") {
		t.Fatalf("second reverse should 400: %d %s", resp.code, resp.body)
	}
}

// 撤回后不该再算「有收款记录」：账单可在已无有效收款时删除，租户删除保护也不拦住。
func TestPaymentReverseUnblocksBillDelete(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "REV04", 1000, 0, 0)
	bill := createBillFor(t, env, room.ID, "2026-08")
	billID := uint(num(bill["id"]))
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
		"amount": 1000, "items": rentalPayItems(1000),
	}); w.Code != http.StatusOK {
		t.Fatalf("pay: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/bills/%d", billID), nil); w.Code == http.StatusOK {
		t.Fatalf("bill with active payment should not be deletable")
	}
	_, payments := billDetailForTest(t, env, billID)
	payID := uint(num(payments[0].(map[string]interface{})["id"]))
	if resp := reversePaymentForTest(t, env, payID, map[string]interface{}{"reason": "点错账单"}); resp.code != http.StatusOK {
		t.Fatalf("reverse: %d %s", resp.code, resp.body)
	}
	if w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/bills/%d", billID), nil); w.Code != http.StatusOK {
		t.Fatalf("bill without active payment should be deletable after reverse: %d %s", w.Code, w.Body.String())
	}
}
