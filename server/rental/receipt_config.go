package rental

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"smallgo/server/audit"
	"smallgo/server/response"
	"smallgo/server/sysconfig"
	"smallgo/server/user"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const receiptSettingsConfigKey = "rental_receipt_settings"

const (
	userReceiptSettingsUpdateAuditAction   = "rental.user.receipt_settings.update"
	tenantReceiptSettingsUpdateAuditAction = "rental.tenant.receipt_settings.update"
	tenantReceiptSettingsClearAuditAction  = "rental.tenant.receipt_settings.clear"
	roomReceiptSettingsUpdateAuditAction   = "rental.room.receipt_settings.update"
	roomReceiptSettingsClearAuditAction    = "rental.room.receipt_settings.clear"
	userReceiptSettingsApplyAuditAction    = "rental.user.receipt_settings.apply"
)

var receiptFieldKeys = []string{
	"tenant", "period", "cycle", "coverage", "read_at", "issue_date", "paid", "outstanding",
	"issuer", "remark", "contact", "signature", "readings", "unit_price",
}

var receiptCustomKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// ReceiptSettings 是收据展示偏好，可用于用户默认值、租户覆盖和账单快照。
// Fields 只控制展示，不改变账单金额或数据。
type ReceiptSettings struct {
	Fields       map[string]bool      `json:"fields"`
	CustomFields []ReceiptCustomField `json:"custom_fields"`
}

// ReceiptCustomField 是追加在收据上的静态文本字段。
type ReceiptCustomField struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Value   string `json:"value"`
	Enabled bool   `json:"enabled"`
	Sort    int    `json:"sort"`
}

type receiptSettingsAuditDetail struct {
	Object   string           `json:"object"`
	ObjectID uint             `json:"object_id"`
	Before   *ReceiptSettings `json:"before"`
	After    *ReceiptSettings `json:"after"`
	Result   string           `json:"result"`
}

func defaultReceiptSettings() ReceiptSettings {
	fields := make(map[string]bool, len(receiptFieldKeys))
	for _, key := range receiptFieldKeys {
		fields[key] = key != "issuer"
	}
	return ReceiptSettings{Fields: fields, CustomFields: []ReceiptCustomField{}}
}

func cloneReceiptSettings(in ReceiptSettings) ReceiptSettings {
	out := ReceiptSettings{Fields: make(map[string]bool, len(in.Fields)), CustomFields: make([]ReceiptCustomField, len(in.CustomFields))}
	for k, v := range in.Fields {
		out.Fields[k] = v
	}
	copy(out.CustomFields, in.CustomFields)
	return out
}

func mustReceiptSettingsJSON(in ReceiptSettings) string {
	raw, err := json.Marshal(in)
	if err != nil {
		panic(fmt.Sprintf("marshal default receipt settings: %v", err))
	}
	return string(raw)
}

func cloneReceiptSettingsPtr(in *ReceiptSettings) *ReceiptSettings {
	if in == nil {
		return nil
	}
	out := cloneReceiptSettings(*in)
	return &out
}

func logReceiptSettingsAudit(db *gorm.DB, c *gin.Context, action, targetType string, targetID uint, before, after *ReceiptSettings) {
	detail, err := json.Marshal(receiptSettingsAuditDetail{
		Object:   targetType + "_receipt_settings",
		ObjectID: targetID,
		Before:   cloneReceiptSettingsPtr(before),
		After:    cloneReceiptSettingsPtr(after),
		Result:   "success",
	})
	if err != nil {
		detail = []byte(`{"result":"failed","message":"encode audit detail failed"}`)
	}
	audit.Log(db, c, action, targetType, targetID, string(detail))
}

var defaultReceiptSettingsJSON = mustReceiptSettingsJSON(defaultReceiptSettings())

