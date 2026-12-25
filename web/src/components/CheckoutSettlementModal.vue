<template>
  <Modal v-model="show" title="退租结算" wide :closable="!submitting">
    <div v-if="loading" class="py-10 text-center text-sm text-muted-foreground">正在读取末表、账单与押金线索…</div>
    <div v-else-if="error && !preview" class="rounded-xl border border-rose-500/30 bg-rose-500/5 p-3 text-sm text-rose-600 dark:text-rose-300">
      {{ error }}
      <div class="mt-3 flex justify-end"><button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" @click="loadPreview(true)">重试</button></div>
    </div>

    <div v-else-if="preview?.confirmed && preview.settlement" class="space-y-3">
      <p class="rounded-lg bg-emerald-500/10 px-3 py-2 text-[11px] leading-5 text-emerald-700 dark:text-emerald-300">{{ preview.notice }}</p>
      <CheckoutSettlementReceipt :key="preview.settlement.id" :settlement="preview.settlement" :items="preview.items || []" />
      <div class="sticky bottom-0 -mx-2.5 flex justify-end border-t border-border bg-surface/95 px-2.5 py-2 sm:-mx-3 sm:px-3"><button type="button" class="btn-brand !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" @click="close">完成</button></div>
    </div>

    <form v-else-if="preview" class="space-y-3" novalidate @submit.prevent="confirmSettlement">
      <section class="rounded-xl border border-border bg-muted/30 p-2.5 sm:p-3">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="min-w-0">
            <p class="text-sm font-semibold text-foreground">{{ preview.tenant.name }} <span class="font-normal text-muted-foreground">· {{ preview.room.room_label || preview.room.room_no }}</span></p>
            <p class="mt-0.5 text-[11px] text-muted-foreground">确认后会在同一事务里生成结算单、办理退租并标记成员搬离。</p>
          </div>
          <div>
            <label class="mb-1 block text-[11px] font-medium text-muted-foreground">退租日期</label>
            <DateField v-model="form.move_out_date" type="date" :disabled="loading || submitting" @change="reloadPreview" />
          </div>
        </div>
      </section>

      <div v-if="preview.shared_room" class="rounded-xl border border-amber-500/40 bg-amber-500/10 p-2.5 text-[11px] leading-5 text-amber-800 dark:text-amber-200">
        <p class="font-semibold">同房有多名在租租户或已有新租户</p>
        <p class="mt-0.5">当前在租：{{ preview.active_tenants.map((t) => t.name).join("、") || "—" }}。账单按房间共享，请只填写本租户应承担的金额。</p>
        <label class="mt-1.5 flex items-center gap-2 font-medium">
          <input v-model="form.allow_multi_tenant" type="checkbox" class="h-4 w-4 accent-amber-600" />
          我已核对并确认这是本租户的结算金额
        </label>
      </div>

      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <div class="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <div class="min-w-0">
            <h3 class="text-[13px] font-semibold text-foreground sm:text-sm">末表读数</h3>
            <p class="text-[10px] text-muted-foreground">{{ readingMeta }}</p>
          </div>
          <button type="button" class="btn-ghost !px-2.5 !py-1.5 text-[11px] sm:!px-3 sm:!py-2 sm:text-xs" :disabled="!preview || loading || submitting" @click="recalculateMeterFees">
            按末表重算水电燃气
          </button>
        </div>
        <p class="mb-1.5 text-[10px] leading-4 text-muted-foreground">末表只保存到本次结算快照，不覆盖历史抄表；末表不得低于上期读数。</p>
        <div class="space-y-1.5">
          <div v-for="meter in meterRows" :key="meter.key" class="rounded-lg border border-border/70 bg-surface/70 p-2">
            <div class="mb-1 flex items-center justify-between gap-2">
              <span class="text-xs font-semibold text-foreground">{{ meter.label }}</span>
              <span v-if="meter.tou" class="rounded-md bg-brand-500/10 px-1.5 py-0.5 text-[10px] text-brand-600 dark:text-brand-300">峰谷分时</span>
            </div>
            <div class="grid grid-cols-2 gap-1.5 sm:grid-cols-4">
              <div>
                <span class="mb-0.5 block text-[10px] text-muted-foreground">上期读数</span>
                <span class="block text-xs text-foreground tabular-nums">{{ formatMeterNumber(meter.last, meterKind(meter.key)) }}{{ meterUnitSuffix(meter.unit) }}</span>
              </div>
              <label v-if="!meter.readonly" class="block">
                <span class="mb-0.5 block text-[10px] text-muted-foreground">末表读数</span>
                <input :value="meter.now" type="number" min="0" :step="meterInputStep(meterKind(meter.key))" class="input-field !px-2 !py-1.5 text-right tabular-nums" @input="updateFinalReading(meter.key, $event)" />
              </label>
              <div v-else>
                <span class="mb-0.5 block text-[10px] text-muted-foreground">末表读数（峰+谷）</span>
                <span class="block text-xs text-foreground tabular-nums">{{ formatMeterNumber(meter.now, meterKind(meter.key)) }}{{ meterUnitSuffix(meter.unit) }}</span>
              </div>
              <div>
                <span class="mb-0.5 block text-[10px] text-muted-foreground">用量</span>
                <span class="block text-xs text-foreground tabular-nums">{{ formatMeterNumber(meter.usage, meterKind(meter.key)) }}{{ meterUnitSuffix(meter.unit) }}</span>
              </div>
              <div>
                <span class="mb-0.5 block text-[10px] text-muted-foreground">单价</span>
                <span class="block text-xs text-foreground tabular-nums">{{ meter.price == null ? '—' : `${formatMoney(meter.price)} 元/${meter.priceUnit}` }}</span>
              </div>
            </div>
          </div>
        </div>
        <p v-if="readingError" class="mt-1.5 rounded-lg bg-rose-500/10 px-2.5 py-1.5 text-[11px] text-rose-600 dark:text-rose-300">{{ readingError }}</p>
        <p v-else-if="form.auto_calc_fees" class="mt-1.5 text-[10px] text-emerald-700 dark:text-emerald-300">已按末表重算，确认时服务端会按同一口径复核。</p>
      </section>

      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <div class="mb-1.5 flex items-center justify-between gap-2">
          <h3 class="text-[13px] font-semibold text-foreground sm:text-sm">未结账单</h3>
          <span class="text-[11px] text-muted-foreground">合计欠缴 ￥{{ formatMoney(preview.outstanding_total) }}</span>
        </div>
        <div v-if="preview.unsettled_bills.length" class="max-h-40 space-y-1.5 overflow-auto pr-0.5">
          <div v-for="bill in preview.unsettled_bills" :key="bill.id" class="rounded-lg border border-border/70 bg-surface/70 px-2.5 py-2">
            <div class="flex items-center justify-between gap-2 text-xs">
              <span class="font-medium text-foreground">{{ bill.period }} · {{ bill.tenant_name || "租户未命名" }}</span>
              <span class="shrink-0 font-semibold text-rose-600 dark:text-rose-300 tabular-nums">￥{{ formatMoney(bill.arrears) }}</span>
            </div>
            <div class="mt-0.5 text-[10px] text-muted-foreground">应付 ￥{{ formatMoney(bill.payable) }} · 已收 ￥{{ formatMoney(bill.paid_amount) }}<span v-if="bill.eligible_for_tenant"> · 可作本租户参考</span></div>
          </div>
        </div>
        <p v-else class="text-[11px] text-muted-foreground">没有退租日期前的未结账单。</p>
        <p class="mt-1.5 text-[10px] leading-4 text-muted-foreground">{{ preview.notice }}</p>
      </section>

      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <h3 class="mb-1.5 text-[13px] font-semibold text-foreground sm:text-sm">押金线索</h3>
        <div class="grid grid-cols-2 gap-2 text-[11px] sm:grid-cols-4">
          <div class="rounded-lg bg-muted/40 px-2 py-1.5"><span class="block text-muted-foreground">档案登记</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(preview.deposit.declared) }}</span></div>
          <div class="rounded-lg bg-muted/40 px-2 py-1.5"><span class="block text-muted-foreground">账单押金</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(preview.deposit.billed) }}</span></div>
          <div class="rounded-lg bg-muted/40 px-2 py-1.5"><span class="block text-muted-foreground">已分摊收款</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(preview.deposit.paid_allocated) }}</span></div>
          <div class="rounded-lg bg-muted/40 px-2 py-1.5"><span class="block text-muted-foreground">押金单照片</span><span class="font-semibold text-foreground tabular-nums">{{ preview.deposit.photo_count }} 张</span></div>
        </div>
        <p v-if="preview.deposit.items?.length" class="mt-1.5 text-[10px] leading-4 text-muted-foreground">
          押金明细：<span v-for="(item, index) in preview.deposit.items" :key="index"><span v-if="index">、</span>{{ item.name || "押金" }} ￥{{ formatMoney(item.amount) }}</span>
        </p>
      </section>

      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <h3 class="mb-2 text-[13px] font-semibold text-foreground sm:text-sm">确认结算金额</h3>
        <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-3">
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">实收押金（可退）</span><input v-model.number="form.deposit_received" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">水费</span><input v-model.number="form.water_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" @input="form.auto_calc_fees = false" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">电费</span><input v-model.number="form.electricity_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" @input="form.auto_calc_fees = false" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">燃气费</span><input v-model.number="form.gas_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" @input="form.auto_calc_fees = false" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">租金</span><input v-model.number="form.rent_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">违约金</span><input v-model.number="form.penalty_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">物业费</span><input v-model.number="form.property_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">维修费</span><input v-model.number="form.repair_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" /></label>
          <label class="block sm:col-span-2"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">抵扣额（其他已确认可减退项）</span><input v-model.number="form.offset_amount" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" /></label>
        </div>
        <p class="mt-1.5 text-[10px] leading-4 text-muted-foreground">应退 = 实收押金 + 抵扣额 − 水费 − 电费 − 燃气费 − 租金 − 违约金 − 物业费 − 维修费；小于 0 时记为应补。</p>
      </section>

      <section class="rounded-xl border border-border bg-muted/30 p-2.5 sm:p-3">
        <div class="grid grid-cols-2 gap-2 text-xs">
          <div class="flex justify-between gap-2"><span class="text-muted-foreground">费用合计</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(totals.charges) }}</span></div>
          <div class="flex justify-between gap-2"><span class="text-muted-foreground">押金+抵扣</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(totals.credits) }}</span></div>
          <div class="col-span-2 mt-1 grid grid-cols-2 gap-2 border-t border-border pt-2">
            <div class="rounded-lg bg-emerald-500/10 px-2.5 py-2"><span class="block text-[10px] text-emerald-700 dark:text-emerald-300">应退</span><span class="text-sm font-bold text-emerald-700 dark:text-emerald-300 tabular-nums">￥{{ formatMoney(totals.refund) }}</span></div>
            <div class="rounded-lg bg-rose-500/10 px-2.5 py-2"><span class="block text-[10px] text-rose-700 dark:text-rose-300">应补</span><span class="text-sm font-bold text-rose-700 dark:text-rose-300 tabular-nums">￥{{ formatMoney(totals.due) }}</span></div>
          </div>
        </div>
      </section>

      <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">结算备注（选填）</span><input v-model="form.note" class="input-field" maxlength="500" placeholder="如物品损坏、读数核对说明" /></label>
      <p v-if="error" class="rounded-lg bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-300">{{ error }}</p>

      <div class="sticky bottom-0 -mx-2.5 mt-3 flex gap-2 border-t border-border bg-surface/95 px-2.5 py-2 sm:-mx-3 sm:px-3">
        <button type="button" class="btn-ghost flex-1 !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="submitting" @click="close">取消</button>
        <button type="submit" class="btn-brand flex-1 !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="submitting || loading || !canConfirm">
          {{ submitting ? "确认中…" : "确认并办理退租" }}
        </button>
      </div>
    </form>
  </Modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import request from '../api/request'
