// meters.go — 抄表台账：每间房每月的水/电/燃气表读数记录，独立于账单存在。
//
// 账单里的读数是开票快照（结算口径），台账是按月的原始抄表记录：
// 季付房的中间月份、空置房、未开票的月份都可以记。创建账单时若该月
// 没有台账记录，会把账单上的当期读数自动沉淀一条，让现有抄表录入
// 习惯不变、台账自动积累；台账记录与账单互不回写。
package rental

import (
	"fmt"
	"math"
	"sort"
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

// 表种启停配置键（2026-10-30 粉丝反馈「能不能把用不到的功能关掉（电表 燃气表）」）。
//
// 只用得上水表的场景很常见（自建房、村委统管宿舍往往没有独立燃气表），
// 电表/燃气表留在界面上就是噪音：抄表要多填两格、账单多两列、房源表单多两行。
// 关掉后该表种在**抄表记录、抄表开票、账单列表与编辑、房源表单与详情、收费单据**
// 里都不再出现，且新生成的账单也不再收这一项（历史账单是快照，金额与单据不变）。
// 2026-12-10 起水表也提供开关（远程水表需锂电池与维护，个人房东成本高），三表口径一致。
const (
	// 水表开关（2026-12-10 粉丝需求）：远程水表要锂电池、要定期维护换电池，
	// 个人/小群体房东成本高；而水箱对本楼消防有兜底作用，是否启用水表应由房东自己定。
	// 与电/燃气一致：关掉后抄表/开票/账单/房源表单都不再出现水表，新账单也不再收水费，
	// 历史账单按快照不变。默认开启，存量行为零变化。
	meterWaterEnabledKey = "rental_water_enabled"
	meterElecEnabledKey  = "rental_elec_enabled"
	meterGasEnabledKey   = "rental_gas_enabled"

	// 导出与批量删除都要限制单次规模，避免一条请求把内存和 SQLite 变量占满。
	meterExportMaxRows     = 10000
	meterExportMaxIDs      = 1000
	meterBatchDeleteMaxIDs = 500
	meterBatchDeleteMaxRaw = 5000
)

// registerMeterConfigs 注册表种开关（系统级默认全开，台账可各自覆盖）。
// 默认 "true" 是刻意的：存量用户升级后行为与升级前一模一样，要用的人自己去关。
func registerMeterConfigs() {
	for _, def := range []struct{ key, label string }{
		{meterWaterEnabledKey, "启用水表"},
		{meterElecEnabledKey, "启用电表"},
		{meterGasEnabledKey, "启用燃气表"},
	} {
		sysconfig.RegisterConfig(sysconfig.ConfigDef{
			Key: def.key, Scope: sysconfig.ScopeSystem, Type: sysconfig.TypeBool,
			Default: "true", Group: "billing", Label: def.label,
			Description: "关掉后抄表记录、抄表开票、账单、房源表单都不再出现这个表，" +
				"新生成的账单也不再收这一项（已开出的账单是快照，金额与单据不变）；" +
				"只用得上水表的房东可以关掉",
		})
	}
}

// meterEnabled 某台账某表种是否启用：台账覆盖 → 系统级 → 默认启用。
func meterEnabled(db *gorm.DB, key string, ledgerID uint) bool {
	return ledgerConfigString(db, key, ledgerID, "true") == "true"
}

// meterSwitches 某台账生效的表种开关（前端据此隐藏用不到的表）。
type meterSwitches struct {
	LedgerID     uint `json:"ledger_id"`
	WaterEnabled bool `json:"water_enabled"`
	ElecEnabled  bool `json:"elec_enabled"`
	GasEnabled   bool `json:"gas_enabled"`
}

func meterSwitchesFor(db *gorm.DB, ledgerID uint) meterSwitches {
	return meterSwitches{
		LedgerID:     ledgerID,
		WaterEnabled: meterEnabled(db, meterWaterEnabledKey, ledgerID),
		ElecEnabled:  meterEnabled(db, meterElecEnabledKey, ledgerID),
		GasEnabled:   meterEnabled(db, meterGasEnabledKey, ledgerID),
	}
}

// MeterRecord 每房每月的三表读数。(room, period) 唯一，
// 重复录入按覆盖处理（改数即重新保存）。UserID 是「录入人」戳。
type MeterRecord struct {
	ID       uint   `gorm:"primarykey" json:"id"`
	UserID   uint   `gorm:"index" json:"-"`
	LedgerID uint   `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"` // 归属台账
	RoomID   uint   `gorm:"index" json:"room_id"`
	Period   string `gorm:"not null;index" json:"period"` // YYYY-MM
	// ReadAt 抄表时间（2026-10-30 粉丝反馈「水表能不能添加上抄时间」）。
	//
	// 账期只说明「这是哪个月的表」，回答不了「几号上门抄的」——房东与租客核对
	// 读数争议（换表、漏抄、代抄）要看时点。存 YYYY-MM-DD（日期粒度足够，
	// 手填成本最低），空串 = 没填（老数据或用户不想记）。
	// **不参与任何计费**，纯粹是台账凭证。
	ReadAt string  `gorm:"size:10" json:"read_at"`
	Water  float64 `gorm:"default:0" json:"water"`
	Elec   float64 `gorm:"default:0" json:"elec"`
	Gas    float64 `gorm:"default:0" json:"gas"`
	Note   string  `json:"note"`
	// AutoSettled 标记「随账单生成」的占位台账行（GitHub issue #18）。
	// 开票时 settleMeterRecord 顺手沉淀一条读数全 0 的记录，房东其实还没上门抄表；
	// 「待抄房间」若把它算作已录，真正待抄的房就永远不出现在催抄列表里。
	// 手工录入/集中抄表保存时清掉该标记；老数据默认 false，行为与现状逐字一致。
	AutoSettled bool `gorm:"column:auto_settled;default:false" json:"-"`

	// 按账单金额计费（GitHub issue #8，2026-12-03 粉丝需求）。
	//
	// 场景：水电气由水务/电力/燃气公司上门抄表并在官方小程序出账，房东只需照抄
	// 最终金额；且是阶梯差价 + 固定排污附加费，按固定单价换算根本对不上。
	//
	// 语义：某表种的 BillXxxAmount **> 0 时**，本期该表种直接按这个金额收，
	// 读数（Water/Elec/Gas）只作备注留存、不参与计算；为 0 时行为与改造前完全
	// 一致（按读数差 × 单价）。用「0 = 未启用」而不是加一个全局开关：房东可能
	// 这月照抄金额、下月又想按读数算，逐月逐表种独立更灵活，且存量数据零影响。
	BillWaterAmount float64 `gorm:"default:0" json:"bill_water_amount"`
	BillElecAmount  float64 `gorm:"default:0" json:"bill_elec_amount"`
	BillGasAmount   float64 `gorm:"default:0" json:"bill_gas_amount"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// meterRow 台账出参：附加房号与上期读数/本期用量（服务端算好，跨页也准确）。
type meterRow struct {
	MeterRecord
	RoomNo     string  `gorm:"-" json:"room_no"`
	Community  string  `gorm:"-" json:"community"`
	Building   string  `gorm:"-" json:"building"`
	Unit       string  `gorm:"-" json:"unit"`
	PrevWater  float64 `gorm:"-" json:"prev_water"`
	PrevElec   float64 `gorm:"-" json:"prev_elec"`
	PrevGas    float64 `gorm:"-" json:"prev_gas"`
	UsageWater float64 `gorm:"-" json:"usage_water"`
	UsageElec  float64 `gorm:"-" json:"usage_elec"`
	UsageGas   float64 `gorm:"-" json:"usage_gas"`
	// PhotoCount 该房该账期的抄表照片数（水/电/燃气合计）。列表页据此显示
	// 「照片 n」入口，不必为每一行再发一次请求；点开才按房+账期取照片。
	PhotoCount int64 `gorm:"-" json:"photo_count"`
	// 本期账单：该房该账期已开票时给出金额，列表页直接显示「账单 ￥x」，
	// 并单列其中的自定义收费合计，避免新增的收费项目在抄表记录里看不出效果
	//（2026-10-17 粉丝反馈）。未开票时三者都是零值。
	BillID uint `gorm:"-" json:"bill_id"`
	// LeaseEndDate 该房在租租户的租约到期日；抄表记录「到期优先」开启时列表据此
	// 显示到期时间并排序（2026-12-11 业务配置）。
	LeaseEndDate string  `gorm:"-" json:"lease_end_date"`
	BillTotal    float64 `gorm:"-" json:"bill_total"`
	BillExtra    float64 `gorm:"-" json:"bill_extra"`
}

func init() {
	database.RegisterModels(&MeterRecord{})
}

func setupMeterRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 抄表模块按勾选放行：查看看台账，操作录/改读数，管理才能删。
	// 读并集、写单台账（详见 rooms.go 的同名说明）：抄表录入必须落在
	// 本次请求指定的那个台账里，且该台账要达到 edit 档。
	view := requireModule(db, ModuleMeters, PermView)
	edit := requireLedgerModule(db, ModuleMeters, PermEdit)
	full := requireLedgerModule(db, ModuleMeters, PermFull)
	api.GET("/rental/meter-records", view, handleMeterList(db))
	api.GET("/rental/meter-records/export", view, handleMeterExport(db))
	api.GET("/rental/meter-records/batch-context", view, handleMeterBatchContext(db))
	// 待抄房间（issue #16「置顶未抄」）：某账期还没录入读数的在租房间，按租约到期日排序。
	api.GET("/rental/meter-records/pending", view, handleMeterPending(db))
	api.POST("/rental/meter-records", edit, handleMeterUpsert(db))
	// 抄表记录批量导入（2026-12-26 粉丝需求）：现场多房间读数表按表头识别导入，
	// 只写抄表台账、不建账；预览与提交都要求指定台账且具备抄表操作档。
	api.GET("/rental/meter-records/import/template", requireModule(db, ModuleMeters, PermView), handleMeterRecordImportTemplate(db))
	api.POST("/rental/meter-records/import/preview", edit, handleMeterRecordImportPreview(db))
	api.POST("/rental/meter-records/import/commit", edit, handleMeterRecordImportCommit(db))
	// 下月抄表 CSV：模板是账单读操作；预览/提交会建账，必须同时具备账单 full
	// 与抄表 view，且由 handler 按每行房源所属台账再次复核。
	api.GET("/rental/meter-import/template", requireModule(db, ModuleBills, PermView), handleMeterImportTemplate(db))
	meterImportBillsFull := requireLedgerModule(db, ModuleBills, PermFull)
	meterImportMetersEdit := requireLedgerModule(db, ModuleMeters, PermEdit)
	api.POST("/rental/meter-import/preview", meterImportBillsFull, meterImportMetersEdit, handleMeterImportPreview(db))
	api.POST("/rental/meter-import/commit", meterImportBillsFull, meterImportMetersEdit, handleMeterImportCommit(db))
	api.POST("/rental/meter-records/batch-delete", full, handleMeterBatchDelete(db))
	api.DELETE("/rental/meter-records/:id", full, handleMeterDelete(db))
}

func handleMeterList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, pageSize := utils.NormalizePage(utils.Atoi(c.Query("page"), 1), utils.Atoi(c.Query("pageSize"), 20))
		query, empty := meterListQuery(db, c, nil)
		if empty {
			response.SuccessPage(c, []meterRow{}, 0, page, pageSize)
			return
		}

		var total int64
		if err := query.Count(&total).Error; err != nil {
			response.ErrorInternal(c, "查询抄表记录失败")
			return
		}
		rows := make([]meterRow, 0)
		if err := query.Order(meterListOrder(c, db)).
			Offset(utils.Offset(page, pageSize)).Limit(pageSize).
			Find(&rows).Error; err != nil {
			response.ErrorInternal(c, "查询抄表记录失败")
			return
		}

		fillMeterRows(db, c, rows)
		response.SuccessPage(c, rows, total, page, pageSize)
	}
}

// meterListQuery 是抄表列表与导出的唯一筛选入口，避免「列表看到什么、导出却多/少」
// 逐渐分叉。ids 非空时作为额外约束（勾选导出），空数组表示按当前筛选导出全部。
func meterListQuery(db *gorm.DB, c *gin.Context, ids []uint) (*gorm.DB, bool) {
	query, empty := scopeLedger(db.Model(&MeterRecord{}), c)
	if empty {
		return query, true
	}
	if len(ids) > 0 {
		query = query.Where("id IN ?", ids)
	}
	if period := strings.TrimSpace(c.Query("period")); period != "" {
		query = query.Where("period = ?", period)
	}
	// 账期区间（YYYY-MM，闭区间）：from/to 都可只给一端。
	if periodFrom := strings.TrimSpace(c.Query("period_from")); periodFrom != "" {
		query = query.Where("period >= ?", periodFrom)
	}
	if periodTo := strings.TrimSpace(c.Query("period_to")); periodTo != "" {
		query = query.Where("period <= ?", periodTo)
	}
	if roomID := utils.Atoi(c.Query("room_id"), 0); roomID > 0 {
		query = query.Where("room_id = ?", roomID)
	}
	// 开票状态筛选（抄表记录页的“未开票的订单筛选”）：与 fillMeterRows 的账单
	// 匹配口径一致（同房间、同账期、同台账），列表与导出共用本筛选入口。
	if billStatus := strings.TrimSpace(c.Query("bill_status")); billStatus == "billed" || billStatus == "unbilled" {
		existsBill := "EXISTS (SELECT 1 FROM bills WHERE bills.room_id = meter_records.room_id AND bills.period = meter_records.period AND bills.org_id = meter_records.org_id)"
		if billStatus == "unbilled" {
			query = query.Where("NOT " + existsBill)
		} else {
			query = query.Where(existsBill)
		}
	}
	query = applyRoomDimensionFilters(db, c, query, "room_id")
	return query, false
}

// meterListOrder 只允许白名单字段参与排序；房号与账单金额用标量子查询，
// 既不必 JOIN 主查询改变行数，也能保证排序在分页前发生。
func meterListOrder(c *gin.Context, db *gorm.DB) string {
	// 「到期优先」业务配置开启且用户未点列排序时：按租约到期日从近到远，未填的排最后。
	if strings.TrimSpace(c.Query("sort")) == "" && meterDueFirstEnabled(db) {
		tenantDue := "(SELECT NULLIF(t.lease_end_date, '') FROM tenants t WHERE t.room_id = meter_records.room_id AND t.org_id = meter_records.org_id AND t.active = 1 AND t.lease_end_date <> '' ORDER BY t.lease_end_date ASC LIMIT 1)"
		return "CASE WHEN " + tenantDue + " IS NULL THEN 1 ELSE 0 END ASC, " + tenantDue + " ASC, meter_records.period DESC, meter_records.room_id ASC, meter_records.id ASC"
	}
	return buildListOrder(map[string]string{
		"period":     "meter_records.period",
		"read_at":    "meter_records.read_at",
		"room_no":    "(SELECT r.room_no FROM rooms r WHERE r.id = meter_records.room_id AND r.org_id = meter_records.org_id)",
		"water":      "meter_records.water",
		"elec":       "meter_records.elec",
		"gas":        "meter_records.gas",
		"bill_total": "COALESCE((SELECT b.total_amount FROM bills b WHERE b.room_id = meter_records.room_id AND b.period = meter_records.period AND b.org_id = meter_records.org_id ORDER BY b.id DESC LIMIT 1), 0)",
		"created_at": "meter_records.created_at",
		"updated_at": "meter_records.updated_at",
	}, "period DESC, room_id ASC, id ASC", "room_id ASC, id ASC", c.Query("sort"), c.Query("order"))
}

var meterExportColumns = [...]string{
	"账期", "抄表时间", "房号",
	"水表读数", "上期水表", "用水量（吨）",
	"电表读数", "上期电表", "用电量（度）",
	"燃气读数", "上期燃气", "用气量（方）",
	"账单ID", "账单金额（元）", "其他收费（元）", "表盘照片数", "备注",
	// 2026-12-16「其他列表导出也核对」追加：列表的租约到期、按金额计费字段、
	// 是否随账单自动生成的占位记录。追加在末尾，导出句柄不依赖列下标。
	// issue #20：列头由「到期时间」改为「租约到期」，与待抄房间的「月到期」区分开。
	"租约到期", "是否自动生成", "按金额计水费", "按金额计电费", "按金额计燃气费",
	// 2026-12-26 导出回导：导出文件必须能原样导回「导入读数」。
	// 同一房号可能出现在不同小区/楼栋/单元，仅靠「房号」匹配会报「匹配到多套房源」，
	// 追加房源唯一标识与位置列；都放在末尾，不改既有列顺序。
	"房源ID", "小区", "楼栋", "单元",
	// 2026-12-26 用户要求：系统审计时间也支持显示与勾选导出；放末尾不改既有列顺序。
	"创建时间", "更新时间",
}

// handleMeterExport 导出当前筛选或勾选的抄表记录。权限与列表同档（view），
// 数据范围同样按台账收窄；空结果也输出表头，方便核对导出口径。
func handleMeterExport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ids, ok := parseMeterIDsQuery(c, meterExportMaxIDs)
		if !ok {
			return
		}
		rows := [][]string{meterExportColumns[:]}
		query, empty := meterListQuery(db, c, ids)
		if empty {
			writeExportRows(c, rows, "租房管理-抄表记录", c.Query("format"))
			return
		}
		records := make([]meterRow, 0)
		if err := query.Order(meterListOrder(c, db)).Limit(meterExportMaxRows).Find(&records).Error; err != nil {
			response.ErrorInternal(c, "导出抄表记录失败")
			return
		}
		fillMeterRows(db, c, records)
		formatter := loadMeterDisplayFormatter(db)
		switchesByLedger := make(map[uint]meterSwitches)
		switchesOf := func(ledgerID uint) meterSwitches {
			if sw, ok := switchesByLedger[ledgerID]; ok {
				return sw
			}
			sw := meterSwitchesFor(db, ledgerID)
			switchesByLedger[ledgerID] = sw
			return sw
		}
		for _, rec := range records {
			sw := switchesOf(rec.LedgerID)
			// 关闭的表种导出留空，而不是写 0：否则原样导回「导入读数」时，
			// 已关闭表种的 0 会被当成「填写了未启用表种」整行报错。
			reading := func(enabled bool, meter string, value float64) string {
				if !enabled {
					return ""
				}
				return formatter.exportReading(meter, value)
			}
			amount := func(enabled bool, value float64) string {
				if !enabled {
					return ""
				}
				return formatter.exportAmount(value)
			}
			waterEnabled, elecEnabled, gasEnabled := sw.WaterEnabled, sw.ElecEnabled, sw.GasEnabled
			rows = append(rows, []string{
				rec.Period, rec.ReadAt, rec.RoomNo,
				reading(waterEnabled, meterKindWater, rec.Water), reading(waterEnabled, meterKindWater, rec.PrevWater), reading(waterEnabled, meterKindWater, rec.UsageWater),
				reading(elecEnabled, meterKindElectric, rec.Elec), reading(elecEnabled, meterKindElectric, rec.PrevElec), reading(elecEnabled, meterKindElectric, rec.UsageElec),
				reading(gasEnabled, meterKindGas, rec.Gas), reading(gasEnabled, meterKindGas, rec.PrevGas), reading(gasEnabled, meterKindGas, rec.UsageGas),
				strconv.FormatUint(uint64(rec.BillID), 10), formatter.exportAmount(rec.BillTotal), formatter.exportAmount(rec.BillExtra),
				strconv.FormatInt(rec.PhotoCount, 10), rec.Note,
				rec.LeaseEndDate, billExportBoolLabel(rec.AutoSettled),
				amount(waterEnabled, rec.BillWaterAmount), amount(elecEnabled, rec.BillElecAmount), amount(gasEnabled, rec.BillGasAmount),
				strconv.FormatUint(uint64(rec.RoomID), 10), rec.Community, rec.Building, rec.Unit,
				formatExportAuditTime(rec.CreatedAt), formatExportAuditTime(rec.UpdatedAt),
			})
		}
		writeExportRows(c, rows, "租房管理-抄表记录", c.Query("format"))
	}
}

// formatExportAuditTime 系统创建/更新时间统一导出为 YYYY-MM-DD HH:mm:ss；零值输出空串。
func formatExportAuditTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02 15:04:05")
}

// parseMeterIDsQuery 接受重复参数与逗号分隔两种形式，并去重、限制上限。
func parseMeterIDsQuery(c *gin.Context, maxIDs int) ([]uint, bool) {
	values := c.QueryArray("ids")
	if len(values) == 0 {
		return nil, true
	}
	ids := make([]uint, 0, len(values))
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := strconv.Atoi(part)
			if err != nil || id <= 0 {
				response.ErrorBadRequest(c, "无效的抄表记录 ID")
				return nil, false
			}
			ids = append(ids, uint(id))
		}
	}
	ids = uniqueMeterIDs(ids)
	if len(ids) > maxIDs {
		response.ErrorBadRequest(c, "单次导出的抄表记录数量过多")
		return nil, false
	}
	return ids, true
}

func uniqueMeterIDs(ids []uint) []uint {
	seen := make(map[uint]struct{}, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// handleMeterBatchContext 集中抄表只取「本期记录 + 每房上期记录」，不再把台账
// 全部历史拉到前端。上期用房间驱动的关联子查询：每房只走一次索引查找，
// 避免先拉上万条历史再在内存里按房间扫描。
func handleMeterBatchContext(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		period := strings.TrimSpace(c.Query("period"))
		if !isValidPeriod(period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}

		current := make([]MeterRecord, 0)
		previous := make([]MeterRecord, 0)
		ledgerIDs := visibleLedgerIDs(c)
		if len(ledgerIDs) == 0 {
			response.Success(c, gin.H{"current": current, "previous": previous})
			return
		}

		if err := db.Table("meter_records AS m").
			Select("m.*").
			Joins("JOIN rooms AS r ON r.id = m.room_id AND r.org_id = m.org_id").
			Where("m.org_id IN ? AND m.period = ?", ledgerIDs, period).
			Order("m.room_id ASC, m.id DESC").
			Find(&current).Error; err != nil {
			response.ErrorInternal(c, "查询集中抄表数据失败")
			return
		}
		// 正常数据同房同月只有一条；历史脏数据重复时保留最新一条。
		seen := make(map[uint]struct{}, len(current))
		deduped := current[:0]
		for _, rec := range current {
			if _, ok := seen[rec.RoomID]; ok {
				continue
			}
			seen[rec.RoomID] = struct{}{}
			deduped = append(deduped, rec)
		}
		current = deduped

		// 从当前可见房间出发，每房取一条紧邻本期之前的记录；无上期记录的房间
		// 不出现在 previous 中，由前端回退到房源抄表底数。
		previousID := db.Table("meter_records AS p").
			Select("p.id").
			Where("p.org_id = rooms.org_id AND p.room_id = rooms.id AND p.period < ?", period).
			Order("p.period DESC, p.id DESC").
			Limit(1)
		if err := db.Table("rooms").
			Select("m.*").
			Joins("JOIN meter_records AS m ON m.id = (?)", previousID).
			Where("rooms.org_id IN ?", ledgerIDs).
			Order("rooms.id ASC").
			Find(&previous).Error; err != nil {
			response.ErrorInternal(c, "查询集中抄表上期读数失败")
			return
		}

		response.Success(c, gin.H{"current": current, "previous": previous})
	}
}

// fillMeterRows 批量补齐房号、上期读数与本期用量。
// 上期读数取同房间紧邻的上一条台账；首次记录对房间的抄表底数算用量，
// 读数小于上期（换表倒转）按 0 计。
//
// c 提供可见台账：台账记录与房间读数都只在本台账内取，跨台账的孤儿记录
// 不会出现在用量计算里。
func fillMeterRows(db *gorm.DB, c *gin.Context, rows []meterRow) {
	if len(rows) == 0 {
		return
	}
	roomIDs := make([]uint, 0, len(rows))
	rowIDs := make([]uint, 0, len(rows))
	for i := range rows {
		roomIDs = append(roomIDs, rows[i].RoomID)
		rowIDs = append(rowIDs, rows[i].ID)
	}
	roomNos := map[uint]string{}
	roomPlaces := map[uint][3]string{}
	initials := map[uint][3]float64{}
	rooms := make([]Room, 0, len(roomIDs))
	rq, _ := scopeLedger(db.Where("id IN ?", roomIDs), c)
	rq.Find(&rooms)
	for _, r := range rooms {
		roomNos[r.ID] = r.RoomNo
		roomPlaces[r.ID] = [3]string{r.Community, r.Building, r.Unit}
		initials[r.ID] = [3]float64{r.InitialWater, r.InitialElec, r.InitialGas}
	}

	// 每条列表记录只关联自己的上一条：SQL 关联子查询走
	// (org_id, room_id, period) 索引，结果最多 O(页大小)，不再拉全历史。
	type previousLink struct {
		RowID  uint
		PrevID uint
	}
	links := make([]previousLink, 0, len(rows))
	db.Table("meter_records AS m").
		Select("m.id AS row_id, (SELECT p.id FROM meter_records AS p WHERE p.org_id = m.org_id AND p.room_id = m.room_id AND p.period < m.period ORDER BY p.period DESC, p.id DESC LIMIT 1) AS prev_id").
		Where("m.id IN ?", rowIDs).
		Scan(&links)
	prevByRow := make(map[uint]uint, len(links))
	prevIDSet := make(map[uint]struct{}, len(links))
	for _, link := range links {
		prevByRow[link.RowID] = link.PrevID
		if link.PrevID > 0 {
			prevIDSet[link.PrevID] = struct{}{}
		}
	}
	previous := make([]MeterRecord, 0, len(prevIDSet))
	if len(prevIDSet) > 0 {
		prevIDs := make([]uint, 0, len(prevIDSet))
		for id := range prevIDSet {
			prevIDs = append(prevIDs, id)
		}
		pq, empty := scopeLedger(db.Where("id IN ?", prevIDs), c)
		if !empty {
			pq.Find(&previous)
		}
	}
	previousByID := make(map[uint]MeterRecord, len(previous))
	for _, rec := range previous {
		previousByID[rec.ID] = rec
	}

	// 在租租户的租约到期日（每房取最近一个非空到期日），供「到期优先」显示与排序。
	tenantDue := map[uint]string{}
	{
		var ts []Tenant
		tq, empty := scopeLedger(db.Where("room_id IN ? AND active = ? AND lease_end_date <> ?", roomIDs, true, ""), c)
		if !empty {
			tq.Find(&ts)
		}
		for _, t := range ts {
			if cur, ok := tenantDue[t.RoomID]; !ok || (t.LeaseEndDate != "" && t.LeaseEndDate < cur) {
				tenantDue[t.RoomID] = t.LeaseEndDate
			}
		}
	}
	for i := range rows {
		rows[i].RoomNo = roomNos[rows[i].RoomID]
		place := roomPlaces[rows[i].RoomID]
		rows[i].Community, rows[i].Building, rows[i].Unit = place[0], place[1], place[2]
		rows[i].LeaseEndDate = tenantDue[rows[i].RoomID]
		cur := [3]float64{rows[i].Water, rows[i].Elec, rows[i].Gas}
		prev := initials[rows[i].RoomID] // 首条记录对抄表底数算用量
		if prevID := prevByRow[rows[i].ID]; prevID > 0 {
			if rec, ok := previousByID[prevID]; ok {
				prev = [3]float64{rec.Water, rec.Elec, rec.Gas}
			}
		}
		rows[i].PrevWater, rows[i].PrevElec, rows[i].PrevGas = prev[0], prev[1], prev[2]
		rows[i].UsageWater = meterUsage(prev[0], cur[0])
		rows[i].UsageElec = meterUsage(prev[1], cur[1])
		rows[i].UsageGas = meterUsage(prev[2], cur[2])
	}

	// 抄表照片数：一次分组查询取本页涉及房间与账期的合计（水/电/燃气一起算），
	// 列表页据此显示「照片 n」，避免逐行请求（SQLite 单连接，N+1 代价高）。
	periods := make([]string, 0, len(rows))
	seen := map[string]bool{}
	for i := range rows {
		if !seen[rows[i].Period] {
			seen[rows[i].Period] = true
			periods = append(periods, rows[i].Period)
		}
	}
	type photoCount struct {
		RoomID uint
		Period string
		N      int64
	}
	counts := make([]photoCount, 0)
	pq, _ := scopeLedger(db.Model(&MeterPhoto{}), c)
	pq.Select("room_id, period, count(*) AS n").
		Where("room_id IN ? AND period IN ?", roomIDs, periods).
		Group("room_id, period").Scan(&counts)
	countByKey := map[string]int64{}
	for _, pc := range counts {
		countByKey[fmt.Sprintf("%d|%s", pc.RoomID, pc.Period)] = pc.N
	}
	for i := range rows {
		rows[i].PhotoCount = countByKey[fmt.Sprintf("%d|%s", rows[i].RoomID, rows[i].Period)]
	}

	// 本期账单：一次查出本页涉及的 (房间, 账期) 账单，列表页直接展示本期
	// 应收金额与其中的自定义收费合计（未开票的房间保持零值）。
	type billInfo struct {
		ID          uint
		RoomID      uint
		Period      string
		TotalAmount float64
		ExtraAmount float64
	}
	bills := make([]billInfo, 0)
	bq, _ := scopeLedger(db.Model(&Bill{}), c)
	bq.Select("id, room_id, period, total_amount, extra_amount").
		Where("room_id IN ? AND period IN ?", roomIDs, periods).Scan(&bills)
	billByKey := map[string]billInfo{}
	for _, b := range bills {
		billByKey[fmt.Sprintf("%d|%s", b.RoomID, b.Period)] = b
	}
	for i := range rows {
		if b, ok := billByKey[fmt.Sprintf("%d|%s", rows[i].RoomID, rows[i].Period)]; ok {
			rows[i].BillID = b.ID
			rows[i].BillTotal = b.TotalAmount
			rows[i].BillExtra = b.ExtraAmount
		}
	}
}

// float64PtrValue 取可选数值的值；未传按 0，负数归零。
func float64PtrValue(v *float64) float64 {
	if v == nil {
		return 0
	}
	return nonNegative(*v)
}

// meterUsage 本期用量：倒挂（换表）按 0。
func meterUsage(prev, now float64) float64 {
	if now < prev {
		return 0
	}
	return now - prev
}

// meterBaseline 连续抄表的下限基线：优先取最近一条有效上期读数，没有则回退房源底数。
type meterBaseline struct {
	value  float64
	source string // "上期" / "底数"
	valid  bool
}

// meterPreviousBaselines 按表种计算某房早于 period 的有效上期基线（限定同台账）。
// 上期记录缺字段、非有限数或负数时视为无效，回退房间底数；底数也无效则不拦截。
func meterPreviousBaselines(db *gorm.DB, room *Room, period string) (water, elec, gas meterBaseline) {
	prev, hasPrev := previousMeterRecord(db, room, period)
	pick := func(prevValue, initialValue float64) meterBaseline {
		if hasPrev && validMeterReading(prevValue) {
			return meterBaseline{value: prevValue, source: "上期", valid: true}
		}
		if validMeterReading(initialValue) {
			return meterBaseline{value: initialValue, source: "底数", valid: true}
		}
		return meterBaseline{}
	}
	if !hasPrev || prev == nil {
		return pick(0, room.InitialWater), pick(0, room.InitialElec), pick(0, room.InitialGas)
	}
	return pick(prev.Water, room.InitialWater), pick(prev.Elec, room.InitialElec), pick(prev.Gas, room.InitialGas)
}

// validateMeterAtLeastBaseline 校验显式传入的读数不小于基线；未传或基线无效时不拦。
func validateMeterAtLeastBaseline(label, unit string, raw *float64, baseline meterBaseline) string {
	if raw == nil || !baseline.valid || *raw >= baseline.value {
		return ""
	}
	return fmt.Sprintf("%s读数不能小于%s %.2f %s", label, baseline.source, baseline.value, unit)
}

// handleMeterUpsert 录入/修改一条抄表记录（同房同月覆盖）。
func handleMeterUpsert(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			RoomID uint   `json:"room_id" binding:"required"`
			Period string `json:"period" binding:"required"`
			// ReadAt 抄表时间（YYYY-MM-DD，选填）；ReadAtSet 让「显式清空」与
			// 「没传」区分开——编辑时用户可能要把填错的日期删掉。
			ReadAt *string  `json:"read_at"`
			Water  *float64 `json:"water"`
			Elec   *float64 `json:"elec"`
			Gas    *float64 `json:"gas"`
			Note   string   `json:"note"`
			// CheckPrevious 连续抄表专用：要求本次显式传入的读数不小于有效上期/底数。
			// 默认 false，保留单房换表倒挂按 0 计用量等既有行为。
			CheckPrevious bool `json:"check_previous"`
			// MeterReplaced 连续抄表专用：用户在「读数小于上期」弹窗里明确选择
			// 「换表继续」后置 true，跳过 CheckPrevious 下限校验；旧调用方不传保持原行为。
			MeterReplaced bool `json:"meter_replaced"`
			// 按账单金额计费（issue #8）：>0 时本期该表种直接按金额收，读数只作备注。
			BillWaterAmount *float64 `json:"bill_water_amount"`
			BillElecAmount  *float64 `json:"bill_elec_amount"`
			BillGasAmount   *float64 `json:"bill_gas_amount"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "抄表记录格式不正确，请检查房间、账期与读数")
			return
		}
		req.Period = strings.TrimSpace(req.Period)
		if !isValidPeriod(req.Period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		if !validateMeterReading(c, "水表", req.Water) ||
			!validateMeterReading(c, "电表", req.Elec) ||
			!validateMeterReading(c, "燃气表", req.Gas) {
			return
		}
		readAt, ok := normalizeReadAt(c, req.ReadAt)
		if !ok {
			return
		}
		room, ok := loadRoom(db, c, req.RoomID)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleMeters, PermEdit) {
			return
		}
		if req.CheckPrevious && !req.MeterReplaced {
			waterBase, elecBase, gasBase := meterPreviousBaselines(db, room, req.Period)
			if msg := validateMeterAtLeastBaseline("水表", "吨", req.Water, waterBase); msg != "" {
				response.ErrorBadRequest(c, msg)
				return
			}
			if msg := validateMeterAtLeastBaseline("电表", "度", req.Elec, elecBase); msg != "" {
				response.ErrorBadRequest(c, msg)
				return
			}
			if msg := validateMeterAtLeastBaseline("燃气表", "方", req.Gas, gasBase); msg != "" {
				response.ErrorBadRequest(c, msg)
				return
			}
		}

		// 已存在记录按 (房间, 账期) 覆盖；台账记录归属必须与房间同台账，
		// 跨台账的同名记录不参与覆盖（避免写到别的台账上）。
		var rec MeterRecord
		q, _ := scopeLedger(db.Where("room_id = ? AND period = ?", room.ID, req.Period), c)
		err := q.First(&rec).Error
		if err == nil {
			// 读数是部分更新语义：没传的字段保留原值，不能被 JSON 的零值
			// 语义静默覆盖成 0；显式传 0 仍是合法清零。
			if req.Water != nil {
				rec.Water = *req.Water
			}
			if req.Elec != nil {
				rec.Elec = *req.Elec
			}
			if req.Gas != nil {
				rec.Gas = *req.Gas
			}
			rec.Note = strings.TrimSpace(req.Note)
			// 金额是部分更新语义：旧客户端只改备注/读数时不能把已填金额清成 0；
			// 显式传 0 才表示清零。
			if req.BillWaterAmount != nil {
				rec.BillWaterAmount = nonNegative(*req.BillWaterAmount)
			}
			if req.BillElecAmount != nil {
				rec.BillElecAmount = nonNegative(*req.BillElecAmount)
			}
			if req.BillGasAmount != nil {
				rec.BillGasAmount = nonNegative(*req.BillGasAmount)
			}
			// 只覆盖客户端显式传了的抄表时间：没传就保留原值，
			// 免得「只改读数」把之前记的时间弄丢。
			if req.ReadAt != nil {
				rec.ReadAt = readAt
			}
			// 房东亲手录入即视为已抄（issue #18）：清占位标记，待抄列表不再催这间房。
			rec.AutoSettled = false
			if err := db.Save(&rec).Error; err != nil {
				response.ErrorInternal(c, "保存抄表记录失败")
				return
			}
			audit.Log(db, c, "rental_meter_upsert", "meter_record", rec.ID,
				fmt.Sprintf("房间 %d，账期 %s，更新抄表记录", rec.RoomID, rec.Period))
			response.Success(c, rec)
			return
		}
		// 老客户端首次录入时允许只传部分表种或只填官方账单金额（未传读数按
		// 0 起底），但读数和金额都空白的请求不能创建一条空台账。
		if req.Water == nil && req.Elec == nil && req.Gas == nil &&
			req.BillWaterAmount == nil && req.BillElecAmount == nil && req.BillGasAmount == nil {
			response.ErrorBadRequest(c, "请至少填写一项抄表读数或账单金额")
			return
		}
		rec = MeterRecord{
			UserID: currentUserID(c), LedgerID: room.LedgerID, RoomID: room.ID, Period: req.Period, // UserID 录入人戳
			ReadAt: readAt,
			Water:  float64PtrValue(req.Water), Elec: float64PtrValue(req.Elec), Gas: float64PtrValue(req.Gas), Note: strings.TrimSpace(req.Note),

			BillWaterAmount: float64PtrValue(req.BillWaterAmount),
			BillElecAmount:  float64PtrValue(req.BillElecAmount),
			BillGasAmount:   float64PtrValue(req.BillGasAmount),
		}
		if err := db.Create(&rec).Error; err != nil {
			response.ErrorInternal(c, "保存抄表记录失败")
			return
		}
		audit.Log(db, c, "rental_meter_upsert", "meter_record", rec.ID,
			fmt.Sprintf("房间 %d，账期 %s，新增抄表记录", rec.RoomID, rec.Period))
		response.Success(c, rec)
	}
}

