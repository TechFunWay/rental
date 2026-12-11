// tenant_export_test.go — 租户批量导出 CSV（派出所场景）的用例。
//
// 覆盖五组：
//  1. 表头 = 租客模板 15 列 + 末尾 4 列只读列（顺序不能变，回导靠截断）；
//  2. 逐字段正确：身份证号、押金、入住/到期日期、生效计费与缴费设置；
//  3. **筛选与列表一致**：active / keyword / community / tag / room_id 各筛一遍，
//     导出条数与列表接口逐一对齐（「列表看到什么导出就是什么」是这功能最要紧的口径）；
//  4. 台账隔离：A 台账导出看不到 B 台账的租户，显式指定无权台账被 403；
//  5. 权限：view 可导出但身份证默认脱敏，full 或显式系统配置才输出完整身份证；
//  6. 审计：操作人、台账、条数、是否含完整身份证均可追溯；
//  7. 超过 10000 条返回明确错误，不再静默截断；
//  8. 生效计费配置批量查询，行数增加不产生 system_configs N+1；
//  9. 出生日期/性别由身份证派生：18 位派生、15 位留空；
//
// 10. 空结果仍输出表头（派出所拿到空表要能看出查询条件）。
// 11. 完整身份证导出审计写入失败必须拒绝；普通导出审计失败仍继续；
// 12. 房源查询失败必须返回错误，不能输出缺房号的成功文件。
//
// 全部走真实 Gin 路由 + 真实 SQLite（与 rental_test.go 的 setupEnv 同一装配路径），
// 只把响应体当 CSV 解析——导出的价值全在「产出的文件能不能被 Excel 打开」，mock 掉
// handler 等于没测。
package rental

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"smallgo/server/database"
	"smallgo/server/sysconfig"

	"gorm.io/gorm"
)

// tenantExportHeader 导出的完整表头（15 列模板 + 末尾 4 列只读信息）。
var tenantExportHeader = append(append([]string{}, tenantColumns[:]...), tenantExportExtraColumns[:]...)

// exportTenantsCSV 调导出接口并把响应体解析成 [][]string（剥掉 UTF-8 BOM）。
// token 省略时用环境默认账号；传空串同样按默认账号处理。
func exportTenantsCSV(t *testing.T, env *testEnv, query string, token ...string) [][]string {
	t.Helper()
	path := "/api/rental/tenants/export"
	if query != "" {
		path += "?" + query
	}
	tok := env.token
	if len(token) > 0 && token[0] != "" {
		tok = token[0]
	}
	w := doJSON(env.r, http.MethodGet, path, tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("tenants export %s: %d %s", query, w.Code, w.Body.String())
	}
	body := strings.TrimPrefix(w.Body.String(), "\ufeff")
	records, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("解析导出 CSV 失败: %v\n%s", err, body)
	}
	return records
}

// assertExportHeader 表头必须与「15 列模板 + 4 列追加」逐列相同：
// 多一列少一列、顺序变了都会破坏回导能力。
func assertExportHeader(t *testing.T, records [][]string) {
	t.Helper()
	if len(records) == 0 {
		t.Fatal("导出内容为空，连表头都没有")
	}
	got := records[0]
	if len(got) != len(tenantExportHeader) {
		t.Fatalf("表头列数 = %d, want %d: %v", len(got), len(tenantExportHeader), got)
	}
	for i, want := range tenantExportHeader {
		if got[i] != want {
			t.Fatalf("第 %d 列表头 = %q, want %q（完整表头 %v）", i+1, got[i], want, got)
		}
	}
}

// exportRowBy 从导出结果里按姓名取数据行（找不到即失败）。
func exportRowBy(t *testing.T, records [][]string, name string) []string {
	t.Helper()
	for _, row := range records[1:] {
		if len(row) > 2 && row[2] == name {
			return row
		}
	}
	t.Fatalf("导出结果里没有租户 %q：%v", name, records)
	return nil
}

func latestTenantExportAudit(t *testing.T, env *testEnv, action string) (database.AuditLog, tenantExportAuditDetail) {
	t.Helper()
	var logs []database.AuditLog
	if err := env.db.Where("action = ?", action).Order("id DESC").Limit(1).Find(&logs).Error; err != nil {
		t.Fatalf("query tenant export audit: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("tenant export audit %s count = %d, want 1", action, len(logs))
	}
	var detail tenantExportAuditDetail
	if err := json.Unmarshal([]byte(logs[0].Detail), &detail); err != nil {
		t.Fatalf("decode tenant export audit detail %q: %v", logs[0].Detail, err)
	}
	return logs[0], detail
}

func setTenantExportIDCard(t *testing.T, env *testEnv, roomID uint, idCard string) {
	t.Helper()
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", roomID).Update("id_card", idCard).Error; err != nil {
		t.Fatalf("set tenant id card: %v", err)
	}
}

