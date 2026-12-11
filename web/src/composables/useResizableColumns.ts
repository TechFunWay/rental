import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useAuthStore } from '../stores/auth'

export interface ResizableColumnConfig {
  key: string
  label?: string
  defaultWidth: number
  minWidth?: number
  maxWidth?: number
  hideable?: boolean
  defaultVisible?: boolean
}

const defaultMinWidth = 64
const defaultMaxWidth = 800

export function useResizableColumns(
  storageKey: string,
  columns: ResizableColumnConfig[],
  options: { defaultStickyAction?: boolean; actionColumnKey?: string } = {},
) {
  const authStore = useAuthStore()
  const configs = new Map(columns.map((column) => [column.key, column]))
  const defaults = Object.fromEntries(columns.map((column) => [column.key, column.defaultWidth])) as Record<string, number>
  const widths = ref<Record<string, number>>({ ...defaults })
  const defaultVisibility = Object.fromEntries(columns.map((column) => [column.key, column.defaultVisible !== false])) as Record<string, boolean>
  const visibility = ref<Record<string, boolean>>({ ...defaultVisibility })
  const stickyAction = ref(options.defaultStickyAction === true)
  // 操作列宽度是否被用户手动拖过：没拖过就按内容自适应（收起按钮后不留大片空白），
  // 拖过就完全尊重用户设置的宽度，只在按钮被裁时兜底撑宽。
  const actionWidthTouched = ref(false)
  const storage = computed(() => `rental.table-widths.${authStore.user?.id ?? 'anonymous'}.${storageKey}`)
  const preferencesStorage = computed(() => `rental.table-columns.${authStore.user?.id ?? 'anonymous'}.${storageKey}`)

  let activeCleanup: (() => void) | null = null

  function clamp(key: string, value: number) {
    const config = configs.get(key)
    const min = config?.minWidth ?? defaultMinWidth
    const max = config?.maxWidth ?? defaultMaxWidth
    return Math.min(max, Math.max(min, Math.round(value)))
  }

  function load() {
    activeCleanup?.()
    activeCleanup = null
    const next = { ...defaults }
    try {
      const raw = localStorage.getItem(storage.value)
      if (raw) {
        const saved = JSON.parse(raw) as Record<string, unknown>
        for (const [key, value] of Object.entries(saved)) {
          if (configs.has(key) && typeof value === 'number' && Number.isFinite(value)) {
            next[key] = clamp(key, value)
          }
        }
      }
    } catch {
      // 隐私模式或损坏数据：回退默认列宽。
    }
    widths.value = next
  }

  function persist() {
    try {
      localStorage.setItem(storage.value, JSON.stringify(widths.value))
    } catch {
      // 列宽是纯界面偏好，存储失败不影响列表使用。
    }
  }

  function loadPreferences() {
    const next = { ...defaultVisibility }
    let nextSticky = options.defaultStickyAction === true
    try {
      const raw = localStorage.getItem(preferencesStorage.value)
      if (raw) {
        const saved = JSON.parse(raw) as { visible?: Record<string, unknown>; stickyAction?: unknown; stickyActionTouched?: unknown; actionWidthTouched?: unknown }
        for (const [key, value] of Object.entries(saved.visible ?? {})) {
          if (configs.has(key) && typeof value === 'boolean') next[key] = value
        }
        if (saved.actionWidthTouched === true) actionWidthTouched.value = true
        if (typeof saved.stickyAction === 'boolean') {
          nextSticky = options.defaultStickyAction === true && saved.stickyActionTouched !== true
            ? true
            : saved.stickyAction
        }
      }
    } catch {
      // 隐私模式或损坏数据：回退默认列显示与不固定操作列。
    }
    visibility.value = next
    stickyAction.value = nextSticky
  }

  function persistPreferences() {
    try {
    localStorage.setItem(preferencesStorage.value, JSON.stringify({ visible: visibility.value, stickyAction: stickyAction.value, stickyActionTouched: true, actionWidthTouched: actionWidthTouched.value }))
    } catch {
      // 列显示与固定是纯界面偏好，存储失败不影响列表使用。
    }
  }

  function isVisible(key: string) {
    return visibility.value[key] !== false
  }

  function toggleColumn(key: string) {
    const config = configs.get(key)
    if (!config || config.hideable === false) return
    const visibleCount = columns.filter((column) => isVisible(column.key)).length
    if (isVisible(key) && visibleCount <= 1) return
    visibility.value = { ...visibility.value, [key]: !isVisible(key) }
    persistPreferences()
  }

  function resetColumns() {
    visibility.value = { ...defaultVisibility }
    stickyAction.value = options.defaultStickyAction === true
    actionWidthTouched.value = false
    persistPreferences()
    scheduleAutoFit()
  }

  function toggleStickyAction() {
    stickyAction.value = !stickyAction.value
    persistPreferences()
  }

  function startResize(event: PointerEvent, key: string) {
    if (!configs.has(key)) return
    event.preventDefault()
    event.stopPropagation()
    // 用户主动拖操作列 → 之后按他的宽度来，不再自动贴合内容。
    if (key === options.actionColumnKey) actionWidthTouched.value = true
    activeCleanup?.()

    const startX = event.clientX
    const startWidth = widths.value[key] ?? defaults[key]
    const onMove = (moveEvent: PointerEvent) => {
      widths.value = {
        ...widths.value,
        [key]: clamp(key, startWidth + moveEvent.clientX - startX),
      }
    }
    const cleanup = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
      activeCleanup = null
    }
    const onUp = () => {
      cleanup()
      persist()
    }

    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp, { once: true })
    window.addEventListener('pointercancel', onUp, { once: true })
    activeCleanup = cleanup
  }

  function resizeKeydown(event: KeyboardEvent, key: string) {
    if (!configs.has(key) || (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight')) return
    event.preventDefault()
    event.stopPropagation()
    const step = event.shiftKey ? 50 : 10
    const delta = event.key === 'ArrowRight' ? step : -step
    widths.value = {
      ...widths.value,
      [key]: clamp(key, (widths.value[key] ?? defaults[key]) + delta),
    }
    persist()
  }

  function resetColumn(key: string) {
    if (!configs.has(key)) return
    widths.value = { ...widths.value, [key]: defaults[key] }
    persist()
  }

  function resetWidths() {
    widths.value = { ...defaults }
    actionWidthTouched.value = false
    persistPreferences()
    persist()
    scheduleAutoFit()
  }

  // ---- 操作列自适应（2026-12-10 用户要求「固定列功能做进表格组件」）----
  // 操作列宽度是用户可拖的偏好，但按钮数量随权限变化（多一个「删除」就多 40px），
  // 用户早期保存的窄宽度会把最后一个按钮挤出可视区（房源页「删除」被裁掉就是这么来的）。
  // 这里统一在组件层兜底：测量操作列真实内容宽度，不足就自动撑到刚好放得下，
  // 覆盖任何历史保存值，页面无需各自处理。
  const tableRef = ref<HTMLElement | null>(null)
  let actionObserver: MutationObserver | null = null
  let actionFrame = 0

  function measureActionCell(cell: HTMLElement): number {
    const style = window.getComputedStyle(cell)
    const padLeft = parseFloat(style.paddingLeft) || 0
    const padRight = parseFloat(style.paddingRight) || 0
    const explicitGap = parseFloat(style.columnGap) || 0
    const children = [...cell.children].filter((el) => {
      const tag = el.tagName.toLowerCase()
      // 跳过拖拽手柄等绝对定位装饰元素
      return !(tag === 'span' && el.getAttribute('role') === 'separator')
    }) as HTMLElement[]
    if (children.length === 0) return 0
    const gap = explicitGap || 12
    const content = children.reduce((sum, el) => sum + el.getBoundingClientRect().width, 0)
    return Math.ceil(content + gap * (children.length - 1) + padLeft + padRight)
  }

  function autoFitActionColumn() {
    const key = options.actionColumnKey
    const table = tableRef.value
    if (!key || !table || !configs.has(key)) return
    const cells = table.querySelectorAll('tbody td[data-table-action], thead th[data-table-action]')
    if (cells.length === 0) return
    let need = 0
    cells.forEach((cell) => {
      const w = measureActionCell(cell as HTMLElement)
      if (w > need) need = w
    })
    if (need <= 0) return
    const current = widths.value[key] ?? defaults[key] ?? 0
    if (!actionWidthTouched.value) {
      // 没手动拖过：宽度跟着内容走，既不裁按钮也不留大片空白（收起操作后尤其明显）。
      const target = clamp(key, need)
      if (Math.abs(target - current) > 1) {
        widths.value = { ...widths.value, [key]: target }
      }
      return
    }
    // 手动拖过：尊重用户宽度，仅在按钮会被裁时兜底撑宽。
    if (need > current) {
      widths.value = { ...widths.value, [key]: clamp(key, need) }
    }
  }

  function scheduleAutoFit() {
    if (!options.actionColumnKey) return
    cancelAnimationFrame(actionFrame)
    actionFrame = requestAnimationFrame(() => nextTick(autoFitActionColumn))
  }

  function bindActionColumnObserver() {
    if (!options.actionColumnKey || typeof MutationObserver === 'undefined') return
    if (!tableRef.value) return
    actionObserver?.disconnect()
    actionObserver = new MutationObserver(scheduleAutoFit)
    actionObserver.observe(tableRef.value, { childList: true, subtree: true, characterData: true })
  }

  function tableStyle(keys: string[], extraWidth = 0) {
    const width = extraWidth + keys.reduce((sum, key) => sum + (widths.value[key] ?? defaults[key] ?? 100), 0)
    // 列宽总和不足一屏时表格铺满容器，避免右侧留空白；总和超出一屏时
    // 由 minWidth 撑开并交给 TableScroll 横向滚动。列宽仍按用户设置生效。
    return { width: '100%', minWidth: `${width}px` }
  }

  watch(storage, () => {
    load()
    loadPreferences()
    scheduleAutoFit()
  }, { immediate: true })

  // 数据变化（翻页/筛选）与窗口缩放后重新测量操作列，保证新增按钮不被裁掉。
  watch(tableRef, (el) => {
    if (!el) return
    bindActionColumnObserver()
    scheduleAutoFit()
  }, { flush: 'post' })

  const onWindowResize = () => scheduleAutoFit()
  if (typeof window !== 'undefined') window.addEventListener('resize', onWindowResize)

  onBeforeUnmount(() => {
    activeCleanup?.()
    actionObserver?.disconnect()
    cancelAnimationFrame(actionFrame)
    if (typeof window !== 'undefined') window.removeEventListener('resize', onWindowResize)
  })

  return {
    widths, startResize, resizeKeydown, resetColumn, resetWidths, tableStyle,
    isVisible, toggleColumn, resetColumns, stickyAction, toggleStickyAction,
    tableRef, autoFitActionColumn,
  }
}
