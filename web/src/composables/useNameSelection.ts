// composables/useNameSelection.ts — 按「文件名」勾选的列表选择（备份/导出存档等）。
//
// 这些列表的每条记录没有数字 id，唯一键是文件名；行为与 useTableSelection 一致：
// 选中集合跨刷新保留、支持本页全选与半选态、清空。
import { computed, ref, type Ref } from 'vue'

export function useNameSelection(names: Readonly<Ref<readonly string[]>>) {
  const selectedNames = ref<string[]>([])

  const count = computed(() => selectedNames.value.length)

  const allSelected = computed(() => {
    if (names.value.length === 0) return false
    return names.value.every((name) => selectedNames.value.includes(name))
  })

  const someSelected = computed(() => {
    if (selectedNames.value.length === 0) return false
    return !allSelected.value && names.value.some((name) => selectedNames.value.includes(name))
  })

  function isSelected(name: string) {
    return selectedNames.value.includes(name)
  }

  function toggle(name: string) {
    selectedNames.value = selectedNames.value.includes(name)
      ? selectedNames.value.filter((item) => item !== name)
      : [...selectedNames.value, name]
  }

  function toggleAll() {
    if (names.value.length === 0) return
    const pageSet = new Set(names.value)
    if (allSelected.value) {
      selectedNames.value = selectedNames.value.filter((name) => !pageSet.has(name))
    } else {
      selectedNames.value = [...new Set([...selectedNames.value, ...names.value])]
    }
  }

  function clear() {
    selectedNames.value = []
  }

  return { selectedNames, count, allSelected, someSelected, isSelected, toggle, toggleAll, clear }
}