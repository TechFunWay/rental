<template>
  <Modal
    :model-value="modelValue"
    :title="detailTitle"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <div v-if="record" class="space-y-3">
      <!-- 基本信息与账单状态 -->
      <div class="rounded-xl border border-border p-3 space-y-2.5">
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0">
            <div class="text-base font-semibold text-foreground">{{ record.room_no }}</div>
            <div class="text-[11px] text-muted-foreground mt-0.5 tabular-nums">
              账期 {{ record.period }} · 抄表时间 {{ record.read_at || '未记录' }}
            </div>
          </div>
          <span
            class="badge shrink-0"
            :class="record.bill_id ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-300' : 'bg-muted text-muted-foreground'"
          >{{ record.bill_id ? '已开票' : '未开票' }}</span>
        </div>
        <div class="grid grid-cols-2 gap-x-3 gap-y-2 text-xs">
          <div class="min-w-0">
            <div class="text-[11px] text-muted-foreground">本期账单</div>
            <div v-if="record.bill_id" class="text-foreground tabular-nums">
              ￥{{ formatMoney(record.bill_total) }}
              <span v-if="Math.abs(record.bill_extra) > 0.005" class="block text-[11px] text-brand-600 dark:text-brand-300">
                含其他 {{ record.bill_extra < 0 ? '-' : '' }}￥{{ formatMoney(Math.abs(record.bill_extra)) }}
              </span>
            </div>
            <div v-else class="text-muted-foreground">未开票</div>
          </div>
          <div class="min-w-0">
            <div class="text-[11px] text-muted-foreground">备注</div>
            <div class="text-foreground break-words">{{ record.note || '无' }}</div>
          </div>
        </div>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-3 gap-y-1 border-t border-border/70 pt-2 text-[11px] tabular-nums">
          <div class="min-w-0">
            <span class="text-muted-foreground">创建时间：</span>
            <span class="text-foreground">{{ formatDateTime(record.created_at) }}</span>
          </div>
          <div class="min-w-0">
            <span class="text-muted-foreground">更新时间：</span>
            <span class="text-foreground">{{ formatDateTime(record.updated_at) }}</span>
          </div>
        </div>
      </div>

      <!-- 表盘照片：详情里放大展示，点缩略图可看全屏大图 -->
      <div class="rounded-xl border border-border p-3 space-y-2">
        <div class="flex items-center justify-between gap-2">
          <span class="text-sm font-semibold text-foreground">表盘照片</span>
          <span class="text-[11px] text-muted-foreground tabular-nums">{{ photos.length }} 张</span>
        </div>
        <p class="text-[11px] text-muted-foreground">
          按房间 + 账期留档，点击缩略图可查看大图。
        </p>
        <div v-if="photosLoading" class="text-xs text-muted-foreground py-1">照片加载中…</div>
        <div v-else-if="photosError" class="text-xs text-destructive">{{ photosError }}</div>
        <div v-else-if="photoSections.length === 0" class="text-xs text-muted-foreground py-1">暂无表盘照片</div>
        <div v-else class="space-y-2.5">
          <PhotoWall
            v-for="section in photoSections"
            :key="section.key"
            :photos="section.photos"
            :thumbs="thumbs"
            :label="section.label"
            :max="section.max"
            :can-edit="false"
            size="large"
          />
        </div>
      </div>

      <!-- 各表种读数：上期、本次、用量与按账单金额 -->
      <div class="rounded-xl border border-border p-3 space-y-2">
        <div class="text-sm font-semibold text-foreground">表盘读数</div>
        <div v-for="row in meterRows" :key="row.key" class="rounded-lg bg-muted/50 px-2.5 py-2 space-y-1.5">
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs font-semibold text-foreground">{{ row.label }}</span>
            <span v-if="row.amount > 0" class="text-[11px] text-brand-600 dark:text-brand-300 tabular-nums">
              按账单金额 ￥{{ formatMoney(row.amount) }}
            </span>
          </div>
          <div class="grid grid-cols-3 gap-2 text-[11px]">
            <div class="min-w-0">
              <div class="text-muted-foreground">上期</div>
              <div class="text-foreground tabular-nums break-words">{{ formatMeterNumber(row.prev, row.key) }}{{ meterUnitSuffix(row.unit) }}</div>
            </div>
            <div class="min-w-0">
              <div class="text-muted-foreground">本次</div>
              <div class="text-foreground tabular-nums break-words">{{ formatMeterNumber(row.now, row.key) }}{{ meterUnitSuffix(row.unit) }}</div>
            </div>
            <div class="min-w-0">
              <div class="text-muted-foreground">本期用量</div>
              <div class="tabular-nums break-words" :class="row.backwards ? 'text-destructive' : 'text-foreground'">
                {{ formatMeterNumber(row.usage, row.key) }}{{ meterUnitSuffix(row.unit) }}
              </div>
            </div>
          </div>
          <p v-if="row.backwards" class="text-[11px] text-destructive">本次读数小于上期，用量按 0 计；如为换表请在备注说明。</p>
        </div>
      </div>

      <div class="flex gap-2 pt-1">
        <button type="button" class="btn-ghost flex-1" @click="close">关闭</button>
        <button v-if="canEdit" type="button" class="btn-brand flex-1" @click="emit('edit', record)">修改</button>
      </div>
    </div>
  </Modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'

