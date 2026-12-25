// billing.go — 房间生效的计费与缴费设置。
//
// v0.2.3 起水费计费方式（按吨/包月）、水费金额、缴费周期（月付/季付/半年付/年付）、
// 缴费日与提前提醒天数都在租户上配置：每个租户可以不一样。租户没设置的项
// 回退到系统级全局默认（系统配置 → 计费默认，管理员维护、全员共享）。
//
// 账单仍然按房开（(room, period) 唯一），因此房间的生效设置取该房
// 在租租户的设置。水费/周期等既有设置沿用“第一个显式设置”的兼容规则；
// 租金、固定费与水电单价覆盖出现冲突时必须报错，不能静默取第一个人。
package rental

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/sysconfig"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// billingConfig 房间当前生效的计费与缴费设置（各字段都已解析成确定值）。
type billingConfig struct {
	WaterMode   string  // meter 按吨 / monthly 包月
	WaterAmount float64 // 按吨=元/吨；包月=元/月
	PayCycle    string  // monthly 月付 / quarterly 季付 / semiannual 半年付 / annual 年付
	PayDay      int     // 1-28；0=不提醒
	RemindDays  int     // 0-30
	// CycleBilling 整单按缴费周期出账（2026-12-01 粉丝反馈）：为 true 时账单
	// 不再每月一张，而是每个缴费周期一张（季付每 3 个月一张），固定费与包月
	// 水费按周期月数计、读数是一个周期的累计用量，提醒也只在周期到期前出现。
	CycleBilling bool
	// AnchorDay 出账日锚点（1-28，1=按自然月整月）。
	// 见 Tenant.BillingAnchorDay 与 bill_period.go 的说明。
	AnchorDay int
}

// roomBillingDefaults 是台账级计费默认值的快照，供单房与批量房源视图共用。
type roomBillingDefaults struct {
	waterMode       string
	waterPrice      float64
	waterMonthlyFee float64
	payCycle        string
	payDay          int
	remindDays      int
}

func (d roomBillingDefaults) waterAmount(mode string) float64 {
	if normalizeWaterMode(mode) == waterModeMonthly {
		return d.waterMonthlyFee
	}
	return d.waterPrice
}

// tenantBillingConflictError 表示同房多名在租租户对同一项计费覆盖给了不同值。
// 账单只能有一套金额，不能按登记顺序静默取第一个人的设置。
type tenantBillingConflictError struct {
	message string
}

func (e *tenantBillingConflictError) Error() string { return e.message }

func isTenantBillingConflict(err error) bool {
	var target *tenantBillingConflictError
	return errors.As(err, &target)
}

// roomBillingOverrideResolution 是房间账单实际采用的租户级覆盖结果。
// TenantID 只在能唯一归因时填写：单人房始终是该租户；多人房仅当恰好一名
// 租户提供了覆盖时填该租户，否则为 0，避免把合住账单误挂到某个人名下。
type roomBillingOverrideResolution struct {
	TenantID        uint
	Rent            float64
	SanitationFee   float64
	ManagementFee   float64
	ElecPrice       float64
	GasPrice        float64
	ElecPeakPrice   float64
	ElecValleyPrice float64
}

type tenantOverrideCandidate struct {
	tenantID uint
	name     string
	value    *float64
}

