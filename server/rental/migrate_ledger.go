// migrate_ledger.go — 台账模型相关的一次性数据迁移。
//
// 迁移按时代分段：
//
//	0.5.1  rental_ledger_data_isolation
//	       把 v0.5.0 的「全员共享 + 全局按人授权」搬进「0 号公共台账 + 成员权限」。
//	       只对 pre-0.6 老库有意义（判据：rental_accesses 表存在）。
//	0.5.2  rental_personal_ledgers
//	       把「台账」模型换成「个人台账 + 共同台账」：老台账补 kind/owner，
//	       成员行补 role/status，并给每个账号建一个自己的个人台账。
//	       存量数据**一行不动**（业务表归属列保持原值），老用户仍看得到原台账。
//	0.9.8  rental_financial_child_ledger_backfill
//	       把账单明细、退租结算单/明细、自定义订单来源与收款幂等键的归属回填到父表台账，
//	       修复历史房源迁移可能留下的跨台账孤儿，并补齐复合索引。
//	0.9.9  rental_room_move_child_ledger_backfill
//	       补齐房源迁移遗漏的物品/照片/续租/变更申请/自定义表等子表，
//	       统一按父表子查询回填，并恢复未完成的文件迁移日志。
//	0.9.13 rental_tenant_billing_backfill
//	       为历史账单补最可信的租户归属，供租户级收据偏好使用；歧义保持 0。
//	0.9.31 rental_payment_request_ledger_backfill
//	       为普通/自定义订单收款幂等键补齐台账归属与复合索引。
//
// 物理表名与归属列名沿用 0.5.1 的 orgs / user_orgs / org_id（见
// Ledger.TableName 的说明）：升级阶梯跑在 AutoMigrate 之后，改物理名会让
// 老库先被建出空的新表新列、再叠一次重命名，容易在唯一索引上撞车。
package rental

import (
	"fmt"
	"time"

	"smallgo/server/database"

	"gorm.io/gorm"
)

// ledgerScopedTables 是带归属列（物理名 org_id）的业务表。
var ledgerScopedTables = []string{
	"rooms", "tenants", "tenant_members", "contracts", "tenant_attachments", "tenant_fee_items",
	"tenant_applications", "room_applications", "tenant_change_requests",
	"meter_records", "meter_photos", "room_photos", "room_items", "room_item_photos",
	"bills", "bill_items", "payments", "payment_vouchers", "bill_payment_requests", "fee_items", "lease_renewals",
	"checkout_settlements", "checkout_settlement_items", "custom_order_sources", "custom_order_payment_requests",
	"rental_custom_meters", "rental_custom_meter_readings",
	"rental_custom_meter_allocations", "rental_custom_meter_shares",
}

// oldGlobalIndexes 是 v0.3.3 建立的**全局**唯一索引，0.5.1 要换成按台账版本。
var oldGlobalIndexes = []string{
	"idx_rental_room_location",
	"idx_rental_bill_room_period",
	"idx_meter_record_room_period",
	"idx_rental_fee_item_key",
}

// legacyOrgIndexes 是 0.5.1 用物理名建的按台账唯一索引（名字里带 org），
// 0.5.2 换成语义名（idx_*_ledger_*，与模型标签一致）后把它们删掉。
var legacyOrgIndexes = []string{
	"idx_rental_room_org_location",
	"idx_rental_bill_org_period",
	"idx_meter_record_org_period",
	"idx_rental_fee_item_org_key",
}

// ledgerIndexes 是按台账维度的唯一索引：同一台账内仍然唯一，
// 不同台账之间互不干扰（两个房东都可以有 A区/101）。索引名与模型标签一致。
var ledgerIndexes = []string{
	"CREATE UNIQUE INDEX IF NOT EXISTS idx_rental_room_ledger_location ON rooms(org_id, community, building, unit, room_no)",
	"CREATE UNIQUE INDEX IF NOT EXISTS idx_rental_bill_ledger_period ON bills(org_id, room_id, period)",
	"CREATE UNIQUE INDEX IF NOT EXISTS idx_meter_record_ledger_period ON meter_records(org_id, room_id, period)",
	"CREATE UNIQUE INDEX IF NOT EXISTS idx_rental_fee_item_ledger_key ON fee_items(org_id, `key`)",
	// 非唯一索引：空置分析（vacancy.go）按房间批量取租户时走它，
	// 避免 (org_id, room_id) 两个单列索引各扫一遍再回表。
	"CREATE INDEX IF NOT EXISTS idx_rental_tenant_ledger_room ON tenants(org_id, room_id)",
}

