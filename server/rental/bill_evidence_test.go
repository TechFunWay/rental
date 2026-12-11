package rental

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"smallgo/server/sysconfig"
)

func createEvidenceRoom(t *testing.T, env *testEnv, roomNo string) Room {
	t.Helper()
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "证据小区", RoomNo: roomNo}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	return room
}

func createEvidenceTenant(t *testing.T, env *testEnv, room Room, ledgerID uint, name, phone, idCard string, active bool) Tenant {
	t.Helper()
	tenant := Tenant{UserID: env.adminID, LedgerID: ledgerID, RoomID: room.ID, Name: name, Phone: phone, IDCard: idCard, Active: true}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	if !active {
		if err := env.db.Model(&tenant).Update("active", false).Error; err != nil {
			t.Fatal(err)
		}
		tenant.Active = false
	}
	return tenant
}

func TestBillEvidenceCapturesActiveTenantsMaskedScopedAndCapped(t *testing.T) {
	env := setupEnv(t)
	room := createEvidenceRoom(t, env, "E-20")

	const fullID = "110101199001011234"
	firstID := uint(0)
	for i := 1; i <= 22; i++ {
		tenant := createEvidenceTenant(t, env, room, env.personalLedger, fmt.Sprintf("租户%02d", i), fmt.Sprintf("138%08d", i), fullID, true)
		if i == 1 {
			firstID = tenant.ID
		}
	}
	createEvidenceTenant(t, env, room, env.personalLedger+999, "跨台账租户", "13900000000", fullID, true)

	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2026-12",
		CoverageStart: "2026-12-01", CoverageEnd: "2026-12-31", RoomNo: room.RoomNo,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if len(bill.TenantContacts) != maxBillTenantContacts {
		t.Fatalf("contacts = %d, want %d", len(bill.TenantContacts), maxBillTenantContacts)
	}
	if bill.TenantContacts[0].TenantID != firstID || bill.TenantContacts[0].Name != "租户01" {
		t.Fatalf("first contact = %+v", bill.TenantContacts[0])
	}
	if bill.TenantContacts[0].Phone != "13800000001" || bill.TenantContacts[0].IDCardMasked != "110101********1234" {
		t.Fatalf("contact snapshot = %+v", bill.TenantContacts[0])
	}

	raw, err := json.Marshal(bill)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), fullID) {
		t.Fatalf("full ID card leaked into bill JSON: %s", raw)
	}

	var reloaded Bill
	if err := env.db.First(&reloaded, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if len(reloaded.TenantContacts) != maxBillTenantContacts {
		t.Fatalf("reloaded contacts = %d", len(reloaded.TenantContacts))
	}
}

