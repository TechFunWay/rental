package rental

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"smallgo/server/database"
	"smallgo/server/sysconfig"
)

func TestRoomReceiptSettingsCRUDAndAudit(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("R-901", 1000, 0)
	path := fmt.Sprintf("/api/rental/rooms/%d/receipt-settings?ledger_id=%d", roomID, env.personalLedger)

	w := doJSON(env.r, http.MethodGet, path, env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get inherited room settings: %d %s", w.Code, w.Body.String())
	}
	data := decodeBody(t, w)["data"].(map[string]interface{})
	if data["settings"] != nil {
		t.Fatalf("new room should inherit, got %+v", data["settings"])
	}
	if got := field(t, decodeBody(t, w), "data", "effective", "fields", "issuer"); got != false {
		t.Fatalf("effective room default issuer = %v, want false", got)
	}

	custom := defaultReceiptSettings()
	custom.Fields["issuer"] = true
	custom.Fields["unit_price"] = false
	custom.CustomFields = []ReceiptCustomField{{Key: "room_source", Label: "来源", Value: "房源覆盖", Enabled: true, Sort: 10}}
	w = doJSON(env.r, http.MethodPut, path, env.token, custom)
	if w.Code != http.StatusOK {
		t.Fatalf("save room settings: %d %s", w.Code, w.Body.String())
	}
	if saved := receiptSettingsFromResponse(t, w); !saved.Fields["issuer"] || saved.Fields["unit_price"] || len(saved.CustomFields) != 1 {
		t.Fatalf("saved room settings = %+v", saved)
	}
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	if room.ReceiptSettings == nil || !room.ReceiptSettings.Fields["issuer"] || room.ReceiptSettings.Fields["unit_price"] {
		t.Fatalf("room override not persisted: %+v", room.ReceiptSettings)
	}
	// 修改房源级配置不能改动用户全局设置（全局仍是默认：issuer=false）。
	if global := loadReceiptSettings(env.db, env.adminID); global.Fields["issuer"] || !global.Fields["unit_price"] {
		t.Fatalf("room override leaked into user global: %+v", global)
	}

	invalid := defaultReceiptSettings()
	invalid.CustomFields = []ReceiptCustomField{{Key: "same", Label: "甲"}, {Key: "same", Label: "乙"}}
	if w := doJSON(env.r, http.MethodPut, path, env.token, invalid); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid room settings = %d, want 400", w.Code)
	}

	var updateAudits int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_type = ? AND target_id = ?", roomReceiptSettingsUpdateAuditAction, "room", roomID).
		Count(&updateAudits).Error; err != nil {
		t.Fatal(err)
	}
	if updateAudits != 1 {
		t.Fatalf("room update audit count = %d, want 1", updateAudits)
	}
	updateDetail := receiptSettingsAuditFromDB(t, env, roomReceiptSettingsUpdateAuditAction, "room", roomID)
	if updateDetail.Object != "room_receipt_settings" || updateDetail.ObjectID != roomID || updateDetail.Result != "success" {
		t.Fatalf("room update audit identity/result = %+v", updateDetail)
	}
	if updateDetail.Before != nil || updateDetail.After == nil || !updateDetail.After.Fields["issuer"] {
		t.Fatalf("room update audit before/after = %+v / %+v", updateDetail.Before, updateDetail.After)
	}

	w = doJSON(env.r, http.MethodDelete, path, env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("clear room settings: %d %s", w.Code, w.Body.String())
	}
	data = decodeBody(t, w)["data"].(map[string]interface{})
	if data["settings"] != nil {
		t.Fatalf("clear room should restore inheritance, got %+v", data["settings"])
	}
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatal(err)
	}
	if room.ReceiptSettings != nil {
		t.Fatalf("room override not cleared: %+v", room.ReceiptSettings)
	}
	var clearAudits int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_type = ? AND target_id = ?", roomReceiptSettingsClearAuditAction, "room", roomID).
		Count(&clearAudits).Error; err != nil {
		t.Fatal(err)
	}
	if clearAudits != 1 {
		t.Fatalf("room clear audit count = %d, want 1", clearAudits)
	}
}

func TestRoomReceiptSettingsRequireEditAndLedgerScope(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "room-settings-owner")
	shared := createSharedLedger(t, env, owner.token, "房源收据设置权限台账")
	w := doJSON(env.r, http.MethodPost, "/api/rental/rooms?ledger_id="+itoa(shared), owner.token,
		map[string]interface{}{"community": "A区", "room_no": "809"})
	if w.Code != http.StatusOK {
		t.Fatalf("seed shared room: %d %s", w.Code, w.Body.String())
	}
	roomID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	memberID, memberToken := mkUser(t, env, "room-settings-viewer", UserStatusActive)
	addActiveMember(t, env, shared, memberID, ModulePerms{ModuleRooms: PermView})
	path := fmt.Sprintf("/api/rental/rooms/%d/receipt-settings", roomID)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		var body interface{}
		if method == http.MethodPut {
			body = defaultReceiptSettings()
		}
		if w := doJSON(env.r, method, path, memberToken, body); w.Code != http.StatusForbidden {
			t.Fatalf("%s view-only member = %d, want 403: %s", method, w.Code, w.Body.String())
		}
	}

	outside := newPersonalLedger(t, env, "room-settings-outsider")
	if w := doJSON(env.r, http.MethodGet, path, outside.token, nil); w.Code != http.StatusNotFound {
		t.Fatalf("foreign ledger room = %d, want 404: %s", w.Code, w.Body.String())
	}
}

