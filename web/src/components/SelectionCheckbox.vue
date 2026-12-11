<template>
  <!-- 列表勾选框：表头用 head 模式（支持半选），行内用默认模式。
       统一 accent 颜色与尺寸，避免各页各写一套 input。 -->
  <input
    type="checkbox"
    class="h-4 w-4 shrink-0 cursor-pointer accent-brand-500"
    :checked="checked"
    :indeterminate.prop="indeterminate"
    :aria-label="label"
    @change="onChange"
    @click.stop
  />
</template>

<script setup lang="ts">
const props = withDefaults(defineProps<{
  checked?: boolean
  indeterminate?: boolean
  label: string
}>(), {
  checked: false,
  indeterminate: false,
})

const emit = defineEmits<{ change: [checked: boolean] }>()

function onChange(event: Event) {
  emit('change', (event.target as HTMLInputElement).checked)
}
</script>
