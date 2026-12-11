<template>
  <div class="w-full min-w-0">
    <div v-if="$slots.tools" class="flex min-h-9 items-center justify-between gap-2 border-b border-border bg-surface px-3 py-1">
      <slot name="tools" />
    </div>
    <div
      v-if="overflowing"
      ref="topRef"
      class="table-scroll-bar table-scroll-top sticky top-0 z-30 overflow-x-auto"
      aria-hidden="true"
      @scroll="syncFromTop"
    >
      <div :style="{ width: `${scrollWidth}px` }" class="h-px"></div>
    </div>
    <div
      ref="bodyRef"
      class="table-scroll-body overflow-x-auto"
      tabindex="0"
      :aria-label="label"
      @scroll="syncFromBody"
    >
      <slot />
    </div>
    <div
      v-if="overflowing"
      ref="bottomRef"
      class="table-scroll-bar table-scroll-bottom sticky bottom-0 z-30 overflow-x-auto"
      aria-hidden="true"
      @scroll="syncFromBottom"
    >
      <div :style="{ width: `${scrollWidth}px` }" class="h-px"></div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'

const props = withDefaults(defineProps<{ label?: string }>(), {
  label: '表格横向滚动区域',
})

  const topRef = ref<HTMLElement | null>(null)
  const bottomRef = ref<HTMLElement | null>(null)
  const bodyRef = ref<HTMLElement | null>(null)
const overflowing = ref(false)
const scrollWidth = ref(0)

let observer: ResizeObserver | null = null
let mutationObserver: MutationObserver | null = null
let measureFrame = 0

function measure() {
  const body = bodyRef.value
  if (!body) return
  scrollWidth.value = body.scrollWidth
  overflowing.value = body.scrollWidth > body.clientWidth + 1
}

function syncFromTop() {
  if (topRef.value && bodyRef.value) {
    bodyRef.value.scrollLeft = topRef.value.scrollLeft
    if (bottomRef.value) bottomRef.value.scrollLeft = topRef.value.scrollLeft
  }
}

function syncFromBottom() {
  if (bottomRef.value && bodyRef.value) {
    bodyRef.value.scrollLeft = bottomRef.value.scrollLeft
    if (topRef.value) topRef.value.scrollLeft = bottomRef.value.scrollLeft
  }
}

function syncFromBody() {
  if (!bodyRef.value) return
  if (topRef.value) topRef.value.scrollLeft = bodyRef.value.scrollLeft
  if (bottomRef.value) bottomRef.value.scrollLeft = bodyRef.value.scrollLeft
}

onMounted(async () => {
  await nextTick()
  measure()
  requestAnimationFrame(measure)
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(measure)
    if (bodyRef.value) observer.observe(bodyRef.value)
    const content = bodyRef.value?.firstElementChild
    if (content) observer.observe(content)
  }
  if (bodyRef.value && typeof MutationObserver !== 'undefined') {
    mutationObserver = new MutationObserver(() => {
      cancelAnimationFrame(measureFrame)
      measureFrame = requestAnimationFrame(measure)
    })
    mutationObserver.observe(bodyRef.value, { childList: true, subtree: true })
  }
  window.addEventListener('resize', measure)
})

onBeforeUnmount(() => {
  cancelAnimationFrame(measureFrame)
  observer?.disconnect()
  mutationObserver?.disconnect()
  window.removeEventListener('resize', measure)
})
</script>

<style scoped>
.table-scroll-top {
  height: 20px;
  background: rgb(var(--color-surface));
  scrollbar-width: auto;
  scrollbar-color: rgb(var(--color-border)) transparent;
  box-shadow: 0 1px 0 rgb(var(--color-border));
}

.table-scroll-bottom {
  height: 16px;
  background: rgb(var(--color-surface));
  scrollbar-width: auto;
  scrollbar-color: rgb(var(--color-border)) transparent;
}

.table-scroll-top::-webkit-scrollbar {
  height: 16px;
}

.table-scroll-top::-webkit-scrollbar-thumb {
  border: 3px solid transparent;
  border-radius: 9999px;
  background: rgb(var(--color-border));
  background-clip: padding-box;
}

.table-scroll-top::-webkit-scrollbar-track {
  background: transparent;
}

.table-scroll-body {
  scrollbar-width: none;
}

.table-scroll-body::-webkit-scrollbar {
  display: none;
}

/* 顶部/底部滚动条由组件统一渲染并 sticky 常显，避免依赖 macOS overlay 原生条。 */
.table-scroll-bottom::-webkit-scrollbar {
  height: 14px;
}

.table-scroll-bottom::-webkit-scrollbar-thumb {
  border: 2px solid transparent;
  border-radius: 999px;
  background: rgb(var(--color-border));
  background-clip: padding-box;
}

.table-scroll-bottom::-webkit-scrollbar-track {
  background: transparent;
}

</style>
