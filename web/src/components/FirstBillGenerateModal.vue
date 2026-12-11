<template>
  <Modal v-model="show" :title="tenant ? `首期账单 · ${tenant.name}` : '首期账单'" wide>
    <div v-if="statusLoading" class="py-10 text-center text-[13px] text-muted-foreground">正在检查首期账单…</div>

    <div v-else-if="error && !billStatus" class="rounded-xl border border-rose-500/30 bg-rose-500/5 p-3 text-[13px] text-rose-600 dark:text-rose-300">
      <p>{{ error }}</p>
      <div class="mt-2.5 flex justify-end">
        <button type="button" class="btn-ghost !px-3 !py-1.5 text-[13px]" @click="loadStatus()">重试</button>
      </div>
    </div>

    <div v-else-if="billStatus" class="space-y-2.5">
      <section class="rounded-xl border border-border bg-muted/30 p-2.5 sm:p-3">
        <div class="flex flex-wrap items-start justify-between gap-2">
          <div class="min-w-0">
            <p class="text-[13px] font-semibold text-foreground">
              {{ tenant?.name || '当前租户' }}
              <span class="font-normal text-muted-foreground">· {{ roomLabel }}</span>
            </p>
            <p class="mt-0.5 text-[11px] text-muted-foreground">
              入住 {{ tenant?.move_in_date || '—' }} · 到期 {{ tenant?.lease_end_date || '—' }}
            </p>
          </div>
          <span class="badge shrink-0 !px-2 !py-0.5 text-[11px]" :class="statusBadgeClass">
            {{ statusLabel }}
          </span>
        </div>
        <p class="mt-1.5 text-[11px] leading-relaxed" :class="statusTextClass">{{ statusMessage }}</p>
      </section>

      <div v-if="canShowExisting && canShowGenerator" class="grid grid-cols-2 gap-1 rounded-xl border border-border bg-muted/30 p-1">
        <button type="button" class="rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors" :class="activeTab === 'generate' ? 'bg-surface text-foreground shadow-sm' : 'text-muted-foreground'" @click="activeTab = 'generate'">
          生成 / 调整
        </button>
        <button type="button" class="rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors" :class="activeTab === 'existing' ? 'bg-surface text-foreground shadow-sm' : 'text-muted-foreground'" @click="openExisting">
          查看已有账单
        </button>
      </div>

      <section v-if="activeTab === 'existing' && canShowExisting" class="space-y-2.5">
        <div v-if="detailLoading" class="py-8 text-center text-[13px] text-muted-foreground">正在读取账单…</div>
        <div v-else-if="detailError" class="rounded-xl border border-rose-500/30 bg-rose-500/5 p-3 text-[13px] text-rose-600 dark:text-rose-300">
          <p>{{ detailError }}</p>
          <div class="mt-2 flex justify-end">
            <button type="button" class="btn-ghost !px-3 !py-1.5 text-[13px]" @click="retryExisting">重试</button>
          </div>
        </div>
        <BillDetail v-else-if="detailBill" :bill="detailBill" :items="detailItems" :payments="detailPayments" />
        <div v-else class="py-8 text-center text-[13px] text-muted-foreground">暂无账单详情</div>
      </section>

      <section v-else-if="canShowGenerator" class="space-y-2.5">
        <div v-if="!canGenerate" class="rounded-lg border border-amber-500/30 bg-amber-500/5 px-2.5 py-2 text-[11px] leading-relaxed text-amber-700 dark:text-amber-200">
          当前账号只有账单查看权限，可查看已有账单；生成账单需要账单操作权限。
        </div>

        <div class="grid grid-cols-2 gap-1 rounded-xl border border-border bg-muted/30 p-1">
          <button type="button" class="rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors" :class="mode === 'cycle' ? 'bg-surface text-foreground shadow-sm' : 'text-muted-foreground'" @click="switchMode('cycle')">
            按周期生成
          </button>
          <button type="button" class="rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors" :class="mode === 'custom' ? 'bg-surface text-foreground shadow-sm' : 'text-muted-foreground'" @click="switchMode('custom')">
            自定义时间段
          </button>
        </div>

        <div v-if="mode === 'cycle'" class="grid grid-cols-2 gap-2">
          <label class="block min-w-0">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">账期</span>
            <DateField v-model="period" type="month" :disabled="statusLoading" @change="onCyclePeriodChange" />
          </label>
          <label class="block min-w-0">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">计费方式</span>
            <select v-model="calculationMode" class="input-field text-base sm:text-sm" :disabled="statusLoading">
              <option value="auto">自动（默认）</option>
              <option value="daily_actual">按实际天数</option>
              <option value="daily_30">按固定 30 天</option>
              <option value="manual">手工金额</option>
            </select>
          </label>
        </div>

        <div v-else class="space-y-2">
          <div class="grid grid-cols-2 gap-2">
            <label class="block min-w-0">
              <span class="mb-1 block text-[11px] font-medium text-muted-foreground">起始日</span>
              <DateField v-model="coverageStart" type="date" :disabled="statusLoading" @change="onCustomStartChange" />
            </label>
            <label class="block min-w-0">
              <span class="mb-1 block text-[11px] font-medium text-muted-foreground">截止日</span>
              <DateField v-model="coverageEnd" type="date" :disabled="statusLoading" @change="onCustomEndChange" />
            </label>
          </div>
          <div class="grid grid-cols-2 gap-2">
            <label class="block min-w-0">
              <span class="mb-1 block text-[11px] font-medium text-muted-foreground">账期（取起始月）</span>
              <div class="input-field flex items-center text-base tabular-nums text-foreground sm:text-sm">{{ customPeriod || '—' }}</div>
            </label>
            <label class="block min-w-0">
              <span class="mb-1 block text-[11px] font-medium text-muted-foreground">计费方式</span>
              <select v-model="calculationMode" class="input-field text-base sm:text-sm" :disabled="statusLoading">
                <option value="auto">自动（默认）</option>
                <option value="daily_actual">按实际天数</option>
                <option value="daily_30">按固定 30 天</option>
                <option value="manual">手工金额</option>
              </select>
            </label>
          </div>
        </div>

        <p v-if="mode === 'cycle'" class="rounded-lg bg-muted/50 px-2.5 py-2 text-[11px] leading-relaxed text-muted-foreground">
          {{ cycleSummary || '正在读取租户周期与锚点…' }}
        </p>
        <p v-else class="text-[11px] leading-relaxed text-muted-foreground">
          自定义区间会按起止日期计费；账期取起始日所在月。同房同月只能有一张账单，若已存在请改选其他月份或区间。
        </p>

        <label v-if="calculationMode === 'manual'" class="block">
          <span class="mb-1 block text-[11px] font-medium text-muted-foreground">最终金额（元）</span>
          <input v-model.number="manualTotal" type="number" min="0" step="0.01" inputmode="decimal" class="input-field text-base sm:text-sm" placeholder="留空按当前费用项求和" />
        </label>

        <p v-if="error" class="rounded-lg border border-rose-500/30 bg-rose-500/5 px-2.5 py-2 text-[11px] leading-relaxed text-rose-600 dark:text-rose-300">{{ error }}</p>

        <div class="grid grid-cols-2 gap-2">
          <button type="button" class="btn-ghost !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="previewDisabled" @click="previewBillNow">
            {{ previewLoading ? '预览中…' : '预览账单' }}
          </button>
          <button type="button" class="btn-brand !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="generateDisabled" @click="generate">
            {{ generating ? '生成中…' : '生成账单' }}
          </button>
        </div>
        <p v-if="!preview && !previewLoading" class="text-center text-[11px] text-muted-foreground">请先预览确认金额，再生成账单。</p>

        <section v-if="preview" class="rounded-xl border border-brand-500/30 bg-brand-500/[0.04] p-2.5 sm:p-3">
          <div class="flex items-center justify-between gap-2">
            <p class="text-[13px] font-semibold text-foreground">预览账单</p>
            <span class="badge !px-1.5 !py-0.5 text-[11px] bg-brand-500/10 text-brand-600 dark:text-brand-300">未生成</span>
          </div>
          <div class="mt-2 grid grid-cols-2 gap-x-3 gap-y-1 text-[11px]">
            <div class="flex justify-between gap-2"><span class="text-muted-foreground">账期</span><span class="tabular-nums text-foreground">{{ preview.bill.period }}</span></div>
            <div class="flex justify-between gap-2"><span class="text-muted-foreground">应缴</span><span class="font-semibold tabular-nums text-foreground">{{ fmtMoney(payableOf(preview.bill)) }}</span></div>
            <div class="col-span-2 flex justify-between gap-2"><span class="shrink-0 text-muted-foreground">计费区间</span><span class="text-right tabular-nums text-foreground">{{ previewCoverage }}</span></div>
          </div>
          <div v-if="preview.items.length" class="mt-2 max-h-40 space-y-1 overflow-auto rounded-lg border border-border/70 bg-surface/60 p-1.5">
            <div v-for="item in preview.items" :key="item.key" class="flex items-start justify-between gap-2 text-[11px]">
              <div class="min-w-0">
                <p class="font-medium text-foreground">{{ item.name }}</p>
                <p v-if="item.detail" class="truncate text-muted-foreground" :title="item.detail">{{ item.detail }}</p>
              </div>
              <span class="shrink-0 tabular-nums text-foreground">{{ fmtMoney(item.amount) }}</span>
            </div>
          </div>
        </section>
      </section>
    </div>
  </Modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  createBill, fmtMoney, getBillDetail, getFirstBillStatus, payableOf, previewBill,
  type Bill, type BillItemDetail, type BillPreview, type CalculationMode, type FirstBillStatus, type Tenant,
} from '../api/rental'
import { coveredPeriodText, cycleLabel } from '../utils/cycle'
import { toast } from '../utils/toast'
import BillDetail from './BillDetail.vue'
import DateField from './DateField.vue'
import Modal from './Modal.vue'

