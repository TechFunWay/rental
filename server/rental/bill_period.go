package rental

// bill_period.go — 账期覆盖区间按「出账日锚点」计算（2026-12-03 用户需求）。
//
// 用户原话：「人家 10 月 16 号入住的，按月收费的话是 11 月 16 日收、12 月 16 日收，
// 而不是从 1 号到月底。当然也有住不满月的，比如工厂的房间，流动比较大，
// 所以周期支持灵活设置，账单按周期计算」。
//
// 口径：
//   - 账期 Period 仍是 YYYY-MM（保持唯一索引 (org_id, room_id, period) 与抄表台账不变），
//     它代表「这一期从哪个自然月开始」；
//   - 真正的计费区间由 CoverageStart / CoverageEnd 决定，按锚点日算：
//     锚点 16、周期 1 个月 → 2026-10 期覆盖 2026-10-16 ~ 2026-11-15；
//     锚点 16、周期 3 个月 → 2026-10 期覆盖 2026-10-16 ~ 2027-01-15。
//   - 锚点日 1 = 老行为（整月），存量数据与历史账单完全不变。

import (
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// anchorDayMax 出账日锚点仍限制 1-28：锚点决定整个计费区间的起止日，
// 29-31 在部分月份不存在会造成区间歧义（缴费日则允许到 31，见 payDayMax）。
const anchorDayMax = 28

// anchorDayClamp 把锚点日收进 1-28：29-31 在部分月份不存在，会造成区间歧义。
func anchorDayClamp(day int) int {
	if day < 1 {
		return 1
	}
	if day > anchorDayMax {
		return anchorDayMax
	}
	return day
}

// dateInMonth 取指定年月的第 day 天；当月没有这一天时收回到该月最后一天。
// 用于缴费日 29-31：例如缴费日 31 号，2 月按 28/29 号提醒，4 月按 30 号。
func dateInMonth(year int, month time.Month, day int) time.Time {
	if day < 1 {
		day = 1
	}
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.Local).Day()
	if day > last {
		day = last
	}
	return time.Date(year, month, day, 0, 0, 0, 0, time.Local)
}

// coverageRange 按「账期 + 锚点日 + 周期月数」算出该期的实际计费区间。
//
// 返回 YYYY-MM-DD 两端（含首尾）。锚点 1 时返回整月区间（与改造前等价）。
// 结束日 = 起始日 + months 个月 - 1 天（区间含首尾，正好覆盖一个完整周期）。
func coverageRange(period string, anchorDay, months int) (string, string) {
	anchorDay = anchorDayClamp(anchorDay)
	if months < 1 {
		months = 1
	}
	base, err := parsePeriod(period)
	if err != nil {
		return period, period
	}
	if anchorDay == 1 {
		// 老口径：保持 YYYY-MM 原样返回（存量账单、导出、单据全部按这个格式读，
		// 改成 YYYY-MM-DD 会波及所有既有断言与前端展示，没有必要）。
		// 覆盖区间用「账期 + (月数-1)」表示，与改造前完全一致。
		if months == 1 {
			return period, period
		}
		return period, addMonths(period, months-1)
	}
	// 锚点日模式：起始 = 本月锚点日；结束 = 起始 + months 个月 - 1 天。
	start := time.Date(base.Year(), base.Month(), anchorDay, 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, months, 0).AddDate(0, 0, -1)
	return start.Format("2006-01-02"), end.Format("2006-01-02")
}

// coverageDays 区间天数（含首尾）；任一端解析失败返回 0。
// 兼容 YYYY-MM（存量格式，按月两端各取整月首尾）与 YYYY-MM-DD（锚点模式）。
func coverageDays(start, end string) int {
	s, ok := parseCoverageDate(start, false)
	if !ok {
		return 0
	}
	e, ok := parseCoverageDate(end, true)
	if !ok {
		return 0
	}
	if e.Before(s) {
		return 0
	}
	return int(e.Sub(s).Hours()/24) + 1
}

// parseCoverageDate 解析区间端点：YYYY-MM-DD 原样；YYYY-MM 按 isEnd 取月初或月末。
func parseCoverageDate(v string, isEnd bool) (time.Time, bool) {
	v = strings.TrimSpace(v)
	if len(v) == 10 {
		t, err := time.ParseInLocation("2006-01-02", v, time.Local)
		return t, err == nil
	}
	if len(v) == 7 {
		t, err := time.ParseInLocation("2006-01", v, time.Local)
		if err != nil {
			return t, false
		}
		if isEnd {
			return t.AddDate(0, 1, 0).AddDate(0, 0, -1), true
		}
		return t, true
	}
	return time.Time{}, false
}

