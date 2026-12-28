// bills.go — 月度账单：开票预填、一键生成、编辑重算、收款与单据数据。
package rental

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"smallgo/server/audit"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/sysconfig"
	"smallgo/server/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const billPayAuditAction = "rental_bill_pay"

// BillPaymentRequest 保存普通账单收款的幂等键与请求指纹。
// 唯一键把重放保护限定在「同一操作人 + 同一台账 + 同一账单」内，避免不同用户
// 偶然复用 request_id 时互相阻塞；记录与收款流水处于同一个立即事务。
type BillPaymentRequest struct {
	ID          uint      `gorm:"primarykey" json:"id"`
	UserID      uint      `gorm:"not null;uniqueIndex:idx_rental_bill_pay_request,priority:1" json:"user_id"`
	LedgerID    uint      `gorm:"column:org_id;not null;uniqueIndex:idx_rental_bill_pay_request,priority:2" json:"ledger_id"`
	BillID      uint      `gorm:"not null;index;uniqueIndex:idx_rental_bill_pay_request,priority:3" json:"bill_id"`
	RequestID   string    `gorm:"size:128;not null;uniqueIndex:idx_rental_bill_pay_request,priority:4" json:"request_id"`
	PayloadHash string    `gorm:"size:64;not null" json:"payload_hash"`
	CreatedAt   time.Time `json:"created_at"`
}

func (BillPaymentRequest) TableName() string { return "bill_payment_requests" }

func init() {
	database.RegisterModels(&BillPaymentRequest{})
}

func setupBillRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 读（列表/详情/单据）用并集口径；写（开票/生成/编辑/收款/删除）用单台账
	// 口径——开票与收款必须落在本次请求指定的台账里并达到档位（详见 rooms.go）。
	view := requireModule(db, ModuleBills, PermView)
	edit := requireLedgerModule(db, ModuleBills, PermEdit)
	full := requireLedgerModule(db, ModuleBills, PermFull)
	api.GET("/rental/bills", view, handleBillList(db))
	api.GET("/rental/bills/periods", view, handleBillPeriods(db))
	api.GET("/rental/bills/receipts", view, handleBillReceipts(db))
	api.GET("/rental/bills/unsettled-count", view, handleBillUnsettledCount(db))
	// 开票预览：抄表开票弹窗在保存前就能看到自定义收费项目、押金与上期结转，
	// 计算链与服务端建账完全一致（不写库），避免预览合计与落库账单对不上。
	api.GET("/rental/bills/preview", view, handleBillPreview(db))
	api.POST("/rental/bills/preview", view, handleBillPreview(db))
	api.GET("/rental/bills/:id", view, handleBillDetail(db))
	api.POST("/rental/bills", edit, handleBillCreate(db))
	api.POST("/rental/bills/generate", edit, handleBillGenerate(db))
	// 按房间批量开票（2026-12-10 粉丝需求：集中抄表后全选核对、一次开票）。
	// 与一键生成同一套建账实现，只是把范围收窄到选中的房间。
	api.POST("/rental/bills/generate-rooms", edit, handleBillGenerateRooms(db))
	api.PUT("/rental/bills/:id", edit, handleBillUpdate(db))
	api.POST("/rental/bills/:id/pay", edit, handleBillPay(db))
	// 结转重算（issue #5 需求 7）：改过历史账单后，把该房后续账单的结转
	// 沿账期重算一遍。只动结转额与应缴，不动本期费用与收款流水。
	api.POST("/rental/bills/carryover/recalc", edit, handleCarryoverRecalc(db))
	api.DELETE("/rental/bills/:id", full, handleBillDelete(db))
	// 批量删除账单（2026-12-25）：逐张复核收款/转移/自定义订单条件，可删的删、
	// 不可删的跳过并写明原因。
	api.POST("/rental/bills/batch-delete", full, handleBillBatchDelete(db))
}

// handleBillUnsettledCount 返回当前可见台账内全部未结清账单数量。
// 侧栏角标需要的是“还有几张单没结”，不是“缴费提醒窗口内有几条提醒”：
// 后者要求有在租租户、配置缴费日且处于提醒窗口，都会漏掉真实未结账单。
func handleBillUnsettledCount(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, empty := scopeLedger(db.Model(&Bill{}).Scopes(activeBillScope), c)
		if empty {
			response.Success(c, gin.H{"count": 0})
			return
		}
		var count int64
		if err := query.Where("status <> ?", billStatusPaid).Count(&count).Error; err != nil {
			response.ErrorInternal(c, "查询未结账单数量失败")
			return
		}
		response.Success(c, gin.H{"count": count})
	}
}

// 本单自定义费用的加减方向。amount 始终填正数（金额大小），
// direction=subtract 时入账为负数；不传（老客户端）沿用 amount 正负号兼容。
const (
	billExtraDirectionAdd      = "add"
	billExtraDirectionSubtract = "subtract"
)

// billExtraItem 本单显式自定义费用；key 用于覆盖同 key 的默认自定义项目。
type billExtraItem struct {
	Key       string  `json:"key"`
	Name      string  `json:"name"`
	Amount    float64 `json:"amount"`
	Direction string  `json:"direction,omitempty"` // add（默认，加项）| subtract（减项）
	Detail    string  `json:"detail,omitempty"`
	Cycle     string  `json:"cycle,omitempty"`
}

// billRequest 是编辑/开票的入参。读数类费用与合计默认由服务端重算；
// manual 模式通过 total_amount 显式指定最终金额，recalc 不再覆盖。
//
// **字段一律用指针，「未传」= 保留原值**（2026-10-08 改）：
// 编辑账单是**部分更新**，客户端只想改读数时不该连带清掉别的字段。
// 此前用值类型，「未传」会被解析成零值直接覆盖，曾导致：
//   - 只改读数 → 水价/电价被清成 0（水费凭空归零）；
//   - 只改读数 → 已收金额被清成 0，账单变「未收」，**但收款流水还在**——
//     钱收了、流水记着、账单却显示欠款，欠缴统计凭空多出欠款。
//
// 指针能区分「显式传 0」与「没传」，两种意图都表达得出来。
//
// 特例：RoomID / Period 是定位与账期，必须显式给（binding:required）。
type billRequest struct {
	RoomID          uint    `json:"room_id" binding:"required"`
	Period          string  `json:"period" binding:"required"`
	CoverageStart   *string `json:"coverage_start"`
	CoverageEnd     *string `json:"coverage_end"`
	CalculationMode *string `json:"calculation_mode"`
	// TotalAmount 仅 manual 模式生效；未传时按当前显式费用项求和。
	TotalAmount *float64 `json:"total_amount"`
	// ExtraItems 非 nil 表示完全替换默认自定义明细；空数组表示本单不收默认自定义费。
	ExtraItems *[]billExtraItem `json:"extra_items"`
	Statement  *string          `json:"statement"`
	TenantName *string          `json:"tenant_name"`
	Rent       *float64         `json:"rent"`
	WaterLast  *float64         `json:"water_last"`
	WaterNow   *float64         `json:"water_now"`
	ElecLast   *float64         `json:"elec_last"`
	ElecNow    *float64         `json:"elec_now"`
	// 峰谷分时读数与单价（仅 ElecTou 账单计费；非 TOU 账单传入会被忽略计费，
	// 字段仍会落库以便随时切回分时后核对）。
	ElecTou         *bool    `json:"elec_tou"`
	ElecPeakLast    *float64 `json:"elec_peak_last"`
	ElecPeakNow     *float64 `json:"elec_peak_now"`
	ElecValleyLast  *float64 `json:"elec_valley_last"`
	ElecValleyNow   *float64 `json:"elec_valley_now"`
	ElecPeakPrice   *float64 `json:"elec_peak_price"`
	ElecValleyPrice *float64 `json:"elec_valley_price"`
	GasLast         *float64 `json:"gas_last"`
	GasNow          *float64 `json:"gas_now"`
	WaterMode       string   `json:"water_mode"`
	WaterPrice      *float64 `json:"water_price"`
	ElecPrice       *float64 `json:"elec_price"`
	GasPrice        *float64 `json:"gas_price"`
	// 按账单金额计费（issue #8）：编辑账单时也可显式修改/清零。
	BillWaterAmount *float64 `json:"bill_water_amount"`
	BillElecAmount  *float64 `json:"bill_elec_amount"`
	BillGasAmount   *float64 `json:"bill_gas_amount"`
	SanitationFee   *float64 `json:"sanitation_fee"`
	ManagementFee   *float64 `json:"management_fee"`
	// DepositFee 押金：只在首张账单上有值。传了才覆盖，不传原样保留
	// ——否则「只改读数」的编辑会把押金清零。
	DepositFee *float64 `json:"deposit_fee"`
	PaidAmount *float64 `json:"paid_amount"`
	Remark     *string  `json:"remark"`
	// ReadAt 抄表时间（可空，YYYY-MM-DD）：抄表开票弹窗录入；写回当期抄表台账。
	// 不改账单金额，只是台账凭证。
	ReadAt *string `json:"read_at"`
}

// setIf 传了才覆盖（部分更新的统一写法，避免到处写 nil 判断）。
func setIf[T any](dst *T, src *T) {
	if src != nil {
		*dst = *src
	}
}

// recalc 按统一口径重算费用与合计，并联动缴纳状态。PaidAt 由调用方维护。
//
// ExcludedFees 是开票时快照的"不参与计费项目"（租户级）：被排除的内置项目一律
// 清零（固定费直接清，读数类算完再清），读数照常保留只是不参与收费。
// DisabledFees 是开票时快照的"台账停用项目"（房东在收费项目里停用了燃气费）：
// 与排除项**同一处理**——本期费用为 0、读数照记，只是不再计费。
// 合计按清零后的值算。开票、编辑、收款三条路径都经过这里，口径唯一。
func (b *Bill) recalc() {
	// 手工金额模式只有一个最终金额来源：total_amount。这里只同步应缴与状态，
	// 不重算任何费用，避免收款/编辑/结转路径把房东填的金额覆盖掉。
	if normalizeCalculationMode(b.CalculationMode) == calculationModeManual {
		b.syncPayable()
		b.Status = billStatus(b.Payable, b.PaidAmount)
		return
	}
	// 两份快照合并成一个"本期不收费"集合：对计费口来说两者没有区别，
	// 分成两份存只是为了各自的语义与来源清楚（租户勾选 vs 台账停用）。
	excluded := excludedFeeSet(b.ExcludedFees)
	for _, k := range b.DisabledFees {
		excluded[k] = true
	}
	b.Rent = excludedAmount(b.Rent, excluded[feeKeyRent])
	b.SanitationFee = excludedAmount(b.SanitationFee, excluded[feeKeySanitation])
	b.ManagementFee = excludedAmount(b.ManagementFee, excluded[feeKeyManagement])
	b.WaterFee = excludedAmount(b.waterFee(), excluded[feeKeyWater])
	// 电费/燃气费同样支持「按账单金额」（issue #8）：金额 >0 时直接取金额。
	b.ElecFee = excludedAmount(b.elecFee(), excluded[feeKeyElec])
	b.GasFee = excludedAmount(b.gasFee(), excluded[feeKeyGas])
	b.TotalAmount = round2(b.Rent + b.WaterFee + b.ElecFee + b.GasFee + b.SanitationFee + b.ManagementFee + b.DepositFee + b.ExtraAmount)
	// 应缴与缴纳状态都按「本期费用 + 上期结转」算：租户欠的是应缴额，不是本期费用。
	// CarryIn 是开票快照（carryover.go），本期费用变化不改变它。
	// 结转关闭时 CarryIn 恒 0，Payable == TotalAmount，与改造前完全一致。
	b.syncPayable()
	b.Status = billStatus(b.Payable, b.PaidAmount)
}

// excludedAmount 参与计费返回原值，被排除返回 0。
func excludedAmount(v float64, isExcluded bool) float64 {
	if isExcluded {
		return 0
	}
	return v
}

// fixedItemsDue 本期固定费项目（租金/卫生/管理）是否到期应收。
// 到期规则见 fixedItemDue：按该房生效缴费周期的月数判锚点——月付恒到期，
// 季付/半年付/年付与最近一张含固定费的账期整差 3/6/12 个月及以上才到期；
// 补历史账单视为到期。
func (b *Bill) fixedItemsDue(db *gorm.DB, room *Room) bool {
	return fixedItemDue(db, room, b.Period)
}

// waterFee 按开票时快照的计费方式算水费。
//
// 两条口径，取决于这张单是「月账单」还是「整单按缴费周期」：
//   - 默认（每月一张）：水电属于按月收取的项目，包月取每月固定金额
//     （**不随周期 ×N**，缴费周期只作用于租金等固定费项目），按吨按用量 × 单价。
//   - 整单按周期（b.CycleBilling，2026-12-01 粉丝反馈）：这张单覆盖 N 个月，
//     包月水费同样按 N 个月计；按吨的读数本来就是一个周期的累计用量，不额外乘。
//
// 口径提醒：前端 waterPreview 必须按 b.cycle_billing 判断要不要 ×N，否则预览
// 与落库金额对不上。
func (b *Bill) waterFee() float64 {
	// 按账单金额计费（issue #8）优先：房东照抄官方账单金额，不按读数换算。
	if b.BillWaterAmount > 0 {
		return round2(b.BillWaterAmount)
	}
	if normalizeWaterMode(b.WaterMode) == waterModeMonthly {
		if b.CycleBilling {
			return round2(b.WaterPrice * float64(billCoveredMonths(*b)))
		}
		return round2(b.WaterPrice)
	}
	return meterFee(b.WaterLast, b.WaterNow, b.WaterPrice)
}

// elecFee 电费：按账单金额（issue #8）优先，否则按读数差（含峰谷分时）计算。
func (b *Bill) elecFee() float64 {
	if b.BillElecAmount > 0 {
		return round2(b.BillElecAmount)
	}
	return elecFee(b.ElecTou, b.ElecLast, b.ElecNow, b.ElecPrice,
		b.ElecPeakLast, b.ElecPeakNow, b.ElecValleyLast, b.ElecValleyNow,
		b.ElecPeakPrice, b.ElecValleyPrice)
}

// gasFee 燃气费：按账单金额（issue #8）优先，否则按读数差 × 单价。
func (b *Bill) gasFee() float64 {
	if b.BillGasAmount > 0 {
		return round2(b.BillGasAmount)
	}
	return meterFee(b.GasLast, b.GasNow, b.GasPrice)
}

// configFloat 读取数值配置，读不到或非法时返回默认值。租房设置已升级为
// 系统级共享（user_id=0），调用方一律传 0。
func configFloat(db *gorm.DB, key string, userID uint, def float64) float64 {
	v, err := sysconfig.GetConfig(db, key, userID)
	if err != nil || strings.TrimSpace(v) == "" {
		return def
	}
	if f, perr := strconv.ParseFloat(v, 64); perr == nil && f >= 0 {
		return f
	}
	return def
}

// defaultPrices 读取系统级默认单价（系统配置里的"租房设置"组，全员共享）。
func defaultPrices(db *gorm.DB) (water, elec, gas float64) {
	return configFloat(db, "rental_water_price", 0, 5.0),
		configFloat(db, "rental_elec_price", 0, 1.2),
		configFloat(db, "rental_gas_price", 0, 3.5)
}

// defaultElecTOUPrices 系统级默认峰/谷电价（元/度）。台账可覆盖（ledger_config）。
func defaultElecTOUPrices(db *gorm.DB) (peak, valley float64) {
	return configFloat(db, "rental_elec_peak_price", 0, 1.5),
		configFloat(db, "rental_elec_valley_price", 0, 0.6)
}

// resolveElecTOUPrices 解析某台账生效的峰/谷电价：房源覆盖（>0）→ 台账覆盖 →
// 系统级 → 代码默认。与 elec_price 的回退链同构。
func resolveElecTOUPrices(db *gorm.DB, room *Room) (peak, valley float64) {
	peak, valley = ledgerConfigFloat(db, "rental_elec_peak_price", room.LedgerID, 1.5),
		ledgerConfigFloat(db, "rental_elec_valley_price", room.LedgerID, 0.6)
	if room.ElecPeakPrice > 0 {
		peak = room.ElecPeakPrice
	}
	if room.ElecValleyPrice > 0 {
		valley = room.ElecValleyPrice
	}
	return peak, valley
}

// activeTenantNames 返回房间在租租户姓名（多人顿号连接，作为账单快照）。
// ledgerID 非 0 时限定同台账，杜绝跨台账孤儿租户进了账单抬头。
func activeTenantNames(db *gorm.DB, roomID uint, ledgerID uint) string {
	names := make([]string, 0, 4)
	q := db.Model(&Tenant{}).Where("room_id = ? AND active = ?", roomID, true)
	if ledgerColumnReady(db, "tenants") {
		q = q.Where("org_id = ?", ledgerID)
	}
	q.Order("id ASC").Limit(20).Pluck("name", &names)
	return strings.Join(names, "、")
}

// tenantNames 按租户登记顺序拼接姓名，供目标账期租户快照使用。
func tenantNames(tenants []Tenant) string {
	names := make([]string, 0, len(tenants))
	for _, tenant := range tenants {
		if name := strings.TrimSpace(tenant.Name); name != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, "、")
}

// tenantContactsForBill 用目标账期租户生成联系人证据，避免历史账单把当前
// 在租租户的手机号/证件号写进快照。
func tenantContactsForBill(tenants []Tenant) []BillTenantContact {
	if len(tenants) > maxBillTenantContacts {
		tenants = tenants[:maxBillTenantContacts]
	}
	contacts := make([]BillTenantContact, 0, len(tenants))
	for _, tenant := range tenants {
		name := strings.TrimSpace(tenant.Name)
		phone := strings.TrimSpace(tenant.Phone)
		maskedID := maskEvidenceIDCard(tenant.IDCard)
		if name == "" && phone == "" && maskedID == "" {
			continue
		}
		contacts = append(contacts, BillTenantContact{
			TenantID: tenant.ID, Name: name, Phone: phone, IDCardMasked: maskedID,
		})
	}
	return contacts
}

