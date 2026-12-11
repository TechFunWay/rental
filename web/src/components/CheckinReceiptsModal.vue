<template>
  <Modal v-model="show" title="入住单据" wide>
    <div v-if="loading" class="py-10 text-center text-sm text-muted-foreground">正在读取入住单据…</div>
    <div v-else-if="error && !data" class="rounded-xl border border-rose-500/30 bg-rose-500/5 p-3 text-sm text-rose-600 dark:text-rose-300">
      {{ error }}
      <div class="mt-3 flex justify-end"><button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" @click="load">重试</button></div>
    </div>

    <div v-else-if="data" class="space-y-3">
      <section class="rounded-xl border border-border bg-muted/30 p-2.5 sm:p-3">
        <div class="flex flex-wrap items-start justify-between gap-2">
          <div class="min-w-0">
            <p class="text-sm font-semibold text-foreground">{{ data.tenant.name }} <span class="font-normal text-muted-foreground">· {{ data.room.room_label || data.room.room_no }}</span></p>
            <p class="mt-0.5 text-[11px] text-muted-foreground">入住 {{ data.tenant.move_in_date || '—' }} · 到期 {{ data.tenant.lease_end_date || '—' }}</p>
          </div>
          <span class="badge bg-brand-500/10 text-brand-600 dark:text-brand-300">{{ data.ledger.name || '当前台账' }}</span>
        </div>
      </section>

      <div class="grid grid-cols-2 gap-1 rounded-xl border border-border bg-muted/30 p-1">
        <button type="button" class="rounded-lg px-3 py-2 text-[13px] font-medium transition-colors" :class="activeTab === 'deposit' ? 'bg-surface text-foreground shadow-sm' : 'text-muted-foreground'" @click="activeTab = 'deposit'">押金单</button>
        <button type="button" class="rounded-lg px-3 py-2 text-[13px] font-medium transition-colors" :class="activeTab === 'checkin' ? 'bg-surface text-foreground shadow-sm' : 'text-muted-foreground'" @click="activeTab = 'checkin'">入住收据</button>
      </div>

      <section class="grid grid-cols-1 gap-2.5 rounded-xl border border-border p-2.5 sm:grid-cols-2 sm:p-3">
        <label class="block">
          <span class="mb-1 block text-[11px] font-medium text-muted-foreground">单据日期</span>
          <DateField v-model="receiptDate" type="date" />
        </label>
        <template v-if="activeTab === 'checkin'">
          <label class="block">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">实收金额（手填）</span>
            <input :value="receivedAmount ?? ''" type="number" min="0" step="0.01" inputmode="decimal" class="input-field" placeholder="未填写" @input="onAmountInput" />
          </label>
          <label class="block sm:col-span-2">
            <span class="mb-1 block text-[11px] font-medium text-muted-foreground">收款方式（手填）</span>
            <input v-model="paymentMethod" class="input-field" maxlength="40" placeholder="现金 / 微信 / 支付宝 / 银行转账" />
          </label>
          <p class="text-[10px] leading-4 text-muted-foreground sm:col-span-2">实收金额不会写回账单，也不会自动认定已付款；仅用于打印或分享凭证。</p>
        </template>
      </section>

      <p v-if="!data.first_bill" class="rounded-lg bg-amber-500/10 px-3 py-2 text-[11px] leading-5 text-amber-700 dark:text-amber-200">该租户暂无首期账单。押金单仍可打印；入住收据的费用明细会留空。</p>

      <DepositReceipt v-if="activeTab === 'deposit'" :tenant="data.tenant" :room="data.room" :property="data.property" :date="receiptDate" />
      <CheckinReceipt v-else :data="data" :received-amount="receivedAmount" :payment-method="paymentMethod" :date="receiptDate" />

      <div class="sticky bottom-0 -mx-2.5 flex justify-end border-t border-border bg-surface/95 px-2.5 py-2 sm:-mx-3 sm:px-3">
        <button type="button" class="btn-brand !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" @click="close">完成</button>
      </div>
    </div>
  </Modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { getCheckinReceipt, type CheckinReceiptPayload, type Tenant } from '../api/rental'
import DateField from './DateField.vue'
import Modal from './Modal.vue'
import DepositReceipt from './DepositReceipt.vue'
import CheckinReceipt from './CheckinReceipt.vue'

interface ApiEnvelope<T> { code: number; message: string; data: T }

const props = defineProps<{ modelValue: boolean; tenant: Tenant | null }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()
const show = computed({ get: () => props.modelValue, set: (value: boolean) => emit('update:modelValue', value) })

const loading = ref(false)
const error = ref('')
const data = ref<CheckinReceiptPayload | null>(null)
const activeTab = ref<'deposit' | 'checkin'>('deposit')
const receiptDate = ref('')
const receivedAmount = ref<number | null>(null)
const paymentMethod = ref('')

function today(): string {
  const now = new Date()
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`
}

function onAmountInput(event: Event) {
  const raw = (event.target as HTMLInputElement).value
  if (raw === '') {
    receivedAmount.value = null
    return
  }
  const value = Number(raw)
  receivedAmount.value = Number.isFinite(value) && value >= 0 ? value : null
}

async function load() {
  const tenant = props.tenant
  if (!tenant) return
  loading.value = true
  error.value = ''
  try {
    const response = await getCheckinReceipt(tenant.id)
    const envelope = response.data as ApiEnvelope<CheckinReceiptPayload>
    if (envelope.code !== 0 || !envelope.data) {
      error.value = envelope.message || '读取入住单据失败'
      return
    }
    data.value = envelope.data
    activeTab.value = 'deposit'
    receiptDate.value = today()
    receivedAmount.value = null
    paymentMethod.value = ''
  } catch (err: any) {
    error.value = err.response?.data?.message || '读取入住单据失败，请重试'
  } finally {
    loading.value = false
  }
}

watch(() => [props.modelValue, props.tenant?.id] as const, ([open, id]) => {
  if (open && id) {
    data.value = null
    void load()
  }
}, { immediate: true })

function close() {
  show.value = false
}
</script>
