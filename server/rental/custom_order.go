// custom_order.go — 自定义订单：把历史未结账单的欠款转移成一张独立账单。
package rental

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"smallgo/server/audit"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	customOrderRemarkPrefix  = "【自定义订单】"
	maxCustomOrderTitleRunes = 120
	maxCustomOrderNoteRunes  = 500
	maxCustomOrderSources    = 100

	customOrderCreateAuditAction = "rental_custom_order_create"
	customOrderUpdateAuditAction = "rental_custom_order_update"
	customOrderDeleteAuditAction = "rental_custom_order_delete"
	customOrderPayAuditAction    = "rental_custom_order_pay"
)

// CustomOrderSource 记录一张自定义订单转移了哪些历史账单。
//
// source_bill_id 建唯一索引：同一来源账单只能被复制一次，避免用户连点或换一个
// 账期再次提交时把同一笔欠款重复计费。元数据存在即表示来源单已转移、止收；
// 快照 JSON 保留来源账单当时的费用与欠款，后续仍可追溯这次转移。
type CustomOrderSource struct {
	ID                uint      `gorm:"primarykey" json:"id"`
	SourceBillID      uint      `gorm:"uniqueIndex:idx_rental_custom_order_source_bill;not null" json:"source_bill_id"`
	CustomOrderBillID uint      `gorm:"index:idx_rental_custom_order_bill;not null" json:"custom_order_bill_id"`
	LedgerID          uint      `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"`
	SourceSnapshot    string    `gorm:"type:text;not null" json:"source_snapshot"`
	CreatedAt         time.Time `json:"created_at"`
}

func (CustomOrderSource) TableName() string { return "custom_order_sources" }

// CustomOrderPaymentRequest 保存自定义订单收款的幂等键与请求指纹。
// 唯一键把重放保护限定在「同一操作人 + 同一台账 + 同一订单」内，避免不同用户
// 偶然复用 request_id 时互相阻塞；写入与收款处于同一个立即事务。
type CustomOrderPaymentRequest struct {
	ID          uint      `gorm:"primarykey" json:"id"`
	UserID      uint      `gorm:"not null;uniqueIndex:idx_rental_custom_order_pay_request,priority:1" json:"user_id"`
	LedgerID    uint      `gorm:"column:org_id;not null;uniqueIndex:idx_rental_custom_order_pay_request,priority:2" json:"ledger_id"`
	BillID      uint      `gorm:"not null;index;uniqueIndex:idx_rental_custom_order_pay_request,priority:3" json:"bill_id"`
	RequestID   string    `gorm:"size:128;not null;uniqueIndex:idx_rental_custom_order_pay_request,priority:4" json:"request_id"`
	PayloadHash string    `gorm:"size:64;not null" json:"payload_hash"`
	CreatedAt   time.Time `json:"created_at"`
}

func (CustomOrderPaymentRequest) TableName() string { return "custom_order_payment_requests" }

func init() {
	database.RegisterModels(&CustomOrderSource{}, &CustomOrderPaymentRequest{})
}

type customOrderRequest struct {
	RoomID        uint    `json:"room_id" binding:"required"`
	Period        string  `json:"period" binding:"required"`
	CoverageStart string  `json:"coverage_start" binding:"required"`
	CoverageEnd   string  `json:"coverage_end" binding:"required"`
	Title         string  `json:"title" binding:"required"`
	SourceBillIDs []uint  `json:"source_bill_ids" binding:"required"`
	SettledAmount float64 `json:"settled_amount"`
	Note          string  `json:"note"`
	// IncludeRegularCharges 为 true 时，目标账期的正常费用（租金、固定费、水电气、
	// 租户特殊费用、自定义表等）也按正常出账口径计算并加到本单，再叠加来源欠款。
	// 不传/false 保持原行为：自定义订单只承接历史欠款。
	IncludeRegularCharges bool `json:"include_regular_charges"`
}

type customOrderUpdateRequest struct {
	Title string `json:"title"`
	Note  string `json:"note"`
}

type customOrderPayRequest struct {
	RequestID string       `json:"request_id"`
	Amount    float64      `json:"amount"`
	Note      string       `json:"note"`
	Items     []payItemReq `json:"items"`
	// 实收 / 收款方式 / 凭证与账单收款同口径（代管用户的合并欠账单也要能记实收）。
	ActualAmount *float64 `json:"actual_amount"`
	PayMethod    string   `json:"pay_method"`
	VoucherIDs   []uint   `json:"voucher_ids"`
	// 收款时间 / 收款人与普通账单收款同口径（2026-12-22 粉丝建议）。
	PaidAt *string `json:"paid_at"`
	Payee  string  `json:"payee"`
}

// customOrderSourceOption 是合并欠账弹窗的来源单选项。copied_to_custom_order
// 让前端在提交前即可禁用已转移来源，而不是等提交后才收到拒绝。
type customOrderSourceOption struct {
	Bill
	Eligible            bool `json:"eligible"`
	CopiedToCustomOrder bool `json:"copied_to_custom_order"`
	CustomOrderBillID   uint `json:"custom_order_bill_id,omitempty"`
	IsCustomOrder       bool `json:"is_custom_order"`
}

type customOrderAuditDetail struct {
	RequestID      string  `json:"request_id"`
	Result         string  `json:"result"`
	Message        string  `json:"message,omitempty"`
	BillID         uint    `json:"bill_id,omitempty"`
	RoomID         uint    `json:"room_id,omitempty"`
	Period         string  `json:"period,omitempty"`
	SourceBillIDs  []uint  `json:"source_bill_ids,omitempty"`
	CopiedArrears  float64 `json:"copied_arrears,omitempty"`
	RegularCharges float64 `json:"regular_charges,omitempty"`
	SettledAmount  float64 `json:"settled_amount,omitempty"`
	Amount         float64 `json:"amount,omitempty"`
	Note           string  `json:"note,omitempty"`
	Replayed       bool    `json:"replayed,omitempty"`
	OldRemark      string  `json:"old_remark,omitempty"`
	NewRemark      string  `json:"new_remark,omitempty"`
}

// customOrderSourceSnapshot 是来源账单的只读审计快照。Items 保留原账单费用明细，
// 金额字段同时记录原账单的应收、已收与本次实际转移的欠款。
type customOrderSourceSnapshot struct {
	BillID        uint       `json:"bill_id"`
	Period        string     `json:"period"`
	CoverageStart string     `json:"coverage_start"`
	CoverageEnd   string     `json:"coverage_end"`
	RoomID        uint       `json:"room_id"`
	RoomNo        string     `json:"room_no"`
	TenantName    string     `json:"tenant_name"`
	TotalAmount   float64    `json:"total_amount"`
	CarryIn       float64    `json:"carry_in"`
	Payable       float64    `json:"payable"`
	PaidAmount    float64    `json:"paid_amount"`
	CopiedArrears float64    `json:"copied_arrears"`
	Status        string     `json:"status"`
	ReceiptNo     string     `json:"receipt_no"`
	Remark        string     `json:"remark"`
	Items         []BillItem `json:"items"`
}

