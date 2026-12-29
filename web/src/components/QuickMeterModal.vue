<template>
  <Modal :model-value="modelValue" title="连续抄表" :closable="!saving" @update:model-value="emit('update:modelValue', $event)">
    <form class="flex flex-col gap-2.5 sm:gap-3 h-[calc(88dvh-6rem)] sm:h-auto" @submit.prevent="save">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div v-if="meterTypes.length" class="inline-flex rounded-lg bg-muted p-0.5" role="group" aria-label="选择表种">
          <button
            v-for="m in meterTypes"
            :key="m.key"
            type="button"
            class="rounded-md px-3 py-1.5 text-xs font-medium transition-colors disabled:opacity-50"
            :class="meterType === m.key ? 'bg-surface text-brand-700 shadow-sm dark:text-brand-300' : 'text-muted-foreground hover:text-foreground'"
            :disabled="loading || saving"
            :aria-pressed="meterType === m.key"
            @click="requestMeterType(m.key)"
          >{{ m.label }}</button>
        </div>
        <span v-else class="text-xs text-destructive">当前台账未启用任何表种</span>
        <div class="flex shrink-0 items-center gap-1 text-[11px] text-muted-foreground whitespace-nowrap">
          <span>账期</span>
          <DateField
            v-model="period"
            type="month"
            class="!w-[124px] !gap-1 !px-1.5 !py-1.5 text-xs font-semibold tabular-nums"
            :disabled="loading || saving"
            aria-label="选择账期"
            @change="onPeriodChange"
          />
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
        <span class="whitespace-nowrap">抄表时间</span>
        <DateField
          v-model="readAt"
          type="date"
          class="!w-[140px] sm:!w-[124px] !gap-1 !px-1.5 !py-1.5 text-xs font-semibold tabular-nums"
          :max="today()"
          :disabled="loading || saving"
          placeholder="没记就留空"
          aria-label="选择抄表时间"
          @change="onReadAtChange"
        />
        <span class="min-w-0 text-[10px] leading-relaxed">默认今天，本次保存的房间统一记录为所选抄表时间</span>
      </div>

      <!-- 换账期会改变保存目标与上期基准，已录条目不能静默丢掉 -->
      <div
        v-if="pendingPeriod"
        class="flex items-center justify-between gap-2 rounded-lg bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-700 dark:text-amber-300"
      >
        <span class="min-w-0">切换账期为 {{ pendingPeriod }} 会清空已录入的 {{ entries.length }} 条读数</span>
        <span class="flex shrink-0 items-center gap-2">
          <button type="button" class="underline disabled:opacity-50" :disabled="saving" @click="cancelPendingPeriod">暂不切换</button>
          <button type="button" class="font-semibold underline disabled:opacity-50" :disabled="saving" @click="confirmSwitchPeriod">清空并切换</button>
        </span>
      </div>

      <!-- 切换表种会让当前已录条目换归属，先用行内确认条拦住，避免误点丢数据 -->
      <div
        v-if="pendingType"
        class="flex items-center justify-between gap-2 rounded-lg bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-700 dark:text-amber-300"
      >
        <span class="min-w-0">切换为{{ meterMeta(pendingType).label }}会清空已录入的 {{ entries.length }} 条{{ activeMeta?.label || '' }}读数</span>
        <span class="flex shrink-0 items-center gap-2">
          <button type="button" class="underline disabled:opacity-50" :disabled="saving" @click="pendingType = ''">暂不切换</button>
          <button type="button" class="font-semibold underline disabled:opacity-50" :disabled="saving" @click="confirmSwitchType">清空并切换</button>
        </span>
      </div>

      <p class="text-[11px] leading-relaxed text-muted-foreground bg-muted/60 rounded-lg px-2.5 py-1.5">
        点房号可输入房号 / 小区 / 楼栋搜索；低于上期会弹窗确认是否换表，只保存填了读数的房间，与「录入读数」共用同一保存逻辑。
      </p>

      <div v-if="loading" class="flex flex-1 items-center justify-center py-8 text-xs text-muted-foreground">
        加载房间与已有读数…
      </div>
      <div v-else-if="loadError" class="flex flex-1 flex-col items-center justify-center gap-2 py-8">
        <p class="text-xs text-destructive">{{ loadError }}</p>
        <button type="button" class="btn-ghost !py-1.5 text-xs" @click="loadContext">重试</button>
      </div>
      <div v-else-if="meterTypes.length === 0" class="flex flex-1 items-center justify-center py-8 text-center text-xs text-muted-foreground">
        请先在计费默认里开启水表、电表或燃气表。
      </div>
      <div v-else-if="rooms.length === 0" class="flex flex-1 items-center justify-center py-8 text-center text-xs text-muted-foreground">
        当前台账还没有房源，请先到「房源管理」添加房间。
      </div>

      <template v-else>
        <!-- 当前录入行：左边选房号，右边录当前表种读数 -->
        <div class="rounded-xl border border-border bg-surface/80 p-2.5 sm:p-3 space-y-1.5">
          <div class="grid grid-cols-[minmax(0,1fr)_120px] sm:grid-cols-[minmax(0,1fr)_180px] gap-2">
            <RoomSelect
              :model-value="selectedRoomId"
              :rooms="rooms"
              placeholder="选择房间号（可输入搜索）"
              :disabled="saving || loading"
              aria-label="选择房号"
              @change="onRoomChange"
            />
            <div class="relative min-w-0">
              <span
                v-if="activeBaseline"
                class="pointer-events-none absolute -top-2 right-2 z-10 max-w-[calc(100%_-_0.5rem)] truncate rounded bg-surface px-1 text-[10px] font-medium leading-4 tabular-nums sm:text-[11px]"
                :class="belowBaselineDraft && !isActiveBelowConfirmed ? 'text-red-600 dark:text-red-400' : 'text-muted-foreground'"
                :title="activeBaseline.label"
              >{{ activeBaseline.label }}</span>
              <input
                ref="readingInputRef"
                :value="readingText"
                type="number"
                inputmode="decimal"
                min="0"
                :step="meterInputStep(meterType || 'water')"
                class="input-field !py-2 w-full text-right tabular-nums"
                :class="[
                  activeUnit ? '!pr-9' : '',
                  activeError
                    ? '!border-destructive focus:!border-destructive focus:!ring-destructive/15'
                    : (belowBaselineDraft && !isActiveBelowConfirmed ? '!border-red-500 focus:!border-red-500 focus:!ring-red-500/20' : ''),
                ]"
                :placeholder="meterType ? '读数' : '—'"
                :disabled="saving || loading || !selectedRoomId || !meterType"
                aria-label="当前表种读数"
                @input="onReadingInput"
                @keydown.enter.prevent="goNextRoom"
              />
              <span v-if="activeUnit" class="pointer-events-none absolute inset-y-0 right-2.5 flex items-center text-[11px] text-muted-foreground">{{ activeUnit }}</span>
            </div>
          </div>
          <div class="flex flex-wrap items-center justify-between gap-x-2 gap-y-1 min-h-[18px] text-[11px] leading-relaxed">
            <p class="min-w-0 text-muted-foreground">
              <template v-if="activeError">
                <span class="text-destructive" role="alert">{{ activeError }}</span>
              </template>
              <template v-else-if="selectedRoomId">
                <template v-if="belowBaselineDraft && !isActiveBelowConfirmed">
                  <span class="text-red-600 dark:text-red-400">读数小于{{ belowBaselineDraft.baseline.label }}，需确认是否换表</span>
                </template>
                <template v-else>
                  <span v-if="isActiveBelowConfirmed" class="text-red-600 dark:text-red-400">已确认小于{{ activeBaseline?.label }}</span>
                  <span v-if="isActiveBelowConfirmed && (roomHint || allRoomsStaged || selectedPreviousReadAt)"> · </span>
                  <span v-if="roomHint">{{ roomHint }}</span>
                  <span v-if="roomHint && selectedPreviousReadAt"> · </span>
                  <span v-if="selectedPreviousReadAt" class="tabular-nums">上期抄表 {{ selectedPreviousReadAt }}</span>
                  <span v-if="roomHint && allRoomsStaged"> · </span>
                  <span v-if="allRoomsStaged" class="text-emerald-600 dark:text-emerald-300">已录全部 {{ rooms.length }} 间，可直接保存</span>
                  <span v-if="!roomHint && !allRoomsStaged && !isActiveBelowConfirmed && !selectedPreviousReadAt">请录入读数</span>
                </template>
              </template>
              <template v-else-if="allRoomsStaged">
                已录全部 {{ rooms.length }} 间，可直接点下方确定保存
              </template>
              <template v-else>先选房间号，再在右侧录{{ activeMeta?.label || '' }}读数</template>
            </p>
            <button
              v-if="selectedRoomId && !allRoomsStaged"
              type="button"
              class="shrink-0 text-brand-600 hover:underline disabled:opacity-50 dark:text-brand-300"
              :disabled="saving"
              @click="goNextRoom"
            >下一间</button>
          </div>
        </div>

        <div class="flex items-center justify-between gap-2 text-[11px]">
          <span class="font-semibold text-foreground">已录 {{ entries.length }} 间<span class="font-normal text-muted-foreground">（尚未保存）</span></span>
          <span v-if="result && result.failureCount > 0" class="text-destructive">失败 {{ result.failureCount }} 间，已保留</span>
        </div>

        <div v-if="result" class="rounded-lg px-2.5 py-2 text-[11px] font-medium"
          :class="result.failureCount > 0 ? 'bg-amber-500/10 text-amber-700 dark:text-amber-300' : 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'">
          成功 {{ result.successCount }} 间，失败 {{ result.failureCount }} 间
          <span v-if="result.failureCount > 0" class="font-normal"> · 失败房间已保留，可修改后再次保存</span>
        </div>
        <p v-if="saveError" class="text-[11px] text-destructive">{{ saveError }}</p>

        <div v-if="entries.length === 0" class="flex flex-1 min-h-[76px] items-center justify-center rounded-xl border border-dashed border-border px-3 py-5 text-center text-[11px] text-muted-foreground">
          还没有录入读数
        </div>
        <div v-else class="min-h-0 flex-1 sm:flex-none sm:max-h-[34vh] overflow-y-auto space-y-1.5 pr-0.5">
          <div
            v-for="entry in orderedEntries"
            :key="entry.roomId"
            class="rounded-xl border bg-surface/80 px-2.5 py-1.5 sm:py-2 transition-colors"
            :class="entry.roomId === selectedRoomId ? 'border-brand-500/60 ring-1 ring-brand-500/20' : 'border-border'"
          >
            <div class="flex items-start gap-2 min-w-0">
              <button
                type="button"
                class="min-w-0 flex-1 text-left disabled:opacity-60"
                :disabled="saving"
                :title="'点击修改 ' + roomLabelOfId(entry.roomId) + ' 的读数'"
                :aria-label="'编辑 ' + roomLabelOfId(entry.roomId)"
                @click="editEntry(entry.roomId)"
              >
                <span class="block truncate text-xs font-semibold leading-snug text-foreground">{{ roomLabelOfId(entry.roomId) }}</span>
              </button>
              <span v-if="entry.status === 'saving'" class="shrink-0 text-[10px] text-muted-foreground">保存中…</span>
              <span v-else-if="entry.status === 'success'" class="shrink-0 text-[10px] text-emerald-600 dark:text-emerald-300">已保存</span>
              <button
                type="button"
                class="-mr-1 -mt-1 inline-flex h-10 w-10 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-40 sm:h-8 sm:w-8"
                :disabled="saving"
                :aria-label="'移除 ' + roomLabelOfId(entry.roomId)"
                @click="removeEntry(entry.roomId)"
              >
                <svg class="h-3.5 w-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12" /></svg>
              </button>
            </div>
            <div class="mt-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] leading-relaxed tabular-nums">
              <span v-if="entryBaselineLabel(entry)" class="text-muted-foreground">{{ entryBaselineLabel(entry) }}</span>
              <span v-if="entryBaselineLabel(entry)" aria-hidden="true" class="text-muted-foreground">→</span>
              <span class="text-xs font-semibold text-foreground">{{ formatValue(entry.value, entry.meter) }}</span>
              <span v-if="entryBelowText(entry)" class="rounded bg-red-500/10 px-1 py-0.5 text-[10px] font-medium text-red-600 dark:text-red-400">{{ entryBelowText(entry) }}</span>
            </div>
            <p v-if="entryPreviousReadAt(entry)" class="mt-0.5 text-[10px] leading-relaxed text-muted-foreground tabular-nums">
              上期抄表 {{ entryPreviousReadAt(entry) }}
            </p>
            <p v-if="entry.status === 'error' && entry.error" class="mt-0.5 break-words text-[10px] leading-relaxed text-destructive">{{ entry.error }}</p>
          </div>
        </div>
      </template>

      <div class="flex shrink-0 gap-2 pt-0.5">
        <button type="button" class="btn-ghost flex-1 !py-2 text-[13px]" :disabled="saving" @click="close">取消</button>
        <button
          type="submit"
          class="btn-brand flex-[1.4] !py-2 text-[13px]"
          :disabled="saving || loading || !canSave"
        >{{ saving ? '保存中…' : entries.length ? `确定保存 ${entries.length} 间` : '确定保存' }}</button>
      </div>
    </form>
    <ConfirmDialog
      v-model="belowConfirmOpen"
      :title="belowConfirmTitle"
      :message="belowConfirmMessage"
      cancel-text="重新录入"
      confirm-text="换表继续"
      @cancel="handleBelowReselect"
      @confirm="confirmBelowContinue"
    />
  </Modal>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { getMeterBatchContext, upsertMeterRecord, type MeterContextRecord, type RoomView } from '../api/rental'
