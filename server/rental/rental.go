// Package rental — 租房管理系统业务模块。
//
// 提供房源、租户、月度抄表账单（水电气费用自动计算）、收款与欠缴跟踪、
// CSV 模板导入导出与收费单据数据，以及租客自助登记（公开登记链接）。
//
// 数据归属（2026-10-09 起，见 ledger.go）：每条业务数据必属于恰好一个**台账**。
// 每个账号注册即拥有只有自己能用「个人台账」；任何用户可自建「共同台账」并邀请
// 他人，按人按模块勾选权限（房源/租户/抄表/账单/收款/统计 各 view/edit/full）。
// user_id 列只作录入人溯源，不再用于隔离。超管在业务数据上没有特权：不是某个
// 台账的成员就看不到它的数据（数据库整库备份属系统级能力，仍对超管开放——
// 服务器持有者本来就能直接读库文件，这一点在 ledger.go 的口径里已注明）。
package rental

import (
	"errors"
	"strings"
	"time"

	"smallgo/server/apps"
	"smallgo/server/database"
	"smallgo/server/notify"
	"smallgo/server/sysconfig"
	"smallgo/server/user"
	"smallgo/server/version"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 水费计费方式：按吨（用量 × 单价）或包月（每月固定金额）。
// v0.2.3 起按租户设置，留空表示跟随用户级全局默认（偏好设置 → 租房设置）。
const (
	waterModeMeter   = "meter"   // 按吨计价：水费 = 用量 × 单价
	waterModeMonthly = "monthly" // 包月：水费 = 每月固定金额
)

// 逐单计费方式：auto 保持原有锚点/周期口径；daily_actual 按实际天数折算；
// daily_30 按固定 30 天/月折算；manual 的最终金额由房东显式填写，recalc 不覆盖。
const (
	calculationModeAuto        = "auto"
	calculationModeDailyActual = "daily_actual"
	calculationModeDaily30     = "daily_30"
	calculationModeManual      = "manual"
)

// 租户级"跟随全局默认"哨兵值：缴费日与提前提醒天数用 -1 表示未设置，
// 由 effectiveRoomBilling 回退到偏好设置里的全局默认。
const tenantFollowGlobal = -1

// normalizeWaterMode 规范化计费方式，空值与未知值一律按"按吨"处理。
func normalizeWaterMode(mode string) string {
	if strings.TrimSpace(mode) == waterModeMonthly {
		return waterModeMonthly
	}
	return waterModeMeter
}

// waterModeLabel 计费方式的中文名（导出 CSV 用）。
func waterModeLabel(mode string) string {
	if normalizeWaterMode(mode) == waterModeMonthly {
		return "包月"
	}
	return "按吨"
}

// parseWaterMode 解析用户输入的计费方式（"包月"/"monthly" 均可），
// 未识别或未填写返回空串，由调用方决定缺省口径。
func parseWaterMode(v string) string {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case waterModeMonthly, "包月":
		return waterModeMonthly
	case waterModeMeter, "按吨":
		return waterModeMeter
	default:
		return ""
	}
}

// Room 房源：一个可出租的房间，位置由小区/楼栋/单元/楼层/房号构成，
// (小区, 房号) 唯一——不同小区允许相同房号。UserID 是「录入人」戳：
// 数据全员共享后它只作溯源，不再隔离数据。
// Default* 为开票默认值；ElecPrice/GasPrice 为按房间覆盖的单价，
// 0 表示使用全局默认价；Initial* 为首次开账前的抄表底数。
//
// Deprecated: WaterMode/WaterPrice/WaterMonthlyFee/PayCycle/PayDay/RemindDays
// 自 v0.2.3 起搬到租户（Tenant）上——每个租户的计费方式与缴费周期可能不同。
// 这里保留列只为兼容老库与 0.2.1/0.2.2 的迁移，业务逻辑一律不再读取；
// 迁移 rental_tenant_billing_backfill 已把它们的值复制到在租租户并清零。
type Room struct {
	ID                   uint     `gorm:"primarykey" json:"id"`
	UserID               uint     `gorm:"index" json:"-"`
	LedgerID             uint     `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"` // 归属台账，0=公共台账
	Community            string   `json:"community"`                                               // 小区（单小区可留空）
	RoomNo               string   `gorm:"not null" json:"room_no"`
	Building             string   `json:"building"`
	Unit                 string   `json:"unit"`
	Floor                string   `json:"floor"`
	HouseType            string   `gorm:"column:house_type;size:16;index" json:"house_type"` // estate 小区/住宅，rural 乡村/自建房
	HouseStyle           string   `gorm:"column:house_style;size:16" json:"-"`               // Deprecated: 旧字段仅保留用于迁移兼容
	Tags                 []string `gorm:"serializer:json" json:"tags"`                       // 标签（如 物业代管/临街/精装），自定义分组用
	ApplyToken           string   `gorm:"index;size:64" json:"-"`                            // 租客登记链接 token（公开页 /apply/<token>），json:- 防泄漏
	DefaultRent          float64  `gorm:"default:0" json:"default_rent"`
	DefaultSanitationFee float64  `gorm:"default:0" json:"default_sanitation_fee"`
	DefaultManagementFee float64  `gorm:"default:0" json:"default_management_fee"`
	WaterMode            string   `gorm:"default:''" json:"-"` // Deprecated: 见类型注释
	WaterPrice           float64  `gorm:"default:0" json:"-"`  // Deprecated: 见类型注释
	WaterMonthlyFee      float64  `gorm:"default:0" json:"-"`  // Deprecated: 见类型注释
	// WaterPriceOverride 是房源级水费单价覆盖（2026-12-24 粉丝反馈：房源导入
	// 没有水费单价列，批量导入的房子只能跟全局默认）。用独立的可空字段而
	// 不复用遗留的 WaterPrice，避免老库里 0.2.2 之前的旧值突然生效。
	WaterPriceOverride *float64 `gorm:"default:null" json:"water_price_override,omitempty"`
	ElecPrice          float64  `gorm:"default:0" json:"elec_price"`
	GasPrice           float64  `gorm:"default:0" json:"gas_price"`
	// 峰谷分时电价（2026-10-20 粉丝反馈）：分表装的是双读数峰谷表时开启。
	// ElecTou=true 后开票/抄表按峰、谷两路读数各自单价计费；ElecPrice 在
	// TOU 房里仍保留，作为未启用分时或切换前的单一电价备份。
	// 峰/谷单价 0 = 跟随台账/系统默认（rental_elec_peak_price / rental_elec_valley_price）。
	ElecTou         bool    `gorm:"default:false" json:"elec_tou"`
	ElecPeakPrice   float64 `gorm:"default:0" json:"elec_peak_price"`
	ElecValleyPrice float64 `gorm:"default:0" json:"elec_valley_price"`
	InitialWater    float64 `gorm:"default:0" json:"initial_water"`
	InitialElec     float64 `gorm:"default:0" json:"initial_elec"`
	InitialGas      float64 `gorm:"default:0" json:"initial_gas"`
	// 峰/谷表底数：仅 TOU 房首次开账前使用（无上期峰谷读数时的衔接点）。
	InitialElecPeak   float64 `gorm:"default:0" json:"initial_elec_peak"`
	InitialElecValley float64 `gorm:"default:0" json:"initial_elec_valley"`
	// 房东姓名与联系电话（选填）：房东本人的联系方式，方便中介/村委核实与带看。
	// 与「介绍费」不同，这是**基础联系信息**；免登录房源登记通过审核时会把
	// 登记人的姓名电话写进这里（见 room_applications.go）。
	LandlordName  string `gorm:"default:''" json:"landlord_name"`
	LandlordPhone string `gorm:"default:''" json:"landlord_phone"`
	// 介绍费（见 referral.go）：房东对这套房源愿意出的推荐赏金。
	// Mode：'' 不提供 / fixed 固定金额（元）/ percent 月租金百分比（%）；Value 是取值。
	// 平台策略（系统配置 rental_referral_policy）决定是否允许/是否必须提供与最低金额。
	ReferralMode  string    `gorm:"default:''" json:"referral_mode"`
	ReferralValue float64   `gorm:"default:0" json:"referral_value"`
	PayCycle      string    `gorm:"default:''" json:"-"` // Deprecated: 见类型注释
	PayDay        int       `gorm:"default:0" json:"-"`  // Deprecated: 见类型注释
	RemindDays    int       `gorm:"default:-1" json:"-"` // Deprecated: 见类型注释
	Notes         string    `json:"notes"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`

	// Address / AreaSize 定位地址与建筑面积（2026-10-20 房东需求）：地图定位与门牌
	// 之外的补充位置描述（如「XX路XX号门口便利店旁」）和面积大小，都选填；
	// Address ≤200 字，AreaSize 0~100000 ㎡（0 = 未填），校验见 rooms.go。
	//
	// 之所以放在结构体末尾：两者不参与任何计费计算，只是展示与合同/清单打印用；
	// 插在前面的字段组里会让 gofmt 重排那一整段的列对齐（几十行纯空格 diff），
	// 放在末尾自成一组，改动一眼看得清。
	Address  string  `json:"address"`
	AreaSize float64 `gorm:"default:0" json:"area_size"`

	// Archived 归档（2026-12-15 粉丝反馈）：已解除合作、但有历史账单的房源
	// 不能硬删（收款流水是资金事实），也不能一直堆在列表里。归档后默认列表
	// /下拉不显示，历史账单、收款、抄表照常可查，可一键恢复。
	// 用独立布尔标记而不是 GORM 软删除：账单/抄表按 room_id 回查房源
	// （比如单据上的小区名）时仍需要能找到归档房源。
	Archived   bool       `gorm:"default:false;index" json:"archived"`
	ArchivedAt *time.Time `json:"archived_at,omitempty"`

	// ReceiptSettings 是房源级收据显示覆盖；nil = 继承当前操作者的全局默认。
	// 生效优先级（开票快照写入时）：租户单独设置 > 房源设置 > 用户全局；
	// 修改房源设置不会改动用户全局，也不会改动已有账单的快照。
	ReceiptSettings *ReceiptSettings `gorm:"serializer:json" json:"receipt_settings"`
}