func TestBillEvidenceFallbackUsesMostRecentIntersectingTenant(t *testing.T) {
	env := setupEnv(t)
	room := createEvidenceRoom(t, env, "E-FALLBACK")

	old := createEvidenceTenant(t, env, room, env.personalLedger, "很早租户", "13800000001", "110101199001011234", false)
	recent := createEvidenceTenant(t, env, room, env.personalLedger, "最近租户", "13800000002", "110101199001011235", false)
	future := createEvidenceTenant(t, env, room, env.personalLedger, "未来租户", "13800000003", "110101199001011236", false)
	if err := env.db.Model(&Tenant{}).Where("id = ?", recent.ID).Updates(map[string]interface{}{
		"move_in_date": "2026-11-15", "move_out_date": "2026-12-15",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Tenant{}).Where("id = ?", old.ID).Updates(map[string]interface{}{
		"move_in_date": "2025-01-01", "move_out_date": "2025-12-31",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Tenant{}).Where("id = ?", future.ID).Updates(map[string]interface{}{
		"move_in_date": "2027-01-01", "move_out_date": "2027-12-31",
	}).Error; err != nil {
		t.Fatal(err)
	}

	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2026-12",
		CoverageStart: "2026-12-01", CoverageEnd: "2026-12-31", RoomNo: room.RoomNo,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if len(bill.TenantContacts) != 1 || bill.TenantContacts[0].TenantID != recent.ID {
		t.Fatalf("fallback contacts = %+v, want tenant %d", bill.TenantContacts, recent.ID)
	}
}

func TestBillEvidenceDoesNotFabricateForCSVStyleBill(t *testing.T) {
	env := setupEnv(t)
	if err := sysconfig.UpdateConfig(env.db, billStatementConfigKey, "不应写入导入历史单", env.adminID); err != nil {
		t.Fatal(err)
	}
	room := createEvidenceRoom(t, env, "E-CSV")
	createEvidenceTenant(t, env, room, env.personalLedger, "文件租户", "13800000001", "110101199001011234", true)

	bill := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2026-12", RoomNo: room.RoomNo, TenantName: "文件租户"}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if len(bill.TenantContacts) != 0 {
		t.Fatalf("CSV-style bill should not fabricate contacts: %+v", bill.TenantContacts)
	}
	if bill.Statement != "" {
		t.Fatalf("CSV-style bill should not fabricate statement: %q", bill.Statement)
	}
}

func TestBillEvidenceSanitizesDirtyStoredContactOnRead(t *testing.T) {
	env := setupEnv(t)
	const fullID = "110101199001011234"
	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, Period: "2026-12", RoomNo: "E-DIRTY",
		TenantContacts: []BillTenantContact{{TenantID: 9, Name: "异常数据", Phone: "13800000009", IDCardMasked: fullID}},
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.TenantContacts[0].IDCardMasked == fullID {
		t.Fatalf("full ID card survived create hook: %+v", bill.TenantContacts[0])
	}

	dirty := `[{"tenant_id":9,"name":"异常数据","phone":"13800000009","id_card_masked":"` + fullID + `"}]`
	if err := env.db.Exec("UPDATE bills SET tenant_contacts = ? WHERE id = ?", dirty, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	var reloaded Bill
	if err := env.db.First(&reloaded, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if len(reloaded.TenantContacts) != 1 || reloaded.TenantContacts[0].IDCardMasked == fullID {
		t.Fatalf("dirty full ID card leaked through read hook: %+v", reloaded.TenantContacts)
	}
}

func TestBillStatementDefaultSnapshotValidationAndOverride(t *testing.T) {
	env := setupEnv(t)

	if got := statementFromResponse(t, env.do(http.MethodGet, "/api/rental/bill-statement", nil)); got != "" {
		t.Fatalf("default statement = %q", got)
	}
	if w := env.do(http.MethodPut, "/api/rental/bill-statement", map[string]interface{}{"statement": "  默认声明  "}); w.Code != http.StatusOK {
		t.Fatalf("save statement: %d %s", w.Code, w.Body.String())
	}
	if got := statementFromResponse(t, env.do(http.MethodGet, "/api/rental/bill-statement", nil)); got != "默认声明" {
		t.Fatalf("saved statement = %q", got)
	}

	_, otherToken := mkUser(t, env, "statement-other", UserStatusActive)
	if got := statementFromResponse(t, doJSON(env.r, http.MethodGet, "/api/rental/bill-statement", otherToken, nil)); got != "" {
		t.Fatalf("statement leaked to another user: %q", got)
	}

	for name, statement := range map[string]string{
		"too_long": strings.Repeat("声", maxBillStatementRunes+1),
		"control":  "abc\x00def",
	} {
		t.Run(name, func(t *testing.T) {
			if w := env.do(http.MethodPut, "/api/rental/bill-statement", map[string]interface{}{"statement": statement}); w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
		})
	}

	room := createEvidenceRoom(t, env, "E-STATEMENT")
	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2026-12",
		CoverageStart: "2026-12-01", CoverageEnd: "2026-12-31", RoomNo: room.RoomNo,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.Statement != "默认声明" {
		t.Fatalf("statement snapshot = %q", bill.Statement)
	}

	explicit := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2027-01",
		CoverageStart: "2027-01-01", CoverageEnd: "2027-01-31", RoomNo: room.RoomNo, Statement: "本单特别声明",
	}
	if err := env.db.Create(&explicit).Error; err != nil {
		t.Fatal(err)
	}
	if explicit.Statement != "本单特别声明" {
		t.Fatalf("explicit statement overwritten: %q", explicit.Statement)
	}

	auto := Bill{
		LedgerID: env.personalLedger, RoomID: room.ID, Period: "2027-02",
		CoverageStart: "2027-02-01", CoverageEnd: "2027-02-28", RoomNo: room.RoomNo,
	}
	if err := env.db.Create(&auto).Error; err != nil {
		t.Fatal(err)
	}
	if auto.Statement != "默认声明" {
		t.Fatalf("automatic bill statement = %q, want room owner default", auto.Statement)
	}

	if err := sysconfig.UpdateConfig(env.db, billStatementConfigKey, "新默认声明", env.adminID); err != nil {
		t.Fatal(err)
	}
	var reloaded Bill
	if err := env.db.First(&reloaded, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reloaded.Statement != "默认声明" {
		t.Fatalf("historical statement changed: %q", reloaded.Statement)
	}

	path := fmt.Sprintf("/api/rental/bills/%d/statement", bill.ID)
	if w := env.do(http.MethodPut, path, map[string]interface{}{"statement": "账单级覆盖"}); w.Code != http.StatusOK {
		t.Fatalf("override statement: %d %s", w.Code, w.Body.String())
	}
	if err := env.db.First(&reloaded, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reloaded.Statement != "账单级覆盖" {
		t.Fatalf("override not persisted: %q", reloaded.Statement)
	}
	if w := env.do(http.MethodPut, path, map[string]interface{}{"statement": ""}); w.Code != http.StatusOK {
		t.Fatalf("clear statement: %d %s", w.Code, w.Body.String())
	}
	if err := env.db.First(&reloaded, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reloaded.Statement != "" {
		t.Fatalf("statement not cleared: %q", reloaded.Statement)
	}
}

func TestBillStatementRejectsTenantRole(t *testing.T) {
	env := setupEnv(t)
	_, token := registerTenant(t, env, "statement-renter")
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		var body interface{}
		if method == http.MethodPut {
			body = map[string]interface{}{"statement": "租户不能写"}
		}
		if w := doJSON(env.r, method, "/api/rental/bill-statement", token, body); w.Code != http.StatusForbidden {
			t.Fatalf("%s tenant = %d, want 403", method, w.Code)
		}
	}
}

func TestBillStatementCreateAndUpdateOverride(t *testing.T) {
	env := setupEnv(t)
	if err := sysconfig.UpdateConfig(env.db, billStatementConfigKey, "接口默认声明", env.adminID); err != nil {
		t.Fatal(err)
	}
	room := createEvidenceRoom(t, env, "E-STATEMENT-API")

	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-12", "statement": "创建时覆盖",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create with statement: %d %s", w.Code, w.Body.String())
	}
	created := decodeBody(t, w)
	if got := billStatementValue(created); got != "创建时覆盖" {
		t.Fatalf("create statement = %q", got)
	}
	billID := uint(field(t, created, "data", "id").(float64))

	w = env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2027-01", "statement": "",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create with empty statement: %d %s", w.Code, w.Body.String())
	}
	if got := billStatementValue(decodeBody(t, w)); got != "" {
		t.Fatalf("explicit empty statement should suppress default, got %q", got)
	}

	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), map[string]interface{}{
		"room_id": room.ID, "period": "2026-12", "statement": "更新时覆盖",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update statement: %d %s", w.Code, w.Body.String())
	}
	if got := billStatementValue(decodeBody(t, w)); got != "更新时覆盖" {
		t.Fatalf("update statement = %q", got)
	}

	w = env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2027-02", "statement": strings.Repeat("声", maxBillStatementRunes+1),
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid statement status = %d, body = %s", w.Code, w.Body.String())
	}
}

