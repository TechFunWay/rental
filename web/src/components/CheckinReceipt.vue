<template>
  <div class="checkin-receipt">
    <div class="no-print mb-2 flex items-center justify-end gap-2">
      <button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" @click="printReceipt">打印</button>
      <button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" :disabled="sharing" @click="shareReceipt">
        {{ sharing ? '分享中…' : '分享 / TXT' }}
      </button>
    </div>

    <article ref="paperEl" class="checkin-receipt-paper rounded-xl border border-border bg-surface p-3 sm:rounded-2xl sm:p-6">
      <header class="mb-3 border-b-2 border-dashed border-border pb-3 text-center sm:mb-4 sm:pb-4">
        <h2 class="text-base font-bold tracking-wide text-foreground sm:text-xl">{{ property.name || '入住收据' }}</h2>
        <p class="mt-1 text-[11px] text-muted-foreground sm:text-xs">租户入住费用收缴凭证</p>
      </header>

      <section class="mb-3 grid grid-cols-1 gap-1.5 text-[11px] sm:mb-4 sm:grid-cols-2 sm:gap-2 sm:text-xs">
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">租户</span><span class="font-semibold text-foreground">{{ tenant.name || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">联系电话</span><span class="text-foreground tabular-nums">{{ tenant.phone || '—' }}</span></div>
        <div v-if="maskedID" class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">证件号</span><span class="text-foreground tabular-nums">{{ maskedID }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">房源</span><span class="font-semibold text-foreground">{{ room.room_label || room.room_no || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">入住日期</span><span class="text-foreground tabular-nums">{{ tenant.move_in_date || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">租约到期</span><span class="text-foreground tabular-nums">{{ tenant.lease_end_date || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">单据日期</span><span class="text-foreground tabular-nums">{{ date || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">出租方</span><span class="text-foreground">{{ property.contact || '—' }}</span></div>
      </section>

      <section class="mb-3 grid grid-cols-2 gap-2 text-[11px] sm:mb-4 sm:text-xs">
        <div class="rounded-lg border border-border bg-muted/30 px-2.5 py-2"><span class="block text-muted-foreground">租金</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(rent) }}</span></div>
        <div class="rounded-lg border border-border bg-muted/30 px-2.5 py-2"><span class="block text-muted-foreground">押金</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(deposit) }}</span></div>
      </section>

      <section class="mb-3 rounded-lg border border-border p-2.5 sm:mb-4 sm:rounded-xl sm:p-3">
        <div class="mb-1.5 flex flex-wrap items-center justify-between gap-1">
          <h3 class="text-[13px] font-semibold text-foreground sm:text-sm">首期费用</h3>
          <span v-if="bill" class="text-[10px] text-muted-foreground tabular-nums">{{ bill.period }}<template v-if="coverageText"> · {{ coverageText }}</template></span>
        </div>
        <template v-if="bill">
          <table class="hidden w-full border border-border text-xs sm:table sm:text-sm">
            <thead>
              <tr class="bg-muted/60 text-muted-foreground">
                <th class="px-2 py-2 text-left font-medium">项目</th>
                <th class="px-2 py-2 text-left font-medium">说明</th>
                <th class="px-2 py-2 text-right font-medium">金额（元）</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="item in items" :key="item.key" class="border-t border-border">
                <td class="px-2 py-2 text-foreground">{{ item.name }}</td>
                <td class="px-2 py-2 text-muted-foreground">{{ item.detail || '—' }}</td>
                <td class="px-2 py-2 text-right text-foreground tabular-nums">{{ formatMoney(item.amount) }}</td>
              </tr>
            </tbody>
          </table>
          <div class="space-y-1.5 sm:hidden">
            <div v-for="item in items" :key="item.key" class="flex items-start justify-between gap-3 rounded-lg border border-border px-2.5 py-2">
              <div class="min-w-0">
                <div class="text-xs font-medium text-foreground">{{ item.name }}</div>
                <div v-if="item.detail" class="text-[10px] text-muted-foreground">{{ item.detail }}</div>
              </div>
              <div class="shrink-0 text-xs font-semibold text-foreground tabular-nums">{{ formatMoney(item.amount) }}</div>
            </div>
          </div>
          <div class="mt-2 space-y-0.5 border-t border-border pt-2 text-[11px] sm:text-xs">
            <div class="flex justify-between gap-3"><span class="text-muted-foreground">首期费用合计</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(bill.total_amount) }}</span></div>
            <div class="flex justify-between gap-3"><span class="font-bold text-foreground">首期应缴</span><span class="font-bold text-foreground tabular-nums">￥{{ formatMoney(payableOf(bill)) }}</span></div>
          </div>
        </template>
        <p v-else class="text-[11px] leading-5 text-muted-foreground">暂无首期账单，费用明细留空；可先打印入住信息，补开账单后再补打。</p>
      </section>

      <section class="rounded-lg border border-border bg-muted/30 p-2.5 text-[11px] sm:rounded-xl sm:p-3 sm:text-xs">
        <div class="flex justify-between gap-3 py-0.5"><span class="text-muted-foreground">实收金额</span><span class="font-bold text-foreground tabular-nums">{{ receivedText }}</span></div>
        <div class="flex justify-between gap-3 py-0.5"><span class="text-muted-foreground">收款方式</span><span class="font-semibold text-foreground">{{ paymentMethod || '未填写' }}</span></div>
      </section>

      <footer class="mt-3 space-y-1 text-[10px] leading-4 text-muted-foreground sm:mt-4 sm:text-[11px]">
        <p v-if="property.note" class="whitespace-pre-line break-words">{{ property.note }}</p>
        <p>实收金额与收款方式为手填凭证信息，不代表系统已登记收款。</p>
        <div class="flex flex-col gap-1 pt-2 sm:flex-row sm:justify-between">
          <span>出租方签字：＿＿＿＿＿＿</span>
          <span>承租方签字：＿＿＿＿＿＿</span>
        </div>
      </footer>
    </article>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { payableOf, type CheckinReceiptPayload } from '../api/rental'
