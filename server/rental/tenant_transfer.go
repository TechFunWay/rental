// tenant_transfer.go — 换房（同台账内把在租租户从旧房转到新房）。
//
// 粉丝场景（2026-12-25 群聊）：租客住到 10 号要换到另一间、租金不一样，
// 希望「10 天旧房房租 + 20 天新房房租」，并且把租户资料直接转入新房，
// 而不是先退租再把电话、身份证、合同、押金单重新录一遍。
//
// 一次换房 = 「旧房退租结算」+「新房建档 + 资料迁移」+「新房首期按天折算账单」，
// 全部在同一个立即事务里完成：
//   - 旧房：生成退租结算单（换房日、末表读数、按天租金参考），旧租户标记退租、
//     成员标记搬离；同房多人在租时沿用退租结算的口径，要求先走退租结算。
//   - 押金：默认随迁到新房（旧结算不重复退押金、新房首期账单不重复收押金），
//     与真实场景里「同一房东、押金继续押着」一致。
//   - 新房：复制租户资料 / 成员 / 附件（含押金单照片）/ 合同文件 / 常设费用 /
//     绑定账号，按旧租户的出账锚点续上新的计费周期，首期账单只收换房日起
//     到周期末的按天折算租金（水电从入住底数起算，用量 0）。
//   - 换房日期必填且不早于原入住日期；新房必须是同台账、未归档、没有在租租户的空房。
package rental

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"smallgo/server/audit"
	"smallgo/server/logger"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// tenantTransferRequest 换房确认入参。金额字段与退租结算同一口径：
// 后端用同一套校验（非负、上限）与末表复算，前端预填只是方便修改。
type tenantTransferRequest struct {
	NewRoomID    uint                  `json:"new_room_id"`
	SwitchDate   string                `json:"switch_date"`
	FinalReading *CheckoutMeterReading `json:"final_reading"`
	AutoCalcFees bool                  `json:"auto_calc_fees"`
	WaterFee     float64               `json:"water_fee"`
	ElecFee      float64               `json:"electricity_fee"`
	GasFee       float64               `json:"gas_fee"`
	RentFee      float64               `json:"rent_fee"`
	PenaltyFee   float64               `json:"penalty_fee"`
	PropertyFee  float64               `json:"property_fee"`
	RepairFee    float64               `json:"repair_fee"`
	OffsetAmount float64               `json:"offset_amount"`
	// 新房入住底数（表底数）：作为新租户首期账单的起算读数。
	InitWater float64 `json:"init_water"`
	InitElec  float64 `json:"init_elec"`
	InitGas   float64 `json:"init_gas"`
	// LeaseEndDate 新房到期日；留空 = 沿用旧到期日（若已过期则留空）。
	LeaseEndDate string `json:"lease_end_date"`
	// CreateNewBill 是否同时生成新房首期按天折算账单，默认 true。
	CreateNewBill *bool `json:"create_new_bill"`
	// NewRent 新房首期账单租金；不传按新房默认租金与剩余天数自动折算。
	NewRent *float64 `json:"new_rent"`
	Note    string   `json:"note"`
}

// transferCycleInfo 计费周期与按天折算参考（只用于预览与展示，不落库）。
type transferCycleInfo struct {
	Period        string  `json:"period"`
	Start         string  `json:"start"`
	End           string  `json:"end"`
	FullDays      int     `json:"full_days"`
	Days          int     `json:"days"`
	AnchorDay     int     `json:"anchor_day"`
	RentBase      float64 `json:"rent_base"`
	RentReference float64 `json:"rent_reference"`
	HasBill       bool    `json:"has_bill"`
	BillID        uint    `json:"bill_id,omitempty"`
	BillPayable   float64 `json:"bill_payable,omitempty"`
	BillPaid      float64 `json:"bill_paid,omitempty"`
}

// transferRoomInfo 可选新房源（含不可选原因）。
type transferRoomInfo struct {
	ID                uint     `json:"id"`
	RoomNo            string   `json:"room_no"`
	RoomLabel         string   `json:"room_label"`
	DefaultRent       float64  `json:"default_rent"`
	Available         bool     `json:"available"`
	UnavailableReason string   `json:"unavailable_reason,omitempty"`
	ActiveTenants     []string `json:"active_tenants,omitempty"`
}

// transferReadingSnapshot 新房入住底数建议值。
type transferReadingSnapshot struct {
	Water float64 `json:"water"`
	Elec  float64 `json:"elec"`
	Gas   float64 `json:"gas"`
}

// tenantTransferPreview 换房预览：旧房退租线索 + 按天折算参考 + 可选新房源。
type tenantTransferPreview struct {
	Confirmed        bool                          `json:"confirmed"`
	Tenant           checkoutTenantSnapshot        `json:"tenant"`
	OldRoom          checkoutRoomSnapshot          `json:"old_room"`
	SwitchDate       string                        `json:"switch_date"`
	SharedRoom       bool                          `json:"shared_room"`
	HasSettlement    bool                          `json:"has_settlement"`
	FinalReading     CheckoutMeterReading          `json:"final_reading"`
	UnsettledBills   []checkoutBillSnapshot        `json:"unsettled_bills"`
	OutstandingTotal float64                       `json:"outstanding_total"`
	Deposit          checkoutDepositEvidence       `json:"deposit"`
	Suggested        checkoutSettlementSuggestions `json:"suggested"`
	OldCycle         transferCycleInfo             `json:"old_cycle"`
	NewRoom          *transferRoomInfo             `json:"new_room,omitempty"`
	NewCycle         *transferCycleInfo            `json:"new_cycle,omitempty"`
	NewInitReading   *transferReadingSnapshot      `json:"new_init_reading,omitempty"`
	AvailableRooms   []transferRoomInfo            `json:"available_rooms"`
	Notice           string                        `json:"notice"`
}