type customOrderError struct {
	status  int
	message string
}

func (e *customOrderError) Error() string { return e.message }

func customOrderBadRequest(message string) error {
	return &customOrderError{status: 400, message: message}
}

func customOrderNotFound(message string) error {
	return &customOrderError{status: 404, message: message}
}

// setupCustomOrderRoutes 由 rental 路由统一接入。写操作必须落在明确的单个台账，
// 因此沿用账单模块的 requireLedgerModule 门禁；handler 内还会按房间/来源账单
// 的真实台账二次校验，并检查租户模块的查看权限。
func setupCustomOrderRoutes(api *gin.RouterGroup, db *gorm.DB) {
	edit := requireLedgerModule(db, ModuleBills, PermEdit)
	full := requireLedgerModule(db, ModuleBills, PermFull)
	view := requireModule(db, ModuleBills, PermView)
	api.POST("/rental/custom-orders", edit, handleCustomOrderCreate(db))
	api.POST("/rental/custom-orders/:id/pay", edit, handleCustomOrderPay(db))
	api.GET("/rental/custom-orders/sources", view, handleCustomOrderSources(db))
	api.PUT("/rental/custom-orders/:id", edit, handleCustomOrderUpdate(db))
	api.DELETE("/rental/custom-orders/:id", full, handleCustomOrderDelete(db))
}

func handleCustomOrderCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req customOrderRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请完整填写自定义订单信息")
			return
		}
		req.Period = strings.TrimSpace(req.Period)
		req.CoverageStart = strings.TrimSpace(req.CoverageStart)
		req.CoverageEnd = strings.TrimSpace(req.CoverageEnd)
		req.Title = strings.TrimSpace(req.Title)
		req.Note = strings.TrimSpace(req.Note)

		if !isValidPeriod(req.Period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		if err := validateCustomOrderCoverage(&req); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if req.Title == "" || utf8.RuneCountInString(req.Title) > maxCustomOrderTitleRunes {
			response.ErrorBadRequest(c, "订单标题不能为空且不能超过 120 字")
			return
		}
		if utf8.RuneCountInString(req.Note) > maxCustomOrderNoteRunes {
			response.ErrorBadRequest(c, "订单备注不能超过 500 字")
			return
		}
		if len(req.SourceBillIDs) == 0 {
			response.ErrorBadRequest(c, "请至少选择一张来源账单")
			return
		}
		if len(req.SourceBillIDs) > maxCustomOrderSources {
			response.ErrorBadRequest(c, fmt.Sprintf("一次最多合并 %d 张来源账单", maxCustomOrderSources))
			return
		}
		seen := make(map[uint]struct{}, len(req.SourceBillIDs))
		for _, id := range req.SourceBillIDs {
			if id == 0 {
				response.ErrorBadRequest(c, "来源账单 ID 无效")
				return
			}
			if _, ok := seen[id]; ok {
				response.ErrorBadRequest(c, "来源账单不能重复选择")
				return
			}
			seen[id] = struct{}{}
		}
		if math.IsNaN(req.SettledAmount) || math.IsInf(req.SettledAmount, 0) || req.SettledAmount < 0 {
			response.ErrorBadRequest(c, "已结算金额不能为负数")
			return
		}
		req.SettledAmount = round2(req.SettledAmount)

		room, ok := loadRoom(db, c, req.RoomID)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleBills, PermEdit) {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleTenants, PermView) {
			return
		}
		writeLedger, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		if room.LedgerID != writeLedger {
			response.ErrorNotFound(c, "房源不存在")
			return
		}

		bill, err := createCustomOrderBill(db, c, room, &req)
		if err != nil {
			var orderErr *customOrderError
			if errors.As(err, &orderErr) {
				auditCustomOrderAction(db, c, customOrderCreateAuditAction, 0, customOrderAuditDetail{
					Result: "rejected", Message: orderErr.message, RoomID: room.ID,
					Period: req.Period, SourceBillIDs: req.SourceBillIDs,
				})
				switch orderErr.status {
				case 404:
					response.ErrorNotFound(c, orderErr.message)
				default:
					response.ErrorBadRequest(c, orderErr.message)
				}
				return
			}
			requestID := customOrderRequestID(c)
			logger.Error("rental: 创建自定义订单失败 request_id=%s room=%d period=%s sources=%v: %v",
				requestID, room.ID, req.Period, req.SourceBillIDs, err)
			auditCustomOrderAction(db, c, customOrderCreateAuditAction, 0, customOrderAuditDetail{
				Result: "failed", Message: err.Error(), RoomID: room.ID,
				Period: req.Period, SourceBillIDs: req.SourceBillIDs,
			})
			response.ErrorInternal(c, "创建自定义订单失败")
			return
		}
		copiedArrears := customOrderCopiedArrearsByBillID(db, bill.ID)
		if copiedArrears <= 0 {
			copiedArrears = bill.TotalAmount
		}
		auditCustomOrderAction(db, c, customOrderCreateAuditAction, bill.ID, customOrderAuditDetail{
			Result: "success", BillID: bill.ID, RoomID: bill.RoomID, Period: bill.Period,
			SourceBillIDs: req.SourceBillIDs, CopiedArrears: copiedArrears, SettledAmount: bill.PaidAmount,
			RegularCharges: round2(bill.TotalAmount - copiedArrears),
		})
		response.Success(c, bill)
	}
}

