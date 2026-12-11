package rental

import (
	"strconv"
	"strings"

	"smallgo/server/database"
	"smallgo/server/logger"

	"gorm.io/gorm"
)

type roomBillStats struct {
	count      int64
	lastPeriod string
}

type roomViewBatch struct {
	tenantsByRoom    map[uint][]Tenant
	billStatsByRoom  map[uint]roomBillStats
	defaultsByLedger map[uint]roomBillingDefaults
}

func buildRoomViews(db *gorm.DB, rooms []Room) []roomView {
	if len(rooms) == 0 {
		return []roomView{}
	}
	batch := loadRoomViewBatch(db, rooms)
	views := make([]roomView, 0, len(rooms))
	for _, room := range rooms {
		tenants := batch.tenantsByRoom[room.ID]
		view := roomView{Room: room, CurrentTenants: make([]tenantBrief, 0, len(tenants))}
		for i, tenant := range tenants {
			if i >= 50 {
				break
			}
			view.CurrentTenants = append(view.CurrentTenants, tenantBrief{ID: tenant.ID, Name: tenant.Name, Phone: tenant.Phone})
		}
		billingTenants := tenants
		if len(billingTenants) > 20 {
			billingTenants = billingTenants[:20]
		}
		defaults := batch.defaultsByLedger[room.LedgerID]
		cfg := effectiveRoomBillingForTenantsWithDefaults(&room, billingTenants, defaults)
		view.Billing = billingView{
			WaterMode:       cfg.WaterMode,
			WaterAmount:     cfg.WaterAmount,
			WaterMeterPrice: waterAmountForModeForTenantsWithDefaults(&room, waterModeMeter, billingTenants, defaults),
			WaterMonthlyFee: waterAmountForModeForTenantsWithDefaults(&room, waterModeMonthly, billingTenants, defaults),
			PayCycle:        cfg.PayCycle,
			CycleBilling:    cfg.CycleBilling,
			PayDay:          cfg.PayDay,
			RemindDays:      cfg.RemindDays,
			ExcludedFees:    effectiveRoomExcludedFeesForTenants(billingTenants),
		}
		stats := batch.billStatsByRoom[room.ID]
		view.HasBills = stats.count > 0
		view.LastBillPeriod = stats.lastPeriod
		views = append(views, view)
	}
	return views
}

func loadRoomViewBatch(db *gorm.DB, rooms []Room) roomViewBatch {
	batch := roomViewBatch{
		tenantsByRoom:    map[uint][]Tenant{},
		billStatsByRoom:  map[uint]roomBillStats{},
		defaultsByLedger: map[uint]roomBillingDefaults{},
	}
	roomIDs := make([]uint, 0, len(rooms))
	roomLedgers := make(map[uint]uint, len(rooms))
	ledgerSet := map[uint]bool{}
	for _, room := range rooms {
		roomIDs = append(roomIDs, room.ID)
		roomLedgers[room.ID] = room.LedgerID
		ledgerSet[room.LedgerID] = true
	}
	ledgerIDs := make([]uint, 0, len(ledgerSet))
	for ledgerID := range ledgerSet {
		ledgerIDs = append(ledgerIDs, ledgerID)
	}
	batch.loadTenants(db, roomIDs, roomLedgers, ledgerIDs)
	batch.loadBillStats(db, roomIDs)
	batch.loadBillingDefaults(db, ledgerIDs)
	return batch
}

func (b *roomViewBatch) loadTenants(db *gorm.DB, roomIDs []uint, roomLedgers map[uint]uint, ledgerIDs []uint) {
	if len(roomIDs) == 0 {
		return
	}
	type tenantRow struct {
		Tenant
		RN int `gorm:"column:rn"`
	}
	rows := make([]tenantRow, 0)
	partition := "t.room_id"
	args := []interface{}{true, roomIDs}
	hasLedgerColumn := ledgerColumnReady(db, "tenants")
	if hasLedgerColumn {
		partition += ", t.org_id"
		args = append(args, ledgerIDs)
	}
	query := `SELECT * FROM (SELECT t.*, ROW_NUMBER() OVER (PARTITION BY ` + partition + ` ORDER BY t.id ASC) AS rn FROM tenants t WHERE t.active = ? AND t.room_id IN ?`
	if hasLedgerColumn {
		query += " AND t.org_id IN ?"
	}
	query += ") WHERE rn <= 50 ORDER BY room_id ASC, id ASC"
	if err := db.Raw(query, args...).Scan(&rows).Error; err != nil {
		logger.Error("rental: 批量查询房源在租租户失败: %v", err)
		return
	}
	for _, row := range rows {
		if ledgerID, ok := roomLedgers[row.RoomID]; ok && row.Tenant.LedgerID == ledgerID {
			b.tenantsByRoom[row.RoomID] = append(b.tenantsByRoom[row.RoomID], row.Tenant)
		}
	}
}

