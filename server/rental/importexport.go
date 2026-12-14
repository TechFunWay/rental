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
			writeXLSX(c, utils.ExportFilename("rental_import_template", "xlsx"), rows)
		} else {
			writeCSV(c, utils.ExportFilename("rental_import_template", "csv"), rows)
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
		rows := [][]string{billColumns}
		if hasIDs && !empty {
			query = query.Where("id IN ?", selectedIDs)
		}
		if empty {
			if c.Query("format") == "xlsx" {
				writeXLSX(c, utils.ExportFilename("rental_bills", "xlsx"), rows)
			} else {
				writeCSV(c, utils.ExportFilename("rental_bills", "csv"), rows)
			}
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
		for _, b := range bills {
			rows = append(rows, []string{
				b.RoomNo, b.TenantName, b.Period, formatter.exportAmount(b.Rent),
				formatter.exportReading(meterKindWater, b.WaterLast), formatter.exportReading(meterKindWater, b.WaterNow),
				formatter.exportReading(meterKindElectric, b.ElecLast), formatter.exportReading(meterKindElectric, b.ElecNow),
				formatter.exportReading(meterKindGas, b.GasLast), formatter.exportReading(meterKindGas, b.GasNow),
				formatter.exportAmount(b.WaterPrice), formatter.exportAmount(b.ElecPrice), formatter.exportAmount(b.GasPrice),
				formatter.exportAmount(b.SanitationFee), formatter.exportAmount(b.ManagementFee),
				formatter.exportAmount(b.PaidAmount), b.Remark,
				waterModeLabel(b.WaterMode), cycleLabel(b.PayCycle),
			})
		}
		if c.Query("format") == "xlsx" {
			writeXLSX(c, utils.ExportFilename("rental_bills", "xlsx"), rows)
		} else {
			writeCSV(c, utils.ExportFilename("rental_bills", "csv"), rows)
		}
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
			writeCSV(c, utils.ExportFilename("rental_rooms", "csv"), rows)
			return
		}
		rooms := make([]Room, 0)
		if err := query.Order("room_no ASC").Limit(10000).Find(&rooms).Error; err != nil {
			response.ErrorInternal(c, "导出失败")
			return
		}
		formatter := loadMeterDisplayFormatter(db)
		for i := range rooms {
			r := &rooms[i]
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
			})
		}
		writeCSV(c, utils.ExportFilename("rental_rooms", "csv"), rows)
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
}

// handleRoomTemplate 下载房源导入模板：表头 + 2 行示例。
func handleRoomTemplate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		rows := [][]string{roomColumns[:]}
		rows = append(rows,
			[]string{"101", "阳光小区", "1栋", "1单元", "3", "1500", "10", "30", "1.2", "3.5", "100", "800", "50", "示例行，可删除", "XX路XX号门口便利店旁", "68", roomHouseTypeEstate},
			[]string{"102", "", "", "", "", "1200", "", "", "", "", "", "", "", "", "", "", roomHouseTypeRural},
		)
		writeCSV(c, utils.ExportFilename("rental_rooms_import_template", "csv"), rows)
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

// tenantColumns 是租客导入模板的 15 列表头。房源定位用「小区+房号」，
// 计费与缴费列（水费模式/金额、缴费周期/缴费日/提醒天数）写进租户本身
// ——这与登记租户表单的字段一一对应，留空表示跟随全局默认。
var tenantColumns = [...]string{
	"小区", "房号", "姓名", "电话", "身份证号", "入住日期", "租约到期日", "押金",
	"水费模式", "水费单价", "水费包月金额", "缴费周期", "缴费日", "提前提醒天数", "备注",
}

