<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="业务配置" description="系统配置，仅支持修改配置值" />

    <div class="surface flex items-center gap-2 rounded-xl px-3 py-2 text-[11px] leading-5 text-muted-foreground sm:text-xs">
      <svg class="h-4 w-4 shrink-0 text-brand-500" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>
      系统配置，仅支持修改配置值
    </div>

    <div v-if="loadError" class="surface flex flex-wrap items-center justify-between gap-2 rounded-xl px-3 py-2.5 text-[13px] text-destructive">
      <span class="min-w-0 break-words">{{ loadError }}</span>
      <button type="button" class="btn-ghost !px-3 !py-1.5 text-xs" @click="load">重试</button>
    </div>

    <div v-if="loading" class="space-y-2">
      <div v-for="row in 4" :key="row" class="surface h-24 animate-pulse rounded-xl sm:h-20"></div>
    </div>

    <div v-else class="surface overflow-hidden rounded-2xl">
      <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border p-3 sm:p-4">
        <div class="min-w-0">
          <h2 class="text-sm font-bold text-foreground sm:text-base">配置列表</h2>
          <p class="mt-0.5 text-[11px] text-muted-foreground sm:text-xs">共 {{ items.length }} 项 · 系统配置，仅支持修改配置值</p>
        </div>
        <button type="button" class="btn-ghost !px-3 !py-1.5 text-xs" @click="load">刷新</button>
      </div>

      <div v-if="items.length" class="hidden xl:block">
        <table class="w-full table-fixed text-sm">
          <colgroup>
            <col class="w-[16%]" />
            <col class="w-[18%]" />
            <col class="w-[9%]" />
            <col class="w-[20%]" />
            <col class="w-[20%]" />
            <col class="w-[7%]" />
            <col class="w-[10%]" />
          </colgroup>
          <thead>
            <tr class="border-b border-border bg-muted/50 text-left text-[11px] font-semibold tracking-wide text-muted-foreground">
              <th class="px-3 py-2.5" :aria-sort="sortAria('name')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('name')">配置名称<span class="text-[10px]">{{ sortMark('name') }}</span></button></th>
              <th class="px-3 py-2.5" :aria-sort="sortAria('key')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('key')">配置键<span class="text-[10px]">{{ sortMark('key') }}</span></button></th>
              <th class="px-3 py-2.5" :aria-sort="sortAria('type')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('type')">类型<span class="text-[10px]">{{ sortMark('type') }}</span></button></th>
              <th class="px-3 py-2.5" :aria-sort="sortAria('value')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('value')">配置值摘要<span class="text-[10px]">{{ sortMark('value') }}</span></button></th>
              <th class="px-3 py-2.5" :aria-sort="sortAria('description')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('description')">说明<span class="text-[10px]">{{ sortMark('description') }}</span></button></th>
              <th class="px-3 py-2.5" :aria-sort="sortAria('enabled')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('enabled')">状态<span class="text-[10px]">{{ sortMark('enabled') }}</span></button></th>
              <th class="px-3 py-2.5 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="item in sortedItems" :key="item.id" class="align-top transition-colors hover:bg-muted/40">
              <td class="px-3 py-3">
                <div class="break-words font-semibold text-foreground">{{ item.name }}</div>
                <div class="mt-0.5 text-[11px] text-muted-foreground">#{{ item.id }}</div>
              </td>
              <td class="px-3 py-3"><code class="break-all font-mono text-[12px] text-muted-foreground">{{ item.key }}</code></td>
              <td class="px-3 py-3"><span class="badge bg-muted text-[11px] text-muted-foreground">{{ typeLabel(item.type) }}</span></td>
              <td class="px-3 py-3"><div class="break-words text-[13px] text-foreground">{{ valueSummary(item) }}</div></td>
              <td class="px-3 py-3"><div class="whitespace-pre-wrap break-words text-[12px] leading-5 text-muted-foreground">{{ item.description || '—' }}</div></td>
              <td class="px-3 py-3">
                <span class="badge text-[11px]" :class="item.enabled ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300' : 'bg-muted text-muted-foreground'">
                  <span class="h-1.5 w-1.5 rounded-full" :class="item.enabled ? 'bg-emerald-500' : 'bg-muted-foreground'"></span>
                  {{ item.enabled ? '启用' : '停用' }}
                </span>
              </td>
              <td class="px-3 py-3">
                <div class="flex items-center justify-end gap-1">
                  <button type="button" class="btn-ghost !px-2 !py-1 text-[11px]" @click="openEdit(item)">编辑</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="items.length" class="space-y-1.5 p-2 xl:hidden">
        <article v-for="item in sortedItems" :key="item.id" class="space-y-1.5 rounded-xl border border-border bg-surface/80 px-3 py-2.5">
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0 flex-1">
              <h3 class="break-words text-[13px] font-semibold leading-5 text-foreground">{{ item.name }}</h3>
              <code class="mt-0.5 block break-all font-mono text-[11px] leading-4 text-muted-foreground">{{ item.key }}</code>
            </div>
            <span class="badge shrink-0 text-[11px]" :class="item.enabled ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300' : 'bg-muted text-muted-foreground'">
              <span class="h-1.5 w-1.5 rounded-full" :class="item.enabled ? 'bg-emerald-500' : 'bg-muted-foreground'"></span>
              {{ item.enabled ? '启用' : '停用' }}
            </span>
          </div>
          <div class="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
            <span class="badge bg-muted px-2 py-0.5 text-[11px] text-muted-foreground">{{ typeLabel(item.type) }}</span>
            <span>#{{ item.id }}</span>
          </div>
          <div class="text-[11px] leading-4 text-muted-foreground">
            <span class="font-medium text-foreground">值：</span><span class="break-words">{{ valueSummary(item) }}</span>
          </div>
          <div v-if="item.description" class="whitespace-pre-wrap break-words text-[11px] leading-4 text-muted-foreground">
            <span class="font-medium text-foreground">说明：</span>{{ item.description }}
          </div>
          <div class="flex items-center justify-end gap-1.5 pt-0.5">
            <button type="button" class="btn-ghost !px-2.5 !py-1 text-[11px]" @click="openEdit(item)">编辑</button>
          </div>
        </article>
      </div>

      <div v-if="!items.length" class="px-4 py-12 text-center text-[13px] text-muted-foreground">暂无系统配置数据。</div>
    </div>

    <Modal v-model="editorOpen" title="编辑业务配置" wide :closable="!saving">
      <form v-if="form" class="space-y-3" @submit.prevent="save">
        <div class="grid gap-3 sm:grid-cols-3">
          <div class="block">
            <span class="mb-1 block text-xs font-medium text-muted-foreground">配置名称</span>
            <p class="break-words text-sm font-semibold text-foreground">{{ form.name }}</p>
          </div>
          <div class="block">
            <span class="mb-1 block text-xs font-medium text-muted-foreground">配置键</span>
            <code class="break-all font-mono text-xs text-muted-foreground">{{ form.key }}</code>
          </div>
          <div class="block">
            <span class="mb-1 block text-xs font-medium text-muted-foreground">类型</span>
            <p class="text-sm font-semibold text-foreground">{{ typeLabel(form.type) }}</p>
          </div>
        </div>

        <div class="grid items-start gap-3 lg:grid-cols-[minmax(0,1fr)_18rem]">
          <section class="min-w-0 space-y-3 rounded-xl border border-border p-3">
            <div class="flex items-center justify-between gap-2">
              <h4 class="text-xs font-semibold text-foreground">配置值</h4>
              <span class="text-[11px] text-muted-foreground">{{ typeLabel(form.type) }}</span>
            </div>

            <input v-if="form.type === 'text'" v-model="form.configValue" type="text" class="input-field !px-3 !py-2 text-base sm:text-sm" placeholder="请输入配置值" :disabled="saving" />

            <div v-else-if="form.type === 'switch'" class="flex items-center justify-between gap-3 rounded-lg bg-muted/50 px-3 py-2.5">
              <div>
                <p class="text-[13px] font-medium text-foreground">启用业务能力</p>
                <p class="mt-0.5 text-[11px] text-muted-foreground">关闭后业务页面按默认值运行</p>
              </div>
              <button type="button" role="switch" :aria-checked="form.configValue === true" class="relative h-6 w-11 shrink-0 rounded-full transition-colors" :class="form.configValue === true ? 'bg-brand-500' : 'bg-muted-foreground/30'" :disabled="saving" @click="form.configValue = form.configValue !== true">
                <span class="absolute left-0.5 top-0.5 h-5 w-5 rounded-full bg-white shadow transition-transform" :class="form.configValue === true ? 'translate-x-5' : 'translate-x-0'"></span>
              </button>
            </div>

            <div v-else-if="form.type === 'radio'" class="space-y-2">
              <label v-for="(option, index) in form.options?.options || []" :key="index" class="flex items-center gap-2 rounded-lg border border-border px-3 py-2 text-[13px] text-foreground">
                <input type="radio" :value="option.value" v-model="form.configValue" class="rounded" :disabled="saving" />
                <span class="min-w-0 break-words">{{ option.label }}</span>
                <code class="ml-auto break-all font-mono text-[11px] text-muted-foreground">{{ option.value }}</code>
              </label>
            </div>

            <div v-else-if="form.type === 'multiselect'" class="space-y-2">
              <label v-for="(option, index) in form.options?.options || []" :key="index" class="flex items-center gap-2 rounded-lg border border-border px-3 py-2 text-[13px] text-foreground">
                <input type="checkbox" :value="option.value" v-model="form.configValue" class="rounded" :disabled="saving" />
                <span class="min-w-0 break-words">{{ option.label }}</span>
                <code class="ml-auto break-all font-mono text-[11px] text-muted-foreground">{{ option.value }}</code>
              </label>
            </div>

            <div v-else-if="form.type === 'json' && jsonMode === 'dynamic'" class="space-y-1.5">
              <textarea v-model="jsonText" rows="10" spellcheck="false" class="input-field !px-3 !py-2 font-mono text-base leading-6 sm:text-sm" placeholder="{&quot;key&quot;: &quot;value&quot;}" :disabled="saving"></textarea>
              <p v-if="dynamicParseError" class="text-[11px] leading-5 text-destructive">{{ dynamicParseError }}</p>
            </div>

            <div v-else-if="form.type === 'json'" class="space-y-2.5">
              <div v-for="field in jsonFields()" :key="field.key" class="space-y-1.5 rounded-lg border border-border p-2.5">
                <div class="flex items-center justify-between gap-3">
                  <div class="min-w-0">
                    <label class="block text-[13px] font-semibold text-foreground">{{ field.label || field.key }}</label>
                    <code class="mt-0.5 block font-mono text-[10px] text-muted-foreground">{{ field.key }}</code>
                  </div>
                  <div class="flex w-40 shrink-0 items-center justify-end gap-2 sm:w-44">
                    <span v-if="field.readonly" class="badge bg-amber-100 px-1.5 py-0 text-[10px] text-amber-700 dark:bg-amber-500/15 dark:text-amber-300">只读</span>
                    <template v-if="field.readonly">
                      <span class="text-sm font-semibold text-foreground">{{ fixedFieldText(field) }}</span>
                    </template>
                    <input v-else-if="field.type === 'text'" :value="fixedFieldText(field)" type="text" class="input-field !px-2.5 !py-1.5 text-base sm:text-sm" :disabled="saving" @input="onFixedInput(field, $event)" />
                    <input v-else-if="field.type === 'number'" :value="fixedFieldText(field)" type="number" class="input-field !px-2.5 !py-1.5 text-base sm:text-sm" :disabled="saving" @input="onFixedNumberInput(field, $event)" />
                    <select v-else-if="field.type === 'radio'" :value="fixedFieldText(field)" class="input-field !px-2.5 !py-1.5 text-base sm:text-sm" :disabled="saving" @change="onFixedRadioChange(field, $event)">
                      <option value="">请选择</option>
                      <option v-for="(option, index) in field.options || []" :key="index" :value="option.value">{{ option.label }}</option>
                    </select>
                    <div v-else class="flex h-9 items-center sm:h-10">
                      <button type="button" role="switch" :aria-checked="fixedFieldValue(field) === true" class="relative h-6 w-11 shrink-0 rounded-full transition-colors" :class="fixedFieldValue(field) === true ? 'bg-brand-500' : 'bg-muted-foreground/30'" :disabled="saving" @click="setFixedFieldValue(field, fixedFieldValue(field) !== true)">
                        <span class="absolute left-0.5 top-0.5 h-5 w-5 rounded-full bg-white shadow transition-transform" :class="fixedFieldValue(field) === true ? 'translate-x-5' : 'translate-x-0'"></span>
                      </button>
                    </div>
                  </div>
                </div>
              </div>

              <div v-if="jsonMode === 'hybrid'" class="space-y-2 border-t border-border pt-2.5">
                <div class="flex items-center justify-between gap-2">
                  <span class="text-xs font-semibold text-foreground">动态键值</span>
                  <button type="button" class="btn-ghost !px-2.5 !py-1 text-[11px]" :disabled="saving" @click="addDynamicRow">添加键值</button>
                </div>
                <div v-for="row in dynamicRows" :key="row.id" class="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_32px] items-center gap-2">
                  <input v-model="row.key" type="text" class="input-field !px-2.5 !py-1.5 font-mono text-base sm:text-sm" placeholder="键" :disabled="saving" />
                  <input :value="dynamicValueText(row.value)" type="text" class="input-field !px-2.5 !py-1.5 text-base sm:text-sm" placeholder="值" :disabled="saving" @input="row.value = ($event.target as HTMLInputElement).value" />
                  <button type="button" class="btn-ghost !h-8 !w-8 !px-0 text-xs text-destructive" aria-label="删除动态键值" :disabled="saving" @click="removeDynamicRow(row.id)">×</button>
                </div>
                <p v-if="!dynamicRows.length" class="text-[11px] text-muted-foreground">暂无动态键值，可添加自定义字段。</p>
              </div>
            </div>
          </section>

          <aside class="min-w-0 self-start rounded-xl border border-border bg-muted/40 p-2.5">
            <div class="flex items-center justify-between gap-2">
              <h4 class="text-xs font-semibold text-foreground">{{ previewTitle }}</h4>
              <span class="text-[10px] text-muted-foreground">实时</span>
            </div>
            <pre class="mt-2 max-h-72 overflow-auto whitespace-pre-wrap break-words font-mono text-[11px] leading-5 text-muted-foreground">{{ previewText }}</pre>
          </aside>
        </div>

        <p v-if="editorError" class="rounded-lg bg-destructive/10 px-3 py-2 text-[13px] leading-5 text-destructive">{{ editorError }}</p>
      </form>

      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" :disabled="saving" @click="editorOpen = false">取消</button>
          <button type="button" class="btn-brand !px-4 !py-2 text-[13px]" :disabled="saving" @click="save">{{ saving ? '保存中…' : '保存' }}</button>
        </div>
      </template>
    </Modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import PageHeader from '../components/PageHeader.vue'
