package rental

// analytics_report.go — 统计报表（2026-12-22 粉丝需求）：
// 选定账期区间，列出该区间账单的房号、租户、各项费用、交租时间与收款人；
// 前端再从同一批明细做多维度汇总（账期/房源/租户/费用项目/收款人）。
//
// 口径：
//   - 只统计活跃账单（activeBillScope：合并欠账后的来源单不再重复计）；
//   - 「已收」用核销口径 paid_amount；另带 actual_received 供对照；
//   - 收款时间/收款人只取未撤回（reversed_at IS NULL）的有效收款。

import (
	"strings"
	"time"

	"smallgo/server/logger"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const analyticsReportMaxRows = 5000

var analyticsReportFeeColumns = map[string]string{
	"rent":       "rent",
	"water":      "water_fee",
	"elec":       "elec_fee",
	"gas":        "gas_fee",
	"sanitation": "sanitation_fee",
	"management": "management_fee",
	"deposit":    "deposit_fee",
	"extra":      "extra_amount",
}

type analyticsReportPay struct {
	ID             uint      `json:"id"`
	PaidAt         time.Time `json:"paid_at"`
	Payee          string    `json:"payee"`
	Amount         float64   `json:"amount"`
	ActualAmount   float64   `json:"actual_amount"`
	PayMethodLabel string    `json:"pay_method_label"`
}

type analyticsReportFeeItem struct {
	Key    string  `json:"key"`
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
}

type analyticsReportRow struct {
	BillID         uint                     `json:"bill_id"`
	Period         string                   `json:"period"`
	RoomID         uint                     `json:"room_id"`
	RoomNo         string                   `json:"room_no"`
	RoomLabel      string                   `json:"room_label"`
	Community      string                   `json:"community"`
	TenantName     string                   `json:"tenant_name"`
	ReceiptNo      string                   `json:"receipt_no"`
	Rent           float64                  `json:"rent"`
	WaterFee       float64                  `json:"water_fee"`
	ElecFee        float64                  `json:"elec_fee"`
	GasFee         float64                  `json:"gas_fee"`
	SanitationFee  float64                  `json:"sanitation_fee"`
	ManagementFee  float64                  `json:"management_fee"`
	DepositFee     float64                  `json:"deposit_fee"`
	ExtraAmount    float64                  `json:"extra_amount"`
	TotalAmount    float64                  `json:"total_amount"`
	CarryIn        float64                  `json:"carry_in"`
	Payable        float64                  `json:"payable"`
	PaidAmount     float64                  `json:"paid_amount"`
	ActualReceived float64                  `json:"actual_received"`
	Arrears        float64                  `json:"arrears"`
	Status         string                   `json:"status"`
	LastPaidAt     *time.Time               `json:"last_paid_at"`
	LastPayee      string                   `json:"last_payee"`
	Payees         []string                 `json:"payees"`
	Payments       []analyticsReportPay     `json:"payments"`
	FeeItems       []analyticsReportFeeItem `json:"fee_items"`
}

type analyticsReportSummary struct {
	BillCount      int     `json:"bill_count"`
	Billed         float64 `json:"billed"`
	Payable        float64 `json:"payable"`
	Received       float64 `json:"received"`
	ActualReceived float64 `json:"actual_received"`
	Arrears        float64 `json:"arrears"`
	Rate           float64 `json:"rate"`
}

// handleAnalyticsReport 统计报表明细。查询条件：period_from/period_to、status、
// keyword（房号/租户/房源位置）、fee_key（某项费用不为 0）、payee（含该收款人的有效收款）。
func handleAnalyticsReport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		from := strings.TrimSpace(c.Query("period_from"))
		to := strings.TrimSpace(c.Query("period_to"))
		if from == "" {
			from = currentPeriodStr()
		}
		if to == "" {
			to = currentPeriodStr()
		}
		if !isValidPeriod(from) || !isValidPeriod(to) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		if from > to {
			response.ErrorBadRequest(c, "开始账期不能晚于结束账期")
			return
		}
		feeKey := strings.TrimSpace(c.Query("fee_key"))
		feeCol := ""
		if feeKey != "" {
			col, ok := analyticsReportFeeColumns[feeKey]
			if !ok {
				response.ErrorBadRequest(c, "未知的费用项目")
				return
			}
			feeCol = col
		}

		ledgerIDs := visibleLedgerIDs(c)
		empty := analyticsReportSummary{}
		if len(ledgerIDs) == 0 {
			response.Success(c, gin.H{
				"summary": empty, "rows": []analyticsReportRow{}, "total": 0, "truncated": false,
				"period_from": from, "period_to": to, "payees": []string{},
			})
			return
		}

		query := activeBillScope(db.Model(&Bill{})).
			Where("org_id IN ?", ledgerIDs).
			Where("period >= ? AND period <= ?", from, to)
		switch strings.TrimSpace(c.Query("status")) {
		case "paid", "partial", "unpaid":
			query = query.Where("status = ?", strings.TrimSpace(c.Query("status")))
		case "arrears":
			query = query.Where("status <> ?", billStatusPaid)
		}
		if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
			like := "%" + keyword + "%"
			query = query.Where("(room_no LIKE ? OR tenant_name LIKE ? OR room_label LIKE ? OR room_id IN (SELECT id FROM rooms WHERE community LIKE ?))", like, like, like, like)
		}
		if feeCol != "" {
			query = query.Where(feeCol + " <> 0")
		}
		if payee := strings.TrimSpace(c.Query("payee")); payee != "" {
			query = query.Where("EXISTS (SELECT 1 FROM payments p WHERE p.bill_id = bills.id AND p.org_id = bills.org_id AND p.reversed_at IS NULL AND p.payee = ?)", payee)
		}
		if roomID := strings.TrimSpace(c.Query("room_id")); roomID != "" {
			query = query.Where("room_id = ?", roomID)
		}

		var total int64
		if err := query.Count(&total).Error; err != nil {
			logger.Error("rental: 统计报表计数失败: %v", err)
			response.ErrorInternal(c, "统计报表查询失败")
			return
		}
		bills := make([]Bill, 0)
		if err := query.Order("period ASC, room_no ASC, id ASC").Limit(analyticsReportMaxRows).Find(&bills).Error; err != nil {
			logger.Error("rental: 统计报表查询明细失败: %v", err)
			response.ErrorInternal(c, "统计报表查询失败")
			return
		}

		rows := make([]analyticsReportRow, 0, len(bills))
		if len(bills) > 0 {
			billIDs := make([]uint, 0, len(bills))
			roomIDs := make([]uint, 0, len(bills))
			seenRoom := make(map[uint]struct{}, len(bills))
			for _, b := range bills {
				billIDs = append(billIDs, b.ID)
				if _, ok := seenRoom[b.RoomID]; !ok {
					seenRoom[b.RoomID] = struct{}{}
					roomIDs = append(roomIDs, b.RoomID)
				}
			}
			roomByID := make(map[uint]Room, len(roomIDs))
			rooms := make([]Room, 0, len(roomIDs))
			if err := db.Where("id IN ? AND org_id IN ?", roomIDs, ledgerIDs).Find(&rooms).Error; err != nil {
				logger.Error("rental: 统计报表读取房源失败: %v", err)
				response.ErrorInternal(c, "统计报表查询失败")
				return
			}
			for _, r := range rooms {
				roomByID[r.ID] = r
			}

			payments := make([]Payment, 0)
			if err := db.Where("bill_id IN ? AND org_id IN ? AND reversed_at IS NULL", billIDs, ledgerIDs).
				Order("paid_at ASC, id ASC").Find(&payments).Error; err != nil {
				logger.Error("rental: 统计报表读取收款失败: %v", err)
				response.ErrorInternal(c, "统计报表查询失败")
				return
			}
			paysByBill := make(map[uint][]analyticsReportPay, len(bills))
			for _, p := range payments {
				paysByBill[p.BillID] = append(paysByBill[p.BillID], analyticsReportPay{
					ID: p.ID, PaidAt: p.PaidAt, Payee: p.Payee, Amount: round2(p.Amount),
					ActualAmount:   round2(paymentActualOf(p.Amount, p.ActualAmount)),
					PayMethodLabel: paymentMethodLabel(p.PayMethod),
				})
			}

			items := make([]BillItem, 0)
			if err := db.Where("bill_id IN ? AND org_id IN ?", billIDs, ledgerIDs).
				Order("id ASC").Find(&items).Error; err != nil {
				logger.Error("rental: 统计报表读取费用明细失败: %v", err)
				response.ErrorInternal(c, "统计报表查询失败")
				return
			}
			itemsByBill := make(map[uint][]analyticsReportFeeItem, len(bills))
			for _, it := range items {
				itemsByBill[it.BillID] = append(itemsByBill[it.BillID], analyticsReportFeeItem{
					Key: it.FeeKey, Name: it.Name, Amount: round2(it.Amount),
				})
			}

			for _, b := range bills {
				room := roomByID[b.RoomID]
				roomLabel := roomLocationLabel(room)
				if roomLabel == "" {
					roomLabel = b.RoomLabel
				}
				if roomLabel == "" {
					roomLabel = b.RoomNo
				}
				pays := paysByBill[b.ID]
				payees := make([]string, 0, len(pays))
				seenPayee := make(map[string]struct{}, len(pays))
				actual := 0.0
				for _, p := range pays {
					actual = round2(actual + p.ActualAmount)
					if p.Payee != "" {
						if _, ok := seenPayee[p.Payee]; !ok {
							seenPayee[p.Payee] = struct{}{}
							payees = append(payees, p.Payee)
						}
					}
				}
				if len(pays) == 0 {
					actual = round2(b.PaidAmount)
				}
				arrears := round2(b.Payable - b.PaidAmount)
				if arrears < 0 {
					arrears = 0
				}
				row := analyticsReportRow{
					BillID: b.ID, Period: b.Period, RoomID: b.RoomID, RoomNo: b.RoomNo,
					RoomLabel: roomLabel, Community: room.Community, TenantName: b.TenantName,
					ReceiptNo: b.ReceiptNo,
					Rent:      b.Rent, WaterFee: b.WaterFee, ElecFee: b.ElecFee, GasFee: b.GasFee,
					SanitationFee: b.SanitationFee, ManagementFee: b.ManagementFee,
					DepositFee: b.DepositFee, ExtraAmount: b.ExtraAmount,
					TotalAmount: round2(b.TotalAmount), CarryIn: round2(b.CarryIn), Payable: round2(b.Payable),
					PaidAmount: round2(b.PaidAmount), ActualReceived: actual, Arrears: arrears,
					Status: b.Status, Payees: payees, Payments: pays,
					FeeItems: itemsByBill[b.ID],
				}
				if len(pays) > 0 {
					last := pays[len(pays)-1]
					row.LastPaidAt = &last.PaidAt
					row.LastPayee = last.Payee
				}
				if row.Payees == nil {
					row.Payees = []string{}
				}
				if row.Payments == nil {
					row.Payments = []analyticsReportPay{}
				}
				if row.FeeItems == nil {
					row.FeeItems = []analyticsReportFeeItem{}
				}
				rows = append(rows, row)
			}
		}

		summary := analyticsReportSummary{BillCount: len(rows)}
		for _, r := range rows {
			summary.Billed = round2(summary.Billed + r.TotalAmount)
			summary.Payable = round2(summary.Payable + r.Payable)
			summary.Received = round2(summary.Received + r.PaidAmount)
			summary.ActualReceived = round2(summary.ActualReceived + r.ActualReceived)
			summary.Arrears = round2(summary.Arrears + r.Arrears)
		}
		if summary.Billed > 0 {
			summary.Rate = round2(summary.Received / summary.Billed * 100)
		}

		// 收款人下拉选项：本次台账里出现过有效收款的收款人（不随当前筛选收窄）。
		payees := make([]string, 0)
		if err := db.Model(&Payment{}).Where("org_id IN ? AND reversed_at IS NULL AND payee <> ''", ledgerIDs).
			Distinct().Pluck("payee", &payees).Error; err != nil {
			payees = []string{}
		}

		response.Success(c, gin.H{
			"summary": summary, "rows": rows, "total": total, "truncated": total > int64(len(rows)),
			"period_from": from, "period_to": to, "payees": payees,
		})
	}
}