func failTenantExportAuditWrites(t *testing.T, env *testEnv) *int {
	t.Helper()
	attempts := new(int)
	callbackName := "test:fail_tenant_export_audit_write"
	if err := env.db.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_logs" || (tx.Statement.Schema != nil && tx.Statement.Schema.Name == "AuditLog") {
			(*attempts)++
			tx.AddError(errors.New("injected audit write failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.db.Callback().Create().Remove(callbackName) })
	return attempts
}

func failTenantExportRoomQueries(t *testing.T, env *testEnv) *int {
	t.Helper()
	attempts := new(int)
	callbackName := "test:fail_tenant_export_room_query"
	if err := env.db.Callback().Query().After("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table == "rooms" || strings.Contains(tx.Statement.SQL.String(), "FROM `rooms`") {
			(*attempts)++
			tx.AddError(errors.New("injected room query failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.db.Callback().Query().Remove(callbackName) })
	return attempts
}

func seedTenantExportRows(t *testing.T, env *testEnv, roomID uint, count int) {
	t.Helper()
	rows := make([]Tenant, 0, count)
	for i := 0; i < count; i++ {
		rows = append(rows, Tenant{
			UserID:     env.adminID,
			LedgerID:   env.personalLedger,
			RoomID:     roomID,
			Name:       fmt.Sprintf("批量租户%05d", i),
			Active:     true,
			PayDay:     tenantFollowGlobal,
			RemindDays: tenantFollowGlobal,
		})
	}
	if err := env.db.CreateInBatches(&rows, 500).Error; err != nil {
		t.Fatalf("seed %d tenants: %v", count, err)
	}
}

// ---------------------------------------------------------------------------
// 一、表头与逐字段正确
// ---------------------------------------------------------------------------

func TestTenantsExportHeaderAndFields(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "阳光小区", "101")

	// 带全套字段建档：身份证 18 位（第 17 位奇数 = 男）、押金、计费与缴费设置。
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "张三", "phone": "13800000001",
		"id_card": "110101199001011234", "move_in_date": "2026-01-01",
		"lease_end_date": "2026-12-31", "deposit": 3000,
		"water_mode": "meter", "water_price": 5, "pay_cycle": "quarterly",
		"pay_day": 5, "remind_days": 3, "notes": "首次租房",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}

	records := exportTenantsCSV(t, env, "")
	assertExportHeader(t, records)
	if len(records) != 2 {
		t.Fatalf("导出行数 = %d, want 表头+1 行：%v", len(records), records)
	}
	row := records[1]
	if len(row) != len(tenantExportHeader) {
		t.Fatalf("数据行列数 = %d, want %d: %v", len(row), len(tenantExportHeader), row)
	}
	// 前 15 列：与导入模板一一对应（顺序即 tenantColumns）。
	want := map[int]string{
		0: "阳光小区", 1: "101", 2: "张三", 3: "13800000001", 4: "110101199001011234",
		5: "2026-01-01", 6: "2026-12-31", 7: "3000.00",
		8: "按吨", 9: "5.00", 10: "", 11: "季付", 12: "5", 13: "3", 14: "首次租房",
		// 追加 4 列：在租状态、出生日期、年龄、性别。
		// 不再重复「房号」（前 15 列已有），避免表头重名导致 Excel 透视失败。
		15: "在租", 16: "1990-01-01", 17: "36", 18: "男",
	}
	for i, wantV := range want {
		if row[i] != wantV {
			t.Errorf("第 %d 列（%s） = %q, want %q", i+1, tenantExportHeader[i], row[i], wantV)
		}
	}
}

// TestTenantsExportEffectiveBillingWhenFollowingGlobal 租户留空（跟随全局默认）时，
// 导出的是**生效值**（台账/全局默认），与房源导出的口径一致——派出所拿到的表
// 不该出现空的水费模式与缴费周期。
func TestTenantsExportEffectiveBillingWhenFollowingGlobal(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "阳光小区", "201")
	env.seedTenant(roomID, "李四") // 全部留空 = 跟随全局

	records := exportTenantsCSV(t, env, "")
	row := exportRowBy(t, records, "李四")
	if row[8] != "按吨" {
		t.Errorf("水费模式 = %q, want 按吨（全局默认）", row[8])
	}
	if row[9] != "5.00" {
		t.Errorf("水费单价 = %q, want 5.00（全局默认单价）", row[9])
	}
	if row[10] != "" {
		t.Errorf("包月金额 = %q, want 空（按吨口径不填）", row[10])
	}
	if row[11] != "月付" {
		t.Errorf("缴费周期 = %q, want 月付（全局默认）", row[11])
	}
	if row[13] != "3" {
		t.Errorf("提前提醒天数 = %q, want 3（全局默认）", row[13])
	}
}

// ---------------------------------------------------------------------------
// 二、筛选与列表一致
// ---------------------------------------------------------------------------

// TestTenantsExportFiltersMatchList 逐个筛选参数与列表接口对齐条数：
// 「列表看到什么，导出就是什么」。
func TestTenantsExportFiltersMatchList(t *testing.T) {
	env := setupEnv(t)
	roomA := seedCommunityRoom(t, env, "阳光小区", "301")
	roomB := seedCommunityRoom(t, env, "翡翠湾", "401")

	// 在租（阳光小区/301，带标签「优质」）、在租（翡翠湾/401）、已退租（阳光小区/301）。
	activeA := env.seedTenant(roomA, "在租甲")
	env.seedTenant(roomB, "在租乙")
	checkedOut := env.seedTenant(roomA, "退租丙")
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout", checkedOut), map[string]interface{}{})
	if w.Code != http.StatusOK {
		t.Fatalf("checkout: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d", activeA), map[string]interface{}{
		"room_id": roomA, "name": "在租甲", "tags": []string{"优质"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("tag tenant: %d %s", w.Code, w.Body.String())
	}

	cases := []struct {
		name  string
		query string
		want  []string // 期望出现的姓名
	}{
		{"全部", "", []string{"在租甲", "在租乙", "退租丙"}},
		{"active=1", "active=1", []string{"在租甲", "在租乙"}},
		{"active=0", "active=0", []string{"退租丙"}},
		{"keyword", "keyword=乙", []string{"在租乙"}},
		{"community", "community=阳光小区", []string{"在租甲", "退租丙"}},
		{"tag", "tag=优质", []string{"在租甲"}},
		{"room_id", "room_id=" + itoa(roomB), []string{"在租乙"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			records := exportTenantsCSV(t, env, tc.query)
			assertExportHeader(t, records)
			got := map[string]bool{}
			for _, row := range records[1:] {
				got[row[2]] = true
			}
			if len(records)-1 != len(tc.want) {
				t.Fatalf("导出行数 = %d, want %d（%v）", len(records)-1, len(tc.want), records)
			}
			for _, name := range tc.want {
				if !got[name] {
					t.Errorf("导出缺少 %q：%v", name, records)
				}
			}

			// 与列表接口对齐条数：同一组参数，两个接口必须给出同样多的租户。
			lw := env.do(http.MethodGet, "/api/rental/tenants?"+tc.query, nil)
			if lw.Code != http.StatusOK {
				t.Fatalf("list %s: %d %s", tc.query, lw.Code, lw.Body.String())
			}
			listTotal := int(field(t, decodeBody(t, lw), "data", "total").(float64))
			if listTotal != len(tc.want) {
				t.Fatalf("列表 total = %d, 导出 %d 行，口径不一致（%s）", listTotal, len(records)-1, tc.query)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 三、台账隔离与权限
// ---------------------------------------------------------------------------

func TestTenantsExportLedgerIsolation(t *testing.T) {
	env := setupEnv(t)
	a := newPersonalLedger(t, env, "export-a")
	b := newPersonalLedger(t, env, "export-b")

	// A 台账建房 + 租户；B 台账同样。
	roomA := seedRoomInLedger(t, env, a.token, a.ledgerID, "A区", "501", "甲租户")
	_ = seedRoomInLedger(t, env, b.token, b.ledgerID, "B区", "601", "乙租户")

	records := exportTenantsCSV(t, env, "ledger_id="+itoa(a.ledgerID), a.token)
	assertExportHeader(t, records)
	if len(records) != 2 || records[1][2] != "甲租户" {
		t.Fatalf("A 台账导出 = %v, want 只有甲租户", records)
	}
	for _, row := range records {
		if len(row) > 2 && row[2] == "乙租户" {
			t.Fatal("A 台账导出里出现了 B 台账的租户（跨台账越权）")
		}
	}

	// B 显式指定 A 的台账 → 403（不是成员）。
	if w := doJSON(env.r, http.MethodGet,
		"/api/rental/tenants/export?ledger_id="+itoa(a.ledgerID), b.token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("B 导出 A 台账 = %d, want 403", w.Code)
	}
	// 不带参数：各自只看自己的台账。
	recordsB := exportTenantsCSV(t, env, "", b.token)
	if len(recordsB) != 2 || recordsB[1][2] != "乙租户" {
		t.Fatalf("B 台账导出 = %v, want 只有乙租户", recordsB)
	}
	_ = roomA
}

// TestTenantsExportRequiresViewOnly 只有 tenants:view 的成员也能导出：
// 导出是只读操作，不该被 full 挡（否则只读员工给派出所导表得先要完全权限）。
func TestTenantsExportRequiresViewOnly(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "export-owner")
	shared := createSharedLedger(t, env, owner.token, "只读台账")

	// 管理者建房 + 租户。
	roomID := seedRoomInLedger(t, env, owner.token, shared, "阳光小区", "701", "只读租户")
	setTenantExportIDCard(t, env, roomID, "110101199001011234")

	// 只勾 tenants:view 的成员。
	memberID, memberTok := mkUser(t, env, "export-viewer", UserStatusActive)
	addActiveMember(t, env, shared, memberID, ModulePerms{ModuleTenants: PermView})

	records := exportTenantsCSV(t, env, "ledger_id="+itoa(shared), memberTok)
	assertExportHeader(t, records)
	if len(records) != 2 || records[1][2] != "只读租户" {
		t.Fatalf("只读成员导出 = %v, want 一行只读租户", records)
	}
	if records[1][4] != "110101********1234" {
		t.Fatalf("view 成员身份证 = %q, want 默认脱敏", records[1][4])
	}
	log, detail := latestTenantExportAudit(t, env, tenantExportAuditAction)
	if log.UserID != memberID || log.Username != "export-viewer" || log.TargetType != "tenant_export" {
		t.Fatalf("导出审计操作人 = %d/%s/%s, want %d/export-viewer/tenant_export", log.UserID, log.Username, log.TargetType, memberID)
	}
	if detail.OperatorID != memberID || detail.Operator != "export-viewer" || detail.RowCount != 1 || detail.ContainsFullID || detail.FullIDCount != 0 {
		t.Fatalf("view 导出审计明细 = %+v, want 操作人/1 条/不含完整身份证", detail)
	}
	if len(detail.LedgerIDs) != 1 || detail.LedgerIDs[0] != shared || detail.Result != "success" {
		t.Fatalf("view 导出审计台账/结果 = %+v, want ledger=%d success", detail, shared)
	}

	// 对照：完全没勾租户模块的成员被挡（403），证明门禁真的挂在路由上。
	outsiderID, outsiderTok := mkUser(t, env, "export-outsider", UserStatusActive)
	addActiveMember(t, env, shared, outsiderID, ModulePerms{ModuleRooms: PermView})
	if w := doJSON(env.r, http.MethodGet,
		"/api/rental/tenants/export?ledger_id="+itoa(shared), outsiderTok, nil); w.Code != http.StatusForbidden {
		t.Fatalf("无租户模块权限导出 = %d, want 403", w.Code)
	}
}

func TestTenantsExportFullIDRequiresFullPermission(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "export-full-owner")
	shared := createSharedLedger(t, env, owner.token, "完整身份证台账")
	roomID := seedRoomInLedger(t, env, owner.token, shared, "阳光小区", "702", "完全权限租户")
	setTenantExportIDCard(t, env, roomID, "110101199001011234")

	memberID, memberTok := mkUser(t, env, "export-full-viewer", UserStatusActive)
	addActiveMember(t, env, shared, memberID, ModulePerms{ModuleTenants: PermFull})

	records := exportTenantsCSV(t, env, "ledger_id="+itoa(shared), memberTok)
	if len(records) != 2 || records[1][4] != "110101199001011234" {
		t.Fatalf("full 成员身份证导出 = %v, want 完整身份证", records)
	}
	log, detail := latestTenantExportAudit(t, env, tenantExportAuditAction)
	if log.UserID != memberID || !detail.ContainsFullID || detail.FullIDCount != 1 || detail.RowCount != 1 {
		t.Fatalf("full 导出审计 = %+v / %+v, want 操作人=%d 1 条且含完整身份证", log, detail, memberID)
	}
}

func TestTenantsExportFullIDConfigOverride(t *testing.T) {
	def, ok := sysconfig.GetConfigDef(tenantExportFullIDConfigKey)
	if !ok || def.Scope != sysconfig.ScopeSystem || def.Type != sysconfig.TypeBool || def.Default != "false" {
		t.Fatalf("完整身份证导出配置定义 = %+v/%v, want system bool default false", def, ok)
	}

	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "export-config-owner")
	shared := createSharedLedger(t, env, owner.token, "配置授权台账")
	roomID := seedRoomInLedger(t, env, owner.token, shared, "阳光小区", "703", "配置授权租户")
	setTenantExportIDCard(t, env, roomID, "110101199001011234")

	memberID, memberTok := mkUser(t, env, "export-config-viewer", UserStatusActive)
	addActiveMember(t, env, shared, memberID, ModulePerms{ModuleTenants: PermView})
	if err := sysconfig.UpdateConfig(env.db, tenantExportFullIDConfigKey, "true", 0); err != nil {
		t.Fatalf("enable full id export config: %v", err)
	}

	records := exportTenantsCSV(t, env, "ledger_id="+itoa(shared), memberTok)
	if len(records) != 2 || records[1][4] != "110101199001011234" {
		t.Fatalf("配置授权后身份证导出 = %v, want 完整身份证", records)
	}
	_, detail := latestTenantExportAudit(t, env, tenantExportAuditAction)
	if !detail.ContainsFullID || detail.FullIDCount != 1 {
		t.Fatalf("配置授权导出审计 = %+v, want 含完整身份证", detail)
	}
}

func TestTenantsExportFullIDRejectsWhenAuditWriteFails(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "export-strict-owner")
	shared := createSharedLedger(t, env, owner.token, "严格审计台账")
	roomID := seedRoomInLedger(t, env, owner.token, shared, "阳光小区", "704", "严格审计租户")
	setTenantExportIDCard(t, env, roomID, "110101199001011234")

	memberID, memberTok := mkUser(t, env, "export-strict-viewer", UserStatusActive)
	addActiveMember(t, env, shared, memberID, ModulePerms{ModuleTenants: PermFull})

	attempts := failTenantExportAuditWrites(t, env)
	w := doJSON(env.r, http.MethodGet, "/api/rental/tenants/export?ledger_id="+itoa(shared), memberTok, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("完整身份证导出状态 = %d, want 500: %s", w.Code, w.Body.String())
	}
	if *attempts == 0 {
		t.Fatal("审计失败注入未触发")
	}
	if strings.Contains(w.Header().Get("Content-Type"), "text/csv") || strings.Contains(w.Body.String(), "\ufeff") {
		t.Fatalf("审计失败时仍输出了 CSV: content-type=%q body=%q", w.Header().Get("Content-Type"), w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "审计写入失败") {
		t.Fatalf("审计失败错误不明确: %s", w.Body.String())
	}

	var count int64
	if err := env.db.Model(&database.AuditLog{}).Where("action = ?", tenantExportAuditAction).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("审计失败后成功审计行数 = %d, want 0", count)
	}
}

func TestTenantsExportMaskedIDKeepsBestEffortAuditBehavior(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "export-best-effort-owner")
	shared := createSharedLedger(t, env, owner.token, "普通导出台账")
	roomID := seedRoomInLedger(t, env, owner.token, shared, "阳光小区", "705", "普通导出租户")
	setTenantExportIDCard(t, env, roomID, "110101199001011234")

	memberID, memberTok := mkUser(t, env, "export-best-effort-viewer", UserStatusActive)
	addActiveMember(t, env, shared, memberID, ModulePerms{ModuleTenants: PermView})

	attempts := failTenantExportAuditWrites(t, env)
	records := exportTenantsCSV(t, env, "ledger_id="+itoa(shared), memberTok)
	if *attempts == 0 {
		t.Fatal("审计失败注入未触发")
	}
	if len(records) != 2 || records[1][4] != "110101********1234" {
		t.Fatalf("普通导出在审计失败后应继续且身份证脱敏: %v", records)
	}
}

func TestTenantsExportReturnsErrorWhenRoomQueryFails(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "阳光小区", "706")
	env.seedTenant(roomID, "房源查询租户")

	attempts := failTenantExportRoomQueries(t, env)
	w := doJSON(env.r, http.MethodGet, "/api/rental/tenants/export", env.token, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("房源查询失败导出状态 = %d, want 500: %s", w.Code, w.Body.String())
	}
	if *attempts == 0 {
		t.Fatal("房源查询失败注入未触发")
	}
	if strings.Contains(w.Header().Get("Content-Type"), "text/csv") || strings.Contains(w.Body.String(), "\ufeff") {
		t.Fatalf("房源查询失败时仍输出了 CSV: content-type=%q body=%q", w.Header().Get("Content-Type"), w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "房源查询失败") {
		t.Fatalf("房源查询失败错误不明确: %s", w.Body.String())
	}

	var count int64
	if err := env.db.Model(&database.AuditLog{}).Where("action = ?", tenantExportAuditAction).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("房源查询失败后成功审计行数 = %d, want 0", count)
	}
}

func TestTenantsExportRejectsOverLimit(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "阳光小区", "1101")
	seedTenantExportRows(t, env, roomID, tenantExportMaxRows+1)

	w := doJSON(env.r, http.MethodGet, "/api/rental/tenants/export", env.token, nil)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限导出状态 = %d, want %d: %s", w.Code, http.StatusRequestEntityTooLarge, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "10000") || !strings.Contains(w.Body.String(), "缩小筛选范围") {
		t.Fatalf("超限导出错误不明确: %s", w.Body.String())
	}
	log, detail := latestTenantExportAudit(t, env, tenantExportRejectedAction)
	if log.UserID != env.adminID || detail.Result != "rejected" || detail.ObservedCount != tenantExportMaxRows+1 || detail.Limit != tenantExportMaxRows {
		t.Fatalf("超限导出审计 = %+v / %+v, want rejected observed=%d limit=%d", log, detail, tenantExportMaxRows+1, tenantExportMaxRows)
	}
}

func TestTenantsExportBatchesBillingQueries(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "阳光小区", "1102")
	for key, value := range map[string]string{
		"rental_water_mode":        "monthly",
		"rental_water_monthly_fee": "88",
		"rental_pay_cycle":         "annual",
		"rental_pay_day":           "9",
		"rental_remind_days":       "2",
	} {
		if err := setLedgerConfigValue(env.db, key, value, env.personalLedger); err != nil {
			t.Fatalf("set ledger config %s: %v", key, err)
		}
	}
	seedTenantExportRows(t, env, roomID, 40)

	queryCount := 0
	callbackName := "test:tenant_export_billing_query_count"
	if err := env.db.Callback().Query().After("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "system_configs") {
			queryCount++
		}
	}); err != nil {
		t.Fatalf("register query counter: %v", err)
	}
	defer env.db.Callback().Query().Remove(callbackName)

	records := exportTenantsCSV(t, env, "")
	if len(records) != 41 {
		t.Fatalf("批量导出行数 = %d, want 41", len(records))
	}
	if queryCount < 1 || queryCount > 2 {
		t.Fatalf("system_configs SELECT count = %d for 40 tenants, want 1-2 batched queries", queryCount)
	}
	row := records[1]
	if row[8] != "包月" || row[9] != "" || row[10] != "88.00" || row[11] != "年付" || row[12] != "9" || row[13] != "2" {
		t.Fatalf("批量导出生效计费 = %v, want 台账覆盖值", row)
	}
}