// financialChildLedgerIndexes 是业务子表按台账 + 父表 ID 查询所需的复合索引。
// 模型上的单列索引负责父表 ID 查询；这里再补一列 org_id，避免台账内查询回表扫全表。
var financialChildLedgerIndexes = []string{
	"CREATE INDEX IF NOT EXISTS idx_rental_bill_item_ledger_bill ON bill_items(org_id, bill_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_payment_ledger_bill ON payments(org_id, bill_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_bill_payment_request_ledger_bill ON bill_payment_requests(org_id, bill_id)",
	"CREATE INDEX IF NOT EXISTS idx_checkout_settlements_ledger_tenant ON checkout_settlements(org_id, tenant_id)",
	"CREATE INDEX IF NOT EXISTS idx_checkout_settlements_ledger_room ON checkout_settlements(org_id, room_id)",
	"CREATE INDEX IF NOT EXISTS idx_checkout_settlement_items_ledger_settlement ON checkout_settlement_items(org_id, settlement_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_custom_order_source_ledger_order ON custom_order_sources(org_id, custom_order_bill_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_custom_order_source_ledger_source ON custom_order_sources(org_id, source_bill_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_custom_order_payment_request_ledger_bill ON custom_order_payment_requests(org_id, bill_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_tenant_member_ledger_tenant ON tenant_members(org_id, tenant_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_tenant_change_ledger_tenant ON tenant_change_requests(org_id, tenant_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_contract_ledger_tenant ON contracts(org_id, tenant_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_attachment_ledger_tenant ON tenant_attachments(org_id, tenant_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_tenant_application_ledger_room ON tenant_applications(org_id, room_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_room_application_ledger_room ON room_applications(org_id, room_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_meter_photo_ledger_room ON meter_photos(org_id, room_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_room_photo_ledger_room ON room_photos(org_id, room_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_room_item_ledger_room ON room_items(org_id, room_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_room_item_photo_ledger_item ON room_item_photos(org_id, room_item_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_lease_renewal_ledger_room ON lease_renewals(org_id, room_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_lease_renewal_ledger_tenant ON lease_renewals(org_id, tenant_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_custom_meter_ledger_room ON rental_custom_meters(org_id, room_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_custom_meter_reading_ledger_meter ON rental_custom_meter_readings(org_id, meter_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_custom_meter_allocation_ledger_meter ON rental_custom_meter_allocations(org_id, meter_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_custom_meter_share_ledger_meter ON rental_custom_meter_shares(org_id, meter_id)",
	"CREATE INDEX IF NOT EXISTS idx_rental_custom_meter_share_ledger_room ON rental_custom_meter_shares(org_id, room_id)",
}

func init() {
	// 0.5.1 的老库迁移也要拿到新索引；全新库则由 0.9.8 迁移补齐。
	ledgerIndexes = append(ledgerIndexes, financialChildLedgerIndexes...)
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.9.8",
		Name:    "rental_financial_child_ledger_backfill",
		NoTx:    true,
		Upgrade: backfillFinancialChildLedgers,
	})
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.9.9",
		Name:    "rental_room_move_child_ledger_backfill",
		NoTx:    true,
		Upgrade: backfillRoomMoveChildLedgers,
	})
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.9.31",
		Name:    "rental_payment_request_ledger_backfill",
		NoTx:    true,
		Upgrade: backfillFinancialChildLedgers,
	})
	// 0.15.1：全新安装没有用户，0.5.1 的 migrateOrgEraSchema 会在
	// legacyTenantDataExists=false 时提前返回，跳过「删旧全局唯一索引 +
	// 建按台账唯一索引」。0.3.3 建的 idx_rental_fee_item_key 于是残留：
	// 第一个台账 seed 走完后，新台账再 seed 六个内置项目就撞全局唯一键
	// （错误当时被吞掉），偏好设置的收费项目列表变成空的。
	// 这里对所有库幂等补跑一次，已有按台账索引的库不受影响。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.15.1",
		Name:    "rental_ledger_unique_indexes_repair",
		NoTx:    true,
		Upgrade: rebuildLedgerUniqueIndexes,
	})
}

