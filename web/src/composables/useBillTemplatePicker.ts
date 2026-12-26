// composables/useBillTemplatePicker.ts — 账单页的模板列表/详情缓存与单据、批量打印两套选择状态。
//
// 背景（2026-12-26）：账单模板接入单张单据、批量打印、批量 PDF 后，模板列表加载、
// 详情缓存、并发去重、失败回退与「模板偏好」状态散落在 2000+ 行的 BillsView 里。
// 抽成独立组合式函数后：
//   - 列表接口失败不把 templatesLoaded 置为成功，下次打开单据/批量入口会重试；
//   - 同一模板的详情请求按 ID 去重，避免多处同时打开时重复请求；
//   - 单张与批量各自维护选择，互不影响；任意一方失败只回退自己到系统默认收费单据。
import { computed, ref } from 'vue'
import { getBillTemplate, getBillTemplates, type BillTemplateDetail, type BillTemplateSummary } from '../api/rental'
import { toast } from '../utils/toast'

export function useBillTemplatePicker() {
  const billTemplates = ref<BillTemplateSummary[]>([])
  const templateDetails = ref<Record<number, BillTemplateDetail>>({})
  /** 页面级模板偏好：单张单据、批量打印与批量 PDF 初始优先使用，未选过则用台账默认模板。 */
  const preferredTemplateId = ref(0)
  const receiptTemplateId = ref(0)
  const batchTemplateId = ref(0)
  const templateLoadPromises = new Map<number, Promise<BillTemplateDetail | null>>()
  const templatesLoaded = ref(false)
  let listLoadPromise: Promise<void> | null = null

  const activeReceiptTemplate = computed<BillTemplateDetail | null>(() =>
    receiptTemplateId.value ? templateDetails.value[receiptTemplateId.value] || null : null)
  const activeBatchTemplate = computed<BillTemplateDetail | null>(() =>
    batchTemplateId.value ? templateDetails.value[batchTemplateId.value] || null : null)
  const receiptTemplateLoading = computed(() => receiptTemplateId.value > 0 && !templateDetails.value[receiptTemplateId.value])
  const batchTemplateLoading = computed(() => batchTemplateId.value > 0 && !templateDetails.value[batchTemplateId.value])

  async function loadBillTemplates(): Promise<void> {
    if (listLoadPromise) return listLoadPromise
    listLoadPromise = (async () => {
      try {
        const res = await getBillTemplates()
        const env = res.data
        if (env?.code !== 0) return
        const list = env.data?.items || []
        billTemplates.value = list
        const valid = new Set(list.map((t) => t.id))
        const nextCache: Record<number, BillTemplateDetail> = {}
        for (const [key, detail] of Object.entries(templateDetails.value)) {
          const id = Number(key)
          if (valid.has(id)) nextCache[id] = detail
        }
        templateDetails.value = nextCache
        if (!valid.has(preferredTemplateId.value)) {
          preferredTemplateId.value = list.find((t) => t.is_default)?.id || 0
        }
        templatesLoaded.value = true
      } catch {
        // 模板接口异常不阻塞账单页：单据自动回落系统默认收费单据样式，下次打开再重试。
      }
    })().finally(() => {
      listLoadPromise = null
    })
    return listLoadPromise
  }

  async function ensureTemplateLoaded(id: number): Promise<BillTemplateDetail | null> {
    if (!id) return null
    const cached = templateDetails.value[id]
    if (cached) return cached
    let pending = templateLoadPromises.get(id)
    if (!pending) {
      pending = getBillTemplate(id)
        .then((res) => {
          const env = res.data
          if (env?.code !== 0 || !env.data) return null
          templateDetails.value = { ...templateDetails.value, [id]: env.data }
          return env.data
        })
        .catch(() => null)
        .finally(() => {
          templateLoadPromises.delete(id)
        })
      templateLoadPromises.set(id, pending)
    }
    return pending
  }

  async function loadSelectedReceiptTemplate(id: number) {
    const detail = await ensureTemplateLoaded(id)
    if (!detail && receiptTemplateId.value === id) {
      receiptTemplateId.value = 0
      if (preferredTemplateId.value === id) preferredTemplateId.value = 0
      toast('模板加载失败，已切换回系统默认收费单据', 'error')
    }
  }

  function onReceiptTemplatePick() {
    const id = Number(receiptTemplateId.value) || 0
    receiptTemplateId.value = id
    preferredTemplateId.value = id
    if (id) void loadSelectedReceiptTemplate(id)
  }

  async function loadSelectedBatchTemplate(id: number) {
    const detail = await ensureTemplateLoaded(id)
    if (!detail && batchTemplateId.value === id) {
      batchTemplateId.value = 0
      toast('模板加载失败，已切换回系统默认收费单据', 'error')
    }
  }

  function onBatchTemplatePick() {
    const id = Number(batchTemplateId.value) || 0
    batchTemplateId.value = id
    if (id) void loadSelectedBatchTemplate(id)
  }

  return {
    billTemplates,
    templateDetails,
    preferredTemplateId,
    receiptTemplateId,
    batchTemplateId,
    templatesLoaded,
    activeReceiptTemplate,
    activeBatchTemplate,
    receiptTemplateLoading,
    batchTemplateLoading,
    loadBillTemplates,
    ensureTemplateLoaded,
    loadSelectedReceiptTemplate,
    onReceiptTemplatePick,
    loadSelectedBatchTemplate,
    onBatchTemplatePick,
  }
}
