<template>
  <!-- 收费单据：弹窗内预览，打印时仅保留本节点 -->
  <div ref="receiptEl" class="receipt-wrap" :class="{ 'receipt-pdf-mode': pdf }">
    <div class="receipt surface rounded-2xl">
      <div class="px-6 py-7">
        <!-- 抬头 -->
        <div class="text-center border-b-2 border-dashed border-border pb-4 mb-5">
          <h2 class="receipt-title text-xl font-bold text-foreground tracking-wide">
            {{ property.name || '租金收费单据' }}
          </h2>
          <p class="text-xs text-muted-foreground mt-1">{{ show('period') ? `${periodLabel} 租金及费用收缴凭证` : '租金及费用收缴凭证' }}</p>
          <p class="text-xs text-muted-foreground mt-0.5 tabular-nums">单据编号：{{ bill.receipt_no || '—' }}</p>
        </div>

        <!-- 基本信息 -->
        <div class="receipt-grid text-xs mb-4">
          <div class="receipt-left min-w-0">
            <div class="receipt-item"><span class="receipt-label">房号</span><span class="receipt-value font-semibold">{{ roomLabel }}</span></div>
            <div v-if="show('tenant')" class="receipt-item"><span class="receipt-label">租户</span><span class="receipt-value font-semibold">{{ bill.tenant_name || '—' }}</span></div>
            <div v-if="show('cycle')" class="receipt-item"><span class="receipt-label">缴费周期</span><span class="receipt-value">{{ cycleText }}</span></div>
            <div v-if="show('issuer') && bill.issuer_name" class="receipt-item"><span class="receipt-label">开单人</span><span class="receipt-value font-semibold">{{ bill.issuer_name }}</span></div>
          </div>
          <!-- 日期区域独立成网格：标签列与值列自动按最长内容撑宽，整组靠右并留出右边距。 -->
          <div v-if="show('period') || show('coverage') || show('read_at') || show('issue_date')" class="receipt-dates">
            <template v-if="show('period')">
              <span class="receipt-label">账期</span><span class="receipt-value receipt-date-value tabular-nums">{{ bill.period }}</span>
            </template>
            <!-- 计租区间（Gitee issue IKW41H 需求 3）：只写「2026-11」时租户看不出这笔
                 钱覆盖哪几天，季付/年付尤其容易扯皮，所以把自然日起止写清楚。 -->
            <template v-if="show('coverage')">
              <span class="receipt-label">计租区间</span><span class="receipt-value receipt-date-value tabular-nums">{{ periodRange }}</span>
            </template>
            <!-- 抄表日期（实际抄表/记读数那天，来自抄表台账 read_at，不是录入/创建时间） -->
            <template v-if="show('read_at')">
              <span class="receipt-label">抄表日期</span><span class="receipt-value receipt-date-value tabular-nums">{{ bill.read_at || '—' }}</span>
            </template>
            <template v-if="show('issue_date')">
              <span class="receipt-label">开票日期</span><span class="receipt-value receipt-date-value tabular-nums">{{ today }}</span>
            </template>
          </div>
          <div v-for="field in customFields" :key="field.key" class="receipt-item col-span-2">
            <span class="receipt-label">{{ field.label }}</span><span class="receipt-value whitespace-pre-line break-words">{{ field.value }}</span>
          </div>
        </div>

        <!-- 居住人联系信息：仅渲染账单已有的脱敏快照，老账单为空时不显示。 -->
        <div v-if="show('tenant') && bill.tenant_contacts?.length" class="mb-4 rounded-xl border border-border p-2.5 text-xs">
          <p class="font-semibold text-muted-foreground mb-1">居住人联系信息</p>
          <div v-for="(contact, index) in bill.tenant_contacts" :key="`${contact.tenant_id}-${index}`" class="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 py-0.5">
            <span class="font-semibold text-foreground">{{ contact.name || '—' }}</span>
            <span v-if="contact.phone" class="text-muted-foreground">电话：{{ contact.phone }}</span>
            <span v-if="maskedID(contact.id_card_masked)" class="text-muted-foreground tabular-nums">证件号：{{ maskedID(contact.id_card_masked) }}</span>
          </div>
        </div>

        <!-- 费用明细表：桌面端/打印用表格，窄屏（<640px）改卡片化明细，避免六列挤成一列字 -->
        <table class="receipt-table hidden sm:table w-full text-sm border border-border mb-4">
          <thead>
            <tr class="bg-muted/60 text-muted-foreground">
              <th class="receipt-th text-left">项目</th>
              <th v-if="show('readings')" class="receipt-th text-right">上月读数</th>
              <th v-if="show('readings')" class="receipt-th text-right">本月读数</th>
              <th v-if="show('readings')" class="receipt-th text-right">用量</th>
              <th v-if="show('unit_price')" class="receipt-th text-right">单价</th>
              <th class="receipt-th text-right">金额（元）</th>
            </tr>
          </thead>
          <tbody>
            <!--
              明细行由 receiptRows 统一驱动，而不是写死六行内置项目。
              原先是硬编码的租金/水/电/燃气/卫生/管理六行，后果是：
              ① 押金、自定义收费项目（宽带费等）在单据上**根本不出现**，
                 但合计里又含它们 —— 桌面单据的明细加起来对不上合计
                 （实测：DJ01 首张账单明细只有 1,500，合计却是 3,530）；
              ② 手机端卡片走的是 feeRows（数据驱动），两端显示还不一致。
              现在两端共用 receiptRows：内置读数项带读数/单价列，
              押金与自定义项只在「项目 + 金额」两列有值（其余列用 — 占位）。
            -->
            <tr v-for="row in receiptRows" :key="row.key">
              <td class="receipt-td">
                {{ row.name }}
                <!-- 自定义表（issue #19）：单据上补一行读数/用量/单价/人头说明。
                     内置水电燃气走的是真正的读数列，只有自定义表放在项目名下。 -->
                <div
                  v-if="!row.isReading && row.kind === 'meter' && row.detail"
                  class="mt-0.5 text-[11px] font-normal leading-snug text-muted-foreground break-words"
                >{{ row.detail }}</div>
              </td>
              <template v-if="row.isReading">
                <td v-if="show('readings')" class="receipt-td text-right tabular-nums">{{ row.lastText }}</td>
                <td v-if="show('readings')" class="receipt-td text-right tabular-nums">{{ row.nowText }}</td>
                <td v-if="show('readings')" class="receipt-td text-right tabular-nums">{{ row.usageText }}</td>
                <td v-if="show('unit_price')" class="receipt-td text-right tabular-nums">{{ row.priceText }}</td>
              </template>
              <template v-else>
                <td v-if="show('readings')" class="receipt-td text-right">—</td>
                <td v-if="show('readings')" class="receipt-td text-right">—</td>
                <td v-if="show('readings')" class="receipt-td text-right">—</td>
                <td v-if="show('unit_price')" class="receipt-td text-right">—</td>
              </template>
              <td class="receipt-td text-right tabular-nums">{{ formatMoney(row.amount) }}</td>
            </tr>
          </tbody>
          <tfoot>
            <tr class="border-t-2 border-border font-bold text-foreground">
              <td class="receipt-td" :colspan="detailColspan">本期费用合计（含租金与其他费用）</td>
              <td class="receipt-td text-right tabular-nums">￥{{ formatMoney(bill.total_amount) }}</td>
            </tr>
            <!-- 结转只在台账开启且确有上期差额时出现；没有这一行时单据与改造前一致，
                 避免给未使用结转的房东平白多出一行「上期结转 ￥0.00」。 -->
            <tr v-if="carryInOf(bill)" class="text-foreground">
              <td class="receipt-td" :colspan="detailColspan">
                {{ carryInOf(bill) > 0 ? '加：上期少交结转' : '减：上期多交结转' }}
              </td>
              <td class="receipt-td text-right tabular-nums">
                {{ carryInOf(bill) > 0 ? '+' : '-' }}￥{{ formatMoney(Math.abs(carryInOf(bill))) }}
              </td>
            </tr>
            <tr class="border-t border-border font-bold text-foreground">
              <td class="receipt-td" :colspan="detailColspan">本期应缴</td>
              <td class="receipt-td text-right tabular-nums">￥{{ formatMoney(payableOf(bill)) }}</td>
            </tr>
            <tr v-if="show('paid')" class="text-foreground">
              <td class="receipt-td" :colspan="detailColspan">已收金额{{ bill.paid_at ? `（${fmtDate(bill.paid_at)}）` : '' }}</td>
              <td class="receipt-td text-right tabular-nums">￥{{ formatMoney(bill.paid_amount) }}</td>
            </tr>
            <!-- 2026-12-14 用户要求：单据也要显示实收。只在填过实收且有差额时加行，
                 老单据与「实收=入账」的单据外观一字不变。 -->
            <tr v-if="show('paid') && actualGap > 0" class="text-foreground">
              <td class="receipt-td" :colspan="detailColspan">实收金额（较已收少 {{ formatMoney(actualGap) }}）</td>
              <td class="receipt-td text-right tabular-nums">￥{{ formatMoney(actualReceivedOf(bill)) }}</td>
            </tr>
            <tr v-if="show('outstanding')" class="font-bold" :class="isArrears(bill) ? 'text-rose-600 dark:text-rose-400' : 'text-emerald-600 dark:text-emerald-400'">
              <td class="receipt-td" :colspan="detailColspan">{{ isArrears(bill) ? '欠缴金额' : '缴费状态' }}</td>
              <td class="receipt-td text-right tabular-nums">
                {{ isArrears(bill) ? `￥${formatMoney(arrearsOf(bill))}` : '已缴清' }}
              </td>
            </tr>
          </tfoot>
        </table>

        <!-- 手机端：费用明细卡片化（打印时隐藏，仍输出上面的表格）。
             与桌面表格共用 receiptRows，两端项目与金额完全一致。 -->
        <div class="receipt-mobile sm:hidden border border-border rounded-xl mb-4 overflow-hidden">
          <div class="divide-y divide-border/70">
            <div v-for="row in receiptRows" :key="row.key" class="px-3 py-2 flex items-start justify-between gap-3">
              <div class="min-w-0">
                <div class="text-sm font-medium text-foreground">{{ row.name }}</div>
                <div v-if="mobileDetail(row)" class="text-[11px] text-muted-foreground tabular-nums mt-0.5">{{ mobileDetail(row) }}</div>
              </div>
              <div class="text-sm font-semibold text-foreground tabular-nums shrink-0">{{ formatMoney(row.amount) }}</div>
            </div>
          </div>
          <div class="border-t-2 border-border px-3 py-2 space-y-1 text-sm bg-muted/40">
            <div class="flex justify-between gap-3 font-bold text-foreground">
              <span>本期费用合计（含租金与其他费用）</span>
              <span class="tabular-nums">￥{{ formatMoney(bill.total_amount) }}</span>
            </div>
            <div v-if="carryInOf(bill)" class="flex justify-between gap-3 text-foreground">
              <span>{{ carryInOf(bill) > 0 ? '加：上期少交结转' : '减：上期多交结转' }}</span>
              <span class="tabular-nums">{{ carryInOf(bill) > 0 ? '+' : '-' }}￥{{ formatMoney(Math.abs(carryInOf(bill))) }}</span>
            </div>
            <div class="flex justify-between gap-3 font-bold text-foreground border-t border-border pt-1">
              <span>本期应缴</span>
              <span class="tabular-nums">￥{{ formatMoney(payableOf(bill)) }}</span>
            </div>
            <div v-if="show('paid')" class="flex justify-between gap-3 text-foreground">
              <span>已收金额{{ bill.paid_at ? `（${fmtDate(bill.paid_at)}）` : '' }}</span>
              <span class="tabular-nums">￥{{ formatMoney(bill.paid_amount) }}</span>
            </div>
            <div v-if="show('paid') && actualGap > 0" class="flex justify-between gap-3 text-foreground">
              <span>实收金额（较已收少 {{ formatMoney(actualGap) }}）</span>
              <span class="tabular-nums">￥{{ formatMoney(actualReceivedOf(bill)) }}</span>
            </div>
            <div v-if="show('outstanding')" class="flex justify-between gap-3 font-bold" :class="isArrears(bill) ? 'text-rose-600 dark:text-rose-400' : 'text-emerald-600 dark:text-emerald-400'">
              <span>{{ isArrears(bill) ? '欠缴金额' : '缴费状态' }}</span>
              <span class="tabular-nums">{{ isArrears(bill) ? `￥${formatMoney(arrearsOf(bill))}` : '已缴清' }}</span>
            </div>
          </div>
        </div>

        <!-- 底部 -->
        <div class="text-xs text-muted-foreground space-y-1">
          <!-- 备注支持多行（2026-11-18 粉丝需求）：房东在编辑弹窗里换行写的内容，
               单据上原样分行显示；pre-line 折叠连续空格但保留换行。 -->
          <p v-if="bill.remark && show('remark')" class="whitespace-pre-line break-words">备注：{{ bill.remark }}</p>
          <p v-if="bill.statement" class="whitespace-pre-line break-words text-foreground">书面声明：{{ bill.statement }}</p>
          <p v-if="property.note">{{ property.note }}</p>
          <div v-if="show('contact') || show('signature')" class="flex flex-col sm:flex-row sm:justify-between gap-1 pt-2">
            <span v-if="show('contact')">联系电话：{{ property.contact || '—' }}</span>
            <span v-if="show('signature')">收款确认（出租方签字）：＿＿＿＿＿＿</span>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { formatDate, todayDate } from '../utils/datetime'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { actualGapOf, actualReceivedOf, arrearsOf, carryInOf, isArrears, payableOf, type Bill, type PropertyMeta } from '../api/rental'
