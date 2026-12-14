// import_preview_test.go — 「导入预览 + 逐条导入」与租客同人识别的回归测试。
//
// 覆盖 2026-12-13 用户提出的匹配规则问题：
//   - 同名、一个有身份证一个没有、手机号都为空 → 算什么；
//   - 没有身份证时按手机号；
//   - 身份证相同但手机号/姓名不同 → 算不算更新（冲突要显示出来）；
//   - 预览绝不写库；逐条导入幂等（重复点不会建两条）。
package rental

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const previewTenantHeader = "小区,房号,姓名,电话,身份证号,入住日期,租约到期日,押金,水费模式,水费单价,水费包月金额,缴费周期,缴费日,提前提醒天数,备注"
const previewRoomHeader = "房号,小区,楼栋,单元,楼层,默认租金,默认卫生费,默认管理费,电费单价,燃气单价,水表底数,电表底数,燃气表底数,备注,定位地址,面积(㎡),房源类型"

// previewImportJSON 上传表格做预览并解出响应体；断言 HTTP 200。
func previewImportJSON(t *testing.T, env *testEnv, path string, header string, rows []string) ImportPreviewResult {
	t.Helper()
	body := header
	for _, row := range rows {
		body += "\n" + row
	}
	w := uploadContract(t, env, path, "file", "import.csv", []byte(body+"\n"))
	if w.Code != http.StatusOK {
		t.Fatalf("预览 %s：%d %s", path, w.Code, w.Body.String())
	}
	raw, _ := json.Marshal(field(t, decodeBody(t, w), "data"))
	var out ImportPreviewResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("解析预览响应：%v %s", err, w.Body.String())
	}
	return out
}

func previewRowByLine(rows []ImportPreviewRow, line int) ImportPreviewRow {
	for _, row := range rows {
		if row.Line == line {
			return row
		}
	}
	panic(fmt.Sprintf("预览缺少第 %d 行", line))
}

// setTenantImportBusinessConfig 直接改业务配置值，等价系统管理页的开关。
// 测试环境的 setupEnv 不跑应用 Migrate，所以这里先补种再改值。
func setTenantImportBusinessConfig(t *testing.T, env *testEnv, key string, value string) {
	t.Helper()
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("补种业务配置：%v", err)
	}
	var row BusinessConfig
	if err := env.db.Where("`key` = ?", key).First(&row).Error; err != nil {
		t.Fatalf("读取业务配置 %s：%v", key, err)
	}
	row.Value = value
	if err := env.db.Save(&row).Error; err != nil {
		t.Fatalf("写入业务配置 %s：%v", key, err)
	}
}

func commitImportRowJSON(t *testing.T, env *testEnv, path string, body map[string]interface{}) (int, string, map[string]interface{}) {
	t.Helper()
	w := env.do(http.MethodPost, path, body)
	data := decodeBody(t, w)
	message, _ := data["message"].(string)
	out, _ := data["data"].(map[string]interface{})
	return w.Code, message, out
}

// countImportTenants 库内租户总数（避开成员模块测试里同名的成员计数助手）。
func countImportTenants(t *testing.T, env *testEnv) int64 {
	t.Helper()
	var n int64
	if err := env.db.Model(&Tenant{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// 预览必须只读：整批不落一行，行数与库内一致。
func TestImportPreviewIsReadOnly(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")
	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		"阳光小区,101,张三,13800000001,110101199001011234,2026-01-01,2026-12-31,3000,按吨,5,,月付,5,3,预览不落库",
		",101,,,,,,,,,,,,,姓名缺失",
		"阳光小区,999,李四,,,,,,,,,,,,房源不存在",
	})
	if body.Summary.Total != 3 {
		t.Fatalf("总行数 = %v, want 3：%+v", body.Summary.Total, body.Summary)
	}
	if body.Summary.Create != 1 || body.Summary.Error != 2 {
		t.Fatalf("汇总 = %+v, want create=1 error=2", body.Summary)
	}
	if got := countImportTenants(t, env); got != 0 {
		t.Fatalf("预览后库内租户 = %d，want 0（预览只读）", got)
	}
	row := previewRowByLine(body.Rows, 2)
	if row.Suggested != "create" || row.Locked {
		t.Fatalf("首行判定 = %s locked=%v, want create/可手选", row.Suggested, row.Locked)
	}
	if len(body.Columns) != len(tenantColumns) {
		t.Fatalf("列数 = %d, want %d", len(body.Columns), len(tenantColumns))
	}
	if body.MatchRule != tenantImportMatchRoomName {
		t.Fatalf("默认匹配口径 = %s, want room_name（默认保持老行为）", body.MatchRule)
	}
}

// 用户提的三个重复校验场景：默认口径（房源+姓名）下的判定。
func TestImportPreviewTenantMatchRoomNameDefault(t *testing.T) {
	env := setupEnv(t)
	room101 := seedCommunityRoom(t, env, "阳光小区", "101")
	seedCommunityRoom(t, env, "阳光小区", "202")
	if err := env.db.Create(&Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room101,
		Name: "张三", Phone: "13800000001", IDCard: "110101199001011234",
		Active: true, PayDay: tenantFollowGlobal, RemindDays: tenantFollowGlobal,
	}).Error; err != nil {
		t.Fatal(err)
	}

	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		// 1) 同名、本行身份证与手机号都为空 → 同房源同名 → 更新
		"阳光小区,101,张三,,,,,,,,,,,,,同名空证件",
		// 2) 同名但另一间房 → 没有身份证可比 → 默认新增（候选里给出同名档案）
		"阳光小区,202,张三,13800000001,,,,,,,,,,,,另一间房同名",
		// 3) 身份证相同、姓名不同 → 默认口径不算同人 → 新增（避免误覆盖）
		"阳光小区,101,王五,13900000002,110101199001011234,,,,,,,,,,,身份证相同姓名不同",
	})

	first := previewRowByLine(body.Rows, 2)
	if first.Suggested != importActionUpdate {
		t.Fatalf("同名空证件行判定 = %s, want update：%+v", first.Suggested, first)
	}
	if first.Target == nil || first.Target.ID != room101 && first.Target.Kind != "tenant" {
		t.Fatalf("更新目标异常：%+v", first.Target)
	}

	second := previewRowByLine(body.Rows, 3)
	if second.Suggested != importActionCreate {
		t.Fatalf("另一间房同名判定 = %s, want create", second.Suggested)
	}
	if second.Target != nil {
		t.Fatalf("另一间房同名不应自动选目标：%+v", second.Target)
	}

	third := previewRowByLine(body.Rows, 4)
	if third.Suggested != importActionCreate {
		t.Fatalf("默认口径下身份证相同不应自动判同人，want create, got %s", third.Suggested)
	}
}

