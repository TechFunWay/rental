// tenants.go — 租户 CRUD 与退租登记。
package rental

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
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

// tenantRequest 是租户登记/编辑的入参。
//
// 计费与缴费（v0.2.3 起从房源搬到租户）：water_mode / pay_cycle 留空表示
// 跟随全局默认；pay_day / remind_days 用指针区分"没传"与"显式传 0"
// （0 分别是"不提醒"与"当天提醒"），没传时存 -1（跟随全局默认）。
//
// ExcludedFees 是不参与计费的收费项目 key 列表（前端"收费项目勾选"里
// 未勾选的项）；nil/空 = 全部项目参与。IDCard 身份证号选填。
type tenantRequest struct {
	RoomID uint   `json:"room_id" binding:"required"`
	Name   string `json:"name" binding:"required"`
	Phone  string `json:"phone"`
	IDCard string `json:"id_card"`
	// Address / EmergencyContact / EmergencyPhone 是 v0.6.10 补上的租户档案字段：
	// 住址原先只存在于登记申请（转入登记后丢失），紧急联系人由租户在门户里申请、
	// 房东审核后写入。房东在登记/编辑弹窗里也直接可填可改（保留最终决定权）。
	Address          string  `json:"address"`
	EmergencyContact string  `json:"emergency_contact"`
	EmergencyPhone   string  `json:"emergency_phone"`
	MoveInDate       string  `json:"move_in_date"`
	LeaseEndDate     string  `json:"lease_end_date"` // 租约到期时间
	Deposit          float64 `json:"deposit"`        // 押金合计（元）
	// DepositItems 押金明细（issue #9）：填了明细时 Deposit 由明细求和覆盖，
	// 支持「租房押金 / 钥匙押金 / 水电押金」分开记、退租逐笔核对。
	DepositItems []DepositItem `json:"deposit_items"`
	// BillingAnchorDay 出账日锚点（1-28）。不传或传 0 时自动取入住日的「日」，
	// 让「10 月 16 号入住 → 每月 16 号出账」开箱即用。
	BillingAnchorDay int `json:"billing_anchor_day"`
	// 入住时的水电煤气表底数（Gitee issue IKW41H 需求 7），0 = 没填。
	InitWater       float64 `json:"init_water"`
	InitElec        float64 `json:"init_elec"`
	InitGas         float64 `json:"init_gas"`
	WaterMode       string  `json:"water_mode"`
	WaterPrice      float64 `json:"water_price"`
	WaterMonthlyFee float64 `json:"water_monthly_fee"`
	PayCycle        string  `json:"pay_cycle"`
	// CycleBilling 整单按缴费周期出账（2026-12-01 粉丝反馈）：勾选后该房的
	// 账单改成每个缴费周期一张（季付每 3 个月一张），水电读数与包月水费
	// 都按这个周期算，提醒也只在周期到期前出现。默认不勾选，行为不变。
	CycleBilling bool     `json:"cycle_billing"`
	PayDay       *int     `json:"pay_day"`
	RemindDays   *int     `json:"remind_days"`
	ExcludedFees []string `json:"excluded_fees"`
	// 租户级计费覆盖：字段没传 = 保留原值；JSON null = 清除覆盖；数字 0 = 明确免费。
	// 普通 *float64 无法区分 omitted 与 null，因此用带 Set 标记的可空数字类型。
	RentOverride            nullableFloat64 `json:"rent_override"`
	SanitationFeeOverride   nullableFloat64 `json:"sanitation_fee_override"`
	ManagementFeeOverride   nullableFloat64 `json:"management_fee_override"`
	ElecPriceOverride       nullableFloat64 `json:"elec_price_override"`
	GasPriceOverride        nullableFloat64 `json:"gas_price_override"`
	ElecPeakPriceOverride   nullableFloat64 `json:"elec_peak_price_override"`
	ElecValleyPriceOverride nullableFloat64 `json:"elec_valley_price_override"`
	Tags                    []string        `json:"tags"`
	// ApplicationID 选填：由「租客自助登记」转入登记时带上，租户创建成功后
	// 服务端把申请标记为已入库并转移身份证照片到资料附件。
	ApplicationID uint   `json:"application_id"`
	Notes         string `json:"notes"`
	// Members 住户成员（选填）：登记/编辑租户表单里「入住成员」那一列，与租户
	// **一起保存**（一个事务）。带 id 的改、不带 id 的新增、数组里没有的删除；
	// 字段不出现时不动成员（老客户端与接口调用方不受影响）。
	Members []memberRequest `json:"members"`
	// CreateFirstBill 登记时立即生成首期账单（2026-11-18 粉丝需求：入住登记
	// 之后没有待缴费订单，房租和押金要开单收）。true 时与租户同事务建一张
	// 首期账单，账期取入住日期所在月（没填则当前月），押金走 firstBillDeposit
	// 的「该房首张账单」口径一并计入。同房同月已有账单则跳过、不报错（幂等）。
	// 只在**新建**租户时生效；编辑请求里出现也忽略——补账走账单页。
	// 需要请求人在该台账同时有账单模块操作档（见 handleTenantCreate）。
	CreateFirstBill bool `json:"create_first_bill"`
}

// nullableFloat64 表达三态：未设置（Set=false）、显式 null（Set=true/Value=nil）、
// 显式数字（Set=true/Value 非 nil）。旧客户端不传字段时不会清掉已有覆盖。
type nullableFloat64 struct {
	Set   bool
	Value *float64
}

func (n *nullableFloat64) UnmarshalJSON(data []byte) error {
	n.Set = true
	if strings.TrimSpace(string(data)) == "null" {
		n.Value = nil
		return nil
	}
	var value float64
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	n.Value = &value
	return nil
}

func applyNullableFloat64(dst **float64, src nullableFloat64) {
	if src.Set {
		*dst = src.Value
	}
}

