// cycle.go — 缴费周期(月付/季付/半年付/年付)与缴费提醒的口径计算。
//
// 口径(2026-10-12 定调，issue #4 需求 1)：**账单仍然每月一张**，缴费周期
// 只决定"固定费项目多久收一次"——月付每 1 个月、季付每 3 个月、半年付每
// 6 个月、年付每 12 个月，账期与该房首张"含固定费"的账单月份对齐。
// 水/电/燃气（读数类）与包月水费恒按月收，不受周期放大；非锚点月的固定费
// 为 0（到期判断见 fees.go 的 fixedItemDue）。
// PayDay 是每期收租的"几号",配合 RemindDays(提前提醒天数)在总览与每日
// 推送中生成缴费提醒。
package rental

import (
	"math"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

// 缴费周期:monthly 月付(默认)、quarterly 季付、semiannual 半年付、annual 年付。
// 四者的覆盖月数见 cycleMonths；未知值一律降级为月付，老库里的
// quarterly 等存量值不受影响。
const (
	payCycleMonthly = "monthly"
	// payCycleBimonthly 两月付（2026-12-03 用户需求）：工厂宿舍等流动大的场景，
	// 两个月收一次。放在季付之前，保持「周期由短到长」的阅读顺序。
	payCycleBimonthly  = "bimonthly"
	payCycleQuarterly  = "quarterly"
	payCycleSemiannual = "semiannual"
	payCycleAnnual     = "annual"

	// 缴费日允许的取值范围:1-31 号,0 表示不启用缴费提醒（2026-12-24 粉丝反馈：
	// 原来卡在 28 号，29/30/31 号交租的租户没法设置）。当月没有这一天时
	// （如 2 月 30 号、4 月 31 号）按该月最后一天算。
	payDayMax = 31

	// 房间级提前提醒天数的取值范围;-1 表示跟随全局默认。
	remindDaysMin = -1
	remindDaysMax = 30

	// 全局默认提前提醒天数(系统配置 → 计费默认 → 缴费提前提醒天数)。
	defaultRemindDays = 3
)

// normalizePayCycle 规范化缴费周期,空值与未知值一律按月付处理。
// 四个已知周期原样返回；大小写与首尾空格在此不处理（那是 parsePayCycle
// 的职责：写库前先 parse，落库值本就是规范小写）。
func normalizePayCycle(cycle string) string {
	switch strings.TrimSpace(cycle) {
	case payCycleBimonthly:
		return payCycleBimonthly
	case payCycleQuarterly:
		return payCycleQuarterly
	case payCycleSemiannual:
		return payCycleSemiannual
	case payCycleAnnual:
		return payCycleAnnual
	default:
		return payCycleMonthly
	}
}

// cycleMonths 一个缴费周期覆盖的月数:月付 1、季付 3、半年付 6、年付 12。
// 未知周期经 normalizePayCycle 降级为月付，因此恒返回上表中的值。
func cycleMonths(cycle string) int {
	switch normalizePayCycle(cycle) {
	case payCycleBimonthly:
		return 2
	case payCycleQuarterly:
		return 3
	case payCycleSemiannual:
		return 6
	case payCycleAnnual:
		return 12
	default:
		return 1
	}
}

// cycleLabel 缴费周期的中文名(导出 CSV 与提醒文案用)。
func cycleLabel(cycle string) string {
	switch normalizePayCycle(cycle) {
	case payCycleBimonthly:
		return "两月付"
	case payCycleQuarterly:
		return "季付"
	case payCycleSemiannual:
		return "半年付"
	case payCycleAnnual:
		return "年付"
	default:
		return "月付"
	}
}

// parsePayCycle 解析用户输入("半年付"/"semiannual" 均可,大小写与首尾空格容忍),
// 未识别或未填写返回空串,由调用方决定缺省口径。
func parsePayCycle(v string) string {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case payCycleBimonthly, "两月付", "双月付":
		return payCycleBimonthly
	case payCycleQuarterly, "季付":
		return payCycleQuarterly
	case payCycleSemiannual, "半年付":
		return payCycleSemiannual
	case payCycleAnnual, "年付":
		return payCycleAnnual
	case payCycleMonthly, "月付":
		return payCycleMonthly
	default:
		return ""
	}
}