// tenantTransferResult 换房确认结果。
type tenantTransferResult struct {
	Message              string  `json:"message"`
	OldTenantID          uint    `json:"old_tenant_id"`
	NewTenantID          uint    `json:"new_tenant_id"`
	NewRoomID            uint    `json:"new_room_id"`
	NewRoomLabel         string  `json:"new_room_label"`
	SettlementID         uint    `json:"settlement_id"`
	SettlementNo         string  `json:"settlement_no"`
	RefundAmount         float64 `json:"refund_amount"`
	DueAmount            float64 `json:"due_amount"`
	DepositCarried       float64 `json:"deposit_carried"`
	NewBillID            uint    `json:"new_bill_id,omitempty"`
	NewBillPeriod        string  `json:"new_bill_period,omitempty"`
	NewBillPayable       float64 `json:"new_bill_payable,omitempty"`
	NewBillRent          float64 `json:"new_bill_rent,omitempty"`
	NewBillSkippedReason string  `json:"new_bill_skipped_reason,omitempty"`
	CopiedMembers        int     `json:"copied_members"`
	CopiedAttachments    int     `json:"copied_attachments"`
	CopiedContracts      int     `json:"copied_contracts"`
	CopiedFeeItems       int     `json:"copied_fee_items"`
	SkippedFiles         int     `json:"skipped_files"`
	AccountMoved         bool    `json:"account_moved"`
}

func setupTenantTransferRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 读并集、写单台账：预览需要租户 + 账单两边都能看；确认先要求租户操作档，
	// 处理函数里再按租户所属台账复核账单操作档（会建结算单与新账单）。
	view := requireModule(db, ModuleTenants, PermView)
	edit := requireLedgerModule(db, ModuleTenants, PermEdit)
	api.GET("/rental/tenants/:id/transfer/preview", view, requireModule(db, ModuleBills, PermView), handleTenantTransferPreview(db))
	api.POST("/rental/tenants/:id/transfer", edit, handleTenantTransfer(db))
}

// handleTenantTransferPreview 换房预览。query: switch_date、new_room_id（选填）。
func handleTenantTransferPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleBills, PermView) {
			return
		}
		switchDate, msg := transferSwitchDate(c.Query("switch_date"), tenant)
		if msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		newRoomID := uint(0)
		if raw := strings.TrimSpace(c.Query("new_room_id")); raw != "" {
			newRoomID = uint(atoiSafe(raw))
		}
		preview, err := buildTenantTransferPreview(db, tenant, switchDate, newRoomID)
		if err != nil {
			logger.Error("rental: 换房预览失败 tenant=%d: %v", tenant.ID, err)
			response.ErrorInternal(c, "换房预览失败")
			return
		}
		response.Success(c, preview)
	}
}

func atoiSafe(v string) int {
	n := 0
	for _, r := range strings.TrimSpace(v) {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
		if n > math.MaxInt32 {
			return 0
		}
	}
	return n
}

// transferSwitchDate 规范化并校验换房日期：默认今天，不能早于原入住日期。
func transferSwitchDate(raw string, tenant *Tenant) (string, string) {
	switchDate := strings.TrimSpace(raw)
	if switchDate == "" {
		switchDate = time.Now().Format("2006-01-02")
	}
	if !isValidDay(switchDate) {
		return "", "换房日期格式应为 YYYY-MM-DD"
	}
	if tenant.MoveInDate != "" {
		if moveIn := normalizeDate(tenant.MoveInDate); moveIn != "" && switchDate < moveIn {
			return "", "换房日期不能早于原入住日期（" + moveIn + "）"
		}
	}
	return switchDate, ""
}

