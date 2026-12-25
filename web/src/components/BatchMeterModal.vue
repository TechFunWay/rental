<template>
  <Modal :model-value="modelValue" title="集中抄表" wide :closable="!saving" @update:model-value="emit('update:modelValue', $event)">
    <form class="flex flex-col gap-2.5 sm:gap-3 h-[calc(88dvh-6rem)] sm:h-auto" @submit.prevent="save">
      <div class="grid grid-cols-2 gap-2">
        <div class="min-w-0">
          <label class="text-[11px] font-semibold text-muted-foreground block mb-1">账期</label>
          <DateField v-model="period" type="month" class="!py-2" :disabled="loading || saving" @change="onPeriodChange" />
        </div>
        <div class="min-w-0">
          <label class="text-[11px] font-semibold text-muted-foreground block mb-1">抄表时间（统一）</label>
          <DateField v-model="readAt" type="date" class="!py-2" placeholder="没记就留空" :disabled="loading || saving" @change="onReadAtChange" />
        </div>
      </div>

      <p class="text-[11px] leading-relaxed text-muted-foreground bg-muted/60 rounded-lg px-2.5 py-1.5">
        上期读数自动回填，本次读数默认与上期相同；只保存勾选的房间。未修改抄表时间时保留每行原值，单次最多保存 {{ MAX_BATCH_SAVE_ROOMS }} 间。
        填到一半会自动暂存到本机，下次打开同一账期继续填（换设备/清浏览器缓存不会带过去）。
      </p>

      <div v-if="draftInfo" class="flex items-center justify-between gap-2 rounded-lg bg-brand-500/10 px-2.5 py-1.5 text-[11px] text-brand-700 dark:text-brand-300">
        <span class="min-w-0 truncate">
          <template v-if="draftInfo.restored > 0">已恢复上次暂存（{{ draftInfo.restored }} 间）</template>
          <template v-else>已自动暂存</template>
          <template v-if="draftInfo.savedAt"> · {{ draftTimeText() }}</template>
        </span>
        <button type="button" class="shrink-0 underline disabled:opacity-50" :disabled="loading || saving" @click="clearDraft">清除暂存</button>
      </div>

      <div v-if="result" class="rounded-lg px-2.5 py-2 text-[11px] font-medium"
        :class="result.failureCount > 0 ? 'bg-amber-500/10 text-amber-700 dark:text-amber-300' : 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'">
        成功 {{ result.successCount }} 间，失败 {{ result.failureCount }} 间
        <span v-if="result.failureCount > 0" class="font-normal">· 失败房间已保留，可直接再次保存</span>
      </div>
      <p v-if="saveError" class="text-[11px] text-destructive">{{ saveError }}</p>

      <div class="flex items-center justify-between gap-2 rounded-lg bg-muted/60 px-2.5 py-1.5 text-[11px]">
        <span class="text-muted-foreground">共 {{ rows.length }} 间，已选 {{ selectedCount }} 间</span>
        <label class="flex items-center gap-1 shrink-0 text-foreground">
          <input type="checkbox" class="h-4 w-4 rounded border-input text-brand-600 focus:ring-brand-500" :checked="allSelected" :disabled="loading || saving || rows.length === 0" @change="toggleAll" />
          全选
        </label>
      </div>

      <div v-if="loading" class="py-8 text-center text-xs text-muted-foreground">加载房间与上期读数…</div>
      <div v-else-if="loadError" class="py-6 text-center space-y-2">
        <p class="text-xs text-destructive">{{ loadError }}</p>
        <button type="button" class="btn-ghost !py-1.5 text-xs" @click="loadRecords">重试</button>
      </div>
      <div v-else-if="rows.length === 0" class="py-6 text-center text-xs text-muted-foreground">
        当前台账还没有房源，请先到「房源管理」添加房间。
      </div>

      <div v-else class="min-h-0 flex-1 sm:flex-none sm:max-h-[52vh] overflow-y-auto space-y-1.5 pr-1">
        <div v-for="row in rows" :key="row.room.id" class="rounded-xl border border-border bg-surface/80 p-2.5 sm:p-3 space-y-1.5 transition-opacity" :class="row.selected ? '' : 'opacity-55'">
          <div class="flex items-start gap-2 min-w-0">
            <label class="flex min-w-0 flex-1 items-start gap-2 cursor-pointer">
              <input v-model="row.selected" type="checkbox" class="mt-0.5 h-4 w-4 shrink-0 rounded border-input text-brand-600 focus:ring-brand-500" :disabled="saving" :aria-label="'选择' + roomLabel(row.room)" @change="markDirty" />
              <span class="min-w-0 flex-1">
                <span class="block text-xs font-semibold text-foreground truncate" :title="roomLabel(row.room)">{{ roomLabel(row.room) }}</span>
                <span class="block text-[10px] text-muted-foreground mt-0.5">
                  {{ row.existing ? '已有记录' : '新记录' }}
                  <span v-if="row.existing?.read_at">· 原抄表时间 {{ row.existing.read_at }}</span>
                </span>
              </span>
              <span v-if="row.status !== 'idle'" class="shrink-0 text-[10px] font-medium"
                :class="row.status === 'success' ? 'text-emerald-600 dark:text-emerald-300' : row.status === 'error' ? 'text-destructive' : 'text-muted-foreground'">
                {{ row.status === 'saving' ? '保存中…' : row.status === 'success' ? '已保存' : '失败' }}
              </span>
            </label>
            <button v-if="canEditPhotos" type="button"
              class="inline-flex min-h-8 shrink-0 items-center justify-center rounded-md border border-border px-2 text-[11px] font-medium text-brand-600 hover:bg-muted disabled:opacity-50 dark:text-brand-300"
              :disabled="saving" @click="openPhotos(row)">照片</button>
          </div>

          <div class="grid grid-cols-3 gap-1.5 sm:gap-2">
            <label v-for="meter in meterFields" :key="meter.key" class="min-w-0 block">
              <span class="block text-[10px] text-muted-foreground truncate mb-0.5" :title="meter.label + '（' + meter.unit + '），上期 ' + formatMeterNumber(row.prev[meter.key], meter.key)">
                {{ meter.label }}({{ meter.unit }}) 上期 {{ formatMeterNumber(row.prev[meter.key], meter.key) }}
              </span>
              <input v-model.number="row[meter.key]" type="number" min="0" :step="meterInputStep(meter.key)" class="input-field !px-2 !py-1.5 text-right tabular-nums"
                :aria-label="roomLabel(row.room) + meter.label + '本次读数'" :disabled="saving || !row.selected" @input="markDirty" />
            </label>
          </div>

          <input v-model="row.note" class="input-field !px-2 !py-1.5" placeholder="备注（选填，如换表/上门抄表）" maxlength="200"
            :aria-label="roomLabel(row.room) + '备注'" :disabled="saving || !row.selected" @input="markDirty" />
          <p v-if="row.selected && isBackwards(row)" class="text-[10px] text-amber-600 dark:text-amber-300">
            有读数小于上期，如为换表请忽略；用量将按 0 计。
          </p>
          <p v-if="row.status === 'error'" class="text-[10px] text-destructive">{{ row.error }}</p>
        </div>
      </div>

      <div class="flex shrink-0 gap-2 pt-0.5">
        <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" :disabled="saving" @click="close">取消</button>
        <button type="submit" class="btn-brand flex-[1.4] !py-2 text-[13px]" :disabled="saving || loading || selectedCount === 0">
          {{ saving ? '保存中…' : '保存 ' + selectedCount + ' 间' }}
        </button>
      </div>
    </form>
  </Modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { getMeterBatchContext, upsertMeterRecord, type MeterContextRecord, type RoomView } from '../api/rental'
