// meter_import.go — 下月抄表 CSV 模板、预览与原子建单。
//
// 该入口刻意不复用上月账单对象：只借用 prefillReadings 取上期读数，
// 再走 newBillFromRoomChecked 的标准建账链，因此不会把上月已收金额、
// 收款流水或缴纳状态带进新账单。
package rental

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"smallgo/server/audit"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const meterImportNoteMarker = "CSV 下月抄表导入"

var meterImportColumns = []string{
	"房源ID", "小区", "楼栋", "单元", "房号", "租户", "账期",
	"上月水表", "本月水表", "上月电表", "本月电表", "上月燃气表", "本月燃气表",
	"水费实际金额", "电费实际金额", "燃气实际金额", "备注", "抄表时间",
}

type meterImportReadings struct {
	WaterLast float64 `json:"water_last"`
	WaterNow  float64 `json:"water_now"`
	ElecLast  float64 `json:"elec_last"`
	ElecNow   float64 `json:"elec_now"`
	GasLast   float64 `json:"gas_last"`
	GasNow    float64 `json:"gas_now"`
}

type meterImportAmounts struct {
	Water float64 `json:"water"`
	Elec  float64 `json:"elec"`
	Gas   float64 `json:"gas"`
}

type meterImportPreviewRow struct {
	Line       int    `json:"line"`
	RoomID     uint   `json:"room_id"`
	RoomLabel  string `json:"room_label"`
	TenantName string `json:"tenant_name"`
	Period     string `json:"period"`
	// ReadAt 抄表时间（2026-12-22 粉丝建议）：留空按导入当天记。
	ReadAt   string              `json:"read_at"`
	Readings meterImportReadings `json:"readings"`
	Amounts  meterImportAmounts  `json:"amounts"`
	Total    float64             `json:"total"`
	Payable  float64             `json:"payable"`
	Errors   []string            `json:"errors"`
}

type meterImportPreviewSummary struct {
	Total          int     `json:"total"`
	Valid          int     `json:"valid"`
	Invalid        int     `json:"invalid"`
	EstimatedTotal float64 `json:"estimated_total"`
}

type meterImportPreview struct {
	Summary meterImportPreviewSummary `json:"summary"`
	Rows    []meterImportPreviewRow   `json:"rows"`
}

type meterImportCommitResult struct {
	Created int     `json:"created"`
	Total   float64 `json:"total"`
	BillIDs []uint  `json:"bill_ids"`
}

type meterImportInput struct {
	Line      int
	RoomID    uint
	Community string
	Building  string
	Unit      string
	RoomNo    string
	Period    string
	ReadAt    string
	Note      string
	Readings  meterImportReadings
	Amounts   meterImportAmounts
}

type meterImportCommitRowError struct {
	Line    int
	Message string
}

func (e *meterImportCommitRowError) Error() string {
	return fmt.Sprintf("第 %d 行：%s", e.Line, e.Message)
}

func meterImportTargetLedger(c *gin.Context) (uint, bool) {
	if explicit, _ := c.Get(ledgerExplicitKey); explicit != true {
		response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
		return 0, false
	}
	ledgerID, ok := writeLedgerID(c)
	if !ok {
		response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
		return 0, false
	}
	return ledgerID, true
}

func meterImportTargetPeriod(c *gin.Context) (string, bool) {
	period := strings.TrimSpace(c.Query("period"))
	if !isValidPeriod(period) {
		response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
		return "", false
	}
	return period, true
}

func readMeterImportUpload(c *gin.Context) ([]byte, bool) {
	fileHeader, err := c.FormFile("file")
	if err != nil {
		response.ErrorBadRequest(c, "请选择要导入的 CSV 文件")
		return nil, false
	}
	if fileHeader.Size > maxImportBytes {
		response.ErrorBadRequest(c, "导入文件不能超过 2MB")
		return nil, false
	}
	if !strings.HasSuffix(strings.ToLower(fileHeader.Filename), ".csv") {
		response.ErrorBadRequest(c, "仅支持 .csv 文件")
		return nil, false
	}
	f, err := fileHeader.Open()
	if err != nil {
		response.ErrorBadRequest(c, "读取上传文件失败")
		return nil, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxImportBytes+1))
	if err != nil {
		response.ErrorBadRequest(c, "读取上传文件失败")
		return nil, false
	}
	if len(raw) > maxImportBytes {
		response.ErrorBadRequest(c, "导入文件不能超过 2MB")
		return nil, false
	}
	return raw, true
}

