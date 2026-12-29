<template>
  <!-- 自定义账单模板渲染结果：与默认收费单据一样支持弹窗预览、打印暂存与 PDF 离屏渲染 -->
  <div
    ref="receiptEl"
    class="bill-template-receipt receipt-wrap"
    :class="{ 'receipt-pdf-mode': pdf }"
    :style="{ maxWidth: paperWidth + 'px' }"
  >
    <div class="receipt surface rounded-2xl">
      <div class="bill-template-body" v-html="renderedHTML"></div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { Bill, PropertyMeta } from '../../api/rental'
import { appendPrintPageHandle, type PrintPageHandle } from '../../utils/print-root'
import { renderBillTemplate, type BillTemplateItem } from '../../utils/bill-template'
import { billTemplatePaperWidth, normalizeBillTemplatePaper, type BillTemplatePaper } from '../../utils/receiptPaper'

const props = withDefaults(defineProps<{
  content: string
  bill: Bill
  property: PropertyMeta
  items?: BillTemplateItem[]
  /** 是否把自身克隆进 #print-root 供 Ctrl+P 打印；PDF/批量渲染台传 false */
  printStage?: boolean
  pdf?: boolean
  /** 模板纸张：预览、单据弹窗、PDF 使用同一固定宽度画布，不随容器宽度漂移 */
  paper?: BillTemplatePaper
}>(), {
  paper: 'a4',
  // Boolean prop 未显式传入时 Vue 会归一化为 false；显式默认 true 才能在弹窗/批量预览里挂打印暂存。
  printStage: true,
})

const paperWidth = computed(() => billTemplatePaperWidth(normalizeBillTemplatePaper(props.paper)))
const renderedHTML = computed(() => renderBillTemplate(props.content, {
  bill: props.bill,
  property: props.property,
  items: props.items,
}))

const receiptEl = ref<HTMLElement | null>(null)
let staged: PrintPageHandle | null = null
onMounted(() => {
  if (receiptEl.value && props.printStage !== false) staged = appendPrintPageHandle(receiptEl.value)
})
// 同一组件实例在自定义模板 A→B 切换、账单数据刷新时会重新渲染正文；
// 打印暂存区必须跟着换成最新内容，否则 Ctrl+P / 打印按钮仍会打出旧模板。
watch(renderedHTML, () => {
  if (props.printStage === false || !receiptEl.value || !staged) return
  staged.update(receiptEl.value)
}, { flush: 'post' })
onBeforeUnmount(() => {
  staged?.remove()
  staged = null
})
</script>

<style scoped>
/* 自定义模板按「白纸黑字」渲染：用户设置的标题、颜色、对齐、表格在预览、打印与 PDF 三处保持一致。 */
/* 固定纸张画布：模板编辑预览、单据弹窗与 PDF 都是同一像素宽度与同一内边距，
   不再跟随弹窗宽度或响应式断点变化（粉丝反馈三处单据编号/计租区间位置不一致的根因）。 */
.bill-template-receipt {
  width: 100%;
  margin-left: auto;
  margin-right: auto;
}
.bill-template-receipt .receipt {
  background: #fff !important;
  color: #111 !important;
  border-color: #e5e7eb !important;
}
.bill-template-receipt.receipt-pdf-mode {
  max-width: none !important;
  margin: 0;
}
.bill-template-receipt.receipt-pdf-mode .receipt {
  box-shadow: none !important;
  border-radius: 0 !important;
  border: none !important;
}
.bill-template-body {
  padding: 28px 24px;
  color: #111;
  font-size: 13px;
  line-height: 1.65;
  overflow-wrap: anywhere;
  word-break: break-word;
}
.bill-template-body :deep(.bill-item-note) {
  margin-top: 2px;
  color: #6b7280;
  font-size: 10.5px;
  line-height: 1.4;
}
.bill-template-body :deep(h1),
.bill-template-body :deep(h2),
.bill-template-body :deep(h3),
.bill-template-body :deep(h4),
.bill-template-body :deep(h5),
.bill-template-body :deep(h6) {
  margin: 0 0 8px;
  font-weight: 700;
  line-height: 1.35;
}
.bill-template-body :deep(h1) { font-size: 22px; }
.bill-template-body :deep(h2) { font-size: 20px; }
.bill-template-body :deep(h3) { font-size: 17px; }
.bill-template-body :deep(h4) { font-size: 15px; }
.bill-template-body :deep(h5),
.bill-template-body :deep(h6) { font-size: 14px; }
.bill-template-body :deep(p) {
  margin: 6px 0;
  min-height: 1em;
}
.bill-template-body :deep(div) {
  margin: 6px 0;
}
.bill-template-body :deep(ul),
.bill-template-body :deep(ol) {
  margin: 6px 0;
  padding-left: 20px;
}
.bill-template-body :deep(ul) { list-style: disc; }
.bill-template-body :deep(ol) { list-style: decimal; }
.bill-template-body :deep(blockquote) {
  margin: 8px 0;
  padding: 4px 10px;
  border-left: 3px solid #d1d5db;
  color: #4b5563;
}
.bill-template-body :deep(hr) {
  margin: 10px 0;
  border: none;
  border-top: 1px dashed #d1d5db;
}
.bill-template-body :deep(table) {
  width: 100%;
  max-width: 100%;
  margin: 10px 0;
  border-collapse: collapse;
  font-size: 12.5px;
}
.bill-template-body :deep(th),
.bill-template-body :deep(td) {
  border: 1px solid #d1d5db;
  padding: 6px 8px;
  vertical-align: top;
  text-align: left;
}
.bill-template-body :deep(th) {
  background: #f3f4f6;
  font-weight: 600;
}
.bill-template-body :deep(.bill-items-table) {
  margin: 10px 0;
}
/* 分列明细 6 列：窄屏（手机）只在表格自身内部横向滚动，不撑破页面、不把金额挤成多行。 */
.bill-template-body :deep(.bill-items-detail-scroll) {
  margin: 10px 0;
  overflow-x: auto;
  -webkit-overflow-scrolling: touch;
}
.bill-template-body :deep(.bill-items-detail-scroll .bill-items-table) {
  min-width: 430px;
  margin: 0;
}
.bill-template-body :deep(.bill-items-detail-scroll th),
.bill-template-body :deep(.bill-items-detail-scroll td) {
  white-space: nowrap;
}
.bill-template-body :deep(a) {
  color: #1d4ed8;
  text-decoration: underline;
}

@media print {
  .bill-template-receipt .receipt {
    border: none !important;
    box-shadow: none !important;
    border-radius: 0 !important;
    background: #fff !important;
  }
  .bill-template-body {
    color: #111 !important;
    -webkit-print-color-adjust: exact;
    print-color-adjust: exact;
  }
}
</style>