// validateMeterReading 校验显式传入的抄表读数：必须是大于等于 0 的有限数。
// nil 表示没传，更新时保留原值、首次录入时按老客户端语义补 0。
func validateMeterReading(c *gin.Context, label string, raw *float64) bool {
	if raw != nil && !validMeterReading(*raw) {
		response.ErrorBadRequest(c, label+"读数不能为空，且必须为大于等于 0 的有限数字")
		return false
	}
	return true
}

func validMeterReading(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

// normalizeReadAtValue 校验并归一抄表时间字符串：空串表示没记/清空；
// 合法且不晚于今天的 YYYY-MM-DD 返回归一值；失败返回中文错误。
// 抄表是已经发生的动作，未来日期一定是误填（例如模板/测试数据带进来的未来日期）。
func normalizeReadAtValue(raw string) (string, string) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", ""
	}
	// 只收日期：房东手填「几号抄的」，不需要时分秒；带时间的输入截到日期，
	// 让前端直接传 datetime 字符串也能用。
	if len(v) > 10 {
		v = v[:10]
	}
	d, err := time.ParseInLocation("2006-01-02", v, time.Local)
	if err != nil {
		return "", "抄表时间格式应为 YYYY-MM-DD"
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	if d.After(today) {
		return "", "抄表时间不能晚于今天"
	}
	return v, ""
}

