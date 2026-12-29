// utils/bill-template-render.ts — 把账单数据套进模板占位符并渲染为单据 HTML/纯文本。
//
// 模板不保存每张账单的快照：只在预览、打印、导出时按当前账单数据现算；
// 金额、应缴、欠缴、实收、结转等沿用 api/rental 的现算函数，与默认收费单据同口径。
import {
  actualGapOf,
  actualReceivedOf,
  arrearsOf,
  carryInOf,
  payableOf,
  type Bill,
} from '../api/rental'
import { formatDate, formatDateTime, todayDate } from './datetime'
import { billTypeLabel, coveredDateRange, coveredMonths, cycleLabel } from './cycle'
import { defaultReceiptSettings, normalizeReceiptSettings } from '../stores/receipt'
import { formatMeterNumber, formatMoney, meterUnitSuffix, type MeterKind } from './meterDisplay'
import {
  BILL_TEMPLATE_TABLE_FIELDS,
  type BillTemplateContext,
} from './bill-template-defs'
import { sanitizeBillTemplateHTML } from './bill-template-sanitize'

function escapeHTML(value: unknown): string {
  return String(value ?? '').replace(/[&<>"']/g, (ch) => {
    switch (ch) {
      case '&': return '&amp;'
      case '<': return '&lt;'
      case '>': return '&gt;'
      case '"': return '&quot;'
      default: return '&#39;'
    }
  })
}

function usage(last: number, now: number): number {
  const a = Number(last) || 0
  const b = Number(now) || 0
  return b > a ? Math.round((b - a) * 100) / 100 : 0
}

function fmtDate(value: string | null | undefined): string {
  return value ? formatDate(value, '') : ''
}

function todayString(): string {
  return todayDate()
}

/** 人民币大写（支持到亿位，精确到分）。 */
export function amountToChineseUpper(amount: number): string {
  const numeric = Number(amount)
  if (!Number.isFinite(numeric)) return ''
  const negative = numeric < 0
  const cents = Math.round(Math.abs(numeric) * 100)
  const digits = '零壹贰叁肆伍陆柒捌玖'
  const units = ['', '拾', '佰', '仟']
  const bigUnits = ['', '万', '亿']
  let integer = Math.floor(cents / 100)
  const jiao = Math.floor((cents % 100) / 10)
  const fen = cents % 10

  const sectionToChinese = (section: number): string => {
    let out = ''
    let zeroPending = false
    let started = false
    for (let i = 3; i >= 0; i--) {
      const d = Math.floor(section / 10 ** i) % 10
      if (d === 0) {
        if (started) zeroPending = true
        continue
      }
      if (zeroPending) {
        out += '零'
        zeroPending = false
      }
      out += digits[d] + units[i]
      started = true
    }
    return out
  }

  const integerToChinese = (value: number): string => {
    if (value === 0) return '零'
    const sections: number[] = []
    let cursor = value
    while (cursor > 0) {
      sections.push(cursor % 10000)
      cursor = Math.floor(cursor / 10000)
    }
    let out = ''
    let needZero = false
    for (let i = sections.length - 1; i >= 0; i--) {
      const sec = sections[i]
      if (sec === 0) {
        if (out && !out.endsWith('零')) needZero = true
        continue
      }
      if (out && (needZero || sec < 1000)) out += '零'
      out += sectionToChinese(sec) + (bigUnits[i] || '')
      needZero = false
    }
    return out
  }

  let out = integer === 0 ? '零元' : `${integerToChinese(integer)}元`
  if (jiao === 0 && fen === 0) {
    out += '整'
  } else {
    if (jiao > 0) out += `${digits[jiao]}角`
    else if (fen > 0) out += '零'
    if (fen > 0) out += `${digits[fen]}分`
  }
  return (negative ? '负' : '') + out
}

function statusText(bill: Bill): string {
  const arrears = arrearsOf(bill)
  if (arrears <= 0.005) return '已缴清'
  const paid = Number(bill.paid_amount || 0)
  return paid > 0.005 ? `部分已缴，欠缴 ￥${formatMoney(arrears)}` : `未缴清，欠缴 ￥${formatMoney(arrears)}`
}

function meterUsageText(bill: Bill, kind: MeterKind): string {
  if (kind === 'water') {
    if (bill.water_mode === 'monthly') return '—'
    return formatMeterNumber(usage(bill.water_last, bill.water_now), 'water')
  }
  if (kind === 'elec') {
    const total = bill.elec_tou
      ? Math.round((usage(bill.elec_peak_last, bill.elec_peak_now) + usage(bill.elec_valley_last, bill.elec_valley_now)) * 100) / 100
      : usage(bill.elec_last, bill.elec_now)
    return formatMeterNumber(total, 'elec')
  }
  return formatMeterNumber(usage(bill.gas_last, bill.gas_now), 'gas')
}

function meterReadingText(bill: Bill, kind: MeterKind): string {
  if (kind === 'water') {
    if (bill.water_mode === 'monthly') return '包月'
    const unit = meterUnitSuffix('吨')
    return `上次 ${formatMeterNumber(bill.water_last, 'water')}${unit} → 本次 ${formatMeterNumber(bill.water_now, 'water')}${unit}`
  }
  const unitName = kind === 'elec' ? '度' : '方'
  const unit = meterUnitSuffix(unitName)
  if (kind === 'elec' && bill.elec_tou) {
    return `峰 上次 ${formatMeterNumber(bill.elec_peak_last, 'elec')}${unit} → 本次 ${formatMeterNumber(bill.elec_peak_now, 'elec')}${unit}；谷 上次 ${formatMeterNumber(bill.elec_valley_last, 'elec')}${unit} → 本次 ${formatMeterNumber(bill.elec_valley_now, 'elec')}${unit}`
  }
  const last = kind === 'elec' ? bill.elec_last : bill.gas_last
  const now = kind === 'elec' ? bill.elec_now : bill.gas_now
  return `上次 ${formatMeterNumber(last, kind)}${unit} → 本次 ${formatMeterNumber(now, kind)}${unit}`
}

