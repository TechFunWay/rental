<template>
  <Modal
    :model-value="modelValue"
    title="导入读数"
    wide
    :closable="!busy"
    @update:model-value="onModalUpdate"
  >
    <div ref="rootEl" class="flex flex-col space-y-3 sm:space-y-4">
      <ol class="grid grid-cols-2 gap-1.5 sm:gap-2" aria-label="抄表记录导入步骤">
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

      <!-- 第一步：默认账期与选择文件 -->
      <section v-if="step === 1" class="space-y-3">
        <div class="rounded-xl border border-border bg-muted/40 p-2.5 text-[11px] leading-relaxed text-muted-foreground sm:p-3 sm:text-xs">
          现场抄完多个房间的水/电/燃气表后，把读数记在 Excel 或 CSV 里一次导入。
          可只导入水表、只导入电表、只导入燃气表，也可以多种一起导入。
          系统按表头名称自动识别列，列顺序不限，不认识的多余列会忽略；只写入抄表记录，不生成或修改账单。
        </div>
        <div>
          <label class="mb-1 block text-[11px] font-semibold text-muted-foreground sm:text-xs">默认账期（表里没有账期列或留空时使用）</label>
          <DateField v-model="period" type="month" :disabled="busy" @change="onPeriodChange" />
        </div>
        <button type="button" class="btn-ghost w-full !py-2 text-[13px] sm:w-auto" :disabled="!validPeriod(period) || busy" @click="downloadTemplate">
          ⬇ 下载 Excel 模板
        </button>
        <FilePick
          accept=".xlsx,.csv,application/vnd.openxmlformats-officedocument.spreadsheetml.sheet,text/csv"
          :disabled="busy"
          @change="onPickFile"
        >
          <span class="block w-full min-w-0">
            <span class="block truncate text-sm font-semibold text-foreground" :title="file?.name">{{ file?.name || '点击选择 Excel / CSV 文件' }}</span>
            <span class="mt-0.5 block text-[11px] leading-relaxed text-muted-foreground">
              {{ file ? formatFileSize(file.size) + ' · 可重新选择' : '支持 .xlsx / .csv，单个文件不超过 2MB；上传后先预览再确认导入' }}
            </span>
          </span>
        </FilePick>
        <div class="rounded-xl border border-border bg-surface/80 p-2.5 text-[10px] leading-relaxed text-muted-foreground sm:p-3 sm:text-[11px]">
          <p class="font-semibold text-foreground">表头怎么填</p>
          <p class="mt-1">
            <b>房号</b>必填（重名时加 <b>小区 / 楼栋 / 单元</b> 区分，也可用 <b>房源ID</b>）；
            <b>水表读数 / 电表读数 / 燃气表读数</b> 至少一列（写「水表」「电表」「本月电表」等也能识别）；
            可选 <b>账期、抄表时间、备注</b>。例如只记电表时，一张表只要有「房号 + 电表」两列就能导入。
          </p>
          <p class="mt-1">
            同一房间同一账期已有记录时，只覆盖本次填写了的读数、抄表时间和备注，空着不改动原值（与在页面手动修改单条记录的结果一致）；
            同一房间同一账期在文件里重复出现时只取第一条有效行，后面的行会提示重复、不导入。
            只有房号/账期、读数与抄表时间备注都空着的行会自动跳过。抄表时间留空时，新建记录按导入当天记。
          </p>
        </div>
        <div class="flex shrink-0 gap-2 pt-1">
          <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" :disabled="busy" @click="close">取消</button>
          <button type="button" class="btn-brand flex-[1.3] !py-2 text-[13px]" :disabled="!file || !validPeriod(period) || busy" @click="runPreview">
            {{ previewing ? '校验中…' : '上传并预览' }}
          </button>
        </div>
      </section>

      <!-- 第二步：预览、确认导入与结果 -->
      <section v-else class="flex min-h-0 flex-1 flex-col gap-2.5">
        <div class="flex shrink-0 flex-wrap items-center justify-between gap-1.5 rounded-lg bg-muted/60 px-2.5 py-1.5 text-[11px]">
          <span class="text-muted-foreground">默认账期 <b class="tabular-nums text-foreground">{{ period }}</b></span>
          <span class="min-w-0 max-w-full truncate text-muted-foreground" :title="file?.name">{{ file?.name }}</span>
        </div>

        <template v-if="preview">
          <!-- 结果页已经用「新增/更新/未导入」汇总，不再重复展示预览阶段的 5 个统计格与识别表头，手机端一屏能看到结果。 -->
          <template v-if="!result">
            <div class="grid shrink-0 grid-cols-2 gap-1.5 sm:grid-cols-5 sm:gap-2" aria-live="polite">
              <div v-for="item in summaryItems" :key="item.label" class="min-w-0 rounded-lg border border-border bg-surface/80 px-2 py-1.5 text-center sm:px-2.5 sm:py-2">
                <div class="truncate text-[10px] text-muted-foreground sm:text-[11px]" :title="item.label">{{ item.label }}</div>
                <div class="mt-0.5 whitespace-nowrap text-sm font-bold tabular-nums sm:text-base" :class="item.class">{{ item.value }}</div>
              </div>
            </div>

            <p v-if="preview.detected.length" class="shrink-0 break-words rounded-lg bg-muted/50 px-2.5 py-1.5 text-[10px] leading-relaxed text-muted-foreground sm:text-[11px]">
              已识别表头：{{ detectedText }}
            </p>
          </template>

          <div v-if="result" class="min-h-0 flex-1 overflow-y-auto rounded-xl border border-emerald-500/30 bg-emerald-500/[0.06] p-3" role="status">
            <div class="flex items-center gap-2 text-sm font-bold text-emerald-700 dark:text-emerald-300">
              <span class="flex h-6 w-6 items-center justify-center rounded-full bg-emerald-500/15">✓</span>
              导入完成
            </div>
            <div class="mt-2 grid grid-cols-3 gap-1.5 sm:gap-2">
              <div class="min-w-0 rounded-lg bg-surface/80 px-2 py-2 text-center">
                <div class="text-[10px] text-muted-foreground">新增</div>
                <div class="mt-0.5 text-lg font-bold tabular-nums text-emerald-700 dark:text-emerald-300">{{ result.created }} <span class="text-[11px] font-normal">条</span></div>
              </div>
              <div class="min-w-0 rounded-lg bg-surface/80 px-2 py-2 text-center">
                <div class="text-[10px] text-muted-foreground">更新</div>
                <div class="mt-0.5 text-lg font-bold tabular-nums text-brand-700 dark:text-brand-200">{{ result.updated }} <span class="text-[11px] font-normal">条</span></div>
              </div>
              <div class="min-w-0 rounded-lg bg-surface/80 px-2 py-2 text-center">
                <div class="text-[10px] text-muted-foreground">未导入</div>
                <div class="mt-0.5 text-lg font-bold tabular-nums" :class="result.failed.length ? 'text-destructive' : 'text-muted-foreground'">{{ result.failed.length }} <span class="text-[11px] font-normal">条</span></div>
              </div>
            </div>
            <div v-if="result.failed.length" class="mt-2 rounded-lg bg-surface/80 px-2.5 py-2">
              <p class="text-[11px] font-semibold text-foreground">未导入的行（修改后可重新导入）：</p>
              <ul class="mt-1 space-y-1 text-[11px] leading-relaxed text-destructive">
                <li v-for="failure in result.failed" :key="failure.line + '-' + failure.room_label" class="break-words">
                  第 {{ failure.line }} 行 · {{ failure.room_label || '未识别房源' }}：{{ failure.reason }}
                </li>
              </ul>
            </div>
            <p class="mt-2 text-[10px] leading-relaxed text-muted-foreground sm:text-[11px]">
              已写入的读数可在抄表记录列表里继续查看或修改；本次导入没有生成或修改账单。
              <template v-if="result.failed.length">修正未导入的行后，点下方「重新选择文件」可再导入一次；已成功写入的行不会重复新增。</template>
            </p>
          </div>

          <template v-else>
            <div v-if="hasErrors" class="shrink-0 rounded-lg bg-amber-500/10 px-2.5 py-2 text-[11px] leading-relaxed text-amber-700 dark:text-amber-300" role="alert">
              <template v-if="preview.summary.valid > 0">
                有 {{ preview.summary.invalid }} 行存在错误，只会导入其余 {{ preview.summary.valid }} 条有效记录；错误行不会写入，请修改后重新导入。
              </template>
              <template v-else>
                全部 {{ preview.summary.invalid }} 行都有错误，没有可导入的有效记录。请返回修改文件后重新预览。
              </template>
            </div>
            <div v-else class="shrink-0 rounded-lg bg-emerald-500/10 px-2.5 py-2 text-[11px] leading-relaxed text-emerald-700 dark:text-emerald-300">
              全部 {{ preview.summary.valid }} 行校验通过，请核对后导入。
            </div>

            <!-- 桌面端表格 -->
            <div class="hidden max-h-[42dvh] min-h-0 flex-1 overflow-y-auto md:block">
              <TableScroll label="抄表记录导入预览表格">
                <table class="w-full min-w-[760px] border-collapse text-xs">
                  <thead>
                    <tr class="border-b border-border bg-muted/40 text-left text-muted-foreground">
                      <th class="w-16 whitespace-nowrap px-2.5 py-2 font-medium">行号</th>
                      <th class="px-2.5 py-2 font-medium">房源</th>
                      <th class="px-2.5 py-2 font-medium">账期 / 抄表时间</th>
                      <th class="px-2.5 py-2 font-medium">本次读数</th>
                      <th class="px-2.5 py-2 font-medium">类型</th>
                      <th class="px-2.5 py-2 font-medium">校验</th>
                    </tr>
                  </thead>
                  <tbody class="divide-y divide-border">
                    <tr v-for="row in preview.rows" :key="row.line" class="align-top">
                      <td class="whitespace-nowrap px-2.5 py-2 text-center tabular-nums text-muted-foreground">第 {{ row.line }} 行</td>
                      <td class="px-2.5 py-2">
                        <div class="break-words font-semibold text-foreground">{{ row.room_label || '未识别房源' }}</div>
                      </td>
                      <td class="whitespace-nowrap px-2.5 py-2 tabular-nums">
                        <div>{{ row.period || '—' }}</div>
                        <div class="mt-0.5 text-[10px] text-muted-foreground">抄表 {{ row.read_at || '—' }}</div>
                      </td>
                      <td class="px-2.5 py-2">
                        <div class="break-words font-semibold tabular-nums text-foreground">{{ readingText(row) }}</div>
                        <div v-if="row.note" class="mt-0.5 break-words text-[10px] text-muted-foreground">备注：{{ row.note }}</div>
                      </td>
                      <td class="whitespace-nowrap px-2.5 py-2">
                        <span class="badge" :class="row.errors.length ? '!bg-muted !text-muted-foreground' : row.existing ? '!bg-amber-500/10 !text-amber-700 dark:!text-amber-300' : '!bg-emerald-500/10 !text-emerald-700 dark:!text-emerald-300'">
                          {{ row.errors.length ? '—' : row.existing ? '更新' : '新增' }}
                        </span>
                      </td>
                      <td class="px-2.5 py-2">
                        <span class="badge" :class="row.errors.length ? '!bg-rose-500/10 !text-rose-700 dark:!text-rose-300' : '!bg-emerald-500/10 !text-emerald-700 dark:!text-emerald-300'">
                          {{ row.errors.length ? '错误' : '正常' }}
                        </span>
                        <ul v-if="row.errors.length" class="mt-1 space-y-0.5 text-[10px] leading-relaxed text-destructive">
                          <li v-for="(message, index) in row.errors" :key="index" class="break-words">{{ message }}</li>
                        </ul>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </TableScroll>
            </div>

            <!-- 手机端卡片 -->
            <div class="max-h-[42dvh] min-h-0 flex-1 space-y-1.5 overflow-y-auto pr-1 md:hidden">
              <article v-for="row in preview.rows" :key="row.line" class="rounded-xl border border-border bg-surface/80 p-2.5" :class="row.errors.length ? 'border-rose-500/40' : ''">
                <div class="flex items-start justify-between gap-2">
                  <div class="min-w-0">
                    <div class="flex items-center gap-1.5">
                      <span class="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] tabular-nums text-muted-foreground">第 {{ row.line }} 行</span>
                      <span class="truncate text-xs font-semibold text-foreground" :title="row.room_label">{{ row.room_label || '未识别房源' }}</span>
                    </div>
                    <div class="mt-0.5 truncate text-[10px] text-muted-foreground">{{ row.period || '—' }} · 抄表 {{ row.read_at || '—' }}</div>
                  </div>
                  <span class="badge shrink-0" :class="row.errors.length ? '!bg-rose-500/10 !text-rose-700 dark:!text-rose-300' : row.existing ? '!bg-amber-500/10 !text-amber-700 dark:!text-amber-300' : '!bg-emerald-500/10 !text-emerald-700 dark:!text-emerald-300'">
                    {{ row.errors.length ? '错误' : row.existing ? '更新' : '新增' }}
                  </span>
                </div>
                <div class="mt-1.5 break-words text-[11px] font-semibold tabular-nums text-foreground">{{ readingText(row) }}</div>
                <div v-if="row.note" class="mt-1 break-words text-[10px] text-muted-foreground">备注：{{ row.note }}</div>
                <ul v-if="row.errors.length" class="mt-1.5 space-y-0.5 text-[10px] leading-relaxed text-destructive">
                  <li v-for="(message, index) in row.errors" :key="index" class="break-words">{{ message }}</li>
                </ul>
              </article>
            </div>
          </template>
        </template>

        <div class="flex shrink-0 gap-2 pt-0.5">
          <template v-if="result">
            <button v-if="result.failed.length" type="button" class="btn-ghost flex-1 !py-2 text-[13px]" @click="reselectFile">重新选择文件</button>
            <button type="button" class="btn-brand flex-1 !py-2 text-[13px]" @click="close">完成</button>
          </template>
          <template v-else>
            <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" :disabled="busy" @click="back">上一步</button>
            <button type="button" class="btn-brand flex-[1.3] !py-2 text-[13px]" :disabled="!canCommit" @click="commit">
              {{ submitting ? '导入中…' : preview && preview.summary.valid > 0 ? `确认导入 ${preview.summary.valid} 条` : '没有可导入的有效行' }}
            </button>
          </template>
        </div>
      </section>
    </div>
  </Modal>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {
  commitMeterRecordImport,
  downloadMeterRecordImportTemplate,
  previewMeterRecordImport,
  type MeterRecordImportCommitResult,
  type MeterRecordImportPreview,
  type MeterRecordImportPreviewRow,
} from '../api/rental'
import { serverErrorMessage } from '../utils/apiError'
import { formatMeterNumber, meterUnitSuffix, type MeterKind } from '../utils/meterDisplay'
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
  done: [result: MeterRecordImportCommitResult, period: string]
}>()

