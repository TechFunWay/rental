// tenant_export_roundtrip_inactive_test.go — 导出含已退租租户时导回不重复建（2026-12-12）。
package rental

import (
	"net/http"
	"testing"
)

func TestTenantExportRoundTripKeepsInactive(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "青山村", RoomNo: "RT-102", DefaultRent: 900}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("造房源: %v", err)
	}
	// 一位在租、一位已退租
	if err := env.db.Create(&Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID,
		Name: "在租甲", Phone: "13800000011", Active: true, MoveInDate: "2026-01-01",
	}).Error; err != nil {
		t.Fatalf("造在租租户: %v", err)
	}
	retired := Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID,
		Name: "退租乙", Phone: "13800000012", MoveOutDate: "2026-06-30",
	}
	if err := env.db.Create(&retired).Error; err != nil {
		t.Fatalf("造退租租户: %v", err)
	}
	// Active 列有 default:true，零值 false 会被 GORM 当成「用默认值」，必须显式置为已退租。
	if err := env.db.Model(&Tenant{}).Where("id = ?", retired.ID).Update("active", false).Error; err != nil {
		t.Fatalf("置为已退租: %v", err)
	}

	w := env.do(http.MethodGet, "/api/rental/tenants/export?format=xlsx&columns=name,phone,active,room&ledger_id="+itoa(env.personalLedger), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("导出: %d %s", w.Code, w.Body.String())
	}
	imp := uploadContract(t, env, "/api/rental/tenants/import", "file", "export.xlsx", w.Body.Bytes())
	if imp.Code != http.StatusOK {
		t.Fatalf("导回: %d %s", imp.Code, imp.Body.String())
	}

	var active, inactive int64
	env.db.Model(&Tenant{}).Where("room_id = ? AND active = ?", room.ID, true).Count(&active)
	env.db.Model(&Tenant{}).Where("room_id = ? AND active = ?", room.ID, false).Count(&inactive)
	if active != 1 {
		t.Errorf("在租租户数 = %d, want 1（导回不应新增）", active)
	}
	if inactive != 1 {
		t.Errorf("退租租户数 = %d, want 1（导回不应新增）", inactive)
	}
}