func TestMaskTenantExportIDCard(t *testing.T) {
	cases := map[string]string{
		"110101199001011234": "110101********1234",
		"110101900101123":    "110101*****1123",
		"12345678":           "********",
		"":                   "",
	}
	for in, want := range cases {
		if got := maskTenantExportIDCard(in); got != want {
			t.Errorf("maskTenantExportIDCard(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---------------------------------------------------------------------------
// 四、身份证派生与空结果
// ---------------------------------------------------------------------------

// TestTenantsExportDerivesFromIDCard 18 位身份证派生出生日期与性别（复用
// deriveFromIDCard 的口径），15 位老号段不猜、留空。
func TestTenantsExportDerivesFromIDCard(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "阳光小区", "801")

	create := func(name, idCard string) {
		t.Helper()
		w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
			"room_id": roomID, "name": name, "id_card": idCard,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("create %s: %d %s", name, w.Code, w.Body.String())
		}
	}
	create("十八位男", "110101199001011234") // 第 17 位 3（奇）= 男
	create("十八位女", "330102201505054322") // 第 17 位 2（偶）= 女
	create("十五位", "110101900101123")
	create("无证件", "")

	records := exportTenantsCSV(t, env, "")
	// 列位：16=出生日期、17=年龄、18=性别（15=在租状态）。
	if row := exportRowBy(t, records, "十八位男"); row[16] != "1990-01-01" || row[18] != "男" {
		t.Errorf("18 位男派生 = %q/%q, want 1990-01-01/男", row[16], row[18])
	}
	if row := exportRowBy(t, records, "十八位女"); row[16] != "2015-05-05" || row[18] != "女" {
		t.Errorf("18 位女派生 = %q/%q, want 2015-05-05/女", row[16], row[18])
	}
	if row := exportRowBy(t, records, "十五位"); row[16] != "" || row[17] != "" || row[18] != "" {
		t.Errorf("15 位派生 = %q/%q/%q, want 留空（老号段不猜）", row[16], row[17], row[18])
	}
	if row := exportRowBy(t, records, "无证件"); row[16] != "" || row[17] != "" || row[18] != "" {
		t.Errorf("无证件派生 = %q/%q/%q, want 留空", row[16], row[17], row[18])
	}
	// 年龄必须按导出当天算：1990-01-01 出生的人，2026 年内周岁是 35 或 36，
	// 取决于查询当天是否已过生日。用区间断言避免用例在生日前后翻车。
	if row := exportRowBy(t, records, "十八位男"); row[17] != "35" && row[17] != "36" {
		t.Errorf("年龄 = %q, want 35 或 36（按导出当天算周岁）", row[17])
	}
	if row := exportRowBy(t, records, "十八位女"); row[17] != "10" && row[17] != "11" {
		t.Errorf("年龄 = %q, want 10 或 11（2015-05-05 出生）", row[17])
	}
}

// TestTenantsExportEmptyStillHasHeader 没有任何匹配租户时也要输出表头：
// 派出所拿到的空表要能看出查询的是哪些列（以及自己加的条件）。
func TestTenantsExportEmptyStillHasHeader(t *testing.T) {
	env := setupEnv(t)

	// 一个租户都没有。
	records := exportTenantsCSV(t, env, "")
	assertExportHeader(t, records)
	if len(records) != 1 {
		t.Fatalf("空库导出行数 = %d, want 只有表头", len(records))
	}

	// 有租户但筛选不中。
	roomID := seedCommunityRoom(t, env, "阳光小区", "901")
	env.seedTenant(roomID, "有租户")
	records = exportTenantsCSV(t, env, "keyword=查无此人")
	assertExportHeader(t, records)
	if len(records) != 1 {
		t.Fatalf("筛选不中导出行数 = %d, want 只有表头", len(records))
	}
	_, detail := latestTenantExportAudit(t, env, tenantExportAuditAction)
	if detail.RowCount != 0 || detail.ContainsFullID || detail.Result != "success" {
		t.Fatalf("空结果导出审计 = %+v, want 0 条且不含完整身份证", detail)
	}
}

// TestTenantsExportFirst15ColumnsReimportable 回导保护：把导出的**前 15 列**
// 原样改回 CSV 后必须能被租客导入接口接受（追加列在末尾、导入按列数截断，
// 所以导出→改→再导入这条路不能断）。这是「不在末尾加列」这条设计约束的守卫：
// 哪天有人把追加列插到中间或改动前 15 列顺序，这条用例就会红。
func TestTenantsExportFirst15ColumnsReimportable(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "阳光小区", "1001")
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "回导甲", "phone": "13800000009",
		"id_card": "110101199001011234", "move_in_date": "2026-01-01",
		"lease_end_date": "2026-12-31", "deposit": 2500,
		"water_mode": "meter", "water_price": 6, "pay_cycle": "monthly", "pay_day": 8, "remind_days": 2,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}

	records := exportTenantsCSV(t, env, "")
	if len(records) != 2 {
		t.Fatalf("导出行数 = %d, want 表头+1", len(records))
	}
	// 只裁剪出前 15 列（模拟用户「导出→改→再导入」时的模板列）。
	lines := []string{strings.Join(records[0][:len(tenantColumns)], ",")}
	for _, row := range records[1:] {
		lines = append(lines, strings.Join(row[:len(tenantColumns)], ","))
	}
	csvBody := "\ufeff" + strings.Join(lines, "\n")

	w = uploadContract(t, env, "/api/rental/tenants/import", "file", "tenants.csv", []byte(csvBody))
	if w.Code != http.StatusOK {
		t.Fatalf("回导前 15 列 = %d %s（表头必须与导入模板一致）", w.Code, w.Body.String())
	}
	res := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if res["created"].(float64) != 0 || res["updated"].(float64) != 1 || res["failed"].(float64) != 0 {
		t.Fatalf("回导结果 = %v, want updated=1（同一租户合并更新、不重复建档）", res)
	}
	// 回导后原值不被破坏（空单元格保留旧值这条既有合并规则）。
	tenant := findImportedTenant(t, env, roomID, "回导甲")
	if tenant.Phone != "13800000009" || tenant.Deposit != 2500 || tenant.IDCard != "110101199001011234" {
		t.Fatalf("回导后租户 = %+v，字段被破坏", tenant)
	}
	var count int64
	env.db.Model(&Tenant{}).Where("room_id = ?", roomID).Count(&count)
	if count != 1 {
		t.Fatalf("回导后有 %d 个租户，want 1（不得重复建档）", count)
	}
}

