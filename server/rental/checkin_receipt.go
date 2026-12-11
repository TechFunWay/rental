// checkin_receipt.go — 入住押金单与入住收据的只读数据接口。
package rental

import (
	"errors"
	"strings"

	"smallgo/server/logger"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// checkinReceiptTenant 是入住单据使用的租户快照。证件号只返回脱敏值，
// 完整身份证号仍留在受权限保护的租户档案中，不进入打印/分享数据。
type checkinReceiptTenant struct {
	ID           uint          `json:"id"`
	Name         string        `json:"name"`
	Phone        string        `json:"phone"`
	IDCardMasked string        `json:"id_card_masked"`
	MoveInDate   string        `json:"move_in_date"`
	LeaseEndDate string        `json:"lease_end_date"`
	Deposit      float64       `json:"deposit"`
	DepositItems []DepositItem `json:"deposit_items"`
}

type checkinReceiptRoom struct {
	ID          uint    `json:"id"`
	RoomNo      string  `json:"room_no"`
	RoomLabel   string  `json:"room_label"`
	DefaultRent float64 `json:"default_rent"`
	Address     string  `json:"address"`
}

type checkinReceiptProperty struct {
	Name    string `json:"name"`
	Contact string `json:"contact"`
	Note    string `json:"note"`
}

type checkinReceiptLedger struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type checkinReceiptPayload struct {
	Tenant    checkinReceiptTenant   `json:"tenant"`
	Room      checkinReceiptRoom     `json:"room"`
	Property  checkinReceiptProperty `json:"property"`
	Ledger    checkinReceiptLedger   `json:"ledger"`
	FirstBill *Bill                  `json:"first_bill"`
	Items     []gin.H                `json:"items"`
}

// setupCheckinReceiptRoutes 由 setupTenantRoutes 调用。接口同时需要租户与
// 账单查看权；路由先做租户模块的并集准入，handler 再按对象所属台账复核两项权限。
func setupCheckinReceiptRoutes(api *gin.RouterGroup, db *gorm.DB) {
	view := requireModule(db, ModuleTenants, PermView)
	api.GET("/rental/tenants/:id/checkin-receipt", view, handleCheckinReceipt(db))
}

func handleCheckinReceipt(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermView) ||
			!requireLedgerWrite(db, c, tenant.LedgerID, ModuleBills, PermView) {
			return
		}

		var room Room
		if err := db.Where("id = ? AND org_id = ?", tenant.RoomID, tenant.LedgerID).First(&room).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrorNotFound(c, "房源不存在")
			} else {
				logger.Error("rental: 入住单据读取房源失败 tenant=%d: %v", tenant.ID, err)
				response.ErrorInternal(c, "读取房源失败")
			}
			return
		}

		var ledger Ledger
		ledgerName := ""
		if err := db.Select("id, name").First(&ledger, tenant.LedgerID).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				logger.Error("rental: 入住单据读取台账失败 tenant=%d: %v", tenant.ID, err)
				response.ErrorInternal(c, "读取台账失败")
				return
			}
		} else {
			ledgerName = ledger.Name
		}

		bill, err := loadCheckinFirstBill(db, tenant)
		if err != nil {
			logger.Error("rental: 入住单据查询首期账单失败 tenant=%d: %v", tenant.ID, err)
			response.ErrorInternal(c, "查询首期账单失败")
			return
		}
		items := make([]gin.H, 0)
		if bill != nil {
			items = billItemRows(db, c, bill)
		}

		name, contact, note := receiptHeaderFor(db, tenant.LedgerID)
		response.Success(c, checkinReceiptPayload{
			Tenant: checkinReceiptTenant{
				ID: tenant.ID, Name: tenant.Name, Phone: tenant.Phone,
				IDCardMasked: maskEvidenceIDCard(tenant.IDCard), MoveInDate: tenant.MoveInDate,
				LeaseEndDate: tenant.LeaseEndDate, Deposit: round2(tenant.Deposit),
				DepositItems: append([]DepositItem(nil), tenant.DepositItems...),
			},
			Room: checkinReceiptRoom{
				ID: room.ID, RoomNo: room.RoomNo, RoomLabel: roomLocationLabel(room),
				// 没有首期账单时，前端用 room.default_rent 展示租金；这里必须
				// 返回该租户的生效月租，显式 0 也不能回落房源默认。
				DefaultRent: round2(effectiveTenantRent(tenant, &room)), Address: room.Address,
			},
			Property:  checkinReceiptProperty{Name: name, Contact: contact, Note: note},
			Ledger:    checkinReceiptLedger{ID: tenant.LedgerID, Name: ledgerName},
			FirstBill: bill,
			Items:     items,
		})
	}
}

// loadCheckinFirstBill 返回该租户入住所在月及之后的第一张账单。
// 优先信任账单快照里的 tenant_id；老单没有归属时才按“精确姓名 + 租期重叠”
// 匹配。不能再使用 LIKE 子串，否则“张三”会误拿“张三丰”或“张三、家属”的账单。
func loadCheckinFirstBill(db *gorm.DB, tenant *Tenant) (*Bill, error) {
	moveIn := strings.TrimSpace(tenant.MoveInDate)
	baseQuery := func() *gorm.DB {
		q := db.Where("room_id = ? AND org_id = ?", tenant.RoomID, tenant.LedgerID)
		if len(moveIn) >= 7 && isValidPeriod(moveIn[:7]) {
			q = q.Where("period >= ?", moveIn[:7])
		}
		return q
	}
	var bill Bill
	if err := baseQuery().Where("tenant_id = ?", tenant.ID).Order("period ASC, id ASC").First(&bill).Error; err == nil {
		return &bill, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	name := strings.TrimSpace(tenant.Name)
	if name == "" {
		return nil, nil
	}
	bills := make([]Bill, 0)
	if err := baseQuery().Where("tenant_name = ?", name).Order("period ASC, id ASC").Find(&bills).Error; err != nil {
		return nil, err
	}
	for i := range bills {
		if checkinTenantMatchesBill(tenant, &bills[i]) {
			return &bills[i], nil
		}
	}
	return nil, nil
}

// checkinTenantMatchesBill 在老账单没有 tenant_id 时兜底：姓名必须精确匹配，
// 且账单覆盖区间要与租户实际租期重叠，不能把同一姓名在别的租期开的账串进来。
func checkinTenantMatchesBill(tenant *Tenant, bill *Bill) bool {
	if tenant == nil || bill == nil || !tenantOverlaps(tenant, coverageStartOf(*bill), coverageEndOf(*bill)) {
		return false
	}
	leaseEnd := normalizeDate(tenant.MoveOutDate)
	if leaseEnd == "" {
		leaseEnd = normalizeDate(tenant.LeaseEndDate)
	}
	return leaseEnd == "" || leaseEnd >= coverageStartOf(*bill)
}
