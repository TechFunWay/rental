package rental

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"smallgo/server/database"
)

func doBillPayRequest(t *testing.T, env *testEnv, method, path, token, requestID string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode bill pay request: %v", err)
		}
		payload = encoded
	}
	return serveBillPayRequest(env, method, path, token, requestID, payload)
}

func serveBillPayRequest(env *testEnv, method, path, token, requestID string, payload []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	if payload != nil {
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

func seedBillPayIdempotencyBill(t *testing.T, env *testEnv, roomNo string) (uint, uint) {
	t.Helper()
	room := seedBillRequestRoom(t, env, roomNo, 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	return billID, room.LedgerID
}

func TestBillPayIdempotentByBodyAndHeader(t *testing.T) {
	env := setupEnv(t)
	billID, ledgerID := seedBillPayIdempotencyBill(t, env, "PAY-IDEMPOTENT")
	path := fmt.Sprintf("/api/rental/bills/%d/pay?ledger_id=%d", billID, ledgerID)

	body := map[string]interface{}{"amount": 40, "note": " body key ", "request_id": "body-key"}
	w := doBillPayRequest(t, env, http.MethodPost, path, env.token, "ignored-header", body)
	if w.Code != http.StatusOK {
		t.Fatalf("first body-key pay: %d %s", w.Code, w.Body.String())
	}
	w = doBillPayRequest(t, env, http.MethodPost, path, env.token, "different-header", body)
	if w.Code != http.StatusOK {
		t.Fatalf("replayed body-key pay: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, path, map[string]interface{}{
		"amount": 10, "note": " body key ", "request_id": "body-key",
	})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不同的收款请求") {
		t.Fatalf("reused body key with different payload = %d, want 400: %s", w.Code, w.Body.String())
	}

	headerBody := map[string]interface{}{"amount": 25, "note": "header key"}
	w = doBillPayRequest(t, env, http.MethodPost, path, env.token, "header-key", headerBody)
	if w.Code != http.StatusOK {
		t.Fatalf("first header-key pay: %d %s", w.Code, w.Body.String())
	}
	w = doBillPayRequest(t, env, http.MethodPost, path, env.token, "header-key", headerBody)
	if w.Code != http.StatusOK {
		t.Fatalf("replayed header-key pay: %d %s", w.Code, w.Body.String())
	}
	// 同一幂等键从请求头改为请求体、收款内容不变时，也应命中同一次重放。
	w = env.do(http.MethodPost, path, map[string]interface{}{
		"amount": 25, "note": "header key", "request_id": "header-key",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("cross-source replay pay: %d %s", w.Code, w.Body.String())
	}

	var stored Bill
	if err := env.db.First(&stored, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(stored.PaidAmount, 65) || stored.Status != billStatusPartial {
		t.Fatalf("idempotent payments total = %+v, want paid=65 partial", stored)
	}
	var paymentCount, requestCount int64
	if err := env.db.Model(&Payment{}).Where("bill_id = ? AND org_id = ?", billID, ledgerID).Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&BillPaymentRequest{}).Where("bill_id = ? AND org_id = ?", billID, ledgerID).Count(&requestCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 2 || requestCount != 2 {
		t.Fatalf("payments/idempotency records = %d/%d, want 2/2", paymentCount, requestCount)
	}

	var successCount, replayCount int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_id = ? AND detail LIKE ?", billPayAuditAction, billID, `%"result":"success"%`).
		Count(&successCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_id = ? AND detail LIKE ?", billPayAuditAction, billID, `%"replayed":true%`).
		Count(&replayCount).Error; err != nil {
		t.Fatal(err)
	}
	if successCount != 5 || replayCount != 3 {
		t.Fatalf("pay audit success/replay = %d/%d, want 5/3", successCount, replayCount)
	}
}

func TestBillPayConcurrentSameRequestID(t *testing.T) {
	env := setupEnv(t)
	billID, ledgerID := seedBillPayIdempotencyBill(t, env, "PAY-CONCURRENT")
	path := fmt.Sprintf("/api/rental/bills/%d/pay?ledger_id=%d", billID, ledgerID)
	payload, err := json.Marshal(map[string]interface{}{
		"amount": 30, "note": "concurrent", "request_id": "same-request",
	})
	if err != nil {
		t.Fatal(err)
	}

	const workers = 8
	start := make(chan struct{})
	statuses := make(chan int, workers)
	bodies := make(chan string, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			w := serveBillPayRequest(env, http.MethodPost, path, env.token, "", payload)
			statuses <- w.Code
			bodies <- w.Body.String()
		}()
	}
	close(start)
	wg.Wait()
	close(statuses)
	close(bodies)
	for status := range statuses {
		if status != http.StatusOK {
			t.Fatalf("concurrent same-key pay = %d, want 200: %s", status, <-bodies)
		}
	}

	var stored Bill
	if err := env.db.First(&stored, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(stored.PaidAmount, 30) {
		t.Fatalf("concurrent replay paid amount = %v, want 30", stored.PaidAmount)
	}
	var paymentCount, requestCount int64
	if err := env.db.Model(&Payment{}).Where("bill_id = ? AND org_id = ?", billID, ledgerID).Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&BillPaymentRequest{}).Where("bill_id = ? AND org_id = ?", billID, ledgerID).Count(&requestCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 1 || requestCount != 1 {
		t.Fatalf("concurrent payments/idempotency records = %d/%d, want 1/1", paymentCount, requestCount)
	}
	var replayCount int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_id = ? AND detail LIKE ?", billPayAuditAction, billID, `%"replayed":true%`).
		Count(&replayCount).Error; err != nil {
		t.Fatal(err)
	}
	if replayCount != workers-1 {
		t.Fatalf("concurrent replay audit count = %d, want %d", replayCount, workers-1)
	}
}

func TestBillPayWithoutRequestIDIsAllowedAndAudited(t *testing.T) {
	env := setupEnv(t)
	billID, ledgerID := seedBillPayIdempotencyBill(t, env, "PAY-NO-KEY")
	path := fmt.Sprintf("/api/rental/bills/%d/pay?ledger_id=%d", billID, ledgerID)

	for _, amount := range []float64{10, 15} {
		w := env.do(http.MethodPost, path, map[string]interface{}{
			"amount": amount, "note": " no key ",
		})
		if w.Code != http.StatusOK {
			t.Fatalf("pay without request_id: %d %s", w.Code, w.Body.String())
		}
	}

	var stored Bill
	if err := env.db.First(&stored, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(stored.PaidAmount, 25) {
		t.Fatalf("no-key payments paid amount = %v, want 25", stored.PaidAmount)
	}
	var paymentCount, requestCount int64
	if err := env.db.Model(&Payment{}).Where("bill_id = ? AND org_id = ?", billID, ledgerID).Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&BillPaymentRequest{}).Where("bill_id = ? AND org_id = ?", billID, ledgerID).Count(&requestCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 2 || requestCount != 0 {
		t.Fatalf("no-key payments/idempotency records = %d/%d, want 2/0", paymentCount, requestCount)
	}

	var logs []database.AuditLog
	if err := env.db.Where("action = ? AND target_id = ?", billPayAuditAction, billID).Order("id ASC").Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 {
		t.Fatalf("no-key pay audit entries = %d, want 2", len(logs))
	}
	seenRequestIDs := map[string]bool{}
	for i, log := range logs {
		var detail billPayAuditDetail
		if err := json.Unmarshal([]byte(log.Detail), &detail); err != nil {
			t.Fatal(err)
		}
		if detail.RequestID == "" || detail.Result != "success" || detail.Note != "no key" {
			t.Fatalf("no-key audit detail = %+v", detail)
		}
		if seenRequestIDs[detail.RequestID] {
			t.Fatalf("no-key audit request_id reused: %q", detail.RequestID)
		}
		seenRequestIDs[detail.RequestID] = true
		wantAmount := []float64{10, 15}[i]
		if !almostEqual(detail.Amount, wantAmount) {
			t.Fatalf("no-key audit amount = %v, want %v", detail.Amount, wantAmount)
		}
	}
}

func TestBillPayFailedRequestDoesNotConsumeRequestID(t *testing.T) {
	env := setupEnv(t)
	billID, ledgerID := seedBillPayIdempotencyBill(t, env, "PAY-FAILED-KEY")
	path := fmt.Sprintf("/api/rental/bills/%d/pay?ledger_id=%d", billID, ledgerID)

	w := env.do(http.MethodPost, path, map[string]interface{}{
		"amount": 100000001, "request_id": "retryable-key",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid keyed pay = %d, want 400: %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, path, map[string]interface{}{
		"amount": 10, "request_id": "retryable-key",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("corrected pay with reused request_id: %d %s", w.Code, w.Body.String())
	}
	var paymentCount, requestCount int64
	if err := env.db.Model(&Payment{}).Where("bill_id = ? AND org_id = ?", billID, ledgerID).Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&BillPaymentRequest{}).Where("bill_id = ? AND org_id = ?", billID, ledgerID).Count(&requestCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 1 || requestCount != 1 {
		t.Fatalf("failed/corrected payments/idempotency records = %d/%d, want 1/1", paymentCount, requestCount)
	}
}
