// rooms.go — 房源 CRUD 与删除保护。
package rental

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"smallgo/server/audit"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type tenantBrief struct {
	ID    uint   `json:"id"`
	Name  string `json:"name"`
	Phone string `json:"phone"`
}

// roomView 是房源的出参视图：附加当前在租租户、是否已有账单与最近一张
// 账单的账期（前端据此判断季付房本月是否应出账），以及该房当前生效的
// 计费与缴费设置（来自在租租户 → 全局默认，见 billing.go）。
type roomView struct {
	Room
	CurrentTenants []tenantBrief `json:"current_tenants"`
	HasBills       bool          `json:"has_bills"`
	LastBillPeriod string        `json:"last_bill_period"`
	Billing        billingView   `json:"billing"`
	// PhotoCount 房源照片张数（列表页显示入口，详情弹窗里再按房间取全量）。
	PhotoCount int64 `gorm:"-" json:"photo_count"`
}

// billingView 是房间生效计费设置的出参形态。两个"该方式下的金额"都给出，
// 便于前端在账单里临时切换计费方式时按配置金额预填（与 waterAmountForMode 同口径）。
// ExcludedFees 是该房生效的"不参与计费项目"（租户勾选），前端据此在
// 开票/编辑界面禁用对应项目并按 0 预估费用。
type billingView struct {
	WaterMode       string  `json:"water_mode"`        // meter 按吨 / monthly 包月
	WaterAmount     float64 `json:"water_amount"`      // 当前生效方式下的金额：按吨=元/吨；包月=元/月
	WaterMeterPrice float64 `json:"water_meter_price"` // 按吨口径的金额（租户 → 全局默认）
	WaterMonthlyFee float64 `json:"water_monthly_fee"` // 包月口径的金额（租户 → 全局默认）
	PayCycle        string  `json:"pay_cycle"`         // monthly 月付 / quarterly 季付
	// CycleBilling 整单按缴费周期出账（2026-12-01 粉丝反馈）：该房是否每个
	// 缴费周期只出一张单（季付房每 3 个月一张，水电也按周期抄）。
	CycleBilling bool     `json:"cycle_billing"`
	PayDay       int      `json:"pay_day"`       // 1-28；0=不提醒
	RemindDays   int      `json:"remind_days"`   // 0-30
	ExcludedFees []string `json:"excluded_fees"` // 不参与计费的项目 key（空=全部参与）
}

// maxRoomAddressRunes / maxRoomAreaSize 是定位地址与建筑面积的校验上限（2026-10-20
// 房东需求），表单（validateRoomRequest）与 CSV 导入（importRoomRow）共用一个口径。
// 面积上限 100000 ㎡ 是防呆：真实住宅不可能到十万平，挡掉把平方尺/亩当㎡填这类单位错误。
const (
	maxRoomAddressRunes = 200
	maxRoomAreaSize     = 100000.0
	roomHouseTypeEstate = "estate"
	roomHouseTypeRural  = "rural"
)

type roomRequest struct {
	Community            string  `json:"community"` // 小区（单小区可留空）
	RoomNo               string  `json:"room_no" binding:"required"`
	Building             string  `json:"building"`
	Unit                 string  `json:"unit"`
	Floor                string  `json:"floor"`
	HouseType            string  `json:"house_type"`
	HouseStyle           string  `json:"house_style"` // 兼容旧客户端
	DefaultRent          float64 `json:"default_rent"`
	DefaultSanitationFee float64 `json:"default_sanitation_fee"`
	DefaultManagementFee float64 `json:"default_management_fee"`
	ElecPrice            float64 `json:"elec_price"`
	GasPrice             float64 `json:"gas_price"`
	// 峰谷分时电价（分表双寄存器）：ElecTou 开启后抄表按峰/谷两路录，各自计价。
	// 峰/谷单价 0 = 跟随台账/系统默认；底数仅首次 TOU 开账前衔接用。
	ElecTou           bool     `json:"elec_tou"`
	ElecPeakPrice     float64  `json:"elec_peak_price"`
	ElecValleyPrice   float64  `json:"elec_valley_price"`
	InitialWater      float64  `json:"initial_water"`
	InitialElec       float64  `json:"initial_elec"`
	InitialGas        float64  `json:"initial_gas"`
	InitialElecPeak   float64  `json:"initial_elec_peak"`
	InitialElecValley float64  `json:"initial_elec_valley"`
	Tags              []string `json:"tags"`
	// 定位地址与建筑面积（2026-10-20 房东需求）：都是选填，校验见 validateRoomRequest
	// （地址 ≤200 字；面积 0=未填，上限 100000 ㎡，挡掉单位填错这类明显脏数据）。
	Address  string  `json:"address"`
	AreaSize float64 `json:"area_size"`
	Notes    string  `json:"notes"`
	// 房东姓名与联系电话（选填）
	LandlordName  string `json:"landlord_name"`
	LandlordPhone string `json:"landlord_phone"`
	// 介绍费（见 referral.go）：由 normalizeReferral 按平台策略归一化后落库
	ReferralMode  string  `json:"referral_mode"`
	ReferralValue float64 `json:"referral_value"`
}