// handleCustomOrderPay 是合并欠账的专用收款入口。资金写入复用普通账单的
// applyBillPaymentTx，但不经过 ensureBillWritableTx 的自定义订单拦截；台账、
// 权限、订单类型与剩余欠款都在立即事务内复检。
func handleCustomOrderPay(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		initial, _, ok := findCustomOrderBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, initial.LedgerID, ModuleBills, PermEdit) {
			return
		}

		var req customOrderPayRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			auditCustomOrderAction(db, c, customOrderPayAuditAction, initial.ID, customOrderAuditDetail{
				Result: "rejected", Message: "请完整填写收款信息", BillID: initial.ID,
				RoomID: initial.RoomID, Period: initial.Period,
			})
			response.ErrorBadRequest(c, "请完整填写收款信息")
			return
		}
		req.Note = strings.TrimSpace(req.Note)
		req.RequestID = normalizeCustomOrderRequestID(req.RequestID)
		if req.RequestID == "" && c.Request != nil {
			req.RequestID = normalizeCustomOrderRequestID(c.Request.Header.Get("X-Request-ID"))
		}
		idempotencyKey := req.RequestID
		if idempotencyKey != "" {
			c.Set("request_id", idempotencyKey)
		} else {
			// 无幂等键时仍生成审计号，但不对请求做重放保护。
			customOrderRequestID(c)
		}
		if req.Amount <= 0 || math.IsNaN(req.Amount) || math.IsInf(req.Amount, 0) {
			auditCustomOrderAction(db, c, customOrderPayAuditAction, initial.ID, customOrderAuditDetail{
				Result: "rejected", Message: "收款金额必须大于 0", BillID: initial.ID,
				RoomID: initial.RoomID, Period: initial.Period, Amount: req.Amount, Note: req.Note,
			})
			response.ErrorBadRequest(c, "收款金额必须大于 0")
			return
		}

		payloadHash, err := customOrderPaymentPayloadHash(&req)
		if err != nil {
			requestID := customOrderRequestID(c)
			logger.Error("rental: 自定义订单收款请求指纹失败 request_id=%s bill=%d: %v", requestID, initial.ID, err)
			auditCustomOrderAction(db, c, customOrderPayAuditAction, initial.ID, customOrderAuditDetail{
				Result: "failed", Message: err.Error(), BillID: initial.ID,
				RoomID: initial.RoomID, Period: initial.Period, Amount: req.Amount, Note: req.Note,
			})
			response.ErrorInternal(c, "登记自定义订单收款失败")
			return
		}

		payReq := billPayRequest{Amount: req.Amount, Note: req.Note, Items: req.Items,
			ActualAmount: req.ActualAmount, PayMethod: req.PayMethod, VoucherIDs: req.VoucherIDs,
			PaidAt: req.PaidAt, Payee: req.Payee}
		userID := currentUserID(c)
		var bill *Bill
		replayed := false
		err = withImmediateTx(db, func(tx *gorm.DB) error {
			fresh, err := loadBillForImmediateWrite(tx, c, initial.ID, initial.LedgerID)
			if err != nil {
				return err
			}
			if target, transferred, err := customOrderTransferTarget(tx, fresh.ID); err != nil {
				return err
			} else if transferred {
				return newBillWriteError("来源账单已转移到自定义订单 %d，不能收款", target)
			}
			custom, err := isCustomOrderBillID(tx, fresh.ID)
			if err != nil {
				return err
			}
			if !custom && !strings.HasPrefix(fresh.Remark, customOrderRemarkPrefix) {
				return gorm.ErrRecordNotFound
			}

			if idempotencyKey != "" {
				var prior CustomOrderPaymentRequest
				err := tx.Where("user_id = ? AND org_id = ? AND bill_id = ? AND request_id = ?",
					userID, fresh.LedgerID, fresh.ID, idempotencyKey).First(&prior).Error
				if err == nil {
					if prior.PayloadHash != payloadHash {
						return newBillWriteError("同一 request_id 已用于不同的收款请求")
					}
					bill = fresh
					replayed = true
					return nil
				}
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}

			// 与 applyBillPaymentTx 的 syncPayable 口径一致，避免历史 payable 脏值
			// 让超额收款绕过校验。
			expectedPayable := round2(fresh.TotalAmount + fresh.CarryIn)
			remaining := round2(expectedPayable - fresh.PaidAmount)
			if remaining <= feeTolerance {
				return newBillWriteError("自定义订单已结清，无需继续收款")
			}
			roundingMode := normalizePaymentRounding(ledgerConfigString(tx, paymentRoundingConfigKey, fresh.LedgerID, paymentRoundingOff))
			if roundPaymentAmount(payReq.Amount, roundingMode) > remaining+feeTolerance {
				return newBillWriteError("收款金额不能超过自定义订单剩余欠款")
			}
			if err := applyBillPaymentTx(tx, c, fresh, &payReq); err != nil {
				return err
			}
			if idempotencyKey != "" {
				record := CustomOrderPaymentRequest{
					UserID: userID, LedgerID: fresh.LedgerID, BillID: fresh.ID,
					RequestID: idempotencyKey, PayloadHash: payloadHash,
				}
				if err := tx.Create(&record).Error; err != nil {
					return err
				}
			}
			bill = fresh
			return nil
		})
		if err != nil {
			detail := customOrderAuditDetail{
				Result: "failed", Message: err.Error(), BillID: initial.ID,
				RoomID: initial.RoomID, Period: initial.Period, Amount: req.Amount, Note: req.Note,
			}
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				detail.Result = "rejected"
				auditCustomOrderAction(db, c, customOrderPayAuditAction, initial.ID, detail)
				response.ErrorNotFound(c, "自定义订单不存在")
			case isBillWriteError(err):
				detail.Result = "rejected"
				auditCustomOrderAction(db, c, customOrderPayAuditAction, initial.ID, detail)
				response.ErrorBadRequest(c, err.Error())
			default:
				requestID := customOrderRequestID(c)
				logger.Error("rental: 自定义订单收款失败 request_id=%s bill=%d: %v", requestID, initial.ID, err)
				auditCustomOrderAction(db, c, customOrderPayAuditAction, initial.ID, detail)
				response.ErrorInternal(c, "登记自定义订单收款失败")
			}
			return
		}

		filterBillTenantContactsForViewer(db, userID, bill)
		auditCustomOrderAction(db, c, customOrderPayAuditAction, bill.ID, customOrderAuditDetail{
			Result: "success", BillID: bill.ID, RoomID: bill.RoomID, Period: bill.Period,
			Amount: req.Amount, Note: req.Note, Replayed: replayed,
		})
		response.Success(c, bill)
	}
}

func customOrderPaymentPayloadHash(req *customOrderPayRequest) (string, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

// handleCustomOrderSources 返回房源账单与转移状态，供合并弹窗在提交前禁用已复制来源。
func handleCustomOrderSources(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		roomID, err := strconv.Atoi(strings.TrimSpace(c.Query("room_id")))
		if err != nil || roomID <= 0 {
			response.ErrorBadRequest(c, "请选择有效房源")
			return
		}
		room, ok := loadRoom(db, c, uint(roomID))
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleBills, PermView) ||
			!requireLedgerWrite(db, c, room.LedgerID, ModuleTenants, PermView) {
			return
		}

		bills := make([]Bill, 0)
		if err := db.Where("room_id = ? AND org_id = ?", room.ID, room.LedgerID).
			Order("period DESC, id DESC").Limit(500).Find(&bills).Error; err != nil {
			response.ErrorInternal(c, "加载来源账单失败")
			return
		}
		billIDs := make([]uint, 0, len(bills))
		for i := range bills {
			billIDs = append(billIDs, bills[i].ID)
		}
		copied, customOrders, err := customOrderLinkMaps(db, billIDs)
		if err != nil {
			response.ErrorInternal(c, "加载来源账单状态失败")
			return
		}

		options := make([]customOrderSourceOption, 0, len(bills))
		for i := range bills {
			bill := bills[i]
			targetID := copied[bill.ID]
			isCustom := customOrders[bill.ID] || strings.HasPrefix(bill.Remark, customOrderRemarkPrefix)
			options = append(options, customOrderSourceOption{
				Bill: bill, Eligible: targetID == 0 && !isCustom && bill.Status != billStatusPaid &&
					customOrderSourceArrears(bill) > feeTolerance,
				CopiedToCustomOrder: targetID != 0, CustomOrderBillID: targetID, IsCustomOrder: isCustom,
			})
		}
		response.Success(c, options)
	}
}

