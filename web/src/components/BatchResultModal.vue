<template>
  <!-- 批量操作结果弹窗（2026-12-25）：共选几个、成功几个、哪几个没成功及原因。
       所有列表的批量删除 / 归档 / 撤回共用，禁止用原生 alert。 -->
  <Teleport to="body">
    <Transition name="modal">
      <div v-if="modelValue" class="fixed inset-0 z-[60] flex items-end sm:items-center justify-center">
        <div class="absolute inset-0 bg-black bg-opacity-50" @click.self="close"></div>
        <div class="modal-panel relative rounded-t-2xl sm:rounded-2xl p-6 w-full max-w-lg sm:mx-4 max-h-[85vh] flex flex-col pb-[calc(1.5rem+env(safe-area-inset-bottom))] sm:pb-6">
          <div class="flex items-start justify-between gap-3 mb-3">
            <h3 class="text-lg font-bold text-foreground">{{ title }}</h3>
            <button
              @click="close"
              class="w-9 h-9 -mr-3 -mt-1 shrink-0 rounded-full flex items-center justify-center text-muted-foreground bg-muted/60 hover:bg-muted hover:text-foreground transition-colors"
              aria-label="关闭"
            >
              <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12" /></svg>
            </button>
          </div>

          <div
            class="rounded-xl px-4 py-3 mb-3 shrink-0"
            :class="failedCount ? 'bg-amber-50 dark:bg-amber-500/10' : 'bg-emerald-50 dark:bg-emerald-500/10'"
          >
            <p class="text-sm font-medium text-foreground leading-relaxed">
              共选择 {{ total }} {{ unit }}，成功{{ action }} {{ successCount }} {{ unit }}<template v-if="failedCount">，{{ failedCount }} {{ unit }}未{{ action }}</template>
            </p>
            <p v-if="!failedCount" class="text-xs text-muted-foreground mt-1">全部处理完成。</p>
          </div>

          <div v-if="failedCount" class="min-h-0 flex-1 overflow-y-auto space-y-2 pr-1 -mr-1">
            <p class="text-xs font-semibold text-muted-foreground">以下 {{ failedCount }} {{ unit }}未{{ action }}：</p>
            <div
              v-for="(item, idx) in failed"
              :key="`${item.id}-${idx}`"
              class="rounded-lg border border-border bg-muted/30 px-3 py-2"
            >
              <p class="text-sm font-medium text-foreground break-all">{{ item.name || `#${item.id}` }}</p>
              <p class="text-xs text-destructive mt-0.5 break-all leading-relaxed">{{ item.reason }}</p>
            </div>
          </div>

          <div class="flex pt-3 shrink-0">
            <button class="btn-brand flex-1" @click="close">知道了</button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, watch } from 'vue'
import { lockBodyScroll, unlockBodyScroll } from '../utils/scroll-lock'
import type { BatchItemFailure } from '../composables/useBatchAction'

const props = withDefaults(defineProps<{
  modelValue: boolean
  title?: string
  action?: string
  unit?: string
  total?: number
  successCount?: number
  failed?: BatchItemFailure[]
}>(), {
  title: '批量操作结果',
  action: '处理',
  unit: '项',
  total: 0,
  successCount: 0,
  failed: () => [],
})

const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()

const failedCount = computed(() => props.failed.length)

function close() {
  emit('update:modelValue', false)
}

watch(() => props.modelValue, (open) => {
  if (open) lockBodyScroll()
  else unlockBodyScroll()
})

onBeforeUnmount(() => {
  if (props.modelValue) unlockBodyScroll()
})
</script>

<style scoped>
.modal-panel {
  transition: transform 0.28s cubic-bezier(0.32, 0.72, 0, 1);
}
.modal-enter-active,
.modal-leave-active {
  transition: opacity 0.25s ease;
}
.modal-enter-from,
.modal-leave-to {
  opacity: 0;
}
.modal-enter-from .modal-panel,
.modal-leave-to .modal-panel {
  transform: translateY(100%);
}
@media (min-width: 768px) {
  .modal-enter-from .modal-panel,
  .modal-leave-to .modal-panel {
    transform: scale(0.95);
  }
}
</style>