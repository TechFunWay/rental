// tenant_export_full_test.go — 租户「全部租住信息」导出与模板一致（2026-12-16 用户要求）。
package rental

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func tenantExportMap(t *testing.T, records [][]string) map[string]string {
	t.Helper()
	if len(records) != 2 {
		t.Fatalf("导出行数 = %d, want 表头+1 行", len(records))
	}
	header, row := records[0], records[1]
	if len(header) != len(row) {
		t.Fatalf("数据列数 %d != 表头列数 %d", len(row), len(header))
	}
	out := make(map[string]string, len(header))
	for i := range header {
		out[strings.TrimSpace(header[i])] = row[i]
	}
	return out
}

func TestTenantExportIncludesAllRentalInfo(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger,
		Community: "阳光小区", RoomNo: "F101", Building: "3栋", Unit: "2单元", Floor: "6"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("造房源: %v", err)
	}
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": room.ID, "name": "全量甲", "phone": "13800000001",
		"id_card": "110101199001011234", "address": "北京市东城区示例路 1 号",
		"emergency_contact": "李四", "emergency_phone": "13900000001",
		"tags":         []string{"优质", "长租"},
		"move_in_date": "2026-01-01", "lease_end_date": "2026-12-31",
		"deposit":       3000,
		"deposit_items": []map[string]interface{}{{"name": "租房押金", "amount": 3000}, {"name": "钥匙押金", "amount": 200}},
		"init_water":    100, "init_elec": 3500, "init_gas": 210,
		"water_mode": "meter", "water_price": 5, "pay_cycle": "quarterly",
		"pay_day": 5, "remind_days": 3, "billing_anchor_day": 15,
		"cycle_billing": true, "excluded_fees": []string{"water"},
		"notes": "全量字段导出测试",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	id := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	if err := env.db.Model(&Tenant{}).Where("id = ?", id).Update("move_out_date", "2027-01-15").Error; err != nil {
		t.Fatalf("set move_out_date: %v", err)
	}

	records := exportTenantsCSV(t, env, "")
	assertExportHeader(t, records)
	got := tenantExportMap(t, records)
	want := map[string]string{
		"小区": "阳光小区", "楼栋": "3栋", "单元": "2单元", "楼层": "6", "房号": "F101",
		"姓名": "全量甲", "电话": "13800000001", "身份证号": "110101199001011234",
		"身份证住址": "北京市东城区示例路 1 号", "紧急联系人": "李四", "紧急联系电话": "13900000001",
		"出生日期": "1990-01-01", "性别": "男", "标签": "优质、长租",
		"入住日期": "2026-01-01", "租约到期日": "2026-12-31", "退租日期": "2027-01-15",
		"水费模式": "按吨", "水费单价": "5.00", "缴费周期": "季付", "缴费日": "5",
		"提前提醒天数": "3", "出账日锚点": "15", "整单按周期出账": "是",
		"不参与计费项目": "水费", "在租状态": "在租", "备注": "全量字段导出测试",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	// 押金明细：名称:金额，多笔用中文分号分隔。
	if got["押金明细"] != "租房押金:3000.00；钥匙押金:200.00" {
		t.Errorf("押金明细 = %q", got["押金明细"])
	}
	// 入住表底数与原值一致（允许格式化为小数）。
	for k, v := range map[string]float64{"入住水表": 100, "入住电表": 3500, "入住燃气表": 210} {
		if n, err := strconv.ParseFloat(got[k], 64); err != nil || n != v {
			t.Errorf("%s = %q, want %v", k, got[k], v)
		}
	}
	if _, err := strconv.Atoi(got["年龄"]); err != nil {
		t.Errorf("年龄 = %q, want 整数", got["年龄"])
	}
}