// handleCustomOrderUpdate 只允许改标题与备注；金额、来源、账期和收款快照保持不可变。
func handleCustomOrderUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		bill, links, ok := findCustomOrderBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, bill.LedgerID, ModuleBills, PermEdit) {
			return
		}
		var req customOrderUpdateRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请完整填写自定义订单信息")
			return
		}
		req.Title = strings.TrimSpace(req.Title)
		req.Note = strings.TrimSpace(req.Note)
		if req.Title == "" || utf8.RuneCountInString(req.Title) > maxCustomOrderTitleRunes {
			response.ErrorBadRequest(c, "订单标题不能为空且不能超过 120 字")
			return
		}
		if utf8.RuneCountInString(req.Note) > maxCustomOrderNoteRunes {
			response.ErrorBadRequest(c, "订单备注不能超过 500 字")
			return
		}
		remark := customOrderRemark(req.Title, req.Note)
		if err := withImmediateTx(db, func(tx *gorm.DB) error {
			var current Bill
			if err := tx.First(&current, bill.ID).Error; err != nil {
				return err
			}
			if current.LedgerID != bill.LedgerID {
				return customOrderNotFound("自定义订单不存在")
			}
			if target, transferred, err := customOrderTransferTarget(tx, current.ID); err != nil {
				return err
			} else if transferred {
				return customOrderBadRequest(fmt.Sprintf("自定义订单已转移到 %d，不能编辑", target))
			}
			custom, err := isCustomOrderBillID(tx, current.ID)
			if err != nil {
				return err
			}
			if !custom && !strings.HasPrefix(current.Remark, customOrderRemarkPrefix) {
				return customOrderNotFound("自定义订单不存在")
			}
			return tx.Model(&Bill{}).Where("id = ? AND org_id = ?", current.ID, current.LedgerID).
				Updates(map[string]interface{}{"remark": remark, "updated_at": time.Now()}).Error
		}); err != nil {
			var orderErr *customOrderError
			if errors.As(err, &orderErr) {
				auditCustomOrderAction(db, c, customOrderUpdateAuditAction, bill.ID, customOrderAuditDetail{
					Result: "rejected", Message: orderErr.message, BillID: bill.ID, RoomID: bill.RoomID,
					Period: bill.Period, SourceBillIDs: customOrderSourceIDs(links),
				})
				if orderErr.status == 404 {
					response.ErrorNotFound(c, orderErr.message)
				} else {
					response.ErrorBadRequest(c, orderErr.message)
				}
				return
			}
			requestID := customOrderRequestID(c)
			logger.Error("rental: 更新自定义订单失败 request_id=%s bill=%d: %v", requestID, bill.ID, err)
			auditCustomOrderAction(db, c, customOrderUpdateAuditAction, bill.ID, customOrderAuditDetail{
				Result: "failed", Message: err.Error(), BillID: bill.ID, RoomID: bill.RoomID,
				Period: bill.Period, SourceBillIDs: customOrderSourceIDs(links),
			})
			response.ErrorInternal(c, "保存自定义订单失败")
			return
		}
		auditCustomOrderAction(db, c, customOrderUpdateAuditAction, bill.ID, customOrderAuditDetail{
			Result: "success", BillID: bill.ID, RoomID: bill.RoomID, Period: bill.Period,
			SourceBillIDs: customOrderSourceIDs(links), OldRemark: bill.Remark, NewRemark: remark,
		})
		if err := db.First(bill, bill.ID).Error; err != nil {
			response.ErrorInternal(c, "读取自定义订单失败")
			return
		}
		// 编辑接口只要求账单权限，不额外要求租户查看权限；响应不携带联系人快照。
		bill.TenantContacts = nil
		response.Success(c, bill)
	}
}

// handleCustomOrderDelete 只允许删除尚无收款的合并单：事务内清理转移元数据，
// 来源单随即恢复为活跃账单；已有收款时禁止删除，避免抹掉资金事实。
func handleCustomOrderDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		bill, links, ok := findCustomOrderBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, bill.LedgerID, ModuleBills, PermFull) {
			return
		}
		sourceIDs := customOrderSourceIDs(links)
		var paymentCount int64
		if err := db.Model(&Payment{}).Where("bill_id = ? AND org_id = ? AND reversed_at IS NULL", bill.ID, bill.LedgerID).
			Count(&paymentCount).Error; err != nil {
			response.ErrorInternal(c, "检查自定义订单收款失败")
			return
		}
		if paymentCount > 0 || bill.PaidAmount > feeTolerance {
			auditCustomOrderAction(db, c, customOrderDeleteAuditAction, bill.ID, customOrderAuditDetail{
				Result: "rejected", Message: "已有收款记录的自定义订单不能删除", BillID: bill.ID,
				RoomID: bill.RoomID, Period: bill.Period, SourceBillIDs: sourceIDs,
				CopiedArrears: bill.TotalAmount, SettledAmount: bill.PaidAmount,
			})
			response.ErrorBadRequest(c, "已有收款记录的自定义订单不能删除")
			return
		}

		err := withImmediateTx(db, func(tx *gorm.DB) error {
			var current Bill
			if err := tx.First(&current, bill.ID).Error; err != nil {
				return err
			}
			if current.LedgerID != bill.LedgerID {
				return customOrderNotFound("自定义订单不存在")
			}
			if target, transferred, err := customOrderTransferTarget(tx, current.ID); err != nil {
				return err
			} else if transferred {
				return customOrderBadRequest(fmt.Sprintf("自定义订单已转移到 %d，不能删除", target))
			}
			custom, err := isCustomOrderBillID(tx, current.ID)
			if err != nil {
				return err
			}
			if !custom && !strings.HasPrefix(current.Remark, customOrderRemarkPrefix) {
				return customOrderNotFound("自定义订单不存在")
			}
			var paymentCount int64
			if err := tx.Model(&Payment{}).Where("bill_id = ? AND org_id = ? AND reversed_at IS NULL", current.ID, current.LedgerID).
				Count(&paymentCount).Error; err != nil {
				return err
			}
			if paymentCount > 0 {
				return customOrderBadRequest("已有收款记录的自定义订单不能删除")
			}
			if err := tx.Where("custom_order_bill_id = ? AND org_id = ?", current.ID, current.LedgerID).
				Delete(&CustomOrderSource{}).Error; err != nil {
				return err
			}
			if err := tx.Where("bill_id = ? AND org_id = ?", current.ID, current.LedgerID).
				Delete(&BillItem{}).Error; err != nil {
				return err
			}
			if err := tx.Where("bill_id = ? AND org_id = ?", current.ID, current.LedgerID).
				Delete(&Payment{}).Error; err != nil {
				return err
			}
			result := tx.Where("id = ? AND org_id = ? AND paid_amount <= ?", current.ID, current.LedgerID, feeTolerance).
				Delete(&Bill{})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return customOrderBadRequest("已有收款记录的自定义订单不能删除")
			}
			// 删除后来源单恢复活跃，从最早来源账期重建结转，恢复被合并打断的链。
			if len(sourceIDs) > 0 {
				var earliestSourcePeriod string
				if err := tx.Model(&Bill{}).Where("id IN ?", sourceIDs).
					Order("period ASC").Limit(1).Pluck("period", &earliestSourcePeriod).Error; err != nil {
					return err
				}
				if earliestSourcePeriod != "" {
					roomForCarryover := Room{ID: current.RoomID, LedgerID: current.LedgerID}
					if _, err := recalcCarryoverFrom(tx, &roomForCarryover, earliestSourcePeriod); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			var orderErr *customOrderError
			if errors.As(err, &orderErr) {
				auditCustomOrderAction(db, c, customOrderDeleteAuditAction, bill.ID, customOrderAuditDetail{
					Result: "rejected", Message: orderErr.message, BillID: bill.ID, RoomID: bill.RoomID,
					Period: bill.Period, SourceBillIDs: sourceIDs, CopiedArrears: bill.TotalAmount,
				})
				response.ErrorBadRequest(c, orderErr.message)
				return
			}
			requestID := customOrderRequestID(c)
			logger.Error("rental: 删除自定义订单失败 request_id=%s bill=%d: %v", requestID, bill.ID, err)
			auditCustomOrderAction(db, c, customOrderDeleteAuditAction, bill.ID, customOrderAuditDetail{
				Result: "failed", Message: err.Error(), BillID: bill.ID, RoomID: bill.RoomID,
				Period: bill.Period, SourceBillIDs: sourceIDs, CopiedArrears: bill.TotalAmount,
			})
			response.ErrorInternal(c, "删除自定义订单失败")
			return
		}
		auditCustomOrderAction(db, c, customOrderDeleteAuditAction, bill.ID, customOrderAuditDetail{
			Result: "success", BillID: bill.ID, RoomID: bill.RoomID, Period: bill.Period,
			SourceBillIDs: sourceIDs, CopiedArrears: bill.TotalAmount,
		})
		response.Success(c, nil)
	}
}