import Modal from '../components/Modal.vue'
import { toast } from '../utils/toast'
import { useBusinessConfigStore } from '../stores/businessConfig'
import {
  getAdminBusinessConfigs,
  updateBusinessConfig,
  type BusinessConfig,
  type BusinessConfigField,
  type BusinessConfigOption,
  type BusinessConfigOptions,
  type BusinessConfigType,
} from '../api/businessConfig'

interface FormState {
  id: number
  name: string
  key: string
  type: BusinessConfigType
  options: BusinessConfigOptions | null
  configValue: unknown
}

interface DynamicRow {
  id: number
  key: string
  value: unknown
}

const typeLabels: Record<BusinessConfigType, string> = {
  text: '文本',
  switch: '开关',
  radio: '单选',
  multiselect: '多选',
  json: 'JSON',
}

const businessConfigStore = useBusinessConfigStore()
const items = ref<BusinessConfig[]>([])
type BusinessConfigSortKey = 'name' | 'key' | 'type' | 'value' | 'description' | 'enabled'
const sortKey = ref<BusinessConfigSortKey>('name')
const sortOrder = ref<'asc' | 'desc'>('asc')
const loading = ref(false)
const loadError = ref('')
const editorOpen = ref(false)
const form = ref<FormState | null>(null)
const saving = ref(false)
const editorError = ref('')
const jsonText = ref('{}')
const dynamicRows = ref<DynamicRow[]>([])
let rowSequence = 0

