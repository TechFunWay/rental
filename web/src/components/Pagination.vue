<template>
  <div class="flex flex-wrap items-center justify-between gap-2 px-4 py-3 text-sm text-muted-foreground border-t border-border">
    <span>共 {{ total }} 条</span>
    <div class="flex items-center gap-2">
      <button class="btn-ghost !px-3 !py-1.5" :disabled="page <= 1" @click="$emit('change', page - 1)">上一页</button>
      <label class="flex items-center gap-1 whitespace-nowrap">
        <span>第</span>
        <input
          v-model.number="jumpPage"
          type="number"
          min="1"
          :max="pages"
          inputmode="numeric"
          aria-label="页码"
          class="input-field !w-16 !px-2 !py-1 text-center tabular-nums"
          @keyup.enter="jump"
          @blur="jump"
        />
        <span>/ {{ pages }} 页</span>
      </label>
      <button class="btn-ghost !px-3 !py-1.5" :disabled="page >= pages" @click="$emit('change', page + 1)">下一页</button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'

const props = defineProps<{
  total: number
  page: number
  pageSize: number
}>()

const emit = defineEmits<{ change: [page: number] }>()

const pages = computed(() => Math.max(1, Math.ceil(props.total / props.pageSize)))
const jumpPage = ref(props.page)

watch(() => props.page, (value) => { jumpPage.value = value })

function jump() {
  const target = Math.min(pages.value, Math.max(1, Math.trunc(Number(jumpPage.value) || 1)))
  jumpPage.value = target
  if (target !== props.page) emit('change', target)
}
</script>
