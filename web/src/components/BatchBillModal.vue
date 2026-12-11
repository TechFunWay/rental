<template>
  <!-- 集中抄表后「全选核对 → 一次开票」（2026-12-10 粉丝需求）。
       列出选中的抄表记录（房号/账期/本期读数与用量），可逐条取消，确认后按房间批量建账。
       已存在的账单跳过，结果逐间回显。 -->
  <Modal :model-value="modelValue" title="批量开票（核对）" @update:model-value="$emit('update:modelValue', $event)">
    <div class="space-y-3">
      <p class="text-xs text-muted-foreground">
        下面是把本次选中的抄表读数带进账单的结果，请核对房号与读数后再开票；已开过账单的房间会自动跳过。
      </p>
      <div class="max-h-[46vh] overflow-auto rounded-xl border border-border">
        <table class="w-full text-xs">
          <thead class="sticky top-0 bg-muted/60 text-muted-foreground">
            <tr>
              <th class="w-10 px-2 py-2 text-center font-medium">
                <input type="checkbox" :checked="allChecked" :indeterminate.prop="someChecked && !allChecked" aria-label="全选" @change="toggleAll" />
              </th>
              <th class="px-2 py-2 text-left font-medium">房号</th>
              <th class="px-2 py-2 text-left font-medium">账期</th>
              <th class="px-2 py-2 text-right font-medium">水</th>
              <th class="px-2 py-2 text-right font-medium">电</th>
              <th class="px-2 py-2 text-right font-medium">燃气</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in rows" :key="row.id" class="border-t border-border/60">
              <td class="px-2 py-1.5 text-center">
                <input type="checkbox" :checked="row.checked" :aria-label="`选择 ${row.room_no}`" @change="row.checked = ($event.target as HTMLInputElement).checked" />
              </td>
              <td class="px-2 py-1.5">{{ row.room_no }}</td>
              <td class="px-2 py-1.5 tabular-nums">{{ row.period }}</td>
              <td class="px-2 py-1.5 text-right tabular-nums">{{ meterText('water', row) }}</td>
              <td class="px-2 py-1.5 text-right tabular-nums">{{ meterText('elec', row) }}</td>
              <td class="px-2 py-1.5 text-right tabular-nums">{{ meterText('gas', row) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="error" class="text-xs text-destructive">{{ error }}</p>
      <div v-if="result" class="space-y-1 rounded-xl bg-muted/40 p-2.5 text-xs">
        <p class="font-medium text-foreground">开票完成：新建 {{ result.created }} 张，跳过 {{ result.skipped }} 张，失败 {{ result.failed }} 张</p>
        <p v-for="(it, i) in result.failures" :key="i" class="text-destructive">{{ it.room_no }}：{{ it.message }}</p>
      </div>
    </div>
    <template #footer>
      <button type="button" class="btn-ghost" @click="$emit('update:modelValue', false)">取消</button>
      <button type="button" class="btn-brand" :disabled="saving || checkedCount === 0" @click="submit">
        {{ saving ? '开票中…' : `确认开票（${checkedCount}）` }}
      </button>
    </template>
  </Modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import Modal from './Modal.vue'
import { generateBillsForRooms, type MeterRecord } from '../api/rental'
import { toast } from '../utils/toast'

const props = defineProps<{
  modelValue: boolean
  records: MeterRecord[]
}>()
const emit = defineEmits<{ 'update:modelValue': [boolean]; done: [] }>()

interface Row { id: number; room_id: number; room_no: string; period: string; water: number; elec: number; gas: number; usage_water: number; usage_elec: number; usage_gas: number; checked: boolean }
const rows = ref<Row[]>([])
const saving = ref(false)
const error = ref('')
const result = ref<null | { created: number; skipped: number; failed: number; failures: { room_no: string; message: string }[] }>(null)

watch(() => props.modelValue, (open) => {
  if (!open) return
  error.value = ''
  result.value = null
  rows.value = props.records.map((r) => ({
    id: r.id, room_id: r.room_id, room_no: r.room_no, period: r.period,
    water: r.water, elec: r.elec, gas: r.gas,
    usage_water: r.usage_water, usage_elec: r.usage_elec, usage_gas: r.usage_gas,
    checked: true,
  }))
})

const checkedCount = computed(() => rows.value.filter((r) => r.checked).length)
const allChecked = computed(() => rows.value.length > 0 && rows.value.every((r) => r.checked))
const someChecked = computed(() => rows.value.some((r) => r.checked))

function toggleAll() {
  const next = !allChecked.value
  rows.value.forEach((r) => { r.checked = next })
}

function meterText(kind: 'water' | 'elec' | 'gas', row: Row): string {
  const valid = row[kind]
  const usage = row[(`usage_${kind}`) as 'usage_water' | 'usage_elec' | 'usage_gas']
  return `${valid}（用 ${usage}）`
}

async function submit() {
  if (saving.value) return
  const picked = rows.value.filter((r) => r.checked)
  if (picked.length === 0) return
  saving.value = true
  error.value = ''
  result.value = null
  try {
    // 按账期分组调用（接口按单个账期建账）
    const groups = new Map<string, Row[]>()
    for (const row of picked) {
      const list = groups.get(row.period) || []
      list.push(row)
      groups.set(row.period, list)
    }
    let created = 0, skipped = 0, failed = 0
    const failures: { room_no: string; message: string }[] = []
    for (const [period, list] of groups) {
      const res = await generateBillsForRooms(period, list.map((r) => r.room_id))
      const data = res.data?.data as { created?: number; skipped?: number; failed?: number; results?: { room_no: string; result: string; message?: string }[] } | undefined
      if (res.data?.code !== 0 || !data) {
        failed += list.length
        failures.push({ room_no: list.map((r) => r.room_no).join('、'), message: res.data?.message || '开票失败' })
        continue
      }
      created += data.created || 0
      skipped += data.skipped || 0
      failed += data.failed || 0
      for (const item of data.results || []) {
        if (item.result === 'failed') failures.push({ room_no: item.room_no, message: item.message || '开票失败' })
      }
    }
    result.value = { created, skipped, failed, failures }
    if (created > 0) {
      toast(`批量开票完成：新建 ${created} 张`)
      emit('done')
    } else if (failed === 0) {
      toast('所选房间该账期都已有账单，无需重复开票')
    }
  } catch (err) {
    const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
    error.value = message || '开票失败，请重试'
  } finally {
    saving.value = false
  }
}
</script>