// BeforeCreate 保证所有新建路径（API、导入、申请审核自动建房等）默认使用小区形态。
func (r *Room) BeforeCreate(*gorm.DB) error {
	if strings.TrimSpace(r.HouseType) == "" {
		r.HouseType = roomHouseTypeEstate
	}
	return nil
}

// migrateRoomHouseTypes 把旧 house_style 复制到 house_type，再为仍无类型的旧行
// 按位置信息回填：位置全空视为乡村，其余视为小区；已有 house_type 不覆盖。
func migrateRoomHouseTypes(db *gorm.DB) error {
	if err := db.Exec(`UPDATE rooms SET house_type = house_style WHERE (house_type IS NULL OR house_type = '') AND house_style IS NOT NULL AND house_style <> ''`).Error; err != nil {
		return err
	}
	emptyType := "(house_type IS NULL OR house_type = '')"
	emptyLocation := "(TRIM(COALESCE(building, '')) = '' AND TRIM(COALESCE(unit, '')) = '' AND TRIM(COALESCE(floor, '')) = '')"
	if err := db.Model(&Room{}).Where(emptyType+" AND "+emptyLocation).
		Update("house_type", roomHouseTypeRural).Error; err != nil {
		return err
	}
	return db.Model(&Room{}).Where(emptyType).Update("house_type", roomHouseTypeEstate).Error
}

func setupRoomRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 读用并集口径（任一台账能看即可进页面，数据范围由 handler 按 ledger 收窄）；
	// 写必须用单台账口径（本次请求指定的那个台账要达到档位），否则在 A 台账的
	// full 会被并集带进 B 台账的写判定，等于跨台账越权。
	view := requireModule(db, ModuleRooms, PermView)
	edit := requireLedgerModule(db, ModuleRooms, PermEdit)
	full := requireLedgerModule(db, ModuleRooms, PermFull)
	api.GET("/rental/rooms", view, handleRoomList(db))
	api.POST("/rental/rooms", edit, handleRoomCreate(db))
	api.PUT("/rental/rooms/:id", edit, handleRoomUpdate(db))
	api.DELETE("/rental/rooms/:id", full, handleRoomDelete(db))
	// 批量删除/归档/恢复（2026-12-25）：勾选多间一次处理，逐条走与单条相同的条件。
	api.POST("/rental/rooms/batch-delete", full, handleRoomBatchDelete(db))
	api.POST("/rental/rooms/batch-archive", full, handleRoomBatchSetArchived(db, true))
	api.POST("/rental/rooms/batch-restore", full, handleRoomBatchSetArchived(db, false))
	// 归档/恢复：权限与删除同档（full）。有历史账单的房源走归档，不再硬删。
	api.POST("/rental/rooms/:id/archive", full, handleRoomArchive(db))
	api.POST("/rental/rooms/:id/restore", full, handleRoomRestore(db))
	// 房源级收据字段覆盖：与编辑房源同权；读取也要编辑档（与租户级覆盖同口径）。
	api.GET("/rental/rooms/:id/receipt-settings", edit, handleGetRoomReceiptSettings(db))
	api.PUT("/rental/rooms/:id/receipt-settings", edit, handlePutRoomReceiptSettings(db))
	api.DELETE("/rental/rooms/:id/receipt-settings", edit, handleDeleteRoomReceiptSettings(db))
}

