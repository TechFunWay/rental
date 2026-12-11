<template>
  <Modal
    :model-value="modelValue"
    title="批量生成账单 PDF"
    :closable="!generating"
    wide
    @update:model-value="handleModelValue"
  >
    <div class="space-y-4">
      <div class="rounded-xl bg-muted/60 px-3.5 py-3 text-sm text-muted-foreground">
        已选 <strong class="text-foreground">{{ billIds.length }}</strong> 张账单。系统会按「小区-房号-月份.pdf」命名，并打包为一个 ZIP 下载，方便统一外发。
      </div>

      <div v-if="loading" class="py-10 text-center text-sm text-muted-foreground">正在读取账单…</div>
      <div v-else-if="error" class="rounded-xl border border-destructive/30 bg-destructive/10 px-3.5 py-3 text-sm text-destructive">{{ error }}</div>
      <template v-else-if="entries.length">
        <div class="max-h-56 overflow-auto rounded-xl border border-border">
          <div v-for="(item, index) in fileList" :key="item.entry.bill.id" class="flex items-center justify-between gap-3 border-b border-border/60 px-3 py-2 text-xs last:border-b-0">
            <span class="min-w-0 truncate text-foreground">{{ item.name }}</span>
            <span class="shrink-0 text-muted-foreground">￥{{ formatMoney(item.entry.bill.payable) }}</span>
          </div>
        </div>
        <div v-if="generating" class="space-y-1.5">
          <div class="flex items-center justify-between text-xs text-muted-foreground">
            <span>正在生成 {{ progress }} / {{ entries.length }}</span>
            <span>{{ progressPercent }}%</span>
          </div>
          <div class="h-1.5 overflow-hidden rounded-full bg-muted">
            <div class="h-full rounded-full bg-brand-500 transition-all" :style="{ width: progressPercent + '%' }"></div>
          </div>
        </div>
      </template>
      <div v-else class="py-10 text-center text-sm text-muted-foreground">没有可生成的账单。</div>
    </div>

    <template #footer>
      <button class="btn-ghost" :disabled="generating" @click="emit('update:modelValue', false)">取消</button>
      <button class="btn-brand" :disabled="loading || generating || !entries.length" @click="generate">
        {{ generating ? '生成中…' : '生成并下载 ZIP' }}
      </button>
    </template>

    <div ref="pdfStage" class="bill-pdf-stage" aria-hidden="true">
      <BillPdfDocument
        v-if="currentEntry"
        :bill="currentEntry.bill"
        :property="property"
        :items="currentEntry.items"
      />
    </div>
  </Modal>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { getBillReceipts, type PropertyMeta, type ReceiptEntry } from '../api/rental'
import Modal from './Modal.vue'
import BillPdfDocument from './BillPdfDocument.vue'
import { billPdfFilename, downloadBlob, elementToPdfBlob } from '../utils/billPdf'
import { formatMoney } from '../utils/meterDisplay'

const props = defineProps<{ modelValue: boolean; billIds: number[] }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()

const loading = ref(false)
const generating = ref(false)
const error = ref('')
const entries = ref<ReceiptEntry[]>([])
const property = ref<PropertyMeta>({ name: '', contact: '', note: '' })
const currentEntry = ref<ReceiptEntry | null>(null)
const progress = ref(0)
const pdfStage = ref<HTMLElement | null>(null)
let loadSequence = 0

const progressPercent = computed(() => entries.value.length ? Math.round(progress.value / entries.value.length * 100) : 0)
const fileList = computed(() => {
  const seen = new Map<string, number>()
  return entries.value.map((entry) => {
    const base = billPdfFilename(entry).replace(/\.pdf$/i, '')
    const count = (seen.get(base) || 0) + 1
    seen.set(base, count)
    return { entry, name: count === 1 ? base + '.pdf' : base + '-' + count + '.pdf' }
  })
})

watch(() => [props.modelValue, props.billIds.join(',')], ([open]) => {
  if (!open) {
    loadSequence += 1
    return
  }
  void load()
}, { immediate: true })

async function load() {
  const requestId = ++loadSequence
  loading.value = true
  error.value = ''
  entries.value = []
  try {
    const res = await getBillReceipts('', '', props.billIds)
    if (requestId !== loadSequence) return
    const env = res.data as unknown as { code: number; message: string; data?: { property: PropertyMeta; bills: ReceiptEntry[] } }
    if (env?.code === 0 && env.data) {
      property.value = env.data.property || { name: '', contact: '', note: '' }
      entries.value = env.data.bills || []
    } else {
      error.value = env?.message || '读取账单失败'
    }
  } catch (e: any) {
    if (requestId !== loadSequence) return
    error.value = e?.response?.data?.message || '读取账单失败，请重试'
  } finally {
    if (requestId === loadSequence) loading.value = false
  }
}

function handleModelValue(open: boolean) {
  if (!open && generating.value) return
  emit('update:modelValue', open)
}

async function generate() {
  if (!entries.value.length || generating.value) return
  generating.value = true
  error.value = ''
  progress.value = 0
  try {
    const { default: JSZip } = await import('jszip')
    const zip = new JSZip()
    for (let i = 0; i < entries.value.length; i++) {
      currentEntry.value = entries.value[i]
      await nextTick()
      await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()))
      const element = pdfStage.value?.querySelector<HTMLElement>('.bill-pdf-document')
      if (!element) throw new Error('账单渲染失败')
      const blob = await elementToPdfBlob(element)
      zip.file(fileList.value[i].name, blob)
      progress.value = i + 1
    }
    const blob = await zip.generateAsync({ type: 'blob' })
    const stamp = new Date().toISOString().slice(0, 16).split('-').join('').split(':').join('').replace('T', '')
    downloadBlob(blob, '账单PDF_' + stamp + '.zip')
    emit('update:modelValue', false)
  } catch (e: any) {
    error.value = e?.message || '生成 PDF 失败，请重试'
  } finally {
    generating.value = false
    currentEntry.value = null
  }
}
</script>

<style scoped>
.bill-pdf-stage {
  position: fixed;
  left: -10000px;
  top: 0;
  width: 794px;
  background: #fff;
  pointer-events: none;
}
</style>
