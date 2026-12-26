// meter_record_import.go — 抄表记录批量导入（2026-12-26 粉丝需求）。
//
// 现场人员可能一次查看很多房间的表，把读数记在 Excel/CSV 里再回系统导入：
//   - 按表头名称识别列，列顺序不限，多余列忽略，表头缺省列只要有一项表读数即可；
//   - 房号是主要定位依据，同房号多房源时用可选的小区/楼栋/单元区分，也支持房源ID；
//   - 支持 .xlsx / .csv，账期列可省略（用弹窗默认账期），也可逐行填写不同账期；
//   - 只写入抄表记录，不生成或修改账单；已有同房同账期记录时只覆盖本次填写的字段，
//     空值保留原值，避免只导入电表时把原来的水表/燃气表读数清成 0；
//   - 部分行有错误时不阻塞其余有效行，导入结果与未导入行原因一并返回。

package rental

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"smallgo/server/audit"
	"smallgo/server/logger"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var meterRecordImportColumns = []string{
	"房源ID", "小区", "楼栋", "单元", "房号", "账期",
	"水表读数", "电表读数", "燃气表读数", "抄表时间", "备注",
}

const (
	meterRecordImportMaxRows   = importPreviewMaxRows
	meterRecordImportMaxNote   = 500
	meterRecordImportTemplate  = "租房管理-抄表记录导入模板.xlsx"
	meterRecordImportFileError = "仅支持 .xlsx 或 .csv 文件（Excel 请另存为 .xlsx 或 CSV）"
)

type meterRecordImportDetectedColumn struct {
	Field  string `json:"field"`
	Header string `json:"header"`
}

type meterRecordImportPreviewSummary struct {
	Total   int `json:"total"`
	Valid   int `json:"valid"`
	Invalid int `json:"invalid"`
	New     int `json:"new"`
	Update  int `json:"update"`
}

type meterRecordImportPreviewRow struct {
	Line      int      `json:"line"`
	RoomID    uint     `json:"room_id"`
	RoomLabel string   `json:"room_label"`
	Period    string   `json:"period"`
	ReadAt    string   `json:"read_at"`
	Existing  bool     `json:"existing"`
	Water     *float64 `json:"water"`
	Elec      *float64 `json:"elec"`
	Gas       *float64 `json:"gas"`
	Note      string   `json:"note"`
	Errors    []string `json:"errors"`
}

type meterRecordImportPreview struct {
	Summary  meterRecordImportPreviewSummary   `json:"summary"`
	Detected []meterRecordImportDetectedColumn `json:"detected"`
	Rows     []meterRecordImportPreviewRow     `json:"rows"`
}

type meterRecordImportFailure struct {
	Line      int    `json:"line"`
	RoomLabel string `json:"room_label"`
	Reason    string `json:"reason"`
}

type meterRecordImportCommitResult struct {
	Created int                        `json:"created"`
	Updated int                        `json:"updated"`
	Total   int                        `json:"total"`
	Failed  []meterRecordImportFailure `json:"failed"`
}

type meterRecordImportParsedRow struct {
	Line           int
	RoomID         uint
	RoomLabel      string
	Period         string
	ReadAt         string
	ReadAtProvided bool
	Water          *float64
	Elec           *float64
	Gas            *float64
	Note           string
	NoteProvided   bool
	Existing       bool
	ExistingID     uint
	Errors         []string
}

func meterRecordImportKey(roomID uint, period string) string {
	return strconv.FormatUint(uint64(roomID), 10) + "|" + period
}