// tenantRow 是租户列表的出参视图：附加所属房源的位置标签
// （RoomNo/RoomLabel 由代码补齐，非表字段），用于区分不同小区的同房号房源；
// ContractsCount / AttachmentsCount 为该租户名下的合同与资料附件数量
// （各一条 GROUP BY 批量补齐）。
type tenantRow struct {
	Tenant
	RoomNo           string `gorm:"-" json:"room_no"`
	RoomLabel        string `gorm:"-" json:"room_label"`
	// 房源位置四字段（区域/楼栋/单元/楼层）：列表新增列与导出按勾选列显示用，
	// 与 room_label 同源（2026-12-10 用户要求导出列与列表一致、含楼栋单元楼层）。
	RoomCommunity string `gorm:"-" json:"room_community"`
	RoomBuilding  string `gorm:"-" json:"room_building"`
	RoomUnit      string `gorm:"-" json:"room_unit"`
	RoomFloor     string `gorm:"-" json:"room_floor"`
	ContractsCount   int64  `gorm:"-" json:"contracts_count"`
	AttachmentsCount int64  `gorm:"-" json:"attachments_count"`
	// CheckoutSettlementID 已确认的退租结算单；0 表示尚未生成。列表据此提供
	// 「结算单」入口，已退租但用旧接口办理的租户仍可补建结算单。
	CheckoutSettlementID uint `gorm:"-" json:"checkout_settlement_id"`
	// MembersCount 该租户名下**在住**的住户成员数（已搬离的不计），列表页据此
	// 显示「成员 n」入口；成员弹窗里才完整列出（含已搬离）。
	MembersCount int64 `gorm:"-" json:"members_count"`
	// DepositPhotosCount 该租户名下「押金单」附件的张数。押金单是实物凭证，
	// 列表与房源详情据此显示押金单入口（标签约定见 attachments.go）。
	DepositPhotosCount int64 `gorm:"-" json:"deposit_photos_count"`
}

func setupTenantRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 读并集、写单台账（详见 rooms.go 的同名说明）。
	view := requireModule(db, ModuleTenants, PermView)
	edit := requireLedgerModule(db, ModuleTenants, PermEdit)
	full := requireLedgerModule(db, ModuleTenants, PermFull)
	api.GET("/rental/tenants", view, handleTenantList(db))
	// 首期账单状态同时暴露租户与账单信息，两个模块都必须有查看权；
	// requireModule 会把可见台账逐步收窄到两者的交集。
	api.GET("/rental/tenants/:id/first-bill-status", view, requireModule(db, ModuleBills, PermView), handleFirstBillStatus(db))
	// 租户详情统计（2026-12-25）：资料 + 入住天数 + 每月账单/水电/交租记录。
	// 同时含账单与收款金额，权限与首期账单同口径：租户查看 + 账单查看。
	api.GET("/rental/tenants/:id/overview", view, requireModule(db, ModuleBills, PermView), handleTenantOverview(db))
	api.POST("/rental/tenants", edit, handleTenantCreate(db))
	api.PUT("/rental/tenants/:id", edit, handleTenantUpdate(db))
	api.POST("/rental/tenants/:id/checkout", edit, handleTenantCheckout(db))
	api.DELETE("/rental/tenants/:id", full, handleTenantDelete(db))
	// 批量删除租户（2026-12-25）：逐条走与单条相同的保护判断（退租结算单、
	// 已收款账单/流水、押金单凭证都会拦下并写明原因）。
	api.POST("/rental/tenants/batch-delete", full, handleTenantBatchDelete(db))
	// 粘贴识别（外网不通时的录入路径，见 tenant_parse.go）：解析不写库、只读档；
	// 批量入库会整批写库，按 CSV 导入同口径的单台账完全档。
	api.POST("/rental/tenants/parse-text", view, handleTenantTextParse())
	api.POST("/rental/tenants/batch", requireLedgerModule(db, ModuleTenants, PermFull), handleTenantsBatch(db))
	// 独立退租结算单：模型与路由都在新文件注册，避免挤占租户 CRUD 的职责。
	setupCheckoutSettlementRoutes(api, db)
	// 换房（转房）：一键完成旧房结算 + 资料迁移 + 新房首期按天账单。
	setupTenantTransferRoutes(api, db)
	// 入住押金单/入住收据：只读聚合租户、房源、抬头与首期账单。
	setupCheckinReceiptRoutes(api, db)
}

