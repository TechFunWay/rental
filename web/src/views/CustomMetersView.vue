<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="自定义表抄表记录" description="热水器电表、公共水表等自定义表的读数台账：按表查看、录入、导出，并可按表下的房间批量开票">
      <template #actions>
        <button class="btn-ghost" @click="router.push('/admin/meters')">返回水电气抄表</button>
      </template>
    </PageHeader>

    <FilterPanel :summary="summary" :active-count="activeCount">
      <div class="flex flex-wrap items-center gap-3">
        <select v-model.number="meterID" class="input-field !py-2 !w-[220px]" @change="loadReadings">
          <option :value="0">请选择自定义表</option>
          <option v-for="m in meters" :key="m.id" :value="m.id">{{ m.name }}（{{ m.unit || '单位' }}）</option>
        </select>
        <DateField v-model="periodFrom" type="month" class="!py-2 !w-[140px]" placeholder="账期开始" />
        <span class="text-xs text-muted-foreground shrink-0">至</span>
        <DateField v-model="periodTo" type="month" class="!py-2 !w-[140px]" placeholder="账期结束" />
        <button class="btn-brand !py-2" @click="loadReadings">查询</button>
        <button type="button" class="btn-ghost !py-2" @click="resetFilters">重置</button>
      </div>
    </FilterPanel>

    <div class="surface rounded-2xl overflow-visible">
      <ListActionBar>
        <button v-if="canEdit" class="btn-ghost" :disabled="!currentMeter" @click="openForm()">录入读数</button>
        <button class="btn-ghost" :disabled="!rows.length" @click="doExport()">导出</button>
        <ExportFieldsButton kind="custom-meters" :disabled="!rows.length" @export="(fields) => doExport(fields)" />
        <button v-if="canEdit && canBill" class="btn-brand" :disabled="!currentMeter" @click="openBatchBill">批量开票</button>
        <button
          v-if="canFull && selectedCount > 0"
          class="btn-ghost text-destructive"
          :disabled="batchRunning"
          @click="batchDeleteSelected"
        >批量删除（已选 {{ selectedCount }}）</button>
        <span v-if="selectedCount > 0" class="inline-flex items-center gap-2 text-xs text-muted-foreground">
          已选 {{ selectedCount }} 条
          <button type="button" class="!p-0 !text-[11px] text-brand-600 hover:underline dark:text-brand-300" @click="clearSelection">清空</button>
        </span>
        <span class="ml-auto text-xs text-muted-foreground hidden sm:block">
          金额填了按金额收，否则按（本期-上期）× 单价
        </span>
      </ListActionBar>

      <div class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="border-b border-border text-left text-xs text-muted-foreground">
              <th v-if="canFull" class="py-2.5 px-2 text-center">
                <SelectionCheckbox label="选择本页全部读数" :checked="allPageSelected" :indeterminate="somePageSelected" @change="toggleAllPage" />
              </th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">账期</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">本期读数</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">上期读数</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">用量</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">单价（元/{{ currentMeter?.unit || '单位' }}）</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">分摊人数</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">本期金额（元）</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">抄表时间</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">备注</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">照片</th>
              <th class="py-2.5 px-3 font-medium whitespace-nowrap">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="loading"><td :colspan="canFull ? 12 : 11" class="py-8 text-center text-muted-foreground">加载中…</td></tr>
            <tr v-else-if="!currentMeter"><td :colspan="canFull ? 12 : 11" class="py-8 text-center text-muted-foreground">请先选择一个自定义表</td></tr>
            <tr v-else-if="!filteredRows.length"><td :colspan="canFull ? 12 : 11" class="py-8 text-center text-muted-foreground">该表暂无读数记录</td></tr>
            <tr v-for="r in filteredRows" :key="r.id" class="border-b border-border/60" :class="isSelected(r.id) ? 'bg-brand-500/[0.06]' : ''">
              <td v-if="canFull" class="py-2.5 px-2 text-center">
                <SelectionCheckbox :label="`选择 ${r.period} 读数`" :checked="isSelected(r.id)" @change="toggle(r.id)" />
              </td>
              <td class="py-2.5 px-3 whitespace-nowrap">{{ r.period }}</td>
              <td class="py-2.5 px-3 tabular-nums whitespace-nowrap">{{ num(r.now) }}</td>
              <td class="py-2.5 px-3 tabular-nums text-muted-foreground whitespace-nowrap">{{ num(r.last) }}</td>
              <td class="py-2.5 px-3 tabular-nums whitespace-nowrap">{{ num(Math.max(0, r.now - r.last)) }}</td>
              <td class="py-2.5 px-3 tabular-nums text-muted-foreground whitespace-nowrap">{{ num(currentMeter?.price || 0) }}</td>
              <td class="py-2.5 px-3 tabular-nums text-muted-foreground whitespace-nowrap" :title="allocTitle(r)">{{ allocSummary(r) }}</td>
              <td class="py-2.5 px-3 tabular-nums whitespace-nowrap">{{ money(rowAmount(r)) }}</td>
              <td class="py-2.5 px-3 text-muted-foreground whitespace-nowrap">{{ r.read_at || '—' }}</td>
              <td class="py-2.5 px-3 max-w-[200px] truncate" :title="r.note">{{ r.note || '—' }}</td>
              <td class="py-2.5 px-3 whitespace-nowrap">
                <button class="text-brand-600 hover:underline dark:text-brand-300" @click="openPhotos(r)">照片 {{ photoCounts[r.period] || '' }}</button>
              </td>
              <td class="py-2.5 px-3 whitespace-nowrap">
                <button v-if="canEdit" class="text-brand-600 hover:underline dark:text-brand-300 mr-3" @click="openForm(r)">编辑</button>
                <button v-if="canFull" class="text-rose-500 hover:underline" @click="askDelete(r)">删除</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 录入/编辑读数 -->
    <Modal v-model="showForm" :title="form.id ? '修改读数' : '录入读数'">
      <form class="space-y-3" @submit.prevent="saveReading">
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">账期 *</label>
            <DateField v-model="form.period" type="month" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">抄表时间（选填）</label>
            <DateField v-model="form.read_at" type="date" placeholder="没记就留空" :max="todayDate()" />
          </div>
        </div>
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">本期读数（{{ currentMeter?.unit || '单位' }}）</label>
            <input v-model.number="form.now" type="number" step="0.01" min="0" class="input-field" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">本期金额（元，选填）</label>
            <input v-model.number="form.amount" type="number" step="0.01" min="0" class="input-field" placeholder="填了按金额收" />
          </div>
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">备注</label>
          <input v-model="form.note" type="text" class="input-field" placeholder="选填" />
        </div>
        <div v-if="form.id && editingReading" class="rounded-lg bg-muted/50 px-3 py-2 text-[11px] text-muted-foreground space-y-0.5 tabular-nums">
          <div>创建时间：<span class="text-foreground">{{ formatDateTime(editingReading.created_at) }}</span></div>
          <div>更新时间：<span class="text-foreground">{{ formatDateTime(editingReading.updated_at) }}</span></div>
        </div>
        <p v-if="formError" class="text-xs text-rose-500">{{ formError }}</p>
        <div class="flex justify-end gap-2 pt-1">
          <button type="button" class="btn-ghost" @click="showForm = false">取消</button>
          <button type="submit" class="btn-brand" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
        </div>
      </form>
    </Modal>

    <!-- 照片 -->
    <Modal v-model="showPhotos" :title="photoTitle">
      <div class="space-y-3">
        <div v-if="canEdit" class="flex items-center gap-3">
          <input ref="fileInput" type="file" accept="image/*" multiple class="hidden" @change="onPickPhotos" />
          <button class="btn-ghost" @click="fileInput?.click()">上传照片</button>
          <span class="text-xs text-muted-foreground">图片自动压缩，单张 \u2264 20MB，最多 6 张</span>
        </div>
        <p v-if="!photoList.length" class="text-sm text-muted-foreground py-4 text-center">暂无照片</p>
        <div class="grid grid-cols-3 gap-2">
          <div v-for="p in photoList" :key="p.id" class="relative rounded-lg overflow-hidden border border-border">
            <img :src="photoUrls[p.id] || ''" class="h-24 w-full object-cover" alt="表盘照片" />
            <button v-if="canEdit" class="absolute top-1 right-1 rounded bg-black/60 text-white text-xs px-1.5 py-0.5" @click="removePhoto(p.id)">删除</button>
          </div>
        </div>
      </div>
    </Modal>

    <!-- 批量开票 -->
    <Modal v-model="showBatchBill" title="批量开票">
      <div class="space-y-3">
        <p class="text-sm text-muted-foreground">
          按当前自定义表关联的房间，为所选账期生成账单。已存在账单的房间会自动跳过。
        </p>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">账期 *</label>
          <DateField v-model="billPeriod" type="month" />
        </div>
        <p class="text-xs text-muted-foreground">关联房间：{{ billRooms.length }} 间</p>
        <div class="flex justify-end gap-2">
          <button class="btn-ghost" @click="showBatchBill = false">取消</button>
          <button class="btn-brand" :disabled="!billPeriod || !billRooms.length || billing" @click="runBatchBill">
            {{ billing ? '开票中…' : '确认开票' }}
          </button>
        </div>
      </div>
    </Modal>

    <ConfirmDialog v-model="confirmState.show" title="删除读数" :message="confirmState.message" confirm-type="danger" @confirm="confirmState.action?.()" />
    <ConfirmDialog
      v-model="batchConfirm.show"
      :title="batchConfirm.title"
      :message="batchConfirm.message"
      :confirm-text="batchConfirm.confirmText"
      :confirm-type="batchConfirm.danger ? 'danger' : 'primary'"
      @confirm="confirmBatch"
    />
    <BatchResultModal
      v-model="batchResult.show"
      :title="batchResult.title"
      :action="batchResult.action"
      :unit="batchResult.unit"
      :total="batchResult.total"
      :success-count="batchResult.success"
      :failed="batchResult.failed"
    />
  </div>
