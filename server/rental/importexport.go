// importexport.go — CSV 模板下载、账单/房源导出与模板导入。
//
// CSV 统一 UTF-8 BOM（writeCSV 已处理），Excel/WPS 打开中文不乱码；
// 导出列顺序与模板一致，导出文件可直接修改后回导。
package rental

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"smallgo/server/response"
	"smallgo/server/sysconfig"
	"smallgo/server/utils"

	"github.com/gin-gonic/gin"
	"golang.org/x/text/encoding/simplifiedchinese"
	"gorm.io/gorm"
)

// billColumns 是模板/导出共用的 19 列表头。前 17 列与历史模板一致，
// 第 18 列"水费模式"、第 19 列"缴费周期"是后加的，旧的 17 列文件仍可导入。
var billColumns = []string{
	"房号", "租户名", "月份", "租金",
	"上月水表", "本月水表", "上月电表", "本月电表", "上月燃气表", "本月燃气表",
	"水费单价", "电费单价", "燃气单价", "卫生费", "管理费", "已收金额", "备注",
	"水费模式", "缴费周期",
}

// legacyBillColumns 是新增"水费模式"列之前的表头，导入时用它兼容旧文件。
var legacyBillColumns = billColumns[:17]

// billExportExtraColumns 是账单导出在「模板 19 列」之后追加的完整信息列
// （2026-12-16「其他列表导出也核对」）。前 19 列位置/表头不动，旧表头/旧文件
// 与导入（mapImportRecords 按表头名认列，多余列忽略）继续可用。
var billExportExtraColumns = []string{
	"小区", "到期时间", "覆盖起始日", "覆盖截止日",
	"用水量（吨）", "用电量（度）", "用气量（方）",
	"水费", "电费", "燃气费", "押金", "押金明细", "其他收费",
	"本期费用合计", "上期结转", "本期应缴", "欠缴", "状态",
	"计费方式", "出账日锚点", "整单按周期出账",
	"峰谷分时", "上月峰时电表", "本月峰时电表", "上月谷时电表", "本月谷时电表", "峰时电价", "谷时电价",
	"按金额计水费", "按金额计电费", "按金额计燃气费",
	"不参与计费项目", "停用收费项目",
	"单据编号", "开单人", "开单时间", "收款时间", "收款人", "实收合计", "账单类型",
}

// billExportColumns 是账单导出的完整表头 = 模板 19 列 + 追加列。
var billExportColumns = append(append([]string{}, billColumns...), billExportExtraColumns...)

func billExportStatusLabel(status string) string {
	switch status {
	case billStatusPaid:
		return "已缴清"
	case billStatusPartial:
		return "部分已缴"
	default:
		return "未缴纳"
	}
}

func billExportCalculationModeLabel(mode string) string {
	switch normalizeCalculationMode(mode) {
	case calculationModeDailyActual:
		return "按实际天数"
	case calculationModeDaily30:
		return "按固定 30 天"
	case calculationModeManual:
		return "手工金额"
	default:
		return "自动"
	}
}

func billExportBoolLabel(v bool) string {
	if v {
		return "是"
	}
	return "否"
}

func billExportDepositItemsText(items []DepositItem, formatter meterDisplayFormatter) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, it.Name+":"+formatter.exportAmount(it.Amount))
	}
	return strings.Join(parts, "；")
}

func billExportUsage(now, last float64) float64 {
	if now <= last {
		return 0
	}
	return round2(now - last)
}

// billExportLeaseEndDates 按房取在租租户最早的非空租约到期日（与账单列表同口径）。
func billExportLeaseEndDates(db *gorm.DB, c *gin.Context, bills []Bill) map[uint]string {
	out := map[uint]string{}
	roomIDs := make([]uint, 0, len(bills))
	seen := map[uint]bool{}
	for i := range bills {
		rid := bills[i].RoomID
		if rid == 0 || seen[rid] {
			continue
		}
		seen[rid] = true
		roomIDs = append(roomIDs, rid)
	}
	if len(roomIDs) == 0 {
		return out
	}
	var ts []Tenant
	tq, empty := scopeLedger(db.Where("room_id IN ? AND active = ? AND lease_end_date <> ?", roomIDs, true, ""), c)
	if !empty {
		tq.Find(&ts)
	}
	for i := range ts {
		t := &ts[i]
		if cur, ok := out[t.RoomID]; !ok || (t.LeaseEndDate != "" && t.LeaseEndDate < cur) {
			out[t.RoomID] = t.LeaseEndDate
		}
	}
	return out
}

// billExportExtraValues 拼账单导出追加列的值，列序与 billExportExtraColumns 对齐。
func billExportExtraValues(b *Bill, community, leaseEnd string, actual float64, payee string, feeNames map[string]string, billType string, formatter meterDisplayFormatter) []string {
	payable := b.Payable
	if payable == 0 {
		payable = b.TotalAmount
	}
	arrears := round2(payable - b.PaidAmount)
	if arrears < 0 {
		arrears = 0
	}
	paidAt := ""
	if b.PaidAt != nil && !b.PaidAt.IsZero() {
		paidAt = b.PaidAt.Format("2006-01-02 15:04:05")
	}
	excluded := make([]string, 0, len(b.ExcludedFees))
	for _, key := range b.ExcludedFees {
		excluded = append(excluded, feeNameOrKey(feeNames, key))
	}
	disabled := make([]string, 0, len(b.DisabledFees))
	for _, key := range b.DisabledFees {
		disabled = append(disabled, feeNameOrKey(feeNames, key))
	}
	anchor := ""
	if b.BillingAnchorDay > 0 {
		anchor = strconv.Itoa(b.BillingAnchorDay)
	}
	return []string{
		community, leaseEnd, b.CoverageStart, b.CoverageEnd,
		formatter.exportReading(meterKindWater, billExportUsage(b.WaterNow, b.WaterLast)),
		formatter.exportReading(meterKindElectric, billExportUsage(b.ElecNow, b.ElecLast)),
		formatter.exportReading(meterKindGas, billExportUsage(b.GasNow, b.GasLast)),
		formatter.exportAmount(b.WaterFee), formatter.exportAmount(b.ElecFee), formatter.exportAmount(b.GasFee),
		formatter.exportAmount(b.DepositFee), billExportDepositItemsText(b.DepositItems, formatter),
		formatter.exportAmount(b.ExtraAmount),
		formatter.exportAmount(b.TotalAmount), formatter.exportAmount(b.CarryIn), formatter.exportAmount(payable),
		formatter.exportAmount(arrears), billExportStatusLabel(b.Status),
		billExportCalculationModeLabel(b.CalculationMode), anchor, billExportBoolLabel(b.CycleBilling),
		billExportBoolLabel(b.ElecTou),
		formatter.exportReading(meterKindElectric, b.ElecPeakLast), formatter.exportReading(meterKindElectric, b.ElecPeakNow),
		formatter.exportReading(meterKindElectric, b.ElecValleyLast), formatter.exportReading(meterKindElectric, b.ElecValleyNow),
		formatter.exportAmount(b.ElecPeakPrice), formatter.exportAmount(b.ElecValleyPrice),
		formatter.exportAmount(b.BillWaterAmount), formatter.exportAmount(b.BillElecAmount), formatter.exportAmount(b.BillGasAmount),
		strings.Join(excluded, "、"), strings.Join(disabled, "、"),
		b.ReceiptNo, b.IssuerName,
		b.CreatedAt.Format("2006-01-02 15:04:05"), paidAt, payee,
		formatter.exportAmount(actual), billType,
	}
}

// billExportPayeeMap 账单导出用的「收款人」列：按有效收款的时间顺序去重后
// 以顿号连接，与统计报表明细的 payees 口径一致；已撤回的收款不算。
// 多人都收过同一张账单时全部列出，方便对账。未记录收款人则为空串。
func billExportPayeeMap(db *gorm.DB, billIDs, ledgerIDs []uint) map[uint]string {
	out := make(map[uint]string, len(billIDs))
	if len(billIDs) == 0 {
		return out
	}
	type payRow struct {
		BillID uint
		Payee  string
	}
	var pays []payRow
	if err := db.Model(&Payment{}).
		Select("bill_id, payee").
		Where("bill_id IN ? AND org_id IN ? AND reversed_at IS NULL", billIDs, ledgerIDs).
		Order("paid_at ASC, id ASC").
		Scan(&pays).Error; err != nil {
		return out
	}
	grouped := make(map[uint][]string, len(billIDs))
	seen := make(map[uint]map[string]bool, len(billIDs))
	for _, p := range pays {
		name := strings.TrimSpace(p.Payee)
		if name == "" {
			continue
		}
		if seen[p.BillID] == nil {
			seen[p.BillID] = map[string]bool{}
		}
		if seen[p.BillID][name] {
			continue
		}
		seen[p.BillID][name] = true
		grouped[p.BillID] = append(grouped[p.BillID], name)
	}
	for id, names := range grouped {
		out[id] = strings.Join(names, "、")
	}
	return out
}

const maxImportBytes = 2 << 20 // 2MB

func setupDataRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 模板与导出是读操作按各自模块（并集口径，数据范围由 handler 按 ledger 收窄）；
	// CSV 导入会整批写库，必须用单台账口径：本次请求指定的台账要达到档位，
	// 否则在 A 台账的 full 会被并集带进 B 台账的导入判定。
	api.GET("/rental/template", requireModule(db, ModuleBills, PermView), handleTemplate(db))
	api.GET("/rental/export", requireModule(db, ModuleBills, PermView), handleBillsExport(db))
	api.GET("/rental/rooms/export", requireModule(db, ModuleRooms, PermView), handleRoomsExport(db))
	api.POST("/rental/import", requireLedgerModule(db, ModuleBills, PermFull), handleImport(db))
	// 房源导入会批量新建/更新房源，归房源管理档（对齐房源删除的 full 档）。
	api.GET("/rental/rooms/template", requireModule(db, ModuleRooms, PermView), handleRoomTemplate(db))
	api.POST("/rental/rooms/import", requireLedgerModule(db, ModuleRooms, PermFull), handleRoomsImport(db))
	// 租客导入会批量登记/更新租户，归租户模块档。
	api.GET("/rental/tenants/template", requireModule(db, ModuleTenants, PermView), handleTenantTemplate(db))
	api.GET("/rental/tenants/export", requireModule(db, ModuleTenants, PermView), handleTenantsExport(db))
	api.POST("/rental/tenants/import", requireLedgerModule(db, ModuleTenants, PermFull), handleTenantsImport(db))
	// 导入预览 + 逐条导入（2026-12-13 用户要求）：预览与逐行落库与整文件导入同档权限。
	setupImportPreviewRoutes(api, db)
	// 导出字段选择器：字段清单与导出表头同源，按各自模块的查看档返回。
	api.GET("/rental/export-fields/bills", requireModule(db, ModuleBills, PermView), exportFieldsHandler("bills"))
	api.GET("/rental/export-fields/rooms", requireModule(db, ModuleRooms, PermView), exportFieldsHandler("rooms"))
	api.GET("/rental/export-fields/tenants", requireModule(db, ModuleTenants, PermView), exportFieldsHandler("tenants"))
	api.GET("/rental/export-fields/meters", requireModule(db, ModuleMeters, PermView), exportFieldsHandler("meters"))
	api.GET("/rental/export-fields/payments", requireModule(db, ModulePayments, PermView), exportFieldsHandler("payments"))
	api.GET("/rental/export-fields/custom-meters", requireModule(db, ModuleMeters, PermView), exportFieldsHandler("custom-meters"))
}

