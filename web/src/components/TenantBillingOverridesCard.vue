<template>
  <div class="rounded-xl border border-border p-3.5 space-y-3">
    <div>
      <p class="text-xs font-semibold text-muted-foreground">租金与单价覆盖（按租户）</p>
      <p class="text-[11px] text-muted-foreground mt-1">不勾选时继承房源默认；电价、燃气和峰谷价未指定房源价时继承台账/系统有效价。勾选后可填 0，表示本租户明确免费；水费金额 0 仍跟随全局，历史账单仍按开票快照计算。</p>
    </div>
    <div class="grid grid-cols-2 sm:grid-cols-3 gap-2.5">
      <div v-for="field in fields" :key="field.key" class="rounded-lg border border-border/70 p-2.5">
        <label class="flex items-center gap-1.5 text-[11px] font-medium text-foreground cursor-pointer select-none">
          <input type="checkbox" class="h-3.5 w-3.5 accent-brand-500" :checked="isEnabled(field.key)" @change="toggle(field.key, ($event.target as HTMLInputElement).checked)" />
          自定义{{ field.label }}
        </label>
        <div class="mt-1.5 flex items-center gap-1">
          <input
            :value="displayValue(field.key)"
            type="number" min="0" :step="amountInputStep()"
            :disabled="!isEnabled(field.key)"
            class="input-field !py-1.5 !px-2 text-right tabular-nums disabled:bg-muted/60 disabled:text-muted-foreground"
            @input="setValue(field.key, ($event.target as HTMLInputElement).value)"
          />
          <span class="text-[10px] text-muted-foreground shrink-0">{{ field.unit }}</span>
        </div>
        <p class="text-[10px] text-muted-foreground mt-1 truncate" :title="inheritText(field.key)">
          {{ isEnabled(field.key) ? '本租户覆盖' : inheritText(field.key) }}
        </p>
      </div>
      <div class="rounded-lg border border-border/70 p-2.5">
        <label class="flex items-center gap-1.5 text-[11px] font-medium text-foreground cursor-pointer select-none">
          <input type="checkbox" class="h-3.5 w-3.5 accent-brand-500" :checked="waterEnabled" @change="toggleWater(($event.target as HTMLInputElement).checked)" />
          自定义水费
        </label>
        <div class="mt-1.5 flex items-center gap-1">
          <input
            :value="waterDisplayAmount"
            type="number" min="0" :step="amountInputStep()"
            :disabled="!waterEnabled"
            aria-label="水费自定义金额"
            class="input-field !py-1.5 !px-2 min-w-0 flex-1 text-right tabular-nums disabled:bg-muted/60 disabled:text-muted-foreground"
            @input="setWaterAmount(($event.target as HTMLInputElement).value)"
          />
          <span class="text-[10px] text-muted-foreground shrink-0">{{ waterEffectiveMode === 'monthly' ? '元/月' : '元/吨' }}</span>
        </div>
        <p class="text-[10px] text-muted-foreground mt-1 truncate" :title="waterEnabled ? waterHint : waterInheritText">
          {{ waterEnabled ? waterHint : waterInheritText }}
        </p>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { RoomView, Tenant } from '../api/rental'
import type { BillingDefaults, WaterMode } from '../utils/billing'
import { amountInputStep, formatMoney } from '../utils/meterDisplay'

type OverrideKey = 'rent_override' | 'sanitation_fee_override' | 'management_fee_override' | 'elec_price_override' | 'gas_price_override' | 'elec_peak_price_override' | 'elec_valley_price_override'

const props = withDefaults(defineProps<{ modelValue?: Partial<Tenant>; room?: RoomView | null; billingDefaults: BillingDefaults }>(), {
  modelValue: () => ({}),
  room: null,
})
const emit = defineEmits<{ 'update:modelValue': [value: Partial<Tenant>] }>()