</template>

<script setup lang="ts">
import { formatDateTime, todayDate } from '../utils/datetime'
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import PageHeader from '../components/PageHeader.vue'
import FilterPanel from '../components/FilterPanel.vue'
import ListActionBar from '../components/ListActionBar.vue'
import DateField from '../components/DateField.vue'
import Modal from '../components/Modal.vue'
import ExportFieldsButton from '../components/ExportFieldsButton.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import BatchResultModal from '../components/BatchResultModal.vue'
import SelectionCheckbox from '../components/SelectionCheckbox.vue'
import { useTableSelection } from '../composables/useTableSelection'
import { batchResultOf, useBatchAction } from '../composables/useBatchAction'
import { useLedgerStore } from '../stores/ledger'
import { toast } from '../utils/toast'
import {
  batchDeleteCustomMeterReadings, exportCustomMeterReadings,
  getCustomMeters, getCustomMeterReadings, upsertCustomMeterReading, deleteCustomMeterReading,
  getCustomMeterAllocations, getMeterPhotos, uploadMeterPhotos, deleteMeterPhoto, fetchMeterPhotoBlob,
  generateBillsForRooms, type CustomMeter, type CustomMeterAllocation, type CustomMeterReading, type MeterPhoto,
} from '../api/rental'

const router = useRouter()
const ledgerStore = useLedgerStore()
const canEdit = computed(() => ledgerStore.canEdit('meters'))
const canFull = computed(() => ledgerStore.canFull('meters'))
const canBill = computed(() => ledgerStore.canEdit('bills'))

