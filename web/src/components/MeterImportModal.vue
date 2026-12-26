<template>
  <Modal
    :model-value="modelValue"
    title="导入抄表并生成账单"
    wide
    :closable="!busy"
    @update:model-value="onModalUpdate"
  >
    <div class="flex flex-col space-y-3 sm:space-y-4" :class="step === 3 && !result ? 'h-[calc(88dvh-7rem)] sm:h-auto' : ''">
      <ol class="grid grid-cols-3 gap-1.5 sm:gap-2" aria-label="抄表导入步骤">
        <li
          v-for="item in steps"
          :key="item.value"
          class="flex min-w-0 items-center justify-center gap-1.5 rounded-lg border px-1.5 py-2 text-center sm:px-2"
          :class="step === item.value
            ? 'border-brand-500/50 bg-brand-500/10 text-brand-700 dark:text-brand-200'
            : step > item.value
              ? 'border-emerald-500/30 bg-emerald-500/[0.06] text-emerald-700 dark:text-emerald-300'
              : 'border-border bg-muted/40 text-muted-foreground'"
          :aria-current="step === item.value ? 'step' : undefined"
        >
          <span class="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-surface/80 text-[10px] font-bold tabular-nums">
            {{ step > item.value ? '✓' : item.value }}
          </span>
          <span class="truncate text-[11px] font-semibold sm:text-xs">{{ item.label }}</span>
        </li>
      </ol>

      <p v-if="error" class="rounded-lg bg-destructive/10 px-2.5 py-2 text-[11px] leading-relaxed text-destructive sm:text-xs" role="alert">{{ error }}</p>

      <!-- 第一步：账期与模板 -->
      <section v-if="step === 1" class="space-y-3">
        <div class="rounded-xl border border-border bg-muted/40 p-2.5 text-[11px] leading-relaxed text-muted-foreground sm:p-3 sm:text-xs">
          本入口用于「下载模板 → 导入并直接生成本账期账单」；如果只想录入抄表记录、不开票，请用「导入读数」。先选择要生成的账期，再下载模板，模板会按当前台账带出房源与上期读数，请保留表头与房源标识，只填写本次读数或实际金额。
        </div>
        <div>
          <label class="mb-1 block text-[11px] font-semibold text-muted-foreground sm:text-xs">导入账期</label>
          <DateField v-model="period" type="month" :disabled="busy" @change="onPeriodChange" />
        </div>
        <button type="button" class="btn-ghost w-full !py-2 text-[13px] sm:w-auto" :disabled="!validPeriod(period) || busy" @click="downloadTemplate">
          ⬇ 下载 CSV 模板
        </button>
        <p class="text-[10px] leading-relaxed text-muted-foreground sm:text-[11px]">
          模板下载失败时会由页面提示；若浏览器使用了文件保存框，请记住保存位置。
          抄表时间在模板最后一列，可填实际抄表日期，留空默认导入当天；账期被 Excel/WPS 自动转成日期格式也能识别。
        </p>
        <div class="flex shrink-0 gap-2 pt-1">
          <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" :disabled="busy" @click="close">取消</button>
          <button type="button" class="btn-brand flex-1 !py-2 text-[13px]" :disabled="!validPeriod(period) || busy" @click="goToUpload">
            下一步：上传 CSV
          </button>
        </div>
      </section>

      <!-- 第二步：选择文件并预览 -->
      <section v-else-if="step === 2" class="space-y-3">
        <div class="flex flex-wrap items-center justify-between gap-1.5 rounded-lg bg-muted/60 px-2.5 py-1.5 text-[11px]">
          <span class="text-muted-foreground">当前账期</span>
          <span class="font-semibold tabular-nums text-foreground">{{ period }}</span>
        </div>
        <FilePick accept=".csv,text/csv" :disabled="busy" @change="onPickFile">
          <span class="block w-full min-w-0">
            <span class="block truncate text-sm font-semibold text-foreground" :title="file?.name">{{ file?.name || '点击选择 CSV 文件' }}</span>
            <span class="mt-0.5 block text-[11px] leading-relaxed text-muted-foreground">
              {{ file ? formatFileSize(file.size) + ' · 可重新选择' : '请使用第一步下载的模板，上传后先预览再生成' }}
            </span>
          </span>
        </FilePick>
        <p v-if="previewing" class="py-6 text-center text-xs text-muted-foreground" role="status">正在校验 CSV 并计算金额…</p>
        <div v-else class="rounded-xl border border-border bg-surface/80 p-2.5 text-[11px] leading-relaxed text-muted-foreground sm:p-3 sm:text-xs">
          预览只会检查文件并计算预计金额，不会写入抄表记录或生成账单。若文件来自 Excel/WPS，请先另存为 UTF-8 CSV。
        </div>
        <div class="flex shrink-0 gap-2 pt-1">
          <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" :disabled="busy" @click="back">上一步</button>
          <button type="button" class="btn-brand flex-[1.3] !py-2 text-[13px]" :disabled="!file || busy" @click="runPreview">
            {{ previewing ? '预览中…' : '上传并预览' }}
          </button>
        </div>
      </section>

      <!-- 第三步：逐行核对并生成 -->
      <section v-else class="flex min-h-0 flex-1 flex-col gap-2.5">
        <div class="flex shrink-0 flex-wrap items-center justify-between gap-1.5 rounded-lg bg-muted/60 px-2.5 py-1.5 text-[11px]">
          <span class="text-muted-foreground">账期 <b class="tabular-nums text-foreground">{{ period }}</b></span>
          <span class="min-w-0 max-w-full truncate text-muted-foreground" :title="file?.name">{{ file?.name }}</span>
        </div>

        <template v-if="preview">
          <div class="grid shrink-0 grid-cols-2 gap-1.5 sm:grid-cols-4 sm:gap-2" aria-live="polite">
            <div v-for="item in summaryItems" :key="item.label" class="min-w-0 rounded-lg border border-border bg-surface/80 px-2 py-1.5 text-center sm:px-2.5 sm:py-2">
              <div class="truncate text-[10px] text-muted-foreground sm:text-[11px]" :title="item.label">{{ item.label }}</div>
              <div class="mt-0.5 whitespace-nowrap text-sm font-bold tabular-nums sm:text-base" :class="item.class">{{ item.value }}</div>
            </div>
          </div>

          <div v-if="hasErrors" class="shrink-0 rounded-lg bg-amber-500/10 px-2.5 py-2 text-[11px] leading-relaxed text-amber-700 dark:text-amber-300" role="alert">
            有 {{ preview.summary.invalid }} 行存在错误，整批暂不能生成。请修改 CSV 后返回上一步重新预览。
          </div>
          <div v-else class="shrink-0 rounded-lg bg-emerald-500/10 px-2.5 py-2 text-[11px] leading-relaxed text-emerald-700 dark:text-emerald-300">
            全部 {{ preview.summary.valid }} 行校验通过，请核对读数与金额后生成账单。
          </div>

          <div v-if="result" class="min-h-0 flex-1 overflow-y-auto rounded-xl border border-emerald-500/30 bg-emerald-500/[0.06] p-3" role="status">
            <div class="flex items-center gap-2 text-sm font-bold text-emerald-700 dark:text-emerald-300">
              <span class="flex h-6 w-6 items-center justify-center rounded-full bg-emerald-500/15">✓</span>
              导入完成
            </div>
            <div class="mt-2 grid grid-cols-2 gap-2">
              <div class="rounded-lg bg-surface/80 px-2.5 py-2">
                <div class="text-[10px] text-muted-foreground">生成账单</div>
                <div class="text-lg font-bold tabular-nums text-foreground">{{ result.created }} <span class="text-[11px] font-normal">张</span></div>
              </div>
              <div class="rounded-lg bg-surface/80 px-2.5 py-2">
                <div class="text-[10px] text-muted-foreground">合计</div>
                <div class="whitespace-nowrap text-lg font-bold tabular-nums text-foreground">{{ formatMoney(result.total) }}</div>
              </div>
            </div>
            <details v-if="result.bill_ids.length" class="mt-2 rounded-lg bg-surface/80 px-2.5 py-2 text-[11px]">
              <summary class="cursor-pointer font-medium text-foreground">查看账单编号（{{ result.bill_ids.length }}）</summary>
              <p class="mt-1 break-words leading-relaxed text-muted-foreground">{{ result.bill_ids.join('、') }}</p>
            </details>
          </div>

          <template v-else>
            <!-- 桌面端表格 -->
            <div class="hidden min-h-0 flex-1 overflow-y-auto md:block">
              <TableScroll label="抄表导入预览表格">
              <table class="w-full min-w-[720px] border-collapse text-xs">
                <thead>
                  <tr class="border-b border-border bg-muted/40 text-left text-muted-foreground">
                    <th class="px-2.5 py-2 font-medium">房源 / 租客</th>
                    <th class="px-2.5 py-2 font-medium">表读数（上期 → 本期）</th>
                    <th class="px-2.5 py-2 font-medium">费用（元）</th>
                    <th class="px-2.5 py-2 font-medium">金额</th>
                    <th class="px-2.5 py-2 font-medium">校验</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-border">
                  <tr v-for="row in preview.rows" :key="row.line" class="align-top">
                    <td class="px-2.5 py-2">
                      <div class="font-semibold text-foreground">{{ row.room_label || `房间 ${row.room_id}` }}</div>
                      <div class="mt-0.5 text-[10px] text-muted-foreground">第 {{ row.line }} 行 · {{ row.period }} · 抄表 {{ row.read_at }} · {{ row.tenant_name || '无在租租客' }}</div>
                    </td>
                    <td class="px-2.5 py-2 tabular-nums">
                      <div>水 {{ formatMeterNumber(row.readings.water_last, 'water') }} → {{ formatMeterNumber(row.readings.water_now, 'water') }}{{ meterUnitSuffix('吨') }}</div>
                      <div>电 {{ formatMeterNumber(row.readings.elec_last, 'elec') }} → {{ formatMeterNumber(row.readings.elec_now, 'elec') }}{{ meterUnitSuffix('度') }}</div>
                      <div>燃气 {{ formatMeterNumber(row.readings.gas_last, 'gas') }} → {{ formatMeterNumber(row.readings.gas_now, 'gas') }}{{ meterUnitSuffix('方') }}</div>
                    </td>
                    <td class="px-2.5 py-2 tabular-nums">
                      <div>水 {{ formatMoneyValue(row.amounts.water) }}</div>
                      <div>电 {{ formatMoneyValue(row.amounts.elec) }}</div>
                      <div>燃气 {{ formatMoneyValue(row.amounts.gas) }}</div>
                    </td>
                    <td class="whitespace-nowrap px-2.5 py-2 tabular-nums">
                      <div>合计 {{ formatMoney(row.total) }}</div>
                      <div class="mt-0.5 font-semibold text-foreground">应付 {{ formatMoney(row.payable) }}</div>
                    </td>
                    <td class="px-2.5 py-2">
                      <span class="badge" :class="row.errors.length ? '!bg-rose-500/10 !text-rose-700 dark:!text-rose-300' : '!bg-emerald-500/10 !text-emerald-700 dark:!text-emerald-300'">
                        {{ row.errors.length ? '错误' : '正常' }}
                      </span>
                      <ul v-if="row.errors.length" class="mt-1 space-y-0.5 text-[10px] leading-relaxed text-destructive">
                        <li v-for="(message, index) in row.errors" :key="index">{{ message }}</li>
                      </ul>
                    </td>
                  </tr>
                </tbody>
              </table>
              </TableScroll>
            </div>

            <!-- 手机端卡片 -->
            <div class="min-h-0 flex-1 space-y-1.5 overflow-y-auto pr-1 md:hidden">
              <article v-for="row in preview.rows" :key="row.line" class="rounded-xl border border-border bg-surface/80 p-2.5" :class="row.errors.length ? 'border-rose-500/40' : ''">
                <div class="flex items-start justify-between gap-2">
                  <div class="min-w-0">
                    <div class="truncate text-xs font-semibold text-foreground" :title="row.room_label">{{ row.room_label || `房间 ${row.room_id}` }}</div>
                    <div class="mt-0.5 truncate text-[10px] text-muted-foreground">第 {{ row.line }} 行 · {{ row.period }} · 抄表 {{ row.read_at }} · {{ row.tenant_name || '无在租租客' }}</div>
                  </div>
                  <span class="badge shrink-0" :class="row.errors.length ? '!bg-rose-500/10 !text-rose-700 dark:!text-rose-300' : '!bg-emerald-500/10 !text-emerald-700 dark:!text-emerald-300'">
                    {{ row.errors.length ? '错误' : '正常' }}
                  </span>
                </div>

                <div class="mt-2 grid grid-cols-3 gap-1.5">
                  <div v-for="meter in meters" :key="meter.key" class="min-w-0 rounded-md bg-muted/50 px-1.5 py-1">
                    <div class="truncate text-[10px] text-muted-foreground" :title="meter.label + '（' + meter.unit + '）'">{{ meter.label }}({{ meter.unit }})</div>
                    <div class="mt-0.5 text-[11px] tabular-nums text-muted-foreground">上 {{ formatMeterNumber(row.readings[meter.lastKey], meter.key as MeterKind) }}</div>
                    <div class="text-[11px] font-semibold tabular-nums text-foreground">本 {{ formatMeterNumber(row.readings[meter.nowKey], meter.key as MeterKind) }}</div>
                  </div>
                </div>

                <div class="mt-1.5 grid grid-cols-3 gap-1.5 text-[11px] tabular-nums">
                  <div class="min-w-0"><span class="text-muted-foreground">水 </span>{{ formatMoneyValue(row.amounts.water) }}</div>
                  <div class="min-w-0"><span class="text-muted-foreground">电 </span>{{ formatMoneyValue(row.amounts.elec) }}</div>
                  <div class="min-w-0"><span class="text-muted-foreground">燃气 </span>{{ formatMoneyValue(row.amounts.gas) }}</div>
                </div>
                <div class="mt-1.5 flex flex-wrap items-center justify-between gap-1 border-t border-border pt-1.5 text-[11px] tabular-nums">
                  <span class="text-muted-foreground">合计 {{ formatMoney(row.total) }}</span>
                  <span class="font-semibold text-foreground">应付 {{ formatMoney(row.payable) }}</span>
                </div>
                <ul v-if="row.errors.length" class="mt-1.5 space-y-0.5 text-[10px] leading-relaxed text-destructive">
                  <li v-for="(message, index) in row.errors" :key="index">{{ message }}</li>
                </ul>
              </article>
            </div>
          </template>
        </template>

        <div class="flex shrink-0 gap-2 pt-0.5">
          <template v-if="result">
            <button type="button" class="btn-brand flex-1 !py-2 text-[13px]" @click="close">完成</button>
          </template>
          <template v-else>
            <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" :disabled="busy" @click="back">上一步</button>
            <button type="button" class="btn-brand flex-[1.3] !py-2 text-[13px]" :disabled="!canCommit" @click="commit">
              {{ submitting ? '生成中…' : '确认生成账单' }}
            </button>
          </template>
        </div>
      </section>
    </div>
  </Modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import {
  commitMeterImport,
  downloadMeterImportTemplate,
  previewMeterImport,
  type MeterImportCommitResult,
  type MeterImportPreview,
} from '../api/rental'
import { serverErrorMessage } from '../utils/apiError'
import { rememberMeterPeriod } from '../utils/meter-period'
import { formatMeterNumber, formatMoney as formatMoneyValue, meterUnitSuffix, type MeterKind } from '../utils/meterDisplay'
import DateField from './DateField.vue'
import FilePick from './FilePick.vue'
import Modal from './Modal.vue'
import TableScroll from './TableScroll.vue'

