<template>
  <section class="rounded-xl border border-border p-2.5 sm:p-4 space-y-2" aria-labelledby="tenant-fee-items-title">
    <div class="flex items-start justify-between gap-2">
      <div class="min-w-0">
        <h4 id="tenant-fee-items-title" class="text-xs font-semibold text-muted-foreground">常设特殊费用（可加可减）</h4>
        <p class="text-[11px] text-muted-foreground mt-0.5">用于该租户的新账单：每期自动加费或减费（优惠）；只生效一个账期时，把开始与结束账期填成同一个月。</p>
      </div>
      <button v-if="canEdit" type="button" class="btn-ghost !py-1 !px-2 text-[11px] shrink-0" :disabled="disabled || loading || saving" @click="startAdd">+ 添加</button>
    </div>

    <p v-if="loading" class="rounded-lg bg-muted/60 px-2.5 py-2 text-[11px] text-muted-foreground">加载中…</p>
    <p v-else-if="error" class="rounded-lg bg-rose-500/10 px-2.5 py-2 text-[11px] text-rose-600 dark:text-rose-300">{{ error }}</p>
    <p v-else-if="!items.length && !draftVisible" class="rounded-lg border border-dashed border-border px-2.5 py-2 text-[11px] text-muted-foreground">暂无特殊费用，未添加时按台账默认收费项目出账。</p>

    <div v-if="draftVisible" class="rounded-lg border border-border bg-muted/40 p-2 space-y-1.5">
      <div class="grid grid-cols-2 gap-1.5">
        <label class="col-span-2 block">
          <span class="mb-0.5 block text-[11px] text-muted-foreground">名称</span>
          <input v-model="draft.name" class="input-field !px-2 !py-1.5 w-full text-base sm:text-sm" placeholder="如停车费、取暖费" :disabled="disabled || saving || !canEdit" />
        </label>
        <label class="col-span-2 block">
          <span class="mb-0.5 block text-[11px] text-muted-foreground">费用标识（fee_key）</span>
          <input
            v-model="draft.fee_key"
            list="tenant-fee-key-options"
            maxlength="128"
            class="input-field !px-2 !py-1.5 w-full text-base sm:text-sm"
            placeholder="选择台账项目，或输入自定义 key"
            :disabled="disabled || saving || !canEdit"
            @change="applyFeeKeySelection"
          />
          <datalist id="tenant-fee-key-options">
            <option v-for="fee in ledgerFeeItems" :key="fee.key" :value="fee.key">{{ fee.name }}</option>
          </datalist>
          <span class="mt-0.5 block text-[10px] text-muted-foreground">选择已有项目会按同名覆盖台账默认费用；自定义 key 用于追加新费用。</span>
        </label>
        <label class="block">
          <span class="mb-0.5 block text-[11px] text-muted-foreground">加减方向</span>
          <select v-model="draft.direction" class="input-field !px-2 !py-1.5 w-full text-base sm:text-sm" :disabled="disabled || saving || !canEdit" aria-label="常设特殊费用加减方向">
            <option value="add">加（+）</option>
            <option value="subtract">减（−）</option>
          </select>
        </label>
        <label class="block">
          <span class="mb-0.5 block text-[11px] text-muted-foreground">金额（正数，元 / 周期）</span>
          <input v-model.number="draft.amount" type="number" min="0" max="1000000000" step="0.01" class="input-field !px-2 !py-1.5 w-full text-right tabular-nums text-base sm:text-sm" :disabled="disabled || saving || !canEdit" />
        </label>
        <label class="block">
          <span class="mb-0.5 block text-[11px] text-muted-foreground">周期</span>
          <select v-model="draft.cycle" class="input-field !px-2 !py-1.5 w-full text-base sm:text-sm" :disabled="disabled || saving || !canEdit">
            <option v-for="option in cycleOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
          </select>
        </label>
        <label class="block">
          <span class="mb-0.5 block text-[11px] text-muted-foreground">开始账期</span>
          <input v-model="draft.start_period" type="month" class="input-field !px-2 !py-1.5 w-full text-base sm:text-sm" :disabled="disabled || saving || !canEdit" />
        </label>
        <label class="block">
          <span class="mb-0.5 block text-[11px] text-muted-foreground">结束账期</span>
          <input v-model="draft.end_period" type="month" class="input-field !px-2 !py-1.5 w-full text-base sm:text-sm" :disabled="disabled || saving || !canEdit" />
        </label>
      </div>
      <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
        <label class="inline-flex items-center gap-1">
          <input v-model="draft.enabled" type="checkbox" :disabled="disabled || saving || !canEdit" />启用
        </label>
        <label class="inline-flex items-center gap-1">
          <input v-model="draft.receipt_hidden" type="checkbox" :disabled="disabled || saving || !canEdit" />收据不单列
        </label>
      </div>
      <div class="flex items-center justify-end gap-1.5">
        <button type="button" class="btn-ghost !py-1 !px-2 text-[11px]" :disabled="saving" @click="cancelDraft">取消</button>
        <button type="button" class="btn-brand !py-1 !px-2.5 text-[11px]" :disabled="disabled || saving || !canEdit" @click="saveDraft">{{ saving ? '保存中…' : '保存' }}</button>
      </div>
    </div>

    <div v-else class="space-y-1.5">
      <div v-for="item in items" :key="item.id" class="rounded-lg border border-border bg-surface/80 px-2 py-1.5">
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0">
            <div class="truncate text-xs font-medium text-foreground">{{ item.name || '未命名费用' }}</div>
            <div class="truncate text-[10px] text-muted-foreground">标识：{{ item.fee_key }}</div>
            <div class="truncate text-[11px] text-muted-foreground tabular-nums">
              {{ item.direction === 'subtract' ? '− ' : '+ ' }}{{ item.amount }} 元 / {{ cycleLabel(item.cycle) }}
              <span v-if="item.start_period || item.end_period"> · {{ windowLabel(item) }}</span>
            </div>
          </div>
          <div class="flex shrink-0 items-center gap-1">
            <span v-if="!item.enabled" class="badge !px-1.5 !py-0 text-[10px] bg-muted text-muted-foreground">停用</span>
            <span v-if="item.receipt_hidden" class="badge !px-1.5 !py-0 text-[10px] bg-muted text-muted-foreground">收据隐藏</span>
            <button v-if="canEdit" type="button" class="btn-ghost !py-1 !px-2 text-[11px]" :disabled="disabled || saving" @click="startEdit(item)">编辑</button>
            <button v-if="canEdit" type="button" class="btn-ghost !py-1 !px-2 text-[11px] text-destructive" :disabled="disabled || saving" @click="removeItem(item)">{{ confirmDeleteId === item.id ? '确定删除' : '删除' }}</button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  createTenantFeeItem,
  deleteTenantFeeItem,
  getFeeItems,
  getTenantFeeItems,
  updateTenantFeeItem,
  type TenantFeeItem,
  type TenantFeeItemInput,
} from '../api/rental'
import type { FeeItem } from '../api/rental'
import type { PayCycle } from '../utils/cycle'

