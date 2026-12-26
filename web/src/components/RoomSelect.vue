<template>
  <div ref="rootRef" class="relative min-w-0">
    <div
      class="flex w-full min-w-0 items-center rounded-xl border border-input bg-surface/80 text-foreground transition-all focus-within:border-brand-500 focus-within:ring-4 focus-within:ring-brand-500/15 dark:bg-surface/5"
      :class="disabled ? 'cursor-not-allowed opacity-60' : 'cursor-pointer'"
      @click="toggleOpen"
    >
      <button
        ref="triggerRef"
        type="button"
        role="combobox"
        :aria-label="ariaLabel || undefined"
        :title="selectedLabel || undefined"
        aria-autocomplete="list"
        :aria-expanded="open"
        :aria-controls="listId"
        :aria-activedescendant="open && activeIndex >= 0 ? optionId(activeIndex) : undefined"
        :aria-required="required"
        :disabled="disabled"
        class="min-w-0 flex-1 truncate px-3 py-2 text-left text-base sm:text-sm"
        :class="!selectedLabel ? 'text-muted-foreground' : 'text-foreground'"
        @click.stop="toggleOpen"
        @keydown="onTriggerKeydown"
      >
        {{ selectedLabel || placeholder }}
      </button>
      <button
        v-if="modelValue && !disabled"
        type="button"
        class="mr-1 flex h-10 w-10 shrink-0 items-center justify-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground sm:h-8 sm:w-8"
        aria-label="清空房源"
        @click.stop="clear"
      >
        <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12" /></svg>
      </button>
      <svg class="mr-2 h-4 w-4 shrink-0 text-muted-foreground" :class="open ? 'rotate-180' : ''" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7" /></svg>
    </div>

    <!-- 面板传送到 body 并固定定位：筛选卡与弹窗父级都有 overflow-hidden，
         绝对定位会被裁剪成只剩搜索框，focus 还会把容器内部滚走，
         表现为「一点房源下拉整个表单往上窜、看不到选项」（2026-12-10 用户实测）。 -->
    <Teleport to="body">
      <div
        v-if="open"
        ref="panelRef"
        class="fixed z-[95] overflow-hidden rounded-xl border border-border bg-surface shadow-xl"
        :style="panelStyle"
        @click.stop
      >
      <div class="border-b border-border p-2">
        <input
          ref="searchRef"
          v-model="query"
          type="search"
          class="input-field !px-3 !py-2 text-base sm:text-sm"
          placeholder="搜索房号 / 区域 / 楼栋 / 租户"
          autocomplete="off"
          @keydown="onKeydown"
        />
      </div>
      <ul :id="listId" ref="listRef" role="listbox" class="overflow-auto p-1" :style="{ maxHeight: panelListMaxHeight }" @scroll.passive="onScroll">
        <li
          v-if="allowAll"
          :id="optionId(0)"
          role="option"
          :aria-selected="modelValue === 0"
          class="cursor-pointer rounded-lg px-3 py-2 text-[13px] text-foreground"
          :class="activeIndex === 0 ? 'bg-brand-500/10 text-brand-700 dark:text-brand-200' : 'hover:bg-muted'"
          @click="selectAll"
          @mouseenter="activeIndex = 0"
        >
          全部房源
        </li>
        <li
          v-for="(item, index) in visibleRooms"
          :id="optionId(optionIndex(index))"
          :key="item.room.id"
          role="option"
          :aria-selected="modelValue === item.room.id"
          class="cursor-pointer rounded-lg px-3 py-2 text-[13px] text-foreground"
          :class="activeIndex === optionIndex(index) ? 'bg-brand-500/10 text-brand-700 dark:text-brand-200' : 'hover:bg-muted'"
          @click="selectRoom(item.room)"
          @mouseenter="activeIndex = optionIndex(index)"
        >
          <div class="break-words font-medium">{{ item.label }}</div>
          <div v-if="item.tenants" class="mt-0.5 break-words text-[11px] text-muted-foreground">租户：{{ item.tenants }}</div>
        </li>
        <li v-if="!allowAll && filteredRooms.length === 0" class="px-3 py-4 text-center text-[12px] text-muted-foreground">无匹配房源</li>
        <li v-if="filteredRooms.length > visibleRooms.length" class="px-3 py-2 text-center text-[11px] text-muted-foreground">
          已显示 {{ visibleRooms.length }} / {{ filteredRooms.length }}，滚动加载更多
        </li>
      </ul>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import type { RoomView } from '../api/rental'