interface ApiEnvelope<T> { code: number; message: string; data: T }
interface BillDetailPayload {
  bill: Bill
  items: BillItemDetail[]
  payments: { id: number; paid_at: string; amount: number; note: string; items: { key: string; name: string; amount: number }[] }[]
}

const props = withDefaults(defineProps<{ modelValue: boolean; tenant: Tenant | null; canGenerate?: boolean }>(), {
  canGenerate: true,
})
const emit = defineEmits<{ 'update:modelValue': [value: boolean]; generated: [bill: Bill] }>()
const show = computed({ get: () => props.modelValue, set: (value: boolean) => emit('update:modelValue', value) })

const statusLoading = ref(false)
const detailLoading = ref(false)
const previewLoading = ref(false)
const generating = ref(false)
const error = ref('')
const detailError = ref('')
const billStatus = ref<FirstBillStatus | null>(null)
const detailBill = ref<Bill | null>(null)
const detailItems = ref<BillItemDetail[]>([])
const detailPayments = ref<BillDetailPayload['payments']>([])
const preview = ref<BillPreview | null>(null)
const activeTab = ref<'generate' | 'existing'>('generate')
const mode = ref<'cycle' | 'custom'>('cycle')
const period = ref('')
const coverageStart = ref('')
const coverageEnd = ref('')
const calculationMode = ref<CalculationMode>('auto')
const manualTotal = ref<number | null>(null)
let statusSeq = 0
let detailSeq = 0
let loadedDetailId = 0

