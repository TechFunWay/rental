// composables/useTableSelection.ts — 数据列表勾选的统一实现（2026-12-10 用户要求全部列表支持勾选）。
//
// 之前租户、账单、抄表三页各写了一遍「selectedIds / allPageSelected / toggleSelected /
// toggleAllPage」，房源与收款干脆没有。这里收成一处：
//   - selectedIds 跨页保留（翻页勾选后一起批量操作）
//   - allPageSelected 只看当前页，避免用户以为「全选」是全库
//   - toggleAllPage 只加减当前页，不动其它页已勾选的
//   - clear 供筛选/重置/批量操作完成后调用
//   - selectedRows 给调用方按 id 取回当前页勾选行（导出、批量打印用）
import { computed, ref, type Ref } from 'vue'

export interface TableSelection<T> {
  selectedIds: Ref<number[]>
  selectedCount: Readonly<Ref<number>>
  allPageSelected: Readonly<Ref<boolean>>
  somePageSelected: Readonly<Ref<boolean>>
  selectedRows: Readonly<Ref<T[]>>
  isSelected: (id: number) => boolean
  toggle: (id: number) => void
  toggleAllPage: () => void
  clear: () => void
}

/**
 * @param rows 当前页数据（需带 id 字段）
 * @param getId 取 id 的方式，默认 row.id
 */
export function useTableSelection<T extends { id: number }>(
  rows: Ref<T[]>,
  getId: (row: T) => number = (row) => row.id,
): TableSelection<T> {
  const selectedIds = ref<number[]>([])

  const selectedCount = computed(() => selectedIds.value.length)

  const allPageSelected = computed(() => {
    if (rows.value.length === 0) return false
    return rows.value.every((row) => selectedIds.value.includes(getId(row)))
  })

  const somePageSelected = computed(() => {
    if (selectedIds.value.length === 0) return false
    return !allPageSelected.value && rows.value.some((row) => selectedIds.value.includes(getId(row)))
  })

  const selectedRows = computed(() => rows.value.filter((row) => selectedIds.value.includes(getId(row))))

  function isSelected(id: number) {
    return selectedIds.value.includes(id)
  }

  function toggle(id: number) {
    selectedIds.value = selectedIds.value.includes(id)
      ? selectedIds.value.filter((item) => item !== id)
      : [...selectedIds.value, id]
  }

  function toggleAllPage() {
    if (rows.value.length === 0) return
    const pageIds = new Set(rows.value.map((row) => getId(row)))
    if (allPageSelected.value) {
      selectedIds.value = selectedIds.value.filter((id) => !pageIds.has(id))
    } else {
      selectedIds.value = [...new Set([...selectedIds.value, ...pageIds])]
    }
  }

  function clear() {
    selectedIds.value = []
  }

  return { selectedIds, selectedCount, allPageSelected, somePageSelected, selectedRows, isSelected, toggle, toggleAllPage, clear }
}
