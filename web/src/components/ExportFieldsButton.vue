<template>
  <button
    type="button"
    class="btn-ghost"
    :disabled="disabled"
    title="选择要导出的字段（默认导出全部字段）"
    @click="open"
  >自选导出</button>

  <Modal v-model="show" :title="`自选导出字段 · ${kindLabel}`" wide>
    <p class="text-xs text-muted-foreground leading-relaxed">
      勾选要导出的列；导出的列顺序与完整导出一致。默认第一次打开时全选；也可以直接用原来的「导出」按钮导出全部字段。
    </p>

    <div v-if="loading" class="py-8 text-center text-sm text-muted-foreground">正在读取可导出字段…</div>
    <div v-else-if="errorMsg" class="py-4">
      <p class="text-sm text-destructive">{{ errorMsg }}</p>
      <button type="button" class="btn-ghost mt-2 !px-3 !py-1.5 text-xs" @click="load">重新加载</button>
    </div>
    <template v-else>
      <div class="mt-3 flex flex-wrap items-center gap-2">
        <input
          v-model.trim="query"
          class="input-field !w-auto flex-1 min-w-[150px] !py-2 text-base sm:text-sm"
          placeholder="搜索字段，如 水费、收款人"
          aria-label="搜索导出字段"
        />
        <button type="button" class="btn-ghost !px-2.5 !py-1.5 text-xs" @click="selectAll">全选</button>
        <button type="button" class="btn-ghost !px-2.5 !py-1.5 text-xs" @click="selected = []">清空</button>
        <span class="ml-auto text-xs text-muted-foreground tabular-nums">已选 {{ selected.length }} / {{ fields.length }}</span>
      </div>

      <div class="mt-2 grid grid-cols-1 gap-x-4 gap-y-0.5 rounded-xl border border-border bg-muted/20 p-2 sm:grid-cols-2 max-h-[31dvh] sm:max-h-[46dvh] overflow-y-auto">
        <label
          v-for="f in filteredFields"
          :key="f.label"
          class="flex items-center gap-2 rounded-lg px-1.5 py-1.5 text-sm text-foreground cursor-pointer hover:bg-muted/60"
        >
          <input v-model="selected" type="checkbox" :value="f.label" class="h-4 w-4 shrink-0 accent-indigo-500" />
          <span class="min-w-0 truncate">{{ f.label }}</span>
          <span v-if="f.required" class="ml-auto badge shrink-0 !px-1.5 !py-0 text-[10px] bg-amber-500/10 text-amber-600 dark:text-amber-300">回导必需</span>
        </label>
        <p v-if="!filteredFields.length" class="col-span-full px-1.5 py-3 text-xs text-muted-foreground">没有匹配的字段，换个关键词试试。</p>
      </div>

      <p v-if="missingRequired.length" class="mt-2 rounded-xl bg-amber-500/10 px-3 py-2 text-xs leading-relaxed text-amber-700 dark:text-amber-200">
        未勾选回导必需列：{{ missingRequired.join('、') }}。导出的文件仍可用于查看与对账，但不能再导回本系统。
      </p>
      <p class="mt-2 text-[11px] leading-relaxed text-muted-foreground">
        选择会记在当前浏览器，下次打开自动带出；「清空」后至少要勾一列才能导出。
      </p>
    </template>

    <template #footer>
      <button type="button" class="btn-ghost" @click="show = false">取消</button>
      <button
        type="button"
        class="btn-brand"
        data-testid="export-fields-confirm"
        :disabled="loading || !!errorMsg || !selected.length"
        @click="confirm"
      >导出所选字段（{{ selected.length }}）</button>
    </template>
  </Modal>
</template>

<script setup lang="ts">
// 自选导出字段：字段清单由后端对应导出表头给出（同一份数组，避免前端另抄一遍），
// 确认后把选中的表头作为 ?fields= 交给原导出接口。
// 默认不选任何东西时不会到达这里（原「导出」按钮仍导出全部字段）。
import { computed, ref } from 'vue'
import Modal from './Modal.vue'
import { getExportFields, type ExportFieldKind, type ExportFieldOption } from '../api/rental'
import { SK } from '../utils/storage-keys'

const props = defineProps<{ kind: ExportFieldKind; disabled?: boolean }>()
const emit = defineEmits<{ export: [fields: string[]] }>()

const kindLabels: Record<ExportFieldKind, string> = {
  bills: '账单', rooms: '房源', tenants: '租户', meters: '抄表记录', payments: '收款记录',
  'custom-meters': '自定义表抄表记录',
}
const kindLabel = computed(() => kindLabels[props.kind])
const show = ref(false)
const loading = ref(false)
const errorMsg = ref('')
const query = ref('')
const fields = ref<ExportFieldOption[]>([])
const selected = ref<string[]>([])

const filteredFields = computed(() => {
  const q = query.value.trim()
  if (!q) return fields.value
  return fields.value.filter((f) => f.label.includes(q))
})
const missingRequired = computed(() => {
  const chosen = new Set(selected.value)
  return fields.value.filter((f) => f.required && !chosen.has(f.label)).map((f) => f.label)
})

function storageKey() { return SK.exportFieldsPrefix + props.kind }
function storedSelection(): string[] {
  try {
    const raw = localStorage.getItem(storageKey())
    if (!raw) return []
    const arr = JSON.parse(raw)
    return Array.isArray(arr) ? arr.filter((x): x is string => typeof x === 'string') : []
  } catch { return [] }
}
function applyStoredSelection() {
  const valid = new Set(fields.value.map((f) => f.label))
  const saved = storedSelection().filter((label) => valid.has(label))
  selected.value = saved.length ? saved : fields.value.map((f) => f.label)
}

async function load() {
  loading.value = true
  errorMsg.value = ''
  try {
    const res = await getExportFields(props.kind)
    if (res.data?.code !== 0) throw new Error(res.data?.message || '读取导出字段失败')
    fields.value = res.data.data?.fields || []
    applyStoredSelection()
  } catch (e: any) {
    errorMsg.value = e?.response?.data?.message || e?.message || '读取导出字段失败'
  } finally {
    loading.value = false
  }
}

async function open() {
  query.value = ''
  show.value = true
  // 每次打开都重新读（可能后台更新过字段列表），并把上次记住的选择恢复。
  // 取消的临时勾选不应该在下次打开时被当成已保存。
  await load()
}

function selectAll() { selected.value = fields.value.map((f) => f.label) }

function confirm() {
  if (!selected.value.length) return
  const chosen = new Set(selected.value)
  const ordered = fields.value.filter((f) => chosen.has(f.label)).map((f) => f.label)
  try { localStorage.setItem(storageKey(), JSON.stringify(ordered)) } catch { /* 隐私模式下忽略 */ }
  show.value = false
  emit('export', ordered)
}
</script>
