package rental

import (
	"strings"

	"smallgo/server/database"

	"gorm.io/gorm"
)

func init() {
	// 0.9.14 再跑一次同一套幂等回填：0.9.13 已发布过的库可能已经按旧规则
	// 把账单挂错租户，单靠升级记录跳过 0.9.13 无法修正。
	for _, upgrade := range []database.Upgrade{
		{Version: "0.9.13", Name: "rental_tenant_billing_backfill", Upgrade: backfillBillTenantIDs},
		{Version: "0.9.14", Name: "rental_tenant_billing_backfill_recheck", Upgrade: backfillAndRecheckBillTenantIDs},
	} {
		database.Upgrades = append(database.Upgrades, upgrade)
	}
}

func backfillAndRecheckBillTenantIDs(db *gorm.DB) error {
	if err := backfillBillTenantIDs(db); err != nil {
		return err
	}
	return recheckBillTenantIDs(db)
}

// recheckBillTenantIDs 修正 0.9.13 可能写错的非零租户归属。只根据账单姓名/
// 实际居住区间重新匹配；匹配不唯一时保留原值，避免把歧义账单猜给另一个租户。
func recheckBillTenantIDs(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	ready, err := migrationSchemaReady(db,
		schemaProbe{table: "bills", column: "tenant_id"},
		schemaProbe{table: "tenants"},
	)
	if err != nil {
		return err
	}
	if !ready {
		return nil
	}
	tenantLedgerScoped, err := columnExistsChecked(db, "tenants", "org_id")
	if err != nil {
		return err
	}
	const batchSize = 500
	var lastID uint
	for {
		var bills []Bill
		if err := db.Model(&Bill{}).
			Select("id", "room_id", "org_id", "period", "coverage_start", "coverage_end", "tenant_name", "tenant_id").
			Where("tenant_id <> 0 AND id > ?", lastID).
			Order("id ASC").Limit(batchSize).Find(&bills).Error; err != nil {
			return err
		}
		if len(bills) == 0 {
			break
		}
		for _, bill := range bills {
			matched, err := matchBillTenantWithLedgerScope(db, bill, tenantLedgerScoped)
			if err != nil {
				return err
			}
			if matched == 0 || matched == bill.TenantID {
				continue
			}
			if err := db.Model(&Bill{}).
				Where("id = ? AND tenant_id = ?", bill.ID, bill.TenantID).
				UpdateColumn("tenant_id", matched).Error; err != nil {
				return err
			}
		}
		lastID = bills[len(bills)-1].ID
		if len(bills) < batchSize {
			break
		}
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS idx_rental_bill_tenant ON bills(tenant_id)").Error
}

// backfillBillTenantIDs 为历史账单补最可信的租户归属：先按账单姓名快照精确匹配，
// 再按实际居住区间兜底；同房多租户无法唯一归属时保留 0，避免猜错收据偏好。
func backfillBillTenantIDs(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	ready, err := migrationSchemaReady(db,
		schemaProbe{table: "bills", column: "tenant_id"},
		schemaProbe{table: "tenants"},
	)
	if err != nil {
		return err
	}
	if !ready {
		return nil
	}
	tenantLedgerScoped, err := columnExistsChecked(db, "tenants", "org_id")
	if err != nil {
		return err
	}
	const batchSize = 500
	var lastID uint
	for {
		// keyset 分批，避免历史大库一次把所有未归属账单读进内存。
		// COALESCE 同时覆盖 0 和 AutoMigrate 留下的 NULL。
		var bills []Bill
		if err := db.Model(&Bill{}).
			Select("id", "room_id", "org_id", "period", "coverage_start", "coverage_end", "tenant_name").
			Where("COALESCE(tenant_id, 0) = 0 AND id > ?", lastID).
			Order("id ASC").Limit(batchSize).Find(&bills).Error; err != nil {
			return err
		}
		if len(bills) == 0 {
			break
		}
		for _, bill := range bills {
			tenantID, err := matchBillTenantWithLedgerScope(db, bill, tenantLedgerScoped)
			if err != nil {
				return err
			}
			if tenantID == 0 {
				continue
			}
			if err := db.Model(&Bill{}).
				Where("id = ? AND COALESCE(tenant_id, 0) = 0", bill.ID).
				UpdateColumn("tenant_id", tenantID).Error; err != nil {
				return err
			}
		}
		lastID = bills[len(bills)-1].ID
		if len(bills) < batchSize {
			break
		}
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS idx_rental_bill_tenant ON bills(tenant_id)").Error
}

func matchBillTenant(db *gorm.DB, bill Bill) (uint, error) {
	return matchBillTenantWithLedgerScope(db, bill, ledgerColumnReady(db, "tenants"))
}

func matchBillTenantWithLedgerScope(db *gorm.DB, bill Bill, tenantLedgerScoped bool) (uint, error) {
	base := db.Where("room_id = ?", bill.RoomID)
	if tenantLedgerScoped {
		base = base.Where("org_id = ?", bill.LedgerID)
	}
	start, end := coverageStartOf(bill), coverageEndOf(bill)
	if name := strings.TrimSpace(bill.TenantName); name != "" {
		var exact []Tenant
		if err := base.Where("name = ?", name).Find(&exact).Error; err != nil {
			return 0, err
		}
		if id, count := overlappingTenantMatch(exact, start, end); count == 1 {
			return id, nil
		} else if count > 1 {
			// 同名同房但租期仍重叠，证据不足，不能落到其中任意一人。
			return 0, nil
		}
	}
	var candidates []Tenant
	if err := base.Find(&candidates).Error; err != nil {
		return 0, err
	}
	if id, count := overlappingTenantMatch(candidates, start, end); count == 1 {
		return id, nil
	}
	return 0, nil
}

func overlappingTenantMatch(tenants []Tenant, start, end string) (uint, int) {
	var matchedID uint
	count := 0
	for i := range tenants {
		if !tenantOverlaps(&tenants[i], start, end) {
			continue
		}
		matchedID = tenants[i].ID
		count++
		if count > 1 {
			return 0, count
		}
	}
	return matchedID, count
}
