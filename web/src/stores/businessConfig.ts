import { defineStore } from 'pinia'
import { ref } from 'vue'
import { getBusinessConfigs, type BusinessConfigValue } from '../api/businessConfig'
import { setMoneyDecimals } from '../api/rental'
import { applyImageUploadConfig, resetImageUploadConfig } from '../utils/imageCompress'

function errorMessage(error: unknown, fallback: string): string {
  const err = error as { response?: { data?: { message?: string } }; message?: string }
  return err?.response?.data?.message || err?.message || fallback
}

/** 业务配置缓存：各业务页通过 value(key, fallback) 读取，接口异常时保留上次值。 */
export const useBusinessConfigStore = defineStore('businessConfig', () => {
  const values = ref<Record<string, unknown>>({})
  const loading = ref(false)
  const loaded = ref(false)
  const error = ref('')
  let pending: Promise<boolean> | null = null
  let generation = 0

  async function performLoad(): Promise<boolean> {
    const requestGeneration = generation
    loading.value = true
    error.value = ''
    try {
      const response = await getBusinessConfigs()
      if (response.data?.code !== 0) {
        throw new Error(response.data?.message || '加载业务配置失败')
      }
      const payload = response.data?.data
      const list: BusinessConfigValue[] = Array.isArray(payload)
        ? payload
        : Array.isArray(payload?.items)
          ? payload.items
          : Array.isArray(payload?.configs)
            ? payload.configs
            : []
      const next: Record<string, unknown> = {}
      for (const item of list) {
        if (item && typeof item.key === 'string' && item.key) {
          next[item.key] = item.value
        }
      }
      if (requestGeneration !== generation) return false
      values.value = next
      applyImageUploadConfig(next.image_upload)
      const meterDisplay = next.meter_display
      const amountDecimals = meterDisplay && typeof meterDisplay === 'object'
        ? (meterDisplay as Record<string, unknown>).amount_decimals
        : undefined
      setMoneyDecimals(amountDecimals)
      loaded.value = true
      return true
    } catch (err) {
      if (requestGeneration === generation) error.value = errorMessage(err, '加载业务配置失败')
      return false
    } finally {
      loading.value = false
    }
  }

  function load(force = false): Promise<boolean> {
    if (pending) return pending
    if (loaded.value && !force) return Promise.resolve(true)
    pending = performLoad().finally(() => { pending = null })
    return pending
  }

  function value<T = unknown>(key: string, fallback: T): T {
    if (Object.prototype.hasOwnProperty.call(values.value, key)) {
      return values.value[key] as T
    }
    return fallback
  }

  /** 门户租户无权读完整业务配置，由 /portal/status 注入安全的 meter_display。 */
  function setPortalMeterDisplay(value: unknown) {
    values.value = { ...values.value, meter_display: value }
    const amountDecimals = value && typeof value === 'object'
      ? (value as Record<string, unknown>).amount_decimals
      : undefined
    setMoneyDecimals(amountDecimals)
    loaded.value = true
    error.value = ''
  }

  function reset() {
    generation += 1
    values.value = {}
    resetImageUploadConfig()
    setMoneyDecimals(2)
    loaded.value = false
    error.value = ''
  }

  return { values, loading, loaded, error, load, value, setPortalMeterDisplay, reset }
})