// buildTenantTransferPreview 组装换房预览。只读，不写库。
func buildTenantTransferPreview(db *gorm.DB, tenant *Tenant, switchDate string, newRoomID uint) (*tenantTransferPreview, error) {
	oldRoom, err := loadTransferRoom(db, tenant.LedgerID, tenant.RoomID)
	if err != nil {
		return nil, err
	}
	checkout, err := buildCheckoutSettlementPreview(db, tenant, oldRoom, switchDate)
	if err != nil {
		return nil, err
	}
	hasSettlement := false
	if existing, _, err := loadCheckoutSettlementByTenant(db, tenant.ID); err == nil && existing != nil {
		hasSettlement = true
	}
	oldCycle, err := computeTransferCycle(db, oldRoom, tenant, switchDate, true, 0)
	if err != nil {
		return nil, err
	}
	out := &tenantTransferPreview{
		Confirmed:        false,
		Tenant:           checkout.Tenant,
		OldRoom:          checkout.Room,
		SwitchDate:       switchDate,
		SharedRoom:       checkout.SharedRoom,
		HasSettlement:    hasSettlement,
		FinalReading:     checkout.FinalReading,
		UnsettledBills:   checkout.UnsettledBills,
		OutstandingTotal: checkout.OutstandingTotal,
		Deposit:          checkout.Deposit,
		Suggested:        checkout.Suggested,
		OldCycle:         oldCycle,
		AvailableRooms:   make([]transferRoomInfo, 0),
		Notice:           checkout.Notice,
	}

	rooms := make([]Room, 0)
	q := db.Where("org_id = ? AND archived = ?", tenant.LedgerID, false)
	if err := q.Order("room_no ASC, id ASC").Find(&rooms).Error; err != nil {
		return nil, err
	}
	for i := range rooms {
		room := &rooms[i]
		if room.ID == tenant.RoomID {
			continue
		}
		info := transferRoomInfo{ID: room.ID, RoomNo: room.RoomNo, RoomLabel: roomLocationLabel(*room), DefaultRent: round2(room.DefaultRent)}
		active := activeRoomTenants(db, room.ID, roomLedgerRef(room))
		if len(active) > 0 {
			info.Available = false
			info.UnavailableReason = "房间还有在租租户"
			for _, t := range active {
				info.ActiveTenants = append(info.ActiveTenants, t.Name)
			}
		} else {
			info.Available = true
			out.AvailableRooms = append(out.AvailableRooms, info)
		}
		if newRoomID > 0 && room.ID == newRoomID {
			chosen := info
			out.NewRoom = &chosen
		}
	}
	if newRoomID > 0 && out.NewRoom == nil {
		out.NewRoom = &transferRoomInfo{ID: newRoomID, Available: false, UnavailableReason: "房源不存在、已归档或不属于当前台账"}
	}
	if out.NewRoom != nil && out.NewRoom.Available {
		newRoom, err := loadTransferRoom(db, tenant.LedgerID, newRoomID)
		if err != nil {
			return nil, err
		}
		newCycle, err := computeTransferCycle(db, newRoom, nil, switchDate, false, anchorDayClamp(tenant.BillingAnchorDay))
		if err != nil {
			return nil, err
		}
		out.NewCycle = &newCycle
		out.NewInitReading = latestRoomReading(db, newRoom)
	}
	return out, nil
}

// computeTransferCycle 算出包含指定日期的计费周期，以及按天折算参考。
//
// oldRoom 侧传 tenant（用租户生效租金与锚点）；新房侧 tenant 为 nil（用新房默认
// 租金，锚点沿用旧租户的锚点以续上原来的出账节奏）。
func computeTransferCycle(db *gorm.DB, room *Room, tenant *Tenant, switchDate string, isOld bool, anchorOverride int) (transferCycleInfo, error) {
	out := transferCycleInfo{}
	anchor := anchorDayClamp(anchorOverride)
	if anchorOverride <= 0 && tenant != nil {
		anchor = anchorDayClamp(tenant.BillingAnchorDay)
	}
	cfg := effectiveRoomBillingForTenants(db, room, nil)
	payCycle := cfg.PayCycle
	payCycle = cfg.PayCycle
	months := cycleMonths(payCycle)
	if months < 1 {
		months = 1
	}
	period, start, end, ok := billingCycleContaining(switchDate, anchor, months)
	if !ok {
		return out, errors.New("无法计算换房计费周期")
	}
	fullDays := coverageDays(start, end)
	if fullDays <= 0 {
		return out, errors.New("计费周期天数异常")
	}
	rentBase := room.DefaultRent
	if tenant != nil {
		rentBase = effectiveTenantRent(tenant, room)
	}
	if fixedItemDue(db, room, period) {
		rentBase = round2(rentBase * float64(months))
	} else {
		rentBase = 0
	}
	actualStart := start
	actualEnd := switchDate
	if isOld {
		if moveIn := normalizeDate(tenant.MoveInDate); moveIn != "" && moveIn > actualStart && moveIn <= switchDate {
			actualStart = moveIn
		}
	} else {
		actualStart = switchDate
		actualEnd = end
	}
	days := coverageDays(actualStart, actualEnd)
	if days < 0 {
		days = 0
	}
	if days > fullDays {
		days = fullDays
	}
	out = transferCycleInfo{
		Period:        period,
		Start:         start,
		End:           end,
		FullDays:      fullDays,
		Days:          days,
		AnchorDay:     anchor,
		RentBase:      round2(rentBase),
		RentReference: round2(rentBase * float64(days) / float64(fullDays)),
	}
	if bill, err := findBillForPeriod(db, room, period); err != nil {
		return out, err
	} else if bill != nil {
		out.HasBill = true
		out.BillID = bill.ID
		out.BillPayable = round2(checkoutBillPayable(*bill))
		out.BillPaid = round2(bill.PaidAmount)
	}
	return out, nil
}

// billingCycleContaining 找包含指定日期的计费周期。锚点 1 时就是自然月；
// 锚点 10 时 12-20 落在 12-10~01-09 这一期。找不到时退回自然月。
func billingCycleContaining(day string, anchorDay, months int) (string, string, string, bool) {
	d, err := time.ParseInLocation("2006-01-02", day, time.Local)
	if err != nil {
		return "", "", "", false
	}
	anchorDay = anchorDayClamp(anchorDay)
	if months < 1 {
		months = 1
	}
	dayMonth := d.Format("2006-01")
	for k := 0; k <= months; k++ {
		period := addMonths(dayMonth, -k)
		s, e := coverageRange(period, anchorDay, months)
		st, ok1 := parseCoverageDate(s, false)
		en, ok2 := parseCoverageDate(e, true)
		if !ok1 || !ok2 {
			continue
		}
		if !d.Before(st) && !d.After(en) {
			return period, st.Format("2006-01-02"), en.Format("2006-01-02"), true
		}
	}
	monthStart := time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.Local)
	monthEnd := monthStart.AddDate(0, 1, -1)
	return d.Format("2006-01"), monthStart.Format("2006-01-02"), monthEnd.Format("2006-01-02"), true
}