func recordRowEmpty(rec []string) bool {
	for _, cell := range rec {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

// normalizeMeterRecordHeader 在通用表头归一化基础上，去掉 Excel 里常见的单位后缀：
// 「电表(度)」「电表读数（kWh）」「水表读数吨」都能识别。
func normalizeMeterRecordHeader(cell string) string {
	norm := normalizeHeaderCell(cell)
	if norm == "" {
		return ""
	}
	if i := strings.Index(norm, "("); i > 0 && strings.HasSuffix(norm, ")") {
		base := strings.TrimSpace(norm[:i])
		if base != "" {
			norm = base
		}
	}
	for _, suffix := range []string{"kwh", "千瓦时", "立方米", "m³", "m3", "度", "吨", "方"} {
		if strings.HasSuffix(norm, suffix) && len(norm) > len(suffix)+1 {
			norm = strings.TrimSpace(strings.TrimSuffix(norm, suffix))
			break
		}
	}
	return norm
}

func hasMeterRecordImportHeader(idx map[string]int, col string) bool {
	_, ok := idx[col]
	return ok
}

func hasMeterRecordImportMeterColumn(idx map[string]int) bool {
	return hasMeterRecordImportHeader(idx, "水表读数") ||
		hasMeterRecordImportHeader(idx, "电表读数") ||
		hasMeterRecordImportHeader(idx, "燃气表读数")
}

func buildMeterRecordImportIndex(header []string) (map[string]int, map[string]string) {
	idx := make(map[string]int, len(meterRecordImportColumns))
	detected := make(map[string]string, len(meterRecordImportColumns))
	for i, cell := range header {
		norm := normalizeMeterRecordHeader(cell)
		if norm == "" {
			continue
		}
		for _, col := range meterRecordImportColumns {
			if _, exists := idx[col]; exists {
				continue
			}
			if headerMatchesColumn(norm, col) {
				idx[col] = i
				detected[col] = strings.TrimSpace(cell)
				break
			}
		}
	}
	return idx, detected
}

func findMeterRecordImportHeader(records [][]string) (int, map[string]int, map[string]string, error) {
	nonEmpty := 0
	for i := 0; i < len(records) && nonEmpty < 10; i++ {
		if recordRowEmpty(records[i]) {
			continue
		}
		nonEmpty++
		idx, detected := buildMeterRecordImportIndex(records[i])
		hasRoom := hasMeterRecordImportHeader(idx, "房号") || hasMeterRecordImportHeader(idx, "房源ID")
		if hasRoom && hasMeterRecordImportMeterColumn(idx) {
			return i, idx, detected, nil
		}
	}
	first := []string(nil)
	for _, rec := range records {
		if !recordRowEmpty(rec) {
			first = rec
			break
		}
	}
	if first == nil {
		return -1, nil, nil, errCSV("文件为空，请填写表头和抄表数据后再导入")
	}
	idx, _ := buildMeterRecordImportIndex(first)
	if !hasMeterRecordImportHeader(idx, "房号") && !hasMeterRecordImportHeader(idx, "房源ID") {
		return -1, nil, nil, errCSV(fmt.Sprintf("表头缺少「房号」列（也可用「房源ID」）。请确认第一行是表头；当前表头为：%s",
			headerSummary(first)))
	}
	if !hasMeterRecordImportMeterColumn(idx) {
		return -1, nil, nil, errCSV(fmt.Sprintf("表头至少需要「水表读数」「电表读数」「燃气表读数」中的一列；当前表头为：%s",
			headerSummary(first)))
	}
	return -1, nil, nil, errCSV(fmt.Sprintf("未找到可识别的表头行，请把表头放在前 10 个非空行内；当前首个非空行为：%s", headerSummary(first)))
}

func meterRecordImportCell(rec []string, idx map[string]int, col string) string {
	i, ok := idx[col]
	if !ok || i < 0 || i >= len(rec) {
		return ""
	}
	return strings.TrimSpace(rec[i])
}

// meterRecordImportRowHasData 判断数据行是否真的填了内容。
// 模板会带出当前台账的全部房源；现场只填了其中几间时，其余只有房号、
// 读数/抄表时间/备注都空着的行必须自动跳过，不能算成错误行。
func meterRecordImportRowHasData(rec []string, idx map[string]int) bool {
	for _, col := range []string{"水表读数", "电表读数", "燃气表读数", "抄表时间", "备注"} {
		if meterRecordImportCell(rec, idx, col) != "" {
			return true
		}
	}
	return false
}

// parseMeterRecordNumber 比下月抄表严格解析更宽容一点：允许千分位逗号和常见单位后缀。
func parseMeterRecordNumber(label, raw string) (float64, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false, nil
	}
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, "，", "")
	s = strings.TrimSpace(s)
	lower := strings.ToLower(s)
	for _, suffix := range []string{"kwh", "千瓦时", "立方米", "m³", "m3", "度", "吨", "方"} {
		if strings.HasSuffix(lower, strings.ToLower(suffix)) {
			trimmed := strings.TrimSpace(s[:len(s)-len(suffix)])
			if trimmed != "" {
				s = trimmed
				lower = strings.ToLower(s)
			}
			break
		}
	}
	return parseMeterImportNumber(label+"读数", s)
}