import { coveredDateRange, coveredMonths, coveredPeriodText, cycleLabel } from '../utils/cycle'
import { appendPrintPage } from '../utils/print-root'
import { defaultReceiptSettings, normalizeReceiptSettings, type ReceiptBillSnapshot, type ReceiptFieldKey, type ReceiptSettings } from '../stores/receipt'
import { safeMaskedIDCard } from '../utils/receipt-text'
import { formatMeterNumber, formatMoney, meterUnitSuffix, type MeterKind } from '../utils/meterDisplay'

type ReceiptBill = Bill & ReceiptBillSnapshot

const props = withDefaults(defineProps<{
  bill: ReceiptBill
  property: PropertyMeta
  /** 不传时保持旧版默认；房东侧由 SettingsView 保存的用户偏好传入。 */
  settings?: ReceiptSettings
  /** 是否把自身克隆进 #print-root 供 Ctrl+P 打印；PDF 渲染用的隐藏副本传 false，避免重复打印页 */
  printStage?: boolean
  /** PDF 渲染：无视 viewport 的移动端断点，固定输出桌面表格版式 */
  pdf?: boolean
  /** 后端费用明细（含自定义收费项目）；没有时回退由 bills 固定列生成 */
  items?: {
    key: string; name: string; kind: string; amount: number; detail: string
    /** 单据不单列该项目（台账级「单据显示」设置） */
    receipt_hidden?: boolean
  }[]
}>(), {
  // 关键：Boolean prop 未显式传入时 Vue 会归一化为 false；必须显式默认 true，
  // 否则 modal 里的单据永远不挂 #print-root，Ctrl+P/打印按钮会打出整张网页。
  printStage: true,
})