const meters = ref<CustomMeter[]>([])
const meterID = ref(0)
const periodFrom = ref('')
const periodTo = ref('')
const rows = ref<CustomMeterReading[]>([])
const allocations = ref<CustomMeterAllocation[]>([])
const loading = ref(false)
const photoCounts = reactive<Record<string, number>>({})
const currentMeter = computed(() => meters.value.find((m) => m.id === meterID.value) || null)
const allocByPeriod = computed(() => {
  const map: Record<string, CustomMeterAllocation> = {}
  for (const a of allocations.value) map[a.period] = a
  return map
})

function allocSummary(r: CustomMeterReading) {
  const a = allocByPeriod.value[r.period]
  if (!a) return '—'
  if (a.split_by_head) return a.total_heads > 0 ? `共 ${a.total_heads} 人` : '—'
  return `按房间 · ${a.shares?.length || a.room_ids?.length || 0} 间`
}
function allocTitle(r: CustomMeterReading) {
  const a = allocByPeriod.value[r.period]
  if (!a) return '开票后生成分摊快照'
  if (a.split_by_head) {
    if (!a.total_heads) return '旧分摊快照未记录人数'
    return (a.shares || []).map((s) => `${s.room_no || ('房间' + s.room_id)} ${s.heads}/${a.total_heads} 人`).join(' · ')
  }
  return (a.shares || []).map((s) => `${s.room_no || ('房间' + s.room_id)} ${money(s.amount)} 元`).join(' · ')
}

