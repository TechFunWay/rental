// first_bill_status_test.go — 首期账单状态与手动生成建议的回归测试。
package rental

import (
	"net/http"
	"testing"
)

func seedFirstBillStatusRoom(t *testing.T, env *testEnv, ledgerID uint, roomNo string) Room {
	t.Helper()
	room := Room{
		UserID: env.adminID, LedgerID: ledgerID, RoomNo: roomNo, DefaultRent: 1200,
		InitialWater: 10, InitialElec: 20, InitialGas: 5,
	}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed room: %v", err)
	}
	return room
}

func seedFirstBillStatusTenant(t *testing.T, env *testEnv, room Room, name, moveIn string) Tenant {
	t.Helper()
	tenant := Tenant{
		UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID,
		Name: name, Active: true, MoveInDate: moveIn,
		BillingAnchorDay: 1, PayDay: 0, RemindDays: 3,
	}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	return tenant
}

func getFirstBillStatus(t *testing.T, env *testEnv, token string, tenantID uint, query string) map[string]interface{} {
	t.Helper()
	path := "/api/rental/tenants/" + itoa(tenantID) + "/first-bill-status"
	if query != "" {
		path += "?" + query
	}
	w := doJSON(env.r, http.MethodGet, path, token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("first bill status: %d %s", w.Code, w.Body.String())
	}
	return field(t, decodeBody(t, w), "data").(map[string]interface{})
}

func TestFirstBillStatusGeneratedWhenTenantNameMatches(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillStatusRoom(t, env, env.personalLedger, "FS01")
	seedFirstBillStatusTenant(t, env, room, "张三", "2026-11-05")
	current := seedFirstBillStatusTenant(t, env, room, "李四", "2026-11-06")
	bill := createBillFor(t, env, room.ID, "2026-11")

	data := getFirstBillStatus(t, env, env.token, current.ID, "")
	if got := data["status"]; got != firstBillStatusGenerated {
		t.Fatalf("status = %v, want %s", got, firstBillStatusGenerated)
	}
	if got := num(data["tenant_id"]); got != float64(current.ID) {
		t.Errorf("tenant_id = %v, want %d", got, current.ID)
	}
	if got := num(data["room_id"]); got != float64(room.ID) {
		t.Errorf("room_id = %v, want %d", got, room.ID)
	}
	if got := data["period"]; got != "2026-11" {
		t.Errorf("period = %v, want 2026-11", got)
	}
	gotBill, ok := data["bill"].(map[string]interface{})
	if !ok {
		t.Fatalf("bill should be an object, got %T", data["bill"])
	}
	if got := num(gotBill["id"]); got != num(bill["id"]) {
		t.Errorf("bill id = %v, want %v", got, bill["id"])
	}
	if message, _ := data["message"].(string); message == "" {
		t.Error("message should not be empty")
	}
}

func TestFirstBillStatusMissingAndExplicitPeriod(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillStatusRoom(t, env, env.personalLedger, "FS02")
	tenant := seedFirstBillStatusTenant(t, env, room, "未出单租户", "2026-11-05")

	data := getFirstBillStatus(t, env, env.token, tenant.ID, "")
	if got := data["status"]; got != firstBillStatusMissing {
		t.Fatalf("status = %v, want %s", got, firstBillStatusMissing)
	}
	if data["bill"] != nil {
		t.Errorf("missing bill should be null, got %#v", data["bill"])
	}
	if got := data["period"]; got != "2026-11" {
		t.Errorf("default period = %v, want 2026-11", got)
	}

	data = getFirstBillStatus(t, env, env.token, tenant.ID, "period=2026-12")
	if got := data["period"]; got != "2026-12" {
		t.Errorf("explicit period = %v, want 2026-12", got)
	}
	if got := data["status"]; got != firstBillStatusMissing {
		t.Errorf("explicit period status = %v, want %s", got, firstBillStatusMissing)
	}
}

func TestFirstBillStatusConflictForOtherTenant(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillStatusRoom(t, env, env.personalLedger, "FS03")
	seedFirstBillStatusTenant(t, env, room, "前一位租户", "2026-11-01")
	bill := createBillFor(t, env, room.ID, "2026-11")
	current := seedFirstBillStatusTenant(t, env, room, "后一位租户", "2026-11-10")

	data := getFirstBillStatus(t, env, env.token, current.ID, "period=2026-11")
	if got := data["status"]; got != firstBillStatusConflict {
		t.Fatalf("status = %v, want %s", got, firstBillStatusConflict)
	}
	gotBill, ok := data["bill"].(map[string]interface{})
	if !ok {
		t.Fatalf("conflict bill should be an object, got %T", data["bill"])
	}
	if got := num(gotBill["id"]); got != num(bill["id"]) {
		t.Errorf("conflict bill id = %v, want %v", got, bill["id"])
	}
	if message, _ := data["message"].(string); message == "" {
		t.Error("conflict message should explain the mismatch")
	}
}

