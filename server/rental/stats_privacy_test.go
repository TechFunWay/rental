package rental

import (
	"net/http"
	"strings"
	"testing"
)

// TestStatsRecentBillsFiltersTenantContactsByLedger 验证统计页的最近账单不会
// 把租户联系快照借给只有 analytics 权限的成员；即使该用户在个人台账有 tenants
// 权限，也必须按账单所属台账的 tenants 权限逐单裁剪。
func TestStatsRecentBillsFiltersTenantContactsByLedger(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "stats-owner")
	viewer := newPersonalLedger(t, env, "stats-viewer")
	shared := createSharedLedger(t, env, owner.token, "统计隐私台账")
	addActiveMember(t, env, shared, viewer.userID, ModulePerms{ModuleAnalytics: PermView})

	room := Room{UserID: owner.userID, LedgerID: shared, RoomNo: "PRIV-1", DefaultRent: 1000}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	const (
		phone  = "13800000001"
		idCard = "110101199001011234"
		masked = "110101********1234"
	)
	tenant := createEvidenceTenant(t, env, room, shared, "隐私租户", phone, idCard, true)
	bill := Bill{
		UserID: owner.userID, LedgerID: shared, RoomID: room.ID, TenantID: tenant.ID,
		Period: "2026-12", CoverageStart: "2026-12-01", CoverageEnd: "2026-12-31",
		RoomNo: room.RoomNo, TenantName: tenant.Name, TotalAmount: 1000, Payable: 1000,
		Status: billStatusUnpaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if len(bill.TenantContacts) != 1 {
		t.Fatalf("fixture contacts = %+v", bill.TenantContacts)
	}

	path := "/api/rental/stats?ledger_id=" + itoa(shared)
	w := doJSON(env.r, http.MethodGet, path, viewer.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stats without tenants permission: %d %s", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	if strings.Contains(raw, phone) || strings.Contains(raw, masked) {
		t.Fatalf("stats leaked tenant contact snapshot: %s", raw)
	}
	recent := field(t, decodeBody(t, w), "data", "recent_bills").([]interface{})
	if len(recent) != 1 {
		t.Fatalf("recent bills = %d, want 1", len(recent))
	}
	if _, exists := recent[0].(map[string]interface{})["tenant_contacts"]; exists {
		t.Fatalf("recent bill should omit tenant_contacts without tenants:view: %#v", recent[0])
	}

	stored, err := marshalPerms(ModulePerms{ModuleAnalytics: PermView, ModuleTenants: PermView})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&LedgerMember{}).
		Where("user_id = ? AND org_id = ?", viewer.userID, shared).
		Update("perms", stored).Error; err != nil {
		t.Fatal(err)
	}
	w = doJSON(env.r, http.MethodGet, path, viewer.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stats with tenants permission: %d %s", w.Code, w.Body.String())
	}
	recent = field(t, decodeBody(t, w), "data", "recent_bills").([]interface{})
	contacts, _ := recent[0].(map[string]interface{})["tenant_contacts"].([]interface{})
	if len(contacts) != 1 {
		t.Fatalf("recent bill contacts with tenants:view = %#v", contacts)
	}
	contact := contacts[0].(map[string]interface{})
	if contact["phone"] != phone || contact["id_card_masked"] != masked {
		t.Fatalf("contact snapshot = %#v", contact)
	}
}
