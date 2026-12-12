// tenant_export_roundtrip_test.go — 导出表直接导回（2026-12-12 用户反馈）。
package rental

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

// TestTenantExportRoundTrip 列表导出的 xlsx 能直接导回；即使没勾「房源」列也会被补上。
func TestTenantExportRoundTrip(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "青山村", RoomNo: "RT-101", DefaultRent: 900}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("造房源: %v", err)
	}
	if err := env.db.Create(&Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID,
		Name: "回导租户", Phone: "13800000002", Active: true,
	}).Error; err != nil {
		t.Fatalf("造租户: %v", err)
	}

	// 只勾姓名/电话（故意不带「房源」），导出应自动补上 room 列。
	w := env.do(http.MethodGet, "/api/rental/tenants/export?format=xlsx&columns=name,phone", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("导出: %d %s", w.Code, w.Body.String())
	}
	rows, err := readXLSXRecords(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("解析导出 xlsx: %v", err)
	}
	header := strings.Join(rows[0], ",")
	if !strings.Contains(header, "房源") || !strings.Contains(header, "姓名") {
		t.Fatalf("导出表头缺少身份列: %v", rows[0])
	}

	// 把导出的文件原样导回，应识别为更新而不是报错。
	imp := uploadContract(t, env, "/api/rental/tenants/import", "file", "export.xlsx", w.Body.Bytes())
	if imp.Code != http.StatusOK {
		t.Fatalf("导回: %d %s", imp.Code, imp.Body.String())
	}
	data := field(t, decodeBody(t, imp), "data").(map[string]interface{})
	if num(data["failed"]) != 0 {
		t.Fatalf("导回不应失败: %v", data)
	}
	if num(data["created"])+num(data["updated"]) != 1 {
		t.Fatalf("导回结果 = %v, want created+updated=1", data)
	}
}

// TestTenantImportMissingRoomColumnHint 没有房号/房源列时，错误提示要告诉用户怎么补。
func TestTenantImportMissingRoomColumnHint(t *testing.T) {
	env := setupEnv(t)
	body := "姓名,电话,备注\n张三,13800000003,无房号\n"
	w := uploadContract(t, env, "/api/rental/tenants/import", "file", "noroom.csv", []byte(body))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("状态 = %d, want 400", w.Code)
	}
	msg, _ := decodeBody(t, w)["message"].(string)
	if !strings.Contains(msg, "缺少必需列") || !strings.Contains(msg, "房源") {
		t.Errorf("提示应说明缺房号列并指出导出里叫「房源」: %q", msg)
	}
	if !strings.Contains(msg, "勾选") {
		t.Errorf("提示应给出操作建议（勾选房源列后重新导出）: %q", msg)
	}
}
