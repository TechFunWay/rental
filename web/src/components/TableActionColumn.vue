<template>
  <!-- 表格操作列的统一单元格（2026-12-10 用户要求「固定列功能做进表格组件」）：
       表头与数据行都用这个组件，保证下列行为在所有列表页完全一致，
       不再由各页手写 class/内联样式而出现「有的页固定、有的页被裁」：
       1) sticky 固定到右侧（右侧边界、层级、背景、左边分隔阴影统一在 style.css 的 .sticky-action-column 定义）；
       2) 数据行加 data-table-action 标记，useResizableColumns(actionColumnKey) 依赖它自动测量内容宽度并撑够，
          历史保存的窄列宽也不会把「删除」等按钮挤出可视区；
       3) 表头自带列宽拖拽手柄与双击复位。
       内边距默认 py-3 px-4，紧凑表格传 padding="py-2.5 px-3"。 -->
  <component
    :is="tag"
    :colspan="colspan"
    :rowspan="rowspan"
    data-table-action
    :class="[
      'text-right',
      nowrap ? 'whitespace-nowrap' : '',
      padding,
      tag === 'th' ? 'relative font-medium' : '',
      sticky ? 'sticky-action-column' : '',
    ]"
  >
    <slot>{{ label }}</slot>
    <span
      v-if="tag === 'th' && resizable"
      class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40"
      role="separator"
      aria-orientation="vertical"
      tabindex="0"
      :aria-label="`调整${label}列宽`"
      @pointerdown="$emit('resize', $event)"
      @keydown="$emit('resize-keydown', $event)"
      @dblclick.stop="$emit('reset-width')"
      @click.stop
    ></span>
  </component>
</template>

<script setup lang="ts">
withDefaults(defineProps<{
  tag: 'th' | 'td'
  sticky?: boolean
  label?: string
  colspan?: number | string
  rowspan?: number | string
  padding?: string
  resizable?: boolean
  nowrap?: boolean
}>(), {
  sticky: false,
  label: '操作',
  padding: 'py-3 px-4',
  resizable: false,
  nowrap: true,
})

defineEmits<{
  resize: [event: PointerEvent]
  'resize-keydown': [event: KeyboardEvent]
  'reset-width': []
}>()
</script>
