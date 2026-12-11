package rental

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"smallgo/server/database"
)

func createBillingTestTenant(t *testing.T, env *testEnv, roomID uint, name string, extra map[string]interface{}) uint {
	t.Helper()
	payload := map[string]interface{}{"room_id": roomID, "name": name}
	for key, value := range extra {
		payload[key] = value
	}
	w := env.do(http.MethodPost, "/api/rental/tenants", payload)
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant %s: %d %s", name, w.Code, w.Body.String())
	}
	return uint(field(t, decodeBody(t, w), "data", "id").(float64))
}

func TestHistoricalBillUsesPeriodTenantNotCurrentActive(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("H01", 1000, 0)
	historicalID := createBillingTestTenant(t, env, roomID, "历史租户", map[string]interface{}{
		"move_in_date": "2025-01-01", "lease_end_date": "2025-12-31",
		"rent_override": 700, "deposit": 300, "phone": "13800000001",
	})
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout", historicalID),
		map[string]interface{}{"move_out_date": "2025-12-31"}); w.Code != http.StatusOK {
		t.Fatalf("checkout historical tenant: %d %s", w.Code, w.Body.String())
	}
	currentID := createBillingTestTenant(t, env, roomID, "当前租户", map[string]interface{}{
		"move_in_date": "2026-12-01", "rent_override": 1500, "deposit": 999, "phone": "13800000002",
	})

	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	bill, err := newBillFromRoomChecked(env.db, &room, "2025-06")
	if err != nil {
		t.Fatal(err)
	}
	if bill.TenantID != historicalID || bill.TenantName != "历史租户" {
		t.Fatalf("historical tenant snapshot = %d/%q, want %d/历史租户", bill.TenantID, bill.TenantName, historicalID)
	}
	if bill.Rent != 700 || bill.DepositFee != 300 {
		t.Fatalf("historical money snapshot rent=%v deposit=%v, want 700/300", bill.Rent, bill.DepositFee)
	}
	if len(bill.TenantContacts) != 1 || bill.TenantContacts[0].TenantID != historicalID || bill.TenantContacts[0].Phone != "13800000001" {
		t.Fatalf("historical contacts = %+v", bill.TenantContacts)
	}

	empty, err := newBillFromRoomChecked(env.db, &room, "2024-01")
	if err != nil {
		t.Fatal(err)
	}
	if empty.TenantID != 0 || empty.TenantName != "" || empty.Rent != 1000 || empty.DepositFee != 0 {
		t.Fatalf("unmatched period should use room defaults: %+v", empty)
	}
	if currentID == historicalID {
		t.Fatal("test tenants must be distinct")
	}
}

func TestBillPeriodTenantsUsesCoverageBeforePeriod(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("H02", 900, 0)
	first := Tenant{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Name: "上期租户",
		MoveInDate: "2026-01-01", MoveOutDate: "2026-06-30", Active: false}
	second := Tenant{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Name: "下期租户",
		MoveInDate: "2026-07-01", Active: true}
	if err := env.db.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}

	byPeriod := billPeriodTenants(env.db, &room, &Bill{RoomID: roomID, LedgerID: room.LedgerID, Period: "2026-06"})
	if len(byPeriod) != 1 || byPeriod[0].ID != first.ID {
		t.Fatalf("period tenants = %+v, want first only", byPeriod)
	}
	byCoverage := billPeriodTenants(env.db, &room, &Bill{
		RoomID: roomID, LedgerID: room.LedgerID, Period: "2026-06",
		CoverageStart: "2026-07-01", CoverageEnd: "2026-07-31",
	})
	if len(byCoverage) != 1 || byCoverage[0].ID != second.ID {
		t.Fatalf("coverage tenants = %+v, want second only", byCoverage)
	}
}

func TestTenantBillingConflictIgnoresInactiveTenant(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("H03", 1000, 0)
	inactiveID := createBillingTestTenant(t, env, roomID, "已退租租户", map[string]interface{}{
		"move_in_date": "2025-01-01", "rent_override": 2000,
	})
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout", inactiveID),
		map[string]interface{}{"move_out_date": "2025-12-31"}); w.Code != http.StatusOK {
		t.Fatalf("checkout: %d %s", w.Code, w.Body.String())
	}
	activeID := createBillingTestTenant(t, env, roomID, "在租租户", map[string]interface{}{
		"move_in_date": "2026-01-01", "rent_override": 1000,
	})

	update := func(id uint, rent int) *httptest.ResponseRecorder {
		return env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d", id), map[string]interface{}{
			"room_id": roomID, "name": "已退租租户", "move_in_date": "2025-01-01", "rent_override": rent,
		})
	}
	if w := update(inactiveID, 2500); w.Code != http.StatusOK {
		t.Fatalf("editing inactive tenant must not conflict with active tenant: %d %s", w.Code, w.Body.String())
	}
	createBillingTestTenant(t, env, roomID, "另一在租租户", map[string]interface{}{
		"move_in_date": "2026-01-01", "rent_override": 1000,
	})
	if w := update(activeID, 3000); w.Code != http.StatusBadRequest {
		t.Fatalf("active override conflict = %d, want 400: %s", w.Code, w.Body.String())
	}
}