// 切到 identity 口径后：身份证相同即同人（哪怕姓名、手机号不同），
// 没身份证时按手机号相同判定；差异必须作为冲突显示出来。
func TestImportPreviewTenantMatchIdentityMode(t *testing.T) {
	env := setupEnv(t)
	room101 := seedCommunityRoom(t, env, "阳光小区", "101")
	if err := env.db.Create(&Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room101,
		Name: "张三", Phone: "13800000001", IDCard: "110101199001011234",
		Active: true, PayDay: tenantFollowGlobal, RemindDays: tenantFollowGlobal,
	}).Error; err != nil {
		t.Fatal(err)
	}
	setTenantImportBusinessConfig(t, env, tenantImportMatchBusinessConfigKey, tenantImportMatchIdentity)

	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		// 身份证相同、姓名与手机号都不同 → 同人，建议更新，并把差异列为冲突
		"阳光小区,101,李四,13900000002,110101199001011234,,,,,,,,,,,身份证相同",
		// 无身份证、手机号相同 → 同人，建议更新
		"阳光小区,101,张三,13800000001,,,,,,,,,,,,,无身份证按手机",
		// 身份证与手机号都没有、姓名不同 → 新增
		"阳光小区,101,赵六,,,,,,,,,,,,,全新的人",
	})

	first := previewRowByLine(body.Rows, 2)
	if first.Suggested != importActionUpdate || first.Target == nil || first.Target.MatchBy != "id_card" {
		t.Fatalf("身份证相同应判定同人更新：%+v", first)
	}
	if !strings.Contains(strings.Join(first.Conflicts, "|"), "姓名不同") || !strings.Contains(strings.Join(first.Conflicts, "|"), "手机号不同") {
		t.Fatalf("冲突未列出姓名/手机号差异：%+v", first.Conflicts)
	}

	second := previewRowByLine(body.Rows, 3)
	if second.Suggested != importActionUpdate || second.Target == nil {
		t.Fatalf("无身份证应按手机号命中：%+v", second)
	}

	third := previewRowByLine(body.Rows, 4)
	if third.Suggested != importActionCreate {
		t.Fatalf("全新的人应新增，got %s", third.Suggested)
	}
}

