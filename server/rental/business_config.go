package rental

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"smallgo/server/audit"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	businessConfigTypeText        = "text"
	businessConfigTypeSwitch      = "switch"
	businessConfigTypeRadio       = "radio"
	businessConfigTypeMultiselect = "multiselect"
	businessConfigTypeJSON        = "json"
	businessConfigTypeNumber      = "number"

	businessConfigJSONModeFixed   = "fixed"
	businessConfigJSONModeDynamic = "dynamic"
	businessConfigJSONModeHybrid  = "hybrid"

	businessConfigTextMaxBytes = 64 << 10
	businessConfigJSONMaxBytes = 256 << 10
	businessConfigKeyMaxLen    = 64
)

const (
	meterDisplayBusinessConfigKey = "meter_display"

	// 首期账单口径（2026-12-11 用户需求）：业务配置控制押金是否单独计入入住首期账单。
	// combined（默认）= 保持现状，租金+押金+水电等合并一张；
	// move_in = 首期只收租金+押金，水电与固定费从下一期正常收。
	firstBillModeBusinessConfigKey = "first_bill_mode"
	// 抄表记录「到期优先」排序开关（2026-12-11 用户定调用业务配置控制）。
	// 关闭（默认）= 现行为（账期倒序）；开启后按租约到期日升序、未填到期日的排最后。
	meterDueFirstBusinessConfigKey = "meter_due_first"
	// 账单列表「到期优先」（2026-12-11 issue #16 作者确认场景：按租约到期催缴）。
	// 关闭（默认）= 原行为（账期倒序）；开启后按租约到期日从近到远，未填到期日排最后。
	billDueFirstBusinessConfigKey = "bill_due_first"
	firstBillModeCombined         = "combined"
	firstBillModeMoveIn           = "move_in"
	meterKindWater                = "water"
	meterKindElectric             = "electric"
	meterKindGas                  = "gas"

	defaultMeterDisplayBusinessConfigName        = "抄表账单/抄表记录：读数与金额格式"
	defaultMeterDisplayBusinessConfigDescription = "影响抄表账单/抄表记录菜单、录入、列表、导出及打印/PDF 中的读数与金额显示格式"

	businessConfigUpdateAuditAction = "rental.business_config.update"

	defaultFirstBillModeConfigName        = "首期账单：押金是否单独计入入住账单"
	defaultFirstBillModeConfigDescription = "默认合并开一张（租金+押金+水电等一起）。改为「首期只收租金+押金」后，新租户首期账单只计租金与押金，水电与卫生/管理费从下一期正常收；历史账单与已出单据不变。"
	defaultFirstBillModeConfigOptions     = `{"options":[{"label":"合并开一张（保持现状：租金+押金+水电等一起）","value":"combined"},{"label":"首期只收租金+押金（入住账单，水电从下期收）","value":"move_in"}]}`
	defaultMeterDueFirstConfigName        = "抄表记录：按租约到期优先排序"
	defaultMeterDueFirstConfigDescription = "关闭时保持现状（账期从新到旧）。开启后抄表记录先按租约到期日从近到远排，未填到期日的排在最后，便于先抄要到期/要出账的房间。"
	defaultBillDueFirstConfigName         = "账单列表：按租约到期优先（催缴视图）"
	defaultBillDueFirstConfigDescription  = "关闭时保持现状（账期从新到旧）。开启后账单先按租约到期日从近到远排，并显示「到期时间」列，便于按到期顺序催缴；未填到期日的排在最后。"

	// 图片上传压缩（2026-12-26 粉丝反馈）：合同、押金单、租户附件、房源/抄表/物品照片、
	// 收款凭证等图片上传前在前端统一压缩；开关与压缩程度由管理员在系统配置里调节。
	// 关闭后按原图上传；默认开启、标准档（长边 1600px、JPEG 质量 82%），兼顾清晰度与体积。
	imageUploadBusinessConfigKey        = "image_upload"
	defaultImageUploadConfigName        = "图片上传：自动压缩与清晰度"
	defaultImageUploadConfigDescription = "合同、押金单、租户附件、房源/抄表/物品照片、收款凭证等图片上传前自动压缩；关闭后按原图上传。压缩档位为长边像素 / JPEG 质量：清晰优先 1920px/88%、标准（推荐）1600px/82%、省空间 1280px/72%。"
	defaultImageUploadConfigOptions     = `{"mode":"fixed","fields":[{"key":"enabled","label":"自动压缩图片","type":"switch","default":true},{"key":"level","label":"压缩程度（默认标准）","type":"radio","options":[{"label":"清晰优先 1920/88%","value":"high"},{"label":"标准 1600/82%","value":"standard"},{"label":"省空间 1280/72%","value":"compact"}],"default":"standard"}]}`
	defaultImageUploadConfigValue       = `{"enabled":true,"level":"standard"}`
)

