// bill_template.go — 账单模板：自定义账单排版，套用账单数据生成收费单据。
//
// 参考合同管家的模板机制，按租房管理的台账模型落地：
//   - 模板归属台账（org_id），同一台账成员按账单模块权限共同维护；
//   - 正文是白名单清洗后的富文本 HTML + 占位符（见 bill_template_sanitize.go）；
//   - 不保存每张账单的渲染快照：模板只在预览/打印/导出时套用当前账单数据，
//     修改模板不会改动账单金额与历史数据，删除模板也不影响任何账单；
//   - 每个台账至多一个默认模板（is_default），仅作为打开单据时的初始选择，
//     系统内置收费单据始终保留为兜底样式。
package rental

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"smallgo/server/audit"
	"smallgo/server/database"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	billTemplateContentMaxBytes = 256 << 10
	billTemplateNameMaxRunes    = 80
	billTemplateDescMaxRunes    = 300
	billTemplateMaxPerLedger    = 30
)

const (
	billTemplateCreateAudit  = "rental.bill_template.create"
	billTemplateUpdateAudit  = "rental.bill_template.update"
	billTemplateDeleteAudit  = "rental.bill_template.delete"
	billTemplateCopyAudit    = "rental.bill_template.duplicate"
	billTemplateDefaultAudit = "rental.bill_template.default"
)

var (
	errBillTemplateLimit          = errors.New("bill template limit reached")
	errBillTemplateDuplicateName  = errors.New("bill template duplicate name")
	errBillTemplateCopyNameAbsent = errors.New("bill template copy name unavailable")
)

// billTemplateValidationError 是可直接展示给用户的输入校验错误，与数据库/系统错误分开。
type billTemplateValidationError struct{ message string }

func (e billTemplateValidationError) Error() string { return e.message }