import ConfirmDialog from './ConfirmDialog.vue'
import DateField from './DateField.vue'
import Modal from './Modal.vue'
import RoomSelect from './RoomSelect.vue'
import { toast } from '../utils/toast'
import { serverErrorMessage } from '../utils/apiError'
import { rememberMeterPeriod } from '../utils/meter-period'
import { formatMeterNumber, meterInputStep, meterUnitSuffix, type MeterKind } from '../utils/meterDisplay'

const props = withDefaults(defineProps<{
  modelValue: boolean
  rooms: RoomView[]
  waterEnabled: boolean
  elecEnabled: boolean
  gasEnabled: boolean
  initialPeriod?: string
}>(), {
  initialPeriod: '',
})

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  saved: []
}>()

type MeterKey = MeterKind

interface MeterMeta {
  key: MeterKey
  label: string
  unit: string
}

const METER_META: Record<MeterKey, MeterMeta> = {
  water: { key: 'water', label: '水表', unit: '吨' },
  elec: { key: 'elec', label: '电表', unit: '度' },
  gas: { key: 'gas', label: '燃气表', unit: '方' },
}

interface StagedEntry {
  roomId: number
  meter: MeterKey
  value: number
  status: 'idle' | 'saving' | 'success' | 'error'
  error: string
  // 只有用户在「读数小于上期」弹窗里明确选了「换表继续」才为 true，保存时带给服务端放行。
  meterReplaced: boolean
}