import type { Tenant } from '../api/rental'
import { useLedgerStore } from '../stores/ledger'
import { toast } from '../utils/toast'
import { amountInputStep, formatMeterNumber, formatMoney, meterInputStep, meterUnitSuffix, type MeterKind } from '../utils/meterDisplay'
import DateField from './DateField.vue'
import Modal from './Modal.vue'
import CheckoutSettlementReceipt from './CheckoutSettlementReceipt.vue'

interface FinalReading {
  water: number
  elec: number
  gas: number
  elec_peak?: number | null
  elec_valley?: number | null
  water_last?: number | null
  elec_last?: number | null
  gas_last?: number | null
  elec_peak_last?: number | null
  elec_valley_last?: number | null
  water_usage?: number | null
  elec_usage?: number | null
  gas_usage?: number | null
  elec_peak_usage?: number | null
  elec_valley_usage?: number | null
  water_price?: number | null
  elec_price?: number | null
  gas_price?: number | null
  elec_peak_price?: number | null
  elec_valley_price?: number | null
  water_mode?: string
  elec_tou?: boolean
  source: string
  period: string
  read_at: string
  missing: boolean
}

type FinalReadingKey = 'water' | 'elec' | 'gas' | 'elec_peak' | 'elec_valley'

interface FinalReadingInput {
  water: number
  elec: number
  gas: number
  elec_peak: number | null
  elec_valley: number | null
}

