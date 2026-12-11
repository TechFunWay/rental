package rental

import (
	"fmt"
	"net/http"
	"testing"
)

func TestStatsExcludesMergedSourceWhenCustomOrderSettled(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO20")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 20, billStatusPartial)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-02")
	body["settled_amount"] = 80
	createCustomOrderForTest(t, env, body)

	w := env.do(http.MethodGet, "/api/rental/stats?period=2026-01", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stats source period: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	month := data["month"].(map[string]interface{})
	if !almostEqual(num(month["total"]), 0) || !almostEqual(num(month["paid"]), 0) ||
		!almostEqual(num(month["outstanding"]), 0) || num(month["bill_count"]) != 0 || num(month["arrears_count"]) != 0 {
		t.Fatalf("source month must be inactive after transfer: %+v", month)
	}
	if rows := data["arrears_list"].([]interface{}); len(rows) != 0 {
		t.Fatalf("source arrears list = %+v, want empty", rows)
	}
	overall := data["overall"].(map[string]interface{})
	if !almostEqual(num(overall["outstanding"]), 0) || num(overall["arrears_count"]) != 0 {
		t.Fatalf("overall after fully settled transfer = %+v, want zero", overall)
	}

	w = env.do(http.MethodGet, "/api/rental/stats?period=2026-02", nil)
	data = field(t, decodeBody(t, w), "data").(map[string]interface{})
	month = data["month"].(map[string]interface{})
	if !almostEqual(num(month["total"]), 80) || !almostEqual(num(month["paid"]), 80) ||
		!almostEqual(num(month["outstanding"]), 0) || num(month["bill_count"]) != 1 {
		t.Fatalf("custom order month = %+v, want one settled 80 yuan order", month)
	}
}

func TestStatsCountsOnlyRemainingCustomOrderArrears(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO21")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 20, billStatusPartial)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-02")
	body["settled_amount"] = 30
	customID, _ := createCustomOrderForTest(t, env, body)

	w := env.do(http.MethodGet, "/api/rental/stats?period=2026-02", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stats: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	month := data["month"].(map[string]interface{})
	if !almostEqual(num(month["total"]), 80) || !almostEqual(num(month["paid"]), 30) ||
		!almostEqual(num(month["outstanding"]), 50) || num(month["arrears_count"]) != 1 {
		t.Fatalf("custom order month = %+v, want outstanding 50", month)
	}
	overall := data["overall"].(map[string]interface{})
	if !almostEqual(num(overall["outstanding"]), 50) || num(overall["arrears_count"]) != 1 {
		t.Fatalf("overall = %+v, want only custom order arrears 50", overall)
	}
	rows := data["arrears_list"].([]interface{})
	if len(rows) != 1 {
		t.Fatalf("arrears list = %+v, want one row", rows)
	}
	row := rows[0].(map[string]interface{})
	if uint(num(row["id"])) != customID || !almostEqual(num(row["arrears"]), 50) {
		t.Fatalf("arrears row = %+v, want custom order %d with 50", row, customID)
	}
}

func TestMergedSourceScopeAsOfKeepsSourceBeforeOrderPeriod(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO22")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	customID, _ := createCustomOrderForTest(t, env, body)

	before := make([]Bill, 0)
	q := env.db.Model(&Bill{}).Where("room_id = ? AND period <= ?", room.ID, "2026-02")
	if err := excludeMergedSourceBillsAsOf(q, "2026-02").Find(&before).Error; err != nil {
		t.Fatalf("query before order period: %v", err)
	}
	if len(before) != 1 || before[0].ID != source.ID {
		t.Fatalf("before order period = %+v, want source %d", before, source.ID)
	}

	after := make([]Bill, 0)
	q = env.db.Model(&Bill{}).Where("room_id = ? AND period <= ?", room.ID, "2026-03")
	if err := excludeMergedSourceBillsAsOf(q, "2026-03").Find(&after).Error; err != nil {
		t.Fatalf("query at order period: %v", err)
	}
	if len(after) != 1 || after[0].ID != customID {
		t.Fatalf("at order period = %+v, want custom order %d", after, customID)
	}
}

func TestStatsReleasesSourceWhenCustomOrderRowIsStale(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO23")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 20, billStatusPartial)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-02")
	customID, _ := createCustomOrderForTest(t, env, body)
	if err := env.db.Delete(&Bill{}, customID).Error; err != nil {
		t.Fatalf("delete custom order row only: %v", err)
	}

	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/stats?period=%s", "2026-01"), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stats: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	overall := data["overall"].(map[string]interface{})
	if !almostEqual(num(overall["outstanding"]), 80) || num(overall["arrears_count"]) != 1 {
		t.Fatalf("stale metadata must not hide source: %+v", overall)
	}
}

func TestActiveBillScopeKeepsOrdinaryBillsWithoutTransferMetadata(t *testing.T) {
	env := setupEnv(t)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO24")
	ordinary := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)

	active := make([]Bill, 0)
	if err := env.db.Model(&Bill{}).Scopes(activeBillScope).Where("room_id = ?", room.ID).Find(&active).Error; err != nil {
		t.Fatalf("query active bills: %v", err)
	}
	if len(active) != 1 || active[0].ID != ordinary.ID {
		t.Fatalf("active bills = %+v, want ordinary bill %d", active, ordinary.ID)
	}
}
