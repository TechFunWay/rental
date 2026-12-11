// bill_amount_test.go — 按账单金额计费（GitHub issue #8，2026-12-03 粉丝需求）。
//
// 场景：水电气由水务/电力/燃气公司上门抄表并在官方小程序出账，房东只需照抄最终金额；
// 且是阶梯差价 + 固定排污附加费，按固定单价换算根本对不上。
//
// 口径：某表种 BillXxxAmount > 0 时，本期该表种直接按金额收，读数只作备注、
// 不参与计算；为 0 时行为与改造前完全一致（读数差 × 单价）。
// 两个入口都要支持：
//   - 抄表开票（POST /bills 带金额）——房东最常用的路径；
//   - 抄表记录里先填金额（POST /meter-records），之后开票自动带上。
//
// 另考：金额随账单快照、负数明确拒绝。
package rental

import (
	"net/http"
	"strings"
	"testing"
)

// setRoomPricing 用 PUT 更新房源计费字段（单价/底数）。
func setRoomPricing(t *testing.T, env *testEnv, roomID uint, payload map[string]interface{}) {
	t.Helper()
	w := env.do(http.MethodPut, "/api/rental/rooms/"+itoa(roomID), payload)
	if w.Code != http.StatusOK {
		t.Fatalf("更新房源 %d: %d %s", roomID, w.Code, w.Body.String())
	}
}

// upsertMeterFor 给某房某账期录抄表。
func upsertMeterFor(t *testing.T, env *testEnv, roomID uint, period string, payload map[string]interface{}) {
	t.Helper()
	body := map[string]interface{}{"room_id": roomID, "period": period}
	for k, v := range payload {
		body[k] = v
	}
	w := env.do(http.MethodPost, "/api/rental/meter-records", body)
	if w.Code != http.StatusOK {
		t.Fatalf("录入抄表 %s: %d %s", period, w.Code, w.Body.String())
	}
}

// createBillWith 建账单并附带额外字段（如按账单金额）。
func createBillWith(t *testing.T, env *testEnv, roomID uint, period string, extra map[string]interface{}) map[string]interface{} {
	t.Helper()
	body := map[string]interface{}{"room_id": roomID, "period": period}
	for k, v := range extra {
		body[k] = v
	}
	w := env.do(http.MethodPost, "/api/rental/bills", body)
	if w.Code != http.StatusOK {
		t.Fatalf("建账单 %s: %d %s", period, w.Code, w.Body.String())
	}
	return field(t, decodeBody(t, w), "data").(map[string]interface{})
}

// TestBillByAmountOverridesReadings 开票时填了金额就按金额收，读数不参与计算。
func TestBillByAmountOverridesReadings(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AMT01", 1000, 200)
	setRoomPricing(t, env, roomID, map[string]interface{}{
		"room_no": "AMT01", "default_rent": 1000,
		"elec_price": 0.6, "gas_price": 2.5,
		"initial_water": 100, "initial_elec": 200, "initial_gas": 50,
	})

	// 读数涨了一截；金额按官方账单填（阶梯差价 + 排污附加费，与读数对不上）。
	bill := createBillWith(t, env, roomID, "2026-05", map[string]interface{}{
		"water_now": 130, "elec_now": 300, "gas_now": 80,
		"bill_water_amount": 88.5,
		"bill_elec_amount":  215.4,
		"bill_gas_amount":   120,
	})

	if got := num(bill["water_fee"]); got != 88.5 {
		t.Errorf("水费应按账单金额 88.5，实得 %v（读数 30 吨×单价不该参与）", got)
	}
	if got := num(bill["elec_fee"]); got != 215.4 {
		t.Errorf("电费应按账单金额 215.4，实得 %v", got)
	}
	if got := num(bill["gas_fee"]); got != 120 {
		t.Errorf("燃气费应按账单金额 120，实得 %v", got)
	}
	if got := num(bill["water_now"]); got != 130 {
		t.Errorf("水表读数应留存 130，实得 %v", got)
	}
}

// TestBillByAmountZeroFallsBackToReadings 不填金额时仍按读数差 × 单价（存量行为不变）。
func TestBillByAmountZeroFallsBackToReadings(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AMT02", 1000, 200)
	setRoomPricing(t, env, roomID, map[string]interface{}{
		"room_no": "AMT02", "default_rent": 1000,
		"elec_price": 0.6, "gas_price": 2.5,
		"initial_water": 100, "initial_elec": 200, "initial_gas": 50,
	})

	bill := createBillWith(t, env, roomID, "2026-06", map[string]interface{}{
		"water_now": 130, "elec_now": 300, "gas_now": 80,
	})

	// 电费 = (300-200) × 0.6 = 60；燃气 = (80-50) × 2.5 = 75。
	if got := num(bill["elec_fee"]); got != 60 {
		t.Errorf("未填金额时电费应按读数算得 60，实得 %v", got)
	}
	if got := num(bill["gas_fee"]); got != 75 {
		t.Errorf("未填金额时燃气费应按读数算得 75，实得 %v", got)
	}
}