// prefillReadings 计算开票时的"上月读数"：优先取上一期账单的本月读数，
// 无历史账单则取房间底数，再无则为 0。
// 上一期账单只在同台账内找：别台账的同房号账单不能拿来当读数衔接。
// 峰谷分时房额外返回上期峰/谷本月读数与「上期是否已是 TOU 账单」——
// 非 TOU 历史不能把 (0,0) 当成真实寄存器读数，见 elecTOULastFor。
func prefillReadings(db *gorm.DB, room *Room, period string) (waterLast, elecLast, gasLast, peakLast, valleyLast float64, prevTOU bool) {
	var prev Bill
	q := db.Where("room_id = ?", room.ID)
	if ledgerColumnReady(db, "bills") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	err := q.Order("period DESC").First(&prev).Error
	if err == nil {
		waterLast, elecLast, gasLast = prev.WaterNow, prev.ElecNow, prev.GasNow
		peakLast, valleyLast, prevTOU = prev.ElecPeakNow, prev.ElecValleyNow, prev.ElecTou
	} else if rec, ok := previousMeterRecord(db, room, period); ok {
		// 没有历史账单、但一直用集中抄表记台账的房东：上期读数从最近的抄表记录接，
		// 否则会拿房间底数当上期，用量被算多（2026-12-10 粉丝反馈）。
		waterLast, elecLast, gasLast = rec.Water, rec.Elec, rec.Gas
		peakLast, valleyLast = room.InitialElecPeak, room.InitialElecValley
	} else {
		waterLast, elecLast, gasLast = room.InitialWater, room.InitialElec, room.InitialGas
		peakLast, valleyLast = room.InitialElecPeak, room.InitialElecValley
	}
	// 入住起始读数（Gitee issue IKW41H 需求 7）：新租户的首张账单从入住时抄的
	// 表底数起算，而不是上一任租客的最后读数——这正是换租客时最需要的一步。
	// 逐项覆盖（填了哪项用哪项），续期账单不生效（见 tenantInitialReadings）。
	if iw, ie, ig := tenantInitialReadings(db, room, period); iw > 0 || ie > 0 || ig > 0 {
		if iw > 0 {
			waterLast = iw
		}
		if ie > 0 {
			elecLast = ie
			// 换租客后的首张 TOU 账单：上一任的峰谷寄存器必须失效。
			peakLast, valleyLast, prevTOU = ie, 0, false
		}
		if ig > 0 {
			gasLast = ig
		}
	}
	return waterLast, elecLast, gasLast, peakLast, valleyLast, prevTOU
}

// previousMeterRecord 取某房「早于指定账期」的最近一条抄表记录（限定台账），
// 用于没有历史账单时衔接上期读数。
func previousMeterRecord(db *gorm.DB, room *Room, period string) (*MeterRecord, bool) {
	q := db.Where("room_id = ? AND period < ?", room.ID, period)
	if ledgerColumnReady(db, "meter_records") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	var rec MeterRecord
	if err := q.Order("period DESC").First(&rec).Error; err != nil {
		return nil, false
	}
	return &rec, true
}

// meterRecordForPeriod 取某房某账期的抄表记录（限定台账），用于开票时把
// 集中抄表/单独录入的本月读数带进账单，不再让用户手填第二遍。
func meterRecordForPeriod(db *gorm.DB, room *Room, period string) (*MeterRecord, bool) {
	q := db.Where("room_id = ? AND period = ?", room.ID, period)
	if ledgerColumnReady(db, "meter_records") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	var rec MeterRecord
	if err := q.First(&rec).Error; err != nil {
		return nil, false
	}
	return &rec, true
}

// billAmountsFor 取某房某账期抄表记录里「按账单金额」填的三个金额（issue #8）。
// 没录抄表或没填金额时返回 0，调用方按读数计费，行为与改造前一致。
func billAmountsFor(db *gorm.DB, room *Room, period string) (water, elec, gas float64) {
	var rec MeterRecord
	q := db.Where("room_id = ? AND period = ?", room.ID, period)
	if ledgerColumnReady(db, "meter_records") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	if err := q.First(&rec).Error; err != nil {
		return 0, 0, 0
	}
	return rec.BillWaterAmount, rec.BillElecAmount, rec.BillGasAmount
}

// tenantInitialReadings 该房租户「入住时抄的表底数」，只用于这个租户的首张账单。
//
// 判定两个条件同时成立才返回：
//   - 在租租户填了底数（0 表示没填，也不可能是真实读数）；
//   - 该房从租户入住那个月起**还没有任何账单**——说明这确实是他入驻后的第一张。
//
// 为什么要看「入住月起」而不是「整房没有账单」：换租客时房间里必然有上一任的
// 历史账单，但新租客的首张单仍要从交接读数起算，所以不能简单地要求全房无账单。
// 反过来，一旦本月已开过单（比如手动开票后再跑自动出账），就不再覆盖，
// 避免把已经录好的读数改回底数。
func tenantInitialReadings(db *gorm.DB, room *Room, period string) (water, elec, gas float64) {
	tenants := billPeriodTenants(db, room, &Bill{RoomID: room.ID, LedgerID: room.LedgerID, Period: period})
	if len(tenants) == 0 {
		return 0, 0, 0
	}
	// 与旧实现一致：同房多人取登记最晚的一位；但现在只会取目标账期真正重叠的租户。
	t := tenants[len(tenants)-1]
	if t.InitWater <= 0 && t.InitElec <= 0 && t.InitGas <= 0 {
		return 0, 0, 0
	}
	// 入住日期是选填：没填时以本次开票的账期为基准。房东登记时往往先录底数、
	// 入住日期等过几天才补，若因缺日期就不认底数，等于把功能做成摆设
	// （2026-11-24 无头实测抓到：三个表底数都填了，首期账单读数却全是 0）。
	moveInMonth := period
	if len(t.MoveInDate) >= 7 && isValidPeriod(t.MoveInDate[:7]) {
		moveInMonth = t.MoveInDate[:7]
	}
	// 账单账期早于入住月（补开历史账）与入住无关，不套底数。
	if moveInMonth > period {
		return 0, 0, 0
	}
	var existing int64
	bq := db.Model(&Bill{}).Where("room_id = ? AND period >= ?", room.ID, moveInMonth)
	if ledgerColumnReady(db, "bills") {
		bq = bq.Where("org_id = ?", room.LedgerID)
	}
	if err := bq.Count(&existing).Error; err != nil || existing > 0 {
		return 0, 0, 0
	}
	return t.InitWater, t.InitElec, t.InitGas
}

// newBillFromRoom 以“租户覆盖 > 房源默认/全局”开票：读数衔接、单价默认值、租户名快照。
// 本月读数默认等于上月读数（用量 0），等抄表后在编辑中录入实际值。
// 水费连同计费方式一起快照进账单：包月房按每月固定金额开票，不依赖抄表。
//
// 水费计费方式、金额与缴费周期取该房在租租户的生效设置（租户没设置时用
// 偏好设置里的全局默认），见 billing.go。
//
// 收费项目按各自周期出账：
//   - 水电燃气（读数类）恒按月收取，包月水费按每月固定金额收（两者都不随
//     缴费周期放大）；
//   - 租金/卫生费/管理费等固定费项目按该房生效缴费周期到期才收：锚点月固定费
//     一次收 N 个月（N = cycleMonths，月付 1/季付 3/半年付 6/年付 12），
//     非锚点月固定费为 0，但水电与包月水费照常每月入账；
//   - 启用的自定义收费项目（宽带费等）按各自周期并入。
//
// 缴费周期一并快照进账单（b.PayCycle）；读数仍与上一张账单衔接
// （多月周期房的上一张是 N 个月前，用量跨一个周期）。
func newBillFromRoom(db *gorm.DB, room *Room, period string) *Bill {
	bill, _ := newBillFromRoomChecked(db, room, period)
	return bill
}

// newBillFromRoomChecked 是建账与预览共用的受检入口。冲突必须向上返回，由 HTTP
// 层映射成 400；旧包装函数仅保留给包内单测/兼容调用，生产写路径一律使用本函数。
func newBillFromRoomChecked(db *gorm.DB, room *Room, period string) (*Bill, error) {
	periodTenants := billPeriodTenants(db, room, &Bill{RoomID: room.ID, LedgerID: room.LedgerID, Period: period})
	if periodTenants == nil {
		return nil, errors.New("查询账期租户失败")
	}
	cfg := effectiveRoomBillingForTenants(db, room, periodTenants)
	overrides, err := resolveRoomBillingOverrides(db, room, periodTenants)
	if err != nil {
		return nil, err
	}
	waterLast, elecLast, gasLast, peakLast, valleyLast, prevTOU := prefillReadings(db, room, period)
	// 本期「本月读数」优先取集中抄表/单独录入的抄表记录（2026-12-10 粉丝反馈：
	// 集中抄表录了数，抄表开票却还是空的、要再手填一遍）。只在本期记录读数
	// 不小于上期读数时采用，避免录错导致负用量；峰谷分时房不在此覆盖（
	// MeterRecord 没有峰/谷寄存器，仍由 TOU 逻辑处理）。
	waterNow, elecNow, gasNow := waterLast, elecLast, gasLast
	if rec, ok := meterRecordForPeriod(db, room, period); ok {
		if rec.Water >= waterLast {
			waterNow = rec.Water
		}
		if !room.ElecTou && rec.Elec >= elecLast {
			elecNow = rec.Elec
		}
		if rec.Gas >= gasLast {
			gasNow = rec.Gas
		}
	}
	// 首期账单口径（2026-12-11 业务配置「首期账单：押金是否单独计入入住账单」）：
	// 开启「首期只收租金+押金」时，入住当期这张首期账单不计水电用量、不收卫生/管理/自定义费，
	// 水电与固定费从下一期正常月账单收；历史账单与已出单据是快照，不受影响。
	moveInSeparate := moveInFirstBillSeparate(db) && isMoveInFirstBillPeriod(db, room, period)
	if moveInSeparate {
		waterNow, elecNow, gasNow = waterLast, elecLast, gasLast
	}
	// 固定费项目（租金/卫生/管理）本期是否到期：到期才按覆盖月数计费。
	months := float64(cycleMonths(cfg.PayCycle))
	fixedDue := fixedItemDue(db, room, period)
	if !fixedDue {
		months = 0
	}
	// 覆盖区间按出账日锚点算（2026-12-03 用户需求）：
	// 锚点 16、月付 → 2026-10 期覆盖 10-16 ~ 11-15，而不是 10-01 ~ 10-31。
	// 锚点 1（默认）时就是整月，与改造前完全一致。
	coverageMonths := cycleMonths(cfg.PayCycle)
	if !fixedDue {
		// 非到期月：只覆盖账期本身这一个月（读数类费用按实际用量，与周期无关）。
		coverageMonths = 1
	}
	coverageStart, coverageEnd := coverageRange(period, cfg.AnchorDay, coverageMonths)
	depositFee, depositItems := firstBillDepositSnapshotForTenants(db, room, periodTenants)
	// 整单按周期出账（2026-12-01 粉丝反馈）：这张单覆盖一整个缴费周期，
	// 水电读数与包月水费都按同一个周期算，覆盖区间恒为完整周期。
	// 只在「按周期出单」时如此——月账单仍是单月，行为不变。
	cycleBilling := cfg.CycleBilling && fixedDue
	tenantName := tenantNames(periodTenants)
	b := &Bill{
		UserID: room.UserID,
		// 账单归属随房间：派生账单（一键生成/开票预填）也不会跨台账。
		LedgerID:         room.LedgerID,
		RoomID:           room.ID,
		TenantID:         overrides.TenantID,
		Period:           period,
		CoverageStart:    coverageStart,
		CoverageEnd:      coverageEnd,
		BillingAnchorDay: cfg.AnchorDay,
		CalculationMode:  calculationModeAuto,
		RoomNo:           room.RoomNo,
		TenantName:       tenantName,
		Rent:             round2(overrides.Rent * months),
		DepositFee:       depositFee,
		DepositItems:     depositItems,
		WaterLast:        waterLast,
		WaterNow:         waterNow,
		ElecLast:         elecLast,
		ElecNow:          elecNow,
		GasLast:          gasLast,
		GasNow:           gasNow,
		PayCycle:         cfg.PayCycle,
		CycleBilling:     cycleBilling,
		WaterMode:        cfg.WaterMode,
		WaterPrice:       cfg.WaterAmount,
		ElecPrice:        overrides.ElecPrice,
		GasPrice:         overrides.GasPrice,
		SanitationFee:    round2(overrides.SanitationFee * months),
		ManagementFee:    round2(overrides.ManagementFee * months),
		// 不参与计费的项目随账单快照：租户勾选的排除项（被排除的内置项目
		// 在 recalc 清零），历史账单不随租户后续改动而变化。
		ExcludedFees: effectiveRoomExcludedFeesForTenants(periodTenants),
		// 台账停用的收费项目同样快照（粉丝反馈：停用燃气费后账单与单据还在收）：
		// recalc 会把它们清零，并在明细里不生成对应行。
		DisabledFees: disabledBuiltInFeeKeys(db, room.LedgerID),
	}
	// 首期入住账单：只收租金+押金，清掉固定费与包月水费，并跳过自定义费用。
	if moveInSeparate {
		b.SanitationFee = 0
		b.ManagementFee = 0
		b.WaterMode = waterModeMeter
		b.WaterPrice = 0
		b.SkipCustomFees = true
	}
	// 按账单金额计费（issue #8）：本期抄表里填了金额的表种，开票直接按金额收。
	// 放在读数赋值之后——金额优先，读数只作备注留存。首期入住账单不收水电，跳过。
	if !moveInSeparate {
		if wa, ea, ga := billAmountsFor(db, room, period); wa > 0 || ea > 0 || ga > 0 {
			b.BillWaterAmount, b.BillElecAmount, b.BillGasAmount = wa, ea, ga
		}
	}
	// 峰谷分时电价：房源开启时快照 TOU 标志与生效峰/谷单价；读数衔接见下。
	if room.ElecTou {
		b.ElecTou = true
		b.ElecPeakPrice, b.ElecValleyPrice = overrides.ElecPeakPrice, overrides.ElecValleyPrice
		b.ElecPeakLast, b.ElecValleyLast = elecTOULastFor(room, elecLast, peakLast, valleyLast, prevTOU)
		b.ElecPeakNow, b.ElecValleyNow = b.ElecPeakLast, b.ElecValleyLast
		syncElecTOUTotals(b)
	}
	// 住不满整期按天折算（2026-12-03 用户需求）：入住日不在锚点上时，
	// 首期收到下一个锚点日前一天并按天折算；真实退租后（Active=false）也能找到
	// 对应租户并按退租日收窄。锚点为 1 时保持改造前的整月口径。
	if cfg.AnchorDay > 1 {
		applyOccupancyCoverage(db, room, b, coverageStart, coverageEnd)
	}
	b.recalc()
	// 结转（issue #5 需求 7）：把上期少交/多交带入本期应缴。
	// 放在 recalc 之后——CarryIn 要加成在已算好的本期费用上。
	// 台账未开启结转时这里恒为 0，Payable == TotalAmount，行为与改造前一致。
	applyCarryIn(db, b, room)
	b.Status = billStatus(b.Payable, 0)
	b.TenantContacts = tenantContactsForBill(periodTenants)
	return b, nil
}

// elecTOULastFor 决定 TOU 房开票时的峰/谷"上月读数"：
//   - 上期已是 TOU：prefill 带回的 peak/valleyNow 直接用（各自寄存器衔接，含 0）；
//   - 无历史且房间填了峰/谷底数：用底数；
//   - 从单一电价切换过来（上期非 TOU）：把上期总读数并入**峰段**、谷段从 0 起
//     （总读数不丢；表盘是独立双寄存器时房东可在抄表里改本月读数核对）。
func elecTOULastFor(room *Room, totalLast, peakLast, valleyLast float64, prevTOU bool) (peak, valley float64) {
	if prevTOU {
		return peakLast, valleyLast
	}
	if room.InitialElecPeak > 0 || room.InitialElecValley > 0 {
		return room.InitialElecPeak, room.InitialElecValley
	}
	if totalLast > 0 {
		return totalLast, 0
	}
	return 0, 0
}

// syncElecTOUTotals 把峰/谷读数同步进 ElecLast/ElecNow（合计），
// 抄表台账与非 TOU 展示路径继续只认合计列。
func syncElecTOUTotals(b *Bill) {
	if !b.ElecTou {
		return
	}
	b.ElecLast = round2(b.ElecPeakLast + b.ElecValleyLast)
	b.ElecNow = round2(b.ElecPeakNow + b.ElecValleyNow)
}

// firstBillDeposit 返回「本期该不该收押金、收多少」。
//
// 规则（2026-10-11 粉丝需求）：新租户入住第一次，押金要和房租在同一张账单里一起收。
//   - 金额取该房在租租户的 Tenant.Deposit（没填或 0 → 不收）；
//   - **该房在本台账内已有任何账单就不再收**——押金一辈子只收一次。
//
// 为什么判定是「已有任何账单」而不是「已有更早账期」：房东可能先开当月账单、
// 事后又补开上个月的老账期。若只看「更早」，补开的那张会被当成首张，押金再收一遍
// （实测踩到：先开 2026-10，再补 2026-09，两张各收一次 2000）。
// 所以只要该房已有账单记录，后续无论开哪个账期都不再收押金。
//
// 刻意不做的事：不给已存在的历史账单补收押金（历史账单原样不动）。
func firstBillDeposit(db *gorm.DB, room *Room, period string) float64 {
	amount, _ := firstBillDepositSnapshot(db, room, period)
	return amount
}

// firstBillDepositSnapshot 返回首张账单的押金与明细快照。
// 明细必须和金额来自同一个租户，避免多人房「金额取第二人、拆行取第一人」。
func firstBillDepositSnapshot(db *gorm.DB, room *Room, period string) (float64, []DepositItem) {
	tenants := billPeriodTenants(db, room, &Bill{RoomID: room.ID, LedgerID: room.LedgerID, Period: period})
	return firstBillDepositSnapshotForTenants(db, room, tenants)
}

