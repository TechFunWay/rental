package rental

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestBillUpdatePreservesLegacyExtraAmountWithoutItems(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "F02", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"extra_items": []map[string]interface{}{{"key": "old_extra", "name": "旧自定义费", "amount": 75}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	bill := field(t, decodeBody(t, w), "data").(map[string]interface{})
	billID := uint(num(bill["id"]))
	if err := env.db.Where("bill_id = ?", billID).Delete(&BillItem{}).Error; err != nil {
		t.Fatalf("simulate legacy missing items: %v", err)
	}

	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "extra_items": []interface{}{},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update legacy bill: %d %s", w.Code, w.Body.String())
	}
	updated := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if !almostEqual(num(updated["extra_amount"]), 75) || !almostEqual(num(updated["total_amount"]), 1125) {
		t.Fatalf("legacy extra/total = %v/%v, want 75/1125", updated["extra_amount"], updated["total_amount"])
	}
	var legacy BillItem
	if err := env.db.Where("bill_id = ? AND fee_key = ?", billID, legacyExtraFeeKey).First(&legacy).Error; err != nil {
		t.Fatalf("legacy placeholder item not persisted: %v", err)
	}
	if !almostEqual(legacy.Amount, 75) {
		t.Fatalf("legacy placeholder amount = %v, want 75", legacy.Amount)
	}
}

func TestBillContactsRequireTenantsView(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "F03", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{"room_id": room.ID, "period": "2026-10"})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	workerID, workerToken := mkUser(t, env, "bill-only-worker", UserStatusActive)
	addActiveMember(t, env, room.LedgerID, workerID, ModulePerms{ModuleBills: PermView})
	ledgerQ := fmt.Sprintf("?ledger_id=%d", room.LedgerID)

	w = doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/bills/%d%s", billID, ledgerQ), workerToken, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("detail without tenants view: %d %s", w.Code, w.Body.String())
	}
	detailBill := field(t, decodeBody(t, w), "data", "bill").(map[string]interface{})
	if _, exists := detailBill["tenant_contacts"]; exists {
		t.Fatalf("detail leaked tenant_contacts: %#v", detailBill["tenant_contacts"])
	}

	w = doJSON(env.r, http.MethodPost, "/api/rental/bills/preview"+ledgerQ, workerToken, map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("preview without tenants view: %d %s", w.Code, w.Body.String())
	}
	previewBill := field(t, decodeBody(t, w), "data", "bill").(map[string]interface{})
	if _, exists := previewBill["tenant_contacts"]; exists {
		t.Fatalf("preview leaked tenant_contacts: %#v", previewBill["tenant_contacts"])
	}

	w = doJSON(env.r, http.MethodPost, "/api/rental/bills/preview"+ledgerQ, workerToken, map[string]interface{}{
		"room_id": room.ID, "period": "2026-11",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("new preview without tenants view: %d %s", w.Code, w.Body.String())
	}
	newPreviewBill := field(t, decodeBody(t, w), "data", "bill").(map[string]interface{})
	if _, exists := newPreviewBill["tenant_contacts"]; exists {
		t.Fatalf("new preview leaked tenant_contacts: %#v", newPreviewBill["tenant_contacts"])
	}

	w = doJSON(env.r, http.MethodGet, "/api/rental/bills/receipts"+ledgerQ, workerToken, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("receipts without tenants view: %d %s", w.Code, w.Body.String())
	}
	rows, _ := field(t, decodeBody(t, w), "data", "bills").([]interface{})
	if len(rows) != 1 {
		t.Fatalf("receipt rows = %d, want 1", len(rows))
	}
	receiptBill := rows[0].(map[string]interface{})["bill"].(map[string]interface{})
	if _, exists := receiptBill["tenant_contacts"]; exists {
		t.Fatalf("receipt leaked tenant_contacts: %#v", receiptBill["tenant_contacts"])
	}
}

func TestBillCreateDefaultCoverageRejectsPaidHistoricalOverlap(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "F04", 1000, 20, 30)
	createHistoricalBillForCoverage(t, env, room.ID, "2026-09", "2026-09-01", "2026-11-30", true)

	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-11",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("default coverage overlap = %d, want 400: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "重叠") {
		t.Fatalf("overlap error must be explicit: %s", w.Body.String())
	}
	var count int64
	if err := env.db.Model(&Bill{}).Where("room_id = ?", room.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("overlapping bill persisted, count = %d", count)
	}
}