func handleTenantList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, pageSize := utils.NormalizePage(utils.Atoi(c.Query("page"), 1), utils.Atoi(c.Query("pageSize"), 20))
		keyword := strings.TrimSpace(c.Query("keyword"))
		active := c.Query("active") // "1" 在租 / "0" 已退租 / 空=全部
		roomID := utils.Atoi(c.Query("room_id"), 0)

		// v0.6.0：只列本次请求可见台账内的租户。
		query, empty := scopeLedger(db.Model(&Tenant{}), c)
		if empty {
			response.SuccessPage(c, []tenantRow{}, 0, page, pageSize)
			return
		}
		if keyword != "" {
			like := "%" + keyword + "%"
			query = query.Where("name LIKE ? OR phone LIKE ? OR tags LIKE ?", like, like, like)
		}
		if tag := strings.TrimSpace(c.Query("tag")); tag != "" {
			// 标签筛选：tags 存的是 JSON 数组，按 "标签" 带引号精确命中，
			// 避免「优质」命中「优质长租」的子串误配
			query = query.Where("tags LIKE ?", "%\""+tag+"\"%")
		}
		if active == "1" {
			query = query.Where("active = ?", true)
		} else if active == "0" {
			query = query.Where("active = ?", false)
		}
		if roomID > 0 {
			query = query.Where("room_id = ?", roomID)
		}
		query = applyRoomDimensionFilters(db, c, query, "room_id")

		var total int64
		if err := query.Count(&total).Error; err != nil {
			response.ErrorInternal(c, "查询租户失败")
			return
		}

		rows := make([]tenantRow, 0)
		order := buildListOrder(map[string]string{
			"name":           "name",
			"phone":          "phone",
			"room_no":        "(SELECT r.room_no FROM rooms r WHERE r.id = tenants.room_id)",
			"move_in_date":   "move_in_date",
			"lease_end_date": "lease_end_date",
			"move_out_date":  "move_out_date",
			"deposit":        "deposit",
			"active":         "active",
			"notes":          "notes",
			"created_at":     "created_at",
			"updated_at":     "updated_at",
		}, "active DESC, id DESC", "id DESC", c.Query("sort"), c.Query("order"))
		if err := query.Order(order).
			Offset(utils.Offset(page, pageSize)).Limit(pageSize).
			Find(&rows).Error; err != nil {
			response.ErrorInternal(c, "查询租户失败")
			return
		}
		// 房源位置批量补齐：避免 JOIN 自定义投影在不同后端下的映射差异。
		roomIDs := make([]uint, 0, len(rows))
		for _, r := range rows {
			roomIDs = append(roomIDs, r.RoomID)
		}
		roomNos := map[uint]string{}
		roomLabels := map[uint]string{}
		roomsByID := map[uint]Room{}
		if len(roomIDs) > 0 {
			rooms := make([]Room, 0, len(roomIDs))
			// 房源同样限定可见台账：列表里的租户只可能在本台账的房里，
			// 这里是为了不让跨台账的同名 ID 脏数据串出别人的房号。
			rq, _ := scopeLedger(db.Where("id IN ?", roomIDs), c)
			rq.Find(&rooms)
			for _, r := range rooms {
				roomNos[r.ID] = r.RoomNo
				roomLabels[r.ID] = roomLocationLabel(r)
				roomsByID[r.ID] = r
			}
		}
		// 合同数量批量补齐（一条 GROUP BY）。
		contractCounts := map[uint]int64{}
		tenantIDs := make([]uint, 0, len(rows))
		for _, r := range rows {
			tenantIDs = append(tenantIDs, r.ID)
		}
		if len(tenantIDs) > 0 {
			type countRow struct {
				TenantID uint
				Cnt      int64
			}
			counts := make([]countRow, 0, len(tenantIDs))
			cq, _ := scopeLedger(db.Model(&Contract{}), c)
			cq.Select("tenant_id, COUNT(*) as cnt").
				Where("tenant_id IN ?", tenantIDs).Group("tenant_id").Scan(&counts)
			for _, cr := range counts {
				contractCounts[cr.TenantID] = cr.Cnt
			}
		}
		// 资料附件数量批量补齐（同样一条 GROUP BY）。
		attachmentCounts := map[uint]int64{}
		if len(tenantIDs) > 0 {
			type countRow struct {
				TenantID uint
				Cnt      int64
			}
			counts := make([]countRow, 0, len(tenantIDs))
			aq, _ := scopeLedger(db.Model(&TenantAttachment{}), c)
			aq.Select("tenant_id, COUNT(*) as cnt").
				Where("tenant_id IN ?", tenantIDs).Group("tenant_id").Scan(&counts)
			for _, cr := range counts {
				attachmentCounts[cr.TenantID] = cr.Cnt
			}
		}
		// 在住住户成员数批量补齐（同样一条 GROUP BY；已搬离的不计）。
		memberCounts := map[uint]int64{}
		if len(tenantIDs) > 0 {
			type countRow struct {
				TenantID uint
				Cnt      int64
			}
			counts := make([]countRow, 0, len(tenantIDs))
			mq, _ := scopeLedger(db.Model(&TenantMember{}), c)
			mq.Select("tenant_id, COUNT(*) as cnt").
				Where("tenant_id IN ? AND active = ?", tenantIDs, true).
				Group("tenant_id").Scan(&counts)
			for _, cr := range counts {
				memberCounts[cr.TenantID] = cr.Cnt
			}
		}
		// 押金单照片张数：单独一条 GROUP BY，只数 label=押金单 的附件。
		// 与上面的「资料附件总数」分开，押金单入口要显示的是自己的张数。
		depositPhotoCounts := map[uint]int64{}
		if len(tenantIDs) > 0 {
			type countRow struct {
				TenantID uint
				Cnt      int64
			}
			counts := make([]countRow, 0, len(tenantIDs))
			dpq, _ := scopeLedger(db.Model(&TenantAttachment{}), c)
			dpq.Select("tenant_id, COUNT(*) as cnt").
				Where("tenant_id IN ? AND label = ?", tenantIDs, attachmentLabelDeposit).
				Group("tenant_id").Scan(&counts)
			for _, cr := range counts {
				depositPhotoCounts[cr.TenantID] = cr.Cnt
			}
		}
		// 退租结算单 ID 批量补齐：一条查询，避免在列表循环里逐租户查库。
		checkoutSettlementIDs := map[uint]uint{}
		if len(tenantIDs) > 0 && db.Migrator().HasTable(&CheckoutSettlement{}) {
			settlements := make([]CheckoutSettlement, 0, len(tenantIDs))
			sq, _ := scopeLedger(db.Select("id, tenant_id").Where("tenant_id IN ?", tenantIDs), c)
			sq.Find(&settlements)
			for _, settlement := range settlements {
				checkoutSettlementIDs[settlement.TenantID] = settlement.ID
			}
		}
		for i := range rows {
			rows[i].RoomNo = roomNos[rows[i].RoomID]
			rows[i].RoomLabel = roomLabels[rows[i].RoomID]
			room := roomsByID[rows[i].RoomID]
			rows[i].RoomCommunity = room.Community
			rows[i].RoomBuilding = room.Building
			rows[i].RoomUnit = room.Unit
			rows[i].RoomFloor = room.Floor
			rows[i].ContractsCount = contractCounts[rows[i].ID]
			rows[i].AttachmentsCount = attachmentCounts[rows[i].ID]
			rows[i].MembersCount = memberCounts[rows[i].ID]
			rows[i].DepositPhotosCount = depositPhotoCounts[rows[i].ID]
			rows[i].CheckoutSettlementID = checkoutSettlementIDs[rows[i].ID]
		}
		response.SuccessPage(c, rows, total, page, pageSize)
	}
}

// applyTenantDerived 从身份证号派生出生日期与性别（issue #5 需求 1）。
//
// 复用入住成员那套 deriveFromIDCard（tenant_members.go），保证主档案与成员
// 口径完全一致：只认 18 位号，解析不出日期就整体留空，15 位老号段不猜。
//
// 身份证号变化即重算；清空证件号时派生字段一并清空——避免「删了证件号、
// 生日性别还挂着」的残留，那种数据会误导导出与派出所核对。
func applyTenantDerived(t *Tenant) {
	t.Birthday, t.Gender = deriveFromIDCard(strings.TrimSpace(t.IDCard))
}

func handleTenantCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req tenantRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请填写租户姓名并选择房源")
			return
		}
		req.Name = strings.TrimSpace(req.Name)

		// 校验请求体中的房源归属（room_id 在 body 中，不在 URL 参数里）。
		room, ok := loadRoom(db, c, req.RoomID)
		if !ok {
			return
		}
		// 写入判定按**房源所属台账**：租户的台账跟随房源，若只看「本次请求
		// 选中的台账」，不带 ?ledger_id 时会被回落到个人台账（恒完全权限），
		// 从而往自己只有查看权的台账里塞数据。
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		// 首期账单是**账单**模块的写操作：只有租户权限的抄表员/前台不能借
		// 登记顺手造账单（前端把勾选藏在 canEdit('bills') 之后，这里服务端
		// 同样把关——界面隐藏不是权限边界）。
		if req.CreateFirstBill && !requireLedgerWrite(db, c, room.LedgerID, ModuleBills, PermEdit) {
			return
		}
		if !validateTenantBillingRequest(c, &req) {
			return
		}
		if msg := validateMemberPayload(req.Members); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}

		tenant := Tenant{
			// UserID 录入人戳，仅溯源；数据归属看 LedgerID。
			UserID: currentUserID(c),
			// 子记录继承父记录的台账：租户必须落在其房源所属台账里，
			// 否则用构造出的 room_id 就能在别的台账里造孤儿租户。
			LedgerID:         room.LedgerID,
			RoomID:           req.RoomID,
			Name:             req.Name,
			Phone:            req.Phone,
			IDCard:           strings.TrimSpace(req.IDCard),
			Address:          strings.TrimSpace(req.Address),
			EmergencyContact: strings.TrimSpace(req.EmergencyContact),
			EmergencyPhone:   strings.TrimSpace(req.EmergencyPhone),
			MoveInDate:       req.MoveInDate,
			LeaseEndDate:     req.LeaseEndDate,
			Deposit:          depositTotal(req.Deposit, req.DepositItems),
			DepositItems:     normalizeDepositItems(req.DepositItems),
			InitWater:        req.InitWater,
			InitElec:         req.InitElec,
			InitGas:          req.InitGas,
			Active:           true,
			Notes:            req.Notes,
		}
		applyTenantBilling(&tenant, &req)
		tenant.ExcludedFees = normalizeExcludedFeeKeys(req.ExcludedFees)
		tenant.Tags = normalizeTags(req.Tags)
		// 身份证号派生出生日期/性别（issue #5 需求 1）：快照落库，
		// 供租户列表、导出租户信息（派出所用）直接展示。
		applyTenantDerived(&tenant)
		// 租户与「入住成员」一个事务落库：任一步失败就整体回滚，
		// 不会出现「租户建好了、成员没进去」这种半成品档案。
		if err := withImmediateTx(db, func(tx *gorm.DB) error {
			// 覆盖冲突必须在写事务内复检：不能沿用事务外读到的旧租户集合。
			if err := validateTenantBillingOverrideConflicts(tx, room, tenant); err != nil {
				return err
			}
			if err := tx.Create(&tenant).Error; err != nil {
				return err
			}
			if req.Members != nil {
				if err := applyMemberPayload(tx, tenant.LedgerID, tenant.ID, tenant.UserID, req.Members); err != nil {
					return err
				}
			}
			// 首期账单（2026-11-18 粉丝需求）：与租户**同事务**——要么"档案+
			// 待缴单"一起成，要么都不成，不留"登记了却还得手动补单"的半成品，
			// 也不留"账单有了档案回滚了"的孤儿单。押金自动走首张口径。
			if req.CreateFirstBill {
				if _, _, err := generateBillForRoom(tx, room, firstBillPeriod(req.MoveInDate), currentUserID(c)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			if isTenantBillingConflict(err) || isTenantFeeBusinessError(err) {
				auditTenantBillingChange(db, c, tenantBillingCreateAuditAction, tenant.ID, Tenant{}, tenant, "failed", err.Error())
				response.ErrorBadRequest(c, err.Error())
				return
			}
			auditTenantBillingChange(db, c, tenantBillingCreateAuditAction, tenant.ID, Tenant{}, tenant, "failed", err.Error())
			var bad memberPayloadError
			if errors.As(err, &bad) {
				response.ErrorBadRequest(c, bad.msg)
				return
			}
			response.ErrorInternal(c, "创建租户失败")
			return
		}
		// 租客自助登记转入：申请标记已入库，身份证照片挪进该租户附件。
		// **必须校验申请与租户同台账**：申请 id 是全局递增的，若只按
		// id + pending 取，任何一个账号都能在自己台账建租户时带上别台账的
		// application_id，把对方的身份证照片搬进自己的租户附件（2026-10-11
		// 审计复现）。台账不符时按不存在处理，不提示对方台账的存在。
		if req.ApplicationID > 0 {
			var app TenantApplication
			err := db.Where("id = ? AND status = ?", req.ApplicationID, "pending").First(&app).Error
			if err == nil && app.LedgerID == tenant.LedgerID {
				consumeApplication(db, &app, &tenant)
			}
		}
		auditTenantBillingChange(db, c, tenantBillingCreateAuditAction, tenant.ID, Tenant{}, tenant, "success", "")
		response.Success(c, tenant)
	}
}

func handleTenantUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		before := *tenant
		var req tenantRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请填写租户姓名并选择房源")
			return
		}
		req.Name = strings.TrimSpace(req.Name)

		room, ok := loadRoom(db, c, req.RoomID)
		if !ok {
			return
		}
		// 换房只允许在同一台账内：此前实现让租户的台账跟随新房间，于是
		// 「在 A、B 两个台账都是成员」的人能把 A 的租户挪到 B 的房间，而 A 里
		// 已开的账单、抄表记录仍留在 A，两边对不上（2026-10-11 审计）。
		if room.LedgerID != tenant.LedgerID {
			response.ErrorBadRequest(c, "只能把租户换到同一台账的房源")
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		if !validateTenantBillingRequest(c, &req) {
			return
		}

		tenant.RoomID = req.RoomID
		tenant.Name = req.Name
		tenant.Phone = req.Phone
		tenant.IDCard = strings.TrimSpace(req.IDCard)
		tenant.Address = strings.TrimSpace(req.Address)
		tenant.EmergencyContact = strings.TrimSpace(req.EmergencyContact)
		tenant.EmergencyPhone = strings.TrimSpace(req.EmergencyPhone)
		tenant.MoveInDate = req.MoveInDate
		tenant.LeaseEndDate = req.LeaseEndDate
		tenant.Deposit = depositTotal(req.Deposit, req.DepositItems)
		tenant.DepositItems = normalizeDepositItems(req.DepositItems)
		tenant.InitWater = req.InitWater
		tenant.InitElec = req.InitElec
		tenant.InitGas = req.InitGas
		tenant.Notes = req.Notes
		applyTenantBilling(tenant, &req)
		tenant.ExcludedFees = normalizeExcludedFeeKeys(req.ExcludedFees)
		tenant.Tags = normalizeTags(req.Tags)
		// 改证件号即重算派生字段；清空证件号则一并清空（见 applyTenantDerived）。
		applyTenantDerived(tenant)
		if msg := validateMemberPayload(req.Members); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		// 已退租的租户编辑资料不自动恢复在租，恢复需另行处理。
		// 成员与租户同一事务：表单里删掉的行在这里一并删除（表单即真相）。
		if err := withImmediateTx(db, func(tx *gorm.DB) error {
			if err := validateTenantBillingOverrideConflicts(tx, room, *tenant); err != nil {
				return err
			}
			if err := tx.Save(tenant).Error; err != nil {
				return err
			}
			if req.Members == nil {
				return nil
			}
			return applyMemberPayload(tx, tenant.LedgerID, tenant.ID, tenant.UserID, req.Members)
		}); err != nil {
			if isTenantBillingConflict(err) || isTenantFeeBusinessError(err) {
				auditTenantBillingChange(db, c, tenantBillingUpdateAuditAction, tenant.ID, before, *tenant, "failed", err.Error())
				response.ErrorBadRequest(c, err.Error())
				return
			}
			auditTenantBillingChange(db, c, tenantBillingUpdateAuditAction, tenant.ID, before, *tenant, "failed", err.Error())
			var bad memberPayloadError
			if errors.As(err, &bad) {
				response.ErrorBadRequest(c, bad.msg)
				return
			}
			response.ErrorInternal(c, "保存租户失败")
			return
		}
		auditTenantBillingChange(db, c, tenantBillingUpdateAuditAction, tenant.ID, before, *tenant, "success", "")
		response.Success(c, tenant)
	}
}

