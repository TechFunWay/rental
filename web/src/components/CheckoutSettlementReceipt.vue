<template>
  <div class="checkout-settlement-receipt">
    <div class="no-print mb-2 flex items-center justify-end gap-2">
      <button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" @click="printReceipt">打印</button>
      <button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" :disabled="sharing" @click="shareReceipt">
        {{ sharing ? '分享中…' : '分享' }}
      </button>
    </div>

    <article ref="paperEl" class="checkout-receipt-paper rounded-xl border border-border bg-surface p-3 sm:rounded-2xl sm:p-6">
      <header class="border-b-2 border-dashed border-border pb-3 mb-3 text-center sm:pb-4 sm:mb-4">
        <h2 class="text-base font-bold tracking-wide text-foreground sm:text-xl">退租结算单</h2>
        <p class="mt-1 text-[11px] text-muted-foreground sm:text-xs">房屋退租费用与押金结算凭证</p>
        <p class="mt-0.5 text-[11px] text-muted-foreground tabular-nums sm:text-xs">结算单号：{{ settlement.settlement_no || '—' }}</p>
      </header>

      <section class="mb-3 grid grid-cols-1 gap-1.5 text-[11px] sm:mb-4 sm:grid-cols-2 sm:gap-2 sm:text-xs">
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">租户</span><span class="font-semibold text-foreground">{{ settlement.tenant_name || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">房源</span><span class="font-semibold text-foreground">{{ settlement.room_label || settlement.room_no || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">退租日期</span><span class="text-foreground tabular-nums">{{ settlement.move_out_date || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">确认时间</span><span class="text-foreground tabular-nums">{{ formatDateTime(settlement.confirmed_at) }}</span></div>
      </section>

      <section class="mb-3 rounded-lg border border-border bg-muted/30 p-2.5 sm:mb-4 sm:rounded-xl sm:p-3">
        <div class="mb-1 flex items-center justify-between gap-2">
          <h3 class="text-[13px] font-semibold text-foreground sm:text-sm">末表读数</h3>
          <span class="text-[10px] text-muted-foreground">{{ readingMeta }}</span>
        </div>
        <div v-if="readingLines.length" class="space-y-0.5 text-[11px] leading-5 text-foreground tabular-nums sm:text-xs">
          <p v-for="line in readingLines" :key="line.label"><span class="font-semibold">{{ line.label }}</span> {{ line.text }}</p>
        </div>
        <p v-else class="text-[11px] leading-5 text-foreground tabular-nums sm:text-xs">{{ readingText }}</p>
      </section>

      <table class="mb-3 hidden w-full border border-border text-xs sm:mb-4 sm:table sm:text-sm">
        <thead>
          <tr class="bg-muted/60 text-muted-foreground">
            <th class="px-2 py-2 text-left font-medium">项目</th>
            <th class="px-2 py-2 text-left font-medium">类型</th>
            <th class="px-2 py-2 text-right font-medium">金额（元）</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in items" :key="item.fee_key" class="border-t border-border">
            <td class="px-2 py-2 text-foreground">
              {{ item.name }}
              <span v-if="item.detail" class="ml-1 text-[10px] text-muted-foreground">{{ item.detail }}</span>
            </td>
            <td class="px-2 py-2 text-muted-foreground">{{ item.kind === 'credit' ? '抵扣 / 可退' : '应承担费用' }}</td>
            <td class="px-2 py-2 text-right text-foreground tabular-nums">{{ formatMoney(item.amount) }}</td>
          </tr>
        </tbody>
      </table>

      <div class="mb-3 space-y-1.5 sm:hidden">
        <div v-for="item in items" :key="item.fee_key" class="flex items-start justify-between gap-3 rounded-lg border border-border px-2.5 py-2">
          <div class="min-w-0">
            <div class="text-xs font-medium text-foreground">{{ item.name }}</div>
            <div class="text-[10px] text-muted-foreground">{{ item.kind === 'credit' ? '抵扣 / 可退' : '应承担费用' }}<span v-if="item.detail"> · {{ item.detail }}</span></div>
          </div>
          <div class="shrink-0 text-xs font-semibold text-foreground tabular-nums">{{ formatMoney(item.amount) }}</div>
        </div>
      </div>

      <section class="rounded-lg border border-border bg-muted/30 p-2.5 text-xs sm:rounded-xl sm:p-3 sm:text-sm">
        <div class="flex justify-between gap-3 py-0.5"><span class="text-muted-foreground">应承担费用合计</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(settlement.charges_total) }}</span></div>
        <div class="flex justify-between gap-3 py-0.5"><span class="text-muted-foreground">押金及抵扣合计</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(settlement.credits_total) }}</span></div>
        <div class="mt-1 flex justify-between gap-3 border-t border-border pt-1.5">
          <span class="font-bold text-foreground">应退金额</span>
          <span class="font-bold text-emerald-600 dark:text-emerald-400 tabular-nums">￥{{ formatMoney(settlement.refund_amount) }}</span>
        </div>
        <div class="flex justify-between gap-3">
          <span class="font-bold text-foreground">应补金额</span>
          <span class="font-bold text-rose-600 dark:text-rose-400 tabular-nums">￥{{ formatMoney(settlement.due_amount) }}</span>
        </div>
      </section>

      <footer class="mt-3 space-y-1 text-[10px] leading-4 text-muted-foreground sm:mt-4 sm:text-[11px]">
        <p v-if="settlement.shared_room">同房多租户 / 换租场景：本单已明确确认由 {{ settlement.tenant_name }} 承担的金额。</p>
        <p v-if="settlement.note" class="whitespace-pre-line break-words text-foreground">备注：{{ settlement.note }}</p>
        <p>本结算单不修改历史账单，也不代表系统已生成收款或退款流水。</p>
        <div class="flex flex-col gap-1 pt-1 sm:flex-row sm:justify-between">
          <span>出租方签字：＿＿＿＿＿＿</span>
          <span>承租方签字：＿＿＿＿＿＿</span>
        </div>
      </footer>
    </article>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { appendPrintPage } from '../utils/print-root'
