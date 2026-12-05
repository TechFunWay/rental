package rental

import (
	"encoding/json"
	"strings"

	"gorm.io/gorm"
)

func backfillBillCoverage(db *gorm.DB) error {
	var bills []Bill
	if err := db.Where("coverage_start = '' OR coverage_start IS NULL OR coverage_end = '' OR coverage_end IS NULL").Find(&bills).Error; err != nil {
		return err
	}
	for i := range bills {
		b := &bills[i]
		b.CoverageStart = b.Period
		b.CoverageEnd = b.Period
		// ExtraAmount 可能只是自定义月费，不能据此判定这是多个月周期单；
		// 只有固定费到期或明确开启整单周期出账，才按 PayCycle 扩覆盖区间。
		if b.CycleBilling || b.Rent != 0 || b.SanitationFee != 0 || b.ManagementFee != 0 {
			b.CoverageEnd = addMonths(b.Period, cycleMonths(b.PayCycle)-1)
		}
		if err := db.Model(&Bill{}).Where("id = ?", b.ID).
			Updates(map[string]interface{}{"coverage_start": b.CoverageStart, "coverage_end": b.CoverageEnd}).Error; err != nil {
			return err
		}
	}
	return nil
}

// backfillBillDepositSnapshots 从旧 bill_items 的 deposit:N 行回填 bills.deposit_items。
// v0.8.1～v0.8.4 只有拆行、没有账单快照；不补的话编辑老账单会塌成一行押金，
// 已按 deposit:1/2 分摊的收款流水也会变成孤立项目键。
func backfillBillDepositSnapshots(db *gorm.DB) error {
	var bills []Bill
	if err := db.Where("deposit_fee > ? AND (deposit_items IS NULL OR deposit_items = '' OR deposit_items = '[]')", 0).Find(&bills).Error; err != nil {
		return err
	}
	for i := range bills {
		b := &bills[i]
		var items []BillItem
		if err := db.Where("bill_id = ? AND fee_key LIKE ?", b.ID, "deposit:%").Order("id ASC").Find(&items).Error; err != nil {
			return err
		}
		if len(items) == 0 {
			continue // 老单行押金不需要快照，继续走单行回退
		}
		snap := make([]DepositItem, 0, len(items))
		var sum float64
		for _, it := range items {
			name := strings.TrimSpace(it.Name)
			if name == "" {
				name = "押金"
			}
			snap = append(snap, DepositItem{Name: name, Amount: round2(it.Amount)})
			sum = round2(sum + it.Amount)
		}
		if diff := sum - b.DepositFee; diff > feeTolerance || diff < -feeTolerance {
			continue // 明细与合计不一致时不猜，保留单行回退
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			return err
		}
		if err := db.Model(&Bill{}).Where("id = ?", b.ID).Update("deposit_items", string(raw)).Error; err != nil {
			return err
		}
	}
	return nil
}

// refreshBuiltInBillItemDetails 只刷新内置六项的“计费说明”，不改金额与项目键。
// 老锚点账单可能仍存着“单月/自然月”或“读数×单价”的旧说明；金额是历史事实，
// 但展示口径应跟当前 coverage_start/end 与账单金额模式一致。
func refreshBuiltInBillItemDetails(db *gorm.DB) error {
	var bills []Bill
	if err := db.Find(&bills).Error; err != nil {
		return err
	}
	builtin := []string{feeKeyRent, feeKeyWater, feeKeyElec, feeKeyGas, feeKeySanitation, feeKeyManagement}
	for i := range bills {
		b := &bills[i]
		for _, item := range billBuiltInItems(db, *b) {
			if !containsString(builtin, item.FeeKey) {
				continue
			}
			if err := db.Model(&BillItem{}).
				Where("bill_id = ? AND fee_key = ?", b.ID, item.FeeKey).
				Update("detail", item.Detail).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