func TestFirstBillStatusDoesNotMatchPartialTenantName(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillStatusRoom(t, env, env.personalLedger, "FS03B")
	seedFirstBillStatusTenant(t, env, room, "李四", "2026-11-01")
	createBillFor(t, env, room.ID, "2026-11")
	current := seedFirstBillStatusTenant(t, env, room, "李", "2026-11-10")

	data := getFirstBillStatus(t, env, env.token, current.ID, "period=2026-11")
	if got := data["status"]; got != firstBillStatusConflict {
		t.Fatalf("status = %v, want %s", got, firstBillStatusConflict)
	}
}

func TestFirstBillStatusSuggestionUsesTenantAnchorAndCycle(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillStatusRoom(t, env, env.personalLedger, "FS04")
	first := seedFirstBillStatusTenant(t, env, room, "默认设置租户", "2026-10-01")
	first.BillingAnchorDay = 5
	first.PayCycle = payCycleMonthly
	if err := env.db.Save(&first).Error; err != nil {
		t.Fatal(err)
	}
	current := seedFirstBillStatusTenant(t, env, room, "自定义设置租户", "2026-10-16")
	current.BillingAnchorDay = 16
	current.PayCycle = payCycleQuarterly
	current.CycleBilling = true
	if err := env.db.Save(&current).Error; err != nil {
		t.Fatal(err)
	}

	data := getFirstBillStatus(t, env, env.token, current.ID, "period=2026-10")
	suggested, ok := data["suggested"].(map[string]interface{})
	if !ok {
		t.Fatalf("suggested should be an object, got %T", data["suggested"])
	}
	if got := suggested["period"]; got != "2026-10" {
		t.Errorf("suggested period = %v, want 2026-10", got)
	}
	if got := suggested["coverage_start"]; got != "2026-10-16" {
		t.Errorf("coverage_start = %v, want 2026-10-16", got)
	}
	if got := suggested["coverage_end"]; got != "2027-01-15" {
		t.Errorf("coverage_end = %v, want 2027-01-15", got)
	}
	if got := suggested["calculation_mode"]; got != calculationModeAuto {
		t.Errorf("calculation_mode = %v, want %s", got, calculationModeAuto)
	}
	if got := suggested["pay_cycle"]; got != payCycleQuarterly {
		t.Errorf("pay_cycle = %v, want %s", got, payCycleQuarterly)
	}
	if got := num(suggested["billing_anchor_day"]); got != 16 {
		t.Errorf("billing_anchor_day = %v, want 16", got)
	}
	if got := suggested["cycle_billing"]; got != true {
		t.Errorf("cycle_billing = %v, want true", got)
	}
}

func TestFirstBillStatusSuggestionAlignsPartialFirstPeriod(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillStatusRoom(t, env, env.personalLedger, "FS05")
	tenant := seedFirstBillStatusTenant(t, env, room, "月中入住租户", "2026-10-20")
	tenant.BillingAnchorDay = 16
	tenant.PayCycle = payCycleMonthly
	if err := env.db.Save(&tenant).Error; err != nil {
		t.Fatal(err)
	}

	data := getFirstBillStatus(t, env, env.token, tenant.ID, "period=2026-10")
	suggested := data["suggested"].(map[string]interface{})
	if got := suggested["coverage_start"]; got != "2026-10-20" {
		t.Errorf("coverage_start = %v, want 2026-10-20", got)
	}
	if got := suggested["coverage_end"]; got != "2026-11-15" {
		t.Errorf("coverage_end = %v, want 2026-11-15", got)
	}
}