// isFutureReadAtDate 判断已归一的 YYYY-MM-DD 是否晚于今天；供导入等非 gin 校验路径复用。
func isFutureReadAtDate(v string) bool {
	d, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(v), time.Local)
	if err != nil {
		return false
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	return d.After(today)
}

// normalizeReadAt 校验并归一抄表时间：nil（没传）→ 空串 + 不写库；
// 空串（显式清空）→ 空串；合法且不晚于今天的 YYYY-MM-DD → 原样。
// 返回 (值, 是否继续)；校验失败时已写好 400，调用方直接 return。
func normalizeReadAt(c *gin.Context, raw *string) (string, bool) {
	if raw == nil {
		return "", true
	}
	v, msg := normalizeReadAtValue(*raw)
	if msg != "" {
		response.ErrorBadRequest(c, msg)
		return "", false
	}
	return v, true
}

func handleMeterDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 {
			response.ErrorBadRequest(c, "无效的记录 ID")
			return
		}
		// 删除前先确认记录在本次请求的可见台账内：越权一律按「不存在」处理，
		// 不泄漏记录是否存在。
		var rec MeterRecord
		if err := db.First(&rec, id).Error; err != nil || !inLedgerScope(c, rec.LedgerID) {
			response.ErrorNotFound(c, "抄表记录不存在")
			return
		}
		if !requireLedgerWrite(db, c, rec.LedgerID, ModuleMeters, PermFull) {
			return
		}
		result := db.Delete(&MeterRecord{}, id)
		if result.Error != nil {
			response.ErrorInternal(c, "删除抄表记录失败")
			return
		}
		if result.RowsAffected == 0 {
			response.ErrorNotFound(c, "抄表记录不存在")
			return
		}
		response.Success(c, gin.H{"deleted": true})
	}
}