import Modal from './Modal.vue'
import PhotoWall from './PhotoWall.vue'
import { fetchMeterPhotoBlob, getMeterPhotos, type MeterPhoto, type MeterRecord } from '../api/rental'
import { formatMeterNumber, formatMoney, meterUnitSuffix } from '../utils/meterDisplay'
import { formatDateTime } from '../utils/datetime'

const props = withDefaults(defineProps<{
  modelValue: boolean
  record: MeterRecord | null
  waterEnabled?: boolean
  elecEnabled?: boolean
  gasEnabled?: boolean
  canEdit?: boolean
}>(), {
  waterEnabled: true,
  elecEnabled: true,
  gasEnabled: true,
  canEdit: false,
})

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  edit: [record: MeterRecord]
}>()

const detailTitle = computed(() => props.record
  ? `抄表详情 · ${props.record.room_no} ${props.record.period}`
  : '抄表详情')

const meterRows = computed(() => {
  const r = props.record
  if (!r) return []
  const rows = [
    {
      key: 'water' as const, label: '水表', unit: '吨', enabled: props.waterEnabled,
      prev: r.prev_water, now: r.water, usage: r.usage_water, amount: r.bill_water_amount ?? 0,
    },
    {
      key: 'elec' as const, label: '电表', unit: '度', enabled: props.elecEnabled,
      prev: r.prev_elec, now: r.elec, usage: r.usage_elec, amount: r.bill_elec_amount ?? 0,
    },
    {
      key: 'gas' as const, label: '燃气表', unit: '方', enabled: props.gasEnabled,
      prev: r.prev_gas, now: r.gas, usage: r.usage_gas, amount: r.bill_gas_amount ?? 0,
    },
  ]
  return rows
    .filter((row) => row.enabled || row.now !== 0 || row.amount > 0)
    .map((row) => ({ ...row, backwards: row.now < row.prev }))
})

const photos = ref<MeterPhoto[]>([])
const thumbs = reactive<Record<number, string>>({})
const photosLoading = ref(false)
const photosError = ref('')
let photoToken = 0

function releaseThumbs() {
  for (const key of Object.keys(thumbs)) {
    URL.revokeObjectURL(thumbs[Number(key)])
    delete thumbs[Number(key)]
  }
}

function photoLabel(meter: string): string {
  if (meter === 'water') return '水表'
  if (meter === 'elec') return '电表'
  if (meter === 'gas') return '燃气表'
  if (meter.startsWith('custom_')) return '自定义表'
  return meter
}

const photoSections = computed(() => {
  const byMeter = new Map<string, MeterPhoto[]>()
  for (const p of photos.value) {
    const list = byMeter.get(p.meter) || []
    list.push(p)
    byMeter.set(p.meter, list)
  }
  // 启用的表即使还没传照片也显示空态；偏历史数据的停用表只在确实有照片时显示。
  const meterOrder = ['water', 'elec', 'gas']
  const enabledMap: Record<string, boolean> = {
    water: props.waterEnabled,
    elec: props.elecEnabled,
    gas: props.gasEnabled,
  }
  const keys = [
    ...meterOrder.filter((m) => enabledMap[m] || byMeter.has(m)),
    ...[...byMeter.keys()].filter((m) => !meterOrder.includes(m)),
  ]
  return keys.map((meter) => ({
    key: meter,
    label: photoLabel(meter),
    max: 6,
    photos: byMeter.get(meter) || [],
  }))
})

async function loadPhotos() {
  const token = ++photoToken
  releaseThumbs()
  photos.value = []
  photosError.value = ''
  const record = props.record
  if (!record) return
  photosLoading.value = true
  try {
    const res = await getMeterPhotos({ room_id: record.room_id, period: record.period })
    if (token !== photoToken) return
    if (res.data?.code !== 0) {
      photosError.value = res.data?.message || '加载照片失败'
      return
    }
    photos.value = (res.data?.data?.items || []) as MeterPhoto[]
    await Promise.all(photos.value.map(async (p) => {
      try {
        const blob = await fetchMeterPhotoBlob(p.id)
        if (token !== photoToken) return
        thumbs[p.id] = URL.createObjectURL(blob)
      } catch {
        // 单张缩略图失败不影响其余照片与详情信息展示
      }
    }))
  } catch {
    if (token === photoToken) photosError.value = '加载照片失败'
  } finally {
    if (token === photoToken) photosLoading.value = false
  }
}

function close() {
  emit('update:modelValue', false)
}

watch(
  () => [props.modelValue, props.record?.room_id, props.record?.period] as const,
  ([open]) => {
    if (open && props.record) {
      void loadPhotos()
    } else {
      photoToken++
      releaseThumbs()
      photos.value = []
      photosError.value = ''
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  photoToken++
  releaseThumbs()
})
</script>
