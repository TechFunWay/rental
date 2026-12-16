package rental

// custom_meters.go — 自定义表种读数 + 共用表按人头分摊（GitHub issue #10，2026-12-03）。
//
// 粉丝原话：「在偏好设置里的收费项目增加了热水器电费（因为热水器为另外电表），
// 希望在抄表记录中能增加这个读数。而且这个热水器电表和水表是两个租户公用的，
// 希望能增加共用表（费用）的功能，这个表可以关联多个房间，然后根据各个房间
// 租住的人数按人头来分摊费用。」
//
// 设计取舍：
//  1. 自定义表是独立模型，不是往 MeterRecord 加列。内置水/电/燃气是「一房一表
//     一读数」，而自定义表可以是「多房共用一表」，语义不同，塞进同一张表会让
//     唯一键 (room_id, period) 与所有既有查询都得加例外分支。
//  2. 共用表按人头分摊：一张表关联多个房间，每期录一次读数/金额，按各房
//     「在租人数」占比分摊。没有在租租户的房不参与分摊（空置房不该替别人交钱）；
//     按房间均分时也只在该表关联的**在租房间**之间均分，空置房同样不参与。
//  3. 分摊快照：某表某账期首次计算时把各房 share 固定下来，之后建房只读快照，
//     不随租户人数变化漂移，避免同一账期重复计算导致超收。
//  4. 金额优先，与 issue #8 同口径：可以填读数按单价算，也可以直接填本期金额。

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