const props = withDefaults(defineProps<{
  modelValue: boolean
  initialPeriod?: string
}>(), {
  initialPeriod: '',
})

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  done: [result: MeterImportCommitResult, period: string]
}>()

type Step = 1 | 2 | 3
type ReadingKey = 'water_last' | 'water_now' | 'elec_last' | 'elec_now' | 'gas_last' | 'gas_now'

const steps: { value: Step; label: string }[] = [
  { value: 1, label: '账期与模板' },
  { value: 2, label: '上传预览' },
  { value: 3, label: '核对生成' },
]

const meters: { key: string; label: string; unit: string; lastKey: ReadingKey; nowKey: ReadingKey }[] = [
  { key: 'water', label: '水表', unit: '吨', lastKey: 'water_last', nowKey: 'water_now' },
  { key: 'elec', label: '电表', unit: '度', lastKey: 'elec_last', nowKey: 'elec_now' },
  { key: 'gas', label: '燃气', unit: '方', lastKey: 'gas_last', nowKey: 'gas_now' },
]

const step = ref<Step>(1)
const period = ref('')
const file = ref<File | null>(null)
const preview = ref<MeterImportPreview | null>(null)
const result = ref<MeterImportCommitResult | null>(null)
const previewing = ref(false)
const submitting = ref(false)
const error = ref('')
let previewToken = 0
let commitToken = 0