// handleMeterBatchDelete 批量删除抄表记录。与单条删除保持同一语义：只删
// meter_record，不级联删除账单或表盘照片。不可见或所属台账没有 full 权限的
// ID 不再静默跳过，而是写进 failed 明细（原因可展示），其余在同一个事务内删除；
// deleted 字段保留给旧调用方（等于 success）。
func handleMeterBatchDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ids, ok := bindBatchIDs(c, "请选择要删除的抄表记录")
		if !ok {
			return
		}

		// 先按请求可见台账取候选，再逐条按对象所属台账复核 full 权限。
		// 不能只依赖路由上的 requireLedgerModule：未显式带 ledger_id 时，它
		// 校验的是个人台账，候选记录却可能来自多个共同台账。
		records := make([]MeterRecord, 0, len(ids))
		query, empty := scopeLedger(db.Where("id IN ?", ids), c)
		if !empty {
			if err := query.Find(&records).Error; err != nil {
				response.ErrorInternal(c, "查询抄表记录失败")
				return
			}
		}
		byID := make(map[uint]MeterRecord, len(records))
		roomIDSet := make(map[uint]struct{}, len(records))
		for _, rec := range records {
			byID[rec.ID] = rec
			roomIDSet[rec.RoomID] = struct{}{}
		}
		roomNos := make(map[uint]string, len(roomIDSet))
		if len(roomIDSet) > 0 {
			roomIDs := make([]uint, 0, len(roomIDSet))
			for id := range roomIDSet {
				roomIDs = append(roomIDs, id)
			}
			var rooms []Room
			if err := db.Select("id", "room_no", "community", "building", "unit", "floor").
				Where("id IN ?", roomIDs).Find(&rooms).Error; err == nil {
				for _, room := range rooms {
					roomNos[room.ID] = roomLocationLabel(room)
				}
			}
		}
		permReason := make(map[uint]string, len(records))
		for _, rec := range records {
			permReason[rec.ID] = batchLedgerPermReason(db, c, rec.LedgerID, ModuleMeters, PermFull)
		}

		res := newBatchResult(len(ids))
		toDelete := make([]uint, 0, len(records))
		for _, id := range ids {
			rec, exists := byID[id]
			if !exists {
				res.addFailure(id, "", "抄表记录不存在或无权操作")
				continue
			}
			name := strings.TrimSpace(roomNos[rec.RoomID] + " " + rec.Period)
			if reason := permReason[id]; reason != "" {
				res.addFailure(rec.ID, batchDisplayName(name, rec.ID), reason)
				continue
			}
			toDelete = append(toDelete, id)
		}

		if len(toDelete) > 0 {
			err := withImmediateTx(db, func(tx *gorm.DB) error {
				for _, id := range toDelete {
					rec := byID[id]
					result := tx.Where("id = ? AND org_id = ?", rec.ID, rec.LedgerID).Delete(&MeterRecord{})
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected == 0 {
						name := strings.TrimSpace(roomNos[rec.RoomID] + " " + rec.Period)
						res.addFailure(rec.ID, batchDisplayName(name, rec.ID), "记录不存在或已被删除")
						continue
					}
					res.addSuccess(rec.ID)
				}
				return nil
			})
			if err != nil {
				logger.Error("批量删除抄表记录失败: %v", err)
				response.ErrorInternal(c, "批量删除抄表记录失败")
				return
			}
		}
		audit.Log(db, c, "rental_meter_batch_delete", "meter_record", 0,
			fmt.Sprintf("批量删除抄表记录：共 %d 条，成功 %d 条，未删除 %d 条；请求 ID：%v", res.Total, res.Success, len(res.Failed), ids))
		response.Success(c, gin.H{
			"deleted":     res.Success,
			"total":       res.Total,
			"success":     res.Success,
			"success_ids": res.SuccessIDs,
			"failed":      res.Failed,
		})
	}
}

