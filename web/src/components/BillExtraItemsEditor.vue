<template>
  <section class="rounded-xl border border-border p-2.5 sm:p-3.5 space-y-2" aria-labelledby="bill-extra-items-title">
    <div class="flex items-start justify-between gap-2">
      <div class="min-w-0">
        <h4 id="bill-extra-items-title" class="text-xs font-semibold text-muted-foreground">本单自定义费用</h4>
        <p class="text-[11px] text-muted-foreground mt-0.5">可选「加」或「减」，自动计入当前账单，不修改全局收费项目。</p>
      </div>
      <button type="button" class="btn-ghost !py-1 !px-2 text-[11px] shrink-0" :disabled="disabled" @click="addItem">+ 添加</button>
    </div>

    <div v-if="items.length" class="space-y-1.5">
      <div v-for="(item, index) in items" :key="item.key || index" class="rounded-lg bg-muted/60 p-2">
        <div class="flex items-center gap-1.5">
          <select
            :value="item.direction || 'add'"
            class="input-field !px-1.5 !py-1.5 w-[74px] shrink-0"
            :aria-label="`第 ${index + 1} 个项目加减方向`"
            :disabled="disabled"
            @change="updateItem(index, 'direction', $event)"
          >
            <option value="add">加（+）</option>
            <option value="subtract">减（−）</option>
          </select>
          <input
            :value="item.name"
            class="input-field !px-2 !py-1.5 min-w-0 flex-1"
            placeholder="项目名称，如维修费"
            :aria-label="`第 ${index + 1} 个项目名称`"
            :disabled="disabled"
            @input="updateItem(index, 'name', $event)"
          />
          <input
            :value="item.amount"
            type="number"
            min="0"
            step="0.01"
            class="input-field !px-2 !py-1.5 w-[88px] shrink-0 text-right tabular-nums"
            placeholder="金额"
            :aria-label="`第 ${index + 1} 个项目金额`"
            :disabled="disabled"
            @input="updateItem(index, 'amount', $event)"
          />
          <button type="button" class="btn-ghost !px-2 !py-1 text-[11px] text-destructive shrink-0" :disabled="disabled" @click="removeItem(index)">删除</button>
        </div>
      </div>
    </div>
    <p v-else class="rounded-lg border border-dashed border-border px-2.5 py-2 text-[11px] text-muted-foreground">
      暂无自定义项目，可添加房租、维修费等本单费用，也可用「减」做优惠或减免。
    </p>

    <div class="flex items-center justify-between text-[11px] text-muted-foreground">
      <span>自定义费用小计（含加减）</span>
      <strong class="text-foreground tabular-nums">{{ fmtMoney(subtotal) }} 元</strong>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { billExtraSignedAmount, fmtMoney, type BillExtraItemInput } from '../api/rental'

const props = withDefaults(defineProps<{
  modelValue?: BillExtraItemInput[]
  excludedKeys?: string[]
  disabled?: boolean
}>(), {
  excludedKeys: () => [],
  disabled: false,
})

const emit = defineEmits<{
  'update:modelValue': [value: BillExtraItemInput[]]
}>()

const items = computed(() => props.modelValue ?? [])

function inputValue(event: Event): string {
  return (event.target as HTMLInputElement | null)?.value ?? ''
}

function effectiveKey(item: BillExtraItemInput, index: number): string {
  return item.key?.trim() || `extra_${index + 1}`
}

const subtotal = computed(() => {
  const excluded = new Set(props.excludedKeys)
  const total = items.value.reduce((sum, item, index) => {
    if (excluded.has(effectiveKey(item, index))) return sum
    return sum + billExtraSignedAmount(item)
  }, 0)
  return Math.round(total * 100) / 100
})

function emitItems(next: BillExtraItemInput[]) {
  emit('update:modelValue', next)
}

function addItem() {
  const key = `extra_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`
  emitItems([...items.value, { key, name: '', amount: 0, direction: 'add' }])
}

function updateItem(index: number, field: 'name' | 'amount' | 'direction', event: Event) {
  const raw = inputValue(event)
  const value = field === 'amount' ? (raw === '' ? 0 : Number(raw)) : raw
  emitItems(items.value.map((item, itemIndex) => itemIndex === index ? { ...item, [field]: value } : item))
}

function removeItem(index: number) {
  emitItems(items.value.filter((_, itemIndex) => itemIndex !== index))
}

function validate(): string {
  const seen = new Set<string>()
  for (let index = 0; index < items.value.length; index++) {
    const item = items.value[index]
    if (!item.name.trim()) return `请填写第 ${index + 1} 个自定义项目名称`
    const amount = Number(item.amount)
    if (!Number.isFinite(amount) || amount < 0) return `第 ${index + 1} 个自定义项目金额不能为负数（减项请把方向选为「减」）`
    if (item.direction && item.direction !== 'add' && item.direction !== 'subtract') return `第 ${index + 1} 个自定义项目加减方向无效`
    const key = effectiveKey(item, index)
    if (seen.has(key)) return `第 ${index + 1} 个自定义项目标识重复，请删除后重新添加`
    seen.add(key)
  }
  return ''
}

defineExpose({ validate })
</script>
