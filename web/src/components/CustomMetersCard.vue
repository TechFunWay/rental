<template>
  <!-- 自定义表（issue #10）：粉丝要「抄表里能增加别的表读数」，还要「共用表按人头分摊」。
       做成抄表页里的一张独立卡片：一房一表与跨房共用都在这里管，不挤占内置三表。 -->
  <div class="surface rounded-2xl p-3 sm:p-4 space-y-3">
    <div class="flex items-start justify-between gap-2 flex-wrap">
      <div>
        <h3 class="text-sm font-semibold text-foreground">自定义表</h3>
        <p class="text-[11px] text-muted-foreground mt-0.5">
          如「热水器电表」「公共水表」。可挂一间房，也可挂多间房共用、按在租人数分摊。
        </p>
      </div>
      <button v-if="canEdit" class="btn-ghost !py-1.5 !px-2.5 text-xs shrink-0" @click="openForm()">＋ 新增表</button>
    </div>

    <div v-if="!meters.length" class="text-[11px] text-muted-foreground py-2">
      还没有自定义表。内置的水/电/燃气表不用在这里加，这里只放额外的表。
    </div>

    <div v-for="m in meters" :key="m.id" class="rounded-xl border border-border p-2.5 space-y-2">
      <div class="flex items-center justify-between gap-2 flex-wrap">
        <div class="min-w-0">
          <div class="flex items-center gap-1.5 flex-wrap">
            <span class="text-sm font-medium text-foreground truncate">{{ m.name }}</span>
            <span class="text-[10px] px-1.5 py-0.5 rounded-full bg-muted text-muted-foreground">{{ m.unit }}</span>
            <span v-if="isShared(m)" class="text-[10px] px-1.5 py-0.5 rounded-full bg-brand-500/10 text-brand-600 dark:text-brand-300">
              共用 · {{ m.split_by_head ? '按人头' : '按房间' }}
            </span>
            <span v-if="!m.enabled" class="text-[10px] px-1.5 py-0.5 rounded-full bg-muted text-muted-foreground">已停用</span>
          </div>
          <p class="text-[11px] text-muted-foreground mt-0.5">
            <template v-if="isShared(m)">
              关联 {{ m.room_nos || '—' }}<span v-if="m.tenant_sum"> · 在租 {{ m.tenant_sum }} 人</span>
            </template>
            <template v-else>房间 {{ m.room_no || '—' }}</template>
            <span v-if="m.price > 0"> · {{ m.price }} 元/{{ m.unit }}</span>
            <span v-if="m.last_read"> · 上期 {{ formatMoney(m.last_read) }}</span>
          </p>
        </div>
        <div v-if="canEdit" class="flex items-center gap-1 shrink-0">
          <button class="btn-ghost !py-1 !px-2 text-[11px]" @click="openReading(m)">录读数</button>
          <button class="btn-ghost !py-1 !px-2 text-[11px]" @click="openForm(m)">改</button>
          <button class="btn-ghost !py-1 !px-2 text-[11px] text-destructive" @click="remove(m)">删</button>
        </div>
      </div>
    </div>

    <!-- 新增/编辑表 -->
    <Modal v-model="showForm" :title="form.id ? '编辑自定义表' : '新增自定义表'">
      <form class="space-y-3" novalidate @submit.prevent="save">
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">表名称</label>
          <input v-model="form.name" class="input-field" maxlength="20" placeholder="如 热水器电表 / 公共水表" required />
        </div>
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">单位</label>
            <input v-model="form.unit" class="input-field" maxlength="4" placeholder="度 / 吨 / 方" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">单价（元/单位）</label>
            <input v-model.number="form.price" type="number" :step="amountInputStep()" min="0" class="input-field" placeholder="0 = 只按金额" />
          </div>
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">关联收费项目（选填）</label>
          <input v-model="form.fee_key" class="input-field" placeholder="填了就能和收费项目对账，如 hotwater_elec" />
          <p class="text-[11px] text-muted-foreground mt-1">费用会以该表的名称并进账单明细。</p>
        </div>
        <div class="rounded-xl border border-border p-2.5 space-y-2">
          <div class="flex items-center justify-between">
            <span class="text-xs font-semibold text-muted-foreground">共用表（多间房分摊）</span>
            <label class="flex items-center gap-1.5 text-xs text-muted-foreground">
              <input v-model="shared" type="checkbox" class="rounded" />
              <span>是共用表</span>
            </label>
          </div>
          <template v-if="shared">
            <div class="max-h-40 overflow-auto space-y-1">
              <label v-for="r in rooms" :key="r.id" class="flex items-center gap-2 text-xs text-foreground px-1 py-0.5">
                <input type="checkbox" class="rounded" :value="r.id" v-model="form.room_ids" />
                <span>{{ roomLabel(r) }}</span>
              </label>
            </div>
            <label class="flex items-center gap-1.5 text-[11px] text-muted-foreground">
              <input v-model="form.split_by_head" type="checkbox" class="rounded" />
              <span>按在租人数分摊（不勾则按房间均分；空置房不参与）</span>
            </label>
          </template>
          <template v-else>
            <RoomSelect v-model.number="form.room_id" :rooms="rooms" placeholder="请选择房间" required />
          </template>
        </div>
        <label class="flex items-center gap-2 text-xs text-muted-foreground">
          <input v-model="form.enabled" type="checkbox" class="rounded" />
          <span>启用（停用后不再计入账单）</span>
        </label>
        <p v-if="err" class="text-sm text-destructive">{{ err }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showForm = false">取消</button>
          <button type="submit" class="btn-brand flex-1" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
        </div>
      </form>
    </Modal>

    <!-- 录读数 -->
    <Modal v-model="showReading" :title="`录入读数 · ${readingMeter?.name || ''}`">
      <form class="space-y-3" novalidate @submit.prevent="saveReading">
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">账期</label>
          <input v-model="reading.period" type="month" class="input-field" required @change="loadExistingReading" />
        </div>
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">本期读数（{{ readingMeter?.unit }}）</label>
            <input v-model.number="reading.now" type="number" step="any" min="0" class="input-field" placeholder="0" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">本期金额（元）</label>
            <input v-model.number="reading.amount" type="number" :step="amountInputStep()" min="0" class="input-field" placeholder="留空按单价算" />
          </div>
        </div>
        <p class="text-[11px] text-muted-foreground">
          填了金额就按金额计（官方账单场景），读数只作备注；留空则按「用量 × 单价」算。
        </p>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">抄表时间</label>
          <DateField v-model="reading.read_at" type="date" :max="todayDate()" />
          <p class="mt-1 text-[11px] text-muted-foreground">默认今天，可改回实际抄表日期。</p>
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">备注</label>
          <input v-model="reading.note" class="input-field" maxlength="100" placeholder="选填" />
        </div>
        <p v-if="err" class="text-sm text-destructive">{{ err }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showReading = false">取消</button>
          <button type="submit" class="btn-brand flex-1" :disabled="saving || readingLoading">{{ saving ? '保存中…' : (readingLoading ? '加载中…' : '保存') }}</button>
        </div>
      </form>
    </Modal>

    <ConfirmDialog
      v-model="confirm.show"
      title="删除自定义表"
      :message="confirm.message"
      confirm-type="danger"
      @confirm="confirm.action?.()"
    />
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from "vue"

import ConfirmDialog from "./ConfirmDialog.vue"
import DateField from "./DateField.vue"
import Modal from "./Modal.vue"
import RoomSelect from "./RoomSelect.vue"
import { amountInputStep, formatMoney } from "../utils/meterDisplay"
import {
  deleteCustomMeter, getCustomMeterReadings, getCustomMeters, saveCustomMeter, upsertCustomMeterReading,
  type CustomMeter, type RoomView,
} from "../api/rental"
import { toast } from "../utils/toast"

const props = defineProps<{
  rooms: RoomView[]
  canEdit: boolean
}>()
const emit = defineEmits<{ (e: "changed"): void }>()

const meters = ref<CustomMeter[]>([])
const saving = ref(false)
const readingLoading = ref(false)
const err = ref("")
const shared = ref(false)

const emptyForm = () => ({
  id: 0, name: "", unit: "度", fee_key: "", price: 0,
  room_id: 0, room_ids: [] as number[], split_by_head: true, enabled: true, sort: 0,
})
const form = reactive(emptyForm())
const showForm = ref(false)

const showReading = ref(false)
const readingMeter = ref<CustomMeter | null>(null)
const reading = reactive({ period: "", now: 0, amount: 0, note: "", read_at: "" })

function todayDate(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`
}

const confirm = reactive({ show: false, message: "", action: null as null | (() => Promise<void>) })

function isShared(m: CustomMeter) {
  return (m.room_ids || []).length > 0
}

function roomLabel(r: RoomView) {
  return [r.community, r.building, r.unit, r.floor ? r.floor + "层" : "", r.room_no].filter(Boolean).join(" ")
}

async function load() {
  const res = await getCustomMeters()
  if (res.data?.code === 0) meters.value = (res.data.data || []) as CustomMeter[]
}

function openForm(m?: CustomMeter) {
  err.value = ""
  Object.assign(form, emptyForm())
  if (m) {
    Object.assign(form, {
      id: m.id, name: m.name, unit: m.unit, fee_key: m.fee_key || "", price: m.price,
      room_id: m.room_id || 0, room_ids: [...(m.room_ids || [])],
      split_by_head: m.split_by_head !== false, enabled: m.enabled !== false, sort: m.sort || 0,
    })
    shared.value = isShared(m)
  } else {
    shared.value = false
  }
  showForm.value = true
}

async function save() {
  err.value = ""
  if (!form.name.trim()) {
    err.value = "请填写表名称"
    return
  }
  if (!shared.value && !form.room_id) {
    err.value = "请选择关联房间"
    return
  }
  if (shared.value && form.room_ids.length === 0) {
    err.value = "共用表至少要选一间房"
    return
  }
  saving.value = true
  try {
    const payload = {
      ...form,
      room_ids: shared.value ? form.room_ids : [],
      room_id: shared.value ? 0 : form.room_id,
    }
    const res = await saveCustomMeter(payload)
    if (res.data?.code === 0) {
      showForm.value = false
      toast("已保存")
      await load()
      emit("changed")
    } else {
      err.value = res.data?.message || "保存失败"
    }
  } catch {
    err.value = "保存失败，请重试"
  } finally {
    saving.value = false
  }
}

function remove(m: CustomMeter) {
  confirm.message = `删除「${m.name}」？它的读数记录也会一并删除，已开出的账单金额不受影响。`
  confirm.action = async () => {
    const res = await deleteCustomMeter(m.id)
    if (res.data?.code === 0) {
      toast("已删除")
      await load()
      emit("changed")
    } else {
      toast(res.data?.message || "删除失败")
    }
    confirm.show = false
  }
  confirm.show = true
}

function openReading(m: CustomMeter) {
  err.value = ""
  readingMeter.value = m
  const d = new Date()
  reading.period = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`
  reading.now = 0
  reading.amount = 0
  reading.note = ""
  reading.read_at = todayDate()
  showReading.value = true
  void loadExistingReading()
}

// 打开/切换账期时把已有读数带回来，避免“只改金额”把原读数覆盖成 0。
async function loadExistingReading() {
  if (!readingMeter.value || !reading.period) return
  readingLoading.value = true
  try {
    const res = await getCustomMeterReadings({ meter_id: readingMeter.value.id, period: reading.period })
    const rows = (res.data?.code === 0 ? res.data.data : []) as Array<{ now: number; amount: number; note: string; read_at?: string }>
    const old = rows[0]
    reading.now = old?.now ?? 0
    reading.amount = old?.amount ?? 0
    reading.note = old?.note ?? ''
    reading.read_at = old?.read_at || todayDate()
  } finally {
    readingLoading.value = false
  }
}

async function saveReading() {
  if (!readingMeter.value || readingLoading.value) return
  err.value = ""
  if (!reading.period) {
    err.value = "请选择账期"
    return
  }
  saving.value = true
  try {
    const res = await upsertCustomMeterReading({
      meter_id: readingMeter.value.id,
      period: reading.period,
      now: Number(reading.now) || 0,
      amount: Number(reading.amount) || 0,
      note: reading.note,
      read_at: reading.read_at,
    })
    if (res.data?.code === 0) {
      showReading.value = false
      toast("已保存读数")
      await load()
      emit("changed")
    } else {
      err.value = res.data?.message || "保存失败"
    }
  } catch {
    err.value = "保存失败，请重试"
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>
