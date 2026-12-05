// bills.go — 月度账单：开票预填、一键生成、编辑重算、收款与单据数据。
package rental

import (
	"strconv"
	"strings"
	"time"

	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/sysconfig"
	"smallgo/server/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func setupBillRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 读（列表/详情/单据）用并集口径；写（开票/生成/编辑/收款/删除）用单台账
	// 口径——开票与收款必须落在本次请求指定的台账里并达到档位（详见 rooms.go）。
	view := requireModule(db, ModuleBills, PermView)
	edit := requireLedgerModule(db, ModuleBills, PermEdit)
	full := requireLedgerModule(db, ModuleBills, PermFull)
	api.GET("/rental/bills", view, handleBillList(db))
	api.GET("/rental/bills/periods", view, handleBillPeriods(db))
	api.GET("/rental/bills/receipts", view, handleBillReceipts(db))
	// 开票预览：抄表开票弹窗在保存前就能看到自定义收费项目、押金与上期结转，
	// 计算链与服务端建账完全一致（不写库），避免预览合计与落库账单对不上。
	api.GET("/rental/bills/preview", view, handleBillPreview(db))
	api.GET("/rental/bills/:id", view, handleBillDetail(db))
	api.POST("/rental/bills", edit, handleBillCreate(db))
	api.POST("/rental/bills/generate", edit, handleBillGenerate(db))
	api.PUT("/rental/bills/:id", edit, handleBillUpdate(db))
	api.POST("/rental/bills/:id/pay", edit, handleBillPay(db))
	// 结转重算（issue #5 需求 7）：改过历史账单后，把该房后续账单的结转
	// 沿账期重算一遍。只动结转额与应缴，不动本期费用与收款流水。
	api.POST("/rental/bills/carryover/recalc", edit, handleCarryoverRecalc(db))
	api.DELETE("/rental/bills/:id", full, handleBillDelete(db))
}

// billRequest 是编辑账单的入参。费用三项（water_fee 等）与合计由服务端
// 按读数与单价重算，客户端传入值一律忽略，保证口径唯一。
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
	RoomID     uint     `json:"room_id" binding:"required"`
	Period     string   `json:"period" binding:"required"`
	TenantName *string  `json:"tenant_name"`
	Rent       *float64 `json:"rent"`
	WaterLast  *float64 `json:"water_last"`
	WaterNow   *float64 `json:"water_now"`
	ElecLast   *float64 `json:"elec_last"`
	ElecNow    *float64 `json:"elec_now"`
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
	var t Tenant
	tq := db.Where("room_id = ? AND active = ?", room.ID, true)
	if ledgerColumnReady(db, "tenants") {
		tq = tq.Where("org_id = ?", room.LedgerID)
	}
	if err := tq.Order("id DESC").First(&t).Error; err != nil {
		return 0, 0, 0
	}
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