var (
	businessConfigKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

	defaultMeterDisplayBusinessConfigOptions = `{"mode":"fixed","fields":[{"key":"show_unit","label":"读数后显示单位","type":"switch","default":true},{"key":"water_decimals","label":"水表读数小数位","type":"radio","options":[{"label":"0","value":"0"},{"label":"1","value":"1"},{"label":"2","value":"2"}],"default":2},{"key":"electric_decimals","label":"电表读数小数位","type":"radio","options":[{"label":"0","value":"0"},{"label":"1","value":"1"},{"label":"2","value":"2"}],"default":2},{"key":"gas_decimals","label":"燃气表读数小数位","type":"radio","options":[{"label":"0","value":"0"},{"label":"1","value":"1"},{"label":"2","value":"2"}],"default":2},{"key":"amount_decimals","label":"金额小数位","type":"radio","options":[{"label":"0","value":"0"},{"label":"1","value":"1"},{"label":"2","value":"2"}],"default":2}]}`
	defaultMeterDisplayBusinessConfigValue   = `{"show_unit":true,"water_decimals":2,"electric_decimals":2,"gas_decimals":2,"amount_decimals":2}`
)

// BusinessConfig 是可由管理员维护、业务页面按 key 读取的通用配置。
// Value/Options 始终保存原始文本；只有 HTTP 响应层才按 Type 解析成 JSON 类型。
type BusinessConfig struct {
	ID          uint      `gorm:"primarykey" json:"id"`
	Name        string    `gorm:"not null;size:100" json:"name"`
	Key         string    `gorm:"not null;size:64;uniqueIndex:idx_rental_business_configs_key" json:"key"`
	Type        string    `gorm:"not null;size:16" json:"type"`
	Value       string    `gorm:"type:text;not null" json:"value_raw"`
	Options     string    `gorm:"type:text;not null" json:"options_raw"`
	Description string    `gorm:"type:text" json:"description"`
	Enabled     bool      `gorm:"not null;index" json:"enabled"`
	Sort        int       `gorm:"not null;index" json:"sort"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (BusinessConfig) TableName() string { return "rental_business_configs" }

type businessConfigOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type businessConfigChoiceOptions struct {
	Options []businessConfigOption `json:"options"`
}

type businessConfigField struct {
	Key      string                 `json:"key"`
	Label    string                 `json:"label"`
	Type     string                 `json:"type"`
	Options  []businessConfigOption `json:"options,omitempty"`
	Default  json.RawMessage        `json:"default"`
	Readonly bool                   `json:"readonly,omitempty"`
}

type businessConfigJSONOptions struct {
	Mode   string                `json:"mode"`
	Fields []businessConfigField `json:"fields"`
}

type businessConfigPublicView struct {
	Key   string      `json:"key"`
	Value interface{} `json:"value"`
}

type businessConfigView struct {
	ID          uint        `json:"id"`
	Name        string      `json:"name"`
	Key         string      `json:"key"`
	Type        string      `json:"type"`
	Value       interface{} `json:"value"`
	Options     interface{} `json:"options"`
	ValueRaw    string      `json:"value_raw"`
	OptionsRaw  string      `json:"options_raw"`
	Description string      `json:"description"`
	Enabled     bool        `json:"enabled"`
	Sort        int         `json:"sort"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

func setupBusinessConfigRoutes(api *gin.RouterGroup, db *gorm.DB) {
	api.GET("/rental/business-configs", requireAnyView(db), handleGetPublicBusinessConfigs(db))
}

// setupBusinessConfigAdminRoutes 的调用方必须先挂 RequireAdmin 与 configs 权限中间件。
func setupBusinessConfigAdminRoutes(admin *gin.RouterGroup, db *gorm.DB) {
	admin.GET("/admin/rental/business-configs", handleListAdminBusinessConfigs(db))
	admin.PUT("/admin/rental/business-configs/:id", handleUpdateBusinessConfig(db))
}

// seedBusinessConfigs 补齐默认配置，幂等迁移旧版读数 schema，并升级金额小数位
// 选项、配置名称与说明；迁移只调整结构，保留用户已经设置的数值。
func seedBusinessConfigs(db *gorm.DB) error {
	var current BusinessConfig
	err := db.Where("`key` = ?", meterDisplayBusinessConfigKey).First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if createErr := db.Create(&BusinessConfig{
			Name:        defaultMeterDisplayBusinessConfigName,
			Key:         meterDisplayBusinessConfigKey,
			Type:        businessConfigTypeJSON,
			Value:       defaultMeterDisplayBusinessConfigValue,
			Options:     defaultMeterDisplayBusinessConfigOptions,
			Description: defaultMeterDisplayBusinessConfigDescription,
			Enabled:     true,
			Sort:        0,
		}).Error; createErr != nil {
			return createErr
		}
		err = nil
	}
	if err != nil {
		return err
	}
	if err := migrateMeterDisplayBusinessConfig(db, &current); err != nil {
		return err
	}
	if err := seedFirstBillModeConfig(db); err != nil {
		return err
	}
	if err := seedMeterDueFirstConfig(db); err != nil {
		return err
	}
	if err := seedBillDueFirstConfig(db); err != nil {
		return err
	}
	if err := seedImageUploadConfig(db); err != nil {
		return err
	}
	// 租客导入的同人识别与自动建档口径（2026-12-13 用户要求）。
	if err := seedTenantImportConfigs(db); err != nil {
		return err
	}
	return seedPaymentStatConfig(db)
}