func currentUserID(c *gin.Context) uint {
	return c.GetUint("userID")
}

func roomListQuery(db *gorm.DB, c *gin.Context) (*gorm.DB, bool) {
	// v0.6.0：只列本次请求可见台账内的房源。
	query, empty := scopeRoomQuery(db.Model(&Room{}), c)
	if empty {
		return query, true
	}
	query = applyRoomDimensionFilters(db, c, query, "")
	if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
		like := "%" + keyword + "%"
		// 关键字同时匹配位置信息（房号/小区/楼栋/单元）、标签与该房在租租户姓名。
		// 子查询里的 tenants 也必须限定同一批台账：否则房号能命中别的台账
		// 的在租租户名，从而把本台账的房「漏」出去（列表口径不一致）。
		query = query.Where(
			"(room_no LIKE ? OR community LIKE ? OR building LIKE ? OR unit LIKE ? OR tags LIKE ? OR id IN (SELECT room_id FROM tenants WHERE active = ? AND name LIKE ? AND org_id IN ?))",
			like, like, like, like, like, true, like, visibleLedgerIDs(c))
	}
	if tag := strings.TrimSpace(c.Query("tag")); tag != "" {
		// 标签筛选：tags 存的是 JSON 数组，按 "标签" 带引号精确命中，
		// 避免「精装」命中「精装修」的子串误配
		query = query.Where("tags LIKE ?", "%\""+tag+"\"%")
	}
	houseType := strings.TrimSpace(c.Query("house_type"))
	if houseType == "" {
		houseType = strings.TrimSpace(c.Query("house_style"))
	}
	if houseType != "" {
		query = query.Where("house_type = ?", houseType)
	}
	if roomID := utils.Atoi(c.Query("room_id"), 0); roomID > 0 {
		query = query.Where("id = ?", roomID)
	}
	status := strings.TrimSpace(c.Query("status"))
	if status == "archived" {
		query = query.Where("COALESCE(archived, 0) = ?", true)
	} else {
		// 归档房源默认从列表/下拉里隐藏（包含选租户、开票等所有取数入口）。
		query = query.Where("COALESCE(archived, 0) = ?", false)
		if status == "occupied" || status == "vacant" {
			op := "IN"
			if status == "vacant" {
				op = "NOT IN"
			}
			query = query.Where("id "+op+" (SELECT room_id FROM tenants WHERE active = ? AND org_id IN ?)",
				true, visibleLedgerIDs(c))
		}
	}
	return query, false
}

func handleRoomList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, pageSize := utils.NormalizePage(utils.Atoi(c.Query("page"), 1), utils.Atoi(c.Query("pageSize"), 20))
		query, empty := roomListQuery(db, c)
		if empty {
			response.SuccessPage(c, []roomView{}, 0, page, pageSize)
			return
		}

		var total int64
		if err := query.Count(&total).Error; err != nil {
			response.ErrorInternal(c, "查询房源失败")
			return
		}

		rooms := make([]Room, 0)
		order := buildListOrder(map[string]string{
			"room_no":                "room_no",
			"community":              "community",
			"building":               "building",
			"house_type":             "house_type",
			"default_rent":           "default_rent",
			"default_sanitation_fee": "default_sanitation_fee",
			"default_management_fee": "default_management_fee",
			"elec_price":             "elec_price",
			"gas_price":              "gas_price",
			"created_at":             "created_at",
			"updated_at":             "updated_at",
		}, "room_no ASC", "id ASC", c.Query("sort"), c.Query("order"))
		if err := query.Order(order).
			Offset(utils.Offset(page, pageSize)).Limit(pageSize).
			Find(&rooms).Error; err != nil {
			response.ErrorInternal(c, "查询房源失败")
			return
		}

		items := buildRoomViews(db, rooms)
		fillRoomPhotoCounts(db, c, items)
		response.SuccessPage(c, items, total, page, pageSize)
	}
}