func findCustomOrderBill(db *gorm.DB, c *gin.Context) (*Bill, []CustomOrderSource, bool) {
	id, err := strconv.Atoi(strings.TrimSpace(c.Param("id")))
	if err != nil || id <= 0 {
		response.ErrorBadRequest(c, "无效的自定义订单 ID")
		return nil, nil, false
	}
	var bill Bill
	if err := db.First(&bill, id).Error; err != nil {
		response.ErrorNotFound(c, "自定义订单不存在")
		return nil, nil, false
	}
	if !inLedgerScope(c, bill.LedgerID) {
		response.ErrorNotFound(c, "自定义订单不存在")
		return nil, nil, false
	}
	links := make([]CustomOrderSource, 0)
	if err := db.Where("custom_order_bill_id = ? AND org_id = ?", bill.ID, bill.LedgerID).
		Order("source_bill_id ASC").Find(&links).Error; err != nil {
		response.ErrorInternal(c, "读取自定义订单来源失败")
		return nil, nil, false
	}
	if len(links) == 0 && !strings.HasPrefix(bill.Remark, customOrderRemarkPrefix) {
		response.ErrorNotFound(c, "自定义订单不存在")
		return nil, nil, false
	}
	return &bill, links, true
}

func customOrderRequestID(c *gin.Context) string {
	if id := normalizeCustomOrderRequestID(c.GetString("request_id")); id != "" {
		return id
	}
	if c.Request != nil {
		if id := normalizeCustomOrderRequestID(c.Request.Header.Get("X-Request-ID")); id != "" {
			return id
		}
	}
	id := normalizeCustomOrderRequestID(fmt.Sprintf("custom-order-%d", time.Now().UnixNano()))
	c.Set("request_id", id)
	return id
}

func normalizeCustomOrderRequestID(id string) string {
	id = strings.TrimSpace(id)
	runes := []rune(id)
	if len(runes) > 128 {
		id = string(runes[:128])
	}
	return id
}

func auditCustomOrderAction(db *gorm.DB, c *gin.Context, action string, targetID uint, detail customOrderAuditDetail) {
	detail.RequestID = customOrderRequestID(c)
	raw, err := json.Marshal(detail)
	if err != nil {
		logger.Error("rental: 序列化自定义订单审计详情失败 action=%s bill=%d: %v", action, targetID, err)
		raw = []byte(`{"result":"failed","message":"audit detail encode failed"}`)
	}
	audit.Log(db, c, action, "bill", targetID, string(raw))
}

func customOrderSourceIDs(links []CustomOrderSource) []uint {
	ids := make([]uint, 0, len(links))
	for i := range links {
		ids = append(ids, links[i].SourceBillID)
	}
	return ids
}

// customOrderCopiedArrearsByBillID 从本单的历史欠款明细汇总欠款；计入本期正常费用后
// bill.TotalAmount 会含正常费用，审计的 copied_arrears 仍需保留历史欠款原值。
// 用 bill_items 而不是 custom_order_sources，避免打破合并创建的批量查询预算。
func customOrderCopiedArrearsByBillID(db *gorm.DB, billID uint) float64 {
	items := make([]BillItem, 0)
	if err := db.Select("amount").Where("bill_id = ? AND fee_key LIKE ?", billID, "custom-order-source:%").
		Find(&items).Error; err != nil {
		return 0
	}
	var total float64
	for i := range items {
		total = round2(total + items[i].Amount)
	}
	return total
}

func validateCustomOrderCoverage(req *customOrderRequest) error {
	start := strings.TrimSpace(req.CoverageStart)
	end := strings.TrimSpace(req.CoverageEnd)
	if start == "" || end == "" {
		return errors.New("覆盖起始日与截止日不能为空")
	}
	s, ok := parseCoverageDate(start, false)
	if !ok {
		return errors.New("覆盖起始日格式应为 YYYY-MM-DD 或 YYYY-MM")
	}
	e, ok := parseCoverageDate(end, true)
	if !ok {
		return errors.New("覆盖截止日格式应为 YYYY-MM-DD 或 YYYY-MM")
	}
	if e.Before(s) {
		return errors.New("覆盖截止日不能早于起始日")
	}
	if s.Format("2006-01") != req.Period {
		return errors.New("覆盖起始月必须与账期一致")
	}
	return nil
}

// excludeMergedSourceBills 是活跃账单统一口径：已成功转移到一张仍存在的自定义订单的
// 来源单不再参与欠缴/总览等聚合。来源单本身的历史金额、状态和收款流水不改写，
// CustomOrderSource 行就是“已转移、止收”的领域标记。
func excludeMergedSourceBills(db *gorm.DB) *gorm.DB {
	return db.Where(`NOT EXISTS (
		SELECT 1 FROM custom_order_sources AS cos
		JOIN bills AS custom_order ON custom_order.id = cos.custom_order_bill_id
		WHERE cos.source_bill_id = bills.id
		  AND cos.org_id = bills.org_id
		  AND custom_order.org_id = cos.org_id
	)`)
}