// seedImageUploadConfig 幂等补种「图片上传自动压缩」配置（开关 + 压缩档位）。
func seedImageUploadConfig(db *gorm.DB) error {
	var current BusinessConfig
	err := db.Where("`key` = ?", imageUploadBusinessConfigKey).First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(&BusinessConfig{
			Name:        defaultImageUploadConfigName,
			Key:         imageUploadBusinessConfigKey,
			Type:        businessConfigTypeJSON,
			Value:       defaultImageUploadConfigValue,
			Options:     defaultImageUploadConfigOptions,
			Description: defaultImageUploadConfigDescription,
			Enabled:     true,
			Sort:        25,
		}).Error
	}
	return err
}

// seedBillDueFirstConfig 幂等补种「账单按租约到期优先」开关。
func seedBillDueFirstConfig(db *gorm.DB) error {
	var current BusinessConfig
	err := db.Where("`key` = ?", billDueFirstBusinessConfigKey).First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(&BusinessConfig{
			Name:        defaultBillDueFirstConfigName,
			Key:         billDueFirstBusinessConfigKey,
			Type:        businessConfigTypeSwitch,
			Value:       "false",
			Description: defaultBillDueFirstConfigDescription,
			Enabled:     true,
			Sort:        21,
		}).Error
	}
	return err
}

// billDueFirstEnabled 是否启用账单列表「到期优先」。
func billDueFirstEnabled(db *gorm.DB) bool {
	raw, ok := businessConfigRawValue(db, billDueFirstBusinessConfigKey)
	return ok && strings.TrimSpace(raw) == "true"
}

// seedMeterDueFirstConfig 幂等补种「抄表记录到期优先」开关。
func seedMeterDueFirstConfig(db *gorm.DB) error {
	var current BusinessConfig
	err := db.Where("`key` = ?", meterDueFirstBusinessConfigKey).First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(&BusinessConfig{
			Name:        defaultMeterDueFirstConfigName,
			Key:         meterDueFirstBusinessConfigKey,
			Type:        businessConfigTypeSwitch,
			Value:       "false",
			Description: defaultMeterDueFirstConfigDescription,
			Enabled:     true,
			Sort:        20,
		}).Error
	}
	return err
}

// meterDueFirstEnabled 是否启用抄表记录到期优先排序。
func meterDueFirstEnabled(db *gorm.DB) bool {
	raw, ok := businessConfigRawValue(db, meterDueFirstBusinessConfigKey)
	return ok && strings.TrimSpace(raw) == "true"
}

// seedFirstBillModeConfig 幂等补种「首期账单口径」配置。
func seedFirstBillModeConfig(db *gorm.DB) error {
	var current BusinessConfig
	err := db.Where("`key` = ?", firstBillModeBusinessConfigKey).First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(&BusinessConfig{
			Name:        defaultFirstBillModeConfigName,
			Key:         firstBillModeBusinessConfigKey,
			Type:        businessConfigTypeRadio,
			Value:       firstBillModeCombined,
			Options:     defaultFirstBillModeConfigOptions,
			Description: defaultFirstBillModeConfigDescription,
			Enabled:     true,
			Sort:        10,
		}).Error
	}
	return err
}

// businessConfigRawValue 读取一条启用中的业务配置原始值。
func businessConfigRawValue(db *gorm.DB, key string) (string, bool) {
	if db == nil {
		return "", false
	}
	var row BusinessConfig
	if err := db.Where("`key` = ? AND enabled = ?", key, true).First(&row).Error; err != nil {
		return "", false
	}
	return row.Value, true
}

// moveInFirstBillSeparate 首期账单是否改为「只收租金+押金」。
func moveInFirstBillSeparate(db *gorm.DB) bool {
	raw, ok := businessConfigRawValue(db, firstBillModeBusinessConfigKey)
	return ok && strings.TrimSpace(raw) == firstBillModeMoveIn
}

// isMoveInFirstBillPeriod 该账期是否是某位在租租户的入住首期。
func isMoveInFirstBillPeriod(db *gorm.DB, room *Room, period string) bool {
	var tenants []Tenant
	q := db.Where("room_id = ? AND active = ?", room.ID, true)
	if ledgerColumnReady(db, "tenants") {
		q = q.Where("org_id = ?", room.LedgerID)
	}
	if err := q.Find(&tenants).Error; err != nil {
		return false
	}
	for i := range tenants {
		if firstBillPeriod(tenants[i].MoveInDate) == period {
			return true
		}
	}
	return false
}

