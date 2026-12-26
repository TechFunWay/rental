// notify_dispatch.go — 缴费提醒的每日推送。
//
// 每天 08:00 由调度器触发：按共享台账计算待提醒的缴费项，非空则给每个
// 绑定了提醒渠道（且有业务权限）的用户各发一条汇总消息。
// (user, channel, 日期) 唯一去重——每渠道每天至多一条，失败不重试，
// 错误记录在绑定行上，次日推送自然再试。
package rental

import (
	"context"
	"fmt"
	"strings"
	"time"

	"smallgo/server/logger"
	"smallgo/server/notify"
	"smallgo/server/scheduler"

	"gorm.io/gorm"
)

// appDB 由 apps.App.Migrate 在启动阶段注入，供调度任务闭包使用。
var appDB *gorm.DB

func init() {
	scheduler.Register(scheduler.Job{
		Name:  "rental-payment-notify",
		Daily: "08:00",
		Run: func() {
			if appDB != nil {
				dispatchPaymentNotices(appDB)
			}
		},
	})
	scheduler.Register(scheduler.Job{
		Name:     "rental-qq-gateway",
		Interval: 30 * time.Second,
		Run:      notify.EnsureQQGateway,
	})
}

// dispatchPaymentNotices 遍历绑定了提醒渠道的用户，逐渠道发送当日汇总。
// 收件人 = 绑定了渠道、且对账单或收款记录有查看权的用户；推送范围 = 他
// **实际参与**的台账（超管没有全局特权，不是成员就不推）。汇总里是房号与
// 欠缴金额，所以权限与范围都要卡住，避免越权推送。
func dispatchPaymentNotices(db *gorm.DB) {
	now := time.Now()
	var userIDs []uint
	if err := db.Model(&notify.ChannelBinding{}).Where("status = ?", "active").
		Distinct().Pluck("user_id", &userIDs).Error; err != nil {
		logger.Error("rental: scan notify users: %v", err)
		return
	}
	sendDate := now.Format("2006-01-02")
	for _, userID := range userIDs {
		// 只推这个人**实际参与**且对账单或收款记录有查看权的台账。权限必须
		// 逐台账判断，不能拿跨台账并集放行后再把全部成员台账都算进去。
		ledgerIDs, err := paymentNoticeLedgerIDs(db, userID)
		if err != nil {
			logger.Error("rental: scan user ledgers: %v", err)
			continue
		}
		if len(ledgerIDs) == 0 {
			continue
		}
		items := computePaymentDueInLedgers(db, now, ledgerIDs)
		if len(items) == 0 {
			continue
		}
		msg := paymentDigestMessage(items)
		for _, channel := range notify.SupportedChannels() {
			if !notify.ChannelEnabled(db, userID, channel) {
				continue
			}
			// 先占去重位再发送：进程重启/重入都不会把同一天发重。
			if !notify.TryMarkSent(db, userID, channel, sendDate) {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			err := notify.SendDigest(ctx, db, channel, userID, msg)
			cancel()
			notify.RecordSendResult(db, userID, channel, err)
			if err != nil {
				logger.Error("rental: notify %s to user %d: %v", channel, userID, err)
			}
		}
	}
}

// paymentNoticeLedgerIDs 返回用户可接收缴费提醒的台账：必须是正式成员，且该
// 台账内至少具有 bills 或 payments 的查看权。任一条件不满足都不进入汇总。
func paymentNoticeLedgerIDs(db *gorm.DB, userID uint) ([]uint, error) {
	ledgerIDs, err := activeLedgerIDs(db, userID)
	if err != nil {
		return nil, err
	}
	allowed := make([]uint, 0, len(ledgerIDs))
	for _, ledgerID := range ledgerIDs {
		perms := ledgerPerms(db, userID, ledgerID)
		if permRank[perms[ModuleBills]] >= permRank[PermView] ||
			permRank[perms[ModulePayments]] >= permRank[PermView] {
			allowed = append(allowed, ledgerID)
		}
	}
	return allowed, nil
}

// paymentDigestMessage 汇总文案：一行一个房间，逾期在前（computePaymentDue
// 已按缴费日升序，逾期项天然排在最前）。
func paymentDigestMessage(items []PaymentDueItem) notify.Message {
	body := ""
	for _, item := range items {
		when := fmt.Sprintf("%d 天后到期", item.DaysLeft)
		if item.DaysLeft < 0 {
			when = fmt.Sprintf("已逾期 %d 天", -item.DaysLeft)
		} else if item.DaysLeft == 0 {
			when = "今天到期"
		}
		monthDay := ""
		if d, err := time.ParseInLocation("2006-01-02", item.DueDate, time.Local); err == nil {
			monthDay = d.Format("2006-01-02")
		} else if t, err := parsePeriod(item.Period); err == nil && item.PayDay > 0 {
			// 老数据兼容：没有 due_date 时才按缴费日拼。
			monthDay = (t.AddDate(0, 0, item.PayDay-1)).Format("2006-01-02")
		}
		// 多小区会有相同房号（GitHub issue #18「推送房号错误」）：房号前带小区名，
		// 房东一眼能对上是哪一间，不会误以为推错房间。
		roomLabel := item.RoomNo
		if strings.TrimSpace(item.Community) != "" {
			roomLabel = item.Community + " " + item.RoomNo
		}
		line := fmt.Sprintf("· %s %s：%s应缴约 ¥%s（%s，水电按抄表另计），%s",
			roomLabel, item.TenantName, monthDay,
			formatPrice(item.ExpectedAmount), cycleLabel(item.PayCycle), when)
		if body != "" {
			body += "\n"
		}
		body += line
	}
	return notify.Message{Title: "缴费提醒", Body: body}
}
