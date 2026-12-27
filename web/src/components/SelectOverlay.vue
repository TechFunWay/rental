<template>
  <!-- 全局原生下拉美化：保留页面里真正的 <select>（值、禁用、@change、v-model 与自动化选择逻辑不变），
       仅把系统弹层替换成与站内卡片一致的圆角浮层。挂在 App 根部，所有页面与弹窗里的下拉自动生效。 -->
  <Teleport to="body">
    <Transition name="ui-select-pop">
      <div
        v-if="open"
        ref="panelRef"
        class="ui-select-panel fixed z-[120] overflow-y-auto rounded-xl border border-border bg-surface p-1 shadow-xl"
        :style="panelStyle"
        role="listbox"
        aria-label="选项列表"
        @pointerdown.stop
        @mousedown.stop
        @click.stop
      >
        <button
          v-for="opt in options"
          :key="opt.index"
          :data-opt-index="opt.index"
          type="button"
          role="option"
          :aria-selected="opt.index === selectedIndex"
          :disabled="opt.disabled"
          class="ui-select-option flex w-full items-start gap-2 rounded-lg px-3 py-2.5 text-left text-sm leading-5 transition-colors sm:py-2 sm:text-[13px]"
          :class="optionClass(opt)"
          @mouseenter="!opt.disabled && (activeIndex = opt.index)"
          @click="pick(opt)"
        >
          <span class="min-w-0 flex-1 whitespace-normal break-words">{{ opt.label }}</span>
          <svg
            v-if="opt.index === selectedIndex"
            class="mt-0.5 h-4 w-4 shrink-0 text-brand-600 dark:text-brand-300"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
            aria-hidden="true"
          >
            <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2.5" d="M5 13l4 4L19 7" />
          </svg>
        </button>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'

interface OverlayOption {
  index: number
  label: string
  disabled: boolean
}

const open = ref(false)
const selectEl = ref<HTMLSelectElement | null>(null)
const panelRef = ref<HTMLElement | null>(null)
const options = ref<OverlayOption[]>([])
const selectedIndex = ref(-1)
const activeIndex = ref(-1)
const panelStyle = ref<Record<string, string>>({})

let suppressClickSelect: HTMLSelectElement | null = null
let rafId = 0
let observer: MutationObserver | null = null

function isEligible(select: HTMLSelectElement): boolean {
  if (select.disabled) return false
  if (select.multiple || Number(select.size) > 1) return false
  if (select.dataset.nativeSelect !== undefined) return false
  const rect = select.getBoundingClientRect()
  return rect.width > 0 && rect.height > 0
}

function selectFromTarget(target: EventTarget | null): HTMLSelectElement | null {
  if (!(target instanceof Element)) return null
  const select = target.closest('select')
  return select instanceof HTMLSelectElement && isEligible(select) ? select : null
}

function optionClass(opt: OverlayOption): string {
  if (opt.disabled) return 'cursor-not-allowed text-muted-foreground opacity-45'
  if (opt.index === selectedIndex.value) return 'bg-brand-500/10 font-medium text-brand-700 dark:text-brand-200'
  if (opt.index === activeIndex.value) return 'bg-muted text-foreground'
  return 'text-foreground hover:bg-muted'
}

function updatePosition() {
  const sel = selectEl.value
  if (!open.value || !sel || !sel.isConnected) {
    close()
    return
  }
  const rect = sel.getBoundingClientRect()
  if (rect.width <= 0 || rect.height <= 0) {
    close()
    return
  }
  const vw = window.innerWidth
  const vh = window.innerHeight
  const pad = 8
  const gap = 6
  const width = Math.min(Math.max(rect.width, 168), Math.max(140, vw - pad * 2))
  const left = Math.max(pad, Math.min(rect.left, vw - pad - width))
  const below = vh - rect.bottom - pad - gap
  const above = rect.top - pad - gap
  const limit = 320
  const estimated = options.value.reduce((sum, opt) => sum + (opt.label.length > 24 ? 52 : 36), 8)
  const openUp = below < Math.min(estimated, 220) && above > below
  if (openUp) {
    panelStyle.value = {
      left: `${left}px`,
      width: `${width}px`,
      bottom: `${Math.max(pad, vh - rect.top + gap)}px`,
      maxHeight: `${Math.max(96, Math.min(limit, above))}px`,
    }
  } else {
    panelStyle.value = {
      left: `${left}px`,
      width: `${width}px`,
      top: `${Math.max(pad, rect.bottom + gap)}px`,
      maxHeight: `${Math.max(96, Math.min(limit, below))}px`,
    }
  }
}