// fillRoomPhotoCounts 一次分组查询补上本页每间房的照片张数。
// 放在列表层单独做一次 GROUP BY：批量房源视图负责租户/账单/计费，照片计数
// 独立聚合，避免把可选的照片统计塞进每个房间的构建流程。
func fillRoomPhotoCounts(db *gorm.DB, c *gin.Context, items []roomView) {
	if len(items) == 0 {
		return
	}
	roomIDs := make([]uint, 0, len(items))
	for i := range items {
		roomIDs = append(roomIDs, items[i].ID)
	}
	type photoCount struct {
		RoomID uint
		N      int64
	}
	counts := make([]photoCount, 0)
	pq, _ := scopeLedger(db.Model(&RoomPhoto{}), c)
	pq.Select("room_id, count(*) AS n").Where("room_id IN ?", roomIDs).
		Group("room_id").Scan(&counts)
	byRoom := map[uint]int64{}
	for _, pc := range counts {
		byRoom[pc.RoomID] = pc.N
	}
	for i := range items {
		items[i].PhotoCount = byRoom[items[i].ID]
	}
}

func buildRoomView(db *gorm.DB, r Room) roomView {
	return buildRoomViews(db, []Room{r})[0]
}

func handleRoomCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req roomRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "房号不能为空")
			return
		}
		if msg := validateRoomRequest(&req); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		referralMode, referralValue, refMsg := normalizeReferral(db, req.ReferralMode, req.ReferralValue, req.DefaultRent)
		if refMsg != "" {
			response.ErrorBadRequest(c, refMsg)
			return
		}
		req.RoomNo = strings.TrimSpace(req.RoomNo)

		// 写入目标台账：由 resolveLedger 依 ?ledger_id 解析（未解析到则写路由的
		// requireLedgerModule 已挡下）。取不到时明确报错，不猜、不落到 0 号台账。
		writeLedger, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}

		// 共享后 (小区, 房号) 在同一台账内唯一，先查重再落库（唯一索引由迁移
		// 管理，不能只依赖约束报错）。查重必须限定本次写入的台账：别的台账
		// 有同名房号不该挡住建档。
		var dup int64
		// 2026-12-02（issue #7）：唯一键含楼栋/单元，同小区不同楼可同房号。
		db.Model(&Room{}).Where("community = ? AND building = ? AND unit = ? AND room_no = ? AND org_id = ?",
			strings.TrimSpace(req.Community), strings.TrimSpace(req.Building), strings.TrimSpace(req.Unit), req.RoomNo, writeLedger).Count(&dup)
		if dup > 0 {
			response.ErrorBadRequest(c, "房号已存在")
			return
		}

		// UserID 是「录入人」戳（谁创建的房源），只作溯源；数据归属看 LedgerID。
		// 介绍费按平台策略归一化（off 时忽略、min 时校验下限），再统一落库
		req.ReferralMode, req.ReferralValue = referralMode, referralValue
		room := Room{
			UserID: currentUserID(c), LedgerID: writeLedger,
			Community: strings.TrimSpace(req.Community), RoomNo: req.RoomNo,
		}
		applyRoomRequest(&room, &req)
		if err := db.Create(&room).Error; err != nil {
			if isDuplicateKey(err) {
				response.ErrorBadRequest(c, "房号已存在")
				return
			}
			response.ErrorInternal(c, "创建房源失败")
			return
		}
		response.Success(c, room)
	}
}

func handleRoomUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		room, ok := findUserRoom(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleRooms, PermEdit) {
			return
		}
		// 编辑只允许写入本次请求指定的台账：?ledger_id 有值时必须与房源台账一致，
		// 否则「改着 A 台账的房，写请求带的是 B 台账」会绕过台账边界。
		if writeLedger, ok := writeLedgerID(c); !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		} else if room.LedgerID != writeLedger {
			response.ErrorNotFound(c, "房源不存在")
			return
		}
		var req roomRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "房号不能为空")
			return
		}
		if strings.TrimSpace(req.HouseType) == "" && strings.TrimSpace(req.HouseStyle) == "" {
			req.HouseType = room.HouseType
			if strings.TrimSpace(req.HouseType) == "" {
				req.HouseType = room.HouseStyle
			}
		}
		if msg := validateRoomRequest(&req); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		referralMode, referralValue, refMsg := normalizeReferral(db, req.ReferralMode, req.ReferralValue, req.DefaultRent)
		if refMsg != "" {
			response.ErrorBadRequest(c, refMsg)
			return
		}
		req.ReferralMode, req.ReferralValue = referralMode, referralValue
		req.RoomNo = strings.TrimSpace(req.RoomNo)

		room.Community = strings.TrimSpace(req.Community)
		room.RoomNo = req.RoomNo
		applyRoomRequest(room, &req)
		if err := db.Save(room).Error; err != nil {
			if isDuplicateKey(err) {
				response.ErrorBadRequest(c, "房号已存在")
				return
			}
			response.ErrorInternal(c, "保存房源失败")
			return
		}
		response.Success(c, room)
	}
}

// handleRoomDelete 删除房源。存在账单时拒绝（保护台账完整性），
// 存在在租租户时提示先退租。
func handleRoomDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		room, ok := findUserRoom(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleRooms, PermFull) {
			return
		}
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			return deleteRoomInTx(tx, room)
		})
		if err != nil {
			handleDeleteTransactionError(c, "房源不存在", "删除房源失败", err)
			return
		}
		flushFileCleanupOutbox(db)
		response.Success(c, nil)
	}
}

// deleteRoomInTx 在事务内执行单间房源的删除与全部保护判断。
// 单条删除与批量删除共用，保证两条路径的「能不能删」永远一致。
func deleteRoomInTx(tx *gorm.DB, room *Room) error {
	var current Room
	if err := tx.First(&current, room.ID).Error; err != nil {
		return err
	}
	if current.LedgerID != room.LedgerID {
		return errDeleteTargetChanged
	}
	var bills int64
	// 账单按 room_id 统计：room_id 全局唯一，跨台账孤儿行不可能挂到
	// 本房源的 id 上，因此不需要再按台账收窄。
	if err := tx.Model(&Bill{}).Where("room_id = ?", current.ID).Count(&bills).Error; err != nil {
		return err
	}
	if bills > 0 {
		return &tenantDeleteProtectionError{message: "该房源存在账单记录，不能删除；如需清理请先删除相关账单，或改为归档"}
	}
	var activeTenants int64
	tq := tx.Model(&Tenant{}).Where("room_id = ? AND active = ?", current.ID, true)
	if ledgerColumnReady(tx, "tenants") {
		tq = tq.Where("org_id = ?", current.LedgerID)
	}
	if err := tq.Count(&activeTenants).Error; err != nil {
		return err
	}
	if activeTenants > 0 {
		return &tenantDeleteProtectionError{message: "该房源仍有在租租户，请先办理退租"}
	}

	// 历史租户的合同、资料附件与申请照片随档案一起清理；押金凭证或结算单
	// 存在时整笔删除被保护，避免把财务证据一起级联删掉。
	hq := tx.Model(&Tenant{}).Where("room_id = ?", current.ID)
	if ledgerColumnReady(tx, "tenants") {
		hq = hq.Where("org_id = ?", current.LedgerID)
	}
	var histTenants []Tenant
	if err := hq.Find(&histTenants).Error; err != nil {
		return err
	}
	for i := range histTenants {
		if err := deleteTenantDependenciesTx(tx, &histTenants[i]); err != nil {
			return err
		}
	}
	if err := tx.Where("room_id = ? AND org_id = ?", current.ID, current.LedgerID).Delete(&Tenant{}).Error; err != nil {
		return err
	}
	if err := deleteRoomMeterPhotos(tx, current.ID, current.LedgerID); err != nil {
		return err
	}
	if err := deleteRoomPhotos(tx, current.ID, current.LedgerID); err != nil {
		return err
	}
	result := tx.Delete(&current)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errDeleteTargetChanged
	}
	return nil
}