func meterImportHeaderMatches(record []string) bool {
	if len(record) != len(meterImportColumns) {
		return false
	}
	for i := range meterImportColumns {
		if strings.TrimSpace(record[i]) != meterImportColumns[i] {
			return false
		}
	}
	return true
}

func meterImportCell(record []string, index int) string {
	if index < 0 || index >= len(record) {
		return ""
	}
	return strings.TrimSpace(record[index])
}

// csvUnescapeMeterImportCell 还原 writeCSV 为公式注入加上的单引号。
// 仅当引号后确实是危险首字符时才还原，普通以单引号开头的文本保持原样。
func csvUnescapeMeterImportCell(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '\'' && strings.ContainsRune("=+-@", rune(value[1])) {
		return value[1:]
	}
	return value
}

func escapeMeterImportCSVCell(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.ContainsRune("=+-@", rune(value[0])) {
		return "'" + value
	}
	return value
}

func meterImportCellMatches(value, stored string) bool {
	value = strings.TrimSpace(value)
	return value == stored || csvUnescapeMeterImportCell(value) == stored
}

func parseMeterImportNumber(label, raw string) (float64, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, true, fmt.Errorf("%s必须是有限数字", label)
	}
	if value < 0 {
		return 0, true, fmt.Errorf("%s不能为负数", label)
	}
	if value > 1_000_000_000 {
		return 0, true, fmt.Errorf("%s超过合理上限", label)
	}
	return value, true, nil
}

func loadMeterImportRooms(db *gorm.DB, ledgerID uint, roomIDs []uint) (map[uint]Room, error) {
	out := make(map[uint]Room, len(roomIDs))
	if len(roomIDs) == 0 {
		return out, nil
	}
	rooms := make([]Room, 0, len(roomIDs))
	if err := db.Where("org_id = ? AND id IN ?", ledgerID, roomIDs).Find(&rooms).Error; err != nil {
		return nil, err
	}
	for _, room := range rooms {
		out[room.ID] = room
	}
	return out, nil
}

func loadMeterImportActiveTenants(db *gorm.DB, ledgerID uint, roomIDs []uint, period string) (map[uint][]Tenant, error) {
	out := make(map[uint][]Tenant, len(roomIDs))
	if len(roomIDs) == 0 {
		return out, nil
	}
	tenants := make([]Tenant, 0)
	if err := db.Where("org_id = ? AND room_id IN ?", ledgerID, roomIDs).
		Order("id ASC").Find(&tenants).Error; err != nil {
		return nil, err
	}
	start, end := coverageStartFromPeriod(period), coverageEndFromPeriod(period)
	for _, tenant := range tenants {
		if tenantOverlaps(&tenant, start, end) {
			out[tenant.RoomID] = append(out[tenant.RoomID], tenant)
		}
	}
	return out, nil
}