// 逐条导入：手选新增/更新、跳过，以及重复提交同一行的幂等。
func TestImportRowCommitModesAndIdempotent(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")
	setTenantImportBusinessConfig(t, env, tenantImportMatchBusinessConfigKey, tenantImportMatchIdentity)

	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		"阳光小区,101,张三,13800000001,110101199001011234,2026-01-01,,3000,,,,,,,,首次导入",
		"阳光小区,101,张三,13911112222,,,,,,,,,,,,,同名要手选新增",
		"阳光小区,101,李四,,,,,,,,,,,,,这一行跳过",
	})
	if body.Summary.Total != 3 {
		t.Fatalf("预览行数 = %d, want 3", body.Summary.Total)
	}
	valuesOf := func(line int) map[string]interface{} {
		row := previewRowByLine(body.Rows, line)
		vals := map[string]interface{}{}
		for k, v := range row.Values {
			vals[k] = v
		}
		return vals
	}

	// 第 1 行：手选新增 → 落库。
	code, msg, data := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": valuesOf(2), "action": "create",
	})
	if code != http.StatusOK {
		t.Fatalf("逐条导入第 1 行：%d %s", code, msg)
	}
	if data["status"] != importStatusCreated {
		t.Fatalf("第 1 行状态 = %v, want created", data["status"])
	}
	if got := countImportTenants(t, env); got != 1 {
		t.Fatalf("导入后租户数 = %d, want 1", got)
	}

	// 同一行再提交一次：批次幂等，网络重试或用户再点一次不会写第二条。
	code, msg, data = commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": valuesOf(2), "action": "create",
	})
	if code != http.StatusOK || data["status"] != importStatusCreated {
		t.Fatalf("重复提交应幂等返回原状态：%d %s %+v", code, msg, data)
	}
	if got := countImportTenants(t, env); got != 1 {
		t.Fatalf("重复提交后租户数 = %d, want 1（幂等）", got)
	}

	// 第 2 行：库里已有同名在租，用户手选「新增」→ 尊重选择再建一条。
	code, msg, data = commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 1, "values": valuesOf(3), "action": "create",
	})
	if code != http.StatusOK || data["status"] != importStatusCreated {
		t.Fatalf("手选新增失败：%d %s %+v", code, msg, data)
	}
	if got := countImportTenants(t, env); got != 2 {
		t.Fatalf("手选新增后租户数 = %d, want 2", got)
	}

	// 同一行改成「更新」并指向第一条：应更新而不是再建一条。
	var first Tenant
	if err := env.db.Where("name = ?", "张三").Order("id ASC").First(&first).Error; err != nil {
		t.Fatal(err)
	}
	code, msg, data = commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 1, "values": valuesOf(3), "action": "update", "tenant_id": first.ID,
	})
	if code != http.StatusOK || data["status"] != importStatusUpdated {
		t.Fatalf("手选更新失败：%d %s %+v", code, msg, data)
	}
	if got := countImportTenants(t, env); got != 2 {
		t.Fatalf("更新后租户数 = %d, want 2", got)
	}
	var updated Tenant
	if err := env.db.First(&updated, first.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updated.Phone != "13911112222" {
		t.Fatalf("更新未写入手机号：%+v", updated)
	}

	// 第 3 行：跳过 → 不落库。
	code, msg, data = commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 2, "values": valuesOf(4), "action": "skip",
	})
	if code != http.StatusOK || data["status"] != importStatusSkipped {
		t.Fatalf("跳过行应返回 skipped：%d %s %+v", code, msg, data)
	}
	if got := countImportTenants(t, env); got != 2 {
		t.Fatalf("跳过后租户数 = %d, want 2", got)
	}
}

// valuesMap 把预览行的 values 转成 map[string]interface{}（JSON 请求体用）。
func valuesMap(row ImportPreviewRow) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v := range row.Values {
		out[k] = v
	}
	return out
}

