package rental

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 导入日期/账期的统一解析（2026-12-26 粉丝反馈「抄表导出再原样导入报日期格式不对」）。
//
// 约束：
//   - 系统导出统一写 YYYY-MM / YYYY-MM-DD（见 utils/datetime.ts 与 date-time-format 记忆），
//     导入必须原样接受这些格式；
//   - 用户用 Excel/WPS 打开再另存后，同一格可能变成 2026/12/26、2026年12月26日、
//     2026/12/26 0:00:00、2026.12.26 或日期序列号，也必须能识别；
//   - 识别结果统一归一成 YYYY-MM-DD / YYYY-MM，后续落库与前端显示只有一种格式。
var (
	importFullDatePattern = regexp.MustCompile(`^(\d{4})\s*(?:[-/.]|年)\s*(\d{1,2})\s*(?:[-/.]|月)\s*(\d{1,2})\s*日?(.*)$`)
	importMonthPattern    = regexp.MustCompile(`^(\d{4})\s*[-/.年]\s*(\d{1,2})\s*月?(.*)$`)
	importCompactDatePat  = regexp.MustCompile(`^(\d{4})(\d{2})(\d{2})$`)
	importCompactMonthPat = regexp.MustCompile(`^(\d{4})(\d{2})$`)
	importClockPattern    = regexp.MustCompile(`^(\d{1,2}):(\d{2})(?::(\d{2})(?:\.\d+)?)?(?:\s*(?:Z|z|[+-]\d{2}:?\d{2}))?$`)
)

// normalizeImportDate 把表格里的日期归一成 YYYY-MM-DD。
// 支持 YYYY-MM-DD、YYYY/M/D、YYYY.M.D、YYYY年M月D日（可带时间与时区）、
// 紧凑 YYYYMMDD、常见英文月名格式与 Excel 日期序列号。
func normalizeImportDate(raw string) (string, bool) {
	value := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if value == "" {
		return "", false
	}
	if m := importFullDatePattern.FindStringSubmatch(value); m != nil {
		if !validImportDateTail(m[4]) {
			return "", false
		}
		return normalizeImportYMD(m[1], m[2], m[3])
	}
	if m := importCompactDatePat.FindStringSubmatch(value); m != nil {
		return normalizeImportYMD(m[1], m[2], m[3])
	}
	for _, layout := range []string{
		"2006-01-02", "2006-1-2", "2006/01/02", "2006/1/2",
		"02-Jan-2006", "2-Jan-2006", "2006-Jan-02",
		"Jan 2, 2006", "January 2, 2006",
	} {
		if t, err := time.ParseInLocation(layout, value, time.Local); err == nil &&
			t.Year() >= 1900 && t.Year() <= 2100 {
			return t.Format("2006-01-02"), true
		}
	}
	if t, ok := parseExcelDateSerial(value); ok && t.Year() >= 1970 && t.Year() <= 2100 {
		return t.Format("2006-01-02"), true
	}
	return "", false
}

// validImportDateTail 校验日期后面允许出现的内容：空，或 T/空格后的时间与时区。
// 拒绝「2026-12-26 乱写」这类夹带脏数据的内容。
func validImportDateTail(tail string) bool {
	tail = strings.TrimSpace(tail)
	if tail == "" {
		return true
	}
	if strings.HasPrefix(tail, "T") || strings.HasPrefix(tail, "t") {
		tail = tail[1:]
	}
	m := importClockPattern.FindStringSubmatch(tail)
	if m == nil {
		return false
	}
	hour, _ := strconv.Atoi(m[1])
	minute, _ := strconv.Atoi(m[2])
	second := 0
	if m[3] != "" {
		second, _ = strconv.Atoi(m[3])
	}
	return hour <= 23 && minute <= 59 && second <= 59
}

func normalizeImportYMD(yearRaw, monthRaw, dayRaw string) (string, bool) {
	year, errYear := strconv.Atoi(yearRaw)
	month, errMonth := strconv.Atoi(monthRaw)
	day, errDay := strconv.Atoi(dayRaw)
	if errYear != nil || errMonth != nil || errDay != nil {
		return "", false
	}
	if year < 1900 || year > 2100 || month < 1 || month > 12 || day < 1 || day > 31 {
		return "", false
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.Local)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return "", false
	}
	return fmt.Sprintf("%04d-%02d-%02d", year, month, day), true
}

// normalizeImportMonth 把表格里的账期归一成 YYYY-MM。
// 空格子沿用 defaultPeriod；非法值返回 false，由调用方回报原值与行号。
func normalizeImportMonth(raw, defaultPeriod string) (string, bool) {
	value := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if value == "" {
		return defaultPeriod, isValidPeriod(defaultPeriod)
	}
	// 带日期的写法（含「2026-12-01 00:00:00」）先校验完整日期再取年月。
	if importFullDatePattern.MatchString(value) {
		normalized, ok := normalizeImportDate(value)
		if !ok {
			return "", false
		}
		return normalized[:7], true
	}
	// 只有年月的写法：2026-12、2026/12、2026.12、2026年12月（可带时间）。
	if m := importMonthPattern.FindStringSubmatch(value); m != nil {
		if !validImportDateTail(m[3]) {
			return "", false
		}
		year, errYear := strconv.Atoi(m[1])
		month, errMonth := strconv.Atoi(m[2])
		if errYear != nil || errMonth != nil || year < 1900 || year > 2100 || month < 1 || month > 12 {
			return "", false
		}
		return fmt.Sprintf("%04d-%02d", year, month), true
	}
	// 紧凑年月：202612。
	if m := importCompactMonthPat.FindStringSubmatch(value); m != nil {
		year, _ := strconv.Atoi(m[1])
		month, _ := strconv.Atoi(m[2])
		if year >= 1900 && year <= 2100 && month >= 1 && month <= 12 {
			return fmt.Sprintf("%04d-%02d", year, month), true
		}
	}
	// 英文月名与年月：Dec-2026、Dec 2026、Dec-26（WPS 英文日期格式）。
	for _, layout := range []string{"Jan-2006", "Jan 2006", "January 2006", "Jan-06", "Jan 06"} {
		if t, err := time.ParseInLocation(layout, value, time.Local); err == nil &&
			t.Year() >= 1900 && t.Year() <= 2100 {
			return t.Format("2006-01"), true
		}
	}
	// Excel 1900 日期序列号（仅纯数字/小数，已排除上面的年月写法，避免 2026.12 被误当序列号）。
	if t, ok := parseExcelDateSerial(value); ok && t.Year() >= 1970 && t.Year() <= 2100 {
		return t.Format("2006-01"), true
	}
	return "", false
}