const busy = computed(() => previewing.value || submitting.value)
const hasErrors = computed(() => !!preview.value && (
  Number(preview.value.summary.invalid) > 0 || preview.value.rows.some((row) => row.errors.length > 0)
))
const canCommit = computed(() => !!preview.value && !!file.value && !hasErrors.value
  && Number(preview.value.summary.valid) > 0 && !busy.value)
const summaryItems = computed(() => {
  const summary = preview.value?.summary
  return [
    { label: '总行数', value: formatCount(summary?.total), class: 'text-foreground' },
    { label: '合法', value: formatCount(summary?.valid), class: 'text-emerald-700 dark:text-emerald-300' },
    { label: '非法', value: formatCount(summary?.invalid), class: Number(summary?.invalid) > 0 ? 'text-destructive' : 'text-muted-foreground' },
    { label: '预计合计', value: formatMoney(summary?.estimated_total), class: 'text-brand-700 dark:text-brand-200' },
  ]
})

watch(() => props.modelValue, (open) => {
  if (open) {
    reset()
    return
  }
  previewToken++
  commitToken++
})

onBeforeUnmount(() => {
  previewToken++
  commitToken++
})

function reset() {
  step.value = 1
  period.value = validPeriod(props.initialPeriod) ? props.initialPeriod : nextMonth()
  file.value = null
  preview.value = null
  result.value = null
  previewing.value = false
  submitting.value = false
  error.value = ''
  previewToken++
  commitToken++
}

