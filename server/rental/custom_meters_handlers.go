package rental

// custom_meters_handlers.go — 自定义表种与共用表的接口（issue #10）。

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/audit"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/utils"
)

func init() {
	database.RegisterModels(&CustomMeter{}, &CustomMeterReading{}, &CustomMeterAllocation{}, &CustomMeterShare{})
}

func setupCustomMeterRoutes(api *gin.RouterGroup, db *gorm.DB) {
	view := requireModule(db, ModuleMeters, PermView)
	edit := requireLedgerModule(db, ModuleMeters, PermEdit)
	full := requireLedgerModule(db, ModuleMeters, PermFull)
	api.GET("/rental/custom-meters", view, handleCustomMeterList(db))
	api.POST("/rental/custom-meters", edit, handleCustomMeterSave(db))
	api.DELETE("/rental/custom-meters/:id", full, handleCustomMeterDelete(db))
	api.GET("/rental/custom-meter-readings", view, handleCustomReadingList(db))
	api.POST("/rental/custom-meter-readings/export", view, handleCustomReadingExport(db))
	api.POST("/rental/custom-meter-readings", edit, handleCustomReadingUpsert(db))
	api.DELETE("/rental/custom-meter-readings/:id", full, handleCustomReadingDelete(db))
	// 批量删除自定义表读数（2026-12-25）：逐条复核台账 full 权限，删后重算受影响表的上期链。
	api.POST("/rental/custom-meter-readings/batch-delete", full, handleCustomReadingBatchDelete(db))
	api.GET("/rental/custom-meter-allocations", view, handleCustomMeterAllocationList(db))
}

// customMeterRow 出参：附加房间信息与上期读数，前端不必再查。
type customMeterRow struct {
	CustomMeter
	RoomNo    string  `gorm:"-" json:"room_no"`
	RoomNos   string  `gorm:"-" json:"room_nos"` // 共用表：关联房号（顿号分隔）
	LastRead  float64 `gorm:"-" json:"last_read"`
	TenantSum int64   `gorm:"-" json:"tenant_sum"` // 共用表：参与分摊的在租人数
}

// reservedCustomMeterFeeKeys 自定义表不能占用的内置账单项目 key。
// 这些 key 已对应 Bill 的固定列/押金/收款未分摊项，自定义表再使用会造成明细键冲突。
var reservedCustomMeterFeeKeys = map[string]bool{
	feeKeyRent: true, feeKeyWater: true, feeKeyElec: true, feeKeyGas: true,
	feeKeySanitation: true, feeKeyManagement: true, feeKeyDeposit: true,
	feeKeyUnallocated: true,
}

// validateCustomMeterRooms 校验关联房间：一房一表必须有有效 RoomID；共用表每个房间
// 都必须存在且属于当前台账。返回错误信息，空串表示通过。
func validateCustomMeterRooms(db *gorm.DB, ledgerID uint, roomID uint, roomIDs []uint) string {
	if len(roomIDs) > 0 {
		var n int64
		if err := db.Model(&Room{}).Where("org_id = ? AND id IN ?", ledgerID, roomIDs).Count(&n).Error; err != nil {
			return "校验关联房间失败"
		}
		if int(n) != len(roomIDs) {
			return "关联房间不存在或不属于本台账"
		}
		return ""
	}
	if roomID == 0 {
		return "请选择关联房间"
	}
	var n int64
	if err := db.Model(&Room{}).Where("org_id = ? AND id = ?", ledgerID, roomID).Count(&n).Error; err != nil {
		return "校验关联房间失败"
	}
	if n == 0 {
		return "关联房间不存在或不属于本台账"
	}
	return ""
}

