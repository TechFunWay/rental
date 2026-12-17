<template>
  <Modal v-model="show" title="自定义订单 / 合并欠账" wide :closable="!submitting">
    <form class="space-y-3" @submit.prevent="submit">
      <section class="rounded-xl border border-border bg-muted/30 p-2.5 sm:p-3">
        <p class="text-[11px] leading-relaxed text-muted-foreground">
          选择同一房源的多张历史未结单，复制其欠缴金额生成一张新订单。来源账单保留为历史记录并停止收款，后续只对自定义订单收款；每张来源按“本期费用 − 已收”计算，不含上期结转。可同时计入目标账期的本期正常费用（租金、固定费、水电气、租户特殊费用等），再叠加上方欠款；已结算金额会从合并后应付中扣除。账期需未被该房间占用，覆盖区间可与来源账单重叠。
        </p>
        <div class="mt-2.5 grid gap-2.5 sm:grid-cols-2">
          <label class="block min-w-0">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">房源 *</span>
            <RoomSelect :model-value="roomId" :rooms="rooms" placeholder="请选择房源" :disabled="submitting" required @update:model-value="onRoomChange" />
          </label>
          <label class="block min-w-0">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">订单标题 *</span>
            <input v-model="title" class="input-field text-base sm:text-sm" maxlength="120" placeholder="如：2026 年历史欠账合并" :disabled="submitting" />
          </label>
        </div>
        <div class="mt-2.5 grid grid-cols-2 gap-2.5 sm:grid-cols-3">
          <label class="block min-w-0">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">账期 *</span>
            <DateField v-model="period" type="month" :disabled="submitting" @change="onPeriodChange" />
          </label>
          <label class="block min-w-0">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">覆盖起始日 *</span>
            <DateField v-model="coverageStart" type="date" :disabled="submitting" />
          </label>
          <label class="block min-w-0">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">覆盖截止日 *</span>
            <DateField v-model="coverageEnd" type="date" :disabled="submitting" />
          </label>
        </div>
      </section>

      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <div class="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 class="text-[13px] font-semibold text-foreground sm:text-sm">来源账单</h3>
            <p class="text-[10px] text-muted-foreground">仅未结清且未转移的账单可选；已复制、自定义单和已结清单仅保留展示。</p>
          </div>
          <label v-if="eligibleBills.length" class="flex items-center gap-1.5 text-[11px] text-muted-foreground">
            <input type="checkbox" class="h-3.5 w-3.5 accent-brand-500" :checked="allSelected" :disabled="loadingBills || submitting" @change="toggleAll" />
            全选
          </label>
        </div>

        <div v-if="loadingBills" class="py-5 text-center text-[11px] text-muted-foreground">正在加载来源账单…</div>
        <div v-else-if="!roomId" class="py-5 text-center text-[11px] text-muted-foreground">请先选择房源。</div>
        <div v-else-if="bills.length === 0" class="py-5 text-center text-[11px] text-muted-foreground">该房源暂无账单。</div>
        <div v-else class="max-h-48 space-y-1.5 overflow-auto pr-0.5">
          <label
            v-for="bill in bills" :key="bill.id"
            class="flex items-start gap-2 rounded-lg border border-border/70 bg-surface/70 px-2.5 py-2 transition-colors"
            :class="[
              bill.eligible ? 'cursor-pointer' : 'cursor-not-allowed opacity-60',
              selectedIds.includes(bill.id) ? 'border-brand-500/50 bg-brand-500/[0.06]' : '',
            ]"
          >
            <input v-model="selectedIds" type="checkbox" class="mt-0.5 h-3.5 w-3.5 shrink-0 accent-brand-500" :value="bill.id" :disabled="!bill.eligible || submitting" />
            <span class="min-w-0 flex-1">
              <span class="flex items-center justify-between gap-2 text-xs">
                <span class="font-medium text-foreground">{{ bill.period }} · {{ bill.tenant_name || '租户未命名' }}</span>
                <span class="shrink-0 font-semibold text-rose-600 dark:text-rose-300 tabular-nums">￥{{ fmtMoney(sourceArrearsOf(bill)) }}</span>
              </span>
              <span class="mt-0.5 block text-[10px] text-muted-foreground">本期费用 ￥{{ fmtMoney(bill.total_amount) }} · 已收 ￥{{ fmtMoney(bill.paid_amount) }}（不含上期结转）</span>
              <span v-if="bill.copied_to_custom_order" class="mt-0.5 block text-[10px] font-medium text-amber-600 dark:text-amber-300">已转移至自定义订单 #{{ bill.custom_order_bill_id }}</span>
              <span v-else-if="bill.is_custom_order" class="mt-0.5 block text-[10px] font-medium text-brand-600 dark:text-brand-300">自定义订单，不能作为来源</span>
              <span v-else-if="!bill.eligible && bill.status === 'paid'" class="mt-0.5 block text-[10px] font-medium text-muted-foreground">已结清，不能作为来源</span>
            </span>
          </label>
        </div>
      </section>

      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <label class="flex items-start gap-2 cursor-pointer select-none">
          <input v-model="includeRegularCharges" type="checkbox" class="mt-0.5 h-3.5 w-3.5 shrink-0 accent-brand-500" :disabled="submitting" />
          <span class="min-w-0">
            <span class="text-xs font-medium text-foreground">计入目标账期的本期正常费用</span>
            <span class="mt-0.5 block text-[10px] leading-relaxed text-muted-foreground">租金、固定费、水电气、租户特殊费用与自定义表等，和正常出账使用同一口径，再叠加选中的历史欠账；不会重复带上期结转。</span>
          </span>
        </label>
        <p v-if="regularLoading" class="mt-1.5 text-[11px] text-muted-foreground">正在计算本期正常费用…</p>
        <p v-else-if="regularError" class="mt-1.5 text-[11px] text-rose-600 dark:text-rose-300">{{ regularError }}</p>
        <p v-else-if="regularExists" class="mt-1.5 text-[11px] text-rose-600 dark:text-rose-300">该账期已有账单，不能生成合并欠账；请更换账期，或删除原账单后再试。</p>
        <p v-else-if="includeRegularCharges && regularBill" class="mt-1.5 text-[11px] text-foreground tabular-nums">本期正常费用：￥{{ fmtMoney(regularAmount) }}（不含上期结转）</p>
        <p v-else-if="!includeRegularCharges" class="mt-1.5 text-[11px] text-muted-foreground">当前只合并历史欠账，不计入目标账期的正常费用。</p>
      </section>

      <section class="rounded-xl border border-border bg-muted/30 p-2.5 sm:p-3">
        <div class="grid gap-2.5 sm:grid-cols-2">
          <label class="block min-w-0">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">已结算金额（元）</span>
            <input v-model.number="settledAmount" type="number" min="0" step="0.01" inputmode="decimal" class="input-field text-base tabular-nums sm:text-sm" placeholder="0.00" :disabled="submitting" />
            <span class="mt-1 block text-[10px] leading-relaxed text-muted-foreground">大于 0 时会为新订单记录一笔已收款；来源账单保留历史并停止收款。</span>
          </label>
          <label class="block min-w-0">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">备注</span>
            <input v-model="note" class="input-field text-base sm:text-sm" maxlength="500" placeholder="选填，如欠账构成或结算说明" :disabled="submitting" />
          </label>
        </div>

        <div class="mt-2.5 grid grid-cols-2 gap-1.5 text-[11px] sm:grid-cols-4 sm:gap-2">
          <div class="rounded-lg bg-surface/70 px-2 py-1.5"><span class="block text-muted-foreground">已选账单</span><span class="font-semibold text-foreground tabular-nums">{{ selectedIds.length }} 张</span></div>
          <div class="rounded-lg bg-surface/70 px-2 py-1.5"><span class="block text-muted-foreground">复制欠账</span><span class="font-semibold text-foreground tabular-nums">￥{{ fmtMoney(copiedArrears) }}</span></div>
          <div class="rounded-lg bg-surface/70 px-2 py-1.5"><span class="block text-muted-foreground">本期正常费用</span><span class="font-semibold text-foreground tabular-nums">￥{{ fmtMoney(includedRegularAmount) }}</span></div>
          <div class="rounded-lg bg-brand-500/10 px-2 py-1.5"><span class="block text-brand-700 dark:text-brand-300">预览应付</span><span class="font-bold text-brand-700 dark:text-brand-300 tabular-nums">￥{{ fmtMoney(previewPayable) }}</span></div>
        </div>
        <p class="mt-1.5 text-[10px] leading-relaxed text-muted-foreground">复制欠账 = Σ（来源账单 total_amount − 已收 paid_amount，不含上期结转）{{ includeRegularCharges ? `；合并合计 = 复制欠账 ￥${fmtMoney(copiedArrears)} + 本期正常费用 ￥${fmtMoney(regularAmount)}` : '' }}；预览应付 = 合并合计 ￥{{ fmtMoney(combinedTotal) }} − 已结算金额 ￥{{ fmtMoney(settledValue) }}。</p>
      </section>

      <p v-if="error" class="rounded-lg border border-rose-500/30 bg-rose-500/5 px-2.5 py-2 text-[11px] leading-relaxed text-rose-600 dark:text-rose-300">{{ error }}</p>

      <div class="sticky bottom-0 -mx-2.5 mt-3 flex gap-2 border-t border-border bg-surface/95 px-2.5 py-2 sm:-mx-3 sm:px-3">
        <button type="button" class="btn-ghost flex-1 !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="submitting" @click="close">取消</button>
        <button type="submit" class="btn-brand flex-1 !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="submitting || loadingBills || regularLoading || regularExists || (includeRegularCharges && !!regularError) || selectedIds.length === 0 || previewPayable < 0">
          {{ submitting ? '生成中…' : '生成合并欠账订单' }}
        </button>
      </div>
    </form>
  </Modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  createCustomOrder, currentPeriod, fmtMoney, getCustomOrderSources, previewBill,
  type Bill, type CustomOrderSourceBill, type RoomView,
} from '../api/rental'
import { toast } from '../utils/toast'
import DateField from './DateField.vue'
import Modal from './Modal.vue'
import RoomSelect from './RoomSelect.vue'