function schedulePosition() {
  if (rafId) return
  rafId = window.requestAnimationFrame(() => {
    rafId = 0
    updatePosition()
  })
}

function scrollActiveIntoView() {
  nextTick(() => {
    const panel = panelRef.value
    if (!panel) return
    const item = panel.querySelector<HTMLElement>(`[data-opt-index="${activeIndex.value}"]`)
    if (!item) return
    const pr = panel.getBoundingClientRect()
    const ir = item.getBoundingClientRect()
    if (ir.top < pr.top) panel.scrollTop -= pr.top - ir.top + 4
    else if (ir.bottom > pr.bottom) panel.scrollTop += ir.bottom - pr.bottom + 4
  })
}

function openFor(select: HTMLSelectElement) {
  const list: OverlayOption[] = []
  for (let i = 0; i < select.options.length; i++) {
    const opt = select.options[i]
    const parent = opt.parentElement
    const groupDisabled = parent instanceof HTMLOptGroupElement && parent.disabled
    const label = (opt.textContent || '').trim()
    list.push({ index: i, label: label || ' ', disabled: opt.disabled || groupDisabled })
  }
  if (!list.length) return
  doClose(false)
  selectEl.value = select
  options.value = list
  selectedIndex.value = select.selectedIndex
  let active = select.selectedIndex
  if (active < 0 || !list[active] || list[active].disabled) {
    active = list.findIndex((item) => !item.disabled)
  }
  activeIndex.value = active
  open.value = true
  select.setAttribute('aria-haspopup', 'listbox')
  select.setAttribute('aria-expanded', 'true')
  updatePosition()
  scrollActiveIntoView()
}

function doClose(restoreFocus: boolean) {
  const sel = selectEl.value
  if (!open.value && !sel) return
  open.value = false
  if (sel) {
    sel.setAttribute('aria-expanded', 'false')
    sel.removeAttribute('aria-haspopup')
    if (restoreFocus && sel.isConnected) sel.focus({ preventScroll: true })
  }
  selectEl.value = null
  options.value = []
  activeIndex.value = -1
}

function close(restoreFocus = false) {
  doClose(restoreFocus)
}

function pick(opt: OverlayOption) {
  if (opt.disabled) return
  const sel = selectEl.value
  if (!sel || !sel.isConnected) {
    close()
    return
  }
  const changed = sel.selectedIndex !== opt.index
  sel.selectedIndex = opt.index
  selectedIndex.value = opt.index
  close(true)
  if (changed) {
    sel.dispatchEvent(new Event('input', { bubbles: true }))
    sel.dispatchEvent(new Event('change', { bubbles: true }))
  }
}

function moveActive(delta: number) {
  const list = options.value
  if (!list.length) return
  const start = activeIndex.value >= 0 ? activeIndex.value : (selectedIndex.value >= 0 ? selectedIndex.value : 0)
  for (let step = 1; step <= list.length; step++) {
    const idx = (start + delta * step + list.length * step) % list.length
    const candidate = list.find((item) => item.index === idx)
    if (candidate && !candidate.disabled) {
      activeIndex.value = candidate.index
      scrollActiveIntoView()
      return
    }
  }
}

function moveToEdge(edge: 'first' | 'last') {
  const enabled = options.value.filter((item) => !item.disabled)
  if (!enabled.length) return
  activeIndex.value = (edge === 'first' ? enabled[0] : enabled[enabled.length - 1]).index
  scrollActiveIntoView()
}

function onPointerDown(event: PointerEvent) {
  if (event.pointerType === 'mouse' && event.button !== 0) return
  const sel = selectFromTarget(event.target)
  if (sel) {
    event.preventDefault()
    event.stopPropagation()
    suppressClickSelect = sel
    if (open.value && selectEl.value === sel) {
      close()
      return
    }
    sel.focus({ preventScroll: true })
    openFor(sel)
    return
  }
  if (!open.value) return
  if (panelRef.value && event.target instanceof Node && panelRef.value.contains(event.target)) return
  close()
}

// 部分环境在 pointerdown 被阻止后仍会补发 mousedown，这里只兜底阻止系统弹层，不重复开关。
function onMouseDown(event: MouseEvent) {
  const sel = selectFromTarget(event.target)
  if (!sel) return
  event.preventDefault()
  event.stopPropagation()
  if (!open.value || selectEl.value !== sel) {
    suppressClickSelect = sel
    sel.focus({ preventScroll: true })
    openFor(sel)
  }
}