// 导出的完整表头可以直接原样导回，且所有新增字段都能按表头识别写入。
func TestTenantExportFullRoundTripAppliesAllFields(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger,
		Community: "阳光小区", RoomNo: "F102", Building: "2栋", Unit: "1单元", Floor: "4"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("造房源: %v", err)
	}
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": room.ID, "name": "回导全量", "phone": "13800000002",
		"id_card": "110101199001011234", "address": "原地址",
		"emergency_contact": "王五", "emergency_phone": "13900000002",
		"tags": []string{"长租"}, "move_in_date": "2026-02-01", "lease_end_date": "2027-01-31",
		"deposit": 2000, "init_water": 10, "init_elec": 20, "init_gas": 30,
		"water_mode": "meter", "water_price": 6, "pay_cycle": "monthly",
		"pay_day": 4, "remind_days": 2, "billing_anchor_day": 8,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}

	records := exportTenantsCSV(t, env, "")
	// 把导出文件原样导回。
	raw := [][]string{records[0], records[1]}
	body := ""
	for i, row := range raw {
		if i > 0 {
			body += "\n"
		}
		body += strings.Join(row, ",")
	}
	body = "\ufeff" + body
	w = uploadContract(t, env, "/api/rental/tenants/import", "file", "full-export.csv", []byte(body))
	if w.Code != http.StatusOK {
		t.Fatalf("回导全量导出: %d %s", w.Code, w.Body.String())
	}
	res := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if res["failed"].(float64) != 0 || res["updated"].(float64) != 1 || res["created"].(float64) != 0 {
		t.Fatalf("回导结果 = %v, want updated=1/failed=0", res)
	}

	tenant := findImportedTenant(t, env, room.ID, "回导全量")
	checks := []struct{ name, got, want string }{
		{"地址", tenant.Address, "原地址"}, {"紧急联系人", tenant.EmergencyContact, "王五"},
		{"紧急联系电话", tenant.EmergencyPhone, "13900000002"},
		{"标签", strings.Join(tenant.Tags, "、"), "长租"},
		{"出账日锚点", strconv.Itoa(tenant.BillingAnchorDay), "8"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	if tenant.InitWater != 10 || tenant.InitElec != 20 || tenant.InitGas != 30 {
		t.Errorf("入住表底 = %v/%v/%v", tenant.InitWater, tenant.InitElec, tenant.InitGas)
	}
	if tenant.BillingAnchorDay != 8 || tenant.PayDay != 4 || tenant.RemindDays != 2 {
		t.Errorf("缴费设置 = %v/%v/%v", tenant.BillingAnchorDay, tenant.PayDay, tenant.RemindDays)
	}

	// 改掉导出里的紧急联系人/入住水表后再导回，应按表头识别更新为 999。
	for i, h := range records[0] {
		switch h {
		case "紧急联系人":
			records[1][i] = "改后联系人"
		case "入住水表":
			records[1][i] = "999"
		}
	}
	body = "\ufeff" + strings.Join(records[0], ",") + "\n" + strings.Join(records[1], ",")
	w = uploadContract(t, env, "/api/rental/tenants/import", "file", "full-export-updated.csv", []byte(body))
	if w.Code != http.StatusOK {
		t.Fatalf("回导修改: %d %s", w.Code, w.Body.String())
	}
	tenant = findImportedTenant(t, env, room.ID, "回导全量")
	if tenant.EmergencyContact != "改后联系人" || tenant.InitWater != 999 {
		t.Errorf("修改后导回未生效: %q %v", tenant.EmergencyContact, tenant.InitWater)
	}
}

// 列表列导出与导入模板共用同一套中文表头（不再「一边小区一边房源」）。
func TestTenantListColumnHeadersMatchTemplateLabels(t *testing.T) {
	for _, spec := range tenantColumnSpecs {
		if h, ok := tenantExportListHeaders[spec.Key]; !ok || h != spec.Label {
			t.Errorf("列表列 %s 表头 = %q, want 模板表头 %q", spec.Key, h, spec.Label)
		}
	}
	for _, old := range []string{"区域", "房源"} {
		for _, label := range tenantColumns {
			if label == old {
				t.Errorf("模板表头不应再出现旧叫法 %q", old)
			}
		}
	}
	// 新增字段都必须是模板列，导出表头包含它们。
	need := []string{"身份证号", "身份证住址", "紧急联系人", "紧急联系电话", "出生日期", "性别", "年龄", "标签",
		"押金明细", "入住水表", "入住电表", "入住燃气表", "出账日锚点", "整单按周期出账", "不参与计费项目", "在租状态"}
	present := map[string]bool{}
	for _, c := range tenantColumns {
		present[c] = true
	}
	for _, n := range need {
		if !present[n] {
			t.Errorf("模板表头缺少 %q", n)
		}
	}
}

// 旧 15 列模板仍能导入（按表头识别，不要求列顺序/列数一致）。
func TestLegacy15ColumnTemplateStillImports(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "旧模板小区", RoomNo: "L101"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("造房源: %v", err)
	}
	csvBody := "小区,房号,姓名,电话,身份证号,入住日期,租约到期日,押金,水费模式,水费单价,水费包月金额,缴费周期,缴费日,提前提醒天数,备注\n" +
		"旧模板小区,L101,旧模板甲,13800000003,110101199001011234,2026-01-01,2026-12-31,3000,按吨,5,,月付,5,3,旧备注\n"
	w := uploadContract(t, env, "/api/rental/tenants/import", "file", "legacy15.csv", []byte(csvBody))
	if w.Code != http.StatusOK {
		t.Fatalf("旧模板导入: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if data["failed"].(float64) != 0 || data["created"].(float64) != 1 {
		t.Fatalf("旧模板导入结果 = %v", data)
	}
	tenant := findImportedTenant(t, env, room.ID, "旧模板甲")
	if tenant.Phone != "13800000003" || tenant.Deposit != 3000 || tenant.Notes != "旧备注" {
		t.Errorf("旧模板字段未正确导入: %+v", tenant)
	}
}

// 列表接口返回全部新增租住字段（列表能展示身份证号/地址/紧急联系人等）。
func TestTenantListReturnsAllFields(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "列表小区", RoomNo: "T101"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("造房源: %v", err)
	}
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": room.ID, "name": "列表全量", "phone": "13800000004",
		"id_card": "110101199001011234", "address": "列表地址",
		"emergency_contact": "赵六", "emergency_phone": "13900000004",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	lw := env.do(http.MethodGet, "/api/rental/tenants?keyword="+"列表全量", nil)
	if lw.Code != http.StatusOK {
		t.Fatalf("list: %d %s", lw.Code, lw.Body.String())
	}
	items := field(t, decodeBody(t, lw), "data", "items").([]interface{})
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	row := items[0].(map[string]interface{})
	for _, key := range []string{"id_card", "address", "emergency_contact", "emergency_phone", "birthday", "gender", "tags", "deposit_items", "init_water", "billing_anchor_day", "cycle_billing", "excluded_fees"} {
		if _, ok := row[key]; !ok {
			t.Errorf("列表返回缺少字段 %q", key)
		}
	}
	if row["address"] != "列表地址" || row["emergency_contact"] != "赵六" {
		t.Errorf("列表返回字段值不对: %v", row)
	}
	if fmt.Sprint(row["birthday"]) != "1990-01-01" && fmt.Sprint(row["birthday"]) != "" {
		t.Errorf("birthday = %v", row["birthday"])
	}
}