func migrateMeterDisplayBusinessConfig(db *gorm.DB, current *BusinessConfig) error {
	if current.Type != businessConfigTypeJSON {
		return nil
	}
	var options businessConfigJSONOptions
	if err := decodeBusinessConfigJSON([]byte(current.Options), &options); err != nil {
		return fmt.Errorf("解析 meter_display options 失败: %w", err)
	}
	fieldKeys := make(map[string]bool, len(options.Fields))
	for _, field := range options.Fields {
		fieldKeys[field.Key] = true
	}
	hasSplitDecimals := fieldKeys["water_decimals"] && fieldKeys["electric_decimals"] && fieldKeys["gas_decimals"]
	hasLegacyDecimals := fieldKeys["reading_decimals"]
	if !hasSplitDecimals && !hasLegacyDecimals {
		return nil
	}

	updates := make(map[string]interface{})
	valueInput := current.Value
	if hasLegacyDecimals {
		var oldValue map[string]interface{}
		if err := decodeBusinessConfigJSON([]byte(current.Value), &oldValue); err != nil || oldValue == nil {
			return errors.New("解析 meter_display value 失败")
		}
		readingDecimals, ok := oldValue["reading_decimals"]
		if !ok {
			return fmt.Errorf("meter_display 缺少 reading_decimals")
		}
		showUnit, ok := oldValue["show_unit"]
		if !ok {
			showUnit = true
		}
		amountDecimals, ok := oldValue["amount_decimals"]
		if !ok {
			amountDecimals = json.Number("2")
		}
		rawValue, err := marshalBusinessConfigJSON(map[string]interface{}{
			"show_unit":         showUnit,
			"water_decimals":    readingDecimals,
			"electric_decimals": readingDecimals,
			"gas_decimals":      readingDecimals,
			"amount_decimals":   amountDecimals,
		})
		if err != nil {
			return fmt.Errorf("序列化 meter_display value 失败: %w", err)
		}
		valueInput = rawValue
	}
	valueRaw, optionsRaw, err := normalizeBusinessConfigInput(
		current.Key, current.Type, []byte(defaultMeterDisplayBusinessConfigOptions), []byte(valueInput),
	)
	if err != nil {
		return fmt.Errorf("迁移 meter_display 配置失败: %w", err)
	}
	if valueRaw != current.Value {
		updates["value"] = valueRaw
	}
	if !businessConfigJSONTextEqual(current.Options, optionsRaw) {
		updates["options"] = optionsRaw
	}
	if current.Name != defaultMeterDisplayBusinessConfigName {
		updates["name"] = defaultMeterDisplayBusinessConfigName
	}
	if current.Description != defaultMeterDisplayBusinessConfigDescription {
		updates["description"] = defaultMeterDisplayBusinessConfigDescription
	}
	if len(updates) == 0 {
		return nil
	}
	return db.Model(&BusinessConfig{}).Where("id = ?", current.ID).Updates(updates).Error
}

type meterDisplayFormatter struct {
	showUnit         bool
	waterDecimals    int
	electricDecimals int
	gasDecimals      int
	amountDecimals   int
}

func loadMeterDisplayFormatter(db *gorm.DB) meterDisplayFormatter {
	formatter := meterDisplayFormatter{
		showUnit: true, waterDecimals: 2, electricDecimals: 2, gasDecimals: 2, amountDecimals: 2,
	}
	var current BusinessConfig
	if err := db.Where("`key` = ?", meterDisplayBusinessConfigKey).First(&current).Error; err != nil || !current.Enabled {
		return formatter
	}
	value, err := parseStoredBusinessConfigValue(current.Type, current.Value)
	if err != nil {
		return formatter
	}
	object, ok := value.(map[string]interface{})
	if !ok {
		return formatter
	}
	if showUnit, ok := object["show_unit"].(bool); ok {
		formatter.showUnit = showUnit
	}
	formatter.waterDecimals = businessConfigDecimal(object["water_decimals"], 2)
	formatter.electricDecimals = businessConfigDecimal(object["electric_decimals"], 2)
	formatter.gasDecimals = businessConfigDecimal(object["gas_decimals"], 2)
	formatter.amountDecimals = businessConfigDecimal(object["amount_decimals"], 2)
	return formatter
}

func businessConfigDecimal(value interface{}, fallback int) int {
	var number float64
	switch v := value.(type) {
	case json.Number:
		parsed, err := v.Float64()
		if err != nil {
			return fallback
		}
		number = parsed
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return fallback
		}
		number = parsed
	case float64:
		number = v
	case int:
		number = float64(v)
	default:
		return fallback
	}
	if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 2 || math.Trunc(number) != number {
		return fallback
	}
	return int(number)
}

func (f meterDisplayFormatter) amount(value float64) string {
	return strconv.FormatFloat(value, 'f', f.amountDecimals, 64)
}

