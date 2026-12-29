<template>
  <!-- PDF 单据：系统默认样式走 RentalReceipt，选择自定义账单模板时走 BillTemplateReceipt。
       两者共用同一份账单数据与字段口径；模板正文由服务端白名单清洗，渲染时动态值全部转义。 -->
  <div
    class="bill-pdf-document"
    :class="{ 'bill-pdf-document--template': !!template }"
    :style="{ width: documentWidth + 'px' }"
  >
    <BillTemplateReceipt
      v-if="template"
      :content="template.content"
      :bill="bill"
      :property="property"
      :items="items"
      :paper="normalizeBillTemplatePaper(template.paper)"
      :print-stage="false"
      pdf
    />
    <RentalReceipt
      v-else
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
import type { Bill, BillTemplateDetail, PropertyMeta } from '../api/rental'
import RentalReceipt from './RentalReceipt.vue'
import BillTemplateReceipt from './bill/BillTemplateReceipt.vue'
import { defaultReceiptSettings, normalizeReceiptSettings, useReceiptStore, type ReceiptBillSnapshot, type ReceiptSettings } from '../stores/receipt'
import { billTemplatePaperWidth, normalizeBillTemplatePaper } from '../utils/receiptPaper'

const props = defineProps<{
  bill: Bill
  property: PropertyMeta
  items: { key: string; name: string; kind: string; amount: number; detail: string; receipt_hidden?: boolean }[]
  /** 选中的自定义账单模板；为空时沿用系统默认收费单据 */
  template?: Pick<BillTemplateDetail, 'content' | 'paper'> | null
}>()

const receiptStore = useReceiptStore()
const receiptBill = computed(() => props.bill as Bill & ReceiptBillSnapshot)
const documentWidth = computed(() => props.template
  ? billTemplatePaperWidth(normalizeBillTemplatePaper(props.template.paper))
  : 794)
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
.bill-pdf-document--template {
  /* 自定义模板自带 24px 纸张内边距，外层不再叠 padding，保证与编辑预览同宽同样式。 */
  padding: 0;
}
.bill-pdf-document :deep(.receipt) {
  box-shadow: none !important;
}
</style>