// handleRoomBatchDelete 批量删除房源：逐间走 deleteRoomInTx 的保护判断，
// 有账单/有在租租户/历史租户受保护的房源记录原因并跳过，其余在同一事务内删除。
func handleRoomBatchDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ids, ok := bindBatchIDs(c, "请选择要删除的房源")
		if !ok {
			return
		}
		var rooms []Room
		query, empty := scopeLedger(db.Where("id IN ?", ids), c)
		if !empty {
			if err := query.Find(&rooms).Error; err != nil {
				response.ErrorInternal(c, "查询房源失败")
				return
			}
		}
		byID := make(map[uint]Room, len(rooms))
		for _, r := range rooms {
			byID[r.ID] = r
		}
		// 权限按对象所属台账在事务外先复核一遍（与 requireLedgerWrite 同口径）。
		permReason := make(map[uint]string, len(rooms))
		for _, r := range rooms {
			permReason[r.ID] = batchLedgerPermReason(db, c, r.LedgerID, ModuleRooms, PermFull)
		}
		res := newBatchResult(len(ids))
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			for _, id := range ids {
				room, exists := byID[id]
				if !exists {
					res.addFailure(id, "", "房源不存在或无权操作")
					continue
				}
				name := roomLocationLabel(room)
				if reason := permReason[id]; reason != "" {
					res.addFailure(id, name, reason)
					continue
				}
				if err := deleteRoomInTx(tx, &room); err != nil {
					if reason, handled := batchBusinessReason(err); handled {
						res.addFailure(id, name, reason)
						continue
					}
					return err
				}
				res.addSuccess(id)
			}
			return nil
		})
		if err != nil {
			logger.Error("批量删除房源失败: %v", err)
			response.ErrorInternal(c, "批量删除房源失败")
			return
		}
		flushFileCleanupOutbox(db)
		audit.Log(db, c, "rental_room_batch_delete", "room", 0,
			fmt.Sprintf("批量删除房源：共 %d 间，成功 %d 间，未删除 %d 间；请求 ID：%v", res.Total, res.Success, len(res.Failed), ids))
		response.Success(c, res)
	}
}

// handleRoomBatchSetArchived 批量归档 / 批量恢复：与单条同一套条件
// （归档要无在租租户，恢复要没有同位置同房号的新房源），逐间处理并汇总。
func handleRoomBatchSetArchived(db *gorm.DB, archived bool) gin.HandlerFunc {
	action := "归档"
	if !archived {
		action = "恢复"
	}
	return func(c *gin.Context) {
		ids, ok := bindBatchIDs(c, fmt.Sprintf("请选择要%s的房源", action))
		if !ok {
			return
		}
		var rooms []Room
		query, empty := scopeLedger(db.Where("id IN ?", ids), c)
		if !empty {
			if err := query.Find(&rooms).Error; err != nil {
				response.ErrorInternal(c, "查询房源失败")
				return
			}
		}
		byID := make(map[uint]Room, len(rooms))
		for _, r := range rooms {
			byID[r.ID] = r
		}
		permReason := make(map[uint]string, len(rooms))
		for _, r := range rooms {
			permReason[r.ID] = batchLedgerPermReason(db, c, r.LedgerID, ModuleRooms, PermFull)
		}
		res := newBatchResult(len(ids))
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			for _, id := range ids {
				room, exists := byID[id]
				if !exists {
					res.addFailure(id, "", "房源不存在或无权操作")
					continue
				}
				name := roomLocationLabel(room)
				if reason := permReason[id]; reason != "" {
					res.addFailure(id, name, reason)
					continue
				}
				if err := setRoomArchivedInTx(tx, &room, archived); err != nil {
					if reason, handled := batchBusinessReason(err); handled {
						res.addFailure(id, name, reason)
						continue
					}
					return err
				}
				res.addSuccess(id)
			}
			return nil
		})
		if err != nil {
			logger.Error("批量%s房源失败: %v", action, err)
			response.ErrorInternal(c, "批量"+action+"房源失败")
			return
		}
		auditAction := "rental_room_batch_archive"
		if !archived {
			auditAction = "rental_room_batch_restore"
		}
		audit.Log(db, c, auditAction, "room", 0,
			fmt.Sprintf("批量%s房源：共 %d 间，成功 %d 间，未处理 %d 间；请求 ID：%v", action, res.Total, res.Success, len(res.Failed), ids))
		response.Success(c, res)
	}
}

