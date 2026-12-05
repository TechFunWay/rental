// utils/cycle.ts — 缴费周期（月付 / 两月付 / 季付 / 半年付 / 年付）与覆盖区间展示。
//
// 后端口径：一个缴费周期覆盖 N 个月（月付 1、季付 3、半年付 6、年付 12）。
// 账单仍然每月一张——水/电/燃气（读数类）与包月水费恒按月收，租金/卫生费/
// 管理费等固定费项目只在「到期月」（锚点月）按 N 个月一次收，非锚点月的固定费
// 为 0（到期判断在服务端 fixedItemDue）。缴费周期自 v0.2.3 起在租户上设置
// （未设置跟随台账/全局默认），这里只放周期换算与文案，供房源/租户/账单页共用。

export type PayCycle = 'monthly' | 'bimonthly' | 'quarterly' | 'semiannual' | 'annual'

/** 各缴费周期覆盖的月数（与后端 cycleMonths 同表） */
const CYCLE_MONTHS: Record<PayCycle, number> = {
  monthly: 1,
  bimonthly: 2,
  quarterly: 3,
  semiannual: 6,
  annual: 12,
}

/** 各缴费周期的中文名（与后端 cycleLabel 同表） */
const CYCLE_LABELS: Record<PayCycle, string> = {
  monthly: '月付',
  bimonthly: '两月付',
  quarterly: '季付',
  semiannual: '半年付',
  annual: '年付',
}

/** 下拉/筛选用的周期选项（由短到长） */
export const payCycleOptions: { value: PayCycle; label: string }[] = [
  { value: 'monthly', label: '月付' },
  { value: 'bimonthly', label: '两月付' },
  { value: 'quarterly', label: '季付' },
  { value: 'semiannual', label: '半年付' },
  { value: 'annual', label: '年付' },
]

/** 一个缴费周期覆盖的月数：月付 1、两月付 2、季付 3、半年付 6、年付 12 */
export function cycleMonths(cycle: PayCycle | string | undefined | null): number {
  return CYCLE_MONTHS[normalizeCycle(cycle)]
}

/** 规范化缴费周期：未知值与空值一律按月付处理（与后端 normalizePayCycle 一致） */
export function normalizeCycle(cycle: PayCycle | string | undefined | null): PayCycle {
  return typeof cycle === 'string' && Object.prototype.hasOwnProperty.call(CYCLE_MONTHS, cycle) ? (cycle as PayCycle) : 'monthly'
}

export function cycleLabel(cycle: PayCycle | string | undefined | null): string {
  return CYCLE_LABELS[normalizeCycle(cycle)]
}