// 房源与账单的唯一键由系统判定：预览里锁定动作，逐条导入拒绝手动 create/update。
func TestImportRowRoomsAndBillsLockManualMode(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")

	// 建档时没填楼栋/单元，导入行也必须留空才会命中同一间房（与整批导入同口径）。
	rooms := previewImportJSON(t, env, "/api/rental/rooms/import/preview", previewRoomHeader, []string{
		"101,阳光小区,,,,1600,10,30,1.2,3.5,100,800,50,已存在,XX路,68,estate",
		"888,阳光小区,,,,1200,,,,,,,,新房源,,,",
	})
	if rooms.Rows[0].Suggested != importActionUpdate || !rooms.Rows[0].Locked || rooms.Rows[0].Target == nil {
		t.Fatalf("房源更新行应被锁定并给出目标：%+v", rooms.Rows[0])
	}
	if rooms.Rows[1].Suggested != importActionCreate || !rooms.Rows[1].Locked {
		t.Fatalf("房源新增行应被锁定：%+v", rooms.Rows[1])
	}
	if code, msg, _ := commitImportRowJSON(t, env, "/api/rental/rooms/import/row", map[string]interface{}{
		"batch": rooms.Batch, "index": 0, "values": valuesMap(rooms.Rows[0]), "action": "create",
	}); code != http.StatusBadRequest || !strings.Contains(msg, "不能手动指定") {
		t.Fatalf("房源手选新增应 400：%d %s", code, msg)
	}
	if code, _, data := commitImportRowJSON(t, env, "/api/rental/rooms/import/row", map[string]interface{}{
		"batch": rooms.Batch, "index": 1, "values": valuesMap(rooms.Rows[1]), "action": "auto",
	}); code != http.StatusOK || data["status"] != importStatusCreated {
		t.Fatalf("房源逐条导入新增失败：%d %+v", code, data)
	}
	if code, _, data := commitImportRowJSON(t, env, "/api/rental/rooms/import/row", map[string]interface{}{
		"batch": rooms.Batch, "index": 0, "values": valuesMap(rooms.Rows[0]), "action": "auto",
	}); code != http.StatusOK || data["status"] != importStatusUpdated {
		t.Fatalf("房源逐条导入更新失败：%d %+v", code, data)
	}
	var updatedRoom Room
	if err := env.db.Where("community = ? AND room_no = ?", "阳光小区", "101").First(&updatedRoom).Error; err != nil {
		t.Fatal(err)
	}
	if updatedRoom.DefaultRent != 1600 {
		t.Fatalf("房源更新未生效：%+v", updatedRoom)
	}
	var room Room
	if err := env.db.Where("community = ? AND room_no = ?", "阳光小区", "888").First(&room).Error; err != nil {
		t.Fatalf("房源未落库：%v", err)
	}

	billHeader := strings.Join(billColumns, ",")
	bills := previewImportJSON(t, env, "/api/rental/import/preview", billHeader, []string{
		"101,张三,2026-05,1500,100,112,800,920,50,56,5,1.2,3.5,10,30,0,预览,按吨,月付",
	})
	if bills.Rows[0].Suggested != importActionCreate || bills.Rows[0].Target != nil {
		t.Fatalf("新账单应建议新增：%+v", bills.Rows[0])
	}
	if code, _, data := commitImportRowJSON(t, env, "/api/rental/import/row", map[string]interface{}{
		"batch": bills.Batch, "index": 0, "values": valuesMap(bills.Rows[0]), "action": "auto",
	}); code != http.StatusOK || data["status"] != importStatusCreated {
		t.Fatalf("账单逐条导入失败：%d %+v", code, data)
	}
	var billCount int64
	if err := env.db.Model(&Bill{}).Count(&billCount).Error; err != nil || billCount != 1 {
		t.Fatalf("预览不应写库，账单数 = %d err = %v", billCount, err)
	}

	again := previewImportJSON(t, env, "/api/rental/import/preview", billHeader, []string{
		"101,张三,2026-05,1600,100,112,800,920,50,56,5,1.2,3.5,10,30,0,改了租金,按吨,月付",
	})
	if again.Rows[0].Suggested != importActionUpdate || again.Rows[0].Target == nil {
		t.Fatalf("同房同月应建议更新并给出目标：%+v", again.Rows[0])
	}
	if code, _, data := commitImportRowJSON(t, env, "/api/rental/import/row", map[string]interface{}{
		"batch": again.Batch, "index": 0, "values": valuesMap(again.Rows[0]), "action": "auto",
	}); code != http.StatusOK || data["status"] != importStatusUpdated {
		t.Fatalf("账单更新应返回 updated：%d %+v", code, data)
	}
	var updated Bill
	if err := env.db.Where("room_no = ? AND period = ?", "101", "2026-05").First(&updated).Error; err != nil {
		t.Fatal(err)
	}
	if updated.Rent != 1600 {
		t.Fatalf("更新未生效：rent = %v", updated.Rent)
	}
	var billRowsAfter int64
	if err := env.db.Model(&Bill{}).Count(&billRowsAfter).Error; err != nil || billRowsAfter != 1 {
		t.Fatalf("更新不应新增账单，rows = %d err = %v", billRowsAfter, err)
	}
}

// 批次隔离：未知批次、跨业务类型、越界行号、更新目标不存在都必须明确报错。
func TestImportRowBatchIsolationAndErrors(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")
	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		"阳光小区,101,张三,,,,,,,,,,,,,隔离测试",
	})
	values := valuesMap(body.Rows[0])
	if code, msg, _ := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": "not-a-batch", "index": 0, "values": values, "action": "create",
	}); code != http.StatusBadRequest || !strings.Contains(msg, "预览") {
		t.Fatalf("未知批次应提示重新预览：%d %s", code, msg)
	}
	if code, _, _ := commitImportRowJSON(t, env, "/api/rental/rooms/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": values, "action": "auto",
	}); code != http.StatusBadRequest {
		t.Fatalf("跨业务类型复用批次应 400：%d", code)
	}
	if code, msg, _ := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 99, "values": values, "action": "create",
	}); code != http.StatusBadRequest || !strings.Contains(msg, "行号") {
		t.Fatalf("越界行号应 400：%d %s", code, msg)
	}
	if code, msg, _ := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": values, "action": "update", "tenant_id": 4242,
	}); code != http.StatusBadRequest || !strings.Contains(msg, "不存在") {
		t.Fatalf("更新目标不存在应 400：%d %s", code, msg)
	}
	if got := countImportTenants(t, env); got != 0 {
		t.Fatalf("失败路径不应写库，租户数 = %d", got)
	}
}

