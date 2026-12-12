// tenant_export.go — 租户批量导出 CSV（派出所场景：提供「当前住在这片的人是谁」）。
//
// 两条与别处不同的口径，都在这里定死（设计见 docs/14-租户导出-物品台账-结转设计.md
// 第一节）：
//
//  1. **列 = 租客导入模板 tenantColumns 的 15 列原样 + 末尾 4 列只读信息**
//     （房号、在租状态、出生日期、性别）。追加列必须放在**末尾**：CSV 导入按
//     列数截断，既有 15 列文件与「导出→改→再导入」的回导能力因此不受影响。
//     派出所真正要的身份证号本就在前 15 列里，不需要另立一套专用模板
//     ——专用模板会与导入模板分叉，日后改模板要改两处、用户手里有两个格式。
//
//  2. **筛选条件与 handleTenantList 逐条一致**（keyword / active / room_id /
//     community / building / unit / floor / tag），做到「列表页看到什么，导出就是什么」——这是最容易
//     产生争议的地方。改列表筛选时必须同步改这里（反之亦然）。
//
// 权限与范围与租户列表同档：租户模块**查看**档即可导出（导出是纯只读操作，
// 不该被 full 挡），但完整身份证默认只向该台账的租户模块 full 成员开放；
// 查看/操作成员默认脱敏，管理员也可通过显式系统配置统一授权。数据范围按
// visibleLedgerIDs(c)，跨台账只见自己可见的台账。
package rental

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"smallgo/server/audit"
	"smallgo/server/database"
	"smallgo/server/response"
	"smallgo/server/sysconfig"
	"smallgo/server/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// tenantExportExtraColumns 是 15 列导入模板之后追加的只读列。
//
// 列名刻意不重复：早先这里放了一个重复的「房号」（与第 2 列同名），派出所拿到
// 两张同名表头的 CSV 没法直接导入 Excel 做透视（表头重名）。房号本来就在前
// 15 列里，追加列不再重复它。
//
// 「年龄」由出生日期现算（用户明确要「出生日期、年龄、性别」三项）：年龄是随
// 时间变的派生值，必须按导出当天算，不能存成固定字段。
//
// 导入按列数截断（见 importTenantsCSV 的长度校验），追加列变化不影响回导。
var tenantExportExtraColumns = [...]string{"在租状态", "出生日期", "年龄", "性别"}

// tenantExportMaxRows 单次导出的上限，与账单/房源导出一致（防超大库把内存拉爆）。
// 超过上限时返回明确错误，不再静默截断成一份看似完整的 CSV。
const tenantExportMaxRows = 10000

const (
	tenantExportFullIDConfigKey = "rental_tenant_export_full_id"
	tenantExportAuditAction     = "rental_tenant_export"
	tenantExportRejectedAction  = "rental_tenant_export_rejected"
)

func init() {
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key:     tenantExportFullIDConfigKey,
		Scope:   sysconfig.ScopeSystem,
		Type:    sysconfig.TypeBool,
		Default: "false",
		Group:   "tenant_export",
		Label:   "租户导出完整身份证",
		Description: "默认关闭：只有拥有租户模块完全权限的成员才能导出完整身份证，查看/操作权限默认脱敏。" +
			"开启后视为管理员明确授权所有可见台账导出完整身份证，请仅在有合规必要时开启。",
	})
}

// tenantExportColumns 导出的完整表头：导入模板 15 列 + 末尾追加列。
func tenantExportColumns() []string {
	cols := make([]string, 0, len(tenantColumns)+len(tenantExportExtraColumns))
	cols = append(cols, tenantColumns[:]...)
	cols = append(cols, tenantExportExtraColumns[:]...)
	return cols
}