func loadMeterImportExistingBills(db *gorm.DB, ledgerID uint, period string, roomIDs []uint) (map[uint]bool, error) {
	out := make(map[uint]bool, len(roomIDs))
	if len(roomIDs) == 0 {
		return out, nil
	}
	ids := make([]uint, 0, len(roomIDs))
	if err := db.Model(&Bill{}).
		Where("org_id = ? AND period = ? AND room_id IN ?", ledgerID, period, roomIDs).
		Pluck("room_id", &ids).Error; err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

func applyMeterImportValues(bill *Bill, input *meterImportInput) {
	bill.WaterLast = input.Readings.WaterLast
	bill.WaterNow = input.Readings.WaterNow
	bill.ElecLast = input.Readings.ElecLast
	bill.ElecNow = input.Readings.ElecNow
	bill.GasLast = input.Readings.GasLast
	bill.GasNow = input.Readings.GasNow
	if bill.ElecTou {
		// CSV 只有总读数，没有峰谷两路。保持谷表上月读数，把本期增量落到峰表，
		// 既保证总读数与 CSV 一致，也不会让电费仍按上月峰谷快照计算。
		valleyNow := bill.ElecValleyLast
		peakNow := input.Readings.ElecNow - valleyNow
		if peakNow < bill.ElecPeakLast {
			peakNow = bill.ElecPeakLast
			valleyNow = input.Readings.ElecNow - peakNow
		}
		bill.ElecPeakNow = peakNow
		bill.ElecValleyNow = valleyNow
		syncElecTOUTotals(bill)
	}
	bill.BillWaterAmount = input.Amounts.Water
	bill.BillElecAmount = input.Amounts.Elec
	bill.BillGasAmount = input.Amounts.Gas
	bill.Remark = strings.TrimSpace(input.Note)
}

func buildMeterImportBill(db *gorm.DB, room *Room, period string, userID uint, input *meterImportInput, ensureAllocations bool) (*Bill, []BillItem, error) {
	bill, err := newBillFromRoomChecked(db, room, period)
	if err != nil {
		return nil, nil, err
	}
	bill.UserID = userID
	bill.LedgerID = room.LedgerID
	bill.ReceiptSettings = snapshotBillReceiptSettings(db, bill, userID)
	applyMeterImportValues(bill, input)
	if err := validateBillCoverage(db, bill, 0); err != nil {
		return nil, nil, err
	}
	if err := validateBillCreationConflict(db, bill, 0, false); err != nil {
		return nil, nil, err
	}
	if ensureAllocations {
		if err := ensureCustomMeterAllocations(db, room, period); err != nil {
			return nil, nil, err
		}
	}
	customs, err := applyCustomFees(db, room, bill)
	if err != nil {
		return nil, nil, err
	}
	bill.recalc()
	if bill.TotalAmount < -feeTolerance {
		return nil, nil, newBillWriteError("本期费用合计不能为负数，请调小减项金额")
	}
	bill.PaidAmount = 0
	bill.PaidAt = nil
	bill.Status = billStatus(bill.Payable, 0)
	if math.IsNaN(bill.TotalAmount) || math.IsInf(bill.TotalAmount, 0) ||
		math.IsNaN(bill.Payable) || math.IsInf(bill.Payable, 0) {
		return nil, nil, errors.New("账单金额超出可计算范围")
	}
	return bill, customs, nil
}

func validateMeterImportCSV(db *gorm.DB, ledgerID uint, period string, raw []byte) (*meterImportPreview, []meterImportInput, error) {
	strictReader := csv.NewReader(strings.NewReader(decodeCSVBytes(raw)))
	strictReader.FieldsPerRecord = -1
	strictReader.TrimLeadingSpace = true
	if _, err := strictReader.ReadAll(); err != nil {
		return nil, nil, errCSV("CSV 格式不正确，请使用模板并检查引号是否完整")
	}
	records, err := readCSVRecords(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	if len(records) == 0 {
		return nil, nil, errCSV("文件为空，请使用系统提供的模板")
	}
	// 按表头名识别列（2026-12-12 与账单/租客/房源导入同口径）：列顺序随意、
	// 多出的列忽略；只要表头里有「房号」就能导入。
	records, err = mapImportRecords(records, meterImportColumns, []string{"房号"})
	if err != nil {
		return nil, nil, err
	}

	type preliminary struct {
		input  meterImportInput
		errors []string
	}
	preliminaryRows := make([]preliminary, 0, len(records)-1)
	roomIDSet := make(map[uint]struct{})
	seenRooms := make(map[uint]int)
	for index, record := range records[1:] {
		if isBlankRow(record) {
			continue
		}
		line := index + 2
		if len(record) < 7 || len(record) > len(meterImportColumns) {
			rowErrors := []string{fmt.Sprintf("列数应为 %d 列（备注可留空）", len(meterImportColumns))}
			preliminaryRows = append(preliminaryRows, preliminary{input: meterImportInput{Line: line, Period: period}, errors: rowErrors})
			continue
		}
		input := meterImportInput{
			Line:      line,
			Community: csvUnescapeMeterImportCell(meterImportCell(record, 1)),
			Building:  csvUnescapeMeterImportCell(meterImportCell(record, 2)),
			Unit:      csvUnescapeMeterImportCell(meterImportCell(record, 3)),
			RoomNo:    csvUnescapeMeterImportCell(meterImportCell(record, 4)),
			Note:      csvUnescapeMeterImportCell(meterImportCell(record, 16)),
		}
		rowErrors := make([]string, 0, 6)
		roomID, parseErr := strconv.ParseUint(strings.TrimSpace(meterImportCell(record, 0)), 10, 64)
		if parseErr != nil || roomID == 0 || uint64(uint(roomID)) != roomID {
			rowErrors = append(rowErrors, "房源ID必须是有效正整数")
		} else {
			input.RoomID = uint(roomID)
			roomIDSet[input.RoomID] = struct{}{}
			if firstLine, exists := seenRooms[input.RoomID]; exists {
				rowErrors = append(rowErrors, fmt.Sprintf("房源重复（与第 %d 行相同）", firstLine))
			} else {
				seenRooms[input.RoomID] = line
			}
		}
		// 粉丝反馈（2026-12-22）：模板用 Excel/WPS 录入后「账期」常被自动改成日期
		// （2027/3/1 或 Excel 日期序列号），只认 YYYY-MM 会把正常数据判成格式错误。
		// 与账单导入共用 normalizeImportPeriod，同一套月份写法都接受。
		rawPeriod := strings.TrimSpace(meterImportCell(record, 6))
		if normalized, ok := normalizeImportPeriod(rawPeriod, ""); ok {
			input.Period = normalized
		} else {
			input.Period = rawPeriod
			rowErrors = append(rowErrors, "账期格式应为 YYYY-MM（也可填 YYYY/MM、YYYY-MM-DD 或 Excel 日期）")
		}
		if input.Period != "" && isValidPeriod(input.Period) && input.Period != period {
			rowErrors = append(rowErrors, "账期必须与查询参数一致（"+period+"）")
		}
		// 抄表时间（2026-12-22 粉丝建议）：留空默认今天，如实记录上门抄表日期。
		rawReadAt := strings.TrimSpace(meterImportCell(record, 17))
		if rawReadAt == "" {
			input.ReadAt = time.Now().Format("2006-01-02")
		} else if normalized, ok := normalizeImportMeterReadAt(rawReadAt); ok {
			input.ReadAt = normalized
		} else {
			input.ReadAt = rawReadAt
			rowErrors = append(rowErrors, "抄表时间格式应为 YYYY-MM-DD（可留空，默认今天）")
		}
		preliminaryRows = append(preliminaryRows, preliminary{input: input, errors: rowErrors})
	}
	if len(preliminaryRows) == 0 {
		return nil, nil, errCSV("文件为空，请使用系统提供的模板")
	}

	roomIDs := make([]uint, 0, len(roomIDSet))
	for id := range roomIDSet {
		roomIDs = append(roomIDs, id)
	}
	rooms, err := loadMeterImportRooms(db, ledgerID, roomIDs)
	if err != nil {
		return nil, nil, err
	}
	tenantsByRoom, err := loadMeterImportActiveTenants(db, ledgerID, roomIDs, period)
	if err != nil {
		return nil, nil, err
	}
	existingBills, err := loadMeterImportExistingBills(db, ledgerID, period, roomIDs)
	if err != nil {
		return nil, nil, err
	}
	switches := meterSwitchesFor(db, ledgerID)

	preview := &meterImportPreview{Rows: make([]meterImportPreviewRow, 0, len(preliminaryRows))}
	inputs := make([]meterImportInput, 0, len(preliminaryRows))
	for _, pre := range preliminaryRows {
		input := pre.input
		row := meterImportPreviewRow{
			Line: input.Line, RoomID: input.RoomID, Period: input.Period, ReadAt: input.ReadAt,
			Errors: append([]string{}, pre.errors...),
		}
		room, roomExists := rooms[input.RoomID]
		if input.RoomID != 0 && !roomExists {
			row.Errors = append(row.Errors, "房源不存在或不属于当前台账")
		}
		if roomExists {
			row.RoomLabel = roomLocationLabel(room)
			row.TenantName = tenantNames(tenantsByRoom[room.ID])
			if !meterImportCellMatches(input.Community, room.Community) ||
				!meterImportCellMatches(input.Building, room.Building) ||
				!meterImportCellMatches(input.Unit, room.Unit) ||
				!meterImportCellMatches(input.RoomNo, room.RoomNo) {
				row.Errors = append(row.Errors, "房源位置与系统记录不一致")
			}
			if len(tenantsByRoom[room.ID]) == 0 {
				row.Errors = append(row.Errors, "该房源在目标账期没有在租租户")
			}
			if existingBills[room.ID] {
				row.Errors = append(row.Errors, "该房间 "+period+" 账单已存在")
			}
		}

		waterLast, elecLast, gasLast := 0.0, 0.0, 0.0
		if roomExists {
			waterLast, elecLast, gasLast, _, _, _ = prefillReadings(db, &room, period)
		}
		type meterNumbers struct {
			last, now, amount          float64
			lastSet, nowSet, amountSet bool
		}
		parseMeter := func(label string, lastRaw, nowRaw, amountRaw string, fallback float64, enabled bool) (meterNumbers, []string) {
			numbers := meterNumbers{}
			errs := make([]string, 0, 4)
			value, present, parseErr := parseMeterImportNumber(label+"上月读数", lastRaw)
			if parseErr != nil {
				errs = append(errs, parseErr.Error())
			} else if present {
				numbers.last, numbers.lastSet = value, true
				if math.Abs(value-fallback) > 0.0001 {
					errs = append(errs, label+"上月读数与系统记录不一致")
				}
			} else {
				numbers.last, numbers.lastSet = fallback, true
			}
			value, present, parseErr = parseMeterImportNumber(label+"本月读数", nowRaw)
			if parseErr != nil {
				errs = append(errs, parseErr.Error())
			} else if present {
				numbers.now, numbers.nowSet = value, true
			}
			value, present, parseErr = parseMeterImportNumber(label+"实际金额", amountRaw)
			if parseErr != nil {
				errs = append(errs, parseErr.Error())
			} else if present {
				numbers.amount, numbers.amountSet = value, true
			}
			if !numbers.nowSet && !parseMeterImportHasError(errs) {
				if numbers.amountSet || !enabled {
					numbers.now, numbers.nowSet = numbers.last, true
				} else {
					errs = append(errs, label+"至少填写本月读数或实际金额")
				}
			}
			if numbers.nowSet && numbers.lastSet && numbers.now < numbers.last {
				errs = append(errs, label+"本月读数不能小于上月读数")
			}
			if numbers.amountSet && numbers.amount == 0 && numbers.nowSet && numbers.lastSet && numbers.now > numbers.last {
				errs = append(errs, label+"实际金额为 0 时，本月读数应与上月相同或留空")
			}
			return numbers, errs
		}

		waterEnabled := true
		if roomExists {
			waterEnabled = normalizeWaterMode(effectiveRoomBillingForTenants(db, &room, tenantsByRoom[room.ID]).WaterMode) == waterModeMeter
		}
		water, waterErrors := parseMeter("水表", meterImportCell(records[input.Line-1], 7), meterImportCell(records[input.Line-1], 8), meterImportCell(records[input.Line-1], 13), waterLast, waterEnabled)
		elec, elecErrors := parseMeter("电表", meterImportCell(records[input.Line-1], 9), meterImportCell(records[input.Line-1], 10), meterImportCell(records[input.Line-1], 14), elecLast, switches.ElecEnabled)
		gas, gasErrors := parseMeter("燃气表", meterImportCell(records[input.Line-1], 11), meterImportCell(records[input.Line-1], 12), meterImportCell(records[input.Line-1], 15), gasLast, switches.GasEnabled)
		if roomExists && room.ElecTou && (!elec.amountSet || elec.amount <= 0) {
			elecErrors = append(elecErrors, "分时电表请填写电费实际金额，或使用系统内抄表")
		}
		row.Errors = append(row.Errors, waterErrors...)
		row.Errors = append(row.Errors, elecErrors...)
		row.Errors = append(row.Errors, gasErrors...)
		input.Readings = meterImportReadings{
			WaterLast: water.last, WaterNow: water.now,
			ElecLast: elec.last, ElecNow: elec.now,
			GasLast: gas.last, GasNow: gas.now,
		}
		input.Amounts = meterImportAmounts{Water: water.amount, Elec: elec.amount, Gas: gas.amount}
		row.Readings, row.Amounts = input.Readings, input.Amounts

		if roomExists && len(row.Errors) == 0 {
			bill, _, buildErr := buildMeterImportBill(db, &room, period, 0, &input, false)
			if buildErr != nil {
				row.Errors = append(row.Errors, buildErr.Error())
			} else {
				row.Total, row.Payable = bill.TotalAmount, bill.Payable
			}
		}
		if len(row.Errors) == 0 {
			preview.Summary.Valid++
			preview.Summary.EstimatedTotal = round2(preview.Summary.EstimatedTotal + row.Payable)
		} else {
			preview.Summary.Invalid++
		}
		preview.Summary.Total++
		preview.Rows = append(preview.Rows, row)
		inputs = append(inputs, input)
	}
	return preview, inputs, nil
}

func parseMeterImportHasError(errs []string) bool { return len(errs) > 0 }

// normalizeImportMeterReadAt 把表格里常见的日期写法归一成 YYYY-MM-DD。
// 用户用 Excel/WPS 填模板后，日期可能变成 2026/12/1 或日期序列号。
func normalizeImportMeterReadAt(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", false
	}
	for _, layout := range []string{"2006-01-02", "2006-1-2", "2006/01/02", "2006/1/2", "2006-01-02 15:04:05", "2006-01-02T15:04:05", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t.Format("2006-01-02"), true
		}
	}
	if t, ok := parseExcelDateSerial(v); ok && t.Year() >= 1970 && t.Year() <= 2100 {
		return t.Format("2006-01-02"), true
	}
	return "", false
}