// monthDays 某月天数。
func monthDays(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.Local).Day()
}

// proratedRatio 不满整期时的折算比例 = 实际天数 / 整期天数。
//
// 用于「入住或退租不在锚点上」的场景（工厂宿舍流动大，住不满一个周期）：
// 固定费（租金/卫生费/管理费）按天折算，读数类费用本来就是按实际用量算，不折。
// 返回 0-1；整期或异常时返回 1（不折算，保持原金额）。
func proratedRatio(actualStart, actualEnd, fullStart, fullEnd string) float64 {
	full := coverageDays(fullStart, fullEnd)
	if full <= 0 {
		return 1
	}
	actual := coverageDays(actualStart, actualEnd)
	if actual <= 0 {
		return 0
	}
	if actual >= full {
		return 1
	}
	return float64(actual) / float64(full)
}

// coverageStartOf / coverageEndOf 从账单快照里取区间；老账单只有 YYYY-MM 时
// 回退成整月，保证历史数据仍能正确显示与计算。
func coverageStartOf(b Bill) string {
	if len(b.CoverageStart) == 10 {
		return b.CoverageStart
	}
	if b.CoverageStart != "" {
		return coverageStartFromPeriod(b.CoverageStart)
	}
	return coverageStartFromPeriod(b.Period)
}

func coverageEndOf(b Bill) string {
	if len(b.CoverageEnd) == 10 {
		return b.CoverageEnd
	}
	if b.CoverageEnd != "" {
		return coverageEndFromPeriod(b.CoverageEnd)
	}
	return coverageEndFromPeriod(b.Period)
}

func coverageStartFromPeriod(p string) string {
	if len(p) == 7 {
		return p + "-01"
	}
	return p
}

func coverageEndFromPeriod(p string) string {
	if len(p) != 7 {
		return p
	}
	t, err := parsePeriod(p)
	if err != nil {
		return p
	}
	return t.AddDate(0, 1, 0).AddDate(0, 0, -1).Format("2006-01-02")
}

// parseCalculationMode 校验逐单计费方式；空值按 auto，兼容老账单与老客户端。
func parseCalculationMode(v string) (string, bool) {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case "", calculationModeAuto:
		return calculationModeAuto, true
	case calculationModeDailyActual, calculationModeDaily30, calculationModeManual:
		return strings.TrimSpace(strings.ToLower(v)), true
	default:
		return "", false
	}
}

func normalizeCalculationMode(v string) string {
	mode, ok := parseCalculationMode(v)
	if !ok {
		return calculationModeAuto
	}
	return mode
}

// defaultBillCoverage 按账单快照的锚点与周期给出默认覆盖区间。修改账期但没有
// 显式传区间时使用它，避免旧 coverage 留在原月份导致 period 与起始月不一致。
func defaultBillCoverage(db *gorm.DB, room *Room, bill *Bill, period string) (string, string) {
	anchor := anchorDayClamp(bill.BillingAnchorDay)
	months := cycleMonths(bill.PayCycle)
	if !bill.CycleBilling && !fixedItemDue(db, room, period) {
		months = 1
	}
	return coverageRange(period, anchor, months)
}

// applyBillCoverageRequest 处理 period / coverage_* / calculation_mode，并统一做
// 区间合法性、同房同台账不重叠、已收款账单禁改区间校验。
func applyBillCoverageRequest(db *gorm.DB, room *Room, bill *Bill, req *billRequest, excludeID uint) (coverageChanged, modeChanged bool, err error) {
	if !isValidPeriod(req.Period) {
		return false, false, fmt.Errorf("账期格式应为 YYYY-MM")
	}
	oldPeriod := bill.Period
	oldStart, oldEnd := coverageStartOf(*bill), coverageEndOf(*bill)
	oldMode := normalizeCalculationMode(bill.CalculationMode)

	bill.Period = req.Period
	if req.CalculationMode != nil {
		mode, ok := parseCalculationMode(*req.CalculationMode)
		if !ok {
			return false, false, fmt.Errorf("计费方式无效，应为 auto、daily_actual、daily_30 或 manual")
		}
		bill.CalculationMode = mode
	} else if bill.CalculationMode == "" {
		bill.CalculationMode = calculationModeAuto
	}
	modeChanged = normalizeCalculationMode(bill.CalculationMode) != oldMode

	if req.CoverageStart != nil || req.CoverageEnd != nil {
		if req.CoverageStart == nil || req.CoverageEnd == nil {
			return false, false, fmt.Errorf("覆盖起始日与截止日必须同时填写")
		}
		bill.CoverageStart = strings.TrimSpace(*req.CoverageStart)
		bill.CoverageEnd = strings.TrimSpace(*req.CoverageEnd)
	} else if bill.CoverageStart == "" || bill.CoverageEnd == "" || bill.Period != oldPeriod {
		bill.CoverageStart, bill.CoverageEnd = defaultBillCoverage(db, room, bill, bill.Period)
	}

	if err := validateBillCoverage(db, bill, excludeID); err != nil {
		return false, false, err
	}
	coverageChanged = !sameCoverageRange(oldStart, oldEnd, coverageStartOf(*bill), coverageEndOf(*bill))
	if bill.PaidAmount > feeTolerance && coverageChanged {
		return false, false, fmt.Errorf("已收款账单不能修改覆盖区间")
	}
	return coverageChanged, modeChanged, nil
}