func (f meterDisplayFormatter) reading(meter string, value float64) string {
	decimals := f.waterDecimals
	switch meter {
	case meterKindElectric:
		decimals = f.electricDecimals
	case meterKindGas:
		decimals = f.gasDecimals
	}
	return strconv.FormatFloat(value, 'f', decimals, 64)
}

// exportAmount/exportReading 用于 CSV/XLSX：显示精度优先，但若按显示精度舍入后
// 无法解析回原值，则退回完整精度，避免导出回导丢数据。
func (f meterDisplayFormatter) exportAmount(value float64) string {
	return businessConfigExportNumber(value, f.amount(value))
}

func (f meterDisplayFormatter) exportReading(meter string, value float64) string {
	return businessConfigExportNumber(value, f.reading(meter, value))
}

func businessConfigExportNumber(value float64, displayed string) string {
	if parsed, err := strconv.ParseFloat(displayed, 64); err == nil && parsed == value {
		return displayed
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// formatConfiguredAmount/formatConfiguredReading 供单值格式化使用；批量导出应
// 先 loadMeterDisplayFormatter 一次，避免每个单元格重复查询配置。
func formatConfiguredAmount(db *gorm.DB, value float64) string {
	return loadMeterDisplayFormatter(db).amount(value)
}

func formatConfiguredReading(db *gorm.DB, meter string, value float64) string {
	return loadMeterDisplayFormatter(db).reading(meter, value)
}

func handleGetPublicBusinessConfigs(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		rows, err := listBusinessConfigs(db, true)
		if err != nil {
			response.ErrorInternal(c, "读取业务配置失败")
			return
		}
		out := make([]businessConfigPublicView, 0, len(rows))
		for i := range rows {
			value, err := parseStoredBusinessConfigValue(rows[i].Type, rows[i].Value)
			if err != nil {
				response.ErrorInternal(c, "业务配置数据无效："+rows[i].Key)
				return
			}
			out = append(out, businessConfigPublicView{Key: rows[i].Key, Value: value})
		}
		response.Success(c, out)
	}
}

func handleListAdminBusinessConfigs(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		rows, err := listBusinessConfigs(db, false)
		if err != nil {
			response.ErrorInternal(c, "读取业务配置失败")
			return
		}
		out := make([]businessConfigView, 0, len(rows))
		for i := range rows {
			view, err := businessConfigViewFromModel(&rows[i])
			if err != nil {
				response.ErrorInternal(c, "业务配置数据无效："+rows[i].Key)
				return
			}
			out = append(out, view)
		}
		response.Success(c, out)
	}
}

func handleUpdateBusinessConfig(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := businessConfigIDFromContext(c)
		if !ok {
			return
		}
		var current BusinessConfig
		if err := db.First(&current, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "业务配置不存在")
			} else {
				response.ErrorInternal(c, "读取业务配置失败")
			}
			return
		}
		var body map[string]json.RawMessage
		if err := c.ShouldBindJSON(&body); err != nil {
			response.ErrorBadRequest(c, "请求参数无效")
			return
		}
		rawValue, exists := body["value"]
		if !exists || len(body) != 1 {
			response.ErrorBadRequest(c, "仅允许更新 value 字段")
			return
		}
		valueRaw, _, err := normalizeBusinessConfigInput(current.Key, current.Type, []byte(current.Options), rawValue)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		var after BusinessConfig
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&BusinessConfig{}).Where("id = ?", id).Update("value", valueRaw).Error; err != nil {
				return err
			}
			if err := tx.First(&after, id).Error; err != nil {
				return err
			}
			return writeBusinessConfigAudit(tx, c, businessConfigUpdateAuditAction, id, &current, &after)
		})
		if err != nil {
			response.ErrorInternal(c, "更新业务配置失败")
			return
		}
		view, err := businessConfigViewFromModel(&after)
		if err != nil {
			response.ErrorInternal(c, "业务配置数据无效")
			return
		}
		response.Success(c, view)
	}
}

func listBusinessConfigs(db *gorm.DB, enabledOnly bool) ([]BusinessConfig, error) {
	q := db.Model(&BusinessConfig{})
	if enabledOnly {
		q = q.Where("enabled = ?", true)
	}
	var rows []BusinessConfig
	err := q.Order("sort ASC, created_at ASC, id ASC").Find(&rows).Error
	return rows, err
}