func parseMeterRecordReading(label, raw string, enabled bool) (*float64, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ""
	}
	if !enabled {
		return nil, fmt.Sprintf("当前台账未启用%s，请先开启或不要填写该项读数", label)
	}
	value, present, err := parseMeterRecordNumber(label, raw)
	if err != nil {
		return nil, err.Error()
	}
	if !present {
		return nil, ""
	}
	return &value, ""
}

func sameMeterRecordText(a, b string) bool {
	return normalizeHeaderCell(a) == normalizeHeaderCell(b)
}

// parseMeterRecordRoomID 解析表格里的房源ID。
// Excel 数值单元格偶尔会把整数读成 12.0 / 12.00，这类写法也按 12 处理；
// 负数、0、小数部分非 0 或非数字内容一律拒绝，避免误匹配到别的房源。
func parseMeterRecordRoomID(raw string) (uint, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if id, err := strconv.ParseUint(s, 10, 64); err == nil && id > 0 && id <= uint64(^uint(0)) {
		return uint(id), true
	}
	if dot := strings.IndexByte(s, '.'); dot > 0 && dot < len(s)-1 {
		fraction := s[dot+1:]
		allZero := true
		for i := 0; i < len(fraction); i++ {
			if fraction[i] != '0' {
				allZero = false
				break
			}
		}
		if allZero {
			if id, err := strconv.ParseUint(s[:dot], 10, 64); err == nil && id > 0 && id <= uint64(^uint(0)) {
				return uint(id), true
			}
		}
	}
	return 0, false
}

func matchMeterRecordRoom(byID map[uint]Room, byNo map[string][]Room, idRaw, roomNoRaw, communityRaw, buildingRaw, unitRaw string) (Room, string) {
	if idRaw != "" {
		id, ok := parseMeterRecordRoomID(idRaw)
		if !ok {
			return Room{}, fmt.Sprintf("房源ID「%s」不是有效的正整数（请核对是否填错列）", idRaw)
		}
		room, ok := byID[id]
		if !ok {
			return Room{}, fmt.Sprintf("房源ID %s 不存在或不属于当前台账", idRaw)
		}
		if (roomNoRaw != "" && !sameMeterRecordText(roomNoRaw, room.RoomNo)) ||
			(communityRaw != "" && !sameMeterRecordText(communityRaw, room.Community)) ||
			(buildingRaw != "" && !sameMeterRecordText(buildingRaw, room.Building)) ||
			(unitRaw != "" && !sameMeterRecordText(unitRaw, room.Unit)) {
			return Room{}, "房源ID 与填写的房号/小区/楼栋/单元不一致，请核对"
		}
		return room, ""
	}
	if roomNoRaw == "" {
		return Room{}, "房号不能为空（或填写房源ID）"
	}
	all := byNo[normalizeHeaderCell(roomNoRaw)]
	if len(all) == 0 {
		return Room{}, fmt.Sprintf("房源不存在或不属于当前台账（房号 %s）", roomNoRaw)
	}
	filtered := make([]Room, 0, len(all))
	for _, room := range all {
		if communityRaw != "" && !sameMeterRecordText(communityRaw, room.Community) {
			continue
		}
		if buildingRaw != "" && !sameMeterRecordText(buildingRaw, room.Building) {
			continue
		}
		if unitRaw != "" && !sameMeterRecordText(unitRaw, room.Unit) {
			continue
		}
		filtered = append(filtered, room)
	}
	if len(filtered) == 0 {
		return Room{}, fmt.Sprintf("房号 %s 与填写的小区/楼栋/单元不匹配，请核对", roomNoRaw)
	}
	if len(filtered) > 1 {
		return Room{}, fmt.Sprintf("房号 %s 匹配到多套房源，请补充小区/楼栋/单元列区分", roomNoRaw)
	}
	return filtered[0], ""
}

func fallbackImportRoomLabel(communityRaw, buildingRaw, unitRaw, roomNoRaw, idRaw string) string {
	parts := make([]string, 0, 5)
	for _, part := range []string{communityRaw, buildingRaw, unitRaw, roomNoRaw} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " ")
	}
	if idRaw != "" {
		return "房源ID " + idRaw
	}
	return "（未填房号）"
}