// resolveRoomBillingOverrides 应用「租户覆盖 > 房源默认/全局」的优先级。
// 指针 nil 表示继承；指针指向 0 是有效覆盖。多人同住时，同一字段的显式值必须
// 一致，否则返回可映射为 HTTP 400 的冲突错误，绝不静默取第一个。
func resolveRoomBillingOverrides(db *gorm.DB, room *Room, tenants []Tenant) (roomBillingOverrideResolution, error) {
	// 单价回退必须走台账覆盖 → 系统默认 → 代码默认。直接读系统默认会让
	// 已在台账设置里改过的电价/气价在租户覆盖解析时失效。
	elec := ledgerConfigFloat(db, "rental_elec_price", room.LedgerID, 1.2)
	gas := ledgerConfigFloat(db, "rental_gas_price", room.LedgerID, 3.5)
	if room.ElecPrice > 0 {
		elec = room.ElecPrice
	}
	if room.GasPrice > 0 {
		gas = room.GasPrice
	}
	peak, valley := resolveElecTOUPrices(db, room)
	out := roomBillingOverrideResolution{
		Rent:            room.DefaultRent,
		SanitationFee:   room.DefaultSanitationFee,
		ManagementFee:   room.DefaultManagementFee,
		ElecPrice:       elec,
		GasPrice:        gas,
		ElecPeakPrice:   peak,
		ElecValleyPrice: valley,
	}

	fields := []struct {
		label      string
		fallback   float64
		target     *float64
		candidates []tenantOverrideCandidate
	}{
		{label: "租金", fallback: out.Rent, target: &out.Rent},
		{label: "卫生费", fallback: out.SanitationFee, target: &out.SanitationFee},
		{label: "管理费", fallback: out.ManagementFee, target: &out.ManagementFee},
		{label: "电价", fallback: out.ElecPrice, target: &out.ElecPrice},
		{label: "燃气单价", fallback: out.GasPrice, target: &out.GasPrice},
		{label: "峰时电价", fallback: out.ElecPeakPrice, target: &out.ElecPeakPrice},
		{label: "谷时电价", fallback: out.ElecValleyPrice, target: &out.ElecValleyPrice},
	}
	for i := range fields {
		for _, tenant := range tenants {
			var value *float64
			switch i {
			case 0:
				value = tenant.RentOverride
			case 1:
				value = tenant.SanitationFeeOverride
			case 2:
				value = tenant.ManagementFeeOverride
			case 3:
				value = tenant.ElecPriceOverride
			case 4:
				value = tenant.GasPriceOverride
			case 5:
				value = tenant.ElecPeakPriceOverride
			case 6:
				value = tenant.ElecValleyPriceOverride
			}
			if value != nil {
				fields[i].candidates = append(fields[i].candidates, tenantOverrideCandidate{
					tenantID: tenant.ID, name: tenant.Name, value: value,
				})
			}
		}
	}

	contributingTenants := make(map[uint]struct{})
	for i := range fields {
		field := &fields[i]
		if len(field.candidates) == 0 {
			*field.target = field.fallback
			continue
		}
		chosen := *field.candidates[0].value
		for _, candidate := range field.candidates[1:] {
			if round2(chosen) != round2(*candidate.value) {
				details := make([]string, 0, len(field.candidates))
				for _, item := range field.candidates {
					name := strings.TrimSpace(item.name)
					if name == "" {
						name = fmt.Sprintf("租户#%d", item.tenantID)
					}
					details = append(details, fmt.Sprintf("%s：%g", name, *item.value))
				}
				return roomBillingOverrideResolution{}, &tenantBillingConflictError{
					message: fmt.Sprintf("同房在租租户的%s覆盖冲突（%s），请先统一", field.label, strings.Join(details, "，")),
				}
			}
		}
		*field.target = chosen
		for _, candidate := range field.candidates {
			contributingTenants[candidate.tenantID] = struct{}{}
		}
	}

	if len(tenants) == 1 {
		out.TenantID = tenants[0].ID
	} else if len(contributingTenants) == 1 {
		for id := range contributingTenants {
			out.TenantID = id
		}
	}
	return out, nil
}