interface BelowBaselineDraft {
  roomId: number
  meter: MeterKey
  value: number
  baseline: MeterBaseline
}

type PendingAction =
  | { type: 'none' }
  | { type: 'switch'; roomId: number }
  | { type: 'next' }
  | { type: 'save' }

interface SaveResult {
  successCount: number
  failureCount: number
}

interface MeterBaseline {
  value: number
  label: string
  source: 'previous' | 'initial'
}

const period = ref('')
const appliedPeriod = ref('')
const pendingPeriod = ref('')
const readAt = ref('')
const readAtTouched = ref(false)
const meterType = ref<MeterKey | ''>('')
const pendingType = ref<MeterKey | ''>('')
const selectedRoomId = ref(0)
const readingText = ref('')
const activeError = ref('')
const saveError = ref('')
const loading = ref(false)
const loadError = ref('')
const saving = ref(false)
const entries = ref<StagedEntry[]>([])
const result = ref<SaveResult | null>(null)
const currentByRoom = ref<Record<number, MeterContextRecord>>({})
const previousByRoom = ref<Record<number, MeterContextRecord>>({})
const readingInputRef = ref<HTMLInputElement | null>(null)
const belowConfirmOpen = ref(false)
const belowConfirmDraft = ref<BelowBaselineDraft | null>(null)
const belowConfirmAction = ref<PendingAction>({ type: 'none' })
let loadToken = 0

