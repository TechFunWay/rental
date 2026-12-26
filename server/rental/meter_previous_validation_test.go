// meter_previous_validation_test.go — 连续抄表可选「不得小于有效上期/底数」校验。
package rental

import (
	"net/http"
	"strings"
	"testing"
)

func TestMeterUpsertCheckPreviousUsesPreviousAndInitial(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoomWithFees("M-check-prev", 1000, 10, 100)

	// 无上期记录：回退底数；小于底数拦截，等于底数放行。
	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-06", "water": 9, "elec": 100, "check_previous": true,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("below initial water = %d, want 400: %s", w.Code, w.Body.String())
	}
	if msg, _ := decodeBody(t, w)["message"].(string); !strings.Contains(msg, "水表读数不能小于底数 10.00 吨") {
		t.Fatalf("initial water message = %q", msg)
	}
	w = env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-06", "water": 10, "elec": 99, "check_previous": true,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("below initial elec = %d, want 400: %s", w.Code, w.Body.String())
	}
	if msg, _ := decodeBody(t, w)["message"].(string); !strings.Contains(msg, "电表读数不能小于底数 100.00 度") {
		t.Fatalf("initial elec message = %q", msg)
	}
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-06", "water": 10, "elec": 100, "gas": 0, "check_previous": true,
	}); w.Code != http.StatusOK {
		t.Fatalf("equal initial = %d, want 200: %s", w.Code, w.Body.String())
	}

	// 已有上期记录（2026-06 water=10）：下一期小于上期拦截。
	w = env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 9.99, "check_previous": true,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("below previous water = %d, want 400: %s", w.Code, w.Body.String())
	}
	if msg, _ := decodeBody(t, w)["message"].(string); !strings.Contains(msg, "水表读数不能小于上期 10.00 吨") {
		t.Fatalf("previous water message = %q", msg)
	}
	// 等于上期放行。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 10, "check_previous": true,
	}); w.Code != http.StatusOK {
		t.Fatalf("equal previous = %d, want 200: %s", w.Code, w.Body.String())
	}

	// 修改上期读数后，已有本期记录再改小必须被拦截，且库里的值保持不变。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-06", "water": 50,
	}); w.Code != http.StatusOK {
		t.Fatalf("update previous without flag = %d, want 200: %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 49, "check_previous": true,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("update current below previous = %d, want 400: %s", w.Code, w.Body.String())
	}
	var current MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-07").First(&current).Error; err != nil {
		t.Fatal(err)
	}
	if current.Water != 10 {
		t.Fatalf("stored water after rejected update = %v, want 10", current.Water)
	}
	// 大于上期正常保存。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 60, "check_previous": true,
	}); w.Code != http.StatusOK {
		t.Fatalf("above previous = %d, want 200: %s", w.Code, w.Body.String())
	}
	// 不传读数只改备注：没有显式读数可校验，正常放行。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "note": "只改备注", "check_previous": true,
	}); w.Code != http.StatusOK {
		t.Fatalf("note-only update with flag = %d, want 200: %s", w.Code, w.Body.String())
	}
}

func TestMeterUpsertCheckPreviousIsOptionalForLegacyCallers(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoomWithFees("M-check-legacy", 1000, 50, 100)

	// 不传 check_previous（或 false）保持既有换表倒挂行为，允许小于上期/底数。
	for i, body := range []map[string]interface{}{
		{"room_id": roomID, "period": "2026-06", "water": 40},
		{"room_id": roomID, "period": "2026-06", "water": 39, "check_previous": false},
	} {
		w := env.do(http.MethodPost, "/api/rental/meter-records", body)
		if w.Code != http.StatusOK {
			t.Fatalf("legacy caller %d = %d, want 200: %s", i, w.Code, w.Body.String())
		}
	}
}

func TestMeterUpsertCheckPreviousSkipsInvalidPreviousReading(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoomWithFees("M-check-invalid-prev", 1000, 10, 100)
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-05", "water": 50, "elec": 100,
	}); w.Code != http.StatusOK {
		t.Fatalf("seed previous = %d: %s", w.Code, w.Body.String())
	}
	// 模拟历史脏数据：上期水表读数是负数（无效），应忽略并回退底数 10。
	if err := env.db.Model(&MeterRecord{}).
		Where("room_id = ? AND period = ?", roomID, "2026-05").
		Update("water", -5).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-06", "water": 9, "check_previous": true,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("below fallback initial = %d, want 400: %s", w.Code, w.Body.String())
	}
	if msg, _ := decodeBody(t, w)["message"].(string); !strings.Contains(msg, "底数 10.00 吨") {
		t.Fatalf("invalid prev should fallback to initial, got %q", msg)
	}
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-06", "water": 10, "check_previous": true,
	}); w.Code != http.StatusOK {
		t.Fatalf("equal fallback initial = %d, want 200: %s", w.Code, w.Body.String())
	}
}

func TestMeterUpsertCheckPreviousUsesLatestEarlierPeriodOnly(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoomWithFees("M-check-periods", 1000, 0, 0)
	for _, item := range []struct {
		period string
		water  float64
	}{
		{"2026-05", 100}, {"2026-06", 50}, {"2026-08", 999},
	} {
		if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
			"room_id": roomID, "period": item.period, "water": item.water,
		}); w.Code != http.StatusOK {
			t.Fatalf("seed %s = %d: %s", item.period, w.Code, w.Body.String())
		}
	}
	// 目标 2026-07 只取更早的最近一期（2026-06=50），忽略更晚的 2026-08=999。
	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 49, "check_previous": true,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("below latest earlier = %d, want 400: %s", w.Code, w.Body.String())
	}
	if msg, _ := decodeBody(t, w)["message"].(string); !strings.Contains(msg, "上期 50.00 吨") {
		t.Fatalf("latest earlier message = %q", msg)
	}
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 50, "check_previous": true,
	}); w.Code != http.StatusOK {
		t.Fatalf("equal latest earlier = %d, want 200: %s", w.Code, w.Body.String())
	}
}

func TestMeterUpsertCheckPreviousAllowsConfirmedMeterReplacement(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoomWithFees("M-check-replaced", 1000, 10, 100)

	// 用户在下拉弹窗里选择了「换表继续」：即使带 check_previous 也放行低于底数的读数。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-06", "water": 5, "elec": 100,
		"check_previous": true, "meter_replaced": true,
	}); w.Code != http.StatusOK {
		t.Fatalf("confirmed replacement below initial = %d, want 200: %s", w.Code, w.Body.String())
	}
	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-06").First(&rec).Error; err != nil {
		t.Fatal(err)
	}
	if rec.Water != 5 {
		t.Fatalf("stored water after confirmed replacement = %v, want 5", rec.Water)
	}

	// 没带换表确认的下一次仍必须按上期下限拦截，不能被同房历史确认连坐放行。
	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 4,
		"check_previous": true,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unconfirmed below previous = %d, want 400: %s", w.Code, w.Body.String())
	}
	if msg, _ := decodeBody(t, w)["message"].(string); !strings.Contains(msg, "上期 5.00 吨") {
		t.Fatalf("unconfirmed replacement message = %q", msg)
	}
	// 显式换表确认才放行。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 4,
		"check_previous": true, "meter_replaced": true,
	}); w.Code != http.StatusOK {
		t.Fatalf("confirmed replacement below previous = %d, want 200: %s", w.Code, w.Body.String())
	}
}
