// payment_actual.go — 「实收金额」与统计口径（2026-12-13 粉丝群需求）。
//
// 场景（用户原话）：租客微信转账图省事抹掉小数点，应收 508.34 只转 508，甚至只转 500，
// 造成实收跟账单不一致；希望收款时能填实收金额，统计以实收为准。
//
// 口径边界（很重要，别改成动账的那种）：
//   1. 账单核销、欠缴、状态、结转一律只看 payments.amount（入账金额），
//      既有不变式 SUM(payments.amount) = bills.paid_amount 完全不受影响；
//   2. payments.actual_amount 只是「实际到手」的备注口径，0 = 未单独填写＝等于入账；
//      老数据因此天然是 0，按实收统计时自动回落到入账金额，历史报表数字一位不变；
//   3. 统计默认口径走业务配置 payment_stat_basis（默认 amount＝老口径），
//      页面可临时切到 actual，只影响查询与展示，不改任何历史数据。
package rental

import (
	"errors"
	"strings"


	"gorm.io/gorm"
)

const (
	// paymentStatBasisBusinessConfigKey 收款统计默认口径。
	paymentStatBasisBusinessConfigKey = "payment_stat_basis"
	// paymentStatAmount 按入账金额（默认，与历史行为一致）。
	paymentStatAmount = "amount"
	// paymentStatActual 按实际到手金额（未填实收的流水回落到入账金额）。
	paymentStatActual = "actual"
)

const (
	defaultPaymentStatBasisConfigName        = "收款统计：默认按入账还是按实收"
	defaultPaymentStatBasisConfigDescription = "默认「按入账金额」，与老版本数字完全一致。改为「按实收金额」后，收款记录与统计分析的已收合计、收缴率按实际到手金额计算（登记时没填实收的流水按入账金额计）。账单的已收/欠缴/状态不受影响，历史数据也不会被改写；账单页与统计分析页仍可临时切换口径。"
	defaultPaymentStatBasisConfigOptions     = "{\"options\":[{\"label\":\"按入账金额（默认，与历史报表一致）\",\"value\":\"amount\"},{\"label\":\"按实收金额（微信抹零、少收打条等以实收为准）\",\"value\":\"actual\"}]}"
)

// normalizePaymentStatBasis 归一化统计口径入参；非法值回落到默认（不报错，
// 避免页面带错参数时整块统计打不开）。
func normalizePaymentStatBasis(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case paymentStatActual, "实收", "actual_amount":
		return paymentStatActual
	default:
		return paymentStatAmount
	}
}

// paymentStatBasisConfigValue 读业务配置里的默认口径。
func paymentStatBasisConfigValue(db *gorm.DB) string {
	raw, ok := businessConfigRawValue(db, paymentStatBasisBusinessConfigKey)
	if !ok {
		return paymentStatAmount
	}
	return normalizePaymentStatBasis(raw)
}

// paymentActualSumExpr 返回按口径统计金额的 SQL 片段（payments 表列名，不带表前缀）。
func paymentActualSumExpr(basis string) string { return paymentAmountExpr(basis) }

// paymentActualSumExprQualified 同口径，但用于 JOIN 里必须限定表名的场合。
func paymentActualSumExprQualified(basis string) string {
	if basis == paymentStatActual {
		return "CASE WHEN payments.actual_amount > 0 THEN payments.actual_amount ELSE payments.amount END"
	}
	return "payments.amount"
}

// seedPaymentStatConfig 补种收款统计口径配置（幂等，可反复调用）。
func seedPaymentStatConfig(db *gorm.DB) error {
	var row BusinessConfig
	err := db.Where("`key` = ?", paymentStatBasisBusinessConfigKey).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(&BusinessConfig{
			Name:        defaultPaymentStatBasisConfigName,
			Key:         paymentStatBasisBusinessConfigKey,
			Type:        businessConfigTypeRadio,
			Value:       paymentStatAmount,
			Options:     defaultPaymentStatBasisConfigOptions,
			Description: defaultPaymentStatBasisConfigDescription,
			Enabled:     true,
			Sort:        24,
		}).Error
	}
	return err
}

// paymentStatBasisFromRequest 本次请求用哪个统计口径：
// 优先看 URL 参数 basis（页面下拉临时切换），没传就用业务配置的默认值。
func paymentStatBasisFromRequest(db *gorm.DB, c interface{ Query(string) string }) string {
	if raw := strings.TrimSpace(c.Query("basis")); raw != "" {
		return normalizePaymentStatBasis(raw)
	}
	return paymentStatBasisConfigValue(db)
}

// paymentMethodLabel 把收款方式 key 翻成中文；未知值原样返回，便于排查脏数据。
func paymentMethodLabel(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return "未记录"
	}
	if name, ok := paymentMethods[key]; ok && name != "" {
		return name
	}
	return key
}

// pickBasisAmount 按口径挑该展示/参与统计的那个金额。
func pickBasisAmount(basis string, paid, actual float64) float64 {
	if basis == paymentStatActual {
		return round2(actual)
	}
	return round2(paid)
}