// handleRoomArchive / handleRoomRestore 归档与恢复（2026-12-15 粉丝反馈）。
// 有历史账单的房源硬删会带走资金证据，所以旧逻辑一律拦下；但解除合作后
// 一直堆在列表里也不是办法——归档让它在默认列表/下拉里消失，数据不动，
// 随时可以恢复，历史账单、收款流水、抄表仍可照常查询。
func handleRoomArchive(db *gorm.DB) gin.HandlerFunc { return handleRoomSetArchived(db, true) }
func handleRoomRestore(db *gorm.DB) gin.HandlerFunc { return handleRoomSetArchived(db, false) }

func handleRoomSetArchived(db *gorm.DB, archived bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		room, ok := findUserRoom(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleRooms, PermFull) {
			return
		}
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			return setRoomArchivedInTx(tx, room, archived)
		})
		if err != nil {
			handleDeleteTransactionError(c, "房源不存在", "更新房源归档状态失败", err)
			return
		}
		response.Success(c, gin.H{"archived": archived})
	}
}

// setRoomArchivedInTx 在事务内归档或恢复房源，单条与批量共用。
func setRoomArchivedInTx(tx *gorm.DB, room *Room, archived bool) error {
	var current Room
	if err := tx.First(&current, room.ID).Error; err != nil {
		return err
	}
	if current.LedgerID != room.LedgerID {
		return errDeleteTargetChanged
	}
	if archived {
		var activeTenants int64
		if err := tx.Model(&Tenant{}).Where("room_id = ? AND active = ?", current.ID, true).Count(&activeTenants).Error; err != nil {
			return err
		}
		if activeTenants > 0 {
			return &tenantDeleteProtectionError{message: "该房源仍有在租租户，请先办理退租后再归档"}
		}
	} else {
		// 同台账同位置房号唯一：恢复前先查有没有被后来新建的房源占了位。
		var dup int64
		if err := tx.Model(&Room{}).Where(
			"id <> ? AND org_id = ? AND community = ? AND building = ? AND unit = ? AND room_no = ?",
			current.ID, current.LedgerID, current.Community, current.Building, current.Unit, current.RoomNo,
		).Count(&dup).Error; err != nil {
			return err
		}
		if dup > 0 {
			return &tenantDeleteProtectionError{message: "已有同小区、同楼栋、同单元同房号的其他房源，无法恢复"}
		}
	}
	if current.Archived == archived {
		return nil // 幂等：已归档再点归档、已恢复再点恢复都按成功
	}
	updates := map[string]interface{}{"archived": archived, "archived_at": nil}
	if archived {
		now := time.Now()
		updates["archived_at"] = &now
	}
	res := tx.Model(&Room{}).Where("id = ?", current.ID).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errDeleteTargetChanged
	}
	return nil
}

