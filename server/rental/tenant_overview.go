package rental

// tenant_overview.go — 租户详情统计（2026-12-25 粉丝需求）：
// 点开某个租户后，一页看全其资料、累计入住天数、账单/收款汇总、每月账单与
// 水电用量、交租记录，避免房东在租户、账单、抄表、收款几个列表之间来回翻。
//
// 数据量控制：
//   - 只查该租户的账单（优先 tenant_id，老账单按「同房 + 租户姓名」兜底），
//     并且只取活跃账单（合并欠账后的来源单不重复计）；
//   - 收款流水按本批账单一次批量查询（reversed_at IS NULL），不做 N+1；
//   - 账单与收款各最多取最近 1000 条并在响应里标记 truncated；
//   - 前端默认各展示 12 条，可展开全部，长历史不一次性铺满页面。

import (
	"math"
	"strings"
	"time"

	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	tenantOverviewMaxBills    = 1000
	tenantOverviewMaxPayments = 1000
)

type tenantOverviewProfile struct {
	Tenant
	RoomNo    string `gorm:"-" json:"room_no"`
	RoomLabel string `gorm:"-" json:"room_label"`
}

type tenantOverviewStats struct {
	StayDays        int        `json:"stay_days"`
	StayOngoing     bool       `json:"stay_ongoing"`
	BillCount       int        `json:"bill_count"`
	PaidBillCount   int        `json:"paid_bill_count"`
	UnpaidBillCount int        `json:"unpaid_bill_count"`
	BilledTotal     float64    `json:"billed_total"`
	PayableTotal    float64    `json:"payable_total"`
	PaidTotal       float64    `json:"paid_total"`
	ActualReceived  float64    `json:"actual_received"`
	ArrearsTotal    float64    `json:"arrears_total"`
	PaidRate        float64    `json:"paid_rate"`
	PaymentCount    int        `json:"payment_count"`
	LastPaidAt      *time.Time `json:"last_paid_at"`
	WaterUsage      float64    `json:"water_usage"`
	ElecUsage       float64    `json:"elec_usage"`
	GasUsage        float64    `json:"gas_usage"`
	WaterFee        float64    `json:"water_fee"`
	ElecFee         float64    `json:"elec_fee"`
	GasFee          float64    `json:"gas_fee"`
	FirstPeriod     string     `json:"first_period"`
	LastPeriod      string     `json:"last_period"`
}

type tenantOverviewMonth struct {
	BillID         uint       `json:"bill_id"`
	Period         string     `json:"period"`
	CoverageStart  string     `json:"coverage_start"`
	CoverageEnd    string     `json:"coverage_end"`
	RoomNo         string     `json:"room_no"`
	ReceiptNo      string     `json:"receipt_no"`
	Rent           float64    `json:"rent"`
	WaterFee       float64    `json:"water_fee"`
	ElecFee        float64    `json:"elec_fee"`
	GasFee         float64    `json:"gas_fee"`
	SanitationFee  float64    `json:"sanitation_fee"`
	ManagementFee  float64    `json:"management_fee"`
	DepositFee     float64    `json:"deposit_fee"`
	ExtraAmount    float64    `json:"extra_amount"`
	TotalAmount    float64    `json:"total_amount"`
	CarryIn        float64    `json:"carry_in"`
	Payable        float64    `json:"payable"`
	PaidAmount     float64    `json:"paid_amount"`
	ActualReceived float64    `json:"actual_received"`
	Arrears        float64    `json:"arrears"`
	Status         string     `json:"status"`
	WaterLast      float64    `json:"water_last"`
	WaterNow       float64    `json:"water_now"`
	ElecLast       float64    `json:"elec_last"`
	ElecNow        float64    `json:"elec_now"`
	GasLast        float64    `json:"gas_last"`
	GasNow         float64    `json:"gas_now"`
	WaterUsage     float64    `json:"water_usage"`
	ElecUsage      float64    `json:"elec_usage"`
	GasUsage       float64    `json:"gas_usage"`
	WaterMode      string     `json:"water_mode"`
	PayCycle       string     `json:"pay_cycle"`
	PaidAt         *time.Time `json:"paid_at"`
	Payees         []string   `json:"payees"`
	PaymentCount   int        `json:"payment_count"`
}

type tenantOverviewPayment struct {
	ID             uint      `json:"id"`
	BillID         uint      `json:"bill_id"`
	Period         string    `json:"period"`
	PaidAt         time.Time `json:"paid_at"`
	Amount         float64   `json:"amount"`
	ActualAmount   float64   `json:"actual_amount"`
	PayMethod      string    `json:"pay_method"`
	PayMethodLabel string    `json:"pay_method_label"`
	Payee          string    `json:"payee"`
	Note           string    `json:"note"`
}

