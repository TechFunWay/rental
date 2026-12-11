// first_bill_mode_test.go — 首期账单口径业务配置（2026-12-11 用户需求）。
//
// 背景：粉丝反馈「押金计入第一个月账单看起来很奇怪，应该有一个初始账单来计入租金+押金」。
// 按用户定调用业务配置控制：默认 combined（保持现状），开启 move_in 后
// 入住首期账单只计租金+押金，水电与卫生/管理/自定义费从下一期正常收。
package rental

import (
	"net/http"
	"testing"
)

func seedFirstBillModeRoom(t *testing.T, env *testEnv, roomNo string) *Room {
	t.Helper()
	room := seedBillRequestRoom(t, env, roomNo, 1000, 20, 30)
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", room.ID).Updates(map[string]interface{}{
		"move_in_date": "2026-11-05",
		"deposit":      500,
	}).Error; err != nil {
		t.Fatalf("更新租户入住与押金: %v", err)
	}
	if err := env.db.Create(&MeterRecord{
		LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-11",
		Water: 100, Elec: 0, Gas: 0,
	}).Error; err != nil {
		t.Fatalf("造抄表记录: %v", err)
	}
	return room
}

func billOfRoomPeriod(t *testing.T, env *testEnv, roomID uint, period string) Bill {
	t.Helper()
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomID, period).First(&bill).Error; err != nil {
		t.Fatalf("取账单失败: %v", err)
	}
	return bill
}

func setFirstBillMode(t *testing.T, env *testEnv, value string) {
	t.Helper()
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("补种业务配置: %v", err)
	}
	if err := env.db.Model(&BusinessConfig{}).
		Where("`key` = ?", firstBillModeBusinessConfigKey).
		Update("value", value).Error; err != nil {
		t.Fatalf("设置首期账单口径: %v", err)
	}
}

// TestFirstBillModeDefaultCombined 默认配置保持现状：首期账单仍含租金+押金+水电等。
func TestFirstBillModeDefaultCombined(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillModeRoom(t, env, "FB01")
	if moveInFirstBillSeparate(env.db) {
		t.Fatal("默认应为 combined，不该判定为 move_in")
	}
	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-11"})
	if w.Code != http.StatusOK {
		t.Fatalf("生成账单: %d %s", w.Code, w.Body.String())
	}
	bill := billOfRoomPeriod(t, env, room.ID, "2026-11")
	if bill.WaterFee <= 0 {
		t.Errorf("默认口径应含水电费，water_fee = %v", bill.WaterFee)
	}
	if bill.SanitationFee != 20 || bill.ManagementFee != 30 {
		t.Errorf("默认口径应含卫生/管理费，got %v/%v", bill.SanitationFee, bill.ManagementFee)
	}
	if bill.DepositFee != 500 || bill.Rent != 1000 {
		t.Errorf("租金/押金 = %v/%v, want 1000/500", bill.Rent, bill.DepositFee)
	}
}

// TestFirstBillModeMoveInOnlyRentDeposit 开启 move_in：首期只收租金+押金。
func TestFirstBillModeMoveInOnlyRentDeposit(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillModeRoom(t, env, "FB02")
	setFirstBillMode(t, env, firstBillModeMoveIn)
	if !moveInFirstBillSeparate(env.db) {
		t.Fatal("配置为 move_in 后应判定为开启")
	}
	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-11"})
	if w.Code != http.StatusOK {
		t.Fatalf("生成账单: %d %s", w.Code, w.Body.String())
	}
	bill := billOfRoomPeriod(t, env, room.ID, "2026-11")
	if bill.WaterFee != 0 || bill.ElecFee != 0 || bill.GasFee != 0 {
		t.Errorf("入住首期不应收水电，got water=%v elec=%v gas=%v", bill.WaterFee, bill.ElecFee, bill.GasFee)
	}
	if bill.SanitationFee != 0 || bill.ManagementFee != 0 {
		t.Errorf("入住首期不应收卫生/管理费，got %v/%v", bill.SanitationFee, bill.ManagementFee)
	}
	if bill.Rent != 1000 || bill.DepositFee != 500 {
		t.Errorf("租金/押金 = %v/%v, want 1000/500", bill.Rent, bill.DepositFee)
	}
	if bill.WaterNow != bill.WaterLast {
		t.Errorf("入住首期本月读数应等于上期（不计量），got %v/%v", bill.WaterNow, bill.WaterLast)
	}
	if bill.TotalAmount != 1500 {
		t.Errorf("应缴 = %v, want 1500（租金 1000 + 押金 500）", bill.TotalAmount)
	}
}

// TestFirstBillModeNormalMonthStillCharges 下一期正常月账单仍照常收水电与固定费。
func TestFirstBillModeNormalMonthStillCharges(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillModeRoom(t, env, "FB03")
	setFirstBillMode(t, env, firstBillModeMoveIn)
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-11"}); w.Code != http.StatusOK {
		t.Fatalf("生成 11 月账单: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-12"}); w.Code != http.StatusOK {
		t.Fatalf("生成 12 月账单: %d %s", w.Code, w.Body.String())
	}
	dec := billOfRoomPeriod(t, env, room.ID, "2026-12")
	if dec.SanitationFee != 20 || dec.ManagementFee != 30 {
		t.Errorf("12 月应正常收卫生/管理费，got %v/%v", dec.SanitationFee, dec.ManagementFee)
	}
	if dec.DepositFee != 0 {
		t.Errorf("押金只应在首期收一次，12 月押金 = %v", dec.DepositFee)
	}
}