func loadMeterRecordsForImport(db *gorm.DB, ledgerID uint, roomIDs []uint) (map[string]MeterRecord, error) {
	out := make(map[string]MeterRecord, len(roomIDs))
	if len(roomIDs) == 0 {
		return out, nil
	}
	const chunkSize = 400
	for start := 0; start < len(roomIDs); start += chunkSize {
		end := start + chunkSize
		if end > len(roomIDs) {
			end = len(roomIDs)
		}
		q := db.Model(&MeterRecord{}).Where("room_id IN ?", roomIDs[start:end])
		if ledgerColumnReady(db, "meter_records") {
			q = q.Where("org_id = ?", ledgerID)
		}
		var recs []MeterRecord
		if err := q.Find(&recs).Error; err != nil {
			return nil, err
		}
		for _, rec := range recs {
			out[meterRecordImportKey(rec.RoomID, rec.Period)] = rec
		}
	}
	return out, nil
}

func parseMeterRecordImport(db *gorm.DB, ledgerID uint, defaultPeriod string, records [][]string, today string) (*meterRecordImportPreview, []meterRecordImportParsedRow, error) {
	headerIdx, idx, detected, err := findMeterRecordImportHeader(records)
	if err != nil {
		return nil, nil, err
	}

	type importLine struct {
		line int
		rec  []string
	}
	lines := make([]importLine, 0, len(records)-headerIdx-1)
	for i := headerIdx + 1; i < len(records); i++ {
		if recordRowEmpty(records[i]) || !meterRecordImportRowHasData(records[i], idx) {
			continue
		}
		lines = append(lines, importLine{line: i + 1, rec: records[i]})
	}
	if len(lines) == 0 {
		return nil, nil, errCSV("表格里没有可导入的抄表数据，请在读数、抄表时间或备注里至少填写一项后重新导入")
	}
	if len(lines) > meterRecordImportMaxRows {
		return nil, nil, errCSV(fmt.Sprintf("一次最多导入 %d 行，当前 %d 行；请在表格里拆分后分批导入", meterRecordImportMaxRows, len(lines)))
	}

	roomQuery := db.Model(&Room{})
	if ledgerColumnReady(db, "rooms") {
		roomQuery = roomQuery.Where("org_id = ?", ledgerID)
	}
	var rooms []Room
	if err := roomQuery.Find(&rooms).Error; err != nil {
		return nil, nil, err
	}
	byID := make(map[uint]Room, len(rooms))
	byNo := make(map[string][]Room, len(rooms))
	for _, room := range rooms {
		byID[room.ID] = room
		key := normalizeHeaderCell(room.RoomNo)
		if key != "" {
			byNo[key] = append(byNo[key], room)
		}
	}

	switches := meterSwitchesFor(db, ledgerID)
	parsed := make([]meterRecordImportParsedRow, 0, len(lines))
	roomIDs := make([]uint, 0, len(lines))
	seenRoomID := make(map[uint]bool, len(lines))
	for _, item := range lines {
		get := func(col string) string { return meterRecordImportCell(item.rec, idx, col) }
		idRaw, roomNoRaw := get("房源ID"), get("房号")
		communityRaw, buildingRaw, unitRaw := get("小区"), get("楼栋"), get("单元")
		row := meterRecordImportParsedRow{Line: item.line, Errors: make([]string, 0)}

		room, matchErr := matchMeterRecordRoom(byID, byNo, idRaw, roomNoRaw, communityRaw, buildingRaw, unitRaw)
		if matchErr != "" {
			row.Errors = append(row.Errors, matchErr)
			row.RoomLabel = fallbackImportRoomLabel(communityRaw, buildingRaw, unitRaw, roomNoRaw, idRaw)
		} else {
			row.RoomID = room.ID
			row.RoomLabel = roomLocationLabel(room)
			if !seenRoomID[room.ID] {
				seenRoomID[room.ID] = true
				roomIDs = append(roomIDs, room.ID)
			}
		}

		if period, ok := normalizeImportPeriod(get("账期"), defaultPeriod); !ok {
			row.Errors = append(row.Errors, "账期格式无法识别（可填 2026-12，留空使用默认账期）")
		} else {
			row.Period = period
		}

		if value, msg := parseMeterRecordReading("水表", get("水表读数"), switches.WaterEnabled); msg != "" {
			row.Errors = append(row.Errors, msg)
		} else {
			row.Water = value
		}
		if value, msg := parseMeterRecordReading("电表", get("电表读数"), switches.ElecEnabled); msg != "" {
			row.Errors = append(row.Errors, msg)
		} else {
			row.Elec = value
		}
		if value, msg := parseMeterRecordReading("燃气表", get("燃气表读数"), switches.GasEnabled); msg != "" {
			row.Errors = append(row.Errors, msg)
		} else {
			row.Gas = value
		}

		if rawReadAt := get("抄表时间"); rawReadAt != "" {
			if normalized, ok := normalizeImportMeterReadAt(rawReadAt); !ok {
				row.Errors = append(row.Errors, "抄表时间格式无法识别（可填 2026-12-26）")
			} else if isFutureReadAtDate(normalized) {
				row.Errors = append(row.Errors, "抄表时间不能晚于今天")
			} else {
				row.ReadAt = normalized
				row.ReadAtProvided = true
			}
		}
		if note := get("备注"); note != "" {
			if utf8.RuneCountInString(note) > meterRecordImportMaxNote {
				row.Errors = append(row.Errors, fmt.Sprintf("备注不能超过 %d 个字符", meterRecordImportMaxNote))
			} else {
				row.Note = note
				row.NoteProvided = true
			}
		}
		parsed = append(parsed, row)
	}

	existing, err := loadMeterRecordsForImport(db, ledgerID, roomIDs)
	if err != nil {
		return nil, nil, err
	}

	preview := &meterRecordImportPreview{
		Summary:  meterRecordImportPreviewSummary{Total: len(parsed)},
		Detected: make([]meterRecordImportDetectedColumn, 0, len(detected)),
		Rows:     make([]meterRecordImportPreviewRow, 0, len(parsed)),
	}
	for _, field := range meterRecordImportColumns {
		if header, ok := detected[field]; ok {
			preview.Detected = append(preview.Detected, meterRecordImportDetectedColumn{Field: field, Header: header})
		}
	}

	seenRows := make(map[string]int, len(parsed))
	for i := range parsed {
		row := &parsed[i]
		key := ""
		if row.RoomID > 0 && row.Period != "" {
			key = meterRecordImportKey(row.RoomID, row.Period)
			if rec, ok := existing[key]; ok {
				row.Existing = true
				row.ExistingID = rec.ID
			}
		}
		if len(row.Errors) == 0 {
			if row.Existing {
				if row.Water == nil && row.Elec == nil && row.Gas == nil && !row.ReadAtProvided && !row.NoteProvided {
					row.Errors = append(row.Errors, "没有可导入的内容：请填写至少一项表读数、抄表时间或备注")
				}
			} else if row.Water == nil && row.Elec == nil && row.Gas == nil {
				row.Errors = append(row.Errors, "至少填写一项表读数（水表读数、电表读数或燃气表读数）")
			}
		}
		if len(row.Errors) == 0 && key != "" {
			if firstLine, dup := seenRows[key]; dup {
				row.Errors = append(row.Errors, fmt.Sprintf("与第 %d 行重复（同一房间、同一账期），该行不导入", firstLine))
			} else {
				seenRows[key] = row.Line
			}
		}

		if !row.ReadAtProvided {
			if row.Existing && key != "" {
				row.ReadAt = existing[key].ReadAt
			} else if !row.Existing {
				row.ReadAt = today
			}
		}

		rowErrors := make([]string, len(row.Errors))
		copy(rowErrors, row.Errors)
		preview.Rows = append(preview.Rows, meterRecordImportPreviewRow{
			Line:      row.Line,
			RoomID:    row.RoomID,
			RoomLabel: row.RoomLabel,
			Period:    row.Period,
			ReadAt:    row.ReadAt,
			Existing:  row.Existing,
			Water:     row.Water,
			Elec:      row.Elec,
			Gas:       row.Gas,
			Note:      row.Note,
			Errors:    rowErrors,
		})
		if len(row.Errors) > 0 {
			preview.Summary.Invalid++
			continue
		}
		preview.Summary.Valid++
		if row.Existing {
			preview.Summary.Update++
		} else {
			preview.Summary.New++
		}
	}
	return preview, parsed, nil
}