// 权限：预览与逐条导入都会带出台账里的姓名/证件/手机号，档位必须与导入本身一致（full）。
func TestImportPreviewRequiresFullPermission(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "import-owner")
	memberID, memberTok := mkUser(t, env, "import-viewer", UserStatusActive)
	addActiveMember(t, env, owner.ledgerID, memberID, ModulePerms{
		ModuleTenants: PermView, ModuleRooms: PermView, ModuleBills: PermView,
	})
	previewPath := "/api/rental/tenants/import/preview?ledger_id=" + itoa(owner.ledgerID)
	w := doUploadAs(t, env.r, previewPath, memberTok, "file", "t.csv", []byte(previewTenantHeader+"\n"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("view 成员预览 = %d, want 403：%s", w.Code, w.Body.String())
	}
	if code, _, _ := commitImportRowJSONAs(t, env, "/api/rental/tenants/import/row?ledger_id="+itoa(owner.ledgerID), memberTok, map[string]interface{}{
		"batch": "x", "index": 0, "action": "create",
	}); code != http.StatusForbidden {
		t.Fatalf("view 成员逐条导入应 403，got %d", code)
	}
}

// doUploadAs 用指定 token 上传 multipart 表单（权限用例需要以他人身份调用）。
func doUploadAs(t *testing.T, r http.Handler, path, token, field, name string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile(field, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// commitImportRowJSONAs 以指定 token 调逐条导入接口。
func commitImportRowJSONAs(t *testing.T, env *testEnv, path, token string, body map[string]interface{}) (int, string, map[string]interface{}) {
	t.Helper()
	w := doJSON(env.r, http.MethodPost, path, token, body)
	data := decodeBody(t, w)
	message, _ := data["message"].(string)
	out, _ := data["data"].(map[string]interface{})
	return w.Code, message, out
}

// 业务配置开启后：租客导入遇到不存在的房源自动补建房源（默认关闭＝老行为）。
func TestImportRowTenantAutoCreateRoom(t *testing.T) {
	env := setupEnv(t)
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatal(err)
	}
	seedCommunityRoom(t, env, "阳光小区", "101")
	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		"阳光小区,777,张三,13800000009,,,,,,,,,,,,,默认应报错",
	})
	if len(body.Rows[0].Errors) == 0 {
		t.Fatalf("默认口径下房源不存在应报错：%+v", body.Rows[0])
	}

	setTenantImportBusinessConfig(t, env, tenantImportAutoCreateRoomBusinessConfigKey, "true")
	auto := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		"阳光小区,777,张三,13800000009,,,,,,,,,,,,,自动建房源",
	})
	if len(auto.Rows[0].Errors) > 0 {
		t.Fatalf("开启自动建档后不应报错：%+v", auto.Rows[0])
	}
	if auto.Rows[0].Suggested != importActionCreate {
		t.Fatalf("应建议新增：%+v", auto.Rows[0])
	}
	warned := false
	for _, msg := range auto.Rows[0].Warnings {
		if strings.Contains(msg, "自动建档") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("要提示会自动建房源：%+v", auto.Rows[0].Warnings)
	}
	if code, msg, data := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": auto.Batch, "index": 0, "values": valuesMap(auto.Rows[0]), "action": "create",
	}); code != http.StatusOK {
		t.Fatalf("自动建房源后导入失败：%d %s %+v", code, msg, data)
	}
	var room Room
	if err := env.db.Where("community = ? AND room_no = ?", "阳光小区", "777").First(&room).Error; err != nil {
		t.Fatalf("房源未自动建档：%v", err)
	}
	var tenant Tenant
	if err := env.db.Where("room_id = ? AND name = ?", room.ID, "张三").First(&tenant).Error; err != nil {
		t.Fatalf("租户未挂到自动建的房源：%v", err)
	}
	if !tenant.Active {
		t.Fatalf("新建租户应在租：%+v", tenant)
	}
}