import { shareReceiptText } from '../utils/receipt-share'
import { safeTextFilename } from '../utils/receipt-text'
import { toast } from '../utils/toast'
import { formatMeterNumber, formatMoney, meterUnitSuffix, type MeterKind } from '../utils/meterDisplay'

interface FinalReading {
  water: number
  elec: number
  gas: number
  elec_peak?: number | null
  elec_valley?: number | null
  water_last?: number | null
  elec_last?: number | null
  gas_last?: number | null
  elec_peak_last?: number | null
  elec_valley_last?: number | null
  water_usage?: number | null
  elec_usage?: number | null
  gas_usage?: number | null
  elec_peak_usage?: number | null
  elec_valley_usage?: number | null
  water_price?: number | null
  elec_price?: number | null
  gas_price?: number | null
  elec_peak_price?: number | null
  elec_valley_price?: number | null
  water_mode?: string
  elec_tou?: boolean
  source: string
  period: string
  read_at: string
  missing: boolean
}

interface Settlement {
  id: number
  settlement_no: string
  tenant_name: string
  room_no: string
  room_label: string
  move_out_date: string
  confirmed_at: string
  property_fee?: number
  charges_total: number
  credits_total: number
  refund_amount: number
  due_amount: number
  final_reading: FinalReading
  shared_room: boolean
  note: string
}

interface SettlementItem {
  fee_key: string
  name: string
  kind: string
  amount: number
  detail: string
}

const props = defineProps<{ settlement: Settlement; items: SettlementItem[] }>()
const paperEl = ref<HTMLElement | null>(null)
const sharing = ref(false)
let removeStaged: (() => void) | null = null

onMounted(() => {
  if (paperEl.value) removeStaged = appendPrintPage(paperEl.value)
})
onBeforeUnmount(() => {
  removeStaged?.()
  removeStaged = null
})

function formatReading(value: number | null | undefined, meter: MeterKind): string {
  return formatMeterNumber(value, meter)
}

function formatDateTime(value: string): string {
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
}

const readingMeta = computed(() => {
  const reading = props.settlement.final_reading
  if (!reading || reading.missing) return '暂无末表记录'
  const source = reading.source === 'meter_record' ? '抄表台账' : reading.source === 'bill' ? '账单快照' : '手工记录'
  return [source, reading.period, reading.read_at].filter(Boolean).join(' · ')
})

const readingText = computed(() => {
  const reading = props.settlement.final_reading
  if (!reading || reading.missing) return '未找到退租日期前的末表读数，请在结算备注中说明核对情况。'
  const parts = [
    `水 ${formatMeterNumber(reading.water, 'water')}${meterUnitSuffix('吨')}`,
    `电 ${formatMeterNumber(reading.elec, 'elec')}${meterUnitSuffix('度')}`,
    `燃气 ${formatMeterNumber(reading.gas, 'gas')}${meterUnitSuffix('方')}`,
  ]
  if (reading.elec_peak != null) parts.push(`峰 ${formatMeterNumber(reading.elec_peak, 'elec')}${meterUnitSuffix('度')}`)
  if (reading.elec_valley != null) parts.push(`谷 ${formatMeterNumber(reading.elec_valley, 'elec')}${meterUnitSuffix('度')}`)
  return parts.join(' · ')
})

