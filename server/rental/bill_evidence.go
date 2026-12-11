package rental

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"smallgo/server/logger"
	"smallgo/server/sysconfig"

	"gorm.io/gorm"
)

const (
	billStatementConfigKey = "rental_bill_statement"
	maxBillStatementRunes  = 500
	maxBillTenantContacts  = 20
)

// populateBillEvidence 在标准建账链中捕获居住人联系信息快照。
//
// 只读同台账、同房源的在租租户（最多 20 人）；已经没有在租租户时，退回
// 居住区间与账单覆盖区间相交的最近一名租户。CSV 导入不经过标准建账链，
// 因此不会把文件里的租户名误变成一份凭空捏造的联系人证据。
func populateBillEvidence(db *gorm.DB, bill *Bill) {
	if db == nil || bill == nil || len(bill.TenantContacts) > 0 {
		return
	}

	tenants := activeRoomTenants(db, bill.RoomID, &bill.LedgerID)
	if len(tenants) == 0 {
		tenants = billEvidenceFallbackTenants(db, bill)
	}
	if len(tenants) > maxBillTenantContacts {
		tenants = tenants[:maxBillTenantContacts]
	}

	contacts := make([]BillTenantContact, 0, len(tenants))
	for _, tenant := range tenants {
		name := strings.TrimSpace(tenant.Name)
		phone := strings.TrimSpace(tenant.Phone)
		maskedID := maskEvidenceIDCard(tenant.IDCard)
		if name == "" && phone == "" && maskedID == "" {
			continue
		}
		contacts = append(contacts, BillTenantContact{
			TenantID:     tenant.ID,
			Name:         name,
			Phone:        phone,
			IDCardMasked: maskedID,
		})
	}
	if len(contacts) > 0 {
		bill.TenantContacts = contacts
	}
}

// billEvidenceFallbackTenants 返回与账单账期相交的最近租户。
// 优先使用账单已经算好的精确覆盖区间；老数据没有覆盖日期时退回自然月。
func billEvidenceFallbackTenants(db *gorm.DB, bill *Bill) []Tenant {
	if bill.RoomID == 0 {
		return nil
	}
	start := strings.TrimSpace(bill.CoverageStart)
	end := strings.TrimSpace(bill.CoverageEnd)
	if start == "" {
		start = coverageStartFromPeriod(bill.Period)
	}
	if end == "" {
		end = coverageEndFromPeriod(bill.Period)
	}
	if start == "" || end == "" {
		return nil
	}

	q := db.Where("room_id = ?", bill.RoomID)
	if ledgerColumnReady(db, "tenants") {
		q = q.Where("org_id = ?", bill.LedgerID)
	}
	q = q.Where("(move_in_date = '' OR move_in_date <= ?) AND (move_out_date = '' OR move_out_date >= ?)", end, start)
	q = q.Order("move_in_date DESC, id DESC").Limit(1)

	tenants := make([]Tenant, 0, 1)
	if err := q.Find(&tenants).Error; err != nil {
		logger.Error("rental: 查询账单居住人证据失败 bill=%d room=%d: %v", bill.ID, bill.RoomID, err)
		return nil
	}
	return tenants
}

// maskEvidenceIDCard 只输出脱敏证件号。短于 11 位时全部打码，避免异常数据
// 把完整值原样带进新字段；已经脱敏的值再次处理仍保持脱敏形态。
func maskEvidenceIDCard(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	r := []rune(id)
	if len(r) <= 10 {
		return strings.Repeat("*", len(r))
	}
	return string(r[:6]) + strings.Repeat("*", len(r)-10) + string(r[len(r)-4:])
}