// handleTemplate 下载导入模板：表头 + 2 行示例。
func handleTemplate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		water, elec, gas := defaultPrices(db)
		// 示例里的水费模式与金额跟随全局默认，避免示例与实际口径打架。
		waterMode := waterModeMeter
		if v, err := sysconfig.GetConfig(db, "rental_water_mode", 0); err == nil && v == waterModeMonthly {
			waterMode = waterModeMonthly
			water = configFloat(db, "rental_water_monthly_fee", 0, 0)
		}
		rows := [][]string{billColumns}
		rows = append(rows,
			[]string{"101", "张三", time.Now().Format("2006-01"), "1500",
				"100", "112.5", "800", "920", "50", "56",
				formatPrice(water), formatPrice(elec), formatPrice(gas), "10", "30", "0", "示例行，可删除",
				waterModeLabel(waterMode), cycleLabel(payCycleMonthly)},
			[]string{"102", "李四", time.Now().Format("2006/1/2"), "1200", "", "", "", "", "", "", "", "", "", "", "", "", "月份支持 YYYY-MM / YYYY/MM / YYYY-M / YYYY-MM-DD / YYYY/M/D / Excel 日期序列号；留空默认当前月", "", ""},
		)
		if c.Query("format") == "xlsx" {
			writeXLSX(c, utils.ExportFilename("租房管理-账单导入模板", "xlsx"), rows)
		} else {
			writeCSV(c, utils.ExportFilename("租房管理-账单导入模板", "csv"), rows)
		}
	}
}

// handleBillsExport 导出账单 CSV。
//
// 账期筛选支持三种写法（2026-10-11 粉丝反馈"不能按时间段批量导出"）：
//   - period=YYYY-MM          单月（老口径，保持兼容）；
//   - period_from / period_to 区间，两端闭区间，可只给一端（另一端视为不限）；
//   - 都不给                   全部月份。
func handleBillsExport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		period := strings.TrimSpace(c.Query("period"))
		periodFrom := strings.TrimSpace(c.Query("period_from"))
		periodTo := strings.TrimSpace(c.Query("period_to"))
		billType := strings.TrimSpace(c.Query("bill_type"))
		status := strings.TrimSpace(c.Query("status"))
		keyword := strings.TrimSpace(c.Query("keyword"))
		roomID := utils.Atoi(c.Query("room_id"), 0)
		// 勾选导出（2026-12-10 用户要求所有数据列表支持勾选）：传 ids 只导勾选的账单。
		selectedIDs, hasIDs, idErr := parseTenantExportIDs(c.Query("ids"))
		if idErr != nil {
			response.ErrorBadRequest(c, idErr.Error())
			return
		}
		// v0.6.0：导出只含本次请求可见台账的账单（导出等于批量读）。
		query, empty := scopeLedger(db.Model(&Bill{}), c)
		rows := [][]string{billExportColumns}
		if hasIDs && !empty {
			query = query.Where("id IN ?", selectedIDs)
		}
		if empty {
			writeExportRows(c, rows, "租房管理-账单", c.Query("format"))
			return
		}
		if period != "" {
			query = query.Where("period = ?", period)
		} else {
			// 区间导出：账期是 YYYY-MM 定长字符串，字典序即时间序，可直接比较。
			if periodFrom != "" {
				query = query.Where("period >= ?", periodFrom)
			}
			if periodTo != "" {
				query = query.Where("period <= ?", periodTo)
			}
		}
		if billType != "" && parsePayCycle(billType) != "" {
			query = query.Where("pay_cycle = ?", normalizePayCycle(billType))
		}
		switch status {
		case "paid", "partial", "unpaid":
			query = query.Where("status = ?", status)
		case "arrears":
			query = query.Where("status <> ?", "paid")
		}
		if keyword != "" {
			like := "%" + keyword + "%"
			query = query.Where("room_no LIKE ? OR tenant_name LIKE ?", like, like)
		}
		if roomID > 0 {
			query = query.Where("room_id = ?", roomID)
		}
		query = applyRoomDimensionFilters(db, c, query, "room_id")
		bills := make([]Bill, 0)
		if err := query.Order("period DESC, room_no ASC").Limit(10000).Find(&bills).Error; err != nil {
			response.ErrorInternal(c, "导出失败")
			return
		}

		formatter := loadMeterDisplayFormatter(db)
		// 2026-12-16：导出补齐列表/账单全部信息所需的批量数据（各一次查询，避免 N+1）。
		roomIDs := make([]uint, 0, len(bills))
		roomSeen := map[uint]bool{}
		ledgerIDs := make([]uint, 0, 2)
		ledgerSeen := map[uint]bool{}
		billIDs := make([]uint, 0, len(bills))
		for i := range bills {
			b := &bills[i]
			billIDs = append(billIDs, b.ID)
			if b.RoomID != 0 && !roomSeen[b.RoomID] {
				roomSeen[b.RoomID] = true
				roomIDs = append(roomIDs, b.RoomID)
			}
			if b.LedgerID != 0 && !ledgerSeen[b.LedgerID] {
				ledgerSeen[b.LedgerID] = true
				ledgerIDs = append(ledgerIDs, b.LedgerID)
			}
		}
		communityByRoom := map[uint]string{}
		if len(roomIDs) > 0 {
			roomRows := make([]Room, 0, len(roomIDs))
			if err := db.Model(&Room{}).Select("id, community").Where("id IN ?", roomIDs).Find(&roomRows).Error; err == nil {
				for i := range roomRows {
					communityByRoom[roomRows[i].ID] = roomRows[i].Community
				}
			}
		}
		leaseEndByRoom := billExportLeaseEndDates(db, c, bills)
		feeNamesByLedger := feeNameMapByLedger(db, ledgerIDs)
		actualByBill := billActualReceivedMap(db, billIDs)
		payeeByBill := billExportPayeeMap(db, billIDs, ledgerIDs)
		copied, customOrders, linkErr := customOrderLinkMaps(db, billIDs)
		if linkErr != nil {
			response.ErrorInternal(c, "查询账单转移状态失败")
			return
		}
		for i := range bills {
			b := &bills[i]
			actual := round2(b.PaidAmount)
			if v, ok := actualByBill[b.ID]; ok {
				actual = v
			}
			billType := "普通账单"
			if customOrders[b.ID] {
				billType = "自定义订单"
			} else if copied[b.ID] > 0 {
				billType = "已转移来源单"
			}
			rows = append(rows, append([]string{
				b.RoomNo, b.TenantName, b.Period, formatter.exportAmount(b.Rent),
				formatter.exportReading(meterKindWater, b.WaterLast), formatter.exportReading(meterKindWater, b.WaterNow),
				formatter.exportReading(meterKindElectric, b.ElecLast), formatter.exportReading(meterKindElectric, b.ElecNow),
				formatter.exportReading(meterKindGas, b.GasLast), formatter.exportReading(meterKindGas, b.GasNow),
				formatter.exportAmount(b.WaterPrice), formatter.exportAmount(b.ElecPrice), formatter.exportAmount(b.GasPrice),
				formatter.exportAmount(b.SanitationFee), formatter.exportAmount(b.ManagementFee),
				formatter.exportAmount(b.PaidAmount), b.Remark,
				waterModeLabel(b.WaterMode), cycleLabel(b.PayCycle),
			}, billExportExtraValues(b, communityByRoom[b.RoomID], leaseEndByRoom[b.RoomID], actual, payeeByBill[b.ID], feeNamesByLedger[b.LedgerID], billType, formatter)...))
		}
		writeExportRows(c, rows, "租房管理-账单", c.Query("format"))
	}
}

// roomExportColumns 是房源导出的 23 列表头：房源自身字段列与导入模板同名同序，
// "水费模式/水费单价/水费包月金额"与"缴费周期/缴费日/提前提醒天数" 6 列
// 是该房当前生效的租户级设置（在租租户 → 全局默认），仅用于核对口径，
// 房源导入不接受这 6 列的写入（见 importRoomsCSV）。
// 末尾的"定位地址/面积(㎡)/房源类型"均追加在末尾，不动既有列顺序，
// 保证用户手里的旧 20/22 列导出文件仍可回导（见 roomHeaderSlots）。
var roomExportColumns = [...]string{
	"房号", "小区", "楼栋", "单元", "楼层", "默认租金", "默认卫生费", "默认管理费",
	"水费模式", "水费单价", "水费包月金额", "电费单价", "燃气单价", "水表底数", "电表底数", "燃气表底数", "备注",
	"缴费周期", "缴费日", "提前提醒天数",
	"定位地址", "面积(㎡)",
	roomTypeColumnName,
	// 2026-12-16「其他列表导出也核对」追加列：列表里有但导出没有的字段
	// （在租租户、房源状态、标签、房东、介绍费、峰谷电价/表底、照片数）。
	// 追加在末尾不影响按表头名识别的房源导入（多余列忽略）。
	"在租租户", "房源状态", "标签", "房东姓名", "房东联系电话",
	"介绍费方式", "介绍费金额", "峰谷分时", "峰时电价", "谷时电价",
	"峰时电表底数", "谷时电表底数", "房源照片数",
}