// validateCustomMeterFeeKey 校验自定义表 FeeKey：禁止内置键、禁止与收费项目冲突、
// 禁止同台账另一张自定义表复用。空值允许（账单会使用稳定唯一 key）。
func validateCustomMeterFeeKey(db *gorm.DB, ledgerID, selfID uint, key string) string {
	if key == "" {
		return ""
	}
	if reservedCustomMeterFeeKeys[key] {
		return "收费项目标识不能使用内置项目键"
	}
	var n int64
	if err := db.Model(&FeeItem{}).Where("org_id = ? AND `key` = ?", ledgerID, key).Count(&n).Error; err != nil {
		return "校验收费项目标识失败"
	}
	if n > 0 {
		return "收费项目标识已存在，请换一个"
	}
	q := db.Model(&CustomMeter{}).Where("org_id = ? AND fee_key = ?", ledgerID, key)
	if selfID > 0 {
		q = q.Where("id <> ?", selfID)
	}
	if err := q.Count(&n).Error; err != nil {
		return "校验收费项目标识失败"
	}
	if n > 0 {
		return "该收费项目标识已被另一张自定义表使用"
	}
	return ""
}

func handleCustomMeterList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, empty := scopeLedger(db.Model(&CustomMeter{}), c)
		if empty {
			response.Success(c, []customMeterRow{})
			return
		}
		var meters []CustomMeter
		if err := query.Order("sort ASC, id ASC").Find(&meters).Error; err != nil {
			response.ErrorInternal(c, "读取自定义表失败")
			return
		}
		// 房间号一次性取好，避免 N+1。
		rooms := map[uint]string{}
		var all []Room
		db.Select("id", "room_no").Where("org_id IN ?", ledgerIDsOf(c, db)).Find(&all)
		for _, r := range all {
			rooms[r.ID] = r.RoomNo
		}
		rows := make([]customMeterRow, 0, len(meters))
		for _, m := range meters {
			row := customMeterRow{CustomMeter: m}
			if m.isShared() {
				names := make([]string, 0, len(m.RoomIDs))
				for _, id := range m.RoomIDs {
					if n, ok := rooms[id]; ok {
						names = append(names, n)
					}
				}
				row.RoomNos = strings.Join(names, "、")
				var heads int64
				for _, roomID := range m.RoomIDs {
					heads += roomHeadCount(db, m.LedgerID, roomID)
				}
				row.TenantSum = heads
			} else {
				row.RoomNo = rooms[m.RoomID]
			}
			// 最近一期读数作为下期 Last 的提示。
			var last CustomMeterReading
			if err := db.Where("meter_id = ? AND org_id = ?", m.ID, m.LedgerID).
				Order("period DESC").First(&last).Error; err == nil {
				row.LastRead = last.Now
			}
			rows = append(rows, row)
		}
		response.Success(c, rows)
	}
}