// roomHasAnyBill 判断该房在本台账是否已经开过任何账单。优先按 room_id，
// 老数据缺少 room_id 时用同台账房号兜底；0 号台账兼容 org_id IS NULL。
func roomHasAnyBill(db *gorm.DB, room *Room) (bool, error) {
	var count int64
	if err := billLedgerQuery(db, room.LedgerID).Where("room_id = ?", room.ID).Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if strings.TrimSpace(room.RoomNo) == "" {
		return false, nil
	}
	if err := billLedgerQuery(db, room.LedgerID).Where(
		"room_no = ? AND (room_id IS NULL OR room_id = 0)", room.RoomNo,
	).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// firstBillDepositSnapshotForTenants 只从目标账期实际重叠的租户取押金，
// 避免补开历史账单时把当前在租租户的押金再收一遍。
func firstBillDepositSnapshotForTenants(db *gorm.DB, room *Room, tenants []Tenant) (float64, []DepositItem) {
	existing, err := roomHasAnyBill(db, room)
	if err != nil || existing {
		return 0, nil
	}
	for _, t := range tenants {
		if t.Deposit > 0 {
			items := append([]DepositItem(nil), t.DepositItems...)
			return round2(t.Deposit), items
		}
	}
	return 0, nil
}

// activeRoomDeposit 该房在租租户的押金：多人同住取第一位的押金（与
// activeTenantNames / effectiveRoomBilling 同口径：按 id 升序取第一个非零值）。
// 押金是"整套房"的钱，不按人头累加。
func activeRoomDeposit(db *gorm.DB, room *Room) float64 {
	tenants := activeRoomTenants(db, room.ID, roomLedgerRef(room))
	for _, t := range tenants {
		if t.Deposit > 0 {
			return round2(t.Deposit)
		}
	}
	return 0
}

// applyCustomFees 把启用的自定义收费项目并入账单（金额合计进 ExtraAmount），
// 返回明细行供落库。在建账/生成的读数覆盖处理完成后、最终 recalc 前调用。
func applyCustomFees(db *gorm.DB, room *Room, bill *Bill) ([]BillItem, error) {
	customs, extra, err := customBillItems(db, room, bill.Period)
	if err != nil {
		return nil, err
	}
	bill.ExtraAmount = round2(bill.ExtraAmount + extra)
	// 自定义表 / 共用表分摊（issue #10）：一张表可以挂多房共用，按人头分摊后
	// 只把本房那一份并进账单。与自定义收费项目一样进 ExtraAmount（不影响
	// 内置六项的合计口径），明细行单独列出。
	meterItems := customMeterCharges(db, room, bill.Period)
	for _, it := range meterItems {
		bill.ExtraAmount = round2(bill.ExtraAmount + it.Amount)
	}
	return append(customs, meterItems...), nil
}

func handleBillList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, pageSize := utils.NormalizePage(utils.Atoi(c.Query("page"), 1), utils.Atoi(c.Query("pageSize"), 20))
		period := strings.TrimSpace(c.Query("period"))
		periodFrom := strings.TrimSpace(c.Query("period_from"))
		periodTo := strings.TrimSpace(c.Query("period_to"))
		billType := strings.TrimSpace(c.Query("bill_type"))
		// status=arrears 是"是否欠缴"的筛选别名（partial+unpaid）。
		status := strings.TrimSpace(c.Query("status"))
		keyword := strings.TrimSpace(c.Query("keyword"))
		roomID := utils.Atoi(c.Query("room_id"), 0)

		// v0.6.0：只列本次请求可见台账内的账单。
		query, empty := scopeLedger(db.Model(&Bill{}), c)
		if empty {
			response.SuccessPage(c, []Bill{}, 0, page, pageSize)
			return
		}
		if period != "" {
			query = query.Where("period = ?", period)
		}
		// 时间段选择：from/to 是账期区间（YYYY-MM，闭区间）。
		if periodFrom != "" {
			query = query.Where("period >= ?", periodFrom)
		}
		if periodTo != "" {
			query = query.Where("period <= ?", periodTo)
		}
		// 账单类型：按账单快照的缴费周期筛（monthly 月账单 / quarterly 季账单 /
		// semiannual 半年账单 / annual 年账单）。参数就是周期值，未知值不筛，
		// 避免新增周期（半年付/年付）的账单被筛丢。
		if billType != "" && parsePayCycle(billType) != "" {
			query = query.Where("pay_cycle = ?", normalizePayCycle(billType))
		}
		switch status {
		case "paid", "partial", "unpaid":
			query = query.Where("status = ?", status)
		case "arrears":
			query = query.Where("status <> ?", "paid")
		}
		if keyword != "" {
			like := "%" + keyword + "%"
			query = query.Where("room_no LIKE ? OR tenant_name LIKE ?", like, like)
		}
		if roomID > 0 {
			query = query.Where("room_id = ?", roomID)
		}
		query = applyRoomDimensionFilters(db, c, query, "room_id")

		var total int64
		if err := query.Count(&total).Error; err != nil {
			response.ErrorInternal(c, "查询账单失败")
			return
		}

		bills := make([]Bill, 0)
		payableExpr := "(CASE WHEN payable != 0 THEN payable ELSE total_amount END)"
		arrearsExpr := "(CASE WHEN " + payableExpr + " - paid_amount > 0 THEN " + payableExpr + " - paid_amount ELSE 0 END)"
		order := buildListOrder(map[string]string{
			"period":         "period",
			"room_no":        "room_no",
			"tenant_name":    "tenant_name",
			"water_fee":      "water_fee",
			"elec_fee":       "elec_fee",
			"gas_fee":        "gas_fee",
			"sanitation_fee": "sanitation_fee",
			"management_fee": "management_fee",
			"deposit_fee":    "deposit_fee",
			"payable":        payableExpr,
			"paid_amount":    "paid_amount",
			"arrears":        arrearsExpr,
			"status":         "(CASE status WHEN 'unpaid' THEN 0 WHEN 'partial' THEN 1 WHEN 'paid' THEN 2 ELSE 3 END)",
			"created_at":     "created_at",
			"updated_at":     "updated_at",
		}, "period DESC, room_no ASC", "id DESC", c.Query("sort"), c.Query("order"))
		// 到期优先（issue #16）：未显式点列排序且开关打开时，按租约到期日从近到远，
		// 未填到期日的排最后，便于按到期顺序催缴。
		leaseExpr := "(SELECT NULLIF(t.lease_end_date, '') FROM tenants t WHERE t.room_id = bills.room_id AND t.org_id = bills.org_id AND t.active = 1 AND t.lease_end_date <> '' ORDER BY t.lease_end_date ASC LIMIT 1)"
		if strings.TrimSpace(c.Query("sort")) == "" && billDueFirstEnabled(db) {
			order = "CASE WHEN " + leaseExpr + " IS NULL THEN 1 ELSE 0 END ASC, " + leaseExpr + " ASC, period DESC, room_no ASC"
		}
		if err := query.
			Order(order).
			Offset(utils.Offset(page, pageSize)).Limit(pageSize).
			Find(&bills).Error; err != nil {
			response.ErrorInternal(c, "查询账单失败")
			return
		}
		// 列表只承担检索与金额展示，不返回居住人联系证据，避免大 payload 与额外泄露面。
		billIDs := make([]uint, 0, len(bills))
		for i := range bills {
			bills[i].TenantContacts = nil
			if bills[i].ReceiptSettings == nil {
				bills[i].ReceiptSettings = snapshotBillReceiptSettings(db, &bills[i], c.GetUint("userID"))
			}
			billIDs = append(billIDs, bills[i].ID)
		}
		copied, customOrders, err := customOrderLinkMaps(db, billIDs)
		if err != nil {
			response.ErrorInternal(c, "查询账单转移状态失败")
			return
		}
		// 到期优先视图要显示到期时间：按房批量取在租租户最早的非空到期日。
		{
			roomIDs := make([]uint, 0, len(bills))
			seen := make(map[uint]struct{}, len(bills))
			for i := range bills {
				if _, ok := seen[bills[i].RoomID]; ok {
					continue
				}
				seen[bills[i].RoomID] = struct{}{}
				roomIDs = append(roomIDs, bills[i].RoomID)
			}
			if len(roomIDs) > 0 {
				var ts []Tenant
				tq, empty := scopeLedger(db.Where("room_id IN ? AND active = ? AND lease_end_date <> ?", roomIDs, true, ""), c)
				if !empty {
					tq.Find(&ts)
				}
				due := make(map[uint]string, len(ts))
				for _, t := range ts {
					if cur, ok := due[t.RoomID]; !ok || t.LeaseEndDate < cur {
						due[t.RoomID] = t.LeaseEndDate
					}
				}
				for i := range bills {
					bills[i].LeaseEndDate = due[bills[i].RoomID]
				}
			}
		}
		for i := range bills {
			bills[i].CopiedToCustomOrder = copied[bills[i].ID] > 0
			bills[i].CustomOrderBillID = copied[bills[i].ID]
			bills[i].IsCustomOrder = customOrders[bills[i].ID]
		}
		response.SuccessPage(c, bills, total, page, pageSize)
	}
}

func billFeeTotal(b Bill) float64 {
	return round2(b.Rent + b.WaterFee + b.ElecFee + b.GasFee + b.SanitationFee + b.ManagementFee + b.DepositFee + b.ExtraAmount)
}

func validateBillRequestAmounts(req *billRequest) error {
	if req.Statement != nil {
		statement, err := normalizeBillStatement(*req.Statement)
		if err != nil {
			return err
		}
		req.Statement = &statement
	}
	const (
		maxBillMoney  = 1_000_000_000 // 10 亿元：挡明显多打零，不限制正常账单
		maxUnitPrice  = 1_000_000     // 百万元/单位
		maxMeterValue = 1_000_000_000 // 10 亿表读数
	)
	for _, item := range []struct {
		name  string
		value *float64
		limit float64
	}{
		{"租金", req.Rent, maxBillMoney},
		{"卫生费", req.SanitationFee, maxBillMoney},
		{"管理费", req.ManagementFee, maxBillMoney},
		{"押金", req.DepositFee, maxBillMoney},
		{"最终金额", req.TotalAmount, maxBillMoney},
		{"已收金额", req.PaidAmount, maxBillMoney},
		{"水费账单金额", req.BillWaterAmount, maxBillMoney},
		{"电费账单金额", req.BillElecAmount, maxBillMoney},
		{"燃气费账单金额", req.BillGasAmount, maxBillMoney},
		{"水费单价", req.WaterPrice, maxUnitPrice},
		{"电费单价", req.ElecPrice, maxUnitPrice},
		{"燃气单价", req.GasPrice, maxUnitPrice},
		{"峰时电价", req.ElecPeakPrice, maxUnitPrice},
		{"谷时电价", req.ElecValleyPrice, maxUnitPrice},
		{"上月水表", req.WaterLast, maxMeterValue},
		{"本月水表", req.WaterNow, maxMeterValue},
		{"上月电表", req.ElecLast, maxMeterValue},
		{"本月电表", req.ElecNow, maxMeterValue},
		{"上月峰时电表", req.ElecPeakLast, maxMeterValue},
		{"本月峰时电表", req.ElecPeakNow, maxMeterValue},
		{"上月谷时电表", req.ElecValleyLast, maxMeterValue},
		{"本月谷时电表", req.ElecValleyNow, maxMeterValue},
		{"上月燃气表", req.GasLast, maxMeterValue},
		{"本月燃气表", req.GasNow, maxMeterValue},
	} {
		if item.value == nil {
			continue
		}
		v := *item.value
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%s必须是有限数字", item.name)
		}
		if v < 0 {
			return fmt.Errorf("%s不能为负数", item.name)
		}
		if v > item.limit {
			return fmt.Errorf("%s超过合理上限", item.name)
		}
	}
	return nil
}

// applyBillExplicitFees 只处理显式传入的最终费用与文本字段，未传的一律保留。
func applyBillExplicitFees(bill *Bill, req *billRequest) {
	setIf(&bill.Rent, req.Rent)
	setIf(&bill.SanitationFee, req.SanitationFee)
	setIf(&bill.ManagementFee, req.ManagementFee)
	setIf(&bill.DepositFee, req.DepositFee)
	if req.TenantName != nil {
		bill.TenantName = strings.TrimSpace(*req.TenantName)
	}
	if req.Statement != nil {
		bill.Statement = strings.TrimSpace(*req.Statement)
	}
}

func applyBillManualTotal(bill *Bill, req *billRequest, wasManual bool) {
	if normalizeCalculationMode(bill.CalculationMode) != calculationModeManual {
		return
	}
	if req.TotalAmount != nil {
		bill.TotalAmount = round2(*req.TotalAmount)
		return
	}
	if !wasManual {
		bill.TotalAmount = billFeeTotal(*bill)
	}
}

// syncBillManualTotalForCustomChange 保持手工金额模式只有一个最终金额来源：
// 自定义项目变化时按差额同步 total_amount，保留房东原先的手工调整；若调整后
// 金额为负则明确拒绝，不能落下明细与合计不一致的账单。
func syncBillManualTotalForCustomChange(bill *Bill, req *billRequest, wasManual bool, previousExtra float64) error {
	if !wasManual || req.ExtraItems == nil || req.TotalAmount != nil ||
		normalizeCalculationMode(bill.CalculationMode) != calculationModeManual {
		return nil
	}
	bill.TotalAmount = round2(bill.TotalAmount + bill.ExtraAmount - previousExtra)
	if bill.TotalAmount < 0 {
		return errors.New("最终金额不能为负数")
	}
	return nil
}

// resolveBillCustoms 决定本单自定义明细：显式 extra_items > 已有账单快照 >
// 房间当前默认自定义项目。existing 非 nil 表示必须保留原账单快照。
func resolveBillCustoms(db *gorm.DB, room *Room, bill *Bill, req *billRequest, existing []BillItem) ([]BillItem, error) {
	if req.ExtraItems != nil {
		excluded := excludedFeeSet(bill.ExcludedFees)
		for _, key := range bill.DisabledFees {
			excluded[key] = true
		}
		items, total, err := normalizeBillExtraItems(*req.ExtraItems, excluded)
		if err != nil {
			return nil, err
		}
		// 老账单只有 extra_amount、没有明细时，空数组无法区分「用户要清零」
		// 与「前端只是没有明细可回传」。首次编辑优先保住历史金额，并补一条
		// 可继续编辑的占位明细；补写后用户才能明确地移除它。
		if len(items) == 0 && len(existing) == 0 && bill.ExtraAmount > feeTolerance {
			return []BillItem{legacyExtraBillItem(bill)}, nil
		}
		// 系统生成的明细（自定义表费用、合并欠账来源等）不是「本单自定义费用」，
		// 前端不会把它们回传到 extra_items。这里从原账单原样保留并继续计入
		// extra_amount，否则编辑一次就会丢项或少钱（2026-12-20 粉丝截图）。
		for _, it := range systemGeneratedBillItems(existing) {
			total, err = addFeeAmount(total, it.Amount)
			if err != nil {
				return nil, fmt.Errorf("系统明细累计金额无效：%w", err)
			}
			items = append(items, it)
		}
		bill.ExtraAmount = total
		return items, nil
	}
	if existing != nil {
		if len(existing) == 0 && bill.ExtraAmount > feeTolerance {
			return []BillItem{legacyExtraBillItem(bill)}, nil
		}
		return existing, nil
	}
	return applyCustomFees(db, room, bill)
}

// billConflictError 表示同房同台账已有账期或覆盖区间冲突。生成入口把它当作
// 「对方已经建过」的幂等结果跳过；手动建单/编辑则返回明确的 400 文案。
type billConflictError struct {
	message string
}

func (e *billConflictError) Error() string { return e.message }

func isBillConflict(err error) bool {
	var conflict *billConflictError
	return errors.As(err, &conflict)
}

// billWriteError 表示账单写入口在事务内复检后发现的业务冲突。调用方统一映射
// 为 HTTP 400，避免并发状态变化被误报成 500。
type billWriteError struct {
	message string
}

func (e *billWriteError) Error() string { return e.message }

func newBillWriteError(format string, args ...interface{}) error {
	return &billWriteError{message: fmt.Sprintf(format, args...)}
}

func isBillWriteError(err error) bool {
	var writeErr *billWriteError
	return errors.As(err, &writeErr)
}

// billPaymentTotal 返回账单收款流水合计与笔数。流水是资金事实，paid_amount
// 必须与它一致；老数据若只有 paid_amount 没有流水，可在显式编辑时补记。
func billPaymentTotal(db *gorm.DB, billID, ledgerID uint) (float64, int64, error) {
	var total float64
	var count int64
	q := db.Model(&Payment{}).Where("bill_id = ?", billID)
	if ledgerColumnReady(db, "payments") {
		q = q.Where("org_id = ?", ledgerID)
	}
	// 已撤回的流水只留痕，不再计入已收/笔数（撤回后「回到没有这笔收款」的状态）。
	q = q.Where("reversed_at IS NULL")
	if err := q.Count(&count).Error; err != nil {
		return 0, 0, err
	}
	if count == 0 {
		return 0, 0, nil
	}
	if err := q.Select("COALESCE(SUM(amount), 0)").Scan(&total).Error; err != nil {
		return 0, 0, err
	}
	return round2(total), count, nil
}

// syncBillPaidAmountTx 在账单显式修改已收金额时补记一条调整流水，使
// SUM(payments.amount) 始终等于 bill.paid_amount。正数补记收款，负数冲减，
// 历史流水不被删除或改写；老账单只有 paid_amount 没有流水时也能自动补账。
func syncBillPaidAmountTx(tx *gorm.DB, bill *Bill, paidAmount float64, userID uint, note string) error {
	total, _, err := billPaymentTotal(tx, bill.ID, bill.LedgerID)
	if err != nil {
		return err
	}
	delta := round2(paidAmount - total)
	if delta > -feeTolerance && delta < feeTolerance {
		return nil
	}
	items, err := billPaymentAdjustmentItems(tx, bill, delta)
	if err != nil {
		return err
	}
	return tx.Create(&Payment{
		UserID: userID, LedgerID: bill.LedgerID, BillID: bill.ID,
		PaidAt: time.Now(), Amount: delta,
		Items: paymentItemsJSON(items), Note: note,
	}).Error
}