interface IndexedRoom {
  room: RoomView
  label: string
  tenants: string
  search: string
}

const RENDER_BATCH_SIZE = 50

const props = withDefaults(defineProps<{
  modelValue?: number
  rooms: RoomView[]
  placeholder?: string
  allowAll?: boolean
  disabled?: boolean
  required?: boolean
  ariaLabel?: string
}>(), {
  placeholder: '请选择房源',
  modelValue: 0,
  allowAll: false,
  disabled: false,
  required: false,
  ariaLabel: '',
})

const emit = defineEmits<{
  'update:modelValue': [value: number]
  change: [value: number]
}>()

const rootRef = ref<HTMLElement | null>(null)
const triggerRef = ref<HTMLButtonElement | null>(null)
const searchRef = ref<HTMLInputElement | null>(null)
const listRef = ref<HTMLUListElement | null>(null)
const panelRef = ref<HTMLDivElement | null>(null)
const open = ref(false)
const query = ref('')
const activeIndex = ref(0)
const visibleCount = ref(RENDER_BATCH_SIZE)
const listId = useId()

// Teleport 面板固定定位：跟随触发框，下方空间不足时向上翻；
// 页面/容器滚动与窗口缩放时实时重算，避免筛选卡 overflow-hidden 裁剪与 focus 跳动。
const panelStyle = ref<Record<string, string>>({ visibility: 'hidden' })
function updatePanelPosition() {
  const root = rootRef.value
  if (!root) return
  const rect = root.getBoundingClientRect()
  const viewportPad = 8
  const width = Math.max(200, Math.min(rect.width, window.innerWidth - viewportPad * 2))
  const left = Math.max(viewportPad, Math.min(rect.left, window.innerWidth - viewportPad - width))
  const estimatedHeight = 300
  const spaceBelow = window.innerHeight - rect.bottom
  const openUp = spaceBelow < estimatedHeight && rect.top > spaceBelow
  if (openUp) {
    const bottom = Math.max(viewportPad, window.innerHeight - rect.top + 4)
    const maxHeight = Math.max(160, rect.top - 12)
    panelStyle.value = { left: `${left}px`, bottom: `${bottom}px`, width: `${width}px`, maxHeight: `${maxHeight}px` }
  } else {
    const top = Math.min(rect.bottom + 4, window.innerHeight - viewportPad - 48)
    const maxHeight = Math.max(160, window.innerHeight - top - viewportPad)
    panelStyle.value = { left: `${left}px`, top: `${top}px`, width: `${width}px`, maxHeight: `${maxHeight}px` }
  }
}
const panelListMaxHeight = computed(() => {
  const raw = Number.parseInt(panelStyle.value.maxHeight || '300', 10)
  return `${Math.max(96, raw - 60)}px`
})

const indexedRooms = computed<IndexedRoom[]>(() => props.rooms.map((room) => {
  const label = roomLabel(room)
  const tenants = tenantNames(room)
  return {
    room,
    label,
    tenants,
    search: [room.room_no, room.community, room.building, room.unit, room.floor, tenants].filter(Boolean).join(' ').toLowerCase(),
  }
}))
const roomById = computed(() => new Map(indexedRooms.value.map((item) => [item.room.id, item.room])))
const selectedRoom = computed(() => roomById.value.get(props.modelValue || 0) || null)
const selectedLabel = computed(() => selectedRoom.value ? roomLabel(selectedRoom.value) : props.modelValue ? `房源 #${props.modelValue}` : '')

function roomLabel(room: RoomView): string {
  const location = [room.community, room.building, room.unit, room.floor ? `${room.floor}层` : ''].filter(Boolean).join(' ')
  return location ? `${room.room_no || `房源 #${room.id}`} · ${location}` : (room.room_no || `房源 #${room.id}`)
}

function tenantNames(room: RoomView): string {
  return (room.current_tenants || []).map((tenant) => tenant.name).filter(Boolean).join('、')
}

const filteredRooms = computed(() => {
  const terms = query.value.trim().toLowerCase().split(/\s+/).filter(Boolean)
  if (!terms.length) return indexedRooms.value
  return indexedRooms.value.filter((item) => terms.every((term) => item.search.includes(term)))
})

const visibleRooms = computed(() => filteredRooms.value.slice(0, visibleCount.value))