// handleRoomsExport 导出房源列表。
//
// 水费模式/金额与缴费周期/缴费日/提醒天数自 v0.2.3 起在租户上设置，这里导出
// 的是每间房**当前生效**的值（在租租户 → 全局默认），便于核对实际口径：
// 水费模式恒为"按吨"或"包月"，两个金额列只填与当前方式匹配的那一列。
func handleRoomsExport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 与房源列表共用同一筛选入口，保证「列表看到什么，导出就是什么」。
		query, empty := roomListQuery(db, c)
		// 勾选导出（2026-12-10 用户要求所有数据列表支持勾选）：传 ids 只导勾选的房源，
		// 仍叠加当前筛选与台账可见范围。非法 id 直接 400，避免导出成一份看似正常的空表。
		selectedIDs, hasIDs, idErr := parseTenantExportIDs(c.Query("ids"))
		if idErr != nil {
			response.ErrorBadRequest(c, idErr.Error())
			return
		}
		if hasIDs && !empty {
			query = query.Where("id IN ?", selectedIDs)
		}
		rows := [][]string{roomExportColumns[:]}
		if empty {
			writeExportRows(c, rows, "租房管理-房源", "csv")
			return
		}
		rooms := make([]Room, 0)
		if err := query.Order("room_no ASC").Limit(10000).Find(&rooms).Error; err != nil {
			response.ErrorInternal(c, "导出失败")
			return
		}
		formatter := loadMeterDisplayFormatter(db)
		// 2026-12-16 补全导出：在租租户 / 照片数来自房产列表同款批量视图。
		views := buildRoomViews(db, rooms)
		fillRoomPhotoCounts(db, c, views)
		for i := range rooms {
			r := &rooms[i]
			view := views[i]
			cfg := effectiveRoomBilling(db, r)
			waterMode := "按吨"
			waterPrice, waterMonthlyFee := cfg.WaterAmount, 0.0
			if cfg.WaterMode == waterModeMonthly {
				waterMode = "包月"
				waterPrice, waterMonthlyFee = 0, cfg.WaterAmount
			}
			// 缴费日 0 表示不提醒（导出为空）。
			payDay := ""
			if cfg.PayDay > 0 {
				payDay = strconv.Itoa(cfg.PayDay)
			}
			houseType := r.HouseType
			if houseType == "" {
				houseType = r.HouseStyle
			}
			if houseType != roomHouseTypeRural {
				houseType = roomHouseTypeEstate
			}
			tenantNames := make([]string, 0, len(view.CurrentTenants))
			for _, tb := range view.CurrentTenants {
				if name := strings.TrimSpace(tb.Name); name != "" {
					tenantNames = append(tenantNames, name)
				}
			}
			roomStatus := "空闲"
			if r.Archived {
				roomStatus = "已归档"
			} else if len(tenantNames) > 0 {
				roomStatus = "在租"
			}
			referralMode := ""
			switch r.ReferralMode {
			case "fixed":
				referralMode = "固定金额"
			case "percent":
				referralMode = "月租金百分比"
			}
			rows = append(rows, []string{
				r.RoomNo, r.Community, r.Building, r.Unit, r.Floor, formatter.exportAmount(r.DefaultRent),
				formatter.exportAmount(r.DefaultSanitationFee), formatter.exportAmount(r.DefaultManagementFee),
				waterMode,
				formatter.exportAmount(waterPrice), formatter.exportAmount(waterMonthlyFee),
				formatter.exportAmount(r.ElecPrice), formatter.exportAmount(r.GasPrice),
				formatter.exportReading(meterKindWater, r.InitialWater), formatter.exportReading(meterKindElectric, r.InitialElec), formatter.exportReading(meterKindGas, r.InitialGas),
				r.Notes,
				cycleLabel(cfg.PayCycle), payDay, strconv.Itoa(cfg.RemindDays),
				r.Address, formatArea(r.AreaSize),
				houseType,
				strings.Join(tenantNames, "、"), roomStatus, strings.Join(r.Tags, "、"),
				r.LandlordName, r.LandlordPhone, referralMode, formatPrice(r.ReferralValue),
				billExportBoolLabel(r.ElecTou), formatter.exportAmount(r.ElecPeakPrice), formatter.exportAmount(r.ElecValleyPrice),
				formatter.exportReading(meterKindElectric, r.InitialElecPeak), formatter.exportReading(meterKindElectric, r.InitialElecValley),
				strconv.FormatInt(view.PhotoCount, 10),
			})
		}
		writeExportRows(c, rows, "租房管理-房源", "csv")
	}
}

type importResult struct {
	Created int              `json:"created"`
	Updated int              `json:"updated"`
	Failed  int              `json:"failed"`
	Errors  []importRowError `json:"errors"`
}

type importRowError struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

// handleImport 导入账单 CSV/XLSX（模板格式）。逐行处理：错误行跳过并记录，
// 不影响其他行；房号不存在则自动建房，同房同月已有账单则更新。
func handleImport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		fileHeader, err := c.FormFile("file")
		if err != nil {
			response.ErrorBadRequest(c, "请选择要导入的 CSV / XLSX 文件")
			return
		}
		if fileHeader.Size > maxImportBytes {
			response.ErrorBadRequest(c, "导入文件不能超过 2MB")
			return
		}
		filename := strings.ToLower(fileHeader.Filename)
		if !strings.HasSuffix(filename, ".csv") && !strings.HasSuffix(filename, ".xlsx") {
			response.ErrorBadRequest(c, "仅支持 .csv / .xlsx 文件")
			return
		}

		f, err := fileHeader.Open()
		if err != nil {
			response.ErrorBadRequest(c, "读取上传文件失败")
			return
		}
		defer f.Close()

		result, err := importCSV(db, c, f)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		response.Success(c, result)
	}
}

// readCSVRecords 读入上传的 CSV 并解析成记录，对真实办公软件的输出做容错。
//
// 处理三类来自 Excel / WPS 的常见"脏输出"（2026-10-11 粉丝反馈"导入不了"的根因）：
//  1. **编码**：WPS「另存为 CSV」默认可能是 GBK/GB18030，而非 UTF-8。直接按
//     UTF-8 解码会把中文表头变成乱码，报出来却是"表头与模板不一致"，把人引到
//     错误方向。这里先探测编码再解码。
//  2. **BOM**：UTF-8 BOM 会让首列表头多一个不可见字符，必须剥离。
//  3. **尾随空列**：表格软件常在行尾留一个空列（多一个逗号），
//     `FieldsPerRecord` 与严格长度校验都会被它绊倒，这里统一裁掉。
func readCSVRecords(r io.Reader) ([][]string, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, errCSV("读取上传文件失败")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errCSV("文件为空，请使用系统提供的模板")
	}

	content := decodeCSVBytes(raw)

	reader := csv.NewReader(strings.NewReader(content))
	// 不规范引号也尽量兼容。
	reader.LazyQuotes = true
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true

	records, err := reader.ReadAll()
	if err != nil {
		return nil, errCSV("CSV 解析失败，请确认文件是逗号分隔的 CSV；XLSX 请使用系统导出的模板")
	}
	if len(records) == 0 {
		return nil, errCSV("文件为空，请使用系统提供的模板")
	}
	// 逐行裁掉尾随空列（表格软件常见的多余逗号）。
	for i := range records {
		records[i] = trimTrailingEmpty(records[i])
	}
	return records, nil
}

// decodeCSVBytes 把上传的字节解码成字符串：
// 剥离 UTF-8 BOM；若内容不是合法 UTF-8，则按 GB18030 解码（兼容 GBK）。
// 检测顺序很重要——UTF-8 是 GB18030 的子集语义，先判 UTF-8 才不会误伤。
func decodeCSVBytes(raw []byte) string {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM
	if utf8.Valid(raw) {
		return string(raw)
	}
	// 不是合法 UTF-8 → 按 GB18030 解（覆盖 GBK/GB2312，WPS 另存 CSV 的默认编码）。
	if dec := simplifiedchinese.GB18030.NewDecoder(); dec != nil {
		if out, err := dec.Bytes(raw); err == nil {
			return strings.TrimPrefix(string(out), "\ufeff")
		}
	}
	return string(raw)
}

// trimTrailingEmpty 去掉记录尾部的空字段（只裁尾部，中间的空列保留——
// 中间的列有语义，尾部空列是表格软件加出来的噪音）。
func trimTrailingEmpty(rec []string) []string {
	end := len(rec)
	for end > 0 && strings.TrimSpace(rec[end-1]) == "" {
		end--
	}
	return rec[:end]
}

func importCSV(db *gorm.DB, c *gin.Context, r io.Reader) (*importResult, error) {
	_, defElec, defGas := defaultPrices(db)

	// 统一走 readImportRecords：CSV 处理 BOM、GBK/GB18030 与尾随空列；
	// xlsx 读取 inline/shared 字符串，月份文本不会被表格软件转成日期。
	records, err := readImportRecords(r)
	if err != nil {
		return nil, err
	}
	// 按表头名识别列：列顺序随意，多出的列忽略，只要求「房号」这一列必须在
	// （其余列缺失按空值处理，月份留空即当月）。这样系统导出的文件可以直接导回，
	// 手工整理的表只要表头对得上也能导入。
	records, err = mapImportRecords(records, billColumns, []string{"房号"})
	if err != nil {
		return nil, err
	}
	if !matchHeader(records[0]) {
		return nil, errCSV("表头与模板不一致，请下载最新模板后重试")
	}

	result := &importResult{Errors: []importRowError{}}
	thisMonth := time.Now().Format("2006-01")

	for i, rec := range records[1:] {
		lineNo := i + 2 // Excel 行号（含表头）
		if isBlankRow(rec) {
			continue
		}
		created, reason := importRow(db, c, rec, thisMonth, defElec, defGas)
		switch {
		case reason != "":
			result.Failed++
			if len(result.Errors) < 50 {
				result.Errors = append(result.Errors, importRowError{Line: lineNo, Reason: reason})
			}
		case created:
			result.Created++
		default:
			result.Updated++
		}
	}
	return result, nil
}

// normalizeImportPeriod 把表格里常见的月份写法统一成 YYYY-MM。
// 空值沿用调用方给的当前月；非法值返回 false，由调用方把原值和行号回报给用户。
func normalizeImportPeriod(raw, defaultPeriod string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return defaultPeriod, isValidPeriod(defaultPeriod)
	}
	for _, layout := range []string{"2006-01", "2006/01", "2006-1", "2006-01-02", "2006/1/2"} {
		if t, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return t.Format("2006-01"), true
		}
	}
	if t, ok := parseExcelDateSerial(value); ok {
		return t.Format("2006-01"), true
	}
	return "", false
}

// parseExcelDateSerial 解析 Excel 1900 日期系统的序列号（可带小数时间部分）。
// 序列 60 是 Excel 为兼容 Lotus 而保留的虚构 1900-02-29，现代日期统一按
// 1899-12-30 起算；60 以前按 1899-12-31 起算。
func parseExcelDateSerial(value string) (time.Time, bool) {
	if value == "" {
		return time.Time{}, false
	}
	hasDot := false
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9':
		case r == '.' && !hasDot:
			hasDot = true
		default:
			return time.Time{}, false
		}
	}
	serial, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(serial) || math.IsInf(serial, 0) || serial < 1 || serial > 2958465 {
		return time.Time{}, false
	}
	days := int64(math.Floor(serial))
	base := time.Date(1899, time.December, 31, 0, 0, 0, 0, time.UTC)
	if days >= 60 {
		base = time.Date(1899, time.December, 30, 0, 0, 0, 0, time.UTC)
	}
	return base.AddDate(0, 0, int(days)), true
}

// parseBillImportNumber 解析账单 CSV/XLSX 的数字单元格。空值与显式 0 必须分开：
// 空值表示“未提供”，由调用方按新建/缺省/保留原收款等语义处理；显式 0 是有效输入。
// 有限性、非负与合理上限统一复用 validateBillRequestAmounts，避免导入与手工
// 编辑账单出现两套校验口径。
func parseBillImportNumber(name, raw string) (float64, bool, string) {
	if raw == "" {
		return 0, false, ""
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, true, name + "不是有效数字：" + raw
	}
	return v, true, ""
}