func handleCustomMeterSave(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			ID          uint    `json:"id"`
			Name        string  `json:"name" binding:"required"`
			Unit        string  `json:"unit"`
			FeeKey      string  `json:"fee_key"`
			Price       float64 `json:"price"`
			RoomID      uint    `json:"room_id"`
			RoomIDs     []uint  `json:"room_ids"`
			SplitByHead *bool   `json:"split_by_head"`
			Enabled     *bool   `json:"enabled"`
			Sort        int     `json:"sort"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "表名称不能为空")
			return
		}
		writeLedger, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		m := CustomMeter{
			UserID: currentUserID(c), LedgerID: writeLedger,
			Name: req.Name, Unit: req.Unit, FeeKey: strings.TrimSpace(req.FeeKey),
			Price: req.Price, RoomID: req.RoomID, RoomIDs: req.RoomIDs,
			SplitByHead: true, Enabled: true, Sort: req.Sort,
		}
		if req.SplitByHead != nil {
			m.SplitByHead = *req.SplitByHead
		}
		if req.Enabled != nil {
			m.Enabled = *req.Enabled
		}
		normalizeCustomMeter(&m)
		if m.Name == "" {
			response.ErrorBadRequest(c, "表名称不能为空")
			return
		}
		// 关联房间必须属于本台账；一房一表也必须真有这个房间。
		if msg := validateCustomMeterRooms(db, writeLedger, m.RoomID, m.RoomIDs); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		if msg := validateCustomMeterFeeKey(db, writeLedger, req.ID, m.FeeKey); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		if req.ID > 0 {
			if err := db.Transaction(func(tx *gorm.DB) error {
				var exist CustomMeter
				if err := tx.Where("id = ? AND org_id = ?", req.ID, writeLedger).First(&exist).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						response.ErrorNotFound(c, "自定义表不存在")
					} else {
						response.ErrorInternal(c, "读取自定义表失败")
					}
					return err
				}
				m.ID = exist.ID
				m.CreatedAt = exist.CreatedAt
				if err := tx.Save(&m).Error; err != nil {
					response.ErrorInternal(c, "保存自定义表失败")
					return err
				}
				return nil
			}); err != nil {
				return
			}
			response.Success(c, m)
			return
		}
		if err := db.Create(&m).Error; err != nil {
			response.ErrorInternal(c, "创建自定义表失败")
			return
		}
		response.Success(c, m)
	}
}

func handleCustomMeterDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := uint(utils.Atoi(c.Param("id"), 0))
		if id == 0 {
			response.ErrorBadRequest(c, "参数错误")
			return
		}
		ledger, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		var m CustomMeter
		if err := db.Where("id = ? AND org_id = ?", id, ledger).First(&m).Error; err != nil {
			response.ErrorNotFound(c, "自定义表不存在")
			return
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			// 只删当前表与读数；分摊快照保留给同账期尚未开票的房间，
			// 否则删表会让另一房永久漏掉原本应摊的份额。快照随台账删除一起清理。
			if err := tx.Where("meter_id = ? AND org_id = ?", id, ledger).Delete(&CustomMeterReading{}).Error; err != nil {
				return err
			}
			return tx.Delete(&m).Error
		}); err != nil {
			response.ErrorInternal(c, "删除自定义表失败")
			return
		}
		response.Success(c, gin.H{"id": id})
	}
}

func handleCustomReadingList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, empty := scopeLedger(db.Model(&CustomMeterReading{}), c)
		if empty {
			response.Success(c, []CustomMeterReading{})
			return
		}
		if v := strings.TrimSpace(c.Query("meter_id")); v != "" {
			query = query.Where("meter_id = ?", utils.Atoi(v, 0))
		}
		if v := strings.TrimSpace(c.Query("period")); v != "" {
			query = query.Where("period = ?", v)
		}
		var rows []CustomMeterReading
		if err := query.Order("period DESC, id DESC").Limit(500).Find(&rows).Error; err != nil {
			response.ErrorInternal(c, "读取读数失败")
			return
		}
		response.Success(c, rows)
	}
}

func handleCustomReadingUpsert(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			MeterID uint     `json:"meter_id" binding:"required"`
			Period  string   `json:"period" binding:"required"`
			Now     *float64 `json:"now"`
			Amount  *float64 `json:"amount"`
			ReadAt  string   `json:"read_at"`
			Note    string   `json:"note"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请选择表与账期")
			return
		}
		req.Period = strings.TrimSpace(req.Period)
		if !isValidPeriod(req.Period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		if readAt, msg := normalizeReadAtValue(req.ReadAt); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		} else {
			req.ReadAt = readAt
		}
		ledger, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		var meter CustomMeter
		if err := db.Where("id = ? AND org_id = ?", req.MeterID, ledger).First(&meter).Error; err != nil {
			response.ErrorNotFound(c, "自定义表不存在")
			return
		}
		var saved CustomMeterReading
		if err := db.Transaction(func(tx *gorm.DB) error {
			var rec CustomMeterReading
			err := tx.Where("meter_id = ? AND period = ? AND org_id = ?", meter.ID, req.Period, ledger).First(&rec).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil {
				if req.Now != nil {
					rec.Now = nonNegative(*req.Now)
				}
				if req.Amount != nil {
					rec.Amount = nonNegative(*req.Amount)
				}
				if req.ReadAt != "" {
					rec.ReadAt = req.ReadAt
				}
				rec.Note = strings.TrimSpace(req.Note)
				if err := tx.Save(&rec).Error; err != nil {
					return err
				}
				saved = rec
			} else {
				rec = CustomMeterReading{
					UserID: currentUserID(c), LedgerID: ledger, MeterID: meter.ID,
					Period: req.Period, Now: float64PtrValue(req.Now), Amount: float64PtrValue(req.Amount),
					ReadAt: req.ReadAt, Note: strings.TrimSpace(req.Note),
				}
				if err := tx.Create(&rec).Error; err != nil {
					return err
				}
				saved = rec
			}
			// 修改/补录某期后重算后续 Last。已经固定的分摊快照保持只读，
			// 不被读数回溯修改，避免同一账期已开一张单、另一房却按新口径补一张。
			return recalculateCustomMeterReadingChain(tx, meter.ID, ledger)
		}); err != nil {
			response.ErrorInternal(c, "保存读数失败")
			return
		}
		// 返回重算后的 Last，避免前端拿到旧值。
		if err := db.Where("meter_id = ? AND period = ? AND org_id = ?", meter.ID, req.Period, ledger).First(&saved).Error; err != nil {
			response.ErrorInternal(c, "读取保存后的读数失败")
			return
		}
		response.Success(c, saved)
	}
}

func handleCustomReadingDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := uint(utils.Atoi(c.Param("id"), 0))
		ledger, ok := writeLedgerID(c)
		if !ok || id == 0 {
			response.ErrorBadRequest(c, "参数错误")
			return
		}
		var rec CustomMeterReading
		if err := db.Where("id = ? AND org_id = ?", id, ledger).First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "读数记录不存在")
			} else {
				response.ErrorInternal(c, "读取读数记录失败")
			}
			return
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Delete(&rec).Error; err != nil {
				return err
			}
			// 删除某期后只重算后续 Last；已固定的分摊快照保持只读。
			return recalculateCustomMeterReadingChain(tx, rec.MeterID, ledger)
		}); err != nil {
			response.ErrorInternal(c, "删除读数失败")
			return
		}
		response.Success(c, gin.H{"id": id})
	}
}

// handleCustomReadingBatchDelete 批量删除自定义表读数。与单条删除同一口径：
// 只删读数，删除后按账期重算受影响自定义表的「上期读数」链。
func handleCustomReadingBatchDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ids, ok := bindBatchIDs(c, "请选择要删除的读数记录")
		if !ok {
			return
		}
		var rows []CustomMeterReading
		query, empty := scopeLedger(db.Where("id IN ?", ids), c)
		if !empty {
			if err := query.Find(&rows).Error; err != nil {
				response.ErrorInternal(c, "查询读数记录失败")
				return
			}
		}
		byID := make(map[uint]CustomMeterReading, len(rows))
		meterIDSet := make(map[uint]struct{}, len(rows))
		for _, r := range rows {
			byID[r.ID] = r
			meterIDSet[r.MeterID] = struct{}{}
		}
		meterNames := make(map[uint]string, len(meterIDSet))
		if len(meterIDSet) > 0 {
			meterIDs := make([]uint, 0, len(meterIDSet))
			for id := range meterIDSet {
				meterIDs = append(meterIDs, id)
			}
			var meters []CustomMeter
			if err := db.Select("id", "name").Where("id IN ?", meterIDs).Find(&meters).Error; err == nil {
				for _, m := range meters {
					meterNames[m.ID] = m.Name
				}
			}
		}
		permReason := make(map[uint]string, len(rows))
		for _, r := range rows {
			permReason[r.ID] = batchLedgerPermReason(db, c, r.LedgerID, ModuleMeters, PermFull)
		}

		res := newBatchResult(len(ids))
		toDelete := make([]uint, 0, len(rows))
		for _, id := range ids {
			rec, exists := byID[id]
			if !exists {
				res.addFailure(id, "", "读数记录不存在或无权操作")
				continue
			}
			name := strings.TrimSpace(meterNames[rec.MeterID] + " " + rec.Period)
			if reason := permReason[id]; reason != "" {
				res.addFailure(rec.ID, batchDisplayName(name, rec.ID), reason)
				continue
			}
			toDelete = append(toDelete, id)
		}

		type chainKey struct {
			meterID  uint
			ledgerID uint
		}
		if len(toDelete) > 0 {
			chains := make(map[chainKey]struct{})
			err := withImmediateTx(db, func(tx *gorm.DB) error {
				for _, id := range toDelete {
					rec := byID[id]
					result := tx.Where("id = ? AND org_id = ?", rec.ID, rec.LedgerID).Delete(&CustomMeterReading{})
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected == 0 {
						name := strings.TrimSpace(meterNames[rec.MeterID] + " " + rec.Period)
						res.addFailure(rec.ID, batchDisplayName(name, rec.ID), "记录不存在或已被删除")
						continue
					}
					chains[chainKey{meterID: rec.MeterID, ledgerID: rec.LedgerID}] = struct{}{}
					res.addSuccess(rec.ID)
				}
				// 删除完成后对受影响的表按账期重算上期读数链。
				for key := range chains {
					if err := recalculateCustomMeterReadingChain(tx, key.meterID, key.ledgerID); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				logger.Error("批量删除自定义表读数失败: %v", err)
				response.ErrorInternal(c, "批量删除读数失败")
				return
			}
		}
		audit.Log(db, c, "rental_custom_meter_reading_batch_delete", "custom_meter_reading", 0,
			fmt.Sprintf("批量删除自定义表读数：共 %d 条，成功 %d 条，未删除 %d 条；请求 ID：%v", res.Total, res.Success, len(res.Failed), ids))
		response.Success(c, res)
	}
}

