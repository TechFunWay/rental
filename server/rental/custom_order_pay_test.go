package rental

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"smallgo/server/database"
)

func doCustomOrderPayRequest(env *testEnv, method, path, token, requestID string, body interface{}) *httptest.ResponseRecorder {
	env.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			env.t.Fatalf("encode request: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if requestID != "" {
		req.Header.Set("X-Request-ID", requestID)
	}
	w := httptest.NewRecorder()
	env.r.ServeHTTP(w, req)
	return w
}

func customOrderPayPath(id uint) string {
	return fmt.Sprintf("/api/rental/custom-orders/%d/pay", id)
}

func TestCustomOrderPaySuccessAndAudit(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-PAY-OK")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 20, billStatusPartial)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	body["settled_amount"] = 30
	id, _ := createCustomOrderForTest(t, env, body)

	w := env.do(http.MethodPost, customOrderPayPath(id), map[string]interface{}{
		"amount": 20, "note": " 首次补收 ",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pay custom order: %d %s", w.Code, w.Body.String())
	}
	paid := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if paid["status"] != billStatusPartial || !almostEqual(num(paid["paid_amount"]), 50) ||
		!almostEqual(num(paid["payable"]), 80) {
		t.Fatalf("paid custom order = %+v, want partial paid=50 payable=80", paid)
	}

	var payments []Payment
	if err := env.db.Where("bill_id = ? AND org_id = ?", id, room.LedgerID).Order("id ASC").Find(&payments).Error; err != nil {
		t.Fatal(err)
	}
	if len(payments) != 2 || !almostEqual(payments[0].Amount, 30) || !almostEqual(payments[1].Amount, 20) {
		t.Fatalf("payments = %+v, want settlement 30 + payment 20", payments)
	}
	if payments[1].UserID != env.adminID || payments[1].LedgerID != room.LedgerID || payments[1].Note != "首次补收" {
		t.Fatalf("payment ownership/note = %+v", payments[1])
	}
	var sourceAfter Bill
	if err := env.db.First(&sourceAfter, source.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(sourceAfter.PaidAmount, 20) || sourceAfter.Status != billStatusPartial {
		t.Fatalf("source bill changed after custom order payment: %+v", sourceAfter)
	}

	w = env.do(http.MethodPost, customOrderPayPath(id), map[string]interface{}{
		"amount": 30, "note": "结清", "request_id": "pay-rest",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pay remaining custom order: %d %s", w.Code, w.Body.String())
	}
	paid = field(t, decodeBody(t, w), "data").(map[string]interface{})
	if paid["status"] != billStatusPaid || !almostEqual(num(paid["paid_amount"]), 80) {
		t.Fatalf("settled custom order = %+v, want paid paid=80", paid)
	}

	var logs []database.AuditLog
	if err := env.db.Where("action = ? AND target_id = ?", customOrderPayAuditAction, id).
		Order("id ASC").Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 {
		t.Fatalf("pay audit entries = %d, want 2", len(logs))
	}
	var detail customOrderAuditDetail
	if err := json.Unmarshal([]byte(logs[1].Detail), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Result != "success" || detail.RequestID != "pay-rest" || !almostEqual(detail.Amount, 30) ||
		detail.Note != "结清" || detail.BillID != id || detail.RoomID != room.ID {
		t.Fatalf("pay audit detail = %+v", detail)
	}
}

func TestCustomOrderPayKeepsGenericBillGuard(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-PAY-GUARD")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	id, _ := createCustomOrderForTest(t, env, customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03"))

	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", id), map[string]interface{}{"amount": 10})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "专用收款") {
		t.Fatalf("generic custom order pay = %d, want dedicated-route 400: %s", w.Code, w.Body.String())
	}
	var count int64
	if err := env.db.Model(&Payment{}).Where("bill_id = ?", id).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("generic pay created %d payments", count)
	}

	w = env.do(http.MethodPost, customOrderPayPath(id), map[string]interface{}{"amount": 10})
	if w.Code != http.StatusOK {
		t.Fatalf("dedicated custom order pay: %d %s", w.Code, w.Body.String())
	}
}

func TestCustomOrderPayRejectsCrossLedgerAndViewOnly(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-PAY-SCOPE")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	id, _ := createCustomOrderForTest(t, env, customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03"))
	stranger := newPersonalLedger(t, env, "custom-order-pay-stranger")

	w := doJSON(env.r, http.MethodPost, customOrderPayPath(id), stranger.token, map[string]interface{}{"amount": 10})
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-ledger pay = %d, want 404: %s", w.Code, w.Body.String())
	}
	var stored Bill
	if err := env.db.First(&stored, id).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(stored.PaidAmount, 0) {
		t.Fatalf("cross-ledger pay changed paid amount to %v", stored.PaidAmount)
	}

	sharedID := createSharedLedger(t, env, env.token, "自定义订单收款权限台账")
	sharedRoom := seedCustomOrderRoom(t, env, sharedID, env.adminID, "CO-PAY-VIEW")
	sharedSource := seedCustomOrderSourceBill(t, env, sharedRoom, "2026-01", 100, 0, billStatusUnpaid)
	sharedBody := customOrderRequestBody(sharedRoom.ID, []uint{sharedSource.ID}, "2026-03")
	w = doJSON(env.r, http.MethodPost, fmt.Sprintf("/api/rental/custom-orders?ledger_id=%d", sharedID), env.token, sharedBody)
	if w.Code != http.StatusOK {
		t.Fatalf("create shared custom order: %d %s", w.Code, w.Body.String())
	}
	sharedOrderID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	viewer := newPersonalLedger(t, env, "custom-order-pay-viewer")
	addActiveMember(t, env, sharedID, viewer.userID, ModulePerms{ModuleBills: PermView})
	w = doJSON(env.r, http.MethodPost, fmt.Sprintf("%s?ledger_id=%d", customOrderPayPath(sharedOrderID), sharedID),
		viewer.token, map[string]interface{}{"amount": 10})
	if w.Code != http.StatusForbidden {
		t.Fatalf("view-only pay = %d, want 403: %s", w.Code, w.Body.String())
	}
	var paymentCount int64
	if err := env.db.Model(&Payment{}).Where("bill_id = ?", sharedOrderID).Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 0 {
		t.Fatalf("view-only pay created %d payments", paymentCount)
	}
}