import DateField from './DateField.vue'
import Modal from './Modal.vue'
import { toast } from '../utils/toast'
import { lastMeterPeriod, rememberMeterPeriod } from '../utils/meter-period'
import { currentLedgerQuery } from '../stores/ledger'
import { formatMeterNumber, meterInputStep } from '../utils/meterDisplay'

const props = withDefaults(defineProps<{
  modelValue: boolean
  rooms: RoomView[]
  waterEnabled: boolean
  elecEnabled: boolean
  gasEnabled: boolean
  initialPeriod?: string
  canEditPhotos?: boolean
}>(), {
  initialPeriod: '',
  canEditPhotos: false,
})

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  photos: [roomId: number, period: string]
  saved: []
}>()

type MeterKey = 'water' | 'elec' | 'gas'
type MeterInput = number | ''
const MAX_BATCH_SAVE_ROOMS = 200

interface BatchRow {
  room: RoomView
  selected: boolean
  existing: MeterContextRecord | null
  prev: Record<MeterKey, number>
  water: MeterInput
  elec: MeterInput
  gas: MeterInput
  note: string
  status: 'idle' | 'saving' | 'success' | 'error'
  error: string
  /** 打开时的原始值：暂存只记录与默认值不同的行，避免把"什么都没改"也当草稿 */
  base: { selected: boolean; water: MeterInput; elec: MeterInput; gas: MeterInput; note: string }
}