// validateTenantBillingOverrideConflicts 校验“保存该租户后”的房间覆盖是否冲突。
// 用于租户登记/编辑/续租，提前给出 400，而不是等下次开账才发现无法成单。
func validateTenantBillingOverrideConflicts(db *gorm.DB, room *Room, candidate Tenant) error {
	// 已退租租户只是历史档案，不参与当前房间的计费覆盖冲突。否则编辑一条
	// 旧档案时会被当前在租租户的租金/单价覆盖错误拦住。
	if !candidate.Active {
		return nil
	}
	tenants := activeRoomTenants(db, room.ID, roomLedgerRef(room))
	out := make([]Tenant, 0, len(tenants)+1)
	for _, tenant := range tenants {
		if candidate.ID != 0 && tenant.ID == candidate.ID {
			// 同一条租户的旧快照不能作为“其他在租租户”参与比较。
			continue
		}
		out = append(out, tenant)
	}
	out = append(out, candidate)
	if len(out) < 2 {
		return nil
	}
	_, err := resolveRoomBillingOverrides(db, room, out)
	return err
}

// effectiveTenantRent 返回租户当前生效的月租金：显式覆盖（含 0）优先，否则继承房源。
func effectiveTenantRent(tenant *Tenant, room *Room) float64 {
	if tenant != nil && tenant.RentOverride != nil {
		return *tenant.RentOverride
	}
	return room.DefaultRent
}

// ---------------------------------------------------------------------------
// 台账范围（v0.6.0 数据隔离）下的查询与写入作用域
//
// ledgerScope(c) 给出本次请求「能看哪些台账」与「写哪个台账」，下列辅助函数
// 统一把它落到 SQL 上。每条读取 Room/Tenant/Bill/MeterRecord/Contract/
// FeeItem/BillItem/Payment 的查询都必须经这里过滤，漏一处就是跨台账越权；
// 写入一律从「父记录」继承台账，避免用构造出来的 ID 在别的台账里造孤儿行。
// ---------------------------------------------------------------------------

// visibleLedgerIDsScoped 本次请求的可见台账集合；nil/空表示调用方没有可见台账
// （应返回空结果，而不是退化成不过滤）。ledgerIDs 为 nil 时（后台任务、
// 已由调用方自行收窄的场景）返回 (nil, false) 表示不限台账。
func visibleLedgerIDsScoped(c *gin.Context) ([]uint, bool) {
	ledgerIDs := visibleLedgerIDs(c)
	if len(ledgerIDs) == 0 {
		return nil, true
	}
	return ledgerIDs, true
}

// scopeLedger 给任意查询加上可见台账过滤。empty=true 时调用方必须直接返回空
// 结果（用户不属于任何台账，什么也不该看到）。
func scopeLedger(q *gorm.DB, c *gin.Context) (*gorm.DB, bool) {
	ids := visibleLedgerIDs(c)
	if len(ids) == 0 {
		return q, true
	}
	return q.Where("org_id IN ?", ids), false
}

// scopeRoomQuery / scopeRooms 房源查询过滤。
func scopeRoomQuery(q *gorm.DB, c *gin.Context) (*gorm.DB, bool) { return scopeLedger(q, c) }

func scopeRooms(db *gorm.DB, c *gin.Context) *gorm.DB {
	q, _ := scopeLedger(db.Model(&Room{}), c)
	return q
}

// scopeTenants 租户查询过滤。
func scopeTenants(db *gorm.DB, c *gin.Context) *gorm.DB {
	q, _ := scopeLedger(db.Model(&Tenant{}), c)
	return q
}

// scopeBills 账单查询过滤。
func scopeBills(db *gorm.DB, c *gin.Context) *gorm.DB {
	q, _ := scopeLedger(db.Model(&Bill{}), c)
	return q
}

// scopeMeterRecords 抄表记录查询过滤。
func scopeMeterRecords(db *gorm.DB, c *gin.Context) *gorm.DB {
	q, _ := scopeLedger(db.Model(&MeterRecord{}), c)
	return q
}

// scopeContracts 合同查询过滤。
func scopeContracts(db *gorm.DB, c *gin.Context) *gorm.DB {
	q, _ := scopeLedger(db.Model(&Contract{}), c)
	return q
}

