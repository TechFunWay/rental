package rental

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"smallgo/server/auth"
	"smallgo/server/database"
	"smallgo/server/sysconfig"
	"smallgo/server/user"
)

func receiptSettingsFromResponse(t *testing.T, w *httptest.ResponseRecorder) ReceiptSettings {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	raw, err := json.Marshal(field(t, decodeBody(t, w), "data", "settings"))
	if err != nil {
		t.Fatal(err)
	}
	var settings ReceiptSettings
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatal(err)
	}
	return settings
}

func receiptSettingsAuditFromDB(t *testing.T, env *testEnv, action, targetType string, targetID uint) receiptSettingsAuditDetail {
	t.Helper()
	var entry database.AuditLog
	if err := env.db.Where("action = ? AND target_type = ? AND target_id = ?", action, targetType, targetID).
		Order("id DESC").First(&entry).Error; err != nil {
		t.Fatalf("query audit %s: %v", action, err)
	}
	var detail receiptSettingsAuditDetail
	if err := json.Unmarshal([]byte(entry.Detail), &detail); err != nil {
		t.Fatalf("decode audit %s detail %q: %v", action, entry.Detail, err)
	}
	return detail
}

func TestReceiptSettingsDefaultAndUserIsolation(t *testing.T) {
	env := setupEnv(t)

	defaults := receiptSettingsFromResponse(t, doJSON(env.r, http.MethodGet, "/api/rental/receipt-settings", env.token, nil))
	for _, key := range receiptFieldKeys {
		want := key != "issuer"
		if defaults.Fields[key] != want {
			t.Fatalf("default field %s = %v, want %v", key, defaults.Fields[key], want)
		}
	}

	custom := defaultReceiptSettings()
	custom.Fields["issuer"] = true
	custom.CustomFields = []ReceiptCustomField{{Key: "pay_method", Label: "收款方式", Value: "现金", Enabled: true, Sort: 10}}
	w := doJSON(env.r, http.MethodPut, "/api/rental/receipt-settings", env.token, map[string]interface{}{"settings": custom})
	if w.Code != http.StatusOK {
		t.Fatalf("save settings: %d %s", w.Code, w.Body.String())
	}
	auditDetail := receiptSettingsAuditFromDB(t, env, userReceiptSettingsUpdateAuditAction, "user", env.adminID)
	if auditDetail.Object != "user_receipt_settings" || auditDetail.ObjectID != env.adminID || auditDetail.Result != "success" {
		t.Fatalf("user audit identity/result = %+v", auditDetail)
	}
	if auditDetail.Before == nil || auditDetail.Before.Fields["issuer"] || len(auditDetail.Before.CustomFields) != 0 {
		t.Fatalf("user audit before = %+v", auditDetail.Before)
	}
	if auditDetail.After == nil || !auditDetail.After.Fields["issuer"] || len(auditDetail.After.CustomFields) != 1 {
		t.Fatalf("user audit after = %+v", auditDetail.After)
	}

	_, otherToken := mkUser(t, env, "receipt-other", UserStatusActive)
	other := receiptSettingsFromResponse(t, doJSON(env.r, http.MethodGet, "/api/rental/receipt-settings", otherToken, nil))
	if other.Fields["issuer"] || len(other.CustomFields) != 0 {
		t.Fatalf("user settings leaked: %+v", other)
	}
}