interface SaveResult {
  successCount: number
  failureCount: number
}

const period = ref('')
const readAt = ref('')
const readAtDirty = ref(false)
const loading = ref(false)
const saving = ref(false)
const loadError = ref('')
const saveError = ref('')
const rows = ref<BatchRow[]>([])
const result = ref<SaveResult | null>(null)
const currentByRoom = ref<Record<number, MeterContextRecord>>({})
const previousByRoom = ref<Record<number, MeterContextRecord>>({})
let loadToken = 0

// 抄表暂存（2026-12-25 粉丝需求「更多抄表方式、暂存等等」）：楼顶水表没信号、
// 抄到一半被打断或换页，填了一半的读数不能丢。按账期存 localStorage，
// 只记与打开时默认值不同的行；下次打开同一账期自动恢复，保存成功后清掉已存项。
interface DraftRow { selected: boolean; water: MeterInput; elec: MeterInput; gas: MeterInput; note: string }
interface DraftPayload { savedAt: string; rows: Record<string, DraftRow> }

const DRAFT_PREFIX = 'rental_batch_meter_draft_v1:'
const draftInfo = ref<{ restored: number; savedAt: string } | null>(null)
let draftTimer: ReturnType<typeof setTimeout> | null = null
let dirtyCount = 0

// 暂存键带台账 ID：切换台账后不会把上一个台账的草稿带到当前台账，也不会互相清掉。
function draftKey(p: string): string {
  const ledger = currentLedgerQuery()
  return DRAFT_PREFIX + (ledger == null ? '0' : String(ledger)) + ':' + p
}

function readDraft(p: string): DraftPayload | null {
  try {
    const raw = localStorage.getItem(draftKey(p))
    if (!raw) return null
    const parsed = JSON.parse(raw) as DraftPayload
    if (!parsed || typeof parsed !== 'object' || !parsed.rows || typeof parsed.rows !== 'object') return null
    return parsed
  } catch {
    return null
  }
}

function draftTimeText(): string {
  const savedAt = draftInfo.value?.savedAt
  if (!savedAt) return ''
  const dt = new Date(savedAt)
  if (Number.isNaN(dt.getTime())) return ''
  return '今天 ' + String(dt.getHours()).padStart(2, '0') + ':' + String(dt.getMinutes()).padStart(2, '0')
}

function markDirty() {
  dirtyCount++
  if (draftTimer) clearTimeout(draftTimer)
  draftTimer = setTimeout(() => writeDraftNow(), 250)
}

function writeDraftNow() {
  if (draftTimer) {
    clearTimeout(draftTimer)
    draftTimer = null
  }
  const p = period.value
  if (!validPeriod(p) || rows.value.length === 0) return
  const map: Record<string, DraftRow> = {}
  for (const row of rows.value) {
    if (row.status === 'success') continue
    const changed = row.selected !== row.base.selected || row.water !== row.base.water || row.elec !== row.base.elec ||
      row.gas !== row.base.gas || row.note !== row.base.note
    if (!changed) continue
    map[String(row.room.id)] = { selected: row.selected, water: row.water, elec: row.elec, gas: row.gas, note: row.note }
  }
  const keys = Object.keys(map)
  if (keys.length === 0) {
    try { localStorage.removeItem(draftKey(p)) } catch { /* 忽略隐私模式写入失败 */ }
    draftInfo.value = null
    return
  }
  const payload: DraftPayload = { savedAt: new Date().toISOString(), rows: map }
  try {
    localStorage.setItem(draftKey(p), JSON.stringify(payload))
    draftInfo.value = { restored: draftInfo.value?.restored ?? 0, savedAt: payload.savedAt }
  } catch { /* 忽略隐私模式写入失败 */ }
}

function restoreDraft(built: BatchRow[]): number {
  draftInfo.value = null
  const draft = readDraft(period.value)
  if (!draft) return 0
  let restored = 0
  for (const row of built) {
    const saved = draft.rows[String(row.room.id)]
    if (!saved) continue
    if (typeof saved.selected === 'boolean') row.selected = saved.selected
    if (typeof saved.water === 'number' || saved.water === '') row.water = saved.water
    if (typeof saved.elec === 'number' || saved.elec === '') row.elec = saved.elec
    if (typeof saved.gas === 'number' || saved.gas === '') row.gas = saved.gas
    if (typeof saved.note === 'string') row.note = saved.note
    row.status = 'idle'
    restored++
  }
  if (restored > 0) draftInfo.value = { restored, savedAt: draft.savedAt }
  return restored
}