// activeBillScope 供其它模块以 GORM Scopes 复用；要求查询主表别名为 bills。
func activeBillScope(db *gorm.DB) *gorm.DB {
	return excludeMergedSourceBills(db)
}

// excludeMergedSourceBillsAsOf 用于退租等带截止账期的聚合：若合并单账期晚于截止期，
// 来源单仍保留在截止期视角内，避免“来源被排除、新单又没到账期”导致少算。
func excludeMergedSourceBillsAsOf(db *gorm.DB, period string) *gorm.DB {
	period = strings.TrimSpace(period)
	if period == "" {
		return excludeMergedSourceBills(db)
	}
	return db.Where(`NOT EXISTS (
		SELECT 1 FROM custom_order_sources AS cos
		JOIN bills AS custom_order ON custom_order.id = cos.custom_order_bill_id
		WHERE cos.source_bill_id = bills.id
		  AND cos.org_id = bills.org_id
		  AND custom_order.org_id = cos.org_id
		  AND custom_order.period <= ?
	)`, period)
}

func createCustomOrderBill(db *gorm.DB, c *gin.Context, room *Room, req *customOrderRequest) (*Bill, error) {
	var bill *Bill
	err := withImmediateTx(db, func(tx *gorm.DB) error {
		sources, err := loadCustomOrderSources(tx, room, req.SourceBillIDs)
		if err != nil {
			return err
		}

		links, err := pruneStaleCustomOrderSourceLinks(tx, room.LedgerID, req.SourceBillIDs)
		if err != nil {
			return err
		}
		if len(links) > 0 {
			if existing, ok := matchingCustomOrderRetry(tx, room, req, sources, links); ok {
				bill = existing
				return nil
			}
			return customOrderBadRequest("来源账单已复制到自定义订单，不能重复复制")
		}

		// 一批来源只做一次 IN 查询，避免事务内按来源数量产生 N+1。
		sourceIDs := make([]uint, 0, len(sources))
		for i := range sources {
			sourceIDs = append(sourceIDs, sources[i].ID)
		}
		// 批量复检转移状态：来源单不能已被复制，也不能本身是自定义订单。
		copied, customOrders, err := customOrderLinkMaps(tx, sourceIDs)
		if err != nil {
			return err
		}
		for _, targetID := range copied {
			if targetID > 0 {
				return customOrderBadRequest(fmt.Sprintf("来源账单已转移到自定义订单 %d，不能重复复制", targetID))
			}
		}
		for sourceID := range customOrders {
			if customOrders[sourceID] {
				return customOrderBadRequest("自定义订单不能作为来源账单再次复制")
			}
		}

		var sourceItems []BillItem
		if err := tx.Where("bill_id IN ?", req.SourceBillIDs).
			Order("bill_id ASC, id ASC").Find(&sourceItems).Error; err != nil {
			return err
		}
		itemsByBill := make(map[uint][]BillItem, len(sources))
		for _, item := range sourceItems {
			itemsByBill[item.BillID] = append(itemsByBill[item.BillID], item)
		}

		customItems := make([]BillItem, 0, len(sources))
		sourceRows := make([]CustomOrderSource, 0, len(sources))
		tenantIDs := make(map[uint]struct{}, len(sources))
		var copiedDebt float64
		earliestSourcePeriod := ""
		for i := range sources {
			source := &sources[i]
			tenantID := source.TenantID
			if tenantID == 0 {
				tenantID, err = matchBillTenant(tx, *source)
				if err != nil {
					return err
				}
			}
			if tenantID > 0 {
				tenantIDs[tenantID] = struct{}{}
			}
			if targetID := copied[source.ID]; targetID > 0 {
				return customOrderBadRequest(fmt.Sprintf("来源账单已转移到自定义订单 %d，不能重复复制", targetID))
			}
			if customOrders[source.ID] {
				return customOrderBadRequest("自定义订单不能作为来源账单再次复制")
			}
			if earliestSourcePeriod == "" || source.Period < earliestSourcePeriod {
				earliestSourcePeriod = source.Period
			}
			debt := customOrderSourceArrears(*source)
			if source.Status == billStatusPaid || debt <= feeTolerance {
				return customOrderBadRequest("来源账单已结清，不能复制")
			}
			copiedDebt = round2(copiedDebt + debt)
			snapshot := customOrderSourceSnapshot{
				BillID: source.ID, Period: source.Period,
				CoverageStart: source.CoverageStart, CoverageEnd: source.CoverageEnd,
				RoomID: source.RoomID, RoomNo: source.RoomNo, TenantName: source.TenantName,
				TotalAmount: source.TotalAmount, CarryIn: source.CarryIn,
				Payable: source.Payable, PaidAmount: source.PaidAmount,
				CopiedArrears: debt, Status: source.Status,
				ReceiptNo: source.ReceiptNo, Remark: source.Remark,
				Items: itemsByBill[source.ID],
			}
			raw, err := json.Marshal(snapshot)
			if err != nil {
				return err
			}
			sourceRows = append(sourceRows, CustomOrderSource{
				SourceBillID: source.ID, LedgerID: room.LedgerID, SourceSnapshot: string(raw),
			})
			customItems = append(customItems, BillItem{
				FeeKey: fmt.Sprintf("custom-order-source:%d", source.ID),
				Name:   fmt.Sprintf("历史账单 %s 欠款", source.Period),
				Kind:   feeKindFixed,
				Amount: debt,
				Detail: fmt.Sprintf("转移来源账单 %s（本期费用 %.2f，已收 %.2f，转出欠款 %.2f）",
					source.Period, source.TotalAmount, source.PaidAmount, debt),
				Cycle: payCycleMonthly,
			})
		}

		settledMax := copiedDebt
		syncItems := customItems
		if req.IncludeRegularCharges {
			regularBill, err := newBillFromRoomChecked(tx, room, req.Period)
			if err != nil {
				if isBillWriteError(err) || isBillConflict(err) || isTenantBillingConflict(err) || isTenantFeeBusinessError(err) {
					return customOrderBadRequest(err.Error())
				}
				return err
			}
			if err := validateBillCreationConflict(tx, regularBill, 0, false); err != nil {
				return customOrderBadRequest(err.Error())
			}
			if err := ensureCustomMeterAllocations(tx, room, req.Period); err != nil {
				return err
			}
			regularCustomItems, err := applyCustomFees(tx, room, regularBill)
			if err != nil {
				return err
			}
			if regularBill.SkipCustomFees {
				regularCustomItems = nil
				regularBill.ExtraAmount = 0
			}
			regularBill.ExtraAmount = round2(regularBill.ExtraAmount + copiedDebt)
			// 来源欠款已经逐张转入本单，不能再让上期结转重复带入一遍。
			regularBill.CarryIn = 0
			regularBill.recalc()
			if regularBill.TotalAmount < -feeTolerance {
				return customOrderBadRequest("本期费用合计不能为负数，请调小减项金额")
			}
			regularBill.CalculationMode = calculationModeManual
			regularBill.syncPayable()
			regularBill.UserID = currentUserID(c)
			regularBill.Remark = customOrderRemark(req.Title, req.Note)
			bill = regularBill
			settledMax = regularBill.TotalAmount
			syncItems = append(regularCustomItems, customItems...)
		} else {
			if req.SettledAmount > copiedDebt+feeTolerance {
				return customOrderBadRequest("已结算金额不能大于复制欠账")
			}
			if req.SettledAmount > copiedDebt {
				req.SettledAmount = copiedDebt
			}

			bill = &Bill{
				UserID: currentUserID(c), LedgerID: room.LedgerID, RoomID: room.ID,
				Period: req.Period, CoverageStart: req.CoverageStart, CoverageEnd: req.CoverageEnd,
				BillingAnchorDay: 1, CalculationMode: calculationModeManual,
				RoomNo: room.RoomNo, TenantName: activeTenantNames(tx, room.ID, room.LedgerID),
				PayCycle: payCycleMonthly, WaterMode: waterModeMeter,
				ExtraAmount: copiedDebt, TotalAmount: copiedDebt, CarryIn: 0, Payable: copiedDebt,
				PaidAmount: req.SettledAmount, Status: billStatus(copiedDebt, req.SettledAmount),
				Remark: customOrderRemark(req.Title, req.Note),
			}
			if len(tenantIDs) == 1 {
				for tenantID := range tenantIDs {
					bill.TenantID = tenantID
				}
			}
			if bill.TenantName == "" && len(sources) > 0 {
				bill.TenantName = sources[0].TenantName
			}
		}
		if req.SettledAmount > settledMax+feeTolerance {
			return customOrderBadRequest("已结算金额不能大于本期应付合计")
		}
		if req.SettledAmount > settledMax {
			req.SettledAmount = settledMax
		}
		bill.PaidAmount = req.SettledAmount
		bill.Status = billStatus(bill.Payable, req.SettledAmount)
		if req.SettledAmount > feeTolerance {
			now := time.Now()
			bill.PaidAt = &now
		}
		bill.ReceiptSettings = snapshotBillReceiptSettings(tx, bill, bill.UserID)
		if err := tx.Create(bill).Error; err != nil {
			return err
		}
		bill.ReceiptNo = receiptNo(bill.Period, bill.RoomNo, bill.ID)
		if err := tx.Model(bill).UpdateColumn("receipt_no", bill.ReceiptNo).Error; err != nil {
			return err
		}
		if err := syncBillItems(tx, bill, syncItems); err != nil {
			return err
		}
		if req.SettledAmount > feeTolerance {
			allocationItems := customItems
			if req.IncludeRegularCharges {
				allocationItems = make([]BillItem, 0)
				if err := tx.Where("bill_id = ? AND org_id = ?", bill.ID, bill.LedgerID).
					Order("id ASC").Find(&allocationItems).Error; err != nil {
					return err
				}
			}
			payment := Payment{
				UserID: bill.UserID, LedgerID: bill.LedgerID, BillID: bill.ID,
				PaidAt: time.Now(), Amount: req.SettledAmount,
				Items: paymentItemsJSON(customOrderPaymentItems(allocationItems, req.SettledAmount)),
				Note:  "自定义订单已结算金额",
			}
			if err := tx.Create(&payment).Error; err != nil {
				return err
			}
		}
		for i := range sourceRows {
			sourceRows[i].CustomOrderBillID = bill.ID
		}
		if err := tx.Create(&sourceRows).Error; err != nil {
			return err
		}
		// 来源单转为非活跃后，后续活跃账单不能继续携带它们的旧结转。
		// 从最早来源账期重建：活跃普通账单与自定义订单按账期组成一条链，
		// 自定义订单承载转移欠款并参与后续结转，来源单本身不再重复计入。
		if earliestSourcePeriod != "" {
			roomForCarryover := *room
			if _, err := recalcCarryoverFrom(tx, &roomForCarryover, earliestSourcePeriod); err != nil {
				return err
			}
			if err := tx.First(bill, bill.ID).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// 唯一键冲突后再做一次幂等匹配：只有来源集合、房间、期间和金额完全一致
		// 才返回原订单，覆盖网络重试与极并发场景。
		if isDuplicateBillIndex(err) || isDuplicateCustomOrderSource(err) {
			sources, sourceErr := loadCustomOrderSources(db, room, req.SourceBillIDs)
			if sourceErr == nil {
				links, linkErr := loadCustomOrderSourceLinks(db, req.SourceBillIDs)
				if linkErr == nil {
					if existing, ok := matchingCustomOrderRetry(db, room, req, sources, links); ok {
						return existing, nil
					}
				}
			}
			if isDuplicateBillIndex(err) {
				return nil, customOrderBadRequest("该房间本期账单已存在")
			}
			return nil, customOrderBadRequest("来源账单已复制到自定义订单，不能重复复制")
		}
		return nil, err
	}
	return bill, nil
}

func loadCustomOrderSources(db *gorm.DB, room *Room, ids []uint) ([]Bill, error) {
	sources := make([]Bill, 0, len(ids))
	if err := db.Select("id", "user_id", "org_id", "room_id", "period", "coverage_start", "coverage_end",
		"room_no", "tenant_name", "total_amount", "carry_in", "payable", "paid_amount", "status", "receipt_no", "remark").
		Where("id IN ?", ids).Order("id ASC").Find(&sources).Error; err != nil {
		return nil, err
	}
	if len(sources) != len(ids) {
		return nil, customOrderNotFound("来源账单不存在")
	}
	for i := range sources {
		if sources[i].RoomID != room.ID || sources[i].LedgerID != room.LedgerID {
			return nil, customOrderNotFound("来源账单不存在或不属于该房间")
		}
	}
	return sources, nil
}

func loadCustomOrderSourceLinks(db *gorm.DB, sourceIDs []uint) ([]CustomOrderSource, error) {
	links := make([]CustomOrderSource, 0)
	if len(sourceIDs) == 0 {
		return links, nil
	}
	if err := db.Select("source_bill_id", "custom_order_bill_id", "org_id").
		Where("source_bill_id IN ?", sourceIDs).Order("source_bill_id ASC").Find(&links).Error; err != nil {
		return nil, err
	}
	return links, nil
}

// pruneStaleCustomOrderSourceLinks 清理“自定义订单已被直接删掉、来源元数据还在”的
// 历史脏数据；正常删除生命周期不会留下这种行。清理与创建在同一事务内。
func pruneStaleCustomOrderSourceLinks(db *gorm.DB, ledgerID uint, sourceIDs []uint) ([]CustomOrderSource, error) {
	links, err := loadCustomOrderSourceLinks(db, sourceIDs)
	if err != nil || len(links) == 0 {
		return links, err
	}
	targetIDs := make([]uint, 0, len(links))
	for i := range links {
		if links[i].LedgerID != ledgerID {
			return nil, errors.New("自定义订单来源台账不一致")
		}
		targetIDs = append(targetIDs, links[i].CustomOrderBillID)
	}
	targets := make([]Bill, 0)
	if err := db.Select("id", "org_id").Where("id IN ?", targetIDs).Find(&targets).Error; err != nil {
		return nil, err
	}
	existing := make(map[uint]uint, len(targets))
	for i := range targets {
		existing[targets[i].ID] = targets[i].LedgerID
	}
	valid := make([]CustomOrderSource, 0, len(links))
	stale := make([]uint, 0)
	for i := range links {
		if existing[links[i].CustomOrderBillID] == ledgerID {
			valid = append(valid, links[i])
		} else {
			stale = append(stale, links[i].SourceBillID)
		}
	}
	if len(stale) > 0 {
		if err := db.Where("source_bill_id IN ?", stale).Delete(&CustomOrderSource{}).Error; err != nil {
			return nil, err
		}
	}
	return valid, nil
}

func matchingCustomOrderRetry(db *gorm.DB, room *Room, req *customOrderRequest, sources []Bill, links []CustomOrderSource) (*Bill, bool) {
	if len(links) == 0 || len(links) != len(req.SourceBillIDs) {
		return nil, false
	}
	targetID := links[0].CustomOrderBillID
	for i := range links {
		if links[i].CustomOrderBillID != targetID {
			return nil, false
		}
	}
	var target Bill
	if err := db.First(&target, targetID).Error; err != nil {
		return nil, false
	}
	if target.LedgerID != room.LedgerID || target.RoomID != room.ID ||
		target.Period != req.Period || target.CoverageStart != req.CoverageStart || target.CoverageEnd != req.CoverageEnd ||
		target.Remark != customOrderRemark(req.Title, req.Note) ||
		target.CalculationMode != calculationModeManual || target.CarryIn != 0 {
		return nil, false
	}
	copiedDebt := copiedCustomOrderDebt(sources)
	if !customOrderAmountEqual(target.TotalAmount, copiedDebt) || !customOrderAmountEqual(target.Payable, copiedDebt) ||
		!customOrderAmountEqual(target.PaidAmount, req.SettledAmount) {
		return nil, false
	}
	return &target, true
}

func copiedCustomOrderDebt(sources []Bill) float64 {
	var total float64
	for i := range sources {
		total = round2(total + customOrderSourceArrears(sources[i]))
	}
	return total
}

func customOrderAmountEqual(a, b float64) bool {
	return math.Abs(a-b) <= feeTolerance
}

func isDuplicateCustomOrderSource(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "UNIQUE constraint failed") && strings.Contains(message, "custom_order_sources")
}

// customOrderTransferTarget 返回来源单当前转移到的自定义订单；目标已删除的脏元数据
// 视为未转移。账单写入口可用它阻止已止收来源单继续编辑、收款或删除。
func customOrderTransferTarget(db *gorm.DB, sourceBillID uint) (uint, bool, error) {
	if db == nil || sourceBillID == 0 {
		return 0, false, nil
	}
	var link CustomOrderSource
	err := db.Select("source_bill_id", "custom_order_bill_id", "org_id").
		Where("source_bill_id = ?", sourceBillID).First(&link).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var target Bill
	if err := db.Select("id", "org_id").Where("id = ? AND org_id = ?", link.CustomOrderBillID, link.LedgerID).
		First(&target).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, false, nil
		}
		return 0, false, err
	}
	return target.ID, true, nil
}

