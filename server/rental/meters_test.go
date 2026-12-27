// meters_test.go — 抄表台账的集成测试:upsert、上期读数/用量、建账沉淀。
package rental

import (
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
)

func TestMeterRecordUpsert(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("M1", 1000, 100) // 电表底数 100

	// 首次录入。
	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 50, "elec": 130, "gas": 10, "note": "首次",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	recID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	// 同房同月再录 → 覆盖而非新增。
	w = env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 55, "elec": 140, "gas": 12,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("upsert: %d %s", w.Code, w.Body.String())
	}
	if got := uint(field(t, decodeBody(t, w), "data", "id").(float64)); got != recID {
		t.Fatalf("upsert should reuse record %d, got %d", recID, got)
	}
	var n int64
	env.db.Model(&MeterRecord{}).Where("room_id = ?", roomID).Count(&n)
	if n != 1 {
		t.Fatalf("records = %d, want 1（同房同月覆盖）", n)
	}

	// 非法账期 / 他人房间拒绝。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-7",
	}); w.Code != http.StatusBadRequest {
		t.Errorf("bad period = %d, want 400", w.Code)
	}
}

func TestMeterRecordReadAtPreservedWhenOmitted(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("M-read-at", 1000, 0)

	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "read_at": "2026-07-05",
		"water": 10, "elec": 20, "gas": 30,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}

	// 只改读数、不传 read_at：保留该行原来的抄表时间。
	w = env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07",
		"water": 11, "elec": 21, "gas": 31,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("upsert without read_at: %d %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "read_at"); got != "2026-07-05" {
		t.Fatalf("read_at = %v, want preserved 2026-07-05", got)
	}
	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-07").First(&rec).Error; err != nil {
		t.Fatal(err)
	}
	if rec.ReadAt != "2026-07-05" {
		t.Fatalf("stored read_at = %q, want 2026-07-05", rec.ReadAt)
	}

	// 显式传空串才清空，避免与「没传」混淆。
	w = env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "read_at": "",
		"water": 12, "elec": 22, "gas": 32,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("clear read_at: %d %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "read_at"); got != "" {
		t.Fatalf("read_at = %v, want explicitly cleared", got)
	}
}

func TestMeterRecordRejectsInvalidReadings(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("M-invalid-reading", 1000, 0)

	for _, fieldName := range []string{"water", "elec", "gas"} {
		t.Run(fieldName+"_negative", func(t *testing.T) {
			body := map[string]interface{}{
				"room_id": roomID, "period": "2026-07", "water": 1, "elec": 2, "gas": 3,
			}
			body[fieldName] = -0.01
			if w := env.do(http.MethodPost, "/api/rental/meter-records", body); w.Code != http.StatusBadRequest {
				t.Fatalf("negative %s = %d, want 400: %s", fieldName, w.Code, w.Body.String())
			}
		})
		t.Run(fieldName+"_empty", func(t *testing.T) {
			body := map[string]interface{}{
				"room_id": roomID, "period": "2026-07", "water": 1, "elec": 2, "gas": 3,
			}
			body[fieldName] = ""
			if w := env.do(http.MethodPost, "/api/rental/meter-records", body); w.Code != http.StatusBadRequest {
				t.Fatalf("empty %s = %d, want 400: %s", fieldName, w.Code, w.Body.String())
			}
		})
	}

	var n int64
	env.db.Model(&MeterRecord{}).Where("room_id = ?", roomID).Count(&n)
	if n != 0 {
		t.Fatalf("invalid requests created %d records, want 0", n)
	}
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "note": "完全空读数",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("empty create = %d, want 400: %s", w.Code, w.Body.String())
	}

	// 非法更新也不能覆盖已经保存好的原值。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 10, "elec": 20, "gas": 30,
	}); w.Code != http.StatusOK {
		t.Fatalf("seed valid record: %d %s", w.Code, w.Body.String())
	}
	// 部分更新只传水表：电/燃气与 null 都不能把原值静默覆盖成 0。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": 11, "elec": nil,
	}); w.Code != http.StatusOK {
		t.Fatalf("partial update: %d %s", w.Code, w.Body.String())
	}
	var partial MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-07").First(&partial).Error; err != nil {
		t.Fatal(err)
	}
	if partial.Water != 11 || partial.Elec != 20 || partial.Gas != 30 {
		t.Fatalf("partial update changed omitted readings: %+v", partial)
	}
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "water": -1, "elec": 21, "gas": 31,
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("negative update = %d, want 400", w.Code)
	}
	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-07").First(&rec).Error; err != nil {
		t.Fatal(err)
	}
	if rec.Water != 11 || rec.Elec != 20 || rec.Gas != 30 {
		t.Fatalf("invalid update changed record: %+v", rec)
	}
}

