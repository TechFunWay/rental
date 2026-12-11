import { useBusinessConfigStore } from '../stores/businessConfig'

export type MeterKind = 'water' | 'elec' | 'gas'

export interface MeterDisplayConfig {
  show_unit: boolean
  water_decimals: number
  electric_decimals: number
  gas_decimals: number
  amount_decimals: number
  /** 旧版配置兼容字段：新配置缺失分表小数位时回退。 */
  reading_decimals?: number
}

export const defaultMeterDisplayConfig: MeterDisplayConfig = {
  show_unit: true,
  water_decimals: 2,
  electric_decimals: 2,
  gas_decimals: 2,
  amount_decimals: 2,
}

function clampDecimals(value: unknown): number {
  const decimals = Number(value)
  return Number.isFinite(decimals) ? Math.max(0, Math.min(2, Math.trunc(decimals))) : 2
}

export function getMeterDisplayConfig(): MeterDisplayConfig {
  const raw = useBusinessConfigStore().value('meter_display', defaultMeterDisplayConfig) as Partial<MeterDisplayConfig> | null
  const legacyDecimals = raw?.reading_decimals
  return {
    show_unit: raw?.show_unit !== false,
    water_decimals: clampDecimals(raw?.water_decimals ?? legacyDecimals),
    electric_decimals: clampDecimals(raw?.electric_decimals ?? legacyDecimals),
    gas_decimals: clampDecimals(raw?.gas_decimals ?? legacyDecimals),
    amount_decimals: clampDecimals(raw?.amount_decimals),
  }
}

export function formatMeterNumber(value: unknown, meter: MeterKind = 'water'): string {
  const config = getMeterDisplayConfig()
  const decimals = meter === 'elec'
    ? config.electric_decimals
    : meter === 'gas'
      ? config.gas_decimals
      : config.water_decimals
  return Number(value || 0).toLocaleString('zh-CN', {
    minimumFractionDigits: decimals,
    maximumFractionDigits: decimals,
  })
}

/** 金额统一按 amount_decimals（0/1/2，默认 2）显示。 */
export function formatMoney(value: unknown): string {
  const decimals = getMeterDisplayConfig().amount_decimals
  const numeric = Number(value)
  const safe = Number.isFinite(numeric) ? numeric : 0
  return safe.toLocaleString('zh-CN', {
    minimumFractionDigits: decimals,
    maximumFractionDigits: decimals,
  })
}

/** 金额输入框步长：0 位 → 1，1 位 → 0.1，2 位 → 0.01。 */
export function amountInputStep(): string {
  return String(10 ** -getMeterDisplayConfig().amount_decimals)
}

/** 读数输入步长：按水/电/燃气各自的小数位配置。 */
export function meterInputStep(meter: MeterKind = 'water'): string {
  const config = getMeterDisplayConfig()
  const decimals = meter === 'elec'
    ? config.electric_decimals
    : meter === 'gas'
      ? config.gas_decimals
      : config.water_decimals
  return String(10 ** -decimals)
}

export function meterUnitSuffix(unit: string): string {
  return getMeterDisplayConfig().show_unit && unit ? ` ${unit}` : ''
}