func TestReceiptSettingsPriorityRoomTenantGlobal(t *testing.T) {
	env := setupEnv(t)
	global := defaultReceiptSettings()
	global.Fields["issuer"] = true
	global.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "全局", Enabled: true}}
	if err := sysconfig.UpdateConfig(env.db, receiptSettingsConfigKey, mustReceiptSettingsJSON(global), env.adminID); err != nil {
		t.Fatal(err)
	}
	roomID, tenantID := seedTenantWithRoom(t, env, "P-101", "甲", "2026-01-01", "")
	roomSettings := defaultReceiptSettings()
	roomSettings.Fields["unit_price"] = false
	roomSettings.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "房源", Enabled: true}}
	if err := env.db.Model(&Room{}).Where("id = ?", roomID).Update("receipt_settings", mustReceiptSettingsJSON(roomSettings)).Error; err != nil {
		t.Fatal(err)
	}

	// 租户未单独设置时，房源覆盖优先于用户全局。
	bill := Bill{TenantID: tenantID, RoomID: roomID, LedgerID: env.personalLedger}
	got := snapshotBillReceiptSettings(env.db, &bill, env.adminID)
	if got == nil || got.Fields["unit_price"] || got.CustomFields[0].Value != "房源" {
		t.Fatalf("room fallback = %+v", got)
	}

	// 租户单独设置比房源更具体，仍然最高。
	tenantSettings := defaultReceiptSettings()
	tenantSettings.Fields["remark"] = false
	tenantSettings.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "租户", Enabled: true}}
	if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Update("receipt_settings", mustReceiptSettingsJSON(tenantSettings)).Error; err != nil {
		t.Fatal(err)
	}
	got = snapshotBillReceiptSettings(env.db, &bill, env.adminID)
	if got == nil || got.Fields["remark"] || got.CustomFields[0].Value != "租户" {
		t.Fatalf("tenant should beat room override: %+v", got)
	}

	var tenant Tenant
	if err := env.db.First(&tenant, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	payload := tenantReceiptSettingsPayload(env.db, &tenant, env.adminID)
	if own, ok := payload["settings"].(*ReceiptSettings); !ok || own == nil {
		t.Fatal("tenant payload should expose its explicit override")
	}
	effective := payload["effective"].(ReceiptSettings)
	if effective.Fields["remark"] || effective.CustomFields[0].Value != "租户" {
		t.Fatalf("tenant effective payload = %+v", effective)
	}

	// 清掉租户覆盖后，租户的“继承”以房源覆盖为准。
	if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).Update("receipt_settings", nil).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.First(&tenant, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	payload = tenantReceiptSettingsPayload(env.db, &tenant, env.adminID)
	if own, ok := payload["settings"].(*ReceiptSettings); ok && own != nil {
		t.Fatalf("cleared tenant should inherit, got %+v", own)
	}
	effective = payload["effective"].(ReceiptSettings)
	if effective.Fields["unit_price"] || effective.CustomFields[0].Value != "房源" {
		t.Fatalf("tenant inherited effective payload = %+v", effective)
	}

	// 都没覆盖时回落到用户全局。
	if err := env.db.Model(&Room{}).Where("id = ?", roomID).Update("receipt_settings", nil).Error; err != nil {
		t.Fatal(err)
	}
	got = snapshotBillReceiptSettings(env.db, &Bill{TenantID: tenantID, RoomID: roomID, LedgerID: env.personalLedger}, env.adminID)
	if got == nil || !got.Fields["issuer"] || got.CustomFields[0].Value != "全局" {
		t.Fatalf("global fallback = %+v", got)
	}
}