// 文件层面的错误必须可操作：坏表头指出缺哪列、空表与超限各有明确说法。
func TestImportPreviewFileErrors(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")

	w := uploadContract(t, env, "/api/rental/tenants/import/preview", "file", "bad.csv",
		[]byte("姓名,手机\n张三,13800000000\n"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("缺必需列应 400：%d %s", w.Code, w.Body.String())
	}
	if msg, _ := decodeBody(t, w)["message"].(string); !strings.Contains(msg, "房号") {
		t.Fatalf("报错要指出缺哪一列：%q", msg)
	}

	if w := uploadContract(t, env, "/api/rental/tenants/import/preview", "file", "empty.csv",
		[]byte(previewTenantHeader+"\n")); w.Code != http.StatusBadRequest {
		t.Fatalf("只有表头应 400：%d %s", w.Code, w.Body.String())
	}

	lines := make([]string, 0, importPreviewMaxRows+3)
	for i := 0; i < importPreviewMaxRows+3; i++ {
		lines = append(lines, fmt.Sprintf("阳光小区,101,租户%d,,,,,,,,,,,,,超限", i))
	}
	big := uploadContract(t, env, "/api/rental/tenants/import/preview", "file", "big.csv",
		[]byte(previewTenantHeader+"\n"+strings.Join(lines, "\n")+"\n"))
	if big.Code != http.StatusBadRequest {
		t.Fatalf("超过行数上限应 400：%d %s", big.Code, big.Body.String())
	}
	if msg, _ := decodeBody(t, big)["message"].(string); !strings.Contains(msg, "拆分") {
		t.Fatalf("超限报错要给出做法：%q", msg)
	}

	if w := uploadContract(t, env, "/api/rental/tenants/import/preview", "file", "note.txt",
		[]byte("x")); w.Code != http.StatusBadRequest {
		t.Fatalf("非 csv/xlsx 应 400：%d", w.Code)
	}

	// 预览接口任何情况下都不能写库。
	if got := countImportTenants(t, env); got != 0 {
		t.Fatalf("错误路径写了 %d 条租户", got)
	}
}

// 房源预览：文件内重复要报错，非法数字要落到具体列。
func TestImportPreviewRoomRowErrors(t *testing.T) {
	env := setupEnv(t)
	body := previewImportJSON(t, env, "/api/rental/rooms/import/preview", previewRoomHeader, []string{
		"101,阳光小区,,,,,,,,,,,,,,,",
		"101,阳光小区,,,,,,,,,,,,,,,",
		"102,阳光小区,,,,ABC,,,,,,,,,,,,",
		",阳光小区,,,,,,,,,,,,,,,",
	})
	if code := previewRowByLine(body.Rows, 3); code.Suggested != "error" || !strings.Contains(strings.Join(code.Errors, "|"), "与第 2 行重复") {
		t.Fatalf("文件内重复未报错：%+v", code)
	}
	if row := previewRowByLine(body.Rows, 4); !strings.Contains(strings.Join(row.Errors, "|"), "默认租金不是有效数字") {
		t.Fatalf("非法数字未定位到列：%+v", row.Errors)
	}
	if row := previewRowByLine(body.Rows, 5); !strings.Contains(strings.Join(row.Errors, "|"), "房号不能为空") {
		t.Fatalf("空房号未报错：%+v", row.Errors)
	}
	if body.Summary.Error != 3 || body.Summary.Create != 1 {
		t.Fatalf("汇总异常：%+v", body.Summary)
	}
}

// 业务配置补种必须幂等（每次启动都会跑一遍迁移）。
func TestSeedTenantImportConfigsIdempotent(t *testing.T) {
	env := setupEnv(t)
	if err := seedTenantImportConfigs(env.db); err != nil {
		t.Fatalf("repeat seed: %v", err)
	}
	var match, auto int64
	if err := env.db.Model(&BusinessConfig{}).Where("`key` = ?", tenantImportMatchBusinessConfigKey).Count(&match).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&BusinessConfig{}).Where("`key` = ?", tenantImportAutoCreateRoomBusinessConfigKey).Count(&auto).Error; err != nil {
		t.Fatal(err)
	}
	if match != 1 || auto != 1 {
		t.Fatalf("补种后配置行数 match=%d auto=%d, want 1/1", match, auto)
	}
	if tenantImportIdentityMatchEnabled(env.db) {
		t.Fatal("默认口径必须是 room_name（保持老用户行为）")
	}
	if tenantImportAutoCreateRoomEnabled(env.db) {
		t.Fatal("默认不能自动建房源")
	}
}

// 预览里改数字列必须能提交：界面上的 <input type=number> 会把值发成 JSON number，
// 接口若按 map[string]string 绑定就会「一改数字就 400」（2026-12-13 本机验证时发现）。
func TestImportRowAcceptsNumericCellValues(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")
	body := previewImportJSON(t, env, "/api/rental/rooms/import/preview", previewRoomHeader, []string{
		"505,阳光小区,,,,1500,,,,,,,,,,,数字列测试",
	})
	w := doJSON(env.r, http.MethodPost, "/api/rental/rooms/import/row?ledger_id="+itoa(env.personalLedger), env.token, map[string]interface{}{
		"batch": body.Batch,
		"index": 0,
		"values": map[string]interface{}{
			"房号": "505", "小区": "阳光小区", "默认租金": 1680.5, "默认卫生费": 20, "备注": nil,
		},
		"action": "auto",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("数字单元格应被接受：%d %s", w.Code, w.Body.String())
	}
	var room Room
	if err := env.db.Where("community = ? AND room_no = ?", "阳光小区", "505").First(&room).Error; err != nil {
		t.Fatalf("未落库：%v", err)
	}
	if room.DefaultRent != 1680.5 || room.DefaultSanitationFee != 20 {
		t.Fatalf("数字值写错：rent=%v clean=%v", room.DefaultRent, room.DefaultSanitationFee)
	}
	again := doJSON(env.r, http.MethodPost, "/api/rental/rooms/import/row?ledger_id="+itoa(env.personalLedger), env.token, map[string]interface{}{
		"batch": body.Batch, "index": 0,
		"values": map[string]interface{}{"房号": "505", "小区": "阳光小区", "默认租金": 1680.5, "默认卫生费": 20},
		"action": "auto",
	})
	var out struct {
		Data ImportRowResult `json:"data"`
	}
	_ = json.Unmarshal(again.Body.Bytes(), &out)
	if again.Code != http.StatusOK || out.Data.Reason == "" {
		t.Fatalf("重复提交应幂等返回：%d %s", again.Code, again.Body.String())
	}
}

// 未手选的行由服务端按实时库重判：同一文件里的后一行不能把前一行刚建的档案再建一遍。
func TestImportRowAutoModeRejudgesAgainstLiveDB(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")
	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		"阳光小区,101,王大一,,,,,,,,,,,,,第一条",
		"阳光小区,101,王大一,,,,,,,,,,,,,第二条同名",
	})
	if body.Rows[0].Suggested != importActionCreate || body.Rows[1].Suggested != importActionCreate {
		t.Fatalf("预览时库里没有档案，两行都该是新增：%+v / %+v", body.Rows[0], body.Rows[1])
	}
	if code, _, data := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": valuesMap(body.Rows[0]), "action": "auto",
	}); code != http.StatusOK || data["status"] != importStatusCreated {
		t.Fatalf("第一条应新增：%d %+v", code, data)
	}
	if code, _, data := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 1, "values": valuesMap(body.Rows[1]), "action": "auto",
	}); code != http.StatusOK || data["status"] != importStatusUpdated {
		t.Fatalf("第二条同名同房源应按实时库判为更新：%d %+v", code, data)
	}
	if got := countImportTenants(t, env); got != 1 {
		t.Fatalf("同文件重复行不应建两条，租户数 = %d", got)
	}
}

