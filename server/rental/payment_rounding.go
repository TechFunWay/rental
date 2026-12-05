package rental

import "math"

const paymentRoundingConfigKey = "rental_payment_rounding"

const (
	paymentRoundingOff     = "off"
	paymentRoundingDown    = "down"
	paymentRoundingNearest = "nearest"
	paymentRoundingUp      = "up"
)

// normalizePaymentRounding 未知值一律按关闭处理，保证老库与旧客户端行为不变。
func normalizePaymentRounding(v string) string {
	switch v {
	case paymentRoundingDown, paymentRoundingNearest, paymentRoundingUp:
		return v
	default:
		return paymentRoundingOff
	}
}

// roundPaymentAmount 只对收款金额取整；账单费用、读数与历史快照完全不改。
func roundPaymentAmount(amount float64, mode string) float64 {
	switch normalizePaymentRounding(mode) {
	case paymentRoundingDown:
		return math.Floor(amount)
	case paymentRoundingNearest:
		return math.Round(amount)
	case paymentRoundingUp:
		return math.Ceil(amount)
	default:
		return round2(amount)
	}
}

// paymentRoundingAdjustment 返回抹零/进整调整行；关闭或差额为 0 时不返回调整。
func paymentRoundingAdjustment(original, rounded float64, mode string) (string, float64) {
	delta := round2(rounded - original)
	if math.Abs(delta) < feeTolerance {
		return "", 0
	}
	if delta < 0 {
		return "收款抹零", delta
	}
	return "收款进整", delta
}