// billPaymentAdjustmentItems 为已收金额调整流水生成项目分摊。正数按账单明细
// 顺序补记；负数优先冲减已有项目已收，无法对应到历史分摊的差额使用专用调整
// key，保证不会把老流水改写成另一段历史。
func billPaymentAdjustmentItems(tx *gorm.DB, bill *Bill, delta float64) ([]PaymentItem, error) {
	if delta > 0 {
		items := make([]BillItem, 0)
		iq := tx.Where("bill_id = ?", bill.ID)
		if ledgerColumnReady(tx, "bill_items") {
			iq = iq.Where("org_id = ?", bill.LedgerID)
		}
		if err := iq.Order("id ASC").Find(&items).Error; err != nil {
			return nil, err
		}
		return allocatePaymentItems(items, delta), nil
	}

	payments := make([]Payment, 0)
	pq := tx.Where("bill_id = ?", bill.ID)
	if ledgerColumnReady(tx, "payments") {
		pq = pq.Where("org_id = ?", bill.LedgerID)
	}
	pq = pq.Where("reversed_at IS NULL")
	if err := pq.Order("id ASC").Find(&payments).Error; err != nil {
		return nil, err
	}
	paids := make(map[string]float64)
	names := make(map[string]string)
	for i := range payments {
		for _, share := range paymentItems(payments[i].Items) {
			paids[share.Key] = round2(paids[share.Key] + share.Amount)
			names[share.Key] = share.Name
		}
	}
	billItems := make([]BillItem, 0)
	iq := tx.Where("bill_id = ?", bill.ID)
	if ledgerColumnReady(tx, "bill_items") {
		iq = iq.Where("org_id = ?", bill.LedgerID)
	}
	if err := iq.Order("id ASC").Find(&billItems).Error; err != nil {
		return nil, err
	}
	out := make([]PaymentItem, 0, len(billItems)+1)
	remaining := round2(-delta)
	for i := range billItems {
		if remaining <= feeTolerance {
			break
		}
		share := paids[billItems[i].FeeKey]
		if share > remaining {
			share = remaining
		}
		if share <= feeTolerance {
			continue
		}
		name := names[billItems[i].FeeKey]
		if name == "" {
			name = billItems[i].Name
		}
		out = append(out, PaymentItem{Key: billItems[i].FeeKey, Name: name, Amount: -round2(share)})
		remaining = round2(remaining - share)
	}
	if remaining > feeTolerance {
		out = append(out, PaymentItem{Key: "__paid_adjustment__", Name: "已收金额调整", Amount: -remaining})
	}
	return out, nil
}

// allocatePaymentItems 把一笔未分摊金额按账单明细顺序落到项目上，供 CSV 导入
// 和老账单补记流水使用；剩余不足一分的尾差直接归入最后一项。
func allocatePaymentItems(items []BillItem, amount float64) []PaymentItem {
	out := make([]PaymentItem, 0, len(items))
	remaining := round2(amount)
	for i := range items {
		if remaining <= feeTolerance {
			break
		}
		share := items[i].Amount
		if share > remaining {
			share = remaining
		}
		if share <= 0 {
			continue
		}
		out = append(out, PaymentItem{Key: items[i].FeeKey, Name: items[i].Name, Amount: round2(share)})
		remaining = round2(remaining - share)
	}
	if remaining > feeTolerance && len(out) > 0 {
		out[len(out)-1].Amount = round2(out[len(out)-1].Amount + remaining)
	}
	return out
}

// billLedgerQuery 统一账单查重的台账口径。0 号老台账额外兼容 org_id 为 NULL 的
// 存量行，避免迁移未回填时查重漏判。
func billLedgerQuery(db *gorm.DB, ledgerID uint) *gorm.DB {
	q := db.Model(&Bill{})
	if !ledgerColumnReady(db, "bills") {
		return q
	}
	if ledgerID == LegacySharedLedgerID {
		return q.Where("(org_id = ? OR org_id IS NULL)", ledgerID)
	}
	return q.Where("org_id = ?", ledgerID)
}

// findBillForPeriod 是手动建单、一键生成、自动首期与预览共用的账期查重入口。
// 优先按 room_id；老数据若缺 room_id，再用同台账房号兜底，避免历史单被重复建账。
func findBillForPeriod(db *gorm.DB, room *Room, period string) (*Bill, error) {
	var bill Bill
	q := billLedgerQuery(db, room.LedgerID).Where("room_id = ? AND period = ?", room.ID, period)
	err := q.Order("id ASC").First(&bill).Error
	if err == nil {
		return &bill, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if strings.TrimSpace(room.RoomNo) == "" {
		return nil, nil
	}
	var legacy Bill
	lq := billLedgerQuery(db, room.LedgerID).Where(
		"room_no = ? AND period = ? AND (room_id IS NULL OR room_id = 0)", room.RoomNo, period,
	)
	if err := lq.Order("id ASC").First(&legacy).Error; err == nil {
		return &legacy, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	return nil, nil
}

// validateBillCreationConflict 统一校验「同房同台账同账期」与覆盖区间防重。
// strictCoverage=true 用于用户显式自定义区间：任何重叠都拒绝；false 用于自动
// 月账单，仅保留未收周期单的既有 monthly overlay，已收/部分收历史单一律挡住。
func validateBillCreationConflict(db *gorm.DB, bill *Bill, excludeID uint, strictCoverage bool) error {
	start, ok := parseCoverageDate(bill.CoverageStart, false)
	if !ok {
		return errors.New("覆盖起始日格式应为 YYYY-MM-DD 或 YYYY-MM")
	}
	end, ok := parseCoverageDate(bill.CoverageEnd, true)
	if !ok {
		return errors.New("覆盖截止日格式应为 YYYY-MM-DD 或 YYYY-MM")
	}

	roomMatch := "room_id = ?"
	args := []interface{}{bill.RoomID}
	if strings.TrimSpace(bill.RoomNo) != "" {
		roomMatch = "(room_id = ? OR (room_no = ? AND (room_id IS NULL OR room_id = 0)))"
		args = append(args, bill.RoomNo)
	}
	q := billLedgerQuery(db, bill.LedgerID).Where(roomMatch, args...)
	if excludeID > 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var others []Bill
	if err := q.Select(
		"id", "room_id", "room_no", "period", "coverage_start", "coverage_end",
		"rent", "sanitation_fee", "management_fee", "cycle_billing", "calculation_mode",
		"paid_amount", "status",
	).Order("id ASC").Find(&others).Error; err != nil {
		return err
	}
	for _, other := range others {
		if other.Period == bill.Period {
			return &billConflictError{message: "该房间 " + bill.Period + " 账单已存在"}
		}
		// 老账单没有 coverage 快照时按账期整月参与重叠判断，不能直接跳过。
		otherStart, ok := parseCoverageDate(coverageStartOf(other), false)
		if !ok {
			continue
		}
		otherEnd, ok := parseCoverageDate(coverageEndOf(other), true)
		if !ok {
			continue
		}
		if start.After(otherEnd) || end.Before(otherStart) {
			continue
		}
		if strictCoverage || other.PaidAmount > feeTolerance || other.Status == billStatusPaid {
			return &billConflictError{message: "覆盖区间与 " + other.Period + " 账单重叠"}
		}
		if legacyMonthlyOverlayAllowed(bill, &other) {
			continue
		}
		return &billConflictError{message: "覆盖区间与 " + other.Period + " 账单重叠"}
	}
	return nil
}

// handleBillPeriods 返回已有账单的全部账期（倒序），供月份筛选下拉使用。
func handleBillPeriods(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		periods := make([]string, 0)
		// 账期下拉按可见台账收窄：别台账的账期不该出现在筛选器里。
		pq, empty := scopeLedger(db.Model(&Bill{}), c)
		if empty {
			response.Success(c, periods)
			return
		}
		pq.Distinct("period").Order("period DESC").Limit(36).Pluck("period", &periods)
		response.Success(c, periods)
	}
}

// handleBillReceipts 按账期区间批量取收费单据打印数据：单据抬头一份，
// 每张账单附费用明细行（与账单详情同口径）。区间两端皆可省略；上限
// 500 张，超出按「账期、房号」排序截断，前端提示分批打印。
// billActualReceivedMap 批量统计每张账单的实收合计（单据展示用，见 Bill.ActualReceived）。
// 口径与统计「按实收」完全一致：填了实收取实收，未填（0）取入账金额。
func billActualReceivedMap(db *gorm.DB, billIDs []uint) map[uint]float64 {
	out := make(map[uint]float64, len(billIDs))
	if len(billIDs) == 0 {
		return out
	}
	type row struct {
		BillID uint
		Total  float64
	}
	rows := make([]row, 0, len(billIDs))
	if err := db.Model(&Payment{}).
		Select("bill_id, COALESCE(SUM(CASE WHEN actual_amount > 0 THEN actual_amount ELSE amount END), 0) as total").
		Where("bill_id IN ? AND reversed_at IS NULL", billIDs).
		Group("bill_id").Scan(&rows).Error; err != nil {
		logger.Warn("统计账单实收合计失败: %v", err)
		return out
	}
	for _, item := range rows {
		out[item.BillID] = round2(item.Total)
	}
	return out
}

// billActualReceived 单张账单的实收合计；没有任何流水时回落到已收金额，
// 保证「无数据」不会被误渲染成「实收 0 元、全额抹零」。
func billActualReceived(db *gorm.DB, bill *Bill) float64 {
	if bill == nil {
		return 0
	}
	m := billActualReceivedMap(db, []uint{bill.ID})
	if v, ok := m[bill.ID]; ok {
		return v
	}
	return round2(bill.PaidAmount)
}
func handleBillReceipts(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		from, to := strings.TrimSpace(c.Query("from")), strings.TrimSpace(c.Query("to"))
		ids, hasIDs, err := parseBillReceiptIDs(c.Query("ids"))
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if from != "" && !isValidPeriod(from) {
			response.ErrorBadRequest(c, "起始账期格式应为 YYYY-MM")
			return
		}
		if to != "" && !isValidPeriod(to) {
			response.ErrorBadRequest(c, "截止账期格式应为 YYYY-MM")
			return
		}
		query, empty := scopeLedger(db.Model(&Bill{}), c)
		if empty {
			response.Success(c, gin.H{"property": gin.H{"name": "", "contact": "", "note": ""}, "bills": []gin.H{}})
			return
		}
		query = query.Order("period ASC, room_no ASC, id ASC").Limit(500)
		if hasIDs {
			query = query.Where("id IN ?", ids)
		} else if from != "" {
			query = query.Where("period >= ?", from)
		}
		if !hasIDs && to != "" {
			query = query.Where("period <= ?", to)
		}
		bills := make([]Bill, 0)
		if err := query.Find(&bills).Error; err != nil {
			response.ErrorInternal(c, "查询账单失败")
			return
		}

		// 一批单据只共用一份台账抬头。未显式指定台账时，读接口可能拿到多个
		// 可见台账的账单；必须在这里挡住，不能静默使用首张账单的抬头。
		headerLedger := LegacySharedLedgerID
		if len(bills) > 0 {
			headerLedger = bills[0].LedgerID
			for _, bill := range bills[1:] {
				if bill.LedgerID != headerLedger {
					response.ErrorBadRequest(c, "所选账单跨越多个台账，请按台账分批生成单据")
					return
				}
			}
		}

		roomIDs := make([]uint, 0, len(bills))
		for i := range bills {
			if bills[i].RoomID != 0 {
				roomIDs = append(roomIDs, bills[i].RoomID)
			}
		}
		communityByRoom := make(map[uint]string, len(roomIDs))
		if len(roomIDs) > 0 {
			rooms := make([]Room, 0)
			if err := db.Model(&Room{}).Select("id, community").Where("id IN ?", roomIDs).Find(&rooms).Error; err == nil {
				for _, room := range rooms {
					communityByRoom[room.ID] = room.Community
				}
			}
		}
		for i := range bills {
			bills[i].Community = communityByRoom[bills[i].RoomID]
		}
		// 抄表日期来自抄表台账（batch 一次补齐，避免 500 张单据逐张查库）。
		billPtrs := make([]*Bill, len(bills))
		for i := range bills {
			billPtrs[i] = &bills[i]
		}
		fillBillReadAt(db, billPtrs)

		// 单据显示实收：一次按账单分组求和，避免逐张查询（500 张上限）。
		receiptBillIDs := make([]uint, 0, len(bills))
		for i := range bills {
			receiptBillIDs = append(receiptBillIDs, bills[i].ID)
		}
		actualByBill := billActualReceivedMap(db, receiptBillIDs)
		for i := range bills {
			if v, ok := actualByBill[bills[i].ID]; ok {
				bills[i].ActualReceived = v
			} else {
				bills[i].ActualReceived = round2(bills[i].PaidAmount)
			}
		}
		batch := billReceiptBatchData{}
		if len(bills) > 0 {
			var err error
			batch, err = loadBillReceiptBatchData(db, c, bills)
			if err != nil {
				response.ErrorInternal(c, "查询单据明细失败")
				return
			}
			applyBillReceiptSettingsBatch(db, bills, c.GetUint("userID"))
		}

		rows := make([]gin.H, 0, len(bills))
		tenantViewLedgers := moduleLedgerIDs(db, c.GetUint("userID"), ModuleTenants, PermView)
		for i := range bills {
			bill := &bills[i]
			if !containsLedger(tenantViewLedgers, bill.LedgerID) {
				bill.TenantContacts = nil
			}
			rows = append(rows, gin.H{
				"bill":  bill,
				"items": billItemRowsFrom(batch.itemsByBill[bill.ID], batch.paidsByBill[bill.ID], batch.hiddenByLedger[bill.LedgerID]),
			})
		}

		// 抬头信息按**台账**取（管理员维护；台账无覆盖时回退系统级），整批共用
		// 一份；上面的混台账守卫保证这里不会用错房东的抬头。
		name, contact, note := receiptHeaderFor(db, headerLedger)
		response.Success(c, gin.H{
			"property": gin.H{"name": name, "contact": contact, "note": note},
			"bills":    rows,
		})
	}
}

func parseBillReceiptIDs(raw string) ([]uint, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 500 {
		return nil, true, fmt.Errorf("单次最多生成 500 张账单")
	}
	ids := make([]uint, 0, len(parts))
	seen := make(map[uint]struct{}, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64)
		if err != nil || id == 0 {
			return nil, true, fmt.Errorf("账单 ID 无效")
		}
		value := uint(id)
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		ids = append(ids, value)
	}
	return ids, true, nil
}

type billReceiptBatchData struct {
	itemsByBill    map[uint][]BillItem
	paidsByBill    map[uint]map[string]float64
	hiddenByLedger map[uint][]string
}

// loadBillReceiptBatchData 一次取回整批单据需要的明细、收款分摊和隐藏项，
// 避免按账单循环查询造成 N+1。排序与单张账单口径一致：明细按 id，收款按
// paid_at/id 累计，隐藏项按 sort/id 收集。
func loadBillReceiptBatchData(db *gorm.DB, c *gin.Context, bills []Bill) (billReceiptBatchData, error) {
	out := billReceiptBatchData{
		itemsByBill:    make(map[uint][]BillItem, len(bills)),
		paidsByBill:    make(map[uint]map[string]float64, len(bills)),
		hiddenByLedger: make(map[uint][]string),
	}
	if len(bills) == 0 {
		return out, nil
	}

	billIDs := make([]uint, 0, len(bills))
	ledgerIDs := make([]uint, 0, len(bills))
	seenLedgers := make(map[uint]struct{}, len(bills))
	for _, bill := range bills {
		billIDs = append(billIDs, bill.ID)
		if _, ok := seenLedgers[bill.LedgerID]; !ok {
			seenLedgers[bill.LedgerID] = struct{}{}
			ledgerIDs = append(ledgerIDs, bill.LedgerID)
		}
	}

	items := make([]BillItem, 0)
	iq, _ := scopeLedger(db.Where("bill_id IN ?", billIDs), c)
	if err := iq.Order("id ASC").Find(&items).Error; err != nil {
		return out, err
	}
	for _, item := range items {
		out.itemsByBill[item.BillID] = append(out.itemsByBill[item.BillID], item)
	}

	payments := make([]Payment, 0)
	pq, _ := scopeLedger(db.Where("bill_id IN ?", billIDs), c)
	pq = pq.Where("reversed_at IS NULL")
	if err := pq.Order("paid_at ASC, id ASC").Find(&payments).Error; err != nil {
		return out, err
	}
	for _, payment := range payments {
		paids := out.paidsByBill[payment.BillID]
		if paids == nil {
			paids = make(map[string]float64)
			out.paidsByBill[payment.BillID] = paids
		}
		for _, share := range paymentItems(payment.Items) {
			paids[share.Key] = round2(paids[share.Key] + share.Amount)
		}
	}

	fees := make([]FeeItem, 0)
	if err := db.Where("receipt_hidden = ? AND org_id IN ?", true, ledgerIDs).
		Order("sort ASC, id ASC").Find(&fees).Error; err != nil {
		return out, err
	}
	for _, fee := range fees {
		out.hiddenByLedger[fee.LedgerID] = append(out.hiddenByLedger[fee.LedgerID], fee.Key)
	}
	return out, nil
}

