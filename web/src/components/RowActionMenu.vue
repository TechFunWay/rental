<template>
  <!-- 行内操作「更多」下拉（2026-12-10 用户要求：租户页操作按钮太多，收起为更多）。
       为什么用点击而不是 hover：手机/触屏没有 hover，悬停展开在移动端直接失效；
       点击展开在桌面与手机一致可用，也不用把行高撑成两行、少显示数据。
       面板 Teleport 到 body 固定定位：表格容器是 overflow-x-auto、操作列还是 sticky，
       就地展开会被裁剪，必须脱离表格渲染。 -->
  <!-- 主操作与「更多」之间的间距统一在这里给：各页不再自己写 mr，
       手机端窄卡片上按钮挤在一起就是因为之前没人管段间距（2026-12-10 粉丝反馈）。 -->
  <span ref="rootRef" class="relative inline-flex flex-wrap items-center gap-x-2.5 gap-y-1 sm:gap-x-3">
    <slot />
    <button
      ref="triggerRef"
      type="button"
      class="text-brand-600 hover:underline dark:text-brand-300"
      :aria-expanded="open"
      :aria-label="`更多操作，共 ${moreCount} 项`"
      aria-haspopup="menu"
      @click.stop="toggle"
    >
      更多<span class="ml-0.5 text-[10px]">▾</span>
    </button>
    <Teleport to="body">
      <div
        v-if="open"
        ref="panelRef"
        role="menu"
        class="fixed z-[95] min-w-[132px] overflow-hidden rounded-xl border border-border bg-surface py-1 shadow-xl"
        :style="panelStyle"
        @click.stop
      >
        <!-- 点任意菜单项后关闭菜单：否则弹窗关闭后「更多」面板还挂在那里。 -->
        <div class="menu-items" @click="close">
          <slot name="more" />
        </div>
      </div>
    </Teleport>
  </span>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, useSlots, watch } from 'vue'

const slots = useSlots()
const rootRef = ref<HTMLElement | null>(null)
const triggerRef = ref<HTMLButtonElement | null>(null)
const panelRef = ref<HTMLElement | null>(null)
const open = ref(false)
const panelStyle = ref<Record<string, string>>({ visibility: 'hidden' })

// 用插槽实际渲染数量做 aria-label，调用方不必额外传参。
const moreCount = computed(() => {
  const nodes = slots.more?.() ?? []
  return nodes.filter((node) => node.type !== Comment).length
})

function updatePosition() {
  const trigger = triggerRef.value
  if (!trigger) return
  const rect = trigger.getBoundingClientRect()
  const pad = 8
  const width = Math.min(200, window.innerWidth - pad * 2)
  const left = Math.max(pad, Math.min(rect.right - width, window.innerWidth - pad - width))
  const below = window.innerHeight - rect.bottom
  const estimated = 240
  if (below < estimated && rect.top > below) {
    panelStyle.value = { left: `${left}px`, width: `${width}px`, bottom: `${window.innerHeight - rect.top + 4}px`, maxHeight: `${Math.max(140, rect.top - 12)}px`, overflowY: 'auto' }
  } else {
    panelStyle.value = { left: `${left}px`, width: `${width}px`, top: `${rect.bottom + 4}px`, maxHeight: `${Math.max(140, below - 12)}px`, overflowY: 'auto' }
  }
}

function toggle() {
  if (open.value) {
    close()
    return
  }
  updatePosition()
  open.value = true
}

function close() {
  open.value = false
}

function onDocumentClick(event: MouseEvent) {
  const target = event.target as Node
  if (rootRef.value?.contains(target) || panelRef.value?.contains(target)) return
  close()
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') close()
}

watch(open, (value) => {
  if (value) {
    window.addEventListener('resize', updatePosition)
    window.addEventListener('scroll', updatePosition, true)
  } else {
    window.removeEventListener('resize', updatePosition)
    window.removeEventListener('scroll', updatePosition, true)
  }
})

onMounted(() => {
  document.addEventListener('click', onDocumentClick)
  document.addEventListener('keydown', onKeydown)
})
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocumentClick)
  document.removeEventListener('keydown', onKeydown)
  window.removeEventListener('resize', updatePosition)
  window.removeEventListener('scroll', updatePosition, true)
})
</script>

<style scoped>
/* 菜单项由调用方在 more 插槽里写成 button，这里统一压成整行可点的样式，
   手机端点按热区也够大（每行 34px）。 */
.menu-items :deep(button) {
  display: block;
  width: 100%;
  padding: 0.45rem 0.75rem;
  text-align: left;
  font-size: 0.8125rem;
  line-height: 1.1rem;
  white-space: nowrap;
}
.menu-items :deep(button:hover) {
  background: rgb(var(--color-muted));
}
</style>