// 显式设置优先；调用方未传时直接使用账单快照，避免历史重打被当前用户
// 偏好覆盖。旧账单没有快照才回退旧版默认。
const config = computed(() => props.settings || (props.bill.receipt_settings ? normalizeReceiptSettings(props.bill.receipt_settings) : defaultReceiptSettings()))
const show = (key: ReceiptFieldKey) => config.value.fields[key]
const roomLabel = computed(() => props.bill.room_label?.trim() || props.bill.room_no || '—')
const detailColspan = computed(() => 1 + (show('readings') ? 3 : 0) + (show('unit_price') ? 1 : 0))
// 实收差额（入账 − 实收）：>0 才在单据加「实收金额」行；老数据/未填时接口回落，恒为 0。
const actualGap = computed(() => actualGapOf(props.bill))
const customFields = computed(() => config.value.custom_fields.filter((field) => field.enabled && field.label.trim() && field.value.trim()))
const maskedID = safeMaskedIDCard

// 打印暂存：挂载即把自身克隆进 body 直属的打印根（#print-root，屏幕上不可见），
// 浏览器菜单 Ctrl+P 不经打印按钮也能只打出单据；卸载时撤下克隆。
const receiptEl = ref<HTMLElement | null>(null)
let removeStaged: (() => void) | null = null
onMounted(() => {
  if (receiptEl.value && props.printStage !== false) removeStaged = appendPrintPage(receiptEl.value)
})
onBeforeUnmount(() => {
  removeStaged?.()
  removeStaged = null
})