function isRecord(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value)
}

function cloneValue<T>(value: T): T {
  if (value === undefined) return value
  return JSON.parse(JSON.stringify(value)) as T
}

function errorMessage(error: unknown, fallback: string): string {
  const err = error as { response?: { data?: { message?: string } }; message?: string }
  return err?.response?.data?.message || err?.message || fallback
}

function shorten(text: string, max = 96): string {
  return text.length > max ? `${text.slice(0, max)}…` : text
}

function typeLabel(type: BusinessConfigType): string {
  return typeLabels[type] || type
}

function optionLabel(options: BusinessConfigOption[] | undefined, value: unknown): string {
  const option = options?.find((item) => String(item.value) === String(value))
  return option?.label || String(value ?? '')
}

function valueSummary(item: BusinessConfig): string {
  const value = item.value === undefined ? item.value_raw : item.value
  if (value === undefined || value === null || value === '') return '—'
  if (item.type === 'switch') return value === true || value === 'true' ? '开启' : '关闭'
  if (item.type === 'radio') return optionLabel(item.options?.options, value)
  if (item.type === 'multiselect') {
    const selected = Array.isArray(value) ? value : []
    return selected.length ? selected.map((entry) => optionLabel(item.options?.options, entry)).join('、') : '—'
  }
  if (item.type === 'json') {
    try {
      return shorten(typeof value === 'string' ? value : JSON.stringify(value))
    } catch {
      return shorten(String(value))
    }
  }
  return shorten(String(value))
}