// handleTenantsExport 导出租户 CSV（表头 + 匹配筛选条件的租户行）。
//
// 空结果也输出表头：派出所拿到的空表要能看出查询条件（列名就是口径）。
func handleTenantsExport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 以下筛选参数与 handleTenantList（tenants.go）逐条对齐。
		keyword := strings.TrimSpace(c.Query("keyword"))
		active := c.Query("active") // "1" 在租 / "0" 已退租 / 空=全部
		roomID := utils.Atoi(c.Query("room_id"), 0)
		tag := strings.TrimSpace(c.Query("tag"))
		// 勾选导出（2026-12-10 用户要求）：传 ids 时只导勾选的租户，仍叠加当前
		// 筛选与台账范围，勾选项若在筛选/权限之外则不会出现（与列表可见范围一致）。
		selectedIDs, hasIDs, idErr := parseTenantExportIDs(c.Query("ids"))
		if idErr != nil {
			response.ErrorBadRequest(c, idErr.Error())
			return
		}

		// 按列导出模式（2026-12-10 用户要求）：前端传 columns=列表勾选的显示列
		// （逗号分隔、按列表顺序），导出表头与内容和列表完全一致；不带该参数时
		// 仍是「导入模板 15 列 + 只读 4 列」的回导兼容格式，老调用方不受影响。
		listColumns := parseTenantExportColumns(c.Query("columns"))
		// 身份列强制保留（2026-12-12 用户反馈「导出的表导不回去」）：
		// 列表导出跟随可见列，但把「姓名」和「房源」列取消勾选后文件就认不出是谁、住哪间，
		// 导入必然失败。这里始终补上这两列（已勾选则保持原位置），保证导出→导入闭环。
		if len(listColumns) > 0 {
			listColumns = ensureTenantExportIdentityColumns(listColumns)
		}
		var rows [][]string
		if len(listColumns) > 0 {
			rows = [][]string{tenantExportListHeader(listColumns)}
		} else {
			rows = [][]string{tenantExportColumns()}
		}
		ledgerIDs := append([]uint{}, visibleLedgerIDs(c)...)

		// v0.6.0：只导本次请求可见台账内的租户；没有可见台账时只剩表头。
		query, empty := scopeLedger(db.Model(&Tenant{}), c)
		if empty {
			logTenantExportAudit(db, c, tenantExportAuditAction, tenantExportAuditDetail{
				LedgerIDs: ledgerIDs,
				Result:    "success",
			})
			if len(listColumns) > 0 && strings.EqualFold(c.Query("format"), "xlsx") {
				writeXLSX(c, utils.ExportFilename("rental_tenants", "xlsx"), rows)
				return
			}
			writeCSV(c, utils.ExportFilename("rental_tenants", "csv"), rows)
			return
		}
		if keyword != "" {
			like := "%" + keyword + "%"
			query = query.Where("name LIKE ? OR phone LIKE ? OR tags LIKE ?", like, like, like)
		}
		if tag != "" {
			// 标签存的是 JSON 数组，按 "标签" 带引号精确命中，避免「优质」命中
			// 「优质长租」的子串误配（与列表同一处理）。
			query = query.Where("tags LIKE ?", "%\""+tag+"\"%")
		}
		if active == "1" {
			query = query.Where("active = ?", true)
		} else if active == "0" {
			query = query.Where("active = ?", false)
		}
		if roomID > 0 {
			query = query.Where("room_id = ?", roomID)
		}
		if hasIDs {
			query = query.Where("id IN ?", selectedIDs)
		}
		query = applyRoomDimensionFilters(db, c, query, "room_id")

		tenants := make([]Tenant, 0)
		// 与列表同序（在租在前、新登记的在前），导出的行序与用户刚才看到的列表一致。
		if err := query.Order("active DESC, id DESC").Limit(tenantExportMaxRows + 1).Find(&tenants).Error; err != nil {
			response.ErrorInternal(c, "导出失败")
			return
		}
		if len(tenants) > tenantExportMaxRows {
			logTenantExportAudit(db, c, tenantExportRejectedAction, tenantExportAuditDetail{
				LedgerIDs:     ledgerIDs,
				ObservedCount: len(tenants),
				Limit:         tenantExportMaxRows,
				Result:        "rejected",
			})
			response.Error(c, http.StatusRequestEntityTooLarge, response.CodeBadRequest,
				fmt.Sprintf("导出租户超过 %d 条，请缩小筛选范围后重试", tenantExportMaxRows))
			return
		}

		rooms, err := tenantExportRooms(db, c, tenants)
		if err != nil {
			response.ErrorInternal(c, "导出失败：房源查询失败")
			return
		}
		billings := effectiveTenantBillings(db, tenants)
		fullIDByConfig := tenantExportFullIDEnabled(db)
		fullIDLedgers := map[uint]bool{}
		if !fullIDByConfig {
			fullIDLedgers = tenantExportFullIDLedgers(db, c, tenants)
		}
		fullIDCount := 0
		formatter := loadMeterDisplayFormatter(db)
		for i := range tenants {
			t := &tenants[i]
			room := rooms[t.RoomID]
			if len(listColumns) > 0 {
				// 列表模式不含身份证列，脱敏授权逻辑不适用。
				rows = append(rows, tenantExportListRow(listColumns, t, room, billings[i], formatter))
				continue
			}
			row := tenantExportRow(t, room, billings[i], formatter)
			if (fullIDByConfig || fullIDLedgers[t.LedgerID]) && strings.TrimSpace(t.IDCard) != "" {
				row[4] = t.IDCard
				fullIDCount++
			}
			rows = append(rows, row)
		}
		auditDetail := tenantExportAuditDetail{
			LedgerIDs:     ledgerIDs,
			RowCount:      len(tenants),
			FullIDCount:   fullIDCount,
			SelectedCount: len(selectedIDs),
			Result:        "success",
		}
		if fullIDCount > 0 {
			if err := logTenantExportAuditStrict(db, c, tenantExportAuditAction, auditDetail); err != nil {
				response.ErrorInternal(c, "导出失败：审计写入失败，已拒绝导出")
				return
			}
		} else {
			logTenantExportAudit(db, c, tenantExportAuditAction, auditDetail)
		}
		if len(listColumns) > 0 && strings.EqualFold(c.Query("format"), "xlsx") {
			writeXLSX(c, utils.ExportFilename("rental_tenants", "xlsx"), rows)
			return
		}
		writeCSV(c, utils.ExportFilename("rental_tenants", "csv"), rows)
	}
}