func TestBillCreateRollsBackWhenDetailOrMeterWriteFails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		table  string
		action string
	}{
		{name: "明细写入失败", table: "bill_items", action: "INSERT"},
		{name: "抄表写入失败", table: "meter_records", action: "INSERT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupEnv(t)
			room := seedBillRequestRoom(t, env, "F07-"+tc.table, 1000, 20, 30)
			trigger := fmt.Sprintf("CREATE TRIGGER fail_bill_%s_%s BEFORE %s ON %s BEGIN SELECT RAISE(FAIL, 'forced failure'); END;", tc.table, tc.action, tc.action, tc.table)
			if err := env.db.Exec(trigger).Error; err != nil {
				t.Fatalf("create failure trigger: %v", err)
			}
			w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{"room_id": room.ID, "period": "2026-10"})
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("create with %s failure = %d, want 500: %s", tc.name, w.Code, w.Body.String())
			}
			for _, model := range []interface{}{&Bill{}, &BillItem{}, &MeterRecord{}} {
				var count int64
				if err := env.db.Model(model).Count(&count).Error; err != nil {
					t.Fatal(err)
				}
				if count != 0 {
					t.Fatalf("%T partially persisted after rollback: %d", model, count)
				}
			}
		})
	}
}

func TestBillUpdateRollsBackWhenDetailWriteFails(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "F07-UPDATE", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{"room_id": room.ID, "period": "2026-10"})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	if err := env.db.Exec("CREATE TRIGGER fail_bill_item_update BEFORE INSERT ON bill_items BEGIN SELECT RAISE(FAIL, 'forced failure'); END;").Error; err != nil {
		t.Fatal(err)
	}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "rent": 2000, "water_now": 12,
	})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("update with detail failure = %d, want 500: %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.First(&bill, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(bill.Rent, 1000) || !almostEqual(bill.WaterNow, 0) {
		t.Fatalf("bill partially updated after rollback: rent=%v water_now=%v", bill.Rent, bill.WaterNow)
	}
	var meter MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2026-10").First(&meter).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(meter.Water, 0) {
		t.Fatalf("meter partially updated after rollback: water=%v", meter.Water)
	}
}

func TestBillUpdateRollsBackWhenDetailDeleteFails(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "F07-UPDATE-DELETE", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{"room_id": room.ID, "period": "2026-10"})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	if err := env.db.Exec("CREATE TRIGGER fail_bill_item_rebuild_delete BEFORE DELETE ON bill_items BEGIN SELECT RAISE(FAIL, 'forced failure'); END;").Error; err != nil {
		t.Fatal(err)
	}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "rent": 2000,
	})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("update with detail delete failure = %d, want 500: %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.First(&bill, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(bill.Rent, 1000) {
		t.Fatalf("bill partially updated after detail delete failure: rent=%v", bill.Rent)
	}
}

func TestBillDeleteRollsBackWhenDetailDeleteFails(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "F07-DELETE", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{"room_id": room.ID, "period": "2026-10"})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	if err := env.db.Exec("CREATE TRIGGER fail_bill_item_delete BEFORE DELETE ON bill_items BEGIN SELECT RAISE(FAIL, 'forced failure'); END;").Error; err != nil {
		t.Fatal(err)
	}
	w = env.do(http.MethodDelete, fmt.Sprintf("/api/rental/bills/%d", billID), nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("delete with detail failure = %d, want 500: %s", w.Code, w.Body.String())
	}
	var count int64
	if err := env.db.Model(&Bill{}).Where("id = ?", billID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("bill deletion was not rolled back, count = %d", count)
	}
}

func TestBillDeleteRejectsPaidAndPartialBills(t *testing.T) {
	for _, tc := range []struct {
		name       string
		full       bool
		wantStatus string
	}{
		{name: "partial", wantStatus: billStatusPartial},
		{name: "paid", full: true, wantStatus: billStatusPaid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupEnv(t)
			room := seedBillRequestRoom(t, env, "DELETE-"+tc.name, 1000, 20, 30)
			w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
				"room_id": room.ID, "period": "2026-10",
			})
			if w.Code != http.StatusOK {
				t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
			}
			bill := field(t, decodeBody(t, w), "data").(map[string]interface{})
			billID := uint(num(bill["id"]))
			payAmount := round2(num(bill["total_amount"]) / 2)
			if tc.full {
				payAmount = num(bill["total_amount"])
			}

			w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
				"amount": payAmount,
			})
			if w.Code != http.StatusOK {
				t.Fatalf("pay bill: %d %s", w.Code, w.Body.String())
			}

			w = env.do(http.MethodDelete, fmt.Sprintf("/api/rental/bills/%d", billID), nil)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("delete paid bill = %d, want 400: %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "收款") || !strings.Contains(w.Body.String(), "不能删除") {
				t.Fatalf("delete error must explain payment protection: %s", w.Body.String())
			}

			var stored Bill
			if err := env.db.First(&stored, billID).Error; err != nil {
				t.Fatalf("paid bill was deleted: %v", err)
			}
			if stored.Status != tc.wantStatus || !almostEqual(stored.PaidAmount, payAmount) {
				t.Fatalf("paid bill changed after rejected delete: status=%s paid=%v", stored.Status, stored.PaidAmount)
			}
			var payments []Payment
			if err := env.db.Where("bill_id = ? AND org_id = ?", billID, room.LedgerID).Find(&payments).Error; err != nil {
				t.Fatal(err)
			}
			if len(payments) != 1 || !almostEqual(payments[0].Amount, payAmount) {
				t.Fatalf("payment history changed after rejected delete: %#v", payments)
			}
		})
	}
}

