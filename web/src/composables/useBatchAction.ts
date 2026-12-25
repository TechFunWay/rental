// composables/useBatchAction.ts — 列表批量操作的统一执行与结果提示（2026-12-25）。
//
// 批量删除 / 批量归档 / 批量撤回等接口统一返回 { total, success, success_ids, failed }，
// 这里把「确认弹窗 → 调用接口 → 结果弹窗（含每一条失败原因）→ 刷新列表」串成一处，
// 各列表页只关心按钮、文案与调用哪个接口，不再各写一套。
import { reactive, ref } from 'vue'
import type { AxiosResponse } from 'axios'
import { toast } from '../utils/toast'

export interface BatchItemFailure {
  id: number
  name: string
  reason: string
}

export interface BatchResult {
  total: number
  success: number
  success_ids?: number[]
  failed: BatchItemFailure[]
}

export interface BatchActionOptions {
  /** 结果弹窗标题，如「批量删除结果」 */
  title: string
  /** 动作词，用于「成功删除 8 项 / 2 项未删除」与原因列表，如「删除」「归档」「撤回」 */
  action: string
  /** 量词，如「间」「人」「张」「条」「笔」「个」 */
  unit?: string
  /** 确认弹窗标题，默认「批量 + 动作」 */
  confirmTitle?: string
  /** 确认弹窗说明（写清总数与可删除条件） */
  confirmMessage: string
  /** 确认按钮文案，默认「确定 + 动作」 */
  confirmText?: string
  /** 是否红色危险确认（删除/撤回默认红色；归档/恢复等可传 false） */
  danger?: boolean
  /** 实际调用后端；返回统一批结果，失败直接 throw */
  run: () => Promise<BatchResult>
  /** 处理完成后的回调（刷新列表、清空勾选等） */
  onDone?: () => void | Promise<void>
}

/** 从 axios 响应里取出统一批结果；HTTP 200 但业务码非 0 时抛出可展示的错误。 */
export function batchResultOf(res: AxiosResponse): BatchResult {
  const body = res?.data
  if (!body || body.code !== 0) {
    throw new Error(body?.message || '批量操作失败')
  }
  const data = body.data || {}
  return {
    total: Number(data.total ?? 0),
    success: Number(data.success ?? 0),
    success_ids: Array.isArray(data.success_ids) ? data.success_ids : [],
    failed: Array.isArray(data.failed) ? data.failed : [],
  }
}

/** 把异常转成一句可展示的提示（优先使用后端 message）。 */
export function batchErrorMessage(err: unknown, fallback = '操作失败，请稍后重试'): string {
  const e = err as { message?: string; response?: { data?: { message?: string } } }
  const fromServer = e?.response?.data?.message
  if (fromServer) return fromServer
  if (e?.message && !/^Request failed/i.test(e.message)) return e.message
  return fallback
}

export function useBatchAction() {
  const confirm = reactive({
    show: false,
    title: '',
    message: '',
    confirmText: '确定',
    danger: true,
  })
  const result = reactive({
    show: false,
    title: '',
    action: '',
    unit: '项',
    total: 0,
    success: 0,
    failed: [] as BatchItemFailure[],
  })
  const running = ref(false)
  let pending: BatchActionOptions | null = null

  /** 发起一次批量操作：先弹确认框，确认后再真正调用接口。 */
  function execute(opts: BatchActionOptions) {
    if (running.value) return
    pending = opts
    confirm.title = opts.confirmTitle ?? `批量${opts.action}`
    confirm.message = opts.confirmMessage
    confirm.confirmText = opts.confirmText ?? `确定${opts.action}`
    confirm.danger = opts.danger !== false
    confirm.show = true
  }

  /** 绑定到 <ConfirmDialog @confirm>。 */
  async function confirmRun() {
    const opts = pending
    if (!opts || running.value) return
    running.value = true
    try {
      const r = await opts.run()
      result.title = opts.title
      result.action = opts.action
      result.unit = opts.unit || '项'
      result.total = r.total
      result.success = r.success
      result.failed = r.failed
      result.show = true
      pending = null
      await opts.onDone?.()
    } catch (err) {
      toast(batchErrorMessage(err, `批量${opts.action}失败，请稍后重试`), 'error')
    } finally {
      running.value = false
    }
  }

  /** 已经由页面自己的弹窗（如批量撤回要填理由）完成确认时，直接执行不再二次确认。 */
  async function runNow(opts: BatchActionOptions) {
    if (running.value) return
    pending = opts
    await confirmRun()
  }

  return { confirm, result, running, execute, confirmRun, runNow }
}