func TestPortalBillEvidenceOnlyReturnsCurrentTenantContact(t *testing.T) {
	fixture := newPortalFixture(t, "E-PORTAL", "张三", "2026-01-01", "")
	env := fixture.env

	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": fixture.roomID, "name": "李四", "move_in_date": "2026-01-01",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create second tenant: %d %s", w.Code, w.Body.String())
	}
	secondID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	setTenantProfile(t, env, fixture.tenantID, map[string]interface{}{"phone": "13800000001", "id_card": "110101199001011234"})
	setTenantProfile(t, env, secondID, map[string]interface{}{"phone": "13900000002", "id_card": "110101199001011235"})

	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: fixture.roomID, Period: "2026-12",
		CoverageStart: "2026-12-01", CoverageEnd: "2026-12-31", RoomNo: "E-PORTAL", TenantName: "张三、李四",
		Rent: 1000, TotalAmount: 1000, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}

	adminDetail := decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", bill.ID), nil))
	adminBill := field(t, adminDetail, "data", "bill").(map[string]interface{})
	if contacts, _ := adminBill["tenant_contacts"].([]interface{}); len(contacts) != 2 {
		t.Fatalf("admin contacts = %#v", adminBill["tenant_contacts"])
	}

	listBody := decodeBody(t, portalGet(env, fixture.tenant, "/api/rental/portal/bills"))
	items, _ := field(t, listBody, "data", "items").([]interface{})
	if len(items) != 1 {
		t.Fatalf("portal list items = %d", len(items))
	}
	if _, exists := items[0].(map[string]interface{})["tenant_contacts"]; exists {
		t.Fatalf("portal list should clear tenant_contacts: %#v", items[0])
	}

	for _, suffix := range []string{"", "/receipt"} {
		body := decodeBody(t, portalGet(env, fixture.tenant, fmt.Sprintf("/api/rental/portal/bills/%d%s", bill.ID, suffix)))
		portalBill := field(t, body, "data", "bill").(map[string]interface{})
		contacts, _ := portalBill["tenant_contacts"].([]interface{})
		if len(contacts) != 1 {
			t.Fatalf("portal %s contacts = %#v", suffix, portalBill["tenant_contacts"])
		}
		contact := contacts[0].(map[string]interface{})
		if uint(contact["tenant_id"].(float64)) != fixture.tenantID || contact["name"] != "张三" {
			t.Fatalf("portal %s returned wrong contact: %#v", suffix, contact)
		}
		raw, _ := json.Marshal(body)
		if strings.Contains(string(raw), "13900000002") || strings.Contains(string(raw), "110101199001011235") || strings.Contains(string(raw), "110101199001011234") {
			t.Fatalf("portal %s leaked contact data: %s", suffix, raw)
		}
	}
}

func TestBillListClearsTenantContacts(t *testing.T) {
	env := setupEnv(t)
	room := createEvidenceRoom(t, env, "E-LIST")
	createEvidenceTenant(t, env, room, env.personalLedger, "列表租户", "13800000001", "110101199001011234", true)
	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2026-12",
		CoverageStart: "2026-12-01", CoverageEnd: "2026-12-31", RoomNo: room.RoomNo,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if len(bill.TenantContacts) != 1 {
		t.Fatalf("fixture contacts = %+v", bill.TenantContacts)
	}

	body := decodeBody(t, env.do(http.MethodGet, "/api/rental/bills?period=2026-12", nil))
	items, _ := field(t, body, "data", "items").([]interface{})
	if len(items) != 1 {
		t.Fatalf("list items = %d", len(items))
	}
	if _, exists := items[0].(map[string]interface{})["tenant_contacts"]; exists {
		t.Fatalf("bill list should clear tenant_contacts: %#v", items[0])
	}
}

func statementFromResponse(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	return field(t, decodeBody(t, w), "data", "statement").(string)
}

func billStatementValue(body map[string]interface{}) string {
	data, _ := body["data"].(map[string]interface{})
	statement, _ := data["statement"].(string)
	return statement
}