func TestBillDeleteAllowsUnpaidBill(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "DELETE-UNPAID", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))

	w = env.do(http.MethodDelete, fmt.Sprintf("/api/rental/bills/%d", billID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete unpaid bill: %d %s", w.Code, w.Body.String())
	}
	var billCount, itemCount int64
	if err := env.db.Model(&Bill{}).Where("id = ?", billID).Count(&billCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&BillItem{}).Where("bill_id = ?", billID).Count(&itemCount).Error; err != nil {
		t.Fatal(err)
	}
	if billCount != 0 || itemCount != 0 {
		t.Fatalf("rows remain after unpaid bill delete: bills=%d items=%d", billCount, itemCount)
	}
}

func TestBillDeleteOtherLedgerRemainsForbidden(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "DELETE-SCOPE", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{"amount": 100})
	if w.Code != http.StatusOK {
		t.Fatalf("pay bill: %d %s", w.Code, w.Body.String())
	}
	other := newPersonalLedger(t, env, "delete-other-ledger")

	for _, tc := range []struct {
		name string
		path string
		want int
	}{
		{name: "implicit scope", path: fmt.Sprintf("/api/rental/bills/%d", billID), want: http.StatusNotFound},
		{name: "explicit foreign ledger", path: fmt.Sprintf("/api/rental/bills/%d?ledger_id=%d", billID, room.LedgerID), want: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := doJSON(env.r, http.MethodDelete, tc.path, other.token, nil)
			if w.Code != tc.want {
				t.Fatalf("cross-ledger delete = %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}

	var billCount, paymentCount int64
	if err := env.db.Model(&Bill{}).Where("id = ? AND org_id = ?", billID, room.LedgerID).Count(&billCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Payment{}).Where("bill_id = ? AND org_id = ?", billID, room.LedgerID).Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if billCount != 1 || paymentCount != 1 {
		t.Fatalf("cross-ledger delete changed data: bills=%d payments=%d", billCount, paymentCount)
	}
}

func TestBillPaymentRejectsDuplicateItemKeysOverCharge(t *testing.T) {
	for _, tc := range []struct {
		name  string
		items []map[string]interface{}
	}{
		{
			name: "duplicate key",
			items: []map[string]interface{}{
				{"key": feeKeyRent, "name": "租金", "amount": 600},
				{"key": feeKeyRent, "name": "租金", "amount": 600},
			},
		},
		{
			name: "same key different name",
			items: []map[string]interface{}{
				{"key": feeKeyRent, "name": "租金甲", "amount": 600},
				{"key": feeKeyRent, "name": "租金乙", "amount": 600},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupEnv(t)
			room := seedBillRequestRoom(t, env, "PAY-DUP-"+tc.name, 1000, 20, 30)
			w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
				"room_id": room.ID, "period": "2026-10",
			})
			if w.Code != http.StatusOK {
				t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
			}
			billID := uint(num(field(t, decodeBody(t, w), "data", "id")))

			w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
				"amount": 1200, "items": tc.items,
			})
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "超过该项目欠缴金额") {
				t.Fatalf("duplicate item overcharge = %d, want explicit 400: %s", w.Code, w.Body.String())
			}
			var bill Bill
			if err := env.db.First(&bill, billID).Error; err != nil {
				t.Fatal(err)
			}
			if !almostEqual(bill.PaidAmount, 0) {
				t.Fatalf("rejected payment changed paid amount: %v", bill.PaidAmount)
			}
			var paymentCount int64
			if err := env.db.Model(&Payment{}).Where("bill_id = ?", billID).Count(&paymentCount).Error; err != nil {
				t.Fatal(err)
			}
			if paymentCount != 0 {
				t.Fatalf("rejected payment persisted %d rows", paymentCount)
			}
		})
	}
}