func businessConfigViewFromModel(row *BusinessConfig) (businessConfigView, error) {
	value, err := parseStoredBusinessConfigValue(row.Type, row.Value)
	if err != nil {
		return businessConfigView{}, err
	}
	var options interface{}
	if strings.TrimSpace(row.Options) != "" {
		if err := decodeBusinessConfigJSON([]byte(row.Options), &options); err != nil {
			return businessConfigView{}, fmt.Errorf("options 不是有效 JSON: %w", err)
		}
	}
	return businessConfigView{
		ID: row.ID, Name: row.Name, Key: row.Key, Type: row.Type,
		Value: value, Options: options, ValueRaw: row.Value, OptionsRaw: row.Options,
		Description: row.Description, Enabled: row.Enabled, Sort: row.Sort,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}

func parseStoredBusinessConfigValue(typ, raw string) (interface{}, error) {
	switch typ {
	case businessConfigTypeText, businessConfigTypeRadio:
		return raw, nil
	case businessConfigTypeSwitch:
		switch raw {
		case "true":
			return true, nil
		case "false":
			return false, nil
		default:
			return nil, fmt.Errorf("switch 值无效")
		}
	case businessConfigTypeMultiselect:
		var value interface{}
		if err := decodeBusinessConfigJSON([]byte(raw), &value); err != nil {
			return nil, err
		}
		if _, ok := value.([]interface{}); !ok {
			return nil, fmt.Errorf("multiselect 值必须是数组")
		}
		return value, nil
	case businessConfigTypeJSON:
		var value interface{}
		if err := decodeBusinessConfigJSON([]byte(raw), &value); err != nil {
			return nil, err
		}
		if _, ok := value.(map[string]interface{}); !ok {
			return nil, fmt.Errorf("json 值必须是对象")
		}
		return value, nil
	default:
		return nil, fmt.Errorf("未知业务配置类型 %q", typ)
	}
}

func normalizeBusinessConfigInput(key, typ string, optionsRaw, valueRaw json.RawMessage) (string, string, error) {
	key = strings.TrimSpace(key)
	if err := validateBusinessConfigKey(key); err != nil {
		return "", "", err
	}
	typ = strings.TrimSpace(typ)
	optionsInput := businessConfigOptionsInput(optionsRaw)
	if len(optionsInput) > businessConfigJSONMaxBytes {
		return "", "", fmt.Errorf("options 大小不能超过 %d 字节", businessConfigJSONMaxBytes)
	}
	if len(valueRaw) == 0 {
		return "", "", fmt.Errorf("value 不能为空")
	}

	options := ""
	if len(optionsInput) > 0 {
		canonical, err := compactBusinessConfigJSON(optionsInput)
		if err != nil {
			return "", "", fmt.Errorf("options 不是有效 JSON: %w", err)
		}
		options = canonical
	}

	switch typ {
	case businessConfigTypeText:
		var value string
		if err := json.Unmarshal(valueRaw, &value); err != nil {
			return "", "", fmt.Errorf("text 值必须是字符串")
		}
		if len(value) > businessConfigTextMaxBytes {
			return "", "", fmt.Errorf("文本值大小不能超过 %d 字节", businessConfigTextMaxBytes)
		}
		return value, options, nil
	case businessConfigTypeSwitch:
		var value bool
		if err := json.Unmarshal(valueRaw, &value); err != nil {
			return "", "", fmt.Errorf("switch 值必须是布尔值")
		}
		return strconv.FormatBool(value), options, nil
	case businessConfigTypeRadio:
		choices, err := parseBusinessConfigChoices(optionsInput)
		if err != nil {
			return "", "", err
		}
		var value string
		if err := json.Unmarshal(valueRaw, &value); err != nil {
			return "", "", fmt.Errorf("radio 值必须是字符串")
		}
		if !businessConfigChoiceContains(choices, value) {
			return "", "", fmt.Errorf("radio 值不在 options 中")
		}
		return value, options, nil
	case businessConfigTypeMultiselect:
		choices, err := parseBusinessConfigChoices(optionsInput)
		if err != nil {
			return "", "", err
		}
		var value []interface{}
		if err := decodeBusinessConfigJSON(valueRaw, &value); err != nil || value == nil {
			return "", "", fmt.Errorf("multiselect 值必须是数组")
		}
		for _, item := range value {
			text, ok := item.(string)
			if !ok || !businessConfigChoiceContains(choices, text) {
				return "", "", fmt.Errorf("multiselect 包含不在 options 中的值")
			}
		}
		canonical, err := marshalBusinessConfigJSON(value)
		if err != nil {
			return "", "", err
		}
		if len(canonical) > businessConfigJSONMaxBytes {
			return "", "", fmt.Errorf("JSON 值大小不能超过 %d 字节", businessConfigJSONMaxBytes)
		}
		return canonical, options, nil
	case businessConfigTypeJSON:
		if len(valueRaw) > businessConfigJSONMaxBytes {
			return "", "", fmt.Errorf("JSON 值大小不能超过 %d 字节", businessConfigJSONMaxBytes)
		}
		opts, err := parseBusinessConfigJSONOptions(optionsInput)
		if err != nil {
			return "", "", err
		}
		var value interface{}
		if err := decodeBusinessConfigJSON(valueRaw, &value); err != nil {
			return "", "", fmt.Errorf("json 值必须是有效 JSON 对象: %w", err)
		}
		object, ok := value.(map[string]interface{})
		if !ok {
			return "", "", fmt.Errorf("json 值必须是对象")
		}
		if err := validateBusinessConfigJSONValue(object, opts); err != nil {
			return "", "", err
		}
		canonical, err := marshalBusinessConfigJSON(object)
		if err != nil {
			return "", "", err
		}
		return canonical, options, nil
	default:
		return "", "", fmt.Errorf("不支持的业务配置类型 %q", typ)
	}
}

func validateBusinessConfigKey(key string) error {
	if key == "" {
		return fmt.Errorf("key 不能为空")
	}
	if len(key) > businessConfigKeyMaxLen || !businessConfigKeyPattern.MatchString(key) {
		return fmt.Errorf("key 必须匹配 ^[a-z][a-z0-9_]*$ 且不超过 %d 个字符", businessConfigKeyMaxLen)
	}
	return nil
}

func parseBusinessConfigChoices(raw []byte) ([]businessConfigOption, error) {
	var payload businessConfigChoiceOptions
	if err := decodeBusinessConfigJSON(raw, &payload); err != nil {
		return nil, fmt.Errorf("options 必须是有效 JSON 对象: %w", err)
	}
	return validateBusinessConfigChoices(payload.Options)
}

func validateBusinessConfigChoices(choices []businessConfigOption) ([]businessConfigOption, error) {
	if len(choices) == 0 {
		return nil, fmt.Errorf("options 至少需要一个选项")
	}
	seen := make(map[string]bool, len(choices))
	for _, choice := range choices {
		if strings.TrimSpace(choice.Label) == "" || choice.Value == "" {
			return nil, fmt.Errorf("options 选项的 label/value 不能为空")
		}
		if seen[choice.Value] {
			return nil, fmt.Errorf("options 选项 value 不能重复")
		}
		seen[choice.Value] = true
	}
	return choices, nil
}

func businessConfigChoiceContains(choices []businessConfigOption, value string) bool {
	for _, choice := range choices {
		if choice.Value == value {
			return true
		}
	}
	return false
}

func parseBusinessConfigJSONOptions(raw []byte) (*businessConfigJSONOptions, error) {
	var opts businessConfigJSONOptions
	if err := decodeBusinessConfigJSON(raw, &opts); err != nil {
		return nil, fmt.Errorf("json options 必须是有效 JSON 对象: %w", err)
	}
	switch opts.Mode {
	case businessConfigJSONModeFixed, businessConfigJSONModeDynamic, businessConfigJSONModeHybrid:
	default:
		return nil, fmt.Errorf("json options.mode 必须为 fixed/dynamic/hybrid")
	}
	if opts.Mode != businessConfigJSONModeDynamic && len(opts.Fields) == 0 {
		return nil, fmt.Errorf("json options.fields 至少需要一个字段")
	}
	seen := make(map[string]bool, len(opts.Fields))
	for i := range opts.Fields {
		field := &opts.Fields[i]
		field.Key = strings.TrimSpace(field.Key)
		if err := validateBusinessConfigKey(field.Key); err != nil {
			return nil, fmt.Errorf("json 字段 key 无效: %w", err)
		}
		if seen[field.Key] {
			return nil, fmt.Errorf("json 字段 key 不能重复: %s", field.Key)
		}
		seen[field.Key] = true
		if strings.TrimSpace(field.Label) == "" {
			return nil, fmt.Errorf("json 字段 %s 缺少 label", field.Key)
		}
		switch field.Type {
		case businessConfigTypeText, businessConfigTypeNumber, businessConfigTypeSwitch, businessConfigTypeRadio:
		default:
			return nil, fmt.Errorf("json 字段 %s 的 type 无效", field.Key)
		}
		if len(field.Default) == 0 {
			return nil, fmt.Errorf("json 字段 %s 缺少 default", field.Key)
		}
		if field.Type == businessConfigTypeRadio {
			choices, err := validateBusinessConfigChoices(field.Options)
			if err != nil {
				return nil, fmt.Errorf("json 字段 %s 的 options 无效: %w", field.Key, err)
			}
			field.Options = choices
		}
		var defaultValue interface{}
		if err := decodeBusinessConfigJSON(field.Default, &defaultValue); err != nil {
			return nil, fmt.Errorf("json 字段 %s 的 default 无效: %w", field.Key, err)
		}
		if err := validateBusinessConfigFieldValue(*field, defaultValue); err != nil {
			return nil, fmt.Errorf("json 字段 %s 的 default 无效: %w", field.Key, err)
		}
	}
	return &opts, nil
}

func validateBusinessConfigJSONValue(value map[string]interface{}, opts *businessConfigJSONOptions) error {
	fields := make(map[string]businessConfigField, len(opts.Fields))
	for _, field := range opts.Fields {
		fields[field.Key] = field
	}
	if opts.Mode == businessConfigJSONModeFixed || opts.Mode == businessConfigJSONModeHybrid {
		for _, field := range opts.Fields {
			if _, ok := value[field.Key]; !ok {
				return fmt.Errorf("json 值缺少固定字段 %s", field.Key)
			}
		}
	}
	if opts.Mode == businessConfigJSONModeFixed {
		for key := range value {
			if _, ok := fields[key]; !ok {
				return fmt.Errorf("fixed 模式包含未声明字段 %s", key)
			}
		}
	}
	if opts.Mode == businessConfigJSONModeHybrid {
		for key := range value {
			if _, fixed := fields[key]; fixed {
				continue
			}
			if err := validateBusinessConfigKey(key); err != nil {
				return fmt.Errorf("hybrid 动态键 %q 无效: %w", key, err)
			}
		}
	}
	if opts.Mode == businessConfigJSONModeFixed && len(value) != len(opts.Fields) {
		return fmt.Errorf("fixed 模式的键必须与 fields 完全一致")
	}
	for _, field := range opts.Fields {
		raw, ok := value[field.Key]
		if !ok {
			continue
		}
		if err := validateBusinessConfigFieldValue(field, raw); err != nil {
			return fmt.Errorf("json 字段 %s 无效: %w", field.Key, err)
		}
		if field.Readonly {
			var defaultValue interface{}
			if err := decodeBusinessConfigJSON(field.Default, &defaultValue); err != nil {
				return fmt.Errorf("json 字段 %s 的 default 无效", field.Key)
			}
			if !businessConfigJSONValuesEqual(raw, defaultValue) {
				return fmt.Errorf("只读字段 %s 必须等于 default", field.Key)
			}
		}
	}
	return nil
}

func validateBusinessConfigFieldValue(field businessConfigField, value interface{}) error {
	switch field.Type {
	case businessConfigTypeText:
		if _, ok := value.(string); !ok {
			return fmt.Errorf("必须是字符串")
		}
	case businessConfigTypeNumber:
		switch value.(type) {
		case json.Number, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		default:
			return fmt.Errorf("必须是数字")
		}
	case businessConfigTypeSwitch:
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("必须是布尔值")
		}
	case businessConfigTypeRadio:
		text, ok := businessConfigRadioValue(value)
		if !ok {
			return fmt.Errorf("必须是字符串或数字")
		}
		matched := false
		for _, choice := range field.Options {
			if choice.Value == text || businessConfigNumbersEqual(choice.Value, text) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("值不在 options 中")
		}
	default:
		return fmt.Errorf("不支持的字段类型 %q", field.Type)
	}
	return nil
}