// newBillFromRoom 以房间默认值开票：读数衔接、单价默认值、租户名快照。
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
	cfg := effectiveRoomBilling(db, room)
	// 真实退租后租户已 Active=false，effectiveRoomBilling 只看在租租户会回落到
	// 全局默认（锚点 1），导致末期单又变回自然月、无法按天折算。这里在没有
	// 在租租户时，只回退到“居住区间与本账期相交”的最近租户；空置房补很早以前
	// 或退租很久以后的历史单，不能套用旧租户的姓名、周期与计费设置。
	var fallbackTenant *Tenant
	if len(activeRoomTenants(db, room.ID, roomLedgerRef(room))) == 0 {
		var t Tenant
		periodStart := coverageStartFromPeriod(period)
		periodEnd := coverageEndFromPeriod(period)
		q := db.Where("room_id = ?", room.ID)
		if ledgerColumnReady(db, "tenants") {
			q = q.Where("org_id = ?", room.LedgerID)
		}
		q = q.Where("(move_in_date = '' OR move_in_date <= ?) AND (move_out_date = '' OR move_out_date >= ?)", periodEnd, periodStart)
		if err := q.Order("move_in_date DESC, id DESC").First(&t).Error; err == nil {
			fallbackTenant = &t
			if t.BillingAnchorDay > 1 {
				cfg.AnchorDay = anchorDayClamp(t.BillingAnchorDay)
			}
			if cycle := parsePayCycle(t.PayCycle); cycle != "" {
				cfg.PayCycle = cycle
			}
			if mode := parseWaterMode(t.WaterMode); mode != "" {
				cfg.WaterMode = mode
				if amount := tenantWaterAmount(t, mode); amount > 0 {
					cfg.WaterAmount = amount
				}
			}
			cfg.CycleBilling = t.CycleBilling
		}
	}
	waterLast, elecLast, gasLast, peakLast, valleyLast, prevTOU := prefillReadings(db, room, period)
	_, elec, gas := defaultPrices(db)
	if room.ElecPrice > 0 {
		elec = room.ElecPrice
	}
	if room.GasPrice > 0 {
		gas = room.GasPrice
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
	depositFee, depositItems := firstBillDepositSnapshot(db, room, period)
	// 整单按周期出账（2026-12-01 粉丝反馈）：这张单覆盖一整个缴费周期，
	// 水电读数与包月水费都按同一个周期算，覆盖区间恒为完整周期。
	// 只在「按周期出单」时如此——月账单仍是单月，行为不变。
	cycleBilling := cfg.CycleBilling && fixedDue
	tenantName := activeTenantNames(db, room.ID, room.LedgerID)
	if tenantName == "" && fallbackTenant != nil {
		tenantName = fallbackTenant.Name
	}
	b := &Bill{
		UserID: room.UserID,
		// 账单归属随房间：派生账单（一键生成/开票预填）也不会跨台账。
		LedgerID:         room.LedgerID,
		RoomID:           room.ID,
		Period:           period,
		CoverageStart:    coverageStart,
		CoverageEnd:      coverageEnd,
		BillingAnchorDay: cfg.AnchorDay,
		RoomNo:           room.RoomNo,
		TenantName:       tenantName,
		Rent:             round2(room.DefaultRent * months),
		DepositFee:       depositFee,
		DepositItems:     depositItems,
		WaterLast:        waterLast,
		WaterNow:         waterLast,
		ElecLast:         elecLast,
		ElecNow:          elecLast,
		GasLast:          gasLast,
		GasNow:           gasLast,
		PayCycle:         cfg.PayCycle,
		CycleBilling:     cycleBilling,
		WaterMode:        cfg.WaterMode,
		WaterPrice:       cfg.WaterAmount,
		ElecPrice:        elec,
		GasPrice:         gas,
		SanitationFee:    round2(room.DefaultSanitationFee * months),
		ManagementFee:    round2(room.DefaultManagementFee * months),
		// 不参与计费的项目随账单快照：租户勾选的排除项（被排除的内置项目
		// 在 recalc 清零），历史账单不随租户后续改动而变化。
		ExcludedFees: effectiveRoomExcludedFees(db, room),
		// 台账停用的收费项目同样快照（粉丝反馈：停用燃气费后账单与单据还在收）：
		// recalc 会把它们清零，并在明细里不生成对应行。
		DisabledFees: disabledBuiltInFeeKeys(db, room.LedgerID),
	}
	if fallbackTenant != nil {
		b.ExcludedFees = append([]string(nil), fallbackTenant.ExcludedFees...)
	}
	// 按账单金额计费（issue #8）：本期抄表里填了金额的表种，开票直接按金额收。
	// 放在读数赋值之后——金额优先，读数只作备注留存。
	if wa, ea, ga := billAmountsFor(db, room, period); wa > 0 || ea > 0 || ga > 0 {
		b.BillWaterAmount, b.BillElecAmount, b.BillGasAmount = wa, ea, ga
	}
	// 峰谷分时电价：房源开启时快照 TOU 标志与生效峰/谷单价；读数衔接见下。
	if room.ElecTou {
		b.ElecTou = true
		b.ElecPeakPrice, b.ElecValleyPrice = resolveElecTOUPrices(db, room)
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
	return b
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
	var existing int64
	q := db.Model(&Bill{}).Where("room_id = ?", room.ID)
	if ledgerColumnReady(db, "bills") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	if err := q.Count(&existing).Error; err != nil || existing > 0 {
		return 0, nil
	}
	tenants := activeRoomTenants(db, room.ID, roomLedgerRef(room))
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
func applyCustomFees(db *gorm.DB, room *Room, bill *Bill) []BillItem {
	customs, extra := customBillItems(db, room, bill.Period)
	bill.ExtraAmount = round2(bill.ExtraAmount + extra)
	// 自定义表 / 共用表分摊（issue #10）：一张表可以挂多房共用，按人头分摊后
	// 只把本房那一份并进账单。与自定义收费项目一样进 ExtraAmount（不影响
	// 内置六项的合计口径），明细行单独列出。
	meterItems := customMeterCharges(db, room, bill.Period)
	for _, it := range meterItems {
		bill.ExtraAmount = round2(bill.ExtraAmount + it.Amount)
	}
	return append(customs, meterItems...)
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
		community := strings.TrimSpace(c.Query("community"))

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
		if community != "" {
			// 按小区/村组筛账单：房源限定在可见台账内，避免跨台账同名小区串数据
			query = query.Where("room_id IN (SELECT id FROM rooms WHERE community = ? AND org_id IN ?)",
				community, visibleLedgerIDs(c))
		}

		var total int64
		if err := query.Count(&total).Error; err != nil {
			response.ErrorInternal(c, "查询账单失败")
			return
		}

		bills := make([]Bill, 0)
		if err := query.
			Order("period DESC, room_no ASC").
			Offset(utils.Offset(page, pageSize)).Limit(pageSize).
			Find(&bills).Error; err != nil {
			response.ErrorInternal(c, "查询账单失败")
			return
		}
		response.SuccessPage(c, bills, total, page, pageSize)
	}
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
func handleBillReceipts(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		from, to := strings.TrimSpace(c.Query("from")), strings.TrimSpace(c.Query("to"))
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
		if from != "" {
			query = query.Where("period >= ?", from)
		}
		if to != "" {
			query = query.Where("period <= ?", to)
		}
		bills := make([]Bill, 0)
		if err := query.Find(&bills).Error; err != nil {
			response.ErrorInternal(c, "查询账单失败")
			return
		}

		rows := make([]gin.H, 0, len(bills))
		for i := range bills {
			bill := &bills[i]
			rows = append(rows, gin.H{"bill": bill, "items": billItemRows(db, c, bill)})
		}

		// 抬头信息按**台账**取（管理员维护；台账无覆盖时回退系统级），整批共用
		// 一份——不同房东的出租方名称/电话本就不同。整批账单同属当前选中台账，
		// 取第一张的归属即可。
		headerLedger := LegacySharedLedgerID
		if len(bills) > 0 {
			headerLedger = bills[0].LedgerID
		}
		name, contact, note := receiptHeaderFor(db, headerLedger)
		response.Success(c, gin.H{
			"property": gin.H{"name": name, "contact": contact, "note": note},
			"bills":    rows,
		})
	}
}

// handleBillDetail 返回账单详情 + 单据抬头信息（出租方名称/电话/备注）。
func handleBillDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		bill, ok := findUserBill(db, c)
		if !ok {
			return
		}
		// 抬头信息按台账取（无覆盖时回退系统级），与该账单归属一致。
		name, contact, note := receiptHeaderFor(db, bill.LedgerID)
		payRows := make([]gin.H, 0)
		payments := make([]Payment, 0)
		pq, _ := scopeLedger(db.Where("bill_id = ?", bill.ID), c)
		pq.Order("paid_at DESC, id DESC").Find(&payments)
		for _, p := range payments {
			payRows = append(payRows, gin.H{
				"id": p.ID, "paid_at": p.PaidAt, "amount": p.Amount,
				"note": p.Note, "items": paymentItems(p.Items),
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
	_, paids := billItemChargesAndPaids(db, c, bill)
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
		rows = append(rows, gin.H{
			"key": it.FeeKey, "name": it.Name, "kind": it.Kind,
			"amount": it.Amount, "detail": it.Detail, "cycle": it.Cycle,
			"paid":    paids[it.FeeKey],
			"arrears": round2(it.Amount - paids[it.FeeKey]),
			// 单据不单列该项目（只在收费单据上生效）
			"receipt_hidden": hidden[it.FeeKey],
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
func handleBillPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		roomID := uint(utils.Atoi(c.Query("room_id"), 0))
		period := strings.TrimSpace(c.Query("period"))
		if roomID == 0 {
			response.ErrorBadRequest(c, "请选择房间")
			return
		}
		if !isValidPeriod(period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		room, ok := loadRoom(db, c, roomID)
		if !ok {
			return
		}

		// 已有账单：按详情口径返回（含按项目已收与欠缴），不重新计算覆盖。
		var existing Bill
		eq := db.Where("room_id = ? AND period = ?", room.ID, period)
		if ledgerColumnReady(db, "bills") {
			eq = eq.Where("org_id = ?", room.LedgerID)
		}
		if err := eq.First(&existing).Error; err == nil {
			response.Success(c, gin.H{
				"exists": true,
				"bill":   existing,
				"items":  billItemRows(db, c, &existing),
			})
			return
		}

		// 待生成账单：与服务端建账完全同一计算链，读操作、不落库。
		bill := newBillFromRoom(db, room, period)
		customs := applyCustomFees(db, room, bill)
		bill.recalc()
		items := billBuiltInItems(db, *bill)
		items = append(items, customs...)
		response.Success(c, gin.H{
			"exists": false,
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
		var req struct {
			RoomID     uint     `json:"room_id" binding:"required"`
			Period     string   `json:"period" binding:"required"`
			TenantName string   `json:"tenant_name"`
			WaterNow   *float64 `json:"water_now"`
			ElecNow    *float64 `json:"elec_now"`
			// 峰谷分时：TOU 房建账时传本月峰/谷读数（不传则本月=上月，用量 0）。
			ElecPeakNow     *float64 `json:"elec_peak_now"`
			ElecValleyNow   *float64 `json:"elec_valley_now"`
			ElecPeakPrice   *float64 `json:"elec_peak_price"`
			ElecValleyPrice *float64 `json:"elec_valley_price"`
			GasNow          *float64 `json:"gas_now"`
			WaterMode       *string  `json:"water_mode"`
			WaterPrice      *float64 `json:"water_price"`
			ElecPrice       *float64 `json:"elec_price"`
			GasPrice        *float64 `json:"gas_price"`
			Rent            *float64 `json:"rent"`
			Remark          *string  `json:"remark"`
			// 按账单金额计费（issue #8）：>0 时该表种本期直接按金额收，读数只作备注。
			BillWaterAmount *float64 `json:"bill_water_amount"`
			BillElecAmount  *float64 `json:"bill_elec_amount"`
			BillGasAmount   *float64 `json:"bill_gas_amount"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请选择房间与账期")
			return
		}
		req.Period = strings.TrimSpace(req.Period)
		if !isValidPeriod(req.Period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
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
		var existing int64
		db.Model(&Bill{}).Where("room_id = ? AND period = ? AND org_id = ?",
			req.RoomID, req.Period, writeLedger).Count(&existing)
		if existing > 0 {
			response.ErrorBadRequest(c, "该房间本月账单已存在")
			return
		}

		// UserID 录入人戳：谁开的票记谁；LedgerID 继承房间，杜绝跨台账孤儿账单。
		bill := newBillFromRoom(db, room, req.Period)
		bill.UserID = currentUserID(c)
		bill.LedgerID = room.LedgerID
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
		if req.WaterMode != nil {
			mode := parseWaterMode(*req.WaterMode)
			if strings.TrimSpace(*req.WaterMode) != "" && mode == "" {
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
			bill.WaterPrice = waterAmountForMode(db, room, bill.WaterMode)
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
		if strings.TrimSpace(req.TenantName) != "" {
			bill.TenantName = strings.TrimSpace(req.TenantName)
		}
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
		if err := ensureCustomMeterAllocations(db, room, bill.Period); err != nil {
			response.ErrorInternal(c, "计算自定义表分摊失败")
			return
		}
		customs := applyCustomFees(db, room, bill)
		bill.recalc()
		if err := db.Create(bill).Error; err != nil {
			response.ErrorInternal(c, "创建账单失败")
			return
		}
		// 单据号依赖账单 ID，落库后补写。
		bill.ReceiptNo = receiptNo(bill.Period, bill.RoomNo, bill.ID)
		db.Model(bill).UpdateColumn("receipt_no", bill.ReceiptNo)
		if err := syncBillItems(db, bill, customs); err != nil {
			response.ErrorInternal(c, "保存账单明细失败")
			return
		}
		// 当期读数沉淀进抄表台账（该月已有记录时不覆盖）。
		settleMeterRecord(db, bill)
		response.Success(c, bill)
	}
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
	var existing int64
	if err := db.Model(&Bill{}).Where("room_id = ? AND period = ? AND org_id = ?",
		room.ID, period, room.LedgerID).Count(&existing).Error; err != nil {
		return nil, false, err
	}
	if existing > 0 {
		return nil, false, nil
	}
	bill := newBillFromRoom(db, room, period)
	bill.UserID = userID          // 录入人戳（定时任务传系统值）
	bill.LedgerID = room.LedgerID // 归属继承房间
	if err := ensureCustomMeterAllocations(db, room, period); err != nil {
		return nil, false, err
	}
	customs := applyCustomFees(db, room, bill)
	bill.recalc()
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
		if err := db.Transaction(func(tx *gorm.DB) error {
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
			response.ErrorInternal(c, "生成账单失败")
			return
		}
		response.Success(c, gin.H{"created": created, "skipped": skipped})
	}
}

// handleBillUpdate 编辑账单：读数、单价、各项费用与已收金额可改，
// 费用与合计一律服务端重算，状态联动。
func handleBillUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		bill, ok := findUserBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, bill.LedgerID, ModuleBills, PermEdit) {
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

		// 部分更新：只覆盖客户端**显式传入**的字段，未传的一律保留原值。
		bill.Period = req.Period
		if req.TenantName != nil {
			bill.TenantName = strings.TrimSpace(*req.TenantName)
		}
		setIf(&bill.Rent, req.Rent)
		setIf(&bill.WaterLast, req.WaterLast)
		setIf(&bill.WaterNow, req.WaterNow)
		setIf(&bill.ElecLast, req.ElecLast)
		setIf(&bill.ElecNow, req.ElecNow)
		// 峰谷分时字段：显式传入才覆盖；TOU 标志可切换（历史账单一般不动它）。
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
		setIf(&bill.SanitationFee, req.SanitationFee)
		setIf(&bill.ManagementFee, req.ManagementFee)
		// 押金：传了才覆盖。不传保留原值，保证「只改读数」不会把押金弄丢。
		setIf(&bill.DepositFee, req.DepositFee)
		if req.Remark != nil {
			bill.Remark = *req.Remark
		}

		// water_mode 未传则保持账单原有计费方式（包月/按吨）；
		// 传了非法值直接拒绝，避免被静默按"按吨"处理。
		if v := strings.TrimSpace(req.WaterMode); v != "" {
			mode := parseWaterMode(v)
			if mode == "" {
				response.ErrorBadRequest(c, "水费计费方式无效，应为按吨（meter）或包月（monthly）")
				return
			}
			// 切换计费方式且没带金额（或带了 0）时，按该房当前生效设置取新方式的
			// 金额：与水费单位匹配，避免包月沿用元/吨单价（或反之）算出离谱水费。
			if mode != normalizeWaterMode(bill.WaterMode) &&
				(req.WaterPrice == nil || *req.WaterPrice <= 0) {
				var room Room
				// 按账单所属台账取房间：别台账的同号房不能决定本账单的水价口径。
				rq := db.Where("id = ?", bill.RoomID)
				if ledgerColumnReady(db, "rooms") {
					rq = rq.Where("org_id = ?", bill.LedgerID)
				}
				if err := rq.First(&room).Error; err == nil {
					bill.WaterPrice = waterAmountForMode(db, &room, mode)
				}
			}
			bill.WaterMode = mode
		}

		// 已收金额只在其被显式传入时改动，且连带维护 PaidAt。
		// 未传时**必须**原样保留：否则「只改读数」会把已收清零，
		// 而收款流水仍在——账单显示欠款、钱其实已收（见 billRequest 注释）。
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
		// TOU 账单：分路读数落库前把合计列对齐为峰+谷（抄表台账与旧展示依赖合计）。
		if bill.ElecTou {
			syncElecTOUTotals(bill)
			if bill.BillElecAmount <= 0 && (bill.ElecPeakNow < bill.ElecPeakLast || bill.ElecValleyNow < bill.ElecValleyLast) {
				response.ErrorBadRequest(c, "本月电表读数不能小于上月读数")
				return
			}
		} else if bill.BillElecAmount <= 0 && bill.ElecNow < bill.ElecLast {
			response.ErrorBadRequest(c, "本月电表读数不能小于上月读数")
			return
		}
		bill.recalc()

		if err := db.Save(bill).Error; err != nil {
			response.ErrorInternal(c, "保存账单失败")
			return
		}
		if err := syncBillItemsOnUpdate(db, bill); err != nil {
			response.ErrorInternal(c, "保存账单明细失败")
			return
		}
		// 读数同步回抄表台账：抄表弹窗第二遍抄电走的就是这里（账单已存在时
		// 更新而非建账），不回写会让「抄表记录」页停留在旧读数（2026-10-31
		// 粉丝反馈，详见 syncMeterRecordFromBill 注释）。
		syncMeterRecordFromBill(db, bill, req.BillWaterAmount != nil || req.BillElecAmount != nil || req.BillGasAmount != nil)
		response.Success(c, bill)
	}
}

// syncBillItemsOnUpdate 编辑保存后重建明细：内置六项按新值重生成，
// 自定义项目明细行保留原金额（编辑表单不含自定义项）。
func syncBillItemsOnUpdate(db *gorm.DB, bill *Bill) error {
	customs := make([]BillItem, 0)
	// 保留所有「非内置」明细：自定义收费项目与自定义表都可能是任意 fee_key，
	// 不能再只用 custom_% 前缀过滤，否则 shared_water 之类自定义表明细会在
	// 编辑账单后丢失，而 ExtraAmount 仍在，导致账面金额与明细对不上。
	builtin := []string{feeKeyRent, feeKeyWater, feeKeyElec, feeKeyGas, feeKeySanitation, feeKeyManagement, feeKeyDeposit}
	cq := db.Where("bill_id = ? AND fee_key NOT IN ? AND fee_key NOT LIKE ?", bill.ID, builtin, "deposit:%")
	if ledgerColumnReady(db, "bill_items") {
		cq = cq.Where("org_id = ?", bill.LedgerID)
	}
	cq.Find(&customs)
	return syncBillItems(db, bill, customs)
}

// handleBillPay 登记一笔收款：写入收款流水（可按项目分摊），累加已收金额并联动状态。
// items 传了时按项目校验分摊（累计不超过该项目应付），没传视为整体收款不分摊。
func handleBillPay(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		bill, ok := findUserBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, bill.LedgerID, ModuleBills, PermEdit) {
			return
		}
		var req struct {
			Amount float64      `json:"amount" binding:"required"`
			Note   string       `json:"note"`
			Items  []payItemReq `json:"items"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Amount <= 0 {
			response.ErrorBadRequest(c, "收款金额必须大于 0")
			return
		}
		roundingMode := normalizePaymentRounding(ledgerConfigString(db, paymentRoundingConfigKey, bill.LedgerID, paymentRoundingOff))
		payAmount := roundPaymentAmount(req.Amount, roundingMode)
		if payAmount <= 0 {
			response.ErrorBadRequest(c, "抹零后收款金额必须大于 0")
			return
		}

		// 项目分摊：明细行应付 - 已收 = 该项目还差多少；本次每项不得超过。
		shares := make([]PaymentItem, 0, len(req.Items))
		var shareSum float64
		if len(req.Items) > 0 {
			charges, paids := billItemChargesAndPaids(db, c, bill)
			for _, it := range req.Items {
				charge, okCharge := charges[it.Key]
				if !okCharge || charge <= feeTolerance {
					response.ErrorBadRequest(c, "收款项目无效或该项本期不收费")
					return
				}
				share := round2(it.Amount)
				if share <= 0 {
					continue
				}
				if share+paids[it.Key] > charge+feeTolerance {
					response.ErrorBadRequest(c, "「"+it.Name+"」本次收款超过该项目欠缴金额")
					return
				}
				shareSum = round2(shareSum + share)
				shares = append(shares, PaymentItem{Key: it.Key, Name: it.Name, Amount: share})
			}
			if shareSum > req.Amount+feeTolerance {
				response.ErrorBadRequest(c, "分摊合计与收款金额不一致")
				return
			}
		}
		if name, delta := paymentRoundingAdjustment(req.Amount, payAmount, roundingMode); name != "" {
			shares = append(shares, PaymentItem{Key: "__rounding__", Name: name, Amount: delta})
		}

		// 收款金额校验（issue #5 需求 7 调整）。
		//
		// 原来这里硬卡「收款不能超过账单应付合计」。但用户明确要的能力就是
		// **多交一部分、顺延到下个月**，而他的示例里就有这一笔：
		//
		//	2月 应缴600 实缴700  → 多交 100 顺延
		//
		// 700 > 600，旧上限会直接把它挡掉——等于把用户要的功能堵死。
		// 因此把「不得超过本期应缴」这条去掉：多交的部分会成为**下一期的
		// 负结转**（carry_in 为负），在账面上自动抵扣，是有据可查的记账行为，
		// 不是脏数据。
		//
		// 保留的约束：
		//   - 金额必须为正（0 与负数没有意义，多半是误操作）；
		//   - 上限放到一个明显不合理的量级（1 亿），只挡「多打了几个 0」这类
		//     误输入，不再限制正常的补交与预交。
		if req.Amount <= 0 {
			response.ErrorBadRequest(c, "收款金额必须大于 0")
			return
		}
		const maxSinglePayment = 100000000 // 1 亿元：仅挡明显误输入
		if round2(bill.PaidAmount+payAmount) > maxSinglePayment {
			response.ErrorBadRequest(c, "收款金额过大，请核对后重试")
			return
		}

		bill.PaidAmount = round2(bill.PaidAmount + payAmount)
		now := time.Now()
		bill.PaidAt = &now
		// 收款只改变“已收/应缴/状态”，绝不重算费用快照。
		// 历史账单的 water_fee/total_amount 是开票当时的事实；老锚点周期单在
		// 旧版本里可能只存了 1 个月水费，收款时若 recalc 会按新口径变成 3 个月，
		// 造成账单金额与 bill_items 明细不一致。
		bill.syncPayable()
		bill.Status = billStatus(bill.Payable, bill.PaidAmount)

		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Save(bill).Error; err != nil {
				return err
			}
			return tx.Create(&Payment{
				UserID: currentUserID(c), BillID: bill.ID, // UserID 收款人戳
				// 收款流水继承账单台账：账单在哪个台账，钱就记在哪个台账。
				LedgerID: bill.LedgerID,
				PaidAt:   now, Amount: round2(payAmount),
				Items: paymentItemsJSON(shares), Note: strings.TrimSpace(req.Note),
			}).Error
		})
		if err != nil {
			response.ErrorInternal(c, "登记收款失败")
			return
		}

		// 收款自动传播结转（issue #5 需求 7）：本期的「结转 = 应缴 - 实缴」
		// 正是下一期的 carry_in；钱一收，后面的账期就该跟着更正。
		// 不然房东得记得手工点「重算」，忘一次后面每期金额都是错的。
		//
		// 只动后续账单的 carry_in/payable/status。失败不回滚本次收款——
		// 钱已经收了、流水是事实，结转可事后用重算入口再修，
		// 因此这里只记日志，不把错误抛给用户（避免"收款成功但报错"的困惑）。
		var room Room
		if err := db.Where("id = ? AND org_id = ?", bill.RoomID, bill.LedgerID).
			First(&room).Error; err == nil {
			if _, err := recalcCarryoverFrom(db, &room, bill.Period); err != nil {
				logger.Error("收款后结转传播失败（账单 %d）: %v", bill.ID, err)
			}
		}
		response.Success(c, bill)
	}
}

// payItemReq 收款分摊入参行。
type payItemReq struct {
	Key    string  `json:"key" binding:"required"`
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
}

// billItemChargesAndPaids 汇总账单各项目应付与已收（已收从收款流水分摊累计）。
func billItemChargesAndPaids(db *gorm.DB, c *gin.Context, bill *Bill) (map[string]float64, map[string]float64) {
	charges := map[string]float64{}
	paids := map[string]float64{}
	items := make([]BillItem, 0)
	iq, _ := scopeLedger(db.Where("bill_id = ?", bill.ID), c)
	iq.Find(&items)
	for _, it := range items {
		charges[it.FeeKey] = round2(charges[it.FeeKey] + it.Amount)
	}
	payments := make([]Payment, 0)
	pq, _ := scopeLedger(db.Where("bill_id = ?", bill.ID), c)
	pq.Order("paid_at ASC, id ASC").Find(&payments)
	for _, p := range payments {
		for _, share := range paymentItems(p.Items) {
			paids[share.Key] = round2(paids[share.Key] + share.Amount)
		}
	}
	return charges, paids
}

func handleBillDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		bill, ok := findUserBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, bill.LedgerID, ModuleBills, PermFull) {
			return
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Delete(bill).Error; err != nil {
				return err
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
		})
		if err != nil {
			response.ErrorInternal(c, "删除账单失败")
			return
		}
		response.Success(c, nil)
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