// seedRoomInLedger 在某台账里建房 + 一名在租租户，返回房间 ID。
func seedRoomInLedger(t *testing.T, env *testEnv, token string, ledgerID uint, community, roomNo, tenantName string) uint {
	t.Helper()
	w := doJSON(env.r, http.MethodPost, "/api/rental/rooms?ledger_id="+itoa(ledgerID), token,
		map[string]interface{}{"community": community, "room_no": roomNo, "default_rent": 1500})
	if w.Code != http.StatusOK {
		t.Fatalf("seed room %s/%s: %d %s", community, roomNo, w.Code, w.Body.String())
	}
	roomID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	w = doJSON(env.r, http.MethodPost, "/api/rental/tenants", token,
		map[string]interface{}{"room_id": roomID, "name": tenantName})
	if w.Code != http.StatusOK {
		t.Fatalf("seed tenant %s: %d %s", tenantName, w.Code, w.Body.String())
	}
	return roomID
}

// ---------------------------------------------------------------------------
// 按列表列导出（2026-12-10 用户要求：导出列与列表勾选的显示列一致，含楼栋/单元/楼层）
// ---------------------------------------------------------------------------

func TestTenantsExportListColumnsMatchVisible(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "101", Community: "阳光小区", Building: "1栋", Unit: "2单元", Floor: "3"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed room: %v", err)
	}
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": room.ID, "name": "李四", "phone": "13800000002", "deposit": 1500.5, "notes": "长租",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}

	records := exportTenantsCSV(t, env, "columns=name,building,unit,floor,room,deposit,active,notes,operation,id_card")
	wantHeader := []string{"姓名", "楼栋", "单元", "楼层", "房源", "押金（元）", "状态", "备注"}
	if len(records[0]) != len(wantHeader) {
		t.Fatalf("按列导出表头 = %v, want %v", records[0], wantHeader)
	}
	for i, want := range wantHeader {
		if records[0][i] != want {
			t.Fatalf("第 %d 列表头 = %q, want %q", i+1, records[0][i], want)
		}
	}
	if len(records) != 2 {
		t.Fatalf("按列导出行数 = %d, want 表头+1 行：%v", len(records), records)
	}
	row := records[1]
	wantRow := []string{"李四", "1栋", "2单元", "3", "阳光小区 1栋 2单元 3层 101", "1500.50", "在租", "长租"}
	for i, want := range wantRow {
		if row[i] != want {
			t.Fatalf("第 %d 列 = %q, want %q（完整行 %v）", i+1, row[i], want, row)
		}
	}
}