const roomLabel = computed(() => props.tenant?.room_label || props.tenant?.room_no || '—')
const canShowExisting = computed(() => !!billStatus.value?.bill)
const canShowGenerator = computed(() => !!billStatus.value && billStatus.value.status !== 'generated')
const customPeriod = computed(() => /^\d{4}-\d{2}/.test(coverageStart.value) ? coverageStart.value.slice(0, 7) : '')
const effectivePeriod = computed(() => mode.value === 'cycle' ? period.value : customPeriod.value)

const statusLabel = computed(() => {
  if (billStatus.value?.status === 'generated') return '已有首期账单'
  if (billStatus.value?.status === 'conflict') return '同房同月已有账单'
  return '首期账单未生成'
})
const statusBadgeClass = computed(() => {
  if (billStatus.value?.status === 'generated') return 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-300'
  if (billStatus.value?.status === 'conflict') return 'bg-rose-500/10 text-rose-600 dark:text-rose-300'
  return 'bg-amber-500/10 text-amber-700 dark:text-amber-200'
})
const statusTextClass = computed(() => {
  if (billStatus.value?.status === 'generated') return 'text-emerald-700 dark:text-emerald-300'
  if (billStatus.value?.status === 'conflict') return 'text-rose-600 dark:text-rose-300'
  return 'text-amber-700 dark:text-amber-200'
})
const statusMessage = computed(() => {
  if (!billStatus.value) return ''
  if (billStatus.value.status === 'generated') return '首期账单已存在，可直接查看费用明细与收款记录。'
  if (billStatus.value.status === 'conflict') return billStatus.value.message || '该房同月已有其他租户账单，请修改账期或自定义时间段后重试。'
  return '首期账单尚未生成。请选择周期或自定义时间段，预览确认后生成。'
})