type Step = 1 | 2
type ReadingKey = 'water' | 'elec' | 'gas'

const steps: { value: Step; label: string }[] = [
  { value: 1, label: '文件与账期' },
  { value: 2, label: '预览导入' },
]

const meters: { key: ReadingKey; label: string; kind: MeterKind; unit: string }[] = [
  { key: 'water', label: '水', kind: 'water', unit: '吨' },
  { key: 'elec', label: '电', kind: 'elec', unit: '度' },
  { key: 'gas', label: '燃气', kind: 'gas', unit: '方' },
]

const rootEl = ref<HTMLDivElement | null>(null)
const step = ref<Step>(1)
const period = ref('')
const file = ref<File | null>(null)
const preview = ref<MeterRecordImportPreview | null>(null)
const result = ref<MeterRecordImportCommitResult | null>(null)
const previewing = ref(false)
const submitting = ref(false)
const error = ref('')
let previewToken = 0
let commitToken = 0

const busy = computed(() => previewing.value || submitting.value)
const hasErrors = computed(() => !!preview.value && (
  Number(preview.value.summary.invalid) > 0 || preview.value.rows.some((row) => row.errors.length > 0)
))
const canCommit = computed(() => !!preview.value && !!file.value && !result.value
  && Number(preview.value.summary.valid) > 0 && !busy.value)