// settleMeterRecord 开票后把当期读数沉淀进台账：该月已有记录时不覆盖
// （台账是抄表时点的原始记录），失败不影响开票主流程。
// 记录继承账单的台账（= 房间台账），避免跨台账孤儿记录。
//
// 抄表时间（2026-10-30 新增）按开票当天记：这条记录本来就是「开票时顺手沉淀」的，
// 时点就是此刻。房东后来在台账里补填/改正都能覆盖（upsert 按房+账期）。
func settleMeterRecord(db *gorm.DB, bill *Bill) {
	var n int64
	q := db.Model(&MeterRecord{}).Where("room_id = ? AND period = ?",
		bill.RoomID, bill.Period)
	if ledgerColumnReady(db, "meter_records") {
		q = q.Where("org_id = ?", bill.LedgerID)
	}
	q.Count(&n)
	if n > 0 {
		return
	}
	db.Create(&MeterRecord{
		UserID: bill.UserID, LedgerID: bill.LedgerID, RoomID: bill.RoomID, Period: bill.Period,
		ReadAt: time.Now().Format("2006-01-02"),
		Water:  bill.WaterNow, Elec: bill.ElecNow, Gas: bill.GasNow,
		BillWaterAmount: bill.BillWaterAmount, BillElecAmount: bill.BillElecAmount, BillGasAmount: bill.BillGasAmount,
		Note: "随账单生成", AutoSettled: true,
	})
}