function validPeriod(value: string): boolean {
  const match = /^(\d{4})-(\d{2})$/.exec(value || '')
  return !!match && Number(match[1]) >= 1970 && Number(match[1]) <= 2099 && Number(match[2]) >= 1 && Number(match[2]) <= 12
}

function nextMonth(): string {
  const now = new Date()
  const year = now.getFullYear() + (now.getMonth() === 11 ? 1 : 0)
  const month = now.getMonth() === 11 ? 1 : now.getMonth() + 2
  return `${year}-${String(month).padStart(2, '0')}`
}

function onPeriodChange(value: string) {
  period.value = value
  file.value = null
  preview.value = null
  result.value = null
  error.value = ''
}

function downloadTemplate() {
  if (!validPeriod(period.value) || busy.value) return
  error.value = ''
  downloadMeterImportTemplate(period.value)
}

function goToUpload() {
  if (!validPeriod(period.value)) {
    error.value = '请选择有效账期'
    return
  }
  error.value = ''
  step.value = 2
}

function onPickFile(files: File[]) {
  error.value = ''
  result.value = null
  preview.value = null
  const picked = files[0]
  if (!picked) {
    file.value = null
    return
  }
  if (!/\.csv$/i.test(picked.name)) {
    file.value = null
    error.value = '请选择 .csv 文件；Excel/WPS 请先另存为 CSV'
    return
  }
  if (picked.size <= 0) {
    file.value = null
    error.value = 'CSV 文件为空，请检查后重新选择'
    return
  }
  file.value = picked
}