const rooms = computed(() => props.rooms)
const roomById = computed(() => {
  const map = new Map<number, RoomView>()
  for (const room of rooms.value) map.set(room.id, room)
  return map
})
const roomIndexById = computed(() => {
  const map = new Map<number, number>()
  rooms.value.forEach((room, index) => map.set(room.id, index))
  return map
})

const meterTypes = computed<MeterMeta[]>(() => {
  const all: MeterMeta[] = [METER_META.water, METER_META.elec, METER_META.gas]
  return all.filter((m) => {
    if (m.key === 'water') return props.waterEnabled
    if (m.key === 'elec') return props.elecEnabled
    return props.gasEnabled
  })
})
const activeMeta = computed<MeterMeta | null>(() => (meterType.value ? METER_META[meterType.value] : null))
const activeUnit = computed(() => (activeMeta.value ? meterUnitSuffix(activeMeta.value.unit).trim() : ''))

const entryMap = computed(() => {
  const map = new Map<number, StagedEntry>()
  for (const entry of entries.value) map.set(entry.roomId, entry)
  return map
})
const orderedEntries = computed(() => {
  return [...entries.value].sort((a, b) => {
    return (roomIndexById.value.get(a.roomId) ?? Number.MAX_SAFE_INTEGER) - (roomIndexById.value.get(b.roomId) ?? Number.MAX_SAFE_INTEGER)
  })
})
const activeRoom = computed(() => (selectedRoomId.value ? roomById.value.get(selectedRoomId.value) ?? null : null))
const activeBaseline = computed<MeterBaseline | null>(() => {
  const room = activeRoom.value
  const key = meterType.value
  if (!room || !key) return null
  return baselineFor(room.id, key, room)
})
const activeNumericValue = computed<number | null>(() => {
  const text = readingText.value.trim()
  if (!text) return null
  const value = Number(text)
  return Number.isFinite(value) && value >= 0 ? value : null
})
const belowBaselineDraft = computed<BelowBaselineDraft | null>(() => {
  const roomId = selectedRoomId.value
  const meter = meterType.value
  const baseline = activeBaseline.value
  const value = activeNumericValue.value
  if (!roomId || !meter || !baseline || value === null || value >= baseline.value) return null
  return { roomId, meter, value, baseline }
})
const isActiveBelowConfirmed = computed(() => {
  const draft = belowBaselineDraft.value
  if (!draft) return false
  const staged = entryMap.value.get(draft.roomId)
  return !!staged && staged.value === draft.value && staged.meterReplaced
})
const belowConfirmTitle = computed(() => {
  const draft = belowConfirmDraft.value
  if (!draft) return '读数确认'
  return '读数小于' + (draft.baseline.source === 'previous' ? '上期' : '底数')
})
const belowConfirmMessage = computed(() => {
  const draft = belowConfirmDraft.value
  if (!draft) return ''
  return '当前读数 ' + formatValue(draft.value, draft.meter) + '，小于' + draft.baseline.label + '；如已换表可选择「换表继续」。'
})
const allRoomsStaged = computed(() => {
  return rooms.value.length > 0 && rooms.value.every((room) => entryMap.value.has(room.id))
})
const roomHint = computed(() => {
  const room = activeRoom.value
  const key = meterType.value
  if (!room || !key) return ''
  const existing = currentByRoom.value[room.id]
  return existing ? '本期已有 ' + formatValue(existing[key], key) : ''
})
const selectedPreviousReadAt = computed(() => {
  const room = activeRoom.value
  const key = meterType.value
  if (!room || !key) return ''
  return previousReadAt(room.id)
})
const canSave = computed(() => {
  const hasBelowDraft = !!belowBaselineDraft.value && !isActiveBelowConfirmed.value
  return meterTypes.value.length > 0 && rooms.value.length > 0 && !loadError.value
    && (entries.value.length > 0 || hasBelowDraft) && !activeError.value
})