function onScroll() {
  const list = listRef.value
  if (!list || visibleCount.value >= filteredRooms.value.length) return
  if (list.scrollTop + list.clientHeight >= list.scrollHeight - 40) {
    visibleCount.value = Math.min(filteredRooms.value.length, visibleCount.value + RENDER_BATCH_SIZE)
  }
}

function ensureVisible(optionIndex: number) {
  const roomIndex = optionIndex - (props.allowAll ? 1 : 0)
  if (roomIndex >= 0 && roomIndex >= visibleCount.value) {
    visibleCount.value = Math.min(filteredRooms.value.length, roomIndex + RENDER_BATCH_SIZE)
  }
}

const optionCount = computed(() => filteredRooms.value.length + (props.allowAll ? 1 : 0))

function optionIndex(roomIndex: number): number {
  return roomIndex + (props.allowAll ? 1 : 0)
}

function optionId(index: number): string {
  return `${listId}-option-${index}`
}

async function openDropdown() {
  if (props.disabled || open.value) return
  // 先算好定位再挂载面板：面板若以 visibility:hidden 挂载，随后的 focus() 会被浏览器忽略。
  updatePanelPosition()
  open.value = true
  query.value = ''
  visibleCount.value = RENDER_BATCH_SIZE
  activeIndex.value = optionCount.value ? 0 : -1
  await nextTick()
  updatePanelPosition()
  searchRef.value?.focus({ preventScroll: true })
}

function closeDropdown() {
  open.value = false
  query.value = ''
  visibleCount.value = RENDER_BATCH_SIZE
  activeIndex.value = 0
}

watch(open, (isOpen) => {
  if (isOpen) {
    window.addEventListener('resize', updatePanelPosition)
    window.addEventListener('scroll', updatePanelPosition, true)
  } else {
    window.removeEventListener('resize', updatePanelPosition)
    window.removeEventListener('scroll', updatePanelPosition, true)
  }
})

function toggleOpen() {
  if (open.value) closeDropdown()
  else void openDropdown()
}

function selectRoom(room: RoomView) {
  emit('update:modelValue', room.id)
  emit('change', room.id)
  closeDropdown()
  triggerRef.value?.focus({ preventScroll: true })
}

function selectAll() {
  emit('update:modelValue', 0)
  emit('change', 0)
  closeDropdown()
  triggerRef.value?.focus({ preventScroll: true })
}

function clear() {
  emit('update:modelValue', 0)
  emit('change', 0)
  closeDropdown()
  triggerRef.value?.focus({ preventScroll: true })
}

function moveActive(delta: number) {
  if (!optionCount.value) return
  activeIndex.value = (activeIndex.value + delta + optionCount.value) % optionCount.value
  ensureVisible(activeIndex.value)
  void nextTick(() => {
    document.getElementById(optionId(activeIndex.value))?.scrollIntoView({ block: 'nearest' })
  })
}

function chooseActive() {
  if (activeIndex.value < 0) return
  if (props.allowAll && activeIndex.value === 0) {
    selectAll()
    return
  }
  const item = filteredRooms.value[activeIndex.value - (props.allowAll ? 1 : 0)]
  if (item) selectRoom(item.room)
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    moveActive(1)
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    moveActive(-1)
  } else if (event.key === 'Enter') {
    event.preventDefault()
    chooseActive()
  } else if (event.key === 'Escape') {
    event.preventDefault()
    closeDropdown()
    triggerRef.value?.focus({ preventScroll: true })
  } else if (event.key === 'Tab') {
    closeDropdown()
  }
}

function onTriggerKeydown(event: KeyboardEvent) {
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    void openDropdown()
  } else if (event.key === 'Escape') {
    closeDropdown()
  }
}

function onDocumentClick(event: MouseEvent) {
  if (rootRef.value && !rootRef.value.contains(event.target as Node)) closeDropdown()
}

watch(query, () => {
  visibleCount.value = RENDER_BATCH_SIZE
  if (listRef.value) listRef.value.scrollTop = 0
  activeIndex.value = optionCount.value ? 0 : -1
})

watch(() => props.rooms, () => {
  visibleCount.value = RENDER_BATCH_SIZE
  if (open.value) activeIndex.value = optionCount.value ? 0 : -1
})

onMounted(() => document.addEventListener('click', onDocumentClick))
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocumentClick)
  window.removeEventListener('resize', updatePanelPosition)
  window.removeEventListener('scroll', updatePanelPosition, true)
})
</script>