// scopeFeeItems 收费项目查询过滤。
func scopeFeeItems(db *gorm.DB, c *gin.Context) *gorm.DB {
	q, _ := scopeLedger(db.Model(&FeeItem{}), c)
	return q
}

// scopeBillItems 账单费用明细查询过滤。
func scopeBillItems(db *gorm.DB, c *gin.Context) *gorm.DB {
	q, _ := scopeLedger(db.Model(&BillItem{}), c)
	return q
}

// scopePayments 收款流水查询过滤。
func scopePayments(db *gorm.DB, c *gin.Context) *gorm.DB {
	q, _ := scopeLedger(db.Model(&Payment{}), c)
	return q
}

// inLedgerScope 判断已取出的记录是否落在本次请求的可见台账内。
// 按 ID 单条直取的查询必须再过这一关：否则换个 ID 就能读到别台账的数据。
// 越权一律按「不存在」处理（调用方回 404），不暴露记录是否存在。
func inLedgerScope(c *gin.Context, ledgerID uint) bool {
	ids := visibleLedgerIDs(c)
	if len(ids) == 0 {
		return false
	}
	for _, id := range ids {
		if id == ledgerID {
			return true
		}
	}
	return false
}

// writeLedgerID 本次请求的写入目标台账。resolveLedger 保证写路由上一定能取到
// （取不到时 requireLedgerModule 已挡下）；这里再兜一层，返回 ok=false 时
// 调用方应拒绝写入，而不是悄悄落到 0 号台账。
func writeLedgerID(c *gin.Context) (uint, bool) {
	_, writeLedger, single := ledgerScope(c)
	return writeLedger, single
}