func TestReceiptSettingsValidationAndCorruptFallback(t *testing.T) {
	env := setupEnv(t)

	tooMany := defaultReceiptSettings()
	for i := 0; i < 21; i++ {
		tooMany.CustomFields = append(tooMany.CustomFields, ReceiptCustomField{Key: fmt.Sprintf("f%d", i), Label: "字段", Enabled: true})
	}
	duplicate := defaultReceiptSettings()
	duplicate.CustomFields = []ReceiptCustomField{{Key: "same", Label: "甲", Enabled: true}, {Key: "same", Label: "乙", Enabled: true}}
	badKey := defaultReceiptSettings()
	badKey.CustomFields = []ReceiptCustomField{{Key: "bad key", Label: "字段", Enabled: true}}

	for name, settings := range map[string]ReceiptSettings{"too_many": tooMany, "duplicate": duplicate, "bad_key": badKey} {
		t.Run(name, func(t *testing.T) {
			w := doJSON(env.r, http.MethodPut, "/api/rental/receipt-settings", env.token, map[string]interface{}{"settings": settings})
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
		})
	}

	unknown := defaultReceiptSettings()
	unknown.Fields["not_a_field"] = true
	if w := doJSON(env.r, http.MethodPut, "/api/rental/receipt-settings", env.token, map[string]interface{}{"settings": unknown}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d", w.Code)
	}

	if err := sysconfig.UpdateConfig(env.db, receiptSettingsConfigKey, "{broken", env.adminID); err != nil {
		t.Fatal(err)
	}
	fallback := receiptSettingsFromResponse(t, doJSON(env.r, http.MethodGet, "/api/rental/receipt-settings", env.token, nil))
	if fallback.Fields["issuer"] || len(fallback.CustomFields) != 0 {
		t.Fatalf("corrupt config should fall back to defaults, got %+v", fallback)
	}
}

func TestReceiptSettingsRejectTenantRole(t *testing.T) {
	env := setupEnv(t)
	tenant := database.User{Username: "receipt-tenant", Password: "x", Role: user.RoleTenant, Status: UserStatusActive, AuthVersion: 1}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	secret, err := sysconfig.GetConfig(env.db, "jwt_secret", 0)
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.GenerateToken(tenant.ID, tenant.Username, tenant.Role, tenant.AuthVersion, secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		var body interface{}
		if method == http.MethodPut {
			body = map[string]interface{}{"settings": defaultReceiptSettings()}
		}
		if w := doJSON(env.r, method, "/api/rental/receipt-settings", token, body); w.Code != http.StatusForbidden {
			t.Fatalf("%s tenant = %d, want 403", method, w.Code)
		}
	}
}

func TestSnapshotBillReceiptSettingsPrecedenceAndDeepCopy(t *testing.T) {
	env := setupEnv(t)

	userSettings := defaultReceiptSettings()
	userSettings.Fields["issuer"] = true
	userSettings.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "用户默认", Enabled: true}}
	if err := sysconfig.UpdateConfig(env.db, receiptSettingsConfigKey, mustReceiptSettingsJSON(userSettings), env.adminID); err != nil {
		t.Fatal(err)
	}

	_, tenantID := seedTenantWithRoom(t, env, "snapshot-tenant", "甲", "2026-01-01", "")
	tenantSettings := defaultReceiptSettings()
	tenantSettings.Fields["issuer"] = false
	tenantSettings.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "租户覆盖", Enabled: true}}
	if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Update("receipt_settings", mustReceiptSettingsJSON(tenantSettings)).Error; err != nil {
		t.Fatal(err)
	}

	bill := Bill{TenantID: tenantID, LedgerID: env.personalLedger}
	got := snapshotBillReceiptSettings(env.db, &bill, env.adminID)
	if got == nil || got.Fields["issuer"] || len(got.CustomFields) != 1 || got.CustomFields[0].Value != "租户覆盖" {
		t.Fatalf("tenant fallback = %+v", got)
	}
	got.Fields["issuer"] = true
	got.CustomFields[0].Value = "被修改"
	var persisted Tenant
	if err := env.db.First(&persisted, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if persisted.ReceiptSettings == nil || persisted.ReceiptSettings.Fields["issuer"] || persisted.ReceiptSettings.CustomFields[0].Value != "租户覆盖" {
		t.Fatalf("snapshot helper leaked mutable tenant settings: %+v", persisted.ReceiptSettings)
	}

	billSettings := defaultReceiptSettings()
	billSettings.Fields["issuer"] = true
	billSettings.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "账单快照", Enabled: true}}
	bill.ReceiptSettings = &billSettings
	got = snapshotBillReceiptSettings(env.db, &bill, env.adminID)
	if got == nil || !got.Fields["issuer"] || got.CustomFields[0].Value != "账单快照" {
		t.Fatalf("bill snapshot should win: %+v", got)
	}
	got.CustomFields[0].Value = "被修改"
	if billSettings.CustomFields[0].Value != "账单快照" {
		t.Fatal("bill snapshot was not deep-copied")
	}

	bill.ReceiptSettings = nil
	bill.TenantID = 0
	got = snapshotBillReceiptSettings(env.db, &bill, env.adminID)
	if got == nil || !got.Fields["issuer"] || got.CustomFields[0].Value != "用户默认" {
		t.Fatalf("user fallback = %+v", got)
	}
}