func businessConfigRadioValue(value interface{}) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32), true
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case uint:
		return strconv.FormatUint(uint64(v), 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	default:
		return "", false
	}
}

func businessConfigNumbersEqual(a, b string) bool {
	af, aerr := strconv.ParseFloat(a, 64)
	bf, berr := strconv.ParseFloat(b, 64)
	return aerr == nil && berr == nil && af == bf
}

func businessConfigJSONValuesEqual(a, b interface{}) bool {
	return reflect.DeepEqual(normalizeBusinessConfigJSONValue(a), normalizeBusinessConfigJSONValue(b))
}

func normalizeBusinessConfigJSONValue(value interface{}) interface{} {
	switch v := value.(type) {
	case json.Number:
		if number, err := v.Float64(); err == nil {
			return number
		}
		return v.String()
	case map[string]interface{}:
		out := make(map[string]interface{}, len(v))
		for key, item := range v {
			out[key] = normalizeBusinessConfigJSONValue(item)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(v))
		for i, item := range v {
			out[i] = normalizeBusinessConfigJSONValue(item)
		}
		return out
	default:
		return value
	}
}

func businessConfigOptionsInput(raw json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err == nil {
			return []byte(text)
		}
	}
	return trimmed
}

func compactBusinessConfigJSON(raw []byte) (string, error) {
	var value interface{}
	if err := decodeBusinessConfigJSON(raw, &value); err != nil {
		return "", err
	}
	return marshalBusinessConfigJSON(value)
}

func marshalBusinessConfigJSON(value interface{}) (string, error) {
	raw, err := json.Marshal(value)
	return string(raw), err
}

func decodeBusinessConfigJSON(raw []byte, target interface{}) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("只能包含一个 JSON 值")
		}
		return err
	}
	return nil
}

func businessConfigJSONTextEqual(a, b string) bool {
	var av, bv interface{}
	if err := decodeBusinessConfigJSON([]byte(a), &av); err != nil {
		return false
	}
	if err := decodeBusinessConfigJSON([]byte(b), &bv); err != nil {
		return false
	}
	return businessConfigJSONValuesEqual(av, bv)
}

func businessConfigIDFromContext(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		response.ErrorBadRequest(c, "id 无效")
		return 0, false
	}
	return uint(id), true
}

func writeBusinessConfigAudit(db *gorm.DB, c *gin.Context, action string, id uint, before, after *BusinessConfig) error {
	detail, err := json.Marshal(gin.H{"before": before, "after": after, "result": "success"})
	if err != nil {
		return fmt.Errorf("encode audit detail: %w", err)
	}
	return audit.LogStrict(db, c, action, "business_config", id, string(detail))
}
