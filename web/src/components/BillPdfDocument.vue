<template>
  <!-- PDF 单据：与屏幕上的「收费单据」共用同一份 RentalReceipt 模板。
       旧版这里另写了一套三列表格，导致：① 偏好设置里关掉的收据字段在 PDF 里还出现；
       ② 水电燃气的上下期读数/用量丢成一句「按账单金额…」；版式也和屏幕收据不一样。
       2026-12-15 粉丝群反馈后统一回同一模板，字段开关、读数、样式只有一处来源。 -->
  <div class="bill-pdf-document">
    <RentalReceipt
      :bill="receiptBill"
      :property="property"
      :items="items"
      :settings="settings"
      :print-stage="false"
      pdf
    />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { Bill, PropertyMeta } from '../api/rental'
import RentalReceipt from './RentalReceipt.vue'
import { defaultReceiptSettings, normalizeReceiptSettings, useReceiptStore, type ReceiptBillSnapshot, type ReceiptSettings } from '../stores/receipt'

const props = defineProps<{
  bill: Bill
  property: PropertyMeta
  items: { key: string; name: string; kind: string; amount: number; detail: string; receipt_hidden?: boolean }[]
}>()

const receiptStore = useReceiptStore()
const receiptBill = computed(() => props.bill as Bill & ReceiptBillSnapshot)
// 与 BillsView.receiptSettingsForBill 同口径：账单快照优先，旧单才回退用户默认设置。
const settings = computed<ReceiptSettings>(() => {
  const snapshot = (props.bill as Bill & ReceiptBillSnapshot).receipt_settings
  return normalizeReceiptSettings(snapshot ?? receiptStore.settings ?? defaultReceiptSettings())
})
</script>

<style scoped>
.bill-pdf-document {
  width: 794px;
  /* 不要写死 A4 整页高度：html2pdf 的 pxPageHeight 取整后略小于 1123px，
     内容只有半页也会被 1123px 的 min-height 顶出第二张空白页（2026-12-22 粉丝反馈）。
     高度交给内容决定；PDF 纸张仍是 A4，空白不会变成额外一页。 */
  box-sizing: border-box;
  padding: 30px 36px;
  background: #fff;
}
.bill-pdf-document :deep(.receipt) {
  box-shadow: none !important;
}
</style>