interface MeterRow {
  key: FinalReadingKey
  label: string
  unit: string
  priceUnit: string
  last: number
  now: number
  usage: number
  price: number | null
  readonly?: boolean
  tou?: boolean
}

interface Settlement {
  id: number
  settlement_no: string
  tenant_name: string
  room_no: string
  room_label: string
  move_out_date: string
  confirmed_at: string
  charges_total: number
  credits_total: number
  refund_amount: number
  due_amount: number
  final_reading: FinalReading
  shared_room: boolean
  note: string
}

interface SettlementItem {
  fee_key: string
  name: string
  kind: string
  amount: number
  detail: string
}

interface Preview {
  confirmed: boolean
  tenant: { id: number; name: string; active: boolean }
  room: { id: number; room_no: string; room_label: string }
  move_out_date: string
  shared_room: boolean
  requires_shared_room_confirmation: boolean
  active_tenants: { id: number; name: string; active: boolean }[]
  final_reading: FinalReading
  unsettled_bills: { id: number; period: string; tenant_name: string; payable: number; paid_amount: number; arrears: number; eligible_for_tenant: boolean }[]
  outstanding_total: number
  deposit: { declared: number; billed: number; paid_allocated: number; photo_count: number; items: { name: string; amount: number }[] }
  suggested: { deposit_received: number; rent: number; water: number; electricity: number; gas: number }
  notice: string
  settlement?: Settlement
  items?: SettlementItem[]
}