// latestRoomReading 新房入住底数建议值：最近一条抄表记录 → 最近一张账单 → 房源底数。
func latestRoomReading(db *gorm.DB, room *Room) *transferReadingSnapshot {
	snap := &transferReadingSnapshot{Water: room.InitialWater, Elec: room.InitialElec, Gas: room.InitialGas}
	var rec MeterRecord
	rq := db.Where("room_id = ?", room.ID)
	if ledgerColumnReady(db, "meter_records") {
		rq = rq.Where("org_id = ?", room.LedgerID)
	}
	if err := rq.Order("period DESC, id DESC").First(&rec).Error; err == nil {
		snap.Water = rec.Water
		snap.Elec = rec.Elec
		snap.Gas = rec.Gas
		return snap
	}
	var bill Bill
	bq := billLedgerQuery(db, room.LedgerID).Where("room_id = ?", room.ID)
	if err := bq.Order("period DESC, id DESC").First(&bill).Error; err == nil {
		snap.Water = bill.WaterNow
		snap.Elec = bill.ElecNow
		snap.Gas = bill.GasNow
	}
	return snap
}

func loadTransferRoom(db *gorm.DB, ledgerID, roomID uint) (*Room, error) {
	var room Room
	if err := db.Where("id = ? AND org_id = ?", roomID, ledgerID).First(&room).Error; err != nil {
		return nil, err
	}
	return &room, nil
}