function meterMeta(key: MeterKey | ''): MeterMeta {
  return key ? METER_META[key] : METER_META.water
}

function validPeriod(value: string): boolean {
  const match = /^(\d{4})-(\d{2})$/.exec(value)
  return !!match && Number(match[2]) >= 1 && Number(match[2]) <= 12
}

function previousMonth(): string {
  const now = new Date()
  const d = new Date(now.getFullYear(), now.getMonth() - 1, 1)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

function today(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

// 抄表时间只收不晚于今天的 YYYY-MM-DD（空串表示不记日期）。
function isValidReadAt(value: string): boolean {
  if (!value) return true
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value)
  if (!match) return false
  const date = new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]))
  if (date.getFullYear() !== Number(match[1]) || date.getMonth() + 1 !== Number(match[2]) || date.getDate() !== Number(match[3])) return false
  return value <= today()
}

function defaultMeterType(): MeterKey | '' {
  if (props.waterEnabled) return 'water'
  if (props.elecEnabled) return 'elec'
  if (props.gasEnabled) return 'gas'
  return ''
}

function initialReading(room: RoomView, key: MeterKey): number {
  if (key === 'water') return room.initial_water || 0
  if (key === 'elec') return room.initial_elec || 0
  return room.initial_gas || 0
}

// 只有有限且非负的读数才算有效上期/底数；上期无效时回退房间底数，二者都无效则不拦截。
function validBaselineValue(raw: unknown): number | null {
  if (typeof raw !== 'number' || !Number.isFinite(raw) || raw < 0) return null
  return raw
}

function baselineFor(roomId: number, key: MeterKey, room?: RoomView | null): MeterBaseline | null {
  const targetRoom = room ?? roomById.value.get(roomId)
  if (!targetRoom) return null
  const prev = previousByRoom.value[roomId]
  if (prev) {
    const value = validBaselineValue(prev[key])
    if (value !== null) return { value, label: '上期 ' + formatValue(value, key), source: 'previous' }
  }
  const initial = validBaselineValue(initialReading(targetRoom, key))
  if (initial !== null) return { value: initial, label: '底数 ' + formatValue(initial, key), source: 'initial' }
  return null
}

function entryBaselineLabel(entry: StagedEntry): string {
  return baselineFor(entry.roomId, entry.meter)?.label ?? ''
}

// 上期记录自带的抄表日期（YYYY-MM-DD）；没有上期记录返回空串，有记录但旧数据没填日期显示「未填」。
function previousReadAt(roomId: number): string {
  const rec = previousByRoom.value[roomId]
  if (!rec) return ''
  const raw = (rec.read_at || '').trim()
  if (!raw) return '未填'
  return raw.slice(0, 10)
}

function entryPreviousReadAt(entry: StagedEntry): string {
  return previousReadAt(entry.roomId)
}

function entryBelowText(entry: StagedEntry): string {
  const baseline = baselineFor(entry.roomId, entry.meter)
  if (!baseline || entry.value >= baseline.value) return ''
  return '小于 ' + formatValue(Math.max(0, baseline.value - entry.value), entry.meter)
}

function invalidReadingMessage(key: MeterKey): string {
  return '请输入有效的' + METER_META[key].label + '读数（可为 0，不能为负数）'
}

function readingFormatError(key: MeterKey, rawText: string): string {
  const text = rawText.trim()
  if (!text) return ''
  const value = Number(text)
  if (!Number.isFinite(value) || value < 0) return invalidReadingMessage(key)
  return ''
}

function clearBelowConfirmState() {
  belowConfirmOpen.value = false
  belowConfirmDraft.value = null
  belowConfirmAction.value = { type: 'none' }
}