func TestTenantReceiptSettingsCRUDAndAudit(t *testing.T) {
	env := setupEnv(t)
	_, tenantID := seedTenantWithRoom(t, env, "receipt-crud", "乙", "2026-01-01", "")
	path := fmt.Sprintf("/api/rental/tenants/%d/receipt-settings?ledger_id=%d", tenantID, env.personalLedger)

	w := doJSON(env.r, http.MethodGet, path, env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get inherited settings: %d %s", w.Code, w.Body.String())
	}
	data := decodeBody(t, w)["data"].(map[string]interface{})
	if data["settings"] != nil {
		t.Fatalf("new tenant should inherit, got %+v", data["settings"])
	}
	if got := field(t, decodeBody(t, w), "data", "effective", "fields", "issuer"); got != false {
		t.Fatalf("effective default issuer = %v, want false", got)
	}

	custom := defaultReceiptSettings()
	custom.Fields["issuer"] = true
	custom.CustomFields = []ReceiptCustomField{{Key: "pay_method", Label: "收款方式", Value: "现金", Enabled: true, Sort: 10}}
	w = doJSON(env.r, http.MethodPut, path, env.token, custom)
	if w.Code != http.StatusOK {
		t.Fatalf("save tenant settings: %d %s", w.Code, w.Body.String())
	}
	if saved := receiptSettingsFromResponse(t, w); !saved.Fields["issuer"] || len(saved.CustomFields) != 1 {
		t.Fatalf("saved tenant settings = %+v", saved)
	}
	var tenant Tenant
	if err := env.db.First(&tenant, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if tenant.ReceiptSettings == nil || !tenant.ReceiptSettings.Fields["issuer"] {
		t.Fatalf("tenant override not persisted: %+v", tenant.ReceiptSettings)
	}

	invalid := defaultReceiptSettings()
	invalid.CustomFields = []ReceiptCustomField{{Key: "same", Label: "甲"}, {Key: "same", Label: "乙"}}
	if w := doJSON(env.r, http.MethodPut, path, env.token, invalid); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid tenant settings = %d, want 400", w.Code)
	}

	var updateAudits int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_type = ? AND target_id = ?", tenantReceiptSettingsUpdateAuditAction, "tenant", tenantID).
		Count(&updateAudits).Error; err != nil {
		t.Fatal(err)
	}
	if updateAudits != 1 {
		t.Fatalf("update audit count = %d, want 1", updateAudits)
	}
	updateDetail := receiptSettingsAuditFromDB(t, env, tenantReceiptSettingsUpdateAuditAction, "tenant", tenantID)
	if updateDetail.Object != "tenant_receipt_settings" || updateDetail.ObjectID != tenantID || updateDetail.Result != "success" {
		t.Fatalf("tenant update audit identity/result = %+v", updateDetail)
	}
	if updateDetail.Before != nil {
		t.Fatalf("tenant update audit before = %+v, want nil inherited override", updateDetail.Before)
	}
	if updateDetail.After == nil || !updateDetail.After.Fields["issuer"] || len(updateDetail.After.CustomFields) != 1 {
		t.Fatalf("tenant update audit after = %+v", updateDetail.After)
	}

	w = doJSON(env.r, http.MethodDelete, path, env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("clear tenant settings: %d %s", w.Code, w.Body.String())
	}
	data = decodeBody(t, w)["data"].(map[string]interface{})
	if data["settings"] != nil {
		t.Fatalf("clear should restore inheritance, got %+v", data["settings"])
	}
	if err := env.db.First(&tenant, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if tenant.ReceiptSettings != nil {
		t.Fatalf("tenant override not cleared: %+v", tenant.ReceiptSettings)
	}
	var clearAudits int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_type = ? AND target_id = ?", tenantReceiptSettingsClearAuditAction, "tenant", tenantID).
		Count(&clearAudits).Error; err != nil {
		t.Fatal(err)
	}
	if clearAudits != 1 {
		t.Fatalf("clear audit count = %d, want 1", clearAudits)
	}
	clearDetail := receiptSettingsAuditFromDB(t, env, tenantReceiptSettingsClearAuditAction, "tenant", tenantID)
	if clearDetail.Object != "tenant_receipt_settings" || clearDetail.ObjectID != tenantID || clearDetail.Result != "success" {
		t.Fatalf("tenant clear audit identity/result = %+v", clearDetail)
	}
	if clearDetail.Before == nil || !clearDetail.Before.Fields["issuer"] || len(clearDetail.Before.CustomFields) != 1 {
		t.Fatalf("tenant clear audit before = %+v", clearDetail.Before)
	}
	if clearDetail.After != nil {
		t.Fatalf("tenant clear audit after = %+v, want nil", clearDetail.After)
	}
}

func TestTenantReceiptSettingsRequireEditAndLedgerScope(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "receipt-settings-owner")
	shared := createSharedLedger(t, env, owner.token, "收据设置权限台账")
	w := doJSON(env.r, http.MethodPost, "/api/rental/rooms?ledger_id="+itoa(shared), owner.token,
		map[string]interface{}{"community": "A区", "room_no": "809"})
	if w.Code != http.StatusOK {
		t.Fatalf("seed shared room: %d %s", w.Code, w.Body.String())
	}
	roomID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	w = doJSON(env.r, http.MethodPost, "/api/rental/tenants?ledger_id="+itoa(shared), owner.token,
		map[string]interface{}{"room_id": roomID, "name": "丙"})
	if w.Code != http.StatusOK {
		t.Fatalf("seed shared tenant: %d %s", w.Code, w.Body.String())
	}
	tenantID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	memberID, memberToken := mkUser(t, env, "receipt-settings-viewer", UserStatusActive)
	addActiveMember(t, env, shared, memberID, ModulePerms{ModuleTenants: PermView})
	path := fmt.Sprintf("/api/rental/tenants/%d/receipt-settings", tenantID)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		var body interface{}
		if method == http.MethodPut {
			body = defaultReceiptSettings()
		}
		// 不带 ledger_id 时路由门禁看成员的个人台账（有编辑权），但 handler
		// 必须按租户所属的共同台账再挡一次，view 档不能读写设置。
		if w := doJSON(env.r, method, path, memberToken, body); w.Code != http.StatusForbidden {
			t.Fatalf("%s view-only member = %d, want 403: %s", method, w.Code, w.Body.String())
		}
	}

	outsider := newPersonalLedger(t, env, "receipt-settings-outsider")
	if w := doJSON(env.r, http.MethodGet, path, outsider.token, nil); w.Code != http.StatusNotFound {
		t.Fatalf("foreign ledger tenant = %d, want 404: %s", w.Code, w.Body.String())
	}
}