func upsertMeterImportRecordTx(tx *gorm.DB, bill *Bill, readAt string) error {
	var record MeterRecord
	err := tx.Where("room_id = ? AND period = ? AND org_id = ?", bill.RoomID, bill.Period, bill.LedgerID).First(&record).Error
	note := meterImportNoteMarker
	if strings.TrimSpace(bill.Remark) != "" {
		note += "：" + strings.TrimSpace(bill.Remark)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return tx.Create(&MeterRecord{
			UserID: bill.UserID, LedgerID: bill.LedgerID, RoomID: bill.RoomID, Period: bill.Period,
			ReadAt: readAt,
			Water:  bill.WaterNow, Elec: bill.ElecNow, Gas: bill.GasNow,
			BillWaterAmount: bill.BillWaterAmount, BillElecAmount: bill.BillElecAmount, BillGasAmount: bill.BillGasAmount,
			Note: note,
		}).Error
	}
	if err != nil {
		return err
	}
	return tx.Model(&record).Updates(map[string]interface{}{
		"user_id": bill.UserID, "water": bill.WaterNow, "elec": bill.ElecNow, "gas": bill.GasNow,
		"bill_water_amount": bill.BillWaterAmount, "bill_elec_amount": bill.BillElecAmount, "bill_gas_amount": bill.BillGasAmount,
		"note": note, "read_at": readAt,
	}).Error
}