// validateRoomRequest 校验房源入参，返回空串表示通过。
// 水费计费方式与缴费周期自 v0.2.3 起在租户上设置（见 tenants.go），
// 房源只校验默认租金/费用与抄表底数不能为负。
func validateRoomRequest(req *roomRequest) string {
	req.HouseType = strings.TrimSpace(req.HouseType)
	if req.HouseType == "" {
		req.HouseType = strings.TrimSpace(req.HouseStyle)
	}
	if req.HouseType == "" {
		req.HouseType = roomHouseTypeEstate
	}
	if req.HouseType != roomHouseTypeEstate && req.HouseType != roomHouseTypeRural {
		return "房源类型必须为 estate 或 rural"
	}
	if req.DefaultRent < 0 || req.DefaultSanitationFee < 0 || req.DefaultManagementFee < 0 {
		return "默认租金与费用不能为负数"
	}
	if req.ElecPrice < 0 || req.GasPrice < 0 {
		return "电费/燃气单价不能为负数"
	}
	if req.ElecPeakPrice < 0 || req.ElecValleyPrice < 0 {
		return "峰时/谷时电价不能为负数"
	}
	if req.InitialWater < 0 || req.InitialElec < 0 || req.InitialGas < 0 ||
		req.InitialElecPeak < 0 || req.InitialElecValley < 0 {
		return "抄表底数不能为负数"
	}
	// 定位地址与面积（2026-10-20 房东需求）：都选填，填了就要合理——
	// 地址限 200 字防粘贴整段公告；面积 0=未填，上限 100000 ㎡挡掉把
	// 平方尺/亩当㎡填这类单位错误（真实住宅不可能到十万平）。
	if len([]rune(strings.TrimSpace(req.Address))) > maxRoomAddressRunes {
		return "定位地址不能超过 200 字"
	}
	if req.AreaSize < 0 || req.AreaSize > maxRoomAreaSize {
		return "建筑面积必须在 0~100000 ㎡ 之间（0 表示未填）"
	}
	// 房东姓名与电话都是选填，但填了就要像样：姓名不超 30 字、电话走与登记链接
	// 同一套宽松规则（允许座机与分隔符），避免存进打不通的号码。
	if len([]rune(strings.TrimSpace(req.LandlordName))) > 30 {
		return "房东姓名不能超过 30 个字"
	}
	if phone := strings.TrimSpace(req.LandlordPhone); phone != "" && !applyPhoneRe.MatchString(phone) {
		return "房东联系电话格式不正确"
	}
	return ""
}

func applyRoomRequest(room *Room, req *roomRequest) {
	// 介绍费由调用方 normalizeReferral 归一化后塞进 req（见 handleRoomCreate/Update），
	// 所以这里直接落库；未归一化时 req 里是原值，由调用方保证。
	room.ReferralMode = req.ReferralMode
	room.ReferralValue = req.ReferralValue
	room.HouseType = req.HouseType
	room.Building = req.Building
	room.Unit = req.Unit
	room.Floor = req.Floor
	room.DefaultRent = req.DefaultRent
	room.DefaultSanitationFee = req.DefaultSanitationFee
	room.DefaultManagementFee = req.DefaultManagementFee
	room.ElecPrice = req.ElecPrice
	room.GasPrice = req.GasPrice
	room.ElecTou = req.ElecTou
	room.ElecPeakPrice = req.ElecPeakPrice
	room.ElecValleyPrice = req.ElecValleyPrice
	room.InitialWater = req.InitialWater
	room.InitialElec = req.InitialElec
	room.InitialGas = req.InitialGas
	room.InitialElecPeak = req.InitialElecPeak
	room.InitialElecValley = req.InitialElecValley
	room.Tags = normalizeTags(req.Tags)
	// 定位地址与面积：创建/更新都走这里，统一 trim（地址是自由文本，去首尾空白即可）。
	room.Address = strings.TrimSpace(req.Address)
	room.AreaSize = req.AreaSize
	room.LandlordName = strings.TrimSpace(req.LandlordName)
	room.LandlordPhone = strings.TrimSpace(req.LandlordPhone)
	room.Notes = req.Notes
	// 房源上的水费/缴费字段是 0.2.2 及以前的遗留列，此处刻意不动：
	// 编辑房源不会覆盖或清掉老数据，迁移已把有效值搬到租户上。
}

func findUserRoom(db *gorm.DB, c *gin.Context) (*Room, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.ErrorBadRequest(c, "无效的房源 ID")
		return nil, false
	}
	var room Room
	// 数据共享后按 ID 直取，不再限定录入人；但必须校验台账归属，
	// 否则换个 ID 就能读到别的台账的房源。
	if err := db.First(&room, id).Error; err != nil {
		response.ErrorNotFound(c, "房源不存在")
		return nil, false
	}
	if !inLedgerScope(c, room.LedgerID) {
		response.ErrorNotFound(c, "房源不存在")
		return nil, false
	}
	return &room, true
}

// isDuplicateKey 识别 SQLite 唯一约束冲突（UNIQUE constraint failed）。
func isDuplicateKey(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique constraint")
}
