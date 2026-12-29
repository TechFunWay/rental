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

      <div v-if="templates.length" class="flex flex-wrap items-center gap-2">
        <label for="bill-pdf-template-select" class="text-xs text-muted-foreground shrink-0">单据样式</label>
        <select
          id="bill-pdf-template-select"
          v-model.number="selectedTemplateId"
          class="input-field !w-auto !py-2 min-w-[180px] max-w-[280px]"
          aria-label="账单 PDF 模板"
          :disabled="loading || generating || templateLoading"
          @change="onTemplateChange"
        >
          <option :value="0">系统默认收费单据</option>
          <option v-for="t in templates" :key="t.id" :value="t.id">{{ t.name }}{{ t.is_default ? '（默认）' : '' }}</option>
        </select>
        <span v-if="templateLoading" class="text-xs text-muted-foreground">模板读取中…</span>
        <span class="text-[11px] text-muted-foreground">与单张单据样式相互独立，仅影响本次 PDF 排版</span>
      </div>
      <div v-if="templateNotice" class="rounded-xl border border-amber-500/30 bg-amber-500/10 px-3.5 py-2.5 text-xs text-amber-700 dark:text-amber-300">
        {{ templateNotice }}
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
      <button class="btn-brand" :disabled="loading || generating || templateLoading || !entries.length" @click="generate">
        {{ generating ? '生成中…' : '生成并下载 ZIP' }}
      </button>
    </template>

    <div ref="pdfStage" class="bill-pdf-stage" aria-hidden="true">
      <BillPdfDocument
        v-if="currentEntry"
        :bill="currentEntry.bill"
        :property="property"
        :items="currentEntry.items"
        :template="currentTemplate"
      />
    </div>
  </Modal>
</template>

<script setup lang="ts">
import { fileStamp } from '../utils/datetime'
import { computed, nextTick, ref, watch } from 'vue'
import {
  getBillReceipts,
  getBillTemplate,
  getBillTemplates,
  type BillTemplateDetail,
  type BillTemplateSummary,
  type PropertyMeta,
  type ReceiptEntry,
} from '../api/rental'
import Modal from './Modal.vue'
import BillPdfDocument from './BillPdfDocument.vue'
import { billPdfFilename, downloadBlob, elementToPdfBlob } from '../utils/billPdf'
import { normalizeBillTemplatePaper } from '../utils/receiptPaper'
import { formatMoney } from '../utils/meterDisplay'
import { serverErrorMessage } from '../utils/apiError'

const props = defineProps<{ modelValue: boolean; billIds: number[]; defaultTemplateId?: number }>()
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

// 账单 PDF 同样支持账套里的自定义账单模板：默认跟随调用方偏好 / 台账默认模板，也可在弹窗里临时切换。
const templates = ref<BillTemplateSummary[]>([])
const selectedTemplateId = ref(0)
const templateCache = ref<Record<number, BillTemplateDetail>>({})
const templateLoading = ref(false)
const templateNotice = ref('')
/** 用户上次在批量 PDF 里主动选过的模板；null 表示本次会话还没主动选过。 */
let lastTemplateChoice: number | null = null
let detailSequence = 0

const progressPercent = computed(() => entries.value.length ? Math.round(progress.value / entries.value.length * 100) : 0)
const currentTemplate = computed<BillTemplateDetail | null>(() =>
  selectedTemplateId.value ? templateCache.value[selectedTemplateId.value] || null : null)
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
    detailSequence += 1
    templateLoading.value = false
    return
  }
  void load()
}, { immediate: true })

async function fetchTemplateList(): Promise<BillTemplateSummary[] | null> {
  try {
    const res = await getBillTemplates()
    if (res.data?.code !== 0) return null
    return res.data.data?.items || []
  } catch {
    return null
  }
}