function meterPriceText(bill: Bill, kind: MeterKind): string {
  if (kind === 'water') {
    return bill.water_mode === 'monthly' ? `${formatMoney(bill.water_price)} 元/月` : `${formatMoney(bill.water_price)} 元/吨`
  }
  if (kind === 'elec') {
    if (bill.elec_tou) {
      return `峰 ${formatMoney(bill.elec_peak_price)} 元/度 / 谷 ${formatMoney(bill.elec_valley_price)} 元/度`
    }
    return `${formatMoney(bill.elec_price)} 元/度`
  }
  return `${formatMoney(bill.gas_price)} 元/方`
}

const BUILTIN_FEE_KEYS = new Set(['rent', 'water', 'elec', 'gas', 'sanitation', 'management', 'deposit'])
const FEE_KEY_LABELS: Record<string, string> = {
  rent: '租金',
  water: '水费',
  elec: '电费',
  gas: '燃气费',
  sanitation: '卫生费',
  management: '管理费',
  deposit: '押金',
}

function feeKeyLabel(key: string): string {
  return FEE_KEY_LABELS[key] || key
}

function round2(value: number): number {
  return Math.round((Number(value) || 0) * 100) / 100
}

function fmtDateTime(value: string | null | undefined): string {
  return formatDateTime(value, '')
}

function calcModeText(mode: string | undefined | null): string {
  switch (mode) {
    case 'daily_actual': return '按实际天数'
    case 'daily_30': return '按固定 30 天'
    case 'manual': return '手动金额'
    case 'auto':
    default: return '自动计费'
  }
}

function billNatureText(bill: Bill): string {
  if (bill.is_custom_order) return '合并欠账订单'
  if (bill.copied_to_custom_order) return '已转入自定义订单的来源单'
  return '普通账单'
}

function waterModeText(bill: Bill): string {
  if (Number(bill.bill_water_amount) > 0) return '按金额'
  if (bill.water_mode === 'monthly') return '包月'
  return '按吨（用量×单价）'
}

function elecModeText(bill: Bill): string {
  if (Number(bill.bill_elec_amount) > 0) return '按金额'
  if (bill.elec_tou) return '峰谷分时'
  return '按读数（用量×单价）'
}

function gasModeText(bill: Bill): string {
  if (Number(bill.bill_gas_amount) > 0) return '按金额'
  return '按读数（用量×单价）'
}

function waterCalcText(bill: Bill): string {
  if (Number(bill.bill_water_amount) > 0) {
    return `按账单金额 ${formatMoney(bill.bill_water_amount)} 元（读数仅作记录）`
  }
  if (bill.water_mode === 'monthly') {
    return `包月 ${formatMoney(bill.water_price)} 元/月 = ${formatMoney(bill.water_fee)} 元`
  }
  const u = usage(bill.water_last, bill.water_now)
  const unitSuffix = meterUnitSuffix('吨')
  return `${formatMeterNumber(u, 'water')}${unitSuffix} × ${formatMoney(bill.water_price)} 元/吨 = ${formatMoney(bill.water_fee)} 元`
}

function elecPeakValley(bill: Bill): { peakUsage: number; valleyUsage: number; peakFee: number; valleyFee: number } {
  const peakUsage = usage(bill.elec_peak_last, bill.elec_peak_now)
  const valleyUsage = usage(bill.elec_valley_last, bill.elec_valley_now)
  const peakFee = round2(peakUsage * (Number(bill.elec_peak_price) || 0))
  let valleyFee = round2(valleyUsage * (Number(bill.elec_valley_price) || 0))
  if (bill.elec_tou && Number(bill.bill_elec_amount) <= 0) {
    const gap = round2((Number(bill.elec_fee) || 0) - peakFee - valleyFee)
    if (Math.abs(gap) >= 0.01) valleyFee = round2(valleyFee + gap)
  }
  return { peakUsage, valleyUsage, peakFee, valleyFee }
}

function elecCalcText(bill: Bill, pv: { peakUsage: number; valleyUsage: number; peakFee: number; valleyFee: number }): string {
  if (Number(bill.bill_elec_amount) > 0) {
    return `按账单金额 ${formatMoney(bill.bill_elec_amount)} 元（读数仅作记录）`
  }
  if (bill.elec_tou) {
    const unitSuffix = meterUnitSuffix('度')
    return `峰 ${formatMeterNumber(pv.peakUsage, 'elec')}${unitSuffix} × ${formatMoney(bill.elec_peak_price)} 元/度 + 谷 ${formatMeterNumber(pv.valleyUsage, 'elec')}${unitSuffix} × ${formatMoney(bill.elec_valley_price)} 元/度 = ${formatMoney(bill.elec_fee)} 元`
  }
  const u = usage(bill.elec_last, bill.elec_now)
  const unitSuffix = meterUnitSuffix('度')
  return `${formatMeterNumber(u, 'elec')}${unitSuffix} × ${formatMoney(bill.elec_price)} 元/度 = ${formatMoney(bill.elec_fee)} 元`
}

function gasCalcText(bill: Bill): string {
  if (Number(bill.bill_gas_amount) > 0) {
    return `按账单金额 ${formatMoney(bill.bill_gas_amount)} 元（读数仅作记录）`
  }
  const u = usage(bill.gas_last, bill.gas_now)
  const unitSuffix = meterUnitSuffix('方')
  return `${formatMeterNumber(u, 'gas')}${unitSuffix} × ${formatMoney(bill.gas_price)} 元/方 = ${formatMoney(bill.gas_fee)} 元`
}