// importRow 处理单行；返回 (是否新建账单, 错误原因)。房源、账单、明细、收款
// 调整流水与租户创建都在同一立即事务内，任一错误都会整行回滚。
func importRow(db *gorm.DB, c *gin.Context, rec []string, thisMonth string, defElec, defGas float64) (bool, string) {
	get := func(i int) string {
		if i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}

	// 金额/读数与月份先在任何写库前解析并校验（与「导入预览」共用 parseBillImportRow，
	// 保证预览判定与真正落库是同一套规则）。非法行不会留下自动新建的房源，
	// 也不会让 NaN/Inf、负数或超大值进入 recalc/Save。
	parsed, errs := parseBillImportRow(rec, thisMonth)
	if len(errs) > 0 {
		return false, errs[0]
	}
	values, provided := parsed.Values, parsed.Provided
	roomNo, period, tenantName := parsed.RoomNo, parsed.Period, parsed.TenantName
	csvWaterMode, csvPayCycle := parsed.WaterMode, parsed.PayCycle

	// 写入目标台账：账单导入整体落在一个台账内（URL 上的 ?ledger_id）。
	writeLedger, ok := writeLedgerID(c)
	if !ok {
		return false, "请指定要操作的台账（ledger_id）"
	}
	created := false
	err := withImmediateTx(db, func(tx *gorm.DB) error {
		// 房间不存在则按行内数据建档。匹配按房号取本次导入台账内最早登记的一间。
		var room Room
		rq := tx.Where("room_no = ?", roomNo)
		if ledgerColumnReady(tx, "rooms") {
			rq = rq.Where("org_id = ?", writeLedger)
		}
		err := rq.Order("id ASC").First(&room).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			room = Room{
				UserID:               currentUserID(c),
				LedgerID:             writeLedger,
				RoomNo:               roomNo,
				DefaultRent:          values[3],
				DefaultSanitationFee: values[13],
				DefaultManagementFee: values[14],
				ElecPrice:            values[11],
				GasPrice:             values[12],
				InitialWater:         values[4],
				InitialElec:          values[6],
				InitialGas:           values[8],
			}
			if err := tx.Create(&room).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}

		cfg := effectiveRoomBilling(tx, &room)

		var bill Bill
		bq := tx.Where("room_id = ? AND period = ?", room.ID, period)
		if ledgerColumnReady(tx, "bills") {
			bq = bq.Where("org_id = ?", writeLedger)
		}
		err = bq.First(&bill).Error
		isNew := errors.Is(err, gorm.ErrRecordNotFound)
		if err != nil && !isNew {
			return err
		}
		if isNew {
			bill = Bill{
				UserID: currentUserID(c), LedgerID: writeLedger, RoomID: room.ID,
				Period: period, RoomNo: room.RoomNo,
				WaterMode: csvWaterMode, BillingAnchorDay: cfg.AnchorDay, CycleBilling: cfg.CycleBilling,
			}
			if bill.WaterMode == "" {
				bill.WaterMode = cfg.WaterMode
			}
			bill.PayCycle = csvPayCycle
			if bill.PayCycle == "" {
				bill.PayCycle = cfg.PayCycle
			}
			// CSV 没有覆盖区间列，新单按房间锚点与缴费周期补齐，再参与冲突校验。
			bill.CoverageStart, bill.CoverageEnd = defaultBillCoverage(tx, &room, &bill, period)
		} else {
			// 已转移来源单/自定义订单是止收实体，CSV 不得绕过专用入口修改。
			if err := ensureBillWritableTx(tx, &bill, "编辑"); err != nil {
				return err
			}
			if csvWaterMode != "" {
				bill.WaterMode = csvWaterMode
			} else if bill.WaterMode == "" {
				bill.WaterMode = waterModeMeter
			}
			if csvPayCycle != "" {
				bill.PayCycle = csvPayCycle
			}
		}

		// 单价缺省：租户在该方式下的设置 → 全局默认价。显式 0 表示免费，
		// 不能再被当成缺省值回退到默认价。
		waterPrice := values[10]
		if !provided[10] {
			waterPrice = waterAmountForMode(tx, &room, bill.WaterMode)
		}
		elecPrice := values[11]
		if !provided[11] {
			elecPrice = defaultOr(&room, 1, defElec)
		}
		gasPrice := values[12]
		if !provided[12] {
			gasPrice = defaultOr(&room, 2, defGas)
		}

		bill.TenantName = tenantName
		bill.Rent = values[3]
		bill.WaterLast, bill.WaterNow = values[4], values[5]
		bill.ElecLast, bill.ElecNow = values[6], values[7]
		bill.GasLast, bill.GasNow = values[8], values[9]
		bill.WaterPrice, bill.ElecPrice, bill.GasPrice = waterPrice, elecPrice, gasPrice
		bill.SanitationFee = values[13]
		bill.ManagementFee = values[14]
		// 已有账单的已收金额留空表示“不改”，不能把原收款冲成 0；
		// 新建账单留空仍等于未收款，显式 0 才表示清零。
		paidAmountSet := provided[15]
		if isNew || paidAmountSet {
			bill.PaidAmount = round2(values[15])
		}
		bill.Remark = get(16)
		// 刻意不写 DisabledFees：CSV 导入是用户手里的明确账目，以文件为准。
		bill.recalc()
		if (isNew || paidAmountSet) && bill.PaidAmount > feeTolerance && bill.PaidAt == nil {
			now := time.Now()
			bill.PaidAt = &now
		}

		if isNew {
			if err := validateBillCreationConflict(tx, &bill, 0, true); err != nil {
				return err
			}
			if err := tx.Create(&bill).Error; err != nil {
				return err
			}
			bill.ReceiptNo = receiptNo(bill.Period, bill.RoomNo, bill.ID)
			if err := tx.Model(&bill).UpdateColumn("receipt_no", bill.ReceiptNo).Error; err != nil {
				return err
			}
			if err := syncBillItems(tx, &bill, nil); err != nil {
				return err
			}
		} else {
			if err := tx.Save(&bill).Error; err != nil {
				return err
			}
			// 覆盖已有账单后必须重建明细，避免单据仍是旧金额。
			if err := syncBillItemsOnUpdate(tx, &bill); err != nil {
				return err
			}
		}

		// 导入的已收金额必须与收款流水一致；差额补记为调整流水，老流水不改写。
		// 未提供已收金额时完全不触碰流水，避免空单元格生成负向调整。
		if isNew || paidAmountSet {
			if err := syncBillPaidAmountTx(tx, &bill, bill.PaidAmount, currentUserID(c), "CSV 导入已收金额调整"); err != nil {
				return err
			}
		}

		// 导入带租户名且房内无同名在租租户时，补登一名在租租户。
		if tenantName != "" && !isActiveTenant(tx, room.ID, tenantName, writeLedger) {
			tenant := Tenant{
				UserID: currentUserID(c), LedgerID: writeLedger, RoomID: room.ID,
				Name: tenantName, Active: true,
				WaterMode: csvWaterMode, PayCycle: csvPayCycle,
				PayDay: tenantFollowGlobal, RemindDays: tenantFollowGlobal,
			}
			if csvWaterMode == waterModeMonthly {
				tenant.WaterMonthlyFee = values[10]
			} else if csvWaterMode == waterModeMeter {
				tenant.WaterPrice = values[10]
			}
			if err := tx.Create(&tenant).Error; err != nil {
				return err
			}
		}
		created = isNew
		return nil
	})
	if err != nil {
		if isBillWriteError(err) || isBillConflict(err) {
			return false, err.Error()
		}
		return false, "处理账单失败：" + err.Error()
	}
	return created, ""
}

// defaultOr 单价缺省：房源覆盖价（电/燃气）→ 导入时的全局默认价。
// 水费单价已随计费设置搬到租户上，单独由 waterAmountForMode 解析。
func defaultOr(room *Room, which int, def float64) float64 {
	switch which {
	case 1:
		if room.ElecPrice > 0 {
			return room.ElecPrice
		}
	case 2:
		if room.GasPrice > 0 {
			return room.GasPrice
		}
	}
	return def
}

// isActiveTenant 该房是否已有同名在租租户；限定台账，避免别台账的同名租户
// 让本次导入「以为已经登记过」而漏建。
func isActiveTenant(db *gorm.DB, roomID uint, name string, ledgerID uint) bool {
	var n int64
	q := db.Model(&Tenant{}).Where("room_id = ? AND active = ? AND name = ?", roomID, true, name)
	if ledgerColumnReady(db, "tenants") {
		q = q.Where("org_id = ?", ledgerID)
	}
	q.Count(&n)
	return n > 0
}

// matchHeader 校验表头：前 17 列必须与模板一致；第 18 列"水费模式"、
// 第 19 列"缴费周期"是后加的，旧模板（17 列/18 列）仍然接受。
// 新文件可以止步于任一历史版本的列数，但出现过的列名必须逐一相符，
// 且不接受未知的多余列（避免错位文件被误读）。
func matchHeader(header []string) bool {
	if len(header) < len(legacyBillColumns) || len(header) > len(billColumns) {
		return false
	}
	for i, col := range legacyBillColumns {
		if strings.TrimSpace(header[i]) != col {
			return false
		}
	}
	for i := len(legacyBillColumns); i < len(header); i++ {
		if strings.TrimSpace(header[i]) != billColumns[i] {
			return false
		}
	}
	return true
}

func isBlankRow(rec []string) bool {
	for _, v := range rec {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

func errCSV(msg string) error {
	return &csvError{msg}
}

type csvError struct{ msg string }

func (e *csvError) Error() string { return e.msg }

// formatPrice 金额/读数输出：整数省略小数位，最多两位小数。
func formatPrice(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if i := strings.Index(s, "."); i >= 0 && len(s)-i-1 > 2 {
		s = strconv.FormatFloat(v, 'f', 2, 64)
	}
	return s
}

// formatArea 建筑面积输出：0（未填）导出空单元格而不是 "0"——回导时空值走
// "留空保留原值"合并，与表单里 0=未填 的语义保持一致。
func formatArea(v float64) string {
	if v <= 0 {
		return ""
	}
	return businessConfigExportNumber(v, formatPrice(v))
}

// ---------------------------------------------------------------------------
// 房源导入
// ---------------------------------------------------------------------------

// roomColumns 是房源导入模板的 17 列表头，与房源编辑表单字段一一对应。
// 计费与缴费设置（水费模式/单价/包月、缴费周期/缴费日/提醒天数）自 v0.2.3
// 起挂在租户上，不在房源导入范围内，模板刻意不含这些列。
// 末尾的"定位地址/面积(㎡)/房源类型"均只追加在末尾、不动既有列的顺序与名称，
// 用户手里的旧 14/16 列文件仍可导入（缺列按留空处理，见 roomHeaderSlots）。
var roomColumns = [...]string{
	"房号", "小区", "楼栋", "单元", "楼层",
	"默认租金", "默认卫生费", "默认管理费",
	"电费单价", "燃气单价",
	"水表底数", "电表底数", "燃气表底数", "备注",
	"定位地址", "面积(㎡)",
	roomTypeColumnName,
	// 2026-12-24 粉丝反馈：房源导入模板没有水费单价。追加在末尾，写入房源级
	// 水费单价覆盖（按吨口径），不影响旧 14/16/17 列表头按名识别。
	"水费单价",
}

// handleRoomTemplate 下载房源导入模板：表头 + 2 行示例。
func handleRoomTemplate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		rows := [][]string{roomColumns[:]}
		rows = append(rows,
			[]string{"101", "阳光小区", "1栋", "1单元", "3", "1500", "10", "30", "1.2", "3.5", "100", "800", "50", "示例行，可删除", "XX路XX号门口便利店旁", "68", roomHouseTypeEstate, "5"},
			[]string{"102", "", "", "", "", "1200", "", "", "", "", "", "", "", "", "", "", roomHouseTypeRural, ""},
		)
		writeCSV(c, utils.ExportFilename("租房管理-房源导入模板", "csv"), rows)
	}
}

