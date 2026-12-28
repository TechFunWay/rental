import { defineStore } from 'pinia'
import { ref } from 'vue'
import request from '../api/request'

export const receiptFieldDefs = [
  { key: 'tenant', label: '租户' },
  { key: 'period', label: '账期' },
  { key: 'cycle', label: '缴费周期' },
  { key: 'coverage', label: '计租区间' },
  { key: 'read_at', label: '抄表日期' },
  { key: 'issue_date', label: '开票日期' },
  { key: 'paid', label: '已收金额' },
  { key: 'outstanding', label: '欠缴 / 状态' },
  { key: 'issuer', label: '开单人' },
  { key: 'remark', label: '账单备注' },
  { key: 'contact', label: '联系电话' },
  { key: 'signature', label: '签字栏' },
  { key: 'readings', label: '抄表读数' },
  { key: 'unit_price', label: '单价' },
] as const

export type ReceiptFieldKey = (typeof receiptFieldDefs)[number]['key']

export interface ReceiptCustomField {
  key: string
  label: string
  value: string
  enabled: boolean
  sort: number
}

export interface ReceiptSettings {
  fields: Record<ReceiptFieldKey, boolean>
  custom_fields: ReceiptCustomField[]
}

/** Bill 模型新增的快照字段；identity/root 未接入前旧账单为空。 */
export interface ReceiptBillSnapshot {
  issuer_name?: string
  room_label?: string
}

export function defaultReceiptSettings(): ReceiptSettings {
  const fields = {} as Record<ReceiptFieldKey, boolean>
  for (const def of receiptFieldDefs) fields[def.key] = def.key !== "issuer"
  return { fields, custom_fields: [] }
}

export function cloneReceiptSettings(settings: ReceiptSettings): ReceiptSettings {
  return {
    fields: { ...settings.fields },
    custom_fields: settings.custom_fields.map((field) => ({ ...field })),
  }
}

/** 后端异常或旧响应时回退旧版默认，避免设置页/单据白屏。 */
export function normalizeReceiptSettings(input: unknown): ReceiptSettings {
  const defaults = defaultReceiptSettings()
  if (!input || typeof input !== "object") return defaults
  const raw = input as Partial<ReceiptSettings>
  if (raw.fields && typeof raw.fields === "object") {
    for (const def of receiptFieldDefs) {
      const value = (raw.fields as Record<string, unknown>)[def.key]
      if (typeof value === "boolean") defaults.fields[def.key] = value
    }
  }
  if (Array.isArray(raw.custom_fields)) {
    defaults.custom_fields = raw.custom_fields
      .filter((field): field is ReceiptCustomField => !!field && typeof field === "object")
      .map((field) => ({
        key: String(field.key || ""),
        label: String(field.label || ""),
        value: String(field.value || ""),
        enabled: field.enabled !== false,
        sort: Number.isFinite(Number(field.sort)) ? Number(field.sort) : 0,
      }))
      .sort((a, b) => a.sort - b.sort || a.key.localeCompare(b.key))
      .slice(0, 20)
  }
  return defaults
}

export const useReceiptStore = defineStore('receipt', () => {
  const settings = ref<ReceiptSettings>(defaultReceiptSettings())
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')

  async function load() {
    if (loading.value) return
    loading.value = true
    error.value = ''
    try {
      const res = await request.get('/api/rental/receipt-settings')
      if (res.data?.code === 0) {
        settings.value = normalizeReceiptSettings(res.data.data?.settings ?? res.data.data)
      } else {
        error.value = res.data?.message || '加载收据设置失败'
      }
    } catch {
      error.value = '加载收据设置失败'
    } finally {
      loading.value = false
    }
  }

  async function save(next: ReceiptSettings): Promise<boolean> {
    if (saving.value) return false
    saving.value = true
    error.value = ''
    try {
      const res = await request.put('/api/rental/receipt-settings', { settings: next })
      if (res.data?.code === 0) {
        settings.value = normalizeReceiptSettings(res.data.data?.settings ?? next)
        return true
      }
      error.value = res.data?.message || '保存收据设置失败'
    } catch {
      error.value = '保存收据设置失败'
    } finally {
      saving.value = false
    }
    return false
  }

  function reset() {
    return save(defaultReceiptSettings())
  }

  return { settings, loading, saving, error, load, save, reset }
})