const readingLines = computed(() => {
  const reading = props.settlement.final_reading
  if (!reading || (reading.water_last == null && reading.elec_last == null && reading.gas_last == null)) return []
  const line = (label: string, last: number | null | undefined, now: number | null | undefined, usage: number | null | undefined, price: number | null | undefined, unit: string, priceUnit: string, meter: MeterKind) => ({
    label,
    text: `${formatReading(last, meter)}${meterUnitSuffix(unit)} → ${formatReading(now, meter)}${meterUnitSuffix(unit)} · 用量 ${formatReading(usage, meter)}${meterUnitSuffix(unit)}${price == null ? '' : ` · 单价 ${formatMoney(price)} 元/${priceUnit}`}`,
  })
  const lines = [
    line('水表', reading.water_last, reading.water, reading.water_usage, reading.water_price, '吨', reading.water_mode === 'monthly' ? '月' : '吨', 'water'),
    line('电表', reading.elec_last, reading.elec, reading.elec_usage, reading.elec_tou ? null : reading.elec_price, '度', '度', 'elec'),
    line('燃气表', reading.gas_last, reading.gas, reading.gas_usage, reading.gas_price, '方', '方', 'gas'),
  ]
  if (reading.elec_tou || reading.elec_peak != null || reading.elec_valley != null) {
    lines.push(
      line('电表（峰）', reading.elec_peak_last, reading.elec_peak, reading.elec_peak_usage, reading.elec_peak_price, '度', '度', 'elec'),
      line('电表（谷）', reading.elec_valley_last, reading.elec_valley, reading.elec_valley_usage, reading.elec_valley_price, '度', '度', 'elec'),
    )
  }
  return lines
})

async function printReceipt() {
  await nextTick()
  window.print()
}

const shareText = computed(() => {
  const s = props.settlement
  const lines = [
    '退租结算单',
    `结算单号：${s.settlement_no || '—'}`,
    `租户：${s.tenant_name || '—'}`,
    `房源：${s.room_label || s.room_no || '—'}`,
    `退租日期：${s.move_out_date || '—'}`,
    `确认时间：${formatDateTime(s.confirmed_at)}`,
    ...(readingLines.value.length
      ? ['—— 末表读数 ——', ...readingLines.value.map((line) => `${line.label}：${line.text}`)]
      : [`末表读数：${readingText.value}`]),
    '—— 结算明细 ——',
    ...props.items.map((item) => `${item.name}（${item.kind === 'credit' ? '抵扣/可退' : '费用'}）：${formatMoney(item.amount)} 元`),
    `应承担费用合计：${formatMoney(s.charges_total)} 元`,
    `押金及抵扣合计：${formatMoney(s.credits_total)} 元`,
    `应退金额：${formatMoney(s.refund_amount)} 元`,
    `应补金额：${formatMoney(s.due_amount)} 元`,
  ]
  if (s.shared_room) lines.push('同房多租户/换租场景：本单已明确当前租户承担金额。')
  if (s.note) lines.push(`备注：${s.note}`)
  lines.push('本结算单不修改历史账单，也不代表系统已生成收款或退款流水。')
  return lines.join('\n')
})

async function shareReceipt() {
  if (sharing.value) return
  sharing.value = true
  try {
    const result = await shareReceiptText({
      title: `退租结算单-${props.settlement.tenant_name || '租户'}`,
      text: shareText.value,
      filename: safeTextFilename('退租结算单', props.settlement.move_out_date, props.settlement.room_label || props.settlement.room_no),
    })
    if (result === 'downloaded') toast('当前环境不支持系统分享，已下载 TXT 结算单')
    else if (result === 'failed') toast('分享失败，请使用打印功能', 'error')
    else if (result === 'shared-file' || result === 'shared-text') toast('已打开系统分享')
  } finally {
    sharing.value = false
  }
}
</script>

<style scoped>
.checkout-receipt-paper {
  print-color-adjust: exact;
  -webkit-print-color-adjust: exact;
}
@media print {
  .no-print { display: none !important; }
  .checkout-receipt-paper {
    border: none !important;
    border-radius: 0 !important;
    box-shadow: none !important;
    background: #fff !important;
    color: #111 !important;
  }
  .checkout-receipt-paper :deep(.text-foreground),
  .checkout-receipt-paper :deep(.text-muted-foreground) { color: #111 !important; }
  .checkout-receipt-paper :deep(.bg-muted\/30),
  .checkout-receipt-paper :deep(.bg-muted\/60) { background: #f5f5f5 !important; }
  @page { size: A4 portrait; margin: 12mm; }
}
</style>
