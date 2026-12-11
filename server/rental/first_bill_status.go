// first_bill_status.go — 租户首期账单状态与手动生成建议。
package rental

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	firstBillStatusGenerated = "generated"
	firstBillStatusMissing   = "missing"
	firstBillStatusConflict  = "conflict"
)

// firstBillStatusSuggestion 是前端打开「生成首期账单」弹窗时可直接回填的建议值。
// 覆盖区间与手动开票使用同一套锚点/周期计算，避免建议与实际落账口径不一致。
type firstBillStatusSuggestion struct {
	Period           string `json:"period"`
	CoverageStart    string `json:"coverage_start"`
	CoverageEnd      string `json:"coverage_end"`
	CalculationMode  string `json:"calculation_mode"`
	PayCycle         string `json:"pay_cycle"`
	BillingAnchorDay int    `json:"billing_anchor_day"`
	CycleBilling     bool   `json:"cycle_billing"`
}

// firstBillStatusResponse 是首期账单状态接口的出参。Bill 在 missing 时为 null；
// conflict 时返回占据该账期的已有账单，便于前端直接跳转查看。
type firstBillStatusResponse struct {
	TenantID  uint                      `json:"tenant_id"`
	RoomID    uint                      `json:"room_id"`
	Period    string                    `json:"period"`
	Status    string                    `json:"status"`
	Bill      *Bill                     `json:"bill"`
	Message   string                    `json:"message"`
	Suggested firstBillStatusSuggestion `json:"suggested"`
}

// handleFirstBillStatus 查询某租户在指定账期的首期账单状态。period 省略时取
// 入住日期所在月；账期格式非法直接拒绝，避免把脏参数带进建议计算。
func handleFirstBillStatus(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		// 路由门禁之外再按租户所属台账复核账单查看权，确保未来复用 handler
		// 或调整路由时不会退化成“仅有租户权限即可读取账单状态”。
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleBills, PermView) {
			return
		}

		period := strings.TrimSpace(c.Query("period"))
		if period == "" {
			period = firstBillPeriod(tenant.MoveInDate)
		}
		if !isValidPeriod(period) {
			response.ErrorBadRequest(c, "账期格式应为 YYYY-MM")
			return
		}

		// 租户与房源必须同台账；脏数据或跨台账 ID 一律按不存在处理。
		var room Room
		if err := db.Where("id = ? AND org_id = ?", tenant.RoomID, tenant.LedgerID).First(&room).Error; err != nil {
			response.ErrorNotFound(c, "房源不存在")
			return
		}

		// 同房同台账同账期最多一张账单。这里必须显式限定 org_id：另一个台账
		// 即使存在同房号/同账期账单，也不能把当前租户误判成已生成或冲突。
		var bill Bill
		err := db.Where("room_id = ? AND period = ? AND org_id = ?", room.ID, period, room.LedgerID).First(&bill).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrorInternal(c, "查询首期账单失败")
			return
		}

		status := firstBillStatusMissing
		message := "该账期尚未生成账单，可按建议生成首期账单"
		var billPtr *Bill
		if err == nil {
			billPtr = &bill
			tenantName := strings.TrimSpace(tenant.Name)
			matched := false
			if tenantName != "" {
				// 同房多租户的账单抬头用「、」连接；兼容逗号/斜线和空白
				// 分隔的存量数据。按完整姓名匹配，避免「李」误命中「李四」。
				names := strings.FieldsFunc(bill.TenantName, func(r rune) bool {
					return r == '、' || r == '，' || r == ',' || r == '/' || unicode.IsSpace(r)
				})
				for _, name := range names {
					if strings.TrimSpace(name) == tenantName {
						matched = true
						break
					}
				}
			}
			if matched {
				status = firstBillStatusGenerated
				message = "该账期账单已生成"
			} else {
				status = firstBillStatusConflict
				existingName := strings.TrimSpace(bill.TenantName)
				if existingName == "" {
					existingName = "其他租户"
				}
				message = fmt.Sprintf("该房间 %s 期已有账单，租户为「%s」，与当前租户「%s」不一致", period, existingName, tenant.Name)
			}
		}

		// 建议值复用房间生效计费配置；当前租户显式设置的周期/锚点优先，
		// 避免多人同房时始终跟随第一位租户的设置。
		cfg := effectiveRoomBilling(db, &room)
		if cycle := parsePayCycle(tenant.PayCycle); cycle != "" {
			cfg.PayCycle = cycle
		}
		if tenant.BillingAnchorDay >= 1 {
			cfg.AnchorDay = anchorDayClamp(tenant.BillingAnchorDay)
		}
		if tenant.CycleBilling {
			cfg.CycleBilling = true
		}
		draft := &Bill{
			Period:           period,
			BillingAnchorDay: cfg.AnchorDay,
			PayCycle:         cfg.PayCycle,
			CycleBilling:     cfg.CycleBilling,
			CalculationMode:  calculationModeAuto,
		}
		coverageStart, coverageEnd := defaultBillCoverage(db, &room, draft, period)
		draft.CoverageStart, draft.CoverageEnd = coverageStart, coverageEnd
		// 与 newBillFromRoom 一致：首期入住日不在锚点上时，按真实入住日收窄，
		// 否则前端把建议区间原样提交会收到入住日之前的账单。
		if cfg.AnchorDay > 1 {
			applyOccupancyCoverage(db, &room, draft, coverageStart, coverageEnd)
		}

		response.Success(c, firstBillStatusResponse{
			TenantID: tenant.ID,
			RoomID:   room.ID,
			Period:   period,
			Status:   status,
			Bill:     billPtr,
			Message:  message,
			Suggested: firstBillStatusSuggestion{
				Period:           period,
				CoverageStart:    draft.CoverageStart,
				CoverageEnd:      draft.CoverageEnd,
				CalculationMode:  calculationModeAuto,
				PayCycle:         cfg.PayCycle,
				BillingAnchorDay: cfg.AnchorDay,
				CycleBilling:     cfg.CycleBilling,
			},
		})
	}
}