const summary = computed(() => currentMeter.value ? currentMeter.value.name : '未选择自定义表')
const activeCount = computed(() => (meterID.value ? 1 : 0) + (periodFrom.value ? 1 : 0) + (periodTo.value ? 1 : 0))

const filteredRows = computed(() => rows.value.filter((r) => {
  if (periodFrom.value && r.period < periodFrom.value) return false
  if (periodTo.value && r.period > periodTo.value) return false
  return true
}))
// 列表勾选（2026-12-25）：跨筛选保留，批量删除按勾选提交，删后重算受影响表的上期链。
const { selectedIds, selectedCount, allPageSelected, somePageSelected, isSelected, toggle, toggleAllPage, clear: clearSelection } = useTableSelection(filteredRows)

function num(v: number | undefined | null) { return Number(v || 0).toFixed(2).replace(/\.00$/, '') }
function money(v: number) { return Number(v || 0).toFixed(2) }
function rowAmount(r: CustomMeterReading) {
  if ((r.amount || 0) > 0) return r.amount
  const price = currentMeter.value?.price || 0
  return Math.max(0, (r.now || 0) - (r.last || 0)) * price
}

async function loadMeters() {
  const res = await getCustomMeters()
  meters.value = (res.data?.code === 0 ? (res.data.data || []) : []) as CustomMeter[]
  if (!meterID.value && meters.value.length) meterID.value = meters.value[0].id
}

async function loadReadings() {
  clearSelection()
  if (!meterID.value) { rows.value = []; allocations.value = []; return }
  loading.value = true
  try {
    const res = await getCustomMeterReadings({ meter_id: meterID.value })
    rows.value = (res.data?.code === 0 ? (res.data.data || []) : []) as CustomMeterReading[]
    try {
      const allocRes = await getCustomMeterAllocations({ meter_id: meterID.value })
      allocations.value = (allocRes.data?.code === 0 ? (allocRes.data.data || []) : []) as CustomMeterAllocation[]
    } catch { allocations.value = [] }
    await loadPhotoCounts()
  } catch {
    toast('读取自定义表读数失败', 'error')
  } finally {
    loading.value = false
  }
}

function resetFilters() { periodFrom.value = ''; periodTo.value = ''; loadReadings() }

