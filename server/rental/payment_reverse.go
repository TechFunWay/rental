package rental

// payment_reverse.go — 2026-12-22 粉丝需求：点错收款后可撤回。
//
// 设计：不删原流水，只在原 Payment 上打撤回印记（时间/理由/操作人/幂等号），
// 同事务把账单恢复到「这笔收款没记过」的状态：
//   - paid_amount = 未撤回收款的 amount 合计（原不变式 SUM(有效 amount)=paid_amount）
//   - status 按 payable/paid_amount 重算
//   - PaidAt 回到剩余有效收款中最新一笔的时间；没有则 nil
//   - 项目分摊、实收合计、收款列表合计、统计分析的「本月实收」全部排除已撤回收款
//   - 从本账期起逐期重算后续账单的 carry_in/payable/status（结转链）
//   - 凭证与原流水都保留，不删任何历史证据

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"smallgo/server/audit"
	"smallgo/server/logger"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const paymentReverseMaxReasonRunes = 200

type paymentReverseRequest struct {
	Reason    string `json:"reason"`
	RequestID string `json:"request_id"`
}

// handlePaymentReverse 撤回一笔收款。权限与登记收款同口径：台账内「账单」可编辑档。
func handlePaymentReverse(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 {
			response.ErrorBadRequest(c, "无效的收款记录 ID")
			return
		}
		var initial Payment
		if err := db.First(&initial, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "收款记录不存在")
			} else {
				response.ErrorInternal(c, "查询收款记录失败")
			}
			return
		}
		if !inLedgerScope(c, initial.LedgerID) {
			response.ErrorNotFound(c, "收款记录不存在")
			return
		}
		if !requireLedgerWrite(db, c, initial.LedgerID, ModuleBills, PermEdit) {
			return
		}

		var req paymentReverseRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请填写撤回理由")
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			response.ErrorBadRequest(c, "请填写撤回理由")
			return
		}
		if len([]rune(reason)) > paymentReverseMaxReasonRunes {
			response.ErrorBadRequest(c, "撤回理由不能超过 200 个字")
			return
		}
		requestID := strings.TrimSpace(req.RequestID)
		if len(requestID) > 128 {
			requestID = requestID[:128]
		}

		userID := currentUserID(c)
		var bill *Bill
		replayed := false
		err = withImmediateTx(db, func(tx *gorm.DB) error {
			var pay Payment
			if err := tx.First(&pay, id).Error; err != nil {
				return err
			}
			if pay.LedgerID != initial.LedgerID {
				return gorm.ErrRecordNotFound
			}
			if pay.ReversedAt != nil {
				if requestID != "" && pay.ReverseRequestID == requestID {
					replayed = true
					return nil
				}
				return newBillWriteError("该笔收款已撤回，不能重复撤回")
			}
			b, err := reversePaymentInTx(tx, &pay, reason, userID, requestID)
			if err != nil {
				return err
			}
			bill = b
			return nil
		})
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "收款记录或账单不存在")
				return
			}
			if isBillWriteError(err) {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			logger.Error("撤回收款事务失败 payment=%d: %v", id, err)
			response.ErrorInternal(c, "撤回收款失败")
			return
		}
		if bill != nil {
			filterBillTenantContactsForViewer(db, userID, bill)
			audit.Log(db, c, "rental_payment_reverse", "payment", initial.ID,
				fmt.Sprintf("撤回收款 #%d，金额 %.2f；账单 #%d（%s %s）：%s", initial.ID, initial.Amount, bill.ID, bill.RoomNo, bill.Period, reason))
		} else if replayed {
			// 幂等重放：查回账单给调用方同样形状。
			var b Bill
			if err := db.First(&b, initial.BillID).Error; err == nil {
				filterBillTenantContactsForViewer(db, userID, &b)
				bill = &b
			}
		}
		response.Success(c, gin.H{"bill": bill, "replayed": replayed})
	}
}

// reversePaymentInTx 在事务内撤回一笔收款：打撤回印记、回滚账单已收与状态、
// 重算后续账期结转。单条撤回与批量撤回共用，保证口径一致。
// 调用前 pay 必须在同一事务内按 id 重新载入。
func reversePaymentInTx(tx *gorm.DB, pay *Payment, reason string, userID uint, requestID string) (*Bill, error) {
	if pay.ReversedAt != nil {
		return nil, newBillWriteError("该笔收款已撤回，不能重复撤回")
	}
	var b Bill
	if err := tx.First(&b, pay.BillID).Error; err != nil {
		return nil, err
	}
	if b.LedgerID != pay.LedgerID {
		return nil, newBillWriteError("收款流水与账单不属于同一台账，无法自动撤回，请联系管理员核对")
	}

	now := time.Now()
	if err := tx.Model(&Payment{}).Where("id = ? AND reversed_at IS NULL", pay.ID).Updates(map[string]interface{}{
		"reversed_at":         now,
		"reverse_reason":      reason,
		"reversed_by_user_id": userID,
		"reversed_by_name":    paymentPayeeDefault(tx, userID),
		"reverse_request_id":  requestID,
	}).Error; err != nil {
		return nil, err
	}
	pay.ReversedAt = &now
	pay.ReverseReason = reason
	pay.ReversedByUserID = userID
	pay.ReversedByName = paymentPayeeDefault(tx, userID)
	pay.ReverseRequestID = requestID

	// 已收回到「有效流水合计」，与 SUM(有效 amount)=paid_amount 的不变式一致。
	var total float64
	if err := tx.Model(&Payment{}).
		Where("bill_id = ? AND org_id = ? AND reversed_at IS NULL", b.ID, b.LedgerID).
		Select("COALESCE(SUM(amount), 0)").Scan(&total).Error; err != nil {
		return nil, err
	}
	b.PaidAmount = round2(total)
	var latest Payment
	if err := tx.Where("bill_id = ? AND org_id = ? AND reversed_at IS NULL", b.ID, b.LedgerID).
		Order("paid_at DESC, id DESC").Limit(1).Find(&latest).Error; err != nil {
		return nil, err
	}
	if latest.ID != 0 {
		t := latest.PaidAt
		b.PaidAt = &t
	} else {
		b.PaidAt = nil
	}
	b.Status = billStatus(b.Payable, b.PaidAmount)
	if err := tx.Model(&Bill{}).Where("id = ?", b.ID).Updates(map[string]interface{}{
		"paid_amount": b.PaidAmount, "paid_at": b.PaidAt, "status": b.Status,
	}).Error; err != nil {
		return nil, err
	}

	// 本期少收/多收变了，后续每一期的上期结转都要按同一规则重算。
	var room Room
	if err := tx.First(&room, b.RoomID).Error; err != nil {
		return nil, err
	}
	if _, err := recalcCarryoverFromTx(tx, &room, b.Period); err != nil {
		return nil, err
	}
	if err := tx.First(&b, b.ID).Error; err != nil {
		return nil, err
	}
	return &b, nil
}

