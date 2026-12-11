<template>
  <div ref="rootRef" class="relative inline-flex">
    <button
      ref="buttonRef"
      type="button"
      class="btn-ghost !h-9 !w-9 !p-0 inline-flex items-center justify-center"
      title="列设置"
      aria-label="列设置"
      :aria-expanded="open"
      @click.stop="toggleOpen"
    >
      <svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
        <path stroke-linecap="round" stroke-linejoin="round" d="M4 7h9M17 7h3M4 17h3M11 17h9" />
        <circle cx="15" cy="7" r="2" />
        <circle cx="9" cy="17" r="2" />
      </svg>
    </button>
    <Teleport to="body">
    <div
      v-if="open"
      ref="popupRef"
      class="fixed z-[100] w-64 max-w-[80vw] rounded-xl border border-border bg-surface p-2 shadow-xl"
      :style="popoverStyle"
      @click.stop
    >
      <div class="flex items-center justify-between px-1 pb-1.5">
        <span class="text-xs font-semibold text-foreground">显示列</span>
        <div class="flex items-center gap-2">
          <button v-if="resetWidths" type="button" class="text-[11px] text-muted-foreground hover:text-foreground hover:underline" @click="resetWidths">重置列宽</button>
          <button type="button" class="text-[11px] text-brand-600 hover:underline" @click="reset">恢复默认</button>
        </div>
      </div>
      <div class="max-h-64 space-y-0.5 overflow-auto">
        <label
          v-for="column in hideableColumns"
          :key="column.key"
          class="flex cursor-pointer items-center gap-2 rounded-lg px-2 py-1.5 text-[13px] text-foreground hover:bg-muted/60"
        >
          <input type="checkbox" class="h-4 w-4" :checked="visible(column.key)" @change="toggle(column.key)" />
          <span class="min-w-0 flex-1 truncate">{{ column.label || column.key }}</span>
        </label>
        <p v-if="!hideableColumns.length" class="px-2 py-1.5 text-[11px] text-muted-foreground">当前表格没有可隐藏的列。</p>
      </div>
      <div v-if="showStickyToggle" class="mt-1.5 border-t border-border pt-1.5">
        <label class="flex cursor-pointer items-center gap-2 rounded-lg px-2 py-1.5 text-[13px] text-foreground hover:bg-muted/60">
          <input type="checkbox" class="h-4 w-4" :checked="stickyAction" @change="toggleStickyAction" />
          <span>固定操作列</span>
        </label>
        <p class="px-2 pb-1 text-[10px] leading-4 text-muted-foreground">固定后水平滚动时编辑、删除等操作始终可见。</p>
      </div>
    </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import type { ResizableColumnConfig } from '../composables/useResizableColumns'

const props = defineProps<{
  columns: ResizableColumnConfig[]
  visible: (key: string) => boolean
  toggle: (key: string) => void
  reset: () => void
  resetWidths?: () => void
  stickyAction?: boolean
  toggleStickyAction?: () => void
  showStickyToggle?: boolean
}>()

const rootRef = ref<HTMLElement | null>(null)
const buttonRef = ref<HTMLButtonElement | null>(null)
const popupRef = ref<HTMLElement | null>(null)
const open = ref(false)
const popoverStyle = ref<Record<string, string>>({})
const hideableColumns = computed(() => props.columns.filter((column) => column.hideable !== false && column.key !== 'operation'))

async function toggleOpen() {
  if (open.value) {
    open.value = false
    return
  }
  open.value = true
  await nextTick()
  updatePosition()
}

function updatePosition() {
  const button = buttonRef.value
  const popup = popupRef.value
  if (!button || !popup) return
  const rect = button.getBoundingClientRect()
  const width = Math.min(256, window.innerWidth - 16)
  const left = Math.max(8, Math.min(rect.right - width, window.innerWidth - width - 8))
  let top = rect.bottom + 6
  if (top + popup.offsetHeight > window.innerHeight - 8) {
    top = Math.max(8, rect.top - popup.offsetHeight - 6)
  }
  popoverStyle.value = { left: `${left}px`, top: `${top}px`, width: `${width}px` }
}

function close() {
  open.value = false
}

function onDocumentClick(event: MouseEvent) {
  const target = event.target as Node
  if (rootRef.value?.contains(target) || popupRef.value?.contains(target)) return
  close()
}

function onViewportChange() {
  close()
}

onMounted(() => document.addEventListener('click', onDocumentClick))
onMounted(() => window.addEventListener('resize', onViewportChange))
onMounted(() => window.addEventListener('scroll', onViewportChange))
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocumentClick)
  window.removeEventListener('resize', onViewportChange)
  window.removeEventListener('scroll', onViewportChange)
})
</script>