async function fetchTemplateDetail(id: number): Promise<BillTemplateDetail | null> {
  const cached = templateCache.value[id]
  if (cached) return cached
  try {
    const res = await getBillTemplate(id)
    const env = res.data
    if (env?.code !== 0 || !env.data) return null
    templateCache.value = { ...templateCache.value, [id]: env.data }
    return env.data
  } catch {
    return null
  }
}

async function load() {
  const requestId = ++loadSequence
  const detailToken = ++detailSequence
  loading.value = true
  error.value = ''
  templateNotice.value = ''
  templateLoading.value = false
  entries.value = []
  templates.value = []
  selectedTemplateId.value = 0
  try {
    const [res, list] = await Promise.all([
      getBillReceipts('', '', props.billIds),
      fetchTemplateList(),
    ])
    if (requestId !== loadSequence) return
    const env = res.data
    if (env?.code === 0 && env.data) {
      property.value = env.data.property || { name: '', contact: '', note: '' }
      entries.value = env.data.bills || []
    } else {
      error.value = env?.message || '读取账单失败'
    }

    if (list === null) {
      templates.value = []
      templateNotice.value = '账单模板读取失败，本次使用系统默认收费单据样式'
    } else {
      templates.value = list
    }
    const valid = new Set(templates.value.map((t) => t.id))
    let initial = 0
    if (lastTemplateChoice !== null && (lastTemplateChoice === 0 || valid.has(lastTemplateChoice))) {
      initial = lastTemplateChoice
    } else {
      const preferred = props.defaultTemplateId || 0
      initial = preferred > 0 && valid.has(preferred)
        ? preferred
        : (templates.value.find((t) => t.is_default)?.id || 0)
    }
    selectedTemplateId.value = initial
    if (initial > 0) {
      templateLoading.value = true
      const detail = await fetchTemplateDetail(initial)
      if (requestId !== loadSequence || detailToken !== detailSequence) return
      templateLoading.value = false
      if (!detail) {
        selectedTemplateId.value = 0
        lastTemplateChoice = 0
        templateNotice.value = '所选账单模板读取失败，已切回系统默认收费单据样式'
      } else {
        lastTemplateChoice = initial
      }
    }
  } catch (e: unknown) {
    if (requestId !== loadSequence) return
    error.value = serverErrorMessage(e, '读取账单失败，请重试')
  } finally {
    if (requestId === loadSequence) loading.value = false
  }
}

async function onTemplateChange() {
  const id = Number(selectedTemplateId.value) || 0
  selectedTemplateId.value = id
  templateNotice.value = ''
  const requestId = loadSequence
  const token = ++detailSequence
  if (!id) {
    lastTemplateChoice = 0
    templateLoading.value = false
    return
  }
  templateLoading.value = true
  const detail = await fetchTemplateDetail(id)
  if (requestId !== loadSequence || token !== detailSequence) return
  templateLoading.value = false
  if (!detail) {
    selectedTemplateId.value = 0
    lastTemplateChoice = 0
    templateNotice.value = '模板读取失败，已切回系统默认收费单据样式'
    return
  }
  lastTemplateChoice = id
}

function handleModelValue(open: boolean) {
  if (!open && generating.value) return
  emit('update:modelValue', open)
}

async function generate() {
  if (!entries.value.length || generating.value || templateLoading.value) return
  if (selectedTemplateId.value > 0 && !currentTemplate.value) {
    error.value = '模板仍在读取，请稍候重试'
    return
  }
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
      const paper = currentTemplate.value ? normalizeBillTemplatePaper(currentTemplate.value.paper) : 'a4'
      const blob = await elementToPdfBlob(element, paper)
      zip.file(fileList.value[i].name, blob)
      progress.value = i + 1
    }
    const blob = await zip.generateAsync({ type: 'blob' })
    downloadBlob(blob, '账单PDF_' + fileStamp() + '.zip')
    emit('update:modelValue', false)
  } catch (e: unknown) {
    error.value = e instanceof Error ? (e.message || '生成 PDF 失败，请重试') : serverErrorMessage(e, '生成 PDF 失败，请重试')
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