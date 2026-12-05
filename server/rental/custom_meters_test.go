// custom_meters_test.go — 自定义表种 + 共用表按人头分摊（GitHub issue #10，2026-12-03）。
//
// 粉丝原话：「热水器电表和水表是两个租户公用的，希望能增加共用表（费用）的功能，
// 这个表可以关联多个房间，然后根据各个房间租住的人数按人头来分摊费用。」
//
// 这里考四件事：
//  1. 一房一表的自定义表：录读数按单价算，费用只进这个房间的账单；
//  2. 共用表按人头分摊：两房 1 人 vs 2 人 → 分摊 1/3 与 2/3，且之和严格等于总额；
//  3. 空置房不参与分摊：没有在租租户的房不分钱，剩余房间重新按比例摊满；
//  4. 填金额时按金额算（与 issue #8 同口径），读数只作备注。
package rental

import (
	"net/http"
	"testing"
)

// createCustomMeter 建一张自定义表，返回 id。
func createCustomMeter(t *testing.T, env *testEnv, payload map[string]interface{}) uint {
	t.Helper()
	w := env.do(http.MethodPost, "/api/rental/custom-meters", payload)
	if w.Code != http.StatusOK {
		t.Fatalf("建自定义表: %d %s", w.Code, w.Body.String())
	}
	return uint(num(field(t, decodeBody(t, w), "data", "id")))
}

// upsertCustomReading 录自定义表某期读数。
func upsertCustomReading(t *testing.T, env *testEnv, meterID uint, period string, payload map[string]interface{}) {
	t.Helper()
	body := map[string]interface{}{"meter_id": meterID, "period": period}
	for k, v := range payload {
		body[k] = v
	}
	w := env.do(http.MethodPost, "/api/rental/custom-meter-readings", body)
	if w.Code != http.StatusOK {
		t.Fatalf("录自定义表读数 %s: %d %s", period, w.Code, w.Body.String())
	}
}

// billItemByKeyOrMissing 在账单明细里按 key 取一项。
func billItemByKeyOrMissing(t *testing.T, env *testEnv, billID uint, key string) (map[string]interface{}, bool) {
	t.Helper()
	w := doJSON(env.r, http.MethodGet, "/api/rental/bills/"+itoa(billID), env.token, nil)
	items, _ := field(t, decodeBody(t, w), "data", "items").([]interface{})
	for _, raw := range items {
		it := raw.(map[string]interface{})
		if k, _ := it["key"].(string); k == key {
			return it, true
		}
	}
	return nil, false
}

// TestCustomMeterSingleRoom 一房一表：按单价算，只进该房账单。
func TestCustomMeterSingleRoom(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CM01", 1000, 100)

	meterID := createCustomMeter(t, env, map[string]interface{}{
		"name": "热水器电表", "unit": "度", "price": 1.5, "room_id": roomID,
	})
	upsertCustomReading(t, env, meterID, "2026-05", map[string]interface{}{"now": 120})
	// 第二期才有用量（首期 Last=0，用量 120）。
	bill := createBillFor(t, env, roomID, "2026-05")
	billID := uint(num(bill["id"]))
	// 账单明细始终用表 ID 生成稳定唯一 key，避免与收费项目键冲突。
	it, ok := billItemByKeyOrMissing(t, env, billID, customMeterBillKey(CustomMeter{ID: meterID}))
	if !ok {
		t.Fatalf("账单里没有自定义表费用行")
	}
	if got := num(it["amount"]); got != 180 {
		t.Errorf("热水器电费应为 120×1.5=180，实得 %v", got)
	}
}

