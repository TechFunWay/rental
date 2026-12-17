// tenant_fees.go — 租户级常设特殊费用。
//
// 特殊费用与台账级 FeeItem 分开维护：台账项目是默认模板，租户特殊费用是
// 某位租户的固定覆盖。生成新账单时，只要房间的在租租户存在特殊费用记录，
// 就按租户特殊费用计费；没有任何记录才回退到台账默认项目。账单明细落库后
// 即为快照，后续修改这里不会改写历史账单。
package rental

import (
	"encoding/json"
	"errors"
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

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// TenantFeeItem 是租户级常设特殊费用。Amount 为每个 Cycle 周期的金额，
// StartPeriod/EndPeriod 是含边界的 YYYY-MM 窗口；空表示不限。
type TenantFeeItem struct {
	ID       uint    `gorm:"primarykey" json:"id"`
	UserID   uint    `gorm:"index" json:"-"`
	LedgerID uint    `gorm:"column:org_id;index;not null;default:0;uniqueIndex:idx_rental_tenant_fee_key" json:"ledger_id"`
	TenantID uint    `gorm:"index;not null;uniqueIndex:idx_rental_tenant_fee_key" json:"tenant_id"`
	FeeKey   string  `gorm:"not null;uniqueIndex:idx_rental_tenant_fee_key" json:"fee_key"`
	Name     string  `gorm:"not null" json:"name"`
	Amount   float64 `gorm:"default:0" json:"amount"`
	// Direction 是常设特殊费用的加减方向：add（默认，加费）或 subtract（减费/优惠）。
	// 金额仍保存正数，生成账单明细时按方向转成带符号的 BillItem.Amount。
	Direction     string    `gorm:"size:16;default:add" json:"direction"`
	Cycle         string    `gorm:"default:monthly" json:"cycle"`
	Enabled       bool      `json:"enabled"`
	ReceiptHidden bool      `gorm:"default:false" json:"receipt_hidden"`
	StartPeriod   string    `gorm:"default:''" json:"start_period"`
	EndPeriod     string    `gorm:"default:''" json:"end_period"`
	Sort          int       `json:"sort"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func init() {
	database.RegisterModels(&TenantFeeItem{})
}

const (
	tenantFeeCreateAuditAction = "rental_tenant_fee_create"
	tenantFeeUpdateAuditAction = "rental_tenant_fee_update"
	tenantFeeDeleteAuditAction = "rental_tenant_fee_delete"
	maxTenantFeeAmount         = 1_000_000_000
	maxTenantFeeKeyLength      = 128
)

// tenantFeeBusinessError 是租户特殊费用写入口可预期的人工修正错误。
// 数据库故障不走这一类型，避免把 500 误报成参数错误。
type tenantFeeBusinessError struct {
	message string
}

func (e *tenantFeeBusinessError) Error() string { return e.message }

func isTenantFeeBusinessError(err error) bool {
	var target *tenantFeeBusinessError
	return errors.As(err, &target)
}

// tenantFeeItemRequest 用指针区分“不传”和“显式传零值”，编辑时不会把
// 未出现的字段意外清零。新增时由 applyTenantFeeItemRequest 补默认值。
type tenantFeeItemRequest struct {
	FeeKey        *string  `json:"fee_key"`
	Name          *string  `json:"name"`
	Amount        *float64 `json:"amount"`
	Direction     *string  `json:"direction"`
	Cycle         *string  `json:"cycle"`
	Enabled       *bool    `json:"enabled"`
	ReceiptHidden *bool    `json:"receipt_hidden"`
	StartPeriod   *string  `json:"start_period"`
	EndPeriod     *string  `json:"end_period"`
	Sort          *int     `json:"sort"`
}

type tenantFeeAuditDetail struct {
	TenantID  uint    `json:"tenant_id"`
	LedgerID  uint    `json:"ledger_id"`
	ItemID    uint    `json:"item_id"`
	FeeKey    string  `json:"fee_key"`
	Name      string  `json:"name"`
	Amount    float64 `json:"amount"`
	Direction string  `json:"direction"`
	Result    string  `json:"result"`
}

func setupTenantFeeRoutes(api *gin.RouterGroup, db *gorm.DB) {
	view := requireModule(db, ModuleTenants, PermView)
	edit := requireLedgerModule(db, ModuleTenants, PermEdit)
	api.GET("/rental/tenants/:id/fee-items", view, handleTenantFeeItemList(db))
	api.POST("/rental/tenants/:id/fee-items", edit, handleTenantFeeItemCreate(db))
	api.PUT("/rental/tenants/:id/fee-items/:itemId", edit, handleTenantFeeItemUpdate(db))
	api.DELETE("/rental/tenants/:id/fee-items/:itemId", edit, handleTenantFeeItemDelete(db))
}

func loadTenantForFee(db *gorm.DB, c *gin.Context) (*Tenant, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.ErrorBadRequest(c, "无效的租户 ID")
		return nil, false
	}
	var tenant Tenant
	if err := db.First(&tenant, id).Error; err != nil {
		response.ErrorNotFound(c, "租户不存在")
		return nil, false
	}
	if !inLedgerScope(c, tenant.LedgerID) {
		response.ErrorNotFound(c, "租户不存在")
		return nil, false
	}
	return &tenant, true
}

func loadTenantFeeItem(db *gorm.DB, tenant *Tenant, itemID uint) (*TenantFeeItem, bool) {
	var item TenantFeeItem
	if err := db.Where("id = ? AND tenant_id = ? AND org_id = ?", itemID, tenant.ID, tenant.LedgerID).
		First(&item).Error; err != nil {
		return nil, false
	}
	return &item, true
}

func findTenantForFeeTx(tx *gorm.DB, tenantID, ledgerID uint) (*Tenant, error) {
	var tenant Tenant
	if err := tx.Where("id = ? AND org_id = ?", tenantID, ledgerID).First(&tenant).Error; err != nil {
		return nil, err
	}
	return &tenant, nil
}

func findTenantFeeItemTx(tx *gorm.DB, tenant *Tenant, itemID uint) (*TenantFeeItem, error) {
	var item TenantFeeItem
	if err := tx.Where("id = ? AND tenant_id = ? AND org_id = ?", itemID, tenant.ID, tenant.LedgerID).
		First(&item).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

func handleTenantFeeItemList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := loadTenantForFee(db, c)
		if !ok {
			return
		}
		items := make([]TenantFeeItem, 0)
		if err := db.Where("tenant_id = ? AND org_id = ?", tenant.ID, tenant.LedgerID).
			Order("sort ASC, id ASC").Find(&items).Error; err != nil {
			response.ErrorInternal(c, "查询租户特殊费用失败")
			return
		}
		for i := range items {
			if strings.TrimSpace(items[i].Direction) == "" {
				items[i].Direction = billExtraDirectionAdd
			}
		}
		response.Success(c, gin.H{"items": items})
	}
}

func handleTenantFeeItemCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := loadTenantForFee(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		var req tenantFeeItemRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "参数错误")
			return
		}
		item := TenantFeeItem{UserID: currentUserID(c), LedgerID: tenant.LedgerID, TenantID: tenant.ID}
		if err := applyTenantFeeItemRequest(&item, &req, true); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if strings.TrimSpace(item.FeeKey) == "" {
			item.FeeKey = fmt.Sprintf("tenant_%d_%d", time.Now().UnixNano(), tenant.ID)
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			current, err := findTenantForFeeTx(tx, tenant.ID, tenant.LedgerID)
			if err != nil {
				return err
			}
			item.TenantID = current.ID
			item.LedgerID = current.LedgerID
			if err := validateTenantFeeKeyConflict(tx, current, item.FeeKey, 0); err != nil {
				return err
			}
			if err := tx.Create(&item).Error; err != nil {
				return err
			}
			logTenantFeeAudit(tx, c, tenantFeeCreateAuditAction, &item)
			return nil
		})
		if err != nil {
			if isTenantFeeBusinessError(err) || isDuplicateKey(err) {
				response.ErrorBadRequest(c, tenantFeeErrorMessage(err, "该租户已存在相同标识的特殊费用"))
				return
			}
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "租户不存在")
				return
			}
			response.ErrorInternal(c, "创建租户特殊费用失败")
			return
		}
		response.Success(c, item)
	}
}

func handleTenantFeeItemUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := loadTenantForFee(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		itemID, err := strconv.Atoi(c.Param("itemId"))
		if err != nil || itemID <= 0 {
			response.ErrorBadRequest(c, "无效的特殊费用 ID")
			return
		}
		var req tenantFeeItemRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "参数错误")
			return
		}
		var updated TenantFeeItem
		err = db.Transaction(func(tx *gorm.DB) error {
			current, err := findTenantForFeeTx(tx, tenant.ID, tenant.LedgerID)
			if err != nil {
				return err
			}
			item, err := findTenantFeeItemTx(tx, current, uint(itemID))
			if err != nil {
				return err
			}
			if err := applyTenantFeeItemRequest(item, &req, false); err != nil {
				return &tenantFeeBusinessError{message: err.Error()}
			}
			if err := validateTenantFeeKeyConflict(tx, current, item.FeeKey, item.ID); err != nil {
				return err
			}
			if err := tx.Save(item).Error; err != nil {
				return err
			}
			updated = *item
			logTenantFeeAudit(tx, c, tenantFeeUpdateAuditAction, item)
			return nil
		})
		if err != nil {
			if isTenantFeeBusinessError(err) || isDuplicateKey(err) {
				response.ErrorBadRequest(c, tenantFeeErrorMessage(err, "该租户已存在相同标识的特殊费用"))
				return
			}
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "特殊费用不存在")
				return
			}
			response.ErrorInternal(c, "保存租户特殊费用失败")
			return
		}
		response.Success(c, updated)
	}
}

func handleTenantFeeItemDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := loadTenantForFee(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		itemID, err := strconv.Atoi(c.Param("itemId"))
		if err != nil || itemID <= 0 {
			response.ErrorBadRequest(c, "无效的特殊费用 ID")
			return
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			current, err := findTenantForFeeTx(tx, tenant.ID, tenant.LedgerID)
			if err != nil {
				return err
			}
			item, err := findTenantFeeItemTx(tx, current, uint(itemID))
			if err != nil {
				return err
			}
			if err := tx.Delete(item).Error; err != nil {
				return err
			}
			logTenantFeeAudit(tx, c, tenantFeeDeleteAuditAction, item)
			return nil
		})
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "特殊费用不存在")
				return
			}
			response.ErrorInternal(c, "删除租户特殊费用失败")
			return
		}
		response.Success(c, nil)
	}
}

func tenantFeeErrorMessage(err error, fallback string) string {
	var business *tenantFeeBusinessError
	if errors.As(err, &business) && strings.TrimSpace(business.message) != "" {
		return business.message
	}
	return fallback
}

func applyTenantFeeItemRequest(item *TenantFeeItem, req *tenantFeeItemRequest, creating bool) error {
	if req.FeeKey != nil {
		key := strings.TrimSpace(*req.FeeKey)
		if key == "" && !creating {
			return fmt.Errorf("费用标识不能为空")
		}
		if len([]rune(key)) > maxTenantFeeKeyLength {
			return fmt.Errorf("费用标识不能超过 %d 个字符", maxTenantFeeKeyLength)
		}
		if key != "" && isReservedBillExtraKey(key) {
			return fmt.Errorf("费用标识不能使用内置或内部保留命名空间：%s", key)
		}
		item.FeeKey = key
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return fmt.Errorf("费用名称不能为空")
		}
		if isDepositLikeFeeName(name) {
			return fmt.Errorf("押金请填写在租户档案的「押金」字段，不要新增为特殊费用，避免每月重复收取")
		}
		item.Name = name
	} else if creating {
		return fmt.Errorf("请填写费用名称")
	}
	if req.Amount != nil {
		amount := *req.Amount
		if err := validateTenantFeeAmount(amount); err != nil {
			return err
		}
		item.Amount = round2(amount)
	} else if creating {
		item.Amount = 0
	}
	if req.Direction != nil {
		direction := strings.ToLower(strings.TrimSpace(*req.Direction))
		if direction == "" {
			direction = billExtraDirectionAdd
		}
		if direction != billExtraDirectionAdd && direction != billExtraDirectionSubtract {
			return fmt.Errorf("加减方向无效，应为 add 或 subtract")
		}
		item.Direction = direction
	} else if creating || strings.TrimSpace(item.Direction) == "" {
		item.Direction = billExtraDirectionAdd
	}
	if err := validateTenantFeeAmount(item.Amount); err != nil {
		return err
	}
	if req.Cycle != nil {
		cycle := parsePayCycle(*req.Cycle)
		if cycle == "" {
			if strings.TrimSpace(*req.Cycle) == "" {
				cycle = payCycleMonthly
			} else {
				return fmt.Errorf("费用周期无效，应为月付、两月付、季付、半年付或年付")
			}
		}
		item.Cycle = cycle
	} else if creating {
		item.Cycle = payCycleMonthly
	}
	if req.Enabled != nil {
		item.Enabled = *req.Enabled
	} else if creating {
		item.Enabled = true
	}
	if req.ReceiptHidden != nil {
		item.ReceiptHidden = *req.ReceiptHidden
	}
	if req.StartPeriod != nil {
		start := strings.TrimSpace(*req.StartPeriod)
		if start != "" && !isValidPeriod(start) {
			return fmt.Errorf("开始账期格式应为 YYYY-MM")
		}
		item.StartPeriod = start
	}
	if req.EndPeriod != nil {
		end := strings.TrimSpace(*req.EndPeriod)
		if end != "" && !isValidPeriod(end) {
			return fmt.Errorf("结束账期格式应为 YYYY-MM")
		}
		item.EndPeriod = end
	}
	if item.StartPeriod != "" && item.EndPeriod != "" && item.StartPeriod > item.EndPeriod {
		return fmt.Errorf("开始账期不能晚于结束账期")
	}
	if req.Sort != nil {
		item.Sort = *req.Sort
	} else if creating {
		item.Sort = 100
	}
	return nil
}

func validateTenantFeeAmount(amount float64) error {
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		return fmt.Errorf("费用金额必须是有限数字")
	}
	if amount < 0 {
		return fmt.Errorf("费用金额不能为负数")
	}
	if amount > maxTenantFeeAmount {
		return fmt.Errorf("单周期费用金额不能超过 %g 元", float64(maxTenantFeeAmount))
	}
	return nil
}

// validateTenantFeeKeyConflict 在同一事务内检查同房、租期重叠的租户是否已经
// 占用同一 fee_key。账单只能有一行同名费用，不能按登记顺序静默取第一个人。
func validateTenantFeeKeyConflict(db *gorm.DB, tenant *Tenant, feeKey string, excludeItemID uint) error {
	if db == nil || tenant == nil || strings.TrimSpace(feeKey) == "" {
		return nil
	}
	type conflictRow struct {
		ItemID      uint
		TenantID    uint
		TenantName  string
		MoveInDate  string
		MoveOutDate string
	}
	rows := make([]conflictRow, 0)
	q := db.Table("tenant_fee_items AS fee").
		Select("fee.id AS item_id, fee.tenant_id AS tenant_id, t.name AS tenant_name, t.move_in_date AS move_in_date, t.move_out_date AS move_out_date").
		Joins("JOIN tenants AS t ON t.id = fee.tenant_id").
		Where("fee.org_id = ? AND fee.fee_key = ? AND fee.tenant_id <> ?", tenant.LedgerID, feeKey, tenant.ID).
		Where("t.room_id = ?", tenant.RoomID)
	if ledgerColumnReady(db, "tenants") {
		q = q.Where("t.org_id = ?", tenant.LedgerID)
	}
	if excludeItemID > 0 {
		q = q.Where("fee.id <> ?", excludeItemID)
	}
	if err := q.Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		other := Tenant{ID: row.TenantID, Name: row.TenantName, MoveInDate: row.MoveInDate, MoveOutDate: row.MoveOutDate}
		if !tenantOccupancyOverlaps(*tenant, other) {
			continue
		}
		name := strings.TrimSpace(other.Name)
		if name == "" {
			name = fmt.Sprintf("租户 #%d", other.ID)
		}
		return &tenantFeeBusinessError{message: fmt.Sprintf("同房租户 %s 已使用相同费用标识 %s，请先统一", name, feeKey)}
	}
	return nil
}

func tenantOccupancyOverlaps(a, b Tenant) bool {
	aStart, bStart := normalizeDate(a.MoveInDate), normalizeDate(b.MoveInDate)
	aEnd, bEnd := normalizeDate(a.MoveOutDate), normalizeDate(b.MoveOutDate)
	if aStart != "" && bEnd != "" && aStart > bEnd {
		return false
	}
	if bStart != "" && aEnd != "" && bStart > aEnd {
		return false
	}
	return true
}

// feeChargeAmount 统一处理周期乘法与分值舍入前的有限值检查。
func feeChargeAmount(amount float64, months int) (float64, error) {
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0, fmt.Errorf("费用金额不是有限数字")
	}
	if amount < 0 {
		return 0, fmt.Errorf("费用金额不能为负数")
	}
	if months <= 0 {
		return 0, fmt.Errorf("费用周期月数无效")
	}
	product := amount * float64(months)
	if math.IsNaN(product) || math.IsInf(product, 0) {
		return 0, fmt.Errorf("费用金额乘以周期后超出可计算范围")
	}
	rounded := round2(product)
	if math.IsNaN(rounded) || math.IsInf(rounded, 0) {
		return 0, fmt.Errorf("费用金额超出可计算范围")
	}
	return rounded, nil
}

func addFeeAmount(total, amount float64) (float64, error) {
	sum := total + amount
	if math.IsNaN(sum) || math.IsInf(sum, 0) {
		return 0, fmt.Errorf("费用累计金额超出可计算范围")
	}
	rounded := round2(sum)
	if math.IsNaN(rounded) || math.IsInf(rounded, 0) {
		return 0, fmt.Errorf("费用累计金额超出可计算范围")
	}
	return rounded, nil
}

func logTenantFeeAudit(db *gorm.DB, c *gin.Context, action string, item *TenantFeeItem) {
	detail, _ := json.Marshal(tenantFeeAuditDetail{
		TenantID: item.TenantID, LedgerID: item.LedgerID, ItemID: item.ID,
		FeeKey: item.FeeKey, Name: item.Name, Amount: item.Amount, Result: "success",
		Direction: item.Direction,
	})
	audit.Log(db, c, action, "tenant_fee_item", item.ID, string(detail))
}

// tenantFeeInWindow 判断账期是否落在特殊费用的含边界窗口内。
func tenantFeeInWindow(item TenantFeeItem, period string) bool {
	if item.StartPeriod != "" && period < item.StartPeriod {
		return false
	}
	if item.EndPeriod != "" && period > item.EndPeriod {
		return false
	}
	return true
}

func tenantFeeWindowText(item TenantFeeItem) string {
	switch {
	case item.StartPeriod == "" && item.EndPeriod == "":
		return ""
	case item.StartPeriod == "":
		return "截至 " + item.EndPeriod
	case item.EndPeriod == "":
		return item.StartPeriod + " 起"
	default:
		return item.StartPeriod + " ~ " + item.EndPeriod
	}
}

// tenantSpecialBillItems 返回目标账期实际覆盖租户的特殊费用明细，以及所有被
// 租户特殊费用占用的 key。占用 key 即使停用或在窗口外，也要抑制同名台账默认
// 项目；其他台账默认项目继续保留，实现“追加、同名才覆盖”。
func tenantSpecialBillItems(db *gorm.DB, room *Room, period string) ([]BillItem, float64, map[string]bool, error) {
	tenants, err := billPeriodTenantsChecked(db, room, period)
	if err != nil {
		return nil, 0, nil, err
	}
	return tenantSpecialBillItemsForTenants(db, room, period, tenants)
}

func billPeriodTenantsChecked(db *gorm.DB, room *Room, period string) ([]Tenant, error) {
	if db == nil || room == nil {
		return nil, fmt.Errorf("查询账期租户失败：缺少数据库或房源")
	}
	tenants := billPeriodTenants(db, room, &Bill{RoomID: room.ID, LedgerID: room.LedgerID, Period: period})
	if tenants == nil {
		return nil, fmt.Errorf("查询账期租户失败")
	}
	return tenants, nil
}

// billExcludedFeesForTenants 与 effectiveRoomExcludedFees 的“第一个显式设置”
// 规则一致，但只使用目标账期重叠的租户，避免当前在租户污染历史账单。
func billExcludedFeesForTenants(tenants []Tenant) []string {
	for _, tenant := range tenants {
		if len(tenant.ExcludedFees) == 0 {
			continue
		}
		keys := normalizeExcludedFeeKeys(tenant.ExcludedFees)
		sort.Strings(keys)
		return keys
	}
	return nil
}

func tenantSpecialBillItemsForTenants(db *gorm.DB, room *Room, period string, tenants []Tenant) ([]BillItem, float64, map[string]bool, error) {
	overrideKeys := make(map[string]bool)
	if db == nil || room == nil {
		return nil, 0, nil, fmt.Errorf("查询租户特殊费用失败：缺少数据库或房源")
	}
	if !db.Migrator().HasTable(&TenantFeeItem{}) {
		return nil, 0, nil, fmt.Errorf("查询租户特殊费用失败：费用表不存在")
	}
	if len(tenants) == 0 {
		return nil, 0, overrideKeys, nil
	}
	tenantIDs := make([]uint, 0, len(tenants))
	for _, tenant := range tenants {
		tenantIDs = append(tenantIDs, tenant.ID)
	}
	fees := make([]TenantFeeItem, 0)
	if err := db.Where("org_id = ? AND tenant_id IN ?", room.LedgerID, tenantIDs).
		Order("tenant_id ASC, sort ASC, id ASC").Find(&fees).Error; err != nil {
		logger.Error("query tenant special fees room=%d ledger=%d period=%s: %v", room.ID, room.LedgerID, period, err)
		return nil, 0, nil, fmt.Errorf("查询租户特殊费用失败")
	}
	if len(fees) == 0 {
		return nil, 0, overrideKeys, nil
	}

	// 同房重叠租户出现同名 key 时无法只凭登记顺序决定金额，必须显式失败。
	seenTenant := make(map[string]uint, len(fees))
	for _, fee := range fees {
		if previous, exists := seenTenant[fee.FeeKey]; exists {
			return nil, 0, nil, &tenantFeeBusinessError{message: fmt.Sprintf(
				"同房重叠租户的特殊费用标识冲突：%s（租户 #%d 与 #%d），请先统一", fee.FeeKey, previous, fee.TenantID,
			)}
		}
		seenTenant[fee.FeeKey] = fee.TenantID
	}

	items := make([]BillItem, 0, len(fees))
	excluded := excludedFeeSet(billExcludedFeesForTenants(tenants))
	builtinDepositTenants := make(map[uint]bool, len(tenants))
	for _, tenant := range tenants {
		if tenant.Deposit > 0 {
			builtinDepositTenants[tenant.ID] = true
		}
	}
	lastByKey, err := customItemLastPeriods(db, room)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("查询费用收费历史失败")
	}
	var extra float64
	for _, fee := range fees {
		overrideKeys[fee.FeeKey] = true
		if isDepositLikeFeeName(fee.Name) && (builtinDepositTenants[fee.TenantID] || strings.TrimSpace(lastByKey[fee.FeeKey]) != "") {
			continue
		}
		if excluded[fee.FeeKey] || !fee.Enabled || !tenantFeeInWindow(fee, period) {
			continue
		}
		months := cycleMonths(fee.Cycle)
		if months > 1 && !customItemAnchorDue(lastByKey, fee.FeeKey, period, months) {
			continue
		}
		amount, err := feeChargeAmount(fee.Amount, months)
		if err != nil {
			return nil, 0, nil, fmt.Errorf("租户特殊费用 %s 金额无效：%w", fee.FeeKey, err)
		}
		if amount == 0 {
			continue
		}
		if strings.ToLower(strings.TrimSpace(fee.Direction)) == billExtraDirectionSubtract {
			amount = -amount
		}
		covered := coveredPeriodText(period, fee.Cycle)
		detail := coveredItemDetail(covered, months, "租户特殊费用")
		if window := tenantFeeWindowText(fee); window != "" {
			detail += " · 仅 " + window + " 收取"
		}
		if amount < 0 {
			detail += " · 减项抵扣"
		}
		hidden := fee.ReceiptHidden
		items = append(items, BillItem{FeeKey: fee.FeeKey, Name: fee.Name, Kind: feeKindFixed, Amount: amount, Cycle: fee.Cycle, Detail: detail, ReceiptHidden: &hidden})
		extra, err = addFeeAmount(extra, amount)
		if err != nil {
			return nil, 0, nil, fmt.Errorf("租户特殊费用累计金额无效：%w", err)
		}
	}
	return items, extra, overrideKeys, nil
}