/** 账期加 n 个月：YYYY-MM → YYYY-MM（基于 1 号，无月末溢出） */
export function addMonths(period: string, n: number): string {
  const [y, m] = period.split('-').map(Number)
  if (!y || !m) return period
  const d = new Date(y, m - 1 + n, 1)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

/** 两个账期相差的月数（b 比 a 大多少个月，可为负） */
export function monthsBetween(a: string, b: string): number {
  const [ya, ma] = a.split('-').map(Number)
  const [yb, mb] = b.split('-').map(Number)
  if (!ya || !ma || !yb || !mb) return 0
  return (yb - ya) * 12 + (mb - ma)
}

const MONTH_RE = /^\d{4}-\d{2}$/
const DATE_RE = /^\d{4}-\d{2}-\d{2}$/

function parseMonth(value: string): { year: number; month: number } | null {
  if (!MONTH_RE.test(value)) return null
  const [year, month] = value.split('-').map(Number)
  if (!year || month < 1 || month > 12) return null
  return { year, month }
}

function parseDate(value: string): Date | null {
  if (!DATE_RE.test(value)) return null
  const [year, month, day] = value.split('-').map(Number)
  const date = new Date(Date.UTC(year, month - 1, day))
  if (date.getUTCFullYear() !== year || date.getUTCMonth() !== month - 1 || date.getUTCDate() !== day) return null
  return date
}

function formatDate(date: Date): string {
  return `${date.getUTCFullYear()}-${String(date.getUTCMonth() + 1).padStart(2, '0')}-${String(date.getUTCDate()).padStart(2, '0')}`
}

function daysInMonth(year: number, month: number): number {
  return new Date(Date.UTC(year, month, 0)).getUTCDate()
}

function endOfMonth(value: string): string | null {
  const month = parseMonth(value)
  if (!month) return null
  return `${value}-${String(daysInMonth(month.year, month.month)).padStart(2, '0')}`
}

function addMonthsClamped(value: string, months: number): string | null {
  const date = parseDate(value)
  if (!date) return null
  const target = date.getUTCFullYear() * 12 + date.getUTCMonth() + months
  const year = Math.floor(target / 12)
  const month = target - year * 12 + 1
  const day = Math.min(date.getUTCDate(), daysInMonth(year, month))
  return formatDate(new Date(Date.UTC(year, month - 1, day)))
}

/**
 * 覆盖月数：同时兼容老账期的 YYYY-MM 与锚点日的 YYYY-MM-DD。
 *
 * 关键区别：老格式是「含首尾的自然月」，所以 2026-10 ~ 2026-12 = 3 个月；
 * 新格式是「从某天到次日期的前一天」，所以 2026-10-16 ~ 2026-11-15 = 1 个月。
 * 直接用月份差 + 1 会把锚点 16 的月付误算成 2 个月，这里按真实日期逐月推进。
 */
export function coveredMonths(
  period: string,
  cycle: PayCycle | string | undefined | null,
  coverageEnd?: string | null,
  coverageStart?: string | null,
): number {
  const start = coverageStart || period
  const end = coverageEnd || addMonths(period, cycleMonths(cycle) - 1)
  if (DATE_RE.test(start) && DATE_RE.test(end)) {
    const startDate = parseDate(start)
    const endDate = parseDate(end)
    if (!startDate || !endDate || endDate < startDate) return cycleMonths(cycle)
    let count = 0
    let cursor = start
    // 正常账单最多 12 个月；上限只是防脏数据把浏览器循环卡住。
    for (let i = 0; i < 1200; i++) {
      const cursorDate = parseDate(cursor)
      if (!cursorDate || cursorDate > endDate) break
      count++
      const next = addMonthsClamped(cursor, 1)
      if (!next || next === cursor) break
      cursor = next
    }
    return Math.max(1, count)
  }
  if (MONTH_RE.test(start) && MONTH_RE.test(end)) {
    return Math.max(1, monthsBetween(start, end) + 1)
  }
  if (DATE_RE.test(start)) {
    const normalizedEnd = DATE_RE.test(end) ? end : endOfMonth(end)
    return normalizedEnd ? coveredMonths(period, cycle, normalizedEnd, start) : cycleMonths(cycle)
  }
  if (DATE_RE.test(end)) {
    return coveredMonths(period, cycle, end, `${start}-01`)
  }
  return cycleMonths(cycle)
}

/** 覆盖区间文案：老格式保持 "2026-09 ~ 2026-11"，锚点格式精确到日。 */
export function coveredPeriodText(
  period: string,
  cycle: PayCycle | string | undefined | null,
  coverageEnd?: string | null,
  coverageStart?: string | null,
): string {
  const start = coverageStart || period
  const end = coverageEnd || addMonths(period, cycleMonths(cycle) - 1)
  if (DATE_RE.test(start) || DATE_RE.test(end)) {
    const exactStart = DATE_RE.test(start) ? start : MONTH_RE.test(start) ? `${start}-01` : ''
    const exactEnd = DATE_RE.test(end) ? end : endOfMonth(end)
    return exactStart && exactEnd ? `${exactStart}~${exactEnd}` : (MONTH_RE.test(period) ? period : '')
  }
  const months = coveredMonths(period, cycle, end, start)
  if (months <= 1) return start
  return `${start} ~ ${end}`
}

/** 账期覆盖的自然日区间：老格式 "2026-11-01 至 2026-11-30"，锚点格式精确到日。 */
export function coveredDateRange(
  period: string,
  cycle: PayCycle | string | undefined | null,
  coverageEnd?: string | null,
  coverageStart?: string | null,
): string {
  const start = coverageStart || period
  const end = coverageEnd || addMonths(period, cycleMonths(cycle) - 1)
  const exactStart = DATE_RE.test(start) ? start : MONTH_RE.test(start) ? `${start}-01` : ''
  const exactEnd = DATE_RE.test(end) ? end : endOfMonth(end)
  if (!exactStart || !exactEnd) return ''
  return `${exactStart} 至 ${exactEnd}`
}

/**
 * 某房该月是否应出账。
 *
 * 默认（未开启整单按周期）：收费项目周期化后账单**按月**出——水/电/燃气与
 * 包月水费恒按月，房租等固定费只在到期月计入。因此这里恒为 true，与后端
 * onBillSchedule 保持同一口径，抄表开票名单不按缴费周期过滤房间（年付房
 * 同样要每月抄水电）。
 *
 * 开启「整单按缴费周期出账」后（2026-12-01 粉丝反馈）：该房每个缴费周期只出
 * 一张单，非锚点月不出账、也不提醒。前端只做**展示与提示**，真正的出账判定在
 * 服务端 onBillSchedule（那里用最近一张含固定费账单的账期判锚点，比这里精确）。
 */
export function onBillSchedule(_payCycle?: PayCycle | string | null, _period?: string, _lastBillPeriod?: string | null, _cycleBilling?: boolean): boolean {
  return true
}

/**
 * 「多久收一次」的中文文案：整单按周期时是「每季 / 每半年 / 每年」，
 * 默认月账单是「每月」。提醒卡与租户摘要共用，避免两处口径不一致。
 */
export function billingIntervalText(cycle: PayCycle | string | undefined | null, cycleBilling?: boolean): string {
  if (!cycleBilling) return '每月'
  switch (normalizeCycle(cycle)) {
    case 'bimonthly': return '每两月'
    case 'quarterly': return '每季'
    case 'semiannual': return '每半年'
    case 'annual': return '每年'
    default: return '每月'
  }
}

/** 账单类型名：月账单 / 两月账单 / 季账单 / 半年账单 / 年账单 */
export function billTypeLabel(cycle: PayCycle | string | undefined | null): string {
  const months = cycleMonths(cycle)
  if (months >= 12) return '年账单'
  if (months >= 6) return '半年账单'
  if (months >= 3) return '季账单'
  if (months >= 2) return '两月账单'
  return '月账单'
}

/** 角标用的周期缩写：月 / 两月 / 季 / 半 / 年 */
export function cycleShort(cycle: PayCycle | string | undefined | null): string {
  const months = cycleMonths(cycle)
  if (months >= 12) return '年'
  if (months >= 6) return '半'
  if (months >= 3) return '季'
  if (months >= 2) return '两月'
  return '月'
}