import { appendPrintPage } from '../utils/print-root'
import { shareReceiptText } from '../utils/receipt-share'
import { safeMaskedIDCard, safeTextFilename } from '../utils/receipt-text'
import { coveredDateRange } from '../utils/cycle'
import { toast } from '../utils/toast'
import { formatMoney } from '../utils/meterDisplay'

const props = defineProps<{
  data: CheckinReceiptPayload
  receivedAmount: number | null
  paymentMethod: string
  date: string
}>()

const paperEl = ref<HTMLElement | null>(null)
const sharing = ref(false)
let removeStaged: (() => void) | null = null

const tenant = computed(() => props.data.tenant)
const room = computed(() => props.data.room)
const property = computed(() => props.data.property)
const bill = computed(() => props.data.first_bill)
const items = computed(() => props.data.items || [])
const maskedID = computed(() => safeMaskedIDCard(tenant.value.id_card_masked))
const rent = computed(() => bill.value?.rent ?? room.value.default_rent)
const deposit = computed(() => bill.value && bill.value.deposit_fee > 0 ? bill.value.deposit_fee : tenant.value.deposit)
const coverageText = computed(() => bill.value ? coveredDateRange(bill.value.period, bill.value.pay_cycle, bill.value.coverage_end, bill.value.coverage_start) : '')
const receivedText = computed(() => props.receivedAmount == null ? '未填写' : `￥${formatMoney(props.receivedAmount)}`)

function stagePrint() {
  removeStaged?.()
  removeStaged = paperEl.value ? appendPrintPage(paperEl.value) : null
}

onMounted(stagePrint)
watch(() => [props.data.tenant.id, props.receivedAmount, props.paymentMethod, props.date] as const, stagePrint)
onBeforeUnmount(() => {
  removeStaged?.()
  removeStaged = null
})

async function printReceipt() {
  await nextTick()
  stagePrint()
  window.print()
}

const shareText = computed(() => {
  const lines = [
    property.value.name || '入住收据',
    '租户入住费用收缴凭证',
    `租户：${tenant.value.name || '—'}`,
    `联系电话：${tenant.value.phone || '—'}`,
  ]
  if (maskedID.value) lines.push(`证件号：${maskedID.value}`)
  lines.push(
    `房源：${room.value.room_label || room.value.room_no || '—'}`,
    `入住日期：${tenant.value.move_in_date || '—'}`,
    `租约到期：${tenant.value.lease_end_date || '—'}`,
    `单据日期：${props.date || '—'}`,
    `租金：${formatMoney(rent.value)} 元`,
    `押金：${formatMoney(deposit.value)} 元`,
    '—— 首期费用 ——',
  )
  if (bill.value) {
    lines.push(`账期：${bill.value.period}${coverageText.value ? `（${coverageText.value}）` : ''}`)
    lines.push(...items.value.map((item) => `${item.name}${item.detail ? `（${item.detail}）` : ''}：${formatMoney(item.amount)} 元`))
    lines.push(`首期费用合计：${formatMoney(bill.value.total_amount)} 元`)
    lines.push(`首期应缴：${formatMoney(payableOf(bill.value))} 元`)
  } else {
    lines.push('暂无首期账单')
  }
  lines.push(`实收金额：${receivedText.value}`)
  lines.push(`收款方式：${props.paymentMethod || '未填写'}`)
  if (property.value.note) lines.push(property.value.note)
  lines.push('实收金额与收款方式为手填凭证信息，不代表系统已登记收款。')
  lines.push('出租方签字：________', '承租方签字：________')
  return lines.join('\n')
})

async function shareReceipt() {
  if (sharing.value) return
  sharing.value = true
  try {
    const result = await shareReceiptText({
      title: `入住收据-${tenant.value.name || '租户'}`,
      text: shareText.value,
      filename: safeTextFilename('入住收据', props.date, room.value.room_label || room.value.room_no),
    })
    if (result === 'downloaded') toast('当前环境不支持系统分享，已下载 TXT 入住收据')
    else if (result === 'failed') toast('分享失败，请使用打印功能', 'error')
    else if (result === 'shared-file' || result === 'shared-text') toast('已打开系统分享')
  } finally {
    sharing.value = false
  }
}
</script>

<style scoped>
.checkin-receipt-paper {
  print-color-adjust: exact;
  -webkit-print-color-adjust: exact;
}
@media print {
  .no-print { display: none !important; }
  .checkin-receipt-paper {
    border: none !important;
    border-radius: 0 !important;
    box-shadow: none !important;
    background: #fff !important;
    color: #111 !important;
  }
  .checkin-receipt-paper :deep(.text-foreground),
  .checkin-receipt-paper :deep(.text-muted-foreground) { color: #111 !important; }
  .checkin-receipt-paper :deep(.bg-muted\/30),
  .checkin-receipt-paper :deep(.bg-muted\/60) { background: #f5f5f5 !important; }
  @page { size: A4 portrait; margin: 12mm; }
}
</style>