// coveredPeriodText 多月账单覆盖的月份区间文案(按该周期自身的月数算)：
// 季付 "2026-10 ~ 2026-12"、半年付 "2026-10 ~ 2027-03"、年付跨年同理；
// 月付返回单月账期本身。
func coveredPeriodText(period string, cycle string) string {
	months := cycleMonths(cycle)
	if months <= 1 {
		return period
	}
	return period + " ~ " + addMonths(period, months-1)
}

// parsePeriod 把 YYYY-MM 解析成当月 1 号零点。
func parsePeriod(p string) (time.Time, error) {
	return time.ParseInLocation("2006-01", p, time.Local)
}

// addMonths 账期加 n 个月(基于 1 号,不存在月末溢出问题);解析失败返回原值。
func addMonths(p string, n int) string {
	t, err := parsePeriod(p)
	if err != nil {
		return p
	}
	return t.AddDate(0, n, 0).Format("2006-01")
}

// monthsBetween 两个账期相差的月数(b 比 a 大多少个月,可为负)。
// 任一头解析失败返回 0。
func monthsBetween(a, b string) int {
	ta, err := parsePeriod(a)
	if err != nil {
		return 0
	}
	tb, err := parsePeriod(b)
	if err != nil {
		return 0
	}
	return (tb.Year()-ta.Year())*12 + int(tb.Month()) - int(ta.Month())
}

// lastBillPeriod 返回房间最近一张账单的账期;没有账单时 ok=false。
// v0.6.0：只在房间所属台账内找，别台账的同房号账单不能当作本期锚点。
func lastBillPeriod(db *gorm.DB, room *Room) (string, Bill, bool) {
	var last Bill
	q := db.Model(&Bill{}).Scopes(activeBillScope).Where("room_id = ?", room.ID)
	if ledgerColumnReady(db, "bills") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	if err := q.Order("period DESC").First(&last).Error; err != nil {
		return "", Bill{}, false
	}
	return last.Period, last, true
}

// onBillSchedule 判断房间在 period 这个月是否应出账。
//
// **默认恒为 true（账单每月出）**：收费项目按各自周期到期后，读数类（水/电/
// 燃气）与包月水费每月都要收，因此只要房间在租，每个月都可能有一张账单。
// 多月周期房（季付/半年付/年付）的非锚点月是"月账单"——只含水电等按月项目；
// 锚点月是"周期账单"——固定费一次收 N 个月（N = cycleMonths）。固定费项目
// 自身的到期判断见 fixedItemDue，这里不再按整单过滤，否则年付房的每月水电
// 就抄不了。
//
// **例外：整单按周期出账（cfg.CycleBilling）**。2026-12-01 粉丝反馈：季付
// 租客的水电费与抄表本来也是按季度的，每月给他开一张只含水电的单既不合约定、
// 也每月弹一次提醒。开启这个开关后，该房的账单改成「每个缴费周期一张」：
// 非锚点月整单不出（不出账也不提醒），锚点月一张单里房租与水电都按 N 个月算。
// 判定用与固定费同一套锚点规则（fixedItemDue），保证「哪个月出周期账单」与
// 「哪个月收房租」永远一致，不会出现两张单都收或都不收。
//
// 历史提醒：曾经有过按整单周期判断出账的 onBillScheduleLegacy（季付房非账单月
// 整单跳过），收费项目周期化后它已无用且最容易在改周期时漏改，已删除；本次
// 是按**租户显式开启**重新引入，默认关闭，存量用户行为不变。
func onBillSchedule(db *gorm.DB, room *Room, period string) bool {
	// 快路径：绝大多数房间没开这个开关，一次廉价的 COUNT 就返回，
	// 不必为「一键生成」的每一间房都跑一遍完整计费解析（那是 5~6 条查询）。
	if !roomCycleBillingOn(db, room) {
		return true
	}
	// 整单按周期：只有固定费到期的那几个月才出单（月付房恒 true）。
	return fixedItemDue(db, room, period)
}