// handleTenantTransfer 换房确认：一个立即事务里完成旧房结算 + 新房建档迁移 + 首期按天账单。
func handleTenantTransfer(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleBills, PermEdit) {
			return
		}
		var req tenantTransferRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "换房参数格式不正确")
			return
		}
		req.Note = strings.TrimSpace(req.Note)
		if len([]rune(req.Note)) > checkoutSettlementNoteMax {
			response.ErrorBadRequest(c, fmt.Sprintf("换房备注不能超过 %d 个字", checkoutSettlementNoteMax))
			return
		}
		switchDate, msg := transferSwitchDate(req.SwitchDate, tenant)
		if msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		req.LeaseEndDate = strings.TrimSpace(req.LeaseEndDate)
		if req.LeaseEndDate != "" {
			if !isValidDay(req.LeaseEndDate) {
				response.ErrorBadRequest(c, "新房到期日格式应为 YYYY-MM-DD")
				return
			}
			if req.LeaseEndDate < switchDate {
				response.ErrorBadRequest(c, "新房到期日不能早于换房日期")
				return
			}
		}
		if req.NewRent != nil {
			if math.IsNaN(*req.NewRent) || math.IsInf(*req.NewRent, 0) || *req.NewRent < 0 || *req.NewRent > checkoutSettlementMaxAmount {
				response.ErrorBadRequest(c, "新房首期租金无效")
				return
			}
		}
		for _, v := range []struct {
			name string
			val  float64
		}{{"水表底数", req.InitWater}, {"电表底数", req.InitElec}, {"燃气底数", req.InitGas}} {
			if math.IsNaN(v.val) || math.IsInf(v.val, 0) || v.val < 0 {
				response.ErrorBadRequest(c, v.name+"不能为负数或无效数字")
				return
			}
		}
		if msg := validateCheckoutSettlementAmounts(&checkoutSettlementConfirmRequest{
			WaterFee: req.WaterFee, ElectricityFee: req.ElecFee, GasFee: req.GasFee, RentFee: req.RentFee,
			PenaltyFee: req.PenaltyFee, PropertyFee: req.PropertyFee, RepairFee: req.RepairFee, OffsetAmount: req.OffsetAmount,
		}); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}

		userID := currentUserID(c)
		var result tenantTransferResult
		var auditDetail string
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			var current Tenant
			if err := tx.First(&current, tenant.ID).Error; err != nil {
				return err
			}
			if !current.Active {
				return transferBizErr("只有在租租户可以换房")
			}
			if req.NewRoomID == 0 {
				return transferBizErr("请选择要换入的新房源")
			}
			if req.NewRoomID == current.RoomID {
				return transferBizErr("新房源不能与原房源相同")
			}
			oldRoom, err := loadTransferRoom(tx, current.LedgerID, current.RoomID)
			if err != nil {
				return transferBizErr("原房源不存在")
			}
			newRoom, err := loadTransferRoom(tx, current.LedgerID, req.NewRoomID)
			if err != nil || newRoom.Archived {
				return transferBizErr("新房源不存在或已归档")
			}
			if active := activeRoomTenants(tx, newRoom.ID, roomLedgerRef(newRoom)); len(active) > 0 {
				names := make([]string, 0, len(active))
				for _, t := range active {
					names = append(names, t.Name)
				}
				return transferBizErr("新房源还有在租租户（%s），请先办理退租或换房", strings.Join(names, "、"))
			}
			if existing, _, err := loadCheckoutSettlementByTenant(tx, current.ID); err != nil {
				return err
			} else if existing != nil {
				return transferBizErr("该租户已有退租结算单，不能再办理换房")
			}

			preview, err := buildCheckoutSettlementPreview(tx, &current, oldRoom, switchDate)
			if err != nil {
				return err
			}
			if preview.SharedRoom {
				return transferBizErr("同房有多名在租租户，暂不支持一键换房，请先使用退租结算分别办理")
			}
			finalReading := preview.FinalReading
			if req.FinalReading != nil {
				finalReading, err = checkoutManualFinalReading(preview.FinalReading, *req.FinalReading, switchDate)
				if err != nil {
					return err
				}
			}
			if req.AutoCalcFees {
				req.WaterFee, req.ElecFee, req.GasFee = checkoutRecalculatedFees(finalReading)
				if msg := validateCheckoutSettlementAmounts(&checkoutSettlementConfirmRequest{
					WaterFee: req.WaterFee, ElectricityFee: req.ElecFee, GasFee: req.GasFee, RentFee: req.RentFee,
					PenaltyFee: req.PenaltyFee, PropertyFee: req.PropertyFee, RepairFee: req.RepairFee, OffsetAmount: req.OffsetAmount,
				}); msg != "" {
					return transferBizErr("%s", msg)
				}
			}

			oldAnchor := anchorDayClamp(current.BillingAnchorDay)
			now := time.Now()
			// 1) 旧房退租结算：押金随迁，所以结算里不重复退押金（DepositReceived=0）。
			settlementNote := req.Note
			if current.Deposit > 0 {
				carry := fmt.Sprintf("押金 ￥%.2f 随迁至新房「%s」，旧房结算不重复退押金。", round2(current.Deposit), roomLocationLabel(*newRoom))
				settlementNote = strings.TrimSpace(carry + " " + settlementNote)
			}
			if len([]rune(settlementNote)) > checkoutSettlementNoteMax {
				settlementNote = string([]rune(settlementNote)[:checkoutSettlementNoteMax])
			}
			settlement := CheckoutSettlement{
				SettlementNo: fmt.Sprintf("CS-%s-%06d", now.Format("20060102"), current.ID),
				UserID:       userID, LedgerID: current.LedgerID, TenantID: current.ID, RoomID: current.RoomID,
				TenantName: current.Name, RoomNo: oldRoom.RoomNo, RoomLabel: roomLocationLabel(*oldRoom), MoveOutDate: switchDate,
				DepositDeclared: round2(current.Deposit), DepositReceived: 0,
				WaterFee: round2(req.WaterFee), ElectricityFee: round2(req.ElecFee), GasFee: round2(req.GasFee), RentFee: round2(req.RentFee),
				PenaltyFee: round2(req.PenaltyFee), PropertyFee: round2(req.PropertyFee), RepairFee: round2(req.RepairFee), OffsetAmount: round2(req.OffsetAmount),
				FinalReading: finalReading, SharedRoom: false,
				UnsettledBillsTotal: preview.OutstandingTotal, Note: settlementNote, ConfirmedAt: now,
			}
			settlement.ChargesTotal = round2(settlement.WaterFee + settlement.ElectricityFee + settlement.GasFee + settlement.RentFee +
				settlement.PenaltyFee + settlement.PropertyFee + settlement.RepairFee)
			settlement.CreditsTotal = round2(settlement.DepositReceived + settlement.OffsetAmount)
			settlement.RefundAmount = round2(math.Max(0, settlement.CreditsTotal-settlement.ChargesTotal))
			settlement.DueAmount = round2(math.Max(0, settlement.ChargesTotal-settlement.CreditsTotal))
			if err := tx.Create(&settlement).Error; err != nil {
				return err
			}
			items := checkoutSettlementItems(&settlement, userID)
			if err := tx.Create(&items).Error; err != nil {
				return err
			}

			// 2) 旧租户退租、成员搬离。
			if err := tx.Model(&Tenant{}).Where("id = ? AND org_id = ?", current.ID, current.LedgerID).
				Updates(map[string]interface{}{"active": false, "move_out_date": switchDate, "updated_at": now}).Error; err != nil {
				return err
			}
			if err := tx.Model(&TenantMember{}).
				Where("tenant_id = ? AND org_id = ? AND active = ?", current.ID, current.LedgerID, true).
				Update("active", false).Error; err != nil {
				return err
			}
			if err := tx.Model(&TenantMember{}).
				Where("tenant_id = ? AND org_id = ? AND (move_out_date = '' OR move_out_date IS NULL)", current.ID, current.LedgerID).
				Update("move_out_date", switchDate).Error; err != nil {
				return err
			}

			// 3) 新房建档：资料整体迁移。绑定账号先解旧再绑新（唯一索引约束）。
			boundAccount := current.AccountUserID
			if boundAccount > 0 {
				if err := tx.Model(&Tenant{}).Where("id = ? AND org_id = ?", current.ID, current.LedgerID).
					Update("account_user_id", 0).Error; err != nil {
					return err
				}
			}
			leaseEnd := req.LeaseEndDate
			if leaseEnd == "" && current.LeaseEndDate != "" && normalizeDate(current.LeaseEndDate) >= switchDate {
				leaseEnd = normalizeDate(current.LeaseEndDate)
			}
			newTenant := Tenant{
				UserID: userID, LedgerID: current.LedgerID, RoomID: newRoom.ID,
				Name: current.Name, Phone: current.Phone, IDCard: current.IDCard,
				Address: current.Address, EmergencyContact: current.EmergencyContact, EmergencyPhone: current.EmergencyPhone,
				Tags:       append([]string(nil), current.Tags...),
				MoveInDate: switchDate, LeaseEndDate: leaseEnd,
				Deposit: round2(current.Deposit), DepositItems: append([]DepositItem(nil), current.DepositItems...),
				InitWater: round2(req.InitWater), InitElec: round2(req.InitElec), InitGas: round2(req.InitGas),
				BillingAnchorDay: oldAnchor,
				ExcludedFees:     append([]string(nil), current.ExcludedFees...),
				ReceiptSettings:  nil,
				AccountUserID:    boundAccount,
				Active:           true,
				Notes:            current.Notes,
			}
			if current.ReceiptSettings != nil {
				cloned := cloneReceiptSettings(*current.ReceiptSettings)
				newTenant.ReceiptSettings = &cloned
			}
			applyTenantDerived(&newTenant)
			if err := tx.Create(&newTenant).Error; err != nil {
				return err
			}
			// 旧档案留一条换房去向，便于对账。
			linkNote := fmt.Sprintf("【换房】%s 转入新房「%s」，新租户档案 #%d，押金随迁。", switchDate, roomLocationLabel(*newRoom), newTenant.ID)
			oldNotes := strings.TrimSpace(current.Notes)
			if oldNotes != "" {
				linkNote = oldNotes + "\n" + linkNote
			}
			if err := tx.Model(&Tenant{}).Where("id = ? AND org_id = ?", current.ID, current.LedgerID).
				Update("notes", linkNote).Error; err != nil {
				return err
			}

			// 4) 成员、常设费用、附件、合同一起迁移。
			result.CopiedMembers, err = copyTenantMembers(tx, &current, &newTenant, userID, switchDate)
			if err != nil {
				return err
			}
			result.CopiedFeeItems, err = copyTenantFeeItems(tx, &current, &newTenant, userID)
			if err != nil {
				return err
			}
			var cleanup []string
			copiedAtt, skippedAtt, err := copyTenantAttachments(tx, &current, &newTenant, userID, &cleanup)
			if err != nil {
				return err
			}
			copiedCon, skippedCon, err := copyTenantContracts(tx, &current, &newTenant, userID, &cleanup)
			if err != nil {
				return err
			}
			result.CopiedAttachments = copiedAtt
			result.CopiedContracts = copiedCon
			result.SkippedFiles = skippedAtt + skippedCon
			// 事务失败时把已经复制的文件清掉，不留孤儿文件。
			committed := false
			defer func() {
				if committed || len(cleanup) == 0 {
					return
				}
				for _, rel := range cleanup {
					removeCopiedAttachment(rel)
				}
			}()

			// 5) 新房首期账单（可选）：从换房日起到本计费周期末，按天折算租金。
			createBill := req.CreateNewBill == nil || *req.CreateNewBill
			if createBill {
				billRes, err := createTransferFirstBill(tx, &newTenant, newRoom, oldAnchor, switchDate, req, userID)
				if err != nil {
					return err
				}
				result.NewBillID = billRes.id
				result.NewBillPeriod = billRes.period
				result.NewBillPayable = billRes.payable
				result.NewBillRent = billRes.rent
				result.NewBillSkippedReason = billRes.skipped
			}

			result.OldTenantID = current.ID
			result.NewTenantID = newTenant.ID
			result.NewRoomID = newRoom.ID
			result.NewRoomLabel = roomLocationLabel(*newRoom)
			result.SettlementID = settlement.ID
			result.SettlementNo = settlement.SettlementNo
			result.RefundAmount = settlement.RefundAmount
			result.DueAmount = settlement.DueAmount
			result.DepositCarried = round2(current.Deposit)
			result.AccountMoved = boundAccount > 0
			auditDetail = fmt.Sprintf("旧租户 %d → 新租户 %d（房源 %s），换房日 %s，结算单 %s，押金随迁 %.2f，复制成员 %d / 附件 %d / 合同 %d",
				current.ID, newTenant.ID, newRoom.RoomNo, switchDate, settlement.SettlementNo, current.Deposit,
				result.CopiedMembers, result.CopiedAttachments, result.CopiedContracts)
			committed = true
			return nil
		})
		if err != nil {
			if errors.Is(err, errCheckoutFinalReading) {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			if errors.Is(err, errTenantTransferBusiness) {
				response.ErrorBadRequest(c, strings.TrimPrefix(err.Error(), errTenantTransferBusiness.Error()+": "))
				return
			}
			logger.Error("rental: 换房失败 tenant=%d: %v", tenant.ID, err)
			response.ErrorInternal(c, "换房失败，未做任何变更")
			return
		}
		audit.Log(db, c, "rental.tenant.transfer", "tenant", result.NewTenantID, auditDetail)
		result.Message = fmt.Sprintf("已换房：%s 转入「%s」，旧房结算单 %s 已生成", tenant.Name, result.NewRoomLabel, result.SettlementNo)
		if result.NewBillID > 0 {
			result.Message += fmt.Sprintf("，新房 %s 首期账单已生成（租金 ￥%.2f）", result.NewBillPeriod, result.NewBillRent)
		} else if result.NewBillSkippedReason != "" {
			result.Message += "；" + result.NewBillSkippedReason
		}
		response.Success(c, result)
	}
}