const sortedItems = computed(() => {
  const direction = sortOrder.value === 'asc' ? 1 : -1
  return [...items.value].sort((a, b) => {
    let result = 0
    if (sortKey.value === 'enabled') {
      result = Number(a.enabled) - Number(b.enabled)
    } else if (sortKey.value === 'value') {
      result = valueSummary(a).localeCompare(valueSummary(b), 'zh-CN', { numeric: true })
    } else {
      const key = sortKey.value as 'name' | 'key' | 'type' | 'description'
      result = String(a[key] || '').localeCompare(String(b[key] || ''), 'zh-CN', { numeric: true })
    }
    return result * direction
  })
})

function toggleSort(key: BusinessConfigSortKey) {
  if (sortKey.value === key) sortOrder.value = sortOrder.value === 'asc' ? 'desc' : 'asc'
  else {
    sortKey.value = key
    sortOrder.value = 'asc'
  }
}

function sortMark(key: BusinessConfigSortKey): string {
  if (sortKey.value !== key) return '↕'
  return sortOrder.value === 'asc' ? '↑' : '↓'
}

function sortAria(key: BusinessConfigSortKey): 'ascending' | 'descending' | 'none' {
  if (sortKey.value !== key) return 'none'
  return sortOrder.value === 'asc' ? 'ascending' : 'descending'
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const response = await getAdminBusinessConfigs()
    if (response.data?.code !== 0) throw new Error(response.data?.message || '加载业务配置失败')
    items.value = Array.isArray(response.data.data) ? response.data.data : []
  } catch (error) {
    loadError.value = errorMessage(error, '加载业务配置失败')
  } finally {
    loading.value = false
  }
}