async function runPreview() {
  if (busy.value || !file.value) return
  if (!validPeriod(period.value)) {
    error.value = '请选择有效账期'
    return
  }
  const token = ++previewToken
  previewing.value = true
  error.value = ''
  preview.value = null
  result.value = null
  try {
    const res = await previewMeterImport(file.value, period.value)
    if (token !== previewToken || !props.modelValue) return
    if (res.data.code !== 0) {
      error.value = res.data.message || '预览失败，请检查 CSV 后重试'
      return
    }
    preview.value = res.data.data
    step.value = 3
  } catch (caught) {
    if (token !== previewToken || !props.modelValue) return
    error.value = serverErrorMessage(caught, '预览失败，请检查网络或 CSV 文件后重试')
  } finally {
    if (token === previewToken) previewing.value = false
  }
}

async function commit() {
  if (!canCommit.value || !file.value || !preview.value) return
  const token = ++commitToken
  submitting.value = true
  error.value = ''
  try {
    const res = await commitMeterImport(file.value, period.value)
    if (token !== commitToken || !props.modelValue) return
    if (res.data.code !== 0) {
      error.value = res.data.message || '生成失败，请稍后重试'
      return
    }
    result.value = res.data.data
    rememberMeterPeriod(period.value)
    emit('done', result.value, period.value)
  } catch (caught) {
    if (token !== commitToken || !props.modelValue) return
    error.value = serverErrorMessage(caught, '生成失败，请检查网络后重试')
  } finally {
    if (token === commitToken) submitting.value = false
  }
}

function back() {
  if (busy.value) return
  error.value = ''
  if (step.value === 3) step.value = 2
  else if (step.value === 2) step.value = 1
}

function close() {
  if (busy.value) return
  emit('update:modelValue', false)
}

function onModalUpdate(value: boolean) {
  if (!value && busy.value) return
  emit('update:modelValue', value)
}

function formatCount(value: unknown): string {
  const number = Number(value)
  return Number.isFinite(number) ? number.toLocaleString('zh-CN', { maximumFractionDigits: 0 }) : '—'
}

function formatMoney(value: unknown): string {
  return `￥${formatMoneyValue(value)}`
}

function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

</script>
