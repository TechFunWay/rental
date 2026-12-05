package rental

import (
	"fmt"
	"net/http"
	"testing"

	"smallgo/server/sysconfig"
)

func TestPaymentRoundingModes(t *testing.T) {
	cases := []struct {
		mode string
		in   float64
		want float64
	}{
		{paymentRoundingOff, 8.26, 8.26},
		{paymentRoundingDown, 8.26, 8},
		{paymentRoundingDown, 8.00, 8},
		{paymentRoundingNearest, 8.26, 8},
		{paymentRoundingNearest, 8.60, 9},
		{paymentRoundingUp, 8.26, 9},
		{paymentRoundingUp, 8.00, 8},
	}
	for _, tc := range cases {
		if got := roundPaymentAmount(tc.in, tc.mode); got != tc.want {
			t.Errorf("roundPaymentAmount(%v, %s) = %v, want %v", tc.in, tc.mode, got, tc.want)
		}
	}
}

func TestPaymentRoundingHandlerAndLedgerOverride(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("R801", 8.26, 0)
	env.seedTenantViaAPI(roomID, map[string]interface{}{"name": "抹零租户"})
	billID := env.createBill("R801", "2026-10")

	// 默认关闭：老用户行为完全不变。
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{"amount": 8.26})
	if w.Code != http.StatusOK {
		t.Fatalf("default pay: %d %s", w.Code, w.Body.String())
	}
	if got := num(env.fetchBill("2026-10", "R801")["paid_amount"]); got != 8.26 {
		t.Fatalf("default paid = %v, want 8.26", got)
	}

	// 系统开启向下抹零，台账覆盖为向上进整：台账优先。
	if err := sysconfig.UpdateConfig(env.db, paymentRoundingConfigKey, paymentRoundingDown, 0); err != nil {
		t.Fatal(err)
	}
	if err := setLedgerConfigValue(env.db, paymentRoundingConfigKey, paymentRoundingUp, env.personalLedger); err != nil {
		t.Fatal(err)
	}
	billID2 := env.createBill("R801", "2026-11")
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID2), map[string]interface{}{"amount": 8.26})
	if w.Code != http.StatusOK {
		t.Fatalf("rounded pay: %d %s", w.Code, w.Body.String())
	}
	if got := num(env.fetchBill("2026-11", "R801")["paid_amount"]); got != 9 {
		t.Fatalf("rounded paid = %v, want 9", got)
	}
	var payment Payment
	if err := env.db.Where("bill_id = ?", billID2).First(&payment).Error; err != nil {
		t.Fatal(err)
	}
	items := paymentItems(payment.Items)
	if len(items) != 1 || items[0].Key != "__rounding__" || items[0].Amount != 0.74 {
		t.Fatalf("rounding items = %+v, want +0.74 adjustment", items)
	}

	// 清除台账覆盖后回退系统级向下抹零。
	if err := clearLedgerConfigValue(env.db, paymentRoundingConfigKey, env.personalLedger); err != nil {
		t.Fatal(err)
	}
	billID3 := env.createBill("R801", "2026-12")
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID3), map[string]interface{}{"amount": 8.26})
	if w.Code != http.StatusOK {
		t.Fatalf("down pay: %d %s", w.Code, w.Body.String())
	}
	if got := num(env.fetchBill("2026-12", "R801")["paid_amount"]); got != 8 {
		t.Fatalf("down paid = %v, want 8", got)
	}
	payment = Payment{}
	if err := env.db.Where("bill_id = ?", billID3).First(&payment).Error; err != nil {
		t.Fatal(err)
	}
	items = paymentItems(payment.Items)
	if len(items) != 1 || items[0].Key != "__rounding__" || items[0].Amount != -0.26 {
		t.Fatalf("down items = %+v, want -0.26 adjustment", items)
	}
}