// ledgerIDsOf 本次请求可见的台账 id 列表（用于批量查房间号）。
func ledgerIDsOf(c *gin.Context, db *gorm.DB) []uint {
	ids := visibleLedgerIDs(c)
	if len(ids) == 0 {
		return []uint{0}
	}
	return ids
}

// ensureCustomMeterAllocations 在真正建房/落库前，为某房某期相关的自定义表固定分摊快照。
// 预览账单不要调用本函数，以保持「预览不写库」。
func ensureCustomMeterAllocations(db *gorm.DB, room *Room, period string) error {
	var meters []CustomMeter
	if err := db.Where("org_id = ? AND enabled = ?", room.LedgerID, true).
		Order("sort ASC, id ASC").Find(&meters).Error; err != nil {
		return err
	}
	for _, m := range meters {
		related := (!m.isShared() && m.RoomID == room.ID) || (m.isShared() && containsUint(m.RoomIDs, room.ID))
		if !related {
			continue
		}
		// 已固定的账期优先校验/复用快照；即使之后删了读数，其他房仍可按快照开票。
		var alloc CustomMeterAllocation
		allocErr := db.Where("meter_id = ? AND period = ? AND org_id = ?", m.ID, period, room.LedgerID).First(&alloc).Error
		if allocErr == nil {
			if err := validateCustomMeterAllocation(db, alloc); err != nil {
				return err
			}
			continue
		}
		if !errors.Is(allocErr, gorm.ErrRecordNotFound) {
			return allocErr
		}
		var rec CustomMeterReading
		if err := db.Where("meter_id = ? AND period = ? AND org_id = ?", m.ID, period, room.LedgerID).First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return err
		}
		total := rec.readingAmount(m.Price)
		if total <= 0 {
			continue
		}
		if err := ensureCustomMeterAllocation(db, m, period, total); err != nil {
			return err
		}
	}
	return nil
}

