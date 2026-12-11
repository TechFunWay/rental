package rental

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func overrideFloat(v float64) *float64 { return &v }

func TestTenantBillingOverridePrecedenceAndExplicitZero(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("BO01", 1000, 0)
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	room.DefaultSanitationFee = 20
	room.DefaultManagementFee = 30
	room.ElecPrice = 0.8
	room.GasPrice = 2.5
	room.ElecTou = true
	room.ElecPeakPrice = 1.1
	room.ElecValleyPrice = 0.4
	if err := env.db.Save(&room).Error; err != nil {
		t.Fatal(err)
	}

	tenantID := env.seedTenant(roomID, "覆盖租户")
	w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d", tenantID), map[string]interface{}{
		"room_id": roomID, "name": "覆盖租户",
		"rent_override": 1200, "sanitation_fee_override": 0, "management_fee_override": 45,
		"elec_price_override": 0, "gas_price_override": 3,
		"elec_peak_price_override": 0, "elec_valley_price_override": 0.5,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update tenant overrides: %d %s", w.Code, w.Body.String())
	}

	w = env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-09"})
	if w.Code != http.StatusOK {
		t.Fatalf("generate: %d %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.TenantID != tenantID {
		t.Fatalf("bill tenant_id = %d, want %d", bill.TenantID, tenantID)
	}
	if bill.Rent != 1200 || bill.SanitationFee != 0 || bill.ManagementFee != 45 {
		t.Fatalf("fixed fees = rent %v sanitation %v management %v", bill.Rent, bill.SanitationFee, bill.ManagementFee)
	}
	if bill.ElecPrice != 0 || bill.GasPrice != 3 || bill.ElecPeakPrice != 0 || bill.ElecValleyPrice != 0.5 {
		t.Fatalf("unit prices = elec %v gas %v peak %v valley %v", bill.ElecPrice, bill.GasPrice, bill.ElecPeakPrice, bill.ElecValleyPrice)
	}
}