interface ApiEnvelope<T> { code: number; message: string; data: T }

const props = defineProps<{ modelValue: boolean; rooms: RoomView[] }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean]; created: [bill: Bill] }>()
const show = computed({ get: () => props.modelValue, set: (value: boolean) => emit('update:modelValue', value) })

const roomId = ref(0)
const title = ref('')
const period = ref('')
const coverageStart = ref('')
const coverageEnd = ref('')
const settledAmount = ref<number | null>(0)
const note = ref('')
const bills = ref<CustomOrderSourceBill[]>([])
const selectedIds = ref<number[]>([])
const loadingBills = ref(false)
const submitting = ref(false)
const error = ref('')
const includeRegularCharges = ref(true)
const regularLoading = ref(false)
const regularError = ref('')
const regularExists = ref(false)
const regularBill = ref<Bill | null>(null)
let loadSeq = 0
let regularSeq = 0

const eligibleBills = computed(() => bills.value.filter((bill) => bill.eligible))
const allSelected = computed(() => eligibleBills.value.length > 0 && eligibleBills.value.every((bill) => selectedIds.value.includes(bill.id)))
const copiedArrears = computed(() => round2(bills.value
  .filter((bill) => bill.eligible && selectedIds.value.includes(bill.id))
  .reduce((sum, bill) => sum + sourceArrearsOf(bill), 0)))