// ledgerScopeColumnExists 探列：老库在 v0.6.0 迁移补齐 org_id 之前可能还没有该列，
// 此时按台账过滤会直接报「no such column」。后台任务与写路径用它在不依赖
// 台账解析的场景下降级为不过滤（与升级前行为一致）。
func ledgerScopeColumnExists(db *gorm.DB, table string) bool {
	var count int64
	if err := db.Raw(
		"SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = 'org_id'", table,
	).Scan(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// ledgerColumnReady 缓存各表的 org_id 列探测结果：列不会在进程运行中消失，
// 探测一次即可，避免每条 SQL 都查一次表结构。
var ledgerColumnCache sync.Map

func ledgerColumnReady(db *gorm.DB, table string) bool {
	if cached, ok := ledgerColumnCache.Load(table); ok {
		return cached.(bool)
	}
	ready := ledgerScopeColumnExists(db, table)
	cached, _ := ledgerColumnCache.LoadOrStore(table, ready)
	return cached.(bool)
}

// roomLedgerRef 房间的所属台账引用：计费设置解析用它限定「只看同台账的租户」。
// 恒返回非 nil，空房间（org_id=0）也走同一套语义。
func roomLedgerRef(room *Room) *uint {
	id := room.LedgerID
	return &id
}

// excludedFeeSet 把排除项目 key 列表转成集合（重算与出账时查命中用）。
func excludedFeeSet(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, k := range keys {
		set[k] = true
	}
	return set
}

// normalizeExcludedFeeKeys 清洗入参的排除项目 key：去空白、去空项、去重。
func normalizeExcludedFeeKeys(keys []string) []string {
	seen := make(map[string]bool, len(keys))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

// normalizeTags 清洗入参标签：去空白、去空项、去重，并限制单个标签长度
// （标签存成 JSON 数组，超长标签会把列表/筛选项挤变形）。
func normalizeTags(tags []string) []string {
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if len([]rune(t)) > 20 {
			t = string([]rune(t)[:20])
		}
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// effectiveRoomExcludedFees 房间生效的"不参与计费项目"：取第一个设置了排除项
// 的在租租户（与 effectiveRoomBilling 的"第一个显式设置"同规则），key 排序
// 返回。没有租户设置过排除（或房间空置）时返回 nil = 全部项目参与。
func effectiveRoomExcludedFees(db *gorm.DB, room *Room) []string {
	return effectiveRoomExcludedFeesForTenants(activeRoomTenants(db, room.ID, roomLedgerRef(room)))
}

// effectiveRoomExcludedFeesForTenants 用指定租户集合解析排除项。标准建账链
// 传入的是与目标账单区间重叠的租户，不能误用当前在租租户的快照。
func effectiveRoomExcludedFeesForTenants(tenants []Tenant) []string {
	for _, t := range tenants {
		if len(t.ExcludedFees) > 0 {
			keys := normalizeExcludedFeeKeys(t.ExcludedFees)
			sort.Strings(keys)
			return keys
		}
	}
	return nil
}

// activeRoomTenants 房间的在租租户，按登记先后（id 升序）。
//
// ledgerID 非 nil 时只取该台账的租户：房间属于某个台账，其计费设置也必须
// 只由同台账的租户决定，别台账的脏数据（或构造出的绑定）不能影响本台账口径。
// 老库在 v0.6.0 迁移跑完前可能还没有 org_id 列，此时退回不过滤，保持
// 升级前行为（否则启动期后台任务会拿到 no such column 报错）。
func activeRoomTenants(db *gorm.DB, roomID uint, ledgerID *uint) []Tenant {
	tenants := make([]Tenant, 0, 4)
	q := db.Where("room_id = ? AND active = ?", roomID, true)
	if ledgerID != nil && ledgerColumnReady(db, "tenants") {
		q = q.Where("org_id = ?", *ledgerID)
	}
	q.Order("id ASC").Limit(20).Find(&tenants)
	return tenants
}

// billPeriodTenants 返回与目标账单覆盖区间（老单无区间时按账期整月）重叠的
// 租户。历史账单不能套用当前在租租户，因此这里不按 active 过滤：已退租租户
// 只要租期覆盖该区间就仍是这张单的实际居住人。
//
// 返回值约定：成功但无匹配返回非 nil 空切片；数据库查询失败返回 nil，供
// 调用方 fail-open 防护（财务建账不能把查询失败当成“该期没有租户”）。
func billPeriodTenants(db *gorm.DB, room *Room, bill *Bill) []Tenant {
	if db == nil || room == nil || bill == nil {
		return nil
	}
	start, end := coverageStartOf(*bill), coverageEndOf(*bill)
	if _, ok := parseCoverageDate(start, false); !ok {
		start = coverageStartFromPeriod(bill.Period)
	}
	if _, ok := parseCoverageDate(end, true); !ok {
		end = coverageEndFromPeriod(bill.Period)
	}
	if _, ok := parseCoverageDate(start, false); !ok {
		return []Tenant{}
	}
	if _, ok := parseCoverageDate(end, true); !ok {
		return []Tenant{}
	}

	tenants := make([]Tenant, 0)
	q := db.Where("room_id = ?", room.ID)
	if ledgerColumnReady(db, "tenants") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	if err := q.Order("id ASC").Find(&tenants).Error; err != nil {
		logger.Error("rental: 查询账期租户失败 room=%d ledger=%d period=%s: %v", room.ID, room.LedgerID, bill.Period, err)
		return nil
	}
	out := make([]Tenant, 0, len(tenants))
	for i := range tenants {
		if tenantOverlaps(&tenants[i], start, end) {
			out = append(out, tenants[i])
		}
	}
	return out
}

// firstActiveTenant 该房第一个在租租户（按 id 升序，与 activeRoomTenants 同口径）。
// 用于取入住/退租日期做按天折算；没有在租租户返回 nil。
func firstActiveTenant(db *gorm.DB, room *Room) *Tenant {
	tenants := activeRoomTenants(db, room.ID, roomLedgerRef(room))
	if len(tenants) == 0 {
		return nil
	}
	return &tenants[0]
}

// tenantWaterAmount 租户对指定计费方式显式设置的金额；未设置返回 0。
func tenantWaterAmount(t Tenant, mode string) float64 {
	if normalizeWaterMode(mode) == waterModeMonthly {
		return t.WaterMonthlyFee
	}
	return t.WaterPrice
}

// configString 读取用户级字符串配置，缺失或空白时返回默认值。
func configString(db *gorm.DB, key string, userID uint, def string) string {
	v, err := sysconfig.GetConfig(db, key, userID)
	if err != nil || strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

// configInt 读取用户级整数配置，缺失或非法时返回默认值。
func configInt(db *gorm.DB, key string, userID uint, def int) int {
	v, err := sysconfig.GetConfig(db, key, userID)
	if err != nil || strings.TrimSpace(v) == "" {
		return def
	}
	n, perr := strconv.Atoi(strings.TrimSpace(v))
	if perr != nil {
		return def
	}
	return n
}

// globalWaterAmount 台账级默认水费金额：按吨读元/吨单价，包月读元/月金额。
//
// v0.6.0：改读**台账**口径（ledgerConfigFloat）：台账有覆盖用覆盖值，
// 没有则回退系统级（user_id=0），所以老库/公共台账读数不变。
func globalWaterAmount(db *gorm.DB, mode string, ledgerID uint) float64 {
	if normalizeWaterMode(mode) == waterModeMonthly {
		return ledgerConfigFloat(db, "rental_water_monthly_fee", ledgerID, 0)
	}
	return ledgerConfigFloat(db, "rental_water_price", ledgerID, 5.0)
}

// effectiveRoomBilling 解析房间生效的计费与缴费设置：逐项"第一个显式设置的
// 在租租户" → 全局默认。没有在租租户的房间（空置/已退租）直接用全局默认。
// 全局默认读系统级共享设置（user_id=0，管理员维护）。
func effectiveRoomBilling(db *gorm.DB, room *Room) billingConfig {
	tenants := activeRoomTenants(db, room.ID, roomLedgerRef(room))
	return effectiveRoomBillingForTenants(db, room, tenants)
}

// effectiveRoomBillingForTenants 用调用方给定的租户集合解析房间生效设置。
// 标准建账传目标账期租户，列表/房间展示仍可传当前在租租户，口径互不混淆。
func effectiveRoomBillingForTenants(db *gorm.DB, room *Room, tenants []Tenant) billingConfig {
	return effectiveRoomBillingForTenantsWithDefaults(room, tenants, loadRoomBillingDefaults(db, room.LedgerID))
}

func effectiveRoomBillingForTenantsWithDefaults(room *Room, tenants []Tenant, defaults roomBillingDefaults) billingConfig {
	// 水费计费方式：租户显式设置 → 全局默认（空值与未知值一律按吨）。
	mode := ""
	for _, t := range tenants {
		if m := parseWaterMode(t.WaterMode); m != "" {
			mode = m
			break
		}
	}
	if mode == "" {
		mode = defaults.waterMode
	}

	// 水费金额随最终方式取：该方式下第一个有显式金额的租户 → 全局默认金额。
	amount := 0.0
	for _, t := range tenants {
		if v := tenantWaterAmount(t, mode); v > 0 {
			amount = v
			break
		}
	}
	if amount <= 0 {
		// 房源级水费单价覆盖（按吨口径）优先于全局默认；包月仍取租户/全局。
		if mode != waterModeMonthly && room != nil && room.WaterPriceOverride != nil && *room.WaterPriceOverride > 0 {
			amount = *room.WaterPriceOverride
		} else {
			amount = defaults.waterAmount(mode)
		}
	}

	// 缴费周期：租户显式设置 → 全局默认。
	cycle := ""
	for _, t := range tenants {
		if c := parsePayCycle(t.PayCycle); c != "" {
			cycle = c
			break
		}
	}
	if cycle == "" {
		cycle = defaults.payCycle
	}

	// 缴费日：租户 0-28 的取值都算显式设置（0=不提醒）；-1 才回退全局。
	payDay := tenantFollowGlobal
	for _, t := range tenants {
		if t.PayDay >= 0 {
			payDay = t.PayDay
			break
		}
	}
	if payDay < 0 {
		payDay = defaults.payDay
	}

	// 提前提醒天数：租户 0-30 的取值都算显式设置；-1 回退全局。
	remind := tenantFollowGlobal
	for _, t := range tenants {
		if t.RemindDays >= 0 {
			remind = t.RemindDays
			break
		}
	}
	if remind < 0 {
		remind = defaults.remindDays
	}

	// 出账日锚点：取第一个设置了非默认锚点的在租租户；都没有则为 1（整月）。
	anchorDay := 1
	for _, t := range tenants {
		if t.BillingAnchorDay > 1 {
			anchorDay = anchorDayClamp(t.BillingAnchorDay)
			break
		}
	}

	return billingConfig{
		WaterMode:    mode,
		WaterAmount:  amount,
		PayCycle:     cycle,
		PayDay:       clampPayDay(payDay),
		RemindDays:   clampRemindDays(remind),
		CycleBilling: roomCycleBilling(tenants),
		AnchorDay:    anchorDay,
	}
}

func loadRoomBillingDefaults(db *gorm.DB, ledgerID uint) roomBillingDefaults {
	return roomBillingDefaults{
		waterMode:       normalizeWaterMode(ledgerConfigString(db, "rental_water_mode", ledgerID, waterModeMeter)),
		waterPrice:      ledgerConfigFloat(db, "rental_water_price", ledgerID, 5.0),
		waterMonthlyFee: ledgerConfigFloat(db, "rental_water_monthly_fee", ledgerID, 0),
		payCycle:        normalizePayCycle(ledgerConfigString(db, "rental_pay_cycle", ledgerID, payCycleMonthly)),
		payDay:          clampPayDay(ledgerConfigInt(db, "rental_pay_day", ledgerID, 0)),
		remindDays:      clampRemindDays(ledgerConfigInt(db, "rental_remind_days", ledgerID, defaultRemindDays)),
	}
}

// roomCycleBilling 房间是否按缴费周期整单出账：**任一在租租户开启即为开**。
//
// 为什么是「任一」而不是「第一个显式设置」：同一间房只有一张账单，两种出账
// 节奏无法并存；只要住在这间房里的人里有按季付整单结算的，这张单就必须按
// 周期开，否则会出现「他的水电被按月拆成三张单」的矛盾。默认关闭，未开启
// 时恒为 false，与改造前完全一致。
func roomCycleBilling(tenants []Tenant) bool {
	for _, t := range tenants {
		if t.CycleBilling {
			return true
		}
	}
	return false
}

// waterAmountForMode 指定计费方式下的水费金额：租户显式设置 → 全局默认。
// 账单里临时切换计费方式时用它取该方式的默认金额，避免沿用另一方式的金额。
func waterAmountForMode(db *gorm.DB, room *Room, mode string) float64 {
	return waterAmountForModeForTenants(db, room, mode, activeRoomTenants(db, room.ID, roomLedgerRef(room)))
}

// waterAmountForModeForBill 在账单临时切换水费方式时，只用该账单区间重叠的
// 租户设置；历史账单不能继承当前在租租户的水费金额。
func waterAmountForModeForBill(db *gorm.DB, room *Room, bill *Bill, mode string) float64 {
	return waterAmountForModeForTenants(db, room, mode, billPeriodTenants(db, room, bill))
}

func waterAmountForModeForTenants(db *gorm.DB, room *Room, mode string, tenants []Tenant) float64 {
	return waterAmountForModeForTenantsWithDefaults(room, mode, tenants, loadRoomBillingDefaults(db, room.LedgerID))
}

func waterAmountForModeForTenantsWithDefaults(room *Room, mode string, tenants []Tenant, defaults roomBillingDefaults) float64 {
	for _, t := range tenants {
		if v := tenantWaterAmount(t, mode); v > 0 {
			return v
		}
	}
	if normalizeWaterMode(mode) != waterModeMonthly && room != nil && room.WaterPriceOverride != nil && *room.WaterPriceOverride > 0 {
		return *room.WaterPriceOverride
	}
	return defaults.waterAmount(mode)
}

// handleBillingDefaults 给前端的**当前台账**计费默认值：
// 员工账号看不到系统配置页，抄表/开票弹窗的"跟随全局默认"从这里取。
//
// v0.6.0：按本次请求的台账返回（台账有覆盖用覆盖，没有回退系统级）。
// 不传 ledger_id 且只属于一个台账时自动兜底；多台账时必须显式指定，
// 否则没有"当前台账"可言，回退到系统级值。
func handleBillingDefaults(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ledgerID, _, single := ledgerScope(c)
		target := LegacySharedLedgerID
		if single || len(ledgerID) == 1 {
			target = ledgerID[0]
		}
		d := ledgerBillingDefaultsFor(db, target)
		sw := meterSwitchesFor(db, target)
		response.Success(c, gin.H{
			"ledger_id":         d.LedgerID,
			"water_mode":        d.WaterMode,
			"water_price":       d.WaterPrice,
			"water_monthly_fee": d.WaterMonthlyFee,
			"pay_cycle":         d.PayCycle,
			"pay_day":           d.PayDay,
			"elec_price":        d.ElecPrice,
			"elec_peak_price":   d.ElecPeakPrice,
			"elec_valley_price": d.ElecValleyPrice,
			"gas_price":         d.GasPrice,
			"remind_days":       d.RemindDays,
			"payment_rounding":  d.PaymentRounding,
			// 2026-12-22：收款弹窗据此提示「收不齐可补缴；开启结转后下期自动并入」。
			"carryover_enabled": carryoverEnabled(db, target),
			// 表种启停（2026-10-30 粉丝反馈）：抄表开票、房源表单、账单列表
			// 都要据此隐藏用不到的表，跟着计费默认一起下发最省一次请求。
			"water_enabled": sw.WaterEnabled,
			"elec_enabled":  sw.ElecEnabled,
			"gas_enabled":   sw.GasEnabled,
		})
	}
}

// clampPayDay 把缴费日收进 0-31（0=不提醒，负数按 0 处理）。
func clampPayDay(day int) int {
	if day < 0 {
		return 0
	}
	if day > payDayMax {
		return payDayMax
	}
	return day
}

// validateTenantBilling 校验租户的计费与缴费入参，返回空串表示通过。
// waterMode / payCycle 允许为空（跟随全局默认）。
func validateTenantBilling(waterMode string, waterPrice, waterMonthlyFee float64, payCycle string, payDay, remindDays int) string {
	if waterMode != "" && parseWaterMode(waterMode) == "" {
		return "水费计费方式无效，应为按吨（meter）或包月（monthly）"
	}
	if waterPrice < 0 || waterMonthlyFee < 0 {
		return "水费金额不能为负数"
	}
	if payCycle != "" && parsePayCycle(payCycle) == "" {
		return "缴费周期无效，应为月付（monthly）、两月付（bimonthly）、季付（quarterly）、半年付（semiannual）或年付（annual）"
	}
	if payDay < tenantFollowGlobal || payDay > payDayMax {
		return "缴费日应为 1-31 号（当月没有这一天按月末算），0 表示不提醒，-1 表示跟随全局默认"
	}
	if remindDays < remindDaysMin || remindDays > remindDaysMax {
		return "提前提醒天数应为 0-30，-1 表示跟随全局默认"
	}
	return ""
}
