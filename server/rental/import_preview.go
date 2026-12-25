// import_preview.go — 模板导入（账单 / 房源 / 租客）的「导入预览」与「逐条导入」。
//
// 需求（2026-12-13 用户明确）：
//   - 上传文件后先点「导入预览」，在弹窗表格里核对每一行；
//   - 预览里可以直接改不对的数据，改完这一行重新判定；
//   - 点「确定导入」后预览页不关，逐条推进；每行显示 等待导入 / 导入中 / 导入结束，
//     并提示是新增还是更新，报错时把原因显示出来；
//   - 租客导入要能在预览里逐行手选「新增 / 更新」，并显示相应的冲突情况。
//
// 口径约束：
//   - preview / check 全程只读，不落任何数据，可以反复预览；
//   - 逐行判定复用整批导入同一套解析与落库助手（parseTenantImportRow /
//     applyTenantImportRow / importRow / importRoomRow），不出现第二套校验；
//   - 老的整文件导入接口（POST /rental/{,rooms/,tenants/}import）保留不动，
//     旧客户端、脚本与备份回导继续可用；
//   - 租客同人识别由业务配置控制：默认只认「房源+姓名」（老口径），可切到
//     「身份证 → 手机号 → 房源+姓名」；无论哪种，预览都能逐行手选新增或更新。
package rental

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"smallgo/server/audit"
	"smallgo/server/logger"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 导入业务类型（路由与前端用同一个标识）。
const (
	importKindBills   = "bills"
	importKindRooms   = "rooms"
	importKindTenants = "tenants"
)

// 逐条导入的行级结果。
const (
	importStatusCreated = "created"
	importStatusUpdated = "updated"
	importStatusSkipped = "skipped"
	// importStatusImporting 是批次内的占位状态：同一行正在落库时，
	// 并发到的重复请求要立刻看到「导入中」而不是把同一份数据写两遍。
	importStatusImporting = "importing"
	// importStatusError 只用于 handler 内部判断「这一行没落库」：
	// 行级失败按 400 + 原因回给前端显示，不作为成功结果返回。
	importStatusError = "error"
)

// 逐条导入的行级动作。房源与账单的新增/更新由主键唯一性判定，只接受 auto / skip；
// 租客多了一维「这是不是同一个人」的判断，所以额外支持 create / update 手选。
const (
	importActionAuto   = "auto"
	importActionCreate = "create"
	importActionUpdate = "update"
	importActionSkip   = "skip"
)

// importPreviewMaxRows 单次预览的数据行上限。
//
// 为什么封顶：2MB 文件按房源模板 17 列最坏能拆出上万格，一次性返回既拖慢解析，
// 也会把手机端浏览器卡死。超限直接报错让用户拆分文件，比静默截断更安全
// （截断会让人以为已经全部导入）。
const importPreviewMaxRows = 3000

// importPreviewMaxCandidates 一行最多给出几个候选档案（再多没有选择价值）。
const importPreviewMaxCandidates = 6

// tenantImportRow 是租客模板一行的解析结果（金额与日期已校验，空值与 0 可区分）。
type tenantImportRow struct {
	Community          string
	RoomNo             string
	Name               string
	Phone              string
	IDCard             string
	Address            string
	EmergencyContact   string
	EmergencyPhone     string
	Tags               []string
	TagsSet            bool
	MoveInDate         string
	LeaseEndDate       string
	MoveOutDate        string
	Deposit            float64
	DepositSet         bool
	DepositItems       []DepositItem
	DepositItemsSet    bool
	InitWater          float64
	InitWaterSet       bool
	InitElec           float64
	InitElecSet        bool
	InitGas            float64
	InitGasSet         bool
	WaterMode          string
	WaterPrice         float64
	WaterPriceSet      bool
	WaterMonthlyFee    float64
	WaterMonthlyFeeSet bool
	PayCycle           string
	PayDay             int
	PayDaySet          bool
	RemindDays         int
	RemindSet          bool
	BillingAnchorDay   int
	BillingAnchorSet   bool
	CycleBilling       bool
	CycleBillingSet    bool
	ExcludedFeeNames   []string
	ExcludedFeesSet    bool
	Rent               float64
	RentSet            bool
	Notes              string
}

// ImportPreviewColumn 预览表格的一列；前端按它渲染表头与单元格编辑控件。
type ImportPreviewColumn struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Type     string   `json:"type"` // text | number | date | month | select
	Required bool     `json:"required,omitempty"`
	Options  []string `json:"options,omitempty"`
	Hint     string   `json:"hint,omitempty"`
}

// ImportPreviewTarget 一行数据在系统里对应到的既有实体。
type ImportPreviewTarget struct {
	Kind      string   `json:"kind"` // tenant | room | bill
	ID        uint     `json:"id"`
	Label     string   `json:"label"`
	Sub       string   `json:"sub,omitempty"`
	MatchBy   string   `json:"match_by,omitempty"` // id_card | phone | room_name | name | room | period
	Active    bool     `json:"active"`
	Conflicts []string `json:"conflicts,omitempty"`
}

// ImportPreviewRow 预览表格里的一行。
type ImportPreviewRow struct {
	Index      int                   `json:"index"`
	Line       int                   `json:"line"` // 原文件 Excel 行号（含表头）
	Values     map[string]string     `json:"values"`
	Suggested  string                `json:"suggested"` // create | update | skip | error
	Reason     string                `json:"reason,omitempty"`
	Target     *ImportPreviewTarget  `json:"target,omitempty"`
	Conflicts  []string              `json:"conflicts,omitempty"`
	Candidates []ImportPreviewTarget `json:"candidates,omitempty"`
	Errors     []string              `json:"errors,omitempty"`
	Warnings   []string              `json:"warnings,omitempty"`
	Locked     bool                  `json:"locked"` // true=不允许手动切换新增/更新
	Inactive   bool                  `json:"inactive,omitempty"`
	DupOf      int                   `json:"dup_of,omitempty"`
}

// ImportPreviewSummary 预览汇总（界面顶部统计卡）。
type ImportPreviewSummary struct {
	Total  int `json:"total"`
	Create int `json:"create"`
	Update int `json:"update"`
	Skip   int `json:"skip"`
	Error  int `json:"error"`
}

// ImportPreviewResult 预览接口响应。
type ImportPreviewResult struct {
	Kind           string                `json:"kind"`
	LedgerID       uint                  `json:"ledger_id"`
	Batch          string                `json:"batch"`
	Columns        []ImportPreviewColumn `json:"columns"`
	Rows           []ImportPreviewRow    `json:"rows"`
	Summary        ImportPreviewSummary  `json:"summary"`
	MaxRows        int                   `json:"max_rows"`
	Truncated      bool                  `json:"truncated,omitempty"`
	MatchRule      string                `json:"match_rule,omitempty"`
	AutoCreateRoom bool                  `json:"auto_create_room,omitempty"`
}

// ImportRowRequest 逐条导入的单行请求。
type ImportRowRequest struct {
	Batch    string         `json:"batch"`
	Index    int            `json:"index"`
	Values   map[string]any `json:"values"`
	Action   string         `json:"action"`
	TenantID uint           `json:"tenant_id"`
}