// Tenant 租户。宿舍场景同一房间可登记多名在租租户；
// 退租通过 MoveOutDate + Active=false 表达，历史账单不受影响。
//
// 计费与缴费设置（v0.2.3 起从房源搬到这里）：每个租户的水费计费方式、
// 水费金额、缴费周期、缴费日与提前提醒天数都可以不一样；未设置时回退到
// 系统级全局默认（系统配置 → 计费默认）。房间账单按该房在租租户的设置生成，
// 同房多名在租租户时逐项取"第一个显式设置"的租户（见 effectiveRoomBilling）。
//
// ExcludedFees 是该租户不参与计费的收费项目 key（JSON 数组，如
// `["sanitation","gas"]`；空 = 全部项目参与）。前端表现为"收费项目勾选"：
// 勾选 = 参与，未勾选的 key 存进这里。存排除而非勾选，是为了让之后新增的
// 自定义收费项目默认参与全部租户计费，不用逐租户补勾。
type Tenant struct {
	ID               uint   `gorm:"primarykey" json:"id"`
	UserID           uint   `gorm:"index" json:"-"`                                          // 录入人戳，仅溯源
	LedgerID         uint   `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"` // 归属台账
	RoomID           uint   `gorm:"index" json:"room_id"`
	Name             string `gorm:"not null" json:"name"`
	Phone            string `json:"phone"`
	IDCard           string `json:"id_card"`                             // 身份证号，选填
	Address          string `json:"address"`                             // 身份证住址（v0.6.10：转入登记时从申请带过来，租户可申请修改）
	EmergencyContact string `gorm:"default:''" json:"emergency_contact"` // 紧急联系人姓名（v0.6.10）
	EmergencyPhone   string `gorm:"default:''" json:"emergency_phone"`   // 紧急联系人电话（v0.6.10）
	// Birthday/Gender 由身份证号派生的**快照**（issue #5 需求 1，见 deriveFromIDCard）。
	//
	// 与入住成员（TenantMember）同口径：只认 18 位号，15 位老号段不猜
	// （编码规则与校验位都不同），派生字段一律留空。
	//
	// 存快照而不是每次读时现算，是为了「列表/导出能直接排序筛选」与
	// 「换证件号后旧值可追溯」；身份证号一变就整体重算（见 applyDerivedFields）。
	Birthday string   `gorm:"default:''" json:"birthday"`  // YYYY-MM-DD
	Gender   string   `gorm:"default:''" json:"gender"`    // male / female
	Tags     []string `gorm:"serializer:json" json:"tags"` // 标签（如 优质/中介/长租），自定义分组用
	// AccountUserID 是绑定的**租户登录账号**（users.id），0 = 未关联。
	// 与 UserID（录入人/房东，仅溯源）语义不同，两个列并存、不可复用。
	// 一条档案至多绑一个账号，唯一性由迁移建的部分唯一索引兜底（见 tenant_account.go）。
	AccountUserID uint    `gorm:"index;default:0" json:"account_user_id"`
	MoveInDate    string  `json:"move_in_date"`
	LeaseEndDate  string  `json:"lease_end_date"` // 租约到期时间 YYYY-MM-DD（空=未约定）
	MoveOutDate   string  `json:"move_out_date"`
	Deposit       float64 `gorm:"default:0" json:"deposit"` // 押金合计（元），退租结算时参考

	// DepositItems 押金明细（GitHub issue #9，2026-12-03 粉丝需求）：
	// 「押金还有细分 钥匙押金 租房押金」。每笔一项，方便退租时逐笔核对。
	//
	// Deposit 仍是**合计**，两者保持一致：填了明细时由明细求和写入 Deposit，
	// 没填明细（老数据/图省事）时 Deposit 单独生效——存量行为完全不变。
	// 计费只认 Deposit 合计，明细纯属台账凭证。
	DepositItems []DepositItem `gorm:"serializer:json" json:"deposit_items"`
	// InitWater/InitElec/InitGas 入住时的表底数（Gitee issue IKW41H 需求 7）：
	// 「入住登记的时候，顺便记录水电煤气各类项目的起始读数」。
	//
	// 0 = 没填，保持旧行为（回落到房间底数或上一张账单）。只作用于**该租户的
	// 首张账单**：续期账单仍按上期读数衔接，换租客时也不会拿新租客的底数去
	// 倒填老租客的历史账单（判定见 bills.go 的 tenantInitialReadings）。
	InitWater       float64 `gorm:"default:0" json:"init_water"`
	InitElec        float64 `gorm:"default:0" json:"init_elec"`
	InitGas         float64 `gorm:"default:0" json:"init_gas"`
	WaterMode       string  `gorm:"default:''" json:"water_mode"`
	WaterPrice      float64 `gorm:"default:0" json:"water_price"`       // 按吨单价 元/吨，0=跟随全局
	WaterMonthlyFee float64 `gorm:"default:0" json:"water_monthly_fee"` // 包月金额 元/月，0=跟随全局
	PayCycle        string  `gorm:"default:''" json:"pay_cycle"`        // ""跟随全局；monthly 月付；quarterly 季付

	// CycleBilling 整单按缴费周期出账（2026-12-01 粉丝反馈）：开启后该房的
	// 账单不再是「每月一张、固定费只在锚点月收」，而是**每个缴费周期一张单**——
	// 季付房每 3 个月一张，房租、包月水费按 3 个月计，水/电/燃气读数是这一整个
	// 周期的累计用量（与上一张周期账单衔接），抄表也按周期抄一次；缴费提醒随之
	// 只在周期到期前出现，不再每月弹。
	//
	// 默认关闭：不开的时候行为与改造前完全一致（每月一张账单），老用户零感知。
	// 房间生效值取「该房任一在租租户开启即为开」（见 effectiveRoomBilling）——
	// 同一间房只有一张账单，两种节奏不能并存。
	CycleBilling bool `gorm:"default:false" json:"cycle_billing"`
	// PayDay/RemindDays 不用 gorm default 标签：0 是合法取值（不提醒 / 当天提醒），
	// 打了 default 标签会让显式的 0 被默认值顶掉。-1 = 跟随全局默认。
	PayDay     int `json:"pay_day"`
	RemindDays int `json:"remind_days"`
	// BillingAnchorDay 出账日锚点（2026-12-03 用户需求）：「人家 10 月 16 号入住的，
	// 按月收费的话是 11 月 16 日收、12 月 16 日收，而不是从 1 号到月底」。
	//
	// 语义：账单覆盖区间从「锚点日」起算，每期 = 一个缴费周期的整数倍月份。
	//   - 1（默认）：老行为，按自然月整月出账（1 号到月底）；
	//   - 16：覆盖 10-16 ~ 11-15、11-16 ~ 12-15…，出账日也落在每月 16 号。
	//
	// 取值 1-28（与 PayDay 同口径，避开大小月不存在 29-31 号的问题）；
	// 登记租户时若填了入住日期、而这里还是默认 1，会自动取入住日的「日」作为锚点。
	BillingAnchorDay int      `gorm:"default:1" json:"billing_anchor_day"`
	ExcludedFees     []string `gorm:"serializer:json" json:"excluded_fees"` // 不参与计费的项目 key（空=全部参与）
	// 租户级计费覆盖：nil = 继承房源默认；显式 0 = 本租户免费。指针用于区分
	// “未设置”和“明确为 0”，旧客户端不传字段时保持原值。
	RentOverride            *float64 `gorm:"default:null" json:"rent_override"`
	SanitationFeeOverride   *float64 `gorm:"default:null" json:"sanitation_fee_override"`
	ManagementFeeOverride   *float64 `gorm:"default:null" json:"management_fee_override"`
	ElecPriceOverride       *float64 `gorm:"default:null" json:"elec_price_override"`
	GasPriceOverride        *float64 `gorm:"default:null" json:"gas_price_override"`
	ElecPeakPriceOverride   *float64 `gorm:"default:null" json:"elec_peak_price_override"`
	ElecValleyPriceOverride *float64 `gorm:"default:null" json:"elec_valley_price_override"`
	// ReceiptSettings 为租户级收据偏好；nil = 继承当前操作人的用户级设置。
	ReceiptSettings *ReceiptSettings `gorm:"serializer:json" json:"receipt_settings"`
	Active          bool             `gorm:"default:true" json:"active"`
	Notes           string           `json:"notes"`
	CreatedAt       time.Time        `json:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
}

// Bill 月度账单（核心实体）。租户名、单价在开票时快照到行内，
// 历史账单不随房源/租户后续修改而变化；(room, period) 唯一。
// UserID 是「录入人」戳：数据全员共享后只作溯源。
//
// 水费按开票时的 WaterMode 快照计费：meter（按吨）时 WaterPrice 是元/吨单价、
// 水费 = 用量 × 单价；monthly（包月）时 WaterPrice 是包月金额（元/月）、
// 水费 = WaterPrice × PayCycle 覆盖月数，抄表读数仅作记录不参与计算。
// PayCycle 是开票时快照的缴费周期：月付账单覆盖 1 个月，季付账单覆盖 3 个月
// （租金/卫生费/管理费/包月水费在开票时按月数预填）。
// ExcludedFees 是开票时快照的"不参与计费项目"（取该房在租租户的生效设置，
// 见 effectiveRoomExcludedFees）：recalc 对这些项目一律清零，账单不会因
// 租户后续改动勾选而变化。
// DepositItem 一笔押金明细（issue #9）：名称 + 金额。
// 典型用法：「租房押金 3000」「钥匙押金 200」「水电押金 500」。
type DepositItem struct {
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
	Note   string  `json:"note,omitempty"`
}

// BillTenantContact 账单里的居住人联系快照。身份证号只保存脱敏文本，
// 完整证件号仍留在受权限保护的租户档案中，绝不进入单据/分享/列表证据字段。
type BillTenantContact struct {
	TenantID     uint   `json:"tenant_id"`
	Name         string `json:"name"`
	Phone        string `json:"phone"`
	IDCardMasked string `json:"id_card_masked"`
}

// depositItemsTotal 押金明细合计。
func depositItemsTotal(items []DepositItem) float64 {
	var sum float64
	for _, it := range items {
		if it.Amount > 0 {
			sum += it.Amount
		}
	}
	return round2(sum)
}

// depositTotal 押金合计：填了明细就以明细求和为准（明细是更精确的来源，
// 避免前端只改了明细却忘了同步合计）；没填明细时用传进来的合计，存量行为不变。
func depositTotal(flat float64, items []DepositItem) float64 {
	if total := depositItemsTotal(items); total > 0 {
		return total
	}
	return round2(nonNegative(flat))
}

// normalizeDepositItems 清洗押金明细：去掉空名与非法金额，金额按分取整。
func normalizeDepositItems(items []DepositItem) []DepositItem {
	out := make([]DepositItem, 0, len(items))
	for _, it := range items {
		name := it.Name
		if len([]rune(name)) > 20 {
			name = string([]rune(name)[:20])
		}
		amt := nonNegative(it.Amount)
		if name == "" && amt == 0 {
			continue
		}
		out = append(out, DepositItem{Name: name, Amount: round2(amt), Note: it.Note})
	}
	return out
}

type Bill struct {
	ID     uint `gorm:"primarykey" json:"id"`
	UserID uint `gorm:"index" json:"-"`
	// IssuerName / RoomLabel 是开票时的展示快照：账号显示名或房源位置后续修改，
	// 不应改变已经开出的单据。空值表示历史数据，读取时保持旧版展示。
	IssuerName string `gorm:"size:80;default:''" json:"issuer_name"`
	RoomLabel  string `gorm:"size:255;default:''" json:"room_label"`
	// TenantID 记录本账单实际采用的租户；老账单/合住无法唯一归属时为 0。
	TenantID uint `gorm:"index" json:"tenant_id"`
	// ReceiptSettings 是开票时的收据偏好快照；nil 表示历史账单继续沿用当前用户设置。
	ReceiptSettings *ReceiptSettings `gorm:"serializer:json" json:"receipt_settings"`
	// SkipCustomFees 仅用于建账过程：首期「入住账单」只收租金+押金时跳过自定义费用汇总。
	SkipCustomFees bool `gorm:"-" json:"-"`
	// LeaseEndDate 该房在租租户的租约到期日（列表按到期优先排序时一并返回，供催缴视图显示）。
	LeaseEndDate  string `gorm:"-" json:"lease_end_date"`
	LedgerID      uint   `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"` // 归属台账
	RoomID        uint   `gorm:"index" json:"room_id"`
	Period        string `gorm:"not null;index" json:"period"` // YYYY-MM
	CoverageStart string `json:"coverage_start"`
	CoverageEnd   string `json:"coverage_end"`
	// BillingAnchorDay 出账日锚点快照（0=老数据未知）。首期短周期后续接周期时
	// 需要知道原锚点，不能从 CoverageStart 的“日”反推（首期起点是入住日）。
	BillingAnchorDay int    `gorm:"default:0" json:"billing_anchor_day"`
	CalculationMode  string `gorm:"size:20;default:'auto'" json:"calculation_mode"`
	RoomNo           string `gorm:"not null" json:"room_no"`
	Community        string `gorm:"-" json:"community"`
	// ActualReceived 实收合计（2026-12-14 用户要求：收款单据也要显示实收金额）：
	// 该账单全部收款流水按「填了实收取实收、未填取入账」求和，由读取接口现算、不落库；
	// 等于 paid_amount 时前端不加行，老单据外观与历史数据完全不变。
	ActualReceived float64 `gorm:"-" json:"actual_received"`
	// ReadAt 实际抄表日期（YYYY-MM-DD）：读取单据/详情时按 (台账, 房间, 账期)
	// 从抄表台账 meter_records.read_at 回填，不落账单表，也不用 created_at 冒充。
	// 房东可能 12 月 1 日上门抄表、12 月 5 日才录入，收据要显示实际抄表日。
	ReadAt     string  `gorm:"-" json:"read_at"`
	TenantName string  `json:"tenant_name"`
	Rent       float64 `json:"rent"`
	WaterLast  float64 `json:"water_last"`
	WaterNow   float64 `json:"water_now"`
	ElecLast   float64 `json:"elec_last"`
	ElecNow    float64 `json:"elec_now"`
	GasLast    float64 `json:"gas_last"`
	GasNow     float64 `json:"gas_now"`
	PayCycle   string  `gorm:"default:monthly" json:"pay_cycle"` // 开票快照：monthly 月付 / quarterly 季付

	// CycleBilling 开票快照：这张单是否按「整单一个缴费周期」出的（见
	// Tenant.CycleBilling）。为 true 时包月水费按周期月数计，覆盖区间恒为
	// 一个完整周期；recalc 与单据明细都按它算，历史账单不受租户后续开关影响。
	CycleBilling bool     `gorm:"default:false" json:"cycle_billing"`
	WaterMode    string   `gorm:"default:meter" json:"water_mode"`      // 开票快照：meter 按吨 / monthly 包月
	ExcludedFees []string `gorm:"serializer:json" json:"excluded_fees"` // 开票快照：不参与计费的项目 key（租户级勾选）
	// DisabledFees 开票快照：该台账**停用**的收费项目 key（见 fees.go 的
	// disabledBuiltInFeeKeys）。recalc 对这些项目一律清零，口径与 ExcludedFees
	// 相同但来源不同：ExcludedFees 是「这个租户不参与某项」，DisabledFees 是
	// 「整个台账不再收这一项」（房东把燃气费停用了）。
	//
	// 为什么不实时读当前的停用列表：账单是快照，历史账单必须能复现开票当时的
	// 金额——房东今天停用燃气费，不该让去年已开出的账单凭空变数。
	DisabledFees []string `gorm:"serializer:json" json:"disabled_fees"`
	WaterPrice   float64  `json:"water_price"` // 按吨=元/吨，包月=元/月
	ElecPrice    float64  `json:"elec_price"`
	GasPrice     float64  `json:"gas_price"`
	// 峰谷分时电价快照（ElecTou=true 时生效，电费 = 峰用量×峰价 + 谷用量×谷价）。
	// ElecLast/ElecNow 仍维护为峰+谷合计，抄表台账与「上月读数」衔接不受影响。
	ElecTou         bool    `gorm:"default:false" json:"elec_tou"`
	ElecPeakLast    float64 `json:"elec_peak_last"`
	ElecPeakNow     float64 `json:"elec_peak_now"`
	ElecValleyLast  float64 `json:"elec_valley_last"`
	ElecValleyNow   float64 `json:"elec_valley_now"`
	ElecPeakPrice   float64 `json:"elec_peak_price"`
	ElecValleyPrice float64 `json:"elec_valley_price"`
	// 按账单金额计费快照（GitHub issue #8）：>0 时本期该表种直接收这个金额，
	// 读数只作备注不参与计算。开票时从抄表记录快照过来，历史账单可复现。
	BillWaterAmount float64 `gorm:"default:0" json:"bill_water_amount"`
	BillElecAmount  float64 `gorm:"default:0" json:"bill_elec_amount"`
	BillGasAmount   float64 `gorm:"default:0" json:"bill_gas_amount"`
	WaterFee        float64 `json:"water_fee"`
	ElecFee         float64 `json:"elec_fee"`
	GasFee          float64 `json:"gas_fee"`
	SanitationFee   float64 `json:"sanitation_fee"`
	ManagementFee   float64 `json:"management_fee"`
	// DepositFee 押金（元）：**只在租户的首张账单**上收一次，与租金一起结清
	// （2026-10-11 粉丝需求：新租户入住第一次，押金和房租要在账单里一起收）。
	// 金额取开票时该房租户的 Tenant.Deposit，快照进账单——之后改租户押金不影响
	// 已开出的账单。已有历史账单不会被补收（判定见 isFirstBillForRoom）。
	DepositFee float64 `json:"deposit_fee"`
	// DepositItems 押金明细快照（issue #9）：开票时原样保存，之后改租户明细
	// 不会改变历史账单的拆行与金额。
	DepositItems []DepositItem `gorm:"serializer:json" json:"deposit_items"`
	ExtraAmount  float64       `json:"extra_amount"` // 自定义收费项目（宽带费等）金额合计
	TotalAmount  float64       `json:"total_amount"`
	// 少交/多交结转（见 carryover.go，issue #5 需求 7）。
	//
	// CarryIn = 上期应缴 - 上期实缴（正=上期少交要补，负=上期多交可抵扣）；
	// Payable = TotalAmount + CarryIn，即「本期应缴」，账单列表与单据展示它。
	//
	// **为什么不把结转折进 TotalAmount**：全应用三处欠缴聚合都用
	// `SUM(total_amount - paid_amount)`，折进去会让历史差额被重复累加
	// （推导见 carryover.go 顶部注释）。TotalAmount 保持「本期费用」语义不变，
	// 因此那些查询无需改动也不会算错。
	//
	// 两列都是开票快照，默认 0；结转关闭时 Payable 恒等于 TotalAmount。
	CarryIn    float64 `gorm:"default:0" json:"carry_in"`
	Payable    float64 `gorm:"default:0" json:"payable"`
	PaidAmount float64 `gorm:"default:0" json:"paid_amount"`
	Status     string  `gorm:"default:unpaid" json:"status"` // paid / partial / unpaid
	ReceiptNo  string  `json:"receipt_no"`
	Remark     string  `json:"remark"`
	Statement  string  `gorm:"type:text" json:"statement,omitempty"`
	// TenantContacts 是开票时的居住人联系快照；列表接口会清空，详情与单据按需返回。
	TenantContacts []BillTenantContact `gorm:"serializer:json" json:"tenant_contacts,omitempty"`
	// 自定义订单转移标识仅用于响应，不写账单主表。
	CopiedToCustomOrder bool       `gorm:"-" json:"copied_to_custom_order,omitempty"`
	CustomOrderBillID   uint       `gorm:"-" json:"custom_order_bill_id,omitempty"`
	IsCustomOrder       bool       `gorm:"-" json:"is_custom_order,omitempty"`
	PaidAt              *time.Time `json:"paid_at"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

func init() {
	database.RegisterModels(&Room{}, &Tenant{}, &Bill{}, &BusinessConfig{})

	// 首次启动的站点标题种子：让实例开箱显示"租房管理"而非框架默认标题。
	// 只在 system_configs 中没有 site_title 记录时写入，不覆盖用户已改的标题。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.0.1",
		Name:    "rental_seed_site_title",
		Upgrade: func(db *gorm.DB) error {
			var count int64
			if err := db.Model(&database.SystemConfig{}).
				Where("`key` = ?", "site_title").Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return nil
			}
			return db.Create(&database.SystemConfig{Key: "site_title", Value: "租房管理", Public: true}).Error
		},
	})

	// 0.4.0：清掉英文站名残留。站名的框架默认值是内部应用名（version.AppName，
	// 即 "rental"）。0.0.1 的种子只在 system_configs 没有 site_title 记录时才写入，
	// 而用未打版本号的开发包（version.Version 为 "dev"）初始化过数据库时，升级阶梯
	// 因版本比较被整体跳过、框架默认配置先落库，种子随后看到已有记录直接返回——
	// 站名的英文就这样固化下来，且这类库的 upgrade_records 是空的，之后换正式版本包
	// 也不会自愈。这里只在站名仍是框架默认值（内部应用名 / smallgo / 空）时改写为
	// 「租房管理」；管理员自己改过的标题一律保留。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.4.0",
		Name:    "rental_fix_default_site_title",
		Upgrade: func(db *gorm.DB) error {
			var cfg database.SystemConfig
			err := db.Where("user_id = ? AND `key` = ?", 0, "site_title").First(&cfg).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			switch cfg.Value {
			case version.AppName, "smallgo", "":
				return db.Model(&database.SystemConfig{}).
					Where("id = ?", cfg.ID).
					Update("value", "租房管理").Error
			}
			return nil
		},
	})

	// 0.5.4：站点描述与匿名统计口径（2026-10-11 用户要求）。
	//   1) 站点描述的框架默认值原本是「现代化的全栈应用框架」，凡是用旧默认值
	//      初始化过的库都已把它固化进 system_configs，改 registry 默认值救不了
	//      存量安装；这里只在值仍是那句框架文案时改写为租房管理口径，管理员
	//      自己改过的一律保留。
	//   2) stats_enabled 已从系统配置里摘掉（统计默认开启、应用内不可关闭），
	//      顺手删掉历史遗留的配置行，避免它继续躺在库里让人误以为还能关。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.5.4",
		Name:    "rental_site_description_and_stats_default",
		Upgrade: func(db *gorm.DB) error {
			const legacyDesc = "现代化的全栈应用框架"
			const newDesc = "面向房东、公寓与宿舍管理者的租房管理：房源与租户登记、抄表出账、收款与欠缴跟踪，数据按台账隔离"
			var cfg database.SystemConfig
			err := db.Where("user_id = ? AND `key` = ?", 0, "site_description").First(&cfg).Error
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				if err := db.Create(&database.SystemConfig{Key: "site_description", Value: newDesc, Public: true}).Error; err != nil {
					return err
				}
			case err != nil:
				return err
			case cfg.Value == legacyDesc:
				if err := db.Model(&database.SystemConfig{}).Where("id = ?", cfg.ID).Update("value", newDesc).Error; err != nil {
					return err
				}
			}
			return db.Where("user_id = ? AND `key` = ?", 0, "stats_enabled").
				Delete(&database.SystemConfig{}).Error
		},
	})

	// 0.0.2：房源唯一索引从 (user_id, room_no) 重建为 (user_id, community, room_no)，
	// 支持不同小区使用相同房号。旧数据 community 为空串，重建后约束语义不变。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.0.2",
		Name:    "rental_room_location_unique_index",
		Upgrade: func(db *gorm.DB) error {
			if err := db.Exec("DROP INDEX IF EXISTS idx_rental_room_user_no").Error; err != nil {
				return err
			}
			return db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_rental_room_user_no ON rooms(user_id, community, room_no)").Error
		},
	})

	// 水费计费方式列补齐（随 v0.2.1 发布）。AutoMigrate 给老库加列时旧行
	// 可能读出 NULL，这里兜底：账单统一成"按吨"（升级前的原口径），房源统一
	// 成空串（跟随全局默认），保证升级后读得出来、算得对。
	//
	// Version 跟随系统版本：填本次发版时 VERSION 文件的版本号（本次 0.2.1），
	// 以后新增迁移照此填写，不用 0.0.3 这类私有序号。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.2.1",
		Name:    "rental_water_mode_backfill",
		Upgrade: func(db *gorm.DB) error {
			if err := db.Exec("UPDATE bills SET water_mode = 'meter' WHERE water_mode IS NULL OR water_mode = ''").Error; err != nil {
				return err
			}
			return db.Exec("UPDATE rooms SET water_mode = '' WHERE water_mode IS NULL").Error
		},
	})

	// 0.2.2：缴费周期与提醒字段补齐（随月付/季付功能发布）。AutoMigrate 加列后
	// 旧行可能读出 NULL：周期统一成"月付"（升级前的原口径），缴费日 0（不提醒），
	// 提前提醒天数 -1（跟随全局默认），保证升级后读得出来、算得对。
	//
	// Version 跟随系统版本：填本次发版时 VERSION 文件的版本号（本次 0.2.2）。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.2.2",
		Name:    "rental_pay_cycle_backfill",
		Upgrade: func(db *gorm.DB) error {
			if err := db.Exec("UPDATE rooms SET pay_cycle = 'monthly' WHERE pay_cycle IS NULL OR pay_cycle = ''").Error; err != nil {
				return err
			}
			if err := db.Exec("UPDATE bills SET pay_cycle = 'monthly' WHERE pay_cycle IS NULL OR pay_cycle = ''").Error; err != nil {
				return err
			}
			if err := db.Exec("UPDATE rooms SET pay_day = 0 WHERE pay_day IS NULL").Error; err != nil {
				return err
			}
			return db.Exec("UPDATE rooms SET remind_days = -1 WHERE remind_days IS NULL").Error
		},
	})

	// 0.2.3：水费计费方式与缴费周期/缴费日/提醒天数从房源搬到租户。
	// 0.2.3 之前租户上没有这些列，所以按房源设置无条件回填到该房全部租户，
	// 房源没设置的项回填成"跟随全局"的哨兵值（水费方式空串、周期空串、
	// 缴费日/提醒天数 -1）；缴费周期只搬"季付"，月付是 0.2.2 的回填默认值、
	// 搬过去会让租户失去"跟随全局"语义。最后把房源级字段清零——新口径下
	// 它们不再参与计费，留着只会误导。
	//
	// Version 跟随系统版本：填本次发版时 VERSION 文件的版本号（本次 0.2.3）。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.2.3",
		Name:    "rental_tenant_billing_backfill",
		Upgrade: func(db *gorm.DB) error {
			var rooms []Room
			if err := db.Find(&rooms).Error; err != nil {
				return err
			}
			for i := range rooms {
				room := &rooms[i]
				updates := map[string]interface{}{
					"water_mode":        parseWaterMode(room.WaterMode),
					"water_price":       room.WaterPrice,
					"water_monthly_fee": room.WaterMonthlyFee,
					"pay_cycle":         "",
					"pay_day":           tenantFollowGlobal,
					"remind_days":       tenantFollowGlobal,
				}
				if parsePayCycle(room.PayCycle) == payCycleQuarterly {
					updates["pay_cycle"] = payCycleQuarterly
				}
				if room.PayDay > 0 {
					updates["pay_day"] = room.PayDay
				}
				if room.RemindDays >= 0 {
					updates["remind_days"] = room.RemindDays
				}
				if err := db.Model(&Tenant{}).Where("room_id = ?", room.ID).
					Updates(updates).Error; err != nil {
					return err
				}
			}
			return db.Exec("UPDATE rooms SET water_mode = '', water_price = 0, water_monthly_fee = 0, pay_cycle = '', pay_day = 0, remind_days = -1").Error
		},
	})

	// 0.2.6：租户收费项目勾选与身份证号（随本次功能发布）。AutoMigrate 给老库
	// 加列后旧行可能读出 NULL：排除项目统一成空串（= 全部项目参与，升级前的
	// 原口径），身份证号统一成空串（本来就没填过），保证升级后读得出来。
	//
	// Version 跟随系统版本：填本次发版时 VERSION 文件的版本号（本次 0.2.6）。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.2.6",
		Name:    "rental_tenant_fee_options_backfill",
		Upgrade: func(db *gorm.DB) error {
			if err := db.Exec("UPDATE tenants SET excluded_fees = '' WHERE excluded_fees IS NULL").Error; err != nil {
				return err
			}
			if err := db.Exec("UPDATE tenants SET id_card = '' WHERE id_card IS NULL").Error; err != nil {
				return err
			}
			return db.Exec("UPDATE bills SET excluded_fees = '' WHERE excluded_fees IS NULL").Error
		},
	})

	// 0.3.3：业务数据全员共享 + 租房设置升系统级（随共享数据与员工权限发布）。
	// 三步：
	//  1. 租房设置（rental_*）从用户级偏好升为系统级：把登记最早用户（通常是
	//     管理员）的值写入系统级（user_id=0），再删除全部用户级行。
	//  2. 共享化去重：不同录入人可能建过同小区同房号的房源、同房同月的账单
	//     与抄表、同 key 的收费项目——唯一键不再含 user_id，先并重复行，
	//     否则新唯一索引建不起来。
	//  3. 重建唯一索引（不再含 user_id）。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.3.3",
		Name:    "rental_shared_data",
		Upgrade: func(db *gorm.DB) error {
			if err := migrateConfigsToSystem(db); err != nil {
				return err
			}
			if err := dedupeSharedData(db); err != nil {
				return err
			}
			for _, idx := range []string{
				"idx_rental_room_user_no", "idx_rental_bill_unique",
				"idx_meter_record_unique", "idx_rental_fee_item_user_key",
			} {
				if err := db.Exec("DROP INDEX IF EXISTS " + idx).Error; err != nil {
					return err
				}
			}
			for _, stmt := range []string{
				"CREATE UNIQUE INDEX IF NOT EXISTS idx_rental_room_location ON rooms(community, room_no)",
				"CREATE UNIQUE INDEX IF NOT EXISTS idx_rental_bill_room_period ON bills(room_id, period)",
				"CREATE UNIQUE INDEX IF NOT EXISTS idx_meter_record_room_period ON meter_records(room_id, period)",
				"CREATE UNIQUE INDEX IF NOT EXISTS idx_rental_fee_item_key ON fee_items(`key`)",
			} {
				if err := db.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	})

	// 台账数据隔离与归属（功能随 v0.6.0 发布）。
	//
	// 老库升级后行为必须与升级前一致：全部业务数据归 0 号「公共台账」台账，
	// 全部现有用户加入该台账，原全局权限平移到成员关系上。想隔离的新用户
	// 由管理员另建台账并单独加入。详见 ledger.go 与 migrate_ledger.go。
	//
	// ⚠️ 迁移版本用 0.5.1 而不是 0.6.0：升级阶梯只跑「迁移版本 ≤ 应用 VERSION」
	// 的迁移。本功能尚未发版（dev 包 VERSION=0.5.1），若迁移标 0.6.0 会被跳过，
	// 老库升级会丢权限。发版时：已装 0.5.1 的库迁移记录为 0.5.1 ≤ 新版本号
	// 不重复跑，全新库正常跑。护栏见 version_gate_test.go。
	//
	// 0.5.2 起这条迁移只在**老库**上有效（见 legacyTenantDataExists）：全新
	// 安装没有账号也没有历史权限，跑它只会留下一张空的公共台账。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.5.1",
		Name:    "rental_ledger_data_isolation",
		// DDL（ALTER TABLE / 索引重建）在 SQLite 上不能安全地包在事务里，
		// 与 0.3.3 同策略：整段迁移以 NoTx 执行，靠 IF NOT EXISTS 与
		// 列存在性判断保证可重入。
		NoTx: true,
		Upgrade: func(db *gorm.DB) error {
			if err := migrateOrgEraSchema(db); err != nil {
				return err
			}
			return migrateAccessToLedgers(db)
		},
	})

	// 0.5.2：台账模型换成「个人台账 + 共同台账」。
	//
	// 只做加法：老台账补 kind/owner、成员行补 role/status、给每个存量账号建
	// 个人台账；**业务数据一行不动**，老用户升级后仍在自己原来的台账里看到
	// 原来的数据。DDL（DROP INDEX）同样不包事务，理由同 0.5.1。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.5.2",
		Name:    "rental_personal_ledgers",
		NoTx:    true,
		Upgrade: migratePersonalLedgers,
	})

	// 0.6.10：租户登录与角色权限（见 docs/07-租户登录与角色权限设计.md）。
	//
	// 只做加法：建 tenant_change_requests 表（AutoMigrate 已建）+ 两条索引。
	// **存量业务数据一行不动**——account_user_id 默认 0（未关联），老房东升级后
	// 看到的东西与升级前完全一致。
	//
	// 唯一索引 idx_rental_tenant_account 是「一个账号只能绑一条租户档案」的数据库
	// 兜底：用**部分索引**（WHERE account_user_id > 0），因为未关联的档案全是 0，
	// 普通唯一索引会立刻在第二行 0 上冲突。应用层在同一事务里已做双向校验，
	// 这条索引防的是并发双绑。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.6.10",
		Name:    "rental_tenant_portal",
		// DDL（CREATE INDEX）在 SQLite 上不宜包事务，与 0.5.1/0.5.2 同策略：
		// 靠 IF NOT EXISTS 保证可重入。
		NoTx:    true,
		Upgrade: migrateTenantPortal,
	})

	// 0.6.12：少交/多交结转（见 carryover.go，issue #5 需求 7）。
	//
	// 只做加法：bills 补 carry_in / payable 两列（AutoMigrate 已加）。
	// 存量账单的 payable 默认是 0，必须回填成等于本期费用，否则**老账单会显示
	// 应缴 0 元**、欠缴聚合也会算错。
	//
	// 回填口径：payable = total_amount、carry_in = 0——这正是「结转关闭」时的
	// 应有值，与升级前行为逐字一致；结转是按台账开关的，开启前不存在任何结转。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.6.12",
		Name:    "rental_bill_carryover_columns",
		Upgrade: migrateBillCarryover,
	})

	// 0.9.32：通用业务配置。表由 AutoMigrate 创建，这里幂等补齐默认配置，
	// 迁移旧版读数/金额小数位 schema，并同步升级配置名称与说明。
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.9.32",
		Name:    "rental_business_configs_seed",
		Upgrade: seedBusinessConfigs,
	})

	registerConfigs()

	// 删号守卫（0.5.2 新模型）：数据归属台账，所以「有数据的账号」不能一删了之。
	//   - 自己是共同台账的管理者：台账会变成无主（本版没有转让功能）→ 拒绝；
	//   - 个人台账里有业务数据（房源/租户/合同/抄表/账单/收款）→ 拒绝，
	//     免得把台账与数据一起变成孤儿。
	// 其它情况放行：清掉成员关系与空台账即可，业务数据留在它所属的台账里。
	database.RegisterUserDeleteGuard(func(db *gorm.DB, userID uint) (bool, error) {
		return userOwnsLedgerWithData(db, userID)
	})
	database.RegisterUserDeleteCleanup(func(db *gorm.DB, userID uint) error {
		if err := db.Where("user_id = ?", userID).Delete(&LedgerMember{}).Error; err != nil {
			return err
		}
		// v0.6.10：清掉该账号的租户侧痕迹。
		//   - 它是某条租户档案的登录账号 → 解绑（档案本身保留，房东仍能看到租客
		//     资料；重新关联新账号即可）；
		//   - 它提交过的资料变更申请 → 申请单里带 ApplicantUserID，账号没了会让
		//     审核历史的「谁提的」变成悬空引用；待审的那条一并清掉（账号都没了，
		//     审核已无意义），历史记录保留但清空申请人 id。
		if tableExists(db, "tenants") {
			if err := db.Model(&Tenant{}).Where("account_user_id = ?", userID).
				Update("account_user_id", uint(0)).Error; err != nil {
				return err
			}
		}
		if tableExists(db, "tenant_change_requests") {
			if err := db.Where("applicant_user_id = ? AND status = ?", userID, ChangeStatusPending).
				Delete(&TenantChangeRequest{}).Error; err != nil {
				return err
			}
			if err := db.Model(&TenantChangeRequest{}).Where("applicant_user_id = ?", userID).
				Update("applicant_user_id", uint(0)).Error; err != nil {
				return err
			}
		}
		// 空的无主台账一并清掉：个人台账只属于本人；共同台账能走到这里说明
		// 守卫已经确认它没有数据（有数据或自己是管理者的都被拦下了）。
		q := db.Where("owner_user_id = ?", userID)
		ids, err := businessDataLedgerIDs(db)
		if err != nil {
			return err
		}
		if len(ids) > 0 {
			q = q.Where("id NOT IN ?", ids)
		}
		if err := q.Delete(&Ledger{}).Error; err != nil {
			return err
		}
		// 0.5.x 时代的全局权限表：只有老库有，且 0.6 起不再读，顺手清掉。
		if tableExists(db, "rental_accesses") {
			if err := db.Where("user_id = ?", userID).Delete(&RentalAccess{}).Error; err != nil {
				return err
			}
		}
		return nil
	})

	apps.Register(apps.App{
		Name:        "rental",
		DisplayName: "租房管理",
		Icon:        "house",
		RoutePrefix: "/api/rental",
		NavPosition: 10,
		SetupAuth:   setupRoutesWithApprovalGate,
		// 公开路由（走 publicGroup 限流、免登录）：
		//   - 租客自助登记 /api/rental/apply/<token>（房源级 token）
		//   - 房源登记 /api/rental/room-apply/<token>（台账级 token，村委/中介场景）
		Setup: func(public *gin.RouterGroup, db *gorm.DB) {
			setupApplyPublicRoutes(public, db)
			setupRoomApplyPublicRoutes(public, db)
			setupLedgerInvitePublicRoutes(public, db)
		},
		// 管理后台只保留「账号」相关能力：注册审核（待审核用户通过/驳回）。
		// 台账由用户自己建、自己管成员；超管在业务数据上没有特权（0.5.2 起）。
		// 备份的本地上传恢复也挂在这一层（框架 backup 包不能改，见 backup_upload.go）。
		SetupAdmin: func(admin *gin.RouterGroup, db *gorm.DB) {
			// 管理端按细分权限收窄（2026-12-03）：待审用户/房东审核属于用户管理，
			// 备份上传、备份发邮件属于备份管理。超管恒通过，普通管理员必须勾选对应项。
			usersAdmin := admin.Group("")
			usersAdmin.Use(user.RequireAdminPerm(db, user.AdminPermUsers))
			backupAdmin := admin.Group("")
			backupAdmin.Use(user.RequireAdminPerm(db, user.AdminPermBackup))
			configsAdmin := admin.Group("")
			configsAdmin.Use(user.RequireAdminPerm(db, user.AdminPermConfigs))
			setupLedgerAdminRoutes(usersAdmin, db)
			setupBackupUploadRoutes(backupAdmin, db)
			setupBusinessConfigAdminRoutes(configsAdmin, db)
			// 备份发邮件（Gitee issue IKW41H 需求 8）：把备份当附件发到管理员已绑定邮箱。
			setupBackupEmailRoutes(backupAdmin, db)
			// 房东入驻申请的审核队列（平台管理员）
			setupLandlordReviewRoutes(usersAdmin, db)
		},
		// Migrate 在框架迁移阶段调用一次：把 db 注入给缴费提醒的调度任务
		// 与通知渠道层（QQ 网关等），并幂等升级业务配置与房源类型。
		//
		// 台账不再需要「启动时保证某行存在」：个人台账在注册钩子里建
		// （ensurePersonalLedger），共同台账由用户自己建；历史库由 0.5.2
		// 升级补齐。业务配置即使已有 0.9.32 升级记录，也会在每次启动时
		// 做一次 schema 检查，保证开发版或手工恢复的旧配置能继续升级。
		Migrate: func(db *gorm.DB) error {
			if err := migrateRoomHouseTypes(db); err != nil {
				return err
			}
			if err := seedBusinessConfigs(db); err != nil {
				return err
			}
			appDB = db
			notify.SetDB(db)
			return nil
		},
	})
}

// setupRoutes 挂载全部业务路由（框架 authGroup，登录后可用）。
//
// v0.6.0 起权限与数据范围都按**台账**判定：
//   - resolveLedger 先把本次请求的台账范围（?ledger_id= 或用户全部所属台账）
//     解析进 context；
//   - requireModule 做模块准入（跨台账并集口径，防误挡只读员工）；
//   - 各 handler 用 ledgerScope(c) 把查询收窄到可见台账，写入落到目标台账。
//
// 默认不传 ledger_id 时：查询范围 = 我的全部正式成员台账，写入落个人台账。
func setupRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 台账范围解析必须挂在所有业务路由之前。
	scoped := api.Group("", resolveLedger(db))

	// 租户角色门禁（v0.6.10）：租户对**全部业务接口**一律 403，业务路由组整体
	// 包一层。默认拒绝的口径保证将来新增业务路由忘检查也不会漏；租户唯一的
	// 入口是 /rental/portal（见 tenant_portal.go），挂在业务组之外。
	scoped = scoped.Group("", denyTenantRole())

	setupLedgerAuthRoutes(scoped, db)
	setupRoomRoutes(scoped, db)
	setupRoomMoveRoutes(scoped, db)
	setupRoomPhotoRoutes(scoped, db)
	setupRoomApplicationRoutes(scoped, db)
	setupTenantRoutes(scoped, db)
	setupTenantMemberRoutes(scoped, db)
	setupLandlordApplyRoutes(scoped, db)
	setupTenantAccountRoutes(scoped, db)
	setupApplicationRoutes(scoped, db)
	setupContractRoutes(scoped, db)
	setupAttachmentRoutes(scoped, db)
	setupMeterRoutes(scoped, db)
	setupCustomMeterRoutes(scoped, db)
	setupMeterPhotoRoutes(scoped, db)
	setupPaymentVoucherRoutes(scoped, db)
	setupBillRoutes(scoped, db)
	setupBillTemplateRoutes(scoped, db)
	setupCustomOrderRoutes(scoped, db)
	setupDataRoutes(scoped, db)
	setupStatsRoutes(scoped, db)
	setupFeeRoutes(scoped, db)
	setupVacancyRoutes(scoped, db)
	// 收据字段是当前用户的个人偏好，不依赖台账权限；租户已在 scoped 层被拒绝。
	setupReceiptRoutes(scoped, db)
	// 共享计费默认值：设置升为系统级后，员工在偏好设置里看不到计费默认组，
	// 开票/抄表弹窗的"跟随全局默认"改走这个接口。
	// 共享计费默认值：开票/收款弹窗的"跟随全局默认"走这个接口，归账单模块。
	scoped.GET("/rental/billing-defaults", requireModule(db, ModuleBills, PermView), handleBillingDefaults(db))
	// 通用业务配置：任一模块可看的登录用户均可读取，租户已在 scoped 层被拒绝。
	setupBusinessConfigRoutes(scoped, db)
	// 通知渠道是个人提醒配置，任一模块可看即允许绑自己的渠道。
	notify.SetupRoutes(scoped, db, requireAnyView(db))
}

// registerConfigs 注册系统级共享设置。数据共享后这些口径全员一套，由管理员在
// 系统配置里维护（v0.3.3 起从用户级偏好升级而来，迁移把原用户级值搬进系统级）。
//
// 分组口径（2026-10-13 用户要求继续优化配置页）：
//   - billing 「计费默认」：水电燃气单价、缴费周期这些「算钱」的默认值；
//   - rental  「租客登记与单据」：登记链接、AI 识别、单据抬头这些「对外」的东西；
//   - 其余沿用框架分组（general 站点设置 / access 访问控制）。
//     注意：Group 存的是英文键，中文标题由前端 ConfigGroupList 的 groupTitleMap 翻译，
//     两边要同步维护（此前「租房设置」这种中文组键直接当标题用，无法控制顺序与复用）。
func registerConfigs() {
	registerBillingConfigs()
	// 表种启停（电表/燃气表开关）随计费默认组一起登记：它决定「这个台账要不要
	// 收这一项」，与单价、周期同属「算钱」的口径（2026-10-30 粉丝反馈）。
	registerMeterConfigs()
	registerReceiptConfigs()
	registerReceiptSettingsConfig()
	registerRegisterConfigs()
	registerReferralConfigs()
	// 自动出账单（Gitee issue IKW41H 需求 4）：缴费日到了自动开单，默认关闭。
	registerAutoBillConfigs()
}

// registerBillingConfigs 计费默认组：算钱用的默认值，租户/账单可单独覆盖。
func registerBillingConfigs() {
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_water_mode", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeSelect,
		Default: waterModeMeter, Options: []string{waterModeMeter, waterModeMonthly},
		Group: "billing", Label: "水费计费方式",
		Description: "水费按吨按用量计，或包月每月固定金额；租户可单独改",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_water_price", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "5.00", Group: "billing", Label: "水费单价（元/吨）",
		Description: "按吨计费时的默认水价（元/吨），租户或账单可单独覆盖",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_water_monthly_fee", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "0.00", Group: "billing", Label: "水费包月金额（元/月）",
		Description: "计费方式为「包月」时的默认水费（元/月），租户可单独设置（如 40）",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_elec_price", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "1.20", Group: "billing", Label: "电费单价（元/度）",
		Description: "生成账单时的默认电价（元/度），租户或账单可单独覆盖",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_elec_peak_price", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "1.50", Group: "billing", Label: "峰时电价（元/度）",
		Description: "启用峰谷分时电价的房源，默认峰段单价（元/度）；房源或账单可单独覆盖",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_elec_valley_price", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "0.60", Group: "billing", Label: "谷时电价（元/度）",
		Description: "启用峰谷分时电价的房源，默认谷段单价（元/度）；房源或账单可单独覆盖",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_gas_price", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "3.50", Group: "billing", Label: "燃气单价（元/方）",
		Description: "生成账单时的默认气价（元/方），租户或账单可单独覆盖",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_pay_cycle", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeSelect,
		Default: payCycleMonthly,
		Options: []string{payCycleMonthly, payCycleBimonthly, payCycleQuarterly, payCycleSemiannual, payCycleAnnual},
		Group:   "billing", Label: "缴费周期",
		Description: "月付每月一张账单；两月付/季付/半年付/年付按 2/3/6/12 个月收一次固定费，水电仍按月抄；租户可单独改",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_pay_day", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeInt,
		Default: "0", Group: "billing", Label: "缴费日（每月几号）",
		Description: "默认缴费日（每月 1-31 号，当月没有这一天按月末算；0=不提醒）；租户可单独设置",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_remind_days", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeInt,
		Default: "3", Group: "billing", Label: "缴费提前提醒天数",
		Description: "缴费日前 N 天开始在总览与通知中提醒，0=当天才提醒；每个租户可单独覆盖",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: paymentRoundingConfigKey, Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeSelect,
		Default: paymentRoundingOff, Options: []string{paymentRoundingOff, paymentRoundingDown, paymentRoundingNearest, paymentRoundingUp},
		Group: "billing", Label: "收款金额抹零",
		Description: "默认关闭，不影响现有收款；开启后可选择向下抹零、四舍五入或向上进整，只调整本次实收记账金额，不改账单费用",
	})
}

// registerReceiptConfigs 租客登记与单据组：对外的东西（登记链接、AI 识别、单据抬头）。
func registerReceiptConfigs() {
	// AI 证件识别（租客自助登记用）：OpenAI 兼容视觉接口，默认指向智谱开放
	// 平台（glm-4v-flash 免费档）。总开关在第一位，关掉后登记页不显示识别按钮。
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: aiEnabledConfigKey, Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeBool,
		Default: "true", Group: "rental", Label: "启用 AI 识别",
		Description: "关闭后租客登记页不显示「AI 自动识别」，识别接口也直接拒绝；未填 API Key 时即使开着也不会显示（配了 Key 才真正可用）；识别失败不影响租客提交，可手动填写",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_ai_base_url", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "https://open.bigmodel.cn/api/paas/v4", Group: "rental", Label: "AI 识别接口地址",
		Description: "身份证照片识别走的服务地址（OpenAI 兼容，含版本号），保持默认即可，除非你用其它厂商",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_ai_api_key", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "", Group: "rental", Label: "AI 识别 API Key",
		Description: "在上面填的服务商申请（如智谱开放平台 open.bigmodel.cn，glm-4v-flash 有免费额度）；留空 = 关闭识别，租客登记页退化为手动填写",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_ai_model", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "glm-4v-flash", Group: "rental", Label: "AI 识别模型",
		Description: "必须支持图片输入，否则识别不到内容；默认 glm-4v-flash（智谱免费档）",
	})

	// 租客登记链接基址（2026-10-12 粉丝反馈：飞牛上登记链接提示 invalid token；
	// 2026-10-16 改为域名自动沿用，见 applications.go 的 gatewayDirectHost）。
	// 飞牛统一网关会先校验 NAS 登录态再转发，没有 NAS 账号的租客打不开网关路径，
	// 所以登记链接必须走应用自己的直连地址。留空 = 自动：网关域上沿用房东的
	// 请求 Host（IP 或 DDNS 域名都照用）配服务端口，直连端口上用
	// 当前访问地址。房东用内网 IP 访问、或要用与桌面不同的公网地址时，
	// 这里填租客能访问的地址（域名:端口 / 端口映射 / 内网穿透）。
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: applyBaseConfigKey, Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "", Group: "rental", Label: "租客登记链接基址",
		Description: "租客登记链接用哪个域名开头。留空自动推导：网关域上沿用你当前访问飞牛的地址（DDNS 域名会自动用上），端口换成应用端口，并使用不带网关前缀的直连路径。注意：飞牛 fn Connect 分享出来的应用域名同样要先登录飞牛账号，租客点开只会提示 invalid token，那种情况要把公网直连地址填到这里，如 http://zufang.example.com:8910",
	})

	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_property_name", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "", Group: "rental", Label: "单据抬头（出租方名称）",
		Description: "打印收费单据时的出租方/物业名称（显示在单据抬头）",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_contact", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "", Group: "rental", Label: "单据联系电话",
		Description: "打印收费单据时显示的联系电话，方便租客核对或回拨",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_receipt_note", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeString,
		Default: "", Group: "rental", Label: "单据底部备注",
		Description: "打印收费单据时显示在底部的提示文字，如收款方式或「谢谢惠顾」",
	})
}

// registerRegisterConfigs 访问控制组：注册审核与注册手机号（框架的 access 组）。
func registerRegisterConfigs() {
	// v0.6.0：注册审核开关。开户给别人用时打开，新注册账号先进「待审核」，
	// 管理员在用户管理里审核通过后才可用（首个管理员不受影响；个人台账在注册时就建好）。
	//
	// 2026-11-25 改默认关闭：注册流程已改为「注册普通账号 → 登录后选择身份」，
	// 若默认待审核，新账号一进来就被弹到等待页，身份根本没机会选、也进不了
	// 业务区，等于把新流程堵死。自用/小范围部署本就不需要审核；要开放给
	// 陌生人注册时，管理员在「系统配置 → 访问控制」里打开这个开关即可。
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "register_need_approval", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeBool,
		Default: "false", Group: "access", Label: "注册需管理员审核",
		Description: "开启后新注册账号为「待审核」，可登录但看不到任何业务数据，需管理员审核通过后才能使用；默认关闭，注册后即可选择身份并进入应用",
	})

	// 注册手机号（2026-10-11 粉丝需求）：管理员在用户列表里要能看出谁是谁。
	// 手机号只作联系/认人用途——不做唯一校验、不参与登录、不作为身份凭据。
	// Public: true —— 注册页（未登录）要读这两个开关来决定显不显示输入框、
	// 以及要不要标成必填；只暴露开关本身，不涉及任何用户数据。
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "register_phone_enabled", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeBool,
		Default: "true", Public: true, Group: "access", Label: "注册时收集手机号",
		Description: "关闭后注册页不显示手机号输入框；手机号仅用于管理员识别账号归属，不做登录凭据",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "register_phone_required", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeBool,
		Default: "true", Public: true, Group: "access", Label: "注册手机号必填",
		Description: "开启后不填手机号无法注册；仅在「注册时收集手机号」开启时生效",
	})

	// v0.6.10：租户门户总开关。关闭后注册页不再提供「我是租客」，注册接口拒绝
	// role=tenant；已有租户账号不受影响（仍可登录门户，房东仍可关联/解绑）。
	// Public: true —— 注册页（未登录）要读它决定显不显示「我是租客」选项。
	// 注意键名必须与 user 包的 tenantPortalConfigKey 逐字一致（那边拼的是常量，
	// 这里是字面量，改一处必须同步另一处）。
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key: "rental_tenant_portal_enabled", Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeBool,
		Default: "true", Public: true, Group: "access", Label: "开放租客登录",
		Description: "开启后注册页可选「我是租客」，租客注册后由房东在租户管理里关联账号才能看到自己的资料与账单；关闭后不再接受新的租客注册",
	})
}