const summaryItems = computed(() => {
  const summary = preview.value?.summary
  return [
    { label: '总行数', value: formatCount(summary?.total), class: 'text-foreground' },
    { label: '可导入', value: formatCount(summary?.valid), class: 'text-emerald-700 dark:text-emerald-300' },
    { label: '有错误', value: formatCount(summary?.invalid), class: Number(summary?.invalid) > 0 ? 'text-destructive' : 'text-muted-foreground' },
    { label: '新增', value: formatCount(summary?.new), class: 'text-emerald-700 dark:text-emerald-300' },
    { label: '更新', value: formatCount(summary?.update), class: 'text-brand-700 dark:text-brand-200' },
  ]
})
const detectedText = computed(() => {
  const list = preview.value?.detected ?? []
  return list.map((item) => item.header && item.header !== item.field ? `${item.field}（文件列名「${item.header}」）` : item.field).join('、')
})

watch(() => props.modelValue, (open) => {
  if (open) {
    reset()
    return
  }
  previewToken++
  commitToken++
})

// 推进到预览/结果或返回第一步时把弹窗滚回顶部，避免手机端停留在上一步底部、看不到新步骤标题。
watch([step, result], () => {
  void nextTick(() => {
    const panel = rootEl.value?.closest('.modal-panel') as HTMLElement | null
    if (panel) panel.scrollTop = 0
  })
})