// sanitizeBillTenantContacts 在写入和读出前都做一次兜底：即使历史脏数据或
// 外部调用把完整证件号塞进 id_card_masked，也绝不让它从 API/TXT 原样透出。
func sanitizeBillTenantContacts(in []BillTenantContact) []BillTenantContact {
	if len(in) == 0 {
		return nil
	}
	out := make([]BillTenantContact, 0, len(in))
	for _, contact := range in {
		contact.Name = strings.TrimSpace(contact.Name)
		contact.Phone = strings.TrimSpace(contact.Phone)
		contact.IDCardMasked = maskEvidenceIDCard(contact.IDCardMasked)
		if contact.TenantID == 0 && contact.Name == "" && contact.Phone == "" && contact.IDCardMasked == "" {
			continue
		}
		out = append(out, contact)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// tenantContactsForPortal 只保留当前租户本人的联系信息；同房其他租户的姓名、
// 电话和证件脱敏值都不能出现在租户门户响应里。
func tenantContactsForPortal(in []BillTenantContact, tenantID uint) []BillTenantContact {
	if tenantID == 0 || len(in) == 0 {
		return nil
	}
	out := make([]BillTenantContact, 0, 1)
	for _, contact := range in {
		if contact.TenantID == tenantID {
			out = append(out, contact)
		}
	}
	return sanitizeBillTenantContacts(out)
}

// prepareBillEvidenceBeforeCreate 在标准账单创建前补齐声明与联系人快照。
// 覆盖区间非空是标准建账链的标记；CSV 导入不写覆盖区间，故不会在这里补造
// 联系人或套用当前声明。Statement 非空时视为账单级显式覆盖，保留调用方给出的值。
func prepareBillEvidenceBeforeCreate(db *gorm.DB, bill *Bill) {
	if db == nil || bill == nil {
		return
	}
	standardBill := strings.TrimSpace(bill.CoverageStart) != "" || strings.TrimSpace(bill.CoverageEnd) != ""
	if len(bill.TenantContacts) == 0 && standardBill {
		populateBillEvidence(db, bill)
	}
	bill.TenantContacts = sanitizeBillTenantContacts(bill.TenantContacts)
	if strings.TrimSpace(bill.Statement) == "" && standardBill {
		statementUserID := bill.UserID
		if statementUserID == 0 && bill.RoomID != 0 {
			var room Room
			q := db.Select("id", "user_id").Where("id = ?", bill.RoomID)
			if ledgerColumnReady(db, "rooms") {
				q = q.Where("org_id = ?", bill.LedgerID)
			}
			if err := q.First(&room).Error; err == nil {
				statementUserID = room.UserID
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				logger.Error("rental: 查询自动开单声明归属失败 bill=%d room=%d: %v", bill.ID, bill.RoomID, err)
			}
		}
		if statementUserID != 0 {
			bill.Statement = loadBillStatement(db, statementUserID)
		}
	}
}

// BeforeSave 保证后续更新也不能把完整证件号写进联系人快照。
func (b *Bill) BeforeSave(tx *gorm.DB) error {
	if b != nil {
		b.TenantContacts = sanitizeBillTenantContacts(b.TenantContacts)
	}
	return nil
}

// AfterFind 对历史脏数据做读取兜底，完整证件号不会从任何 Bill API 透出。
func (b *Bill) AfterFind(tx *gorm.DB) error {
	if b != nil {
		b.TenantContacts = sanitizeBillTenantContacts(b.TenantContacts)
	}
	return nil
}

// filterBillTenantContactsForViewer 按账单所属台账的租户模块权限脱敏联系人快照。
// 账单权限与租户权限相互独立：只有账单查看权的成员可以看到金额与单据，但不能
// 借账单详情、预览或收据接口读取居住人姓名、电话和证件信息。
func filterBillTenantContactsForViewer(db *gorm.DB, userID uint, bill *Bill) {
	if db == nil || bill == nil || len(bill.TenantContacts) == 0 {
		return
	}
	if permRank[ledgerPerms(db, userID, bill.LedgerID)[ModuleTenants]] >= permRank[PermView] {
		return
	}
	bill.TenantContacts = nil
}

// normalizeBillStatement 校验用户级声明与账单级覆盖共用的文本口径。
func normalizeBillStatement(in string) (string, error) {
	statement := strings.ReplaceAll(in, "\r\n", "\n")
	statement = strings.ReplaceAll(statement, "\r", "\n")
	statement = strings.TrimSpace(statement)
	if utf8.RuneCountInString(statement) > maxBillStatementRunes {
		return "", errors.New("书面声明不能超过 500 字")
	}
	for _, r := range statement {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", errors.New("书面声明不能包含控制字符")
		}
	}
	return statement, nil
}

// loadBillStatement 读取当前用户的默认声明；缺失或损坏时保持空值，老账单
// 与未配置声明的用户行为完全不变。
func loadBillStatement(db *gorm.DB, userID uint) string {
	if db == nil || userID == 0 {
		return ""
	}
	raw, err := sysconfig.GetConfig(db, billStatementConfigKey, userID)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.Error("rental: 读取账单声明失败 user=%d: %v", userID, err)
		}
		return ""
	}
	statement, err := normalizeBillStatement(raw)
	if err != nil {
		logger.Warn("rental: 账单声明配置无效 user=%d: %v", userID, err)
		return ""
	}
	return statement
}