// customMeterChargeDetail 生成自定义表账单明细的「计费说明」快照（issue #19）。
// 账单详情、开票预览与收费单据共用这段文字，直接回答「上期多少、本期多少、
// 用了多少、单价多少、本房占几个人头（如 2/3 人）」。
func customMeterChargeDetail(unit string, price float64, shared, splitByHead bool, roomCount, totalHeads, heads int, rec *CustomMeterReading) string {
	unit = strings.TrimSpace(unit)
	if unit == "" {
		unit = "度"
	}
	prefix := "自定义表"
	if shared {
		if splitByHead {
			prefix = "共用表按人头分摊"
		} else {
			prefix = "共用表按房间均分"
		}
	}
	if rec == nil {
		return prefix
	}
	usage := rec.Now - rec.Last
	if usage < 0 {
		usage = 0
	}
	parts := []string{
		"读数 " + fmtAmount(rec.Last) + " → " + fmtAmount(rec.Now) + " " + unit,
		"用量 " + fmtAmount(usage) + " " + unit,
	}
	if rec.Amount > 0 {
		parts = append(parts, "按金额 "+fmtAmount(rec.Amount)+" 元")
	}
	if price > 0 {
		parts = append(parts, "单价 "+fmtAmount(price)+" 元/"+unit)
	}
	detail := prefix + " · " + strings.Join(parts, " · ")
	if shared && splitByHead && totalHeads > 0 {
		if heads > 0 {
			detail += fmt.Sprintf(" · 本房 %d/%d 人", heads, totalHeads)
		} else {
			detail += fmt.Sprintf(" · 共 %d 人", totalHeads)
		}
	} else if shared && !splitByHead && roomCount > 0 {
		detail += fmt.Sprintf(" · 共 %d 间房", roomCount)
	}
	return detail
}

// customMeterCharges 某房某期应摊的自定义表费用（issue #10）。
// 优先读固定分摊快照；快照不存在时按当前口径临时计算（仅供预览/尚未集成 ensure 的旧调用方）。
// 真正建房必须由调用方先调 ensureCustomMeterAllocations，避免人数变化导致同账期漂移。
func customMeterCharges(db *gorm.DB, room *Room, period string) []BillItem {
	items := make([]BillItem, 0)
	snapshotMeters := map[uint]bool{}

	// 1) 先读历史分摊快照。快照独立于当前表状态：即使表已停用、改名、删表，
	// 或房间已从关联列表移除，同账期仍按首次计算的份额与元数据出项。
	var allocs []CustomMeterAllocation
	if err := db.Where("org_id = ? AND period = ?", room.LedgerID, period).Find(&allocs).Error; err != nil {
		return nil
	}
	for _, alloc := range allocs {
		snapshotMeters[alloc.MeterID] = true
		var share CustomMeterShare
		if err := db.Where("meter_id = ? AND period = ? AND room_id = ? AND org_id = ?",
			alloc.MeterID, period, room.ID, room.LedgerID).First(&share).Error; err != nil {
			continue // 快照存在但本房没有份额：当时空置/未关联，不能事后补摊
		}
		if share.Amount <= 0 {
			continue
		}
		var rec CustomMeterReading
		var recPtr *CustomMeterReading
		if err := db.Where("meter_id = ? AND period = ? AND org_id = ?", alloc.MeterID, period, room.LedgerID).First(&rec).Error; err == nil {
			recPtr = &rec
		}
		detail := customMeterChargeDetail(alloc.Unit, alloc.Price, len(alloc.RoomIDs) > 1, alloc.SplitByHead,
			len(alloc.RoomIDs), alloc.TotalHeads, share.Heads, recPtr)
		name := alloc.Name
		if name == "" {
			name = "自定义表"
		}
		items = append(items, BillItem{
			FeeKey: customMeterBillKey(CustomMeter{ID: alloc.MeterID}),
			Name:   name, Kind: feeKindMeter, Amount: round2(share.Amount), Cycle: payCycleMonthly, Detail: detail,
		})
	}

	// 2) 再处理尚未固定快照的当前启用表（预览或首次建房）。
	var meters []CustomMeter
	if err := db.Where("org_id = ? AND enabled = ?", room.LedgerID, true).
		Order("sort ASC, id ASC").Find(&meters).Error; err != nil {
		return items
	}
	for _, m := range meters {
		if snapshotMeters[m.ID] {
			continue
		}
		related := (!m.isShared() && m.RoomID == room.ID) || (m.isShared() && containsUint(m.RoomIDs, room.ID))
		if !related {
			continue
		}
		var rec CustomMeterReading
		if err := db.Where("meter_id = ? AND period = ? AND org_id = ?", m.ID, period, room.LedgerID).First(&rec).Error; err != nil {
			continue
		}
		total := rec.readingAmount(m.Price)
		if total <= 0 {
			continue
		}
		amount := customMeterAllocationAmounts(db, m, total)[room.ID]
		if amount <= 0 {
			continue
		}
		totalHeads, heads := 0, 0
		if m.isShared() {
			for _, rid := range m.RoomIDs {
				h := int(roomHeadCount(db, m.LedgerID, rid))
				if h > 0 {
					totalHeads += h
				}
				if rid == room.ID {
					heads = h
				}
			}
		}
		detail := customMeterChargeDetail(m.Unit, m.Price, m.isShared(), m.SplitByHead,
			len(m.RoomIDs), totalHeads, heads, &rec)
		items = append(items, BillItem{
			FeeKey: customMeterBillKey(m), Name: m.Name, Kind: feeKindMeter,
			Amount: round2(amount), Cycle: payCycleMonthly, Detail: detail,
		})
	}
	return items
}