// handleTenantOverview 返回租户详情统计。权限同「首期账单」：租户查看 + 账单查看。
func handleTenantOverview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}

		profile := tenantOverviewProfile{Tenant: *tenant}
		var room Room
		if err := db.Where("id = ? AND org_id = ?", tenant.RoomID, tenant.LedgerID).First(&room).Error; err == nil {
			profile.RoomNo = room.RoomNo
			profile.RoomLabel = roomLocationLabel(room)
		}

		// 账单：新数据按 tenant_id 归属；老账单 tenant_id=0 时按同房 + 租户姓名兜底。
		bills := make([]Bill, 0)
		q := activeBillScope(db.Model(&Bill{})).
			Where("org_id = ?", tenant.LedgerID).
			Where("(tenant_id = ? OR (tenant_id = 0 AND room_id = ? AND tenant_name = ?))",
				tenant.ID, tenant.RoomID, tenant.Name)
		if err := q.Order("period DESC, id DESC").Limit(tenantOverviewMaxBills + 1).Find(&bills).Error; err != nil {
			response.ErrorInternal(c, "查询租户账单失败")
			return
		}
		truncatedBills := len(bills) > tenantOverviewMaxBills
		if truncatedBills {
			bills = bills[:tenantOverviewMaxBills]
		}

		billIDs := make([]uint, 0, len(bills))
		billByID := make(map[uint]*Bill, len(bills))
		for i := range bills {
			billIDs = append(billIDs, bills[i].ID)
			billByID[bills[i].ID] = &bills[i]
		}

		// 有效收款一次批量取回（最近优先）；同时按账单归组。
		payments := make([]Payment, 0)
		if len(billIDs) > 0 {
			if err := db.Where("org_id = ? AND bill_id IN ? AND reversed_at IS NULL", tenant.LedgerID, billIDs).
				Order("paid_at DESC, id DESC").Limit(tenantOverviewMaxPayments + 1).Find(&payments).Error; err != nil {
				response.ErrorInternal(c, "查询租户收款记录失败")
				return
			}
		}
		truncatedPayments := len(payments) > tenantOverviewMaxPayments
		if truncatedPayments {
			payments = payments[:tenantOverviewMaxPayments]
		}

		paymentsByBill := make(map[uint][]Payment)
		for _, p := range payments {
			paymentsByBill[p.BillID] = append(paymentsByBill[p.BillID], p)
		}

		stats := tenantOverviewStats{
			StayDays:    tenantStayDays(tenant, time.Now()),
			StayOngoing: tenant.Active,
		}
		monthly := make([]tenantOverviewMonth, 0, len(bills))
		for i := range bills {
			b := &bills[i]
			payable := checkoutBillPayable(*b)
			// 状态与欠缴一律按应缴/已收现算，避免历史数据 status 字段滞后导致汇总口径不一致。
			status := billStatus(payable, b.PaidAmount)
			arrearsAmt := arrears(payable, b.PaidAmount)
			billPays := paymentsByBill[b.ID]
			actual := 0.0
			payees := make([]string, 0, 2)
			seenPayee := map[string]bool{}
			var lastPaid *time.Time
			if len(billPays) > 0 {
				lastPaid = &billPays[0].PaidAt
			} else if b.PaidAt != nil {
				lastPaid = b.PaidAt
			}
			for j := len(billPays) - 1; j >= 0; j-- {
				p := billPays[j]
				actual = round2(actual + paymentActualOf(p.Amount, p.ActualAmount))
				if p.Payee != "" && !seenPayee[p.Payee] {
					seenPayee[p.Payee] = true
					payees = append(payees, p.Payee)
				}
			}
			if len(billPays) == 0 && b.PaidAmount > 0 {
				// 历史数据可能只有核销金额没有流水：实收退回核销口径，避免显示 0。
				actual = round2(b.PaidAmount)
			}
			waterUse := tenantMeterUsage(b.WaterNow, b.WaterLast)
			elecUse := tenantMeterUsage(b.ElecNow, b.ElecLast)
			gasUse := tenantMeterUsage(b.GasNow, b.GasLast)

			row := tenantOverviewMonth{
				BillID:         b.ID,
				Period:         b.Period,
				CoverageStart:  b.CoverageStart,
				CoverageEnd:    b.CoverageEnd,
				RoomNo:         b.RoomNo,
				ReceiptNo:      b.ReceiptNo,
				Rent:           round2(b.Rent),
				WaterFee:       round2(b.WaterFee),
				ElecFee:        round2(b.ElecFee),
				GasFee:         round2(b.GasFee),
				SanitationFee:  round2(b.SanitationFee),
				ManagementFee:  round2(b.ManagementFee),
				DepositFee:     round2(b.DepositFee),
				ExtraAmount:    round2(b.ExtraAmount),
				TotalAmount:    round2(b.TotalAmount),
				CarryIn:        round2(b.CarryIn),
				Payable:        round2(payable),
				PaidAmount:     round2(b.PaidAmount),
				ActualReceived: actual,
				Arrears:        arrearsAmt,
				Status:         status,
				WaterLast:      b.WaterLast,
				WaterNow:       b.WaterNow,
				ElecLast:       b.ElecLast,
				ElecNow:        b.ElecNow,
				GasLast:        b.GasLast,
				GasNow:         b.GasNow,
				WaterUsage:     waterUse,
				ElecUsage:      elecUse,
				GasUsage:       gasUse,
				WaterMode:      b.WaterMode,
				PayCycle:       b.PayCycle,
				PaidAt:         lastPaid,
				Payees:         payees,
				PaymentCount:   len(billPays),
			}
			monthly = append(monthly, row)

			stats.BillCount++
			if status == "paid" {
				stats.PaidBillCount++
			} else {
				stats.UnpaidBillCount++
			}
			stats.BilledTotal = round2(stats.BilledTotal + b.TotalAmount)
			stats.PayableTotal = round2(stats.PayableTotal + payable)
			stats.PaidTotal = round2(stats.PaidTotal + b.PaidAmount)
			stats.ActualReceived = round2(stats.ActualReceived + actual)
			stats.ArrearsTotal = round2(stats.ArrearsTotal + arrearsAmt)
			stats.WaterUsage = round2(stats.WaterUsage + waterUse)
			stats.ElecUsage = round2(stats.ElecUsage + elecUse)
			stats.GasUsage = round2(stats.GasUsage + gasUse)
			stats.WaterFee = round2(stats.WaterFee + b.WaterFee)
			stats.ElecFee = round2(stats.ElecFee + b.ElecFee)
			stats.GasFee = round2(stats.GasFee + b.GasFee)
			if stats.LastPeriod == "" || b.Period > stats.LastPeriod {
				stats.LastPeriod = b.Period
			}
			if stats.FirstPeriod == "" || b.Period < stats.FirstPeriod {
				stats.FirstPeriod = b.Period
			}
			// 老账单可能只有核销时间没有收款流水，先记下作为「最近交租」兜底；
			// 只要存在有效收款流水，下面会用流水时间覆盖成更准确的值。
			if b.PaidAt != nil && (stats.LastPaidAt == nil || b.PaidAt.After(*stats.LastPaidAt)) {
				t := *b.PaidAt
				stats.LastPaidAt = &t
			}
		}
		stats.PaymentCount = len(payments)
		if stats.PayableTotal > 0 {
			rate := stats.PaidTotal / stats.PayableTotal * 100
			stats.PaidRate = math.Round(rate*10) / 10
		}
		if len(payments) > 0 {
			t := payments[0].PaidAt
			stats.LastPaidAt = &t
		}

		paymentRows := make([]tenantOverviewPayment, 0, len(payments))
		for _, p := range payments {
			period := ""
			if b, ok := billByID[p.BillID]; ok {
				period = b.Period
			}
			paymentRows = append(paymentRows, tenantOverviewPayment{
				ID:             p.ID,
				BillID:         p.BillID,
				Period:         period,
				PaidAt:         p.PaidAt,
				Amount:         round2(p.Amount),
				ActualAmount:   round2(paymentActualOf(p.Amount, p.ActualAmount)),
				PayMethod:      p.PayMethod,
				PayMethodLabel: paymentMethodLabel(p.PayMethod),
				Payee:          p.Payee,
				Note:           strings.TrimSpace(p.Note),
			})
		}

		response.Success(c, gin.H{
			"tenant":             profile,
			"stats":              stats,
			"monthly":            monthly,
			"payments":           paymentRows,
			"truncated_bills":    truncatedBills,
			"truncated_payments": truncatedPayments,
		})
	}
}

// tenantStayDays 累计入住天数（含入住日与退租日）；在租算到当天。
func tenantStayDays(t *Tenant, now time.Time) int {
	if strings.TrimSpace(t.MoveInDate) == "" {
		return 0
	}
	start, err := time.Parse("2006-01-02", t.MoveInDate)
	if err != nil {
		return 0
	}
	endStr := strings.TrimSpace(t.MoveOutDate)
	if endStr == "" {
		if !t.Active {
			return 0
		}
		endStr = now.Format("2006-01-02")
	}
	end, err := time.Parse("2006-01-02", endStr)
	if err != nil {
		return 0
	}
	days := int(end.Sub(start).Hours()/24) + 1
	if days < 0 {
		return 0
	}
	return days
}

// tenantMeterUsage 本期用量：本期读数 - 上期读数；换表/回退出现负数时按 0 处理，
// 避免把负数累计进租户总用量。
func tenantMeterUsage(now, last float64) float64 {
	use := round2(now - last)
	if use < 0 {
		return 0
	}
	return use
}
