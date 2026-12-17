package rental

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func detailItemByKey(t *testing.T, items []interface{}, key string) map[string]interface{} {
	t.Helper()
	for _, raw := range items {
		item := raw.(map[string]interface{})
		if item["key"] == key {
			return item
		}
	}
	t.Fatalf("明细里找不到 %s：%v", key, items)
	return nil
}

func TestNormalizeBillExtraItemsSubtractDirection(t *testing.T) {
	items, total, err := normalizeBillExtraItems([]billExtraItem{
		{Key: "parking", Name: "停车费", Amount: 80},
		{Key: "discount", Name: "优惠", Amount: 30, Direction: "subtract"},
		{Key: "signed", Name: "直接负数", Amount: -5},
	}, nil)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if !almostEqual(total, 45) {
		t.Fatalf("total = %v, want 45", total)
	}
	if len(items) != 3 || !almostEqual(items[0].Amount, 80) || !almostEqual(items[1].Amount, -30) || !almostEqual(items[2].Amount, -5) {
		t.Fatalf("items = %+v", items)
	}
	if items[1].Detail != "本单自定义减项" {
		t.Fatalf("减项默认说明 = %q", items[1].Detail)
	}
	if _, _, err := normalizeBillExtraItems([]billExtraItem{{Key: "bad", Name: "坏方向", Amount: 10, Direction: "minus"}}, nil); err == nil || !strings.Contains(err.Error(), "加减方向") {
		t.Fatalf("invalid direction err = %v", err)
	}
}

func TestBillExtraItemsSubtractDirectionFlowsThroughTotalsAndDetail(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "SUB-01", 1000, 20, 30)
	base := num(field(t, decodeBody(t, env.do(http.MethodPost, "/api/rental/bills/preview", map[string]interface{}{"room_id": room.ID, "period": "2026-10"})), "data", "bill", "total_amount"))
	extra := []map[string]interface{}{
		{"key": "parking", "name": "停车费", "amount": 80, "direction": "add"},
		{"key": "discount", "name": "优惠", "amount": 30, "direction": "subtract", "detail": "长租优惠"},
	}
	body := map[string]interface{}{"room_id": room.ID, "period": "2026-10", "extra_items": extra}

	// 预览与落库同口径：加 80 减 30，合计净增 50。
	w := env.do(http.MethodPost, "/api/rental/bills/preview", body)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	pv := decodeBody(t, w)
	if got := num(field(t, pv, "data", "bill", "extra_amount")); !almostEqual(got, 50) {
		t.Fatalf("preview extra_amount = %v, want 50", got)
	}
	if got := num(field(t, pv, "data", "bill", "total_amount")); !almostEqual(got, base+50) {
		t.Fatalf("preview total = %v, want %v", got, base+50)
	}
	pvItems := field(t, pv, "data", "items").([]interface{})
	if got := num(detailItemByKey(t, pvItems, "discount")["amount"]); !almostEqual(got, -30) {
		t.Fatalf("preview discount amount = %v, want -30", got)
	}

	w = env.do(http.MethodPost, "/api/rental/bills", body)
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	created := decodeBody(t, w)
	if got := num(field(t, created, "data", "extra_amount")); !almostEqual(got, 50) {
		t.Fatalf("created extra_amount = %v, want 50", got)
	}
	if got := num(field(t, created, "data", "total_amount")); !almostEqual(got, base+50) {
		t.Fatalf("created total_amount = %v, want %v", got, base+50)
	}
	if got := num(field(t, created, "data", "payable")); !almostEqual(got, base+50) {
		t.Fatalf("created payable = %v, want %v", got, base+50)
	}
	billID := uint(num(field(t, created, "data", "id")))

	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", billID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", w.Code, w.Body.String())
	}
	items := field(t, decodeBody(t, w), "data", "items").([]interface{})
	discount := detailItemByKey(t, items, "discount")
	if got := num(discount["amount"]); !almostEqual(got, -30) {
		t.Fatalf("detail discount amount = %v, want -30", got)
	}
	if discount["detail"] != "长租优惠" {
		t.Fatalf("detail discount detail = %v", discount["detail"])
	}
	if got := num(detailItemByKey(t, items, "parking")["amount"]); !almostEqual(got, 80) {
		t.Fatalf("detail parking amount = %v, want 80", got)
	}

	// 把优惠从减项改为加项：合计自动从 base+50 变成 base+110。
	extra[1]["direction"] = "add"
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), body)
	if w.Code != http.StatusOK {
		t.Fatalf("update direction: %d %s", w.Code, w.Body.String())
	}
	updated := decodeBody(t, w)
	if got := num(field(t, updated, "data", "extra_amount")); !almostEqual(got, 110) {
		t.Fatalf("updated extra_amount = %v, want 110", got)
	}
	if got := num(field(t, updated, "data", "total_amount")); !almostEqual(got, base+110) {
		t.Fatalf("updated total_amount = %v, want %v", got, base+110)
	}

	// 非法方向必须明确拒绝。
	bad := map[string]interface{}{"room_id": room.ID, "period": "2026-10", "extra_items": []map[string]interface{}{{"key": "bad", "name": "坏方向", "amount": 10, "direction": "minus"}}}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), bad)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "加减方向") {
		t.Fatalf("invalid direction update = %d %s", w.Code, w.Body.String())
	}

	// 减项不能把本期费用合计减成负数。
	tooBig := map[string]interface{}{"room_id": room.ID, "period": "2026-10", "extra_items": []map[string]interface{}{{"key": "huge", "name": "大额优惠", "amount": 999999, "direction": "subtract"}}}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), tooBig)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "本期费用合计不能为负数") {
		t.Fatalf("negative total update = %d %s", w.Code, w.Body.String())
	}
}
