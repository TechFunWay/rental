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
			var b Bill
			if err := tx.First(&b, pay.BillID).Error; err != nil {
				return err
			}
			if b.LedgerID != pay.LedgerID {
				return newBillWriteError("收款流水与账单不属于同一台账，无法自动撤回，请联系管理员核对")
			}

			now := time.Now()
			if err := tx.Model(&Payment{}).Where("id = ? AND reversed_at IS NULL", pay.ID).Updates(map[string]interface{}{
				"reversed_at":         now,
				"reverse_reason":      reason,
				"reversed_by_user_id": userID,
				"reversed_by_name":    paymentPayeeDefault(tx, userID),
				"reverse_request_id":  requestID,
			}).Error; err != nil {
				return err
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
				return err
			}
			b.PaidAmount = round2(total)
			var latest Payment
			if err := tx.Where("bill_id = ? AND org_id = ? AND reversed_at IS NULL", b.ID, b.LedgerID).
				Order("paid_at DESC, id DESC").Limit(1).Find(&latest).Error; err != nil {
				return err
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
				return err
			}

			// 本期少收/多收变了，后续每一期的上期结转都要按同一规则重算。
			var room Room
			if err := tx.First(&room, b.RoomID).Error; err != nil {
				return err
			}
			if _, err := recalcCarryoverFromTx(tx, &room, b.Period); err != nil {
				return err
			}
			if err := tx.First(&b, b.ID).Error; err != nil {
				return err
			}
			bill = &b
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