// ---- 录入/编辑 ----
const showForm = ref(false)
const saving = ref(false)
const formError = ref('')
const form = reactive({ id: 0, period: '', now: 0, amount: 0, read_at: '', note: '' })
const editingReading = ref<CustomMeterReading | null>(null)
function openForm(r?: CustomMeterReading) {
  formError.value = ''
  if (r) {
    editingReading.value = r
    Object.assign(form, { id: r.id, period: r.period, now: r.now, amount: r.amount, read_at: r.read_at || '', note: r.note || '' })
  } else {
    editingReading.value = null
    const now = new Date()
    const prev = new Date(now.getFullYear(), now.getMonth() - 1, 1)
    form.id = 0
    form.period = `${prev.getFullYear()}-${String(prev.getMonth() + 1).padStart(2, '0')}`
    form.now = 0
    form.amount = 0
    form.read_at = todayDate()
    form.note = ''
  }
  showForm.value = true
}
async function saveReading() {
  formError.value = ''
  if (!form.period) { formError.value = '请选择账期'; return }
  if (form.read_at && form.read_at > todayDate()) { formError.value = '抄表时间不能晚于今天'; return }
  saving.value = true
  try {
    await upsertCustomMeterReading({ meter_id: meterID.value, period: form.period, now: Number(form.now) || 0, amount: Number(form.amount) || 0, read_at: form.read_at, note: form.note })
    toast('已保存读数')
    showForm.value = false
    await loadReadings()
  } catch (err: any) {
    formError.value = err?.response?.data?.message || '保存失败'
  } finally {
    saving.value = false
  }
}

// ---- 删除 ----
const confirmState = reactive<{ show: boolean; message: string; action?: () => void }>({ show: false, message: '' })
function askDelete(r: CustomMeterReading) {
  confirmState.message = `确定删除 ${r.period} 的读数吗？`
  confirmState.action = async () => {
    try { await deleteCustomMeterReading(r.id); toast('已删除'); await loadReadings() } catch { toast('删除失败', 'error') }
  }
  confirmState.show = true
}

// ---------- 批量删除读数（2026-12-25 用户需求） ----------
const { confirm: batchConfirm, result: batchResult, running: batchRunning, execute: runBatch, confirmRun: confirmBatch } = useBatchAction()

function batchDeleteSelected() {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  runBatch({
    title: '批量删除读数结果',
    action: '删除',
    unit: '条',
    confirmMessage: `确定删除选中的 ${ids.length} 条读数？删除后会按账期重算该自定义表后续的「上期读数」；已不存在或无权删除的记录会跳过并说明原因。`,
    danger: true,
    run: async () => batchResultOf(await batchDeleteCustomMeterReadings(ids)),
    onDone: async () => {
      await loadReadings()
    },
  })
}

// ---- 导出 ----
// 2026-12-16：列表里有、导出里漏掉的分摊方式/人数/明细与照片数一并导出。
function allocExportCells(r: CustomMeterReading): string[] {
  const a = allocByPeriod.value[r.period]
  if (!a) return ['', '', '', String(photoCounts[r.period] || 0)]
  const mode = a.split_by_head ? '按人头' : '按房间'
  const heads = a.total_heads > 0 ? String(a.total_heads) : ''
  const detail = a.split_by_head
    ? (a.shares || []).map((s) => `${s.room_no || ('房间' + s.room_id)} ${s.heads}/${a.total_heads} 人`).join('；')
    : (a.shares || []).map((s) => `${s.room_no || ('房间' + s.room_id)} ${money(s.amount)} 元`).join('；')
  return [mode, heads, detail, String(photoCounts[r.period] || 0)]
}
async function doExport(fields?: string[]) {
  const allHeader = ['账期', '本期读数', '上期读数', '用量', '单价', '本期金额', '抄表时间', '备注', '分摊方式', '分摊人数', '分摊明细', '照片数', '创建时间', '更新时间']
  const allLines = filteredRows.value.map((r) => [
    r.period,
    num(r.now),
    num(r.last),
    num(Math.max(0, r.now - r.last)),
    num(currentMeter.value?.price || 0),
    money(rowAmount(r)),
    r.read_at || '',
    (r.note || '').replace(/[\r\n]/g, ' '),
    ...allocExportCells(r),
    formatDateTime(r.created_at, ''),
    formatDateTime(r.updated_at, ''),
  ].map((v) => String(v ?? '')))
  let header = allHeader
  let lines = allLines
  if (fields?.length) {
    const indexes = allHeader.map((h, i) => (fields.includes(h) ? i : -1)).filter((i) => i >= 0)
    header = indexes.map((i) => allHeader[i])
    lines = allLines.map((row) => indexes.map((i) => row[i] ?? ''))
  }
  try {
    await exportCustomMeterReadings({ meter_name: currentMeter.value?.name || '自定义表', columns: header, rows: lines })
  } catch {
    toast('导出失败，请重试', 'error')
  }
}