// BillTemplate 账单模板（台账级）。
type BillTemplate struct {
	ID          uint      `gorm:"primarykey" json:"id"`
	UserID      uint      `gorm:"index" json:"-"` // 录入人戳，仅溯源
	LedgerID    uint      `gorm:"column:org_id;index;not null;default:0;uniqueIndex:idx_rental_bill_template_ledger_name,priority:1" json:"ledger_id"`
	Name        string    `gorm:"size:80;not null;uniqueIndex:idx_rental_bill_template_ledger_name,priority:2" json:"name"`
	Description string    `gorm:"size:300" json:"description"`
	Paper       string    `gorm:"size:16;not null;default:'a4'" json:"paper"`
	Content     string    `gorm:"type:text" json:"content"`
	IsDefault   bool      `gorm:"default:false;index" json:"is_default"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (BillTemplate) TableName() string { return "rental_bill_templates" }

func init() {
	database.RegisterModels(&BillTemplate{})
}

type billTemplatePayload struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Paper       string `json:"paper"`
	Content     string `json:"content"`
	IsDefault   bool   `json:"is_default"`
}

type billTemplateSummary struct {
	ID          uint      `json:"id"`
	LedgerID    uint      `json:"ledger_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Paper       string    `json:"paper"`
	IsDefault   bool      `json:"is_default"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func setupBillTemplateRoutes(api *gin.RouterGroup, db *gorm.DB) {
	view := requireModule(db, ModuleBills, PermView)
	edit := requireLedgerModule(db, ModuleBills, PermEdit)
	full := requireLedgerModule(db, ModuleBills, PermFull)

	api.GET("/rental/bill-templates", view, handleBillTemplateList(db))
	api.GET("/rental/bill-templates/:id", view, handleBillTemplateDetail(db))
	api.POST("/rental/bill-templates", edit, handleBillTemplateCreate(db))
	api.PUT("/rental/bill-templates/:id", edit, handleBillTemplateUpdate(db))
	api.DELETE("/rental/bill-templates/:id", full, handleBillTemplateDelete(db))
	api.POST("/rental/bill-templates/:id/duplicate", edit, handleBillTemplateDuplicate(db))
	api.PUT("/rental/bill-templates/:id/default", edit, handleBillTemplateSetDefault(db))
}

func billTemplateSummaryOf(tpl BillTemplate) billTemplateSummary {
	return billTemplateSummary{
		ID:          tpl.ID,
		LedgerID:    tpl.LedgerID,
		Name:        tpl.Name,
		Description: tpl.Description,
		Paper:       normalizeBillTemplatePaper(tpl.Paper),
		IsDefault:   tpl.IsDefault,
		CreatedAt:   tpl.CreatedAt,
		UpdatedAt:   tpl.UpdatedAt,
	}
}

func handleBillTemplateList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, empty := scopeLedger(db.Model(&BillTemplate{}), c)
		if empty {
			response.Success(c, gin.H{"items": []billTemplateSummary{}})
			return
		}
		var rows []BillTemplate
		if err := query.Order("is_default DESC, updated_at DESC, id DESC").Find(&rows).Error; err != nil {
			response.ErrorInternal(c, "查询账单模板失败")
			return
		}
		items := make([]billTemplateSummary, 0, len(rows))
		for _, row := range rows {
			items = append(items, billTemplateSummaryOf(row))
		}
		response.Success(c, gin.H{"items": items})
	}
}

func parseBillTemplateID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id == 0 {
		response.ErrorBadRequest(c, "无效的模板 ID")
		return 0, false
	}
	return uint(id), true
}

func findBillTemplateForRequest(db *gorm.DB, c *gin.Context) (*BillTemplate, bool) {
	id, ok := parseBillTemplateID(c)
	if !ok {
		return nil, false
	}
	var tpl BillTemplate
	if err := db.First(&tpl, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrorNotFound(c, "账单模板不存在")
		} else {
			response.ErrorInternal(c, "查询账单模板失败")
		}
		return nil, false
	}
	if !inLedgerScope(c, tpl.LedgerID) {
		response.ErrorNotFound(c, "账单模板不存在")
		return nil, false
	}
	return &tpl, true
}

func handleBillTemplateDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tpl, ok := findBillTemplateForRequest(db, c)
		if !ok {
			return
		}
		tpl.Paper = normalizeBillTemplatePaper(tpl.Paper)
		response.Success(c, tpl)
	}
}

func handleBillTemplateCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req billTemplatePayload
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请求参数格式错误")
			return
		}
		ledgerID, ok := writeLedgerID(c)
		if !ok {
			response.ErrorBadRequest(c, "请指定要操作的台账（ledger_id）")
			return
		}
		tpl := BillTemplate{
			UserID:   currentUserID(c),
			LedgerID: ledgerID,
		}
		if !saveBillTemplate(db, c, &tpl, &req) {
			return
		}
		audit.Log(db, c, billTemplateCreateAudit, "bill_template", tpl.ID, "创建账单模板 "+tpl.Name)
		response.Success(c, tpl)
	}
}

func handleBillTemplateUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tpl, ok := findBillTemplateForRequest(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tpl.LedgerID, ModuleBills, PermEdit) {
			return
		}
		var req billTemplatePayload
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请求参数格式错误")
			return
		}
		if !saveBillTemplate(db, c, tpl, &req) {
			return
		}
		audit.Log(db, c, billTemplateUpdateAudit, "bill_template", tpl.ID, "更新账单模板 "+tpl.Name)
		response.Success(c, tpl)
	}
}

func handleBillTemplateDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tpl, ok := findBillTemplateForRequest(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tpl.LedgerID, ModuleBills, PermFull) {
			return
		}
		if err := db.Delete(tpl).Error; err != nil {
			response.ErrorInternal(c, "删除账单模板失败")
			return
		}
		// 模板不保存账单快照：删除只影响后续单据选择，不改动任何账单数据。
		audit.Log(db, c, billTemplateDeleteAudit, "bill_template", tpl.ID, "删除账单模板 "+tpl.Name)
		response.Success(c, nil)
	}
}

func handleBillTemplateDuplicate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tpl, ok := findBillTemplateForRequest(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tpl.LedgerID, ModuleBills, PermEdit) {
			return
		}
		var copyTpl BillTemplate
		err := db.Transaction(func(tx *gorm.DB) error {
			var count int64
			if err := tx.Model(&BillTemplate{}).Where("org_id = ?", tpl.LedgerID).Count(&count).Error; err != nil {
				return err
			}
			if count >= billTemplateMaxPerLedger {
				return errBillTemplateLimit
			}
			name, err := nextBillTemplateCopyName(tx, tpl.LedgerID, tpl.Name, 0)
			if err != nil {
				return err
			}
			copyTpl = BillTemplate{
				UserID:      currentUserID(c),
				LedgerID:    tpl.LedgerID,
				Name:        name,
				Description: tpl.Description,
				Paper:       normalizeBillTemplatePaper(tpl.Paper),
				Content:     tpl.Content,
				IsDefault:   false,
			}
			return tx.Create(&copyTpl).Error
		})
		if err != nil {
			respondBillTemplateWriteError(c, err, "复制账单模板失败")
			return
		}
		audit.Log(db, c, billTemplateCopyAudit, "bill_template", copyTpl.ID, "复制账单模板 "+tpl.Name)
		response.Success(c, copyTpl)
	}
}

func nextBillTemplateCopyName(db *gorm.DB, ledgerID uint, base string, excludeID uint) (string, error) {
	trimmedBase := strings.TrimSpace(base)
	if trimmedBase == "" {
		trimmedBase = "账单模板"
	}
	// 单台账最多保留 billTemplateMaxPerLedger 个模板：最多尝试「上限 + 1」个后缀必然有空位。
	for i := 1; i <= billTemplateMaxPerLedger+1; i++ {
		suffix := "（副本）"
		if i > 1 {
			suffix = "（副本 " + strconv.Itoa(i) + "）"
		}
		basePart := trimmedBase
		if utf8.RuneCountInString(basePart+suffix) > billTemplateNameMaxRunes {
			basePart = truncateRunes(basePart, billTemplateNameMaxRunes-utf8.RuneCountInString(suffix))
		}
		candidate := basePart + suffix
		exists, err := billTemplateNameExists(db, ledgerID, candidate, excludeID)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", errBillTemplateCopyNameAbsent
}

func billTemplateNameExists(db *gorm.DB, ledgerID uint, name string, excludeID uint) (bool, error) {
	query := db.Model(&BillTemplate{}).Where("org_id = ? AND name = ?", ledgerID, name)
	if excludeID != 0 {
		query = query.Where("id <> ?", excludeID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// handleBillTemplateSetDefault 只切换默认标记，不要求客户端回传整篇正文；
// 避免「先取详情再整单保存」覆盖其他成员刚保存的模板内容。
func handleBillTemplateSetDefault(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tpl, ok := findBillTemplateForRequest(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tpl.LedgerID, ModuleBills, PermEdit) {
			return
		}
		var req struct {
			IsDefault *bool `json:"is_default"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.IsDefault == nil {
			response.ErrorBadRequest(c, "请求参数格式错误")
			return
		}
		next := *req.IsDefault
		err := db.Transaction(func(tx *gorm.DB) error {
			if next {
				if err := tx.Model(&BillTemplate{}).
					Where("org_id = ? AND id <> ?", tpl.LedgerID, tpl.ID).
					Update("is_default", false).Error; err != nil {
					return err
				}
			}
			res := tx.Model(&BillTemplate{}).
				Where("id = ? AND org_id = ?", tpl.ID, tpl.LedgerID).
				Updates(map[string]interface{}{"is_default": next, "updated_at": time.Now()})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return gorm.ErrRecordNotFound
			}
			return tx.First(tpl, tpl.ID).Error
		})
		if err != nil {
			respondBillTemplateWriteError(c, err, "更新默认模板失败")
			return
		}
		action := "取消默认账单模板 "
		if next {
			action = "设为默认账单模板 "
		}
		audit.Log(db, c, billTemplateDefaultAudit, "bill_template", tpl.ID, action+tpl.Name)
		response.Success(c, billTemplateSummaryOf(*tpl))
	}
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// 账单模板只支持竖版 A4 / A5：这两种纸张在预览、单据弹窗与 PDF 中使用
// 同一固定像素画布，保证三处版式一致；空白旧数据一律按 A4 兼容。
const (
	billTemplatePaperA4 = "a4"
	billTemplatePaperA5 = "a5"
)

