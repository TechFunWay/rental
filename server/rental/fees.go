// fees.go — 自定义收费项目、账单费用明细与收款流水。
//
// 模型关系：
//
//	FeeItem  收费项目定义（内置租金/水/电/燃气/卫生/管理 + 用户自定义，如宽带费），
//	         每个项目有自己的收费周期（fixed 类 monthly/quarterly/semiannual/annual；读数类恒月付）。
//	BillItem 账单费用明细快照：出账时把账单各项（内置六项 + 启用的自定义项目）
//	         落成明细行，带名称/金额/覆盖区间说明；账单编辑后重建。
//	Payment  收款流水：每次收款一条，items JSON 按项目分摊（账单是账单、缴费是
//	         缴费——总费用、已付、欠缴以及"欠哪些项目"由明细与流水算出）。
//
// 兼容策略：bills 既有固定列（rent/water/...）继续承担内置项目计费与读数；
// 自定义项目金额汇总进 bills.extra_amount；TotalAmount = 六项 + extra。
package rental

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 收费项目种类：fixed = 固定金额按周期收（租金/卫生/管理/宽带…）；
// meter = 按抄表读数计费（水/电/燃气，恒月付）。
const (
	feeKindFixed = "fixed"
	feeKindMeter = "meter"

	// 内置项目 key（与 bills 固定列一一对应）。
	feeKeyRent        = "rent"
	feeKeyWater       = "water"
	feeKeyElec        = "elec"
	feeKeyGas         = "gas"
	feeKeySanitation  = "sanitation"
	feeKeyManagement  = "management"
	feeKeyUnallocated = "_unallocated" // 升级前历史收款：未按项目分摊
	feeKeyDeposit     = "deposit"      // 押金：只在租户首张账单上收一次
	// legacyExtraFeeKey 用于修复历史账单只有 extra_amount、没有 bill_items 的
	// 数据。首次编辑时补一条可解释的占位明细，避免金额被空 extra_items 清零。
	legacyExtraFeeKey = "legacy_extra"
)

// FeeItem 收费项目定义。BuiltIn 项目不可删除（bills 固定列依赖），可改名、
// 改周期（fixed 类）、停用；自定义项目由用户添加（宽带费、停车费等）。
// 数据共享后收费项目全员一套：UserID 是「录入人」戳，内置项目种子为 0。
type FeeItem struct {
	ID            uint    `gorm:"primarykey" json:"id"`
	UserID        uint    `gorm:"index" json:"-"`
	LedgerID      uint    `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"` // 归属台账
	Key           string  `gorm:"not null;index" json:"key"`
	Name          string  `gorm:"not null" json:"name"`
	Kind          string  `gorm:"not null" json:"kind"`            // fixed / meter
	Unit          string  `json:"unit"`                            // meter 类计量单位（吨/度/方），fixed 为空
	Cycle         string  `gorm:"default:monthly" json:"cycle"`    // fixed 类收费周期；meter 类恒月付
	DefaultAmount float64 `gorm:"default:0" json:"default_amount"` // fixed 类默认金额（元/期）
	// 生效月份窗口（1-12，0=不限）——「取暖费只在供暖季收」这类按季节出账的项目用它
	// （GitHub issue #5 需求 6）。
	//
	// 语义：只在**账期的月份**落在 [SeasonFromMonth, SeasonToMonth] 内时才计入该费用。
	//   - 两个都 0 → 全年都收，与改造前完全一致（存量项目零影响）；
	//   - 只填 From → 该月及之后都收；只填 To → 该月及之前都收；
	//   - **支持跨年**：From=11、To=3 表示 11/12/1/2/3 月都收（北方供暖季典型）；
	//   - From == To → 只有那一个月收。
	//
	// 它与 Cycle 是**两条独立的规则**：窗口决定「这个月收不收」，
	// Cycle 决定「收的时候是一个月还是 N 个月的钱」。例如
	//   Cycle=月付 + 11~3 月 → 这几个月每月收一次；
	//   Cycle=年付 + 11~3 月 → 窗口内按年付锚点收，不重复。
	SeasonFromMonth int `gorm:"default:0" json:"season_from_month"`
	SeasonToMonth   int `gorm:"default:0" json:"season_to_month"`
	// Enabled 启用/停用。**停用对内置项目同样生效**（2026-10-19 粉丝反馈修复）：
	// 停用后新生成/新编辑的账单不再收这一项（读数仍照常记录），单据上自然不再出现。
	// 历史账单是按开票时的快照计费的，停用不会改写已开出的账单——要隐藏历史账单上
	// 的那一行用 ReceiptHidden。
	Enabled bool `gorm:"default:true" json:"enabled"`
	// ReceiptHidden 单据不单列该项目（2026-10-19 粉丝反馈「单据能不能自定义显示项目」）。
	//
	// 语义：打印/预览收费单据时这一行不显示；若本期它仍有金额，则合并成一行
	// 「其他费用」显示（不列具体名称），保证**单据明细之和仍等于合计**。
	// 它只影响单据展示，账单详情、统计分析、收款分摊一律照常可见可算。
	ReceiptHidden bool      `gorm:"default:false" json:"receipt_hidden"`
	Sort          int       `json:"sort"`
	BuiltIn       bool      `gorm:"default:false" json:"built_in"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// isDepositLikeFeeName 识别旧版本把押金当成自定义收费项目时的常见名称。
// 内置押金已有租户字段与首张账单快照，自定义项目不能再按周期重复收押金。
func isDepositLikeFeeName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.ReplaceAll(n, " ", "")
	return strings.Contains(n, "押金") || strings.Contains(n, "保证金") || strings.Contains(n, "deposit")
}

// feeItemInSeason 判断收费项目在 period 这个账期是否处于生效月份内。
//
// 两个边界都是 0 表示不限 → 恒 true（存量项目与不开窗口的项目行为完全不变）。
// 跨年写法（From > To，如 11 → 3）按「冬季环绕」处理。
func feeItemInSeason(fi FeeItem, period string) bool {
	from, to := fi.SeasonFromMonth, fi.SeasonToMonth
	if from == 0 && to == 0 {
		return true
	}
	// 解析失败时放行（按不限处理）：宁可照旧收，也不因脏账期静默漏收费用。
	t, err := time.ParseInLocation("2006-01", strings.TrimSpace(period), time.Local)
	if err != nil {
		return true
	}
	month := int(t.Month())
	switch {
	case from == 0:
		return month <= to // 只填结束月：该月及之前
	case to == 0:
		return month >= from // 只填起始月：该月及之后
	case from <= to:
		return month >= from && month <= to
	default:
		// 跨年：11 → 3 表示 11、12、1、2、3 月
		return month >= from || month <= to
	}
}

// validSeasonMonth 校验生效月份：只允许 0（不限）或 1-12。
func validSeasonMonth(v int) bool {
	return v == 0 || (v >= 1 && v <= 12)
}

// BillItem 账单费用明细快照。账单是账单、缴费是缴费：应付按行看，已收从
// Payment.Items 按 key 汇总，差额即"该项目还差多少"。
type BillItem struct {
	ID       uint    `gorm:"primarykey" json:"id"`
	UserID   uint    `gorm:"index" json:"-"`
	LedgerID uint    `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"` // 归属台账
	BillID   uint    `gorm:"index;uniqueIndex:idx_rental_bill_item_key" json:"bill_id"`
	FeeKey   string  `gorm:"not null;uniqueIndex:idx_rental_bill_item_key" json:"fee_key"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`
	Amount   float64 `json:"amount"`
	Detail   string  `json:"detail"` // 计费说明快照：读数/单价/覆盖区间
	Cycle    string  `json:"cycle"`  // 该项目本次收费周期快照
	// ReceiptHidden 是开票时的租户/台账收据展示快照。nil 表示历史明细，读取时
	// 回退到当前台账 FeeItem；非 nil（包括 false）以快照为准，后续改设置不改写历史。
	ReceiptHidden *bool `gorm:"default:null" json:"receipt_hidden"`
}

