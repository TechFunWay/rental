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