// ---- 批量开票 ----
const showBatchBill = ref(false)
const billPeriod = ref('')
const billing = ref(false)
const billRooms = computed<number[]>(() => {
  const m = currentMeter.value
  if (!m) return []
  return (m.room_ids && m.room_ids.length ? m.room_ids : (m.room_id ? [m.room_id] : []))
})
function openBatchBill() {
  billPeriod.value = periodFrom.value || periodTo.value || ''
  showBatchBill.value = true
}
async function runBatchBill() {
  billing.value = true
  try {
    const res = await generateBillsForRooms(billPeriod.value, billRooms.value)
    const d = res.data?.data || {}
    toast(`开票完成：新建 ${d.created || 0}，跳过 ${d.skipped || 0}，失败 ${d.failed || 0}`)
    showBatchBill.value = false
  } catch (err: any) {
    toast(err?.response?.data?.message || '批量开票失败')
  } finally {
    billing.value = false
  }
}

// ---- 照片 ----
const showPhotos = ref(false)
const photoRecord = ref<CustomMeterReading | null>(null)
const photoList = ref<MeterPhoto[]>([])
const photoUrls = reactive<Record<number, string>>({})
const fileInput = ref<HTMLInputElement | null>(null)
const photoTitle = computed(() => photoRecord.value ? `${currentMeter.value?.name || ''} · ${photoRecord.value.period} 照片` : '表盘照片')
const anchorRoomId = computed(() => billRooms.value[0] || 0)
const customPhotoKey = computed(() => `custom_${meterID.value}` as any)

async function loadPhotoCounts() {
  if (!anchorRoomId.value) return
  try {
    const res = await getMeterPhotos({ room_id: anchorRoomId.value, meter: customPhotoKey.value })
    const items = (res.data?.data?.items || res.data?.data || []) as MeterPhoto[]
    for (const key of Object.keys(photoCounts)) delete photoCounts[key]
    for (const p of items) {
      photoCounts[p.period] = (photoCounts[p.period] || 0) + 1
    }
  } catch { /* 照片统计失败不影响列表 */ }
}
async function openPhotos(r: CustomMeterReading) {
  photoRecord.value = r
  showPhotos.value = true
  await refreshPhotos()
}
async function refreshPhotos() {
  if (!anchorRoomId.value) return
  const res = await getMeterPhotos({ room_id: anchorRoomId.value, period: photoRecord.value?.period, meter: customPhotoKey.value })
  photoList.value = (res.data?.data?.items || res.data?.data || []) as MeterPhoto[]
  for (const p of photoList.value) {
    if (!photoUrls[p.id]) {
      try { const blob = await fetchMeterPhotoBlob(p.id); photoUrls[p.id] = URL.createObjectURL(blob) } catch { /* ignore */ }
    }
  }
  await loadPhotoCounts()
}
async function onPickPhotos(e: Event) {
  const files = Array.from((e.target as HTMLInputElement).files || [])
  if (!files.length || !photoRecord.value) return
  try {
    await uploadMeterPhotos(anchorRoomId.value, files, photoRecord.value.period, customPhotoKey.value)
    toast('照片已上传')
    await refreshPhotos()
  } catch (err: any) {
    toast(err?.response?.data?.message || '上传失败')
  } finally {
    if (fileInput.value) fileInput.value.value = ''
  }
}
async function removePhoto(id: number) {
  try { await deleteMeterPhoto(id); toast('已删除照片'); await refreshPhotos() } catch { toast('删除失败', 'error') }
}

onMounted(async () => {
  try { await loadMeters(); await loadReadings() } catch { toast('加载自定义表失败', 'error') }
})
</script>