function feeListText(keys: string[] | undefined | null): string {
  const list = (keys || []).map((key) => feeKeyLabel(String(key || '').trim())).filter(Boolean)
  return list.length ? list.join('、') : '—'
}

/** 生成占位符 → 显示值的映射（只输出纯文本，渲染时统一转义）。 */
export function buildBillFieldValues(ctx: BillTemplateContext): Record<string, string> {
  const { bill, property } = ctx
  const contacts = Array.isArray(bill.tenant_contacts) ? bill.tenant_contacts : []
  const firstPhone = contacts.find((c) => (c.phone || '').trim())?.phone?.trim() || ''
  const contactLines = contacts.map((c) => {
    const parts = [c.name || '—']
    if (c.phone) parts.push(`电话：${c.phone}`)
    const masked = (c.id_card_masked || '').trim()
    if (masked) parts.push(`证件号：${masked}`)
    return parts.join('　')
  }).join('\n')
  const period = bill.period || '—'
  const periodMatch = period.match(/^(\d{4})-(\d{2})/)
  const periodYear = periodMatch ? periodMatch[1] : '—'
  const periodMonth = periodMatch ? String(Number(periodMatch[2])) : '—'
  const periodLabel = periodMatch ? `${periodMatch[1]} 年 ${Number(periodMatch[2])} 月` : period
  const coverageText = coveredDateRange(bill.period, bill.pay_cycle, bill.coverage_end, bill.coverage_start)
  const coverage = coverageText || '—'
  const [coverageStart, coverageEnd] = coverageText ? coverageText.split(' 至 ') : ['—', '—']
  const months = coveredMonths(bill.period, bill.pay_cycle, bill.coverage_end, bill.coverage_start)
  const payable = payableOf(bill)
  const totalAmount = Number(bill.total_amount) || 0
  const paidAmount = Number(bill.paid_amount) || 0
  const actualReceived = actualReceivedOf(bill)
  const carryIn = carryInOf(bill)
  const arrears = arrearsOf(bill)
  const overpaid = Math.max(0, round2(paidAmount - payable))
  const pv = elecPeakValley(bill)
  const contactsAvailable = Array.isArray(bill.tenant_contacts)
  const depositItems = Array.isArray(bill.deposit_items) ? bill.deposit_items : []
  const depositItemsText = depositItems.length
    ? depositItems.map((d) => `${d.name || '押金'}：${formatMoney(d.amount)} 元${d.note ? `（${d.note}）` : ''}`).join('\n')
    : (Number(bill.deposit_fee) > 0.005 ? `押金：${formatMoney(bill.deposit_fee)} 元` : '—')
  const customItems = (ctx.items || []).filter((it) => !BUILTIN_FEE_KEYS.has(it.key))
  const extraItemsText = customItems.length
    ? customItems.map((it) => `${it.name}：${formatMoney(it.amount)} 元${it.detail ? `（${it.detail}）` : ''}`).join('\n')
    : (Math.abs(Number(bill.extra_amount) || 0) > 0.005 ? `其他费用：${formatMoney(bill.extra_amount)} 元` : '—')
  const feeItemsCount = ctx.items ? ctx.items.filter((it) => !it.receipt_hidden).length : buildItemRows(ctx).length
  const rowsForText = buildItemRows(ctx)
  const itemsText = rowsForText.length
    ? rowsForText.map((row) => `${row.name}${row.detail ? `｜${row.detail}` : ''}：${formatMoney(row.amount)} 元`).join('\n')
    : '—'
  const carryInText = Math.abs(carryIn) <= 0.005
    ? '无结转'
    : carryIn > 0
      ? `少交 ${formatMoney(carryIn)} 元（结转本期）`
      : `多交 ${formatMoney(Math.abs(carryIn))} 元（结转本期）`

  return {
    property_name: (property?.name || '').trim() || '租金收费单据',
    bill_title: '租金及费用收缴凭证',
    receipt_no: bill.receipt_no || '—',
    bill_id: bill.id ? String(bill.id) : '—',
    issue_date: todayString(),

    period,
    read_at: (bill.read_at || '').trim() || '—',
    period_label: periodLabel,
    period_year: periodYear,
    period_month: periodMonth,
    coverage,
    coverage_start: coverageStart || '—',
    coverage_end: coverageEnd || '—',
    billing_months: String(months),
    bill_type: bill.cycle_billing ? billTypeLabel(bill.pay_cycle) : '月账单',
    cycle: cycleLabel(bill.pay_cycle),
    cycle_billing_text: bill.cycle_billing ? `整单按${cycleLabel(bill.pay_cycle)}周期出账` : '按月出账',
    calculation_mode_text: calcModeText(bill.calculation_mode),
    billing_anchor_day: Number(bill.billing_anchor_day) > 0 ? `${Number(bill.billing_anchor_day)} 日` : '—',
    bill_nature: billNatureText(bill),
    issuer_name: bill.issuer_name?.trim() || '—',

    room_label: bill.room_label?.trim() || bill.room_no || '—',
    room_no: bill.room_no || '—',
    community: bill.community || '—',
    room_id: bill.room_id ? String(bill.room_id) : '—',
    tenant_id: bill.tenant_id ? String(bill.tenant_id) : '—',
    tenant_name: bill.tenant_name || '—',
    tenant_phone: firstPhone || '—',
    resident_count: contactsAvailable ? String(contacts.length) : '—',
    tenant_contacts: contactLines || '—',

    fee_items_count: String(feeItemsCount),
    rent: formatMoney(bill.rent),
    water_fee: formatMoney(bill.water_fee),
    elec_fee: formatMoney(bill.elec_fee),
    gas_fee: formatMoney(bill.gas_fee),
    sanitation_fee: formatMoney(bill.sanitation_fee),
    management_fee: formatMoney(bill.management_fee),
    deposit_fee: formatMoney(bill.deposit_fee),
    deposit_items_text: depositItemsText,
    extra_amount: formatMoney(bill.extra_amount),
    extra_items_text: extraItemsText,
    excluded_fees_text: feeListText(bill.excluded_fees),
    disabled_fees_text: feeListText(bill.disabled_fees),
    items_text: itemsText,

    water_reading: meterReadingText(bill, 'water'),
    water_last: formatMeterNumber(bill.water_last, 'water'),
    water_now: formatMeterNumber(bill.water_now, 'water'),
    water_usage: meterUsageText(bill, 'water'),
    water_price: meterPriceText(bill, 'water'),
    water_mode_text: waterModeText(bill),
    water_bill_amount: Number(bill.bill_water_amount) > 0 ? formatMoney(bill.bill_water_amount) : '—',
    water_calc: waterCalcText(bill),

    elec_reading: meterReadingText(bill, 'elec'),
    elec_last: bill.elec_tou ? '—' : formatMeterNumber(bill.elec_last, 'elec'),
    elec_now: bill.elec_tou ? '—' : formatMeterNumber(bill.elec_now, 'elec'),
    elec_usage: meterUsageText(bill, 'elec'),
    elec_price: meterPriceText(bill, 'elec'),
    elec_mode_text: elecModeText(bill),
    elec_tou_text: bill.elec_tou ? '峰谷分时' : '单一电价',
    elec_peak_last: bill.elec_tou ? formatMeterNumber(bill.elec_peak_last, 'elec') : '—',
    elec_peak_now: bill.elec_tou ? formatMeterNumber(bill.elec_peak_now, 'elec') : '—',
    elec_peak_usage: bill.elec_tou ? `${formatMeterNumber(pv.peakUsage, 'elec')}${meterUnitSuffix('度')}` : '—',
    elec_peak_price: bill.elec_tou ? `${formatMoney(bill.elec_peak_price)} 元/度` : '—',
    elec_peak_fee: bill.elec_tou ? formatMoney(pv.peakFee) : '—',
    elec_valley_last: bill.elec_tou ? formatMeterNumber(bill.elec_valley_last, 'elec') : '—',
    elec_valley_now: bill.elec_tou ? formatMeterNumber(bill.elec_valley_now, 'elec') : '—',
    elec_valley_usage: bill.elec_tou ? `${formatMeterNumber(pv.valleyUsage, 'elec')}${meterUnitSuffix('度')}` : '—',
    elec_valley_price: bill.elec_tou ? `${formatMoney(bill.elec_valley_price)} 元/度` : '—',
    elec_valley_fee: bill.elec_tou ? formatMoney(pv.valleyFee) : '—',
    elec_bill_amount: Number(bill.bill_elec_amount) > 0 ? formatMoney(bill.bill_elec_amount) : '—',
    elec_calc: elecCalcText(bill, pv),

    gas_reading: meterReadingText(bill, 'gas'),
    gas_last: formatMeterNumber(bill.gas_last, 'gas'),
    gas_now: formatMeterNumber(bill.gas_now, 'gas'),
    gas_usage: meterUsageText(bill, 'gas'),
    gas_price: meterPriceText(bill, 'gas'),
    gas_mode_text: gasModeText(bill),
    gas_bill_amount: Number(bill.bill_gas_amount) > 0 ? formatMoney(bill.bill_gas_amount) : '—',
    gas_calc: gasCalcText(bill),

    total_amount: formatMoney(totalAmount),
    total_amount_upper: amountToChineseUpper(totalAmount),
    carry_in: formatMoney(carryIn),
    carry_in_text: carryInText,
    payable: formatMoney(payable),
    payable_upper: amountToChineseUpper(payable),
    paid_amount: formatMoney(paidAmount),
    paid_amount_upper: amountToChineseUpper(paidAmount),
    actual_received: formatMoney(actualReceived),
    actual_received_upper: amountToChineseUpper(actualReceived),
    actual_gap: formatMoney(actualGapOf(bill)),
    arrears: formatMoney(arrears),
    arrears_upper: amountToChineseUpper(arrears),
    overpaid: formatMoney(overpaid),
    status_text: statusText(bill),
    paid_date: fmtDate(bill.paid_at) || '—',
    paid_datetime: fmtDateTime(bill.paid_at) || '—',

    remark: bill.remark || '',
    statement: bill.statement || '',
    property_contact: property?.contact?.trim() || '—',
    property_note: property?.note || '',
    signature: '收款确认（出租方签字）：＿＿＿＿＿＿',
    tenant_signature: '承租方签字：＿＿＿＿＿＿',
    signature_date: '日期：＿＿＿＿年＿＿月＿＿日',
  }
}