func TestValidMeterReadingRejectsNonFinite(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if validMeterReading(value) {
			t.Errorf("validMeterReading(%v) = true, want false", value)
		}
	}
	for _, value := range []float64{0, 0.01, 1000000} {
		if !validMeterReading(value) {
			t.Errorf("validMeterReading(%v) = false, want true", value)
		}
	}
}

func TestMeterRecordAllowsAmountOnlyCreate(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("M-amount-only", 1000, 0)
	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-07", "bill_water_amount": 77.7,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("amount-only create: %d %s", w.Code, w.Body.String())
	}
	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-07").First(&rec).Error; err != nil {
		t.Fatal(err)
	}
	if rec.Water != 0 || rec.Elec != 0 || rec.Gas != 0 || rec.BillWaterAmount != 77.7 {
		t.Fatalf("amount-only record = %+v", rec)
	}
}

func TestMeterBatchContextUsesOnlyCurrentAndPrevious(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("M-batch-context", 1000, 0)

	// 故意塞入两年历史；接口只能返回本期与紧邻上期，不能把历史全量带出。
	for year := 2024; year <= 2025; year++ {
		for month := 1; month <= 12; month++ {
			rec := MeterRecord{
				UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
				Period: fmt.Sprintf("%d-%02d", year, month), Water: float64(year*100 + month),
			}
			if err := env.db.Create(&rec).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, rec := range []MeterRecord{
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-08", Water: 280, ReadAt: "2026-08-18"},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-09", Water: 290},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-10", Water: 300},
	} {
		if err := env.db.Create(&rec).Error; err != nil {
			t.Fatal(err)
		}
	}

	w := env.do(http.MethodGet, "/api/rental/meter-records/batch-context?period=2026-09", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("batch context: %d %s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	current := field(t, body, "data", "current").([]interface{})
	previous := field(t, body, "data", "previous").([]interface{})
	if len(current) != 1 || len(previous) != 1 {
		t.Fatalf("context sizes = %d/%d, want 1/1", len(current), len(previous))
	}
	if got := current[0].(map[string]interface{})["period"]; got != "2026-09" {
		t.Errorf("current period = %v, want 2026-09", got)
	}
	if got := previous[0].(map[string]interface{})["period"]; got != "2026-08" {
		t.Errorf("previous period = %v, want 2026-08", got)
	}
	if got := previous[0].(map[string]interface{})["read_at"]; got != "2026-08-18" {
		t.Errorf("previous read_at = %v, want 2026-08-18", got)
	}
}

func TestMeterListPrevAndUsage(t *testing.T) {
	env := setupEnv(t)
	// 水底数 10、电底数 100。
	roomID := env.seedRoomWithFees("M2", 1000, 10, 100)
	env.seedTenant(roomID, "台账租户")

	for _, r := range []struct {
		period      string
		water, elec float64
	}{
		{"2026-07", 15, 160},
		{"2026-08", 22, 200},
		{"2026-09", 21, 230}, // 水表倒挂（换表）→ 用量按 0
	} {
		if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
			"room_id": roomID, "period": r.period, "water": r.water, "elec": r.elec,
		}); w.Code != http.StatusOK {
			t.Fatalf("seed %s: %d %s", r.period, w.Code, w.Body.String())
		}
	}

	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/meter-records?room_id=%d", roomID), nil)
	rows := env.items(decodeBody(t, w))
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	// 列表倒序：第一条是 09。
	first := rows[0].(map[string]interface{})
	if first["period"] != "2026-09" {
		t.Fatalf("first period = %v, want 2026-09", first["period"])
	}
	// 09 月:上期是 08(22/200),水倒挂用量 0、电 30。
	if num(first["prev_water"]) != 22 || num(first["prev_elec"]) != 200 {
		t.Errorf("09 prev = %v/%v, want 22/200", first["prev_water"], first["prev_elec"])
	}
	if num(first["usage_water"]) != 0 || num(first["usage_elec"]) != 30 {
		t.Errorf("09 usage = %v/%v, want 0/30", first["usage_water"], first["usage_elec"])
	}
	// 07 月首条:上期对底数(10/100),用量 5/60。
	last := rows[2].(map[string]interface{})
	if last["period"] != "2026-07" {
		t.Fatalf("last period = %v, want 2026-07", last["period"])
	}
	if num(last["prev_water"]) != 10 || num(last["prev_elec"]) != 100 {
		t.Errorf("07 prev = %v/%v, want 10/100", last["prev_water"], last["prev_elec"])
	}
	if num(last["usage_water"]) != 5 || num(last["usage_elec"]) != 60 {
		t.Errorf("07 usage = %v/%v, want 5/60", last["usage_water"], last["usage_elec"])
	}
	if last["room_no"] != "M2" {
		t.Errorf("room_no = %v", last["room_no"])
	}

	// 月份筛选。
	w = env.do(http.MethodGet, "/api/rental/meter-records?period=2026-08", nil)
	if got := len(env.items(decodeBody(t, w))); got != 1 {
		t.Errorf("period filter rows = %d, want 1", got)
	}

	// 删除。
	recID := uint(first["id"].(float64))
	if w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/meter-records/%d", recID), nil); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/meter-records?room_id=%d", roomID), nil)
	if got := len(env.items(decodeBody(t, w))); got != 2 {
		t.Errorf("rows after delete = %d, want 2", got)
	}
}

