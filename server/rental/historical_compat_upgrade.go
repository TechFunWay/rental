package rental

// historical_compat_upgrade.go — v0.8.6 历史数据兼容迁移。
//
// 昨日功能复审发现：新字段/新表 AutoMigrate 只能“加列建表”，不能修复旧数据在
// 新口径下的展示与拆分。这里统一回填：
//   - 空 coverage_start/end：自然月与非锚点月保持原口径，整单周期单按周期回填；
//   - 旧押金拆行：回填 bills.deposit_items 快照，避免编辑老账单后塌成一行；
//   - 旧内置明细说明：按真实 coverage 与账单金额模式刷新，不改历史金额；
//   - 旧自定义表：清理冲突 FeeKey，重算读数 Last 链，避免升级后双计费/用量错。
import (
	"gorm.io/gorm"

	"smallgo/server/database"
)

func init() {
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.8.6",
		Name:    "历史账期、押金与自定义表兼容回填",
		Upgrade: func(db *gorm.DB) error {
			if err := backfillBillCoverage(db); err != nil {
				return err
			}
			if err := backfillBillDepositSnapshots(db); err != nil {
				return err
			}
			if err := refreshBuiltInBillItemDetails(db); err != nil {
				return err
			}
			return sanitizeCustomMeterHistory(db)
		},
	})
}