interface TemplateItemRow {
  name: string
  detail: string
  amount: number
  kind?: string
  isReading?: boolean
  lastText?: string
  nowText?: string
  usageText?: string
  priceText?: string
}

/** 与默认收费单据一致：把水电燃气读数拆成「上月 / 本月 / 用量 / 单价」四列。 */
function meterCells(
  kind: MeterKind,
  last: number,
  now: number,
  price: number,
  monthly = false,
): Pick<TemplateItemRow, 'isReading' | 'lastText' | 'nowText' | 'usageText' | 'priceText'> {
  if (monthly) {
    return { isReading: true, lastText: '—', nowText: '—', usageText: '—', priceText: `${formatMoney(price)} 元/月` }
  }
  const unitName = kind === 'water' ? '吨' : kind === 'elec' ? '度' : '方'
  const unit = meterUnitSuffix(unitName)
  return {
    isReading: true,
    lastText: `${formatMeterNumber(last, kind)}${unit}`,
    nowText: `${formatMeterNumber(now, kind)}${unit}`,
    usageText: `${formatMeterNumber(usage(last, now), kind)}${unit}`,
    priceText: `${formatMoney(price)} 元/${unitName}`,
  }
}

function buildItemRows(ctx: BillTemplateContext): TemplateItemRow[] {
  const { bill } = ctx
  const settings = normalizeReceiptSettings(bill.receipt_settings ?? defaultReceiptSettings())
  const showReadings = settings.fields.readings
  const showPrice = settings.fields.unit_price
  const readingDetail = (kind: MeterKind, price: number, monthly: boolean): string => {
    const parts: string[] = []
    if (monthly) {
      if (showPrice) parts.push(`包月 ${formatMoney(price)} 元/月`)
      return parts.join(' · ')
    }
    const unitName = kind === 'water' ? '吨' : kind === 'elec' ? '度' : '方'
    const unit = meterUnitSuffix(unitName)
    if (showReadings) {
      if (kind === 'water') {
        parts.push(`上次 ${formatMeterNumber(bill.water_last, 'water')}${unit} → 本次 ${formatMeterNumber(bill.water_now, 'water')}${unit}`)
        parts.push(`用量 ${formatMeterNumber(usage(bill.water_last, bill.water_now), 'water')}${unit}`)
      } else if (kind === 'elec') {
        parts.push(`上次 ${formatMeterNumber(bill.elec_last, 'elec')}${unit} → 本次 ${formatMeterNumber(bill.elec_now, 'elec')}${unit}`)
        parts.push(`用量 ${formatMeterNumber(usage(bill.elec_last, bill.elec_now), 'elec')}${unit}`)
      } else {
        parts.push(`上次 ${formatMeterNumber(bill.gas_last, 'gas')}${unit} → 本次 ${formatMeterNumber(bill.gas_now, 'gas')}${unit}`)
        parts.push(`用量 ${formatMeterNumber(usage(bill.gas_last, bill.gas_now), 'gas')}${unit}`)
      }
    }
    if (showPrice) parts.push(`单价 ${formatMoney(price)} 元/${unitName}`)
    return parts.join(' · ')
  }

  if (ctx.items && ctx.items.length) {
    const rows: TemplateItemRow[] = []
    const hidden: { name: string; amount: number }[] = []
    let hiddenTotal = 0
    for (const it of ctx.items) {
      if (it.receipt_hidden) {
        if (Math.abs(Number(it.amount) || 0) > 0.005) {
          hidden.push({ name: it.name, amount: it.amount })
          hiddenTotal += Number(it.amount) || 0
        }
        continue
      }
      const amount = Number(it.amount) || 0
      if (it.key === 'water') {
        rows.push({
          name: it.name,
          detail: readingDetail('water', bill.water_price, bill.water_mode === 'monthly'),
          amount,
          kind: it.kind,
          ...meterCells('water', bill.water_last, bill.water_now, bill.water_price, bill.water_mode === 'monthly'),
        })
      } else if (it.key === 'elec' && bill.elec_tou) {
        const peakUsage = usage(bill.elec_peak_last, bill.elec_peak_now)
        const valleyUsage = usage(bill.elec_valley_last, bill.elec_valley_now)
        const peakAmount = Math.round(peakUsage * bill.elec_peak_price * 100) / 100
        let valleyAmount = Math.round(valleyUsage * bill.elec_valley_price * 100) / 100
        const gap = Math.round((amount - peakAmount - valleyAmount) * 100) / 100
        if (Math.abs(gap) >= 0.01) valleyAmount = Math.round((valleyAmount + gap) * 100) / 100
        rows.push({
          name: '电费（峰）',
          detail: readingDetail('elec', bill.elec_peak_price, false),
          amount: peakAmount,
          kind: it.kind,
          ...meterCells('elec', bill.elec_peak_last, bill.elec_peak_now, bill.elec_peak_price),
        })
        rows.push({
          name: '电费（谷）',
          detail: `上次 ${formatMeterNumber(bill.elec_valley_last, 'elec')}${meterUnitSuffix('度')} → 本次 ${formatMeterNumber(bill.elec_valley_now, 'elec')}${meterUnitSuffix('度')}${showReadings ? ` · 用量 ${formatMeterNumber(valleyUsage, 'elec')}${meterUnitSuffix('度')}` : ''}${showPrice ? ` · 单价 ${formatMoney(bill.elec_valley_price)} 元/度` : ''}`,
          amount: valleyAmount,
          kind: it.kind,
          ...meterCells('elec', bill.elec_valley_last, bill.elec_valley_now, bill.elec_valley_price),
        })
      } else if (it.key === 'elec') {
        rows.push({
          name: it.name,
          detail: readingDetail('elec', bill.elec_price, false),
          amount,
          kind: it.kind,
          ...meterCells('elec', bill.elec_last, bill.elec_now, bill.elec_price),
        })
      } else if (it.key === 'gas') {
        rows.push({
          name: it.name,
          detail: readingDetail('gas', bill.gas_price, false),
          amount,
          kind: it.kind,
          ...meterCells('gas', bill.gas_last, bill.gas_now, bill.gas_price),
        })
      } else {
        rows.push({ name: it.name, detail: it.detail || '', amount, kind: it.kind })
      }
    }
    if (hidden.length) {
      rows.push({
        name: '其他费用',
        detail: hidden.length > 1 ? '合计' : '',
        amount: Math.round(hiddenTotal * 100) / 100,
      })
    }
    return rows
  }

  // 回退：与 RentalReceipt 一致，无后端明细时由账单固定列生成。
  const rows: TemplateItemRow[] = []
  rows.push({ name: '租金', detail: '', amount: Number(bill.rent) || 0 })
  rows.push({
    name: bill.water_mode === 'monthly' ? '水费（包月）' : '水费',
    detail: readingDetail('water', bill.water_price, bill.water_mode === 'monthly'),
    amount: Number(bill.water_fee) || 0,
    ...meterCells('water', bill.water_last, bill.water_now, bill.water_price, bill.water_mode === 'monthly'),
  })
  if (bill.elec_tou) {
    const peakUsage = usage(bill.elec_peak_last, bill.elec_peak_now)
    const peakAmount = Math.round(peakUsage * bill.elec_peak_price * 100) / 100
    if (peakAmount > 0) {
      rows.push({
        name: '电费（峰）',
        detail: readingDetail('elec', bill.elec_peak_price, false),
        amount: peakAmount,
        ...meterCells('elec', bill.elec_peak_last, bill.elec_peak_now, bill.elec_peak_price),
      })
    }
    const valleyUsage = usage(bill.elec_valley_last, bill.elec_valley_now)
    const valleyAmount = Math.round(((Number(bill.elec_fee) || 0) - peakAmount) * 100) / 100
    if (valleyAmount > 0) {
      rows.push({
        name: '电费（谷）',
        detail: `上次 ${formatMeterNumber(bill.elec_valley_last, 'elec')}${meterUnitSuffix('度')} → 本次 ${formatMeterNumber(bill.elec_valley_now, 'elec')}${meterUnitSuffix('度')}${showReadings ? ` · 用量 ${formatMeterNumber(valleyUsage, 'elec')}${meterUnitSuffix('度')}` : ''}${showPrice ? ` · 单价 ${formatMoney(bill.elec_valley_price)} 元/度` : ''}`,
        amount: valleyAmount,
        ...meterCells('elec', bill.elec_valley_last, bill.elec_valley_now, bill.elec_valley_price),
      })
    }
  } else if ((Number(bill.elec_fee) || 0) > 0) {
    rows.push({
      name: '电费',
      detail: readingDetail('elec', bill.elec_price, false),
      amount: bill.elec_fee,
      ...meterCells('elec', bill.elec_last, bill.elec_now, bill.elec_price),
    })
  }
  if ((Number(bill.gas_fee) || 0) > 0) {
    rows.push({
      name: '燃气费',
      detail: readingDetail('gas', bill.gas_price, false),
      amount: bill.gas_fee,
      ...meterCells('gas', bill.gas_last, bill.gas_now, bill.gas_price),
    })
  }
  rows.push({ name: '卫生费', detail: '', amount: Number(bill.sanitation_fee) || 0 })
  rows.push({ name: '管理费', detail: '', amount: Number(bill.management_fee) || 0 })
  if ((Number(bill.deposit_fee) || 0) > 0) {
    rows.push({ name: '押金', detail: '入住押金，退租时结算退还', amount: bill.deposit_fee })
  }
  if (Math.abs(Number(bill.extra_amount) || 0) > 0.005) {
    rows.push({ name: '其他费用', detail: '自定义收费项目合计', amount: bill.extra_amount })
  }
  return rows
}

