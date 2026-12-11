package rental

// prorate.go — 出账日锚点下的首期/末期按天折算（2026-12-03 用户需求）。
//
// 用户原话：「人家 10 月 16 号入住的，按月收费的话是 11 月 16 日收、12 月 16 日收，
// 而不是从 1 号到月底。当然也有住不满月的，比如工厂的房间，流动比较大」。
//
// 口径：
//   - 正常锚点日入住：整期，不折算；
//   - 入住日不在锚点上：首期从入住日收到下一个锚点日前一天，固定费按实际天数
//     / 完整周期天数折算；下一期仍从锚点日开始，首尾连续、不重叠不留洞；
//   - 退租日不在期末：末期收到退租日，固定费按实际天数折算；
//   - 押金与按量水电气不折算。

import (
	"strings"
	"time"

	"gorm.io/gorm"
)

// tenantForBillPeriod 取该账期实际对应的租户。
//
// 优先取在租且居住区间与本账期相交的租户；真实退租后租户会 Active=false，
// 因此还要回退查「退租日覆盖本账期」的已退租租户，否则末期账单永远找不到人、
// 不会按天折算（旧实现只查 active，是真实使用中走不到的路径）。
func tenantForBillPeriod(db *gorm.DB, room *Room, fullStart, fullEnd string) *Tenant {
	tenants := activeRoomTenants(db, room.ID, roomLedgerRef(room))
	for i := range tenants {
		if tenantOverlaps(&tenants[i], fullStart, fullEnd) {
			return &tenants[i]
		}
	}
	var t Tenant
	q := db.Where("room_id = ? AND active = ?", room.ID, false)
	if ledgerColumnReady(db, "tenants") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	q = q.Where("move_out_date <> '' AND move_out_date >= ? AND (move_in_date = '' OR move_in_date <= ?)", fullStart, fullEnd)
	if err := q.Order("move_in_date DESC, id DESC").First(&t).Error; err == nil {
		return &t
	}
	return nil
}

func tenantOverlaps(t *Tenant, start, end string) bool {
	if t == nil {
		return false
	}
	moveIn := normalizeDate(t.MoveInDate)
	moveOut := normalizeDate(t.MoveOutDate)
	if moveIn != "" && moveIn > end {
		return false
	}
	if moveOut != "" && moveOut < start {
		return false
	}
	return true
}

// firstPartialPeriodEnd 入住日不在锚点上时，首期截止到「下一个锚点日前一天」。
// 入住日正好等于锚点时返回空串，表示首期就是完整周期。
func firstPartialPeriodEnd(moveIn string, anchorDay int) string {
	d, err := time.ParseInLocation("2006-01-02", moveIn, time.Local)
	if err != nil || d.Day() == anchorDayClamp(anchorDay) {
		return ""
	}
	next := time.Date(d.Year(), d.Month(), anchorDayClamp(anchorDay), 0, 0, 0, 0, time.Local)
	if !next.After(d) {
		next = next.AddDate(0, 1, 0)
	}
	return next.AddDate(0, 0, -1).Format("2006-01-02")
}

// applyOccupancyCoverage 用真实入住/退租日收窄覆盖区间并折算固定费。
// fullStart/fullEnd 是锚点周期原本的完整区间，折算分母始终用完整周期，
// 避免「首期本身是短周期，结果除以短周期导致不打折」的错误。
func applyOccupancyCoverage(db *gorm.DB, room *Room, b *Bill, fullStart, fullEnd string) {
	t := tenantForBillPeriod(db, room, fullStart, fullEnd)
	if t == nil {
		return
	}
	actualStart, actualEnd := fullStart, fullEnd
	if moveIn := normalizeDate(t.MoveInDate); moveIn != "" && moveIn > fullStart && moveIn <= fullEnd {
		actualStart = moveIn
		if end := firstPartialPeriodEnd(moveIn, b.anchorDay()); end != "" && end < actualEnd {
			actualEnd = end
		}
	}
	if moveOut := normalizeDate(t.MoveOutDate); moveOut != "" && moveOut < actualEnd && moveOut >= actualStart {
		actualEnd = moveOut
	}
	b.CoverageStart, b.CoverageEnd = actualStart, actualEnd
	prorateFixedFees(b, fullStart, fullEnd, actualStart, actualEnd)
}