// syncMeterRecordFromBill 编辑账单（含抄表弹窗更新读数）后把三表当期读数
// 同步进抄表台账；该月还没有台账记录时按建账口径补一条。
//
// 为什么需要（2026-10-31 粉丝反馈「副号抄的数据界面不显示、账单却有」）：
// 水电表不在一处时，房东先抄水再抄电。第一遍抄表开票给每间房建了账并沉淀
// 台账（此时电还是上月旧值）；第二遍抄电走的是**更新账单**路径，旧代码只在
// 建账时沉淀、更新不回写——账单金额是对的，抄表记录页的电表读数却停在旧值。
// 与 settleMeterRecord 的「已有记录不覆盖」相反，这里是**用户刚刚改过的读数**，
// 账单即最新意图，台账必须跟上；备注等其它字段不动。
// 失败只记日志、不影响账单保存主流程（与 settle 同一容错口径）。
func syncMeterRecordFromBill(db *gorm.DB, bill *Bill, syncAmounts bool) {
	var rec MeterRecord
	q := db.Where("room_id = ? AND period = ?", bill.RoomID, bill.Period)
	if ledgerColumnReady(db, "meter_records") {
		q = q.Where("org_id = ?", bill.LedgerID)
	}
	if err := q.First(&rec).Error; err != nil {
		settleMeterRecord(db, bill)
		return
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
	// 只有请求显式带了金额字段才同步金额；旧客户端/只改备注的请求不能
	// 用账单里的旧 0 值覆盖抄表台账已填的官方账单金额。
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
		return
	}
	if err := db.Save(&rec).Error; err != nil {
		logger.Error("同步抄表台账失败（账单 %d / 房间 %d / %s）: %v", bill.ID, bill.RoomID, bill.Period, err)
	}
}