// validateBillCoverage 校验区间格式、起始月与账期一致，并拒绝同房同台账区间重叠。
func validateBillCoverage(db *gorm.DB, bill *Bill, excludeID uint) error {
	start := strings.TrimSpace(bill.CoverageStart)
	end := strings.TrimSpace(bill.CoverageEnd)
	if start == "" || end == "" {
		return fmt.Errorf("覆盖起始日与截止日不能为空")
	}
	s, ok := parseCoverageDate(start, false)
	if !ok {
		return fmt.Errorf("覆盖起始日格式应为 YYYY-MM-DD 或 YYYY-MM")
	}
	e, ok := parseCoverageDate(end, true)
	if !ok {
		return fmt.Errorf("覆盖截止日格式应为 YYYY-MM-DD 或 YYYY-MM")
	}
	if e.Before(s) {
		return fmt.Errorf("覆盖截止日不能早于起始日")
	}
	if s.Format("2006-01") != bill.Period {
		return fmt.Errorf("覆盖起始月必须与账期一致")
	}

	q := db.Model(&Bill{}).Where("room_id = ?", bill.RoomID)
	if ledgerColumnReady(db, "bills") {
		q = q.Where("org_id = ?", bill.LedgerID)
	}
	if excludeID > 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var others []Bill
	if err := q.Select("id", "period", "coverage_start", "coverage_end", "rent", "sanitation_fee", "management_fee", "cycle_billing", "calculation_mode").Find(&others).Error; err != nil {
		return err
	}
	for _, other := range others {
		if other.CoverageStart == "" || other.CoverageEnd == "" {
			continue
		}
		os, ok := parseCoverageDate(other.CoverageStart, false)
		if !ok {
			continue
		}
		oe, ok := parseCoverageDate(other.CoverageEnd, true)
		if !ok {
			continue
		}
		if !s.After(oe) && !e.Before(os) {
			// 兼容既有周期账：季/半年/年付锚点单覆盖 N 个月，期间仍会生成
			// auto 月账单（可只含水电，也可手工覆盖租金）。两类按设计重叠。
			if legacyMonthlyOverlayAllowed(bill, &other) {
				continue
			}
			return fmt.Errorf("覆盖区间与 %s 账单重叠", other.Period)
		}
	}
	return nil
}

func billHasFixedFees(b *Bill) bool {
	return b.Rent > feeTolerance || b.SanitationFee > feeTolerance || b.ManagementFee > feeTolerance
}

func legacyMonthlyOverlayAllowed(current, other *Bill) bool {
	monthlyOverlay := func(b *Bill) bool {
		return normalizeCalculationMode(b.CalculationMode) == calculationModeAuto &&
			!b.CycleBilling && coverageDays(b.CoverageStart, b.CoverageEnd) <= 31
	}
	return (monthlyOverlay(current) && billHasFixedFees(other)) || (monthlyOverlay(other) && billHasFixedFees(current))
}

func sameCoverageRange(aStart, aEnd, bStart, bEnd string) bool {
	as, aok := parseCoverageDate(aStart, false)
	ae, aok2 := parseCoverageDate(aEnd, true)
	bs, bok := parseCoverageDate(bStart, false)
	be, bok2 := parseCoverageDate(bEnd, true)
	if aok && aok2 && bok && bok2 {
		return as.Equal(bs) && ae.Equal(be)
	}
	return aStart == bStart && aEnd == bEnd
}