function defaultForField(field: BusinessConfigField): unknown {
  if (field.default !== undefined) return field.default
  if (field.type === 'switch') return false
  if (field.type === 'number') return 0
  if (field.type === 'radio') return field.options?.[0]?.value ?? ''
  return ''
}

function rowsFromValue(value: unknown, fields: BusinessConfigField[]): DynamicRow[] {
  if (!isRecord(value)) return []
  const fixedKeys = new Set(fields.map((field) => field.key))
  return Object.entries(value)
    .filter(([key]) => !fixedKeys.has(key))
    .map(([key, entry]) => ({ id: ++rowSequence, key, value: cloneValue(entry) }))
}

function openEdit(item: BusinessConfig) {
  const options = cloneValue(item.options)
  const configValue = cloneValue(item.value)
  form.value = {
    id: item.id,
    name: item.name,
    key: item.key,
    type: item.type,
    options,
    configValue,
  }
  if (item.type === 'json' && options?.mode === 'dynamic') {
    jsonText.value = JSON.stringify(isRecord(configValue) ? configValue : {}, null, 2)
  } else {
    jsonText.value = '{}'
  }
  dynamicRows.value = item.type === 'json' && options?.mode === 'hybrid'
    ? rowsFromValue(configValue, options.fields || [])
    : []
  editorError.value = ''
  editorOpen.value = true
}