// meterPendingRow 某账期尚未录入读数的在租房间。
type meterPendingRow struct {
	RoomID uint   `json:"room_id"`
	RoomNo string `json:"room_no"`
	// Community/Building/Unit：多小区同房号时只写房号会被当成推送错了房间
	// （GitHub issue #18「推送房号错误」）；前端展示完整位置以自证正确。
	Community string `json:"community"`
	Building  string `json:"building"`
	Unit      string `json:"unit"`
	// MonthDueDate「月到期日」：该账期计费覆盖区间的最后一天（issue #20）。
	// 不是租约到期日（lease_end_date）——用户反馈「待抄房间显示的是合同到期时间」。
	MonthDueDate string `json:"month_due_date"`
	TenantName   string `json:"tenant_name"`
}

// meterMonthDueDate 某房某账期的「月到期日」= 该期计费覆盖区间的最后一天。
//
// 与账单的 CoverageEnd 同一口径：出账日锚点 1（自然月）→ 该月最后一天；
// 锚点 16 的 2026-11 期覆盖 11-16~12-15，月到期日就是 12-15；
// 「整单按缴费周期出账」的季付/年付房按整个周期（cycleMonths）算。
func meterMonthDueDate(cfg billingConfig, period string) string {
	months := 1
	if cfg.CycleBilling {
		months = cycleMonths(cfg.PayCycle)
	}
	_, end := coverageRange(period, cfg.AnchorDay, months)
	if len(end) == 7 {
		return coverageEndFromPeriod(end)
	}
	return end
}

