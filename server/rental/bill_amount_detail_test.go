package rental

import (
	"net/http"
	"testing"
)

// TestBillByAmountDetailKeepsReadings 按账单金额时也要在明细里带上期/本期读数与用量
// （2026-12-15 粉丝群反馈：PDF 账单里只剩「按账单金额 X 元」，租户看不出用了多少）。
func TestBillByAmountDetailKeepsReadings(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AMT09", 1000, 200)
	setRoomPricing(t, env, roomID, map[string]interface{}{
		"room_no": "AMT09", "default_rent": 1000,
		"elec_price": 0.6, "gas_price": 2.5,
		"initial_water": 100, "initial_elec": 200, "initial_gas": 50,
	})
	bill := createBillWith(t, env, roomID, "2026-08", map[string]interface{}{
		"water_now": 130, "elec_now": 300, "gas_now": 80,
		"bill_water_amount": 88.5, "bill_elec_amount": 215.4, "bill_gas_amount": 120,
	})
	w := env.do(http.MethodGet, "/api/rental/bills/"+itoa(uint(num(bill["id"]))), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("bill detail: %d %s", w.Code, w.Body.String())
	}
	want := map[string]string{
		"water": "读数 100 → 130 吨 · 用量 30 吨 · 按账单金额 88.5 元",
		"elec":  "读数 200 → 300 度 · 用量 100 度 · 按账单金额 215.4 元",
		"gas":   "读数 50 → 80 方 · 用量 30 方 · 按账单金额 120 元",
	}
	for _, raw := range field(t, decodeBody(t, w), "data", "items").([]interface{}) {
		it := raw.(map[string]interface{})
		key, _ := it["key"].(string)
		if expected, ok := want[key]; ok {
			if got, _ := it["detail"].(string); got != expected {
				t.Errorf("%s detail = %q, want %q", key, got, expected)
			}
			delete(want, key)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing meter items in detail: %v", want)
	}
}