const periodLabel = computed(() => {
  const m = props.bill.period.match(/^(\d{4})-(\d{2})$/)
  return m ? `${m[1]} 年 ${Number(m[2])} 月` : props.bill.period
})

// 缴费周期文案：季付账单覆盖 3 个月，写清覆盖区间便于对账。
// 整单按周期出账的账单（2026-12-01 粉丝反馈）里水电也是整周期的量，
// 单据上补一句「房租与水电按季一次收」，租客拿到单据不会以为是每月一结。
const cycleText = computed(() => {
  const months = coveredMonths(props.bill.period, props.bill.pay_cycle, props.bill.coverage_end, props.bill.coverage_start)
  const label = cycleLabel(props.bill.pay_cycle)
  const range = `${coveredPeriodText(props.bill.period, props.bill.pay_cycle, props.bill.coverage_end, props.bill.coverage_start)}，共 ${months} 个月`
  if (months <= 1 && !/^\d{4}-\d{2}-\d{2}$/.test(props.bill.coverage_start || '')) return label
  return props.bill.cycle_billing ? `${label}整单（${range}，房租与水电一次收）` : `${label}（${range}）`
})

// 计租区间：锚点日出账的账单精确到日，老账期仍按自然月首尾展示。
const periodRange = computed(() => coveredDateRange(props.bill.period, props.bill.pay_cycle, props.bill.coverage_end, props.bill.coverage_start) || '—')

