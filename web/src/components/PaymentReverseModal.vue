<template>
  <Modal :model-value="modelValue" title="撤回收款" @update:model-value="onModelUpdate">
    <form v-if="payment" class="space-y-3" novalidate @submit.prevent="submit">
      <div class="rounded-xl bg-muted p-3 space-y-1.5 text-sm">
        <div class="flex justify-between gap-3">
          <span class="text-muted-foreground">房号 / 租户</span>
          <span class="font-semibold text-foreground truncate">{{ payment.room_no || '—' }} · {{ payment.tenant_name || '—' }}</span>
        </div>
        <div class="flex justify-between gap-3">
          <span class="text-muted-foreground">账期</span>
          <span class="tabular-nums text-foreground">{{ payment.period || '—' }}</span>
        </div>
        <div class="flex justify-between gap-3">
          <span class="text-muted-foreground">收款时间</span>
          <span class="tabular-nums text-foreground">{{ paymentTime }}</span>
        </div>
        <div class="flex justify-between gap-3">
          <span class="text-muted-foreground">收款金额</span>
          <span class="font-bold tabular-nums text-foreground">{{ fmtMoney(payment.amount) }} 元</span>
        </div>
        <div v-if="payment.payee" class="flex justify-between gap-3">
          <span class="text-muted-foreground">收款人</span>
          <span class="text-foreground">{{ payment.payee }}</span>
        </div>
      </div>

      <div class="rounded-xl border border-amber-500/30 bg-amber-500/10 p-2.5 text-[11px] leading-relaxed text-amber-800 dark:text-amber-200">
        确认撤回后，账单一并回到这笔收款登记前的状态：已收、欠缴、缴费状态、项目分摊和后续账单的上期结转都会重算。
        原收款流水不会删除，会标记「已撤回」并保留撤回时间、理由和操作人。
      </div>

      <div>
        <label for="payment-reverse-reason" class="text-xs font-semibold text-muted-foreground block mb-1.5">撤回理由 *</label>
        <textarea
          id="payment-reverse-reason"
          v-model="reason"
          class="input-field min-h-[72px] text-base sm:text-sm"
          rows="3"
          maxlength="200"
          placeholder="例如：点错账单 / 重复登记 / 金额录错"
          :disabled="reversing"
        />
        <div class="mt-1 flex flex-wrap items-center gap-1.5">
          <button v-for="hint in reasonHints" :key="hint" type="button" class="badge !px-2 !py-1 text-[11px] bg-muted text-muted-foreground hover:text-foreground" :disabled="reversing" @click="reason = hint">{{ hint }}</button>
          <span class="ml-auto text-[10px] text-muted-foreground tabular-nums">{{ reason.length }}/200</span>
        </div>
      </div>

      <p v-if="error" class="text-sm text-destructive" role="alert">{{ error }}</p>
      <div class="flex gap-3 pt-1">
        <button type="button" class="btn-ghost flex-1" :disabled="reversing" @click="close">取消</button>
        <button type="submit" class="flex-1 rounded-lg px-4 py-2.5 text-sm font-medium text-white bg-destructive hover:brightness-110 disabled:opacity-50" :disabled="reversing">
          {{ reversing ? '撤回中…' : '确认撤回' }}
        </button>
      </div>
    </form>
  </Modal>
</template>

<script setup lang="ts">
import { formatDateTime } from '../utils/datetime'
import { computed, ref, watch } from 'vue'
import Modal from './Modal.vue'
import { fmtMoney, reversePayment } from '../api/rental'
import { toast } from '../utils/toast'

export interface ReversePaymentTarget {
  id: number
  amount: number
  paid_at: string
  payee?: string
  room_no?: string
  tenant_name?: string
  period?: string
}

const props = defineProps<{
  modelValue: boolean
  payment: ReversePaymentTarget | null
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  done: []
}>()

const reasonHints = ['点错账单', '重复登记', '金额录错']
const reason = ref('')
const error = ref('')
const reversing = ref(false)
let requestId = ''

function newRequestId(): string {
  return 'rv-' + Date.now() + '-' + Math.random().toString(36).slice(2, 10)
}

const paymentTime = computed(() => formatDateTime(props.payment?.paid_at, ''))

watch(() => props.modelValue, (open) => {
  if (open) {
    reason.value = ''
    error.value = ''
    reversing.value = false
    requestId = newRequestId()
  }
})

watch(() => props.payment?.id, () => {
  if (props.modelValue) {
    reason.value = ''
    error.value = ''
    requestId = newRequestId()
  }
})

watch(reason, () => {
  if (error.value) error.value = ''
})

function requestErrorMessage(caught: unknown, fallback: string): string {
  const message = (caught as { response?: { data?: { message?: string } } })?.response?.data?.message
  return message || fallback
}

async function submit() {
  const payment = props.payment
  if (!payment || reversing.value) return
  const text = reason.value.trim()
  if (!text) {
    error.value = '请填写撤回理由'
    return
  }
  if (text.length > 200) {
    error.value = '撤回理由不能超过 200 个字'
    return
  }
  reversing.value = true
  error.value = ''
  try {
    const res = await reversePayment(payment.id, text, requestId)
    if (res.data?.code === 0) {
      toast('已撤回收款，账单已回到收款前状态')
      emit('update:modelValue', false)
      emit('done')
    } else {
      error.value = res.data?.message || '撤回失败'
    }
  } catch (caught) {
    error.value = requestErrorMessage(caught, '撤回失败，请重试')
  } finally {
    reversing.value = false
  }
}

function close() {
  if (reversing.value) return
  emit('update:modelValue', false)
}

function onModelUpdate(value: boolean) {
  if (!value && reversing.value) return
  emit('update:modelValue', value)
}
</script>
