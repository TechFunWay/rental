<!-- 导入面板（页面版）：原「导入预览弹窗」改由 /admin/import/* 独立页面承载，
     列多时弹窗装不下（2026-12-14 用户反馈）；本组件不再自带 Modal 壳。 -->
<template>
  <div class="flex flex-col gap-2.5 sm:gap-3" :class="step === 2 ? 'h-[calc(88dvh-8rem)] sm:h-auto' : ''">
      <ol class="grid shrink-0 grid-cols-3 gap-1.5 sm:gap-2" aria-label="导入步骤">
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

      <p v-if="error" class="shrink-0 rounded-lg bg-destructive/10 px-2.5 py-2 text-[11px] leading-relaxed text-destructive sm:text-xs" role="alert">{{ error }}</p>

      <!-- 第一步：选择文件 -->
      <section v-if="step === 1" class="space-y-3">
        <div class="rounded-xl border border-border bg-muted/40 p-2.5 text-[11px] leading-relaxed text-muted-foreground sm:p-3 sm:text-xs">
          <slot name="tips">{{ tips }}</slot>
        </div>
        <button type="button" class="btn-ghost w-full !py-2 text-[13px] sm:w-auto" :disabled="busy" @click="$emit('download-template')">
          ⬇ 下载导入模板
        </button>
        <FilePick
          accept=".xlsx,.csv"
          :disabled="busy"
          :label="file?.name || '点击选择 Excel / CSV 文件'"
          hint="支持 .xlsx 或 .csv，≤2MB；按表头名识别列，列顺序随意"
          @change="onPickFile"
        />
        <p v-if="file" class="text-[11px] text-muted-foreground">{{ formatFileSize(file.size) }} · 可重新选择</p>
        <div class="flex shrink-0 gap-2 pt-1">
          <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" :disabled="busy" @click="close">取消</button>
          <button type="button" class="btn-brand flex-1 !py-2 text-[13px]" :disabled="!file || busy" @click="runPreview">
            {{ previewing ? '解析中…' : '导入预览' }}
          </button>
        </div>
      </section>

      <!-- 第二步：预览核对 + 逐条导入（弹窗不关，进度实时刷新） -->
      <section v-else class="flex min-h-0 flex-1 flex-col gap-1.5 sm:gap-2">
        <!-- 手机端五个统计一律挤成一行：手机屏只有 667 高，两列三行的统计卡会把数据区压没（2026-12-13 实测） -->
        <div class="grid shrink-0 grid-cols-5 gap-1 sm:gap-2">
          <div v-for="item in summaryItems" :key="item.label" class="min-w-0 rounded-lg border border-border bg-surface/80 px-1 py-1 text-center sm:px-2.5 sm:py-2">
           <div class="truncate text-[10px] text-muted-foreground sm:text-[11px]">{{ item.label }}</div>
            <div class="mt-0.5 whitespace-nowrap text-[13px] font-bold tabular-nums sm:text-base" :class="item.class">{{ item.value }}</div>
          </div>
        </div>

        <p v-if="matchRuleText" class="shrink-0 rounded-lg bg-muted/60 px-2.5 py-1.5 text-[10px] leading-relaxed text-muted-foreground sm:text-[11px]">
          {{ matchRuleText }}
        </p>

        <div v-if="progress" class="shrink-0 space-y-1 rounded-lg border border-border bg-surface/80 px-2.5 py-2" aria-live="polite">
          <div class="flex flex-wrap items-center justify-between gap-1.5 text-[11px]">
            <span class="font-semibold text-foreground">{{ importing ? '正在逐条导入…' : '导入已结束' }}</span>
            <span class="tabular-nums text-muted-foreground">
              {{ progress.done }}/{{ progress.total }} · 新增 {{ progress.created }} · 更新 {{ progress.updated }} · 跳过 {{ progress.skipped }} · 失败 {{ progress.failed }}
            </span>
          </div>
          <div class="h-1.5 overflow-hidden rounded-full bg-muted" role="progressbar" :aria-valuenow="progress.done" :aria-valuemax="progress.total">
            <div class="h-full rounded-full bg-brand-500 transition-all" :style="{ width: progressPercent + '%' }"></div>
          </div>
        </div>

        <div v-if="dirtyCount" class="shrink-0 flex flex-wrap items-center gap-1.5 rounded-lg bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-700 dark:text-amber-300">
          <span>有 {{ dirtyCount }} 行被修改，建议先重新校验再导入</span>
          <button type="button" class="btn-ghost !px-2 !py-0.5 text-[11px]" :disabled="busy" @click="recheckDirtyRows">重新校验改动行</button>
        </div>

        <div class="flex shrink-0 flex-wrap items-center gap-1.5 text-[11px]">
          <button
            v-for="tab in filterTabs"
            :key="tab.value"
            type="button"
            class="rounded-md border px-2 py-1 font-medium transition-colors"
            :class="filter === tab.value ? 'border-brand-500/50 bg-brand-500/10 text-brand-700 dark:text-brand-200' : 'border-border bg-surface/70 text-muted-foreground hover:bg-muted'"
            @click="changeFilter(tab.value)"
          >{{ tab.label }}<span v-if="tab.count !== null" class="ml-1 tabular-nums">{{ tab.count }}</span></button>
          <input
            v-model.trim="keyword"
            class="input-field !h-7 !w-24 !px-2 !py-0.5 text-[11px] sm:!w-36"
            placeholder="搜房号/姓名"
            aria-label="搜索预览行"
            @input="page = 1"
          />
          <label class="ml-auto flex items-center gap-1 text-muted-foreground">
            <span class="hidden sm:inline">每页</span>
            <select v-model.number="pageSize" class="input-field !h-7 !w-16 !px-1 !py-0.5 text-[11px]" aria-label="每页条数" @change="page = 1">
              <option :value="20">20</option>
              <option :value="50">50</option>
              <option :value="100">100</option>
              <option :value="300">300</option>
            </select>
          </label>
        </div>

        <!-- 桌面端：可编辑表格（表头吸顶 + 横向滚动，只渲染当前页应对大数据量） -->
        <div class="hidden min-h-0 flex-1 md:block">
          <TableScroll label="导入预览表格">
            <table class="w-full min-w-[1240px] border-collapse text-xs">
              <thead>
                <tr class="border-b border-border bg-muted/40 text-left text-muted-foreground">
                  <th class="sticky left-0 z-10 w-[96px] min-w-[96px] bg-muted/40 px-2 py-1.5 font-medium">行号 / 状态</th>
                  <th v-for="col in columns" :key="col.key" class="whitespace-nowrap px-2 py-1.5 font-medium">
                    {{ col.label }}<span v-if="col.required" class="text-destructive">*</span>
                  </th>
                  <!-- 手选与判定列钉在右缘：模板十几列时横向滚动才看得见，
                       这两列是用户判断与操作的关键，不能藏在滚动区外面。 -->
                  <th v-if="canChoose" class="sticky right-[300px] z-10 w-[112px] min-w-[112px] bg-muted px-2 py-1.5 text-left font-medium whitespace-nowrap">新增 / 更新</th>
                  <th class="sticky right-0 z-10 w-[300px] min-w-[300px] bg-muted px-2 py-1.5 text-left font-medium whitespace-nowrap">判定与冲突</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr v-for="row in pagedRows" :key="row.index" class="align-top" :class="rowClasses(row)">
                  <td class="sticky left-0 z-10 w-[96px] min-w-[96px] bg-surface px-2 py-1.5">
                    <div class="text-[10px] tabular-nums text-muted-foreground">第 {{ row.line }} 行</div>
                    <div class="mt-0.5"><span class="badge !px-1.5 !py-0.5 whitespace-nowrap text-[10px] leading-tight" :class="statusBadgeClass(row)">{{ statusText(row) }}</span></div>
                  </td>
                  <td v-for="col in columns" :key="col.key" class="px-1 py-1">
                    <select
                      v-if="col.type === 'select'"
                      v-model="row.values[col.key]"
                      class="input-field !h-7 !w-full !min-w-[110px] !px-1 !py-0 text-[11px]"
                      :class="{ '!border-amber-500/70': isDirty(row, col.key) }"
                      :aria-label="col.label"
                      :disabled="importing"
                      @change="markDirty(row, col.key)"
                    >
                      <option value=""></option>
                      <option v-for="opt in col.options || []" :key="opt" :value="opt">{{ optionLabel(col, opt) }}</option>
                    </select>
                    <input
                      v-else
                      v-model="row.values[col.key]"
                      :type="col.type === 'number' ? 'number' : col.type === 'date' ? 'date' : 'text'"
                      :step="col.type === 'number' ? 'any' : undefined"
                      class="input-field !h-7 !w-full !min-w-[110px] !px-1.5 !py-0 text-[11px]"
                      :class="{ '!border-amber-500/70': isDirty(row, col.key) }"
                      :aria-label="col.label"
                      :disabled="importing"
                      @input="markDirty(row, col.key)"
                    />
                  </td>
                  <td v-if="canChoose" class="sticky right-[300px] z-10 w-[112px] min-w-[112px] bg-surface px-2 py-1.5">
                    <div class="flex flex-wrap items-center gap-1">
                      <button
                        v-for="option in actionOptions"
                        :key="option.value"
                        type="button"
                        class="rounded-md border px-1.5 py-0.5 text-[10px] font-medium transition-colors"
                        :class="row.action === option.value
                          ? 'border-brand-500/60 bg-brand-500/15 text-brand-700 dark:text-brand-200'
                          : 'border-border bg-surface/70 text-muted-foreground hover:bg-muted'"
                        :disabled="importing || row.status === 'done'"
                        @click="setAction(row, option.value)"
                      >{{ option.label }}</button>
                    </div>
                    <select
                      v-if="row.action === 'update' && row.candidates && row.candidates.length > 1"
                      v-model.number="row.targetId"
                      class="input-field mt-1 !h-7 !w-full !px-1 !py-0 text-[11px]"
                      aria-label="选择要更新的档案"
                      :disabled="importing"
                    >
                      <option v-for="c in row.candidates" :key="c.id" :value="c.id">{{ c.label }} · {{ matchLabel(c.match_by) }}<template v-if="!c.active">（已退租）</template></option>
                    </select>
                  </td>
                  <td class="sticky right-0 z-10 w-[300px] min-w-[300px] break-words border-l border-border bg-surface px-2 py-1.5 align-top">
                    <div class="text-[11px] leading-snug" :class="reasonClass(row)">{{ row.reason || reasonFallback(row) }}</div>
                    <ul v-if="row.errors && row.errors.length" class="mt-1 space-y-0.5 text-[10px] leading-relaxed text-destructive">
                      <li v-for="(message, i) in row.errors" :key="'e'+i">✕ {{ message }}</li>
                    </ul>
                    <ul v-if="row.conflicts && row.conflicts.length" class="mt-1 space-y-0.5 text-[10px] leading-relaxed text-amber-700 dark:text-amber-300">
                      <li v-for="(message, i) in row.conflicts" :key="'c'+i">⚠ {{ message }}</li>
                    </ul>
                    <ul v-if="row.warnings && row.warnings.length" class="mt-1 space-y-0.5 text-[10px] leading-relaxed text-muted-foreground">
                      <li v-for="(message, i) in row.warnings" :key="'w'+i">· {{ message }}</li>
                    </ul>
                  </td>
                </tr>
                <tr v-if="!pagedRows.length">
                  <td :colspan="tableColspan" class="px-3 py-8 text-center text-xs text-muted-foreground">没有符合筛选条件的行</td>
                </tr>
              </tbody>
            </table>
          </TableScroll>
        </div>

        <!-- 手机端：卡片化，同样可编辑、可切换新增/更新；min-h 防止被上面的统计与进度压成零高 -->
        <div class="min-h-[220px] flex-1 space-y-1.5 overflow-y-auto pr-1 md:hidden">
          <article v-for="row in pagedRows" :key="'m'+row.index" class="rounded-xl border border-border bg-surface/80 p-2.5" :class="cardClasses(row)">
            <div class="flex items-start justify-between gap-2">
              <div class="min-w-0">
                <div class="truncate text-xs font-semibold text-foreground">{{ rowTitle(row) }}</div>
                <div class="mt-0.5 truncate text-[10px] text-muted-foreground">第 {{ row.line }} 行 · 第 {{ row.index + 1 }} 条</div>
              </div>
              <div class="shrink-0 text-right">
                <span class="badge" :class="statusBadgeClass(row)">{{ statusText(row) }}</span>
                <p v-if="row.message" class="mt-0.5 break-words text-[10px] leading-snug text-destructive">{{ row.message }}</p>
              </div>
            </div>
            <div class="mt-1.5 grid grid-cols-2 gap-1.5">
              <label v-for="col in mobileColumns(row)" :key="'m'+row.index+col.key" class="min-w-0">
                <span class="block truncate text-[10px] text-muted-foreground">{{ col.label }}</span>
                <select
                  v-if="col.type === 'select'"
                  v-model="row.values[col.key]"
                  class="input-field mt-0.5 !h-8 !w-full !px-1.5 !py-0 text-[12px]"
                  :class="{ '!border-amber-500/70': isDirty(row, col.key) }"
                  :disabled="importing"
                  @change="markDirty(row, col.key)"
                >
                  <option value=""></option>
                  <option v-for="opt in col.options || []" :key="opt" :value="opt">{{ optionLabel(col, opt) }}</option>
                </select>
                <input
                  v-else
                  v-model="row.values[col.key]"
                  :type="col.type === 'number' ? 'number' : col.type === 'date' ? 'date' : 'text'"
                  :step="col.type === 'number' ? 'any' : undefined"
                  class="input-field mt-0.5 !h-8 !w-full !px-2 !py-0 text-[12px]"
                  :class="{ '!border-amber-500/70': isDirty(row, col.key) }"
                  :disabled="importing"
                  @input="markDirty(row, col.key)"
                />
              </label>
            </div>
            <div v-if="canChoose" class="mt-1.5 flex flex-wrap items-center gap-1">
              <button
                v-for="option in actionOptions"
                :key="'m'+option.value"
                type="button"
                class="rounded-md border px-2 py-1 text-[11px] font-medium"
                :class="row.action === option.value
                  ? 'border-brand-500/60 bg-brand-500/15 text-brand-700 dark:text-brand-200'
                  : 'border-border bg-surface/70 text-muted-foreground'"
                :disabled="importing || row.status === 'done'"
                @click="setAction(row, option.value)"
              >{{ option.label }}</button>
              <select
                v-if="row.action === 'update' && row.candidates && row.candidates.length > 1"
                v-model.number="row.targetId"
                class="input-field !h-7 !w-full !px-1 !py-0 text-[11px]"
                aria-label="选择要更新的档案"
                :disabled="importing"
              >
                <option v-for="c in row.candidates" :key="c.id" :value="c.id">{{ c.label }} · {{ matchLabel(c.match_by) }}</option>
              </select>
            </div>
            <p class="mt-1.5 text-[10px] leading-relaxed" :class="reasonClass(row)">{{ row.reason || reasonFallback(row) }}</p>
            <ul v-if="row.errors && row.errors.length" class="mt-1 space-y-0.5 text-[10px] leading-relaxed text-destructive">
              <li v-for="(message, i) in row.errors" :key="'me'+i">✕ {{ message }}</li>
            </ul>
            <ul v-if="row.conflicts && row.conflicts.length" class="mt-1 space-y-0.5 text-[10px] leading-relaxed text-amber-700 dark:text-amber-300">
              <li v-for="(message, i) in row.conflicts" :key="'mc'+i">⚠ {{ message }}</li>
            </ul>
            <button
              v-if="columns.length > 6"
              type="button"
              class="mt-1.5 w-full rounded-lg border border-dashed border-border py-1 text-[10px] text-muted-foreground hover:bg-muted/50"
              @click="row.showAll = !row.showAll"
            >
              {{ row.showAll ? "收起" : "展开其余 " + (columns.length - 6) + " 项" }}
              <span v-if="!row.showAll && hiddenDirty(row)" class="text-amber-600">（含已改动项）</span>
            </button>
          </article>
          <p v-if="!pagedRows.length" class="py-8 text-center text-xs text-muted-foreground">没有符合筛选条件的行</p>
        </div>

        <Pagination :total="filteredRows.length" :page="page" :page-size="pageSize" @change="page = $event" />

        <div class="flex shrink-0 flex-wrap gap-2 pt-0.5">
          <template v-if="importing">
            <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" @click="stopImport">停止导入</button>
          </template>
          <template v-else-if="finished">
            <button v-if="progress && progress.failed" type="button" class="btn-ghost flex-1 !py-2 text-[13px]" @click="retryFailed">重试失败 {{ progress.failed }} 行</button>
            <!-- 剩余可导入行数才是按钮条件：有错误的行永远不会被提交，
                 用它会把「完成」一起藏掉，用户只能刷新页面才能退出。 -->
            <button v-if="importableCount" type="button" class="btn-brand flex-1 !py-2 text-[13px]" @click="startImport">继续导入剩余 {{ importableCount }} 行</button>
            <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" @click="close">完成</button>
          </template>
          <template v-else>
            <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" :disabled="busy" @click="backToUpload">重新选择文件</button>
            <button type="button" class="btn-brand flex-[1.4] !py-2 text-[13px]" :disabled="busy || importableCount === 0" @click="startImport">
              确定导入（{{ importableCount }} 行）
            </button>
          </template>
        </div>
        <p v-if="summary.error && filter !== 'error' && !importing" role="alert"
           class="shrink-0 rounded-lg bg-destructive/10 px-2.5 py-1.5 text-[10px] leading-relaxed text-destructive sm:text-[11px]">
          有 {{ summary.error }} 行存在错误，确定导入时会自动跳过；点「错误」页签可只看这些行。
        </p>
        <p v-if="filter === 'error' && summary.error" class="shrink-0 text-[10px] leading-relaxed text-muted-foreground">
          错误行不会提交；请在表格里改好后重新校验，或返回上一步重传文件。
        </p>
      </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import {
  checkImportRow,
  commitImportRow,
  previewImport,
  type ImportKind,
  type ImportPreviewColumn,
  type ImportPreviewResult,
  type ImportPreviewRow,
  type ImportPreviewTarget,
  type ImportRowSuggestion,
} from '../api/rental'
import { serverErrorMessage } from '../utils/apiError'
import FilePick from './FilePick.vue'
import Pagination from './Pagination.vue'
import TableScroll from './TableScroll.vue'

// 通用「导入预览 + 逐条导入」弹窗：账单 / 房源 / 租客三类模板导入共用一套交互。
//
// 三步：选文件 → 预览核对（可直接改数据、逐行选新增还是更新）→ 确定导入。
// 确定导入时**预览表格不关**，逐行串行提交，状态列实时显示
// 「等待导入 / 导入中 / 导入结束（新增 / 更新 / 跳过 / 报错原因）」，
// 顶部进度条给出 已完成 / 总数；失败行可单独重试（后端对同一行幂等）。

type RowStatus = 'pending' | 'importing' | 'done' | 'error'
type RowAction = 'auto' | 'create' | 'update' | 'skip'

interface EditableRow {
  index: number
  line: number
  values: Record<string, string>
  original: Record<string, string>
  dirty: string[]
  suggested: ImportRowSuggestion
  action: RowAction
  reason: string
  target?: ImportPreviewTarget
  targetId: number
  candidates: ImportPreviewTarget[]
  conflicts: string[]
 errors: string[]
 warnings: string[]
  locked: boolean
  // touched：用户是否点过「新增/更新/跳过」。没点过的行提交时发 auto，
  // 由服务端按实时库判定——预览那一刻库里还没有前面几行新建的数据，
  // 若照搬当时的建议，同文件内的后一行会重复建档（与老版整文件导入不一致）。
  touched: boolean
  // showAll：手机端卡片默认只渲染前 6 列。房源模板 17 列全展开时一张卡 570px 高，
  // 一屏只能看一条，逐条核对做不下去（2026-12-13 375×667 实测）。
  showAll: boolean
  inactive: boolean
 status: RowStatus
  result: '' | 'created' | 'updated' | 'skipped'
  message: string
}

const props = withDefaults(defineProps<{
  kind: ImportKind
  tips?: string
}>(), {
  tips: '上传 .xlsx 或 .csv（≤2MB），按表头名自动识别列。',
})

const emit = defineEmits<{
  'download-template': []
  // 导入完成后点「完成」：由承载页面负责跳回对应列表。
  done: []
  // imported 每次落库成功后都发一次，父组件据此刷新列表（不关闭预览）。
  imported: [payload: { created: number; updated: number; skipped: number; failed: number }]
}>()

const steps = [
  { value: 1, label: '选择文件' },
  { value: 2, label: '预览核对' },
] as const

const actionOptions: { value: RowAction; label: string }[] = [
  { value: 'create', label: '新增' },
  { value: 'update', label: '更新' },
  { value: 'skip', label: '跳过' },
]

const step = ref<1 | 2>(1)
const file = ref<File | null>(null)
const preview = ref<ImportPreviewResult | null>(null)
const rows = ref<EditableRow[]>([])
const columns = ref<ImportPreviewColumn[]>([])
const previewing = ref(false)
const importing = ref(false)
const finished = ref(false)
const error = ref('')
const filter = ref<'all' | 'create' | 'update' | 'skip' | 'error'>('all')
const keyword = ref('')
const page = ref(1)
const pageSize = ref(50)
let stopped = false
let emitted = false
let runToken = 0

const busy = computed(() => previewing.value || importing.value)
const canChoose = computed(() => rows.value.some((row) => !row.locked))
const dirtyCount = computed(() => rows.value.filter((row) => row.dirty.length > 0 && row.status === 'pending').length)
// 用户在预览里改过的行即使原来报错也要允许提交：服务端会按新数据重新校验，
// 否则「把错误行改对再点确定导入」这条主路径会被本地旧错误悄悄排除（2026-12-13 复查发现）。
const importable = (row: EditableRow) =>
  row.status === 'pending' && row.action !== 'skip' && (!row.errors.length || row.dirty.length > 0)
const importableCount = computed(() => rows.value.filter(importable).length)
const summary = computed(() => {
  const result = { total: rows.value.length, create: 0, update: 0, skip: 0, error: 0 }
  for (const row of rows.value) {
    if (row.errors.length) result.error++
    else if (decisionOf(row) === 'skip') result.skip++
    else if (decisionOf(row) === 'update') result.update++
    else result.create++
  }
  return result
})
const progress = computed(() => {
  if (!finished.value && !importing.value) return null
  let done = 0; let created = 0; let updated = 0; let skipped = 0; let failed = 0; let pending = 0
  for (const row of rows.value) {
    if (row.status === 'pending' || row.status === 'importing') pending++
    if (row.status === 'done' || row.status === 'error') done++
    if (row.result === 'created') created++
    if (row.result === 'updated') updated++
    if (row.result === 'skipped') skipped++
    if (row.status === 'error') failed++
  }
  return { total: rows.value.length, done, created, updated, skipped, failed, pending }
})
const progressPercent = computed(() => {
  const p = progress.value
  if (!p || !p.total) return 0
  return Math.round((p.done / p.total) * 1000) / 10
})
const summaryItems = computed(() => [
  { label: '总行数', value: summary.value.total, class: 'text-foreground' },
  { label: '新增', value: summary.value.create, class: 'text-emerald-700 dark:text-emerald-300' },
  { label: '更新', value: summary.value.update, class: 'text-brand-700 dark:text-brand-200' },
  { label: '跳过', value: summary.value.skip, class: 'text-muted-foreground' },
  { label: '错误', value: summary.value.error, class: summary.value.error ? 'text-destructive' : 'text-muted-foreground' },
])
const matchRuleText = computed(() => {
  if (props.kind !== 'tenants' || !preview.value) return ''
  return preview.value.match_rule === 'identity'
    ? '同人识别：身份证号相同即同人 → 手机号相同 → 房源+姓名相同（可在系统管理 → 业务配置里改回「仅房源+姓名」）'
    : '同人识别：仅「同一间房 + 同姓名」算同人；身份证或手机号相同的其它档案会列在候选里，可手动选「更新」。'
})

const tableColspan = computed(() => 2 + columns.value.length + (canChoose.value ? 1 : 0))

// 房源与账单的行 action 是 'auto'，页签与队列都要看「服务端建议」，
// 否则「新增」页签点开永远是空列表（2026-12-13 复查发现）。
function decisionOf(row: EditableRow): string {
  return row.locked || !row.touched ? row.suggested : row.action
}

const filteredRows = computed(() => {
  const kw = keyword.value.toLowerCase()
  return rows.value.filter((row) => {
    if (filter.value === 'create' && (decisionOf(row) !== 'create' || row.errors.length)) return false
    if (filter.value === 'update' && (decisionOf(row) !== 'update' || row.errors.length)) return false
    if (filter.value === 'skip' && !(decisionOf(row) === 'skip' && !row.errors.length)) return false
    if (filter.value === 'error' && !row.errors.length && row.status !== 'error') return false
    if (!kw) return true
    return Object.values(row.values).some((v) => String(v || '').toLowerCase().includes(kw))
  })
})

const pagedRows = computed(() => {
  const start = (page.value - 1) * pageSize.value
  return filteredRows.value.slice(start, start + pageSize.value)
})


function onPickFile(files: File[]) {
  file.value = files[0] ?? null
  error.value = ''
}

function backToUpload() {
  if (busy.value) return
  step.value = 1
  finished.value = false
  error.value = ''
}

function changeFilter(value: typeof filter.value) {
  filter.value = value
  page.value = 1
}

async function runPreview() {
  if (!file.value || busy.value) return
  previewing.value = true
  error.value = ''
  try {
    const res = await previewImport(props.kind, file.value)
    const env = res.data as { code: number; message: string; data?: ImportPreviewResult }
    if (env.code !== 0 || !env.data) {
      error.value = env.message || '预览失败，请检查文件格式'
      return
    }
    preview.value = env.data
    columns.value = env.data.columns || []
    rows.value = (env.data.rows || []).map(toEditableRow)
    page.value = 1
    // 不自动跳到「错误」页签：那会把正常的行全部藏起来，看起来只剩错误行；
    // 停在「全部」，用上面的红条提示有几行错误（点「错误」页签可单独筛看）。
    filter.value = 'all'
    step.value = 2
  } catch (err) {
    error.value = serverErrorMessage(err, '预览失败，请检查文件内容或稍后重试')
  } finally {
    previewing.value = false
  }
}

function toEditableRow(row: ImportPreviewRow): EditableRow {
  const values = { ...(row.values || {}) }
  const suggested: ImportRowSuggestion = row.errors && row.errors.length ? 'error' : (row.suggested || 'create')
  const action: RowAction = suggested === 'error'
    ? 'skip'
    : suggested === 'skip'
      ? 'skip'
      : suggested === 'update'
        ? 'update'
        : row.locked
          ? 'auto'
          : 'create'
  return {
    index: row.index,
    line: row.line,
    values,
    original: { ...values },
    dirty: [],
    suggested,
    action,
    reason: row.reason || '',
    target: row.target,
    targetId: row.target?.id ?? 0,
    candidates: row.candidates || [],
    conflicts: row.conflicts || [],
    errors: row.errors || [],
    warnings: row.warnings || [],
    locked: !!row.locked,
    touched: false,
    showAll: false,
    inactive: !!row.inactive,
   status: 'pending',
    result: '',
    message: '',
  }
}

function isDirty(row: EditableRow, key: string): boolean {
  return row.dirty.includes(key)
}

function markDirty(row: EditableRow, key: string) {
  if (!row.dirty.includes(key)) row.dirty.push(key)
  if (finished.value) finished.value = false
  // 房源与账单的新增/更新由后端按主键判定；用户改数据后本地先按同规则粗判，
  // 最终以服务端校验为准（预览只做提示）。
  if (row.locked && !row.errors.length) return
}

async function recheckDirtyRows() {
  if (!preview.value || busy.value) return
  const batch = preview.value.batch
  const targets = rows.value.filter((row) => row.dirty.length > 0 && row.status === 'pending')
  if (!targets.length) return
  previewing.value = true
  error.value = ''
  try {
    for (const row of targets) {
      const res = await checkImportRow(props.kind, batch, row.index, row.values)
      const env = res.data as { code: number; message: string; data?: ImportPreviewRow }
      if (env.code !== 0 || !env.data) {
        error.value = env.message || `第 ${row.line} 行重新校验失败`
        continue
      }
      applyCheck(row, env.data)
    }
  } catch (err) {
    error.value = serverErrorMessage(err, '重新校验失败，请稍后重试')
  } finally {
    previewing.value = false
  }
}

function applyCheck(row: EditableRow, checked: ImportPreviewRow) {
  const values = { ...(checked.values || {}) }
  row.values = values
  row.original = { ...values }
  row.dirty = []
  row.errors = checked.errors || []
  row.warnings = checked.warnings || []
  row.conflicts = checked.conflicts || []
  row.candidates = checked.candidates || []
  row.target = checked.target
  row.locked = !!checked.locked
  row.suggested = row.errors.length ? 'error' : (checked.suggested || 'create')
  row.reason = checked.reason || ''
  if (row.errors.length) {
    row.action = 'skip'
    row.targetId = 0
    return
  }
  if (row.locked) {
    row.action = 'auto'
    row.targetId = row.target?.id ?? 0
    return
  }
  // 手选优先保留用户刚才的选择；系统建议变了且原选择不再可用时才跟随建议。
  if (row.action === 'update' && !row.candidates.some((c) => c.id === row.targetId)) {
    row.action = row.suggested === 'update' ? 'update' : 'create'
    row.targetId = row.action === 'update' ? (row.target?.id ?? row.candidates[0]?.id ?? 0) : 0
  }
  if (row.action === 'create' && row.suggested === 'update' && row.target) {
    // 改完之后系统认为应该更新：保留用户选择，只把候选准备好。
    row.targetId = row.targetId || row.target.id
  }
  if (row.action !== 'skip' && row.action !== 'update' && row.action !== 'create') {
    row.action = row.suggested === 'skip' ? 'skip' : 'create'
  }
}

function setAction(row: EditableRow, action: RowAction) {
 if (importing.value || row.locked) return
 row.action = action
  row.touched = true
 if (action === 'update' && !row.targetId) {
    row.targetId = row.target?.id ?? row.candidates[0]?.id ?? 0
  }
  if (action !== 'update') row.targetId = 0
  finished.value = false
}

async function startImport() {
  if (!preview.value || busy.value) return
  const batch = preview.value.batch
  const queue = rows.value.filter((row) =>
    (row.status === 'pending' || row.status === 'error') && row.action !== 'skip' && (!row.errors.length || row.dirty.length > 0)
  )
  if (!queue.length) {
    error.value = '没有可导入的行：请先修正错误，或把要跳过的行改回新增/更新'
    return
  }
  stopped = false
  finished.value = false
  importing.value = true
  error.value = ''
  let created = 0
  let updated = 0
 let skipped = 0
 let failed = 0
  // 手选「跳过」的行不发请求，但状态列同样要走到「导入结束 · 跳过」。
  for (const row of rows.value) {
    if (row.status === 'pending' && row.action === 'skip' && !row.errors.length) {
      row.status = 'done'
      row.result = 'skipped'
      row.message = '按选择跳过'
      skipped++
    }
  }
 for (const row of queue) {
    if (stopped) break
    row.status = 'importing'
    row.message = ''
    await tick()
    try {
     const res = await commitImportRow(props.kind, {
       batch,
       index: row.index,
        values: row.values,
        action: row.locked || !row.touched ? 'auto' : row.action,
        // 只有用户手选过「更新」才传目标 id；没手选过一律传 0，
        // 让服务端按实时库重新判定——预览时记下的目标可能已被别人改掉或删除。
        tenant_id: row.touched && row.action === 'update' ? row.targetId : 0,
      })
      const env = res.data as { code: number; message: string; data?: { status: string; label?: string; reason?: string } }
      if (env.code === 0 && env.data) {
        row.status = 'done'
        row.result = env.data.status === 'created' ? 'created' : env.data.status === 'updated' ? 'updated' : 'skipped'
        if (row.result === 'created') created++
        else if (row.result === 'updated') updated++
        else skipped++
        row.message = env.data.reason || ''
        row.dirty = []
      } else {
        row.status = 'error'
        row.result = ''
        row.message = env.message || '导入失败'
        failed++
      }
    } catch (err) {
      row.status = 'error'
      row.result = ''
      row.message = serverErrorMessage(err, '导入失败，请检查网络后重试')
      failed++
    }
  }
  importing.value = false
  finished.value = true
  emitted = true
  // 整批跑完再通知父组件刷新列表；逐行 emit 会 3000 次重刷。
  emit('imported', { created, updated, skipped, failed })
  if (stopped) {
    error.value = '已停止导入：未处理的行仍是「等待导入」，可以再点确定导入继续。'
  }
}

function stopImport() {
  stopped = true
}

async function retryFailed() {
  finished.value = false
  await startImport()
}

function tick(): Promise<void> {
  return new Promise((resolve) => { window.setTimeout(resolve, 0) })
}

function statusText(row: EditableRow): string {
  if (row.status === 'pending') {
    if (row.errors.length) return row.dirty.length ? '等待导入（改过，按新值重判）' : '等待导入（有错误）'
    return '等待导入'
  }
  if (row.status === 'importing') return '导入中…'
  if (row.status === 'error') return '报错'
  if (row.result === 'created') return '导入结束 · 新增'
  if (row.result === 'updated') return '导入结束 · 更新'
  return '导入结束 · 跳过'
}

function statusBadgeClass(row: EditableRow): string {
  if (row.status === 'importing') return '!bg-brand-500/15 !text-brand-700 dark:!text-brand-200'
  if (row.status === 'error' || (row.status === 'pending' && row.errors.length)) return '!bg-rose-500/10 !text-rose-700 dark:!text-rose-300'
  if (row.result === 'created') return '!bg-emerald-500/10 !text-emerald-700 dark:!text-emerald-300'
  if (row.result === 'updated') return '!bg-sky-500/10 !text-sky-700 dark:!text-sky-300'
  if (row.result === 'skipped') return '!bg-muted !text-muted-foreground'
  return '!bg-muted !text-muted-foreground'
}

function rowClasses(row: EditableRow): string {
  if (row.status === 'error' || row.errors.length) return 'bg-rose-500/[0.04]'
  if (row.status === 'importing') return 'bg-brand-500/[0.06]'
  if (row.conflicts.length) return 'bg-amber-500/[0.05]'
  return ''
}

function cardClasses(row: EditableRow): string {
  if (row.status === 'error' || row.errors.length) return 'border-rose-500/40'
  if (row.conflicts.length) return 'border-amber-500/40'
  return ''
}

function reasonClass(row: EditableRow): string {
  if (row.errors.length) return 'text-destructive'
  if (row.conflicts.length) return 'text-amber-700 dark:text-amber-300'
  if (row.suggested === 'update') return 'text-sky-700 dark:text-sky-300'
  return 'text-muted-foreground'
}

const filterTabs = computed(() => {
  const counts = { all: rows.value.length, create: 0, update: 0, skip: 0, error: 0 }
  for (const row of rows.value) {
    if (row.errors.length || row.status === "error") counts.error++
    else if (row.action === "skip") counts.skip++
    else if (row.action === "update") counts.update++
    else counts.create++
  }
  return [
    { value: "all" as const, label: "全部", count: counts.all },
    { value: "create" as const, label: "新增", count: counts.create },
    { value: "update" as const, label: "更新", count: counts.update },
    { value: "skip" as const, label: "跳过", count: counts.skip },
    { value: "error" as const, label: "错误", count: counts.error },
  ]
})

function reasonFallback(row: EditableRow): string {
  if (row.errors.length) return row.errors[0]
  if (row.locked) return row.suggested === "update" ? "已存在，将更新" : "新建"
  return "将新建"
}

// rowTitle 手机端卡片标题：优先用房源/姓名，缺列时退回行号。
// 手机端默认只渲染前 6 列：模板十几列时一张卡比屏幕还高，逐条核对做不下去。
function mobileColumns(row: EditableRow) {
  return row.showAll ? columns.value : columns.value.slice(0, 6)
}

// 折叠区里有改动时要提醒，否则用户改完看不见、以为没生效。
function hiddenDirty(row: EditableRow) {
  return row.dirty.some((key) => !mobileColumns(row).some((col) => col.key === key))
}

function rowTitle(row: EditableRow): string {
  const keys = props.kind === "tenants"
    ? ["房号", "姓名"]
    : props.kind === "rooms"
      ? ["房号", "小区"]
      : ["房号", "租户名", "月份"]
  const parts = keys.map((key) => row.values[key]).filter(Boolean)
  return parts.length ? parts.join(" · ") : `第 ${row.line} 行`
}

function optionLabel(col: ImportPreviewColumn, value: string): string {
  if (col.key === "房源类型") return value === "rural" ? "自建房 / 民房" : "小区住宅"
  return value
}

function matchLabel(value?: string): string {
  if (value === "id_card") return "身份证号相同"
  if (value === "phone") return "手机号相同"
  if (value === "room_name") return "同房源同名"
  if (value === "name") return "仅同名"
  return "待确认"
}

function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

function close() {
  if (importing.value) return
  emit("done")
}

</script>