const today = computed(() => todayDate())

// 单据行：桌面表格与手机卡片共用同一份数据，保证两端一致、且明细加起来等于合计。
// 内置读数项（水/电/燃气）带读数与单价列；押金与自定义项只是一笔金额。
interface ReceiptRow {
  key: string
  name: string
  kind?: string
  detail: string
  amount: number
  isReading: boolean
  lastText?: string
  nowText?: string
  usageText?: string
  priceText?: string
}

// 手机卡片的一行副文本：读数项此前只渲染 row.detail，而 detail 在读数项上恒为空
// （读数搬到了 lastText/nowText/usageText/priceText），于是手机上只剩「水费 45.00」，
// 用量与单价全丢（桌面表格正常，2026-10-11 审计发现的回归）。这里把三列读数
// 拼成一行给卡片用，两条渲染路径的数据来源仍是同一份 receiptRows。
function mobileDetail(row: ReceiptRow): string {
  if (!row.isReading) return row.detail
  const parts: string[] = []
  if (show('readings') && row.lastText && row.lastText !== '—') parts.push(`上次 ${row.lastText}`)
  if (show('readings') && row.nowText && row.nowText !== '—') parts.push(`本次 ${row.nowText}`)
  if (show('readings') && row.usageText && row.usageText !== '—') parts.push(`用量 ${row.usageText}`)
  if (show('unit_price') && row.priceText) parts.push(row.priceText.includes('/月') ? row.priceText : `单价 ${row.priceText}`)
  return parts.join(' · ')
}

