package rental

import (
	"encoding/json"

	"smallgo/server/audit"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// handleApplyReceiptSettingsToBills 把当前生效的收据设置写入已有账单的快照。
// 「当前生效」按与开票相同的优先级解析：租户单独覆盖 > 房源覆盖 > 当前用户全局。
// 只处理当前用户在目标台账拥有账单编辑权限的账单，跨台账的只读成员不会被改动。
func handleApplyReceiptSettingsToBills(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, ok := receiptSettingsUserID(c)
		if !ok {
			return
		}
		ledgerIDs := moduleLedgerIDs(db, uid, ModuleBills, PermEdit)
		if len(ledgerIDs) == 0 {
			response.ErrorForbidden(c, "没有可编辑账单的台账权限")
			return
		}
		updated, err := applyCurrentReceiptSettingsToBills(db, uid, ledgerIDs)
		if err != nil {
			response.ErrorInternal(c, "应用收据设置到已有账单失败")
			return
		}
		detail, _ := json.Marshal(gin.H{
			"updated": updated,
			"ledgers": ledgerIDs,
			"result":  "success",
		})
		audit.Log(db, c, userReceiptSettingsApplyAuditAction, "user", uid, string(detail))
		response.Success(c, gin.H{"updated": updated})
	}
}

// applyCurrentReceiptSettingsToBills 把 ledgerIDs 内的全部账单快照写成它们此刻的
// 生效收据设置。相同设置的账单合并成一次 UPDATE，避免逐张写库。
func applyCurrentReceiptSettingsToBills(db *gorm.DB, userID uint, ledgerIDs []uint) (int, error) {
	if len(ledgerIDs) == 0 {
		return 0, nil
	}
	var bills []Bill
	if err := db.Where("org_id IN ?", ledgerIDs).Find(&bills).Error; err != nil {
		return 0, err
	}
	if len(bills) == 0 {
		return 0, nil
	}

	roomIDs := make([]uint, 0)
	tenantIDs := make([]uint, 0)
	seenRooms := make(map[uint]struct{})
	seenTenants := make(map[uint]struct{})
	for _, b := range bills {
		if b.RoomID > 0 {
			if _, ok := seenRooms[b.RoomID]; !ok {
				seenRooms[b.RoomID] = struct{}{}
				roomIDs = append(roomIDs, b.RoomID)
			}
		}
		if b.TenantID > 0 {
			if _, ok := seenTenants[b.TenantID]; !ok {
				seenTenants[b.TenantID] = struct{}{}
				tenantIDs = append(tenantIDs, b.TenantID)
			}
		}
	}
	roomsByID := make(map[uint]Room, len(roomIDs))
	if len(roomIDs) > 0 {
		var rooms []Room
		if err := db.Where("id IN ? AND org_id IN ?", roomIDs, ledgerIDs).Find(&rooms).Error; err != nil {
			return 0, err
		}
		for _, room := range rooms {
			roomsByID[room.ID] = room
		}
	}
	tenantsByID := make(map[uint]Tenant, len(tenantIDs))
	if len(tenantIDs) > 0 {
		var tenants []Tenant
		if err := db.Where("id IN ? AND org_id IN ?", tenantIDs, ledgerIDs).Find(&tenants).Error; err != nil {
			return 0, err
		}
		for _, tenant := range tenants {
			tenantsByID[tenant.ID] = tenant
		}
	}

	defaults := loadReceiptSettings(db, userID)
	groups := make(map[string][]uint)
	order := make([]string, 0)
	for _, b := range bills {
		settings := defaults
		if tenant, ok := tenantsByID[b.TenantID]; ok && tenant.LedgerID == b.LedgerID && tenant.ReceiptSettings != nil {
			settings = *tenant.ReceiptSettings
		} else if room, ok := roomsByID[b.RoomID]; ok && room.LedgerID == b.LedgerID && room.ReceiptSettings != nil {
			settings = *room.ReceiptSettings
		}
		key := mustReceiptSettingsJSON(settings)
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], b.ID)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		for _, key := range order {
			if err := tx.Model(&Bill{}).Where("id IN ?", groups[key]).
				UpdateColumn("receipt_settings", key).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	return len(bills), nil
}