func readMeterRecordImportRecords(c *gin.Context) ([][]string, error) {
	fileHeader, err := c.FormFile("file")
	if err != nil {
		return nil, errCSV("请选择要导入的 Excel 或 CSV 文件")
	}
	name := strings.ToLower(strings.TrimSpace(fileHeader.Filename))
	if !strings.HasSuffix(name, ".xlsx") && !strings.HasSuffix(name, ".csv") {
		return nil, errCSV(meterRecordImportFileError)
	}
	if fileHeader.Size <= 0 {
		return nil, errCSV("导入文件为空，请检查后重新选择")
	}
	if fileHeader.Size > maxImportBytes {
		return nil, errCSV("导入文件不能超过 2MB，请拆分后分批导入")
	}
	f, err := fileHeader.Open()
	if err != nil {
		return nil, errCSV("读取导入文件失败，请重新选择")
	}
	defer f.Close()
	records, err := readImportRecords(f)
	if err != nil {
		return nil, errCSV(err.Error())
	}
	return records, nil
}

func respondMeterRecordImportError(c *gin.Context, err error, internalMsg string) {
	var csvErr *csvError
	if errors.As(err, &csvErr) {
		response.ErrorBadRequest(c, err.Error())
		return
	}
	logger.Error("%s: %v", internalMsg, err)
	response.ErrorInternal(c, internalMsg)
}

