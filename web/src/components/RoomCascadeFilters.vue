<template>
  <div class="flex min-w-0 flex-wrap items-center gap-2">
    <select
      :value="modelValue.community"
      aria-label="区域筛选"
      class="input-field !py-2 !w-auto min-w-0 max-w-full sm:max-w-[150px]"
      @change="changeCommunity"
    >
      <option value="">全部区域</option>
      <option v-for="community in communities" :key="community" :value="community">{{ community }}</option>
    </select>
    <select
      :value="modelValue.building"
      aria-label="楼栋筛选"
      class="input-field !py-2 !w-auto min-w-0 max-w-full sm:max-w-[130px]"
      @change="changeBuilding"
    >
      <option value="">全部楼栋</option>
      <option v-for="building in buildings" :key="building" :value="building">{{ building }}</option>
    </select>
    <select
      :value="modelValue.unit"
      aria-label="单元筛选"
      class="input-field !py-2 !w-auto min-w-0 max-w-full sm:max-w-[120px]"
      @change="changeUnit"
    >
      <option value="">全部单元</option>
      <option v-for="unit in units" :key="unit" :value="unit">{{ unit }}</option>
    </select>
    <select
      :value="modelValue.floor"
      aria-label="楼层筛选"
      class="input-field !py-2 !w-auto min-w-0 max-w-full sm:max-w-[110px]"
      @change="changeFloor"
    >
      <option value="">全部楼层</option>
      <option v-for="floor in floors" :key="floor" :value="floor">{{ floor }}</option>
    </select>
    <RoomSelect
      :model-value="modelValue.roomId"
      :rooms="roomOptions"
      allow-all
      placeholder="全部房源"
      class="w-full sm:w-auto sm:max-w-[220px]"
      @update:model-value="changeRoom"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import type { RoomView } from '../api/rental'
import type { RoomCascadeValue } from '../utils/roomCascade'
import RoomSelect from './RoomSelect.vue'

const props = defineProps<{
  modelValue: RoomCascadeValue
  rooms: RoomView[]
}>()

const emit = defineEmits<{
  'update:modelValue': [value: RoomCascadeValue]
}>()

function unique(values: Array<string | null | undefined>): string[] {
  return [...new Set(values.map((value) => String(value || '').trim()).filter(Boolean))].sort((a, b) => a.localeCompare(b, 'zh-CN', { numeric: true }))
}

const communities = computed(() => unique(props.rooms.map((room) => room.community)))
const buildings = computed(() => unique(props.rooms
  .filter((room) => !props.modelValue.community || room.community === props.modelValue.community)
  .map((room) => room.building)))
const units = computed(() => unique(props.rooms
  .filter((room) => (!props.modelValue.community || room.community === props.modelValue.community)
    && (!props.modelValue.building || room.building === props.modelValue.building))
  .map((room) => room.unit)))
const floors = computed(() => unique(props.rooms
  .filter((room) => (!props.modelValue.community || room.community === props.modelValue.community)
    && (!props.modelValue.building || room.building === props.modelValue.building)
    && (!props.modelValue.unit || room.unit === props.modelValue.unit))
  .map((room) => room.floor)))
const roomOptions = computed(() => props.rooms.filter((room) =>
  (!props.modelValue.community || room.community === props.modelValue.community)
  && (!props.modelValue.building || room.building === props.modelValue.building)
  && (!props.modelValue.unit || room.unit === props.modelValue.unit)
  && (!props.modelValue.floor || room.floor === props.modelValue.floor),
))

function update(patch: Partial<RoomCascadeValue>) {
  emit('update:modelValue', { ...props.modelValue, ...patch })
}

function changeCommunity(event: Event) {
  update({ community: (event.target as HTMLSelectElement).value, building: '', unit: '', floor: '', roomId: 0 })
}

function changeBuilding(event: Event) {
  update({ building: (event.target as HTMLSelectElement).value, unit: '', floor: '', roomId: 0 })
}

function changeUnit(event: Event) {
  update({ unit: (event.target as HTMLSelectElement).value, floor: '', roomId: 0 })
}

function changeFloor(event: Event) {
  update({ floor: (event.target as HTMLSelectElement).value, roomId: 0 })
}

function changeRoom(roomId: number) {
  update({ roomId })
}

watch(() => props.rooms, () => {
  const current = props.modelValue
  const next = { ...current }
  if (next.community && !communities.value.includes(next.community)) {
    next.community = ''
    next.building = ''
    next.unit = ''
    next.floor = ''
    next.roomId = 0
  } else if (next.building && !buildings.value.includes(next.building)) {
    next.building = ''
    next.unit = ''
    next.floor = ''
    next.roomId = 0
  } else if (next.unit && !units.value.includes(next.unit)) {
    next.unit = ''
    next.floor = ''
    next.roomId = 0
  } else if (next.floor && !floors.value.includes(next.floor)) {
    next.floor = ''
    next.roomId = 0
  } else if (next.roomId && !roomOptions.value.some((room) => room.id === next.roomId)) {
    next.roomId = 0
  }
  if (JSON.stringify(next) !== JSON.stringify(current)) emit('update:modelValue', next)
}, { immediate: true })
</script>