// TestCustomMeterSharedSplitByHead 共用表按人头分摊，之和严格等于总额。
func TestCustomMeterSharedSplitByHead(t *testing.T) {
	env := setupEnv(t)
	roomA := env.seedRoom("CMA", 1000, 100)
	roomB := env.seedRoom("CMB", 1000, 100)

	// A 房 1 个租户，B 房 2 个租户 → 分摊 1/3 与 2/3。
	env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{"room_id": roomA, "name": "甲"})
	env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{"room_id": roomB, "name": "乙"})
	env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{"room_id": roomB, "name": "丙"})

	meterID := createCustomMeter(t, env, map[string]interface{}{
		"name": "公共水表", "unit": "吨", "room_ids": []uint{roomA, roomB},
		"split_by_head": true, "fee_key": "shared_water",
	})
	// 直接填金额 300 元（官方账单场景），避免单价换算干扰断言。
	upsertCustomReading(t, env, meterID, "2026-06", map[string]interface{}{"amount": 300})

	billA := createBillFor(t, env, roomA, "2026-06")
	billB := createBillFor(t, env, roomB, "2026-06")
	key := customMeterBillKey(CustomMeter{ID: meterID})
	itA, okA := billItemByKeyOrMissing(t, env, uint(num(billA["id"])), key)
	itB, okB := billItemByKeyOrMissing(t, env, uint(num(billB["id"])), key)
	if !okA || !okB {
		t.Fatalf("共用表费用没进两边账单: A=%v B=%v", okA, okB)
	}
	gotA, gotB := num(itA["amount"]), num(itB["amount"])
	if gotA != 100 {
		t.Errorf("A 房 1/3 应摊 100，实得 %v", gotA)
	}
	if gotB != 200 {
		t.Errorf("B 房 2/3 应摊 200，实得 %v", gotB)
	}
	if sum := gotA + gotB; sum != 300 {
		t.Errorf("分摊之和应严格等于总额 300，实得 %v", sum)
	}
}

// TestCustomMeterSharedSkipsVacant 空置房不参与分摊，剩余房间摊满总额。
func TestCustomMeterSharedSkipsVacant(t *testing.T) {
	env := setupEnv(t)
	roomA := env.seedRoom("CMV1", 1000, 100)
	roomB := env.seedRoom("CMV2", 1000, 100) // 空置，无租户

	env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{"room_id": roomA, "name": "独住"})

	meterID := createCustomMeter(t, env, map[string]interface{}{
		"name": "公共电表", "unit": "度", "room_ids": []uint{roomA, roomB},
		"split_by_head": true, "fee_key": "shared_elec",
	})
	upsertCustomReading(t, env, meterID, "2026-07", map[string]interface{}{"amount": 90})

	billA := createBillFor(t, env, roomA, "2026-07")
	itA, ok := billItemByKeyOrMissing(t, env, uint(num(billA["id"])), customMeterBillKey(CustomMeter{ID: meterID}))
	if !ok {
		t.Fatalf("A 房应摊到全部金额")
	}
	// 空置房不分摊 → A 房独得 90（而不是 45）。
	if got := num(itA["amount"]); got != 90 {
		t.Errorf("空置房不参与分摊，A 房应摊 90，实得 %v", got)
	}
}

// TestCustomMeterAmountOverridesPrice 填金额时按金额算，读数不参与。
func TestCustomMeterAmountOverridesPrice(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CM02", 1000, 100)

	meterID := createCustomMeter(t, env, map[string]interface{}{
		"name": "燃气分表", "unit": "方", "price": 3, "room_id": roomID, "fee_key": "gas_sub",
	})
	// 读数 100 方（按单价该 300），但填了官方金额 88.8 → 取 88.8。
	upsertCustomReading(t, env, meterID, "2026-08", map[string]interface{}{"now": 100, "amount": 88.8})

	bill := createBillFor(t, env, roomID, "2026-08")
	it, ok := billItemByKeyOrMissing(t, env, uint(num(bill["id"])), customMeterBillKey(CustomMeter{ID: meterID}))
	if !ok {
		t.Fatalf("账单里没有自定义表费用行")
	}
	if got := num(it["amount"]); got != 88.8 {
		t.Errorf("填了金额应按 88.8，实得 %v（读数 100×3 不该参与）", got)
	}
}