func handleMeterImportTemplate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ledgerID, ok := meterImportTargetLedger(c)
		if !ok {
			return
		}
		period, ok := meterImportTargetPeriod(c)
		if !ok {
			return
		}
		rooms := make([]Room, 0)
		if err := db.Where("org_id = ?", ledgerID).
			Order("community ASC, building ASC, unit ASC, room_no ASC, id ASC").
			Limit(10000).Find(&rooms).Error; err != nil {
			response.ErrorInternal(c, "导出台账失败")
			return
		}
		roomIDs := make([]uint, 0, len(rooms))
		for _, room := range rooms {
			roomIDs = append(roomIDs, room.ID)
		}
		tenantsByRoom, err := loadMeterImportActiveTenants(db, ledgerID, roomIDs, period)
		if err != nil {
			response.ErrorInternal(c, "导出台账失败")
			return
		}
		rows := [][]string{meterImportColumns}
		for _, room := range rooms {
			tenants := tenantsByRoom[room.ID]
			if len(tenants) == 0 {
				continue
			}
			waterLast, elecLast, gasLast, _, _, _ := prefillReadings(db, &room, period)
			rows = append(rows, []string{
				strconv.FormatUint(uint64(room.ID), 10), escapeMeterImportCSVCell(room.Community), escapeMeterImportCSVCell(room.Building),
				escapeMeterImportCSVCell(room.Unit), escapeMeterImportCSVCell(room.RoomNo), escapeMeterImportCSVCell(tenantNames(tenants)), period,
				formatPrice(waterLast), "", formatPrice(elecLast), "", formatPrice(gasLast), "",
				"", "", "", "", "",
			})
		}
		audit.Log(db, c, "rental_meter_import_template", "meter_import", 0,
			fmt.Sprintf("台账 %d，账期 %s，导出 %d 间", ledgerID, period, len(rows)-1))
		writeCSV(c, utils.ExportFilename("租房管理-抄表导入模板", "csv"), rows)
	}
}

func handleMeterImportPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ledgerID, ok := meterImportTargetLedger(c)
		if !ok {
			return
		}
		period, ok := meterImportTargetPeriod(c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, ledgerID, ModuleBills, PermFull) ||
			!requireLedgerWrite(db, c, ledgerID, ModuleMeters, PermEdit) {
			return
		}
		raw, ok := readMeterImportUpload(c)
		if !ok {
			return
		}
		preview, _, err := validateMeterImportCSV(db, ledgerID, period, raw)
		if err != nil {
			var csvErr *csvError
			if errors.As(err, &csvErr) {
				response.ErrorBadRequest(c, err.Error())
			} else {
				logger.Error("预览下月抄表 CSV 失败 ledger=%d period=%s: %v", ledgerID, period, err)
				response.ErrorInternal(c, "预览失败")
			}
			return
		}
		audit.Log(db, c, "rental_meter_import_preview", "meter_import", 0,
			fmt.Sprintf("台账 %d，账期 %s，共 %d 行，合法 %d 行", ledgerID, period, preview.Summary.Total, preview.Summary.Valid))
		response.Success(c, preview)
	}
}

func handleMeterImportCommit(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ledgerID, ok := meterImportTargetLedger(c)
		if !ok {
			return
		}
		period, ok := meterImportTargetPeriod(c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, ledgerID, ModuleBills, PermFull) ||
			!requireLedgerWrite(db, c, ledgerID, ModuleMeters, PermEdit) {
			return
		}
		raw, ok := readMeterImportUpload(c)
		if !ok {
			return
		}
		preview, inputs, err := validateMeterImportCSV(db, ledgerID, period, raw)
		if err != nil {
			var csvErr *csvError
			if errors.As(err, &csvErr) {
				response.ErrorBadRequest(c, err.Error())
			} else {
				logger.Error("导入下月抄表 CSV 校验失败 ledger=%d period=%s: %v", ledgerID, period, err)
				response.ErrorInternal(c, "导入校验失败")
			}
			return
		}
		if preview.Summary.Invalid > 0 {
			audit.Log(db, c, "rental_meter_import_commit_rejected", "meter_import", 0,
				fmt.Sprintf("台账 %d，账期 %s，非法 %d 行，未创建账单", ledgerID, period, preview.Summary.Invalid))
			c.JSON(http.StatusBadRequest, response.Response{
				Code: response.CodeBadRequest, Message: "导入存在错误，未创建任何账单", Data: preview,
			})
			return
		}

		billIDs := make([]uint, 0, len(inputs))
		var grandTotal float64
		err = withImmediateTx(db, func(tx *gorm.DB) error {
			billIDs = billIDs[:0]
			roomIDs := make([]uint, 0, len(inputs))
			for _, input := range inputs {
				roomIDs = append(roomIDs, input.RoomID)
			}
			tenantsByRoom, err := loadMeterImportActiveTenants(tx, ledgerID, roomIDs, period)
			if err != nil {
				return err
			}
			for _, input := range inputs {
				var room Room
				if err := tx.Where("id = ? AND org_id = ?", input.RoomID, ledgerID).First(&room).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return &meterImportCommitRowError{Line: input.Line, Message: "房源不存在或不属于当前台账"}
					}
					return err
				}
				if room.Community != input.Community || room.Building != input.Building ||
					room.Unit != input.Unit || room.RoomNo != input.RoomNo {
					return &meterImportCommitRowError{Line: input.Line, Message: "房源位置与系统记录不一致"}
				}
				if len(tenantsByRoom[room.ID]) == 0 {
					return &meterImportCommitRowError{Line: input.Line, Message: "该房源在目标账期没有在租租户"}
				}
				existing, err := findBillForPeriod(tx, &room, period)
				if err != nil {
					return err
				}
				if existing != nil {
					return &meterImportCommitRowError{Line: input.Line, Message: "该房间 " + period + " 账单已存在"}
				}
				bill, customs, err := buildMeterImportBill(tx, &room, period, c.GetUint("userID"), &input, true)
				if err != nil {
					return &meterImportCommitRowError{Line: input.Line, Message: err.Error()}
				}
				if err := tx.Create(bill).Error; err != nil {
					return err
				}
				bill.ReceiptNo = receiptNo(bill.Period, bill.RoomNo, bill.ID)
				if err := tx.Model(bill).UpdateColumn("receipt_no", bill.ReceiptNo).Error; err != nil {
					return err
				}
				if err := syncBillItems(tx, bill, customs); err != nil {
					return err
				}
				if err := upsertMeterImportRecordTx(tx, bill, input.ReadAt); err != nil {
					return err
				}
				billIDs = append(billIDs, bill.ID)
				grandTotal = round2(grandTotal + bill.Payable)
			}
			return nil
		})
		if err != nil {
			audit.Log(db, c, "rental_meter_import_commit_failed", "meter_import", 0,
				fmt.Sprintf("台账 %d，账期 %s，失败：%v", ledgerID, period, err))
			var rowErr *meterImportCommitRowError
			if errors.As(err, &rowErr) {
				c.JSON(http.StatusBadRequest, response.Response{
					Code: response.CodeBadRequest, Message: err.Error(),
					Data: gin.H{"line": rowErr.Line, "error": rowErr.Message},
				})
				return
			}
			if isBillConflict(err) || isDuplicateBillIndex(err) || isTenantBillingConflict(err) || isTenantFeeBusinessError(err) {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			logger.Error("下月抄表 CSV 建单事务失败 ledger=%d period=%s: %v", ledgerID, period, err)
			response.ErrorInternal(c, "导入失败，未创建任何账单")
			return
		}
		objectID := uint(0)
		if len(billIDs) > 0 {
			objectID = billIDs[0]
		}
		audit.Log(db, c, "rental_meter_import_commit", "meter_import", objectID,
			fmt.Sprintf("台账 %d，账期 %s，创建 %d 张账单，应付 %.2f：%v", ledgerID, period, len(billIDs), grandTotal, billIDs))
		response.Success(c, meterImportCommitResult{Created: len(billIDs), Total: grandTotal, BillIDs: billIDs})
	}
}