func TestCustomOrderPayRejectsInvalidAndExcessAmounts(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-PAY-AMOUNT")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	id, _ := createCustomOrderForTest(t, env, customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03"))

	for _, tc := range []struct {
		name string
		body map[string]interface{}
	}{
		{name: "missing", body: map[string]interface{}{}},
		{name: "zero", body: map[string]interface{}{"amount": 0}},
		{name: "negative", body: map[string]interface{}{"amount": -1}},
		{name: "not-number", body: map[string]interface{}{"amount": "10"}},
		{name: "over-total", body: map[string]interface{}{"amount": 100.01}},
		{name: "too-large", body: map[string]interface{}{"amount": 100000001}},
		{name: "invalid-item", body: map[string]interface{}{
			"amount": 10, "items": []map[string]interface{}{{"key": "missing", "name": "不存在", "amount": 10}},
		}},
		{name: "item-over-share", body: map[string]interface{}{
			"amount": 10, "items": []map[string]interface{}{{"key": fmt.Sprintf("custom-order-source:%d", source.ID), "name": "历史欠款", "amount": 10.01}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := env.do(http.MethodPost, customOrderPayPath(id), tc.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("invalid pay = %d, want 400: %s", w.Code, w.Body.String())
			}
		})
	}

	w := env.do(http.MethodPost, customOrderPayPath(id), map[string]interface{}{"amount": 30})
	if w.Code != http.StatusOK {
		t.Fatalf("partial pay: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, customOrderPayPath(id), map[string]interface{}{
		"amount": 70.01, "request_id": "finish-payment",
	})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "剩余欠款") {
		t.Fatalf("over-remaining pay = %d, want 400: %s", w.Code, w.Body.String())
	}
	var stored Bill
	if err := env.db.First(&stored, id).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(stored.PaidAmount, 30) || stored.Status != billStatusPartial {
		t.Fatalf("rejected excess payment changed bill: %+v", stored)
	}

	// 失败请求不占用幂等键；修正金额后可用同一 request_id 成功。
	w = env.do(http.MethodPost, customOrderPayPath(id), map[string]interface{}{
		"amount": 70, "request_id": "finish-payment",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("corrected pay with reused request_id: %d %s", w.Code, w.Body.String())
	}
}

func TestCustomOrderPayIdempotentByBodyAndHeader(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-PAY-IDEMPOTENT")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	id, _ := createCustomOrderForTest(t, env, customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03"))

	body := map[string]interface{}{"amount": 40, "note": " body key ", "request_id": "body-key"}
	w := doCustomOrderPayRequest(env, http.MethodPost, customOrderPayPath(id), env.token, "ignored-header", body)
	if w.Code != http.StatusOK {
		t.Fatalf("first body-key pay: %d %s", w.Code, w.Body.String())
	}
	w = doCustomOrderPayRequest(env, http.MethodPost, customOrderPayPath(id), env.token, "different-header", body)
	if w.Code != http.StatusOK {
		t.Fatalf("replayed body-key pay: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, customOrderPayPath(id), map[string]interface{}{
		"amount": 10, "note": " body key ", "request_id": "body-key",
	})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不同的收款请求") {
		t.Fatalf("reused body key with different payload = %d, want 400: %s", w.Code, w.Body.String())
	}

	headerBody := map[string]interface{}{"amount": 25, "note": "header key"}
	w = doCustomOrderPayRequest(env, http.MethodPost, customOrderPayPath(id), env.token, "header-key", headerBody)
	if w.Code != http.StatusOK {
		t.Fatalf("first header-key pay: %d %s", w.Code, w.Body.String())
	}
	w = doCustomOrderPayRequest(env, http.MethodPost, customOrderPayPath(id), env.token, "header-key", headerBody)
	if w.Code != http.StatusOK {
		t.Fatalf("replayed header-key pay: %d %s", w.Code, w.Body.String())
	}

	var stored Bill
	if err := env.db.First(&stored, id).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(stored.PaidAmount, 65) || stored.Status != billStatusPartial {
		t.Fatalf("idempotent payments total = %+v, want paid=65 partial", stored)
	}
	var paymentCount, requestCount int64
	if err := env.db.Model(&Payment{}).Where("bill_id = ?", id).Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&CustomOrderPaymentRequest{}).Where("bill_id = ?", id).Count(&requestCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 2 || requestCount != 2 {
		t.Fatalf("payments/idempotency records = %d/%d, want 2/2", paymentCount, requestCount)
	}

	var successCount, replayCount int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_id = ? AND detail LIKE ?", customOrderPayAuditAction, id, `%"result":"success"%`).
		Count(&successCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_id = ? AND detail LIKE ?", customOrderPayAuditAction, id, `%"replayed":true%`).
		Count(&replayCount).Error; err != nil {
		t.Fatal(err)
	}
	if successCount != 4 || replayCount != 2 {
		t.Fatalf("pay audit success/replay = %d/%d, want 4/2", successCount, replayCount)
	}
}