// ImportRowResult 逐条导入的单行结果。
type ImportRowResult struct {
	Index  int    `json:"index"`
	Line   int    `json:"line"`
	Status string `json:"status"`
	ID     uint   `json:"id,omitempty"`
	Label  string `json:"label,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ---------------------------------------------------------------------------
// 模板与列定义
// ---------------------------------------------------------------------------

// importKindSpec 一类导入的模板列与必需列。
type importKindSpec struct {
	Kind     string
	Template []string
	Required []string
}

func importKindSpecOf(kind string) (importKindSpec, error) {
	switch kind {
	case importKindRooms:
		return importKindSpec{Kind: importKindRooms, Template: append([]string(nil), roomColumns[:]...), Required: []string{"房号"}}, nil
	case importKindTenants:
		return importKindSpec{Kind: importKindTenants, Template: append([]string(nil), tenantColumns[:]...), Required: []string{"房号", "姓名"}}, nil
	case importKindBills:
		return importKindSpec{Kind: importKindBills, Template: append([]string(nil), billColumns...), Required: []string{"房号"}}, nil
	default:
		return importKindSpec{}, errors.New("不支持的导入类型：" + kind)
	}
}

// importPreviewColumnsOf 按模板列顺序给出前端渲染需要的列定义。
func importPreviewColumnsOf(kind string) []ImportPreviewColumn {
	spec, err := importKindSpecOf(kind)
	if err != nil {
		return nil
	}
	required := map[string]bool{}
	for _, col := range spec.Required {
		required[col] = true
	}
	out := make([]ImportPreviewColumn, 0, len(spec.Template))
	for _, col := range spec.Template {
		item := ImportPreviewColumn{Key: col, Label: col, Type: "text", Required: required[col]}
		switch {
		case col == "月份":
			item.Type = "month"
			item.Hint = "留空为当前月"
		case col == "入住日期" || col == "租约到期日" || col == "退租日期":
			item.Type = "date"
		case col == "水费模式":
			item.Type = "select"
			item.Options = []string{"按吨", "包月"}
			item.Hint = "留空跟随全局默认"
		case col == "缴费周期":
			item.Type = "select"
			item.Options = []string{"月付", "季付", "半年付", "年付"}
			item.Hint = "留空跟随全局默认"
		case col == "整单按周期出账":
			item.Type = "select"
			item.Options = []string{"是", "否"}
			item.Hint = "留空不改"
		case col == "房源类型":
			item.Type = "select"
			item.Options = []string{roomHouseTypeEstate, roomHouseTypeRural}
			item.Hint = "estate 小区住宅 / rural 自建房"
		case importColumnIsNumeric(col):
			item.Type = "number"
		}
		out = append(out, item)
	}
	return out
}

// importColumnIsNumeric 模板里所有金额/读数/天数列都用数字控件编辑（0 合法）。
func importColumnIsNumeric(col string) bool {
	switch col {
	case "租金", "上月水表", "本月水表", "上月电表", "本月电表", "上月燃气表", "本月燃气表",
		"水费单价", "电费单价", "燃气单价", "卫生费", "管理费", "已收金额",
		"默认租金", "默认卫生费", "默认管理费", "水表底数", "电表底数", "燃气表底数", "面积(㎡)",
		"押金", "水费包月金额", "缴费日", "提前提醒天数",
		"入住水表", "入住电表", "入住燃气表", "出账日锚点":
		return true
	}
	return false
}

// recordToValues 把模板列顺序的记录摊成「列名 → 值」。
func recordToValues(template []string, rec []string) map[string]string {
	values := make(map[string]string, len(template))
	for i, key := range template {
		if i < len(rec) {
			values[key] = strings.TrimSpace(rec[i])
		} else {
			values[key] = ""
		}
	}
	return values
}

// valuesToRecord 把前端提交（或缓存）的 values 还原成模板列顺序的记录。
func valuesToRecord(template []string, values map[string]string) []string {
	rec := make([]string, len(template))
	for i, key := range template {
		rec[i] = strings.TrimSpace(values[key])
	}
	return rec
}

// normalizeImportValues 把前端提交的单元格统一成字符串。
//
// 界面上的数字列是 <input type=number>，Vue 的 v-model 会把值转成 JSON number，
// 若这里坚持 map[string]string 就会「改一个数字就 400」；空值/null 也一样要接住。
// 浮点用最短表示回填，避免 900 变成 900.000000。
func normalizeImportValues(values map[string]any) map[string]string {
	out := make(map[string]string, len(values))
	for key, raw := range values {
		switch v := raw.(type) {
		case nil:
			out[key] = ""
		case string:
			out[key] = strings.TrimSpace(v)
		case float64:
			out[key] = strconv.FormatFloat(v, 'f', -1, 64)
		case int:
			out[key] = strconv.Itoa(v)
		case bool:
			out[key] = strconv.FormatBool(v)
		default:
			out[key] = strings.TrimSpace(fmt.Sprint(v))
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// 业务配置（差异化口径，默认保持老用户行为）
// ---------------------------------------------------------------------------

const (
	// tenantImportMatchBusinessConfigKey 租客导入同人识别口径。
	// room_name（默认）= 现行「同房源+同名」；identity = 先身份证、再手机号、最后房源+姓名。
	tenantImportMatchBusinessConfigKey = "tenant_import_match"
	tenantImportMatchRoomName          = "room_name"
	tenantImportMatchIdentity          = "identity"

	// tenantImportAutoCreateRoomBusinessConfigKey 租客导入遇到不存在的房源时：
	// 关闭（默认）保持老行为——该行报错跳过；开启后自动按「小区+房号」补建房源。
	tenantImportAutoCreateRoomBusinessConfigKey = "tenant_import_auto_create_room"
)

const (
	defaultTenantImportMatchConfigName                 = "租客导入：怎么判断是不是同一个人"
	defaultTenantImportMatchConfigDescription          = "默认「按房源+姓名」，与老版一致：同一间房里同名才算同一个人。改为「按身份证/手机号优先」后，身份证相同即同人（姓名或手机号不同会作为冲突列在预览里，由你确认）；没填身份证时按手机号相同认定同人，都没有再退回房源+姓名。只影响新的「导入预览 + 逐条导入」链路，老的整文件导入不变。"
	defaultTenantImportMatchConfigOptions              = "{\"options\":[{\"label\":\"按房源+姓名（默认，同一间房同名才算同一人）\",\"value\":\"room_name\"},{\"label\":\"按身份证/手机号优先（身份证相同即同人，其次手机号，再退回房源+姓名）\",\"value\":\"identity\"}]}"
	defaultTenantImportAutoCreateRoomConfigName        = "租客导入：房源不存在时自动建档"
	defaultTenantImportAutoCreateRoomConfigDescription = "默认关闭：租客导入遇到不存在的房号会报错跳过该行（老行为）。开启后自动按「小区+房号」建一间空房源再挂租户，适合先导租客、后补房源细节的台账。"
)

// tenantImportIdentityMatchEnabled 是否启用「身份证→手机号→房源+姓名」同人识别。
func tenantImportIdentityMatchEnabled(db *gorm.DB) bool {
	raw, ok := businessConfigRawValue(db, tenantImportMatchBusinessConfigKey)
	return ok && strings.TrimSpace(raw) == tenantImportMatchIdentity
}

// tenantImportAutoCreateRoomEnabled 租客导入是否允许自动补建房源。
func tenantImportAutoCreateRoomEnabled(db *gorm.DB) bool {
	raw, ok := businessConfigRawValue(db, tenantImportAutoCreateRoomBusinessConfigKey)
	return ok && strings.TrimSpace(raw) == "true"
}

// seedTenantImportConfigs 幂等补种两条租客导入业务配置（默认值 = 老口径）。
func seedTenantImportConfigs(db *gorm.DB) error {
	// 两次查库各用自己的目标变量：复用同一个 BusinessConfig 会把上一条记录的
	// 主键带进下一次 First 查询（GORM 按结构体主键加条件），导致
	// 「查不到 → 再插入 → 唯一索引冲突」。
	var matchConfig BusinessConfig
	err := db.Where("`key` = ?", tenantImportMatchBusinessConfigKey).First(&matchConfig).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := db.Create(&BusinessConfig{
			Name:        defaultTenantImportMatchConfigName,
			Key:         tenantImportMatchBusinessConfigKey,
			Type:        businessConfigTypeRadio,
			Value:       tenantImportMatchRoomName,
			Options:     defaultTenantImportMatchConfigOptions,
			Description: defaultTenantImportMatchConfigDescription,
			Enabled:     true,
			Sort:        22,
		}).Error; err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	var autoCreateConfig BusinessConfig
	if err := db.Where("`key` = ?", tenantImportAutoCreateRoomBusinessConfigKey).First(&autoCreateConfig).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(&BusinessConfig{
			Name:        defaultTenantImportAutoCreateRoomConfigName,
			Key:         tenantImportAutoCreateRoomBusinessConfigKey,
			Type:        businessConfigTypeSwitch,
			Value:       "false",
			Description: defaultTenantImportAutoCreateRoomConfigDescription,
			Enabled:     true,
			Sort:        23,
		}).Error
	} else if err != nil {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// 预览批次缓存
// ---------------------------------------------------------------------------

// importBatchDone 记录某一行上次成功导入的内容指纹与结果。
//
// 为什么要指纹：逐条导入必须能安全重试（网络抖动、用户再点一次「确定导入」），
// 同一行同样内容重复提交不能写第二遍；但用户在预览里改了数据、或把这一行
// 从「新增」改选成「更新」之后再导入，那是新的意图，必须放行。
type importBatchDone struct {
	Fingerprint string
	Status      string
	ID          uint
	Label       string
}

// importRowFingerprint 用动作 + 更新目标 + 各列值拼出稳定指纹。
func importRowFingerprint(action string, tenantID uint, values map[string]string, template []string) string {
	var sb strings.Builder
	sb.WriteString(action)
	sb.WriteByte(0)
	sb.WriteString(strconv.FormatUint(uint64(tenantID), 10))
	for _, key := range template {
		sb.WriteByte(0)
		sb.WriteString(strings.TrimSpace(values[key]))
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

// importBatch 缓存一次预览解析出的行，逐条导入只带行号与编辑后的值。
//
// 为什么要缓存：预览接口已经把 CSV/XLSX 解析了一遍，逐条导入若让前端把整份
// 2MB 文件重复上传，既慢又费流量。批次只存解析后的字符串行（用户自己填的内容），
// 不存任何库内数据；30 分钟未使用自动回收，单用户限 8 批。
type importBatch struct {
	mu        sync.Mutex
	ID        string
	Kind      string
	UserID    uint
	LedgerID  uint
	Rows      [][]string     // 与预览行的 index 一一对应
	Lines     []int          // 原文件 Excel 行号
	Inactive  []bool         // 导出表「状态」列标记的已退租行
	Seen      map[string]int // 文件内重复键 → 首次出现行号（与整批导入同口径）
	Done      map[int]importBatchDone
	ExpiresAt time.Time
}

func (b *importBatch) recordAt(index int) []string {
	if b == nil || index < 0 || index >= len(b.Rows) {
		return nil
	}
	return b.Rows[index]
}

func (b *importBatch) inactiveAt(index int) bool {
	if b == nil || index < 0 || index >= len(b.Inactive) {
		return false
	}
	return b.Inactive[index]
}

// lineAt 原文件里的 Excel 行号（表头算第 1 行）。
func (b *importBatch) lineAt(index int) int {
	if b == nil || index < 0 || index >= len(b.Lines) {
		return index + 2
	}
	return b.Lines[index]
}

const importBatchTTL = 30 * time.Minute

// importBatchLimitPerUser 单用户同时保留的预览批次数（防止反复预览撑爆内存）。
const importBatchLimitPerUser = 8

// importBatchLimitTotal 全进程同时保留的批次数上限：预览批次里存着整表的解析结果
// （含身份证明文，只在内存、不落盘），多人同时预览时必须有总闸门。
const importBatchLimitTotal = 200

var importBatches = struct {
	sync.Mutex
	m map[string]*importBatch
}{m: map[string]*importBatch{}}

// putImportBatch 先回收过期批次，再按用户配额淘汰最早过期的那一批。
func putImportBatch(batch *importBatch) {
	importBatches.Lock()
	defer importBatches.Unlock()
	now := time.Now()
	for id, b := range importBatches.m {
		if b.ExpiresAt.Before(now) {
			delete(importBatches.m, id)
		}
	}
	for {
		oldestID, oldest := "", time.Time{}
		userCount, total := 0, len(importBatches.m)
		for id, b := range importBatches.m {
			if id == batch.ID {
				continue
			}
			if b.UserID == batch.UserID {
				userCount++
			}
			if oldestID == "" || b.ExpiresAt.Before(oldest) {
				oldestID, oldest = id, b.ExpiresAt
			}
		}
		// 先按用户限额，再按全进程总限额；两者都靠淘汰最早过期的批次兜住。
		if userCount < importBatchLimitPerUser && total < importBatchLimitTotal {
			break
		}
		if oldestID == "" {
			break
		}
		delete(importBatches.m, oldestID)
	}
	importBatches.m[batch.ID] = batch
}

// takeImportBatch 按 ID + 用户 + 台账 + 类型取批次并续期；
// 换人或换台账都不能复用别人（或别的台账）的预览结果。
func takeImportBatch(id string, userID uint, ledgerID uint, kind string) (*importBatch, bool) {
	if id == "" {
		return nil, false
	}
	importBatches.Lock()
	defer importBatches.Unlock()
	batch, ok := importBatches.m[id]
	if !ok || batch.ExpiresAt.Before(time.Now()) {
		delete(importBatches.m, id)
		return nil, false
	}
	if batch.UserID != userID || batch.LedgerID != ledgerID || batch.Kind != kind {
		return nil, false
	}
	batch.ExpiresAt = time.Now().Add(importBatchTTL)
	return batch, true
}

// newImportBatchID 生成不可枚举的批次号。
func newImportBatchID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(buf)
}

// ---------------------------------------------------------------------------
// 租客同人识别（身份证 → 手机号 → 房源+姓名）
// ---------------------------------------------------------------------------

// tenantImportMatch 一条可能对应的系统档案及其匹配依据。
type tenantImportMatch struct {
	Tenant    Tenant
	RoomLabel string
	MatchBy   string // id_card | phone | room_name | name
}

// importIDCardKey 身份证比对口径：去空白、统一大写 X。
func importIDCardKey(v string) string {
	// 与库侧 SQL 完全一致：去空白与连字符、末位 X 大写，否则文件里写 110101-1990… 就匹配不到。
	v = strings.Join(strings.Fields(v), "")
	v = strings.ReplaceAll(v, "-", "")
	return strings.ToUpper(v)
}

// importPhoneKey 手机号比对口径：去空白、连字符与国际前缀。
func importPhoneKey(v string) string {
	return importPhoneKeyVariants(v)[0]
}

// importPhoneKeyVariants 返回一组等价写法，保证「文件带 +86 / 库存 +86」两个方向都能命中：
// 库侧 SQL 只去空白、连字符与 + 号，不会去掉 86 前缀，所以查询要同时给三种形态。
func importPhoneKeyVariants(v string) []string {
	v = strings.Join(strings.Fields(v), "")
	v = strings.ReplaceAll(v, "-", "")
	v = strings.ReplaceAll(v, "+", "")
	if v == "" {
		return nil
	}
	out := []string{v}
	if trimmed := strings.TrimPrefix(v, "86"); trimmed != v && len(trimmed) == 11 {
		out = append(out, trimmed)
	}
	if len(v) == 11 && !strings.HasPrefix(v, "86") {
		out = append(out, "86"+v)
	}
	return out
}

// tenantImportMatchLabel 匹配依据的中文说明（界面提示用）。
func tenantImportMatchLabel(matchBy string) string {
	switch matchBy {
	case "id_card":
		return "身份证号相同"
	case "phone":
		return "手机号相同"
	case "room_name":
		return "同房源同姓名"
	case "name":
		return "同名但在别的房源"
	default:
		return ""
	}
}

// matchTenantImportRow 按当前口径找这一行租客可能对应的系统档案。
//
// 口径（业务配置 tenant_import_match）：
//   - room_name（默认）：先比「同房源+同名+同租住状态」（与老版整批导入一致），
//     再补充列出身份证/手机号相同的其它档案作为候选，让人看得见、可选；
//   - identity：身份证相同即同人，其次手机号相同，都没有再退回房源+姓名。
//
// 返回按可信度从高到低排序；只读，不改任何数据。
func matchTenantImportRow(db *gorm.DB, ledgerID uint, roomID uint, name, phone, idCard string, inactiveRow bool, identity bool) []tenantImportMatch {
	out := make([]tenantImportMatch, 0, importPreviewMaxCandidates)
	seen := map[uint]bool{}
	roomCache := map[uint]string{}
	labelOf := func(id uint) string {
		if id == 0 {
			return ""
		}
		if v, ok := roomCache[id]; ok {
			return v
		}
		var room Room
		if err := db.Select("community", "building", "unit", "floor", "room_no").Where("id = ?", id).First(&room).Error; err != nil {
			roomCache[id] = ""
			return ""
		}
		label := roomLocationLabel(room)
		roomCache[id] = label
		return label
	}
	collect := func(where func(*gorm.DB) *gorm.DB, order string, matchBy string) {
		if len(out) >= importPreviewMaxCandidates {
			return
		}
		var list []Tenant
		q := db.Model(&Tenant{})
		if ledgerColumnReady(db, "tenants") {
			q = q.Where("org_id = ?", ledgerID)
		}
		q = where(q).Order(order).Limit(importPreviewMaxCandidates)
		if err := q.Find(&list).Error; err != nil {
			logger.Warn("租客导入匹配失败 match=%s: %v", matchBy, err)
			return
		}
		for i := range list {
			tenant := list[i]
			if seen[tenant.ID] {
				continue
			}
			seen[tenant.ID] = true
			out = append(out, tenantImportMatch{Tenant: tenant, RoomLabel: labelOf(tenant.RoomID), MatchBy: matchBy})
			if len(out) >= importPreviewMaxCandidates {
				return
			}
		}
	}

	activeFilter := !inactiveRow
	if name != "" && roomID != 0 {
		collect(func(q *gorm.DB) *gorm.DB {
			return q.Where("room_id = ? AND name = ? AND active = ?", roomID, name, activeFilter)
		}, "id ASC", "room_name")
	}
	if identity {
		if card := importIDCardKey(idCard); card != "" {
			collect(func(q *gorm.DB) *gorm.DB {
				return q.Where("id_card <> '' AND UPPER(REPLACE(REPLACE(id_card, ' ', ''), '-', '')) = ?", card)
			}, "active DESC, id ASC", "id_card")
		}
		if keys := importPhoneKeyVariants(phone); len(keys) > 0 {
			collect(func(q *gorm.DB) *gorm.DB {
				return q.Where("phone <> '' AND REPLACE(REPLACE(REPLACE(phone, ' ', ''), '-', ''), '+', '') IN ?", keys)
			}, "active DESC, id ASC", "phone")
		}
		if name != "" {
			collect(func(q *gorm.DB) *gorm.DB {
				return q.Where("name = ? AND active = ?", name, activeFilter)
			}, "id ASC", "name")
		}
	}
	return out
}

// tenantImportConflicts 行数据与候选档案之间的字段差异（界面显示的冲突列表）。
func tenantImportConflicts(row tenantImportRow, roomLabel string, match tenantImportMatch) []string {
	tenant := match.Tenant
	diff := make([]string, 0, 4)
	if name := strings.TrimSpace(row.Name); name != "" && tenant.Name != "" && name != tenant.Name {
		diff = append(diff, fmt.Sprintf("姓名不同：表中「%s」/ 系统「%s」", name, tenant.Name))
	}
	if phone := strings.TrimSpace(row.Phone); phone != "" && tenant.Phone != "" && importPhoneKey(phone) != importPhoneKey(tenant.Phone) {
		diff = append(diff, fmt.Sprintf("手机号不同：表中 %s / 系统 %s", phone, tenant.Phone))
	}
	if card := strings.TrimSpace(row.IDCard); card != "" && tenant.IDCard != "" && importIDCardKey(card) != importIDCardKey(tenant.IDCard) {
		diff = append(diff, fmt.Sprintf("身份证号不同：表中 %s / 系统 %s", card, maskIDCard(tenant.IDCard)))
	}
	if strings.TrimSpace(row.IDCard) != "" && tenant.IDCard == "" {
		diff = append(diff, "系统档案未填身份证，导入后会补上")
	}
	if strings.TrimSpace(row.IDCard) == "" && tenant.IDCard != "" {
		diff = append(diff, "系统档案已有身份证，本行未填不会清空")
	}
	if strings.TrimSpace(row.Phone) != "" && tenant.Phone == "" {
		diff = append(diff, "系统档案未填手机号，导入后会补上")
	}
	if roomLabel != "" && match.RoomLabel != "" && roomLabel != match.RoomLabel {
		diff = append(diff, fmt.Sprintf("所在房源不同：表中「%s」/ 系统「%s」，更新不会把租户挪房", roomLabel, match.RoomLabel))
	}
	if !tenant.Active {
		diff = append(diff, "系统档案已退租：更新只改资料，不会恢复在租")
	}
	return diff
}

// ---------------------------------------------------------------------------
// 账单行解析（整批导入与预览共用）
// ---------------------------------------------------------------------------

// billImportRow 是账单模板一行解析后的值：金额与「是否填写」分开保存，
// 空单元格=未提供（新单取默认价、老单保留原收款），显式 0 是有效输入。
type billImportRow struct {
	Values     [16]float64
	Provided   [16]bool
	RoomNo     string
	TenantName string
	Period     string
	WaterMode  string
	PayCycle   string
	Remark     string
}

// parseBillImportRow 校验并解析账单模板的一行，返回全部字段错误。
//
// 校验口径与 importRow 完全一致：先解析数字再走 validateBillRequestAmounts，
// 月份支持多格式归一；房号必填。预览用同一函数，保证「预览没问题=导入没问题」。
func parseBillImportRow(rec []string, thisMonth string) (billImportRow, []string) {
	get := func(i int) string {
		if i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	var row billImportRow
	errs := make([]string, 0, 4)
	for i := 3; i <= 15; i++ {
		v, set, msg := parseBillImportNumber(billColumns[i], get(i))
		if msg != "" {
			errs = append(errs, msg)
			continue
		}
		row.Values[i], row.Provided[i] = v, set
	}
	numberPtr := func(i int) *float64 {
		if !row.Provided[i] {
			return nil
		}
		v := row.Values[i]
		return &v
	}
	if err := validateBillRequestAmounts(&billRequest{
		Rent: numberPtr(3), WaterLast: numberPtr(4), WaterNow: numberPtr(5),
		ElecLast: numberPtr(6), ElecNow: numberPtr(7), GasLast: numberPtr(8), GasNow: numberPtr(9),
		WaterPrice: numberPtr(10), ElecPrice: numberPtr(11), GasPrice: numberPtr(12),
		SanitationFee: numberPtr(13), ManagementFee: numberPtr(14), PaidAmount: numberPtr(15),
	}); err != nil {
		errs = append(errs, err.Error())
	}
	row.RoomNo = get(0)
	if row.RoomNo == "" {
		errs = append(errs, "房号不能为空")
	}
	// 报错要保留用户填的原始串（含首尾空格），否则对不上表格里那一格（issue 回归用例）。
	rawPeriod := ""
	if len(rec) > 2 {
		rawPeriod = rec[2]
	}
	period, ok := normalizeImportPeriod(rawPeriod, thisMonth)
	if !ok {
		errs = append(errs, fmt.Sprintf("月份格式错误：%q；请填 YYYY-MM、YYYY/MM、YYYY-M、YYYY-MM-DD、YYYY/M/D 或 Excel 日期序列号，留空默认当前月", rawPeriod))
	}
	row.Period = period
	if v := get(17); v != "" && parseWaterMode(v) == "" {
		errs = append(errs, "水费模式应为 按吨 或 包月："+v)
	}
	if v := get(18); v != "" && parsePayCycle(v) == "" {
		errs = append(errs, "缴费周期应为 月付 或 季付 或 半年付 或 年付："+v)
	}
	row.TenantName = get(1)
	row.WaterMode = parseWaterMode(get(17))
	row.PayCycle = parsePayCycle(get(18))
	row.Remark = get(16)
	return row, errs
}

// previewBillRow 判定一行账单：房源+月份命中已有账单就是更新，否则新增。
func previewBillRow(db *gorm.DB, ledgerID uint, rec []string, thisMonth string) ImportPreviewRow {
	row := ImportPreviewRow{Locked: true}
	parsed, errs := parseBillImportRow(rec, thisMonth)
	if len(errs) > 0 {
		row.Errors = errs
		row.Suggested = "error"
		return row
	}
	var room Room
	roomFound := false
	rq := db.Where("room_no = ?", parsed.RoomNo)
	if ledgerColumnReady(db, "rooms") {
		rq = rq.Where("org_id = ?", ledgerID)
	}
	if err := rq.Order("id ASC").First(&room).Error; err == nil {
		roomFound = true
	}
	if !roomFound {
		row.Suggested = importActionCreate
		row.Reason = "房源不存在，导入时会自动建档并生成账单"
		row.Warnings = append(row.Warnings, fmt.Sprintf("本台账没有房源「%s」，导入将自动新建", parsed.RoomNo))
		return row
	}
	var bill Bill
	bq := db.Where("room_id = ? AND period = ?", room.ID, parsed.Period)
	if ledgerColumnReady(db, "bills") {
		bq = bq.Where("org_id = ?", ledgerID)
	}
	if err := bq.Order("id ASC").First(&bill).Error; err != nil {
		row.Suggested = importActionCreate
		row.Reason = fmt.Sprintf("房源「%s」%s 尚无账单，将新建", roomLocationLabel(room), parsed.Period)
		return row
	}
	if err := ensureBillWritableTx(db, &bill, "导入覆盖"); err != nil {
		row.Errors = append(row.Errors, err.Error())
		row.Suggested = "error"
		return row
	}
	row.Suggested = importActionUpdate
	row.Reason = fmt.Sprintf("房源「%s」%s 已有账单，导入会按非空覆盖更新", roomLocationLabel(room), parsed.Period)
	row.Target = &ImportPreviewTarget{
		Kind: "bill", ID: bill.ID, Label: fmt.Sprintf("%s %s", parsed.Period, bill.ReceiptNo),
		Sub:     fmt.Sprintf("应收 %.2f / 已收 %.2f", bill.TotalAmount, bill.PaidAmount),
		MatchBy: "period", Active: true,
	}
	if !parsed.Provided[15] && bill.PaidAmount > feeTolerance {
		row.Warnings = append(row.Warnings, "本行未填「已收金额」，更新时保留原已收金额不清零")
	}
	return row
}

// ---------------------------------------------------------------------------
// 房源 / 租客行预览
// ---------------------------------------------------------------------------

// previewRoomRow 判定一行房源：命中已有房源就是更新，否则新增。
//
// 匹配规则与 importRoomRow 一致（唯一键 小区+楼栋+单元+房号；楼栋/单元留空时
// 按 小区+房号 匹配，匹配到多间要求补填区分），预览里也照同样口径报错。
func previewRoomRow(db *gorm.DB, ledgerID uint, rec []string, seen map[string]int, lineNo int) ImportPreviewRow {
	row := ImportPreviewRow{Locked: true}
	get := func(i int) string {
		if i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	roomNo, community, building, unit := get(0), get(1), get(2), get(3)
	if roomNo == "" {
		row.Errors = append(row.Errors, "房号不能为空")
		row.Suggested = "error"
		return row
	}
	if v := get(16); v != "" && v != roomHouseTypeEstate && v != roomHouseTypeRural {
		row.Errors = append(row.Errors, "房源类型必须为 estate 或 rural")
	}
	numNames := [8]string{"默认租金", "默认卫生费", "默认管理费", "电费单价", "燃气单价", "水表底数", "电表底数", "燃气表底数"}
	for j, name := range numNames {
		if _, _, msg := parseRoomNumber(name, get(5+j)); msg != "" {
			row.Errors = append(row.Errors, msg)
		}
	}
	if v := get(14); len([]rune(v)) > 200 {
		row.Errors = append(row.Errors, "定位地址不能超过 200 字")
	}
	if area, setArea, msg := parseRoomNumber("面积(㎡)", get(15)); msg != "" {
		row.Errors = append(row.Errors, msg)
	} else if setArea && area > maxRoomAreaSize {
		row.Errors = append(row.Errors, "面积(㎡)不能超过 100000")
	}
	key := community + "\x00" + building + "\x00" + unit + "\x00" + roomNo
	if first, dup := seen[key]; dup {
		row.DupOf = first
		row.Errors = append(row.Errors, fmt.Sprintf("小区+房号与第 %d 行重复", first))
	} else {
		seen[key] = lineNo
	}
	if len(row.Errors) > 0 {
		row.Suggested = "error"
		return row
	}
	ident := db.Where("community = ? AND room_no = ?", community, roomNo)
	if ledgerColumnReady(db, "rooms") {
		ident = ident.Where("org_id = ?", ledgerID)
	}
	var matched []Room
	if building != "" || unit != "" {
		// 与老的整文件导入同口径：填了楼栋/单元就按精确键取一间（取不到即新增），
		// 预览不能比导入更严，否则这一行在预览里永远是错误、只能退回老接口。
		var one Room
		if err := ident.Where("building = ? AND unit = ?", building, unit).First(&one).Error; err == nil {
			matched = append(matched, one)
		}
	} else {
		ident.Limit(2).Find(&matched)
	}
	switch len(matched) {
	case 0:
		row.Suggested = importActionCreate
		row.Reason = "本台账没有该房源，将新建"
	case 1:
		room := matched[0]
		row.Suggested = importActionUpdate
		row.Reason = fmt.Sprintf("房源「%s」已存在，按非空覆盖、空值保留更新", roomLocationLabel(room))
		row.Target = &ImportPreviewTarget{
			Kind: "room", ID: room.ID, Label: roomLocationLabel(room),
			Sub: fmt.Sprintf("默认租金 %.2f", room.DefaultRent), MatchBy: "room", Active: true,
		}
	default:
		row.Suggested = "error"
		row.Errors = append(row.Errors, "小区+房号匹配到多间房源，请填写楼栋/单元区分")
	}
	return row
}

// previewTenantRow 判定一行租客：先校验，再按口径找同人档案。
//
// 手选规则：只要匹配到候选（含仅同名）就放开「新增 / 更新」切换，
// 由操作人确认是不是同一个人；系统只给建议与依据，绝不静默覆盖。
func previewTenantRow(db *gorm.DB, ledgerID uint, rec []string, seen map[string]int, lineNo int, inactiveRow bool) ImportPreviewRow {
	row := ImportPreviewRow{Inactive: inactiveRow}
	imported, errs := parseTenantImportRow(rec)
	if imported.Name == "" {
		errs = append(errs, "姓名不能为空")
	}
	if imported.RoomNo == "" {
		errs = append(errs, "房号不能为空（请先在房源管理建档）")
	}
	key := tenantImportSeenKey(imported, inactiveRow)
	if first, dup := seen[key]; dup {
		row.DupOf = first
		row.Warnings = append(row.Warnings, fmt.Sprintf("与第 %d 行同房源同姓名同入住日期，导入按非空覆盖合并", first))
	} else {
		seen[key] = lineNo
	}
	if len(errs) > 0 {
		row.Errors = errs
		row.Suggested = "error"
		return row
	}
	room, found := resolveImportRoom(db, ledgerID, imported.Community, imported.RoomNo)
	roomID := uint(0)
	roomLabel := ""
	switch {
	case found:
		roomID = room.ID
		roomLabel = roomLocationLabel(room)
	case tenantImportAutoCreateRoomEnabled(db):
		row.Warnings = append(row.Warnings, "本台账没有该房源，导入时会自动建档后再挂租户（可在系统管理→业务配置关闭）")
	default:
		row.Errors = append(row.Errors, "房源不存在："+strings.TrimSpace(imported.Community+" "+imported.RoomNo)+"（请先用房源导入建档；导出的「房源」列也可直接导回）")
		row.Suggested = "error"
		return row
	}
	identity := tenantImportIdentityMatchEnabled(db)
	matches := matchTenantImportRow(db, ledgerID, roomID, imported.Name, imported.Phone, imported.IDCard, inactiveRow, identity)
	for i := range matches {
		row.Candidates = append(row.Candidates, ImportPreviewTarget{
			Kind: "tenant", ID: matches[i].Tenant.ID, Label: matches[i].Tenant.Name,
			Sub:     strings.TrimSpace(matches[i].RoomLabel + " · " + matches[i].Tenant.Phone),
			MatchBy: matches[i].MatchBy, Active: matches[i].Tenant.Active,
			Conflicts: tenantImportConflicts(imported, roomLabel, matches[i]),
		})
	}
	chosen := tenantImportChosenIndex(matches, identity)
	if chosen >= 0 {
		target := row.Candidates[chosen]
		row.Suggested = importActionUpdate
		row.Target = &target
		row.Conflicts = target.Conflicts
		row.Reason = tenantImportMatchLabel(target.MatchBy) + "，命中：" + target.Label
		if len(row.Conflicts) > 0 {
			row.Reason += "；有 " + strconv.Itoa(len(row.Conflicts)) + " 项不一致，请确认是同一个人"
		}
		row.Locked = false
		return row
	}
	if inactiveRow {
		// 已退租但库里没有对应档案：与老版一致，跳过不新建（导出表本来带历史记录）。
		row.Suggested = importActionSkip
		row.Reason = "本行是已退租记录，系统里没有对应档案，默认跳过不新建"
		row.Locked = false
		return row
	}
	row.Suggested = importActionCreate
	if len(row.Candidates) > 0 {
		row.Reason = "默认新建；候选里有姓名或证件相近的档案，确认是同一人可改为更新"
	} else {
		row.Reason = "身份证、手机号、同房源同名都没命中，将新建租户档案"
	}
	row.Locked = false
	return row
}

// tenantImportSeenKey 文件内重复判定键（与整批导入同口径）。
func tenantImportSeenKey(row tenantImportRow, inactiveRow bool) string {
	return strings.Join([]string{row.Community, row.RoomNo, row.Name, row.MoveInDate, strconv.FormatBool(inactiveRow)}, "\x00")
}

// tenantImportChosenIndex 从候选里挑系统建议更新的那一条（返回 -1 表示建议新增）。
//
// 规则与 matchTenantImportRow 的排序配套：
//   - identity：身份证 → 手机号 → 同房源同名；「仅同名」永远只做候选，不自动更新；
//   - room_name（老口径）：只认同房源同名。
func tenantImportChosenIndex(matches []tenantImportMatch, identity bool) int {
	for i := range matches {
		if matches[i].MatchBy == "name" {
			continue // 仅同名不同房源：不自动建议更新，只在候选里提示
		}
		if !identity && matches[i].MatchBy != "room_name" {
			continue // 老口径：只认同房源同名
		}
		return i
	}
	return -1
}

// ---------------------------------------------------------------------------
// 上传解析与预览 handler
// ---------------------------------------------------------------------------

// readImportUpload 读取上传的表格并按表头重排成模板列序。
//
// 返回的 inactive 与 records 同下标（records[0] 是表头），标记导出表里
// 「状态」列为已退租的行——这类行只更新同名已退租档案，不会新建在租租户。
func readImportUpload(c *gin.Context, spec importKindSpec) (records [][]string, inactive []bool, err error) {
	fileHeader, err := c.FormFile("file")
	if err != nil {
		return nil, nil, errCSV("请选择要导入的 CSV / XLSX 文件")
	}
	if fileHeader.Size > maxImportBytes {
		return nil, nil, errCSV("导入文件不能超过 2MB")
	}
	lowerName := strings.ToLower(fileHeader.Filename)
	if !strings.HasSuffix(lowerName, ".csv") && !strings.HasSuffix(lowerName, ".xlsx") {
		return nil, nil, errCSV("只支持 .xlsx 或 .csv 文件；Excel 里请另存为「Excel 工作簿(.xlsx)」或「CSV UTF-8」后再导入")
	}
	f, err := fileHeader.Open()
	if err != nil {
		return nil, nil, errCSV("读取上传文件失败")
	}
	defer f.Close()
	records, err = readImportRecords(f)
	if err != nil {
		return nil, nil, err
	}
	if len(records) == 0 {
		return nil, nil, errCSV("文件是空的：第一行需要是表头（请下载模板后填写）")
	}
	headerRow := append([]string(nil), records[0]...)
	statusIdx := -1
	for i, h := range headerRow {
		n := normalizeHeaderCell(h)
		if n == "状态" || n == "租约状态" || n == "租户状态" || n == "在租状态" {
			statusIdx = i
			break
		}
	}
	// 状态列要在 mapImportRecords 之前取：它会按模板列序重排并截断行，
	// 追加在末尾的「状态」列映射后就不存在了，事后再取永远是空 → 退租标记全丢。
	statusValues := make([]string, len(records))
	if statusIdx >= 0 {
		for i := range records {
			if statusIdx < len(records[i]) {
				statusValues[i] = strings.TrimSpace(records[i][statusIdx])
			}
		}
	}
	records, err = mapImportRecords(records, spec.Template, spec.Required)
	if err != nil {
		if spec.Kind == importKindTenants {
			err = errTenantHeaderHint(err, headerRow)
		}
		return nil, nil, err
	}
	if len(records) > importPreviewMaxRows+1 {
		return nil, nil, errCSV(fmt.Sprintf("一次最多导入 %d 行，当前 %d 行；请在表格里拆分后分批导入", importPreviewMaxRows, len(records)-1))
	}
	if statusIdx >= 0 {
		inactive = make([]bool, len(statusValues))
		for i := 1; i < len(inactive); i++ {
			st := statusValues[i]
			inactive[i] = strings.Contains(st, "退") || strings.Contains(st, "停")
		}
	}
	return records, inactive, nil
}

// previewImportRecords 逐行判定（不落库）；seen 用于文件内重复判定。
func previewImportRecords(db *gorm.DB, kind string, ledgerID uint, records [][]string, inactive []bool) ([]ImportPreviewRow, []int, ImportPreviewSummary) {
	spec, err := importKindSpecOf(kind)
	if err != nil || len(records) < 2 {
		return nil, nil, ImportPreviewSummary{}
	}
	seen := map[string]int{}
	thisMonth := time.Now().Format("2006-01")
	rows := make([]ImportPreviewRow, 0, len(records)-1)
	lines := make([]int, 0, len(records)-1)
	summary := ImportPreviewSummary{}
	for i, rec := range records[1:] {
		if isBlankRow(rec) {
			continue
		}
		lineNo := i + 2
		rowInactive := i+1 < len(inactive) && inactive[i+1]
		var row ImportPreviewRow
		switch kind {
		case importKindRooms:
			row = previewRoomRow(db, ledgerID, rec, seen, lineNo)
		case importKindTenants:
			row = previewTenantRow(db, ledgerID, rec, seen, lineNo, rowInactive)
		default:
			row = previewBillRow(db, ledgerID, rec, thisMonth)
		}
		if row.Suggested == "" {
			row.Suggested = importActionCreate
		}
		row.Index = len(rows)
		row.Line = lineNo
		row.Values = recordToValues(spec.Template, rec)
		switch {
		case len(row.Errors) > 0:
			summary.Error++
		case row.Suggested == importActionUpdate:
			summary.Update++
		case row.Suggested == importActionSkip:
			summary.Skip++
		default:
			summary.Create++
		}
		summary.Total++
		rows = append(rows, row)
		lines = append(lines, lineNo)
	}
	return rows, lines, summary
}

// handleImportPreview 解析上传文件返回预览（只读，不写库，可反复调）。
func handleImportPreview(db *gorm.DB, kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		spec, err := importKindSpecOf(kind)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		ledgerID, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		records, inactive, err := readImportUpload(c, spec)
		if err != nil {
			var csvErr *csvError
			if errors.As(err, &csvErr) {
				response.ErrorBadRequest(c, err.Error())
			} else {
				logger.Error("导入预览解析失败 kind=%s ledger=%d: %v", kind, ledgerID, err)
				response.ErrorBadRequest(c, "文件解析失败，请检查格式；Excel/WPS 请另存为 CSV UTF-8 或 XLSX 后重试")
			}
			return
		}
		rows, lines, summary := previewImportRecords(db, kind, ledgerID, records, inactive)
		if len(rows) == 0 {
			response.ErrorBadRequest(c, "没有可导入的数据行：请检查表头下是否填了内容")
			return
		}
		batchRows := make([][]string, 0, len(rows))
		batchInactive := make([]bool, 0, len(rows))
		for idx := range rows {
			lineNo := lines[idx]
			if lineNo-1 < len(records) {
				batchRows = append(batchRows, append([]string(nil), records[lineNo-1]...))
			} else {
				batchRows = append(batchRows, valuesToRecord(spec.Template, rows[idx].Values))
			}
			// inactive 与 records 同下标（0 是表头），本行要取 lineNo-1；
			// 取 lineNo 会把下一行的退租标记安到本行上（2026-12-13 复查发现）。
			batchInactive = append(batchInactive, lineNo-1 < len(inactive) && inactive[lineNo-1])
		}
		batch := &importBatch{
			ID:        newImportBatchID(),
			Kind:      kind,
			UserID:    currentUserID(c),
			LedgerID:  ledgerID,
			Rows:      batchRows,
			Lines:     lines,
			Inactive:  batchInactive,
			Seen:      map[string]int{},
			Done:      map[int]importBatchDone{},
			ExpiresAt: time.Now().Add(importBatchTTL),
		}
		putImportBatch(batch)
		audit.Log(db, c, "rental.import.preview", "import", ledgerID,
			fmt.Sprintf("类型 %s 台账 %d：共 %d 行，新增 %d，更新 %d，跳过 %d，错误 %d",
				kind, ledgerID, summary.Total, summary.Create, summary.Update, summary.Skip, summary.Error))
		response.Success(c, ImportPreviewResult{
			Kind:           kind,
			LedgerID:       ledgerID,
			Batch:          batch.ID,
			Columns:        importPreviewColumnsOf(kind),
			Rows:           rows,
			Summary:        summary,
			MaxRows:        importPreviewMaxRows,
			MatchRule:      tenantImportRuleLabel(db),
			AutoCreateRoom: tenantImportAutoCreateRoomEnabled(db),
		})
	}
}

// tenantImportRuleLabel 当前租客导入的同人识别口径（界面提示用）。
func tenantImportRuleLabel(db *gorm.DB) string {
	if tenantImportIdentityMatchEnabled(db) {
		return "identity"
	}
	return "room_name"
}

// handleImportCheck 用户在预览里改了某一行后，重新判定这一行（只读）。
func handleImportCheck(db *gorm.DB, kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req ImportRowRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请求参数错误")
			return
		}
		spec, err := importKindSpecOf(kind)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		ledgerID, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		batch, ok := takeImportBatch(req.Batch, currentUserID(c), ledgerID, kind)
		if !ok {
			response.ErrorBadRequest(c, "导入预览已过期，请重新上传文件预览")
			return
		}
		stored := batch.recordAt(req.Index)
		if stored == nil {
			response.ErrorBadRequest(c, "行号超出预览范围，请重新上传文件预览")
			return
		}
		rec := valuesToRecord(spec.Template, normalizeImportValues(req.Values))
		lineNo := batch.lineAt(req.Index)
		seen := map[string]int{}
		var row ImportPreviewRow
		switch kind {
		case importKindRooms:
			row = previewRoomRow(db, ledgerID, rec, seen, lineNo)
		case importKindTenants:
			row = previewTenantRow(db, ledgerID, rec, seen, lineNo, batch.inactiveAt(req.Index))
		default:
			row = previewBillRow(db, ledgerID, rec, time.Now().Format("2006-01"))
		}
		if row.Suggested == "" {
			row.Suggested = importActionCreate
		}
		row.Index = req.Index
		row.Line = lineNo
		row.Values = recordToValues(spec.Template, rec)
		response.Success(c, row)
	}
}

// handleImportRow 逐条导入一行；每行独立事务，前面失败不影响后面。
func handleImportRow(db *gorm.DB, kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req ImportRowRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请求参数错误")
			return
		}
		spec, err := importKindSpecOf(kind)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		ledgerID, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		batch, ok := takeImportBatch(req.Batch, currentUserID(c), ledgerID, kind)
		if !ok {
			response.ErrorBadRequest(c, "导入预览已过期，请重新上传文件预览")
			return
		}
		if batch.recordAt(req.Index) == nil {
			response.ErrorBadRequest(c, "行号超出预览范围，请重新上传文件预览")
			return
		}
		action := strings.TrimSpace(strings.ToLower(req.Action))
		if action == "" {
			action = importActionAuto
		}
		lineNo := batch.lineAt(req.Index)
		switch action {
		case importActionSkip:
			markImportBatchDone(batch, req.Index, importStatusSkipped,
				importRowFingerprint(action, req.TenantID, normalizeImportValues(req.Values), spec.Template), 0, "已跳过该行")
			audit.Log(db, c, "rental.import.row", "import", ledgerID,
				fmt.Sprintf("类型 %s 台账 %d 第 %d 行：skipped 按选择跳过", kind, ledgerID, lineNo))
			response.Success(c, ImportRowResult{Index: req.Index, Line: lineNo, Status: importStatusSkipped, Reason: "已跳过该行"})
			return
		case importActionAuto, importActionCreate, importActionUpdate:
		default:
			response.ErrorBadRequest(c, "mode 只能是 auto / create / update / skip")
			return
		}
		// 房源与账单的唯一键（小区+房号、房号+月份）决定新增还是更新，不允许手动指定。
		if kind != importKindTenants && action != importActionAuto {
			response.ErrorBadRequest(c, "房源与账单导入的新增/更新由系统按唯一键判定，不能手动指定")
			return
		}
		values := normalizeImportValues(req.Values)
		rec := valuesToRecord(spec.Template, values)
		fingerprint := importRowFingerprint(action, req.TenantID, values, spec.Template)
		// 查重与落库必须在同一临界区：两个标签页同时点同一行时，
		// 先查后写会让同一份数据落两遍（2026-12-13 复查发现）。
		batch.mu.Lock()
		if prev, done := batch.Done[req.Index]; done {
			if prev.Fingerprint == fingerprint {
				batch.mu.Unlock()
				response.Success(c, ImportRowResult{Index: req.Index, Line: lineNo, Status: prev.Status, ID: prev.ID, Label: prev.Label, Reason: "该行已按同样内容导入过"})
				return
			}
			if prev.Status == importStatusImporting {
				batch.mu.Unlock()
				response.ErrorBadRequest(c, "该行正在导入中，请稍候")
				return
			}
		}
		batch.Done[req.Index] = importBatchDone{Fingerprint: fingerprint, Status: importStatusImporting}
		status, id, label, reason := commitImportRow(db, c, kind, rec, lineNo, batch.inactiveAt(req.Index), action, req.TenantID)
		if status == importStatusError {
			delete(batch.Done, req.Index)
			batch.mu.Unlock()
			response.ErrorBadRequest(c, reason)
			return
		}
		batch.Done[req.Index] = importBatchDone{Fingerprint: fingerprint, Status: status, ID: id, Label: label}
		batch.mu.Unlock()
		audit.Log(db, c, "rental.import.row", "import", ledgerID,
			fmt.Sprintf("类型 %s 台账 %d 第 %d 行：%s %s", kind, ledgerID, lineNo, status, label))
		response.Success(c, ImportRowResult{Index: req.Index, Line: lineNo, Status: status, ID: id, Label: label})
	}
}

// commitImportRow 落库一行；返回 (状态, 实体 ID, 标签, 错误原因)。
func commitImportRow(db *gorm.DB, c *gin.Context, kind string, rec []string, lineNo int, inactive bool, action string, targetID uint) (string, uint, string, string) {
	switch kind {
	case importKindRooms:
		var slots roomSlots
		for i := range slots {
			slots[i] = i
		}
		created, reason := importRoomRow(db, c, rec, slots, map[string]int{}, lineNo)
		if reason != "" {
			return importStatusError, 0, "", reason
		}
		if created {
			return importStatusCreated, 0, strings.TrimSpace(rec[0]), ""
		}
		return importStatusUpdated, 0, strings.TrimSpace(rec[0]), ""
	case importKindTenants:
		return commitTenantImportRow(db, c, rec, lineNo, inactive, action, targetID)
	default:
		_, defElec, defGas := defaultPrices(db)
		created, reason := importRow(db, c, rec, time.Now().Format("2006-01"), defElec, defGas)
		if reason != "" {
			return importStatusError, 0, "", reason
		}
		label := strings.TrimSpace(rec[0])
		if created {
			return importStatusCreated, 0, label, ""
		}
		return importStatusUpdated, 0, label, ""
	}
}

func markImportBatchDone(batch *importBatch, index int, status string, fingerprint string, id uint, label string) {
	batch.mu.Lock()
	if batch.Done == nil {
		batch.Done = map[int]importBatchDone{}
	}
	batch.Done[index] = importBatchDone{Fingerprint: fingerprint, Status: status, ID: id, Label: label}
	batch.mu.Unlock()
}

// ---------------------------------------------------------------------------
// 逐条导入的落库实现
// ---------------------------------------------------------------------------

// commitTenantImportRow 导入一行租客，按用户手选（或系统建议）决定新增还是更新。
//
//   - create：房源存在（或业务配置允许自动建档）即新建在租档案；
//   - update：tenantID>0 时更新指定档案，否则用当前口径匹配到的第一条；
//   - auto  ：与整批导入同口径——匹配到就更新，匹配不到就新建；
//     已退租行且库里没有对应档案时跳过，不污染在租列表。
//
// 匹配/新建都复用 parseTenantImportRow + applyTenantImportRow，
// 换房、状态与派生字段一律不动（更新只改资料）；整行走立即事务。
func commitTenantImportRow(db *gorm.DB, c *gin.Context, rec []string, lineNo int, inactive bool, action string, tenantID uint) (string, uint, string, string) {
	imported, errs := parseTenantImportRow(rec)
	if imported.Name == "" {
		errs = append(errs, "姓名不能为空")
	}
	if imported.RoomNo == "" {
		errs = append(errs, "房号不能为空（请先在房源管理建档）")
	}
	if len(errs) > 0 {
		return importStatusError, 0, "", errs[0]
	}
	writeLedger, okLedger := writeLedgerID(c)
	if !okLedger {
		return importStatusError, 0, "", "请指定要操作的台账（ledger_id）"
	}
	room, found := resolveImportRoom(db, writeLedger, imported.Community, imported.RoomNo)
	if !found {
		if !tenantImportAutoCreateRoomEnabled(db) {
			return importStatusError, 0, "", "房源不存在：" + strings.TrimSpace(imported.Community+" "+imported.RoomNo) + "（请先用房源导入建档；导出的「房源」列也可直接导回）"
		}
		// 自动建房源：只带小区+房号，租金与底数留空由房东后续补，
		// 与业务配置说明一致（适合先导租客、后补房源细节的台账）。
		room = Room{UserID: currentUserID(c), LedgerID: writeLedger, Community: imported.Community, RoomNo: imported.RoomNo, HouseType: roomHouseTypeEstate}
		if err := db.Create(&room).Error; err != nil {
			if isDuplicateKey(err) {
				return importStatusError, 0, "", "自动新建房源失败：该小区下房号已存在"
			}
			return importStatusError, 0, "", "自动新建房源失败"
		}
	}

	var target *Tenant
	if action == importActionUpdate || action == importActionAuto {
		// 只有用户手选「更新」才接受前端指定的档案 id；auto 必须让服务端按当前库
		// 重新判定，否则等于由客户端指定写入目标（2026-12-13 复查发现）。
		if tenantID > 0 && action == importActionUpdate {
			var tenant Tenant
			q := db.Where("id = ?", tenantID)
			if ledgerColumnReady(db, "tenants") {
				q = q.Where("org_id = ?", writeLedger)
			}
			if err := q.First(&tenant).Error; err != nil {
				return importStatusError, 0, "", "要更新的租户不存在或不属于当前台账，请改为新增"
			}
			target = &tenant
		} else {
			matches := matchTenantImportRow(db, writeLedger, room.ID, imported.Name, imported.Phone, imported.IDCard, inactive, tenantImportIdentityMatchEnabled(db))
			if idx := tenantImportChosenIndex(matches, tenantImportIdentityMatchEnabled(db)); idx >= 0 {
				tenant := matches[idx].Tenant
				target = &tenant
			} else if action == importActionUpdate {
				return importStatusError, 0, "", "没有匹配到可更新的租户档案，请改为新增"
			} else if inactive {
				return importStatusSkipped, 0, imported.Name, ""
			}
		}
	}

	status := importStatusCreated
	var tenant Tenant
	isNew := target == nil
	if isNew && inactive {
		// 导出表里标了「已退租」的行不能新建在租档案（老版整文件导入是直接跳过），
		// 用户手选「新增」也一样挡下，避免把退租名单拉回在租列表。
		return importStatusError, 0, "", "该行在表里是已退租状态，不能新建在租档案；请改选跳过或更新"
	}
	if isNew {
		tenant = newTenantFromImport(c, room, imported.Name)
	} else {
		status = importStatusUpdated
		tenant = *target
	}
	applyTenantImportRow(&tenant, imported, isNew, db)
	err := withImmediateTx(db, func(tx *gorm.DB) error {
		if err := validateTenantBillingOverrideConflicts(tx, &room, tenant); err != nil {
			return err
		}
		if isNew {
			return tx.Create(&tenant).Error
		}
		return tx.Save(&tenant).Error
	})
	if err != nil {
		if isTenantBillingConflict(err) || isTenantFeeBusinessError(err) {
			return importStatusError, 0, "", err.Error()
		}
		logger.Warn("逐条导入租客失败 ledger=%d line=%d: %v", writeLedger, lineNo, err)
		if isNew {
			return importStatusError, 0, "", "创建租户失败"
		}
		return importStatusError, 0, "", "更新租户失败"
	}
	return status, tenant.ID, tenant.Name, ""
}

// setupImportPreviewRoutes 挂三类导入的预览 / 复核 / 逐条导入路由。
//
// 权限与整文件导入同档（ModuleXxx + PermFull）：预览会把台账里已有的
// 姓名、手机号、身份证（脱敏）带出来做同人比对，档位不能低于导入本身。
func setupImportPreviewRoutes(api *gin.RouterGroup, db *gorm.DB) {
	api.POST("/rental/import/preview", requireLedgerModule(db, ModuleBills, PermFull), handleImportPreview(db, importKindBills))
	api.POST("/rental/import/check", requireLedgerModule(db, ModuleBills, PermFull), handleImportCheck(db, importKindBills))
	api.POST("/rental/import/row", requireLedgerModule(db, ModuleBills, PermFull), handleImportRow(db, importKindBills))
	api.POST("/rental/rooms/import/preview", requireLedgerModule(db, ModuleRooms, PermFull), handleImportPreview(db, importKindRooms))
	api.POST("/rental/rooms/import/check", requireLedgerModule(db, ModuleRooms, PermFull), handleImportCheck(db, importKindRooms))
	api.POST("/rental/rooms/import/row", requireLedgerModule(db, ModuleRooms, PermFull), handleImportRow(db, importKindRooms))
	api.POST("/rental/tenants/import/preview", requireLedgerModule(db, ModuleTenants, PermFull), handleImportPreview(db, importKindTenants))
	api.POST("/rental/tenants/import/check", requireLedgerModule(db, ModuleTenants, PermFull), handleImportCheck(db, importKindTenants))
	api.POST("/rental/tenants/import/row", requireLedgerModule(db, ModuleTenants, PermFull), handleImportRow(db, importKindTenants))
}
