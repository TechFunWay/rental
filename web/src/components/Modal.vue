<template>
  <Teleport to="body">
    <Transition name="modal">
      <!-- 关闭挂在遮罩层本身（@click.self），不要挂在外层 shell：
           挂 shell 时，在面板内输入框按下鼠标拖选、松手落在遮罩上，浏览器把 click
           派发到公共祖先 shell，.self 命中就误关弹窗（issue #6「拖选默认数字窗口闪退」）。
           挂遮罩层后，只有真正点在遮罩上才关，拖选不会触发。 -->
      <div v-if="modelValue" class="modal-shell fixed inset-0 z-50 flex items-end sm:items-center justify-center">
        <div class="absolute inset-0 bg-black bg-opacity-50" @click.self="handleClose"></div>
        <!-- 手机端是贴底滑出的 bottom sheet（顶部圆角 + 安全区），桌面端保持居中卡片 -->
        <div class="modal-panel dialog-panel relative rounded-t-2xl sm:rounded-2xl p-4 sm:p-6 w-full sm:mx-4 max-h-[88dvh] sm:max-h-[90vh] pb-[calc(1rem+env(safe-area-inset-bottom))] sm:pb-6 overflow-auto" :class="wide ? 'sm:max-w-4xl' : 'max-w-lg'">
          <div class="flex items-center justify-between gap-3 mb-4">
            <h3 class="text-lg font-bold text-foreground">{{ title }}</h3>
            <!-- closable=false 表示强制引导（如安全问题设置），不渲染叉叉避免"点了没反应"；
                 closable 必须给默认值 true，否则 Vue 的 Boolean casting 把未传当 false，叉叉全消失 -->
            <button
              v-if="closable"
              @click="handleClose"
              class="w-9 h-9 -mr-2 shrink-0 rounded-full flex items-center justify-center text-muted-foreground bg-muted/60 hover:bg-muted hover:text-foreground transition-colors"
              aria-label="关闭"
            >
              <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12" /></svg>
            </button>
          </div>
          <div>
            <slot />
          </div>
          <div v-if="$slots.footer" class="mt-5 flex flex-wrap items-center justify-end gap-2 border-t border-border pt-3">
            <slot name="footer" />
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
import { watch, onBeforeUnmount } from 'vue'
import { lockBodyScroll, unlockBodyScroll } from '../utils/scroll-lock'

const props = withDefaults(
  defineProps<{
    modelValue: boolean
    title?: string
    closable?: boolean
    /**
     * 宽版弹窗：桌面端放宽到 max-w-4xl。
     *
     * 给「内容本身就宽」的弹窗用——收费单据是六列明细表，min-content 已超过
     * 默认的 max-w-lg(512px)，塞进窄面板里最右侧的「金额 / 缴费状态」会被
     * overflow-auto 直接裁掉（GitHub issue #3 现象①）。手机端不受影响：
     * 窄屏本来就靠单据自己的卡片化明细渲染。
     */
    wide?: boolean
  }>(),
  { title: '', closable: true, wide: false },
)

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
}>()

function handleClose() {
  if (!props.closable) return
  emit('update:modelValue', false)
}

// 弹窗打开时锁住背景滚动（手机 app 惯例）
watch(() => props.modelValue, (open) => {
  if (open) lockBodyScroll()
  else unlockBodyScroll()
})

onBeforeUnmount(() => {
  if (props.modelValue) unlockBodyScroll()
})
</script>

<style scoped>
/* 手机端：面板从屏幕底部滑入滑出（bottom sheet）；桌面端：居中缩放淡入 */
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