// Payment 收款流水。Items 是 []PaymentItem 的 JSON：某次收款缴了哪些项目、
// 各缴了多少；空数组表示升级前的历史收款（未按项目分摊）。
type Payment struct {
	ID       uint      `gorm:"primarykey" json:"id"`
	UserID   uint      `gorm:"index" json:"-"`
	LedgerID uint      `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"` // 归属台账
	BillID   uint      `gorm:"index" json:"bill_id"`
	PaidAt   time.Time `json:"paid_at"`
	Amount   float64   `json:"amount"`
	// ActualAmount 实际到手金额（2026-12-13 粉丝需求：微信转账抹掉小数点）。
	// 0 = 登记时未单独填写，等同 Amount；只参与「按实收」统计口径，不参与账单核销，
	// 所以 SUM(amount) = bills.paid_amount 这条不变式与历史报表数字都不受影响。
	ActualAmount float64 `gorm:"column:actual_amount;default:0" json:"actual_amount"`
	// PayMethod 收款方式：wechat / alipay / bank / cash / transfer；空 = 未记录（老数据）。
	PayMethod string `gorm:"column:pay_method;size:20;default:''" json:"pay_method"`
	// Payee 收款人（2026-12-22 粉丝建议）：登记时可改，默认登记用户显示名。
	// 记成文本快照：经办人改了昵称/账号被删，历史流水的经办人也不丢。
	Payee     string    `gorm:"column:payee;size:60;default:''" json:"payee"`
	Items     string    `gorm:"default:[]" json:"-"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
	// 收款撤回（2026-12-22 粉丝需求）：不删原流水，只打撤回印记并回滚账单状态。
	// 撤回后 reversed_at 非空：所有统计、分摊、结转与「有效收款」判断都用
	// reversed_at IS NULL 过滤；记录仍保留，带时间、理由与操作人供查询。
	ReversedAt       *time.Time `gorm:"index" json:"reversed_at,omitempty"`
	ReverseReason    string     `gorm:"size:200" json:"reverse_reason,omitempty"`
	ReversedByUserID uint       `json:"reversed_by_user_id,omitempty"`
	ReversedByName   string     `gorm:"size:60" json:"reversed_by_name,omitempty"`
	ReverseRequestID string     `gorm:"size:128" json:"-"`
}

// PaymentItem 收款分摊行（JSON 存储）。
type PaymentItem struct {
	Key    string  `json:"key"`
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
}

// paymentItems / paymentItemsJSON 序列化互转，坏数据按空处理。
func paymentItems(raw string) []PaymentItem {
	items := make([]PaymentItem, 0)
	if strings.TrimSpace(raw) == "" {
		return items
	}
	_ = json.Unmarshal([]byte(raw), &items)
	return items
}

func paymentItemsJSON(items []PaymentItem) string {
	data, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// defaultFeeItems 内置收费项目模板（每台账一份）。LedgerID 由 seed 处按目标台账填充。
// 租金/卫生/管理是 fixed 类，默认跟随租户缴费周期；水/电/燃气是 meter 类恒月付。
func defaultFeeItems() []FeeItem {
	return []FeeItem{
		{Key: feeKeyRent, Name: "租金", Kind: feeKindFixed, Cycle: payCycleMonthly, Sort: 1, BuiltIn: true, Enabled: true},
		{Key: feeKeyWater, Name: "水费", Kind: feeKindMeter, Unit: "吨", Cycle: payCycleMonthly, Sort: 2, BuiltIn: true, Enabled: true},
		{Key: feeKeyElec, Name: "电费", Kind: feeKindMeter, Unit: "度", Cycle: payCycleMonthly, Sort: 3, BuiltIn: true, Enabled: true},
		{Key: feeKeyGas, Name: "燃气费", Kind: feeKindMeter, Unit: "方", Cycle: payCycleMonthly, Sort: 4, BuiltIn: true, Enabled: true},
		{Key: feeKeySanitation, Name: "卫生费", Kind: feeKindFixed, Cycle: payCycleMonthly, Sort: 5, BuiltIn: true, Enabled: true},
		{Key: feeKeyManagement, Name: "管理费", Kind: feeKindFixed, Cycle: payCycleMonthly, Sort: 6, BuiltIn: true, Enabled: true},
	}
}

// seedDefaultFeeItems 把内置六项写入指定台账。返回错误让调用方能看到
// 约束冲突（0.15.1 修复：旧全局唯一索引曾让新台账内置项 seed 静默失败）。
func seedDefaultFeeItems(db *gorm.DB, ledgerID uint) error {
	items := defaultFeeItems()
	for i := range items {
		items[i].LedgerID = ledgerID
	}
	return db.Create(&items).Error
}

// ensureFeeItems 惰性 seed：指定台账内还没有任何收费项目定义时写入内置六项。
//
// v0.6.0 起收费项目按台账各一套：各台账的启用项目与自定义项目互不干扰。
// 老库在 ledger_id 列补齐前退回旧口径（按整表是否为空判断），避免启动期报
// 「no such column: ledger_id」。
func ensureFeeItems(db *gorm.DB, ledgerID uint) error {
	var count int64
	q := db.Model(&FeeItem{})
	if !ledgerColumnReady(db, "fee_items") {
		q.Count(&count)
		if count > 0 {
			return nil
		}
		return seedDefaultFeeItems(db, ledgerID)
	}
	q.Where("org_id = ?", ledgerID).Count(&count)
	if count > 0 {
		return nil
	}
	return seedDefaultFeeItems(db, ledgerID)
}

// enabledCustomFeeItems 指定台账启用的自定义（fixed 类）收费项目，出账并入账单。
func enabledCustomFeeItems(db *gorm.DB, ledgerID uint) ([]FeeItem, error) {
	items := make([]FeeItem, 0)
	if err := db.Where("enabled = ? AND kind = ? AND built_in = ? AND org_id = ?",
		true, feeKindFixed, false, ledgerID).Order("sort ASC, id ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// disabledBuiltInFeeKeys 该台账里被**停用**的内置收费项目 key（新账单不再收这些项）。
//
// 为什么需要它（2026-10-19 粉丝反馈修复）：「停用」此前只对自定义项目生效——
// enabledCustomFeeItems 只查 built_in = false 的自定义项，而内置六项由
// billBuiltInItems 直接从 bills 固定列生成，**从不读 FeeItem.Enabled**。
// 于是房东停用燃气费后，账单照旧收、单据照旧印，停用开关形同虚设。
//
// 口径：内置项目的启停是**台账级计费开关**，开票时快照进账单（Bill.DisabledFees），
// 由 recalc 清零；历史账单按快照走，停用不会改写已开出的账单金额。
//
// 2026-10-30 追加：表种开关（电表/燃气表）关掉时，等价于「这个台账不收这一项」，
// 与在收费项目里停用是同一效果，所以合并进同一份快照。这样房东只需关一次
// 「启用电表」，账单与单据都不再出现电费，不必再去收费项目里停用一遍。
// 注意只加**关掉**的项：开关默认开，没关过的台账快照不变（存量行为零影响）。
func disabledBuiltInFeeKeys(db *gorm.DB, ledgerID uint) []string {
	keys := make([]string, 0, 6)
	if db == nil {
		return keys
	}
	db.Model(&FeeItem{}).
		Where("built_in = ? AND enabled = ? AND org_id = ?", true, false, ledgerID).
		Order("sort ASC, id ASC").Pluck("key", &keys)
	// 表种开关关闭 → 该项本期不收（读数照记，只是不计费）。
	if !meterEnabled(db, meterWaterEnabledKey, ledgerID) {
		keys = append(keys, feeKeyWater)
	}
	if !meterEnabled(db, meterElecEnabledKey, ledgerID) {
		keys = append(keys, feeKeyElec)
	}
	if !meterEnabled(db, meterGasEnabledKey, ledgerID) {
		keys = append(keys, feeKeyGas)
	}
	return keys
}

// hiddenReceiptFeeKeys 该台账里被设为「单据不显示」的收费项目 key。
//
// 只影响单据展示（打印/预览）：单据上不单列这些项目；若本期它们仍有金额，
// 前端合并成一行「其他费用」，保证单据明细之和仍等于合计。
// 账单详情、统计分析、收款分摊一律不受影响。
func hiddenReceiptFeeKeys(db *gorm.DB, ledgerID uint) []string {
	keys := make([]string, 0, 6)
	if db == nil {
		return keys
	}
	db.Model(&FeeItem{}).
		Where("receipt_hidden = ? AND org_id = ?", true, ledgerID).
		Order("sort ASC, id ASC").Pluck("key", &keys)
	return keys
}

// fixedItemDue 判断固定费项目（租金/卫生费/管理费）在 period 这个月是否
// 到期应收。口径统一按**该房生效缴费周期的月数**判锚点：
//   - 月付：每个月都是锚点月，恒到期；
//   - 季付/半年付/年付：与最近一张"含固定费"的账期整差 months（3/6/12）个月
//     及以上才算到期（错过锚点也能补收），给更早月份补账时视为到期
//     （尊重开票自由度）。
//
// 关键：判据来自 effectiveRoomBilling（该房在租租户 → 台账 → 全局默认），
// 而不是写死的 quarterly —— 否则半年付/年付房会每月重复收 N 个月租金。
func fixedItemDue(db *gorm.DB, room *Room, period string) bool {
	months := cycleMonths(effectiveRoomBilling(db, room).PayCycle)
	if months <= 1 {
		// 月付：每月都应收固定费（此前漏了这一分支，导致月付租户连续
		// 生成账单时第二个月起租金/卫生费/管理费被清零）。
		return true
	}
	return cycleAnchorDue(db, room, period, months)
}

// cycleAnchorDue 锚点到期判断：与最近一张"含固定费"的账期整差 months 个月
// 及以上才算到期。months 由调用方传入——房间固定费按该房生效的缴费周期取值
// （见 fixedItemDue）。锚点只在同台账内找：别台账的同房号账单不能当作本台账的
// 收费锚点。
//
// 边界语义：
//   - 没有历史含固定费账单               → 首账月，到期；
//   - diff <= 0（给更早/同期月份补账）   → 显式开票，固定费照收；
//   - diff >= months                     → 已跨过一个完整周期，到期；
//   - 0 < diff < months                  → 周期内，本期固定费为 0。
func cycleAnchorDue(db *gorm.DB, room *Room, period string, months int) bool {
	if months <= 1 {
		return true // 月付：每月都是锚点
	}
	var last Bill
	q := db.Where(
		"room_id = ? AND (rent > 0 OR sanitation_fee > 0 OR management_fee > 0 OR extra_amount <> 0)",
		room.ID,
	)
	if ledgerColumnReady(db, "bills") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	err := q.Order("period DESC").First(&last).Error
	if err != nil {
		return true // 首账月
	}
	// 首期入住日不在锚点上时，第一期是“短周期”（如 10-20~11-15）。
	// 下一张多月周期单应从实际结束日的次日（11-16）开始，而不是死按
	// last.Period + months（1-16）推进，否则中间会留一个月的空档。
	if last.BillingAnchorDay > 1 && len(last.CoverageStart) == 10 && len(last.CoverageEnd) == 10 {
		expectedStart, _ := coverageRange(last.Period, last.BillingAnchorDay, 1)
		if last.CoverageStart != expectedStart {
			if end, ok := parseCoverageDate(last.CoverageEnd, true); ok {
				nextPeriod := end.AddDate(0, 0, 1).Format("2006-01")
				if period <= last.Period {
					return true // 补历史账
				}
				return period >= nextPeriod
			}
		}
	}
	return anchorIntervalDue(last.Period, period, months)
}

// customItemAnchorDue 自定义收费项目的到期判断：锚点必须落在**该项目自己**
// 最近一次出现的账期上，不能借用"最近一张含固定费账单"。
//
// 为什么必须按项目单独找锚点（2026-10-12，issue #4 需求 2 实测）：月付房的
// 租金账单每月都含固定费，若共用房间级锚点，上一次固定费账单永远只差 1 个月，
// 半年付/年付的自定义项目（宽带费等）会**首月收过一次后再也不到期**。
// 按项目 key 找"最近一次收过它的账期"，N 个月一到就重新到期，与项目自身
// 周期严格对齐。
//
// 找不到历史（项目刚启用，或明细缺失）时按首账月到期处理，宁可先收一次，
// 也不让房东漏收；diff <= 0（补历史账）同样视为到期。
//
// lastByKey 由 customItemLastPeriods 一次性取好（避免每个项目一次查询的 N+1）。
func customItemAnchorDue(lastByKey map[string]string, feeKey, period string, months int) bool {
	if months <= 1 {
		return true // 月付项目每月到期
	}
	lastPeriod, ok := lastByKey[feeKey]
	if !ok || strings.TrimSpace(lastPeriod) == "" {
		return true // 该项目还没在账单里出现过：首账月到期
	}
	return anchorIntervalDue(lastPeriod, period, months)
}

// customItemLastPeriods 一次查出该房各收费项目**最近一次**出现在账单里的账期
// （key → period）。给 customBillItems 判锚点用，避免逐项目查库的 N+1。
// 明细随账单继承台账，再按账单台账收窄，杜绝跨台账孤儿明细充当锚点。
func customItemLastPeriods(db *gorm.DB, room *Room) (map[string]string, error) {
	type row struct {
		FeeKey string
		Period string
	}
	var rows []row
	q := db.Table("bill_items").
		Select("bill_items.fee_key AS fee_key, MAX(bills.period) AS period").
		Joins("JOIN bills ON bills.id = bill_items.bill_id").
		Where("bills.room_id = ?", room.ID).
		Group("bill_items.fee_key")
	if ledgerColumnReady(db, "bills") {
		q = q.Where("bills.org_id = ?", room.LedgerID)
	}
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.FeeKey] = r.Period
	}
	return out, nil
}

// anchorIntervalDue 锚点区间判断：给定"上一次收费账期"与本期账期，判断是否
// 又跨过一个完整周期。diff <= 0（补历史账）一律到期，尊重开票自由度。
func anchorIntervalDue(lastPeriod, period string, months int) bool {
	diff := monthsBetween(lastPeriod, period)
	if diff <= 0 {
		return true
	}
	return diff >= months
}

// setupFeeRoutes 收费项目 / 收款流水 / 统计分析的接口。
func setupFeeRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 租户级常设特殊费用与收费项目同属账单计费配置，但权限归租户模块。
	setupTenantFeeRoutes(api, db)
	// 收费项在账单弹窗与偏好设置里用，归「账单」模块；收款流水与统计
	// 分析是独立的只读模块。
	// 读（收费项列表、收款流水、统计分析）用并集口径；写（新增/编辑/删除
	// 收费项）用单台账口径（详见 rooms.go）。
	billView := requireModule(db, ModuleBills, PermView)
	billEdit := requireLedgerModule(db, ModuleBills, PermEdit)
	billFull := requireLedgerModule(db, ModuleBills, PermFull)
	api.GET("/rental/fee-items", billView, handleFeeItemList(db))
	api.POST("/rental/fee-items", billEdit, handleFeeItemCreate(db))
	api.PUT("/rental/fee-items/:id", billEdit, handleFeeItemUpdate(db))
	api.DELETE("/rental/fee-items/:id", billFull, handleFeeItemDelete(db))
	paymentView := requireModule(db, ModulePayments, PermView)
	api.GET("/rental/payments", paymentView, handlePaymentList(db))
	api.GET("/rental/payments/export", paymentView, handlePaymentExport(db))
	// 撤回收款要回到操作前状态（重算已收/状态/结转），属于账单写权限。
	api.POST("/rental/payments/:id/reverse", handlePaymentReverse(db))
	// 批量撤回收款（2026-12-25）：统一理由，逐笔按单条撤回口径处理并返回失败明细。
	api.POST("/rental/payments/batch-reverse", handlePaymentBatchReverse(db))
	api.GET("/rental/analytics", requireModule(db, ModuleAnalytics, PermView), handleAnalytics(db))
	api.GET("/rental/analytics/report", requireModule(db, ModuleAnalytics, PermView), handleAnalyticsReport(db))
}

func handleFeeItemList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 收费项目按台账各一套：列表只给本次请求可见台账的项目。
		// 无一台账可见时返回空数组，不 seed（避免建出「无主」的内置项目）。
		ledgerIDs := visibleLedgerIDs(c)
		if len(ledgerIDs) == 0 {
			response.Success(c, []FeeItem{})
			return
		}
		// 惰性 seed 默认落在写入目标台账（未指定 ledger_id 时为公共台账）。
		seedLedger := ledgerIDs[0]
		if writeLedger, ok := writeLedgerID(c); ok {
			seedLedger = writeLedger
		}
		if err := ensureFeeItems(db, seedLedger); err != nil {
			response.ErrorInternal(c, "初始化收费项目失败")
			return
		}
		items := make([]FeeItem, 0)
		q, _ := scopeLedger(db.Order("built_in DESC, sort ASC, id ASC"), c)
		q.Find(&items)
		response.Success(c, items)
	}
}

// feeItemRequest 新增/编辑入参。key 由服务端生成（内置项目 key 固定不可改）。
type feeItemRequest struct {
	Name          string  `json:"name" binding:"required"`
	Cycle         string  `json:"cycle"`
	DefaultAmount float64 `json:"default_amount"`
	Enabled       *bool   `json:"enabled"`
	// ReceiptHidden 单据不单列该项目（只影响单据展示，不影响账单金额与账单详情）。
	// 指针区分「不传」（编辑时不动）与「显式取消隐藏」。
	ReceiptHidden *bool `json:"receipt_hidden"`
	Sort          *int  `json:"sort"`
	// 生效月份窗口（issue #5 需求 6）。用指针区分「不传」与「传 0」：
	// 不传 = 保持原值（编辑时不动），传 0 = 显式改回不限。
	SeasonFromMonth *int `json:"season_from_month"`
	SeasonToMonth   *int `json:"season_to_month"`
}

// applySeason 把请求里的生效月份写进项目，并校验取值范围。
// 返回错误文案（空串=通过）。两个边界都不传时保持原值不变。
func applySeason(item *FeeItem, req *feeItemRequest) string {
	if req.SeasonFromMonth != nil {
		if !validSeasonMonth(*req.SeasonFromMonth) {
			return "供暖季起始月份应为 1-12，0 表示不限"
		}
		item.SeasonFromMonth = *req.SeasonFromMonth
	}
	if req.SeasonToMonth != nil {
		if !validSeasonMonth(*req.SeasonToMonth) {
			return "供暖季结束月份应为 1-12，0 表示不限"
		}
		item.SeasonToMonth = *req.SeasonToMonth
	}
	return ""
}

func handleFeeItemCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req feeItemRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请填写项目名称")
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			response.ErrorBadRequest(c, "项目名称不能为空")
			return
		}
		if isDepositLikeFeeName(name) {
			response.ErrorBadRequest(c, "押金请填写在租户档案的「押金」字段，不要新增为自定义收费项目，避免每月重复收取")
			return
		}
		cycle := normalizePayCycle(req.Cycle)
		// 新增项目落在写入目标台账；该台账的内置项目先补齐（幂等）。
		writeLedger, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		if err := ensureFeeItems(db, writeLedger); err != nil {
			response.ErrorInternal(c, "初始化收费项目失败")
			return
		}

		item := FeeItem{
			UserID:        currentUserID(c), // 录入人戳
			LedgerID:      writeLedger,      // 归属本次写入的台账
			Key:           "custom_" + strconv.FormatInt(time.Now().UnixNano(), 36),
			Name:          name,
			Kind:          feeKindFixed,
			Cycle:         cycle,
			DefaultAmount: round2(req.DefaultAmount),
			Enabled:       req.Enabled == nil || *req.Enabled,
			ReceiptHidden: req.ReceiptHidden != nil && *req.ReceiptHidden,
			Sort:          100,
		}
		if req.Sort != nil {
			item.Sort = *req.Sort
		}
		if msg := applySeason(&item, &req); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		if err := db.Create(&item).Error; err != nil {
			response.ErrorInternal(c, "创建收费项目失败")
			return
		}
		response.Success(c, item)
	}
}

func handleFeeItemUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, _ := strconv.Atoi(c.Param("id"))
		var item FeeItem
		// 收费项目按 ID 直取后必须校验台账归属：别的台账的项目不能改。
		if err := db.First(&item, id).Error; err != nil || !inLedgerScope(c, item.LedgerID) {
			response.ErrorNotFound(c, "收费项目不存在")
			return
		}
		if !requireLedgerWrite(db, c, item.LedgerID, ModuleBills, PermEdit) {
			return
		}
		var req feeItemRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "参数错误")
			return
		}
		if name := strings.TrimSpace(req.Name); name != "" {
			if isDepositLikeFeeName(name) {
				response.ErrorBadRequest(c, "押金请填写在租户档案的「押金」字段，不要新增为自定义收费项目，避免每月重复收取")
				return
			}
			item.Name = name
		}
		item.Cycle = normalizePayCycle(req.Cycle)
		item.DefaultAmount = round2(req.DefaultAmount)
		if req.Enabled != nil {
			item.Enabled = *req.Enabled
		}
		if req.ReceiptHidden != nil {
			item.ReceiptHidden = *req.ReceiptHidden
		}
		if req.Sort != nil {
			item.Sort = *req.Sort
		}
		if msg := applySeason(&item, &req); msg != "" {
			response.ErrorBadRequest(c, msg)
			return
		}
		if err := db.Save(&item).Error; err != nil {
			response.ErrorInternal(c, "保存收费项目失败")
			return
		}
		response.Success(c, item)
	}
}

func handleFeeItemDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, _ := strconv.Atoi(c.Param("id"))
		var item FeeItem
		// 同更新：越权项目一律按「不存在」处理（404 不泄漏存在性）。
		if err := db.First(&item, id).Error; err != nil || !inLedgerScope(c, item.LedgerID) {
			response.ErrorNotFound(c, "收费项目不存在")
			return
		}
		if !requireLedgerWrite(db, c, item.LedgerID, ModuleBills, PermFull) {
			return
		}
		if item.BuiltIn {
			response.ErrorBadRequest(c, "内置项目不可删除，可停用")
			return
		}
		if err := db.Delete(&item).Error; err != nil {
			response.ErrorInternal(c, "删除收费项目失败")
			return
		}
		response.Success(c, nil)
	}
}

// syncBillItems 把账单各项落成明细快照（先删后插，账单编辑后调用）。
// 内置六项从 bills 固定列生成；自定义 fixed 项目金额已在 ExtraAmount，
// 明细从传 入的 custom 行生成。
func syncBillItems(db *gorm.DB, bill *Bill, customs []BillItem) error {
	customs = withLegacyExtraBillItem(bill, customs)
	items := billBuiltInItems(db, *bill)
	items = append(items, customs...)
	if err := snapshotLedgerReceiptHidden(db, bill.LedgerID, items); err != nil {
		return fmt.Errorf("快照收据展示设置失败：%w", err)
	}
	// 明细重建只清本账单 + 本台账的旧行，不误删跨台账孤儿明细。
	dq := db.Where("bill_id = ?", bill.ID)
	if ledgerColumnReady(db, "bill_items") {
		dq = dq.Where("org_id = ?", bill.LedgerID)
	}
	if err := dq.Delete(&BillItem{}).Error; err != nil {
		return err
	}
	for i := range items {
		items[i].UserID = bill.UserID
		items[i].BillID = bill.ID
		// 明细继承账单台账：账单在哪个台账，明细就落在哪个台账。
		items[i].LedgerID = bill.LedgerID
	}
	if len(items) > 0 {
		return db.Create(&items).Error
	}
	return nil
}

// snapshotLedgerReceiptHidden 在明细落库前补一份台账级收据展示快照。租户特殊
// 费用已经带自己的非 nil 快照，不会被台账设置覆盖；没有对应 FeeItem 的明细
// 显式快照为 false，避免 GORM 在 SQLite 批量插入时为 nil 生成不支持的 DEFAULT。
func snapshotLedgerReceiptHidden(db *gorm.DB, ledgerID uint, items []BillItem) error {
	if db == nil || len(items) == 0 {
		return nil
	}
	fees := make([]FeeItem, 0)
	q := db.Model(&FeeItem{}).Select("key", "receipt_hidden")
	if ledgerColumnReady(db, "fee_items") {
		q = q.Where("org_id = ?", ledgerID)
	}
	if err := q.Find(&fees).Error; err != nil {
		return err
	}
	hiddenByKey := make(map[string]bool, len(fees))
	for _, fee := range fees {
		hiddenByKey[fee.Key] = fee.ReceiptHidden
	}
	for i := range items {
		if items[i].ReceiptHidden != nil {
			continue
		}
		value := hiddenByKey[items[i].FeeKey]
		items[i].ReceiptHidden = &value
	}
	return nil
}

// billAmountMeterDetail 是「按账单金额计费」时的计费说明：金额照官方账单，
// 但上期/本期读数与用量照旧列出，租户能核对用量（2026-12-15 粉丝群反馈）。
func billAmountMeterDetail(last, now float64, unit string, amount float64) string {
	return "读数 " + fmtAmount(last) + " → " + fmtAmount(now) + " " + unit +
		" · 用量 " + fmtAmount(usage(last, now)) + " " + unit +
		" · 按账单金额 " + fmtAmount(amount) + " 元"
}

// billBuiltInItems 由 bills 固定列生成内置六项明细（金额为 0 的项不生成，
// 让"该账单收哪些项目"一目了然）。
func billBuiltInItems(db *gorm.DB, b Bill) []BillItem {
	// 覆盖月数以账单自己的 coverage_start/end 为准（v0.7.9 起）：
	// 整单按周期出账时它是一整个缴费周期，而「月账单」永远只有 1 个月——
	// 用 PayCycle 反推会把月账单也标成"覆盖 3 个月"。coverage 缺失时回退周期。
	months := billCoveredMonths(b)
	covered := billCoverageText(b)
	items := make([]BillItem, 0, 6)
	if b.Rent > 0 {
		items = append(items, BillItem{FeeKey: feeKeyRent, Name: "租金", Kind: feeKindFixed,
			Amount: b.Rent, Cycle: b.PayCycle,
			Detail: billFixedItemDetail(b, covered, months, "")})
	}
	if normalizeWaterMode(b.WaterMode) == waterModeMonthly {
		if b.WaterFee > 0 {
			// 整单按周期出账时包月水费也按周期月数计，明细写清乘了几倍，
			// 房东核对时不用自己反推（2026-12-01 粉丝反馈）。
			detail := "包月 " + fmtAmount(b.WaterPrice) + " 元/月"
			if b.CycleBilling && months > 1 {
				detail = "包月 " + fmtAmount(b.WaterPrice) + " 元/月 × " +
					strconv.Itoa(months) + " 个月（" + covered + "）"
			}
			items = append(items, BillItem{FeeKey: feeKeyWater, Name: "水费（包月）", Kind: feeKindFixed,
				Amount: b.WaterFee, Cycle: b.PayCycle,
				Detail: detail})
		}
	} else if b.WaterFee > 0 {
		detail := "读数 " + fmtAmount(b.WaterLast) + " → " + fmtAmount(b.WaterNow) + " 吨 · 单价 " + fmtAmount(b.WaterPrice) + " 元/吨"
		if b.BillWaterAmount > 0 {
			// 按账单金额计费时，金额不按读数换算（阶梯价/附加费），但租户仍要能对上
			// 「上期、本期读数、用了多少」——2026-12-15 粉丝群反馈：PDF 账单里
			// 原来只剩一句「按账单金额 X 元（读数仅留存）」，把读数丢了。
			detail = billAmountMeterDetail(b.WaterLast, b.WaterNow, "吨", b.BillWaterAmount)
		}
		items = append(items, BillItem{FeeKey: feeKeyWater, Name: "水费", Kind: feeKindMeter,
			Amount: b.WaterFee, Cycle: payCycleMonthly, Detail: detail})
	}
	if b.ElecFee > 0 {
		detail := "读数 " + fmtAmount(b.ElecLast) + " → " + fmtAmount(b.ElecNow) + " 度 · 单价 " + fmtAmount(b.ElecPrice) + " 元/度"
		if b.ElecTou {
			// 峰谷分时：明细写清两路用量×单价，房东核对租户电费单时一眼能对上。
			detail = "峰 " + fmtAmount(b.ElecPeakLast) + "→" + fmtAmount(b.ElecPeakNow) +
				" 度 ×" + fmtAmount(b.ElecPeakPrice) +
				" · 谷 " + fmtAmount(b.ElecValleyLast) + "→" + fmtAmount(b.ElecValleyNow) +
				" 度 ×" + fmtAmount(b.ElecValleyPrice) +
				" · 合计 " + fmtAmount(b.ElecLast) + "→" + fmtAmount(b.ElecNow) + " 度"
		}
		if b.BillElecAmount > 0 {
			if b.ElecTou {
				detail += " · 按账单金额 " + fmtAmount(b.BillElecAmount) + " 元"
			} else {
				detail = billAmountMeterDetail(b.ElecLast, b.ElecNow, "度", b.BillElecAmount)
			}
		}
		items = append(items, BillItem{FeeKey: feeKeyElec, Name: "电费", Kind: feeKindMeter,
			Amount: b.ElecFee, Cycle: payCycleMonthly,
			Detail: detail})
	}
	if b.GasFee > 0 {
		detail := "读数 " + fmtAmount(b.GasLast) + " → " + fmtAmount(b.GasNow) + " 方 · 单价 " + fmtAmount(b.GasPrice) + " 元/方"
		if b.BillGasAmount > 0 {
			detail = billAmountMeterDetail(b.GasLast, b.GasNow, "方", b.BillGasAmount)
		}
		items = append(items, BillItem{FeeKey: feeKeyGas, Name: "燃气费", Kind: feeKindMeter,
			Amount: b.GasFee, Cycle: payCycleMonthly,
			Detail: detail})
	}
	if b.SanitationFee > 0 {
		items = append(items, BillItem{FeeKey: feeKeySanitation, Name: "卫生费", Kind: feeKindFixed,
			Amount: b.SanitationFee, Cycle: b.PayCycle,
			Detail: billFixedItemDetail(b, covered, months, "")})
	}
	if b.ManagementFee > 0 {
		items = append(items, BillItem{FeeKey: feeKeyManagement, Name: "管理费", Kind: feeKindFixed,
			Amount: b.ManagementFee, Cycle: b.PayCycle,
			Detail: billFixedItemDetail(b, covered, months, "")})
	}
	// 押金：只在首张账单上出现一次（判定见 firstBillDeposit），明细里单列一项，
	// 让房东一眼看出"这笔钱是押金、要退"，而不是混在租金里。
	if b.DepositFee > 0 {
		// 押金细分（issue #9）：租户填了明细就逐笔列（租房押金/钥匙押金/…），
		// 没填明细时保持原来一行「押金」。多笔用 deposit:1、deposit:2 做 fee_key，
		// 因为 (bill_id, fee_key) 唯一，不能都叫 deposit。
		items = append(items, depositBillItems(db, b)...)
	}
	return items
}

// depositBillItems 押金的账单明细行（issue #9）。
//
// 逐笔展示的前提是「明细合计 == 账单押金」，否则说明明细与合计不同步
// （例如老数据只有合计、或房东后来改了合计没动明细），这时退回单行显示，
// 宁可少展示也不能让明细之和对不上账单金额。
func depositBillItems(db *gorm.DB, b Bill) []BillItem {
	// 明细只认账单快照：之后改租户明细不能改变历史账单的拆行。
	itemsSnapshot := b.DepositItems
	if len(itemsSnapshot) == 0 {
		return []BillItem{{FeeKey: feeKeyDeposit, Name: "押金", Kind: feeKindFixed,
			Amount: b.DepositFee, Cycle: payCycleMonthly,
			Detail: "入住押金，退租时结算退还"}}
	}
	if diff := depositItemsTotal(itemsSnapshot) - b.DepositFee; diff > feeTolerance || diff < -feeTolerance {
		return []BillItem{{FeeKey: feeKeyDeposit, Name: "押金", Kind: feeKindFixed,
			Amount: b.DepositFee, Cycle: payCycleMonthly,
			Detail: "入住押金，退租时结算退还"}}
	}
	out := make([]BillItem, 0, len(itemsSnapshot))
	for i, it := range itemsSnapshot {
		if it.Amount <= 0 {
			continue
		}
		name := it.Name
		if name == "" {
			name = "押金"
		}
		out = append(out, BillItem{
			FeeKey: fmt.Sprintf("%s:%d", feeKeyDeposit, i+1),
			Name:   name, Kind: feeKindFixed, Amount: round2(it.Amount), Cycle: payCycleMonthly,
			Detail: "入住押金，退租时结算退还",
		})
	}
	if len(out) == 0 {
		return []BillItem{{FeeKey: feeKeyDeposit, Name: "押金", Kind: feeKindFixed,
			Amount: b.DepositFee, Cycle: payCycleMonthly, Detail: "入住押金，退租时结算退还"}}
	}
	return out
}

// billCoveredMonths 账单实际覆盖的月数：优先按 coverage_start/coverage_end 算，
// 两个字段缺失（老库未回填）时回退到开票快照的缴费周期月数。
func billCoveredMonths(b Bill) int {
	// 锚点模式的 coverage 是具体日期，不能再用 YYYY-MM 的 monthsBetween（会把
	// 2026-11-15 当月份解析失败，最后误算成 1 个月）。周期月数以开票快照为准。
	if len(b.CoverageStart) == 10 && len(b.CoverageEnd) == 10 {
		return cycleMonths(b.PayCycle)
	}
	if b.CoverageStart != "" && b.CoverageEnd != "" {
		if n := monthsBetween(b.CoverageStart, b.CoverageEnd) + 1; n > 0 {
			return n
		}
	}
	return cycleMonths(b.PayCycle)
}

// billCoverageText 账单覆盖区间文案：新数据用具体日期，老数据保持 YYYY-MM 兼容。
func billCoverageText(b Bill) string {
	if len(b.CoverageStart) == 10 && len(b.CoverageEnd) == 10 {
		return b.CoverageStart + " ~ " + b.CoverageEnd
	}
	return coveredPeriodText(b.Period, b.PayCycle)
}

// billFixedItemDetail 固定费项目明细：锚点账期直接显示真实日期区间，
// 不再套用自然月的「单月 / 2026-10 ~ 2026-12」文案。
func billFixedItemDetail(b Bill, covered string, months int, extra string) string {
	if len(b.CoverageStart) == 10 && len(b.CoverageEnd) == 10 {
		if extra != "" {
			return covered + " · " + extra
		}
		return covered
	}
	return coveredItemDetail(covered, months, extra)
}

// coveredItemDetail 固定费项目的覆盖区间说明（月付=单月，多月=覆盖月份区间）。
func coveredItemDetail(covered string, months int, extra string) string {
	if months > 1 {
		if extra != "" {
			return covered + " · " + extra
		}
		return covered
	}
	if extra != "" {
		return extra
	}
	return "单月"
}

func fmtAmount(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

// customBillItems 按启用的自定义 fixed 项目生成账单明细行（金额按项目自身
// 周期与到期情况计：周期覆盖 N 个月的项目到期时收 N 个月，月付每月收）。
// 项目只在账单所属台账内取：别台账的自定义项目不能并入本台账的账单。
// 租户勾选排除的项目（该房生效的"不参与计费项目"）不并入。
//
// 周期取值：项目自身 Cycle 经 normalizePayCycle 归一（写库时已 parse 过），
// 四周期 monthly/quarterly/semiannual/annual 全部支持，未知值兜底为月付。
// 锚点按**项目自己**的收费历史判断（customItemAnchorDue），不借用房间固定费
// 的锚点：房间可能月付，而项目是半年付/年付。
func customBillItems(db *gorm.DB, room *Room, period string) ([]BillItem, float64, error) {
	// 优先级：账单显式 extra_items（在 resolveBillCustoms 中处理） > 租户特殊费用
	// > 台账 FeeItem。租户费用按 key 追加；同名 key 抑制台账默认，即使租户
	// 记录当前停用或不在窗口内，也不能让台账默认费用偷偷补回来。
	tenants, err := billPeriodTenantsChecked(db, room, period)
	if err != nil {
		return nil, 0, err
	}
	hasBuiltinDeposit := false
	for _, tenant := range tenants {
		if tenant.Deposit > 0 {
			hasBuiltinDeposit = true
			break
		}
	}
	tenantItems, tenantExtra, tenantKeys, err := tenantSpecialBillItemsForTenants(db, room, period, tenants)
	if err != nil {
		return nil, 0, err
	}
	items := make([]BillItem, 0)
	excluded := excludedFeeSet(billExcludedFeesForTenants(tenants))
	// 各项目最近一次收费账期一次取好（判锚点用，避免 N+1）；全是月付项目时
	// 用不上，仍查一次也无妨（单房多条明细，代价可控）。
	lastByKey, err := customItemLastPeriods(db, room)
	if err != nil {
		return nil, 0, fmt.Errorf("查询费用收费历史失败")
	}
	feeItems, err := enabledCustomFeeItems(db, room.LedgerID)
	if err != nil {
		return nil, 0, fmt.Errorf("查询台账收费项目失败")
	}
	var extra float64
	for _, fi := range feeItems {
		// 存量兼容：内置押金上线前，房东常自行添加名为「押金」的月付项目。
		// 有内置押金时完全跳过旧项目；没有内置押金时也只在该房第一次出现，
		// 不能再按周期重复收。历史账单明细是快照，编辑历史账单不受影响。
		if isDepositLikeFeeName(fi.Name) && (hasBuiltinDeposit || strings.TrimSpace(lastByKey[fi.Key]) != "") {
			continue
		}
		if tenantKeys[fi.Key] {
			continue // 同名租户特殊费用优先（含停用/窗口外的抑制语义）
		}
		if excluded[fi.Key] {
			continue // 租户不参与该项目，本期不收
		}
		// 生效月份窗口（issue #5 需求 6）：窗口外本期不收，例如取暖费只在供暖季出账。
		//
		// **必须在判周期锚点之前跳过**：窗口外的月份不算"这个月收过该项目"，
		// 否则锚点会被这些月份推进，窗口一开反而要多等一个周期才收得上来。
		if !feeItemInSeason(fi, period) {
			continue
		}
		months := cycleMonths(fi.Cycle) // 月付 1、季付 3、半年付 6、年付 12
		if months > 1 && !customItemAnchorDue(lastByKey, fi.Key, period, months) {
			// 多月项目按自身周期锚点判断到期（月付房里不会因每月都有
			// 租金账单而每月重复收 N 个月，也不会收了首期后再无下期）。
			continue // 未到期，本期不收
		}
		amount, err := feeChargeAmount(fi.DefaultAmount, months)
		if err != nil {
			return nil, 0, fmt.Errorf("台账收费项目 %s 金额无效：%w", fi.Key, err)
		}
		if amount <= 0 {
			continue
		}
		covered := coveredPeriodText(period, fi.Cycle)
		detail := coveredItemDetail(covered, months, "自定义项目")
		// 有生效月份窗口的项目，把「几月到几月」写进明细，房东核对账时不用再去翻项目设置。
		if season := seasonRangeText(fi); season != "" {
			detail += " · 仅 " + season + " 收取"
		}
		hidden := fi.ReceiptHidden
		items = append(items, BillItem{
			FeeKey: fi.Key, Name: fi.Name, Kind: feeKindFixed,
			Amount: amount, Cycle: fi.Cycle,
			Detail: detail, ReceiptHidden: &hidden,
		})
		extra, err = addFeeAmount(extra, amount)
		if err != nil {
			return nil, 0, fmt.Errorf("台账收费项目累计金额无效：%w", err)
		}
	}
	items = append(items, tenantItems...)
	extra, err = addFeeAmount(extra, tenantExtra)
	if err != nil {
		return nil, 0, fmt.Errorf("账单自定义费用累计金额无效：%w", err)
	}
	return items, extra, nil
}

// normalizeBillExtraItems 把本单显式自定义费用转成明细快照。传了 extra_items 就
// 完全替换默认自定义项目（空数组 = 本单不收默认自定义费），未传才走旧逻辑。
func normalizeBillExtraItems(items []billExtraItem, excluded map[string]bool) ([]BillItem, float64, error) {
	out := make([]BillItem, 0, len(items))
	seen := make(map[string]bool, len(items))
	var total float64
	for i, item := range items {
		key := strings.TrimSpace(item.Key)
		if key == "" {
			key = fmt.Sprintf("extra_%d", i+1)
		}
		if isReservedBillExtraKey(key) {
			return nil, 0, fmt.Errorf("extra_items 不能使用内置或内部保留 key：%s", key)
		}
		if seen[key] {
			return nil, 0, fmt.Errorf("extra_items key 重复：%s", key)
		}
		seen[key] = true
		if math.IsNaN(item.Amount) || math.IsInf(item.Amount, 0) {
			return nil, 0, fmt.Errorf("extra_items 金额必须是有限数字")
		}
		if excluded[key] {
			continue
		}
		direction := strings.ToLower(strings.TrimSpace(item.Direction))
		if direction != "" && direction != billExtraDirectionAdd && direction != billExtraDirectionSubtract {
			return nil, 0, fmt.Errorf("extra_items 的加减方向无效：%s", item.Direction)
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = "其他费用"
		}
		cycle := parsePayCycle(strings.TrimSpace(item.Cycle))
		if cycle == "" {
			cycle = payCycleMonthly
		}
		// direction=subtract 把正数金额记为负数；不传 direction 时沿用 amount
		// 正负号（允许直接传负数做减项，兼容绕过界面的调用方）。
		signedInput := item.Amount
		if direction == billExtraDirectionSubtract {
			signedInput = -math.Abs(item.Amount)
		}
		amount, err := feeChargeAmount(math.Abs(signedInput), 1)
		if err != nil {
			return nil, 0, fmt.Errorf("extra_items 金额无效：%w", err)
		}
		if signedInput < 0 {
			amount = -amount
		}
		detail := strings.TrimSpace(item.Detail)
		if detail == "" {
			if amount < 0 {
				detail = "本单自定义减项"
			} else {
				detail = "本单自定义费用"
			}
		}
		out = append(out, BillItem{FeeKey: key, Name: name, Kind: feeKindFixed, Amount: amount, Detail: detail, Cycle: cycle})
		total, err = addFeeAmount(total, amount)
		if err != nil {
			return nil, 0, fmt.Errorf("extra_items 累计金额无效：%w", err)
		}
	}
	return out, total, nil
}

// isReservedBillExtraKey 判断 key 是否属于账单/收款内部使用的保留空间。
// 显式自定义费用只能新增业务项目，不能伪装成押金、自定义订单来源、
// 自定义表或收款尾差，否则会与系统生成明细撞键或污染对账口径。
// legacy_extra 是前端回填的「历史自定义费用」占位行，它本来就是让房东继续
// 编辑的普通减/加项，不能被当成保留 key 拒掉（2026-12-20 粉丝截图回归）。
func isReservedBillExtraKey(key string) bool {
	switch key {
	case feeKeyRent, feeKeyWater, feeKeyElec, feeKeyGas, feeKeySanitation, feeKeyManagement,
		feeKeyDeposit, feeKeyUnallocated, "__rounding__":
		return true
	}
	return strings.HasPrefix(key, "deposit:") ||
		strings.HasPrefix(key, "custom-order-source:") ||
		strings.HasPrefix(key, "custom_meter_") ||
		strings.HasPrefix(key, "__")
}

// isSystemGeneratedBillItemKey 判断明细 key 是否由系统建账时自动生成、
// 不属于「本单自定义费用」的编辑范围（自定义表费用、合并欠账来源等）。
// 编辑账单提交 extra_items 时这些行不会由前端回传，必须从原明细原样保留
// 并继续计入 extra_amount；否则带自定义表的账单保存时要么被保留 key 校验
// 拒绝，要么丢掉自定义表金额（2026-12-20 粉丝截图：custom_meter_1）。
func isSystemGeneratedBillItemKey(key string) bool {
	return strings.HasPrefix(key, "custom_meter_") ||
		strings.HasPrefix(key, "custom-order-source:") ||
		strings.HasPrefix(key, "__")
}

// systemGeneratedBillItems 从已有非内置明细中挑出系统生成的行，编辑时原样保留。
func systemGeneratedBillItems(existing []BillItem) []BillItem {
	out := make([]BillItem, 0)
	for _, it := range existing {
		if isSystemGeneratedBillItemKey(it.FeeKey) {
			out = append(out, it)
		}
	}
	return out
}

// existingCustomBillItems 读取账单当前的非内置明细，供编辑/预览在未传
// extra_items 时保留原自定义项目，不被房间当前默认项目重算覆盖。
func existingCustomBillItems(db *gorm.DB, bill *Bill) ([]BillItem, error) {
	items := make([]BillItem, 0)
	q := db.Where("bill_id = ?", bill.ID)
	if ledgerColumnReady(db, "bill_items") {
		q = q.Where("org_id = ?", bill.LedgerID)
	}
	if err := q.Order("id ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	out := make([]BillItem, 0, len(items))
	for _, item := range items {
		if !isBuiltInBillFeeKey(item.FeeKey) {
			out = append(out, item)
		}
	}
	return out, nil
}

func isBuiltInBillFeeKey(key string) bool {
	switch key {
	case feeKeyRent, feeKeyWater, feeKeyElec, feeKeyGas, feeKeySanitation, feeKeyManagement, feeKeyDeposit:
		return true
	default:
		return strings.HasPrefix(key, "deposit:")
	}
}

// withLegacyExtraBillItem 在历史账单没有任何自定义明细、但 extra_amount 仍
// 大于 0 时补一条占位明细。正常账单与已有自定义明细的账单不受影响。
func withLegacyExtraBillItem(bill *Bill, items []BillItem) []BillItem {
	if bill == nil || bill.ExtraAmount <= feeTolerance {
		return items
	}
	for _, item := range items {
		if !isBuiltInBillFeeKey(item.FeeKey) {
			return items
		}
	}
	return append(items, legacyExtraBillItem(bill))
}

func legacyExtraBillItem(bill *Bill) BillItem {
	return BillItem{
		FeeKey: legacyExtraFeeKey,
		Name:   "历史自定义费用",
		Kind:   feeKindFixed,
		Amount: round2(bill.ExtraAmount),
		Detail: "历史账单未留存费用明细，按原金额保留",
		Cycle:  payCycleMonthly,
	}
}

// seasonRangeText 把生效月份窗口渲染成「11–3 月」这样的短文案；不限时返回空串。
func seasonRangeText(fi FeeItem) string {
	from, to := fi.SeasonFromMonth, fi.SeasonToMonth
	switch {
	case from == 0 && to == 0:
		return ""
	case from == 0:
		return fmt.Sprintf("1–%d 月", to)
	case to == 0:
		return fmt.Sprintf("%d–12 月", from)
	case from == to:
		return fmt.Sprintf("%d 月", from)
	default:
		return fmt.Sprintf("%d–%d 月", from, to)
	}
}

// paymentRow 收款流水 + 账单快照字段。列表与导出共用同一投影，避免两端字段漂移。
type paymentRow struct {
	Payment
	RoomNo     string `json:"room_no"`
	TenantName string `json:"tenant_name"`
	Period     string `json:"period"`
}

const paymentExportMaxRows = 10000

var paymentExportHeader = []string{"收款时间", "房号", "租户", "账期", "缴费明细", "入账金额（元）", "实收金额（元）", "收款方式", "收款人", "凭证张数", "备注", "收款状态", "撤回时间", "撤回理由", "撤回人"}

// buildPaymentQuery 集中收款列表/导出的筛选与台账范围，确保「列表看到什么，导出就是什么」。
func buildPaymentQuery(db *gorm.DB, c *gin.Context) (*gorm.DB, bool) {
	from := strings.TrimSpace(c.Query("period_from"))
	to := strings.TrimSpace(c.Query("period_to"))
	keyword := strings.TrimSpace(c.Query("keyword"))
	roomID := utils.Atoi(c.Query("room_id"), 0)

	query := db.Table("payments").
		Select("payments.*, bills.room_no as room_no, bills.tenant_name as tenant_name, bills.period as period").
		Joins("LEFT JOIN bills ON bills.id = payments.bill_id")
	// v0.6.0：流水按台账隔离。收款自身有 ledger_id；账单快照列再限定一次，
	// 免得孤儿流水（历史脏数据）把别台账的房号/租户名带出来。
	ledgerIDs := visibleLedgerIDs(c)
	if len(ledgerIDs) == 0 {
		return query, true
	}
	query = query.Where("payments.org_id IN ?", ledgerIDs).
		Where("(payments.bill_id = 0 OR bills.org_id IN ?)", ledgerIDs)
	if from != "" {
		query = query.Where("payments.paid_at >= ?", from+"-01 00:00:00")
	}
	if to != "" {
		query = query.Where("payments.paid_at < ?", addMonths(to, 1)+"-01 00:00:00")
	}
	if keyword != "" {
		like := "%" + keyword + "%"
		query = query.Where("(bills.room_no LIKE ? OR bills.tenant_name LIKE ? OR payments.note LIKE ? OR payments.payee LIKE ?)", like, like, like, like)
	}
	if roomID > 0 {
		// 直收款（bill_id=0）不挂房源，按房源筛选时自然排除
		query = query.Where("bills.room_id = ?", roomID)
	}

	// 收款方式（2026-12-13 粉丝需求）：只认白名单里的值，认不出就不筛。
	if raw := strings.TrimSpace(c.Query("pay_method")); raw != "" {
		if key, msg := normalizePaymentMethod(raw); msg == "" {
			query = query.Where("payments.pay_method = ?", key)
		}
	}

	query = applyRoomDimensionFilters(db, c, query, "bills.room_id")
	return query, false
}

// paymentListOrder 只允许白名单字段参与排序；默认保持旧的收款时间倒序。
func paymentListOrder(c *gin.Context) string {
	return buildListOrder(map[string]string{
		"paid_at":     "payments.paid_at",
		"room_no":     "bills.room_no",
		"tenant_name": "bills.tenant_name",
		"period":      "bills.period",
		"amount":      "payments.amount",
		"created_at":  "payments.created_at",
	}, "payments.paid_at DESC, payments.id DESC", "payments.id DESC", c.Query("sort"), c.Query("order"))
}

// handlePaymentList 收款流水（默认时间倒序，可选表头排序 + 月份区间筛选），带账单快照字段。
func handlePaymentList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, pageSize := utils.NormalizePage(utils.Atoi(c.Query("page"), 1), utils.Atoi(c.Query("pageSize"), 20))
		query, empty := buildPaymentQuery(db, c)
		if empty {
			response.SuccessPage(c, []gin.H{}, 0, page, pageSize)
			return
		}

		var total int64
		if err := query.Count(&total).Error; err != nil {
			response.ErrorInternal(c, "查询收款记录失败")
			return
		}
		rows := make([]paymentRow, 0)
		if err := query.Order(paymentListOrder(c)).
			Offset(utils.Offset(page, pageSize)).Limit(pageSize).Find(&rows).Error; err != nil {
			response.ErrorInternal(c, "查询收款记录失败")
			return
		}
		// 明细 JSON 解析成结构化 items 供前端直接渲染；同时带出实收、收款方式与凭证数，
		// 让收款记录页不用为每行再发一次凭证请求。
		ids := make([]uint, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		counts := paymentVoucherCounts(db, ids)
		basis := paymentStatBasisFromRequest(db, c)
		result := make([]gin.H, 0, len(rows))
		for _, row := range rows {
			result = append(result, gin.H{
				"id": row.ID, "bill_id": row.BillID, "paid_at": row.PaidAt, "created_at": row.CreatedAt,
				"amount": row.Amount, "note": row.Note,
				"actual_amount":    paymentActualOf(row.Amount, row.ActualAmount),
				"actual_filled":    row.ActualAmount > 0,
				"pay_method":       row.PayMethod,
				"pay_method_label": paymentMethodLabel(row.PayMethod),
				"payee":            row.Payee,
				"reversed_at":      row.ReversedAt,
				"reverse_reason":   row.ReverseReason,
				"reversed_by_name": row.ReversedByName,
				"voucher_count":    counts[row.ID],
				"items":            paymentItems(row.Items),
				"room_no":          row.RoomNo, "tenant_name": row.TenantName, "period": row.Period,
			})
		}
		// 全量合计（不是本页）：按当前筛选条件一次聚合，口径由 basis 决定。
		sumQuery, sumEmpty := buildPaymentQuery(db, c)
		sumPaid, sumActual := 0.0, 0.0
		if !sumEmpty {
			// 已撤回的收款留痕展示，但不计入任何合计/统计。
			sumQuery = sumQuery.Where("payments.reversed_at IS NULL")
			var sums struct {
				Paid   float64 `gorm:"column:paid"`
				Actual float64 `gorm:"column:actual"`
			}
			if err := sumQuery.Select("COALESCE(SUM(payments.amount), 0) as paid, COALESCE(SUM(CASE WHEN payments.actual_amount > 0 THEN payments.actual_amount ELSE payments.amount END), 0) as actual").Scan(&sums).Error; err != nil {
				response.ErrorInternal(c, "统计收款合计失败")
				return
			}
			sumPaid, sumActual = round2(sums.Paid), round2(sums.Actual)
		}
		response.Success(c, gin.H{
			"items":    result,
			"total":    total,
			"page":     page,
			"pageSize": pageSize,
			"summary": gin.H{
				"basis":        basis,
				"paid":         sumPaid,
				"actual":       sumActual,
				"basis_amount": pickBasisAmount(basis, sumPaid, sumActual),
			},
		})
	}
}

// paymentItemsText 把项目分摊 JSON 拍平成 CSV 单元格；历史未分摊收款保留可读说明。
func paymentItemsText(items []PaymentItem, formatter meterDisplayFormatter) string {
	if len(items) == 0 {
		return "未按项目分摊（历史收款）"
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = "未命名项目"
		}
		parts = append(parts, fmt.Sprintf("%s %s 元", name, formatter.exportAmount(item.Amount)))
	}
	return strings.Join(parts, "；")
}

// handlePaymentExport 只读导出全部匹配的收款记录（CSV），筛选与列表共用 buildPaymentQuery。
func handlePaymentExport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		rows := [][]string{paymentExportHeader}
		query, empty := buildPaymentQuery(db, c)
		// 勾选导出（2026-12-10 用户要求所有数据列表支持勾选）：传 ids 只导勾选的收款记录。
		selectedIDs, hasIDs, idErr := parseTenantExportIDs(c.Query("ids"))
		if idErr != nil {
			response.ErrorBadRequest(c, idErr.Error())
			return
		}
		if hasIDs && !empty {
			query = query.Where("payments.id IN ?", selectedIDs)
		}
		if empty {
			writeExportRows(c, rows, "租房管理-收款记录", c.Query("format"))
			return
		}

		payments := make([]paymentRow, 0)
		// 与其它导出一致限制单次行数，避免超大库把内存拉爆；排序在截断前完成。
		if err := query.Order(paymentListOrder(c)).Limit(paymentExportMaxRows).Find(&payments).Error; err != nil {
			response.ErrorInternal(c, "导出收款记录失败")
			return
		}
		formatter := loadMeterDisplayFormatter(db)
		exportIDs := make([]uint, 0, len(payments))
		for _, row := range payments {
			exportIDs = append(exportIDs, row.ID)
		}
		counts := paymentVoucherCounts(db, exportIDs)
		for _, row := range payments {
			paidAt := ""
			if !row.PaidAt.IsZero() {
				paidAt = row.PaidAt.Format("2006-01-02 15:04:05")
			}
			reversedState, reversedAt := "有效", ""
			if row.ReversedAt != nil {
				reversedState = "已撤回"
				reversedAt = row.ReversedAt.Format("2006-01-02 15:04:05")
			}
			rows = append(rows, []string{
				paidAt, row.RoomNo, row.TenantName, row.Period,
				paymentItemsText(paymentItems(row.Items), formatter),
				formatter.exportAmount(row.Amount),
				formatter.exportAmount(paymentActualOf(row.Amount, row.ActualAmount)),
				paymentMethodLabel(row.PayMethod),
				row.Payee,
				fmt.Sprintf("%d", counts[row.ID]),
				row.Note,
				reversedState, reversedAt, row.ReverseReason, row.ReversedByName,
			})
		}
		writeExportRows(c, rows, "租房管理-收款记录", c.Query("format"))
	}
}

// handleAnalytics 统计分析：近 N 月应收/实收、项目收入构成、收缴率。
func handleAnalytics(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		months := utils.Atoi(c.Query("months"), 12)
		if months < 3 {
			months = 3
		}
		if months > 24 {
			months = 24
		}
		start := addMonths(currentPeriodStr(), -(months-1)) + "-01"

		// v0.6.0：统计分析按台账隔离，所有聚合都限定在本次请求的可见台账内。
		ledgerIDs := visibleLedgerIDs(c)
		if len(ledgerIDs) == 0 {
			response.Success(c, gin.H{
				"series": []gin.H{}, "items": []gin.H{},
				"summary": gin.H{"billed": 0, "received": 0, "arrears": 0, "rate": 0, "basis": paymentStatBasisFromRequest(db, c)},
			})
			return
		}
		failAnalytics := func(where string, err error) bool {
			if err == nil {
				return false
			}
			logger.Error("rental: 统计分析查询失败 %s: %v", where, err)
			response.ErrorInternal(c, "统计分析查询失败")
			return true
		}

		// 月度应收（按账期）与实收（按收款时间）。
		type monthRow struct {
			Period string  `json:"period"`
			Billed float64 `json:"billed"`
		}
		billedRows := make([]monthRow, 0)
		if failAnalytics("monthly_billed", activeBillScope(db.Model(&Bill{})).Select("period, SUM(total_amount) as billed").
			Where("period >= ?", start[:7]).
			Where("org_id IN ?", ledgerIDs).
			Group("period").Order("period ASC").Scan(&billedRows).Error) {
			return
		}

		type paidRow struct {
			Month string  `json:"month"`
			Paid  float64 `json:"paid"`
		}
		paidRows := make([]paidRow, 0)
		// 已转移来源单的历史收款退出活跃口径，否则合并单会同时继承来源欠款
		//又与历史收款重复比较，出现收缴率超过 100%。bill_id=0 的独立收款保留。
		activeBills := activeBillScope(db.Model(&Bill{})).Select("id")
		// 统计口径：默认按入账金额（与历史报表一致）；切到实收后按实际到手金额，
		// 未填实收的老流水自动回落到入账金额，因此两种口径的合计差额就是抹零/短款。
		basis := paymentStatBasisFromRequest(db, c)
		if failAnalytics("monthly_paid", db.Model(&Payment{}).Select("strftime('%Y-%m', paid_at) as month, SUM("+paymentAmountExpr(basis)+") as paid").
			Where("paid_at >= ?", start).
			Where("org_id IN ?", ledgerIDs).
			Where("reversed_at IS NULL").
			Where("(bill_id = 0 OR bill_id IN (?))", activeBills).
			Group("month").Order("month ASC").Scan(&paidRows).Error) {
			return
		}

		paidByMonth := map[string]float64{}
		for _, r := range paidRows {
			paidByMonth[r.Month] = r.Paid
		}
		billedByMonth := map[string]float64{}
		for _, r := range billedRows {
			billedByMonth[r.Period] = r.Billed
		}

		series := make([]gin.H, 0, months)
		var sumBilled, sumReceived float64
		for i := months - 1; i >= 0; i-- {
			period := addMonths(currentPeriodStr(), -i)
			billed := round2(billedByMonth[period])
			received := round2(paidByMonth[period])
			sumBilled = round2(sumBilled + billed)
			sumReceived = round2(sumReceived + received)
			series = append(series, gin.H{"period": period, "billed": billed, "received": received})
		}

		// 项目收入构成：区间内账单明细按项目汇总。
		type itemRow struct {
			Name   string  `json:"name"`
			Amount float64 `json:"amount"`
		}
		itemRows := make([]itemRow, 0)
		activeBillIDs := activeBillScope(db.Model(&Bill{})).Select("id").
			Where("period >= ? AND org_id IN ?", start[:7], ledgerIDs)
		if failAnalytics("item_income", db.Table("bill_items").Select("name, SUM(amount) as amount").
			Where("bill_id IN (?)", activeBillIDs).
			Group("name").Order("amount DESC").Scan(&itemRows).Error) {
			return
		}

		// 当前欠缴总额（可见台账内的未结净额）。
		//
		// 口径与总览一致（见 stats.go 的说明）：对**全部账单**求和再相减，
		// 让「多交顺延」的超收能冲减前面的欠缴。若按 status<>paid 过滤，
		// 多收的那张单会被排除，导致明明已抵扣完还显示欠款。
		//
		// 未开启结转的台账没有超收，两种算法等价，对老用户零影响。
		var totals struct {
			Billed float64
			Paid   float64
		}
		if failAnalytics("summary_totals", activeBillScope(db.Model(&Bill{})).Where("org_id IN ?", ledgerIDs).
			Select("COALESCE(SUM(total_amount), 0) as billed, COALESCE(SUM(paid_amount), 0) as paid").
			Scan(&totals).Error) {
			return
		}
		billedAll, paidAll := totals.Billed, totals.Paid
		arrears := round2(billedAll - paidAll)
		if arrears < 0 {
			arrears = 0 // 净多收：欠缴额最小为 0，不显示负数欠款
		}

		rate := 0.0
		if sumBilled > 0 {
			rate = round2(sumReceived / sumBilled * 100)
		}
		response.Success(c, gin.H{
			"series": series,
			"items":  itemRows,
			"summary": gin.H{
				"billed": sumBilled, "received": sumReceived,
				"arrears": arrears, "rate": rate,
				// basis 回给前端，切换下拉要显示当前用的是哪个口径。
				"basis": basis,
			},
		})
	}
}

// currentPeriodStr 当前月份 YYYY-MM。
func currentPeriodStr() string {
	return time.Now().Format("2006-01")
}

// registerFeeModels 注册新表并执行数据迁移（历史收款/明细回填）。
func registerFeeModels() {
	database.RegisterModels(&FeeItem{}, &BillItem{}, &Payment{})

	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.3.0",
		Name:    "rental_fee_items_payments",
		Upgrade: func(db *gorm.DB) error {
			// 历史收款入流水（只跑一次：升级按版本记录）。升级前收款只有总额，
			// 未按项目分摊，Items 记空数组，账单层面仍正确。
			var paidCount int64
			db.Model(&Bill{}).Where("paid_amount > ?", 0).Count(&paidCount)
			if paidCount > 0 {
				var payCount int64
				db.Model(&Payment{}).Count(&payCount)
				if payCount == 0 {
					bills := make([]Bill, 0)
					db.Where("paid_amount > ?", 0).Find(&bills)
					for i := range bills {
						paidAt := bills[i].CreatedAt
						if bills[i].PaidAt != nil {
							paidAt = *bills[i].PaidAt
						}
						db.Create(&Payment{
							UserID: bills[i].UserID, BillID: bills[i].ID,
							PaidAt: paidAt, Amount: bills[i].PaidAmount,
							Items: "[]", Note: "历史收款（升级前登记）",
						})
					}
				}
			}
			// 存量账单回填费用明细。
			var itemCount int64
			db.Model(&BillItem{}).Count(&itemCount)
			if itemCount == 0 {
				bills := make([]Bill, 0)
				db.Find(&bills)
				for i := range bills {
					if err := syncBillItems(db, &bills[i], nil); err != nil {
						return err
					}
				}
			}
			return nil
		},
	})

	// 0.6.14：收费项目的「单据显示」开关，以及内置项目停用真正生效（0.6.13 粉丝反馈）。
	//
	// 只做加法：
	//   - fee_items 补 receipt_hidden 列（AutoMigrate 已加），默认 false = 照旧显示；
	//   - bills 补 disabled_fees 列（同样是 AutoMigrate 加），默认空 = 没有任何停用项。
	//
	// **存量数据一行不动**：老账单的金额、明细与单据显示与升级前完全一致。
	// 新列的回填没有业务含义（false / 空 JSON 就是升级前的口径），因此这里只做
	// NEW 列的空值兜底，避免老库读出 NULL 让 JSON 反序列化失败。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.6.14",
		Name:    "rental_fee_item_receipt_hidden",
		Upgrade: func(db *gorm.DB) error {
			if err := db.Exec("UPDATE fee_items SET receipt_hidden = 0 WHERE receipt_hidden IS NULL").Error; err != nil {
				return err
			}
			if err := db.Exec("UPDATE bills SET disabled_fees = '[]' WHERE disabled_fees IS NULL").Error; err != nil {
				return err
			}
			// 内置项目的 enabled 列在更早的版本里没有 default 兜底，老库可能读出 NULL；
			// NULL 会被 GORM 当成 false，等于把全部内置项目判成「已停用」——
			// 那样升级后新账单会一分钱不收。这里统一按 1（启用）兜底，与升级前一致。
			return db.Exec("UPDATE fee_items SET enabled = 1 WHERE enabled IS NULL").Error
		},
	})
}

func init() {
	registerFeeModels()
}