function buildItemsTableHTML(ctx: BillTemplateContext): string {
  const rows = buildItemRows(ctx)
  const body = rows.length
    ? rows.map((row) => (
      `<tr><td>${escapeHTML(row.name)}</td><td>${escapeHTML(row.detail || '—')}</td><td style="text-align:right">${escapeHTML(formatMoney(row.amount))}</td></tr>`
    )).join('')
    : '<tr><td colspan="3" style="text-align:center">暂无费用明细</td></tr>'
  return `<table class="bill-items-table"><thead><tr><th style="text-align:left">费用项目</th><th style="text-align:left">说明</th><th style="text-align:right">金额（元）</th></tr></thead><tbody>${body}</tbody></table>`
}

/** 系统默认收费单据同款分列明细表：项目 / 上月读数 / 本月读数 / 用量 / 单价 / 金额。 */
function buildItemsDetailTableHTML(ctx: BillTemplateContext): string {
  const { bill } = ctx
  const settings = normalizeReceiptSettings(bill.receipt_settings ?? defaultReceiptSettings())
  const showReadings = settings.fields.readings
  const showUnitPrice = settings.fields.unit_price
  const rows = buildItemRows(ctx)
  const colCount = 2 + (showReadings ? 3 : 0) + (showUnitPrice ? 1 : 0)
  const headers = ['<th style="text-align:left">项目</th>']
  if (showReadings) {
    headers.push(
      '<th style="text-align:right">上月读数</th>',
      '<th style="text-align:right">本月读数</th>',
      '<th style="text-align:right">用量</th>',
    )
  }
  if (showUnitPrice) headers.push('<th style="text-align:right">单价</th>')
  headers.push('<th style="text-align:right">金额（元）</th>')

  const cell = (value?: string) => escapeHTML(value || '—')
  const body = rows.length
    ? rows.map((row) => {
      const cells: string[] = []
      const note = !row.isReading && row.kind === 'meter' && row.detail
        ? `<div class="bill-item-note">${escapeHTML(row.detail)}</div>`
        : ''
      cells.push(`<td>${escapeHTML(row.name)}${note}</td>`)
      if (showReadings) {
        cells.push(
          `<td style="text-align:right">${cell(row.isReading ? row.lastText : '')}</td>`,
          `<td style="text-align:right">${cell(row.isReading ? row.nowText : '')}</td>`,
          `<td style="text-align:right">${cell(row.isReading ? row.usageText : '')}</td>`,
        )
      }
      if (showUnitPrice) cells.push(`<td style="text-align:right">${cell(row.isReading ? row.priceText : '')}</td>`)
      cells.push(`<td style="text-align:right">${escapeHTML(formatMoney(row.amount))}</td>`)
      return `<tr>${cells.join('')}</tr>`
    }).join('')
    : `<tr><td colspan="${colCount}" style="text-align:center">暂无费用明细</td></tr>`
  return `<div class="bill-items-detail-scroll"><table class="bill-items-table bill-items-detail-table"><thead><tr>${headers.join('')}</tr></thead><tbody>${body}</tbody></table></div>`
}