const receiptRows = computed<ReceiptRow[]>(() => {
  const b = props.bill
  const unit = (k: MeterKind) => (k === 'water' ? '吨' : k === 'elec' ? '度' : '方')
  const reading = (key: MeterKind, name: string, last: number, now: number, price: number, amount: number, monthly: boolean): ReceiptRow => {
    if (monthly) {
      // 包月水费不看抄表：读数与用量列留空，单价即每月金额
      return { key, name, detail: '', amount, isReading: true,
        lastText: '—', nowText: '—', usageText: '—', priceText: `${formatMoney(price)} 元/月` }
    }
    const u = unit(key)
    return { key, name, detail: '', amount, isReading: true,
      lastText: `${formatMeterNumber(last, key)}${meterUnitSuffix(u)}`, nowText: `${formatMeterNumber(now, key)}${meterUnitSuffix(u)}`,
      usageText: `${formatMeterNumber(usage(last, now), key)}${meterUnitSuffix(u)}`, priceText: `${formatMoney(price)} 元/${u}` }
  }

  // 优先用后端 bill_items（含押金与自定义收费项目），保证与合计同源。
  if (props.items && props.items.length) {
    const rows: ReceiptRow[] = []
    // 被设为「单据不单列」的项目：不单独出现，但金额不能凭空丢掉——
    // 否则单据明细加起来会比合计少一截（正是这次粉丝反馈的问题形态）。
    // 统一合并成一行「其他费用」，合计仍然对得上。
    const hidden: { name: string; amount: number }[] = []
    let hiddenTotal = 0
    for (const it of props.items) {
      if (it.receipt_hidden) {
        if (Math.abs(it.amount) > 0.005) {
          hidden.push({ name: it.name, amount: it.amount })
          hiddenTotal += it.amount
        }
        continue
      }
      if (it.key === 'water') {
        rows.push(reading('water', it.name, b.water_last, b.water_now, b.water_price, it.amount, b.water_mode === 'monthly'))
      } else if (it.key === 'elec') {
        if (b.elec_tou) {
          // 峰谷分时：峰/谷分列用量与单价，再给合计行，单据上能对上分表读数
          const peakUsage = usage(b.elec_peak_last, b.elec_peak_now)
          const valleyUsage = usage(b.elec_valley_last, b.elec_valley_now)
          rows.push({
            key: 'elec_peak', name: '电费（峰）', detail: '',
            amount: Math.round(peakUsage * b.elec_peak_price * 100) / 100,
            isReading: true,
            lastText: `${formatMeterNumber(b.elec_peak_last, 'elec')}${meterUnitSuffix('度')}`, nowText: `${formatMeterNumber(b.elec_peak_now, 'elec')}${meterUnitSuffix('度')}`,
            usageText: `${formatMeterNumber(peakUsage, 'elec')}${meterUnitSuffix('度')}`, priceText: `${formatMoney(b.elec_peak_price)} 元/度`,
          })
          rows.push({
            key: 'elec_valley', name: '电费（谷）', detail: '',
            amount: Math.round(valleyUsage * b.elec_valley_price * 100) / 100,
            isReading: true,
            lastText: `${formatMeterNumber(b.elec_valley_last, 'elec')}${meterUnitSuffix('度')}`, nowText: `${formatMeterNumber(b.elec_valley_now, 'elec')}${meterUnitSuffix('度')}`,
            usageText: `${formatMeterNumber(valleyUsage, 'elec')}${meterUnitSuffix('度')}`, priceText: `${formatMoney(b.elec_valley_price)} 元/度`,
          })
          // 合计金额挂在谷行上会拆错——用 detail 合计行校准：把差额并进最后一行
          // 改为：峰谷两行已分列，若与 it.amount 有分差，把差额记在谷行上，
          // 保证「明细之和 = 合计」。
          const splitSum = Math.round((peakUsage * b.elec_peak_price + valleyUsage * b.elec_valley_price) * 100) / 100
          const gap = Math.round((it.amount - splitSum) * 100) / 100
          if (Math.abs(gap) >= 0.01) {
            const last = rows[rows.length - 1]
            last.amount = Math.round((last.amount + gap) * 100) / 100
          }
        } else {
          rows.push(reading('elec', it.name, b.elec_last, b.elec_now, b.elec_price, it.amount, false))
        }
      } else if (it.key === 'gas') {
        rows.push(reading('gas', it.name, b.gas_last, b.gas_now, b.gas_price, it.amount, false))
      } else {
        rows.push({ key: it.key, name: it.name, kind: it.kind, detail: it.detail, amount: it.amount, isReading: false })
      }
    }
    if (hidden.length) {
      // 逐项名称刻意不写进明细说明：房东选择「单据不显示」往往就是不想让租户
      // 看到具体名目（例如平台服务费），列出来等于没隐藏。
      rows.push({
        key: 'receipt_hidden_merged',
        name: '其他费用',
        detail: hidden.length > 1 ? '合计' : '',
        amount: Math.round(hiddenTotal * 100) / 100,
        isReading: false,
      })
    }
    return rows
  }

  // 回退：后端没给明细时由 bills 固定列生成（老数据兼容），含押金与自定义合计。
  //
  // 电/燃气按**金额**决定是否出现，而不是按表种开关：单据是账单快照，
  // 历史账单真收过的电费必须照旧印出来（2026-10-30 表种开关只影响新账单）。
  // 反过来，关掉表种后新账单的这两项金额是 0，自然不会印出「电费 0.00」这种噪音。
  const rows: ReceiptRow[] = []
  rows.push({ key: 'rent', name: '租金', detail: '', amount: b.rent, isReading: false })
  rows.push(reading('water', b.water_mode === 'monthly' ? '水费（包月）' : '水费',
    b.water_last, b.water_now, b.water_price, b.water_fee, b.water_mode === 'monthly'))
  // 电费：峰谷分时房拆成峰/谷两行（与账单明细口径一致），单一电价房一行。
  // 两者都按**金额**决定是否出现——关掉表种后新账单金额为 0，不再印出
  // 「电费 0.00」这种噪音；历史真收过的费用照旧印出（单据是账单快照）。
  if (b.elec_tou) {
    const peakUsage = usage(b.elec_peak_last, b.elec_peak_now)
    const valleyUsage = usage(b.elec_valley_last, b.elec_valley_now)
    const peakAmount = Math.round(peakUsage * b.elec_peak_price * 100) / 100
    if (peakAmount > 0) {
      rows.push({
        key: 'elec_peak', name: '电费（峰）', detail: '', amount: peakAmount,
        isReading: true,
        lastText: `${formatMeterNumber(b.elec_peak_last, 'elec')}${meterUnitSuffix('度')}`, nowText: `${formatMeterNumber(b.elec_peak_now, 'elec')}${meterUnitSuffix('度')}`,
        usageText: `${formatMeterNumber(peakUsage, 'elec')}${meterUnitSuffix('度')}`, priceText: `${formatMoney(b.elec_peak_price)} 元/度`,
      })
    }
    const valleyAmount = Math.round((b.elec_fee - peakAmount) * 100) / 100
    if (valleyAmount > 0) {
      rows.push({
        key: 'elec_valley', name: '电费（谷）', detail: '', amount: valleyAmount,
        isReading: true,
        lastText: `${formatMeterNumber(b.elec_valley_last, 'elec')}${meterUnitSuffix('度')}`, nowText: `${formatMeterNumber(b.elec_valley_now, 'elec')}${meterUnitSuffix('度')}`,
        usageText: `${formatMeterNumber(valleyUsage, 'elec')}${meterUnitSuffix('度')}`, priceText: `${formatMoney(b.elec_valley_price)} 元/度`,
      })
    }
  } else if (b.elec_fee > 0) {
    rows.push(reading('elec', '电费', b.elec_last, b.elec_now, b.elec_price, b.elec_fee, false))
  }
  if (b.gas_fee > 0) {
    rows.push(reading('gas', '燃气费', b.gas_last, b.gas_now, b.gas_price, b.gas_fee, false))
  }
  rows.push({ key: 'sanitation', name: '卫生费', detail: '', amount: b.sanitation_fee, isReading: false })
  rows.push({ key: 'management', name: '管理费', detail: '', amount: b.management_fee, isReading: false })
  if (b.deposit_fee > 0) {
    rows.push({ key: 'deposit', name: '押金', detail: '入住押金，退租时结算退还', amount: b.deposit_fee, isReading: false })
  }
  if (Math.abs(b.extra_amount || 0) > 0.005) {
    rows.push({ key: 'custom', name: '其他费用', detail: '自定义收费项目合计', amount: b.extra_amount, isReading: false })
  }
  return rows
})