func TestMeterListBillStatusFilterAndExport(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoomWithFees("M-FILTER", 1000, 10, 100)
	env.seedTenant(roomID, "开票筛选租户")
	for _, period := range []string{"2026-08", "2026-09", "2026-10"} {
		if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
			"room_id": roomID, "period": period, "water": 20, "elec": 120,
		}); w.Code != http.StatusOK {
			t.Fatalf("seed meter %s: %d %s", period, w.Code, w.Body.String())
		}
	}
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-09"}); w.Code != http.StatusOK {
		t.Fatalf("generate bill for 2026-09: %d %s", w.Code, w.Body.String())
	}
	base := fmt.Sprintf("/api/rental/meter-records?room_id=%d", roomID)
	if rows := env.items(decodeBody(t, env.do(http.MethodGet, base, nil))); len(rows) != 3 {
		t.Fatalf("unfiltered rows = %d, want 3", len(rows))
	}
	if rows := env.items(decodeBody(t, env.do(http.MethodGet, base+"&bill_status=billed", nil))); len(rows) != 1 || rows[0].(map[string]interface{})["period"] != "2026-09" {
		t.Fatalf("billed rows = %+v, want only 2026-09", rows)
	} else if num(rows[0].(map[string]interface{})["bill_id"]) == 0 {
		t.Fatalf("billed row missing bill_id: %+v", rows[0])
	}
	rows := env.items(decodeBody(t, env.do(http.MethodGet, base+"&bill_status=unbilled", nil)))
	if len(rows) != 2 {
		t.Fatalf("unbilled rows = %d, want 2", len(rows))
	}
	for _, raw := range rows {
		row := raw.(map[string]interface{})
		if row["period"] == "2026-09" {
			t.Fatalf("billed 2026-09 leaked into unbilled rows: %+v", rows)
		}
	}
	// 与账期等其它筛选叠加，且导出也按同一筛选口径。
	if rows = env.items(decodeBody(t, env.do(http.MethodGet, base+"&bill_status=unbilled&period=2026-08", nil))); len(rows) != 1 || rows[0].(map[string]interface{})["period"] != "2026-08" {
		t.Fatalf("unbilled+period rows = %+v, want only 2026-08", rows)
	}
	if rows = env.items(decodeBody(t, env.do(http.MethodGet, base+"&bill_status=ignored", nil))); len(rows) != 3 {
		t.Fatalf("invalid bill_status rows = %d, want ignored and 3", len(rows))
	}
	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/meter-records/export?room_id=%d&bill_status=unbilled", roomID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("export unbilled: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "2026-08") || !strings.Contains(body, "2026-10") || strings.Contains(body, "2026-09") {
		t.Fatalf("export unbilled rows wrong: %s", body)
	}
}

// seedRoomWithFees 建房并指定水/电底数。
func (e *testEnv) seedRoomWithFees(roomNo string, rent, initWater, initElec float64) uint {
	e.t.Helper()
	w := e.do(http.MethodPost, "/api/rental/rooms", map[string]interface{}{
		"room_no": roomNo, "default_rent": rent, "initial_water": initWater, "initial_elec": initElec,
	})
	if w.Code != http.StatusOK {
		e.t.Fatalf("seed room %s: %d %s", roomNo, w.Code, w.Body.String())
	}
	return uint(field(e.t, decodeBody(e.t, w), "data", "id").(float64))
}

