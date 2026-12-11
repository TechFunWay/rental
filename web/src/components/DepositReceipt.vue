<template>
  <div class="deposit-receipt">
    <div class="no-print mb-2 flex items-center justify-end gap-2">
      <button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" @click="printReceipt">打印</button>
      <button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" :disabled="sharing" @click="shareReceipt">
        {{ sharing ? '分享中…' : '分享 / TXT' }}
      </button>
    </div>

    <article ref="paperEl" class="deposit-receipt-paper rounded-xl border border-border bg-surface p-3 sm:rounded-2xl sm:p-6">
      <header class="mb-3 border-b-2 border-dashed border-border pb-3 text-center sm:mb-4 sm:pb-4">
        <h2 class="text-base font-bold tracking-wide text-foreground sm:text-xl">{{ property.name || '押金单' }}</h2>
        <p class="mt-1 text-[11px] text-muted-foreground sm:text-xs">租户入住押金凭证</p>
      </header>

      <section class="mb-3 grid grid-cols-1 gap-1.5 text-[11px] sm:mb-4 sm:grid-cols-2 sm:gap-2 sm:text-xs">
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">租户</span><span class="font-semibold text-foreground">{{ tenant.name || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">联系电话</span><span class="text-foreground tabular-nums">{{ tenant.phone || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">房源</span><span class="font-semibold text-foreground">{{ room.room_label || room.room_no || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">入住日期</span><span class="text-foreground tabular-nums">{{ tenant.move_in_date || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">单据日期</span><span class="text-foreground tabular-nums">{{ date || '—' }}</span></div>
        <div class="flex justify-between gap-3 sm:block"><span class="text-muted-foreground">出租方</span><span class="text-foreground">{{ property.contact || '—' }}</span></div>
      </section>

      <table class="mb-3 hidden w-full border border-border text-xs sm:mb-4 sm:table sm:text-sm">
        <thead>
          <tr class="bg-muted/60 text-muted-foreground">
            <th class="px-2 py-2 text-left font-medium">押金项目</th>
            <th class="px-2 py-2 text-left font-medium">说明</th>
            <th class="px-2 py-2 text-right font-medium">金额（元）</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(item, index) in depositRows" :key="`${item.name}-${index}`" class="border-t border-border">
            <td class="px-2 py-2 text-foreground">{{ item.name || '押金' }}</td>
            <td class="px-2 py-2 text-muted-foreground">{{ item.note || '—' }}</td>
            <td class="px-2 py-2 text-right text-foreground tabular-nums">{{ formatMoney(item.amount) }}</td>
          </tr>
        </tbody>
      </table>

      <div class="mb-3 space-y-1.5 sm:hidden">
        <div v-for="(item, index) in depositRows" :key="`${item.name}-${index}`" class="flex items-start justify-between gap-3 rounded-lg border border-border px-2.5 py-2">
          <div class="min-w-0">
            <div class="text-xs font-medium text-foreground">{{ item.name || '押金' }}</div>
            <div v-if="item.note" class="text-[10px] text-muted-foreground">{{ item.note }}</div>
          </div>
          <div class="shrink-0 text-xs font-semibold text-foreground tabular-nums">{{ formatMoney(item.amount) }}</div>
        </div>
      </div>

      <section class="rounded-lg border border-border bg-muted/30 p-2.5 text-xs sm:rounded-xl sm:p-3 sm:text-sm">
        <div class="flex justify-between gap-3">
          <span class="font-bold text-foreground">押金合计</span>
          <span class="font-bold text-foreground tabular-nums">￥{{ formatMoney(tenant.deposit) }}</span>
        </div>
      </section>

      <footer class="mt-3 space-y-1 text-[10px] leading-4 text-muted-foreground sm:mt-4 sm:text-[11px]">
        <p v-if="property.note" class="whitespace-pre-line break-words">{{ property.note }}</p>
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
import { type CheckinReceiptRoom, type CheckinReceiptTenant, type DepositItem, type PropertyMeta } from '../api/rental'
import { appendPrintPage } from '../utils/print-root'
import { shareReceiptText } from '../utils/receipt-share'
import { safeTextFilename } from '../utils/receipt-text'
import { toast } from '../utils/toast'
import { formatMoney } from '../utils/meterDisplay'

const props = defineProps<{
  tenant: CheckinReceiptTenant
  room: CheckinReceiptRoom
  property: PropertyMeta
  date: string
}>()

const paperEl = ref<HTMLElement | null>(null)
const sharing = ref(false)
let removeStaged: (() => void) | null = null

const depositRows = computed<DepositItem[]>(() => {
  if (props.tenant.deposit_items?.length) return props.tenant.deposit_items
  return [{ name: '押金', amount: props.tenant.deposit }]
})

function stagePrint() {
  removeStaged?.()
  removeStaged = paperEl.value ? appendPrintPage(paperEl.value) : null
}

onMounted(stagePrint)
watch(() => [props.tenant.id, props.date] as const, stagePrint)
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
    props.property.name || '押金单',
    '租户入住押金凭证',
    `租户：${props.tenant.name || '—'}`,
    `联系电话：${props.tenant.phone || '—'}`,
    `房源：${props.room.room_label || props.room.room_no || '—'}`,
    `入住日期：${props.tenant.move_in_date || '—'}`,
    `单据日期：${props.date || '—'}`,
    '—— 押金明细 ——',
    ...depositRows.value.map((item) => `${item.name || '押金'}${item.note ? `（${item.note}）` : ''}：${formatMoney(item.amount)} 元`),
    `押金合计：${formatMoney(props.tenant.deposit)} 元`,
  ]
  if (props.property.note) lines.push(props.property.note)
  lines.push('出租方签字：________', '承租方签字：________')
  return lines.join('\n')
})

async function shareReceipt() {
  if (sharing.value) return
  sharing.value = true
  try {
    const result = await shareReceiptText({
      title: `押金单-${props.tenant.name || '租户'}`,
      text: shareText.value,
      filename: safeTextFilename('押金单', props.date, props.room.room_label || props.room.room_no),
    })
    if (result === 'downloaded') toast('当前环境不支持系统分享，已下载 TXT 押金单')
    else if (result === 'failed') toast('分享失败，请使用打印功能', 'error')
    else if (result === 'shared-file' || result === 'shared-text') toast('已打开系统分享')
  } finally {
    sharing.value = false
  }
}
</script>

<style scoped>
.deposit-receipt-paper {
  print-color-adjust: exact;
  -webkit-print-color-adjust: exact;
}
@media print {
  .no-print { display: none !important; }
  .deposit-receipt-paper {
    border: none !important;
    border-radius: 0 !important;
    box-shadow: none !important;
    background: #fff !important;
    color: #111 !important;
  }
  .deposit-receipt-paper :deep(.text-foreground),
  .deposit-receipt-paper :deep(.text-muted-foreground) { color: #111 !important; }
  .deposit-receipt-paper :deep(.bg-muted\/30),
  .deposit-receipt-paper :deep(.bg-muted\/60) { background: #f5f5f5 !important; }
  @page { size: A4 portrait; margin: 12mm; }
}
</style>