// 低于有效上期/底数时不直接写入已录，也不在输入中途弹窗打断；
// 等用户回车/下一间/切房/保存时再要求明确选择「重新录入」或「换表继续」。
function requestBelowConfirm(action: PendingAction): boolean {
  if (belowConfirmOpen.value) return true
  const draft = belowBaselineDraft.value
  if (!draft || isActiveBelowConfirmed.value) return false
  belowConfirmDraft.value = { ...draft }
  belowConfirmAction.value = action
  belowConfirmOpen.value = true
  return true
}

function handleBelowReselect() {
  const draft = belowConfirmDraft.value
  clearBelowConfirmState()
  if (draft) {
    entries.value = entries.value.filter((entry) => !(entry.roomId === draft.roomId && entry.value === draft.value && !entry.meterReplaced))
  }
  readingText.value = ''
  activeError.value = ''
  clearSaveMessages()
  focusReading()
}

function confirmBelowContinue() {
  const draft = belowConfirmDraft.value
  const action = belowConfirmAction.value
  clearBelowConfirmState()
  if (!draft) return
  if (selectedRoomId.value !== draft.roomId || meterType.value !== draft.meter) return
  const staged = entryMap.value.get(draft.roomId)
  if (staged) {
    staged.value = draft.value
    staged.status = 'idle'
    staged.error = ''
    staged.meterReplaced = true
  } else {
    entries.value.push({
      roomId: draft.roomId,
      meter: draft.meter,
      value: draft.value,
      status: 'idle',
      error: '',
      meterReplaced: true,
    })
  }
  activeError.value = ''
  clearSaveMessages()
  if (action.type === 'switch') onRoomChange(action.roomId)
  else if (action.type === 'next') goNextRoom()
  else if (action.type === 'save') void save()
}

function roomLabel(room: RoomView): string {
  // 房号前置：下拉框与已录列表在窄屏会截断长位置名，必须保证房号本身始终可见。
  const floorRaw = (room.floor || '').trim()
  const floorText = floorRaw ? (floorRaw.endsWith('层') ? floorRaw : floorRaw + '层') : ''
  const location = [room.community, room.building, room.unit, floorText].filter(Boolean).join(' ')
  return location ? room.room_no + ' · ' + location : room.room_no
}

function roomLabelOfId(roomId: number): string {
  const room = roomById.value.get(roomId)
  return room ? roomLabel(room) : `房间 ${roomId}`
}

function formatValue(value: number, key: MeterKey): string {
  return formatMeterNumber(value, key) + meterUnitSuffix(METER_META[key].unit)
}

function focusReading() {
  void nextTick(() => readingInputRef.value?.focus())
}

async function loadContext() {
  const token = ++loadToken
  loading.value = true
  loadError.value = ''
  currentByRoom.value = {}
  previousByRoom.value = {}
  if (!validPeriod(period.value)) {
    loadError.value = '账期无效，请返回后重新选择页面筛选账期'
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
  } catch (err) {
    if (token !== loadToken) return
    loadError.value = serverErrorMessage(err, '加载房间与已有读数失败，请检查网络后重试')
  } finally {
    if (token === loadToken) loading.value = false
  }
}

function resetForOpen() {
  clearBelowConfirmState()
  period.value = validPeriod(props.initialPeriod) ? props.initialPeriod : previousMonth()
  appliedPeriod.value = period.value
  pendingPeriod.value = ''
  readAt.value = today()
  readAtTouched.value = false
  meterType.value = defaultMeterType()
  pendingType.value = ''
  selectedRoomId.value = 0
  readingText.value = ''
  activeError.value = ''
  saveError.value = ''
  result.value = null
  entries.value = []
  currentByRoom.value = {}
  previousByRoom.value = {}
}

async function openModal() {
  resetForOpen()
  await loadContext()
}

watch(() => props.modelValue, (open) => {
  if (!open) {
    loadToken++
    clearBelowConfirmState()
    pendingType.value = ''
    pendingPeriod.value = ''
    return
  }
  void openModal()
}, { immediate: true })

function requestMeterType(key: MeterKey) {
  if (saving.value || loading.value || key === meterType.value) return
  if (entries.value.length > 0) {
    pendingType.value = key
    return
  }
  applyMeterType(key)
}

function confirmSwitchType() {
  if (!pendingType.value || saving.value) return
  const next = pendingType.value
  entries.value = []
  applyMeterType(next)
}

function applyMeterType(key: MeterKey) {
  clearBelowConfirmState()
  meterType.value = key
  pendingType.value = ''
  entries.value = []
  readingText.value = ''
  activeError.value = ''
  saveError.value = ''
  result.value = null
  if (selectedRoomId.value) focusReading()
}