const cycleSummary = computed(() => {
  const suggestion = billStatus.value?.suggested
  if (!suggestion) return ''
  const anchor = suggestion.billing_anchor_day > 1 ? `锚点 ${suggestion.billing_anchor_day} 号` : '自然月'
  const cycleBilling = suggestion.cycle_billing ? ' · 整单按周期' : ''
  const range = coveredPeriodText(suggestion.period, suggestion.pay_cycle, suggestion.coverage_end, suggestion.coverage_start)
  return `${cycleLabel(suggestion.pay_cycle)} · ${anchor}${cycleBilling} · ${range}`
})

const previewCoverage = computed(() => {
  const bill = preview.value?.bill
  if (!bill) return '—'
  return coveredPeriodText(bill.period, bill.pay_cycle, bill.coverage_end, bill.coverage_start)
})

const previewDisabled = computed(() => {
  if (!props.tenant || statusLoading.value || previewLoading.value || generating.value) return true
  if (!isValidPeriod(effectivePeriod.value)) return true
  if (mode.value === 'cycle') return billStatus.value?.suggested.period !== period.value
  return !coverageStart.value || !coverageEnd.value || coverageEnd.value < coverageStart.value || customPeriod.value !== effectivePeriod.value
})
const generateDisabled = computed(() => previewDisabled.value || !props.canGenerate || !preview.value)

watch([mode, period, coverageStart, coverageEnd, calculationMode, manualTotal], () => {
  preview.value = null
  error.value = ''
})

watch(() => [props.modelValue, props.tenant?.id] as const, ([open, id]) => {
  if (!open) {
    statusSeq++
    detailSeq++
    return
  }
  if (!id) return
  billStatus.value = null
  detailBill.value = null
  detailItems.value = []
  detailPayments.value = []
  preview.value = null
  activeTab.value = 'generate'
  mode.value = 'cycle'
  period.value = ''
  coverageStart.value = ''
  coverageEnd.value = ''
  calculationMode.value = 'auto'
  manualTotal.value = null
  loadedDetailId = 0
  void loadStatus()
}, { immediate: true })

function isValidPeriod(value: string): boolean {
  return /^\d{4}-(0[1-9]|1[0-2])$/.test(value)
}

function startDate(value: string): string {
  return /^\d{4}-\d{2}$/.test(value) ? `${value}-01` : value
}

function endDate(value: string): string {
  const month = /^(\d{4})-(\d{2})$/.exec(value)
  if (!month) return value
  const year = Number(month[1])
  const monthIndex = Number(month[2])
  const day = new Date(Date.UTC(year, monthIndex, 0)).getUTCDate()
  return `${value}-${String(day).padStart(2, '0')}`
}