onBeforeUnmount(() => {
  previewToken++
  commitToken++
})

function reset() {
  step.value = 1
  period.value = validPeriod(props.initialPeriod) ? props.initialPeriod : currentMonth()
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

function currentMonth(): string {
  const now = new Date()
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}`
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
  downloadMeterRecordImportTemplate(period.value)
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
  if (!/\.(xlsx|csv)$/i.test(picked.name)) {
    file.value = null
    error.value = '仅支持 .xlsx 或 .csv 文件；Excel 请另存为 .xlsx 或 CSV'
    return
  }
  if (picked.size <= 0) {
    file.value = null
    error.value = '文件为空，请检查后重新选择'
    return
  }
  if (picked.size > 2 * 1024 * 1024) {
    file.value = null
    error.value = '文件不能超过 2MB，请在表格里拆分后分批导入'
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
    const res = await previewMeterRecordImport(file.value, period.value)
    if (token !== previewToken || !props.modelValue) return
    if (res.data.code !== 0) {
      error.value = res.data.message || '预览失败，请检查文件后重试'
      return
    }
    preview.value = res.data.data
    step.value = 2
  } catch (caught) {
    if (token !== previewToken || !props.modelValue) return
    error.value = serverErrorMessage(caught, '预览失败，请检查网络或文件后重试')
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
    const res = await commitMeterRecordImport(file.value, period.value)
    if (token !== commitToken || !props.modelValue) return
    if (res.data.code !== 0) {
      error.value = res.data.message || '导入失败，请稍后重试'
      return
    }
    result.value = res.data.data
    emit('done', result.value, period.value)
  } catch (caught) {
    if (token !== commitToken || !props.modelValue) return
    error.value = serverErrorMessage(caught, '导入失败，请检查网络后重试')
  } finally {
    if (token === commitToken) submitting.value = false
  }
}

function back() {
  if (busy.value) return
  error.value = ''
  step.value = 1
}

// 结果页发现部分行未导入时，保留默认账期直接回到选文件步骤，少走「关闭再重开」。
function reselectFile() {
  if (busy.value) return
  error.value = ''
  file.value = null
  preview.value = null
  result.value = null
  step.value = 1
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

function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

function readingText(row: MeterRecordImportPreviewRow): string {
  const items: string[] = []
  for (const meter of meters) {
    const value = row[meter.key]
    if (value !== null && value !== undefined) {
      items.push(`${meter.label} ${formatMeterNumber(value, meter.kind)}${meterUnitSuffix(meter.unit)}`)
    }
  }
  if (items.length) return items.join(' · ')
  return row.existing ? '仅更新抄表时间/备注' : '未填读数'
}
</script>