func sortRoomsForTemplate(rooms []Room) {
	sort.Slice(rooms, func(i, j int) bool {
		a, b := rooms[i], rooms[j]
		for _, pair := range [][2]string{
			{a.Community, b.Community}, {a.Building, b.Building}, {a.Unit, b.Unit},
			{a.RoomNo, b.RoomNo},
		} {
			if pair[0] != pair[1] {
				return pair[0] < pair[1]
			}
		}
		return a.ID < b.ID
	})
}

func handleMeterRecordImportTemplate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ledgerID, ok := meterImportTargetLedger(c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, ledgerID, ModuleMeters, PermView) {
			return
		}
		period := strings.TrimSpace(c.Query("period"))
		if !isValidPeriod(period) {
			period = time.Now().Format("2006-01")
		}
		q := db.Model(&Room{})
		if ledgerColumnReady(db, "rooms") {
			q = q.Where("org_id = ?", ledgerID)
		}
		var rooms []Room
		if err := q.Find(&rooms).Error; err != nil {
			logger.Error("生成抄表记录导入模板失败 ledger=%d: %v", ledgerID, err)
			response.ErrorInternal(c, "生成导入模板失败")
			return
		}
		sortRoomsForTemplate(rooms)
		rows := make([][]string, 0, len(rooms)+1)
		rows = append(rows, append([]string(nil), meterRecordImportColumns...))
		for _, room := range rooms {
			rows = append(rows, []string{
				strconv.FormatUint(uint64(room.ID), 10), room.Community, room.Building, room.Unit,
				room.RoomNo, period, "", "", "", "", "",
			})
		}
		writeXLSX(c, meterRecordImportTemplate, rows)
	}
}

func handleMeterRecordImportPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ledgerID, ok := meterImportTargetLedger(c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, ledgerID, ModuleMeters, PermEdit) {
			return
		}
		defaultPeriod := strings.TrimSpace(c.Query("period"))
		if !isValidPeriod(defaultPeriod) {
			response.ErrorBadRequest(c, "默认账期格式应为 YYYY-MM")
			return
		}
		records, err := readMeterRecordImportRecords(c)
		if err != nil {
			respondMeterRecordImportError(c, err, "读取抄表导入文件失败")
			return
		}
		preview, _, err := parseMeterRecordImport(db, ledgerID, defaultPeriod, records, time.Now().Format("2006-01-02"))
		if err != nil {
			respondMeterRecordImportError(c, err, "预览抄表记录导入失败")
			return
		}
		audit.Log(db, c, "rental_meter_record_import_preview", "meter_record", 0,
			fmt.Sprintf("台账 %d，共 %d 行，可导入 %d 行，有错误 %d 行",
				ledgerID, preview.Summary.Total, preview.Summary.Valid, preview.Summary.Invalid))
		response.Success(c, preview)
	}
}