// validateTenantBillingRequest 校验租户计费与缴费入参，失败时已写出 400 响应。
func validateTenantBillingRequest(c *gin.Context, req *tenantRequest) bool {
	payDay, remindDays := tenantFollowGlobal, tenantFollowGlobal
	if req.PayDay != nil {
		payDay = *req.PayDay
	}
	if req.RemindDays != nil {
		remindDays = *req.RemindDays
	}
	if msg := validateTenantBilling(req.WaterMode, req.WaterPrice, req.WaterMonthlyFee,
		req.PayCycle, payDay, remindDays); msg != "" {
		response.ErrorBadRequest(c, msg)
		return false
	}
	// 入住起始读数只能是非负数（Gitee issue IKW41H 需求 7）：负的表读数没有
	// 物理意义，还会让首期账单算出负用量。
	if req.InitWater < 0 || req.InitElec < 0 || req.InitGas < 0 {
		response.ErrorBadRequest(c, "水电煤气起始读数不能为负数")
		return false
	}
	for _, item := range []struct {
		name  string
		value nullableFloat64
		limit float64
	}{
		{"租金覆盖", req.RentOverride, 1_000_000_000},
		{"卫生费覆盖", req.SanitationFeeOverride, 1_000_000_000},
		{"管理费覆盖", req.ManagementFeeOverride, 1_000_000_000},
		{"电价覆盖", req.ElecPriceOverride, 1_000_000},
		{"燃气单价覆盖", req.GasPriceOverride, 1_000_000},
		{"峰时电价覆盖", req.ElecPeakPriceOverride, 1_000_000},
		{"谷时电价覆盖", req.ElecValleyPriceOverride, 1_000_000},
	} {
		if !item.value.Set || item.value.Value == nil {
			continue
		}
		value := *item.value.Value
		if math.IsNaN(value) || math.IsInf(value, 0) {
			response.ErrorBadRequest(c, item.name+"必须是有限数字")
			return false
		}
		if value < 0 {
			response.ErrorBadRequest(c, item.name+"不能为负数")
			return false
		}
		if value > item.limit {
			response.ErrorBadRequest(c, item.name+"超过合理上限")
			return false
		}
	}
	return true
}