func TestTenantsExportListColumnsXlsx(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "202", Community: "江南新城", Building: "3栋", Unit: "1单元", Floor: "8"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed room: %v", err)
	}
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": room.ID, "name": "王五",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	resp := doJSON(env.r, http.MethodGet, "/api/rental/tenants/export?columns=name,building,unit,floor&format=xlsx", env.token, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("xlsx export: %d %s", resp.Code, resp.Body.String())
	}
	if ct := resp.Header().Get("Content-Type"); !strings.Contains(ct, xlsxMimeType) {
		t.Fatalf("xlsx Content-Type = %q", ct)
	}
	zipReader, err := zip.NewReader(bytes.NewReader(resp.Body.Bytes()), int64(resp.Body.Len()))
	if err != nil {
		t.Fatalf("xlsx 不是合法 zip：%v", err)
	}
	var sheet string
	for _, file := range zipReader.File {
		if file.Name == "xl/worksheets/sheet1.xml" {
			rc, err := file.Open()
			if err != nil {
				t.Fatalf("open sheet: %v", err)
			}
			content, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				t.Fatalf("read sheet: %v", err)
			}
			sheet = string(content)
		}
	}
	if sheet == "" {
		t.Fatalf("xlsx 缺少 sheet1.xml：%v", zipReader.File)
	}
	for _, want := range []string{"姓名", "楼栋", "单元", "楼层", "王五", "3栋", "1单元"} {
		if !strings.Contains(sheet, want) {
			t.Fatalf("xlsx 内容缺少 %q", want)
		}
	}
}