var errTenantTransferBusiness = errors.New("换房校验未通过")

func transferBizErr(format string, args ...interface{}) error {
	return fmt.Errorf("%w: %s", errTenantTransferBusiness, fmt.Sprintf(format, args...))
}

// copyTenantMembers 复制同住成员到新租户（在住状态，搬离日期清空）。
func copyTenantMembers(tx *gorm.DB, oldT, newT *Tenant, userID uint, switchDate string) (int, error) {
	rows := make([]TenantMember, 0)
	if err := tx.Where("tenant_id = ? AND org_id = ?", oldT.ID, oldT.LedgerID).Order("id ASC").Find(&rows).Error; err != nil {
		return 0, err
	}
	copied := 0
	for _, m := range rows {
		next := m
		next.ID = 0
		next.UserID = userID
		next.TenantID = newT.ID
		next.MoveOutDate = ""
		next.Active = true
		if strings.TrimSpace(next.MoveInDate) == "" {
			next.MoveInDate = switchDate
		}
		next.CreatedAt = time.Time{}
		next.UpdatedAt = time.Time{}
		if err := tx.Create(&next).Error; err != nil {
			return copied, err
		}
		copied++
	}
	return copied, nil
}

// copyTenantFeeItems 复制常设特殊费用（如停车费），新房沿用同一套收费项。
func copyTenantFeeItems(tx *gorm.DB, oldT, newT *Tenant, userID uint) (int, error) {
	rows := make([]TenantFeeItem, 0)
	if err := tx.Where("tenant_id = ? AND org_id = ?", oldT.ID, oldT.LedgerID).Order("id ASC").Find(&rows).Error; err != nil {
		return 0, err
	}
	copied := 0
	for _, f := range rows {
		next := f
		next.ID = 0
		next.UserID = userID
		next.TenantID = newT.ID
		next.CreatedAt = time.Time{}
		next.UpdatedAt = time.Time{}
		if err := tx.Create(&next).Error; err != nil {
			return copied, err
		}
		copied++
	}
	return copied, nil
}