const selectedRows = computed(() => rows.value.filter((row) => row.selected))
const selectedCount = computed(() => selectedRows.value.length)
const allSelected = computed(() => rows.value.length > 0 && selectedCount.value === rows.value.length)

const meterFields = computed(() => {
  const fields: { key: MeterKey; label: string; unit: string }[] = [
    { key: 'water', label: '水', unit: '吨' },
    { key: 'elec', label: '电', unit: '度' },
    { key: 'gas', label: '燃气', unit: '方' },
  ]
  return fields.filter((field) => {
    if (field.key === 'water') return props.waterEnabled
    if (field.key === 'elec') return props.elecEnabled
    if (field.key === 'gas') return props.gasEnabled
    return true
  })
})

watch(() => props.modelValue, (open) => {
  if (!open) {
    if (dirtyCount > 0) writeDraftNow()
    loadToken++
    return
  }
  period.value = props.initialPeriod || lastMeterPeriod()
  readAt.value = today()
  readAtDirty.value = false
  result.value = null
  saveError.value = ''
  void loadRecords()
})

function today(): string {
  const date = new Date()
  return date.getFullYear() + '-' + String(date.getMonth() + 1).padStart(2, '0') + '-' + String(date.getDate()).padStart(2, '0')
}

async function loadRecords() {
  const token = ++loadToken
  loading.value = true
  loadError.value = ''
  rows.value = []
  currentByRoom.value = {}
  previousByRoom.value = {}
  if (!validPeriod(period.value)) {
    loadError.value = '请选择有效账期'
    loading.value = false
    return
  }
  try {
    const res = await getMeterBatchContext(period.value)
    if (token !== loadToken) return
    if (res.data.code !== 0) throw new Error(res.data.message || '加载失败')
    const context = res.data.data
    const currentMap: Record<number, MeterContextRecord> = {}
    const previousMap: Record<number, MeterContextRecord> = {}
    for (const record of context.current) currentMap[record.room_id] = record
    for (const record of context.previous) previousMap[record.room_id] = record
    currentByRoom.value = currentMap
    previousByRoom.value = previousMap
    buildRows()
    if (!readAtDirty.value) {
      readAt.value = context.current.find((record) => record.read_at)?.read_at || today()
    }
  } catch {
    if (token !== loadToken) return
    loadError.value = '加载失败，请检查网络后重试'
  } finally {
    if (token === loadToken) loading.value = false
  }
}

function findPrevious(room: RoomView): Record<MeterKey, number> {
  const fallback = {
    water: room.initial_water || 0,
    elec: room.initial_elec || 0,
    gas: room.initial_gas || 0,
  }
  const previous = previousByRoom.value[room.id]
  return previous ? { water: previous.water, elec: previous.elec, gas: previous.gas } : fallback
}

function buildRows() {
  const built = props.rooms.map((room) => {
    const existing = currentByRoom.value[room.id] ?? null
    const prev = findPrevious(room)
    const row = {
      room,
      selected: true,
      existing,
      prev,
      water: existing ? existing.water : props.waterEnabled ? prev.water : 0,
      elec: existing ? existing.elec : props.elecEnabled ? prev.elec : 0,
      gas: existing ? existing.gas : props.gasEnabled ? prev.gas : 0,
      note: existing?.note ?? '',
      status: 'idle',
      error: '',
    } as BatchRow
    row.base = { selected: row.selected, water: row.water, elec: row.elec, gas: row.gas, note: row.note }
    return row
  })
  restoreDraft(built)
  rows.value = built
}

async function onPeriodChange(value: string) {
  period.value = value
  if (!period.value || saving.value) return
  result.value = null
  saveError.value = ''
  await loadRecords()
}

function onReadAtChange() {
  readAtDirty.value = true
}

function toggleAll(event: Event) {
  const checked = (event.target as HTMLInputElement).checked
  for (const row of rows.value) row.selected = checked
  markDirty()
}

function roomLabel(room: RoomView): string {
  return [room.community, room.building, room.unit, room.floor ? room.floor + '层' : '', room.room_no].filter(Boolean).join(' ')
}

function openPhotos(row: BatchRow) {
  emit('photos', row.room.id, period.value)
}

function inputNumber(value: MeterInput): number | null {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : null
}

// 停用的表种不渲染输入框，但保存时不能拿 0 覆盖历史读数：已有记录优先保留
// 原值，新记录才按 0 落库。这样关闭电/燃气表不会破坏存量台账。
function valueForSave(row: BatchRow, key: MeterKey): number | null {
  if (key === 'water' && !props.waterEnabled) return row.existing?.water ?? 0
  if (key === 'elec' && !props.elecEnabled) return row.existing?.elec ?? 0
  if (key === 'gas' && !props.gasEnabled) return row.existing?.gas ?? 0
  return inputNumber(row[key])
}