func TestPortalReceiptSettingsUseTenantFallbackAndBillSnapshot(t *testing.T) {
	f := newPortalFixture(t, "807", "甲", "2026-01-01", "")
	tenantSettings := defaultReceiptSettings()
	tenantSettings.Fields["issuer"] = true
	if err := f.env.db.Model(&Tenant{}).Where("id = ?", f.tenantID).Update("receipt_settings", mustReceiptSettingsJSON(tenantSettings)).Error; err != nil {
		t.Fatal(err)
	}
	billID := createBillWithTenant(t, f.env, f.roomID, f.env.personalLedger, "2026-02", "甲")
	if err := f.env.db.Model(&Bill{}).Where("id = ?", billID).Updates(map[string]interface{}{
		"tenant_id": f.tenantID, "receipt_settings": nil,
	}).Error; err != nil {
		t.Fatal(err)
	}

	w := portalGet(f.env, f.tenant, "/api/rental/portal/bills?pageSize=50")
	if w.Code != http.StatusOK {
		t.Fatalf("portal bill list: %d %s", w.Code, w.Body.String())
	}
	found := false
	for _, raw := range f.env.items(decodeBody(t, w)) {
		row := raw.(map[string]interface{})
		if uint(row["id"].(float64)) != billID {
			continue
		}
		found = true
		settings := row["receipt_settings"].(map[string]interface{})
		if settings["fields"].(map[string]interface{})["issuer"] != true {
			t.Fatalf("portal list did not use tenant override: %+v", settings)
		}
	}
	if !found {
		t.Fatal("portal bill missing from list")
	}

	path := fmt.Sprintf("/api/rental/portal/bills/%d/receipt", billID)
	w = portalGet(f.env, f.tenant, path)
	if w.Code != http.StatusOK {
		t.Fatalf("portal bill receipt: %d %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "bill", "receipt_settings", "fields", "issuer"); got != true {
		t.Fatalf("portal receipt tenant fallback issuer = %v, want true", got)
	}

	billSettings := defaultReceiptSettings()
	billSettings.Fields["issuer"] = false
	if err := f.env.db.Model(&Bill{}).Where("id = ?", billID).Update("receipt_settings", mustReceiptSettingsJSON(billSettings)).Error; err != nil {
		t.Fatal(err)
	}
	w = portalGet(f.env, f.tenant, path)
	if w.Code != http.StatusOK {
		t.Fatalf("portal historical receipt: %d %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "bill", "receipt_settings", "fields", "issuer"); got != false {
		t.Fatalf("portal historical receipt should keep bill snapshot, got %v", got)
	}
}

func TestPortalHistoricalReceiptSettingsFallbackMatchesLandlord(t *testing.T) {
	f := newPortalFixture(t, "808", "甲", "2026-01-01", "")
	userSettings := defaultReceiptSettings()
	userSettings.Fields["issuer"] = true
	userSettings.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "房东默认", Enabled: true}}
	if err := sysconfig.UpdateConfig(f.env.db, receiptSettingsConfigKey, mustReceiptSettingsJSON(userSettings), f.env.adminID); err != nil {
		t.Fatal(err)
	}
	billID := createBillWithTenant(t, f.env, f.roomID, f.env.personalLedger, "2026-02", "甲")
	if err := f.env.db.Model(&Bill{}).Where("id = ?", billID).Updates(map[string]interface{}{
		"tenant_id": f.tenantID, "receipt_settings": nil,
	}).Error; err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name       string
		billUserID uint
	}{
		{name: "bill_owner", billUserID: f.env.adminID},
		{name: "ledger_owner_fallback", billUserID: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := f.env.db.Model(&Bill{}).Where("id = ?", billID).Update("user_id", tc.billUserID).Error; err != nil {
				t.Fatal(err)
			}

			landlord := doJSON(f.env.r, http.MethodGet,
				fmt.Sprintf("/api/rental/bills/receipts?from=2026-02&to=2026-02&ledger_id=%d", f.env.personalLedger), f.landlord, nil)
			if landlord.Code != http.StatusOK {
				t.Fatalf("landlord receipt reprint: %d %s", landlord.Code, landlord.Body.String())
			}
			var want interface{}
			for _, raw := range field(t, decodeBody(t, landlord), "data", "bills").([]interface{}) {
				row := raw.(map[string]interface{})
				bill := row["bill"].(map[string]interface{})
				if uint(bill["id"].(float64)) == billID {
					want = bill["receipt_settings"]
					break
				}
			}
			if want == nil {
				t.Fatal("landlord receipt reprint missing fixture bill")
			}

			portal := portalGet(f.env, f.tenant, fmt.Sprintf("/api/rental/portal/bills/%d/receipt", billID))
			if portal.Code != http.StatusOK {
				t.Fatalf("portal bill receipt: %d %s", portal.Code, portal.Body.String())
			}
			if got := field(t, decodeBody(t, portal), "data", "bill", "receipt_settings"); !reflect.DeepEqual(got, want) {
				t.Fatalf("portal receipt settings = %+v, want landlord %+v", got, want)
			}

			list := portalGet(f.env, f.tenant, "/api/rental/portal/bills?pageSize=50")
			if list.Code != http.StatusOK {
				t.Fatalf("portal bill list: %d %s", list.Code, list.Body.String())
			}
			found := false
			for _, raw := range f.env.items(decodeBody(t, list)) {
				row := raw.(map[string]interface{})
				if uint(row["id"].(float64)) != billID {
					continue
				}
				found = true
				if got := row["receipt_settings"]; !reflect.DeepEqual(got, want) {
					t.Fatalf("portal list settings = %+v, want landlord %+v", got, want)
				}
			}
			if !found {
				t.Fatal("portal bill missing from list")
			}
		})
	}
}