// roomSlots 把房源字段的语义槽位（下标与 roomColumns 一致）映射到 CSV 列
// 下标，用于兼容旧/新导入模板与旧/新房源导出（导出 → 修改 → 回导）。
// 导出文件多出的 6 列计费/缴费设置不参与映射，值一律忽略——它们是租户级
// 设置的当前生效值，房源表已不再存储（v0.2.3 迁移搬走）。槽位为 -1 表示
// 该字段在这份表头里没有对应列，读取时按留空处理。
type roomSlots [len(roomColumns)]int

// 新增列只追加在两种表头的末尾，既有列的顺序与名称一律不动。
const (
	legacyRoomColumns        = 14 // 旧导入模板 14 列（尚无定位地址/面积/房源类型）
	legacyExportColumns      = 20 // 旧房源导出 20 列（尚无定位地址/面积/房源类型）
	roomTypeColumnName       = "房源类型"
	legacyRoomTypeColumnName = "房源形态"
)

func roomColumnNameMatches(index int, value string) bool {
	value = strings.TrimSpace(value)
	if value == roomColumns[index] {
		return true
	}
	return index == len(roomColumns)-1 && value == legacyRoomTypeColumnName
}

func roomHeaderSlots(header []string) (roomSlots, bool) {
	var slots roomSlots
	for i := range slots {
		slots[i] = -1
	}
	switch len(header) {
	case legacyRoomColumns, legacyRoomColumns + 2, len(roomColumns):
		// 导入模板：逐列同名同序；旧 14/16 列文件缺少的末尾字段保持 -1。
		for i := range header {
			if !roomColumnNameMatches(i, header[i]) {
				return slots, false
			}
			slots[i] = i
		}
	case legacyExportColumns, legacyExportColumns + 2, len(roomExportColumns):
		// 导出表头：前 14 个房源字段列中间插了 3 列水费设置，按下标跳过。
		exportFieldCols := [legacyRoomColumns]int{0, 1, 2, 3, 4, 5, 6, 7, 11, 12, 13, 14, 15, 16}
		for i, col := range exportFieldCols {
			if strings.TrimSpace(header[col]) != roomExportColumns[col] {
				return slots, false
			}
			slots[i] = col
		}
		// 22/23 列导出：末尾依次是定位地址/面积/房源类型；旧 20 列导出没有。
		if len(header) >= legacyExportColumns+2 {
			for j, col := range []int{legacyExportColumns, legacyExportColumns + 1} {
				name := roomColumns[legacyRoomColumns+j]
				if strings.TrimSpace(header[col]) != name {
					return slots, false
				}
				slots[legacyRoomColumns+j] = col
			}
			if len(header) == len(roomExportColumns) {
				col := legacyExportColumns + 2
				if !roomColumnNameMatches(len(roomColumns)-1, header[col]) {
					return slots, false
				}
				slots[len(roomColumns)-1] = col
			}
		}
	default:
		return slots, false
	}
	return slots, true
}

// handleRoomsImport 导入房源 CSV（模板格式，也接受房源导出文件回导）。
// 逐行处理：错误行跳过并记录，不影响其他行。
func handleRoomsImport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		fileHeader, err := c.FormFile("file")
		if err != nil {
			response.ErrorBadRequest(c, "请选择要导入的 CSV 文件")
			return
		}
		if fileHeader.Size > maxImportBytes {
			response.ErrorBadRequest(c, "导入文件不能超过 2MB")
			return
		}
		// 2026-12-11 用户反馈：租户导出现在是 xlsx，导入却只收 csv，导出转存后又导入失败。
		// 这里同时接受 .csv 与 .xlsx；其它扩展名给出明确支持的格式。
		lowerName := strings.ToLower(fileHeader.Filename)
		if !strings.HasSuffix(lowerName, ".csv") && !strings.HasSuffix(lowerName, ".xlsx") {
			response.ErrorBadRequest(c, "只支持 .xlsx 或 .csv 文件；Excel 里请另存为「Excel 工作簿(.xlsx)」或「CSV UTF-8」后再导入")
			return
		}

		f, err := fileHeader.Open()
		if err != nil {
			response.ErrorBadRequest(c, "读取上传文件失败")
			return
		}
		defer f.Close()

		result, err := importRoomsCSV(db, c, f)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		response.Success(c, result)
	}
}

func importRoomsCSV(db *gorm.DB, c *gin.Context, r io.Reader) (*importResult, error) {
	// 与账单导入同口径：统一走 readCSVRecords（BOM / GBK 编码 / 尾随空列容错）。
	records, err := readCSVRecords(r)
	if err != nil {
		return nil, err
	}
	// 按表头名识别列（2026-12-12 与账单/租客导入同口径）：列顺序随意、
	// 多出的列（导出带的「水费模式/缴费周期/定位地址」等）忽略；只有缺「房号」才报错。
	records, err = mapImportRecords(records, roomColumns[:], []string{"房号"})
	if err != nil {
		return nil, err
	}
	// 重排后列序与模板一致，槽位就是恒等映射。
	var slots roomSlots
	for i := range slots {
		slots[i] = i
	}

	result := &importResult{Errors: []importRowError{}}
	// 文件内 (小区, 房号) 去重：同键后出现的行报错跳过，避免两行数据
	// 互相覆盖的歧义（键值大小写与空白已按行内 trim 处理）。
	seen := map[string]int{}

	for i, rec := range records[1:] {
		lineNo := i + 2 // Excel 行号（含表头）
		if isBlankRow(rec) {
			continue
		}
		created, reason := importRoomRow(db, c, rec, slots, seen, lineNo)
		switch {
		case reason != "":
			result.Failed++
			if len(result.Errors) < 50 {
				result.Errors = append(result.Errors, importRowError{Line: lineNo, Reason: reason})
			}
		case created:
			result.Created++
		default:
			result.Updated++
		}
	}
	return result, nil
}

// importRoomRow 处理单行；返回 (是否新建房源, 错误原因)。
//
// 唯一键是 (小区, 房号)——与房源表唯一索引一致，不同小区允许同房号：
//   - 文件内同键重复：第二次出现报错（seen 记录首次出现行号）；
//   - 库内已存在：按"非空覆盖、空值保留"合并更新（重复导入同一文件是
//     幂等的，只改填了值的列，不会清掉未填的旧数据），计"更新"；
//   - 库内不存在：新建，计"新建"。
//
// 数字列非空时必须能解析为非负数，否则整行报错——房源导入不做账单导入
// 那样的"解析失败按 0"兜底，避免脏数据静默落库。
func importRoomRow(db *gorm.DB, c *gin.Context, rec []string, slots roomSlots, seen map[string]int, lineNo int) (bool, string) {
	get := func(slot int) string {
		col := slots[slot]
		if col >= 0 && col < len(rec) {
			return strings.TrimSpace(rec[col])
		}
		return ""
	}

	roomNo := get(0)
	if roomNo == "" {
		return false, "房号不能为空"
	}
	community := get(1)
	// issue #7：唯一键含楼栋/单元，同小区不同楼同房号可共存。
	building := get(2)
	unit := get(3)
	floor := get(4)
	houseType := get(16)
	if houseType != "" && houseType != roomHouseTypeEstate && houseType != roomHouseTypeRural {
		return false, "房源类型必须为 estate 或 rural"
	}
	// v0.6.0：房源导入整体落在一个台账内，查重与新建都以它为界。
	writeLedger, okLedger := writeLedgerID(c)
	if !okLedger {
		return false, "请指定要操作的台账（ledger_id）"
	}
	key := community + "\x00" + building + "\x00" + unit + "\x00" + roomNo
	if first, dup := seen[key]; dup {
		return false, fmt.Sprintf("小区+房号与第 %d 行重复", first)
	}
	seen[key] = lineNo

	// 数字列：默认租金/卫生费/管理费、电/燃气单价、水/电/燃气表底数。
	numNames := [8]string{"默认租金", "默认卫生费", "默认管理费", "电费单价", "燃气单价", "水表底数", "电表底数", "燃气表底数"}
	var nums [8]float64
	var setNums [8]bool
	for j, name := range numNames {
		v, set, msg := parseRoomNumber(name, get(5+j))
		if msg != "" {
			return false, msg
		}
		nums[j], setNums[j] = v, set
	}

	var room Room
	// 定位已有房源做「合并更新」：
	//   - 行里给了楼栋或单元 → 按 小区+楼栋+单元+房号 精确匹配（issue #7：同小区不同楼可共存）；
	//   - 楼栋、单元都留空 → 按 小区+房号 匹配：唯一匹配则合并（保持旧「留空覆盖、空值保留」习惯），
	//     匹配到多间则要求填楼栋/单元区分，避免误改。
	ident := db.Where("community = ? AND room_no = ?", community, roomNo)
	if ledgerColumnReady(db, "rooms") {
		// v0.6.0：唯一键按台账，查重也按台账——别台账有同键房源不参与合并更新。
		ident = ident.Where("org_id = ?", writeLedger)
	}
	var err error
	if building != "" || unit != "" {
		err = ident.Where("building = ? AND unit = ?", building, unit).First(&room).Error
	} else {
		var matched []Room
		ident.Limit(2).Find(&matched)
		switch len(matched) {
		case 1:
			room, err = matched[0], nil
		case 0:
			err = gorm.ErrRecordNotFound
		default:
			return false, "小区+房号匹配到多间房源，请填写楼栋/单元区分"
		}
	}
	isNew := err != nil
	if isNew {
		// UserID 是「录入人」戳（谁导入的房源），只作溯源；归属看 LedgerID。
		room = Room{UserID: currentUserID(c), LedgerID: writeLedger, Community: community, RoomNo: roomNo}
		room.HouseType = roomHouseTypeEstate
		if houseType != "" {
			room.HouseType = houseType
		}
	} else if houseType != "" {
		room.HouseType = houseType
	}

	// 文本列与数字列都按"非空覆盖"合并；新建时字段本就是零值，等价于全量写入。
	if v := building; v != "" {
		room.Building = v
	}
	if v := unit; v != "" {
		room.Unit = v
	}
	if v := floor; v != "" {
		room.Floor = v
	}
	room.DefaultRent = mergeRoomNumber(room.DefaultRent, nums[0], setNums[0], isNew)
	room.DefaultSanitationFee = mergeRoomNumber(room.DefaultSanitationFee, nums[1], setNums[1], isNew)
	room.DefaultManagementFee = mergeRoomNumber(room.DefaultManagementFee, nums[2], setNums[2], isNew)
	room.ElecPrice = mergeRoomNumber(room.ElecPrice, nums[3], setNums[3], isNew)
	room.GasPrice = mergeRoomNumber(room.GasPrice, nums[4], setNums[4], isNew)
	room.InitialWater = mergeRoomNumber(room.InitialWater, nums[5], setNums[5], isNew)
	room.InitialElec = mergeRoomNumber(room.InitialElec, nums[6], setNums[6], isNew)
	room.InitialGas = mergeRoomNumber(room.InitialGas, nums[7], setNums[7], isNew)
	if waterPrice, waterSet, waterMsg := parseRoomNumber("水费单价", get(17)); waterMsg != "" {
		return false, waterMsg
	} else if waterSet {
		v := round2(waterPrice)
		room.WaterPriceOverride = &v
	}
	if v := get(13); v != "" {
		room.Notes = v
	}
	// 定位地址与面积(㎡)（2026-10-20 房东需求新增的两列）：旧表头缺列时槽位是 -1、
	// get 返回空串，等价于"留空不覆盖"，与其余列的合并规则一致。
	// 地址超长与面积非法都整行报错（与表单校验同口径，不让脏数据静默落库）。
	if v := get(14); v != "" {
		if len([]rune(v)) > 200 {
			return false, "定位地址不能超过 200 字"
		}
		room.Address = v
	}
	area, setArea, areaMsg := parseRoomNumber("面积(㎡)", get(15))
	if areaMsg != "" {
		return false, areaMsg
	}
	if setArea && area > maxRoomAreaSize {
		return false, "面积(㎡)不能超过 100000"
	}
	room.AreaSize = mergeRoomNumber(room.AreaSize, area, setArea, isNew)
	// 房源上的水费/缴费字段是 0.2.2 及以前的遗留列，此处刻意不动
	//（与 applyRoomRequest 同规则）：编辑房源不会覆盖或清掉老数据。

	if isNew {
		if err := db.Create(&room).Error; err != nil {
			if isDuplicateKey(err) {
				return false, "该小区下房号已存在"
			}
			return false, "创建房源失败"
		}
	} else {
		if err := db.Save(&room).Error; err != nil {
			return false, "更新房源失败"
		}
	}
	return isNew, ""
}

