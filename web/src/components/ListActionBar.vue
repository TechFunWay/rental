<template>
  <!-- 表格卡片内顶部工具栏（2026-12-10 用户定：功能按钮放在表格卡片顶部那一行）：
       左侧是本页功能按钮（新建、导入导出、模板、PDF、打印、批量操作等），
       右侧是列设置等视图工具。按钮统一压缩到紧凑尺寸，避免占掉一行高度。 -->
  <div class="list-action-bar flex min-h-9 flex-wrap items-center gap-1.5 border-b border-border bg-surface px-3 py-1.5">
    <slot />
    <div v-if="$slots.extra" class="ml-auto flex items-center gap-1.5">
      <slot name="extra" />
    </div>
  </div>
</template>

<style scoped>
/* slot 里的按钮来自父组件，用 :deep 压到紧凑尺寸（比 btn-ghost/btn-brand 单类优先级高）。 */
.list-action-bar :deep(button) {
  padding: 0.3rem 0.6rem;
  font-size: 0.75rem;
  line-height: 1.1rem;
  border-radius: 0.5rem;
  gap: 0.25rem;
}
.list-action-bar :deep(button svg) {
  width: 0.875rem;
  height: 0.875rem;
}
</style>