// roomCycleBillingOn 该房是否有在租租户开启了「整单按缴费周期出账」。
// 台账过滤与 effectiveRoomBilling 同口径：跨台账的孤儿租户不能让别台账的房间
// 变成按周期出账。
func roomCycleBillingOn(db *gorm.DB, room *Room) bool {
	var n int64
	q := db.Model(&Tenant{}).
		Where("room_id = ? AND active = ? AND cycle_billing = ?", room.ID, true, true)
	if ledgerColumnReady(db, "tenants") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	return q.Count(&n).Error == nil && n > 0
}

// PaymentDueItem 缴费提醒的一行:仪表盘「缴费提醒」卡片与每日推送共用。
type PaymentDueItem struct {
	RoomID         uint    `json:"room_id"`
	RoomNo         string  `json:"room_no"`
	Community      string  `json:"community"`
	TenantName     string  `json:"tenant_name"`
	PayCycle       string  `json:"pay_cycle"`
	PayDay         int     `json:"pay_day"`
	Period         string  `json:"period"`          // 下一个待收账期
	Months         int     `json:"months"`          // 该账期覆盖的月数
	DueDate        string  `json:"due_date"`        // 缴费日 YYYY-MM-DD
	DaysLeft       int     `json:"days_left"`       // 距缴费日天数,负数=已过期
	ExpectedAmount float64 `json:"expected_amount"` // 预计应缴(固定费用×月数,水电按抄表另计)
	BillID         uint    `json:"bill_id"`         // 该账期已有账单 id,0=未开票
	// CycleBilling 该房是否「整单按缴费周期出账」：前端据此把「每月 X 号收」
	// 改写成「每季/每半年/每年 X 号收」，避免文案与实际节奏对不上。
	CycleBilling bool `json:"cycle_billing"`
}