function jsonFields(): BusinessConfigField[] {
  return form.value?.options?.fields || []
}

const jsonMode = computed<'fixed' | 'dynamic' | 'hybrid'>(() => {
  if (form.value?.type !== 'json') return 'dynamic'
  return form.value.options?.mode || 'dynamic'
})

function fixedFieldValue(field: BusinessConfigField): unknown {
  const source = isRecord(form.value?.configValue) ? form.value.configValue : {}
  if (Object.prototype.hasOwnProperty.call(source, field.key)) return source[field.key]
  return defaultForField(field)
}

function fixedFieldText(field: BusinessConfigField): string {
  const value = fixedFieldValue(field)
  return value === undefined || value === null ? '' : String(value)
}

function setFixedFieldValue(field: BusinessConfigField, value: unknown) {
  const current = form.value
  if (!current || field.readonly) return
  const source = isRecord(current.configValue) ? current.configValue : {}
  current.configValue = { ...source, [field.key]: value }
}

function onFixedInput(field: BusinessConfigField, event: Event) {
  setFixedFieldValue(field, (event.target as HTMLInputElement).value)
}

function onFixedNumberInput(field: BusinessConfigField, event: Event) {
  const raw = (event.target as HTMLInputElement).value
  setFixedFieldValue(field, raw === '' ? '' : Number(raw))
}

function onFixedRadioChange(field: BusinessConfigField, event: Event) {
  const raw = (event.target as HTMLSelectElement).value
  const option = field.options?.find((item) => String(item.value) === raw)
  setFixedFieldValue(field, option ? option.value : raw)
}

function collectFixedValues(): Record<string, unknown> {
  const source = isRecord(form.value?.configValue) ? form.value.configValue : {}
  const result: Record<string, unknown> = {}
  for (const field of jsonFields()) {
    result[field.key] = Object.prototype.hasOwnProperty.call(source, field.key)
      ? source[field.key]
      : cloneValue(defaultForField(field))
  }
  return result
}

function dynamicValueText(value: unknown): string {
  if (value === undefined || value === null) return ''
  return typeof value === 'string' ? value : JSON.stringify(value)
}

function addDynamicRow() {
  dynamicRows.value.push({ id: ++rowSequence, key: '', value: '' })
}

function removeDynamicRow(id: number) {
  dynamicRows.value = dynamicRows.value.filter((row) => row.id !== id)
}

const dynamicParseError = computed(() => {
  if (form.value?.type !== 'json' || jsonMode.value !== 'dynamic') return ''
  try {
    const parsed = JSON.parse(jsonText.value || '{}')
    return isRecord(parsed) ? '' : '请输入 JSON 对象，例如 {"key":"value"}'
  } catch {
    return 'JSON 格式不正确，请检查引号、逗号与括号'
  }
})

