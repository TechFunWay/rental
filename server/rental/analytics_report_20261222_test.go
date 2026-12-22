package rental

// analytics_report_20261222_test.go — 统计报表接口回归：
// 账期区间明细、费用字段、交租时间/收款人；状态/关键词/项目/收款人筛选；
// 已撤回收款不算；汇总口径与筛选错误提示。

import (
	"fmt"
	"net/http"
	"testing"
)

func reportRowByRoom(t *testing.T, data map[string]interface{}, roomNo string) map[string]interface{} {
	t.Helper()
	for _, raw := range data["rows"].([]interface{}) {
		row := raw.(map[string]interface{})
		if row["room_no"] == roomNo {
			return row
		}
	}
	t.Fatalf("report missing room %s: %v", roomNo, data["rows"])
	return nil
}

func TestAnalyticsReportDetailFiltersAndPayees(t *testing.T) {
	env := setupEnv(t)
	roomA := seedBillRequestRoom(t, env, "RPT01", 1000, 20, 30)
	roomB := seedBillRequestRoom(t, env, "RPT02", 800, 0, 0)
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", roomB.ID).Update("name", "报表乙").Error; err != nil {
		t.Fatal(err)
	}
	billA := createBillFor(t, env, roomA.ID, "2026-08")
	createBillFor(t, env, roomB.ID, "2026-08")
	billA2 := createBillFor(t, env, roomA.ID, "2026-09")
	_ = billA2
	// 给 A 的 8 月账单加水费（读 0→10、单价 5），让「按费用项目」筛选有有水费的票。
	w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", uint(num(billA["id"]))), map[string]interface{}{
		"room_id": roomA.ID, "period": "2026-08", "water_now": 10, "water_price": 5,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("set water: %d %s", w.Code, w.Body.String())
	}
	// A 两笔有效收款：500 张三 → 200 李四（最后收款人=李四）。
	for _, pay := range []map[string]interface{}{
		{"amount": 500, "payee": "张三", "paid_at": "2026-08-05T09:00"},
		{"amount": 200, "payee": "李四", "paid_at": "2026-08-06T10:30"},
	} {
		w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", uint(num(billA["id"]))), pay)
		if w.Code != http.StatusOK {
			t.Fatalf("pay: %d %s", w.Code, w.Body.String())
		}
	}

	get := func(qs string) (int, map[string]interface{}, string) {
		w := env.do(http.MethodGet, "/api/rental/analytics/report?"+qs, nil)
		if w.Code != http.StatusOK {
			return w.Code, nil, w.Body.String()
		}
		body := decodeBody(t, w)
		return w.Code, field(t, body, "data").(map[string]interface{}), w.Body.String()
	}

	code, data, raw := get("period_from=2026-08&period_to=2026-08")
	if code != http.StatusOK {
		t.Fatalf("report: %d %s", code, raw)
	}
	if num(data["total"]) != 2 {
		t.Fatalf("report total = %v, want 2", data["total"])
	}
	rows := data["rows"].([]interface{})
	if len(rows) != 2 {
		t.Fatalf("report rows = %d, want 2", len(rows))
	}
	rowA := reportRowByRoom(t, data, "RPT01")
	if rowA["tenant_name"] != "逐单客" || num(rowA["rent"]) != 1000 || num(rowA["sanitation_fee"]) != 20 ||
		num(rowA["management_fee"]) != 30 || num(rowA["water_fee"]) != 50 {
		t.Fatalf("row A 费用字段不对: %v", rowA)
	}
	if num(rowA["paid_amount"]) != 700 || num(rowA["arrears"]) != 400 || rowA["status"] != billStatusPartial {
		t.Fatalf("row A 收款/欠缴/状态 = %v/%v/%v", rowA["paid_amount"], rowA["arrears"], rowA["status"])
	}
	if rowA["last_payee"] != "李四" || rowA["last_paid_at"] == nil {
		t.Fatalf("row A 最新收款人/时间 = %v/%v", rowA["last_payee"], rowA["last_paid_at"])
	}
	pays := rowA["payments"].([]interface{})
	if len(pays) != 2 || pays[0].(map[string]interface{})["payee"] != "张三" || pays[1].(map[string]interface{})["payee"] != "李四" {
		t.Fatalf("row A payments = %v", pays)
	}
	payees := rowA["payees"].([]interface{})
	if len(payees) != 2 || payees[0] != "张三" || payees[1] != "李四" {
		t.Fatalf("row A payees = %v", payees)
	}
	feeItems := rowA["fee_items"].([]interface{})
	foundWater := false
	for _, rawIt := range feeItems {
		it := rawIt.(map[string]interface{})
		if it["name"] == "水费" && num(it["amount"]) == 50 {
			foundWater = true
		}
	}
	if !foundWater {
		t.Fatalf("row A fee_items 未带水费 50: %v", feeItems)
	}
	rowB := reportRowByRoom(t, data, "RPT02")
	if rowB["tenant_name"] != "报表乙" || num(rowB["paid_amount"]) != 0 || rowB["last_payee"] != "" || rowB["last_paid_at"] != nil {
		t.Fatalf("row B = %v", rowB)
	}

	// 汇总 = 各行相加。
	sum := data["summary"].(map[string]interface{})
	if num(sum["bill_count"]) != 2 || num(sum["billed"]) != num(rowA["total_amount"])+num(rowB["total_amount"]) ||
		num(sum["received"]) != 700 || num(sum["arrears"]) != num(rowA["arrears"])+num(rowB["arrears"]) {
		t.Fatalf("summary = %v", sum)
	}

	// 状态 / 关键词 / 收款人 / 费用项目筛选。
	_, d, _ := get("period_from=2026-08&period_to=2026-08&status=unpaid")
	if num(d["total"]) != 1 || len(d["rows"].([]interface{})) != 1 || reportRowByRoom(t, d, "RPT02") == nil {
		t.Fatalf("status=unpaid report = %v", d)
	}
	_, d, _ = get("period_from=2026-08&period_to=2026-08&keyword=" + "%E6%8A%A5%E8%A1%A8%E4%B9%99") // 报表乙
	if num(d["total"]) != 1 || d["rows"].([]interface{})[0].(map[string]interface{})["room_no"] != "RPT02" {
		t.Fatalf("keyword report = %v", d)
	}
	_, d, _ = get("period_from=2026-08&period_to=2026-08&status=arrears")
	if num(d["total"]) != 2 {
		t.Fatalf("status=arrears report total = %v, want 2", d["total"])
	}
	_, d, _ = get("period_from=2026-08&period_to=2026-08&fee_key=water")
	if num(d["total"]) != 1 || d["rows"].([]interface{})[0].(map[string]interface{})["room_no"] != "RPT01" {
		t.Fatalf("fee_key=water report = %v", d)
	}
	_, d, _ = get("period_from=2026-08&period_to=2026-08&payee=" + "%E5%BC%A0%E4%B8%89") // 张三
	if num(d["total"]) != 1 || d["rows"].([]interface{})[0].(map[string]interface{})["room_no"] != "RPT01" {
		t.Fatalf("payee=张三 report = %v", d)
	}
	_, d, _ = get("period_from=2026-09&period_to=2026-09")
	if num(d["total"]) != 1 || d["rows"].([]interface{})[0].(map[string]interface{})["period"] != "2026-09" {
		t.Fatalf("2026-09 report = %v", d)
	}
	// 下拉选项来自有效收款。
	if pl, _ := data["payees"].([]interface{}); len(pl) < 2 {
		t.Fatalf("report payees = %v", data["payees"])
	}

	// 撤回李四的 200：报表里的 latest 收款人与收款时间要回到张三/500。
	liID := uint(num(pays[1].(map[string]interface{})["id"]))
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/payments/%d/reverse?ledger_id=%d", liID, env.personalLedger),
		map[string]interface{}{"reason": "报表回归撤回"})
	if w.Code != http.StatusOK {
		t.Fatalf("reverse: %d %s", w.Code, w.Body.String())
	}
	_, data2, _ := get("period_from=2026-08&period_to=2026-08")
	rowA2 := reportRowByRoom(t, data2, "RPT01")
	if num(rowA2["paid_amount"]) != 500 || rowA2["last_payee"] != "张三" || len(rowA2["payments"].([]interface{})) != 1 {
		t.Fatalf("after reverse row A = %v", rowA2)
	}
	if len(rowA2["payees"].([]interface{})) != 1 || rowA2["payees"].([]interface{})[0] != "张三" {
		t.Fatalf("after reverse payees = %v", rowA2["payees"])
	}
	_, d, _ = get("period_from=2026-08&period_to=2026-08&payee=" + "%E6%9D%8E%E5%9B%9B") // 李四
	if num(d["total"]) != 0 {
		t.Fatalf("reversed payee 李四 should filter out: %v", d["total"])
	}

	// 查询参数校验。
	if w := env.do(http.MethodGet, "/api/rental/analytics/report?period_from=2026-13&period_to=2026-12", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("bad from should 400: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodGet, "/api/rental/analytics/report?period_from=2026-12&period_to=2026-01", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("from>to should 400: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodGet, "/api/rental/analytics/report?period_from=2026-01&period_to=2026-12&fee_key=bad", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("bad fee_key should 400: %d %s", w.Code, w.Body.String())
	}
}