interface PaidTableRow {
  name: string
  amount: number
  paid: number | null
  arrears: number | null
}

function buildItemsPaidTableHTML(ctx: BillTemplateContext): string {
  const rows: PaidTableRow[] = []
  let hasPaymentData = false
  if (ctx.items && ctx.items.length) {
    let hiddenAmount = 0
    let hiddenPaid = 0
    let hiddenArrears = 0
    let hiddenCount = 0
    for (const it of ctx.items) {
      const amount = Number(it.amount) || 0
      const paidKnown = typeof it.paid === 'number' || typeof it.arrears === 'number'
      const paid = typeof it.paid === 'number' ? it.paid : (typeof it.arrears === 'number' ? round2(amount - it.arrears) : null)
      const arrears = typeof it.arrears === 'number' ? it.arrears : (paid !== null ? round2(Math.max(0, amount - paid)) : null)
      if (paidKnown) hasPaymentData = true
      if (it.receipt_hidden) {
        if (Math.abs(amount) > 0.005 || Math.abs(paid || 0) > 0.005) {
          hiddenCount++
          hiddenAmount = round2(hiddenAmount + amount)
          hiddenPaid = round2(hiddenPaid + (paid || 0))
          hiddenArrears = round2(hiddenArrears + (arrears || 0))
        }
        continue
      }
      rows.push({ name: it.name || '费用项目', amount, paid, arrears })
    }
    if (hiddenCount) {
      rows.push({ name: '其他费用', amount: hiddenAmount, paid: hiddenPaid, arrears: hiddenArrears })
    }
  } else {
    for (const row of buildItemRows(ctx)) {
      rows.push({ name: row.name, amount: row.amount, paid: null, arrears: null })
    }
  }
  const moneyCell = (value: number | null) => (value === null ? '—' : formatMoney(value))
  const totalAmount = round2(rows.reduce((sum, row) => sum + (Number(row.amount) || 0), 0))
  const totalPaid = hasPaymentData ? round2(rows.reduce((sum, row) => sum + (row.paid || 0), 0)) : null
  const totalArrears = hasPaymentData ? round2(rows.reduce((sum, row) => sum + (row.arrears || 0), 0)) : null
  const body = rows.length
    ? rows.map((row) => (
      `<tr><td>${escapeHTML(row.name)}</td><td style="text-align:right">${escapeHTML(moneyCell(row.amount))}</td><td style="text-align:right">${escapeHTML(moneyCell(row.paid))}</td><td style="text-align:right">${escapeHTML(moneyCell(row.arrears))}</td></tr>`
    )).join('')
    : '<tr><td colspan="4" style="text-align:center">暂无费用明细</td></tr>'
  return `<table class="bill-items-table"><thead><tr><th style="text-align:left">费用项目</th><th style="text-align:right">应收金额（元）</th><th style="text-align:right">已收金额（元）</th><th style="text-align:right">欠缴金额（元）</th></tr></thead><tbody>${body}</tbody><tfoot><tr><th style="text-align:left">合计</th><th style="text-align:right">${escapeHTML(formatMoney(totalAmount))}</th><th style="text-align:right">${escapeHTML(moneyCell(totalPaid))}</th><th style="text-align:right">${escapeHTML(moneyCell(totalArrears))}</th></tr></tfoot></table>`
}