// anchorDay 从账单覆盖区间反推锚点日；老账单/自然月回退 1。
func (b *Bill) anchorDay() int {
	if len(b.CoverageStart) == 10 {
		return anchorDayFromDate(b.CoverageStart)
	}
	return 1
}

// normalizeDate 取 YYYY-MM-DD 前 10 位；不合法返回空串。
func normalizeDate(v string) string {
	v = strings.TrimSpace(v)
	if len(v) < 10 {
		return ""
	}
	v = v[:10]
	if _, err := time.ParseInLocation("2006-01-02", v, time.Local); err != nil {
		return ""
	}
	return v
}

// anchorDayFromDate 从 YYYY-MM-DD 取「日」作为锚点（1-28 夹紧）。
func anchorDayFromDate(d string) int {
	if len(d) < 10 {
		return 1
	}
	t, err := time.ParseInLocation("2006-01-02", d, time.Local)
	if err != nil {
		return 1
	}
	return anchorDayClamp(t.Day())
}

// prorateFixedFees 按实际居住比例折算账单里的固定费项目。
// 押金（DepositFee）不折算：押金是入住时一次性收的整笔钱，与住几天无关。
func prorateFixedFees(b *Bill, fullStart, fullEnd, actualStart, actualEnd string) bool {
	ratio := proratedRatio(actualStart, actualEnd, fullStart, fullEnd)
	if ratio >= 1 {
		return false
	}
	if ratio < 0 {
		ratio = 0
	}
	b.Rent = round2(b.Rent * ratio)
	b.SanitationFee = round2(b.SanitationFee * ratio)
	b.ManagementFee = round2(b.ManagementFee * ratio)
	// 包月水费也是「按月」的固定费，住不满同样折算；按吨的走读数，不动。
	if normalizeWaterMode(b.WaterMode) == waterModeMonthly {
		b.WaterPrice = round2(b.WaterPrice * ratio)
	}
	return true
}

// applyDailyProration 按逐单选择的天数口径折算固定费。显式传入的费用是最终值，
// 优先级高于房间默认，因此 req 中对应的指针非 nil 时不用默认值重新折算。
func applyDailyProration(db *gorm.DB, room *Room, bill *Bill, req *billRequest) {
	if room == nil || req == nil {
		return
	}
	mode := normalizeCalculationMode(bill.CalculationMode)
	if mode != calculationModeDailyActual && mode != calculationModeDaily30 {
		return
	}
	months := cycleMonths(bill.PayCycle)
	anchor := bill.BillingAnchorDay
	if anchor <= 0 {
		anchor = anchorDayFromDate(coverageStartOf(*bill))
	}
	fullStart, fullEnd := coverageRange(bill.Period, anchor, months)
	actualDays := coverageDays(bill.CoverageStart, bill.CoverageEnd)
	denominator := coverageDays(fullStart, fullEnd)
	if mode == calculationModeDaily30 {
		denominator = 30 * months
	}
	if actualDays <= 0 || denominator <= 0 {
		return
	}
	ratio := float64(actualDays) / float64(denominator)
	fixedMonths := months
	if !bill.CycleBilling && !fixedItemDue(db, room, bill.Period) {
		fixedMonths = 0
	}
	if req.Rent == nil {
		bill.Rent = round2(room.DefaultRent * float64(fixedMonths) * ratio)
	}
	if req.SanitationFee == nil {
		bill.SanitationFee = round2(room.DefaultSanitationFee * float64(fixedMonths) * ratio)
	}
	if req.ManagementFee == nil {
		bill.ManagementFee = round2(room.DefaultManagementFee * float64(fixedMonths) * ratio)
	}
	if req.WaterPrice == nil && normalizeWaterMode(bill.WaterMode) == waterModeMonthly {
		waterMonths := 1
		if bill.CycleBilling {
			waterMonths = months
		}
		bill.WaterPrice = round2(waterAmountForMode(db, room, waterModeMonthly) * float64(waterMonths) * ratio)
	}
}