const settledValue = computed(() => round2(Math.max(0, Number(settledAmount.value) || 0)))
const regularAmount = computed(() => round2(Number(regularBill.value?.total_amount || 0)))
const includedRegularAmount = computed(() => includeRegularCharges.value && !regularExists.value ? regularAmount.value : 0)
const combinedTotal = computed(() => round2(copiedArrears.value + includedRegularAmount.value))
const previewPayable = computed(() => round2(combinedTotal.value - settledValue.value))

function round2(value: number): number {
  return Math.round((Number(value) + Number.EPSILON) * 100) / 100
}

function sourceArrearsOf(bill: Bill): number {
  return round2(Math.max(0, Number(bill.total_amount || 0) - Number(bill.paid_amount || 0)))
}

function daysInMonth(value: string): number {
  const match = /^(\d{4})-(\d{2})$/.exec(value)
  if (!match) return 31
  return new Date(Date.UTC(Number(match[1]), Number(match[2]), 0)).getUTCDate()
}

function applyPeriodCoverage(value: string) {
  if (!/^\d{4}-\d{2}$/.test(value)) return
  coverageStart.value = `${value}-01`
  coverageEnd.value = `${value}-${String(daysInMonth(value)).padStart(2, '0')}`
}

function resetForm() {
  roomId.value = props.rooms[0]?.id ?? 0
  title.value = ''
  period.value = currentPeriod()
  applyPeriodCoverage(period.value)
  settledAmount.value = 0
  note.value = ''
  includeRegularCharges.value = true
  regularLoading.value = false
  regularError.value = ''
  regularExists.value = false
  regularBill.value = null
  regularSeq += 1
  bills.value = []
  selectedIds.value = []
  error.value = ''
  if (roomId.value) {
    void loadBills()
    void loadRegularPreview()
  }
}

watch(() => props.modelValue, (open) => {
  if (open) resetForm()
}, { immediate: true })

function onRoomChange(value: number) {
  roomId.value = value
  selectedIds.value = []
  error.value = ''
  void loadBills()
  void loadRegularPreview()
}

function onPeriodChange(value: string) {
  period.value = value
  applyPeriodCoverage(value)
  error.value = ''
  void loadRegularPreview()
}