function onClick(event: MouseEvent) {
  if (open.value && panelRef.value && event.target instanceof Node && panelRef.value.contains(event.target)) return
  const target = event.target
  if (target instanceof Element) {
    const label = target.closest('label[for]')
    if (label) {
      const select = document.getElementById(label.getAttribute('for') || '')
      if (select instanceof HTMLSelectElement && isEligible(select)) {
        event.preventDefault()
        event.stopPropagation()
        select.focus({ preventScroll: true })
        openFor(select)
        return
      }
    }
  }
  const sel = selectFromTarget(target)
  if (!sel) return
  if (suppressClickSelect === sel) {
    suppressClickSelect = null
    event.preventDefault()
    event.stopPropagation()
    return
  }
  event.preventDefault()
  event.stopPropagation()
  selectEl.value === sel && open.value ? close() : openFor(sel)
}

function onSelectKeydown(event: KeyboardEvent) {
  if (event.defaultPrevented) return
  const sel = selectFromTarget(event.target)
  if (!sel) return
  const key = event.key
  if (!['Enter', ' ', 'Spacebar', 'ArrowDown', 'ArrowUp'].includes(key)) return
  event.preventDefault()
  event.stopPropagation()
  if (open.value && selectEl.value === sel) return
  selectEl.value = sel
  openFor(sel)
  if (key === 'ArrowDown') moveActive(1)
  else if (key === 'ArrowUp') moveActive(-1)
}

function onWindowKeydown(event: KeyboardEvent) {
  if (!open.value) return
  const key = event.key
  if (key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    close(true)
    return
  }
  if (key === 'Tab') {
    close()
    return
  }
  if (key === 'ArrowDown') {
    event.preventDefault()
    event.stopPropagation()
    moveActive(1)
    return
  }
  if (key === 'ArrowUp') {
    event.preventDefault()
    event.stopPropagation()
    moveActive(-1)
    return
  }
  if (key === 'Home') {
    event.preventDefault()
    event.stopPropagation()
    moveToEdge('first')
    return
  }
  if (key === 'End') {
    event.preventDefault()
    event.stopPropagation()
    moveToEdge('last')
    return
  }
  if (key === 'Enter' || key === ' ' || key === 'Spacebar') {
    event.preventDefault()
    event.stopPropagation()
    const opt = options.value.find((item) => item.index === activeIndex.value)
    if (opt) pick(opt)
  }
}

function onScroll(event: Event) {
  if (!open.value) return
  if (panelRef.value && event.target instanceof Node && panelRef.value.contains(event.target)) return
  schedulePosition()
}

function onResize() {
  if (open.value) schedulePosition()
}

onMounted(() => {
  document.addEventListener('pointerdown', onPointerDown, true)
  document.addEventListener('mousedown', onMouseDown, true)
  document.addEventListener('click', onClick, true)
  document.addEventListener('keydown', onSelectKeydown, true)
  window.addEventListener('keydown', onWindowKeydown, true)
  window.addEventListener('scroll', onScroll, true)
  window.addEventListener('resize', onResize)
  observer = new MutationObserver(() => {
    if (!open.value) return
    const sel = selectEl.value
    if (!sel || !sel.isConnected || sel.disabled) close()
  })
  observer.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ['disabled'] })
})

onBeforeUnmount(() => {
  if (rafId) window.cancelAnimationFrame(rafId)
  observer?.disconnect()
  document.removeEventListener('pointerdown', onPointerDown, true)
  document.removeEventListener('mousedown', onMouseDown, true)
  document.removeEventListener('click', onClick, true)
  document.removeEventListener('keydown', onSelectKeydown, true)
  window.removeEventListener('keydown', onWindowKeydown, true)
  window.removeEventListener('scroll', onScroll, true)
  window.removeEventListener('resize', onResize)
  doClose(false)
})
</script>

<style scoped>
.ui-select-option:focus-visible {
  outline: 2px solid rgb(var(--color-brand-500) / 0.45);
  outline-offset: -2px;
}
.ui-select-pop-enter-active,
.ui-select-pop-leave-active {
  transition: opacity 0.12s ease, transform 0.12s ease;
}
.ui-select-pop-enter-from,
.ui-select-pop-leave-to {
  opacity: 0;
  transform: translateY(-4px) scale(0.98);
}
</style>