// isCustomOrderBillID 判断账单是否承载自定义订单转移元数据；调用方已加载账单时，
// 可同时检查 customOrderRemarkPrefix 以兼容旧数据。
func isCustomOrderBillID(db *gorm.DB, billID uint) (bool, error) {
	if db == nil || billID == 0 {
		return false, nil
	}
	var count int64
	if err := db.Model(&CustomOrderSource{}).Where("custom_order_bill_id = ?", billID).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// customOrderLinkMaps 批量返回来源单→合并单、合并单集合；只认目标仍存在的转移。
func customOrderLinkMaps(db *gorm.DB, billIDs []uint) (map[uint]uint, map[uint]bool, error) {
	copied := make(map[uint]uint)
	customOrders := make(map[uint]bool)
	if len(billIDs) == 0 {
		return copied, customOrders, nil
	}
	links := make([]CustomOrderSource, 0)
	if err := db.Select("source_bill_id", "custom_order_bill_id", "org_id").
		Where("source_bill_id IN ? OR custom_order_bill_id IN ?", billIDs, billIDs).Find(&links).Error; err != nil {
		return nil, nil, err
	}
	if len(links) == 0 {
		return copied, customOrders, nil
	}
	targetIDs := make([]uint, 0, len(links))
	for i := range links {
		targetIDs = append(targetIDs, links[i].CustomOrderBillID)
	}
	targets := make([]Bill, 0)
	if err := db.Select("id", "org_id").Where("id IN ?", targetIDs).Find(&targets).Error; err != nil {
		return nil, nil, err
	}
	existing := make(map[uint]uint, len(targets))
	for i := range targets {
		existing[targets[i].ID] = targets[i].LedgerID
	}
	for i := range links {
		if existing[links[i].CustomOrderBillID] != links[i].LedgerID {
			continue
		}
		copied[links[i].SourceBillID] = links[i].CustomOrderBillID
		customOrders[links[i].CustomOrderBillID] = true
	}
	return copied, customOrders, nil
}

func customOrderSourceArrears(bill Bill) float64 {
	// 与总览/统计分析的净额口径一致：只转移“本期费用 - 已收”。payable 里的
	// carry_in 属于更早账期，若再按 payable 求和，连续多张来源单会把同一笔结转重复复制。
	return round2(math.Max(0, bill.TotalAmount-bill.PaidAmount))
}

func customOrderRemark(title, note string) string {
	remark := customOrderRemarkPrefix + title
	if note != "" {
		remark += "｜" + note
	}
	return remark
}

// customOrderPaymentItems 按来源账单顺序分摊已结算金额，保证收款流水能回答
// 「这张自定义单每一笔历史欠款收了多少」。
func customOrderPaymentItems(items []BillItem, settled float64) []PaymentItem {
	out := make([]PaymentItem, 0, len(items))
	remaining := round2(settled)
	for _, item := range items {
		if remaining <= feeTolerance {
			break
		}
		amount := item.Amount
		if amount > remaining {
			amount = remaining
		}
		if amount <= 0 {
			continue
		}
		out = append(out, PaymentItem{Key: item.FeeKey, Name: item.Name, Amount: round2(amount)})
		remaining = round2(remaining - amount)
	}
	return out
}