// TestCustomMeterAllocationSnapshotDoesNotDrift 首次分摊后写入快照，人数变化不漂移。
func TestCustomMeterAllocationSnapshotDoesNotDrift(t *testing.T) {
	env := setupEnv(t)
	roomA := env.seedRoom("SNA", 1000, 100)
	roomB := env.seedRoom("SNB", 1000, 100)
	for _, x := range []struct {
		room uint
		name string
	}{{roomA, "甲"}, {roomB, "乙"}, {roomB, "丙"}} {
		if err := env.db.Create(&Tenant{LedgerID: env.personalLedger, RoomID: x.room, Name: x.name, Active: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	meter := CustomMeter{UserID: env.adminID, LedgerID: env.personalLedger, Name: "快照水表", Unit: "吨",
		RoomIDs: []uint{roomA, roomB}, SplitByHead: true, Enabled: true}
	if err := env.db.Create(&meter).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&CustomMeterReading{LedgerID: env.personalLedger, MeterID: meter.ID,
		Period: "2026-06", Amount: 300}).Error; err != nil {
		t.Fatal(err)
	}
	if err := ensureCustomMeterAllocation(env.db, meter, "2026-06", 300); err != nil {
		t.Fatalf("首次分摊: %v", err)
	}

	// 快照写好后改变人数：A 退租、B 再加一人。旧账期仍必须保持 100/200。
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", roomA).Update("active", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&Tenant{LedgerID: env.personalLedger, RoomID: roomB, Name: "丁", Active: true}).Error; err != nil {
		t.Fatal(err)
	}
	itemsA := customMeterCharges(env.db, &Room{ID: roomA, LedgerID: env.personalLedger}, "2026-06")
	itemsB := customMeterCharges(env.db, &Room{ID: roomB, LedgerID: env.personalLedger}, "2026-06")
	if len(itemsA) != 1 || !almostEqual(itemsA[0].Amount, 100) {
		t.Errorf("A 房旧账期应保持快照 100，实得 %#v", itemsA)
	}
	if len(itemsB) != 1 || !almostEqual(itemsB[0].Amount, 200) {
		t.Errorf("B 房旧账期应保持快照 200，实得 %#v", itemsB)
	}
}

// TestCustomMeterBillsUseSameSnapshot 两房分别建房时复用同一份快照，不随人数变化漂移。
func TestCustomMeterBillsUseSameSnapshot(t *testing.T) {
	env := setupEnv(t)
	roomA := env.seedRoom("BIA", 1000, 100)
	roomB := env.seedRoom("BIB", 1000, 100)
	for _, x := range []struct {
		room uint
		name string
	}{{roomA, "甲"}, {roomB, "乙"}, {roomB, "丙"}} {
		if err := env.db.Create(&Tenant{LedgerID: env.personalLedger, RoomID: x.room, Name: x.name, Active: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	meterID := createCustomMeter(t, env, map[string]interface{}{"name": "账单共用表", "unit": "吨",
		"room_ids": []uint{roomA, roomB}, "split_by_head": true})
	upsertCustomReading(t, env, meterID, "2026-06", map[string]interface{}{"amount": 300})

	billA := createBillFor(t, env, roomA, "2026-06")
	// A 房开票后改变人数；B 房再开票必须仍用首次快照。
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", roomA).Update("active", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&Tenant{LedgerID: env.personalLedger, RoomID: roomB, Name: "丁", Active: true}).Error; err != nil {
		t.Fatal(err)
	}
	billB := createBillFor(t, env, roomB, "2026-06")
	key := customMeterBillKey(CustomMeter{ID: meterID})
	itA, okA := billItemByKeyOrMissing(t, env, uint(num(billA["id"])), key)
	itB, okB := billItemByKeyOrMissing(t, env, uint(num(billB["id"])), key)
	if !okA || !okB {
		t.Fatalf("两房账单都应有共用表明细: A=%v B=%v", okA, okB)
	}
	if !almostEqual(num(itA["amount"]), 100) || !almostEqual(num(itB["amount"]), 200) {
		t.Errorf("同一账期应复用 100/200 快照，实得 A=%v B=%v", itA["amount"], itB["amount"])
	}
}

// TestCustomMeterAllocationTailDifference 尾差归最后一间，分摊之和严格等于总额。
func TestCustomMeterAllocationTailDifference(t *testing.T) {
	env := setupEnv(t)
	rooms := []uint{env.seedRoom("TL1", 1000, 100), env.seedRoom("TL2", 1000, 100), env.seedRoom("TL3", 1000, 100)}
	for _, roomID := range rooms {
		if err := env.db.Create(&Tenant{LedgerID: env.personalLedger, RoomID: roomID, Name: "租户", Active: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	meter := CustomMeter{UserID: env.adminID, LedgerID: env.personalLedger, Name: "尾差表", Unit: "度",
		RoomIDs: rooms, SplitByHead: true, Enabled: true}
	if err := env.db.Create(&meter).Error; err != nil {
		t.Fatal(err)
	}
	if err := ensureCustomMeterAllocation(env.db, meter, "2026-07", 100); err != nil {
		t.Fatal(err)
	}
	var shares []CustomMeterShare
	if err := env.db.Where("meter_id = ? AND period = ?", meter.ID, "2026-07").Order("room_id ASC").Find(&shares).Error; err != nil {
		t.Fatal(err)
	}
	if len(shares) != 3 {
		t.Fatalf("应有 3 条 share，实得 %d", len(shares))
	}
	want := []float64{33.33, 33.33, 33.34}
	var sum float64
	for i := range shares {
		if !almostEqual(shares[i].Amount, want[i]) {
			t.Errorf("第 %d 房应摊 %v，实得 %v", i+1, want[i], shares[i].Amount)
		}
		sum = round2(sum + shares[i].Amount)
	}
	if sum != 100 {
		t.Errorf("share 之和应严格等于 100，实得 %v", sum)
	}
}

// TestCustomMeterEqualSplitSkipsVacant 按房间均分也要过滤空置房，只在参与房间间均分。
func TestCustomMeterEqualSplitSkipsVacant(t *testing.T) {
	env := setupEnv(t)
	roomA := env.seedRoom("EQ1", 1000, 100)
	roomB := env.seedRoom("EQ2", 1000, 100)
	if err := env.db.Create(&Tenant{LedgerID: env.personalLedger, RoomID: roomA, Name: "独住", Active: true}).Error; err != nil {
		t.Fatal(err)
	}
	meter := CustomMeter{UserID: env.adminID, LedgerID: env.personalLedger, Name: "均分表", Unit: "度",
		RoomIDs: []uint{roomA, roomB}, SplitByHead: false, Enabled: true}
	if err := env.db.Create(&meter).Error; err != nil {
		t.Fatal(err)
	}
	if err := ensureCustomMeterAllocation(env.db, meter, "2026-08", 90); err != nil {
		t.Fatal(err)
	}
	var shares []CustomMeterShare
	if err := env.db.Where("meter_id = ? AND period = ?", meter.ID, "2026-08").Find(&shares).Error; err != nil {
		t.Fatal(err)
	}
	if len(shares) != 1 || shares[0].RoomID != roomA || !almostEqual(shares[0].Amount, 90) {
		t.Errorf("空置房不参与均分，A 房应独得 90，实得 %#v", shares)
	}
}

// TestCustomMeterReadingChainRecalculated 补录更早账期、修改、删除后都重算后续 Last。
func TestCustomMeterReadingChainRecalculated(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("CHAIN", 1000, 100)
	meterID := createCustomMeter(t, env, map[string]interface{}{"name": "链式表", "unit": "度", "room_id": roomID, "price": 1})
	upsertCustomReading(t, env, meterID, "2026-10", map[string]interface{}{"now": 100})
	upsertCustomReading(t, env, meterID, "2026-12", map[string]interface{}{"now": 300})
	read := func(period string) CustomMeterReading {
		var rec CustomMeterReading
		if err := env.db.Where("meter_id = ? AND period = ?", meterID, period).First(&rec).Error; err != nil {
			t.Fatal(err)
		}
		return rec
	}
	if got := read("2026-12").Last; got != 100 {
		t.Fatalf("12 月 Last 应等于 10 月 Now=100，实得 %v", got)
	}
	// 补录更早的 9 月 → 10 月 Last 变 50。
	upsertCustomReading(t, env, meterID, "2026-09", map[string]interface{}{"now": 50})
	if got := read("2026-10").Last; got != 50 {
		t.Errorf("补录 9 月后 10 月 Last 应为 50，实得 %v", got)
	}
	// 改 10 月读数 → 12 月 Last 变 150。
	upsertCustomReading(t, env, meterID, "2026-10", map[string]interface{}{"now": 150})
	if got := read("2026-12").Last; got != 150 {
		t.Errorf("改 10 月后 12 月 Last 应为 150，实得 %v", got)
	}
	// 删 10 月 → 12 月 Last 回落到 9 月 Now=50。
	oct := read("2026-10")
	w := env.do(http.MethodDelete, "/api/rental/custom-meter-readings/"+itoa(oct.ID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("删除 10 月读数: %d %s", w.Code, w.Body.String())
	}
	if got := read("2026-12").Last; got != 50 {
		t.Errorf("删 10 月后 12 月 Last 应为 50，实得 %v", got)
	}
}

// TestCustomMeterReadingChangeKeepsSnapshot 首次建房后分摊快照不可变：
// 改读数只影响后续尚未固定分摊的账期，不能反过来改写已开账期的各房份额。
func TestCustomMeterReadingChangeKeepsSnapshot(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("INV", 1000, 100)
	meterID := createCustomMeter(t, env, map[string]interface{}{"name": "失效表", "unit": "度", "room_id": roomID})
	upsertCustomReading(t, env, meterID, "2026-09", map[string]interface{}{"amount": 100})
	var meter CustomMeter
	if err := env.db.First(&meter, meterID).Error; err != nil {
		t.Fatal(err)
	}
	if err := ensureCustomMeterAllocation(env.db, meter, "2026-09", 100); err != nil {
		t.Fatal(err)
	}
	upsertCustomReading(t, env, meterID, "2026-09", map[string]interface{}{"amount": 160})
	var n int64
	env.db.Model(&CustomMeterAllocation{}).Where("meter_id = ? AND period = ?", meterID, "2026-09").Count(&n)
	if n != 1 {
		t.Fatalf("已固定分摊的旧快照必须保留，实得 %d 条", n)
	}
	if err := ensureCustomMeterAllocation(env.db, meter, "2026-09", 160); err != nil {
		t.Fatal(err)
	}
	var share CustomMeterShare
	if err := env.db.Where("meter_id = ? AND period = ? AND room_id = ?", meterID, "2026-09", roomID).First(&share).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(share.Amount, 100) {
		t.Errorf("旧快照仍应为 100，实得 %v", share.Amount)
	}
}

// TestCustomMeterRejectsInvalidRoomAndFeeKey 非法房间与收费项目键必须 400。
func TestCustomMeterRejectsInvalidRoomAndFeeKey(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("VAL", 1000, 100)
	assertBad := func(payload map[string]interface{}) {
		t.Helper()
		w := env.do(http.MethodPost, "/api/rental/custom-meters", payload)
		if w.Code != http.StatusBadRequest {
			t.Errorf("非法自定义表应 400，实得 %d：%s", w.Code, w.Body.String())
		}
	}
	assertBad(map[string]interface{}{"name": "无房间", "unit": "度", "room_id": 0})
	assertBad(map[string]interface{}{"name": "假房间", "unit": "度", "room_id": 99999})
	assertBad(map[string]interface{}{"name": "占内置键", "unit": "度", "room_id": roomID, "fee_key": "water"})
	// 别台账的真实房间也不能挂到本台账的自定义表上。
	otherLedger := createSharedLedger(t, env, env.token, "别台账")
	otherRoom := Room{UserID: env.adminID, LedgerID: otherLedger, RoomNo: "OTHER", DefaultRent: 1000}
	if err := env.db.Create(&otherRoom).Error; err != nil {
		t.Fatal(err)
	}
	assertBad(map[string]interface{}{"name": "跨台账房间", "unit": "度", "room_id": otherRoom.ID})

	// 同台账重复 FeeKey。
	createCustomMeter(t, env, map[string]interface{}{"name": "第一张", "unit": "度", "room_id": roomID, "fee_key": "heater"})
	assertBad(map[string]interface{}{"name": "第二张", "unit": "度", "room_id": roomID, "fee_key": "heater"})

	// 与自定义收费项目冲突。
	if err := env.db.Create(&FeeItem{LedgerID: env.personalLedger, Key: "parking", Name: "停车费", Kind: feeKindFixed, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	assertBad(map[string]interface{}{"name": "撞收费项目", "unit": "度", "room_id": roomID, "fee_key": "parking"})
}