/**
 * 把模板正文套上账单数据，返回可直接 v-html 的安全 HTML。
 * 模板先经与服务端同口径的客户端白名单清洗（覆盖编辑器实时预览与粘贴中间态），
 * 动态值全部经过 createTextNode / escapeHTML 转义。
 */
export function renderBillTemplate(content: string, ctx: BillTemplateContext): string {
  if (!content) return ''
  const values = buildBillFieldValues(ctx)
  const tableHTML: Record<string, string> = {
    items_table: buildItemsTableHTML(ctx),
    items_detail_table: buildItemsDetailTableHTML(ctx),
    items_paid_table: buildItemsPaidTableHTML(ctx),
  }
  // 模板入口统一走客户端白名单清洗，渲染器不再直接接触未清洗 HTML。
  const safeContent = sanitizeBillTemplateHTML(content)
  const doc = new DOMParser().parseFromString(`<div id="bill-template-root">${safeContent}</div>`, 'text/html')
  const root = doc.getElementById('bill-template-root')
  if (!root) return ''
  root.querySelectorAll('.bill-table[data-field]').forEach((el) => {
    const key = el.getAttribute('data-field') || ''
    const html = tableHTML[key]
    if (!html) {
      el.remove()
      return
    }
    const holder = doc.createElement('div')
    holder.innerHTML = html
    const nodes = Array.from(holder.childNodes)
    el.replaceWith(...nodes)
  })
  root.querySelectorAll('.bill-field[data-field]').forEach((el) => {
    const key = el.getAttribute('data-field') || ''
    const raw = values[key] ?? ''
    const text = raw.replace(/\r\n/g, '\n').replace(/\n/g, '\u2028')
    el.replaceWith(doc.createTextNode(text))
  })
  // U+2028：保留多行字段换行，同时不破坏 HTML 文本节点；下游用 CSS pre-line 或转成 <br> 前先还原。
  return root.innerHTML.replace(/\u2028/g, '<br>')
}