// tenantExportListHeaders 是「按列表列导出」支持的键→表头。表头与租户列表
// （TenantsView tenantColumns）逐字一致；operation 不在此表，天然被过滤。
var tenantExportListHeaders = map[string]string{
	"name": "姓名", "phone": "电话", "community": "区域", "building": "楼栋",
	"unit": "单元", "floor": "楼层", "room": "房源", "billing": "计费与缴费",
	"move_in_date": "入住日期", "lease_end_date": "到期时间", "move_out_date": "退租日期",
	"deposit": "押金（元）", "active": "状态", "notes": "备注",
}

// ensureTenantExportIdentityColumns 保证「姓名」「房源」两列一定被导出。
// 列表导出的列由用户勾选决定，但这两列是回导时定位「谁、住哪间」的最小信息，
// 缺了就必然导不回去，所以即使没勾也补在末尾（2026-12-12）。
func ensureTenantExportIdentityColumns(cols []string) []string {
	has := make(map[string]bool, len(cols))
	for _, c := range cols {
		has[c] = true
	}
	out := append([]string{}, cols...)
	for _, must := range []string{"name", "room"} {
		if !has[must] {
			out = append(out, must)
		}
	}
	return out
}
func parseTenantExportColumns(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(tenantExportListHeaders))
	for _, part := range strings.Split(raw, ",") {
		key := strings.TrimSpace(part)
		if key == "" || seen[key] {
			continue
		}
		if _, ok := tenantExportListHeaders[key]; !ok {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

func tenantExportListHeader(keys []string) []string {
	header := make([]string, 0, len(keys))
	for _, key := range keys {
		header = append(header, tenantExportListHeaders[key])
	}
	return header
}

func tenantExportListRow(keys []string, t *Tenant, room Room, cfg billingConfig, formatter meterDisplayFormatter) []string {
	row := make([]string, 0, len(keys))
	for _, key := range keys {
		row = append(row, tenantExportListValue(key, t, room, cfg, formatter))
	}
	return row
}

func tenantExportListValue(key string, t *Tenant, room Room, cfg billingConfig, formatter meterDisplayFormatter) string {
	switch key {
	case "name":
		return t.Name
	case "phone":
		return t.Phone
	case "community":
		return room.Community
	case "building":
		return room.Building
	case "unit":
		return room.Unit
	case "floor":
		return room.Floor
	case "room":
		return roomLocationLabel(room)
	case "billing":
		return tenantExportBillingText(t, cfg, formatter)
	case "move_in_date":
		return t.MoveInDate
	case "lease_end_date":
		return t.LeaseEndDate
	case "move_out_date":
		return t.MoveOutDate
	case "deposit":
		return formatter.exportAmount(t.Deposit)
	case "active":
		if t.Active {
			return "在租"
		}
		return "已退租"
	case "notes":
		return t.Notes
	}
	return ""
}

// tenantExportBillingText 与前端 utils/billing.ts tenantBillingSummary 同文案：
// 「按吨 5.00 元/吨 · 月付 · 提前 3 天提醒」，整单按周期与缴费日按同样规则拼接。
func tenantExportBillingText(t *Tenant, cfg billingConfig, formatter meterDisplayFormatter) string {
	unit := "元/吨"
	if normalizeWaterMode(cfg.WaterMode) == waterModeMonthly {
		unit = "元/月"
	}
	waterPart := fmt.Sprintf("%s %s %s", waterModeLabel(cfg.WaterMode), formatter.amount(cfg.WaterAmount), unit)
	parts := []string{waterPart, cycleLabel(cfg.PayCycle)}
	if t.CycleBilling && cycleMonths(cfg.PayCycle) > 1 {
		parts = append(parts, "整单按周期")
	}
	if cfg.PayDay >= 1 && cfg.PayDay <= 28 {
		parts = append(parts, fmt.Sprintf("每月%d号收", cfg.PayDay))
	}
	parts = append(parts, fmt.Sprintf("提前 %d 天提醒", cfg.RemindDays))
	return strings.Join(parts, " · ")
}

type tenantExportAuditDetail struct {
	OperatorID     uint   `json:"operator_id"`
	Operator       string `json:"operator"`
	LedgerIDs      []uint `json:"ledger_ids"`
	RowCount       int    `json:"row_count"`
	FullIDCount    int    `json:"full_id_count"`
	ContainsFullID bool   `json:"contains_full_id"`
	ObservedCount  int    `json:"observed_count,omitempty"`
	Limit          int    `json:"limit,omitempty"`
	SelectedCount  int    `json:"selected_count,omitempty"`
	Result         string `json:"result"`
}

// parseTenantExportIDs 解析勾选导出的租户 id 列表（逗号分隔）。
// 返回（ids, 是否传了 ids, 错误）：空/未传不启用勾选模式；单个非数字或 0 视为无效；
// 超过 tenantExportMaxRows 直接报错，避免超大 IN 查询把导出打爆。
func parseTenantExportIDs(raw string) ([]uint, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > tenantExportMaxRows {
		return nil, true, fmt.Errorf("勾选导出最多 %d 条，请分批操作", tenantExportMaxRows)
	}
	ids := make([]uint, 0, len(parts))
	seen := make(map[uint]struct{}, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64)
		if err != nil || id == 0 {
			return nil, true, fmt.Errorf("租户 ID 无效")
		}
		value := uint(id)
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		ids = append(ids, value)
	}
	return ids, true, nil
}

func logTenantExportAudit(db *gorm.DB, c *gin.Context, action string, detail tenantExportAuditDetail) {
	audit.Log(db, c, action, "tenant_export", 0, tenantExportAuditJSON(c, detail))
}

func logTenantExportAuditStrict(db *gorm.DB, c *gin.Context, action string, detail tenantExportAuditDetail) error {
	return audit.LogStrict(db, c, action, "tenant_export", 0, tenantExportAuditJSON(c, detail))
}

func tenantExportAuditJSON(c *gin.Context, detail tenantExportAuditDetail) string {
	detail.OperatorID = c.GetUint("userID")
	detail.Operator = c.GetString("username")
	detail.ContainsFullID = detail.FullIDCount > 0
	if detail.LedgerIDs == nil {
		detail.LedgerIDs = []uint{}
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		raw = []byte(`{"result":"audit_detail_encode_failed"}`)
	}
	return string(raw)
}

func tenantExportFullIDEnabled(db *gorm.DB) bool {
	v, err := sysconfig.GetConfig(db, tenantExportFullIDConfigKey, 0)
	return err == nil && strings.EqualFold(strings.TrimSpace(v), "true")
}

// tenantExportFullIDLedgers 一次查出本次导出涉及台账的完全权限成员关系。
// 查看/操作权限不会命中；查询失败时按空集合处理，默认全部脱敏（故障关闭）。
func tenantExportFullIDLedgers(db *gorm.DB, c *gin.Context, tenants []Tenant) map[uint]bool {
	out := map[uint]bool{}
	ids := make([]uint, 0, len(tenants))
	seen := map[uint]bool{}
	for i := range tenants {
		id := tenants[i].LedgerID
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return out
	}
	var members []LedgerMember
	if err := db.Where("user_id = ? AND org_id IN ? AND status = ?",
		c.GetUint("userID"), ids, MemberStatusActive).Find(&members).Error; err != nil {
		return out
	}
	for i := range members {
		m := &members[i]
		if m.Role == MemberRoleOwner || m.LedgerPerms()[ModuleTenants] == PermFull {
			out[m.LedgerID] = true
		}
	}
	return out
}

// tenantExportRow 拼一行导出数据。
//
// 前 15 列与导入模板一一对应（留空 = 跟随全局默认，回导时语义不变）；
// 后 4 列是派出所要的只读信息，回导时会被按列数截断。
func tenantExportRow(t *Tenant, room Room, cfg billingConfig, formatter meterDisplayFormatter) []string {
	// 水费金额随最终计费方式只填匹配的那一列（与 handleRoomsExport 同口径：
	// 包月模式填「包月金额」，按吨模式填「单价」，另一列留空）。
	waterPrice, waterMonthlyFee := formatter.exportAmount(cfg.WaterAmount), ""
	if cfg.WaterMode == waterModeMonthly {
		waterPrice, waterMonthlyFee = "", formatter.exportAmount(cfg.WaterAmount)
	}
	// 缴费日 0 表示不提醒（导出为空，与 handleRoomsExport 一致）。
	payDay := ""
	if cfg.PayDay > 0 {
		payDay = strconv.Itoa(cfg.PayDay)
	}
	// 出生日期与性别由身份证号派生：复用住户成员那套 deriveFromIDCard，
	// 18 位才派生、15 位老号段不猜（见 tenant_members.go）。
	birthday, gender := deriveFromIDCard(strings.TrimSpace(t.IDCard))
	activeLabel := "已退租"
	if t.Active {
		activeLabel = "在租"
	}
	return []string{
		room.Community, room.RoomNo, t.Name, t.Phone, maskTenantExportIDCard(t.IDCard),
		t.MoveInDate, t.LeaseEndDate, formatter.exportAmount(t.Deposit),
		waterModeLabel(cfg.WaterMode), waterPrice, waterMonthlyFee,
		cycleLabel(cfg.PayCycle), payDay, strconv.Itoa(cfg.RemindDays), t.Notes,
		activeLabel, birthday, tenantExportAgeLabel(birthday), tenantExportGenderLabel(gender),
	}
}

// maskTenantExportIDCard 身份证默认脱敏：18 位保留前 6 后 4，15 位老号段保留前 6 后 4。
// 非标准短号不暴露原文，避免异常存量数据绕过脱敏。
func maskTenantExportIDCard(idCard string) string {
	idCard = strings.TrimSpace(idCard)
	if idCard == "" {
		return ""
	}
	if len(idCard) <= 8 {
		return strings.Repeat("*", len(idCard))
	}
	if len(idCard) == 18 {
		return idCard[:6] + "********" + idCard[14:]
	}
	if len(idCard) == 15 {
		return idCard[:6] + "*****" + idCard[11:]
	}
	return idCard[:3] + strings.Repeat("*", len(idCard)-7) + idCard[len(idCard)-4:]
}

// tenantExportAgeLabel 由出生日期（YYYY-MM-DD）算周岁，算不出留空。
//
// 生日当天不算长一岁（周岁口径）。出生日期为空（15 位老号段或未填证件号）时
// 返回空——宁可留空，也不拿零值编一个年龄出来。
func tenantExportAgeLabel(birthday string) string {
	if birthday == "" {
		return ""
	}
	b, err := time.ParseInLocation("2006-01-02", birthday, time.Local)
	if err != nil {
		return ""
	}
	now := time.Now()
	age := now.Year() - b.Year()
	// 今年生日还没到 → 减一岁。
	if now.Month() < b.Month() || (now.Month() == b.Month() && now.Day() < b.Day()) {
		age--
	}
	if age < 0 || age > 150 {
		return "" // 明显不合理的出生日期不输出年龄
	}
	return strconv.Itoa(age)
}

// tenantExportGenderLabel 性别展示：male→男 / female→女 / 空→空。
// 与前端 utils/id-card.ts 的 genderText 同口径（那里空值给「性别未填」，CSV 里留空
// 更干净，导入按空处理）。
func tenantExportGenderLabel(gender string) string {
	switch gender {
	case "male":
		return "男"
	case "female":
		return "女"
	default:
		return ""
	}
}

// tenantExportRooms 批量取导出行涉及的房源（一次 IN 查询，避免逐行查）。
// 房源同样限定可见台账：列表里的租户只可能在本台账的房里，这里是为了不让
// 跨台账的同名 ID 脏数据串出别人的房号（与 handleTenantList 同一处理）。
func tenantExportRooms(db *gorm.DB, c *gin.Context, tenants []Tenant) (map[uint]Room, error) {
	out := make(map[uint]Room, len(tenants))
	ids := make([]uint, 0, len(tenants))
	seen := make(map[uint]bool, len(tenants))
	for _, t := range tenants {
		if t.RoomID == 0 || seen[t.RoomID] {
			continue
		}
		seen[t.RoomID] = true
		ids = append(ids, t.RoomID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	rooms := make([]Room, 0, len(ids))
	rq, _ := scopeLedger(db.Where("id IN ?", ids), c)
	if err := rq.Find(&rooms).Error; err != nil {
		return nil, fmt.Errorf("query tenant export rooms: %w", err)
	}
	for _, r := range rooms {
		out[r.ID] = r
	}
	return out, nil
}

// effectiveTenantBillings 批量解析租户生效的计费与缴费设置：
// 租户显式设置 → 台账覆盖 → 系统级 → 代码默认。
//
// 回退链与 effectiveRoomBilling（billing.go）完全一致，只是起点从「房间的
// 在租租户」换成「本行租户本人」。导出前把所有涉及台账的配置一次 IN 查询装进
// 内存，避免每行租户再反复查 system_configs 造成 N+1。
func effectiveTenantBillings(db *gorm.DB, tenants []Tenant) []billingConfig {
	values := loadTenantBillingConfigValues(db, tenants)
	out := make([]billingConfig, len(tenants))
	for i := range tenants {
		out[i] = effectiveTenantBillingWithValues(&tenants[i], values)
	}
	return out
}

// effectiveTenantBilling 保留单租户入口，供既有调用与单测使用；导出 handler 使用
// effectiveTenantBillings 的批量版本。
func effectiveTenantBilling(db *gorm.DB, t *Tenant) billingConfig {
	return effectiveTenantBillings(db, []Tenant{*t})[0]
}

func loadTenantBillingConfigValues(db *gorm.DB, tenants []Tenant) map[uint]map[string]string {
	out := map[uint]map[string]string{}
	if len(tenants) == 0 {
		return out
	}
	userIDs := []uint{0}
	seen := map[uint]bool{0: true}
	for i := range tenants {
		uid := ledgerConfigUserID(tenants[i].LedgerID)
		if seen[uid] {
			continue
		}
		seen[uid] = true
		userIDs = append(userIDs, uid)
	}
	keys := []string{
		"rental_water_mode", "rental_water_price", "rental_water_monthly_fee",
		"rental_pay_cycle", "rental_pay_day", "rental_remind_days",
	}
	var rows []database.SystemConfig
	if err := db.Where("user_id IN ? AND `key` IN ?", userIDs, keys).Find(&rows).Error; err != nil {
		return out
	}
	for i := range rows {
		row := &rows[i]
		if out[row.UserID] == nil {
			out[row.UserID] = map[string]string{}
		}
		out[row.UserID][row.Key] = row.Value
	}
	return out
}

func effectiveTenantBillingWithValues(t *Tenant, values map[uint]map[string]string) billingConfig {
	ledgerID := t.LedgerID
	mode := parseWaterMode(t.WaterMode)
	if mode == "" {
		mode = normalizeWaterMode(tenantBillingConfigString(values, ledgerID, "rental_water_mode", waterModeMeter))
	}
	amount := tenantWaterAmount(*t, mode)
	if amount <= 0 {
		if mode == waterModeMonthly {
			amount = tenantBillingConfigFloat(values, ledgerID, "rental_water_monthly_fee", 0)
		} else {
			amount = tenantBillingConfigFloat(values, ledgerID, "rental_water_price", 5.0)
		}
	}
	cycle := parsePayCycle(t.PayCycle)
	if cycle == "" {
		cycle = normalizePayCycle(tenantBillingConfigString(values, ledgerID, "rental_pay_cycle", payCycleMonthly))
	}
	payDay := t.PayDay
	if payDay < 0 {
		payDay = tenantBillingConfigInt(values, ledgerID, "rental_pay_day", 0)
	}
	remind := t.RemindDays
	if remind < 0 {
		remind = tenantBillingConfigInt(values, ledgerID, "rental_remind_days", defaultRemindDays)
	}
	return billingConfig{
		WaterMode:   mode,
		WaterAmount: amount,
		PayCycle:    cycle,
		PayDay:      clampPayDay(payDay),
		RemindDays:  clampRemindDays(remind),
	}
}

func tenantBillingConfigString(values map[uint]map[string]string, ledgerID uint, key, def string) string {
	if v, ok := values[ledgerConfigUserID(ledgerID)][key]; ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if v, ok := values[0][key]; ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func tenantBillingConfigInt(values map[uint]map[string]string, ledgerID uint, key string, def int) int {
	if v, ok := values[ledgerConfigUserID(ledgerID)][key]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	if v, ok := values[0][key]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func tenantBillingConfigFloat(values map[uint]map[string]string, ledgerID uint, key string, def float64) float64 {
	if v, ok := values[ledgerConfigUserID(ledgerID)][key]; ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 0 {
			return f
		}
	}
	if v, ok := values[0][key]; ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 0 {
			return f
		}
	}
	return def
}