const currentValue = computed(() => {
  const current = form.value
  if (!current) return null
  if (current.type !== 'json') return current.configValue
  if (jsonMode.value === 'dynamic') {
    try {
      const parsed = JSON.parse(jsonText.value || '{}')
      return isRecord(parsed) ? parsed : null
    } catch {
      return null
    }
  }
  const result = collectFixedValues()
  if (jsonMode.value === 'hybrid') {
    for (const row of dynamicRows.value) result[row.key] = row.value
  }
  return result
})

// 文本、单选、开关的值是纯文本存储（不加引号）；JSON 与多选才是 JSON 存储。
const previewIsJson = computed(() => {
  const type = form.value?.type
  return type === 'json' || type === 'multiselect'
})
const previewTitle = computed(() => (previewIsJson.value ? 'JSON 预览' : '当前值'))
const previewText = computed(() => {
  if (previewIsJson.value) return previewJson.value
  if (form.value?.type === 'switch') return currentValue.value === true ? 'true' : 'false'
  return String(currentValue.value ?? '')
})
const previewJson = computed(() => {
  if (form.value?.type === 'json' && jsonMode.value === 'dynamic') return jsonText.value || '{}'
  const serialized = JSON.stringify(currentValue.value ?? null, null, 2)
  return serialized === undefined ? 'null' : serialized
})

function validateForm(): string {
  const current = form.value
  if (!current) return '表单已关闭'

  if (current.type === 'radio') {
    const allowed = new Set((current.options?.options || []).map((option) => option.value))
    if (typeof current.configValue !== 'string' || !allowed.has(current.configValue)) return '请选择有效的单选值'
  }
  if (current.type === 'multiselect') {
    const allowed = new Set((current.options?.options || []).map((option) => option.value))
    if (!Array.isArray(current.configValue) || current.configValue.some((value) => typeof value !== 'string' || !allowed.has(value))) return '多选配置值格式不正确或包含无效选项'
  }

  if (current.type === 'json') {
    if (jsonMode.value === 'dynamic') return dynamicParseError.value
    const fields = jsonFields()
    const keys = new Set(fields.map((field) => field.key))
    for (const field of fields) {
      const value = fixedFieldValue(field)
      if (field.type === 'number' && (typeof value !== 'number' || !Number.isFinite(value))) return `字段 ${field.key} 需为有效数字`
      if (field.type === 'switch' && typeof value !== 'boolean') return `字段 ${field.key} 需为开关值`
      if (field.type === 'text' && typeof value !== 'string') return `字段 ${field.key} 需为文本`
      if (field.type === 'radio' && !(field.options || []).some((option) => String(option.value) === String(value))) return `字段 ${field.key} 的值不在选项中`
    }
    if (jsonMode.value === 'hybrid') {
      const dynamicKeys = new Set<string>()
      for (const row of dynamicRows.value) {
        if (!/^[a-z][a-z0-9_]*$/.test(row.key) || row.key.length > 64) return '动态键需以小写字母开头，只能包含小写字母、数字和下划线，且不超过 64 个字符'
        if (keys.has(row.key)) return `动态键 ${row.key} 与固定字段重复`
        if (dynamicKeys.has(row.key)) return `动态键 ${row.key} 不能重复`
        dynamicKeys.add(row.key)
      }
    }
  }
  return ''
}

async function save() {
  const current = form.value
  if (!current || saving.value) return
  const validationError = validateForm()
  if (validationError) {
    editorError.value = validationError
    return
  }
  saving.value = true
  editorError.value = ''
  try {
    const response = await updateBusinessConfig(current.id, { value: currentValue.value })
    if (response.data?.code !== 0) throw new Error(response.data?.message || '保存业务配置失败')
    editorOpen.value = false
    toast('业务配置已更新')
    await Promise.all([load(), businessConfigStore.load(true)])
  } catch (error) {
    editorError.value = errorMessage(error, '保存业务配置失败')
    toast(editorError.value, 'error')
  } finally {
    saving.value = false
  }
}

onMounted(() => {
  void load()
  void businessConfigStore.load()
})
</script>