// tenantRowWithStatus 拼一行「模板 15 列 + 状态列」的导出表数据：
// 手数逗号极易把状态列挤到第 17 列（模板有 15 列，状态在索引 15），用助手保证列位。
func tenantRowWithStatus(roomNo, name, status string) string {
	rec := []string{"阳光小区", roomNo, name}
	for len(rec) < 15 {
		rec = append(rec, "")
	}
	return strings.Join(append(rec, status), ",")
}

// ---------------------------------------------------------------------------
// 2026-12-13 只读复查发现项的回归用例
// ---------------------------------------------------------------------------

const previewTenantHeaderWithStatus = previewTenantHeader + ",状态"

// A1：导出表带「状态」列时，退租标记必须落在自己那一行，不能整体错位一行。
func TestImportPreviewTenantInactiveFlagNotShifted(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "阳光小区", "101")
	checkedOut := Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
		Name: "旧客", PayDay: tenantFollowGlobal, RemindDays: tenantFollowGlobal,
	}
	if err := env.db.Create(&checkedOut).Error; err != nil {
		t.Fatal(err)
	}
	// Active 的 gorm default:true 会顶掉零值 false，必须显式落库（与既有测试同口径）。
	if err := env.db.Model(&checkedOut).Update("active", false).Error; err != nil {
		t.Fatal(err)
	}
	setTenantImportBusinessConfig(t, env, tenantImportMatchBusinessConfigKey, tenantImportMatchIdentity)
	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeaderWithStatus, []string{
		tenantRowWithStatus("101", "新客A", "在租"),
		tenantRowWithStatus("101", "旧客", "已退租"),
	})
	first := previewRowByLine(body.Rows, 2)
	if first.Suggested != importActionCreate {
		t.Fatalf("在租行应按在租口径判定，got %s（%v）", first.Suggested, first.Errors)
	}
	second := previewRowByLine(body.Rows, 3)
	if second.Suggested != importActionUpdate || second.Target == nil || second.Target.Active {
		t.Fatalf("退租行应命中已退租档案并显示为退租，got %+v", second)
	}
	if code, _, data := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": valuesMap(first), "action": "auto",
	}); code != http.StatusOK || data["status"] != importStatusCreated {
		t.Fatalf("在租行应新增：%d %+v", code, data)
	}
	if code, _, data := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 1, "values": valuesMap(second), "action": "auto",
	}); code != http.StatusOK {
		t.Fatalf("退租行提交失败：%d %+v", code, data)
	}
	var tenants []Tenant
	if err := env.db.Where("name = ?", "旧客").Find(&tenants).Error; err != nil {
		t.Fatal(err)
	}
	if len(tenants) != 1 || tenants[0].Active {
		t.Fatalf("退租行不应新建在租档案，got %d 条 active=%v", len(tenants), tenants[0].Active)
	}
}

// A2：action=auto 不能拿前端传的 tenant_id 当写入目标（预览后库可能已变，也不能由客户端指定改谁）。
func TestImportRowAutoIgnoresClientTenantID(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")
	var seedRoomID uint
	if err := env.db.Model(&Room{}).Where("community = ? AND room_no = ?", "阳光小区", "101").Select("id").Row().Scan(&seedRoomID); err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: seedRoomID,
		Name: "张三", Phone: "13800001111", Active: true, PayDay: tenantFollowGlobal, RemindDays: tenantFollowGlobal,
	}).Error; err != nil {
		t.Fatal(err)
	}
	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		"阳光小区,101,张三,,2000,,,,,,,,,,,押金补登",
	})
	code, msg, data := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": valuesMap(body.Rows[0]), "action": "auto", "tenant_id": 987654,
	})
	if code != http.StatusOK {
		t.Fatalf("auto 忽略不存在的 tenant_id 后应实时匹配成功：%d %s", code, msg)
	}
	if data["status"] != importStatusUpdated {
		t.Fatalf("应判为更新，got %+v", data)
	}
	var n int64
	if err := env.db.Model(&Tenant{}).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("不应新建档案，rows=%d err=%v", n, err)
	}
}