// TestBillAmountFromMeterRecord 先在抄表记录里填金额，开票时自动带上。
func TestBillAmountFromMeterRecord(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AMT05", 1000, 200)
	setRoomPricing(t, env, roomID, map[string]interface{}{
		"room_no": "AMT05", "default_rent": 1000, "initial_water": 100,
	})

	// 抄表记录里只填金额（读数留空也合法——读数不参与计算）。
	upsertMeterFor(t, env, roomID, "2026-09", map[string]interface{}{
		"bill_water_amount": 77.7,
	})
	bill := createBillFor(t, env, roomID, "2026-09")
	if got := num(bill["water_fee"]); got != 77.7 {
		t.Errorf("应带上抄表记录里的金额 77.7，实得 %v", got)
	}
}

// TestBillAmountSnapshotted 金额随账单快照：之后改抄表不影响已开出的账单。
func TestBillAmountSnapshotted(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AMT03", 1000, 100)
	setRoomPricing(t, env, roomID, map[string]interface{}{
		"room_no": "AMT03", "default_rent": 1000, "initial_water": 100,
	})

	bill := createBillWith(t, env, roomID, "2026-07", map[string]interface{}{
		"water_now": 120, "bill_water_amount": 66,
	})
	if got := num(bill["water_fee"]); got != 66 {
		t.Fatalf("水费应为 66，实得 %v", got)
	}

	upsertMeterFor(t, env, roomID, "2026-07", map[string]interface{}{
		"water": 120, "bill_water_amount": 999,
	})
	billID := uint(num(bill["id"]))
	w := doJSON(env.r, http.MethodGet, "/api/rental/bills/"+itoa(billID), env.token, nil)
	got := num(field(t, decodeBody(t, w), "data", "bill", "water_fee"))
	if got != 66 {
		t.Errorf("改抄表后历史账单水费变成了 %v, want 66（账单是快照）", got)
	}
}

// TestBillAmountCanBeEditedAndCleared 抄表开票/账单编辑可改金额，也可显式清零回落实读数。
func TestBillAmountCanBeEditedAndCleared(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AMT07", 1000, 100)
	setRoomPricing(t, env, roomID, map[string]interface{}{
		"room_no": "AMT07", "default_rent": 1000, "water_price": 5, "initial_water": 100,
	})
	upsertMeterFor(t, env, roomID, "2026-11", map[string]interface{}{
		"water": 120, "bill_water_amount": 88.5,
	})
	bill := createBillWith(t, env, roomID, "2026-11", map[string]interface{}{"water_now": 120})
	billID := uint(num(bill["id"]))

	w := env.do(http.MethodPut, "/api/rental/bills/"+itoa(billID), map[string]interface{}{
		"room_id": roomID, "period": "2026-11", "bill_water_amount": 99,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("编辑账单金额: %d %s", w.Code, w.Body.String())
	}
	got := num(field(t, decodeBody(t, w), "data", "water_fee"))
	if got != 99 {
		t.Errorf("编辑后水费应为 99，实得 %v", got)
	}
	// 显式传 0：回落读数 (120-100)×5=100。
	w = env.do(http.MethodPut, "/api/rental/bills/"+itoa(billID), map[string]interface{}{
		"room_id": roomID, "period": "2026-11", "bill_water_amount": 0,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("清零账单金额: %d %s", w.Code, w.Body.String())
	}
	got = num(field(t, decodeBody(t, w), "data", "water_fee"))
	if got != 100 {
		t.Errorf("清零后应回落读数计费 100，实得 %v", got)
	}
}

// TestBillAmountNegativeRejected 负数账单金额必须明确拒绝，不能静默归零后
// 落出一张与用户输入不同的账单。
func TestBillAmountNegativeRejected(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AMT04", 1000, 100)
	setRoomPricing(t, env, roomID, map[string]interface{}{
		"room_no": "AMT04", "default_rent": 1000,
		"elec_price": 1, "initial_elec": 100,
	})

	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": roomID, "period": "2026-08",
		"elec_now": 150, "bill_elec_amount": -50,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("negative bill amount = %d, want 400: %s", w.Code, w.Body.String())
	}
	if body := w.Body.String(); !strings.Contains(body, "不能为负数") {
		t.Fatalf("negative amount error must be explicit: %s", body)
	}
	var count int64
	if err := env.db.Model(&Bill{}).Where("room_id = ? AND period = ?", roomID, "2026-08").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("negative amount created %d bills, want 0", count)
	}
}