func handleMeterRecordImportCommit(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ledgerID, ok := meterImportTargetLedger(c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, ledgerID, ModuleMeters, PermEdit) {
			return
		}
		defaultPeriod := strings.TrimSpace(c.Query("period"))
		if !isValidPeriod(defaultPeriod) {
			response.ErrorBadRequest(c, "默认账期格式应为 YYYY-MM")
			return
		}
		records, err := readMeterRecordImportRecords(c)
		if err != nil {
			respondMeterRecordImportError(c, err, "读取抄表导入文件失败")
			return
		}
		preview, parsed, err := parseMeterRecordImport(db, ledgerID, defaultPeriod, records, time.Now().Format("2006-01-02"))
		if err != nil {
			respondMeterRecordImportError(c, err, "预览抄表记录导入失败")
			return
		}
		if preview.Summary.Valid == 0 {
			response.ErrorBadRequest(c, "没有可导入的有效行，请根据预览中的错误修改表格后重试")
			return
		}

		result := meterRecordImportCommitResult{
			Total:  preview.Summary.Total,
			Failed: make([]meterRecordImportFailure, 0),
		}
		valid := make([]meterRecordImportParsedRow, 0, preview.Summary.Valid)
		roomIDs := make([]uint, 0, preview.Summary.Valid)
		seenRoom := make(map[uint]bool, preview.Summary.Valid)
		for _, row := range parsed {
			if len(row.Errors) > 0 {
				result.Failed = append(result.Failed, meterRecordImportFailure{
					Line: row.Line, RoomLabel: row.RoomLabel, Reason: strings.Join(row.Errors, "；"),
				})
				continue
			}
			valid = append(valid, row)
			if row.RoomID > 0 && !seenRoom[row.RoomID] {
				seenRoom[row.RoomID] = true
				roomIDs = append(roomIDs, row.RoomID)
			}
		}

		err = withImmediateTx(db, func(tx *gorm.DB) error {
			// 事务内复核房源仍属于该台账，避免预览后房源被删/被移走时写到错误位置。
			rooms := make(map[uint]Room, len(roomIDs))
			const chunkSize = 400
			for start := 0; start < len(roomIDs); start += chunkSize {
				end := start + chunkSize
				if end > len(roomIDs) {
					end = len(roomIDs)
				}
				q := tx.Model(&Room{}).Where("id IN ?", roomIDs[start:end])
				if ledgerColumnReady(tx, "rooms") {
					q = q.Where("org_id = ?", ledgerID)
				}
				var rr []Room
				if err := q.Find(&rr).Error; err != nil {
					return err
				}
				for _, r := range rr {
					rooms[r.ID] = r
				}
			}
			for _, row := range valid {
				if _, exists := rooms[row.RoomID]; !exists {
					result.Failed = append(result.Failed, meterRecordImportFailure{
						Line: row.Line, RoomLabel: row.RoomLabel, Reason: "房源已不存在或不属于当前台账",
					})
					continue
				}
				var rec MeterRecord
				q := tx.Where("room_id = ? AND period = ?", row.RoomID, row.Period)
				if ledgerColumnReady(tx, "meter_records") {
					q = q.Where("org_id = ?", ledgerID)
				}
				err := q.First(&rec).Error
				switch {
				case err == nil:
					if row.Water != nil {
						rec.Water = *row.Water
					}
					if row.Elec != nil {
						rec.Elec = *row.Elec
					}
					if row.Gas != nil {
						rec.Gas = *row.Gas
					}
					if row.ReadAtProvided {
						rec.ReadAt = row.ReadAt
					}
					if row.NoteProvided {
						rec.Note = row.Note
					}
					rec.AutoSettled = false
					if err := tx.Save(&rec).Error; err != nil {
						return err
					}
					result.Updated++
				case errors.Is(err, gorm.ErrRecordNotFound):
					rec = MeterRecord{
						UserID: currentUserID(c), LedgerID: ledgerID, RoomID: row.RoomID, Period: row.Period,
						ReadAt: row.ReadAt, Water: float64PtrValue(row.Water), Elec: float64PtrValue(row.Elec),
						Gas: float64PtrValue(row.Gas), Note: row.Note,
					}
					if err := tx.Create(&rec).Error; err != nil {
						return err
					}
					result.Created++
				default:
					return err
				}
			}
			return nil
		})
		if err != nil {
			logger.Error("提交抄表记录导入失败 ledger=%d: %v", ledgerID, err)
			response.ErrorInternal(c, "导入抄表记录失败，未写入任何数据")
			return
		}
		audit.Log(db, c, "rental_meter_record_import", "meter_record", 0,
			fmt.Sprintf("台账 %d，共 %d 行，新增 %d 条，更新 %d 条，未导入 %d 条",
				ledgerID, result.Total, result.Created, result.Updated, len(result.Failed)))
		response.Success(c, result)
	}
}