// applyBillReceiptSettingsBatch 保持 snapshotBillReceiptSettings 的优先级：
// 账单快照 > 同台账租户覆盖 > 当前用户默认。租户覆盖一次批量查，用户默认
// 只读一次，再为每张账单复制独立对象，避免 500 张历史账单重复查租户/配置。
func applyBillReceiptSettingsBatch(db *gorm.DB, bills []Bill, userID uint) {
	tenantIDs := make([]uint, 0)
	seenTenants := make(map[uint]struct{})
	roomIDs := make([]uint, 0)
	seenRooms := make(map[uint]struct{})
	for _, bill := range bills {
		if bill.ReceiptSettings != nil {
			continue
		}
		if bill.TenantID > 0 {
			if _, ok := seenTenants[bill.TenantID]; !ok {
				seenTenants[bill.TenantID] = struct{}{}
				tenantIDs = append(tenantIDs, bill.TenantID)
			}
		}
		if bill.RoomID > 0 {
			if _, ok := seenRooms[bill.RoomID]; !ok {
				seenRooms[bill.RoomID] = struct{}{}
				roomIDs = append(roomIDs, bill.RoomID)
			}
		}
	}

	tenantsByID := make(map[uint]Tenant, len(tenantIDs))
	if len(tenantIDs) > 0 {
		tenants := make([]Tenant, 0, len(tenantIDs))
		if err := db.Where("id IN ?", tenantIDs).Find(&tenants).Error; err == nil {
			for _, tenant := range tenants {
				tenantsByID[tenant.ID] = tenant
			}
		}
	}

	roomsByID := make(map[uint]Room, len(roomIDs))
	if len(roomIDs) > 0 {
		rooms := make([]Room, 0, len(roomIDs))
		if err := db.Where("id IN ?", roomIDs).Find(&rooms).Error; err == nil {
			for _, room := range rooms {
				roomsByID[room.ID] = room
			}
		}
	}

	var userSettings *ReceiptSettings
	for i := range bills {
		bill := &bills[i]
		if bill.ReceiptSettings != nil {
			continue
		}
		if tenant, ok := tenantsByID[bill.TenantID]; ok &&
			(bill.LedgerID == 0 || tenant.LedgerID == bill.LedgerID) && tenant.ReceiptSettings != nil {
			settings := cloneReceiptSettings(*tenant.ReceiptSettings)
			bill.ReceiptSettings = &settings
			continue
		}
		if room, ok := roomsByID[bill.RoomID]; ok &&
			(bill.LedgerID == 0 || room.LedgerID == bill.LedgerID) && room.ReceiptSettings != nil {
			settings := cloneReceiptSettings(*room.ReceiptSettings)
			bill.ReceiptSettings = &settings
			continue
		}
		if userSettings == nil {
			settings := loadReceiptSettings(db, userID)
			userSettings = &settings
		}
		settings := cloneReceiptSettings(*userSettings)
		bill.ReceiptSettings = &settings
	}
}

// handleBillDetail 返回账单详情 + 单据抬头信息（出租方名称/电话/备注）。
func handleBillDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		bill, ok := findUserBill(db, c)
		if !ok {
			return
		}
		fillBillReadAt(db, []*Bill{bill})
		if bill.ReceiptSettings == nil {
			bill.ReceiptSettings = snapshotBillReceiptSettings(db, bill, c.GetUint("userID"))
		}
		filterBillTenantContactsForViewer(db, c.GetUint("userID"), bill)
		// 抬头信息按台账取（无覆盖时回退系统级），与该账单归属一致。
		name, contact, note := receiptHeaderFor(db, bill.LedgerID)
		payRows := make([]gin.H, 0)
		payments := make([]Payment, 0)
		pq, _ := scopeLedger(db.Where("bill_id = ?", bill.ID), c)
		pq.Order("paid_at DESC, id DESC").Find(&payments)
		// 凭证张数一次批量取，避免每笔收款再查一次库。
		paymentIDs := make([]uint, 0, len(payments))
		for _, p := range payments {
			paymentIDs = append(paymentIDs, p.ID)
		}
		voucherCounts := paymentVoucherCounts(db, paymentIDs)
		// 单据要显示实收合计：流水已在内存，直接求和，口径与 billActualReceivedMap 一致。
		actualSum := 0.0
		for _, p := range payments {
			if p.ReversedAt != nil {
				continue
			}
			actualSum = round2(actualSum + paymentActualOf(p.Amount, p.ActualAmount))
		}
		if len(payments) == 0 {
			actualSum = round2(bill.PaidAmount)
		}
		bill.ActualReceived = actualSum
		for _, p := range payments {
			payRows = append(payRows, gin.H{
				"id": p.ID, "paid_at": p.PaidAt, "amount": p.Amount,
				"note": p.Note, "items": paymentItems(p.Items),
				// 实收与收款方式（2026-12-13 粉丝需求）：账单详情里也要看得见。
				"actual_amount":    paymentActualOf(p.Amount, p.ActualAmount),
				"actual_filled":    p.ActualAmount > 0,
				"pay_method":       p.PayMethod,
				"pay_method_label": paymentMethodLabel(p.PayMethod),
				"payee":            p.Payee,
				"reversed_at":      p.ReversedAt,
				"reverse_reason":   p.ReverseReason,
				"reversed_by_name": p.ReversedByName,
				"voucher_count":    voucherCounts[p.ID],
			})
		}
		response.Success(c, gin.H{
			"bill":     bill,
			"items":    billItemRows(db, c, bill),
			"payments": payRows,
			"property": gin.H{
				"name":    name,
				"contact": contact,
				"note":    note,
			},
		})
	}
}

// billItemRows 账单明细行（含按项目已收与欠缴）。单据、账单详情与开票预览
// 共用这一份出参口径，避免三处各拼一次、改一处漏两处。
func billItemRows(db *gorm.DB, c *gin.Context, bill *Bill) []gin.H {
	items := make([]BillItem, 0)
	// 明细按账单溯源即可保证归属；再按可见台账收窄是为了不让
	// 历史脏数据（跨台账孤儿明细）出现在单据里。
	iq, _ := scopeLedger(db.Where("bill_id = ?", bill.ID), c)
	iq.Order("id ASC").Find(&items)
	_, paids, err := billItemChargesAndPaids(db, c, bill)
	if err != nil {
		return nil
	}
	return billItemRowsFrom(items, paids, hiddenReceiptFeeKeys(db, bill.LedgerID))
}

// billDraftItemRows 预览用：尚未落库的账单明细转成与 billItemRows 相同的出参
// 形状（已收/欠缴为 0），前端不必区分「已有账单」与「待生成账单」两条来源。
func billDraftItemRows(db *gorm.DB, ledgerID uint, items []BillItem) []gin.H {
	return billItemRowsFrom(items, map[string]float64{}, hiddenReceiptFeeKeys(db, ledgerID))
}

// billItemRowsFrom 由明细 + 按项目已收额拼出参行。
//
// receiptHidden 是「单据不单列」的项目 key 集合（台账级设置，见
// hiddenReceiptFeeKeys）：行照常返回并带金额（账单详情、统计、收款分摊都要用），
// 只多给一个 receipt_hidden 标记，由单据自己决定不显示——**展示口径不进数据库**，
// 房东随时改设置，历史账单的单据口径跟着变，账单金额却一分不动。
func billItemRowsFrom(items []BillItem, paids map[string]float64, receiptHidden []string) []gin.H {
	hidden := excludedFeeSet(receiptHidden)
	rows := make([]gin.H, 0, len(items))
	for _, it := range items {
		receiptHidden := hidden[it.FeeKey]
		if it.ReceiptHidden != nil {
			receiptHidden = *it.ReceiptHidden
		}
		rows = append(rows, gin.H{
			"key": it.FeeKey, "name": it.Name, "kind": it.Kind,
			"amount": it.Amount, "detail": it.Detail, "cycle": it.Cycle,
			"paid":    paids[it.FeeKey],
			"arrears": round2(it.Amount - paids[it.FeeKey]),
			// 单据不单列该项目（只在收费单据上生效）
			"receipt_hidden": receiptHidden,
		})
	}
	return rows
}

// handleBillPreview 开票预览：给定房间与账期，返回**不写库**的账单与费用明细。
//
// 存在的意义（2026-10-17 粉丝反馈）：抄表开票弹窗此前只在本地拼租金/水电等
// 内置项目，自定义收费项目（宽带费、停车费等）与首张账单押金、上期结转都不
// 在弹窗里出现，界面「应付合计」比落库账单少一截，用户以为收费项目没生效。
// 这里直接复用服务端建账的同一计算链（newBillFromRoom → 自定义项目 → recalc），
// 周期锚点、租户排除项、押金与结转全部按真实口径算，预览与保存必然一致。
//
// 已有账单时原样返回该账单与明细（不去覆盖真实数据），供弹窗编辑读数时对照。
func queryStringPtr(c *gin.Context, key string) *string {
	values, ok := c.GetQuery(key)
	if !ok {
		return nil
	}
	return &values
}

func queryFloatPtr(c *gin.Context, key string) *float64 {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil
	}
	return &value
}

func hasBillPreviewOverrides(req *billRequest) bool {
	return req.CoverageStart != nil || req.CoverageEnd != nil || req.CalculationMode != nil ||
		req.TotalAmount != nil || req.ExtraItems != nil || req.Statement != nil || req.TenantName != nil ||
		req.Rent != nil || req.SanitationFee != nil || req.ManagementFee != nil || req.DepositFee != nil
}

func handleBillPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req billRequest
		if c.Request.Method == http.MethodPost {
			if err := c.ShouldBindJSON(&req); err != nil {
				response.ErrorBadRequest(c, "请选择房间与账期")
				return
			}
		} else {
			req.RoomID = uint(utils.Atoi(c.Query("room_id"), 0))
			req.Period = strings.TrimSpace(c.Query("period"))
			req.CoverageStart = queryStringPtr(c, "coverage_start")
			req.CoverageEnd = queryStringPtr(c, "coverage_end")
			req.CalculationMode = queryStringPtr(c, "calculation_mode")
			req.TotalAmount = queryFloatPtr(c, "total_amount")
			req.Rent = queryFloatPtr(c, "rent")
			req.SanitationFee = queryFloatPtr(c, "sanitation_fee")
			req.ManagementFee = queryFloatPtr(c, "management_fee")
			req.DepositFee = queryFloatPtr(c, "deposit_fee")
			req.Statement = queryStringPtr(c, "statement")
			if raw := strings.TrimSpace(c.Query("extra_items")); raw != "" {
				var items []billExtraItem
				if err := json.Unmarshal([]byte(raw), &items); err == nil {
					req.ExtraItems = &items
				}
			}
		}
		if req.RoomID == 0 {
			response.ErrorBadRequest(c, "请选择房间")
			return
		}
		req.Period = strings.TrimSpace(req.Period)
		if !isValidPeriod(req.Period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		if err := validateBillRequestAmounts(&req); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		room, ok := loadRoom(db, c, req.RoomID)
		if !ok {
			return
		}

		existingPtr, err := findBillForPeriod(db, room, req.Period)
		if err != nil {
			response.ErrorInternal(c, "查询账单失败")
			return
		}
		var existing Bill
		isNew := existingPtr == nil
		if !isNew {
			existing = *existingPtr
		}
		if !isNew && !hasBillPreviewOverrides(&req) {
			filterBillTenantContactsForViewer(db, c.GetUint("userID"), &existing)
			response.Success(c, gin.H{
				"exists": true,
				"bill":   existing,
				"items":  billItemRows(db, c, &existing),
			})
			return
		}

		bill := &existing
		if isNew {
			var err error
			bill, err = newBillFromRoomChecked(db, room, req.Period)
			if err != nil {
				if isTenantBillingConflict(err) || isTenantFeeBusinessError(err) {
					response.ErrorBadRequest(c, err.Error())
				} else {
					response.ErrorInternal(c, "生成账单预览失败")
				}
				return
			}
		}
		wasManual := normalizeCalculationMode(bill.CalculationMode) == calculationModeManual
		coverageChanged, modeChanged, err := applyBillCoverageRequest(db, room, bill, &req, existing.ID)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		applyBillExplicitFees(bill, &req)
		previousExtra := bill.ExtraAmount
		var preserved []BillItem
		if !isNew {
			preserved, err = existingCustomBillItems(db, &existing)
			if err != nil {
				response.ErrorInternal(c, "查询账单明细失败")
				return
			}
		}
		customs, err := resolveBillCustoms(db, room, bill, &req, preserved)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		applyBillManualTotal(bill, &req, wasManual)
		if err := syncBillManualTotalForCustomChange(bill, &req, wasManual, previousExtra); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if coverageChanged || modeChanged || isNew {
			applyDailyProration(db, room, bill, &req)
		}
		if err := validateBillCoverage(db, bill, existing.ID); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		strictCoverage := req.CoverageStart != nil || req.CoverageEnd != nil
		if err := validateBillCreationConflict(db, bill, existing.ID, strictCoverage); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		bill.recalc()
		if bill.TotalAmount < -feeTolerance {
			response.ErrorBadRequest(c, "本期费用合计不能为负数，请调小减项金额")
			return
		}
		filterBillTenantContactsForViewer(db, c.GetUint("userID"), bill)
		items := billBuiltInItems(db, *bill)
		items = append(items, customs...)
		response.Success(c, gin.H{
			"exists": !isNew,
			"bill":   bill,
			"items":  billDraftItemRows(db, room.LedgerID, items),
		})
	}
}

// handleBillCreate 为单个房间开票（同房同月唯一）。开票即预填：
// 读数衔接、单价与费用默认值、租户名快照。抄表录入可直填本月读数：
// 传了读数（指针区分"没传"与"传 0"）就以抄表值建账，费用按实际用量算。
// water_mode 可把该账单切成包月口径（水费 = 每月固定金额，不看读数）。
//
// 抄录时可改金额与备注（issue #4 需求 3）：rent 覆盖 newBillFromRoom 按周期
// 预填的固定费金额（比如本期只收半个月租），remark 是自由文本备注。
// 两者都用指针区分"没传"与"传了"——没传就保持预填值/空备注。
func handleBillCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req billRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请选择房间与账期")
			return
		}
		req.Period = strings.TrimSpace(req.Period)
		if !isValidPeriod(req.Period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		if err := validateBillRequestAmounts(&req); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if req.ReadAt != nil {
			if v, ok := normalizeReadAt(c, req.ReadAt); ok {
				req.ReadAt = &v
			} else {
				return
			}
		}

		room, ok := loadRoom(db, c, req.RoomID)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleBills, PermEdit) {
			return
		}
		// 同房同月唯一是「按台账」的唯一：查重限定本次写入的台账，
		// 别的台账有同房同月账单不该挡住建账。
		writeLedger, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		// 房间台账必须就是本次写入的台账：否则带 ledger_id=B 开 A 台账房间的票，
		// 会把账单写进 B 台账（或反之），绕过台账边界。
		if room.LedgerID != writeLedger {
			response.ErrorNotFound(c, "房源不存在")
			return
		}
		if existing, err := findBillForPeriod(db, room, req.Period); err != nil {
			response.ErrorInternal(c, "查询账单失败")
			return
		} else if existing != nil {
			response.ErrorBadRequest(c, "该房间 "+req.Period+" 账单已存在")
			return
		}

		// UserID 录入人戳：谁开的票记谁；LedgerID 继承房间，杜绝跨台账孤儿账单。
		bill, err := newBillFromRoomChecked(db, room, req.Period)
		if err != nil {
			if isTenantBillingConflict(err) || isTenantFeeBusinessError(err) {
				response.ErrorBadRequest(c, err.Error())
			} else {
				response.ErrorInternal(c, "创建账单失败")
			}
			return
		}
		bill.UserID = currentUserID(c)
		bill.LedgerID = room.LedgerID
		bill.ReceiptSettings = snapshotBillReceiptSettings(db, bill, bill.UserID)
		if _, _, err := applyBillCoverageRequest(db, room, bill, &req, 0); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if req.WaterNow != nil {
			bill.WaterNow = *req.WaterNow
		}
		if req.ElecNow != nil {
			bill.ElecNow = *req.ElecNow
		}
		// 峰谷分时：传了就覆盖本月峰/谷读数与单价，随后用 syncElecTOUTotals
		// 把合计列对齐（电费只按峰/谷算，合计列给抄表台账与旧展示用）。
		if bill.ElecTou {
			if req.ElecPeakNow != nil {
				bill.ElecPeakNow = *req.ElecPeakNow
			}
			if req.ElecValleyNow != nil {
				bill.ElecValleyNow = *req.ElecValleyNow
			}
			if req.ElecPeakPrice != nil {
				bill.ElecPeakPrice = *req.ElecPeakPrice
			}
			if req.ElecValleyPrice != nil {
				bill.ElecValleyPrice = *req.ElecValleyPrice
			}
			// 非 TOU 建账路径若也传了总读数，且没传峰/谷：保持新装表总读数语义，
			// 不把总读数拆进峰谷（房东用的是分表双寄存器时应改传峰/谷）。
			syncElecTOUTotals(bill)
		}
		if req.GasNow != nil {
			bill.GasNow = *req.GasNow
		}
		// 按账单金额计费（issue #8）：抄表开票时直接传官方账单金额，>0 即生效。
		// 显式传 0 表示「本期仍按读数算」，与不传等价；负数归零防脏数据。
		if req.BillWaterAmount != nil {
			bill.BillWaterAmount = nonNegative(*req.BillWaterAmount)
		}
		if req.BillElecAmount != nil {
			bill.BillElecAmount = nonNegative(*req.BillElecAmount)
		}
		if req.BillGasAmount != nil {
			bill.BillGasAmount = nonNegative(*req.BillGasAmount)
		}
		// 计费方式可覆盖：传了非法值直接拒绝；改了方式但没给金额（或给 0）时，
		// 按新方式重新取该房生效设置的金额（在租租户 → 全局默认），避免包月房
		// 沿用元/吨单价（或反之）算出离谱水费。
		baseWaterMode := bill.WaterMode
		if strings.TrimSpace(req.WaterMode) != "" {
			mode := parseWaterMode(req.WaterMode)
			if mode == "" {
				response.ErrorBadRequest(c, "水费计费方式无效，应为按吨（meter）或包月（monthly）")
				return
			}
			if mode != "" {
				bill.WaterMode = mode
			}
		}
		switch {
		case req.WaterPrice != nil && *req.WaterPrice > 0:
			bill.WaterPrice = *req.WaterPrice
		case bill.WaterMode != baseWaterMode:
			// 方式变了却没给金额：按新方式取该房生效设置的金额。
			bill.WaterPrice = waterAmountForModeForBill(db, room, bill, bill.WaterMode)
		case req.WaterPrice != nil:
			// 同方式下显式传 0：尊重调用方（账单为快照，允许本期不收水费）。
			bill.WaterPrice = *req.WaterPrice
		}
		if req.ElecPrice != nil {
			bill.ElecPrice = *req.ElecPrice
		}
		if req.GasPrice != nil {
			bill.GasPrice = *req.GasPrice
		}
		// 抄录时可改租金：显式传入即覆盖 newBillFromRoom 按周期预填的值
		// （如半年付预填 单价×6，房东可按实际只收一部分）；不传则保持预填。
		if req.Rent != nil {
			bill.Rent = *req.Rent
		}
		// 备注：自由文本，只 trim 首尾空白；没传或 trim 后为空视作"不写"。
		if req.Remark != nil {
			if remark := strings.TrimSpace(*req.Remark); remark != "" {
				bill.Remark = remark
			}
		}
		applyBillExplicitFees(bill, &req)
		// 包月水费不看抄表，读数倒挂不再拦；按吨仍要求本月不小于上月。
		// TOU 房电表倒挂按峰/谷分路校验（合计列由 sync 维护，可能等于分路之和）。
		if bill.BillWaterAmount <= 0 && bill.WaterNow < bill.WaterLast && normalizeWaterMode(bill.WaterMode) == waterModeMeter {
			response.ErrorBadRequest(c, "本月读数不能小于上月读数")
			return
		}
		if bill.ElecTou && bill.BillElecAmount <= 0 {
			if bill.BillElecAmount <= 0 && (bill.ElecPeakNow < bill.ElecPeakLast || bill.ElecValleyNow < bill.ElecValleyLast) {
				response.ErrorBadRequest(c, "本月电表读数不能小于上月读数")
				return
			}
		} else if bill.BillElecAmount <= 0 && bill.ElecNow < bill.ElecLast {
			response.ErrorBadRequest(c, "本月读数不能小于上月读数")
			return
		}
		if bill.BillGasAmount <= 0 && bill.GasNow < bill.GasLast {
			response.ErrorBadRequest(c, "本月读数不能小于上月读数")
			return
		}
		customs, err := resolveBillCustoms(db, room, bill, &req, nil)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		applyBillManualTotal(bill, &req, false)
		applyDailyProration(db, room, bill, &req)
		if err := validateBillCoverage(db, bill, 0); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		strictCoverage := req.CoverageStart != nil || req.CoverageEnd != nil
		if err := validateBillCreationConflict(db, bill, 0, strictCoverage); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		bill.recalc()
		if bill.TotalAmount < -feeTolerance {
			response.ErrorBadRequest(c, "本期费用合计不能为负数，请调小减项金额")
			return
		}
		explicitStatement := bill.Statement
		err = withImmediateTx(db, func(tx *gorm.DB) error {
			// 事务内复检：两个并发请求可能都在事务外看到“尚无账单”。
			if existing, err := findBillForPeriod(tx, room, req.Period); err != nil {
				return err
			} else if existing != nil {
				return &billConflictError{message: "该房间 " + req.Period + " 账单已存在"}
			}
			// 押金必须在立即事务内最终复检：手动建账的默认值在事务外计算，
			// 陈旧预览或两个不同账期的并发请求都可能再次带上 300。
			if bill.DepositFee > 0 {
				existing, err := roomHasAnyBill(tx, room)
				if err != nil {
					return err
				}
				if existing {
					bill.DepositFee = 0
					bill.DepositItems = nil
					bill.recalc()
				}
			}
			if err := validateBillCreationConflict(tx, bill, 0, strictCoverage); err != nil {
				return err
			}
			if err := ensureCustomMeterAllocations(tx, room, bill.Period); err != nil {
				return err
			}
			if err := tx.Create(bill).Error; err != nil {
				return err
			}
			// 显式空声明表示本单不显示默认声明；BeforeCreate 的默认回填后再覆盖一次。
			if req.Statement != nil {
				if err := tx.Model(bill).UpdateColumn("statement", explicitStatement).Error; err != nil {
					return err
				}
				bill.Statement = explicitStatement
			}
			// 单据号依赖账单 ID，落库后补写。
			bill.ReceiptNo = receiptNo(bill.Period, bill.RoomNo, bill.ID)
			if err := tx.Model(bill).UpdateColumn("receipt_no", bill.ReceiptNo).Error; err != nil {
				return err
			}
			if err := syncBillItems(tx, bill, customs); err != nil {
				return err
			}
			// 当期读数沉淀进抄表台账（该月已有记录时不覆盖）。
			if err := settleMeterRecordTx(tx, bill); err != nil {
				return err
			}
			if req.ReadAt != nil {
				return setMeterRecordReadAtTx(tx, bill, *req.ReadAt)
			}
			return nil
		})
		if err != nil {
			if isBillConflict(err) {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			if isDuplicateBillIndex(err) {
				response.ErrorBadRequest(c, "该房间 "+req.Period+" 账单已存在")
				return
			}
			logger.Error("创建账单事务失败 room=%d period=%s: %v", room.ID, req.Period, err)
			response.ErrorInternal(c, "创建账单失败")
			return
		}
		filterBillTenantContactsForViewer(db, c.GetUint("userID"), bill)
		response.Success(c, bill)
	}
}