func normalizeBillTemplatePaper(paper string) string {
	if strings.EqualFold(strings.TrimSpace(paper), billTemplatePaperA5) {
		return billTemplatePaperA5
	}
	return billTemplatePaperA4
}

func parseBillTemplatePaper(paper string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(paper))
	if trimmed == "" {
		return billTemplatePaperA4, nil
	}
	if trimmed != billTemplatePaperA4 && trimmed != billTemplatePaperA5 {
		return "", billTemplateValidationError{"纸张大小只支持 A4 或 A5"}
	}
	return trimmed, nil
}

// billTemplateInput 是校验、清洗后的规范化输入；与 HTTP 请求结构解耦，便于单测与复用。
type billTemplateInput struct {
	Name        string
	Description string
	Paper       string
	Content     string
	IsDefault   bool
}

func normalizeBillTemplatePayload(req *billTemplatePayload) (billTemplateInput, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return billTemplateInput{}, billTemplateValidationError{"模板名称不能为空"}
	}
	if utf8.RuneCountInString(name) > billTemplateNameMaxRunes {
		return billTemplateInput{}, billTemplateValidationError{"模板名称不能超过 " + strconv.Itoa(billTemplateNameMaxRunes) + " 个字"}
	}
	description := strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(description) > billTemplateDescMaxRunes {
		return billTemplateInput{}, billTemplateValidationError{"模板说明不能超过 " + strconv.Itoa(billTemplateDescMaxRunes) + " 个字"}
	}
	paper, err := parseBillTemplatePaper(req.Paper)
	if err != nil {
		return billTemplateInput{}, err
	}
	rawContent := strings.TrimSpace(req.Content)
	if rawContent == "" {
		return billTemplateInput{}, billTemplateValidationError{"模板正文不能为空"}
	}
	if len(rawContent) > billTemplateContentMaxBytes {
		return billTemplateInput{}, billTemplateValidationError{"模板正文过长（上限 256KB）"}
	}
	content, err := SanitizeBillTemplateHTML(rawContent)
	if err != nil {
		return billTemplateInput{}, billTemplateValidationError{"模板正文格式无法解析"}
	}
	if !billTemplateContentMeaningful(content) {
		return billTemplateInput{}, billTemplateValidationError{"模板正文不能为空"}
	}
	return billTemplateInput{
		Name: name, Description: description, Paper: paper, Content: content, IsDefault: req.IsDefault,
	}, nil
}