func TestTenantsExportListColumnsEmptyAndLegacyFallback(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "阳光小区", "301")
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{"room_id": roomID, "name": "赵六"})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	// 只传无法识别的列名 → 回退旧模板 19 列（回导兼容不受影响）。
	records := exportTenantsCSV(t, env, "columns=id_card,operation")
	assertExportHeader(t, records)
	// 空匹配（keyword 不存在）时按列模式也要有表头。
	empty := exportTenantsCSV(t, env, "columns=name,building&keyword=不存在的关键词")
	if len(empty) != 1 || empty[0][0] != "姓名" || empty[0][1] != "楼栋" {
		t.Fatalf("空结果按列表头异常：%v", empty)
	}
}

func TestTenantsExportSelectedIDs(t *testing.T) {
	env := setupEnv(t)
	names := []string{"勾选甲", "勾选乙", "勾选丙"}
	ids := make([]uint, 0, len(names))
	for i, name := range names {
		roomID := seedCommunityRoom(t, env, fmt.Sprintf("勾选小区%d", i), fmt.Sprintf("%d01", i))
		w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{"room_id": roomID, "name": name})
		if w.Code != http.StatusOK {
			t.Fatalf("create tenant %s: %d %s", name, w.Code, w.Body.String())
		}
		ids = append(ids, uint(field(t, decodeBody(t, w), "data", "id").(float64)))
	}
	// 只导勾选的第 1、3 个：行序仍按列表口径，未勾选的不出现。
	records := exportTenantsCSV(t, env, fmt.Sprintf("columns=name&ids=%d,%d", ids[0], ids[2]))
	if len(records) != 3 {
		t.Fatalf("勾选导出行数 = %d, want 表头+2 行：%v", len(records), records)
	}
	got := map[string]bool{records[1][0]: true, records[2][0]: true}
	if !got["勾选甲"] || !got["勾选丙"] || got["勾选乙"] {
		t.Fatalf("勾选导出不符：%v", records)
	}
	// 不存在的 id 直接忽略；非法 id 返回 400。
	records = exportTenantsCSV(t, env, fmt.Sprintf("columns=name&ids=%d,999999", ids[1]))
	if len(records) != 2 || records[1][0] != "勾选乙" {
		t.Fatalf("无效 id 应忽略：%v", records)
	}
	resp := doJSON(env.r, http.MethodGet, "/api/rental/tenants/export?ids=abc", env.token, nil)
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("非法 ids 应 400：%d %s", resp.Code, resp.Body.String())
	}
	// 勾选数记录进审计，便于追溯「导了勾选的几条」。
	_, detail := latestTenantExportAudit(t, env, tenantExportAuditAction)
	if detail.SelectedCount == 0 {
		t.Fatalf("审计缺少勾选条数：%+v", detail)
	}
}