// M1：表里标了已退租的行，手选「新增」也要挡下，不能把退租名单拉回在租。
func TestImportRowInactiveCannotCreateActive(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")
	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeaderWithStatus, []string{
		tenantRowWithStatus("101", "退户张三", "已退租"),
	})
	code, msg, _ := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": valuesMap(body.Rows[0]), "action": "create",
	})
	if code != http.StatusBadRequest || !strings.Contains(msg, "已退租") {
		t.Fatalf("退租行手选新增应被挡下：%d %s", code, msg)
	}
	if got := countImportTenants(t, env); got != 0 {
		t.Fatalf("被挡下不应写库，租户数 = %d", got)
	}
}

// roomImportRow 按房源模板 17 列拼一行，避免手数逗号把备注挤进「房源类型」列。
func roomImportRow(roomNo, rent, note string) string {
	rec := []string{roomNo, "阳光小区", "", "", "", rent, "", "", "", "", "", "", "", note, "", "", ""}
	return strings.Join(rec, ",")
}

// 预览批次过期后必须重新预览：拿旧 batch 提交要报「预览已过期」，不能默默落库。
func TestImportRowRejectsExpiredBatch(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")
	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		"阳光小区,101,过期测试,,,,,,,,,,,,,过期批次",
	})
	importBatches.Lock()
	for _, b := range importBatches.m {
		b.ExpiresAt = time.Now().Add(-time.Minute)
	}
	importBatches.Unlock()
	if code, msg, _ := commitImportRowJSON(t, env, "/api/rental/tenants/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": valuesMap(body.Rows[0]), "action": "create",
	}); code != http.StatusBadRequest || !strings.Contains(msg, "重新") {
		t.Fatalf("过期批次应提示重新预览：%d %s", code, msg)
	}
	if got := countImportTenants(t, env); got != 0 {
		t.Fatalf("过期批次不应写库，租户数 = %d", got)
	}
}

// 只改了数字列没点「重新校验」：服务端提交时仍按新值判定，不能拿预览时的旧错误挡住。
func TestImportRowCheckUsesEditedValuesWithoutRecheck(t *testing.T) {
	env := setupEnv(t)
	body := previewImportJSON(t, env, "/api/rental/rooms/import/preview", previewRoomHeader, []string{
		roomImportRow("606", "不是数字", "数字坏行"),
	})
	if len(body.Rows[0].Errors) == 0 {
		t.Fatalf("预览应报出数字错误：%+v", body.Rows[0])
	}
	fixed := valuesMap(body.Rows[0])
	fixed["默认租金"] = "1200"
	if code, msg, data := commitImportRowJSON(t, env, "/api/rental/rooms/import/row", map[string]interface{}{
		"batch": body.Batch, "index": 0, "values": fixed, "action": "auto",
	}); code != http.StatusOK || data["status"] != importStatusCreated {
		t.Fatalf("改好数字后应可直接导入：%d %s %+v", code, msg, data)
	}
	var room Room
	if err := env.db.Where("room_no = ? AND community = ?", "606", "阳光小区").First(&room).Error; err != nil {
		t.Fatalf("未落库：%v", err)
	}
	if room.DefaultRent != 1200 {
		t.Fatalf("金额未用新值：%+v", room)
	}
}

// 同一行被并发提交（两个标签页 / 网络重试与手点重叠）只能落一次：
// 幂等查重与落库必须在同一临界区内。
func TestImportRowConcurrentSameRowWritesOnce(t *testing.T) {
	env := setupEnv(t)
	seedCommunityRoom(t, env, "阳光小区", "101")
	body := previewImportJSON(t, env, "/api/rental/tenants/import/preview", previewTenantHeader, []string{
		"阳光小区,101,并发张三,13700001111,,,,,,,,,,,,,并发提交",
	})
	values := valuesMap(body.Rows[0])
	const n = 10
	var wg sync.WaitGroup
	var mu sync.Mutex
	statuses := map[int]int{}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := doJSON(env.r, http.MethodPost, "/api/rental/tenants/import/row", env.token, map[string]interface{}{
				"batch": body.Batch, "index": 0, "values": values, "action": "auto",
			})
			mu.Lock()
			statuses[w.Code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if got := countImportTenants(t, env); got != 1 {
		t.Fatalf("%d 个并发请求后租户数 = %d, want 1", n, got)
	}
	if statuses[http.StatusOK] == 0 {
		t.Fatalf("并发请求全部失败：%v", statuses)
	}
}