interface TenantFeeItemsEditorProps {
  tenantId: number;
  disabled?: boolean;
  canEdit?: boolean;
}

const props = withDefaults(defineProps<TenantFeeItemsEditorProps>(), {
  disabled: false,
  canEdit: true,
})

const items = ref<TenantFeeItem[]>([])
const ledgerFeeItems = ref<FeeItem[]>([])
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const editingId = ref<number | null>(null)
const draftOpen = ref(false)
const confirmDeleteId = ref<number | null>(null)
const draft = ref<TenantFeeItemInput>(emptyDraft())

const cycleOptions: { value: PayCycle; label: string }[] = [
  { value: 'monthly', label: '月付' },
  { value: 'bimonthly', label: '两月付' },
  { value: 'quarterly', label: '季付' },
  { value: 'semiannual', label: '半年付' },
  { value: 'annual', label: '年付' },
]

const draftVisible = computed(() => draftOpen.value)

watch(() => props.tenantId, (tenantId) => {
  confirmDeleteId.value = null
  cancelDraft()
  if (tenantId > 0) void reload()
  else items.value = []
}, { immediate: true })

function emptyDraft(): TenantFeeItemInput {
  return {
    fee_key: '',
    name: '',
    amount: 0,
    direction: 'add',
    cycle: 'monthly',
    enabled: true,
    receipt_hidden: false,
    start_period: '',
    end_period: '',
    sort: 100,
  }
}

function messageOf(err: unknown, fallback: string): string {
  const value = err as { response?: { data?: { message?: string } } }
  return value.response?.data?.message || fallback
}

