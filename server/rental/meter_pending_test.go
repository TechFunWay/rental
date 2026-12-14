// meter_pending_test.go — 抄表记录「待抄房间」（issue #16 置顶未抄）。
package rental

import (
	"net/http"
	"testing"
)

func TestMeterPendingRooms(t *testing.T) {
	env := setupEnv(t)
	withRecord := seedBillRequestRoom(t, env, "PD01", 1000, 0, 0)
	withoutRecord := seedBillRequestRoom(t, env, "PD02", 1000, 0, 0)
	vacant := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "PD03"}
	if err := env.db.Create(&vacant).Error; err != nil {
		t.Fatalf("造空置房: %v", err)
	}
	if err := env.db.Create(&MeterRecord{
		LedgerID: withRecord.LedgerID, RoomID: withRecord.ID, Period: "2026-11", Water: 10,
	}).Error; err != nil {
		t.Fatalf("造抄表记录: %v", err)
	}
	// 给两间在租房间设不同到期日：PD02 更早，应排在前面。
	env.db.Model(&Tenant{}).Where("room_id = ?", withRecord.ID).Update("lease_end_date", "2027-06-30")
	env.db.Model(&Tenant{}).Where("room_id = ?", withoutRecord.ID).Update("lease_end_date", "2026-12-31")

	w := env.do(http.MethodGet, "/api/rental/meter-records/pending?period=2026-11", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("pending 接口: %d %s", w.Code, w.Body.String())
	}
	rows := field(t, decodeBody(t, w), "data").([]interface{})
	if len(rows) != 1 {
		t.Fatalf("待抄房间 = %d, want 1（已录与空置都不应出现）: %#v", len(rows), rows)
	}
	row := rows[0].(map[string]interface{})
	if row["room_no"] != "PD02" {
		t.Errorf("待抄房间 = %v, want PD02", row["room_no"])
	}
	if row["lease_end_date"] != "2026-12-31" {
		t.Errorf("到期日 = %v", row["lease_end_date"])
	}
}

// issue #18：待抄行要带小区/楼栋/单元，多小区同房号时前端才能自证没推错房间。
func TestMeterPendingRoomsCarryLocation(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "PD10",
		Community: "南苑", Building: "3栋", Unit: "1单元"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Name: "位置客",
		Active: true, PayDay: tenantFollowGlobal, RemindDays: tenantFollowGlobal,
	}).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodGet, "/api/rental/meter-records/pending?period=2026-11", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("pending: %d %s", w.Code, w.Body.String())
	}
	rows := field(t, decodeBody(t, w), "data").([]interface{})
	if len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}
	row := rows[0].(map[string]interface{})
	if row["community"] != "南苑" || row["building"] != "3栋" || row["unit"] != "1单元" {
		t.Fatalf("位置字段缺失: %v", row)
	}
}

// issue #18 根因用例：开票沉淀的占位抄表行（读数全 0）不得把房间从「待抄」里抹掉；
// 房东真录了读数（哪怕全 0）才算已抄。
func TestMeterPendingIgnoresBillPlaceholder(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "PH01", 1000, 0, 0)
	// 开票但不抄表：bills 生成后 settleMeterRecord 会沉淀一条全 0 占位台账行。
	if w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-11", "rent": 1000,
	}); w.Code != http.StatusOK {
		t.Fatalf("开票失败：%d %s", w.Code, w.Body.String())
	}
	var n int64
	env.db.Model(&MeterRecord{}).Where("room_id = ? AND period = ?", room.ID, "2026-11").Count(&n)
	if n != 1 {
		t.Fatalf("占位台账行 = %d, want 1", n)
	}
	pending := func() bool {
		w := env.do(http.MethodGet, "/api/rental/meter-records/pending?period=2026-11", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("pending: %d %s", w.Code, w.Body.String())
		}
		for _, raw := range field(t, decodeBody(t, w), "data").([]interface{}) {
			if m, _ := raw.(map[string]interface{}); m["room_no"] == "PH01" {
				return true
			}
		}
		return false
	}
	if !pending() {
		t.Fatal("开票占位行被当成已录，待抄列表漏房（issue #18 根因）")
	}
	// 房东手工录入读数（哪怕是 0）→ 视为已抄，从待抄消失。
	if w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": room.ID, "period": "2026-11", "water": 0, "elec": 120,
	}); w.Code != http.StatusOK {
		t.Fatalf("录入读数失败：%d %s", w.Code, w.Body.String())
	}
	if pending() {
		t.Fatal("已手工录入的房间仍出现在待抄列表")
	}
	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2026-11").First(&rec).Error; err != nil {
		t.Fatal(err)
	}
	if rec.AutoSettled {
		t.Fatal("手工录入后 auto_settled 未清除")
	}
}