// settleMeterRecordTx 与 settleMeterRecord 同口径，但把查询/写入错误交回事务，
// 保证账单主记录、明细与抄表台账要么一起成功、要么一起回滚。
func settleMeterRecordTx(db *gorm.DB, bill *Bill) error {
	var n int64
	q := db.Model(&MeterRecord{}).Where("room_id = ? AND period = ?", bill.RoomID, bill.Period)
	if ledgerColumnReady(db, "meter_records") {
		q = q.Where("org_id = ?", bill.LedgerID)
	}
	if err := q.Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	return db.Create(&MeterRecord{
		UserID: bill.UserID, LedgerID: bill.LedgerID, RoomID: bill.RoomID, Period: bill.Period,
		ReadAt: time.Now().Format("2006-01-02"),
		Water:  bill.WaterNow, Elec: bill.ElecNow, Gas: bill.GasNow,
		BillWaterAmount: bill.BillWaterAmount, BillElecAmount: bill.BillElecAmount, BillGasAmount: bill.BillGasAmount,
		Note: "随账单生成", AutoSettled: true,
	}).Error
}

// syncMeterRecordFromBillTx 与 syncMeterRecordFromBill 同口径，但失败会回滚
// 账单与明细更新，避免出现「账单已改、抄表台账没改」的半提交状态。
func syncMeterRecordFromBillTx(db *gorm.DB, bill *Bill, syncAmounts bool) error {
	var rec MeterRecord
	q := db.Where("room_id = ? AND period = ?", bill.RoomID, bill.Period)
	if ledgerColumnReady(db, "meter_records") {
		q = q.Where("org_id = ?", bill.LedgerID)
	}
	if err := q.First(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return settleMeterRecordTx(db, bill)
		}
		return err
	}
	changed := false
	if rec.Water != bill.WaterNow {
		rec.Water = bill.WaterNow
		changed = true
	}
	if rec.Elec != bill.ElecNow {
		rec.Elec = bill.ElecNow
		changed = true
	}
	if rec.Gas != bill.GasNow {
		rec.Gas = bill.GasNow
		changed = true
	}
	if syncAmounts {
		if rec.BillWaterAmount != bill.BillWaterAmount {
			rec.BillWaterAmount = bill.BillWaterAmount
			changed = true
		}
		if rec.BillElecAmount != bill.BillElecAmount {
			rec.BillElecAmount = bill.BillElecAmount
			changed = true
		}
		if rec.BillGasAmount != bill.BillGasAmount {
			rec.BillGasAmount = bill.BillGasAmount
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return db.Save(&rec).Error
}

// generateBillForRoom 按标准建账链为房间生成一张 period 账期的账单，
// 返回（账单, 是否新建, 错误）。这是「一键生成某月账单」与「登记租户即出
// 首期账单」共用的唯一建账出口（2026-11-18 粉丝反馈：入住登记之后没有
// 待缴费订单；租期到了不抄表也要有单，以免漏掉）。
//
// 口径与手动抄表开票同源（newBillFromRoom → applyCustomFees → recalc，
// 见 bill_preview_test.go 钉死的"预览=保存"原则）：读数衔接、单价快照、
// 周期锚点、首张押金、租户排除项与台账停用项、结转全部走同一条链，
// 任何自动入口都不可能算出第二套金额。
//
//   - 幂等：同房同月已有账单就返回 created=false，调用方可放心重放
//     （定时任务重复触发、用户连点按钮都不会出重复单）；
//   - **不判 onBillSchedule**：该不该在本期出账由调用方按场景决定
//     （一键生成查周期锚点；登记首期账单是明确意愿，恒出）；
//   - 事务安全：db 可传事务句柄，租户与首期账单要么都有、要么都没有。
func generateBillForRoom(db *gorm.DB, room *Room, period string, userID uint) (*Bill, bool, error) {
	var bill *Bill
	var created bool
	err := withImmediateTx(db, func(tx *gorm.DB) error {
		var err error
		bill, created, err = generateBillForRoomTx(tx, room, period, userID)
		return err
	})
	return bill, created, err
}

// generateBillForRoomTx 是立即事务内的建账实现；调用方无论是单房生成还是一键
// 批量生成，都共享同一套查重、覆盖校验与明细写入。
func generateBillForRoomTx(db *gorm.DB, room *Room, period string, userID uint) (*Bill, bool, error) {
	existing, err := findBillForPeriod(db, room, period)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		return nil, false, nil
	}
	bill, err := newBillFromRoomChecked(db, room, period)
	if err != nil {
		return nil, false, err
	}
	bill.UserID = userID          // 录入人戳（定时任务传系统值）
	bill.LedgerID = room.LedgerID // 归属继承房间
	bill.ReceiptSettings = snapshotBillReceiptSettings(db, bill, userID)
	if err := validateBillCreationConflict(db, bill, 0, false); err != nil {
		if isBillConflict(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if err := validateBillCoverage(db, bill, 0); err != nil {
		return nil, false, err
	}
	if err := ensureCustomMeterAllocations(db, room, period); err != nil {
		return nil, false, err
	}
	customs, err := applyCustomFees(db, room, bill)
	if err != nil {
		return nil, false, err
	}
	if bill.SkipCustomFees {
		customs = nil
		bill.ExtraAmount = 0
	}
	bill.recalc()
	if bill.TotalAmount < -feeTolerance {
		return nil, false, newBillWriteError("本期费用合计不能为负数，请调小减项金额")
	}
	if err := db.Create(bill).Error; err != nil {
		// 并发竞态的收口（2026-11-18 测试矩阵设计时发现）：非事务调用方
		// （一键生成）里「查已有 → 插入」两步之间存在窗口，两个并发请求可能
		// 都算出"还没有单"。唯一索引 idx_rental_bill_ledger_period 是最终防线，
		// 撞上是**正常并发结果**（对方已经建了同一张单），按「已存在、本次跳过」
		// 返回，不能把 500 甩给用户——重复点击/定时任务与手点撞上都会走这条路。
		// 只认这张表的唯一冲突；其余错误（约束、磁盘、锁）照原样上抛。
		if isDuplicateBillIndex(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	// 单据号依赖账单 ID，落库后补写（与手动开票同一函数）。
	bill.ReceiptNo = receiptNo(bill.Period, bill.RoomNo, bill.ID)
	if err := db.Model(bill).UpdateColumn("receipt_no", bill.ReceiptNo).Error; err != nil {
		return nil, false, err
	}
	if err := syncBillItems(db, bill, customs); err != nil {
		return nil, false, err
	}
	return bill, true, nil
}

// isDuplicateBillIndex 判断插入失败是否为「同房同台账同账期」唯一索引冲突。
// SQLite 的错误文案形如 UNIQUE constraint failed: bills.org_id, bills.room_id,
// bills.period；限定表名前缀，别把别的表的唯一冲突也吞进"跳过"里。
func isDuplicateBillIndex(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "UNIQUE constraint failed") && strings.Contains(s, "bills.")
}

// firstBillPeriod 登记新租户时的首期账单账期：优先取入住日期所在月
// （YYYY-MM-DD 前 7 位），入住日期没填或格式不对时退回当前月。
// 用入住月而不是"永远当前月"：11 月底登记、12 月初入住的档案，首期账单
// 不该凭空多出 11 月这一张。
func firstBillPeriod(moveInDate string) string {
	if len(moveInDate) >= 7 && isValidPeriod(moveInDate[:7]) {
		return moveInDate[:7]
	}
	return time.Now().Format("2006-01")
}

// handleBillGenerateRooms 按房间批量开票：只对传入的 room_ids 建账，
// 已存在账单的房间跳过，逐间返回结果，供「集中抄表后全选核对开票」使用。
func handleBillGenerateRooms(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Period  string `json:"period" binding:"required"`
			RoomIDs []uint `json:"room_ids" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || len(req.RoomIDs) == 0 {
			response.ErrorBadRequest(c, "请选择账期与房间")
			return
		}
		req.Period = strings.TrimSpace(req.Period)
		if !isValidPeriod(req.Period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		const maxRooms = 500
		if len(req.RoomIDs) > maxRooms {
			response.ErrorBadRequest(c, fmt.Sprintf("单次最多开票 %d 间，请分批操作", maxRooms))
			return
		}
		writeLedger, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		seen := make(map[uint]struct{}, len(req.RoomIDs))
		unique := make([]uint, 0, len(req.RoomIDs))
		for _, id := range req.RoomIDs {
			if id == 0 {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			unique = append(unique, id)
		}
		rooms := make([]Room, 0, len(unique))
		if err := db.Where("org_id = ? AND id IN ?", writeLedger, unique).Order("room_no ASC").Find(&rooms).Error; err != nil {
			response.ErrorInternal(c, "查询房源失败")
			return
		}
		created, skipped, failed := 0, 0, 0
		results := make([]gin.H, 0, len(rooms))
		for i := range rooms {
			room := &rooms[i]
			bill, wasCreated, err := generateBillForRoom(db, room, req.Period, currentUserID(c))
			item := gin.H{"room_id": room.ID, "room_no": room.RoomNo, "period": req.Period}
			if err != nil {
				failed++
				item["result"] = "failed"
				item["message"] = err.Error()
			} else if wasCreated {
				created++
				item["result"] = "created"
				if bill != nil {
					item["bill_id"] = bill.ID
					item["payable"] = bill.Payable
				}
			} else {
				skipped++
				item["result"] = "exists"
				item["message"] = "该账期已有账单"
			}
			results = append(results, item)
		}
		response.Success(c, gin.H{"created": created, "skipped": skipped, "failed": failed, "results": results})
	}
}

// handleBillGenerate 一键生成某月账单：对全部有在租租户且当月尚无账单的
// 房间开票，其余跳过。返回创建/跳过数量供前端提示。
func handleBillGenerate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Period string `json:"period" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请选择账期")
			return
		}
		req.Period = strings.TrimSpace(req.Period)
		if !isValidPeriod(req.Period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}

		// 只为有在租租户的房间开票；空置房间不产生账单。
		// v0.6.0：房间与在租租户都限定在本次写入的台账内——一键生成只影响
		// 一个台账，不能顺手把别台账的账单也生成出来。
		writeLedger, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		rooms := make([]Room, 0)
		if err := db.Where(
			"org_id = ? AND id IN (SELECT room_id FROM tenants WHERE active = ? AND org_id = ?)",
			writeLedger, true, writeLedger).Order("room_no ASC").Find(&rooms).Error; err != nil {
			response.ErrorInternal(c, "查询房源失败")
			return
		}

		// 整批放进**一个事务**（2026-11-18 测试矩阵抓到的真缺陷）：generateBillForRoom
		// 的「查已有 → 插入」两步之间原本存在竞态窗口，双击按钮或定时任务与手点
		// 并发时，两条请求都数出"还没有单"→ 同房同月开出两张重复账单
		// （httptest 3 路并发实测 18 张 = 6 房 × 3）。SQLite 单连接下，事务期间
		// 连接被本事务独占，并发的另一路只能等提交后再数——count→create 原子化，
		// 幂等重新成立。老库还有 (org_id,room_id,period) 唯一索引 + 本函数内的
		// 冲突收口兜第三道（新装库该索引缺建，见 generateBillForRoom 注释，
		// 补索引需先给存量库查重，另单处理）。
		created, skipped := 0, 0
		if err := withImmediateTx(db, func(tx *gorm.DB) error {
			for i := range rooms {
				// 账单每月出一张（onBillSchedule 恒 true）：年付房的每月水电
				// 也要抄，固定费只在锚点月计入，中间月是只含水电等项目的"月账单"。
				// 手动开票不受此限制，保留自由度。
				if !onBillSchedule(tx, &rooms[i], req.Period) {
					skipped++
					continue
				}
				_, ok, err := generateBillForRoom(tx, &rooms[i], req.Period, currentUserID(c))
				if err != nil {
					return err
				}
				if !ok {
					skipped++ // 同房同月已有账单
					continue
				}
				created++
			}
			return nil
		}); err != nil {
			if isTenantBillingConflict(err) || isTenantFeeBusinessError(err) {
				response.ErrorBadRequest(c, err.Error())
			} else {
				response.ErrorInternal(c, "生成账单失败")
			}
			return
		}
		response.Success(c, gin.H{"created": created, "skipped": skipped})
	}
}

// loadBillForImmediateWrite 在立即事务内重读账单，并确认台账没有在请求处理期间变化。
func loadBillForImmediateWrite(db *gorm.DB, c *gin.Context, billID, expectedLedger uint) (*Bill, error) {
	var bill Bill
	if err := db.First(&bill, billID).Error; err != nil {
		return nil, err
	}
	if bill.LedgerID != expectedLedger || !inLedgerScope(c, bill.LedgerID) {
		return nil, gorm.ErrRecordNotFound
	}
	return &bill, nil
}

// ensureBillWritableTx 在写事务内复检自定义订单转移状态。来源单与自定义订单
// 都不能走通用账单写入口，避免并发合并后仍被继续编辑、收款或删除。
func ensureBillWritableTx(db *gorm.DB, bill *Bill, action string) error {
	if target, transferred, err := customOrderTransferTarget(db, bill.ID); err != nil {
		return err
	} else if transferred {
		return newBillWriteError("来源账单已转移到自定义订单 %d，不能%s", target, action)
	}
	if custom, err := isCustomOrderBillID(db, bill.ID); err != nil {
		return err
	} else if custom {
		return newBillWriteError("自定义订单请使用合并欠账专用%s入口", action)
	}
	return nil
}

// handleBillUpdate 编辑账单：读数、单价、各项费用与已收金额可改，
// 费用与合计一律服务端重算，状态联动。所有读取、复检和写入都在立即事务内完成。
func handleBillUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		initial, ok := findUserBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, initial.LedgerID, ModuleBills, PermEdit) {
			return
		}
		// 先做一次快速复检，保证已转移来源单即使请求体不完整也返回明确的业务冲突；
		// 真正的写事务内还会再复检一次，覆盖检查后发生的并发合并。
		if err := ensureBillWritableTx(db, initial, "编辑"); err != nil {
			if isBillWriteError(err) {
				response.ErrorBadRequest(c, err.Error())
			} else {
				response.ErrorInternal(c, "查询账单转移状态失败")
			}
			return
		}
		var req billRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "参数错误")
			return
		}
		if !isValidPeriod(req.Period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		if req.PaidAmount != nil && *req.PaidAmount < 0 {
			response.ErrorBadRequest(c, "已收金额不能为负数")
			return
		}
		if err := validateBillRequestAmounts(&req); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if req.ReadAt != nil {
			if v, ok := normalizeReadAt(c, req.ReadAt); ok {
				req.ReadAt = &v
			} else {
				return
			}
		}

		var bill *Bill
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			fresh, err := loadBillForImmediateWrite(tx, c, initial.ID, initial.LedgerID)
			if err != nil {
				return err
			}
			if err := ensureBillWritableTx(tx, fresh, "编辑"); err != nil {
				return err
			}
			var room Room
			rq := tx.Where("id = ?", fresh.RoomID)
			if ledgerColumnReady(tx, "rooms") {
				rq = rq.Where("org_id = ?", fresh.LedgerID)
			}
			if err := rq.First(&room).Error; err != nil {
				return err
			}
			if err := applyBillUpdateTx(tx, c, fresh, &room, &req); err != nil {
				return err
			}
			bill = fresh
			return nil
		})
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "账单或房源不存在")
				return
			}
			if isBillWriteError(err) || isBillConflict(err) {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			logger.Error("保存账单事务失败 bill=%d room=%d period=%s: %v", initial.ID, initial.RoomID, initial.Period, err)
			response.ErrorInternal(c, "保存账单失败")
			return
		}
		filterBillTenantContactsForViewer(db, c.GetUint("userID"), bill)
		response.Success(c, bill)
	}
}