// handleTenantTemplate 下载租客导入模板：表头 + 2 行示例。
func handleTenantTemplate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		rows := [][]string{tenantColumns[:]}
		rows = append(rows,
			[]string{"阳光小区", "101", "张三", "13800000001", "110101199001011234", "2026-01-01", "2026-12-31", "3000",
				"按吨", "5", "", "月付", "5", "3", "示例行，可删除"},
			[]string{"", "102", "李四", "", "", "", "", "", "", "", "", "", "", "", ""},
		)
		// 导出是 xlsx，模板与导入也统一走 xlsx（2026-12-11 用户反馈）；显式 ?format=csv 才给 csv。
		if strings.EqualFold(c.Query("format"), "csv") {
			writeCSV(c, utils.ExportFilename("rental_tenants_import_template", "csv"), rows)
			return
		}
		writeXLSX(c, utils.ExportFilename("rental_tenants_import_template", "xlsx"), rows)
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
		if n == "状态" || n == "租约状态" || n == "租户状态" {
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
	applyTenantImportRow(&tenant, row, isNew)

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
// 留空跟随全局，填了就必须能识别；缴费日 0-28、提前提醒天数 0-30。
// 预览、逐条导入与整批导入共用它，保证「预览看到什么就导入什么」。
func parseTenantImportRow(rec []string) (tenantImportRow, []string) {
	get := func(i int) string {
		if i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	row := tenantImportRow{
		Community:    get(0),
		RoomNo:       get(1),
		Name:         get(2),
		Phone:        get(3),
		IDCard:       get(4),
		MoveInDate:   get(5),
		LeaseEndDate: get(6),
		Notes:        get(14),
	}
	errs := make([]string, 0, 4)
	for _, col := range []struct {
		idx   int
		label string
		dst   *string
	}{{5, "入住日期", &row.MoveInDate}, {6, "租约到期日", &row.LeaseEndDate}} {
		v := get(col.idx)
		*col.dst = v
		if v != "" {
			if _, err := time.Parse("2006-01-02", v); err != nil {
				errs = append(errs, col.label+"格式应为 YYYY-MM-DD（如 2026-01-31）："+v)
			}
		}
	}
	deposit, depositSet, msg := parseRoomNumber("押金", get(7))
	if msg != "" {
		errs = append(errs, msg)
	}
	row.Deposit, row.DepositSet = deposit, depositSet
	waterPrice, waterPriceSet, msg := parseRoomNumber("水费单价", get(9))
	if msg != "" {
		errs = append(errs, msg)
	}
	row.WaterPrice, row.WaterPriceSet = waterPrice, waterPriceSet
	waterMonthlyFee, monthlyFeeSet, msg := parseRoomNumber("水费包月金额", get(10))
	if msg != "" {
		errs = append(errs, msg)
	}
	row.WaterMonthlyFee, row.WaterMonthlyFeeSet = waterMonthlyFee, monthlyFeeSet

	if v := get(8); v != "" && parseWaterMode(v) == "" {
		errs = append(errs, "水费模式应为 按吨 或 包月："+v)
	} else {
		row.WaterMode = parseWaterMode(get(8))
	}
	if v := get(11); v != "" && parsePayCycle(v) == "" {
		errs = append(errs, "缴费周期应为 月付 或 季付 或 半年付 或 年付："+v)
	} else {
		row.PayCycle = parsePayCycle(get(11))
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
	payDay, payDaySet, msg := parseBounded("缴费日", get(12), 0, payDayMax)
	if msg != "" {
		errs = append(errs, msg)
	}
	row.PayDay, row.PayDaySet = payDay, payDaySet
	remindDays, remindSet, msg := parseBounded("提前提醒天数", get(13), 0, remindDaysMax)
	if msg != "" {
		errs = append(errs, msg)
	}
	row.RemindDays, row.RemindSet = remindDays, remindSet
	return row, errs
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
func applyTenantImportRow(tenant *Tenant, row tenantImportRow, isNew bool) {
	if row.Phone != "" {
		tenant.Phone = row.Phone
	}
	if row.IDCard != "" {
		tenant.IDCard = row.IDCard
	}
	if row.MoveInDate != "" {
		tenant.MoveInDate = row.MoveInDate
	}
	if row.LeaseEndDate != "" {
		tenant.LeaseEndDate = row.LeaseEndDate
	}
	tenant.Deposit = mergeRoomNumber(tenant.Deposit, row.Deposit, row.DepositSet, isNew)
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
	if row.Notes != "" {
		tenant.Notes = row.Notes
	}
	// 身份证变化即重算派生快照（生日/性别），与手工登记同一口径。
	applyTenantDerived(tenant)
}