// parseRoomNumber 解析房源 CSV 的数字单元格：空单元格返回 set=false；
// 非数字或负数返回具体原因，由调用方整行报错。
func parseRoomNumber(name, raw string) (float64, bool, string) {
	if raw == "" {
		return 0, false, ""
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false, name + "不是有效数字：" + raw
	}
	if v < 0 {
		return 0, false, name + "不能为负数"
	}
	if v > 1_000_000_000 {
		return 0, false, name + "超过允许上限"
	}
	return v, true, ""
}

// mergeRoomNumber 更新合并规则：单元格填了值才覆盖，空值保留库内原值；
// 新建行一律写入（未填即零值）。
func mergeRoomNumber(old, v float64, set, isNew bool) float64 {
	if isNew || set {
		return v
	}
	return old
}

// ---------------------------------------------------------------------------
// 租客导入
// ---------------------------------------------------------------------------

// tenantColumnSpec 是租户导入模板 / 导出表头 / 列表列共用的字段清单。
// 同一个字段在三处必须用同一个名字：用户反馈「一边是小区一边是房源」，
// 表头对不上、导入也无法按名字认出是哪一列。Key 给列表列用（camel_case），
// Label 给导入模板与导出表头用（中文，逐字一致）。
type tenantColumnSpec struct {
	Key   string
	Label string
}

// tenantColumnSpecs 的顺序 = 导入模板与导出表的列顺序。
// 前 15 列（小区…备注）保持历史模板的顺序，老文件/老模板仍能按表头识别；
// 其余列依次追加在后面（在租状态/出生日期/年龄/性别 延续旧导出追加列的位置）。
var tenantColumnSpecs = []tenantColumnSpec{
	{"community", "小区"}, {"room", "房号"}, {"name", "姓名"}, {"phone", "电话"},
	{"id_card", "身份证号"}, {"move_in_date", "入住日期"}, {"lease_end_date", "租约到期日"},
	{"deposit", "押金"}, {"water_mode", "水费模式"}, {"water_price", "水费单价"},
	{"water_monthly_fee", "水费包月金额"}, {"pay_cycle", "缴费周期"}, {"pay_day", "缴费日"},
	{"remind_days", "提前提醒天数"}, {"notes", "备注"},
	// 以下为追加列：身份/联系/租期/押金/表底等「全部租住信息」。
	{"active", "在租状态"}, {"birthday", "出生日期"}, {"age", "年龄"}, {"gender", "性别"},
	{"building", "楼栋"}, {"unit", "单元"}, {"floor", "楼层"},
	{"address", "身份证住址"}, {"emergency_contact", "紧急联系人"}, {"emergency_phone", "紧急联系电话"},
	{"tags", "标签"}, {"move_out_date", "退租日期"}, {"deposit_items", "押金明细"},
	{"init_water", "入住水表"}, {"init_elec", "入住电表"}, {"init_gas", "入住燃气表"},
	{"billing_anchor_day", "出账日锚点"}, {"cycle_billing", "整单按周期出账"},
	{"excluded_fees", "不参与计费项目"},
	// 2026-12-24 粉丝反馈：批量导入只有押金、没有房租，新租户按房源默认租金
	// 自动算成「系统价」，和实际谈好的房租不一致。追加「租金」列写入租户的
	// 租金覆盖值；留空仍跟随房源默认租金。
	{"rent", "租金"},
}

// tenantColumns 是租客导入模板 / 导出表的统一表头（由 tenantColumnSpecs 生成，
// 避免清单/标签两处各写一份再次漂移）。
var tenantColumns = func() []string {
	cols := make([]string, len(tenantColumnSpecs))
	for i, s := range tenantColumnSpecs {
		cols[i] = s.Label
	}
	return cols
}()

// tenantColumnKeyByLabel 表头中文名 → 列表列 key（导出逐列取值时按它转换）。
var tenantColumnKeyByLabel = func() map[string]string {
	m := make(map[string]string, len(tenantColumnSpecs))
	for _, s := range tenantColumnSpecs {
		m[s.Label] = s.Key
	}
	return m
}()

// tenantColumnIndexByLabel 中文表头 → 在 tenantColumns 里的下标（导入解析按表头取值）。
var tenantColumnIndexByLabel = func() map[string]int {
	m := make(map[string]int, len(tenantColumnSpecs))
	for i, s := range tenantColumnSpecs {
		m[s.Label] = i
	}
	return m
}()

// tenantColumnIndexOf 按中文表头取列下标（-1=不存在）。
func tenantColumnIndexOf(label string) int {
	for i, c := range tenantColumns {
		if c == label {
			return i
		}
	}
	return -1
}

// tenantTemplateRow 按表头列序拼一行模板示例：values 的键是中文列名，没给的列留空。
func tenantTemplateRow(values map[string]string) []string {
	row := make([]string, len(tenantColumns))
	for i, col := range tenantColumns {
		row[i] = values[col]
	}
	return row
}

// handleTenantTemplate 下载租客导入模板：表头 + 2 行示例。
func handleTenantTemplate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		rows := [][]string{tenantColumns[:]}
		rows = append(rows, tenantTemplateRow(map[string]string{
			"小区": "阳光小区", "房号": "101", "姓名": "张三", "电话": "13800000001",
			"身份证号": "110101199001011234", "入住日期": "2026-01-01", "租约到期日": "2026-12-31",
			"押金": "3000", "租金": "1200", "水费模式": "按吨", "水费单价": "5", "缴费周期": "月付",
			"缴费日": "5", "提前提醒天数": "3", "备注": "示例行，可删除",
			"楼栋": "1栋", "单元": "1单元", "楼层": "3", "身份证住址": "示例：XX省XX市XX区XX路1号",
			"紧急联系人": "李四", "紧急联系电话": "13800000002", "标签": "长租",
			"入住水表": "100", "入住电表": "3500", "入住燃气表": "210",
			"出账日锚点": "1", "整单按周期出账": "否",
		}), tenantTemplateRow(map[string]string{
			"小区": "阳光小区", "房号": "102", "姓名": "李四",
		}))
		// 导出是 xlsx，模板与导入也统一走 xlsx（2026-12-11 用户反馈）；显式 ?format=csv 才给 csv。
		if strings.EqualFold(c.Query("format"), "csv") {
			writeCSV(c, utils.ExportFilename("租房管理-租户导入模板", "csv"), rows)
			return
		}
		writeXLSX(c, utils.ExportFilename("租房管理-租户导入模板", "xlsx"), rows)
	}
}

// describeTenantHeaderMismatch 比对表头与模板，返回可读的具体差异（空串表示一致）。
// 用户反馈「导入失败，请检查文件格式」太笼统，这里逐列指出：第几列应该是什么、实际是什么。
func describeTenantHeaderMismatch(header []string) string {
	cleaned := make([]string, len(header))
	for i, h := range header {
		cleaned[i] = strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))
	}
	// 去掉整列为空的多余尾列（Excel 常带空列）。
	for len(cleaned) > 0 && cleaned[len(cleaned)-1] == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	if len(cleaned) == len(tenantColumns) {
		diff := make([]string, 0, 4)
		for i, want := range tenantColumns {
			if cleaned[i] != want {
				diff = append(diff, fmt.Sprintf("第 %d 列应为「%s」，实际是「%s」", i+1, want, cleaned[i]))
			}
		}
		if len(diff) == 0 {
			return ""
		}
		if len(diff) > 3 {
			diff = append(diff[:3], fmt.Sprintf("等 %d 处", len(diff)))
		}
		return "表头与模板不一致：" + strings.Join(diff, "；") + "。请下载最新模板后按列名与顺序填写"
	}
	// 名称能对上但列数不同：指出缺哪几列、多哪几列。
	present := make(map[string]bool, len(cleaned))
	for _, h := range cleaned {
		present[h] = true
	}
	missing := make([]string, 0, len(tenantColumns))
	for _, want := range tenantColumns {
		if !present[want] {
			missing = append(missing, want)
		}
	}
	known := make(map[string]bool, len(tenantColumns))
	for _, want := range tenantColumns {
		known[want] = true
	}
	extra := make([]string, 0, len(cleaned))
	for _, h := range cleaned {
		if h != "" && !known[h] {
			extra = append(extra, h)
		}
	}
	parts := []string{fmt.Sprintf("需要 %d 列，实际 %d 列", len(tenantColumns), len(cleaned))}
	// 共有范围内逐列比对，指出顺序错位（用户最常犯的是把列调了顺序）。
	positional := make([]string, 0, 4)
	limit := len(cleaned)
	if len(tenantColumns) < limit {
		limit = len(tenantColumns)
	}
	for i := 0; i < limit && len(positional) < 3; i++ {
		if cleaned[i] != tenantColumns[i] {
			positional = append(positional, fmt.Sprintf("第 %d 列应为「%s」，实际是「%s」", i+1, tenantColumns[i], cleaned[i]))
		}
	}
	if len(positional) > 0 {
		parts = append(parts, strings.Join(positional, "；"))
	}
	if len(missing) > 0 {
		parts = append(parts, "缺少列："+strings.Join(missing, "、"))
	}
	if len(extra) > 0 {
		if len(extra) > 5 {
			extra = append(extra[:5], "…")
		}
		parts = append(parts, "多出列："+strings.Join(extra, "、"))
	}
	return "表头与模板不一致：" + strings.Join(parts, "；") + "。请下载最新模板后填写（列名与顺序需与模板一致）"
}