function isBackwards(row: BatchRow): boolean {
  return meterFields.value.some((field) => {
    const value = inputNumber(row[field.key])
    return value !== null && value < row.prev[field.key]
  })
}

function validPeriod(value: string): boolean {
  const match = /^(\d{4})-(\d{2})$/.exec(value)
  return !!match && Number(match[2]) >= 1 && Number(match[2]) <= 12
}

function validateSelectedRows(selected: BatchRow[]): boolean {
  let valid = true
  for (const row of selected) {
    row.error = ''
    if (row.status === 'error') row.status = 'idle'
    for (const field of meterFields.value) {
      if (inputNumber(row[field.key]) === null) {
        row.status = 'error'
        row.error = '请填写有效的' + field.label + '表读数（可为 0，不能为负数）'
        valid = false
        break
      }
    }
  }
  return valid
}

async function save() {
  if (saving.value) return
  saveError.value = ''
  result.value = null
  if (!validPeriod(period.value)) {
    saveError.value = '请选择有效账期'
    return
  }
  if (selectedCount.value === 0) {
    saveError.value = '请至少选择一间房间'
    return
  }
  if (selectedCount.value > MAX_BATCH_SAVE_ROOMS) {
    saveError.value = '单次最多保存 ' + MAX_BATCH_SAVE_ROOMS + ' 间，请减少勾选后重试'
    return
  }

  const selected = selectedRows.value
  if (!validateSelectedRows(selected)) {
    saveError.value = '有房间的抄表读数未填写或无效，请修正后再保存'
    return
  }
  let successCount = 0
  let failureCount = 0
  saving.value = true
  for (const row of selected) {
    row.status = 'saving'
    row.error = ''
  }
  try {
    for (const row of selected) {
      try {
        const water = valueForSave(row, 'water')
        const elec = valueForSave(row, 'elec')
        const gas = valueForSave(row, 'gas')
        if (water === null || elec === null || gas === null) {
          row.status = 'error'
          row.error = '抄表读数无效，请修正后重试'
          failureCount++
          continue
        }
        const payload: Parameters<typeof upsertMeterRecord>[0] = {
          room_id: row.room.id,
          period: period.value,
          water,
          elec,
          gas,
          note: row.note,
        }
        // 用户没主动改日期时，已有记录不传 read_at，让服务端逐行保留原值；
        // 新记录没有原值，才使用当前显示的统一日期。
        if (readAtDirty.value || !row.existing) payload.read_at = readAt.value
        const res = await upsertMeterRecord(payload)
        if (res.data?.code === 0) {
          row.status = 'success'
          successCount++
        } else {
          row.status = 'error'
          row.error = res.data?.message || '保存失败，请重试'
          failureCount++
        }
      } catch {
        row.status = 'error'
        row.error = '保存失败，请重试'
        failureCount++
      }
    }

    result.value = { successCount, failureCount }
    if (successCount > 0) emit('saved')
    if (failureCount === 0) {
      try { localStorage.removeItem(draftKey(period.value)) } catch { /* 忽略 */ }
      draftInfo.value = null
      dirtyCount = 0
      toast('集中抄表完成：成功 ' + successCount + ' 间，失败 0 间')
      rememberMeterPeriod(period.value)
      saving.value = false
      close()
      return
    }
    toast('集中抄表完成：成功 ' + successCount + ' 间，失败 ' + failureCount + ' 间', 'error')
    for (const row of selected) {
      if (row.status === 'success') row.selected = false
    }
    // 已保存的房间写回新的默认值，暂存里只留失败/未保存的行。
    for (const row of rows.value) {
      if (row.status !== 'success') continue
      row.base = { selected: row.selected, water: row.water, elec: row.elec, gas: row.gas, note: row.note }
    }
    dirtyCount++
    writeDraftNow()
  } finally {
    saving.value = false
  }
}

function close() {
  if (saving.value) return
  emit('update:modelValue', false)
}

async function clearDraft() {
  if (loading.value || saving.value) return
  try { localStorage.removeItem(draftKey(period.value)) } catch { /* 忽略 */ }
  draftInfo.value = null
  dirtyCount = 0
  toast('已清除暂存，恢复为已保存读数')
  await loadRecords()
}

onBeforeUnmount(() => {
  if (draftTimer) clearTimeout(draftTimer)
})
</script>