/** 把已渲染的账单 HTML 转为纯文本（复制 / 导出 TXT / 分享使用）。 */
export function billTemplateHTMLToText(html: string): string {
  if (!html) return ''
  const doc = new DOMParser().parseFromString(`<div id="root">${html}</div>`, 'text/html')
  const root = doc.getElementById('root')
  if (!root) return ''
  // 只折叠 HTML 源码里的排版空白，不动 &nbsp;：编辑器直接输入/粘贴保留的连续空格、
  // 行首缩进与行尾空格在 HTML 里是 &nbsp;，导出纯文本时要按原样还原，不能压成一个空格或 trim 掉。
  const walker = doc.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  const textNodes: Text[] = []
  for (let node = walker.nextNode(); node; node = walker.nextNode()) textNodes.push(node as Text)
  for (const node of textNodes) {
    const raw = node.nodeValue || ''
    if (/^\s*$/.test(raw) && /[\r\n\t]/.test(raw)) {
      node.nodeValue = ''
      continue
    }
    node.nodeValue = raw.replace(/[ \t\r\n]+/g, ' ')
  }
  // 浏览器在空段落 / 空行里会留一个占位 <br>，块级换行已能表达这一空行，避免重复换行。
  const blockSelector = 'p, div, h1, h2, h3, h4, h5, h6, li, blockquote'
  root.querySelectorAll(blockSelector).forEach((el) => {
    const meaningful = Array.from(el.childNodes).filter((n) => !(n.nodeType === 3 && !n.nodeValue))
    if (meaningful.length === 1 && meaningful[0].nodeName === 'BR') meaningful[0].remove()
  })
  root.querySelectorAll('br').forEach((br) => br.replaceWith('\n'))
  root.querySelectorAll('td, th').forEach((cell) => cell.append('  '))
  root.querySelectorAll('tr').forEach((row) => row.append('\n'))
  root.querySelectorAll(blockSelector + ', table').forEach((el) => el.append('\n'))
  return (root.textContent || '')
    .replace(/\u00a0/g, ' ')
    .replace(/\r\n?/g, '\n')
    .replace(/^\n+/, '')
    .replace(/\n+$/, '')
}

/** 编辑器与「未选择账单」时用的示例数据。 */
export function sampleBillTemplateContext(): BillTemplateContext {
  const now = new Date()
  const year = now.getFullYear()
  const month = String(now.getMonth() + 1).padStart(2, '0')
  const period = `${year}-${month}`
  const lastDay = new Date(year, now.getMonth() + 1, 0).getDate()
  const bill = {
    id: 1024,
    room_id: 8,
    tenant_id: 3,
    period,
    room_no: 'A101',
    community: '幸福花园',
    room_label: '幸福花园 1栋 1单元 1层 A101',
    tenant_name: '张三',
    issuer_name: '李四',
    calculation_mode: 'auto',
    billing_anchor_day: 1,
    bill_water_amount: 0,
    bill_elec_amount: 0,
    bill_gas_amount: 0,
    rent: 1500,
    water_last: 120,
    water_now: 130,
    elec_last: 860,
    elec_now: 960,
    gas_last: 30,
    gas_now: 35,
    water_mode: 'meter',
    water_price: 4.5,
    elec_price: 0.8,
    gas_price: 3.5,
    elec_tou: false,
    elec_peak_last: 0,
    elec_peak_now: 0,
    elec_valley_last: 0,
    elec_valley_now: 0,
    elec_peak_price: 0,
    elec_valley_price: 0,
    pay_cycle: 'monthly',
    cycle_billing: false,
    coverage_start: `${period}-01`,
    coverage_end: `${period}-${String(lastDay).padStart(2, '0')}`,
    water_fee: 45,
    elec_fee: 80,
    gas_fee: 17.5,
    sanitation_fee: 20,
    management_fee: 19.5,
    deposit_fee: 0,
    deposit_items: [],
    extra_amount: 0,
    total_amount: 1682,
    carry_in: 0,
    payable: 1682,
    paid_amount: 1000,
    actual_received: 1000,
    status: 'partial',
    receipt_no: `SK${year}${month}-A101-0001`,
    remark: '请于每月 15 日前缴纳，谢谢配合。',
    statement: '本单据为租金及费用收缴凭证，请妥善保管。',
    paid_at: `${period}-10T09:00:00+08:00`,
    tenant_contacts: [
      { tenant_id: 1, name: '张三', phone: '138****5678', id_card_masked: '4401**********1234' },
    ],
    excluded_fees: [],
    disabled_fees: [],
    receipt_settings: null,
  } as unknown as Bill
  return {
    bill,
    property: {
      name: '幸福花园公寓',
      contact: '13800001234',
      note: '退租请提前 30 天告知，押金验收后无息退还。',
    },
    items: [
      { key: 'rent', name: '租金', kind: 'fixed', amount: 1500, detail: '', paid: 1000, arrears: 500 },
      { key: 'water', name: '水费', kind: 'meter', amount: 45, detail: '', paid: 0, arrears: 45 },
      { key: 'elec', name: '电费', kind: 'meter', amount: 80, detail: '', paid: 0, arrears: 80 },
      { key: 'gas', name: '燃气费', kind: 'meter', amount: 17.5, detail: '', paid: 0, arrears: 17.5 },
      { key: 'sanitation', name: '卫生费', kind: 'fixed', amount: 20, detail: '', paid: 0, arrears: 20 },
      { key: 'management', name: '管理费', kind: 'fixed', amount: 19.5, detail: '', paid: 0, arrears: 19.5 },
    ],
  }
}
