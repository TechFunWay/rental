import request from './request'
import { download, exportFilename, withLedgerUrl } from './rental'

export interface MeterExportParams {
  period_from?: string
  period_to?: string
  bill_status?: 'billed' | 'unbilled' | ''
  community?: string
  building?: string
  unit?: string
  floor?: string
  room_id?: number
  ids?: number[]
  /** 自选导出字段（导出表头逐字）；不传 = 导出全部字段 */
  fields?: string[]
}

export interface PaymentExportParams {
  period_from?: string
  period_to?: string
  keyword?: string
  community?: string
  building?: string
  unit?: string
  floor?: string
  room_id?: number
  /** 勾选导出：只导这些收款记录（2026-12-10 用户要求所有列表支持勾选） */
  ids?: string
  /** 自选导出字段（导出表头逐字）；不传 = 导出全部字段 */
  fields?: string[]
}

function queryOf(params: MeterExportParams | PaymentExportParams) {
  const q = new URLSearchParams()
  // 列表导出统一走 xlsx 文本格式，避免 WPS/Excel 把 2026-12、2026-12-26 自动转成 Dec-26、2026/12/26。
  q.set('format', 'xlsx')
  for (const [key, value] of Object.entries(params)) {
    if (Array.isArray(value)) {
      for (const item of value) q.append(key, String(item))
    } else if (value !== undefined && value !== '') {
      q.set(key, String(value))
    }
  }
  const qs = q.toString()
  return qs ? `?${qs}` : ''
}

export function exportMeterRecords(params: MeterExportParams = {}) {
  download(withLedgerUrl(`/api/rental/meter-records/export${queryOf(params)}`), exportFilename('抄表记录', 'xlsx'), true)
}

export function batchDeleteMeterRecords(ids: number[]) {
  return request.post<{
    code: number
    message: string
    data: {
      deleted: number
      total?: number
      success?: number
      success_ids?: number[]
      failed?: { id: number; name: string; reason: string }[]
    }
  }>(
    withLedgerUrl('/api/rental/meter-records/batch-delete'),
    { ids },
  )
}

export function exportPayments(params: PaymentExportParams = {}) {
  download(withLedgerUrl(`/api/rental/payments/export${queryOf(params)}`), exportFilename('收款记录', 'xlsx'), true)
}