// ---------------------------------------------------------------------------
// 0.5.1：全员共享 → 0 号公共台账
// ---------------------------------------------------------------------------

// legacyTenantDataExists 判断这是不是一个「已经有人用过的老库」。
//
// 0.5.1 迁移只对老库有意义：全新安装启动时还没有任何账号（注册发生在
// 服务可用之后），此时跑它只会在库里留下一张空的「公共台账」。
func legacyTenantDataExists(db *gorm.DB) (bool, error) {
	var users int64
	usersExists, err := tableExistsChecked(db, "users")
	if err != nil {
		return false, err
	}
	if usersExists {
		if err := db.Table("users").Count(&users).Error; err != nil {
			return false, err
		}
	}
	accessExists, err := tableExistsChecked(db, "rental_accesses")
	if err != nil {
		return false, err
	}
	return users > 0 || accessExists, nil
}

// migrateOrgEraSchema 建 0 号公共台账、给业务表补归属列并回填 0、重建索引。
func migrateOrgEraSchema(db *gorm.DB) error {
	legacyData, err := legacyTenantDataExists(db)
	if err != nil {
		return err
	}
	if !legacyData {
		return nil
	}
	if err := ensureLegacySharedLedger(db); err != nil {
		return err
	}

	// 1) 补归属列并回填 0。AutoMigrate 已按新模型建过列，但老库的同名表不会
	//    自动补列，所以这里显式 ALTER；已存在则跳过（SQLite 无 IF NOT EXISTS 列语法）。
	for _, table := range ledgerScopedTables {
		exists, err := tableExistsChecked(db, table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		hasOrgID, err := columnExistsChecked(db, table, "org_id")
		if err != nil {
			return err
		}
		if !hasOrgID {
			if err := db.Exec("ALTER TABLE " + table + " ADD COLUMN org_id integer DEFAULT 0").Error; err != nil {
				return err
			}
		}
		if err := db.Exec("UPDATE " + table + " SET org_id = 0 WHERE org_id IS NULL").Error; err != nil {
			return err
		}
	}

	// 2) 唯一索引换成按台账版本。先删全局的，再建带归属列的。
	return rebuildLedgerUniqueIndexes(db)
}

// rebuildLedgerUniqueIndexes 把 0.3.3 的全局唯一索引换成按台账的唯一索引。
// 0.5.1 的老库分支原本内联执行同一段 DDL；0.15.1 抽出复用，补跑
// 「全新安装跳过 0.5.1」留下的缺口（旧全局 fee_items.key 唯一索引）。
// 全部语句带 IF EXISTS / IF NOT EXISTS，可重复执行。
func rebuildLedgerUniqueIndexes(db *gorm.DB) error {
	for _, idx := range oldGlobalIndexes {
		if err := db.Exec("DROP INDEX IF EXISTS " + idx).Error; err != nil {
			return err
		}
	}
	for _, stmt := range ledgerIndexes {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

// ensureLegacySharedLedger 保证 0 号公共台账存在（幂等）。
//
// 注意：**必须用显式 SQL 插入 id=0**。GORM 的 Create 把主键零值当作
// 「未设置」而忽略该列，SQLite 会自增分配 1，导致 0 号台账根本不存在、
// 而迁移写出的成员关系（org_id=0）全部悬空——数据看似迁移成功、
// 实际谁都看不到（2026-10-08 实测踩到）。
func ensureLegacySharedLedger(db *gorm.DB) error {
	var count int64
	if err := db.Model(&Ledger{}).Where("id = ?", LegacySharedLedgerID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	return db.Exec(
		"INSERT INTO orgs (id, name, notes, kind, owner_user_id, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 0, ?, ?)",
		LegacySharedLedgerID, LegacySharedLedgerName,
		"0.5.1 时代的全员共享台账，升级后仍是这些成员共同使用",
		LedgerKindShared, firstAdminID(db),
		time.Now(), time.Now()).Error
}

// migrateAccessToLedgers 把 v0.5.x 的全局权限行平移到 0 号台账成员关系：
// 每个用户都加入公共台账，其原 level 作为在该台账的 perms。
//
// 这样老用户升级后：仍只属于 0 号台账、权限不变、看到的数据不变。
func migrateAccessToLedgers(db *gorm.DB) error {
	usersExists, err := tableExistsChecked(db, "users")
	if err != nil {
		return err
	}
	if !usersExists {
		return nil
	}
	type userRow struct {
		ID   uint
		Role string
	}
	users := make([]userRow, 0)
	if err := db.Table("users").Select("id, role").Find(&users).Error; err != nil {
		return err
	}

	// 原全局权限：user_id → level。表可能因历史原因不存在。
	levels := map[uint]string{}
	accessExists, err := tableExistsChecked(db, "rental_accesses")
	if err != nil {
		return err
	}
	if accessExists {
		type accessRow struct {
			UserID uint
			Level  string
		}
		rows := make([]accessRow, 0)
		if err := db.Table("rental_accesses").Select("user_id, level").Scan(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			levels[r.UserID] = r.Level
		}
	}

	ownerID := firstAdminID(db)
	for _, u := range users {
		if memberOf(db, u.ID, LegacySharedLedgerID) != nil {
			continue
		}
		perms := ""
		if u.Role != "admin" {
			if raw, ok := levels[u.ID]; ok {
				stored, err := marshalPerms(parsePerms(raw))
				if err != nil {
					return err
				}
				perms = stored
			}
		} else {
			// 管理员在这个老台账里就是管理者：给全部模块完全权限。
			stored, err := marshalPerms(fullPerms())
			if err != nil {
				return err
			}
			perms = stored
		}
		role := MemberRoleMember
		if u.ID == ownerID {
			role = MemberRoleOwner
		}
		if err := db.Create(&LedgerMember{
			LedgerID: LegacySharedLedgerID, UserID: u.ID,
			Role: role, Status: MemberStatusActive, Perms: perms,
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// 0.5.2：个人台账 + 共同台账
// ---------------------------------------------------------------------------

// migratePersonalLedgers 把「台账」换成「个人台账 + 共同台账」模型：
//
//  1. 老台账（0.5.1 建的公共台账、以及管理员另建的组织）一律标为共同台账，
//     管理者取原创建者，创建者不可考时取最早的管理员；
//  2. 成员行补 role/status（AutoMigrate 建的列有默认值，这里只兜 NULL/空串），
//     并保证管理者在册；
//  3. 给每个账号建一个个人台账（自己是管理者、全部模块完全权限）——
//     新注册用户由注册钩子负责，这里是存量账号的补齐；
//  4. 删掉 0.5.1 用物理名建的按台账唯一索引（AutoMigrate 已按模型标签建好
//     同列的新索引）。
//
// 业务数据一行不动：老用户升级后仍然在自己原来的台账里看到原来的数据。
func migratePersonalLedgers(db *gorm.DB) error {
	ready, err := migrationSchemaReady(db,
		schemaProbe{table: "orgs"},
		schemaProbe{table: "user_orgs"},
	)
	if err != nil {
		return err
	}
	if !ready {
		return nil
	}

	// 1) 老台账补 kind/owner。
	if err := db.Exec(
		"UPDATE orgs SET kind = ? WHERE kind IS NULL OR kind = ''", LedgerKindShared).Error; err != nil {
		return err
	}
	if err := db.Exec(
		"UPDATE orgs SET owner_user_id = created_by WHERE (owner_user_id IS NULL OR owner_user_id = 0) AND created_by > 0").Error; err != nil {
		return err
	}
	if err := db.Exec(
		"UPDATE orgs SET owner_user_id = ? WHERE owner_user_id IS NULL OR owner_user_id = 0",
		firstAdminID(db)).Error; err != nil {
		return err
	}

	// 2) 成员行补 role/status，并给每个台账的管理者补一行（幂等）。
	if err := db.Exec(
		"UPDATE user_orgs SET role = ? WHERE role IS NULL OR role = ''", MemberRoleMember).Error; err != nil {
		return err
	}
	if err := db.Exec(
		"UPDATE user_orgs SET status = ? WHERE status IS NULL OR status = ''", MemberStatusActive).Error; err != nil {
		return err
	}
	ledgers := make([]Ledger, 0)
	if err := db.Find(&ledgers).Error; err != nil {
		return err
	}
	storedFull, err := marshalPerms(fullPerms())
	if err != nil {
		return err
	}
	for _, l := range ledgers {
		if l.OwnerUserID == 0 {
			continue
		}
		if m := memberOf(db, l.OwnerUserID, l.ID); m == nil {
			if err := db.Create(&LedgerMember{
				LedgerID: l.ID, UserID: l.OwnerUserID,
				Role: MemberRoleOwner, Status: MemberStatusActive, Perms: storedFull,
			}).Error; err != nil {
				return err
			}
			continue
		}
		// 管理者的成员行一并规范成「全部模块完全权限」：权限判定本来就走
		// role=owner 短路，这里把存库值也对齐，避免出现「owner 却只勾了
		// 两个模块」这种自相矛盾的成员行（前端成员列表直接展示这列）。
		if err := db.Exec(
			"UPDATE user_orgs SET role = ?, status = ?, perms = ? WHERE org_id = ? AND user_id = ?",
			MemberRoleOwner, MemberStatusActive, storedFull, l.ID, l.OwnerUserID).Error; err != nil {
			return err
		}
	}

	// 3) 每个存量账号一个个人台账（ensurePersonalLedger 幂等）。
	users := make([]uint, 0)
	if err := db.Table("users").Order("id ASC").Pluck("id", &users).Error; err != nil {
		return err
	}
	for _, uid := range users {
		if _, err := ensurePersonalLedger(db, uid); err != nil {
			return err
		}
	}

	// 4) 删掉 0.5.1 时代的旧索引名（列相同，模型标签已建新名索引）。
	for _, idx := range legacyOrgIndexes {
		if err := db.Exec("DROP INDEX IF EXISTS " + idx).Error; err != nil {
			return err
		}
	}
	return nil
}

// backfillFinancialChildLedgers 修复财务子表与父表台账不一致的历史数据。
//
// F-05 之前房源跨台账迁移只搬 Bill/Payment，BillItem、CheckoutSettlement、
// CheckoutSettlementItem、CustomOrderSource、CustomOrderPaymentRequest、BillPaymentRequest 可能留在旧台账。这里按父表 ID 回填，
// 不依赖子表原有 org_id，因此对已经搬过父表的库也能修复；重复执行结果不变。
// 父表本身已缺失的脏行不猜归属，保持原值，避免把数据搬到错误台账。
func backfillFinancialChildLedgers(db *gorm.DB) error {
	if db == nil {
		return nil
	}

	ready, err := migrationSchemaReady(db,
		schemaProbe{table: "bill_items", column: "org_id"},
		schemaProbe{table: "bills", column: "org_id"},
	)
	if err != nil {
		return err
	}
	if ready {
		if err := db.Exec(`UPDATE bill_items
			SET org_id = (SELECT org_id FROM bills WHERE bills.id = bill_items.bill_id)
			WHERE org_id IS NULL OR org_id <> (SELECT org_id FROM bills WHERE bills.id = bill_items.bill_id)`).Error; err != nil {
			return err
		}
	}

	ready, err = migrationSchemaReady(db,
		schemaProbe{table: "bill_payment_requests", column: "org_id"},
		schemaProbe{table: "bills", column: "org_id"},
	)
	if err != nil {
		return err
	}
	if ready {
		if err := db.Exec(`UPDATE bill_payment_requests
			SET org_id = (SELECT org_id FROM bills WHERE bills.id = bill_payment_requests.bill_id)
			WHERE org_id IS NULL OR org_id <> (SELECT org_id FROM bills WHERE bills.id = bill_payment_requests.bill_id)`).Error; err != nil {
			return err
		}
	}

	ready, err = migrationSchemaReady(db,
		schemaProbe{table: "checkout_settlements", column: "org_id"},
		schemaProbe{table: "tenants", column: "org_id"},
		schemaProbe{table: "rooms", column: "org_id"},
	)
	if err != nil {
		return err
	}
	if ready {
		if err := db.Exec(`UPDATE checkout_settlements
			SET org_id = COALESCE(
				(SELECT org_id FROM tenants WHERE tenants.id = checkout_settlements.tenant_id),
				(SELECT org_id FROM rooms WHERE rooms.id = checkout_settlements.room_id)
			)
			WHERE org_id IS NULL OR org_id <> COALESCE(
				(SELECT org_id FROM tenants WHERE tenants.id = checkout_settlements.tenant_id),
				(SELECT org_id FROM rooms WHERE rooms.id = checkout_settlements.room_id)
			)`).Error; err != nil {
			return err
		}
	}

	ready, err = migrationSchemaReady(db,
		schemaProbe{table: "checkout_settlement_items", column: "org_id"},
		schemaProbe{table: "checkout_settlements", column: "org_id"},
	)
	if err != nil {
		return err
	}
	if ready {
		if err := db.Exec(`UPDATE checkout_settlement_items
			SET org_id = (SELECT org_id FROM checkout_settlements WHERE checkout_settlements.id = checkout_settlement_items.settlement_id)
			WHERE org_id IS NULL OR org_id <> (SELECT org_id FROM checkout_settlements WHERE checkout_settlements.id = checkout_settlement_items.settlement_id)`).Error; err != nil {
			return err
		}
	}

	ready, err = migrationSchemaReady(db,
		schemaProbe{table: "custom_order_sources", column: "org_id"},
		schemaProbe{table: "bills", column: "org_id"},
	)
	if err != nil {
		return err
	}
	if ready {
		if err := db.Exec(`UPDATE custom_order_sources
			SET org_id = COALESCE(
				(SELECT org_id FROM bills WHERE bills.id = custom_order_sources.custom_order_bill_id),
				(SELECT org_id FROM bills WHERE bills.id = custom_order_sources.source_bill_id)
			)
			WHERE org_id IS NULL OR org_id <> COALESCE(
				(SELECT org_id FROM bills WHERE bills.id = custom_order_sources.custom_order_bill_id),
				(SELECT org_id FROM bills WHERE bills.id = custom_order_sources.source_bill_id)
			)`).Error; err != nil {
			return err
		}
	}

	ready, err = migrationSchemaReady(db,
		schemaProbe{table: "custom_order_payment_requests", column: "org_id"},
		schemaProbe{table: "bills", column: "org_id"},
	)
	if err != nil {
		return err
	}
	if ready {
		if err := db.Exec(`UPDATE custom_order_payment_requests
			SET org_id = (SELECT org_id FROM bills WHERE bills.id = custom_order_payment_requests.bill_id)
			WHERE org_id IS NULL OR org_id <> (SELECT org_id FROM bills WHERE bills.id = custom_order_payment_requests.bill_id)`).Error; err != nil {
			return err
		}
	}

	for _, stmt := range financialChildLedgerIndexes {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

// backfillRoomMoveChildLedgers 补齐 0.9.9 之前房源迁移可能遗漏的业务子表。
// 所有回填都按父表 ID 子查询推导，不依赖子表原有 org_id，因此对已经搬过父表的库也有效；
// 父表缺失的孤儿保持原值，避免猜错台账。
func backfillRoomMoveChildLedgers(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if err := recoverRoomMoveJournal(db); err != nil {
		return err
	}
	// 0.9.8 的财务子表也在这里幂等执行一次：兼容 0.9.8 已记录但中途失败的库。
	if err := backfillFinancialChildLedgers(db); err != nil {
		return err
	}

	for _, item := range []struct {
		table, parent, foreignKey string
	}{
		{"tenants", "rooms", "room_id"},
		{"bills", "rooms", "room_id"},
		{"meter_records", "rooms", "room_id"},
		{"tenant_applications", "rooms", "room_id"},
		{"room_applications", "rooms", "room_id"},
		{"room_photos", "rooms", "room_id"},
		{"meter_photos", "rooms", "room_id"},
		{"room_items", "rooms", "room_id"},
		{"room_item_photos", "room_items", "room_item_id"},
		{"tenant_members", "tenants", "tenant_id"},
		{"tenant_change_requests", "tenants", "tenant_id"},
		{"contracts", "tenants", "tenant_id"},
		{"tenant_attachments", "tenants", "tenant_id"},
		{"tenant_fee_items", "tenants", "tenant_id"},
		{"payments", "bills", "bill_id"},
		{"rental_custom_meters", "rooms", "room_id"},
		{"rental_custom_meter_readings", "rental_custom_meters", "meter_id"},
		{"rental_custom_meter_allocations", "rental_custom_meters", "meter_id"},
		{"rental_custom_meter_shares", "rental_custom_meters", "meter_id"},
	} {
		if err := backfillLedgerFromParent(db, item.table, item.parent, item.foreignKey); err != nil {
			return err
		}
	}

	// 续租记录同时带 room_id/tenant_id：优先跟随租户，租户缺失时回退到房源。
	ready, err := migrationSchemaReady(db,
		schemaProbe{table: "lease_renewals", column: "org_id"},
		schemaProbe{table: "tenants", column: "org_id"},
		schemaProbe{table: "rooms", column: "org_id"},
	)
	if err != nil {
		return err
	}
	if ready {
		parentOrg := "COALESCE(" +
			"(SELECT org_id FROM tenants WHERE tenants.id = lease_renewals.tenant_id)," +
			"(SELECT org_id FROM rooms WHERE rooms.id = lease_renewals.room_id))"
		if err := db.Exec("UPDATE lease_renewals SET org_id = " + parentOrg +
			" WHERE " + parentOrg + " IS NOT NULL AND (org_id IS NULL OR org_id <> " + parentOrg + ")").Error; err != nil {
			return err
		}
	}
	return nil
}

// backfillLedgerFromParent 用父表主键子查询回填一张子表的 org_id。
func backfillLedgerFromParent(db *gorm.DB, table, parent, foreignKey string) error {
	ready, err := migrationSchemaReady(db,
		schemaProbe{table: table, column: "org_id"},
		schemaProbe{table: parent, column: "org_id"},
		schemaProbe{table: table, column: foreignKey},
	)
	if err != nil {
		return err
	}
	if !ready {
		return nil
	}
	parentOrg := "(SELECT org_id FROM " + parent + " WHERE " + parent + ".id = " + table + "." + foreignKey + ")"
	return db.Exec("UPDATE " + table + " SET org_id = " + parentOrg +
		" WHERE " + parentOrg + " IS NOT NULL AND (org_id IS NULL OR org_id <> " + parentOrg + ")").Error
}

// firstAdminID 最早注册的管理员 ID（迁移回填台账管理者用）；没有管理员返回 0。
func firstAdminID(db *gorm.DB) uint {
	var id uint
	_ = db.Table("users").Where("role = ?", "admin").Order("id ASC").
		Limit(1).Pluck("id", &id).Error
	return id
}

// adminIDs 全部管理员的用户 ID（无则返回空切片，避免 IN () 语法问题）。
func adminIDs(db *gorm.DB) []uint {
	ids := make([]uint, 0)
	_ = db.Table("users").Where("role = ?", "admin").Pluck("id", &ids).Error
	if len(ids) == 0 {
		ids = append(ids, 0) // 保证 IN 子句非空，且 0 不匹配任何用户
	}
	return ids
}

// ---------------------------------------------------------------------------
// 共用工具
// ---------------------------------------------------------------------------

// schemaProbe 描述迁移需要的一项结构前置条件；column 为空时只探测表。
type schemaProbe struct {
	table  string
	column string
}

// migrationSchemaReady 只在结构明确缺失时返回 false；任何探测错误都向上传递，
// 避免迁移把“查不出来”误当成“不需要迁移”并写入升级记录。
func migrationSchemaReady(db *gorm.DB, probes ...schemaProbe) (bool, error) {
	for _, probe := range probes {
		exists, err := tableExistsChecked(db, probe.table)
		if err != nil {
			return false, err
		}
		if !exists {
			return false, nil
		}
		if probe.column == "" {
			continue
		}
		exists, err = columnExistsChecked(db, probe.table, probe.column)
		if err != nil {
			return false, err
		}
		if !exists {
			return false, nil
		}
	}
	return true, nil
}

// tableExistsChecked 判断表是否存在，并保留 sqlite_master 查询错误。
func tableExistsChecked(db *gorm.DB, name string) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("probe table %q: nil database", name)
	}
	var count int64
	if err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&count).Error; err != nil {
		return false, fmt.Errorf("probe table %q: %w", name, err)
	}
	return count > 0, nil
}

// columnExistsChecked 判断列是否存在，并保留 PRAGMA 查询错误。
func columnExistsChecked(db *gorm.DB, table, column string) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("probe column %s.%s: nil database", table, column)
	}
	type col struct {
		Name string
	}
	cols := make([]col, 0)
	if err := db.Raw("SELECT name FROM pragma_table_info(?)", table).Scan(&cols).Error; err != nil {
		return false, fmt.Errorf("probe column %s.%s: %w", table, column, err)
	}
	for _, c := range cols {
		if c.Name == column {
			return true, nil
		}
	}
	return false, nil
}

// tableExists/columnExists 保留给非迁移旧路径；迁移必须使用 Checked 版本，
// 否则结构探测失败仍会被降级成“不存在”。
func tableExists(db *gorm.DB, name string) bool {
	exists, _ := tableExistsChecked(db, name)
	return exists
}

func columnExists(db *gorm.DB, table, column string) bool {
	exists, _ := columnExistsChecked(db, table, column)
	return exists
}