watch(includeRegularCharges, (on) => {
  if (on) void loadRegularPreview()
})

async function loadRegularPreview() {
  const seq = ++regularSeq
  regularError.value = ''
  regularExists.value = false
  regularBill.value = null
  if (!roomId.value || !/^\d{4}-\d{2}$/.test(period.value)) {
    regularLoading.value = false
    return
  }
  regularLoading.value = true
  try {
    const response = await previewBill(roomId.value, period.value)
    if (seq !== regularSeq) return
    const envelope = response.data as ApiEnvelope<{ exists: boolean; bill: Bill; items: unknown[] }>
    if (envelope.code !== 0 || !envelope.data) {
      regularError.value = envelope.message || '本期正常费用预览失败'
      return
    }
    regularExists.value = !!envelope.data.exists
    regularBill.value = envelope.data.bill
  } catch (err: any) {
    if (seq !== regularSeq) return
    regularError.value = err.response?.data?.message || '本期正常费用预览失败，请重试'
  } finally {
    if (seq === regularSeq) regularLoading.value = false
  }
}

async function loadBills() {
  const seq = ++loadSeq
  if (!roomId.value) {
    bills.value = []
    return
  }
  loadingBills.value = true
  error.value = ''
  try {
    const response = await getCustomOrderSources(roomId.value)
    if (seq !== loadSeq) return
    const envelope = response.data as ApiEnvelope<CustomOrderSourceBill[]>
    if (envelope.code !== 0) {
      bills.value = []
      error.value = envelope.message || '来源账单加载失败，请关闭弹窗后重试'
      return
    }
    bills.value = envelope.data || []
    selectedIds.value = selectedIds.value.filter((id) => bills.value.some((bill) => bill.id === id && bill.eligible))
  } catch {
    if (seq !== loadSeq) return
    bills.value = []
    error.value = '来源账单加载失败，请关闭弹窗后重试'
  } finally {
    if (seq === loadSeq) loadingBills.value = false
  }
}

function toggleAll() {
  if (allSelected.value) selectedIds.value = []
  else selectedIds.value = eligibleBills.value.map((bill) => bill.id)
}

function validate(): string {
  if (!roomId.value) return '请选择房源'
  if (!title.value.trim()) return '请填写订单标题'
  if (!/^\d{4}-\d{2}$/.test(period.value)) return '请选择有效账期'
  if (!coverageStart.value || !coverageEnd.value) return '请选择完整的覆盖区间'
  if (coverageEnd.value < coverageStart.value) return '覆盖截止日不能早于起始日'
  if (coverageStart.value.slice(0, 7) !== period.value) return '覆盖起始月必须与账期一致'
  if (selectedIds.value.length === 0) return '请至少选择一张历史未结单'
  const selectedBills = bills.value.filter((bill) => selectedIds.value.includes(bill.id))
  if (selectedBills.length !== selectedIds.value.length || selectedBills.some((bill) => !bill.eligible)) return '所选来源账单已变化，请重新选择'
  if (includeRegularCharges.value) {
    if (regularLoading.value) return '正在计算本期正常费用，请稍候'
    if (regularError.value) return regularError.value
    if (regularExists.value) return '该账期已有账单，不能生成合并欠账；请更换账期或先删除原账单'
  }
  if (settledAmount.value !== null && (!Number.isFinite(Number(settledAmount.value)) || Number(settledAmount.value) < 0)) return '已结算金额不能为负数或无效数字'
  if (settledValue.value > combinedTotal.value + 0.005) return '已结算金额不能大于本期应付合计'
  return ''
}

async function submit() {
  if (submitting.value) return
  const message = validate()
  if (message) {
    error.value = message
    return
  }
  submitting.value = true
  error.value = ''
  try {
    const response = await createCustomOrder({
      room_id: roomId.value,
      period: period.value,
      coverage_start: coverageStart.value,
      coverage_end: coverageEnd.value,
      title: title.value.trim(),
      source_bill_ids: [...selectedIds.value],
      settled_amount: settledValue.value,
      include_regular_charges: includeRegularCharges.value,
      note: note.value.trim(),
    })
    const envelope = response.data as ApiEnvelope<Bill>
    if (envelope.code !== 0 || !envelope.data) {
      error.value = envelope.message || '生成合并欠账订单失败'
      return
    }
    toast('合并欠账订单已生成')
    emit('created', envelope.data)
    emit('update:modelValue', false)
  } catch (err: any) {
    error.value = err.response?.data?.message || '生成合并欠账订单失败，请重试'
  } finally {
    submitting.value = false
  }
}

function close() {
  if (!submitting.value) show.value = false
}
</script>