// respondBillTemplateWriteError 把保存/复制/切换默认的底层错误映射为统一的业务响应。
func respondBillTemplateWriteError(c *gin.Context, err error, fallback string) {
	var validationErr billTemplateValidationError
	switch {
	case errors.As(err, &validationErr):
		response.ErrorBadRequest(c, validationErr.message)
	case errors.Is(err, errBillTemplateLimit):
		response.ErrorBadRequest(c, "单个台账最多保存 "+strconv.Itoa(billTemplateMaxPerLedger)+" 个账单模板")
	case errors.Is(err, errBillTemplateDuplicateName), isBillTemplateDuplicateNameErr(err):
		response.ErrorBadRequest(c, "当前台账已存在同名账单模板，请换一个名称")
	case errors.Is(err, errBillTemplateCopyNameAbsent):
		response.ErrorBadRequest(c, "无法生成不重复的模板副本名称，请先整理已有副本")
	case errors.Is(err, gorm.ErrRecordNotFound):
		response.ErrorNotFound(c, "账单模板不存在")
	default:
		response.ErrorInternal(c, fallback)
	}
}

func isBillTemplateDuplicateNameErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint failed") && strings.Contains(msg, "rental_bill_templates")
}

// saveBillTemplate 校验并在同一事务里完成限额/重名检查与保存（新建与更新共用）；
// 失败时已写出响应，返回 false。
func saveBillTemplate(db *gorm.DB, c *gin.Context, tpl *BillTemplate, req *billTemplatePayload) bool {
	// 旧客户端更新模板时不会回传 paper：沿用模板原有纸张，避免把 A5 模板默默降回 A4。
	if tpl.ID > 0 && strings.TrimSpace(req.Paper) == "" {
		req.Paper = tpl.Paper
	}
	input, err := normalizeBillTemplatePayload(req)
	if err != nil {
		respondBillTemplateWriteError(c, err, "保存账单模板失败")
		return false
	}
	creating := tpl.ID == 0
	err = db.Transaction(func(tx *gorm.DB) error {
		if creating {
			var count int64
			if err := tx.Model(&BillTemplate{}).Where("org_id = ?", tpl.LedgerID).Count(&count).Error; err != nil {
				return err
			}
			if count >= billTemplateMaxPerLedger {
				return errBillTemplateLimit
			}
		}
		excludeID := tpl.ID
		if creating {
			excludeID = 0
		}
		duplicated, err := billTemplateNameExists(tx, tpl.LedgerID, input.Name, excludeID)
		if err != nil {
			return err
		}
		if duplicated {
			return errBillTemplateDuplicateName
		}
		if input.IsDefault {
			if err := tx.Model(&BillTemplate{}).
				Where("org_id = ? AND id <> ?", tpl.LedgerID, tpl.ID).
				Update("is_default", false).Error; err != nil {
				return err
			}
		}
		if creating {
			tpl.Name = input.Name
			tpl.Description = input.Description
			tpl.Paper = input.Paper
			tpl.Content = input.Content
			tpl.IsDefault = input.IsDefault
			return tx.Create(tpl).Error
		}
		res := tx.Model(&BillTemplate{}).
			Where("id = ? AND org_id = ?", tpl.ID, tpl.LedgerID).
			Updates(map[string]interface{}{
				"name":        input.Name,
				"description": input.Description,
				"paper":       input.Paper,
				"content":     input.Content,
				"is_default":  input.IsDefault,
				"updated_at":  time.Now(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return tx.First(tpl, tpl.ID).Error
	})
	if err != nil {
		respondBillTemplateWriteError(c, err, "保存账单模板失败")
		return false
	}
	return true
}
