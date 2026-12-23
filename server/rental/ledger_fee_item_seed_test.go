package rental

import (
	"net/http"
	"path/filepath"
	"testing"

	"smallgo/server/database"
)

// 0.15.1 回归：0.3.3 的全局 fee_items.key 唯一索引在全新安装时被 0.5.1
// 的提前返回漏掉，导致首个台账 seed 用完全部内置 key 后，新台账 seed 六项
// 时撞唯一约束（旧代码吞掉错误）；偏好设置收费项目只剩「新增项目」。
func TestLegacyFeeItemUniqueIndexBlocksSecondLedgerSeedAfterRepair(t *testing.T) {
	env := setupEnv(t)
	if err := env.db.Exec("CREATE UNIQUE INDEX idx_rental_fee_item_key ON fee_items(`key`)").Error; err != nil {
		t.Fatalf("模拟旧全局唯一索引失败: %v", err)
	}
	if err := ensureFeeItems(env.db, env.personalLedger); err != nil {
		t.Fatalf("个人台账内置收费项目 seed 失败: %v", err)
	}

	w := env.do(http.MethodPost, "/api/rental/ledgers", map[string]interface{}{"name": "新台账收费项回归"})
	if w.Code != http.StatusOK {
		t.Fatalf("新建共同台账: %d %s", w.Code, w.Body.String())
	}
	ledgerID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	// 旧全局唯一索引还在时，第二个台账 seed 会失败（这就是用户遇到的空列表）。
	if err := ensureFeeItems(env.db, ledgerID); err == nil {
		t.Fatal("前置条件不成立：旧全局唯一索引应当让第二台账 seed 失败")
	}

	if err := rebuildLedgerUniqueIndexes(env.db); err != nil {
		t.Fatalf("0.15.1 台账唯一索引修复失败: %v", err)
	}
	if err := rebuildLedgerUniqueIndexes(env.db); err != nil {
		t.Fatalf("0.15.1 台账唯一索引修复必须可重入: %v", err)
	}

	var oldIdx, newIdx int64
	env.db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", "idx_rental_fee_item_key").Scan(&oldIdx)
	env.db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", "idx_rental_fee_item_ledger_key").Scan(&newIdx)
	if oldIdx != 0 || newIdx != 1 {
		t.Fatalf("索引修复结果 old=%d new=%d，want old=0 new=1", oldIdx, newIdx)
	}

	w = env.do(http.MethodGet, "/api/rental/fee-items?ledger_id="+itoa(ledgerID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("新台账收费项目列表: %d %s", w.Code, w.Body.String())
	}
	items, ok := field(t, decodeBody(t, w), "data").([]interface{})
	if !ok || len(items) != 6 {
		t.Fatalf("新台账收费项目应自动补齐内置 6 项，得到 %v", field(t, decodeBody(t, w), "data"))
	}
	var count int64
	env.db.Model(&FeeItem{}).Where("org_id = ?", ledgerID).Count(&count)
	if count != 6 {
		t.Fatalf("新台账 fee_items 行数 = %d，want 6", count)
	}
	var personalCount int64
	env.db.Model(&FeeItem{}).Where("org_id = ?", env.personalLedger).Count(&personalCount)
	if personalCount != 6 {
		t.Fatalf("旧台账收费项目不能被迁移改动，got %d want 6", personalCount)
	}
}

// 0.15.1 回归：全新安装按真实启动顺序 AutoMigrate → RunUpgrades 后，
// 旧全局唯一索引必须被清理，按台账唯一索引必须存在（否则新建台账首次打开
// 偏好设置会 seed 失败、收费项目空白）。
func TestFreshInstallAfterUpgradesHasLedgerScopedFeeItemIndex(t *testing.T) {
	db, err := database.InitDB(filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	if err := database.AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	if err := database.RunUpgrades(db, "0.15.1", database.Upgrades); err != nil {
		t.Fatalf("RunUpgrades 0.15.1: %v", err)
	}
	var oldIdx, newIdx int64
	db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", "idx_rental_fee_item_key").Scan(&oldIdx)
	db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", "idx_rental_fee_item_ledger_key").Scan(&newIdx)
	if oldIdx != 0 || newIdx != 1 {
		t.Fatalf("全新安装升级后索引 old=%d new=%d，want old=0 new=1", oldIdx, newIdx)
	}
}