// CustomMeter 自定义表（issue #10）：如「热水器电表」「公共水表」。
//
// RoomIDs 为空表示「一房一表」（表挂在 RoomID 上）；非空表示共用表，
// 按 RoomIDs 里各房在租人数分摊。两种形态共用一张表模型，避免两套逻辑。
type CustomMeter struct {
	ID       uint   `gorm:"primarykey" json:"id"`
	UserID   uint   `gorm:"index" json:"-"`
	LedgerID uint   `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"`
	Name     string `gorm:"not null" json:"name"` // 表名，如「热水器电表」
	Unit     string `json:"unit"`                 // 计量单位：度/吨/方
	// FeeKey 关联的收费项目 key（可选，业务对账标识）。账单明细始终使用按表 ID
	// 生成的稳定唯一 key，避免与内置项目、自定义收费项目或另一张表撞键。
	FeeKey string `gorm:"index" json:"fee_key"`
	// Price 单价（元/单位）。0 = 不按单价，只按填写的金额计（官方账单场景）。
	Price float64 `gorm:"default:0" json:"price"`
	// RoomID 一房一表时的归属房间；共用表时为 0。
	RoomID uint `gorm:"index;default:0" json:"room_id"`
	// RoomIDs 共用表关联的房间（JSON）。非空即为共用表，按人头分摊。
	RoomIDs []uint `gorm:"serializer:json" json:"room_ids"`
	// SplitByHead 共用表是否按人头分摊（true，默认）还是按房间均分（false）。
	SplitByHead bool `gorm:"default:true" json:"split_by_head"`
	Enabled     bool `gorm:"default:true" json:"enabled"`
	Sort        int  `gorm:"default:0" json:"sort"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CustomMeterReading 自定义表某期读数。
//
// Amount > 0 时按金额计（issue #8 同口径），读数只作备注；
// 否则按 (Now - Last) × Price 计。Last 在首次录入时取表底数。
type CustomMeterReading struct {
	ID       uint    `gorm:"primarykey" json:"id"`
	UserID   uint    `gorm:"index" json:"-"`
	LedgerID uint    `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"`
	MeterID  uint    `gorm:"index;not null;uniqueIndex:idx_custom_meter_period" json:"meter_id"`
	Period   string  `gorm:"not null;index;uniqueIndex:idx_custom_meter_period" json:"period"` // YYYY-MM
	Last     float64 `gorm:"default:0" json:"last"`                                            // 上期读数
	Now      float64 `gorm:"default:0" json:"now"`                                             // 本期读数
	Amount   float64 `gorm:"default:0" json:"amount"`                                          // 本期金额（>0 时优先）
	ReadAt   string  `gorm:"size:10" json:"read_at"`
	Note     string  `json:"note"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CustomMeterAllocation 自定义表某账期的分摊快照表头。
//
// 关键约束：(meter_id, period) 唯一。首次计算时写入 TotalAmount、参与房间与分摊方式，
// 之后该账期的分摊不再随当前租户人数或表关联房间变化而重算。这样 A/B 两房同一账期
// 分别建房时，不会因为两边读到的人数不同而各算一套，导致分摊之和超过总额。
type CustomMeterAllocation struct {
	ID          uint    `gorm:"primarykey" json:"id"`
	UserID      uint    `gorm:"index" json:"-"`
	LedgerID    uint    `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"`
	MeterID     uint    `gorm:"index;not null;uniqueIndex:idx_custom_meter_allocation_period" json:"meter_id"`
	Period      string  `gorm:"not null;index;uniqueIndex:idx_custom_meter_allocation_period" json:"period"`
	TotalAmount float64 `gorm:"default:0" json:"total_amount"`
	// 表元数据也随快照固定：停用/改名/删除表后，同账期未开票房间仍要按原名称与口径出项。
	Name   string `json:"name"`
	Unit   string `json:"unit"`
	FeeKey string `json:"fee_key"`
	// UnallocatedAmount 没有任何在租房间参与分摊时，由房东承担的金额。
	UnallocatedAmount float64 `gorm:"default:0" json:"unallocated_amount"`
	SplitByHead       bool    `gorm:"default:true" json:"split_by_head"`
	// Price 首次分摊时的单价快照（issue #19：账单明细要显示单价，之后改价不影响旧账单）。
	Price float64 `gorm:"default:0" json:"price"`
	// TotalHeads 首次分摊时参与分摊的在租人数合计（按人头分摊时用于「2/3 人」）。
	// 旧快照没有这个字段，值为 0 时不显示人数，不追溯回填。
	TotalHeads int `gorm:"default:0" json:"total_heads"`
	// RoomIDs 是首次计算时的参与房间快照（一房一表也写一行），用于审计与空置房语义说明。
	RoomIDs   []uint    `gorm:"serializer:json" json:"room_ids"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CustomMeterShare 自定义表某账期给某房的固定分摊金额。
//
// (meter_id, period, room_id) 唯一；只有参与分摊的房间才有行。快照存在但某房没有行，
// 表示该房在首次计算时是空置房（或不在表关联房间列表里），该账期不应再补摊。
type CustomMeterShare struct {
	ID       uint    `gorm:"primarykey" json:"id"`
	UserID   uint    `gorm:"index" json:"-"`
	LedgerID uint    `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"`
	MeterID  uint    `gorm:"index;not null;uniqueIndex:idx_custom_meter_share_room_period" json:"meter_id"`
	Period   string  `gorm:"not null;index;uniqueIndex:idx_custom_meter_share_room_period" json:"period"`
	RoomID   uint    `gorm:"not null;uniqueIndex:idx_custom_meter_share_room_period" json:"room_id"`
	Amount   float64 `gorm:"default:0" json:"amount"`
	// Heads 该房在首次分摊时计入的人数（按人头分摊时用于「本房 2/3 人」展示）。
	Heads     int       `gorm:"default:0" json:"heads"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TableName 固定表名，避免 GORM 复数化差异。
func (CustomMeter) TableName() string           { return "rental_custom_meters" }
func (CustomMeterReading) TableName() string    { return "rental_custom_meter_readings" }
func (CustomMeterAllocation) TableName() string { return "rental_custom_meter_allocations" }
func (CustomMeterShare) TableName() string      { return "rental_custom_meter_shares" }

// usage 本期用量：倒挂（换表）按 0，与内置表同口径。
func (r CustomMeterReading) usage() float64 {
	if r.Now < r.Last {
		return 0
	}
	return r.Now - r.Last
}

// readingAmount 该期金额：填了金额就用金额，否则按用量 × 单价。
func (r CustomMeterReading) readingAmount(price float64) float64 {
	if r.Amount > 0 {
		return round2(r.Amount)
	}
	return round2(r.usage() * price)
}

// isShared 是否共用表。
func (m CustomMeter) isShared() bool {
	return len(m.RoomIDs) > 0
}

// normalizeCustomMeter 清洗自定义表：名称必填、房间去重、共用表清空 RoomID。
func normalizeCustomMeter(m *CustomMeter) {
	m.Name = strings.TrimSpace(m.Name)
	m.Unit = strings.TrimSpace(m.Unit)
	if m.Unit == "" {
		m.Unit = "度"
	}
	m.Price = nonNegative(m.Price)
	// 房间去重（共用表关联多房时前端可能重复传）。
	seen := map[uint]bool{}
	out := make([]uint, 0, len(m.RoomIDs))
	for _, id := range m.RoomIDs {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	m.RoomIDs = out
	if len(out) > 0 {
		m.RoomID = 0 // 共用表不挂单一房间
	}
}

// splitAmounts 把共用表本期金额按房间分摊（issue #10）。
//
// 按人头：各房「在租租户数」占比；按房间：等分。
// 没有在租租户的房间不参与分摊——空置房不该替在住的租客交水电费；
// 按房间均分（SplitByHead=false）也同样先过滤空置房，再在剩余房间间均分。
// 若所有房间都空置，返回空（这笔钱没有分摊对象，房东自己承担）。
func splitAmounts(db *gorm.DB, meter CustomMeter, total float64) map[uint]float64 {
	if total <= 0 || len(meter.RoomIDs) == 0 {
		return map[uint]float64{}
	}
	weights := make(map[uint]float64, len(meter.RoomIDs))
	var sum float64
	for _, roomID := range meter.RoomIDs {
		// 两种分摊方式都以「该房有在租租户」为参与前提。按房间均分指的是
		// 在参与房间之间均分，而不是把空置房也算一份。
		heads := roomHeadCount(db, meter.LedgerID, roomID)
		if heads <= 0 {
			continue
		}
		if meter.SplitByHead {
			weights[roomID] = float64(heads)
		} else {
			weights[roomID] = 1
		}
		sum += weights[roomID]
	}
	out := make(map[uint]float64, len(weights))
	if sum <= 0 {
		return out
	}
	// 逐房按比例算，最后一间吃尾差，保证分摊之和严格等于总额（不多收也不少收）。
	ids := make([]uint, 0, len(weights))
	for id := range weights {
		ids = append(ids, id)
	}
	// 固定顺序（按房间 id 升序），尾差归属稳定、可复现。
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			if ids[j] < ids[i] {
				ids[i], ids[j] = ids[j], ids[i]
			}
		}
	}
	var allocated float64
	for i, roomID := range ids {
		var amt float64
		if i == len(ids)-1 {
			amt = round2(total - allocated) // 尾差归最后一间
		} else {
			amt = round2(total * weights[roomID] / sum)
		}
		allocated = round2(allocated + amt)
		out[roomID] = amt
	}
	return out
}

// roomHeadCount 该房当前在住人数：在租租户本人 + 其仍在住的家庭成员。
// 「按人头分摊」不能只数租户档案，否则合租/带家属的房间会被少算。
func roomHeadCount(db *gorm.DB, ledgerID, roomID uint) int64 {
	var tenantIDs []uint
	if err := db.Model(&Tenant{}).
		Where("org_id = ? AND room_id = ? AND active = ?", ledgerID, roomID, true).
		Pluck("id", &tenantIDs).Error; err != nil || len(tenantIDs) == 0 {
		return 0
	}
	var members int64
	db.Model(&TenantMember{}).
		Where("org_id = ? AND tenant_id IN ? AND active = ?", ledgerID, tenantIDs, true).
		Count(&members)
	return int64(len(tenantIDs)) + members
}

// customMeterParticipants 该表首次计算时的参与房间快照。
func customMeterParticipants(m CustomMeter) []uint {
	if m.isShared() {
		return append([]uint(nil), m.RoomIDs...)
	}
	if m.RoomID > 0 {
		return []uint{m.RoomID}
	}
	return nil
}

// customMeterAllocationAmounts 首次计算各房分摊金额。一房一表全额归该房；共用表走 splitAmounts。
func customMeterAllocationAmounts(db *gorm.DB, m CustomMeter, total float64) map[uint]float64 {
	if total <= 0 {
		return map[uint]float64{}
	}
	if !m.isShared() {
		if m.RoomID > 0 {
			return map[uint]float64{m.RoomID: round2(total)}
		}
		return map[uint]float64{}
	}
	return splitAmounts(db, m, total)
}

// ensureCustomMeterAllocation 保证某表某账期的分摊快照存在。
//
// 幂等：已存在时只校验分摊之和，绝不覆盖。首次计算在一个事务里写表头 + 各房 share，
// 唯一索引 (meter_id, period) 是并发兜底。调用方应在**真正建房/落库**前调用；
// 预览账单不要调用本函数，保持预览不写库。
func ensureCustomMeterAllocation(db *gorm.DB, m CustomMeter, period string, total float64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var existing CustomMeterAllocation
		err := tx.Where("meter_id = ? AND period = ? AND org_id = ?", m.ID, period, m.LedgerID).First(&existing).Error
		if err == nil {
			return validateCustomMeterAllocation(tx, existing)
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		amounts := customMeterAllocationAmounts(tx, m, total)
		var allocated float64
		for _, amount := range amounts {
			allocated = round2(allocated + amount)
		}
		// issue #19：首次分摊时把参与人数一起固定下来，账单/单据上的「2/3 人」
		// 来自快照而不是展示时现查——之后租客增减不能改写旧账单的说明。
		heads := make(map[uint]int, len(amounts))
		totalHeads := 0
		for roomID := range amounts {
			heads[roomID] = int(roomHeadCount(tx, m.LedgerID, roomID))
			totalHeads += heads[roomID]
		}
		alloc := CustomMeterAllocation{
			UserID: m.UserID, LedgerID: m.LedgerID, MeterID: m.ID, Period: period,
			TotalAmount: round2(total), Name: m.Name, Unit: m.Unit, FeeKey: m.FeeKey, SplitByHead: m.SplitByHead,
			Price: m.Price, TotalHeads: totalHeads,
			UnallocatedAmount: round2(total - allocated),
			RoomIDs:           customMeterParticipants(m),
		}
		if err := tx.Create(&alloc).Error; err != nil {
			// 并发下可能另一个请求先建了表头；这里按唯一冲突重读，仍不覆盖。
			var raced CustomMeterAllocation
			if rerr := tx.Where("meter_id = ? AND period = ? AND org_id = ?", m.ID, period, m.LedgerID).First(&raced).Error; rerr == nil {
				return validateCustomMeterAllocation(tx, raced)
			}
			return err
		}

		ids := make([]uint, 0, len(amounts))
		for roomID := range amounts {
			ids = append(ids, roomID)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, roomID := range ids {
			share := CustomMeterShare{
				UserID: m.UserID, LedgerID: m.LedgerID, MeterID: m.ID,
				Period: period, RoomID: roomID, Amount: round2(amounts[roomID]),
				Heads: heads[roomID],
			}
			if err := tx.Create(&share).Error; err != nil {
				return err
			}
		}
		return validateCustomMeterAllocation(tx, alloc)
	})
}

// validateCustomMeterAllocation 校验「share 之和 + 房东承担额」必须严格等于表头总额。
func validateCustomMeterAllocation(db *gorm.DB, alloc CustomMeterAllocation) error {
	var sum float64
	if err := db.Model(&CustomMeterShare{}).
		Where("meter_id = ? AND period = ? AND org_id = ?", alloc.MeterID, alloc.Period, alloc.LedgerID).
		Select("COALESCE(SUM(amount), 0)").Scan(&sum).Error; err != nil {
		return err
	}
	if diff := round2(sum + alloc.UnallocatedAmount - alloc.TotalAmount); diff > feeTolerance || diff < -feeTolerance {
		return errors.New("自定义表分摊快照金额不一致")
	}
	return nil
}

// cleanupCustomMeterAllocationsWithoutBills 删除某账期最后一张自定义表账单后，
// 清掉已无账单支撑的分摊快照；这样删单改读数再重建不会读到旧份额。
func cleanupCustomMeterAllocationsWithoutBills(db *gorm.DB, ledgerID uint, period string) error {
	var allocs []CustomMeterAllocation
	if err := db.Where("org_id = ? AND period = ?", ledgerID, period).Find(&allocs).Error; err != nil {
		return err
	}
	for _, alloc := range allocs {
		keys := []string{customMeterBillKey(CustomMeter{ID: alloc.MeterID})}
		if alloc.FeeKey != "" {
			keys = append(keys, alloc.FeeKey)
		}
		var n int64
		if err := db.Table("bill_items").
			Joins("JOIN bills ON bills.id = bill_items.bill_id").
			Where("bills.org_id = ? AND bills.period = ? AND bill_items.fee_key IN ?", ledgerID, period, keys).
			Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if err := db.Where("meter_id = ? AND period = ? AND org_id = ?", alloc.MeterID, period, ledgerID).Delete(&CustomMeterShare{}).Error; err != nil {
			return err
		}
		if err := db.Where("id = ?", alloc.ID).Delete(&CustomMeterAllocation{}).Error; err != nil {
			return err
		}
	}
	return nil
}

// backfillLegacyCustomMeterAllocations 从旧账单明细回填分摊快照。
// 旧版本没有 allocation/share，但可能已有房间按旧口径开票；升级后必须锁住
// 这些账期，避免另一房用新人数口径补摊，导致同账期合计超过原费用。
func backfillLegacyCustomMeterAllocations(db *gorm.DB, m CustomMeter) error {
	key := customMeterBillKey(m)
	type row struct {
		Period string
		RoomID uint
		Amount float64
		Name   string
	}
	var rows []row
	q := db.Table("bill_items").
		Select("bills.period AS period, bills.room_id AS room_id, SUM(bill_items.amount) AS amount, MAX(bill_items.name) AS name").
		Joins("JOIN bills ON bills.id = bill_items.bill_id").
		Where("bills.org_id = ?", m.LedgerID)
	if strings.TrimSpace(m.FeeKey) != "" {
		q = q.Where("(bill_items.fee_key = ? OR bill_items.fee_key = ?)", m.FeeKey, key)
	} else {
		q = q.Where("bill_items.fee_key = ?", key)
	}
	if err := q.Group("bills.period, bills.room_id").Order("bills.period ASC, bills.room_id ASC").Scan(&rows).Error; err != nil {
		return err
	}
	byPeriod := map[string][]row{}
	for _, r := range rows {
		byPeriod[r.Period] = append(byPeriod[r.Period], r)
	}
	for period, shares := range byPeriod {
		var n int64
		if err := db.Model(&CustomMeterAllocation{}).Where("meter_id = ? AND period = ? AND org_id = ?", m.ID, period, m.LedgerID).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		roomIDs := make([]uint, 0, len(shares))
		var total float64
		for _, sh := range shares {
			roomIDs = append(roomIDs, sh.RoomID)
			total = round2(total + sh.Amount)
		}
		alloc := CustomMeterAllocation{
			UserID: m.UserID, LedgerID: m.LedgerID, MeterID: m.ID, Period: period,
			TotalAmount: total, Name: m.Name, Unit: m.Unit, FeeKey: m.FeeKey,
			SplitByHead: m.SplitByHead, RoomIDs: roomIDs,
		}
		if err := db.Create(&alloc).Error; err != nil {
			return err
		}
		for _, sh := range shares {
			if err := db.Create(&CustomMeterShare{
				UserID: m.UserID, LedgerID: m.LedgerID, MeterID: m.ID, Period: period,
				RoomID: sh.RoomID, Amount: round2(sh.Amount),
			}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// sanitizeCustomMeterHistory 清理历史自定义表的冲突 FeeKey，并重算旧读数链。
// v0.8.5 之前允许 FeeKey 与内置项目/收费项目/另一张表重复，可能造成新账单双计费；
// 旧读数补录也不会重算后续 Last。这里只在升级时做一次，历史账单金额不改。
func sanitizeCustomMeterHistory(db *gorm.DB) error {
	var meters []CustomMeter
	if err := db.Order("id ASC").Find(&meters).Error; err != nil {
		return err
	}
	seen := map[string]bool{}
	for i := range meters {
		m := &meters[i]
		if err := backfillLegacyCustomMeterAllocations(db, *m); err != nil {
			return err
		}
		key := strings.TrimSpace(m.FeeKey)
		clear := false
		if key != "" {
			combo := strconv.FormatUint(uint64(m.LedgerID), 10) + ":" + key
			if reservedCustomMeterFeeKeys[key] || seen[combo] {
				clear = true
			} else {
				var n int64
				if err := db.Model(&FeeItem{}).Where("org_id = ? AND `key` = ?", m.LedgerID, key).Count(&n).Error; err != nil {
					return err
				}
				clear = n > 0
			}
			if clear {
				if err := db.Model(&CustomMeter{}).Where("id = ?", m.ID).Update("fee_key", "").Error; err != nil {
					return err
				}
			} else {
				seen[combo] = true
			}
		}
		if err := recalculateCustomMeterReadingChain(db, m.ID, m.LedgerID); err != nil {
			return err
		}
	}
	return nil
}

// recalculateCustomMeterReadingChain 重算某表所有读数的 Last。
//
// 规则：按账期升序，第一期 Last=0，之后每期 Last=上一期 Now。补录更早账期、
// 修改或删除某期读数后都必须调用，否则后续用量会沿用旧上期读数算错。
func recalculateCustomMeterReadingChain(db *gorm.DB, meterID, ledgerID uint) error {
	var rows []CustomMeterReading
	if err := db.Where("meter_id = ? AND org_id = ?", meterID, ledgerID).
		Order("period ASC, id ASC").Find(&rows).Error; err != nil {
		return err
	}
	last := 0.0
	for i := range rows {
		if rows[i].Last != last {
			if err := db.Model(&CustomMeterReading{}).Where("id = ?", rows[i].ID).Update("last", last).Error; err != nil {
				return err
			}
		}
		last = rows[i].Now
	}
	return nil
}