// nextPaymentDue 计算房间下一次该收租的账期与缴费日;未启用提醒(生效缴费日
// =0)或没有在租租户时返回 nil。cfg 是该房生效的计费与缴费设置。
//
// 口径:取最近一张账单——未收清则它就是待收账期;已收清则下一期是
// 它加一个周期(下一期若也已收清,继续向后推进,兼容提前补账的场景);
// 没有任何账单时以待收账期为当前月。
func nextPaymentDue(db *gorm.DB, room *Room, cfg billingConfig, today time.Time) *PaymentDueItem {
	// 出账日锚点优先：设了锚点（>1）就按锚点日出账，不看缴费日是否启用。
	if cfg.AnchorDay <= 1 && (cfg.PayDay < 1 || cfg.PayDay > payDayMax) {
		return nil
	}
	// 归一到今天零点,让 DaysLeft 是精确的整天差(与租约到期提醒同口径)。
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, today.Location())
	var tenants int64
	tq := db.Model(&Tenant{}).Where("room_id = ? AND active = ?", room.ID, true)
	if ledgerColumnReady(db, "tenants") {
		// 在租判定限定同台账：跨台账孤儿租户不该让本台账的房产生缴费提醒。
		tq = tq.Where("org_id = ?", room.LedgerID)
	}
	tq.Count(&tenants)
	if tenants == 0 {
		return nil
	}

	months := cycleMonths(cfg.PayCycle)
	_, last, hasLast := lastBillPeriod(db, room)
	period := today.Format("2006-01")
	if !hasLast && cfg.AnchorDay > 1 {
		// 锚点模式从未开账时，首期待收账期是入住日所在月，不能直接取“当前月”。
		// 否则 10-16 入住、11-20 才首次打开提醒时，会跳过 10-16~11-15 首期。
		var first Tenant
		fq := db.Where("room_id = ? AND active = ?", room.ID, true)
		if ledgerColumnReady(db, "tenants") {
			fq = fq.Where("org_id = ?", room.LedgerID)
		}
		if err := fq.Where("move_in_date <> ''").Order("move_in_date ASC, id ASC").First(&first).Error; err == nil {
			period = first.MoveInDate[:7]
		}
	}
	if hasLast {
		// 最多向后推进 12 个账单，防止脏数据导致死循环。
		// 每期步长 = cycleMonths：月付最多推进 12 个月，年付每步 12 个月、
		// 12 步即 12 年，足够覆盖"提前补账到很久之后"的正常场景。
		for i := 0; i < 12; i++ {
			if last.Status != billStatusPaid {
				period = last.Period
				break
			}
			next := nextBillPeriodAfter(last, months)
			var nb Bill
			nq := db.Model(&Bill{}).Scopes(activeBillScope).Where("room_id = ? AND period = ?", room.ID, next)
			if ledgerColumnReady(db, "bills") {
				nq = nq.Where("org_id = ?", room.LedgerID)
			}
			if err := nq.First(&nb).Error; err != nil {
				period = next
				break
			}
			if nb.Status != billStatusPaid {
				period = next
				break
			}
			last = nb
		}
		// 全部已收清(推进 12 次仍未跳出):回到最近账单的下一期。
		if last.Status == billStatusPaid {
			period = nextBillPeriodAfter(last, months)
		}
	}

	due, err := parsePeriod(period)
	if err != nil {
		return nil
	}
	// 锚点模式的缴费日是“期末次日”：10-16~11-15 的账单在 11-16 收，
	// 11-16~12-15 的账单在 12-16 收，与用户原话一致。锚点为 1 的老数据仍按
	// 原缴费日算，行为不变。
	dueDay := cfg.PayDay
	var dueDate time.Time
	if cfg.AnchorDay > 1 {
		_, fullEnd := coverageRange(period, cfg.AnchorDay, months)
		if end, ok := parseCoverageDate(fullEnd, true); ok {
			dueDate = end.AddDate(0, 0, 1)
		}
	}
	if dueDate.IsZero() {
		dueDate = dateInMonth(due.Year(), due.Month(), dueDay)
	}

	item := &PaymentDueItem{
		RoomID:       room.ID,
		RoomNo:       room.RoomNo,
		Community:    room.Community,
		TenantName:   activeTenantNames(db, room.ID, room.LedgerID),
		PayCycle:     cfg.PayCycle,
		PayDay:       cfg.PayDay,
		Period:       period,
		Months:       months,
		DueDate:      dueDate.Format("2006-01-02"),
		DaysLeft:     int(dueDate.Sub(today).Hours() / 24),
		CycleBilling: cfg.CycleBilling,
	}
	item.ExpectedAmount = expectedBillAmount(db, room, cfg, period)
	var existing Bill
	eq := db.Model(&Bill{}).Scopes(activeBillScope).Where("room_id = ? AND period = ?", room.ID, period)
	if ledgerColumnReady(db, "bills") {
		eq = eq.Where("org_id = ?", room.LedgerID)
	}
	if err := eq.First(&existing).Error; err == nil {
		item.BillID = existing.ID
		// 含结转、自定义收费或合并欠账的账单使用真实应付；普通周期账单仍保留
		// 既有周期预计口径（例如年付中间月提醒展示整年固定费 + 当月包月水费）。
		if normalizeCalculationMode(existing.CalculationMode) == calculationModeManual ||
			existing.CarryIn != 0 || math.Abs(existing.ExtraAmount) > feeTolerance {
			item.ExpectedAmount = existing.Payable
		}
		if (cfg.AnchorDay > 1 || normalizeCalculationMode(existing.CalculationMode) == calculationModeManual) && len(existing.CoverageEnd) == 10 {
			if end, ok := parseCoverageDate(existing.CoverageEnd, true); ok {
				item.DueDate = end.AddDate(0, 0, 1).Format("2006-01-02")
				item.DaysLeft = int(end.AddDate(0, 0, 1).Sub(today).Hours() / 24)
			}
		}
	}
	return item
}

// nextBillPeriodAfter 下一张账单的账期：正常周期按 last.Period + months；
// 首期短周期（入住日不在锚点上）按实际覆盖结束日的次日推进，避免留洞。
func nextBillPeriodAfter(last Bill, months int) string {
	if last.BillingAnchorDay > 1 && len(last.CoverageStart) == 10 && len(last.CoverageEnd) == 10 {
		expectedStart, _ := coverageRange(last.Period, last.BillingAnchorDay, 1)
		if last.CoverageStart != expectedStart {
			if end, ok := parseCoverageDate(last.CoverageEnd, true); ok {
				return end.AddDate(0, 0, 1).Format("2006-01")
			}
		}
	}
	return addMonths(last.Period, months)
}