// ---------------------------------------------------------------------------
// 勾选导出（2026-12-10 用户要求所有数据列表支持勾选）
// ---------------------------------------------------------------------------

func TestSelectionExportSelectedIDs(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "勾选小区", "SEL-1")
	roomIDs := []uint{roomID}
	for i := 2; i <= 3; i++ {
		room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: fmt.Sprintf("SEL-%d", i), Community: "勾选小区", DefaultRent: 100}
		if err := env.db.Create(&room).Error; err != nil {
			t.Fatalf("seed room: %v", err)
		}
		roomIDs = append(roomIDs, room.ID)
	}

	// 房源：勾选第 1、3 间，只导出这两间。
	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/rooms/export?ids=%d,%d", roomIDs[0], roomIDs[2]), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("rooms export: %d %s", w.Code, w.Body.String())
	}
	records := parseBusinessConfigTestCSV(t, w.Body.String())
	if len(records) != 3 {
		t.Fatalf("房源勾选导出行数 = %d, want 表头+2：%v", len(records), records)
	}
	got := map[string]bool{records[1][0]: true, records[2][0]: true}
	if !got["SEL-1"] || !got["SEL-3"] || got["SEL-2"] {
		t.Fatalf("房源勾选导出不符：%v", records)
	}

	// 账单：勾选两张，只导出这两张。
	billIDs := make([]uint, 0, 3)
	for i := 0; i < 3; i++ {
		bill := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, RoomNo: "SEL-1", Period: fmt.Sprintf("2026-%02d", i+1), Rent: 100}
		if err := env.db.Create(&bill).Error; err != nil {
			t.Fatalf("seed bill: %v", err)
		}
		billIDs = append(billIDs, bill.ID)
	}
	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/export?format=xlsx&ids=%d,%d", billIDs[1], billIDs[2]), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("bills export: %d %s", w.Code, w.Body.String())
	}
	if len(w.Body.Bytes()) < 2 || string(w.Body.Bytes()[:2]) != "PK" {
		t.Fatalf("账单勾选导出不是 xlsx")
	}

	// 收款：勾选一条，只导出这一条。
	paymentIDs := make([]uint, 0, 3)
	for i := 0; i < 3; i++ {
		payment := Payment{LedgerID: env.personalLedger, UserID: env.adminID, Amount: 50, Note: fmt.Sprintf("勾选流水%d", i)}
		if err := env.db.Create(&payment).Error; err != nil {
			t.Fatalf("seed payment: %v", err)
		}
		paymentIDs = append(paymentIDs, payment.ID)
	}
	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/payments/export?ids=%d", paymentIDs[0]), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("payments export: %d %s", w.Code, w.Body.String())
	}
	payRows := parseBusinessConfigTestCSV(t, w.Body.String())
	if len(payRows) != 2 {
		t.Fatalf("收款勾选导出行数 = %d, want 表头+1：%v", len(payRows), payRows)
	}

	// 非法 ids 一律 400，不返回一份看似正常的空表。
	for _, path := range []string{"/api/rental/rooms/export?ids=abc", "/api/rental/export?ids=abc", "/api/rental/payments/export?ids=abc"} {
		if bad := env.do(http.MethodGet, path, nil); bad.Code != http.StatusBadRequest {
			t.Fatalf("%s 非法 ids 应 400，得到 %d", path, bad.Code)
		}
	}
}