func TestTenantBillingOverrideFallsBackToRoomDefaults(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("BO02", 1000, 0)
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	room.DefaultSanitationFee = 20
	room.DefaultManagementFee = 30
	room.ElecPrice = 0.8
	room.GasPrice = 2.5
	if err := env.db.Save(&room).Error; err != nil {
		t.Fatal(err)
	}
	env.seedTenant(roomID, "继承租户")
	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-09"})
	if w.Code != http.StatusOK {
		t.Fatalf("generate: %d %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.Rent != 1000 || bill.SanitationFee != 20 || bill.ManagementFee != 30 || bill.ElecPrice != 0.8 || bill.GasPrice != 2.5 {
		t.Fatalf("fallback bill = %+v", bill)
	}
}

func TestBillExplicitFeesOverrideTenantBilling(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("BO03", 1000, 0)
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	room.ElecTou = true
	if err := env.db.Save(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenantID := env.seedTenant(roomID, "显式账单租户")
	w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d", tenantID), map[string]interface{}{
		"room_id": roomID, "name": "显式账单租户",
		"rent_override": 1200, "sanitation_fee_override": 25, "management_fee_override": 35,
		"elec_price_override": 0.9, "gas_price_override": 3.2,
		"elec_peak_price_override": 1.2, "elec_valley_price_override": 0.5,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update tenant: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": roomID, "period": "2026-09",
		"rent": 900, "sanitation_fee": 0, "management_fee": 5,
		"elec_price": 0.7, "gas_price": 2,
		"elec_peak_price": 0.8, "elec_valley_price": 0.3,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create explicit bill: %d %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.Rent != 900 || bill.SanitationFee != 0 || bill.ManagementFee != 5 {
		t.Fatalf("explicit fixed fees = %+v", bill)
	}
	if bill.ElecPrice != 0.7 || bill.GasPrice != 2 || bill.ElecPeakPrice != 0.8 || bill.ElecValleyPrice != 0.3 {
		t.Fatalf("explicit unit prices = %+v", bill)
	}
}

func TestTenantBillingOverrideOldClientAndNullSemantics(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("BO04", 1000, 0)
	tenantID := env.seedTenant(roomID, "兼容租户")
	path := fmt.Sprintf("/api/rental/tenants/%d", tenantID)

	w := env.do(http.MethodPut, path, map[string]interface{}{
		"room_id": roomID, "name": "兼容租户", "rent_override": 1200, "elec_price_override": 0,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("set overrides: %d %s", w.Code, w.Body.String())
	}
	// 旧客户端只传原有字段：override 字段 omitted，必须保留。
	w = env.do(http.MethodPut, path, map[string]interface{}{"room_id": roomID, "name": "兼容租户"})
	if w.Code != http.StatusOK {
		t.Fatalf("old client update: %d %s", w.Code, w.Body.String())
	}
	var tenant Tenant
	if err := env.db.First(&tenant, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if tenant.RentOverride == nil || *tenant.RentOverride != 1200 || tenant.ElecPriceOverride == nil || *tenant.ElecPriceOverride != 0 {
		t.Fatalf("omitted overrides were cleared: %+v", tenant)
	}

	// 显式 null 清除覆盖。
	w = env.do(http.MethodPut, path, map[string]interface{}{
		"room_id": roomID, "name": "兼容租户", "rent_override": nil, "elec_price_override": nil,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("clear overrides: %d %s", w.Code, w.Body.String())
	}
	if err := env.db.First(&tenant, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if tenant.RentOverride != nil || tenant.ElecPriceOverride != nil {
		t.Fatalf("null did not clear overrides: %+v", tenant)
	}

	// 显式 0 是有效值，不能被当成未设置。
	w = env.do(http.MethodPut, path, map[string]interface{}{
		"room_id": roomID, "name": "兼容租户", "rent_override": 0,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("set zero override: %d %s", w.Code, w.Body.String())
	}
	if err := env.db.First(&tenant, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if tenant.RentOverride == nil || *tenant.RentOverride != 0 {
		t.Fatalf("explicit zero override = %v", tenant.RentOverride)
	}
}

func TestTenantBillingOverrideConflictReturnsBadRequest(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("BO05", 1000, 0)
	first := env.seedTenant(roomID, "甲")
	w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d", first), map[string]interface{}{
		"room_id": roomID, "name": "甲", "rent_override": 1000,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("set first override: %d %s", w.Code, w.Body.String())
	}
	// 登记第二名同租户时就能明确拒绝，不能等开账后静默取第一个人。
	w = env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "乙", "rent_override": 1100,
	})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "租金覆盖冲突") {
		t.Fatalf("conflicting tenant create = %d %s", w.Code, w.Body.String())
	}

	// 模拟旧数据/并发写入留下的冲突状态：账单生成与预览都必须返回 400。
	if err := env.db.Create(&Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
		Name: "乙", Active: true, RentOverride: overrideFloat(1100),
	}).Error; err != nil {
		t.Fatal(err)
	}
	w = env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-09"})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "租金覆盖冲突") {
		t.Fatalf("conflicting generate = %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, "/api/rental/bills/preview", map[string]interface{}{"room_id": roomID, "period": "2026-09"})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "租金覆盖冲突") {
		t.Fatalf("conflicting preview = %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{"room_id": roomID, "period": "2026-09"})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "租金覆盖冲突") {
		t.Fatalf("conflicting create = %d %s", w.Code, w.Body.String())
	}
	var count int64
	if err := env.db.Model(&Bill{}).Where("room_id = ?", roomID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("conflicting bills created = %d, want 0", count)
	}
}

func TestTenantBillingOverrideSameValueAllowedForRoommates(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("BO06", 1000, 0)
	for _, name := range []string{"甲", "乙"} {
		if err := env.db.Create(&Tenant{
			UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
			Name: name, Active: true, RentOverride: overrideFloat(1000),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-09"})
	if w.Code != http.StatusOK {
		t.Fatalf("same-value roommates generate = %d %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.Rent != 1000 || bill.TenantID != 0 {
		t.Fatalf("ambiguous roommate bill = rent %v tenant_id %d", bill.Rent, bill.TenantID)
	}
}

func TestTenantRenewUsesExistingOverrideAndKeepsRoomDefault(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("BO07", 1000, 0)
	tenantID := env.seedTenant(roomID, "续租租户")
	w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d", tenantID), map[string]interface{}{
		"room_id": roomID, "name": "续租租户", "rent_override": 1200,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("set override: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/renew", tenantID), map[string]interface{}{
		"months": 12, "rent": 1300,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("renew: %d %s", w.Code, w.Body.String())
	}
	renewal := field(t, decodeBody(t, w), "data", "renewal").(map[string]interface{})
	if num(renewal["rent_before"]) != 1200 || num(renewal["rent_after"]) != 1300 {
		t.Fatalf("renewal rent snapshot = %v", renewal)
	}
	var tenant Tenant
	if err := env.db.First(&tenant, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if tenant.RentOverride == nil || *tenant.RentOverride != 1300 {
		t.Fatalf("renewed rent_override = %v", tenant.RentOverride)
	}
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	if room.DefaultRent != 1000 {
		t.Fatalf("room default rent changed to %v", room.DefaultRent)
	}
}

func TestCheckinReceiptUsesTenantRentOverrideWithoutBill(t *testing.T) {
	for _, tc := range []struct {
		name string
		rent float64
	}{
		{name: "zero", rent: 0},
		{name: "custom", rent: 1250},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupEnv(t)
			roomID := env.seedRoom("BO08-"+tc.name, 1000, 0)
			tenantID := env.seedTenant(roomID, "入住租户")
			w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d", tenantID), map[string]interface{}{
				"room_id": roomID, "name": "入住租户", "rent_override": tc.rent,
			})
			if w.Code != http.StatusOK {
				t.Fatalf("set override: %d %s", w.Code, w.Body.String())
			}
			w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/checkin-receipt", tenantID), nil)
			if w.Code != http.StatusOK {
				t.Fatalf("checkin receipt: %d %s", w.Code, w.Body.String())
			}
			data := field(t, decodeBody(t, w), "data").(map[string]interface{})
			if data["first_bill"] != nil {
				t.Fatalf("first_bill = %v, want nil", data["first_bill"])
			}
			room := data["room"].(map[string]interface{})
			if num(room["default_rent"]) != tc.rent {
				t.Fatalf("receipt rent = %v, want %v", room["default_rent"], tc.rent)
			}
		})
	}
}

func TestBillCreateSnapshotsTenantReceiptSettings(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("BO09", 1000, 0)
	tenantID := env.seedTenant(roomID, "收据租户")
	settings := defaultReceiptSettings()
	settings.Fields["remark"] = false
	if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Update("receipt_settings", mustReceiptSettingsJSON(settings)).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-09"})
	if w.Code != http.StatusOK {
		t.Fatalf("generate: %d %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.ReceiptSettings == nil || bill.ReceiptSettings.Fields["remark"] {
		t.Fatalf("tenant receipt settings were not snapshotted: %+v", bill.ReceiptSettings)
	}
}