func TestBillPaymentAllowsDuplicateItemKeysWithinCharge(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "PAY-DUP-OK", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
		"amount": 1000,
		"items": []map[string]interface{}{
			{"key": feeKeyRent, "name": "租金", "amount": 400},
			{"key": feeKeyRent, "name": "租金", "amount": 600},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("split duplicate item payment: %d %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.First(&bill, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(bill.PaidAmount, 1000) {
		t.Fatalf("paid amount = %v, want 1000", bill.PaidAmount)
	}
}

func TestBillPaymentFailsClosedWhenItemQueryFails(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "PAY-QUERY-FAIL", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	if err := env.db.Exec("DROP TABLE bill_items").Error; err != nil {
		t.Fatalf("drop bill_items: %v", err)
	}

	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
		"amount": 100,
		"items":  []map[string]interface{}{{"key": feeKeyRent, "name": "租金", "amount": 100}},
	})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("payment with item query failure = %d, want 500: %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.First(&bill, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(bill.PaidAmount, 0) {
		t.Fatalf("failed item query changed paid amount: %v", bill.PaidAmount)
	}
	var paymentCount int64
	if err := env.db.Model(&Payment{}).Where("bill_id = ?", billID).Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 0 {
		t.Fatalf("failed item query persisted %d payments", paymentCount)
	}
}

func TestManualBillCustomChangeSyncsFinalTotal(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "F14", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "calculation_mode": "manual",
		"total_amount": 1234.56,
		"extra_items":  []map[string]interface{}{{"key": "old_extra", "name": "旧自定义费", "amount": 10}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create manual bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "calculation_mode": "manual",
		"extra_items": []map[string]interface{}{{"key": "new_extra", "name": "新自定义费", "amount": 60}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update manual custom item: %d %s", w.Code, w.Body.String())
	}
	bill := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if !almostEqual(num(bill["extra_amount"]), 60) || !almostEqual(num(bill["total_amount"]), 1284.56) {
		t.Fatalf("manual extra/total = %v/%v, want 60/1284.56", bill["extra_amount"], bill["total_amount"])
	}
}

func TestManualBillCustomChangeRejectsNegativeTotal(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "F14-NEGATIVE", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "calculation_mode": "manual", "total_amount": 10,
		"extra_items": []map[string]interface{}{{"key": "existing_extra", "name": "已有自定义费", "amount": 20}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create manual bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "calculation_mode": "manual",
		"extra_items": []interface{}{},
	})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "最终金额不能为负数") {
		t.Fatalf("negative manual total = %d, want explicit 400: %s", w.Code, w.Body.String())
	}
}

func TestAnalyticsExcludesMergedSourceBills(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "F-ANALYTICS")
	sourcePeriod := addMonths(currentPeriodStr(), -1)
	orderPeriod := currentPeriodStr()
	source := seedCustomOrderSourceBill(t, env, room, sourcePeriod, 100, 20, billStatusPartial)
	if err := env.db.Create(&Payment{UserID: env.adminID, LedgerID: room.LedgerID, BillID: source.ID, PaidAt: time.Now(), Amount: 20, Items: "[]"}).Error; err != nil {
		t.Fatalf("create source payment: %v", err)
	}

	w := env.do(http.MethodPost, "/api/rental/custom-orders", customOrderRequestBody(room.ID, []uint{source.ID}, orderPeriod))
	if w.Code != http.StatusOK {
		t.Fatalf("create custom order: %d %s", w.Code, w.Body.String())
	}

	w = env.do(http.MethodGet, "/api/rental/analytics?months=12", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("analytics: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	series, _ := data["series"].([]interface{})
	billedByPeriod := map[string]float64{}
	for _, raw := range series {
		row := raw.(map[string]interface{})
		billedByPeriod[row["period"].(string)] = num(row["billed"])
	}
	if !almostEqual(billedByPeriod[sourcePeriod], 0) || !almostEqual(billedByPeriod[orderPeriod], 80) {
		t.Fatalf("analytics billed source/order = %v/%v, want 0/80", billedByPeriod[sourcePeriod], billedByPeriod[orderPeriod])
	}
	var itemTotal float64
	for _, raw := range data["items"].([]interface{}) {
		itemTotal = round2(itemTotal + num(raw.(map[string]interface{})["amount"]))
	}
	if !almostEqual(itemTotal, 80) {
		t.Fatalf("analytics item total = %v, want active custom order 80", itemTotal)
	}
	summary := data["summary"].(map[string]interface{})
	if !almostEqual(num(summary["arrears"]), 80) {
		t.Fatalf("analytics arrears = %v, want 80", summary["arrears"])
	}
	if !almostEqual(num(summary["received"]), 0) || !almostEqual(num(summary["rate"]), 0) {
		t.Fatalf("analytics received/rate = %v/%v, want 0/0 after source transfer", summary["received"], summary["rate"])
	}
}