// applyBillUpdateTx 执行通用账单编辑。显式修改 paid_amount 时，要么与已有收款
// 流水合计一致，要么在无流水的老账单上补记一条调整流水；不允许静默不一致。
func applyBillUpdateTx(tx *gorm.DB, c *gin.Context, bill *Bill, room *Room, req *billRequest) error {
	wasManual := normalizeCalculationMode(bill.CalculationMode) == calculationModeManual
	previousPaid := bill.PaidAmount
	coverageChanged, modeChanged, err := applyBillCoverageRequest(tx, room, bill, req, bill.ID)
	if err != nil {
		return newBillWriteError("%v", err)
	}

	// 部分更新：只覆盖客户端显式传入的字段，未传的一律保留原值。
	applyBillExplicitFees(bill, req)
	setIf(&bill.WaterLast, req.WaterLast)
	setIf(&bill.WaterNow, req.WaterNow)
	setIf(&bill.ElecLast, req.ElecLast)
	setIf(&bill.ElecNow, req.ElecNow)
	if req.ElecTou != nil {
		bill.ElecTou = *req.ElecTou
	}
	setIf(&bill.ElecPeakLast, req.ElecPeakLast)
	setIf(&bill.ElecPeakNow, req.ElecPeakNow)
	setIf(&bill.ElecValleyLast, req.ElecValleyLast)
	setIf(&bill.ElecValleyNow, req.ElecValleyNow)
	setIf(&bill.ElecPeakPrice, req.ElecPeakPrice)
	setIf(&bill.ElecValleyPrice, req.ElecValleyPrice)
	setIf(&bill.GasLast, req.GasLast)
	setIf(&bill.GasNow, req.GasNow)
	setIf(&bill.WaterPrice, req.WaterPrice)
	setIf(&bill.ElecPrice, req.ElecPrice)
	setIf(&bill.GasPrice, req.GasPrice)
	if req.BillWaterAmount != nil {
		bill.BillWaterAmount = nonNegative(*req.BillWaterAmount)
	}
	if req.BillElecAmount != nil {
		bill.BillElecAmount = nonNegative(*req.BillElecAmount)
	}
	if req.BillGasAmount != nil {
		bill.BillGasAmount = nonNegative(*req.BillGasAmount)
	}
	if req.Remark != nil {
		bill.Remark = *req.Remark
	}

	// water_mode 未传则保持账单原有计费方式；传了非法值直接拒绝。
	if v := strings.TrimSpace(req.WaterMode); v != "" {
		mode := parseWaterMode(v)
		if mode == "" {
			return newBillWriteError("水费计费方式无效，应为按吨（meter）或包月（monthly）")
		}
		if mode != normalizeWaterMode(bill.WaterMode) && (req.WaterPrice == nil || *req.WaterPrice <= 0) {
			bill.WaterPrice = waterAmountForModeForBill(tx, room, bill, mode)
		}
		bill.WaterMode = mode
	}

	if req.PaidAmount != nil {
		bill.PaidAmount = round2(*req.PaidAmount)
		if bill.PaidAmount > feeTolerance {
			if bill.PaidAt == nil {
				now := time.Now()
				bill.PaidAt = &now
			}
		} else {
			bill.PaidAt = nil
		}
	}
	if bill.ElecTou {
		syncElecTOUTotals(bill)
		if bill.BillElecAmount <= 0 && (bill.ElecPeakNow < bill.ElecPeakLast || bill.ElecValleyNow < bill.ElecValleyLast) {
			return newBillWriteError("本月电表读数不能小于上月读数")
		}
	} else if bill.BillElecAmount <= 0 && bill.ElecNow < bill.ElecLast {
		return newBillWriteError("本月读数不能小于上月读数")
	}

	var customs []BillItem
	replaceCustoms := false
	previousExtra := bill.ExtraAmount
	if req.ExtraItems != nil {
		existingCustoms, err := existingCustomBillItems(tx, bill)
		if err != nil {
			return err
		}
		customs, err = resolveBillCustoms(tx, room, bill, req, existingCustoms)
		if err != nil {
			return newBillWriteError("%v", err)
		}
		replaceCustoms = true
	}
	applyBillManualTotal(bill, req, wasManual)
	if err := syncBillManualTotalForCustomChange(bill, req, wasManual, previousExtra); err != nil {
		return newBillWriteError("%v", err)
	}
	if coverageChanged || modeChanged {
		applyDailyProration(tx, room, bill, req)
	}
	if err := validateBillCoverage(tx, bill, bill.ID); err != nil {
		return newBillWriteError("%v", err)
	}
	if coverageChanged && (req.CoverageStart != nil || req.CoverageEnd != nil) {
		if err := validateBillCreationConflict(tx, bill, bill.ID, true); err != nil {
			if isBillConflict(err) {
				return err
			}
			return newBillWriteError("%v", err)
		}
	}
	bill.recalc()
	if bill.TotalAmount < -feeTolerance {
		return newBillWriteError("本期费用合计不能为负数，请调小减项金额")
	}
	if err := tx.Save(bill).Error; err != nil {
		return err
	}
	var syncErr error
	if replaceCustoms {
		syncErr = syncBillItems(tx, bill, customs)
	} else {
		syncErr = syncBillItemsOnUpdate(tx, bill)
	}
	if syncErr != nil {
		return syncErr
	}
	paidDelta := bill.PaidAmount - previousPaid
	if req.PaidAmount != nil && (paidDelta > feeTolerance || paidDelta < -feeTolerance) {
		if err := syncBillPaidAmountTx(tx, bill, bill.PaidAmount, currentUserID(c), "编辑账单已收金额调整"); err != nil {
			return err
		}
	}
	if err := syncMeterRecordFromBillTx(tx, bill, req.BillWaterAmount != nil || req.BillElecAmount != nil || req.BillGasAmount != nil); err != nil {
		return err
	}
	if req.ReadAt != nil {
		return setMeterRecordReadAtTx(tx, bill, *req.ReadAt)
	}
	return nil
}

// setMeterRecordReadAtTx 把抄表开票弹窗选择/填写的抄表时间写回当期抄表台账。
// 抄表时间只是台账凭证，不参与计费；台账记录由 settleMeterRecordTx /
// syncMeterRecordFromBillTx 保证已存在。
func setMeterRecordReadAtTx(tx *gorm.DB, bill *Bill, readAt string) error {
	q := tx.Model(&MeterRecord{}).Where("room_id = ? AND period = ?", bill.RoomID, bill.Period)
	if ledgerColumnReady(tx, "meter_records") {
		q = q.Where("org_id = ?", bill.LedgerID)
	}
	return q.Update("read_at", readAt).Error
}

// syncBillItemsOnUpdate 编辑保存后重建明细：内置六项按新值重生成，
// 未显式替换自定义项目时保留原明细快照。
func syncBillItemsOnUpdate(db *gorm.DB, bill *Bill) error {
	// 保留所有「非内置」明细：自定义收费项目与自定义表都可能是任意 fee_key，
	// 不能再只用 custom_% 前缀过滤，否则 shared_water 之类自定义表明细会在
	// 编辑账单后丢失，而 ExtraAmount 仍在，导致账面金额与明细对不上。
	customs, err := existingCustomBillItems(db, bill)
	if err != nil {
		return err
	}
	return syncBillItems(db, bill, customs)
}

// billPayRequest 是收款入参；金额与项目分摊必须在立即事务内基于最新账单复检。
type billPayRequest struct {
	RequestID string       `json:"request_id"`
	Amount    float64      `json:"amount" binding:"required"`
	Note      string       `json:"note"`
	Items     []payItemReq `json:"items"`
	// ActualAmount 实际到手金额（选填）：微信抹零、少收打条等情况由房东如实填；
	// 不填即等同 Amount。只参与「按实收」统计，不改账单核销金额。
	ActualAmount *float64 `json:"actual_amount"`
	// PayMethod 收款方式（选填，白名单见 paymentMethods）。
	PayMethod string `json:"pay_method"`
	// VoucherIDs 收款弹窗先上传好的转账截图 id，登记成功后在同一事务绑定本条流水。
	VoucherIDs []uint `json:"voucher_ids"`
	// PaidAt 收款时间（选填）：不填 = 当前时间。租户实际转账时间可能早于点收款的时间。
	PaidAt *string `json:"paid_at"`
	// Payee 收款人（选填）：不填 = 当前登记用户的显示名。
	Payee string `json:"payee"`
}

// paymentExtras 归一化并校验收款登记的三个附加字段（实收 / 方式）。
// 返回的 actual 已按 round2 处理，method 是白名单里的 key。
func paymentExtras(amount float64, actual *float64, method string) (float64, string, error) {
	// 没传实收就是「未填」，必须存 0：存成等于入账会让列表凭空多出一枚「抹零 0.00」徽章，
	// 也让「登记时到底填没填」这个事实在库里丢失。
	out := 0.0
	if actual != nil {
		v := round2(*actual)
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, "", newBillWriteError("实收金额不能为负数")
		}
		if v > amount+feeTolerance {
			return 0, "", newBillWriteError("实收金额不能大于入账金额；租客多给的零头请直接记进收款金额，由结转处理")
		}
		// 与入账一致时按「未单独填写」存 0：既省展示歧义，也让口径切换前后数字连续。
		if v >= round2(amount)-feeTolerance {
			v = 0
		}
		out = v
	}
	key, msg := normalizePaymentMethod(method)
	if msg != "" {
		return 0, "", newBillWriteError("%s", msg)
	}
	return out, key, nil
}

// parsePaymentPaidAt 解析收款时间。前端 datetime-local 传 `YYYY-MM-DDTHH:mm`（无时区），
// 按服务器本地时间理解——与老数据 paid_at 的「本地墙钟」口径一致；也接受带时区的 RFC3339。
func parsePaymentPaidAt(raw string) (time.Time, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t, true
		}
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// normalizePaymentPayee 校验并归一收款人姓名。空串由调用方回落到登记用户。
func normalizePaymentPayee(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if len([]rune(name)) > 60 {
		return "", newBillWriteError("收款人不能超过 60 个字")
	}
	return name, nil
}

// paymentPayeeDefault 未填收款人时取「当前登记用户」的显示名（没有显示名回退用户名）。
func paymentPayeeDefault(db *gorm.DB, userID uint) string {
	if userID == 0 {
		return ""
	}
	var u database.User
	if err := db.Select("id", "username", "display_name").First(&u, userID).Error; err != nil {
		return ""
	}
	if name := strings.TrimSpace(u.DisplayName); name != "" {
		return name
	}
	return strings.TrimSpace(u.Username)
}

type billPayAuditDetail struct {
	RequestID string  `json:"request_id"`
	Result    string  `json:"result"`
	Message   string  `json:"message,omitempty"`
	BillID    uint    `json:"bill_id,omitempty"`
	RoomID    uint    `json:"room_id,omitempty"`
	Period    string  `json:"period,omitempty"`
	Amount    float64 `json:"amount,omitempty"`
	Note      string  `json:"note,omitempty"`
	Replayed  bool    `json:"replayed,omitempty"`
}

// handleBillPay 登记一笔收款：写入收款流水（可按项目分摊），累加已收金额并联动状态。
// items 传了时按项目校验分摊（累计不超过该项目应付），没传视为整体收款不分摊。
func handleBillPay(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		initial, ok := findUserBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, initial.LedgerID, ModuleBills, PermEdit) {
			return
		}
		var req billPayRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			auditBillPayAction(db, c, initial.ID, billPayAuditDetail{
				Result: "rejected", Message: "收款金额必须大于 0", BillID: initial.ID,
				RoomID: initial.RoomID, Period: initial.Period,
			})
			response.ErrorBadRequest(c, "收款金额必须大于 0")
			return
		}
		req.Note = strings.TrimSpace(req.Note)
		req.RequestID = normalizeBillPaymentRequestID(req.RequestID)
		if req.RequestID == "" && c.Request != nil {
			req.RequestID = normalizeBillPaymentRequestID(c.Request.Header.Get("X-Request-ID"))
		}
		idempotencyKey := req.RequestID
		if idempotencyKey != "" {
			c.Set("request_id", idempotencyKey)
		} else {
			// 无幂等键时仍生成审计号，但不对请求做重放保护。
			billPayRequestID(c)
		}
		if req.Amount <= 0 || math.IsNaN(req.Amount) || math.IsInf(req.Amount, 0) {
			auditBillPayAction(db, c, initial.ID, billPayAuditDetail{
				Result: "rejected", Message: "收款金额必须大于 0", BillID: initial.ID,
				RoomID: initial.RoomID, Period: initial.Period, Amount: req.Amount, Note: req.Note,
			})
			response.ErrorBadRequest(c, "收款金额必须大于 0")
			return
		}

		var payloadHash string
		var err error
		if idempotencyKey != "" {
			payloadHash, err = billPaymentPayloadHash(&req)
			if err != nil {
				requestID := billPayRequestID(c)
				logger.Error("rental: 普通账单收款请求指纹失败 request_id=%s bill=%d: %v", requestID, initial.ID, err)
				auditBillPayAction(db, c, initial.ID, billPayAuditDetail{
					Result: "failed", Message: err.Error(), BillID: initial.ID,
					RoomID: initial.RoomID, Period: initial.Period, Amount: req.Amount, Note: req.Note,
				})
				response.ErrorInternal(c, "登记收款失败")
				return
			}
		}

		userID := currentUserID(c)
		var bill *Bill
		replayed := false
		err = withImmediateTx(db, func(tx *gorm.DB) error {
			fresh, err := loadBillForImmediateWrite(tx, c, initial.ID, initial.LedgerID)
			if err != nil {
				return err
			}
			if err := ensureBillWritableTx(tx, fresh, "收款"); err != nil {
				return err
			}
			if idempotencyKey != "" {
				var prior BillPaymentRequest
				err := tx.Where("user_id = ? AND org_id = ? AND bill_id = ? AND request_id = ?",
					userID, fresh.LedgerID, fresh.ID, idempotencyKey).First(&prior).Error
				if err == nil {
					if prior.PayloadHash != payloadHash {
						return newBillWriteError("同一 request_id 已用于不同的收款请求")
					}
					bill = fresh
					replayed = true
					return nil
				}
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}
			if err := applyBillPaymentTx(tx, c, fresh, &req); err != nil {
				return err
			}
			if idempotencyKey != "" {
				record := BillPaymentRequest{
					UserID: userID, LedgerID: fresh.LedgerID, BillID: fresh.ID,
					RequestID: idempotencyKey, PayloadHash: payloadHash,
				}
				if err := tx.Create(&record).Error; err != nil {
					return err
				}
			}
			bill = fresh
			return nil
		})
		if err != nil {
			detail := billPayAuditDetail{
				Result: "failed", Message: err.Error(), BillID: initial.ID,
				RoomID: initial.RoomID, Period: initial.Period, Amount: req.Amount, Note: req.Note,
			}
			if errors.Is(err, gorm.ErrRecordNotFound) {
				detail.Result = "rejected"
				auditBillPayAction(db, c, initial.ID, detail)
				response.ErrorNotFound(c, "账单或房源不存在")
				return
			}
			if isBillWriteError(err) {
				detail.Result = "rejected"
				auditBillPayAction(db, c, initial.ID, detail)
				response.ErrorBadRequest(c, err.Error())
				return
			}
			requestID := billPayRequestID(c)
			logger.Error("登记收款事务失败 request_id=%s bill=%d room=%d period=%s: %v", requestID, initial.ID, initial.RoomID, initial.Period, err)
			auditBillPayAction(db, c, initial.ID, detail)
			response.ErrorInternal(c, "登记收款失败")
			return
		}
		filterBillTenantContactsForViewer(db, c.GetUint("userID"), bill)
		auditBillPayAction(db, c, bill.ID, billPayAuditDetail{
			Result: "success", BillID: bill.ID, RoomID: bill.RoomID, Period: bill.Period,
			Amount: req.Amount, Note: req.Note, Replayed: replayed,
		})
		response.Success(c, bill)
	}
}