func TestApplyReceiptSettingsToExistingBills(t *testing.T) {
	env := setupEnv(t)
	global := defaultReceiptSettings()
	global.Fields["issuer"] = true
	global.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "全局", Enabled: true}}
	if err := sysconfig.UpdateConfig(env.db, receiptSettingsConfigKey, mustReceiptSettingsJSON(global), env.adminID); err != nil {
		t.Fatal(err)
	}

	roomA, tenantA := seedTenantWithRoom(t, env, "A-101", "甲", "2026-01-01", "")
	roomB, _ := seedTenantWithRoom(t, env, "B-101", "乙", "2026-01-01", "")
	roomC, tenantC := seedTenantWithRoom(t, env, "C-101", "丙", "2026-01-01", "")

	roomSettings := defaultReceiptSettings()
	roomSettings.Fields["unit_price"] = false
	roomSettings.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "房源", Enabled: true}}
	if err := env.db.Model(&Room{}).Where("id = ?", roomA).Update("receipt_settings", mustReceiptSettingsJSON(roomSettings)).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Room{}).Where("id = ?", roomC).Update("receipt_settings", mustReceiptSettingsJSON(roomSettings)).Error; err != nil {
		t.Fatal(err)
	}
	tenantSettings := defaultReceiptSettings()
	tenantSettings.Fields["remark"] = false
	tenantSettings.CustomFields = []ReceiptCustomField{{Key: "source", Label: "来源", Value: "租户", Enabled: true}}
	if err := env.db.Model(&Tenant{}).Where("id = ?", tenantC).Update("receipt_settings", mustReceiptSettingsJSON(tenantSettings)).Error; err != nil {
		t.Fatal(err)
	}

	billA := createBillWithTenant(t, env, roomA, env.personalLedger, "2026-03", "甲")
	billB := createBillWithTenant(t, env, roomB, env.personalLedger, "2026-03", "乙")
	billC := createBillWithTenant(t, env, roomC, env.personalLedger, "2026-03", "丙")
	if err := env.db.Model(&Bill{}).Where("id = ?", billA).Update("tenant_id", tenantA).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Bill{}).Where("id = ?", billC).Update("tenant_id", tenantC).Error; err != nil {
		t.Fatal(err)
	}

	old := defaultReceiptSettings()
	old.Fields["issuer"] = false
	old.Fields["unit_price"] = true
	if err := env.db.Model(&Bill{}).Where("id IN ?", []uint{billA, billB, billC}).
		Update("receipt_settings", mustReceiptSettingsJSON(old)).Error; err != nil {
		t.Fatal(err)
	}

	other := newPersonalLedger(t, env, "apply-other-ledger")
	otherBill := createBillWithTenant(t, env, 99999, other.ledgerID, "2026-03", "外台账")
	if err := env.db.Model(&Bill{}).Where("id = ?", otherBill).
		Update("receipt_settings", mustReceiptSettingsJSON(old)).Error; err != nil {
		t.Fatal(err)
	}

	w := doJSON(env.r, http.MethodPost, "/api/rental/receipt-settings/apply-to-bills", env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("apply settings: %d %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "updated"); got != float64(3) {
		t.Fatalf("apply updated = %v, want 3", got)
	}

	loaded := func(id uint) ReceiptSettings {
		t.Helper()
		var bill Bill
		if err := env.db.First(&bill, id).Error; err != nil {
			t.Fatal(err)
		}
		if bill.ReceiptSettings == nil {
			t.Fatalf("bill %d snapshot is nil after apply", id)
		}
		return *bill.ReceiptSettings
	}
	a := loaded(billA)
	if a.Fields["unit_price"] || len(a.CustomFields) != 1 || a.CustomFields[0].Value != "房源" {
		t.Fatalf("billA should use room override: %+v", a)
	}
	b := loaded(billB)
	if !b.Fields["issuer"] || len(b.CustomFields) != 1 || b.CustomFields[0].Value != "全局" {
		t.Fatalf("billB should use user global: %+v", b)
	}
	c := loaded(billC)
	if c.Fields["remark"] || len(c.CustomFields) != 1 || c.CustomFields[0].Value != "租户" {
		t.Fatalf("billC should use tenant override: %+v", c)
	}
	// 没有账单编辑权限的别的台账，不能被动到。
	if o := loaded(otherBill); o.Fields["issuer"] || !o.Fields["unit_price"] {
		t.Fatalf("other ledger bill was modified: %+v", o)
	}

	var auditRow database.AuditLog
	if err := env.db.Where("action = ? AND target_type = ? AND target_id = ?", userReceiptSettingsApplyAuditAction, "user", env.adminID).
		Order("id DESC").First(&auditRow).Error; err != nil {
		t.Fatalf("missing apply audit: %v", err)
	}
	var detail map[string]interface{}
	if err := json.Unmarshal([]byte(auditRow.Detail), &detail); err != nil {
		t.Fatal(err)
	}
	if detail["updated"] != float64(3) || detail["result"] != "success" {
		t.Fatalf("apply audit detail = %+v", detail)
	}

	// 重复点幂等：快照仍是同一套设置。
	if w := doJSON(env.r, http.MethodPost, "/api/rental/receipt-settings/apply-to-bills", env.token, nil); w.Code != http.StatusOK {
		t.Fatalf("reapply settings: %d %s", w.Code, w.Body.String())
	}
	if again := loaded(billA); again.CustomFields[0].Value != "房源" {
		t.Fatalf("reapply changed billA snapshot: %+v", again)
	}

	// 别的账号只能应用于自己有账单编辑权的台账：个人台账里没有账单，
	// 返回 0 张即可，别人的账单不会动（上方 otherBill 已断言）。
	viewer := newPersonalLedger(t, env, "apply-viewer")
	w = doJSON(env.r, http.MethodPost, "/api/rental/receipt-settings/apply-to-bills", viewer.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("viewer apply = %d, want 200: %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "updated"); got != float64(0) {
		t.Fatalf("viewer apply updated = %v, want 0", got)
	}
}
