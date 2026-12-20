package rental

// screenshot_20261220_test.go — 2026-12-20 周五粉丝截图 5 个 bug 的回归用例：
//  1. 带自定义表明细的账单编辑 → extra_items 被保留 key 拒绝；
//  2. 减项（协议减免）按负数分摊 → 勾选后「合计=本次收款合计」能通过；
//  3. 上期结转虚拟行参与按项目收款（勾选合计 = 欠缴额）；
//  4. 退租结算合计对空输入做数字兜底（前端，见 CheckoutSettlementModal）。

import (
	"net/http"
	"testing"
)

// 1) 带自定义表费用的账单：编辑时前端只回传可编辑的自定义项，
// 自定义表明细不再出现在 extra_items 中（否则 400），但要原样保留并计入合计。
func TestBillEditPreservesCustomMeterWhenExtraItemsReplaced(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("FIX2001", 1000, 0)
	env.seedTenant(roomID, "截图粉丝")
	meterID := createCustomMeter(t, env, map[string]interface{}{
		"name": "商业水表", "unit": "度", "price": 4.5, "room_id": roomID,
	})
	upsertCustomReading(t, env, meterID, "2026-08", map[string]interface{}{"now": 8})
	bill := createBillFor(t, env, roomID, "2026-08")
	billID := uint(num(bill["id"]))
	meterKey := customMeterBillKey(CustomMeter{ID: meterID})
	if it, ok := billItemByKeyOrMissing(t, env, billID, meterKey); !ok || num(it["amount"]) != 36 {
		t.Fatalf("开票应先含自定义表 36 元，实得 %v ok=%v", it, ok)
	}

	// 模拟编辑账单：只回传可编辑的「本单自定义费用」：协议减免 -20。
	w := env.do(http.MethodPut, "/api/rental/bills/"+itoa(billID), map[string]interface{}{
		"room_id": roomID, "period": "2026-08",
		"extra_items": []map[string]interface{}{
			{"key": "discount", "name": "协议减免", "amount": 20, "direction": "subtract"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("编辑带自定义表的账单应成功: %d %s", w.Code, w.Body.String())
	}
	data := decodeBody(t, w)["data"].(map[string]interface{})
	if got := num(data["extra_amount"]); !almostEqual(got, 16) {
		t.Fatalf("extra_amount = %v, want 36(自定义表) - 20(减免) = 16", got)
	}
	if got := num(data["total_amount"]); !almostEqual(got, 1016) {
		t.Errorf("total_amount = %v, want 1000+36-20=1016", got)
	}
	if it, ok := billItemByKeyOrMissing(t, env, billID, meterKey); !ok || num(it["amount"]) != 36 {
		t.Fatalf("编辑后自定义表明细丢失：%v ok=%v", it, ok)
	}
	if it, ok := billItemByKeyOrMissing(t, env, billID, "discount"); !ok || num(it["amount"]) != -20 {
		t.Fatalf("编辑后减免明细异常：%v ok=%v", it, ok)
	}
	var meterRows int64
	if err := env.db.Model(&BillItem{}).Where("bill_id = ? AND fee_key LIKE ?", billID, "custom_meter_%").Count(&meterRows).Error; err != nil {
		t.Fatal(err)
	}
	if meterRows != 1 {
		t.Fatalf("自定义表明细应恰好 1 行，实得 %d", meterRows)
	}
}

// 2) 含负数减项的账单：按项目收款可带负数分摊，收清后每项 arrears=0。
func TestBillPayAcceptsNegativeExtraShare(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("FIX2002", 1000, 0)
	env.seedTenant(roomID, "截图粉丝")
	env.setRoomFees(roomID, "FIX2002", 1000, 0, 0, 0)
	bill := createBillFor(t, env, roomID, "2026-08")
	billID := uint(num(bill["id"]))
	w := env.do(http.MethodPut, "/api/rental/bills/"+itoa(billID), map[string]interface{}{
		"room_id": roomID, "period": "2026-08",
		"extra_items": []map[string]interface{}{
			{"key": "discount", "name": "协议减免", "amount": 20, "direction": "subtract"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("加了一笔减免: %d %s", w.Code, w.Body.String())
	}
	if got := num(decodeBody(t, w)["data"].(map[string]interface{})["total_amount"]); !almostEqual(got, 980) {
		t.Fatalf("total_amount = %v, want 980", got)
	}
	items := []map[string]interface{}{
		{"key": feeKeyRent, "name": "租金", "amount": 1000},
		{"key": "discount", "name": "协议减免", "amount": -20},
	}
	w = env.do(http.MethodPost, "/api/rental/bills/"+itoa(billID)+"/pay", map[string]interface{}{
		"amount": 980, "items": items,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("含减项的按项目收款应成功: %d %s", w.Code, w.Body.String())
	}
	got := env.fetchBill("2026-08", "FIX2002")
	if !almostEqual(num(got["paid_amount"]), 980) || got["status"] != billStatusPaid {
		t.Fatalf("paid/status = %v/%v, want 980/paid", got["paid_amount"], got["status"])
	}
	for _, row := range field(t, decodeBody(t, env.do(http.MethodGet, "/api/rental/bills/"+itoa(billID), nil)), "data", "items").([]interface{}) {
		it := row.(map[string]interface{})
		if num(it["arrears"]) != 0 {
			t.Fatalf("收款后 %v 的 arrears=%v, want 0", it["key"], it["arrears"])
		}
	}
	// 同一减项不能重复抵扣：再分摊一次应 400。
	w = env.do(http.MethodPost, "/api/rental/bills/"+itoa(billID)+"/pay", map[string]interface{}{
		"amount": 20, "items": []map[string]interface{}{{"key": "discount", "name": "协议减免", "amount": -20}},
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("已抵扣的减项再次分摊应 400，实得 %d %s", w.Code, w.Body.String())
	}
}

// 3) 上期结转不在 bill_items 里，但欠缴额含它。按项目收款把结转当一条虚拟
// 明细（正=上期少交，负=上期多交）后，勾选合计 = 本次收款合计 = 欠缴额。
func TestBillPayWithCarryInLine(t *testing.T) {
	env := setupEnv(t)
	enableCarryover(t, env)
	roomID := env.seedRoom("FIX2003", 1000, 0)
	env.seedTenant(roomID, "截图粉丝")
	env.setRoomFees(roomID, "FIX2003", 1000, 0, 0, 0)
	jan := createBillFor(t, env, roomID, "2026-01")
	janID := uint(num(jan["id"]))
	// 一月多交 100 → 二月 carry_in = -100，应付 900。
	w := env.do(http.MethodPost, "/api/rental/bills/"+itoa(janID)+"/pay", map[string]interface{}{"amount": 1100})
	if w.Code != http.StatusOK {
		t.Fatalf("一月多交: %d %s", w.Code, w.Body.String())
	}
	feb := createBillFor(t, env, roomID, "2026-02")
	febID := uint(num(feb["id"]))
	if !almostEqual(num(feb["carry_in"]), -100) || !almostEqual(num(feb["payable"]), 900) {
		t.Fatalf("二月 carry/payable = %v/%v, want -100/900", feb["carry_in"], feb["payable"])
	}
	// 模拟前端：明细（租金 1000）之外补一条上期多交结转 −100。
	w = env.do(http.MethodPost, "/api/rental/bills/"+itoa(febID)+"/pay", map[string]interface{}{
		"amount": 900,
		"items": []map[string]interface{}{
			{"key": feeKeyRent, "name": "租金", "amount": 1000},
			{"key": carryInPaymentKey, "name": "上期多交结转", "amount": -100},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("带结转虚拟行的按项目收款应成功: %d %s", w.Code, w.Body.String())
	}
	febAfter := env.fetchBill("2026-02", "FIX2003")
	if !almostEqual(num(febAfter["paid_amount"]), 900) || febAfter["status"] != billStatusPaid {
		t.Fatalf("paid/status = %v/%v, want 900/paid", febAfter["paid_amount"], febAfter["status"])
	}
	// 没有结转的账单不允许凭这个虚拟 key 乱填。
	mar := createBillFor(t, env, roomID, "2026-03")
	marID := uint(num(mar["id"]))
	w = env.do(http.MethodPost, "/api/rental/bills/"+itoa(marID)+"/pay", map[string]interface{}{
		"amount": 1000,
		"items":  []map[string]interface{}{{"key": carryInPaymentKey, "name": "上期多交结转", "amount": -100}},
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("无结转时 __carry_in__ 应被拒绝，实得 %d %s", w.Code, w.Body.String())
	}
}

// 5) 历史账单只有 extra_amount 时会回填一条 legacy_extra 占位明细；
// 编辑再保存要把这条占位原样回传，不能再被「保留 key」拒掉。
func TestBillEditAcceptsLegacyExtraPlaceholderResubmit(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "FIX2005", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"extra_items": []map[string]interface{}{{"key": "old_extra", "name": "旧自定义费", "amount": 75}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	if err := env.db.Where("bill_id = ?", billID).Delete(&BillItem{}).Error; err != nil {
		t.Fatal(err)
	}
	w = env.do(http.MethodPut, "/api/rental/bills/"+itoa(billID), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10", "extra_items": []interface{}{},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("生成历史占位: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPut, "/api/rental/bills/"+itoa(billID), map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"extra_items": []map[string]interface{}{{"key": legacyExtraFeeKey, "name": "历史自定义费用", "amount": 75, "direction": "add"}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("回传 legacy_extra 占位应被接受: %d %s", w.Code, w.Body.String())
	}
	if got := num(field(t, decodeBody(t, w), "data", "extra_amount")); !almostEqual(got, 75) {
		t.Fatalf("extra_amount = %v, want 75", got)
	}
}