// copyTenantAttachments 复制租户资料附件（含押金单照片）。文件缺失时跳过并计数，
// 不影响换房主流程。
func copyTenantAttachments(tx *gorm.DB, oldT, newT *Tenant, userID uint, cleanup *[]string) (int, int, error) {
	rows := make([]TenantAttachment, 0)
	if err := tx.Where("tenant_id = ? AND org_id = ?", oldT.ID, oldT.LedgerID).Order("id ASC").Find(&rows).Error; err != nil {
		return 0, 0, err
	}
	copied, skipped := 0, 0
	for _, a := range rows {
		src, ok := attachmentResolve(oldT.LedgerID, a.FilePath)
		if !ok {
			skipped++
			continue
		}
		rel := attachmentLedgerRel(oldT.LedgerID, time.Now(), uuid.NewString()+safeCopyExt(a.FilePath))
		if err := copyFileTo(src, attachmentAbsPath(rel)); err != nil {
			skipped++
			continue
		}
		*cleanup = append(*cleanup, rel)
		next := a
		next.ID = 0
		next.UserID = userID
		next.TenantID = newT.ID
		next.FilePath = rel
		next.CreatedAt = time.Time{}
		if err := tx.Create(&next).Error; err != nil {
			return copied, skipped, err
		}
		copied++
	}
	return copied, skipped, nil
}

// copyTenantContracts 复制合同存档记录与文件。
func copyTenantContracts(tx *gorm.DB, oldT, newT *Tenant, userID uint, cleanup *[]string) (int, int, error) {
	rows := make([]Contract, 0)
	if err := tx.Where("tenant_id = ? AND org_id = ?", oldT.ID, oldT.LedgerID).Order("id ASC").Find(&rows).Error; err != nil {
		return 0, 0, err
	}
	copied, skipped := 0, 0
	for _, c := range rows {
		src, ok := contractResolve(oldT.LedgerID, c.FilePath)
		if !ok {
			skipped++
			continue
		}
		rel := contractLedgerRel(oldT.LedgerID, time.Now(), uuid.NewString()+safeCopyExt(c.FilePath))
		if err := copyFileTo(src, contractAbsPath(rel)); err != nil {
			skipped++
			continue
		}
		*cleanup = append(*cleanup, rel)
		next := c
		next.ID = 0
		next.UserID = userID
		next.TenantID = newT.ID
		next.FilePath = rel
		next.CreatedAt = time.Time{}
		if err := tx.Create(&next).Error; err != nil {
			return copied, skipped, err
		}
		copied++
	}
	return copied, skipped, nil
}

// safeCopyExt 保留原文件扩展名（只允许字母数字，最长 8 位）。
func safeCopyExt(rel string) string {
	ext := strings.ToLower(filepath.Ext(rel))
	if len(ext) < 2 || len(ext) > 9 {
		return ""
	}
	for _, r := range ext[1:] {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return ""
		}
	}
	return ext
}