// applyTenantBilling 把入参写进租户：计费方式与周期归一为规范值（留空=跟随
// 全局），缴费日/提醒天数没传时存 -1（跟随全局默认）。
func applyTenantBilling(tenant *Tenant, req *tenantRequest) {
	tenant.WaterMode = parseWaterMode(req.WaterMode)
	tenant.WaterPrice = req.WaterPrice
	tenant.WaterMonthlyFee = req.WaterMonthlyFee
	tenant.PayCycle = parsePayCycle(req.PayCycle)
	// 整单按周期只对「多月周期」有意义：月付时它就是每月一张，开关等价于
	// 不勾（前端也只在选了季付/半年付/年付时才显示）。这里不强行归 false，
	// 因为周期可能是"跟随全局"、由全局默认解析成季付——真正的生效判断在
	// effectiveRoomBilling，那里按解析后的周期决定。
	tenant.CycleBilling = req.CycleBilling
	tenant.PayDay = tenantFollowGlobal
	if req.PayDay != nil {
		tenant.PayDay = *req.PayDay
	}
	// 出账日锚点：显式传了就用；没传（0）则取入住日的「日」，让「16 号入住、
	// 每月 16 号出账」默认成立；入住日也没填就回落到 1（整月，老行为）。
	anchor := req.BillingAnchorDay
	if anchor < 1 {
		anchor = 1
		if len(req.MoveInDate) >= 10 {
			if t, err := time.ParseInLocation("2006-01-02", req.MoveInDate[:10], time.Local); err == nil {
				anchor = anchorDayClamp(t.Day())
			}
		}
	}
	tenant.BillingAnchorDay = anchorDayClamp(anchor)
	tenant.RemindDays = tenantFollowGlobal
	if req.RemindDays != nil {
		tenant.RemindDays = *req.RemindDays
	}
	applyNullableFloat64(&tenant.RentOverride, req.RentOverride)
	applyNullableFloat64(&tenant.SanitationFeeOverride, req.SanitationFeeOverride)
	applyNullableFloat64(&tenant.ManagementFeeOverride, req.ManagementFeeOverride)
	applyNullableFloat64(&tenant.ElecPriceOverride, req.ElecPriceOverride)
	applyNullableFloat64(&tenant.GasPriceOverride, req.GasPriceOverride)
	applyNullableFloat64(&tenant.ElecPeakPriceOverride, req.ElecPeakPriceOverride)
	applyNullableFloat64(&tenant.ElecValleyPriceOverride, req.ElecValleyPriceOverride)
}

const (
	tenantBillingCreateAuditAction = "rental.tenant.billing.create"
	tenantBillingUpdateAuditAction = "rental.tenant.billing.update"
)

// tenantBillingAuditSnapshot 只保留会影响资金与租期的字段，避免把身份证号、
// 联系电话等非财务资料复制进审计详情。
type tenantBillingAuditSnapshot struct {
	RoomID                  uint          `json:"room_id"`
	MoveInDate              string        `json:"move_in_date"`
	LeaseEndDate            string        `json:"lease_end_date"`
	MoveOutDate             string        `json:"move_out_date"`
	Active                  bool          `json:"active"`
	Deposit                 float64       `json:"deposit"`
	DepositItems            []DepositItem `json:"deposit_items"`
	RentOverride            *float64      `json:"rent_override"`
	SanitationFeeOverride   *float64      `json:"sanitation_fee_override"`
	ManagementFeeOverride   *float64      `json:"management_fee_override"`
	ElecPriceOverride       *float64      `json:"elec_price_override"`
	GasPriceOverride        *float64      `json:"gas_price_override"`
	ElecPeakPriceOverride   *float64      `json:"elec_peak_price_override"`
	ElecValleyPriceOverride *float64      `json:"elec_valley_price_override"`
	WaterMode               string        `json:"water_mode"`
	WaterPrice              float64       `json:"water_price"`
	WaterMonthlyFee         float64       `json:"water_monthly_fee"`
	PayCycle                string        `json:"pay_cycle"`
	BillingAnchorDay        int           `json:"billing_anchor_day"`
	CycleBilling            bool          `json:"cycle_billing"`
	ExcludedFees            []string      `json:"excluded_fees"`
}

type tenantBillingAuditDetail struct {
	TenantID  uint                       `json:"tenant_id"`
	LedgerID  uint                       `json:"ledger_id"`
	Before    tenantBillingAuditSnapshot `json:"before"`
	After     tenantBillingAuditSnapshot `json:"after"`
	Result    string                     `json:"result"`
	Message   string                     `json:"message,omitempty"`
	RenewalID uint                       `json:"renewal_id,omitempty"`
	Months    int                        `json:"months,omitempty"`
}

func auditTenantBillingSnapshot(tenant Tenant) tenantBillingAuditSnapshot {
	cloneFloat := func(v *float64) *float64 {
		if v == nil {
			return nil
		}
		out := *v
		return &out
	}
	return tenantBillingAuditSnapshot{
		RoomID: tenant.RoomID, MoveInDate: tenant.MoveInDate,
		LeaseEndDate: tenant.LeaseEndDate, MoveOutDate: tenant.MoveOutDate, Active: tenant.Active,
		Deposit: tenant.Deposit, DepositItems: append([]DepositItem(nil), tenant.DepositItems...),
		RentOverride:            cloneFloat(tenant.RentOverride),
		SanitationFeeOverride:   cloneFloat(tenant.SanitationFeeOverride),
		ManagementFeeOverride:   cloneFloat(tenant.ManagementFeeOverride),
		ElecPriceOverride:       cloneFloat(tenant.ElecPriceOverride),
		GasPriceOverride:        cloneFloat(tenant.GasPriceOverride),
		ElecPeakPriceOverride:   cloneFloat(tenant.ElecPeakPriceOverride),
		ElecValleyPriceOverride: cloneFloat(tenant.ElecValleyPriceOverride),
		WaterMode:               tenant.WaterMode, WaterPrice: tenant.WaterPrice,
		WaterMonthlyFee: tenant.WaterMonthlyFee, PayCycle: tenant.PayCycle,
		BillingAnchorDay: tenant.BillingAnchorDay, CycleBilling: tenant.CycleBilling,
		ExcludedFees: append([]string(nil), tenant.ExcludedFees...),
	}
}

func auditTenantBillingChange(db *gorm.DB, c *gin.Context, action string, tenantID uint, before, after Tenant, result, message string) {
	detail := tenantBillingAuditDetail{
		TenantID: tenantID, LedgerID: after.LedgerID,
		Before: auditTenantBillingSnapshot(before), After: auditTenantBillingSnapshot(after),
		Result: result, Message: message,
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		logger.Error("rental: 序列化租户计费审计详情失败 tenant=%d action=%s: %v", tenantID, action, err)
		raw = []byte(`{"result":"failed","message":"audit detail encode failed"}`)
	}
	audit.Log(db, c, action, "tenant", tenantID, string(raw))
}