function clearStagedForPeriod() {
  clearBelowConfirmState()
  pendingType.value = ''
  readAt.value = today()
  readAtTouched.value = false
  entries.value = []
  selectedRoomId.value = 0
  readingText.value = ''
  activeError.value = ''
  saveError.value = ''
  result.value = null
}

async function applyPeriod(next: string) {
  pendingPeriod.value = ''
  appliedPeriod.value = next
  clearStagedForPeriod()
  await loadContext()
}

async function onPeriodChange(next: string) {
  if (saving.value || loading.value) {
    period.value = appliedPeriod.value
    return
  }
  if (!validPeriod(next)) {
    period.value = appliedPeriod.value
    return
  }
  if (next === appliedPeriod.value) return
  if (entries.value.length > 0) {
    // 恢复显示原账期，等用户在确认条里明确选择后再切。
    period.value = appliedPeriod.value
    pendingPeriod.value = next
    return
  }
  await applyPeriod(next)
}

function cancelPendingPeriod() {
  pendingPeriod.value = ''
  period.value = appliedPeriod.value
}

async function confirmSwitchPeriod() {
  if (!pendingPeriod.value || saving.value) return
  const next = pendingPeriod.value
  period.value = next
  await applyPeriod(next)
}

function clearSaveMessages() {
  saveError.value = ''
  if (result.value) result.value = null
}

function onReadAtChange(value: string) {
  readAtTouched.value = true
  if (!isValidReadAt(value)) {
    saveError.value = '抄表时间格式不正确或晚于今天'
    return
  }
  clearSaveMessages()
}

function onRoomChange(nextId: number) {
  if (nextId === selectedRoomId.value) return
  if (nextId !== 0 && selectedRoomId.value && readingText.value.trim() !== '' && meterType.value) {
    const error = readingFormatError(meterType.value, readingText.value)
    if (error) {
      activeError.value = '请先修正或清空当前读数：' + error
      focusReading()
      return
    }
    if (requestBelowConfirm({ type: 'switch', roomId: nextId })) return
  }
  clearBelowConfirmState()
  selectedRoomId.value = nextId
  activeError.value = ''
  clearSaveMessages()
  if (nextId) {
    const staged = entryMap.value.get(nextId)
    readingText.value = staged ? String(staged.value) : ''
    focusReading()
  } else {
    readingText.value = ''
  }
}

function removeEntry(roomId: number) {
  entries.value = entries.value.filter((entry) => entry.roomId !== roomId)
  if (selectedRoomId.value === roomId) {
    readingText.value = ''
    activeError.value = ''
  }
  clearSaveMessages()
}

function onReadingInput(event: Event) {
  const target = event.target as HTMLInputElement
  readingText.value = target.value
  activeError.value = ''
  clearSaveMessages()
  const roomId = selectedRoomId.value
  if (!roomId || !meterType.value) return
  const text = readingText.value.trim()
  const staged = entryMap.value.get(roomId)
  if (text === '') {
    if (staged) removeEntry(roomId)
    return
  }
  const error = readingFormatError(meterType.value, text)
  if (error) {
    if (staged) entries.value = entries.value.filter((entry) => entry.roomId !== roomId)
    activeError.value = error
    return
  }
  const value = Number(text)
  const baseline = baselineFor(roomId, meterType.value)
  if (baseline && value < baseline.value) {
    // 等用户确认后再写入已录；输入过程中只显示红色提示，避免逐字输入被弹窗打断。
    if (staged) entries.value = entries.value.filter((entry) => entry.roomId !== roomId)
    return
  }
  if (staged) {
    staged.value = value
    staged.status = 'idle'
    staged.error = ''
    staged.meterReplaced = false
  } else {
    entries.value.push({ roomId, meter: meterType.value, value, status: 'idle', error: '', meterReplaced: false })
  }
}

function editEntry(roomId: number) {
  if (saving.value) return
  const staged = entryMap.value.get(roomId)
  if (!staged) return
  clearBelowConfirmState()
  selectedRoomId.value = roomId
  readingText.value = String(staged.value)
  activeError.value = ''
  pendingType.value = ''
  focusReading()
}

function goNextRoom() {
  if (saving.value || loading.value || !selectedRoomId.value) return
  const text = readingText.value.trim()
  if (text !== '' && meterType.value) {
    const error = readingFormatError(meterType.value, text)
    if (error) {
      activeError.value = error
      focusReading()
      return
    }
    if (requestBelowConfirm({ type: 'next' })) return
  }
  const list = rooms.value
  const currentIndex = roomIndexById.value.get(selectedRoomId.value) ?? -1
  let next: RoomView | undefined
  for (let step = 1; step < list.length; step++) {
    const candidate = list[(currentIndex + step + list.length) % list.length]
    if (!entryMap.value.has(candidate.id)) {
      next = candidate
      break
    }
  }
  if (!next) return
  selectedRoomId.value = next.id
  const staged = entryMap.value.get(next.id)
  readingText.value = staged ? String(staged.value) : ''
  activeError.value = ''
  clearSaveMessages()
  focusReading()
}