// expectedBillAmount 预计应缴:租金/卫生费/管理费等固定费项目按月数放大
// (月数 = 该房生效周期 cycleMonths,月付 1、季付 3、半年付 6、年付 12);
// 水电（含包月水费）属于按月收取的项目，包月只按每月金额计，按吨按抄表另计，
// 都**不随周期放大**——水电梯度恒按月，账单每月一张，读数类每月单独收。
func expectedBillAmount(db *gorm.DB, room *Room, cfg billingConfig, period string) float64 {
	months := float64(cycleMonths(cfg.PayCycle))
	amount := (room.DefaultRent + room.DefaultSanitationFee + room.DefaultManagementFee) * months
	if cfg.WaterMode == waterModeMonthly {
		// 整单按周期出账时包月水费也按周期月数计（与 Bill.waterFee 同口径）；
		// 默认的月账单仍是单月金额。
		if cfg.CycleBilling {
			amount += cfg.WaterAmount * months
		} else {
			amount += cfg.WaterAmount
		}
	}
	// 首期/末期按实际居住天数折算，提醒预计金额不能仍显示整期。
	fullStart, fullEnd := coverageRange(period, cfg.AnchorDay, cycleMonths(cfg.PayCycle))
	if t := tenantForBillPeriod(db, room, fullStart, fullEnd); t != nil {
		actualStart, actualEnd := fullStart, fullEnd
		if moveIn := normalizeDate(t.MoveInDate); moveIn != "" && moveIn > fullStart && moveIn <= fullEnd {
			actualStart = moveIn
			if end := firstPartialPeriodEnd(moveIn, cfg.AnchorDay); end != "" && end < actualEnd {
				actualEnd = end
			}
		}
		if moveOut := normalizeDate(t.MoveOutDate); moveOut != "" && moveOut < actualEnd && moveOut >= actualStart {
			actualEnd = moveOut
		}
		amount *= proratedRatio(actualStart, actualEnd, fullStart, fullEnd)
	}
	return round2(amount)
}

func clampRemindDays(days int) int {
	if days < 0 {
		return 0
	}
	if days > remindDaysMax {
		return remindDaysMax
	}
	return days
}

// computePaymentDue 汇总全部待提醒的缴费项（**不限台账**，nil 口径）:
// 已逾期恒提醒,未逾期只在提前提醒窗口内出现。按缴费日升序,最多 20 条。
// 只有存在在租租户的房间才可能有缴费提醒（缴费设置挂在租户上）。
//
// 只给「确实要跨台账汇总」的调用方使用（当前仅单测）；任何**请求内**的统计
// 都必须走 computePaymentDueInLedgers 并传入 visibleLedgerIDs(c)，否则就是
// 跨房东泄漏催收信息（2026-10-11 stats.go 曾误用本函数）。
func computePaymentDue(db *gorm.DB, today time.Time) []PaymentDueItem {
	return computePaymentDueInLedgers(db, today, nil)
}

// computePaymentDueInLedgers 与 computePaymentDue 同口径，但把范围收窄到
// 指定台账；ledgerIDs 为 nil 表示不限台账（全部）。
//
// v0.6.0 起缴费提醒按台账隔离：只提醒「这个人有权限的台账」里到期的账单，
// 不能把别人台账的租户催收信息推给他。
func computePaymentDueInLedgers(db *gorm.DB, today time.Time, ledgerIDs []uint) []PaymentDueItem {
	items := make([]PaymentDueItem, 0)
	query := db.Where(
		"id IN (SELECT room_id FROM tenants WHERE active = ?)", true)
	if ledgerIDs != nil {
		if len(ledgerIDs) == 0 {
			return items
		}
		query = query.Where("org_id IN ?", ledgerIDs)
	}
	var rooms []Room
	if err := query.Find(&rooms).Error; err != nil {
		return items
	}
	for i := range rooms {
		cfg := effectiveRoomBilling(db, &rooms[i])
		item := nextPaymentDue(db, &rooms[i], cfg, today)
		if item == nil {
			continue
		}
		if item.DaysLeft > cfg.RemindDays {
			continue
		}
		items = append(items, *item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].DueDate != items[j].DueDate {
			return items[i].DueDate < items[j].DueDate
		}
		return items[i].RoomNo < items[j].RoomNo
	})
	if len(items) > 20 {
		items = items[:20]
	}
	return items
}