// BeforeDelete 保证任何租户删除路径都清理租户特殊费用。房源删除会批量删除
// 历史租户，此时钩子拿到的是零值租户；从外层 WHERE 子句还原目标 ID，再在同一
// 事务内清理费用行。清理失败则阻止删除，避免留下永久孤儿。
func (t *Tenant) BeforeDelete(tx *gorm.DB) error {
	if tx == nil || tx.Statement == nil {
		return nil
	}
	ids := make([]uint, 0, 1)
	if t != nil && t.ID > 0 {
		ids = append(ids, t.ID)
	} else if where, ok := tx.Statement.Clauses["WHERE"]; ok {
		q := freshQuery(tx, &Tenant{})
		q = q.Where(where.Expression)
		if err := q.Pluck("id", &ids).Error; err != nil {
			return err
		}
	}
	if len(ids) == 0 || !tableExists(freshQuery(tx, &TenantFeeItem{}), "tenant_fee_items") {
		return nil
	}
	q := freshQuery(tx, &TenantFeeItem{}).Where("tenant_id IN ?", ids)
	if t != nil && t.ID > 0 {
		if ledgerColumnReady(tx, "tenant_fee_items") {
			q = q.Where("org_id = ?", t.LedgerID)
		}
	} else if ledgerColumnReady(tx, "tenant_fee_items") && ledgerColumnReady(tx, "tenants") {
		// 批量删历史租户时只清这些租户实际所属台账的费用，避免同 ID 的跨台账
		// 异常数据被顺手删掉。
		q = q.Where("org_id IN (SELECT org_id FROM tenants WHERE id IN ?)", ids)
	}
	return q.Delete(&TenantFeeItem{}).Error
}

// handleTenantCheckout 办理退租：记录退租日期并置为不在租。
func handleTenantCheckout(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		// 已生成结算单后，旧退租入口只做幂等返回，不能把退租日期改掉导致
		// 结算单与租户档案互相矛盾。
		if db.Migrator().HasTable(&CheckoutSettlement{}) {
			var count int64
			db.Model(&CheckoutSettlement{}).Where("tenant_id = ? AND org_id = ?", tenant.ID, tenant.LedgerID).Count(&count)
			if count > 0 {
				response.Success(c, tenant)
				return
			}
		}
		var req struct {
			MoveOutDate string `json:"move_out_date"`
		}
		_ = c.ShouldBindJSON(&req)

		moveOut := strings.TrimSpace(req.MoveOutDate)
		if moveOut == "" {
			moveOut = time.Now().Format("2006-01-02")
		}
		tenant.MoveOutDate = moveOut
		tenant.Active = false
		if err := db.Save(tenant).Error; err != nil {
			response.ErrorInternal(c, "退租登记失败")
			return
		}
		// 名下住户成员一并收尾（置为已搬离、补搬离日期，行保留供历史查询）。
		checkoutTenantMembers(db, tenant.ID, tenant.LedgerID, moveOut)
		response.Success(c, tenant)
	}
}

type tenantDeleteProtectionError struct {
	message string
}

func (e *tenantDeleteProtectionError) Error() string { return e.message }

// ensureTenantDeletable 在立即事务内复核财务与凭证保护。检查不能放在事务外，
// 否则「检查后、提交前」并发收款会绕过保护。
func ensureTenantDeletable(tx *gorm.DB, tenant *Tenant) error {
	if tx == nil || tenant == nil {
		return errors.New("tenant delete target is nil")
	}
	if tx.Migrator().HasTable(&CheckoutSettlement{}) {
		var count int64
		if err := tx.Model(&CheckoutSettlement{}).
			Where("tenant_id = ? AND org_id = ?", tenant.ID, tenant.LedgerID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return &tenantDeleteProtectionError{message: "已有退租结算单，不能删除租户档案"}
		}
	}
	paid, err := tenantHasPaidBillReference(tx, tenant)
	if err != nil {
		return err
	}
	if paid {
		return &tenantDeleteProtectionError{message: "该租户存在已收款账单或收款流水，不能删除；历史账单与收款记录必须保留"}
	}
	if tableExists(freshQuery(tx, &TenantAttachment{}), "tenant_attachments") {
		var count int64
		if err := tx.Model(&TenantAttachment{}).
			Where("tenant_id = ? AND org_id = ? AND label = ?", tenant.ID, tenant.LedgerID, attachmentLabelDeposit).
			Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return &tenantDeleteProtectionError{message: "该租户存在押金单凭证，不能删除；请先保留押金证据"}
		}
	}
	return nil
}

// tenantHasPaidBillReference 同时覆盖新账单的 tenant_id、合住联系人快照和老账单的
// 「精确姓名 + 租期重叠」回退。任何真实收款流水都算财务证据，即使 paid_amount 因旧
// 数据漂移暂时为 0 也不能删。
func tenantHasPaidBillReference(tx *gorm.DB, tenant *Tenant) (bool, error) {
	paidWhere, paidArgs := paidBillReferenceCondition(tx)
	var count int64
	if err := tx.Model(&Bill{}).
		Where("tenant_id = ? AND "+paidWhere, append([]interface{}{tenant.ID}, paidArgs...)...).
		Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}

	hasContacts := tx.Migrator().HasColumn(&Bill{}, "tenant_contacts")
	contactPattern := "\"tenant_id\":" + strconv.FormatUint(uint64(tenant.ID), 10)
	args := []interface{}{tenant.RoomID, tenant.LedgerID}
	args = append(args, paidArgs...)
	where := "room_id = ? AND org_id = ? AND " + paidWhere + " AND (tenant_id IS NULL OR tenant_id = 0"
	if hasContacts {
		where += " OR instr(tenant_contacts, ?) > 0"
		args = append(args, contactPattern)
	}
	where += ")"
	var bills []Bill
	if err := tx.Where(where, args...).Find(&bills).Error; err != nil {
		return false, err
	}
	for i := range bills {
		bill := &bills[i]
		if bill.TenantID == tenant.ID {
			return true, nil
		}
		for _, contact := range bill.TenantContacts {
			if contact.TenantID == tenant.ID {
				return true, nil
			}
		}
		if bill.TenantID == 0 && strings.TrimSpace(bill.TenantName) == strings.TrimSpace(tenant.Name) &&
			checkinTenantMatchesBill(tenant, bill) {
			return true, nil
		}
	}
	return false, nil
}

