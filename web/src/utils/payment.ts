export type PaymentRoundingMode = 'off' | 'down' | 'nearest' | 'up'

export function normalizePaymentRounding(value: string | undefined | null): PaymentRoundingMode {
  return value === 'down' || value === 'nearest' || value === 'up' ? value : 'off'
}

export function paymentRoundingLabel(mode: PaymentRoundingMode): string {
  switch (mode) {
    case 'down': return '向下抹零'
    case 'nearest': return '四舍五入'
    case 'up': return '向上进整'
    default: return '关闭'
  }
}

export function roundPaymentAmount(amount: number, mode: PaymentRoundingMode): number {
  const value = Number(amount) || 0
  switch (mode) {
    case 'down': return Math.floor(value)
    case 'nearest': return Math.round(value)
    case 'up': return Math.ceil(value)
    default: return Math.round(value * 100) / 100
  }
}