// registerReceiptSettingsConfig 把用户级收据偏好与账单声明登记进 sysconfig。
// 实际读写走专用接口，以便对 JSON/声明文本做结构化校验。
func registerReceiptSettingsConfig() {
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key:         receiptSettingsConfigKey,
		Scope:       sysconfig.ScopeUser,
		Type:        sysconfig.TypeString,
		Default:     defaultReceiptSettingsJSON,
		Group:       "appearance",
		Label:       "默认收据字段设置",
		Description: "控制收费单据显示哪些字段，并可追加自定义文本字段；租户可覆盖，新账单开票时快照，默认保持旧版单据",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key:         billStatementConfigKey,
		Scope:       sysconfig.ScopeUser,
		Type:        sysconfig.TypeString,
		Default:     "",
		Group:       "appearance",
		Label:       "账单书面声明",
		Description: "新账单默认使用的书面声明；账单保存后快照化，也可按账单单独覆盖",
	})
}

func setupReceiptRoutes(api *gin.RouterGroup, db *gorm.DB) {
	api.GET("/rental/receipt-settings", handleGetReceiptSettings(db))
	api.PUT("/rental/receipt-settings", handlePutReceiptSettings(db))
	// 把当前生效的收据设置（租户 > 房源 > 全局）写入已有账单快照：
	// 需要当前用户在至少一个台账有账单编辑权限，handler 内按台账逐一套用。
	api.POST("/rental/receipt-settings/apply-to-bills", requireModule(db, ModuleBills, PermEdit), handleApplyReceiptSettingsToBills(db))
	// 租户级覆盖与租户档案同权：必须明确指定台账且至少有租户编辑档；
	// handler 内还会按对象所属台账再校验一次，防止去掉 ledger_id 越权。
	tenantEdit := requireLedgerModule(db, ModuleTenants, PermEdit)
	api.GET("/rental/tenants/:id/receipt-settings", tenantEdit, handleGetTenantReceiptSettings(db))
	api.PUT("/rental/tenants/:id/receipt-settings", tenantEdit, handlePutTenantReceiptSettings(db))
	api.DELETE("/rental/tenants/:id/receipt-settings", tenantEdit, handleDeleteTenantReceiptSettings(db))
	api.GET("/rental/bill-statement", handleGetBillStatement(db))
	api.PUT("/rental/bill-statement", handlePutBillStatement(db))
	api.PUT("/rental/bills/:id/statement", requireLedgerModule(db, ModuleBills, PermEdit), handlePutBillStatementOverride(db))
}

func receiptSettingsUserID(c *gin.Context) (uint, bool) {
	if c.GetString("role") == user.RoleTenant {
		response.ErrorForbidden(c, "租户账号不能修改收据偏好")
		return 0, false
	}
	uid := c.GetUint("userID")
	if uid == 0 {
		response.ErrorUnauthorized(c, "请先登录")
		return 0, false
	}
	return uid, true
}

func handleGetReceiptSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, ok := receiptSettingsUserID(c)
		if !ok {
			return
		}
		response.Success(c, gin.H{"settings": loadReceiptSettings(db, uid)})
	}
}

func handlePutReceiptSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, ok := receiptSettingsUserID(c)
		if !ok {
			return
		}
		var req struct {
			Settings json.RawMessage `json:"settings" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || len(req.Settings) == 0 {
			response.ErrorBadRequest(c, "请提供收据字段设置")
			return
		}
		settings, err := decodeReceiptSettings(string(req.Settings))
		if err != nil {
			response.ErrorBadRequest(c, "收据字段设置无效："+err.Error())
			return
		}
		before := loadReceiptSettings(db, uid)
		if err := sysconfig.UpdateConfig(db, receiptSettingsConfigKey, mustReceiptSettingsJSON(settings), uid); err != nil {
			response.ErrorInternal(c, "保存收据字段设置失败")
			return
		}
		after := cloneReceiptSettings(settings)
		logReceiptSettingsAudit(db, c, userReceiptSettingsUpdateAuditAction, "user", uid, &before, &after)
		response.Success(c, gin.H{"settings": settings})
	}
}

func tenantReceiptSettingsPayload(db *gorm.DB, tenant *Tenant, userID uint) gin.H {
	var own *ReceiptSettings
	effective := loadReceiptSettings(db, userID)
	if tenant != nil {
		// 继承链：租户单独覆盖 > 房源覆盖 > 用户全局。
		if room := loadRoomReceiptOverride(db, tenant.RoomID, tenant.LedgerID); room != nil {
			effective = cloneReceiptSettings(*room)
		}
		if tenant.ReceiptSettings != nil {
			override := cloneReceiptSettings(*tenant.ReceiptSettings)
			own = &override
			effective = cloneReceiptSettings(*tenant.ReceiptSettings)
		}
	}
	return gin.H{"settings": own, "effective": effective}
}

func handleGetTenantReceiptSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		response.Success(c, tenantReceiptSettingsPayload(db, tenant, c.GetUint("userID")))
	}
}

func handlePutTenantReceiptSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		// 租户接口直接接收 settings 对象（与 api/rental.ts 的客户端契约一致），
		// 解码与归一化复用用户级设置的同一套校验。
		var raw json.RawMessage
		if err := c.ShouldBindJSON(&raw); err != nil || len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
			response.ErrorBadRequest(c, "请提供收据字段设置")
			return
		}
		settings, err := decodeReceiptSettings(string(raw))
		if err != nil {
			response.ErrorBadRequest(c, "收据字段设置无效："+err.Error())
			return
		}
		before := cloneReceiptSettingsPtr(tenant.ReceiptSettings)
		if err := db.Model(&Tenant{}).
			Where("id = ? AND org_id = ?", tenant.ID, tenant.LedgerID).
			// 显式列更新会绕过 GORM 的 serializer:json，必须写 JSON 文本。
			Update("receipt_settings", mustReceiptSettingsJSON(settings)).Error; err != nil {
			response.ErrorInternal(c, "保存租户收据字段设置失败")
			return
		}
		tenant.ReceiptSettings = &settings
		after := cloneReceiptSettings(settings)
		logReceiptSettingsAudit(db, c, tenantReceiptSettingsUpdateAuditAction, "tenant", tenant.ID, before, &after)
		response.Success(c, gin.H{"settings": settings, "effective": settings})
	}
}

func handleDeleteTenantReceiptSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		before := cloneReceiptSettingsPtr(tenant.ReceiptSettings)
		if err := db.Model(&Tenant{}).
			Where("id = ? AND org_id = ?", tenant.ID, tenant.LedgerID).
			Update("receipt_settings", nil).Error; err != nil {
			response.ErrorInternal(c, "清除租户收据字段设置失败")
			return
		}
		tenant.ReceiptSettings = nil
		logReceiptSettingsAudit(db, c, tenantReceiptSettingsClearAuditAction, "tenant", tenant.ID, before, nil)
		response.Success(c, tenantReceiptSettingsPayload(db, tenant, c.GetUint("userID")))
	}
}

// loadRoomReceiptOverride 按房源 ID 与台账取显式房源收据覆盖；无覆盖或查不到返回 nil。
// 带上台账过滤，和账单/租户的台账口径保持一致，避免跨台账的脏 ID 串配置。
func loadRoomReceiptOverride(db *gorm.DB, roomID, ledgerID uint) *ReceiptSettings {
	if roomID == 0 {
		return nil
	}
	query := db.Where("id = ?", roomID)
	if ledgerID > 0 {
		query = query.Where("org_id = ?", ledgerID)
	}
	var room Room
	if err := query.Take(&room).Error; err != nil || room.ReceiptSettings == nil {
		return nil
	}
	settings := cloneReceiptSettings(*room.ReceiptSettings)
	return &settings
}

// roomReceiptSettingsPayload 返回本房源的显式覆盖（nil=继承）与当前生效值。
func roomReceiptSettingsPayload(db *gorm.DB, room *Room, userID uint) gin.H {
	var own *ReceiptSettings
	effective := loadReceiptSettings(db, userID)
	if room != nil && room.ReceiptSettings != nil {
		override := cloneReceiptSettings(*room.ReceiptSettings)
		own = &override
		effective = cloneReceiptSettings(*room.ReceiptSettings)
	}
	return gin.H{"settings": own, "effective": effective}
}

func handleGetRoomReceiptSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		room, ok := findUserRoom(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleRooms, PermEdit) {
			return
		}
		response.Success(c, roomReceiptSettingsPayload(db, room, c.GetUint("userID")))
	}
}

func handlePutRoomReceiptSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		room, ok := findUserRoom(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleRooms, PermEdit) {
			return
		}
		var raw json.RawMessage
		if err := c.ShouldBindJSON(&raw); err != nil || len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
			response.ErrorBadRequest(c, "请提供收据字段设置")
			return
		}
		settings, err := decodeReceiptSettings(string(raw))
		if err != nil {
			response.ErrorBadRequest(c, "收据字段设置无效："+err.Error())
			return
		}
		before := cloneReceiptSettingsPtr(room.ReceiptSettings)
		if err := db.Model(&Room{}).
			Where("id = ? AND org_id = ?", room.ID, room.LedgerID).
			Update("receipt_settings", mustReceiptSettingsJSON(settings)).Error; err != nil {
			response.ErrorInternal(c, "保存房源收据字段设置失败")
			return
		}
		room.ReceiptSettings = &settings
		after := cloneReceiptSettings(settings)
		logReceiptSettingsAudit(db, c, roomReceiptSettingsUpdateAuditAction, "room", room.ID, before, &after)
		response.Success(c, roomReceiptSettingsPayload(db, room, c.GetUint("userID")))
	}
}

func handleDeleteRoomReceiptSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		room, ok := findUserRoom(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleRooms, PermEdit) {
			return
		}
		before := cloneReceiptSettingsPtr(room.ReceiptSettings)
		if err := db.Model(&Room{}).
			Where("id = ? AND org_id = ?", room.ID, room.LedgerID).
			Update("receipt_settings", nil).Error; err != nil {
			response.ErrorInternal(c, "清除房源收据字段设置失败")
			return
		}
		room.ReceiptSettings = nil
		logReceiptSettingsAudit(db, c, roomReceiptSettingsClearAuditAction, "room", room.ID, before, nil)
		response.Success(c, roomReceiptSettingsPayload(db, room, c.GetUint("userID")))
	}
}

func handleGetBillStatement(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, ok := receiptSettingsUserID(c)
		if !ok {
			return
		}
		response.Success(c, gin.H{"statement": loadBillStatement(db, uid)})
	}
}

func handlePutBillStatement(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, ok := receiptSettingsUserID(c)
		if !ok {
			return
		}
		var req struct {
			Statement *string `json:"statement" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Statement == nil {
			response.ErrorBadRequest(c, "请提供书面声明")
			return
		}
		statement, err := normalizeBillStatement(*req.Statement)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if err := sysconfig.UpdateConfig(db, billStatementConfigKey, statement, uid); err != nil {
			response.ErrorInternal(c, "保存书面声明失败")
			return
		}
		response.Success(c, gin.H{"statement": statement})
	}
}