// handlePaymentBatchReverse 批量撤回收款（2026-12-25）：统一填一个撤回理由，
// 逐笔按单条撤回口径处理——已撤回、跨台账异常等写进 failed 明细并跳过，
// 其余在一个立即事务内全部撤回；出现非预期数据库错误时整批回滚。
func handlePaymentBatchReverse(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			IDs       []uint `json:"ids"`
			Reason    string `json:"reason"`
			RequestID string `json:"request_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请选择要撤回的收款记录")
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			response.ErrorBadRequest(c, "请填写撤回理由")
			return
		}
		if len([]rune(reason)) > paymentReverseMaxReasonRunes {
			response.ErrorBadRequest(c, "撤回理由不能超过 200 个字")
			return
		}
		ids, ok := normalizeBatchIDs(c, req.IDs, "请选择要撤回的收款记录")
		if !ok {
			return
		}
		requestID := strings.TrimSpace(req.RequestID)
		if len(requestID) > 128 {
			requestID = requestID[:128]
		}

		// 收款记录的名称（房号/账期）在账单上，列表口径与收款列表一致。
		rows := make([]paymentRow, 0, len(ids))
		if ledgerIDs := visibleLedgerIDs(c); len(ledgerIDs) > 0 {
			if err := db.Table("payments").
				Select("payments.*, bills.room_no as room_no, bills.tenant_name as tenant_name, bills.period as period").
				Joins("LEFT JOIN bills ON bills.id = payments.bill_id").
				Where("payments.id IN ?", ids).
				Where("payments.org_id IN ?", ledgerIDs).
				Where("(payments.bill_id = 0 OR bills.org_id IN ?)", ledgerIDs).
				Find(&rows).Error; err != nil {
				response.ErrorInternal(c, "查询收款记录失败")
				return
			}
		}
		byID := make(map[uint]paymentRow, len(rows))
		for _, row := range rows {
			byID[row.ID] = row
		}
		permReason := make(map[uint]string, len(rows))
		for _, row := range rows {
			permReason[row.ID] = batchLedgerPermReason(db, c, row.LedgerID, ModuleBills, PermEdit)
		}
		paymentName := func(row paymentRow) string {
			name := strings.TrimSpace(fmt.Sprintf("%s %s", row.RoomNo, row.Period))
			if name == "" {
				name = batchDisplayName("", row.ID)
			}
			return fmt.Sprintf("%s（%.2f 元）", name, row.Amount)
		}

		userID := currentUserID(c)
		res := newBatchResult(len(ids))
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			for _, id := range ids {
				row, exists := byID[id]
				if !exists {
					res.addFailure(id, "", "收款记录不存在或无权操作")
					continue
				}
				name := paymentName(row)
				if why := permReason[id]; why != "" {
					res.addFailure(id, name, why)
					continue
				}
				var pay Payment
				if err := tx.First(&pay, id).Error; err != nil {
					if why, handled := batchBusinessReason(err); handled {
						res.addFailure(id, name, why)
						continue
					}
					return err
				}
				if pay.LedgerID != row.LedgerID {
					res.addFailure(id, name, "收款记录不存在或已被删除")
					continue
				}
				if _, err := reversePaymentInTx(tx, &pay, reason, userID, requestID); err != nil {
					if why, handled := batchBusinessReason(err); handled {
						res.addFailure(id, name, why)
						continue
					}
					return err
				}
				res.addSuccess(id)
			}
			return nil
		})
		if err != nil {
			logger.Error("批量撤回收款事务失败: %v", err)
			response.ErrorInternal(c, "批量撤回收款失败")
			return
		}
		for _, id := range res.SuccessIDs {
			row := byID[id]
			audit.Log(db, c, "rental_payment_reverse", "payment", id,
				fmt.Sprintf("批量撤回收款 #%d，金额 %.2f；账单 #%d（%s %s）：%s", id, row.Amount, row.BillID, row.RoomNo, row.Period, reason))
		}
		response.Success(c, res)
	}
}