func TestFirstBillStatusIgnoresBillsFromOtherLedgers(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillStatusRoom(t, env, env.personalLedger, "FS06")
	tenant := seedFirstBillStatusTenant(t, env, room, "本台账租户", "2026-11-05")
	otherLedger := createSharedLedger(t, env, env.token, "首期状态跨台账")
	otherBill := Bill{
		UserID: env.adminID, LedgerID: otherLedger, RoomID: room.ID,
		Period: "2026-11", RoomNo: room.RoomNo, TenantName: "别台账租户",
		PayCycle: payCycleMonthly, WaterMode: waterModeMeter, CalculationMode: calculationModeAuto,
	}
	if err := env.db.Create(&otherBill).Error; err != nil {
		t.Fatalf("seed other ledger bill: %v", err)
	}

	data := getFirstBillStatus(t, env, env.token, tenant.ID, "period=2026-11")
	if got := data["status"]; got != firstBillStatusMissing {
		t.Fatalf("status = %v, want %s", got, firstBillStatusMissing)
	}
	if data["bill"] != nil {
		t.Errorf("other ledger bill must not leak, got %#v", data["bill"])
	}
}

func TestFirstBillStatusRequiresTenantAndBillView(t *testing.T) {
	env := setupEnv(t)
	shared := createSharedLedger(t, env, env.token, "首期状态权限台账")
	room := seedFirstBillStatusRoom(t, env, shared, "FS07")
	tenant := seedFirstBillStatusTenant(t, env, room, "权限租户", "2026-11-05")
	worker := newPersonalLedger(t, env, "firstbill-status-worker")
	addActiveMember(t, env, shared, worker.userID, ModulePerms{ModuleTenants: PermView})

	path := "/api/rental/tenants/" + itoa(tenant.ID) + "/first-bill-status?ledger_id=" + itoa(shared)
	if w := doJSON(env.r, http.MethodGet, path, worker.token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("tenant-only permission = %d, want 403: %s", w.Code, w.Body.String())
	}

	setPerms := func(perms ModulePerms) {
		t.Helper()
		w := doJSON(env.r, http.MethodPut,
			"/api/rental/ledgers/"+itoa(shared)+"/members/"+itoa(worker.userID), env.token,
			map[string]interface{}{"perms": perms})
		if w.Code != http.StatusOK {
			t.Fatalf("set perms %v: %d %s", perms, w.Code, w.Body.String())
		}
	}
	setPerms(ModulePerms{ModuleBills: PermView})
	if w := doJSON(env.r, http.MethodGet, path, worker.token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("bill-only permission = %d, want 403: %s", w.Code, w.Body.String())
	}

	setPerms(ModulePerms{ModuleTenants: PermView, ModuleBills: PermView})
	if w := doJSON(env.r, http.MethodGet, path, worker.token, nil); w.Code != http.StatusOK {
		t.Fatalf("both view permissions = %d, want 200: %s", w.Code, w.Body.String())
	}

	// 不带 ledger_id 时，可见台账是两模块权限的交集：另一个个人台账的
	// 完全权限不能把共同台账的租户身份带出来。
	outsider := newPersonalLedger(t, env, "firstbill-status-outsider")
	w := doJSON(env.r, http.MethodGet,
		"/api/rental/tenants/"+itoa(tenant.ID)+"/first-bill-status", outsider.token, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-ledger tenant read = %d, want 404: %s", w.Code, w.Body.String())
	}
}

func TestFirstBillStatusTenantOnlyPermissionForbidden(t *testing.T) {
	env := setupEnv(t)
	shared := createSharedLedger(t, env, env.token, "首期状态仅租户权限")
	room := seedFirstBillStatusRoom(t, env, shared, "FS07B")
	tenant := seedFirstBillStatusTenant(t, env, room, "仅租户权限租户", "2026-11-05")
	worker := newPersonalLedger(t, env, "firstbill-status-tenant-only")
	addActiveMember(t, env, shared, worker.userID, ModulePerms{ModuleTenants: PermView})

	w := doJSON(env.r, http.MethodGet,
		"/api/rental/tenants/"+itoa(tenant.ID)+"/first-bill-status?ledger_id="+itoa(shared), worker.token, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("tenant-only permission = %d, want 403: %s", w.Code, w.Body.String())
	}
}

func TestFirstBillStatusRejectsInvalidPeriod(t *testing.T) {
	env := setupEnv(t)
	room := seedFirstBillStatusRoom(t, env, env.personalLedger, "FS08")
	tenant := seedFirstBillStatusTenant(t, env, room, "非法账期租户", "2026-11-05")
	w := doJSON(env.r, http.MethodGet,
		"/api/rental/tenants/"+itoa(tenant.ID)+"/first-bill-status?period=2026-13", env.token, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid period = %d, want 400: %s", w.Code, w.Body.String())
	}
}