func copyFileTo(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

// removeCopiedAttachment 事务失败时清理已复制的文件（附件/合同根目录通用）。
func removeCopiedAttachment(rel string) {
	_ = os.Remove(attachmentAbsPath(rel))
	_ = os.Remove(contractAbsPath(rel))
}

type transferBillResult struct {
	id      uint
	period  string
	payable float64
	rent    float64
	skipped string
}

// createTransferFirstBill 新房首期按天折算账单：
//   - 覆盖区间 [换房日, 本计费周期末]，租金与固定费按实际天数 / 整周期天数折算；
//   - 水电读数从入住底数起算（用量 0），押金随迁所以不重复收押金，不收自定义费；
//   - 新房本期已有账单或区间冲突时不强建，返回 skipped 说明由前端提示。
func createTransferFirstBill(tx *gorm.DB, newTenant *Tenant, newRoom *Room, anchor int, switchDate string, req tenantTransferRequest, userID uint) (transferBillResult, error) {
	res := transferBillResult{}
	cfg := effectiveRoomBillingForTenants(tx, newRoom, []Tenant{*newTenant})
	months := cycleMonths(cfg.PayCycle)
	if months < 1 {
		months = 1
	}
	period, cycleStart, cycleEnd, ok := billingCycleContaining(switchDate, anchor, months)
	if !ok {
		return res, errors.New("无法计算新房首期账期")
	}
	res.period = period
	if existing, err := findBillForPeriod(tx, newRoom, period); err != nil {
		return res, err
	} else if existing != nil {
		res.period = period
		res.skipped = fmt.Sprintf("新房 %s 账期已有账单，未重复生成，请到账单页核对", period)
		return res, nil
	}
	bill, err := newBillFromRoomChecked(tx, newRoom, period)
	if err != nil {
		if isTenantBillingConflict(err) || isTenantFeeBusinessError(err) {
			return res, transferBizErr("%s", err.Error())
		}
		return res, err
	}
	fullDays := coverageDays(cycleStart, cycleEnd)
	remainingDays := coverageDays(switchDate, cycleEnd)
	if fullDays <= 0 || remainingDays <= 0 {
		return res, errors.New("新房首期计费周期天数异常")
	}
	if remainingDays > fullDays {
		remainingDays = fullDays
	}
	ratio := float64(remainingDays) / float64(fullDays)

	bill.UserID = userID
	bill.LedgerID = newRoom.LedgerID
	bill.Period = period
	bill.BillingAnchorDay = anchor
	bill.CoverageStart = switchDate
	bill.CoverageEnd = cycleEnd
	bill.CalculationMode = calculationModeDailyActual
	bill.TenantName = newTenant.Name
	bill.TenantContacts = tenantContactsForBill([]Tenant{*newTenant})
	bill.DepositFee = 0
	bill.DepositItems = nil
	bill.SkipCustomFees = true
	bill.ExtraAmount = 0
	bill.PaidAmount = 0
	bill.CarryIn = 0
	// 入住底数作为起算读数：本期用量 0，后续账期从底数衔接。
	if req.InitWater > 0 {
		bill.WaterLast, bill.WaterNow = round2(req.InitWater), round2(req.InitWater)
	} else {
		bill.WaterNow = bill.WaterLast
	}
	if req.InitElec > 0 {
		bill.ElecLast, bill.ElecNow = round2(req.InitElec), round2(req.InitElec)
	} else {
		bill.ElecNow = bill.ElecLast
	}
	if req.InitGas > 0 {
		bill.GasLast, bill.GasNow = round2(req.InitGas), round2(req.InitGas)
	} else {
		bill.GasNow = bill.GasLast
	}
	if bill.ElecTou {
		if req.InitElec > 0 {
			bill.ElecPeakLast, bill.ElecPeakNow = round2(req.InitElec), round2(req.InitElec)
			bill.ElecValleyLast, bill.ElecValleyNow = 0, 0
		} else {
			bill.ElecPeakNow = bill.ElecPeakLast
			bill.ElecValleyNow = bill.ElecValleyLast
		}
		syncElecTOUTotals(bill)
	}

	// 固定费按天折算：租金参考值由调用方决定是否显式覆盖。
	baseRent := newRoom.DefaultRent
	if fixedItemDue(tx, newRoom, period) {
		baseRent = round2(baseRent * float64(months))
	} else {
		baseRent = 0
	}
	if req.NewRent != nil {
		bill.Rent = round2(*req.NewRent)
	} else {
		bill.Rent = round2(baseRent * ratio)
	}
	if bill.SanitationFee > 0 && !billFeeExcluded(bill, "sanitation") {
		bill.SanitationFee = round2(bill.SanitationFee * ratio)
	}
	if bill.ManagementFee > 0 && !billFeeExcluded(bill, "management") {
		bill.ManagementFee = round2(bill.ManagementFee * ratio)
	}
	if normalizeWaterMode(bill.WaterMode) == waterModeMonthly && bill.WaterPrice > 0 && !billFeeExcluded(bill, "water") {
		bill.WaterPrice = round2(bill.WaterPrice * ratio)
	}
	bill.CalculationMode = calculationModeDailyActual
	if err := validateBillCoverage(tx, bill, 0); err != nil {
		res.period = period
		res.skipped = fmt.Sprintf("新房首期账单未生成：%s", err.Error())
		return res, nil
	}
	if err := validateBillCreationConflict(tx, bill, 0, false); err != nil {
		if isBillConflict(err) {
			res.period = period
			res.skipped = fmt.Sprintf("新房首期账单未生成：%s", err.Error())
			return res, nil
		}
		return res, err
	}
	bill.ReceiptSettings = snapshotBillReceiptSettings(tx, bill, userID)
	bill.recalc()
	if bill.TotalAmount < -feeTolerance {
		return res, transferBizErr("新房首期费用合计为负数，请调整租金后再试")
	}
	if err := tx.Create(bill).Error; err != nil {
		if isDuplicateBillIndex(err) {
			res.period = period
			res.skipped = fmt.Sprintf("新房 %s 账期已有账单，未重复生成", period)
			return res, nil
		}
		return res, err
	}
	bill.ReceiptNo = receiptNo(bill.Period, bill.RoomNo, bill.ID)
	if err := tx.Model(bill).UpdateColumn("receipt_no", bill.ReceiptNo).Error; err != nil {
		return res, err
	}
	if err := syncBillItems(tx, bill, nil); err != nil {
		return res, err
	}
	res.id = bill.ID
	res.period = bill.Period
	res.payable = round2(bill.Payable)
	res.rent = round2(bill.Rent)
	return res, nil
}

// billFeeExcluded 判断账单快照的排除项是否包含某个内置收费项。
func billFeeExcluded(b *Bill, key string) bool {
	if b == nil {
		return false
	}
	for _, k := range b.ExcludedFees {
		if k == key {
			return true
		}
	}
	return false
}