// handleTenantsImport 导入租客 CSV（模板格式）。逐行处理：错误行跳过并记录，
// 不影响其他行。房源必须已存在（请先用房源导入建档），不自动建房。
func handleTenantsImport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		fileHeader, err := c.FormFile("file")
		if err != nil {
			response.ErrorBadRequest(c, "请选择要导入的 CSV 文件")
			return
		}
		if fileHeader.Size > maxImportBytes {
			response.ErrorBadRequest(c, "导入文件不能超过 2MB")
			return
		}
		// 2026-12-11 用户反馈：租户导出现在是 xlsx，导入却只收 csv，导出转存后再导入直接失败。
		// 这里同时接受 .csv 与 .xlsx；其它扩展名给出明确的支持格式。
		lowerName := strings.ToLower(fileHeader.Filename)
		if !strings.HasSuffix(lowerName, ".csv") && !strings.HasSuffix(lowerName, ".xlsx") {
			response.ErrorBadRequest(c, "只支持 .xlsx 或 .csv 文件；Excel 里请另存为「Excel 工作簿(.xlsx)」或「CSV UTF-8」后再导入")
			return
		}

		f, err := fileHeader.Open()
		if err != nil {
			response.ErrorBadRequest(c, "读取上传文件失败")
			return
		}
		defer f.Close()

		result, err := importTenantRecords(db, c, f, strings.HasSuffix(lowerName, ".xlsx"))
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		response.Success(c, result)
	}
}

func importTenantRecords(db *gorm.DB, c *gin.Context, r io.Reader, isXLSX bool) (*importResult, error) {
	var records [][]string
	var err error
	if isXLSX {
		records, err = readXLSXRecords(r)
	} else {
		// 与房源/账单导入同口径：统一走 readCSVRecords（BOM / GBK 编码 / 尾随空列容错）。
		records, err = readCSVRecords(r)
	}
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, errCSV("文件是空的：第一行需要是表头（请下载模板后填写）")
	}
	// 按表头名识别列（2026-12-11 用户要求）：列顺序随意、多出的列忽略，
	// 系统导出的租户表（15 列模板 + 末尾状态等追加列）可以直接导回。
	headerRow := records[0] // mapImportRecords 失败时会把 records 置空，先用原表头
	// 导出表带「状态」列：已退租的行不能当成新租户再建一遍（否则导回会凭空多出在租租户）。
	statusIdx := -1
	for i, h := range headerRow {
		n := normalizeHeaderCell(h)
		if n == "状态" || n == "租约状态" || n == "租户状态" || n == "在租状态" {
			statusIdx = i
			break
		}
	}
	rawRows := records
	records, err = mapImportRecords(records, tenantColumns[:], []string{"房号", "姓名"})
	if err != nil {
		return nil, errTenantHeaderHint(err, headerRow)
	}

	result := &importResult{Errors: []importRowError{}}
	// 去重键带上入住日期与在租/退租状态：同一间房里同名租户常有「已退租 + 在租」两条
	// 历史记录（导出表会同时带出），只按姓名判重会误报「与第 N 行重复」。
	seen := map[string]int{}

	for i, rec := range records[1:] {
		lineNo := i + 2 // Excel 行号（含表头）
		if isBlankRow(rec) {
			continue
		}
		// 已退租行：只去更新同名且已退租的档案，不去新建在租租户。
		inactiveRow := false
		if statusIdx >= 0 && i+1 < len(rawRows) && statusIdx < len(rawRows[i+1]) {
			st := strings.TrimSpace(rawRows[i+1][statusIdx])
			inactiveRow = strings.Contains(st, "退") || strings.Contains(st, "停")
		}
		seenKey := strings.Join([]string{strings.TrimSpace(rec[0]), strings.TrimSpace(rec[1]), strings.TrimSpace(rec[2]), strings.TrimSpace(rec[5]), fmt.Sprintf("%t", inactiveRow)}, "\x00")
		created, reason := importTenantRow(db, c, rec, seen, lineNo, inactiveRow, seenKey)
		switch {
		case reason != "":
			result.Failed++
			if len(result.Errors) < 50 {
				result.Errors = append(result.Errors, importRowError{Line: lineNo, Reason: reason})
			}
		case created:
			result.Created++
		default:
			result.Updated++
		}
	}
	return result, nil
}

// resolveImportRoom 在导入时按「小区 + 房号」定位房间；兼容系统导出表的「房源」列：
// 该列是位置串（如「青山村 5号院 1 1 1层 TBL-058」），这里会依次尝试：
//  1. 小区+房号精确匹配；
//  2. 房号单独匹配（唯一时）；
//  3. 位置串末段当房号再匹配一次；
//  4. 与房间位置标签逐字相等。
//
// 目的是让「导出的表直接能导回」（2026-12-12 用户反馈）。
func resolveImportRoom(db *gorm.DB, ledgerID uint, community, roomNo string) (Room, bool) {
	var room Room
	base := func() *gorm.DB {
		q := db.Model(&Room{})
		if ledgerColumnReady(db, "rooms") {
			q = q.Where("org_id = ?", ledgerID)
		}
		return q
	}
	community = strings.TrimSpace(community)
	roomNo = strings.TrimSpace(roomNo)

	// 1) 小区+房号
	if community != "" && roomNo != "" {
		q := base().Where("community = ? AND room_no = ?", community, roomNo)
		if err := q.Order("id ASC").First(&room).Error; err == nil {
			return room, true
		}
	}
	// 2) 房号单独（无小区列时常见）
	if roomNo != "" {
		q := base().Where("room_no = ?", roomNo)
		var n int64
		q.Count(&n)
		if n == 1 {
			if err := base().Where("room_no = ?", roomNo).First(&room).Error; err == nil {
				return room, true
			}
		}
	}
	// 3) 位置串：末段当房号
	if fields := strings.Fields(roomNo); len(fields) > 1 {
		tail := fields[len(fields)-1]
		q := base().Where("room_no = ?", tail)
		var n int64
		q.Count(&n)
		if n == 1 {
			if err := base().Where("room_no = ?", tail).First(&room).Error; err == nil {
				return room, true
			}
		}
	}
	// 4) 位置标签逐字相等（导出表的「房源」列就是房间位置标签）
	if roomNo != "" {
		rooms := make([]Room, 0, 32)
		if err := base().Find(&rooms).Error; err == nil {
			for i := range rooms {
				if strings.TrimSpace(roomLocationLabel(rooms[i])) == roomNo {
					return rooms[i], true
				}
			}
		}
	}
	return Room{}, false
}

// errTenantHeaderHint 把「缺少必需列」的错误补成可操作的说明。
// 系统导出的租户表是按列表可见列导出的：房间那一列叫「房源」而不是「房号」，
// 用户取消勾选后甚至没有该列。这里直接告诉他怎么办（2026-12-12 用户反馈）。
func errTenantHeaderHint(err error, header []string) error {
	msg := err.Error()
	if !strings.Contains(msg, "缺少必需列") {
		return err
	}
	hasRoom := false
	for _, h := range header {
		n := normalizeHeaderCell(h)
		if n == "房源" || n == "房号" || n == "房间" || n == "房间号" {
			hasRoom = true
			break
		}
	}
	hint := "导入需要能定位到房间：请确保表里有一列「房号」（系统导出表里叫「房源」）。" +
		"如果是从列表导出的文件，请在「列设置」里勾选「房源」列后重新导出，或用手工表加一列「房号」。"
	if hasRoom {
		hint = "导入需要「姓名」和「房号（房源）」两列；请检查姓名列是否为空表头。"
	}
	return errCSV(msg + " " + hint)
}

// importTenantRow 处理单行；返回 (是否新建租户, 错误原因)。
//
// 去重与合并规则与房源导入一致：
//   - 文件内「小区+房号+姓名」重复：第二次出现按"非空覆盖"合并，不再报错；
//   - 库内该房已有同名在租租户：按"非空覆盖、空值保留"合并更新（重复导入
//     幂等），计"更新"；
//   - 其余：新建在租租户，计"新建"。
//
// 校验与写入都走 parseTenantImportRow / applyTenantImportRow，与「导入预览 +
// 逐条导入」共用同一套口径（import_preview.go），不会出现两套判定。
//
// 缴费日/提醒天数留空 = 跟随全局默认（-1）；更新时空单元格保留原值。
// inactiveRow 表示这一行在导出表里是「已退租」：只更新同名已退租档案，不新建在租租户。
func importTenantRow(db *gorm.DB, c *gin.Context, rec []string, seen map[string]int, lineNo int, inactiveRow bool, seenKey string) (bool, string) {
	row, errs := parseTenantImportRow(rec)
	if len(errs) > 0 {
		return false, errs[0]
	}
	if row.Name == "" {
		return false, "姓名不能为空"
	}
	if row.RoomNo == "" {
		return false, "房号不能为空（请先在房源管理建档）"
	}

	if seenKey == "" {
		seenKey = row.Community + "\x00" + row.RoomNo + "\x00" + row.Name
	}
	if _, dup := seen[seenKey]; dup {
		// 文件里同房同人重复：按「非空覆盖」合并，不再报错。
		// 系统导出的表在同一房间有同名历史租户时会带出多行完全一致的内容，
		// 报错会让整张表显得「导入失败」（2026-12-12 用户实测 16 条误报）。
		return false, ""
	}
	seen[seenKey] = lineNo

	// v0.6.0：租客导入整体落在一个台账内；房源查找与租户写入都以它为界。
	writeLedger, okLedger := writeLedgerID(c)
	if !okLedger {
		return false, "请指定要操作的台账（ledger_id）"
	}
	// 房源必须已存在；不自动建房，避免从租客表带出缺租金缺底数的脏房源。
	room, found := resolveImportRoom(db, writeLedger, row.Community, row.RoomNo)
	if !found {
		return false, "房源不存在：" + strings.TrimSpace(row.Community+" "+row.RoomNo) + "（请先用房源导入建档；导出的「房源」列也可直接导回）"
	}

	var tenant Tenant
	activeFilter := true
	if inactiveRow {
		activeFilter = false
	}
	tq := db.Where("room_id = ? AND active = ? AND name = ?", room.ID, activeFilter, row.Name)
	if ledgerColumnReady(db, "tenants") {
		tq = tq.Where("org_id = ?", room.LedgerID)
	}
	err := tq.Order("id ASC").First(&tenant).Error
	isNew := err != nil
	if isNew && inactiveRow {
		// 已退租但库里没有这条档案：不新建（导出里本来就有历史租户，重复建会污染在租列表）。
		return false, ""
	}
	if isNew {
		tenant = newTenantFromImport(c, room, row.Name)
	}
	applyTenantImportRow(&tenant, row, isNew, db)

	if isNew {
		if err := db.Create(&tenant).Error; err != nil {
			return false, "创建租户失败"
		}
	} else {
		if err := db.Save(&tenant).Error; err != nil {
			return false, "更新租户失败"
		}
	}
	return isNew, ""
}

