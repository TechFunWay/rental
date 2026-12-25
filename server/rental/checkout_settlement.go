// checkout_settlement.go — 独立退租结算单。
//
// 结算单是退租时的一次性财务快照：它记录末表读数、未结账单线索、押金与各项
// 确认金额，但不修改历史账单，也不生成 Payment 收款流水。确认动作在一个
// 事务里完成「结算单 + 明细 + 租户退租状态 + 住户成员搬离」，重复确认直接返回
// 原结算单。房间维度账单在同房多租户时可能被多人共用，因此必须由调用方显式
// 确认本租户应承担的部分，服务端不会把房间欠缴自动摊给某一个人。
package rental

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"smallgo/server/audit"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	checkoutSettlementMaxAmount = 100000000
	checkoutSettlementNoteMax   = 500

	checkoutItemKindCharge = "charge"
	checkoutItemKindCredit = "credit"
)

// CheckoutMeterReading 是退租结算时留存的末表读数快照。Source 为 meter_record /
// bill / manual / missing；Missing 为 true 时表示尚未抄录末表。
type CheckoutMeterReading struct {
	Water      float64  `json:"water"`
	Elec       float64  `json:"elec"`
	Gas        float64  `json:"gas"`
	ElecPeak   *float64 `json:"elec_peak,omitempty"`
	ElecValley *float64 `json:"elec_valley,omitempty"`
	// 上期、用量与单价由服务端按历史抄表/账单快照计算并随末表一起保存。
	// 使用指针区分“老结算单没有这些字段”和“真实值就是 0”。
	WaterLast       *float64 `json:"water_last,omitempty"`
	ElecLast        *float64 `json:"elec_last,omitempty"`
	GasLast         *float64 `json:"gas_last,omitempty"`
	ElecPeakLast    *float64 `json:"elec_peak_last,omitempty"`
	ElecValleyLast  *float64 `json:"elec_valley_last,omitempty"`
	WaterUsage      *float64 `json:"water_usage,omitempty"`
	ElecUsage       *float64 `json:"elec_usage,omitempty"`
	GasUsage        *float64 `json:"gas_usage,omitempty"`
	ElecPeakUsage   *float64 `json:"elec_peak_usage,omitempty"`
	ElecValleyUsage *float64 `json:"elec_valley_usage,omitempty"`
	WaterPrice      *float64 `json:"water_price,omitempty"`
	ElecPrice       *float64 `json:"elec_price,omitempty"`
	GasPrice        *float64 `json:"gas_price,omitempty"`
	ElecPeakPrice   *float64 `json:"elec_peak_price,omitempty"`
	ElecValleyPrice *float64 `json:"elec_valley_price,omitempty"`
	WaterMode       string   `json:"water_mode,omitempty"`
	ElecTou         bool     `json:"elec_tou,omitempty"`
	Source          string   `json:"source"`
	Period          string   `json:"period"`
	ReadAt          string   `json:"read_at"`
	Missing         bool     `json:"missing"`
}

// CheckoutSettlement 退租结算单主表。一个租户档案最多一张结算单，唯一索引同时
// 是重复确认的幂等防线。所有金额均为非负元，应退/应补由服务端计算后落库。
type CheckoutSettlement struct {
	ID           uint   `gorm:"primarykey" json:"id"`
	SettlementNo string `gorm:"uniqueIndex:idx_checkout_settlements_no;not null;size:64" json:"settlement_no"`
	UserID       uint   `gorm:"index" json:"-"`
	LedgerID     uint   `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"`
	TenantID     uint   `gorm:"uniqueIndex:idx_checkout_settlements_tenant;not null" json:"tenant_id"`
	RoomID       uint   `gorm:"index;not null" json:"room_id"`

	TenantName  string `json:"tenant_name"`
	RoomNo      string `json:"room_no"`
	RoomLabel   string `json:"room_label"`
	MoveOutDate string `json:"move_out_date"`

	DepositDeclared     float64 `gorm:"default:0" json:"deposit_declared"`
	DepositReceived     float64 `gorm:"default:0" json:"deposit_received"`
	WaterFee            float64 `gorm:"default:0" json:"water_fee"`
	ElectricityFee      float64 `gorm:"default:0" json:"electricity_fee"`
	GasFee              float64 `gorm:"default:0" json:"gas_fee"`
	RentFee             float64 `gorm:"default:0" json:"rent_fee"`
	PenaltyFee          float64 `gorm:"default:0" json:"penalty_fee"`
	PropertyFee         float64 `gorm:"default:0" json:"property_fee"`
	RepairFee           float64 `gorm:"default:0" json:"repair_fee"`
	OffsetAmount        float64 `gorm:"default:0" json:"offset_amount"`
	ChargesTotal        float64 `gorm:"default:0" json:"charges_total"`
	CreditsTotal        float64 `gorm:"default:0" json:"credits_total"`
	RefundAmount        float64 `gorm:"default:0" json:"refund_amount"`
	DueAmount           float64 `gorm:"default:0" json:"due_amount"`
	UnsettledBillsTotal float64 `gorm:"default:0" json:"unsettled_bills_total"`

	FinalReading  CheckoutMeterReading `gorm:"serializer:json" json:"final_reading"`
	SharedRoom    bool                 `gorm:"default:false" json:"shared_room"`
	SharedTenants []string             `gorm:"serializer:json" json:"shared_tenants"`
	Note          string               `json:"note"`

	ConfirmedAt time.Time `json:"confirmed_at"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// CheckoutSettlementItem 结算单明细。charge 为租户应承担费用，credit 为押金/
// 抵扣等可减退项；金额始终非负，不在明细里写负数。
type CheckoutSettlementItem struct {
	ID           uint    `gorm:"primarykey" json:"id"`
	UserID       uint    `gorm:"index" json:"-"`
	LedgerID     uint    `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"`
	SettlementID uint    `gorm:"index;not null" json:"settlement_id"`
	FeeKey       string  `gorm:"not null" json:"fee_key"`
	Name         string  `gorm:"not null" json:"name"`
	Kind         string  `gorm:"not null" json:"kind"`
	Amount       float64 `gorm:"not null;default:0" json:"amount"`
	Detail       string  `json:"detail"`
	SortOrder    int     `gorm:"not null;default:0" json:"sort_order"`
}

