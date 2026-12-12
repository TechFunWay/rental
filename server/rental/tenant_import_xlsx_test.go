// tenant_import_xlsx_test.go — 租户导入支持 xlsx + 明确错误提示（2026-12-11 用户反馈）。
package rental

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// buildTenantXLSX 用真实下载接口生成 xlsx（模板），保证「模板能导入」闭环。
func buildTenantXLSX(t *testing.T, env *testEnv, rows [][]string) []byte {
	t.Helper()
	// 直接把行渲染成 xlsx：复用生产写入路径（gin context + ResponseWriter）。
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	writeXLSX(ctx, "t.xlsx", rows)
	return rec.Body.Bytes()
}

// TestTenantImportAcceptsXLSX 导入接受 .xlsx（导出是 xlsx，导入却只收 csv 会让用户白转一遍）。
func TestTenantImportAcceptsXLSX(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "阳光小区", RoomNo: "X101", DefaultRent: 1000}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("造房源: %v", err)
	}
	rows := [][]string{tenantColumns[:]}
	row := make([]string, len(tenantColumns))
	row[0], row[1], row[2], row[3] = "阳光小区", "X101", "张三", "13800000001"
	rows = append(rows, row)
	file := buildTenantXLSX(t, env, rows)

	w := uploadContract(t, env, "/api/rental/tenants/import", "file", "tenants.xlsx", file)
	if w.Code != http.StatusOK {
		t.Fatalf("xlsx 导入: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(data["created"]) != 1 || num(data["failed"]) != 0 {
		t.Fatalf("导入结果 = %v, want created=1 failed=0", data)
	}
}

// TestTenantImportHeaderErrorIsSpecific 表头校验的口径（2026-12-11 调整）：
//   - 列顺序不同、有多余列都要能导入（按表头名识别列）；
//   - 只有缺少必需列才报错，且要说清缺哪列、当前表头是什么。
func TestTenantImportHeaderErrorIsSpecific(t *testing.T) {
	env := setupEnv(t)

	// 1) 顺序不同但列齐：必须导入成功。
	ok := `房号,小区,姓名
101,阳光小区,张三
`
	w := uploadContract(t, env, "/api/rental/tenants/import", "file", "reordered.csv", []byte(ok))
	if w.Code != http.StatusOK {
		t.Fatalf("顺序不同的表头应可导入，状态 = %d: %s", w.Code, w.Body.String())
	}

	// 2) 缺少必需列（房号）：400，并指出缺什么、表头有什么。
	bad := `小区,姓名
阳光小区,李四
`
	w = uploadContract(t, env, "/api/rental/tenants/import", "file", "bad.csv", []byte(bad))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("缺房号状态 = %d, want 400: %s", w.Code, w.Body.String())
	}
	msg, _ := decodeBody(t, w)["message"].(string)
	if !strings.Contains(msg, "缺少必需列") || !strings.Contains(msg, "房号") {
		t.Errorf("错误提示缺少缺失列说明: %q", msg)
	}
	if !strings.Contains(msg, "当前表头") {
		t.Errorf("错误提示未列出当前表头: %q", msg)
	}
}

// TestTenantImportRejectsUnknownExtension 非 csv/xlsx 要给出明确的支持格式。
func TestTenantImportRejectsUnknownExtension(t *testing.T) {
	env := setupEnv(t)
	w := uploadContract(t, env, "/api/rental/tenants/import", "file", "tenants.txt", []byte("x"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("扩展名校验 = %d, want 400", w.Code)
	}
	msg, _ := decodeBody(t, w)["message"].(string)
	if !strings.Contains(msg, ".xlsx") || !strings.Contains(msg, ".csv") {
		t.Errorf("提示应说明支持 xlsx 与 csv: %q", msg)
	}
}