function applySuggestion() {
  const suggestion = billStatus.value?.suggested
  if (!suggestion) return
  period.value = suggestion.period
  coverageStart.value = startDate(suggestion.coverage_start)
  coverageEnd.value = endDate(suggestion.coverage_end)
  calculationMode.value = suggestion.calculation_mode || 'auto'
  manualTotal.value = null
}

async function loadStatus(requestedPeriod?: string, useSuggestion = true) {
  const tenant = props.tenant
  if (!tenant) return
  const seq = ++statusSeq
  statusLoading.value = true
  error.value = ''
  try {
    const response = await getFirstBillStatus(tenant.id, requestedPeriod || undefined)
    if (seq !== statusSeq) return
    const envelope = response.data as ApiEnvelope<FirstBillStatus>
    if (envelope.code !== 0 || !envelope.data) {
      error.value = envelope.message || '读取首期账单状态失败'
      return
    }
    billStatus.value = envelope.data
    if (useSuggestion) applySuggestion()
    activeTab.value = envelope.data.status === 'generated' ? 'existing' : 'generate'
    if (envelope.data.bill) {
      void loadExistingBill(envelope.data.bill.id)
    } else {
      detailBill.value = null
      detailItems.value = []
      detailPayments.value = []
      loadedDetailId = 0
    }
  } catch (err: any) {
    if (seq !== statusSeq) return
    error.value = err.response?.data?.message || '读取首期账单状态失败，请重试'
  } finally {
    if (seq === statusSeq) statusLoading.value = false
  }
}

async function loadExistingBill(id: number) {
  if (!id || (loadedDetailId === id && detailBill.value)) return
  const seq = ++detailSeq
  detailLoading.value = true
  detailError.value = ''
  try {
    const response = await getBillDetail(id)
    if (seq !== detailSeq) return
    const envelope = response.data as ApiEnvelope<BillDetailPayload>
    if (envelope.code !== 0 || !envelope.data) {
      detailError.value = envelope.message || '读取账单详情失败'
      return
    }
    detailBill.value = envelope.data.bill
    detailItems.value = envelope.data.items || []
    detailPayments.value = envelope.data.payments || []
    loadedDetailId = id
  } catch (err: any) {
    if (seq !== detailSeq) return
    detailError.value = err.response?.data?.message || '读取账单详情失败，请重试'
  } finally {
    if (seq === detailSeq) detailLoading.value = false
  }
}

function openExisting() {
  activeTab.value = 'existing'
  const id = billStatus.value?.bill?.id
  if (id && !detailBill.value) void loadExistingBill(id)
}

function retryExisting() {
  activeTab.value = 'existing'
  const id = billStatus.value?.bill?.id
  if (id) void loadExistingBill(id)
}

function onCyclePeriodChange(value: string) {
  period.value = value
  if (!isValidPeriod(value)) {
    error.value = '账期格式应为 YYYY-MM'
    return
  }
  mode.value = 'cycle'
  void loadStatus(value, true)
}

function onCustomStartChange(value: string) {
  coverageStart.value = value
  const nextPeriod = value.slice(0, 7)
  if (!isValidPeriod(nextPeriod)) {
    error.value = '请选择有效的起始日期'
    return
  }
  period.value = nextPeriod
  mode.value = 'custom'
  if (coverageEnd.value && coverageEnd.value < value) {
    error.value = '截止日不能早于起始日'
    return
  }
  void loadStatus(nextPeriod, false)
}

function onCustomEndChange(value: string) {
  coverageEnd.value = value
  if (coverageStart.value && value < coverageStart.value) {
    error.value = '截止日不能早于起始日'
    return
  }
  error.value = ''
}

function switchMode(next: 'cycle' | 'custom') {
  if (mode.value === next) return
  mode.value = next
  error.value = ''
  if (next === 'cycle') {
    void loadStatus(period.value || undefined, true)
    return
  }
  const suggestion = billStatus.value?.suggested
  if (suggestion) {
    if (!coverageStart.value) coverageStart.value = startDate(suggestion.coverage_start)
    if (!coverageEnd.value) coverageEnd.value = endDate(suggestion.coverage_end)
    period.value = coverageStart.value.slice(0, 7) || suggestion.period
  }
}