func TestTenantBillingAndRenewalAuditSnapshots(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("H04", 1000, 0)
	tenantID := createBillingTestTenant(t, env, roomID, "审计租户", map[string]interface{}{
		"move_in_date": "2026-01-01", "lease_end_date": leaseDate(365), "rent_override": 1000,
	})

	loadAudit := func(action string) tenantBillingAuditDetail {
		t.Helper()
		var entry database.AuditLog
		if err := env.db.Where("action = ? AND target_type = ? AND target_id = ?", action, "tenant", tenantID).
			Order("id DESC").First(&entry).Error; err != nil {
			t.Fatalf("load audit %s: %v", action, err)
		}
		var detail tenantBillingAuditDetail
		if err := json.Unmarshal([]byte(entry.Detail), &detail); err != nil {
			t.Fatalf("decode audit %s: %v (%s)", action, err, entry.Detail)
		}
		return detail
	}
	created := loadAudit(tenantBillingCreateAuditAction)
	if created.TenantID != tenantID || created.Result != "success" || created.Before.RentOverride != nil ||
		created.After.RentOverride == nil || *created.After.RentOverride != 1000 {
		t.Fatalf("create audit = %+v", created)
	}

	if w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d", tenantID), map[string]interface{}{
		"room_id": roomID, "name": "审计租户", "move_in_date": "2026-01-01",
		"lease_end_date": leaseDate(365), "rent_override": 1200,
	}); w.Code != http.StatusOK {
		t.Fatalf("update tenant: %d %s", w.Code, w.Body.String())
	}
	updated := loadAudit(tenantBillingUpdateAuditAction)
	if updated.Result != "success" || updated.Before.RentOverride == nil || *updated.Before.RentOverride != 1000 ||
		updated.After.RentOverride == nil || *updated.After.RentOverride != 1200 {
		t.Fatalf("update audit = %+v", updated)
	}

	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/renew", tenantID),
		map[string]interface{}{"months": 12, "rent": 1800}); w.Code != http.StatusOK {
		t.Fatalf("renew tenant: %d %s", w.Code, w.Body.String())
	}
	renewed := loadAudit(tenantRenewalAuditAction)
	if renewed.Result != "success" || renewed.RenewalID == 0 || renewed.Months != 12 ||
		renewed.Before.RentOverride == nil || *renewed.Before.RentOverride != 1200 ||
		renewed.After.RentOverride == nil || *renewed.After.RentOverride != 1800 {
		t.Fatalf("renew audit = %+v", renewed)
	}
}

func TestTenantAndRoomDeleteCleanTenantFeeItems(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("H05", 800, 0)
	tenantID := createBillingTestTenant(t, env, roomID, "删除租户", nil)
	createTenantFeeForTest(t, env, tenantID, map[string]interface{}{
		"fee_key": "parking", "name": "停车费", "amount": 10,
	})
	if w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d", tenantID), nil); w.Code != http.StatusOK {
		t.Fatalf("delete tenant: %d %s", w.Code, w.Body.String())
	}
	assertNoTenantFees(t, env, tenantID)

	roomID = env.seedRoom("H06", 800, 0)
	tenantID = createBillingTestTenant(t, env, roomID, "删房历史租户", map[string]interface{}{
		"move_in_date": "2025-01-01", "lease_end_date": "2025-12-31",
	})
	createTenantFeeForTest(t, env, tenantID, map[string]interface{}{
		"fee_key": "parking", "name": "停车费", "amount": 10,
	})
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout", tenantID),
		map[string]interface{}{"move_out_date": "2025-12-31"}); w.Code != http.StatusOK {
		t.Fatalf("checkout before room delete: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/rooms/%d", roomID), nil); w.Code != http.StatusOK {
		t.Fatalf("delete room: %d %s", w.Code, w.Body.String())
	}
	assertNoTenantFees(t, env, tenantID)
}

func assertNoTenantFees(t *testing.T, env *testEnv, tenantID uint) {
	t.Helper()
	var count int64
	if err := env.db.Model(&TenantFeeItem{}).Where("tenant_id = ?", tenantID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("tenant %d still has %d fee items", tenantID, count)
	}
}

func TestCheckinReceiptExactNameFallbackRequiresLeaseOverlap(t *testing.T) {
	env := setupEnv(t)
	roomID := seedRentRoom(t, env, "H07", 1000)
	tenantID := createBillingTestTenant(t, env, roomID, "张三", map[string]interface{}{
		"move_in_date": "2026-01-01", "lease_end_date": "2026-12-31",
	})
	bills := []Bill{
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2025-12", RoomNo: "H07", TenantName: "张三", Rent: 1},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-02", RoomNo: "H07", TenantName: "张三丰", Rent: 2},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-03", RoomNo: "H07", TenantName: "张三、家属", Rent: 3},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-04", RoomNo: "H07", TenantName: "张三", Rent: 4},
	}
	for i := range bills {
		if err := env.db.Create(&bills[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/checkin-receipt", tenantID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("checkin receipt: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	bill, ok := data["first_bill"].(map[string]interface{})
	if !ok || num(bill["id"]) != float64(bills[3].ID) {
		t.Fatalf("first_bill = %v, want exact in-lease bill %d", data["first_bill"], bills[3].ID)
	}
}

func TestResolveRoomBillingOverridesUsesLedgerPrices(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("H08", 1000, 0)
	for key, value := range map[string]string{
		"rental_elec_price":        "2.2",
		"rental_gas_price":         "4.4",
		"rental_elec_peak_price":   "2.8",
		"rental_elec_valley_price": "0.9",
	} {
		if err := setLedgerConfigValue(env.db, key, value, env.personalLedger); err != nil {
			t.Fatal(err)
		}
	}
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	got, err := resolveRoomBillingOverrides(env.db, &room, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.ElecPrice != 2.2 || got.GasPrice != 4.4 || got.ElecPeakPrice != 2.8 || got.ElecValleyPrice != 0.9 {
		t.Fatalf("ledger price fallback = %+v", got)
	}
}