func TestBillCreatesMeterRecord(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoomWithFees("M3", 1000, 10, 100)
	env.seedTenant(roomID, "沉淀租户")

	// 抄表录入建账(带当期读数) → 台账自动沉淀一条。
	if w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": roomID, "period": "2026-09", "water_now": 18, "elec_now": 175,
	}); w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&rec).Error; err != nil {
		t.Fatalf("meter record not settled: %v", err)
	}
	if rec.Water != 18 || rec.Elec != 175 {
		t.Errorf("settled readings = %v/%v, want 18/175", rec.Water, rec.Elec)
	}

	// 已有台账记录时再建同月账单(先删账单再重建模拟) → 不覆盖原记录。
	rec.Water = 20
	env.db.Save(&rec)
	env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").Delete(&Bill{})
	if w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": roomID, "period": "2026-09", "water_now": 99, "elec_now": 999,
	}); w.Code != http.StatusOK {
		t.Fatalf("recreate bill: %d %s", w.Code, w.Body.String())
	}
	var after MeterRecord
	env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&after)
	if after.Water != 20 || after.Elec != 175 {
		t.Errorf("existing record overwritten: %v/%v", after.Water, after.Elec)
	}
}

// TestBillUpdateSyncsMeterRecord 复现并验证 2026-10-31 粉丝反馈的修复：
// 水电表不在一处，先抄水开票（建账 + 沉淀台账，电还是旧值），再抄电时账单
// 已存在、走**更新账单**路径——台账的电读数必须跟着更新，否则「抄表记录」
// 界面显示旧值而账单金额是对的（用户看到的"副号抄的数据不显示"）。
func TestBillUpdateSyncsMeterRecord(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoomWithFees("M4", 1000, 10, 100)
	env.seedTenant(roomID, "分表租户")

	// 第一遍：只抄水建账。
	if w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": roomID, "period": "2026-11", "water_now": 18,
	}); w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}

	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-11").First(&rec).Error; err != nil {
		t.Fatalf("meter record not settled on create: %v", err)
	}
	if rec.Water != 18 || rec.Elec != 100 {
		t.Fatalf("settled readings = %v/%v, want 18/100", rec.Water, rec.Elec)
	}

	// 第二遍：抄电表，更新账单（读数 + 备注，模拟抄表弹窗保存）。
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-11").First(&bill).Error; err != nil {
		t.Fatalf("find bill: %v", err)
	}
	w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", bill.ID), map[string]interface{}{
		"room_id": roomID, "period": "2026-11",
		"water_last": 10, "water_now": 18,
		"elec_last": 100, "elec_now": 260, "elec_price": 1.2,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update bill: %d %s", w.Code, w.Body.String())
	}

	var synced MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-11").First(&synced).Error; err != nil {
		t.Fatalf("find meter record after bill update: %v", err)
	}
	if synced.Elec != 260 {
		t.Errorf("ledger elec = %v, want 260（更新账单后台账必须跟上）", synced.Elec)
	}
	if synced.Water != 18 {
		t.Errorf("ledger water = %v, want 18", synced.Water)
	}
	// 只更新一条，不新增。
	var n int64
	env.db.Model(&MeterRecord{}).Where("room_id = ? AND period = ?", roomID, "2026-11").Count(&n)
	if n != 1 {
		t.Errorf("meter records = %d, want 1", n)
	}

	// 台账被删掉后更新账单 → 按建账口径补一条（不静默丢失）。
	env.db.Where("room_id = ? AND period = ?", roomID, "2026-11").Delete(&MeterRecord{})
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", bill.ID), map[string]interface{}{
		"room_id": roomID, "period": "2026-11",
		"water_last": 10, "water_now": 18,
		"elec_last": 100, "elec_now": 265, "elec_price": 1.2,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update bill #2: %d %s", w.Code, w.Body.String())
	}
	var recreated MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-11").First(&recreated).Error; err != nil {
		t.Fatalf("meter record not recreated after update: %v", err)
	}
	if recreated.Elec != 265 {
		t.Errorf("recreated elec = %v, want 265", recreated.Elec)
	}
}
