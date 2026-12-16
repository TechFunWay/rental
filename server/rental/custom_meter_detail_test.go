package rental

// custom_meter_detail_test.go — GitHub issue #19：账单详情/抄表/单据要能看到
// 自定义表的上期→本期读数、用量、单价以及共用表的人头数。

import (
	"net/http"
	"strings"
	"testing"
)

func TestCustomMeterDetailSingleRoom(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CMD1", 1000, 100)
	meterID := createCustomMeter(t, env, map[string]interface{}{
		"name": "热水器电表", "unit": "度", "price": 2, "room_id": roomID,
	})
	upsertCustomReading(t, env, meterID, "2026-05", map[string]interface{}{"now": 100})
	upsertCustomReading(t, env, meterID, "2026-06", map[string]interface{}{"now": 120})
	bill := createBillFor(t, env, roomID, "2026-06")
	it, ok := billItemByKeyOrMissing(t, env, uint(num(bill["id"])), customMeterBillKey(CustomMeter{ID: meterID}))
	if !ok {
		t.Fatalf("账单里没有自定义表费用行")
	}
	detail, _ := it["detail"].(string)
	for _, want := range []string{"读数 100 → 120 度", "用量 20 度", "单价 2 元/度"} {
		if !strings.Contains(detail, want) {
			t.Errorf("自定义表计费说明缺少 %q：%q", want, detail)
		}
	}
	if strings.Contains(detail, "人") {
		t.Errorf("一房一表不该显示人头数据：%q", detail)
	}
}

func TestCustomMeterDetailSharedHeadsAndSnapshot(t *testing.T) {
	env := setupEnv(t)
	roomA := env.seedRoom("CMD2", 1000, 100)
	roomB := env.seedRoom("CMD3", 1000, 100)
	for _, x := range []struct {
		room uint
		name string
	}{{roomA, "甲"}, {roomB, "乙"}, {roomB, "丙"}} {
		if err := env.db.Create(&Tenant{LedgerID: env.personalLedger, RoomID: x.room, Name: x.name, Active: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	meterID := createCustomMeter(t, env, map[string]interface{}{
		"name": "公共水表", "unit": "吨", "price": 5,
		"room_ids": []uint{roomA, roomB}, "split_by_head": true,
	})
	upsertCustomReading(t, env, meterID, "2026-08", map[string]interface{}{"now": 10})
	upsertCustomReading(t, env, meterID, "2026-09", map[string]interface{}{"now": 40, "amount": 150})
	billA := createBillFor(t, env, roomA, "2026-09")
	billB := createBillFor(t, env, roomB, "2026-09")
	key := customMeterBillKey(CustomMeter{ID: meterID})
	itA, _ := billItemByKeyOrMissing(t, env, uint(num(billA["id"])), key)
	itB, _ := billItemByKeyOrMissing(t, env, uint(num(billB["id"])), key)
	detailA, _ := itA["detail"].(string)
	detailB, _ := itB["detail"].(string)
	for _, want := range []string{"共用表按人头分摊", "读数 10 → 40 吨", "用量 30 吨", "单价 5 元/吨", "本房 1/3 人"} {
		if !strings.Contains(detailA, want) {
			t.Errorf("A 房计费说明缺少 %q：%q", want, detailA)
		}
	}
	if !strings.Contains(detailB, "本房 2/3 人") {
		t.Errorf("B 房应显示 2/3 人：%q", detailB)
	}
	var alloc CustomMeterAllocation
	if err := env.db.Where("meter_id = ? AND period = ?", meterID, "2026-09").First(&alloc).Error; err != nil {
		t.Fatalf("读取分摊快照失败: %v", err)
	}
	if alloc.TotalHeads != 3 || alloc.Price != 5 {
		t.Errorf("快照应记录 3 人与单价 5，实得 heads=%d price=%v", alloc.TotalHeads, alloc.Price)
	}
	var shares []CustomMeterShare
	env.db.Where("meter_id = ? AND period = ?", meterID, "2026-09").Order("room_id ASC").Find(&shares)
	if len(shares) != 2 || shares[0].Heads != 1 || shares[1].Heads != 2 {
		t.Errorf("分摊快照应记录各房人数 1/2：%#v", shares)
	}
	// 快照写入后再改人数，旧账单说明必须保持不变。
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", roomA).Update("active", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&Tenant{LedgerID: env.personalLedger, RoomID: roomB, Name: "丁", Active: true}).Error; err != nil {
		t.Fatal(err)
	}
	again, _ := billItemByKeyOrMissing(t, env, uint(num(billA["id"])), key)
	if got, _ := again["detail"].(string); got != detailA {
		t.Errorf("人数变化后旧账单说明不该漂移：%q -> %q", detailA, got)
	}
	// 抄表页的分摊快照接口要带房间号与人数。
	w := doJSON(env.r, http.MethodGet, "/api/rental/custom-meter-allocations?meter_id="+itoa(meterID), env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("读分摊快照接口 %d %s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	rows, _ := field(t, body, "data").([]interface{})
	if len(rows) != 1 {
		t.Fatalf("应有 1 条分摊快照，实得 %v", len(rows))
	}
	row := rows[0].(map[string]interface{})
	if num(field(t, row, "total_heads")) != 3 {
		t.Errorf("接口 total_heads 应为 3：%v", row)
	}
	shareRows, _ := row["shares"].([]interface{})
	if len(shareRows) != 2 {
		t.Fatalf("应有 2 个房间份额：%v", row)
	}
	for _, raw := range shareRows {
		sh := raw.(map[string]interface{})
		if _, ok := sh["room_no"].(string); !ok {
			t.Errorf("份额缺少房号: %v", sh)
		}
		if num(sh["heads"]) <= 0 {
			t.Errorf("份额缺少人数: %v", sh)
		}
	}
}