// handleMeterPending 返回指定账期还没录读数的在租房间，按「月到期日」从近到远。
// 只用于「到期优先」开启且筛选到单一账期时置顶展示，不改动抄表记录本身的列表与导出。
//
// issue #20：
//   - 「到期时间」改为该账期的月到期日（coverage end），不再显示租户的租约到期日；
//   - 整单按缴费周期出账的季付/年付房，非到期月不进待抄（该账期不该抄）。
func handleMeterPending(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		period := strings.TrimSpace(c.Query("period"))
		if !isValidPeriod(period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}
		rq, empty := scopeLedger(db.Model(&Room{}), c)
		if empty {
			response.Success(c, []meterPendingRow{})
			return
		}
		var rooms []Room
		if err := rq.Find(&rooms).Error; err != nil {
			response.ErrorInternal(c, "查询房源失败")
			return
		}
		if len(rooms) == 0 {
			response.Success(c, []meterPendingRow{})
			return
		}
		roomIDs := make([]uint, 0, len(rooms))
		roomByID := make(map[uint]Room, len(rooms))
		for _, r := range rooms {
			roomIDs = append(roomIDs, r.ID)
			roomByID[r.ID] = r
		}
		// 有在租租户的房间才算「该抄」；空置房不催抄。
		var tenants []Tenant
		tq, _ := scopeLedger(db.Where("room_id IN ? AND active = ?", roomIDs, true), c)
		if err := tq.Find(&tenants).Error; err != nil {
			response.ErrorInternal(c, "查询租户失败")
			return
		}
		activeRoom := make(map[uint]struct{}, len(tenants))
		tenantsByRoom := make(map[uint][]Tenant, len(tenants))
		nameByRoom := make(map[uint]string, len(tenants))
		periodEnd := coverageEndFromPeriod(period)
		for _, t := range tenants {
			// 还没到入住日期的租户，本期不该抄（例如 12 月才入住的租客不催 11 月的表）。
			if t.MoveInDate != "" && t.MoveInDate > periodEnd {
				continue
			}
			activeRoom[t.RoomID] = struct{}{}
			tenantsByRoom[t.RoomID] = append(tenantsByRoom[t.RoomID], t)
			if nameByRoom[t.RoomID] == "" {
				nameByRoom[t.RoomID] = t.Name
			}
		}
		// 已录本期的房间。
		var recorded []uint
		recQ, _ := scopeLedger(db.Model(&MeterRecord{}).Where("period = ?", period), c)
		// issue #18：开票沉淀的占位行（读数与金额全 0）不算已录——房东还没真抄。
		// 真录了 0 用量会被手工 upsert 清掉 auto_settled，不受影响。
		recQ = recQ.Where("NOT (auto_settled = ? AND water = 0 AND elec = 0 AND gas = 0 AND bill_water_amount = 0 AND bill_elec_amount = 0 AND bill_gas_amount = 0)", true)
		recQ.Pluck("room_id", &recorded)
		done := make(map[uint]struct{}, len(recorded))
		for _, id := range recorded {
			done[id] = struct{}{}
		}
		// 台账级计费默认值按台账缓存，避免每间房都查一遍。
		defaultsByLedger := make(map[uint]roomBillingDefaults)
		rows := make([]meterPendingRow, 0, len(activeRoom))
		for id := range activeRoom {
			if _, ok := done[id]; ok {
				continue
			}
			r := roomByID[id]
			defaults, ok := defaultsByLedger[r.LedgerID]
			if !ok {
				defaults = loadRoomBillingDefaults(db, r.LedgerID)
				defaultsByLedger[r.LedgerID] = defaults
			}
			cfg := effectiveRoomBillingForTenantsWithDefaults(&r, tenantsByRoom[id], defaults)
			// 「整单按缴费周期出账」的房间只在到期月出账；非到期月不进待抄提醒。
			if cfg.CycleBilling && !fixedItemDue(db, &r, period) {
				continue
			}
			rows = append(rows, meterPendingRow{
				RoomID: id, RoomNo: r.RoomNo, Community: r.Community, Building: r.Building, Unit: r.Unit,
				MonthDueDate: meterMonthDueDate(cfg, period), TenantName: nameByRoom[id],
			})
		}
		sort.Slice(rows, func(i, j int) bool {
			a, b := rows[i].MonthDueDate, rows[j].MonthDueDate
			if (a == "") != (b == "") {
				return a != "" // 有到期日的排前面
			}
			if a != b {
				return a < b
			}
			return rows[i].RoomNo < rows[j].RoomNo
		})
		response.Success(c, rows)
	}
}
