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
	"strings"
	"time"
)

// anchorDayClamp 把锚点日收进 1-28：29-31 在部分月份不存在，会造成区间歧义。
func anchorDayClamp(day int) int {
	if day < 1 {
		return 1
	}
	if day > payDayMax {
		return payDayMax
	}
	return day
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
