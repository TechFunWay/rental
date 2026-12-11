import request from './request'

export type BusinessConfigType = 'text' | 'switch' | 'radio' | 'multiselect' | 'json'

export interface BusinessConfigOption {
  label: string
  value: string
}

export interface BusinessConfigField {
  key: string
  label: string
  type: 'text' | 'number' | 'switch' | 'radio'
  options?: BusinessConfigOption[]
  default?: unknown
  readonly?: boolean
}

export interface BusinessConfigOptions {
  options?: BusinessConfigOption[]
  mode?: 'fixed' | 'dynamic' | 'hybrid'
  fields?: BusinessConfigField[]
}

export interface BusinessConfig {
  id: number
  name: string
  key: string
  type: BusinessConfigType
  value: unknown
  value_raw: string | null
  options: BusinessConfigOptions | null
  options_raw: string | null
  description: string
  enabled: boolean
  sort: number
  created_at: string
  updated_at: string
}

export interface BusinessConfigValue {
  key: string
  value: unknown
}

export interface BusinessConfigUpdatePayload {
  value: unknown
}

/** 业务页面使用的已解析配置值。 */
export function getBusinessConfigs() {
  return request.get('/api/rental/business-configs')
}

/** 管理端完整配置列表。 */
export function getAdminBusinessConfigs() {
  return request.get('/api/admin/rental/business-configs')
}

export function updateBusinessConfig(id: number, data: BusinessConfigUpdatePayload) {
  return request.put(`/api/admin/rental/business-configs/${id}`, data)
}