func (b *roomViewBatch) loadBillStats(db *gorm.DB, roomIDs []uint) {
	if len(roomIDs) == 0 {
		return
	}
	type billStatRow struct {
		RoomID     uint
		BillCount  int64
		LastPeriod string
	}
	rows := make([]billStatRow, 0)
	if err := db.Model(&Bill{}).
		Select("room_id, COUNT(*) AS bill_count, MAX(period) AS last_period").
		Where("room_id IN ?", roomIDs).Group("room_id").Scan(&rows).Error; err != nil {
		logger.Error("rental: 批量查询房源账单统计失败: %v", err)
		return
	}
	for _, row := range rows {
		b.billStatsByRoom[row.RoomID] = roomBillStats{count: row.BillCount, lastPeriod: row.LastPeriod}
	}
}

func (b *roomViewBatch) loadBillingDefaults(db *gorm.DB, ledgerIDs []uint) {
	if len(ledgerIDs) == 0 {
		return
	}
	for _, ledgerID := range ledgerIDs {
		b.defaultsByLedger[ledgerID] = defaultRoomBillingDefaults()
	}
	keys := []string{"rental_water_mode", "rental_water_price", "rental_water_monthly_fee", "rental_pay_cycle", "rental_pay_day", "rental_remind_days"}
	overrideIDs := make([]uint, 0, len(ledgerIDs))
	ledgerByOverrideID := make(map[uint]uint, len(ledgerIDs))
	for _, ledgerID := range ledgerIDs {
		overrideID := ledgerConfigUserID(ledgerID)
		overrideIDs = append(overrideIDs, overrideID)
		ledgerByOverrideID[overrideID] = ledgerID
	}
	var rows []database.SystemConfig
	if err := db.Model(&database.SystemConfig{}).
		Select("user_id", "key", "value").
		Where("`key` IN ? AND (user_id = ? OR user_id IN ?)", keys, uint(0), overrideIDs).
		Find(&rows).Error; err != nil {
		logger.Error("rental: 批量查询房源计费默认值失败: %v", err)
		return
	}
	systemValues := map[string]string{}
	overrideValues := map[uint]map[string]string{}
	for _, row := range rows {
		if row.UserID == 0 {
			systemValues[row.Key] = row.Value
			continue
		}
		if ledgerID, ok := ledgerByOverrideID[row.UserID]; ok {
			if overrideValues[ledgerID] == nil {
				overrideValues[ledgerID] = map[string]string{}
			}
			overrideValues[ledgerID][row.Key] = row.Value
		}
	}
	for _, ledgerID := range ledgerIDs {
		b.defaultsByLedger[ledgerID] = resolveRoomBillingDefaults(systemValues, overrideValues[ledgerID])
	}
}

func defaultRoomBillingDefaults() roomBillingDefaults {
	return roomBillingDefaults{
		waterMode:       waterModeMeter,
		waterPrice:      5.0,
		waterMonthlyFee: 0,
		payCycle:        payCycleMonthly,
		payDay:          0,
		remindDays:      defaultRemindDays,
	}
}

func resolveRoomBillingDefaults(system, override map[string]string) roomBillingDefaults {
	getString := func(key, def string) string {
		if value, ok := override[key]; ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
		if value, ok := system[key]; ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
		return def
	}
	getInt := func(key string, def int) int {
		if value, ok := override[key]; ok {
			if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
				return parsed
			}
		}
		if value, ok := system[key]; ok {
			if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
				return parsed
			}
		}
		return def
	}
	getFloat := func(key string, def float64) float64 {
		if value, ok := override[key]; ok {
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && parsed >= 0 {
				return parsed
			}
		}
		if value, ok := system[key]; ok {
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && parsed >= 0 {
				return parsed
			}
		}
		return def
	}
	return roomBillingDefaults{
		waterMode:       normalizeWaterMode(getString("rental_water_mode", waterModeMeter)),
		waterPrice:      getFloat("rental_water_price", 5.0),
		waterMonthlyFee: getFloat("rental_water_monthly_fee", 0),
		payCycle:        normalizePayCycle(getString("rental_pay_cycle", payCycleMonthly)),
		payDay:          clampPayDay(getInt("rental_pay_day", 0)),
		remindDays:      clampRemindDays(getInt("rental_remind_days", defaultRemindDays)),
	}
}