type checkoutTenantSnapshot struct {
	ID     uint   `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

type checkoutRoomSnapshot struct {
	ID        uint   `json:"id"`
	RoomNo    string `json:"room_no"`
	RoomLabel string `json:"room_label"`
}

type checkoutBillSnapshot struct {
	ID                uint    `json:"id"`
	Period            string  `json:"period"`
	TenantName        string  `json:"tenant_name"`
	Payable           float64 `json:"payable"`
	PaidAmount        float64 `json:"paid_amount"`
	Arrears           float64 `json:"arrears"`
	Status            string  `json:"status"`
	DepositFee        float64 `json:"deposit_fee"`
	EligibleForTenant bool    `json:"eligible_for_tenant"`
}

type checkoutDepositEvidence struct {
	Declared      float64       `json:"declared"`
	Items         []DepositItem `json:"items"`
	Billed        float64       `json:"billed"`
	PaidAllocated float64       `json:"paid_allocated"`
	PhotoCount    int64         `json:"photo_count"`
}

type checkoutSettlementSuggestions struct {
	DepositReceived float64 `json:"deposit_received"`
	Rent            float64 `json:"rent"`
	Water           float64 `json:"water"`
	Electricity     float64 `json:"electricity"`
	Gas             float64 `json:"gas"`
}

type checkoutSettlementPreview struct {
	Confirmed                      bool                          `json:"confirmed"`
	Tenant                         checkoutTenantSnapshot        `json:"tenant"`
	Room                           checkoutRoomSnapshot          `json:"room"`
	MoveOutDate                    string                        `json:"move_out_date"`
	SharedRoom                     bool                          `json:"shared_room"`
	RequiresSharedRoomConfirmation bool                          `json:"requires_shared_room_confirmation"`
	ActiveTenants                  []checkoutTenantSnapshot      `json:"active_tenants"`
	SharedTenantNames              []string                      `json:"shared_tenant_names"`
	FinalReading                   CheckoutMeterReading          `json:"final_reading"`
	UnsettledBills                 []checkoutBillSnapshot        `json:"unsettled_bills"`
	OutstandingTotal               float64                       `json:"outstanding_total"`
	Deposit                        checkoutDepositEvidence       `json:"deposit"`
	Suggested                      checkoutSettlementSuggestions `json:"suggested"`
	Notice                         string                        `json:"notice"`
	Settlement                     *CheckoutSettlement           `json:"settlement,omitempty"`
	Items                          []CheckoutSettlementItem      `json:"items,omitempty"`
}

type checkoutSettlementConfirmRequest struct {
	MoveOutDate      string                `json:"move_out_date"`
	FinalReading     *CheckoutMeterReading `json:"final_reading"`
	AutoCalcFees     bool                  `json:"auto_calc_fees"`
	DepositReceived  float64               `json:"deposit_received"`
	WaterFee         float64               `json:"water_fee"`
	ElectricityFee   float64               `json:"electricity_fee"`
	GasFee           float64               `json:"gas_fee"`
	RentFee          float64               `json:"rent_fee"`
	PenaltyFee       float64               `json:"penalty_fee"`
	PropertyFee      float64               `json:"property_fee"`
	RepairFee        float64               `json:"repair_fee"`
	OffsetAmount     float64               `json:"offset_amount"`
	AllowMultiTenant bool                  `json:"allow_multi_tenant"`
	Note             string                `json:"note"`
}

var (
	errCheckoutSharedRoom        = errors.New("同房有多名在租租户或已有新租户，请明确确认本租户应承担的结算金额")
	errCheckoutFinalReading      = errors.New("末表读数无效")
	errCheckoutSettlementAmounts = errors.New("结算金额无效")
)

func init() {
	database.RegisterModels(&CheckoutSettlement{}, &CheckoutSettlementItem{})
}

// setupCheckoutSettlementRoutes 由 setupTenantRoutes 调用，避免改动 rental.go。
// 预览同时需要租户与账单查看权；确认需要两个模块的操作权。
func setupCheckoutSettlementRoutes(api *gin.RouterGroup, db *gorm.DB) {
	view := requireModule(db, ModuleTenants, PermView)
	api.GET("/rental/tenants/:id/checkout-settlement/preview", view, handleCheckoutSettlementPreview(db))
	api.POST("/rental/tenants/:id/checkout-settlement/confirm", view, handleCheckoutSettlementConfirm(db))
}

func handleCheckoutSettlementPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermView) ||
			!requireLedgerWrite(db, c, tenant.LedgerID, ModuleBills, PermView) {
			return
		}
		room, ok := loadCheckoutSettlementRoom(db, c, tenant)
		if !ok {
			return
		}
		moveOut, msg := checkoutSettlementMoveOutDate(c, tenant)
		if msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}

		if settlement, items, err := loadCheckoutSettlementByTenant(db, tenant.ID); err != nil {
			logger.Error("rental: 查询退租结算单失败 tenant=%d: %v", tenant.ID, err)
			response.ErrorInternal(c, "查询退租结算单失败")
			return
		} else if settlement != nil {
			response.Success(c, confirmedCheckoutSettlementPayload(db, tenant, room, settlement, items))
			return
		}

		preview, err := buildCheckoutSettlementPreview(db, tenant, room, moveOut)
		if err != nil {
			logger.Error("rental: 预览退租结算单失败 tenant=%d: %v", tenant.ID, err)
			response.ErrorInternal(c, "预览退租结算单失败")
			return
		}
		response.Success(c, preview)
	}
}

func handleCheckoutSettlementConfirm(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) ||
			!requireLedgerWrite(db, c, tenant.LedgerID, ModuleBills, PermEdit) {
			return
		}

		var req checkoutSettlementConfirmRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "结算单参数格式不正确")
			return
		}
		req.Note = strings.TrimSpace(req.Note)
		if len([]rune(req.Note)) > checkoutSettlementNoteMax {
			response.ErrorBadRequest(c, fmt.Sprintf("结算备注不能超过 %d 个字", checkoutSettlementNoteMax))
			return
		}
		moveOut, msg := checkoutSettlementMoveOutDate(c, tenant)
		if msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		if requested := strings.TrimSpace(req.MoveOutDate); requested != "" && requested != moveOut {
			moveOut = requested
			if !isValidDay(moveOut) {
				response.ErrorBadRequest(c, "退租日期格式应为 YYYY-MM-DD")
				return
			}
			if tenant.MoveInDate != "" && moveOut < tenant.MoveInDate {
				response.ErrorBadRequest(c, "退租日期不能早于入住日期")
				return
			}
		}

		// 已确认过就原样返回：即使重复请求带了不同金额，也不能覆盖已生效的
		// 财务快照。权限校验仍在本函数前面执行，不能借幂等绕过台账边界。
		if settlement, items, err := loadCheckoutSettlementByTenant(db, tenant.ID); err != nil {
			logger.Error("rental: 查询退租结算单失败 tenant=%d: %v", tenant.ID, err)
			response.ErrorInternal(c, "查询退租结算单失败")
			return
		} else if settlement != nil {
			room, ok := loadCheckoutSettlementRoom(db, c, tenant)
			if !ok {
				return
			}
			response.Success(c, confirmedCheckoutSettlementPayload(db, tenant, room, settlement, items))
			return
		}

		if msg := validateCheckoutSettlementAmounts(&req); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		if msg := validateCheckoutFinalReading(req.FinalReading); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		room, ok := loadCheckoutSettlementRoom(db, c, tenant)
		if !ok {
			return
		}

		var settlement *CheckoutSettlement
		err := db.Transaction(func(tx *gorm.DB) error {
			// 事务内再查一次，覆盖并发重复确认。
			if existing, _, err := loadCheckoutSettlementByTenant(tx, tenant.ID); err != nil {
				return err
			} else if existing != nil {
				settlement = existing
				return nil
			}

			var current Tenant
			if err := tx.First(&current, tenant.ID).Error; err != nil {
				return err
			}
			preview, err := buildCheckoutSettlementPreview(tx, &current, room, moveOut)
			if err != nil {
				return err
			}
			if preview.SharedRoom && !req.AllowMultiTenant {
				return errCheckoutSharedRoom
			}
			finalReading := preview.FinalReading
			if req.FinalReading != nil {
				finalReading, err = checkoutManualFinalReading(preview.FinalReading, *req.FinalReading, moveOut)
				if err != nil {
					return err
				}
			}
			if req.AutoCalcFees {
				req.WaterFee, req.ElectricityFee, req.GasFee = checkoutRecalculatedFees(finalReading)
				if msg := validateCheckoutSettlementAmounts(&req); msg != "" {
					return fmt.Errorf("%w：%s", errCheckoutSettlementAmounts, msg)
				}
			}

			now := time.Now()
			row := CheckoutSettlement{
				SettlementNo: fmt.Sprintf("CS-%s-%06d", now.Format("20060102"), current.ID),
				UserID:       currentUserID(c), LedgerID: current.LedgerID, TenantID: current.ID, RoomID: current.RoomID,
				TenantName: current.Name, RoomNo: room.RoomNo, RoomLabel: roomLocationLabel(*room), MoveOutDate: moveOut,
				DepositDeclared: round2(current.Deposit), DepositReceived: round2(req.DepositReceived),
				WaterFee: round2(req.WaterFee), ElectricityFee: round2(req.ElectricityFee), GasFee: round2(req.GasFee), RentFee: round2(req.RentFee),
				PenaltyFee: round2(req.PenaltyFee), PropertyFee: round2(req.PropertyFee), RepairFee: round2(req.RepairFee), OffsetAmount: round2(req.OffsetAmount),
				FinalReading: finalReading, SharedRoom: preview.SharedRoom, SharedTenants: preview.SharedTenantNames,
				UnsettledBillsTotal: preview.OutstandingTotal, Note: req.Note, ConfirmedAt: now,
			}
			row.ChargesTotal = round2(row.WaterFee + row.ElectricityFee + row.GasFee + row.RentFee + row.PenaltyFee + row.PropertyFee + row.RepairFee)
			row.CreditsTotal = round2(row.DepositReceived + row.OffsetAmount)
			row.RefundAmount = round2(math.Max(0, row.CreditsTotal-row.ChargesTotal))
			row.DueAmount = round2(math.Max(0, row.ChargesTotal-row.CreditsTotal))
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			items := checkoutSettlementItems(&row, currentUserID(c))
			if err := tx.Create(&items).Error; err != nil {
				return err
			}
			if err := tx.Model(&Tenant{}).Where("id = ? AND org_id = ?", current.ID, current.LedgerID).
				Updates(map[string]interface{}{"active": false, "move_out_date": moveOut, "updated_at": now}).Error; err != nil {
				return err
			}
			if err := tx.Model(&TenantMember{}).
				Where("tenant_id = ? AND org_id = ? AND active = ?", current.ID, current.LedgerID, true).
				Update("active", false).Error; err != nil {
				return err
			}
			if err := tx.Model(&TenantMember{}).
				Where("tenant_id = ? AND org_id = ? AND (move_out_date = '' OR move_out_date IS NULL)", current.ID, current.LedgerID).
				Update("move_out_date", moveOut).Error; err != nil {
				return err
			}
			settlement = &row
			return nil
		})
		if err != nil {
			if errors.Is(err, errCheckoutFinalReading) || errors.Is(err, errCheckoutSettlementAmounts) {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			if errors.Is(err, errCheckoutSharedRoom) {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			if isDuplicateCheckoutSettlement(err) {
				if existing, items, loadErr := loadCheckoutSettlementByTenant(db, tenant.ID); loadErr == nil && existing != nil {
					room, ok := loadCheckoutSettlementRoom(db, c, tenant)
					if !ok {
						return
					}
					response.Success(c, confirmedCheckoutSettlementPayload(db, tenant, room, existing, items))
					return
				}
			}
			logger.Error("rental: 确认退租结算单失败 tenant=%d: %v", tenant.ID, err)
			response.ErrorInternal(c, "确认退租结算单失败")
			return
		}

		var current Tenant
		if err := db.First(&current, tenant.ID).Error; err != nil {
			logger.Error("rental: 确认后读取租户失败 tenant=%d: %v", tenant.ID, err)
			response.ErrorInternal(c, "结算已保存，但读取租户状态失败，请刷新重试")
			return
		}
		items, err := loadCheckoutSettlementItems(db, settlement.ID)
		if err != nil {
			logger.Error("rental: 读取退租结算明细失败 settlement=%d: %v", settlement.ID, err)
			response.ErrorInternal(c, "结算已保存，但读取明细失败，请刷新重试")
			return
		}
		audit.Log(db, c, "rental.checkout_settlement.confirm", "checkout_settlement", settlement.ID,
			fmt.Sprintf("租户 %d，退租日 %s，应退 %.2f，应补 %.2f，未结账单 %.2f",
				current.ID, moveOut, settlement.RefundAmount, settlement.DueAmount, settlement.UnsettledBillsTotal))
		response.Success(c, confirmedCheckoutSettlementPayload(db, &current, room, settlement, items))
	}
}

func validateCheckoutSettlementAmounts(req *checkoutSettlementConfirmRequest) string {
	values := []struct {
		name  string
		value float64
	}{
		{"实收押金", req.DepositReceived}, {"水费", req.WaterFee}, {"电费", req.ElectricityFee}, {"燃气费", req.GasFee},
		{"租金", req.RentFee}, {"违约金", req.PenaltyFee}, {"物业费", req.PropertyFee}, {"维修费", req.RepairFee}, {"抵扣额", req.OffsetAmount},
	}
	for _, item := range values {
		if math.IsNaN(item.value) || math.IsInf(item.value, 0) || item.value < 0 {
			return item.name + "不能为负数或无效数字"
		}
		if item.value > checkoutSettlementMaxAmount {
			return item.name + "金额过大，请核对后重试"
		}
	}
	return ""
}

func validateCheckoutFinalReading(reading *CheckoutMeterReading) string {
	if reading == nil {
		return ""
	}
	values := []struct {
		name  string
		value float64
	}{
		{"水表末表", reading.Water}, {"电表末表", reading.Elec}, {"燃气末表", reading.Gas},
	}
	if reading.ElecPeak != nil {
		values = append(values, struct {
			name  string
			value float64
		}{"峰时末表", *reading.ElecPeak})
	}
	if reading.ElecValley != nil {
		values = append(values, struct {
			name  string
			value float64
		}{"谷时末表", *reading.ElecValley})
	}
	for _, item := range values {
		if math.IsNaN(item.value) || math.IsInf(item.value, 0) || item.value < 0 {
			return item.name + "不能为负数或无效数字"
		}
	}
	if (reading.ElecPeak == nil) != (reading.ElecValley == nil) {
		return "峰时与谷时末表必须同时填写"
	}
	return ""
}

func checkoutSettlementMoveOutDate(c *gin.Context, tenant *Tenant) (string, string) {
	moveOut := strings.TrimSpace(c.Query("move_out_date"))
	if c.Request.Method == http.MethodPost {
		moveOut = ""
	}
	if moveOut == "" {
		moveOut = strings.TrimSpace(tenant.MoveOutDate)
	}
	if moveOut == "" {
		moveOut = time.Now().Format("2006-01-02")
	}
	if !isValidDay(moveOut) {
		return "", "退租日期格式应为 YYYY-MM-DD"
	}
	if tenant.MoveInDate != "" && moveOut < tenant.MoveInDate {
		return "", "退租日期不能早于入住日期"
	}
	return moveOut, ""
}

func loadCheckoutSettlementRoom(db *gorm.DB, c *gin.Context, tenant *Tenant) (*Room, bool) {
	var room Room
	if err := db.Where("id = ? AND org_id = ?", tenant.RoomID, tenant.LedgerID).First(&room).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrorNotFound(c, "房源不存在")
		} else {
			logger.Error("rental: 退租结算读取房源失败 tenant=%d: %v", tenant.ID, err)
			response.ErrorInternal(c, "读取房源失败")
		}
		return nil, false
	}
	return &room, true
}

func loadCheckoutSettlementByTenant(db *gorm.DB, tenantID uint) (*CheckoutSettlement, []CheckoutSettlementItem, error) {
	var row CheckoutSettlement
	err := db.Where("tenant_id = ?", tenantID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	items, err := loadCheckoutSettlementItems(db, row.ID)
	if err != nil {
		return nil, nil, err
	}
	return &row, items, nil
}

func loadCheckoutSettlementItems(db *gorm.DB, settlementID uint) ([]CheckoutSettlementItem, error) {
	items := make([]CheckoutSettlementItem, 0, 8)
	err := db.Where("settlement_id = ?", settlementID).Order("sort_order ASC, id ASC").Find(&items).Error
	return items, err
}

func confirmedCheckoutSettlementPayload(db *gorm.DB, tenant *Tenant, room *Room, settlement *CheckoutSettlement, items []CheckoutSettlementItem) checkoutSettlementPreview {
	active, _ := checkoutActiveTenants(db, tenant)
	notice := "结算单只记录本次退租结果，不会修改历史账单或生成收款流水。"
	if settlement.SharedRoom {
		notice = "本结算单已明确确认同房多租户/换租场景下由当前租户承担的金额；历史账单未被修改。"
	}
	return checkoutSettlementPreview{
		Confirmed:                      true,
		Tenant:                         checkoutTenantSnapshot{ID: tenant.ID, Name: tenant.Name, Active: tenant.Active},
		Room:                           checkoutRoomSnapshot{ID: room.ID, RoomNo: room.RoomNo, RoomLabel: roomLocationLabel(*room)},
		MoveOutDate:                    settlement.MoveOutDate,
		SharedRoom:                     settlement.SharedRoom,
		RequiresSharedRoomConfirmation: false,
		ActiveTenants:                  checkoutTenantSnapshots(active),
		SharedTenantNames:              append([]string(nil), settlement.SharedTenants...),
		FinalReading:                   settlement.FinalReading,
		UnsettledBills:                 []checkoutBillSnapshot{},
		Settlement:                     settlement,
		Items:                          items,
		Notice:                         notice,
	}
}

func buildCheckoutSettlementPreview(db *gorm.DB, tenant *Tenant, room *Room, moveOut string) (checkoutSettlementPreview, error) {
	active, err := checkoutActiveTenants(db, tenant)
	if err != nil {
		return checkoutSettlementPreview{}, err
	}
	shared := checkoutRoomIsShared(tenant, active)
	reading, err := checkoutFinalReading(db, tenant, room, moveOut)
	if err != nil {
		return checkoutSettlementPreview{}, err
	}
	unsettled, outstanding, deposit, suggested, err := checkoutSettlementBills(db, tenant, moveOut, shared)
	if err != nil {
		return checkoutSettlementPreview{}, err
	}
	sharedNames := make([]string, 0, len(active))
	for _, t := range active {
		sharedNames = append(sharedNames, t.Name)
	}
	notice := "结算单只记录本次退租结果，不会修改历史账单或生成收款流水。"
	if shared {
		notice = "同房存在多名在租租户或已有新租户，账单按房间共享；请只确认本租户应承担的部分。"
	} else if len(unsettled) > 0 {
		notice = "未结账单按房间展示，请核对账单上的租户姓名；结算不会自动改写这些账单。"
	}
	return checkoutSettlementPreview{
		Tenant:                         checkoutTenantSnapshot{ID: tenant.ID, Name: tenant.Name, Active: tenant.Active},
		Room:                           checkoutRoomSnapshot{ID: room.ID, RoomNo: room.RoomNo, RoomLabel: roomLocationLabel(*room)},
		MoveOutDate:                    moveOut,
		SharedRoom:                     shared,
		RequiresSharedRoomConfirmation: shared,
		ActiveTenants:                  checkoutTenantSnapshots(active),
		SharedTenantNames:              sharedNames,
		FinalReading:                   reading,
		UnsettledBills:                 unsettled,
		OutstandingTotal:               outstanding,
		Deposit:                        deposit,
		Suggested:                      suggested,
		Notice:                         notice,
	}, nil
}

func checkoutActiveTenants(db *gorm.DB, tenant *Tenant) ([]Tenant, error) {
	active := make([]Tenant, 0)
	err := db.Where("room_id = ? AND org_id = ? AND active = ?", tenant.RoomID, tenant.LedgerID, true).
		Order("id ASC").Find(&active).Error
	return active, err
}

func checkoutTenantSnapshots(tenants []Tenant) []checkoutTenantSnapshot {
	out := make([]checkoutTenantSnapshot, 0, len(tenants))
	for _, t := range tenants {
		out = append(out, checkoutTenantSnapshot{ID: t.ID, Name: t.Name, Active: t.Active})
	}
	return out
}

func checkoutRoomIsShared(tenant *Tenant, active []Tenant) bool {
	if len(active) > 1 {
		return true
	}
	return !tenant.Active && len(active) == 1
}

type checkoutReadingPrices struct {
	waterMode            string
	water, elec, gas     float64
	elecTou              bool
	elecPeak, elecValley *float64
}

type checkoutMeterState struct {
	water, elec, gas     float64
	elecTou              bool
	elecPeak, elecValley *float64
}

func checkoutFloatPtr(value float64) *float64 { return &value }

func checkoutFloatValue(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func checkoutDefaultReadingPrices(db *gorm.DB, room *Room) checkoutReadingPrices {
	defaults := ledgerBillingDefaultsFor(db, room.LedgerID)
	cfg := effectiveRoomBilling(db, room)
	mode := normalizeWaterMode(cfg.WaterMode)
	if mode == "" {
		mode = defaults.WaterMode
	}
	water := cfg.WaterAmount
	if water <= 0 {
		if mode == waterModeMonthly {
			water = defaults.WaterMonthlyFee
		} else {
			water = defaults.WaterPrice
		}
	}
	elec, gas := defaults.ElecPrice, defaults.GasPrice
	if room.ElecPrice > 0 {
		elec = room.ElecPrice
	}
	if room.GasPrice > 0 {
		gas = room.GasPrice
	}
	prices := checkoutReadingPrices{
		waterMode: mode, water: water, elec: elec, gas: gas, elecTou: room.ElecTou,
	}
	if room.ElecTou {
		peak, valley := resolveElecTOUPrices(db, room)
		prices.elecPeak, prices.elecValley = checkoutFloatPtr(peak), checkoutFloatPtr(valley)
	}
	return prices
}

func checkoutBillReadingPrices(bill Bill, fallback checkoutReadingPrices) checkoutReadingPrices {
	prices := fallback
	if mode := normalizeWaterMode(bill.WaterMode); mode != "" {
		prices.waterMode = mode
	}
	prices.water, prices.elec, prices.gas = bill.WaterPrice, bill.ElecPrice, bill.GasPrice
	if bill.ElecTou {
		prices.elecTou = true
		prices.elecPeak = checkoutFloatPtr(bill.ElecPeakPrice)
		prices.elecValley = checkoutFloatPtr(bill.ElecValleyPrice)
	}
	return prices
}

func checkoutInitialMeterState(tenant *Tenant, room *Room) checkoutMeterState {
	state := checkoutMeterState{
		water: room.InitialWater, elec: room.InitialElec, gas: room.InitialGas,
		elecTou: room.ElecTou,
	}
	if tenant.InitWater > 0 {
		state.water = tenant.InitWater
	}
	if tenant.InitElec > 0 {
		state.elec = tenant.InitElec
	}
	if tenant.InitGas > 0 {
		state.gas = tenant.InitGas
	}
	if room.ElecTou {
		var peak, valley float64
		if tenant.InitElec > 0 {
			peak, valley = tenant.InitElec, 0
		} else {
			peak, valley = elecTOULastFor(room, state.elec, room.InitialElecPeak, room.InitialElecValley, false)
		}
		state.elecPeak, state.elecValley = checkoutFloatPtr(peak), checkoutFloatPtr(valley)
	}
	return state
}

func checkoutDeriveTOUState(room *Room, state checkoutMeterState, tou bool) checkoutMeterState {
	state.elecTou = tou
	if !tou {
		state.elecPeak, state.elecValley = nil, nil
		return state
	}
	peak, valley := elecTOULastFor(room, state.elec, room.InitialElecPeak, room.InitialElecValley, false)
	state.elecPeak, state.elecValley = checkoutFloatPtr(peak), checkoutFloatPtr(valley)
	return state
}

// checkoutPreviousMeterState 取末表之前的最近一条读数。抄表台账与账单都可能
// 提供读数，因此按证据日期与账期选更近的一条；同账期账单尚未结束时用 *_last，
// 已先于抄表结束时用 *_now 作为上期。
func checkoutPreviousMeterState(db *gorm.DB, tenant *Tenant, room *Room, currentPeriod string, bill *Bill, tou bool, moveOut, currentDate string) (checkoutMeterState, error) {
	var prior MeterRecord
	err := db.Where("room_id = ? AND org_id = ? AND period < ? AND (read_at = '' OR read_at IS NULL OR read_at <= ?)", room.ID, room.LedgerID, currentPeriod, moveOut).
		Order("period DESC, id DESC").First(&prior).Error
	priorFound := err == nil
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return checkoutMeterState{}, err
	}
	if bill != nil && bill.Period == currentPeriod {
		// 锚点账期的账单可能先于同账期抄表结束；此时账单的 *_now 才是上期。
		water, elec, gas := bill.WaterLast, bill.ElecLast, bill.GasLast
		peak, valley := bill.ElecPeakLast, bill.ElecValleyLast
		if coverageEndOf(*bill) < currentDate {
			water, elec, gas = bill.WaterNow, bill.ElecNow, bill.GasNow
			peak, valley = bill.ElecPeakNow, bill.ElecValleyNow
		}
		state := checkoutMeterState{water: water, elec: elec, gas: gas}
		if bill.ElecTou {
			state.elecTou = true
			state.elecPeak = checkoutFloatPtr(peak)
			state.elecValley = checkoutFloatPtr(valley)
			return state, nil
		}
		return checkoutDeriveTOUState(room, state, tou), nil
	}
	if bill != nil && bill.Period < currentPeriod && (!priorFound || bill.Period > prior.Period) {
		state := checkoutMeterState{water: bill.WaterNow, elec: bill.ElecNow, gas: bill.GasNow}
		if bill.ElecTou {
			state.elecTou = true
			state.elecPeak = checkoutFloatPtr(bill.ElecPeakNow)
			state.elecValley = checkoutFloatPtr(bill.ElecValleyNow)
			return state, nil
		}
		return checkoutDeriveTOUState(room, state, tou), nil
	}
	if priorFound {
		state := checkoutMeterState{water: prior.Water, elec: prior.Elec, gas: prior.Gas}
		return checkoutDeriveTOUState(room, state, tou), nil
	}
	return checkoutInitialMeterState(tenant, room), nil
}

func checkoutFinalTOUReadings(record MeterRecord, previous checkoutMeterState, bill *Bill, billFound bool) (float64, float64) {
	if billFound && bill.Period == record.Period && bill.ElecTou {
		peak, valley := bill.ElecPeakNow, bill.ElecValleyNow
		if math.Abs(peak+valley-record.Elec) <= feeTolerance {
			return peak, valley
		}
	}
	extra := usage(previous.elec, record.Elec)
	return checkoutFloatValue(previous.elecPeak) + extra, checkoutFloatValue(previous.elecValley)
}

func checkoutFinalReading(db *gorm.DB, tenant *Tenant, room *Room, moveOut string) (CheckoutMeterReading, error) {
	bill, record, err := checkoutLatestReadingEvidence(db, tenant, room, moveOut)
	if err != nil {
		return CheckoutMeterReading{}, err
	}
	prices := checkoutDefaultReadingPrices(db, room)
	if bill != nil {
		prices = checkoutBillReadingPrices(*bill, prices)
	}
	reading := CheckoutMeterReading{
		Source: "missing", Missing: true, WaterMode: prices.waterMode, ElecTou: prices.elecTou,
		WaterPrice: checkoutFloatPtr(prices.water), ElecPrice: checkoutFloatPtr(prices.elec), GasPrice: checkoutFloatPtr(prices.gas),
		ElecPeakPrice: prices.elecPeak, ElecValleyPrice: prices.elecValley,
	}

	// 证据实际日期较新者优先；同日期再比账期，仍相同则账单快照优先，避免
	// 同账期台账未随账单更新。抄表记录还必须满足 read_at <= 实际退租日。
	switch {
	case bill != nil && (record == nil || checkoutBillEvidencePreferred(*bill, *record)):
		reading.Water, reading.Elec, reading.Gas = bill.WaterNow, bill.ElecNow, bill.GasNow
		reading.WaterLast, reading.ElecLast, reading.GasLast = checkoutFloatPtr(bill.WaterLast), checkoutFloatPtr(bill.ElecLast), checkoutFloatPtr(bill.GasLast)
		if bill.ElecTou {
			reading.ElecPeak, reading.ElecValley = checkoutFloatPtr(bill.ElecPeakNow), checkoutFloatPtr(bill.ElecValleyNow)
			reading.ElecPeakLast, reading.ElecValleyLast = checkoutFloatPtr(bill.ElecPeakLast), checkoutFloatPtr(bill.ElecValleyLast)
		} else if prices.elecTou {
			previous := checkoutDeriveTOUState(room, checkoutMeterState{elec: bill.ElecLast}, true)
			extra := usage(previous.elec, bill.ElecNow)
			reading.ElecPeak = checkoutFloatPtr(checkoutFloatValue(previous.elecPeak) + extra)
			reading.ElecValley = previous.elecValley
			reading.ElecPeakLast, reading.ElecValleyLast = previous.elecPeak, previous.elecValley
		}
		reading.Source, reading.Period, reading.Missing = "bill", bill.Period, false
	case record != nil:
		previousBill := bill
		if previousBill != nil && !checkoutBillHasMeterEvidence(*previousBill) {
			previousBill = nil
		}
		previous, err := checkoutPreviousMeterState(db, tenant, room, record.Period, previousBill, prices.elecTou, moveOut, checkoutRecordEvidenceDate(*record))
		if err != nil {
			return CheckoutMeterReading{}, err
		}
		reading.Water, reading.Elec, reading.Gas = record.Water, record.Elec, record.Gas
		reading.WaterLast, reading.ElecLast, reading.GasLast = checkoutFloatPtr(previous.water), checkoutFloatPtr(previous.elec), checkoutFloatPtr(previous.gas)
		if prices.elecTou {
			peak, valley := checkoutFinalTOUReadings(*record, previous, previousBill, previousBill != nil && previousBill.Period == record.Period)
			reading.ElecPeak, reading.ElecValley = checkoutFloatPtr(peak), checkoutFloatPtr(valley)
			reading.ElecPeakLast, reading.ElecValleyLast = previous.elecPeak, previous.elecValley
		}
		reading.Source, reading.Period, reading.ReadAt, reading.Missing = "meter_record", record.Period, record.ReadAt, false
	default:
		previous := checkoutInitialMeterState(tenant, room)
		reading.Water, reading.Elec, reading.Gas = previous.water, previous.elec, previous.gas
		reading.WaterLast, reading.ElecLast, reading.GasLast = checkoutFloatPtr(previous.water), checkoutFloatPtr(previous.elec), checkoutFloatPtr(previous.gas)
		if prices.elecTou {
			reading.ElecPeak, reading.ElecValley = previous.elecPeak, previous.elecValley
			reading.ElecPeakLast, reading.ElecValleyLast = previous.elecPeak, previous.elecValley
		}
	}
	checkoutApplyReadingUsage(&reading)
	return reading, nil
}

// checkoutLatestReadingEvidence 只接受实际租期内、且不晚于退租日的证据。
// 账单用覆盖区间判断有效日；抄表记录优先用 read_at，老数据没有 read_at 时
// 退回账期所在月份，避免把缺日期的存量记录全部误判为无效。
// 纯费用账单/自定义订单没有读数快照，只能作为欠费线索，不能冒充 0 末表。
func checkoutLatestReadingEvidence(db *gorm.DB, tenant *Tenant, room *Room, moveOut string) (*Bill, *MeterRecord, error) {
	moveOutPeriod := moveOut[:7]
	bills := make([]Bill, 0)
	if err := db.Where("room_id = ? AND org_id = ? AND period <= ?", room.ID, room.LedgerID, moveOutPeriod).
		Order("period DESC, id DESC").Find(&bills).Error; err != nil {
		return nil, nil, err
	}
	var bill *Bill
	for i := range bills {
		if checkoutBillEvidenceValid(bills[i], tenant, moveOut) && checkoutBillHasMeterEvidence(bills[i]) {
			bill = &bills[i]
			break
		}
	}

	records := make([]MeterRecord, 0)
	if err := db.Where("room_id = ? AND org_id = ? AND period <= ? AND (read_at = '' OR read_at IS NULL OR read_at <= ?)", room.ID, room.LedgerID, moveOutPeriod, moveOut).
		Order("period DESC, id DESC").Find(&records).Error; err != nil {
		return nil, nil, err
	}
	var record *MeterRecord
	for i := range records {
		if checkoutRecordEvidenceValid(records[i], tenant, moveOut) {
			record = &records[i]
			break
		}
	}
	return bill, record, nil
}

func checkoutBillEvidenceValid(bill Bill, tenant *Tenant, moveOut string) bool {
	if len(bill.Period) != 7 || bill.Period > moveOut[:7] {
		return false
	}
	start, end := coverageStartOf(bill), coverageEndOf(bill)
	if !isValidDay(start) || !isValidDay(end) || end < start || start > moveOut || end > moveOut {
		return false
	}
	return tenant.MoveInDate == "" || end >= tenant.MoveInDate
}

func checkoutRecordEvidenceValid(record MeterRecord, tenant *Tenant, moveOut string) bool {
	if len(record.Period) != 7 || record.Period > moveOut[:7] {
		return false
	}
	if readAt := strings.TrimSpace(record.ReadAt); readAt != "" {
		if !isValidDay(readAt) || readAt > moveOut {
			return false
		}
		return tenant.MoveInDate == "" || readAt >= tenant.MoveInDate
	}
	// 老数据没有抄表日期时，账期是唯一可用的时间证据；仍须落在实际租期内。
	return tenant.MoveInDate == "" || record.Period >= tenant.MoveInDate[:7]
}

func checkoutRecordEvidenceDate(record MeterRecord) string {
	if readAt := strings.TrimSpace(record.ReadAt); readAt != "" {
		return readAt
	}
	return coverageEndFromPeriod(record.Period)
}

// checkoutBillHasMeterEvidence 兼容只有费用、没有读数快照的老账单：这类账单
// 仍可用于欠费线索，但不应压过抄表台账里的真实读数，也不能冒充 0 末表。
func checkoutBillHasMeterEvidence(bill Bill) bool {
	return bill.WaterLast != 0 || bill.WaterNow != 0 ||
		bill.ElecLast != 0 || bill.ElecNow != 0 ||
		bill.GasLast != 0 || bill.GasNow != 0 ||
		bill.ElecPeakLast != 0 || bill.ElecPeakNow != 0 ||
		bill.ElecValleyLast != 0 || bill.ElecValleyNow != 0
}

// checkoutBillEvidencePreferred 先比证据实际日期（账单覆盖末日 / 抄表日），
// 再比账期；仍相同则账单快照优先，避免同账期台账未随账单更新。
func checkoutBillEvidencePreferred(bill Bill, record MeterRecord) bool {
	if !checkoutBillHasMeterEvidence(bill) {
		return false
	}
	billDate, recordDate := coverageEndOf(bill), checkoutRecordEvidenceDate(record)
	if billDate != recordDate {
		return billDate > recordDate
	}
	if bill.Period != record.Period {
		return bill.Period > record.Period
	}
	return true
}

func checkoutApplyReadingUsage(reading *CheckoutMeterReading) {
	reading.WaterUsage = checkoutFloatPtr(round2(usage(checkoutFloatValue(reading.WaterLast), reading.Water)))
	reading.ElecUsage = checkoutFloatPtr(round2(usage(checkoutFloatValue(reading.ElecLast), reading.Elec)))
	reading.GasUsage = checkoutFloatPtr(round2(usage(checkoutFloatValue(reading.GasLast), reading.Gas)))
	if reading.ElecTou && reading.ElecPeak != nil && reading.ElecValley != nil {
		reading.ElecPeakUsage = checkoutFloatPtr(round2(usage(checkoutFloatValue(reading.ElecPeakLast), *reading.ElecPeak)))
		reading.ElecValleyUsage = checkoutFloatPtr(round2(usage(checkoutFloatValue(reading.ElecValleyLast), *reading.ElecValley)))
	} else {
		reading.ElecPeakUsage, reading.ElecValleyUsage = nil, nil
	}
}

func checkoutManualFinalReading(base, input CheckoutMeterReading, moveOut string) (CheckoutMeterReading, error) {
	reading := base
	reading.Water, reading.Elec, reading.Gas = input.Water, input.Elec, input.Gas
	reading.Source, reading.Period, reading.ReadAt, reading.Missing = "manual", moveOut[:7], moveOut, false

	if reading.Water < checkoutFloatValue(base.WaterLast) {
		return reading, fmt.Errorf("%w：水表末表不能低于上期读数", errCheckoutFinalReading)
	}
	if reading.Gas < checkoutFloatValue(base.GasLast) {
		return reading, fmt.Errorf("%w：燃气末表不能低于上期读数", errCheckoutFinalReading)
	}
	if base.ElecTou {
		if input.ElecPeak != nil && input.ElecValley != nil {
			reading.ElecPeak = checkoutFloatPtr(*input.ElecPeak)
			reading.ElecValley = checkoutFloatPtr(*input.ElecValley)
			reading.Elec = round2(*input.ElecPeak + *input.ElecValley)
		} else if base.ElecPeak != nil && base.ElecValley != nil && math.Abs(input.Elec-base.Elec) <= feeTolerance {
			reading.ElecPeak, reading.ElecValley = base.ElecPeak, base.ElecValley
		} else {
			return reading, fmt.Errorf("%w：峰谷分时房请同时填写峰、谷末表", errCheckoutFinalReading)
		}
		if *reading.ElecPeak < checkoutFloatValue(base.ElecPeakLast) {
			return reading, fmt.Errorf("%w：峰时末表不能低于上期读数", errCheckoutFinalReading)
		}
		if *reading.ElecValley < checkoutFloatValue(base.ElecValleyLast) {
			return reading, fmt.Errorf("%w：谷时末表不能低于上期读数", errCheckoutFinalReading)
		}
		if reading.Elec < checkoutFloatValue(base.ElecLast) {
			return reading, fmt.Errorf("%w：电表末表不能低于上期读数", errCheckoutFinalReading)
		}
	} else {
		if input.ElecPeak != nil || input.ElecValley != nil {
			return reading, fmt.Errorf("%w：当前房源未启用峰谷分时，不能提交峰谷末表", errCheckoutFinalReading)
		}
		reading.ElecPeak, reading.ElecValley = nil, nil
		if reading.Elec < checkoutFloatValue(base.ElecLast) {
			return reading, fmt.Errorf("%w：电表末表不能低于上期读数", errCheckoutFinalReading)
		}
	}
	checkoutApplyReadingUsage(&reading)
	return reading, nil
}

func checkoutRecalculatedFees(reading CheckoutMeterReading) (water, electricity, gas float64) {
	if reading.WaterMode == waterModeMonthly {
		water = round2(checkoutFloatValue(reading.WaterPrice))
	} else {
		water = meterFee(checkoutFloatValue(reading.WaterLast), reading.Water, checkoutFloatValue(reading.WaterPrice))
	}
	if reading.ElecTou {
		electricity = elecFee(true, checkoutFloatValue(reading.ElecLast), reading.Elec, checkoutFloatValue(reading.ElecPrice),
			checkoutFloatValue(reading.ElecPeakLast), checkoutFloatValue(reading.ElecPeak),
			checkoutFloatValue(reading.ElecValleyLast), checkoutFloatValue(reading.ElecValley),
			checkoutFloatValue(reading.ElecPeakPrice), checkoutFloatValue(reading.ElecValleyPrice))
	} else {
		electricity = meterFee(checkoutFloatValue(reading.ElecLast), reading.Elec, checkoutFloatValue(reading.ElecPrice))
	}
	gas = meterFee(checkoutFloatValue(reading.GasLast), reading.Gas, checkoutFloatValue(reading.GasPrice))
	return water, electricity, gas
}

func checkoutSettlementBills(db *gorm.DB, tenant *Tenant, moveOut string, shared bool) ([]checkoutBillSnapshot, float64, checkoutDepositEvidence, checkoutSettlementSuggestions, error) {
	deposit := checkoutDepositEvidence{Declared: round2(tenant.Deposit), Items: append([]DepositItem(nil), tenant.DepositItems...)}
	suggested := checkoutSettlementSuggestions{}
	bills := make([]Bill, 0)
	query := db.Where("room_id = ? AND org_id = ? AND period <= ?", tenant.RoomID, tenant.LedgerID, moveOut[:7])
	if err := excludeMergedSourceBillsAsOf(query, moveOut[:7]).
		Order("period DESC, id DESC").Find(&bills).Error; err != nil {
		return nil, 0, deposit, suggested, err
	}

	unsettled := make([]checkoutBillSnapshot, 0)
	eligibleBills := make([]Bill, 0)
	eligibleIDs := make([]uint, 0)
	// 历史累计欠缴必须按「本期费用 - 实收」净额求和，不能用 payable：
	// payable 已含 carry_in，逐单累加会把上一期欠款重复计入。多收账单也要参与，
	// 才能像总览统计一样自然冲减欠款。
	var outstandingNet float64
	for _, bill := range bills {
		if !checkoutBillStartsByMoveOut(bill, moveOut) {
			continue
		}
		payable := checkoutBillPayable(bill)
		due := arrears(payable, bill.PaidAmount)
		outstandingNet = round2(outstandingNet + bill.TotalAmount - bill.PaidAmount)
		eligible := checkoutBillEligibleForTenant(bill, tenant, shared)
		if due > feeTolerance {
			unsettled = append(unsettled, checkoutBillSnapshot{
				ID: bill.ID, Period: bill.Period, TenantName: bill.TenantName,
				Payable: round2(payable), PaidAmount: round2(bill.PaidAmount), Arrears: due,
				Status: bill.Status, DepositFee: round2(bill.DepositFee), EligibleForTenant: eligible,
			})
		}
		if eligible {
			eligibleBills = append(eligibleBills, bill)
			eligibleIDs = append(eligibleIDs, bill.ID)
			deposit.Billed = round2(deposit.Billed + bill.DepositFee)
		}
	}
	outstanding := round2(math.Max(0, outstandingNet))

	if len(eligibleIDs) > 0 {
		items := make([]BillItem, 0)
		if err := db.Where("bill_id IN ?", eligibleIDs).Find(&items).Error; err != nil {
			return nil, 0, deposit, suggested, err
		}
		payments := make([]Payment, 0)
		if err := db.Where("bill_id IN ? AND reversed_at IS NULL", eligibleIDs).Order("paid_at ASC, id ASC").Find(&payments).Error; err != nil {
			return nil, 0, deposit, suggested, err
		}
		charges := make(map[uint]map[string]float64)
		for _, item := range items {
			if charges[item.BillID] == nil {
				charges[item.BillID] = make(map[string]float64)
			}
			charges[item.BillID][item.FeeKey] = round2(charges[item.BillID][item.FeeKey] + item.Amount)
		}
		paids := make(map[uint]map[string]float64)
		for _, payment := range payments {
			if paids[payment.BillID] == nil {
				paids[payment.BillID] = make(map[string]float64)
			}
			for _, share := range paymentItems(payment.Items) {
				paids[payment.BillID][share.Key] = round2(paids[payment.BillID][share.Key] + share.Amount)
				if share.Key == feeKeyDeposit || strings.HasPrefix(share.Key, feeKeyDeposit+":") {
					deposit.PaidAllocated = round2(deposit.PaidAllocated + share.Amount)
				}
			}
		}
		for _, bill := range eligibleBills {
			if arrears(checkoutBillPayable(bill), bill.PaidAmount) <= feeTolerance {
				continue
			}
			for key, charge := range charges[bill.ID] {
				due := arrears(charge, paids[bill.ID][key])
				if due <= feeTolerance {
					continue
				}
				switch key {
				case feeKeyRent:
					suggested.Rent = round2(suggested.Rent + due)
				case feeKeyWater:
					suggested.Water = round2(suggested.Water + due)
				case feeKeyElec:
					suggested.Electricity = round2(suggested.Electricity + due)
				case feeKeyGas:
					suggested.Gas = round2(suggested.Gas + due)
				}
			}
		}
	}
	if deposit.PaidAllocated > 0 {
		suggested.DepositReceived = deposit.PaidAllocated
	} else {
		suggested.DepositReceived = deposit.Declared
	}
	if err := db.Model(&TenantAttachment{}).
		Where("tenant_id = ? AND org_id = ? AND label = ?", tenant.ID, tenant.LedgerID, attachmentLabelDeposit).
		Count(&deposit.PhotoCount).Error; err != nil {
		return nil, 0, deposit, suggested, err
	}
	return unsettled, outstanding, deposit, suggested, nil
}

// checkoutBillStartsByMoveOut 用账单实际覆盖起始日判断是否已进入本次结算。
// 老数据没有 coverage 快照（或快照损坏）时退回账期月份，避免把同月未来区间
// 的账单算进退租欠款。
func checkoutBillStartsByMoveOut(bill Bill, moveOut string) bool {
	start, ok := parseCoverageDate(coverageStartOf(bill), false)
	if !ok {
		return len(bill.Period) == 7 && bill.Period <= moveOut[:7]
	}
	moveOutDay, err := time.ParseInLocation("2006-01-02", moveOut, time.Local)
	if err != nil {
		return false
	}
	return !start.After(moveOutDay)
}

func checkoutBillPayable(bill Bill) float64 {
	if bill.Payable != 0 {
		return bill.Payable
	}
	return bill.TotalAmount
}

func checkoutBillEligibleForTenant(bill Bill, tenant *Tenant, shared bool) bool {
	if shared {
		return false
	}
	if tenant.MoveInDate != "" && len(bill.Period) >= 7 && bill.Period < tenant.MoveInDate[:7] {
		return false
	}
	name := strings.TrimSpace(bill.TenantName)
	if name == "" {
		return true
	}
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '、' || r == ',' || r == '，' }) {
		if strings.TrimSpace(part) == strings.TrimSpace(tenant.Name) {
			return true
		}
	}
	return false
}

func checkoutSettlementItems(settlement *CheckoutSettlement, userID uint) []CheckoutSettlementItem {
	items := []CheckoutSettlementItem{
		{UserID: userID, LedgerID: settlement.LedgerID, SettlementID: settlement.ID, FeeKey: feeKeyRent, Name: "租金", Kind: checkoutItemKindCharge, Amount: settlement.RentFee, SortOrder: 10},
		{UserID: userID, LedgerID: settlement.LedgerID, SettlementID: settlement.ID, FeeKey: feeKeyWater, Name: "水费", Kind: checkoutItemKindCharge, Amount: settlement.WaterFee, SortOrder: 20},
		{UserID: userID, LedgerID: settlement.LedgerID, SettlementID: settlement.ID, FeeKey: feeKeyElec, Name: "电费", Kind: checkoutItemKindCharge, Amount: settlement.ElectricityFee, SortOrder: 30},
		{UserID: userID, LedgerID: settlement.LedgerID, SettlementID: settlement.ID, FeeKey: feeKeyGas, Name: "燃气费", Kind: checkoutItemKindCharge, Amount: settlement.GasFee, SortOrder: 35},
		{UserID: userID, LedgerID: settlement.LedgerID, SettlementID: settlement.ID, FeeKey: "penalty", Name: "违约金", Kind: checkoutItemKindCharge, Amount: settlement.PenaltyFee, SortOrder: 40},
		{UserID: userID, LedgerID: settlement.LedgerID, SettlementID: settlement.ID, FeeKey: "repair", Name: "维修费", Kind: checkoutItemKindCharge, Amount: settlement.RepairFee, SortOrder: 50},
		{UserID: userID, LedgerID: settlement.LedgerID, SettlementID: settlement.ID, FeeKey: feeKeyDeposit, Name: "实收押金", Kind: checkoutItemKindCredit, Amount: settlement.DepositReceived, Detail: "退租结算可退押金", SortOrder: 60},
		{UserID: userID, LedgerID: settlement.LedgerID, SettlementID: settlement.ID, FeeKey: "offset", Name: "抵扣额", Kind: checkoutItemKindCredit, Amount: settlement.OffsetAmount, Detail: "已确认的其他抵扣", SortOrder: 70},
	}
	if settlement.PropertyFee > 0 {
		items = append(items, CheckoutSettlementItem{UserID: userID, LedgerID: settlement.LedgerID, SettlementID: settlement.ID, FeeKey: "property", Name: "物业费", Kind: checkoutItemKindCharge, Amount: settlement.PropertyFee, SortOrder: 45})
	}
	return items
}

func isDuplicateCheckoutSettlement(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return strings.Contains(text, "UNIQUE constraint failed") && strings.Contains(text, "checkout_settlements.")
}