// handlePutBillStatementOverride 修改单张账单的声明快照；空字符串表示明确
// 清除该单声明，不会在渲染时重新套用后来修改的用户默认值。
func handlePutBillStatementOverride(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		bill, ok := findUserBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, bill.LedgerID, ModuleBills, PermEdit) {
			return
		}
		var req struct {
			Statement *string `json:"statement" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Statement == nil {
			response.ErrorBadRequest(c, "请提供书面声明")
			return
		}
		statement, err := normalizeBillStatement(*req.Statement)
		if err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if err := db.Model(bill).UpdateColumn("statement", statement).Error; err != nil {
			response.ErrorInternal(c, "保存账单声明失败")
			return
		}
		bill.Statement = statement
		response.Success(c, gin.H{"statement": statement})
	}
}

func loadReceiptSettings(db *gorm.DB, userID uint) ReceiptSettings {
	raw, err := sysconfig.GetConfig(db, receiptSettingsConfigKey, userID)
	if err != nil || strings.TrimSpace(raw) == "" {
		return defaultReceiptSettings()
	}
	settings, err := decodeReceiptSettings(raw)
	if err != nil {
		// 历史损坏配置不阻断收据：静默回退旧版默认，下一次成功保存会覆盖。
		return defaultReceiptSettings()
	}
	return settings
}

// snapshotBillReceiptSettings 返回账单实际生效的收据偏好深拷贝。
// 历史账单没有快照时依次回退到租户覆盖、当前用户默认值；已经快照的账单
// 永远以快照为准，后续修改租户或用户设置不会改变历史重打结果。
func snapshotBillReceiptSettings(db *gorm.DB, bill *Bill, userID uint) *ReceiptSettings {
	if bill != nil {
		if bill.ReceiptSettings != nil {
			settings := cloneReceiptSettings(*bill.ReceiptSettings)
			return &settings
		}
		if bill.TenantID > 0 {
			query := db.Where("id = ?", bill.TenantID)
			if bill.LedgerID > 0 {
				query = query.Where("org_id = ?", bill.LedgerID)
			}
			var tenant Tenant
			if err := query.Take(&tenant).Error; err == nil && tenant.ReceiptSettings != nil {
				settings := cloneReceiptSettings(*tenant.ReceiptSettings)
				return &settings
			}
		}
		if roomSettings := loadRoomReceiptOverride(db, bill.RoomID, bill.LedgerID); roomSettings != nil {
			return roomSettings
		}
	}
	settings := loadReceiptSettings(db, userID)
	return &settings
}

func decodeReceiptSettings(raw string) (ReceiptSettings, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var settings ReceiptSettings
	if err := dec.Decode(&settings); err != nil {
		return ReceiptSettings{}, fmt.Errorf("JSON 格式错误")
	}
	var trailing interface{}
	if err := dec.Decode(&trailing); err != io.EOF {
		return ReceiptSettings{}, fmt.Errorf("JSON 格式错误")
	}
	return normalizeReceiptSettings(settings)
}

func normalizeReceiptSettings(in ReceiptSettings) (ReceiptSettings, error) {
	out := defaultReceiptSettings()
	for key := range in.Fields {
		if !knownReceiptField(key) {
			return ReceiptSettings{}, fmt.Errorf("未知字段 %q", key)
		}
	}
	for key, value := range in.Fields {
		out.Fields[key] = value
	}
	if len(in.CustomFields) > 20 {
		return ReceiptSettings{}, fmt.Errorf("自定义字段最多 20 个")
	}
	seen := make(map[string]struct{}, len(in.CustomFields))
	out.CustomFields = make([]ReceiptCustomField, 0, len(in.CustomFields))
	for _, field := range in.CustomFields {
		field.Key = strings.TrimSpace(field.Key)
		field.Label = strings.TrimSpace(field.Label)
		field.Value = strings.TrimSpace(field.Value)
		if !receiptCustomKeyPattern.MatchString(field.Key) {
			return ReceiptSettings{}, fmt.Errorf("自定义字段 key 只能包含字母、数字、下划线或短横线，且不超过 32 字符")
		}
		if _, exists := seen[field.Key]; exists {
			return ReceiptSettings{}, fmt.Errorf("自定义字段 key %q 重复", field.Key)
		}
		seen[field.Key] = struct{}{}
		if field.Label == "" || utf8.RuneCountInString(field.Label) > 40 {
			return ReceiptSettings{}, fmt.Errorf("自定义字段名称必填且不超过 40 字")
		}
		if utf8.RuneCountInString(field.Value) > 200 {
			return ReceiptSettings{}, fmt.Errorf("自定义字段 %q 的值不超过 200 字", field.Label)
		}
		if field.Sort < 0 || field.Sort > 999 {
			return ReceiptSettings{}, fmt.Errorf("自定义字段排序值必须在 0-999 之间")
		}
		if strings.ContainsFunc(field.Label, unicode.IsControl) || strings.ContainsFunc(field.Value, unicode.IsControl) {
			return ReceiptSettings{}, fmt.Errorf("自定义字段不能包含控制字符")
		}
		out.CustomFields = append(out.CustomFields, field)
	}
	sort.SliceStable(out.CustomFields, func(i, j int) bool {
		if out.CustomFields[i].Sort != out.CustomFields[j].Sort {
			return out.CustomFields[i].Sort < out.CustomFields[j].Sort
		}
		return out.CustomFields[i].Key < out.CustomFields[j].Key
	})
	return out, nil
}

func knownReceiptField(key string) bool {
	for _, candidate := range receiptFieldKeys {
		if candidate == key {
			return true
		}
	}
	return false
}
