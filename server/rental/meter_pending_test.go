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
	// issue #20：待抄房间的到期时间改用该账期的月到期日，不再用租约到期日。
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
	// 2026-11 期、默认锚点 1（自然月）→ 月到期日 = 2026-11-30，不是租约到期日 2026-12-31。
	if row["month_due_date"] != "2026-11-30" {
		t.Errorf("月到期日 = %v, want 2026-11-30", row["month_due_date"])
	}
	if _, has := row["lease_end_date"]; has {
		t.Errorf("待抄房间不应再返回租约到期日 lease_end_date: %v", row)
	}
}

// issue #20：待抄房间按「月到期日」排序——月到期日 = 该账期覆盖区间的最后一天。
// 锚点 16 的 2026-11 期覆盖 11-16~12-15，所以月到期日是 12-15，排在锚点 1 的 11-30 之后。
func TestMeterPendingMonthDueDateAnchorAndOrder(t *testing.T) {
	env := setupEnv(t)
	natural := seedBillRequestRoom(t, env, "MD01", 1000, 0, 0)
	anchor := seedBillRequestRoom(t, env, "MD02", 1000, 0, 0)
	// 租约到期日故意与月到期日相反，确认排序不看租约到期日。
	env.db.Model(&Tenant{}).Where("room_id = ?", natural.ID).Update("lease_end_date", "2027-12-31")
	env.db.Model(&Tenant{}).Where("room_id = ?", anchor.ID).Updates(map[string]interface{}{
		"lease_end_date": "2026-12-01", "billing_anchor_day": 16,
	})
	w := env.do(http.MethodGet, "/api/rental/meter-records/pending?period=2026-11", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("pending: %d %s", w.Code, w.Body.String())
	}
	rows := field(t, decodeBody(t, w), "data").([]interface{})
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %#v", len(rows), rows)
	}
	first := rows[0].(map[string]interface{})
	second := rows[1].(map[string]interface{})
	if first["room_no"] != "MD01" || first["month_due_date"] != "2026-11-30" {
		t.Errorf("第一行 = %v / %v, want MD01 / 2026-11-30", first["room_no"], first["month_due_date"])
	}
	if second["room_no"] != "MD02" || second["month_due_date"] != "2026-12-15" {
		t.Errorf("第二行 = %v / %v, want MD02 / 2026-12-15", second["room_no"], second["month_due_date"])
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


// issue #20：还没到入住日期的租户，本期不该进待抄（12 月入住的租客不催 11 月的表）。
func TestMeterPendingSkipsTenantNotMovedInYet(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "MD03", 1000, 0, 0)
	env.db.Model(&Tenant{}).Where("room_id = ?", room.ID).Update("move_in_date", "2026-12-05")
	w := env.do(http.MethodGet, "/api/rental/meter-records/pending?period=2026-11", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("pending: %d %s", w.Code, w.Body.String())
	}
	rows := field(t, decodeBody(t, w), "data").([]interface{})
	if len(rows) != 0 {
		t.Fatalf("未入住租户仍进待抄: %#v", rows)
	}
}