// 抄表读数同步到开票/建账（2026-12-10 粉丝反馈：集中抄表的数没有同步到抄表开票）。
func TestBillUsesCurrentMeterRecordReadings(t *testing.T) {
	env := setupEnv(t)
	roomID := seedCommunityRoom(t, env, "抄表同步小区", "MTR-1")
	if w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "抄表同步租户", "deposit": 0, "create_first_bill": false,
	}); w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	// 上期抄表 100 / 50 / 10，本期 131 / 60 / 12
	for _, rec := range []map[string]interface{}{
		{"room_id": roomID, "period": "2026-11", "water": 100, "elec": 50, "gas": 10},
		{"room_id": roomID, "period": "2026-12", "water": 131, "elec": 60, "gas": 12},
	} {
		if w := env.do(http.MethodPost, "/api/rental/meter-records", rec); w.Code != http.StatusOK {
			t.Fatalf("save meter: %d %s", w.Code, w.Body.String())
		}
	}
	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/preview?room_id=%d&period=2026-12", roomID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	bill := field(t, decodeBody(t, w), "data", "bill").(map[string]interface{})
	if num(bill["water_last"]) != 100 || num(bill["water_now"]) != 131 {
		t.Fatalf("水位读数未衔接抄表记录: last=%v now=%v", bill["water_last"], bill["water_now"])
	}
	if num(bill["elec_now"]) != 60 || num(bill["gas_now"]) != 12 {
		t.Fatalf("电/燃气读数未同步: elec=%v gas=%v", bill["elec_now"], bill["gas_now"])
	}
}

// 按房间批量开票：只对选中房间建账，已存在账单跳过。
func TestBillGenerateRooms(t *testing.T) {
	env := setupEnv(t)
	roomA := seedCommunityRoom(t, env, "批量开票小区", "BA-1")
	roomB := seedCommunityRoom(t, env, "批量开票小区", "BB-1")
	for _, id := range []uint{roomA, roomB} {
		if w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
			"room_id": id, "name": fmt.Sprintf("批量租户%d", id), "deposit": 0, "create_first_bill": false,
		}); w.Code != http.StatusOK {
			t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
		}
	}
	w := env.do(http.MethodPost, "/api/rental/bills/generate-rooms", map[string]interface{}{
		"period": "2026-12", "room_ids": []uint{roomA},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("generate rooms: %d %s", w.Code, w.Body.String())
	}
	data := decodeBody(t, w)
	if num(field(t, data, "data", "created")) != 1 {
		t.Fatalf("应只创建 1 张，实际 %v", field(t, data, "data", "created"))
	}
	// 再跑一次应全部跳过
	w = env.do(http.MethodPost, "/api/rental/bills/generate-rooms", map[string]interface{}{
		"period": "2026-12", "room_ids": []uint{roomA},
	})
	if num(field(t, decodeBody(t, w), "data", "skipped")) != 1 {
		t.Fatalf("重复开票应跳过 1 间")
	}
	// 未选中的 B 房不应有账单
	var count int64
	env.db.Model(&Bill{}).Where("room_id = ? AND period = ?", roomB, "2026-12").Count(&count)
	if count != 0 {
		t.Fatalf("未选中房间不应开票，实际 %d 张", count)
	}
}