async function save() {
  if (saving.value || loading.value) return
  saveError.value = ''
  if (!validPeriod(period.value)) {
    saveError.value = '账期无效，请返回后重新选择页面筛选账期'
    return
  }
  if (!isValidReadAt(readAt.value)) {
    saveError.value = '抄表时间格式不正确或晚于今天'
    return
  }
  if (meterTypes.value.length === 0) {
    saveError.value = '当前台账未启用任何表种'
    return
  }
  if (selectedRoomId.value && readingText.value.trim() !== '' && meterType.value) {
    const error = readingFormatError(meterType.value, readingText.value)
    if (error) {
      activeError.value = error
      saveError.value = '当前读数无效，请修正或清空后再保存'
      focusReading()
      return
    }
    if (requestBelowConfirm({ type: 'save' })) return
  }
  if (entries.value.length === 0) {
    saveError.value = '请至少录入一间房间的读数'
    return
  }
  const items = orderedEntries.value
  for (const entry of items) {
    const baseline = baselineFor(entry.roomId, entry.meter)
    if (baseline && entry.value < baseline.value && !entry.meterReplaced) {
      // 兜底：历史残留或基线变化后出现未确认的倒挂条目，同样弹窗让用户确认换表。
      selectedRoomId.value = entry.roomId
      readingText.value = String(entry.value)
      activeError.value = ''
      if (requestBelowConfirm({ type: 'save' })) return
      saveError.value = '存在低于上期的读数，请确认是否换表后再保存'
      focusReading()
      return
    }
  }

  saving.value = true
  result.value = null
  let successCount = 0
  let failureCount = 0
  for (const entry of items) {
    entry.status = 'saving'
    entry.error = ''
  }
  try {
    for (const entry of items) {
      try {
        const existing = currentByRoom.value[entry.roomId]
        // 与页面「录入读数」一致：只覆盖本次填写的表种读数；已有记录默认保留抄表时间、
        // 备注与其他表种/账单金额（服务端 note 是整字段覆盖，所以要把原备注带回）。
        // 新记录写入所选抄表时间（默认今天）；已有记录只有在用户本次改选了抄表时间时才覆盖。
        const payload: Parameters<typeof upsertMeterRecord>[0] = {
          room_id: entry.roomId,
          period: period.value,
          note: existing?.note ?? '',
          check_previous: true,
          meter_replaced: entry.meterReplaced,
        }
        payload[entry.meter] = entry.value
        const applyReadAt = !existing || readAtTouched.value
        if (applyReadAt) payload.read_at = readAt.value
        const res = await upsertMeterRecord(payload)
        if (res.data?.code === 0) {
          entry.status = 'success'
          successCount++
          // 记住已保存后的最新记录：部分失败需重试时，再次修改已成功房间不能误当成新记录覆盖原抄表时间。
          const saved = res.data?.data as Partial<MeterContextRecord> | undefined
          currentByRoom.value = {
            ...currentByRoom.value,
            [entry.roomId]: {
              id: saved?.id ?? existing?.id ?? 0,
              room_id: entry.roomId,
              period: period.value,
              read_at: saved?.read_at ?? (applyReadAt ? readAt.value : existing?.read_at ?? ''),
              water: saved?.water ?? (entry.meter === 'water' ? entry.value : existing?.water ?? 0),
              elec: saved?.elec ?? (entry.meter === 'elec' ? entry.value : existing?.elec ?? 0),
              gas: saved?.gas ?? (entry.meter === 'gas' ? entry.value : existing?.gas ?? 0),
              note: saved?.note ?? existing?.note ?? '',
            },
          }
        } else {
          entry.status = 'error'
          entry.error = res.data?.message || '保存失败，请重试'
          failureCount++
        }
      } catch (err) {
        entry.status = 'error'
        entry.error = serverErrorMessage(err, '保存失败，请重试')
        failureCount++
      }
    }
    result.value = { successCount, failureCount }
    if (successCount > 0) emit('saved')
    if (failureCount === 0) {
      toast('连续抄表完成：保存 ' + successCount + ' 间')
      rememberMeterPeriod(period.value)
      saving.value = false
      close()
      return
    }
    toast('连续抄表完成：成功 ' + successCount + ' 间，失败 ' + failureCount + ' 间', 'error')
    entries.value = entries.value.filter((entry) => entry.status === 'error')
    const firstFailed = entries.value[0]
    if (firstFailed) {
      selectedRoomId.value = firstFailed.roomId
      readingText.value = String(firstFailed.value)
      activeError.value = ''
      focusReading()
    } else {
      selectedRoomId.value = 0
      readingText.value = ''
    }
  } finally {
    saving.value = false
  }
}

function close() {
  if (saving.value) return
  emit('update:modelValue', false)
}
</script>