async function reload() {
  if (props.tenantId <= 0) return
  loading.value = true
  error.value = ''
  try {
    const response = await getTenantFeeItems(props.tenantId)
    items.value = response.data.data.items
    try {
      const feeResponse = await getFeeItems()
      const feeItems = feeResponse.data?.data
      ledgerFeeItems.value = Array.isArray(feeItems) ? feeItems as FeeItem[] : []
    } catch {
      // 台账项目加载失败时仍允许输入自定义 key，不阻断租户特殊费用维护。
      ledgerFeeItems.value = []
    }
  } catch (err) {
    error.value = messageOf(err, '加载特殊费用失败')
  } finally {
    loading.value = false
  }
}

function startAdd() {
  error.value = ''
  editingId.value = null
  draft.value = emptyDraft()
  draftOpen.value = true
}

function startEdit(item: TenantFeeItem) {
  error.value = ''
  confirmDeleteId.value = null
  editingId.value = item.id
  draftOpen.value = true
  draft.value = {
    fee_key: item.fee_key,
    name: item.name,
    amount: item.amount,
    direction: item.direction === 'subtract' ? 'subtract' : 'add',
    cycle: item.cycle,
    enabled: item.enabled,
    receipt_hidden: item.receipt_hidden,
    start_period: item.start_period || '',
    end_period: item.end_period || '',
    sort: item.sort,
  }
}

function applyFeeKeySelection() {
  const key = draft.value.fee_key.trim()
  draft.value.fee_key = key
  const matched = ledgerFeeItems.value.find((fee) => fee.key === key)
  if (matched) draft.value.name = matched.name
}

function cancelDraft() {
  editingId.value = null
  draftOpen.value = false
  draft.value = emptyDraft()
}

function validate(): string {
  if (!draftVisible.value) return ''
  if (editingId.value !== null && !draft.value.fee_key.trim()) return '编辑时费用标识不能为空'
  if (draft.value.fee_key.length > 128) return '费用标识不能超过 128 个字符'
  if (!draft.value.name.trim()) return '请填写特殊费用名称'
  const amount = Number(draft.value.amount)
  if (!Number.isFinite(amount) || amount < 0) return '特殊费用金额必须是非负有限数字'
  if (amount > 1000000000) return '单周期特殊费用金额不能超过 1000000000 元'
  if (draft.value.direction !== 'add' && draft.value.direction !== 'subtract') return '请选择加或减方向'
  const start = draft.value.start_period?.trim() || ''
  const end = draft.value.end_period?.trim() || ''
  if (start && !/^\d{4}-(0[1-9]|1[0-2])$/.test(start)) return '开始账期格式应为 YYYY-MM'
  if (end && !/^\d{4}-(0[1-9]|1[0-2])$/.test(end)) return '结束账期格式应为 YYYY-MM'
  if (start && end && start > end) return '开始账期不能晚于结束账期'
  return ''
}

async function saveDraft() {
  const invalid = validate()
  if (invalid) {
    error.value = invalid
    return
  }
  saving.value = true
  error.value = ''
  try {
    if (editingId.value === null) {
      await createTenantFeeItem(props.tenantId, draft.value)
    } else {
      await updateTenantFeeItem(props.tenantId, editingId.value, draft.value)
    }
    cancelDraft()
    await reload()
  } catch (err) {
    error.value = messageOf(err, '保存特殊费用失败')
  } finally {
    saving.value = false
  }
}

async function removeItem(item: TenantFeeItem) {
  if (confirmDeleteId.value !== item.id) {
    confirmDeleteId.value = item.id
    return
  }
  saving.value = true
  error.value = ''
  try {
    await deleteTenantFeeItem(props.tenantId, item.id)
    confirmDeleteId.value = null
    if (editingId.value === item.id) cancelDraft()
    await reload()
  } catch (err) {
    error.value = messageOf(err, '删除特殊费用失败')
  } finally {
    saving.value = false
  }
}

function cycleLabel(cycle: PayCycle): string {
  return cycleOptions.find((option) => option.value === cycle)?.label || cycle
}

function windowLabel(item: TenantFeeItem): string {
  if (item.start_period && item.end_period) return `${item.start_period} ~ ${item.end_period}`
  if (item.start_period) return `${item.start_period} 起`
  if (item.end_period) return `截至 ${item.end_period}`
  return ''
}

defineExpose({ validate, reload });
</script>