// customMeterBillKey 自定义表在账单明细里的稳定唯一 key。
func customMeterBillKey(m CustomMeter) string {
	return "custom_meter_" + strconv.FormatUint(uint64(m.ID), 10)
}

func containsUint(list []uint, v uint) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// customMeterAllocationShareView 分摊快照里的单个房间（带房号，前端不用再查）。
type customMeterAllocationShareView struct {
	RoomID uint    `json:"room_id"`
	RoomNo string  `json:"room_no"`
	Amount float64 `json:"amount"`
	Heads  int     `json:"heads"`
}

// customMeterAllocationView 自定义表某账期的分摊快照（issue #19 抄表页展示人头数据）。
type customMeterAllocationView struct {
	CustomMeterAllocation
	Shares []customMeterAllocationShareView `json:"shares"`
}

func handleCustomMeterAllocationList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, empty := scopeLedger(db.Model(&CustomMeterAllocation{}), c)
		if empty {
			response.Success(c, []customMeterAllocationView{})
			return
		}
		if v := strings.TrimSpace(c.Query("meter_id")); v != "" {
			query = query.Where("meter_id = ?", utils.Atoi(v, 0))
		}
		if v := strings.TrimSpace(c.Query("period")); v != "" {
			query = query.Where("period = ?", v)
		}
		var allocs []CustomMeterAllocation
		if err := query.Order("period DESC, id DESC").Limit(500).Find(&allocs).Error; err != nil {
			response.ErrorInternal(c, "读取分摊快照失败")
			return
		}
		if len(allocs) == 0 {
			response.Success(c, []customMeterAllocationView{})
			return
		}
		rooms := map[uint]string{}
		var all []Room
		db.Select("id", "room_no").Where("org_id IN ?", ledgerIDsOf(c, db)).Find(&all)
		for _, r := range all {
			rooms[r.ID] = r.RoomNo
		}
		meterIDs := make([]uint, 0, len(allocs))
		for _, a := range allocs {
			meterIDs = append(meterIDs, a.MeterID)
		}
		var shares []CustomMeterShare
		db.Where("org_id IN ? AND meter_id IN ?", ledgerIDsOf(c, db), meterIDs).Find(&shares)
		byMeterPeriod := map[string][]customMeterAllocationShareView{}
		for _, s := range shares {
			key := strconv.FormatUint(uint64(s.MeterID), 10) + "|" + s.Period
			byMeterPeriod[key] = append(byMeterPeriod[key], customMeterAllocationShareView{
				RoomID: s.RoomID, RoomNo: rooms[s.RoomID], Amount: s.Amount, Heads: s.Heads,
			})
		}
		rows := make([]customMeterAllocationView, 0, len(allocs))
		for _, a := range allocs {
			row := customMeterAllocationView{CustomMeterAllocation: a}
			row.Shares = byMeterPeriod[strconv.FormatUint(uint64(a.MeterID), 10)+"|"+a.Period]
			if row.Shares == nil {
				row.Shares = []customMeterAllocationShareView{}
			}
			sort.Slice(row.Shares, func(i, j int) bool { return row.Shares[i].RoomID < row.Shares[j].RoomID })
			rows = append(rows, row)
		}
		response.Success(c, rows)
	}
}