const fields: { key: OverrideKey; label: string; unit: string; fallback: (room: RoomView | null, defaults: BillingDefaults) => number }[] = [
  { key: 'rent_override', label: '房租', unit: '元/月', fallback: (r) => r?.default_rent ?? 0 },
  { key: 'sanitation_fee_override', label: '卫生费', unit: '元/月', fallback: (r) => r?.default_sanitation_fee ?? 0 },
  { key: 'management_fee_override', label: '管理费', unit: '元/月', fallback: (r) => r?.default_management_fee ?? 0 },
  { key: 'elec_price_override', label: '电价', unit: '元/度', fallback: (r, d) => positiveRoomPrice(r?.elec_price, d.elecPrice) },
  { key: 'gas_price_override', label: '燃气价', unit: '元/方', fallback: (r, d) => positiveRoomPrice(r?.gas_price, d.gasPrice) },
  { key: 'elec_peak_price_override', label: '峰时电价', unit: '元/度', fallback: (r, d) => positiveRoomPrice(r?.elec_peak_price, d.elecPeakPrice) },
  { key: 'elec_valley_price_override', label: '谷时电价', unit: '元/度', fallback: (r, d) => positiveRoomPrice(r?.elec_valley_price, d.elecValleyPrice) },
]

function positiveRoomPrice(value: number | undefined, fallback: number) {
  return value !== undefined && value > 0 ? value : fallback
}

const current = computed(() => props.modelValue || {})
const waterEnabled = computed(() => {
  const mode = current.value.water_mode
  return mode === 'meter' || mode === 'monthly'
})
const waterEffectiveMode = computed<WaterMode>(() => {
  const mode = current.value.water_mode
  return mode === 'meter' || mode === 'monthly' ? mode : props.billingDefaults.waterMode
})
const waterDefaultAmount = computed(() => waterEffectiveMode.value === 'monthly'
  ? props.billingDefaults.waterMonthlyFee
  : props.billingDefaults.waterMeterPrice)
const waterDisplayAmount = computed(() => {
  if (!waterEnabled.value) return waterDefaultAmount.value
  return Number(waterEffectiveMode.value === 'monthly' ? current.value.water_monthly_fee : current.value.water_price) || 0
})
const waterInheritText = computed(() => {
  const unit = waterEffectiveMode.value === 'monthly' ? '元/月' : '元/吨'
  const label = waterEffectiveMode.value === 'monthly' ? '包月' : '按吨'
  return `继承默认：${label} ${formatMoney(waterDefaultAmount.value)} ${unit}`
})
const waterHint = '本租户覆盖 · 0 仍跟随全局'
function isEnabled(key: OverrideKey) { return current.value[key] !== null && current.value[key] !== undefined }
function fallbackValue(key: OverrideKey) { return fields.find((f) => f.key === key)?.fallback(props.room, props.billingDefaults) ?? 0 }
function displayValue(key: OverrideKey) {
  const value = current.value[key]
  return isEnabled(key) ? Number(value ?? 0) : fallbackValue(key)
}
function inheritText(key: OverrideKey) { return `继承默认：${formatMoney(fallbackValue(key))}` }
function update(key: OverrideKey, value: number | null) {
  emit('update:modelValue', { ...current.value, [key]: value })
}
function toggle(key: OverrideKey, checked: boolean) {
  update(key, checked ? fallbackValue(key) : null)
}
function setValue(key: OverrideKey, raw: string) {
  const value = Number(raw)
  update(key, Number.isFinite(value) && value >= 0 ? value : 0)
}
function updateWater(patch: Partial<Tenant>) { emit('update:modelValue', { ...current.value, ...patch }) }
function toggleWater(checked: boolean) {
  if (!checked) {
    updateWater({ water_mode: '', water_price: 0, water_monthly_fee: 0 })
    return
  }
  const mode = props.billingDefaults.waterMode
  const field = mode === 'monthly' ? 'water_monthly_fee' : 'water_price'
  const existing = Number(current.value[field] ?? 0)
  const fallback = mode === 'monthly' ? props.billingDefaults.waterMonthlyFee : props.billingDefaults.waterMeterPrice
  updateWater({ water_mode: mode, [field]: existing > 0 ? existing : fallback })
}
function setWaterAmount(raw: string) {
  const value = Number(raw)
  const field = waterEffectiveMode.value === 'monthly' ? 'water_monthly_fee' : 'water_price'
  updateWater({ water_mode: waterEffectiveMode.value, [field]: Number.isFinite(value) && value >= 0 ? value : 0 })
}
</script>