function usage(last: number, now: number): number {
  return now > last ? Math.round((now - last) * 100) / 100 : 0
}
function fmtDate(s: string): string {
  return formatDate(s, '')
}
</script>

<style scoped>
/* 单据内部排版类（此前只写 class 没有定义样式，导致基本信息与表格挤压换行） */
.receipt-grid {
  @apply grid grid-cols-1 sm:grid-cols-2 gap-x-4 gap-y-1.5;
}
.receipt-left {
  @apply min-w-0 space-y-1.5;
}
.receipt-dates {
  /* 2026-12-15 粉丝反馈：收据基本信息的值都靠右、左右两栏错开，看着不齐。
     标签后紧跟值、整组从左往右排（数值列仍保持右对齐，方便核对金额）。 */
  @apply min-w-0 justify-self-start pr-1 sm:pr-3;
  display: grid;
  grid-template-columns: auto auto;
  justify-content: start;
  column-gap: 1rem;
  row-gap: 0.375rem;
}
.receipt-item {
  @apply flex items-baseline justify-between gap-2 min-w-0;
}
.receipt-label {
  @apply text-muted-foreground shrink-0;
}
/* 值一律允许换行：房号/租户/开单人可能是很长的「小区+楼栋+商铺」或长名字，
   此前 truncate 会直接显示省略号、打印出来也缺字（2026-12-10 用户反馈打印显示不全）。 */