// parseTenantImportRow 把一行租客模板数据解析成可校验的结构，返回全部字段错误。
//
// 校验口径与登记租户表单一致：日期必须 YYYY-MM-DD；金额非负；水费模式/缴费周期
// 留空跟随全局，填了就必须能识别；缴费日 0-31、提前提醒天数 0-30。
// 预览、逐条导入与整批导入共用它，保证「预览看到什么就导入什么」。
func parseTenantImportRow(rec []string) (tenantImportRow, []string) {
	// 按中文表头取列：模板列顺序调整、用户自定义列顺序都不影响识别。
	get := func(label string) string {
		i, ok := tenantColumnIndexByLabel[label]
		if !ok || i >= len(rec) {
			return ""
		}
		return strings.TrimSpace(rec[i])
	}
	row := tenantImportRow{
		Community:        get("小区"),
		RoomNo:           get("房号"),
		Name:             get("姓名"),
		Phone:            get("电话"),
		IDCard:           get("身份证号"),
		Address:          get("身份证住址"),
		EmergencyContact: get("紧急联系人"),
		EmergencyPhone:   get("紧急联系电话"),
		Notes:            get("备注"),
	}
	errs := make([]string, 0, 4)
	for _, col := range []struct {
		label string
		dst   *string
	}{{"入住日期", &row.MoveInDate}, {"租约到期日", &row.LeaseEndDate}, {"退租日期", &row.MoveOutDate}} {
		v := get(col.label)
		*col.dst = v
		if v != "" {
			if _, err := time.Parse("2006-01-02", v); err != nil {
				errs = append(errs, col.label+"格式应为 YYYY-MM-DD（如 2026-01-31）："+v)
			}
		}
	}
	deposit, depositSet, msg := parseRoomNumber("押金", get("押金"))
	if msg != "" {
		errs = append(errs, msg)
	}
	row.Deposit, row.DepositSet = deposit, depositSet
	rent, rentSet, msg := parseRoomNumber("租金", get("租金"))
	if msg != "" {
		errs = append(errs, msg)
	}
	row.Rent, row.RentSet = rent, rentSet
	waterPrice, waterPriceSet, msg := parseRoomNumber("水费单价", get("水费单价"))
	if msg != "" {
		errs = append(errs, msg)
	}
	row.WaterPrice, row.WaterPriceSet = waterPrice, waterPriceSet
	waterMonthlyFee, monthlyFeeSet, msg := parseRoomNumber("水费包月金额", get("水费包月金额"))
	if msg != "" {
		errs = append(errs, msg)
	}
	row.WaterMonthlyFee, row.WaterMonthlyFeeSet = waterMonthlyFee, monthlyFeeSet
	for _, col := range []struct {
		label string
		dst   *float64
		set   *bool
	}{{"入住水表", &row.InitWater, &row.InitWaterSet}, {"入住电表", &row.InitElec, &row.InitElecSet}, {"入住燃气表", &row.InitGas, &row.InitGasSet}} {
		v, set, msg := parseRoomNumber(col.label, get(col.label))
		if msg != "" {
			errs = append(errs, msg)
		}
		*col.dst, *col.set = v, set
	}

	if v := get("水费模式"); v != "" && parseWaterMode(v) == "" {
		errs = append(errs, "水费模式应为 按吨 或 包月："+v)
	} else {
		row.WaterMode = parseWaterMode(get("水费模式"))
	}
	if v := get("缴费周期"); v != "" && parsePayCycle(v) == "" {
		errs = append(errs, "缴费周期应为 月付 或 季付 或 半年付 或 年付："+v)
	} else {
		row.PayCycle = parsePayCycle(get("缴费周期"))
	}

	parseBounded := func(label string, raw string, lo, hi int) (int, bool, string) {
		if raw == "" {
			return tenantFollowGlobal, false, ""
		}
		v, err := strconv.Atoi(raw)
		if err != nil || v < lo || v > hi {
			return 0, false, fmt.Sprintf("%s应为 %d-%d 的数字（留空跟随全局）", label, lo, hi)
		}
		return v, true, ""
	}
	payDay, payDaySet, msg := parseBounded("缴费日", get("缴费日"), 0, payDayMax)
	if msg != "" {
		errs = append(errs, msg)
	}
	row.PayDay, row.PayDaySet = payDay, payDaySet
	remindDays, remindSet, msg := parseBounded("提前提醒天数", get("提前提醒天数"), 0, remindDaysMax)
	if msg != "" {
		errs = append(errs, msg)
	}
	row.RemindDays, row.RemindSet = remindDays, remindSet

	if v := get("出账日锚点"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > anchorDayMax {
			errs = append(errs, "出账日锚点应为 1-28 的整数："+v)
		} else {
			row.BillingAnchorDay, row.BillingAnchorSet = n, true
		}
	}
	if v := get("整单按周期出账"); v != "" {
		switch strings.ToLower(v) {
		case "是", "1", "true", "开", "开启", "整单按周期":
			row.CycleBilling, row.CycleBillingSet = true, true
		case "否", "0", "false", "关", "关闭":
			row.CycleBilling, row.CycleBillingSet = false, true
		default:
			errs = append(errs, "整单按周期出账应填 是 或 否："+v)
		}
	}
	if v := get("标签"); v != "" {
		row.Tags = splitImportList(v)
		row.TagsSet = true
	}
	if v := get("不参与计费项目"); v != "" {
		row.ExcludedFeeNames = splitImportList(v)
		row.ExcludedFeesSet = true
	}
	if v := get("押金明细"); v != "" {
		items, msg := parseTenantDepositItems(v)
		if msg != "" {
			errs = append(errs, msg)
		} else {
			row.DepositItems, row.DepositItemsSet = items, true
		}
	}
	return row, errs
}

// splitImportList 把导入表格里的多值单元格拆成列表（顿号/逗号/分号都认）。
func splitImportList(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case '、', ',', '，', ';', '；':
			return true
		}
		return false
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// parseTenantDepositItems 解析导出的「押金明细」列：名称:金额，多笔用「;」分隔。
// 导出格式由 tenantExportFieldValues 生成，导入按同一格式读回。
func parseTenantDepositItems(raw string) ([]DepositItem, string) {
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == '；' })
	items := make([]DepositItem, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		sep := strings.LastIndexAny(p, ":：")
		if sep < 0 {
			return nil, "押金明细格式应为「名称:金额」，多笔用「;」分隔：" + p
		}
		name := strings.TrimSpace(p[:sep])
		amount, err := strconv.ParseFloat(strings.TrimSpace(p[sep+1:]), 64)
		if name == "" || err != nil || amount < 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
			return nil, "押金明细格式应为「名称:金额」，多笔用「;」分隔：" + p
		}
		items = append(items, DepositItem{Name: name, Amount: round2(amount)})
	}
	return items, ""
}

// newTenantFromImport 新建一条在租租户档案（台账跟随房源，与手工登记同口径）。
func newTenantFromImport(c *gin.Context, room Room, name string) Tenant {
	return Tenant{
		UserID: currentUserID(c), // 录入人戳，仅溯源
		// 租户继承房源台账，与手工登记租户口径一致。
		LedgerID: room.LedgerID, RoomID: room.ID, Name: name, Active: true,
		PayDay: tenantFollowGlobal, RemindDays: tenantFollowGlobal,
	}
}

// applyTenantImportRow 把解析好的行数据按"非空覆盖、空值保留"合并进档案。
// 新建时字段本就是零值，等价于全量写入。
func applyTenantImportRow(tenant *Tenant, row tenantImportRow, isNew bool, db *gorm.DB) {
	if row.Phone != "" {
		tenant.Phone = row.Phone
	}
	if row.IDCard != "" {
		tenant.IDCard = row.IDCard
	}
	if row.Address != "" {
		tenant.Address = row.Address
	}
	if row.EmergencyContact != "" {
		tenant.EmergencyContact = row.EmergencyContact
	}
	if row.EmergencyPhone != "" {
		tenant.EmergencyPhone = row.EmergencyPhone
	}
	if row.TagsSet {
		tenant.Tags = append([]string(nil), row.Tags...)
	}
	if row.MoveInDate != "" {
		tenant.MoveInDate = row.MoveInDate
	}
	if row.LeaseEndDate != "" {
		tenant.LeaseEndDate = row.LeaseEndDate
	}
	if row.MoveOutDate != "" {
		tenant.MoveOutDate = row.MoveOutDate
	}
	tenant.Deposit = mergeRoomNumber(tenant.Deposit, row.Deposit, row.DepositSet, isNew)
	if row.RentSet {
		v := round2(row.Rent)
		tenant.RentOverride = &v
	}
	if row.DepositItemsSet {
		tenant.DepositItems = append([]DepositItem(nil), row.DepositItems...)
		if total := depositItemsTotal(tenant.DepositItems); total > 0 {
			tenant.Deposit = total
		}
	}
	tenant.InitWater = mergeRoomNumber(tenant.InitWater, row.InitWater, row.InitWaterSet, isNew)
	tenant.InitElec = mergeRoomNumber(tenant.InitElec, row.InitElec, row.InitElecSet, isNew)
	tenant.InitGas = mergeRoomNumber(tenant.InitGas, row.InitGas, row.InitGasSet, isNew)
	if row.WaterMode != "" {
		tenant.WaterMode = row.WaterMode
	}
	tenant.WaterPrice = mergeRoomNumber(tenant.WaterPrice, row.WaterPrice, row.WaterPriceSet, isNew)
	tenant.WaterMonthlyFee = mergeRoomNumber(tenant.WaterMonthlyFee, row.WaterMonthlyFee, row.WaterMonthlyFeeSet, isNew)
	if row.PayCycle != "" {
		tenant.PayCycle = row.PayCycle
	}
	// 缴费日/提醒天数：填了值才写（0 也是合法显式值），留空更新时保留原值。
	if isNew || row.PayDaySet {
		tenant.PayDay = row.PayDay
	}
	if isNew || row.RemindSet {
		tenant.RemindDays = row.RemindDays
	}
	if row.BillingAnchorSet {
		tenant.BillingAnchorDay = anchorDayClamp(row.BillingAnchorDay)
	}
	if row.CycleBillingSet {
		tenant.CycleBilling = row.CycleBilling
	}
	if row.ExcludedFeesSet {
		tenant.ExcludedFees = resolveTenantExcludedFeeKeys(db, tenant.LedgerID, row.ExcludedFeeNames)
	}
	if row.Notes != "" {
		tenant.Notes = row.Notes
	}
	// 身份证变化即重算派生快照（生日/性别），与手工登记同一口径。
	applyTenantDerived(tenant)
}

// resolveTenantExcludedFeeKeys 把导出的「不参与计费项目」显示名（或 key）换回 FeeItem.Key。
// 认不出的名字直接丢掉（例如该项目已被删除），不让导入因为一个历史费用名失败。
func resolveTenantExcludedFeeKeys(db *gorm.DB, ledgerID uint, names []string) []string {
	if db == nil || ledgerID == 0 || len(names) == 0 {
		return []string{}
	}
	items := make([]FeeItem, 0, 16)
	if err := db.Where("org_id = ?", ledgerID).Find(&items).Error; err != nil {
		return []string{}
	}
	byName := map[string]string{}
	byKey := map[string]bool{}
	for i := range items {
		it := &items[i]
		byName[strings.TrimSpace(it.Name)] = it.Key
		byKey[it.Key] = true
	}
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		key := byName[name]
		if key == "" && byKey[name] {
			key = name
		}
		if key == "" {
			continue
		}
		seen[name] = true
		out = append(out, key)
	}
	return out
}