func billPaymentPayloadHash(req *billPayRequest) (string, error) {
	fingerprint := *req
	// request_id 是幂等键本身，不参与请求体指纹；body 与 X-Request-ID
	// 两种入口只要收款内容一致，就应命中同一次重放。
	fingerprint.RequestID = ""
	raw, err := json.Marshal(fingerprint)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func billPayRequestID(c *gin.Context) string {
	if id := normalizeBillPaymentRequestID(c.GetString("request_id")); id != "" {
		return id
	}
	if c.Request != nil {
		if id := normalizeBillPaymentRequestID(c.Request.Header.Get("X-Request-ID")); id != "" {
			c.Set("request_id", id)
			return id
		}
	}
	id := normalizeBillPaymentRequestID(fmt.Sprintf("bill-pay-%d", time.Now().UnixNano()))
	c.Set("request_id", id)
	return id
}

func normalizeBillPaymentRequestID(id string) string {
	id = strings.TrimSpace(id)
	runes := []rune(id)
	if len(runes) > 128 {
		id = string(runes[:128])
	}
	return id
}

func auditBillPayAction(db *gorm.DB, c *gin.Context, billID uint, detail billPayAuditDetail) {
	detail.RequestID = billPayRequestID(c)
	raw, err := json.Marshal(detail)
	if err != nil {
		logger.Error("rental: 序列化普通账单收款审计详情失败 bill=%d: %v", billID, err)
		raw = []byte(`{"result":"failed","message":"audit detail encode failed"}`)
	}
	audit.Log(db, c, billPayAuditAction, "bill", billID, string(raw))
}

// applyBillPaymentTx 在立即事务内重读账单后完成分摊校验、原子累加、流水写入和
// 结转传播。任何一步失败都会回滚本次收款，避免“钱只加一次”或“收款成功但结转没更新”。
func applyBillPaymentTx(tx *gorm.DB, c *gin.Context, bill *Bill, req *billPayRequest) error {
	roundingMode := normalizePaymentRounding(ledgerConfigString(tx, paymentRoundingConfigKey, bill.LedgerID, paymentRoundingOff))
	payAmount := roundPaymentAmount(req.Amount, roundingMode)
	if payAmount <= 0 {
		return newBillWriteError("抹零后收款金额必须大于 0")
	}

	// 项目分摊：明细行应付 - 已收 = 该项目还差多少；本次每项不得超过。
	shares := make([]PaymentItem, 0, len(req.Items))
	var shareSum float64
	if len(req.Items) > 0 {
		charges, paids, err := billItemChargesAndPaids(tx, c, bill)
		if err != nil {
			return err
		}
		// 上期结转不是 bill_items 行，但「欠缴额」含它：按项目收款时把它当
		// 一条虚拟明细（正=上期少交，负=上期多交抵扣），本次收款合计才对得上。
		if math.Abs(bill.CarryIn) > feeTolerance {
			charges[carryInPaymentKey] = bill.CarryIn
		}
		for _, it := range req.Items {
			charge, okCharge := charges[it.Key]
			if !okCharge || math.Abs(charge) <= feeTolerance {
				return newBillWriteError("收款项目无效或该项本期不收费")
			}
			share := round2(it.Amount)
			if math.Abs(share) <= feeTolerance {
				continue
			}
			if charge < -feeTolerance {
				// 负数明细是「本单自定义减项」（如协议减免）：收款时分摊必须是负数，
				// 才能和正项一起凑成「勾选合计 = 本次收款合计」。没有这条，
				// 勾选减免项后会被当成非法项，收款永远过不了（2026-12-20 粉丝截图）。
				if share > 0 {
					return newBillWriteError("「%s」是减项，只能按负数金额分摊", it.Name)
				}
				if share+paids[it.Key] < charge-feeTolerance {
					return newBillWriteError("「%s」本次减免超过该项目剩余金额", it.Name)
				}
				paids[it.Key] = round2(paids[it.Key] + share)
				shareSum = round2(shareSum + share)
				shares = append(shares, PaymentItem{Key: it.Key, Name: it.Name, Amount: share})
				continue
			}
			if share <= 0 {
				continue
			}
			// 同一项目可能被拆成多行传入；必须把本次请求内的已分摊金额
			// 也累计进去，否则每行都单独未超欠款，合计却能超过项目应付。
			if share+paids[it.Key] > charge+feeTolerance {
				return newBillWriteError("「%s」本次收款超过该项目欠缴金额", it.Name)
			}
			paids[it.Key] = round2(paids[it.Key] + share)
			shareSum = round2(shareSum + share)
			shares = append(shares, PaymentItem{Key: it.Key, Name: it.Name, Amount: share})
		}
		if shareSum > req.Amount+feeTolerance {
			return newBillWriteError("分摊合计与收款金额不一致")
		}
	}
	if name, delta := paymentRoundingAdjustment(req.Amount, payAmount, roundingMode); name != "" {
		shares = append(shares, PaymentItem{Key: "__rounding__", Name: name, Amount: delta})
	}

	// 允许正常多交顺延，只挡明显误输入。
	const maxSinglePayment = 100000000 // 1 亿元
	if round2(bill.PaidAmount+payAmount) > maxSinglePayment {
		return newBillWriteError("收款金额过大，请核对后重试")
	}

	// 实收与收款方式先校验：不合法要在校验阶段就回绝，不能改到一半失败。
	actualAmount, payMethod, extraErr := paymentExtras(payAmount, req.ActualAmount, req.PayMethod)
	if extraErr != nil {
		return extraErr
	}
	// 收款时间（2026-12-22 粉丝建议）：默认当前时间；可回填租户实际转账时间。
	paidAt := time.Now()
	if req.PaidAt != nil && strings.TrimSpace(*req.PaidAt) != "" {
		t, ok := parsePaymentPaidAt(*req.PaidAt)
		if !ok {
			return newBillWriteError("收款时间格式不正确")
		}
		if t.After(time.Now().Add(5 * time.Minute)) {
			return newBillWriteError("收款时间不能晚于当前时间")
		}
		paidAt = t
	}
	// 收款人同样默认登记用户（显示名），并记成文本快照。
	payee, payeeErr := normalizePaymentPayee(req.Payee)
	if payeeErr != nil {
		return payeeErr
	}
	if payee == "" {
		payee = paymentPayeeDefault(tx, currentUserID(c))
	}
	bill.PaidAmount = round2(bill.PaidAmount + payAmount)
	bill.PaidAt = &paidAt
	// 收款只改变“已收/应缴/状态”，绝不重算费用快照。
	bill.syncPayable()
	bill.Status = billStatus(bill.Payable, bill.PaidAmount)
	if err := tx.Save(bill).Error; err != nil {
		return err
	}
	payment := Payment{
		UserID: currentUserID(c), BillID: bill.ID,
		LedgerID: bill.LedgerID,
		PaidAt:   paidAt, Amount: round2(payAmount),
		ActualAmount: actualAmount, PayMethod: payMethod,
		Payee: payee,
		Items: paymentItemsJSON(shares), Note: strings.TrimSpace(req.Note),
	}
	if err := tx.Create(&payment).Error; err != nil {
		return err
	}
	// 凭证与流水同事务绑定：任一环节失败整笔收款回滚，不留孤儿凭证。
	if err := bindPaymentVouchersTx(tx, c, bill, &payment, req.VoucherIDs); err != nil {
		return err
	}

	// 结转传播与收款同事务：失败即回滚流水和已收金额，不能留下半更新状态。
	var room Room
	if err := tx.Where("id = ? AND org_id = ?", bill.RoomID, bill.LedgerID).First(&room).Error; err != nil {
		return err
	}
	if _, err := recalcCarryoverFrom(tx, &room, bill.Period); err != nil {
		return err
	}
	return tx.First(bill, bill.ID).Error
}

// payItemReq 收款分摊入参行。
type payItemReq struct {
	Key    string  `json:"key" binding:"required"`
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
}

// billItemChargesAndPaids 汇总账单各项目应付与已收（已收从收款流水分摊累计）。
func billItemChargesAndPaids(db *gorm.DB, c *gin.Context, bill *Bill) (map[string]float64, map[string]float64, error) {
	charges := map[string]float64{}
	paids := map[string]float64{}
	items := make([]BillItem, 0)
	iq, _ := scopeLedger(db.Where("bill_id = ?", bill.ID), c)
	if err := iq.Find(&items).Error; err != nil {
		return nil, nil, err
	}
	for _, it := range items {
		charges[it.FeeKey] = round2(charges[it.FeeKey] + it.Amount)
	}
	payments := make([]Payment, 0)
	pq, _ := scopeLedger(db.Where("bill_id = ?", bill.ID), c)
	pq = pq.Where("reversed_at IS NULL")
	if err := pq.Order("paid_at ASC, id ASC").Find(&payments).Error; err != nil {
		return nil, nil, err
	}
	for _, p := range payments {
		for _, share := range paymentItems(p.Items) {
			paids[share.Key] = round2(paids[share.Key] + share.Amount)
		}
	}
	return charges, paids, nil
}

func handleBillDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		initial, ok := findUserBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, initial.LedgerID, ModuleBills, PermFull) {
			return
		}
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			return deleteBillInTx(tx, c, initial)
		})
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "账单不存在")
				return
			}
			if isBillWriteError(err) {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			logger.Error("删除账单事务失败 bill=%d room=%d period=%s: %v", initial.ID, initial.RoomID, initial.Period, err)
			response.ErrorInternal(c, "删除账单失败")
			return
		}
		response.Success(c, nil)
	}
}

// deleteBillInTx 删除普通账单（单条与批量共用）：先复核自定义订单/转移状态，
// 再复检收款流水与已收金额，最后级联清理明细与流水。
func deleteBillInTx(tx *gorm.DB, c *gin.Context, initial *Bill) error {
	bill, err := loadBillForImmediateWrite(tx, c, initial.ID, initial.LedgerID)
	if err != nil {
		return err
	}
	if err := ensureBillWritableTx(tx, bill, "删除"); err != nil {
		return err
	}
	// 收款流水与已收金额都是资金事实；删除前必须在立即事务内复检，
	// 避免并发收款后仍把账单和流水一起级联删除。
	_, paymentCount, err := billPaymentTotal(tx, bill.ID, bill.LedgerID)
	if err != nil {
		return err
	}
	if paymentCount > 0 || bill.PaidAmount > feeTolerance {
		return newBillWriteError("已有收款记录或已收金额的账单不能删除")
	}
	result := tx.Delete(bill)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	// 明细与流水按账单 ID 级联清理，同时限定台账，避免误删跨台账孤儿行。
	iq, _ := scopeLedger(tx.Where("bill_id = ?", bill.ID), c)
	if err := iq.Delete(&BillItem{}).Error; err != nil {
		return err
	}
	pq, _ := scopeLedger(tx.Where("bill_id = ?", bill.ID), c)
	if err := pq.Delete(&Payment{}).Error; err != nil {
		return err
	}
	return cleanupCustomMeterAllocationsWithoutBills(tx, bill.LedgerID, bill.Period)
}

// deleteBillOrCustomOrderInTx 批量删除账单时使用：自定义订单走合并欠账专用删除
// 逻辑（无有效收款才可删、删后来源单恢复并重算结转），普通账单走 deleteBillInTx。
func deleteBillOrCustomOrderInTx(tx *gorm.DB, c *gin.Context, initial *Bill) error {
	bill, err := loadBillForImmediateWrite(tx, c, initial.ID, initial.LedgerID)
	if err != nil {
		return err
	}
	custom, err := isCustomOrderBillID(tx, bill.ID)
	if err != nil {
		return err
	}
	if custom || strings.HasPrefix(bill.Remark, customOrderRemarkPrefix) {
		return deleteCustomOrderInTx(tx, bill)
	}
	return deleteBillInTx(tx, c, initial)
}

// deleteCustomOrderInTx 删除合并欠账/自定义订单（与 handleCustomOrderDelete 同一套
// 校验），供批量删除复用。
func deleteCustomOrderInTx(tx *gorm.DB, current *Bill) error {
	if target, transferred, err := customOrderTransferTarget(tx, current.ID); err != nil {
		return err
	} else if transferred {
		return customOrderBadRequest(fmt.Sprintf("自定义订单已转移到 %d，不能删除", target))
	}
	var links []CustomOrderSource
	if err := tx.Where("custom_order_bill_id = ? AND org_id = ?", current.ID, current.LedgerID).
		Order("source_bill_id ASC").Find(&links).Error; err != nil {
		return err
	}
	var paymentCount int64
	if err := tx.Model(&Payment{}).Where("bill_id = ? AND org_id = ? AND reversed_at IS NULL", current.ID, current.LedgerID).
		Count(&paymentCount).Error; err != nil {
		return err
	}
	if paymentCount > 0 || current.PaidAmount > feeTolerance {
		return customOrderBadRequest("已有收款记录的自定义订单不能删除")
	}
	if err := tx.Where("custom_order_bill_id = ? AND org_id = ?", current.ID, current.LedgerID).
		Delete(&CustomOrderSource{}).Error; err != nil {
		return err
	}
	if err := tx.Where("bill_id = ? AND org_id = ?", current.ID, current.LedgerID).
		Delete(&BillItem{}).Error; err != nil {
		return err
	}
	if err := tx.Where("bill_id = ? AND org_id = ?", current.ID, current.LedgerID).
		Delete(&Payment{}).Error; err != nil {
		return err
	}
	result := tx.Where("id = ? AND org_id = ? AND paid_amount <= ?", current.ID, current.LedgerID, feeTolerance).
		Delete(&Bill{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return customOrderBadRequest("已有收款记录的自定义订单不能删除")
	}
	// 删除后来源单恢复活跃，从最早来源账期重建结转，恢复被合并打断的链。
	sourceIDs := customOrderSourceIDs(links)
	if len(sourceIDs) > 0 {
		var earliestSourcePeriod string
		if err := tx.Model(&Bill{}).Where("id IN ?", sourceIDs).
			Order("period ASC").Limit(1).Pluck("period", &earliestSourcePeriod).Error; err != nil {
			return err
		}
		if earliestSourcePeriod != "" {
			roomForCarryover := Room{ID: current.RoomID, LedgerID: current.LedgerID}
			if _, err := recalcCarryoverFrom(tx, &roomForCarryover, earliestSourcePeriod); err != nil {
				return err
			}
		}
	}
	return nil
}

// handleBillBatchDelete 批量删除账单：逐张按单条删除的保护条件处理，
// 已收款、来源已转移、自定义订单有收款等情况写进失败明细并跳过。
func handleBillBatchDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ids, ok := bindBatchIDs(c, "请选择要删除的账单")
		if !ok {
			return
		}
		var bills []Bill
		query, empty := scopeLedger(db.Where("id IN ?", ids), c)
		if !empty {
			if err := query.Find(&bills).Error; err != nil {
				response.ErrorInternal(c, "查询账单失败")
				return
			}
		}
		byID := make(map[uint]Bill, len(bills))
		for _, b := range bills {
			byID[b.ID] = b
		}
		permReason := make(map[uint]string, len(bills))
		for _, b := range bills {
			permReason[b.ID] = batchLedgerPermReason(db, c, b.LedgerID, ModuleBills, PermFull)
		}
		res := newBatchResult(len(ids))
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			for _, id := range ids {
				bill, exists := byID[id]
				if !exists {
					res.addFailure(id, "", "账单不存在或无权操作")
					continue
				}
				name := strings.TrimSpace(fmt.Sprintf("%s %s", bill.RoomNo, bill.Period))
				if name == "" {
					name = batchDisplayName("", bill.ID)
				}
				if reason := permReason[id]; reason != "" {
					res.addFailure(id, name, reason)
					continue
				}
				if err := deleteBillOrCustomOrderInTx(tx, c, &bill); err != nil {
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
			logger.Error("批量删除账单失败: %v", err)
			response.ErrorInternal(c, "批量删除账单失败")
			return
		}
		audit.Log(db, c, "rental_bill_batch_delete", "bill", 0,
			fmt.Sprintf("批量删除账单：共 %d 张，成功 %d 张，未删除 %d 张；请求 ID：%v", res.Total, res.Success, len(res.Failed), ids))
		response.Success(c, res)
	}
}

func loadRoom(db *gorm.DB, c *gin.Context, roomID uint) (*Room, bool) {
	var room Room
	// 数据共享后按 ID 直取，不再限定录入人；但必须校验台账归属，
	// 否则用构造出来的 room_id 就能往别的台账的房源上写子记录。
	if err := db.First(&room, roomID).Error; err != nil {
		response.ErrorNotFound(c, "房源不存在")
		return nil, false
	}
	if !inLedgerScope(c, room.LedgerID) {
		response.ErrorNotFound(c, "房源不存在")
		return nil, false
	}
	return &room, true
}

func findUserBill(db *gorm.DB, c *gin.Context) (*Bill, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.ErrorBadRequest(c, "无效的账单 ID")
		return nil, false
	}
	var bill Bill
	// 数据共享后按 ID 直取，不再限定录入人；但必须校验台账归属，
	// 否则换个 ID 就能读到/改到别台账的账单。
	if err := db.First(&bill, id).Error; err != nil {
		response.ErrorNotFound(c, "账单不存在")
		return nil, false
	}
	if !inLedgerScope(c, bill.LedgerID) {
		response.ErrorNotFound(c, "账单不存在")
		return nil, false
	}
	return &bill, true
}

// isValidPeriod 校验 YYYY-MM 格式。
func isValidPeriod(p string) bool {
	if len(p) != 7 || p[4] != '-' {
		return false
	}
	_, err := time.ParseInLocation("2006-01", p, time.Local)
	return err == nil
}