function requestOptions(): { coverage_start: string; coverage_end: string; calculation_mode: CalculationMode; total_amount?: number } {
  const suggestion = mode.value === 'cycle' ? billStatus.value?.suggested : null
  const options: { coverage_start: string; coverage_end: string; calculation_mode: CalculationMode; total_amount?: number } = {
    coverage_start: mode.value === 'cycle' ? (suggestion?.coverage_start || '') : coverageStart.value,
    coverage_end: mode.value === 'cycle' ? (suggestion?.coverage_end || '') : coverageEnd.value,
    calculation_mode: calculationMode.value,
  }
  if (calculationMode.value === 'manual' && manualTotal.value !== null && Number.isFinite(manualTotal.value)) {
    options.total_amount = Math.max(0, Number(manualTotal.value))
  }
  return options
}

function validateForm(): string {
  if (!props.tenant) return '租户信息不存在'
  if (!isValidPeriod(effectivePeriod.value)) return '请选择有效账期'
  if (mode.value === 'cycle') {
    if (!billStatus.value?.suggested || billStatus.value.suggested.period !== period.value) return '租户周期信息尚未加载，请稍后重试'
  } else {
    if (!coverageStart.value || !coverageEnd.value) return '请选择完整的起始日和截止日'
    if (coverageEnd.value < coverageStart.value) return '截止日不能早于起始日'
    if (customPeriod.value !== effectivePeriod.value) return '账期必须与起始日所在月一致'
  }
  if (calculationMode.value === 'manual' && manualTotal.value !== null && (!Number.isFinite(manualTotal.value) || manualTotal.value < 0)) return '请填写有效的手工金额'
  return ''
}

async function previewBillNow() {
  const tenant = props.tenant
  if (!tenant) return
  const validation = validateForm()
  if (validation) {
    error.value = validation
    return
  }
  previewLoading.value = true
  error.value = ''
  try {
    const response = await previewBill(tenant.room_id, effectivePeriod.value, requestOptions())
    const envelope = response.data as ApiEnvelope<BillPreview>
    if (envelope.code !== 0 || !envelope.data) {
      error.value = envelope.message || '账单预览失败'
      return
    }
    if (envelope.data.exists) {
      preview.value = null
      error.value = `${effectivePeriod.value} 已有账单，不能重复生成。请修改账期或自定义时间段后重试。`
      if (envelope.data.bill?.id) void loadExistingBill(envelope.data.bill.id)
      void loadStatus(effectivePeriod.value, false)
      return
    }
    preview.value = envelope.data
  } catch (err: any) {
    error.value = err.response?.data?.message || '账单预览失败，请重试'
  } finally {
    previewLoading.value = false
  }
}

async function generate() {
  const tenant = props.tenant
  if (!tenant || !props.canGenerate) return
  const validation = validateForm()
  if (validation) {
    error.value = validation
    return
  }
  if (!preview.value) {
    error.value = '请先预览确认账单金额'
    return
  }
  generating.value = true
  error.value = ''
  try {
    const response = await createBill(tenant.room_id, effectivePeriod.value, requestOptions())
    const envelope = response.data as ApiEnvelope<Bill>
    if (envelope.code !== 0 || !envelope.data) {
      const message = envelope.message || '生成账单失败'
      error.value = /已存在|重叠/.test(message) ? `${message}。请修改账期或自定义时间段后重试。` : message
      if (/已存在|重叠/.test(message)) void loadStatus(effectivePeriod.value, false)
      return
    }
    toast('首期账单已生成')
    emit('generated', envelope.data)
    await loadStatus(effectivePeriod.value, true)
  } catch (err: any) {
    const message = err.response?.data?.message || '生成账单失败，请重试'
    error.value = /已存在|重叠/.test(message) ? `${message}。请修改账期或自定义时间段后重试。` : message
    if (/已存在|重叠/.test(message)) void loadStatus(effectivePeriod.value, false)
  } finally {
    generating.value = false
  }
}
</script>