interface ApiEnvelope<T> { code: number; message: string; data: T }

const props = defineProps<{ modelValue: boolean; tenant: Tenant | null }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean]; confirmed: [] }>()
const ledgerStore = useLedgerStore()
const show = computed({ get: () => props.modelValue, set: (value: boolean) => emit('update:modelValue', value) })

const loading = ref(false)
const submitting = ref(false)
let previewRequestId = 0
const error = ref('')
const readingError = ref('')
const preview = ref<Preview | null>(null)
const form = ref({
  move_out_date: '',
  final_reading: {
    water: 0,
    elec: 0,
    gas: 0,
    elec_peak: null as number | null,
    elec_valley: null as number | null,
  } as FinalReadingInput,
  auto_calc_fees: false,
  deposit_received: 0,
  water_fee: 0,
  electricity_fee: 0,
  gas_fee: 0,
  rent_fee: 0,
  penalty_fee: 0,
  property_fee: 0,
  repair_fee: 0,
  offset_amount: 0,
  allow_multi_tenant: false,
  note: '',
})

function today(): string {
  const now = new Date()
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`
}

function round2(value: number): number {
  return Math.round((Number(value) + Number.EPSILON) * 100) / 100
}

function numberValue(value: number | null | undefined): number {
  return Number(value || 0)
}

function meterKind(key: FinalReadingKey): MeterKind {
  return key === 'water' ? 'water' : key === 'gas' ? 'gas' : 'elec'
}

function readingUsage(last: number, now: number): number {
  return round2(Math.max(0, numberValue(now) - numberValue(last)))
}

function applyFinalReading(data: Preview) {
  const reading = data.final_reading
  const water = reading.missing ? numberValue(reading.water_last) : numberValue(reading.water)
  const elec = reading.missing ? numberValue(reading.elec_last) : numberValue(reading.elec)
  const gas = reading.missing ? numberValue(reading.gas_last) : numberValue(reading.gas)
  form.value.final_reading = {
    water,
    elec,
    gas,
    elec_peak: reading.elec_peak != null ? numberValue(reading.elec_peak) : null,
    elec_valley: reading.elec_valley != null ? numberValue(reading.elec_valley) : null,
  }
  form.value.auto_calc_fees = false
  readingError.value = ''
}

function ledgerParams(): { ledger_id?: number } {
  const id = ledgerStore.currentLedgerId
  return id ? { ledger_id: id } : {}
}

function applySuggestions(data: Preview, resetExtras = false) {
  form.value.move_out_date = data.move_out_date || props.tenant?.move_out_date || today()
  applyFinalReading(data)
  form.value.deposit_received = data.suggested?.deposit_received || 0
  form.value.water_fee = data.suggested?.water || 0
  form.value.electricity_fee = data.suggested?.electricity || 0
  form.value.gas_fee = data.suggested?.gas || 0
  form.value.rent_fee = data.suggested?.rent || 0
  if (resetExtras) {
    form.value.penalty_fee = 0
    form.value.property_fee = 0
    form.value.repair_fee = 0
    form.value.offset_amount = 0
    form.value.allow_multi_tenant = false
    form.value.note = ''
  }
}

async function loadPreview(initial = false) {
  const tenant = props.tenant
  if (!tenant) return
  const requestId = ++previewRequestId
  const requestedMoveOut = initial ? '' : form.value.move_out_date
  loading.value = true
  error.value = ''
  try {
    const response = await request.get<ApiEnvelope<Preview>>(`/api/rental/tenants/${tenant.id}/checkout-settlement/preview`, {
      params: { ...ledgerParams(), move_out_date: requestedMoveOut },
    })
    if (requestId !== previewRequestId) return
    if (response.data.code !== 0 || !response.data.data) {
      error.value = response.data.message || '读取结算预览失败'
      return
    }
    const data = response.data.data
    preview.value = data
    if (!data.confirmed) applySuggestions(data, initial)
  } catch (err: any) {
    if (requestId !== previewRequestId) return
    error.value = err.response?.data?.message || '读取结算预览失败，请重试'
  } finally {
    if (requestId === previewRequestId) loading.value = false
  }
}

async function reloadPreview() {
  if (!preview.value || preview.value.confirmed || submitting.value) return
  await loadPreview(false)
}

watch(() => [props.modelValue, props.tenant?.id] as const, ([open, id]) => {
  previewRequestId += 1
  if (open && id) {
    preview.value = null
    void loadPreview(true)
  } else {
    loading.value = false
  }
}, { immediate: true })

onBeforeUnmount(() => {
  previewRequestId += 1
})

const readingMeta = computed(() => {
  const reading = preview.value?.final_reading
  if (!reading || reading.missing) return '暂无末表记录'
  const source = reading.source === 'meter_record' ? '抄表台账' : reading.source === 'bill' ? '账单快照' : '手工记录'
  return [source, reading.period, reading.read_at].filter(Boolean).join(' · ')
})

const hasTOU = computed(() => {
  const reading = preview.value?.final_reading
  return !!reading && (!!reading.elec_tou || reading.elec_peak != null || reading.elec_valley != null)
})

const elecTotal = computed(() => {
  if (!hasTOU.value) return numberValue(form.value.final_reading.elec)
  return round2(numberValue(form.value.final_reading.elec_peak) + numberValue(form.value.final_reading.elec_valley))
})

const meterRows = computed<MeterRow[]>(() => {
  const reading = preview.value?.final_reading
  if (!reading) return []
  const rows: MeterRow[] = [
    {
      key: 'water', label: '水表', unit: '吨', priceUnit: reading.water_mode === 'monthly' ? '月' : '吨',
      last: numberValue(reading.water_last), now: numberValue(form.value.final_reading.water),
      usage: readingUsage(numberValue(reading.water_last), numberValue(form.value.final_reading.water)),
      price: reading.water_price == null ? null : numberValue(reading.water_price),
    },
    {
      key: 'elec', label: '电表', unit: '度', priceUnit: '度',
      last: numberValue(reading.elec_last), now: elecTotal.value,
      usage: readingUsage(numberValue(reading.elec_last), elecTotal.value),
      price: hasTOU.value ? null : (reading.elec_price == null ? null : numberValue(reading.elec_price)),
      readonly: hasTOU.value, tou: hasTOU.value,
    },
    {
      key: 'gas', label: '燃气表', unit: '方', priceUnit: '方',
      last: numberValue(reading.gas_last), now: numberValue(form.value.final_reading.gas),
      usage: readingUsage(numberValue(reading.gas_last), numberValue(form.value.final_reading.gas)),
      price: reading.gas_price == null ? null : numberValue(reading.gas_price),
    },
  ]
  if (hasTOU.value) {
    rows.push(
      {
        key: 'elec_peak', label: '电表（峰）', unit: '度', priceUnit: '度',
        last: numberValue(reading.elec_peak_last), now: numberValue(form.value.final_reading.elec_peak),
        usage: readingUsage(numberValue(reading.elec_peak_last), numberValue(form.value.final_reading.elec_peak)),
        price: reading.elec_peak_price == null ? null : numberValue(reading.elec_peak_price),
      },
      {
        key: 'elec_valley', label: '电表（谷）', unit: '度', priceUnit: '度',
        last: numberValue(reading.elec_valley_last), now: numberValue(form.value.final_reading.elec_valley),
        usage: readingUsage(numberValue(reading.elec_valley_last), numberValue(form.value.final_reading.elec_valley)),
        price: reading.elec_valley_price == null ? null : numberValue(reading.elec_valley_price),
      },
    )
  }
  return rows
})

function updateFinalReading(key: FinalReadingKey, event: Event) {
  const value = Number((event.target as HTMLInputElement).value)
  form.value.final_reading[key] = Number.isFinite(value) ? value : 0
  if (form.value.auto_calc_fees) applyMeterFeeCalculation(false)
  else readingError.value = ''
}

function validateReadings(): string {
  const reading = preview.value?.final_reading
  if (!reading) return '请先读取结算预览'
  const values: { name: string; value: number; last: number }[] = [
    { name: '水表末表', value: numberValue(form.value.final_reading.water), last: numberValue(reading.water_last) },
    { name: '电表末表', value: elecTotal.value, last: numberValue(reading.elec_last) },
    { name: '燃气末表', value: numberValue(form.value.final_reading.gas), last: numberValue(reading.gas_last) },
  ]
  if (hasTOU.value) {
    values.push(
      { name: '峰时末表', value: numberValue(form.value.final_reading.elec_peak), last: numberValue(reading.elec_peak_last) },
      { name: '谷时末表', value: numberValue(form.value.final_reading.elec_valley), last: numberValue(reading.elec_valley_last) },
    )
  }
  for (const item of values) {
    if (!Number.isFinite(item.value) || item.value < 0) return `${item.name}不能为负数或无效数字`
    if (item.value < item.last) return `${item.name}不能低于上期读数`
  }
  return ''
}

function recalculateMeterFees() {
  applyMeterFeeCalculation(true)
}

function applyMeterFeeCalculation(notify: boolean) {
  const reading = preview.value?.final_reading
  if (!reading) return
  const message = validateReadings()
  if (message) {
    readingError.value = message
    return
  }
  const waterUsage = readingUsage(numberValue(reading.water_last), numberValue(form.value.final_reading.water))
  const elecUsage = readingUsage(numberValue(reading.elec_last), elecTotal.value)
  const gasUsage = readingUsage(numberValue(reading.gas_last), numberValue(form.value.final_reading.gas))
  form.value.water_fee = reading.water_mode === 'monthly'
    ? round2(numberValue(reading.water_price))
    : round2(waterUsage * numberValue(reading.water_price))
  if (hasTOU.value) {
    const peakUsage = readingUsage(numberValue(reading.elec_peak_last), numberValue(form.value.final_reading.elec_peak))
    const valleyUsage = readingUsage(numberValue(reading.elec_valley_last), numberValue(form.value.final_reading.elec_valley))
    form.value.electricity_fee = round2(peakUsage * numberValue(reading.elec_peak_price) + valleyUsage * numberValue(reading.elec_valley_price))
  } else {
    form.value.electricity_fee = round2(elecUsage * numberValue(reading.elec_price))
  }
  form.value.gas_fee = round2(gasUsage * numberValue(reading.gas_price))
  form.value.auto_calc_fees = true
  readingError.value = ''
  if (notify) toast('已按末表重算水电燃气')
}

// v-model.number 在输入框被清空时留下的是空字符串 ''，不是 0：直接 `+` 会变成
// 字符串拼接（35 + '' + 0 + 150 + 0 + 0 = "35015000" → 界面显示 3501.5 万）。
// 求和前逐项按数字兜底，空值按 0。
const amountOf = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0)

const totals = computed(() => {
  const f = form.value
  const charges = round2(amountOf(f.water_fee) + amountOf(f.electricity_fee) + amountOf(f.gas_fee) + amountOf(f.rent_fee) + amountOf(f.penalty_fee) + amountOf(f.property_fee) + amountOf(f.repair_fee))
  const credits = round2(amountOf(f.deposit_received) + amountOf(f.offset_amount))
  return { charges, credits, refund: round2(Math.max(0, credits - charges)), due: round2(Math.max(0, charges - credits)) }
})

const canConfirm = computed(() => !!preview.value && !preview.value.confirmed && !loading.value && !submitting.value &&
  preview.value.move_out_date === form.value.move_out_date &&
  (!preview.value.shared_room || form.value.allow_multi_tenant))

async function confirmSettlement() {
  const tenant = props.tenant
  if (!tenant || submitting.value || loading.value || !canConfirm.value) return
  submitting.value = true
  error.value = ''
  readingError.value = ''
  try {
    const readingMessage = validateReadings()
    if (readingMessage) {
      readingError.value = readingMessage
      return
    }
    // 空输入是 ''：提交前按 0 归一，避免后端 float64 绑定失败（「参数错误」）。
    for (const key of ['deposit_received', 'water_fee', 'electricity_fee', 'gas_fee', 'rent_fee', 'penalty_fee', 'property_fee', 'repair_fee', 'offset_amount'] as const) {
      form.value[key] = amountOf(form.value[key])
    }
    const response = await request.post<ApiEnvelope<Preview>>(`/api/rental/tenants/${tenant.id}/checkout-settlement/confirm`, {
      ...form.value,
      final_reading: {
        water: numberValue(form.value.final_reading.water),
        elec: elecTotal.value,
        gas: numberValue(form.value.final_reading.gas),
        elec_peak: hasTOU.value ? numberValue(form.value.final_reading.elec_peak) : null,
        elec_valley: hasTOU.value ? numberValue(form.value.final_reading.elec_valley) : null,
      },
    }, { params: ledgerParams() })
    if (response.data.code !== 0 || !response.data.data) {
      error.value = response.data.message || '确认结算失败'
      return
    }
    preview.value = response.data.data
    toast('退租结算单已确认')
    emit('confirmed')
  } catch (err: any) {
    error.value = err.response?.data?.message || '确认结算失败，请重试'
  } finally {
    submitting.value = false
  }
}

function close() {
  if (!submitting.value) show.value = false
}
</script>
