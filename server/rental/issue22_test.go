package rental

// GitHub issue #22 回归：房源导入水费单价、租客导入租金。

import (
	"net/http"
	"testing"
)

func TestRoomImportWaterPriceOverride(t *testing.T) {
	env := setupEnv(t)
	csvBody := "房号,小区,水费单价\n201,清水湾,6.5\n"
	w := importRoomsCSVBody(env, csvBody)
	if w.Code != http.StatusOK {
		t.Fatalf("import rooms: %d %s", w.Code, w.Body.String())
	}
	res := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if res["created"].(float64) != 1 {
		t.Fatalf("created = %v, want 1 (%s)", res["created"], w.Body.String())
	}
	room := findImportedRoom(t, env, "清水湾", "201")
	if room.WaterPriceOverride == nil || *room.WaterPriceOverride != 6.5 {
		t.Fatalf("WaterPriceOverride = %v, want 6.5", room.WaterPriceOverride)
	}
	cfg := effectiveRoomBilling(env.db, &room)
	if cfg.WaterAmount != 6.5 {
		t.Fatalf("生效水费单价 = %v, want 6.5", cfg.WaterAmount)
	}

	// 非法水费单价应整行报错，不静默落库。
	bad := "房号,小区,水费单价\n202,清水湾,abc\n"
	w = importRoomsCSVBody(env, bad)
	res = field(t, decodeBody(t, w), "data").(map[string]interface{})
	if res["failed"].(float64) != 1 {
		t.Fatalf("非法水费单价应失败: %s", w.Body.String())
	}
}

func TestTenantImportRentColumn(t *testing.T) {
	rec := tenantTemplateRow(map[string]string{
		"小区": "阳光小区", "房号": "101", "姓名": "张三", "押金": "3000", "租金": "1280.5",
	})
	row, errs := parseTenantImportRow(rec)
	if len(errs) != 0 {
		t.Fatalf("解析报错: %v", errs)
	}
	if !row.RentSet || row.Rent != 1280.5 {
		t.Fatalf("Rent=%v RentSet=%v, want 1280.5/true", row.Rent, row.RentSet)
	}
	tenant := Tenant{}
	applyTenantImportRow(&tenant, row, true, nil)
	if tenant.RentOverride == nil || *tenant.RentOverride != 1280.5 {
		t.Fatalf("RentOverride = %v, want 1280.5", tenant.RentOverride)
	}
	if cols := tenantColumns; len(cols) == 0 || cols[len(cols)-1] != "租金" {
		t.Fatalf("模板最后列应为租金，got %v", cols)
	}
}