.receipt-value {
  /* flex-1：占满标签右侧的剩余宽度，窄纸（58mm）下按行宽换行，而不是被挤成一行一个字。 */
  @apply text-left min-w-0 flex-1;
  overflow-wrap: anywhere;
  word-break: break-word;
}
/* 日期/编号这类定长数字保持不换行，避免从中间断开。 */
.receipt-date-value {
  @apply whitespace-nowrap;
}
.receipt-th {
  @apply px-2 py-2 font-medium whitespace-nowrap;
}
/* 明细单元格默认允许换行（项目名可能很长），数字列带 tabular-nums 仍不换行。 */
.receipt-td {
  @apply px-2 py-2 align-top;
  overflow-wrap: anywhere;
  word-break: break-word;
}
.receipt-td.tabular-nums {
  white-space: nowrap;
}

/* PDF 渲染（BillPdfModal / 单张保存 PDF）：html2canvas 不吃 @media print，
   手机视口下也不能退成卡片版——固定在 794px A4 画布上输出桌面表格版式。 */
.receipt-pdf-mode .receipt-table { display: table !important; }
.receipt-pdf-mode .receipt-mobile { display: none !important; }
.receipt-pdf-mode .receipt-grid { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr) !important; }
.receipt-pdf-mode .receipt-dates { justify-self: start !important; }

/* 打印：页面隔离由 print-root.ts（body 直属 #print-root + display 隔离）负责，
   这里只管单据本体——强制输出表格版明细、隐藏手机卡片、打印配色。
   注意：隐藏页面其余内容的规则不能写在本组件的 scoped 样式里，
   `body *` 会被编译成 `body[data-v-xxx] *` 而永远匹配不到（旧版打印整张网页的根因）。 */
@media print {
  /* 打印始终输出表格版明细，隐藏手机卡片版 */
  .receipt-table {
    display: table !important;
  }
  /* 小票纸（58mm/A5）窄：基本信息强制单列，值占整行宽度再换行，
     否则两列各占一半会把长房号/长租户挤成一行一个字（2026-12-10 打印不全修复）。 */
  .receipt-grid {
    grid-template-columns: minmax(0, 1fr) !important;
  }
  .receipt-dates {
    justify-self: start !important;
  }
  .receipt-mobile {
    display: none !important;
  }
  .receipt {
    border: none !important;
    box-shadow: none !important;
    background: white !important;
    border-radius: 0 !important;
  }
  .dark .receipt {
    background: white !important;
  }
  .receipt .text-foreground,
  .receipt .receipt-value,
  .receipt .receipt-td {
    color: #111 !important;
  }
  .receipt .text-muted-foreground {
    color: #444 !important;
  }
  @page {
    size: A5 portrait;
    margin: 12mm;
  }
}
</style>