func paidBillReferenceCondition(tx *gorm.DB) (string, []interface{}) {
	parts := []string{"paid_amount > ?", "status = ?"}
	args := []interface{}{0, billStatusPaid}
	if tableExists(freshQuery(tx, &Payment{}), "payments") {
		// 只认未撤回的收款：已撤回收款留痕但不代表租户仍有缴费事实。
		parts = append(parts, "id IN (SELECT bill_id FROM payments WHERE reversed_at IS NULL)")
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

// deleteTenantDependenciesTx 清理租户下的申请、合同、附件与成员。所有文件只写待办，
// 任一步失败都向上返回，由外层立即事务整体回滚。
func deleteTenantDependenciesTx(tx *gorm.DB, tenant *Tenant) error {
	if err := ensureTenantDeletable(tx, tenant); err != nil {
		return err
	}
	if err := releaseTenantAccount(tx, tenant); err != nil {
		return err
	}
	if err := deleteTenantChangeRequestsTx(tx, tenant.ID, tenant.LedgerID); err != nil {
		return err
	}
	if err := deleteTenantContracts(tx, tenant.ID, tenant.LedgerID); err != nil {
		return err
	}
	if err := deleteTenantAttachments(tx, tenant.ID, tenant.LedgerID); err != nil {
		return err
	}
	return tx.Where("tenant_id = ? AND org_id = ?", tenant.ID, tenant.LedgerID).Delete(&TenantMember{}).Error
}

func deleteTenantChangeRequestsTx(tx *gorm.DB, tenantID uint, ledgerID uint) error {
	if !tableExists(freshQuery(tx, &TenantChangeRequest{}), "tenant_change_requests") {
		return nil
	}
	var rows []TenantChangeRequest
	if err := tx.Where("tenant_id = ? AND org_id = ?", tenantID, ledgerID).Find(&rows).Error; err != nil {
		return err
	}
	paths := make([]string, 0)
	for _, row := range rows {
		paths = append(paths, row.NewPhotos...)
	}
	if err := enqueueFileCleanups(tx, fileCleanupJobs(fileCleanupAttachment, ledgerID, paths)); err != nil {
		return err
	}
	return tx.Where("tenant_id = ? AND org_id = ?", tenantID, ledgerID).Delete(&TenantChangeRequest{}).Error
}

func handleTenantDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermFull) {
			return
		}
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			return deleteTenantInTx(tx, tenant)
		})
		if err != nil {
			handleDeleteTransactionError(c, "租户不存在", "删除租户失败", err)
			return
		}
		flushFileCleanupOutbox(db)
		response.Success(c, nil)
	}
}

// deleteTenantInTx 在事务内删除租户档案及其合同/附件等依赖；单条与批量共用。
func deleteTenantInTx(tx *gorm.DB, tenant *Tenant) error {
	var current Tenant
	if err := tx.First(&current, tenant.ID).Error; err != nil {
		return err
	}
	if current.LedgerID != tenant.LedgerID {
		return errDeleteTargetChanged
	}
	if err := deleteTenantDependenciesTx(tx, &current); err != nil {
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

// handleTenantBatchDelete 批量删除租户：有退租结算单/已收款账单/押金单凭证的租户
// 逐条跳过并写明原因，其余在同一事务内删除。
func handleTenantBatchDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ids, ok := bindBatchIDs(c, "请选择要删除的租户")
		if !ok {
			return
		}
		var tenants []Tenant
		query, empty := scopeLedger(db.Where("id IN ?", ids), c)
		if !empty {
			if err := query.Find(&tenants).Error; err != nil {
				response.ErrorInternal(c, "查询租户失败")
				return
			}
		}
		byID := make(map[uint]Tenant, len(tenants))
		for _, t := range tenants {
			byID[t.ID] = t
		}
		permReason := make(map[uint]string, len(tenants))
		for _, t := range tenants {
			permReason[t.ID] = batchLedgerPermReason(db, c, t.LedgerID, ModuleTenants, PermFull)
		}
		res := newBatchResult(len(ids))
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			for _, id := range ids {
				tenant, exists := byID[id]
				if !exists {
					res.addFailure(id, "", "租户不存在或无权操作")
					continue
				}
				name := batchDisplayName(tenant.Name, tenant.ID)
				if reason := permReason[id]; reason != "" {
					res.addFailure(id, name, reason)
					continue
				}
				if err := deleteTenantInTx(tx, &tenant); err != nil {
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
			logger.Error("批量删除租户失败: %v", err)
			response.ErrorInternal(c, "批量删除租户失败")
			return
		}
		flushFileCleanupOutbox(db)
		audit.Log(db, c, "rental_tenant_batch_delete", "tenant", 0,
			fmt.Sprintf("批量删除租户：共 %d 人，成功 %d 人，未删除 %d 人；请求 ID：%v", res.Total, res.Success, len(res.Failed), ids))
		response.Success(c, res)
	}
}

func findUserTenant(db *gorm.DB, c *gin.Context) (*Tenant, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.ErrorBadRequest(c, "无效的租户 ID")
		return nil, false
	}
	var tenant Tenant
	// 数据共享后按 ID 直取，不再限定录入人；但必须校验台账归属，
	// 否则换个 ID 就能读到别台账的租户档案。
	if err := db.First(&tenant, id).Error; err != nil {
		response.ErrorNotFound(c, "租户不存在")
		return nil, false
	}
	if !inLedgerScope(c, tenant.LedgerID) {
		response.ErrorNotFound(c, "租户不存在")
		return nil, false
	}
	return &tenant, true
}

// roomLocationLabel 拼接房源完整位置：小区 楼栋 单元 N层 房号。
func roomLocationLabel(r Room) string {
	parts := make([]string, 0, 5)
	if r.Community != "" {
		parts = append(parts, r.Community)
	}
	if r.Building != "" {
		parts = append(parts, r.Building)
	}
	if r.Unit != "" {
		parts = append(parts, r.Unit)
	}
	if r.Floor != "" {
		parts = append(parts, r.Floor+"层")
	}
	parts = append(parts, r.RoomNo)
	return strings.Join(parts, " ")
}
