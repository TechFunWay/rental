package rental

import (
	"fmt"
	"net/http"
	"testing"
)

// 收据「抄表日期」必须来自抄表台账 read_at（实际上门/记读数那天），
// 不能拿账单或台账的 created_at 冒充；批量单据、详情与租户门户保持一致。
func TestBillReceiptReadAtFromMeterRecord(t *testing.T) {
	env := setupEnv(t)
	roomA := seedBillRequestRoom(t, env, "RAT01", 1000, 0, 0)
	roomB := seedBillRequestRoom(t, env, "RAT02", 1000, 0, 0)

	createWithReadAt := func(room *Room, readAt string) uint {
		t.Helper()
		w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
			"room_id": room.ID, "period": "2026-09", "read_at": readAt,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("create bill read_at=%s: %d %s", readAt, w.Code, w.Body.String())
		}
		return uint(num(field(t, decodeBody(t, w), "data", "id")))
	}
	billA := createWithReadAt(roomA, "2026-09-25")
	billB := createWithReadAt(roomB, "2026-09-18")

	// 故意把账单创建时间改到另一个日期，确认接口返回的 read_at 不是 created_at。
	if err := env.db.Model(&Bill{}).Where("id IN ?", []uint{billA, billB}).
		UpdateColumn("created_at", "2026-12-05 10:00:00").Error; err != nil {
		t.Fatal(err)
	}

	// 详情接口：返回实际抄表日期。
	detail := field(t, decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", billA), nil)), "data").(map[string]interface{})
	if got := field(t, detail, "bill", "read_at"); got != "2026-09-25" {
		t.Fatalf("detail read_at = %v, want 2026-09-25", got)
	}

	// 批量单据接口：多房间各取各的台账日期，不能串房，也不能退化成 created_at。
	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/receipts?ids=%d,%d", billA, billB), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("batch receipts: %d %s", w.Code, w.Body.String())
	}
	rows := field(t, decodeBody(t, w), "data", "bills").([]interface{})
	got := map[uint]string{}
	for _, raw := range rows {
		row := raw.(map[string]interface{})
		bill := row["bill"].(map[string]interface{})
		got[uint(num(bill["id"]))] = bill["read_at"].(string)
	}
	if got[billA] != "2026-09-25" || got[billB] != "2026-09-18" {
		t.Fatalf("batch read_at = %#v, want A=2026-09-25 B=2026-09-18", got)
	}

	// 台账改日期后，详情实时跟随最新 read_at；清空后返回空串，不回落 created_at。
	if err := env.db.Model(&MeterRecord{}).Where("room_id = ? AND period = ?", roomA.ID, "2026-09").
		Update("read_at", "2026-09-20").Error; err != nil {
		t.Fatal(err)
	}
	detail = field(t, decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", billA), nil)), "data").(map[string]interface{})
	if got := field(t, detail, "bill", "read_at"); got != "2026-09-20" {
		t.Fatalf("detail after ledger update read_at = %v, want 2026-09-20", got)
	}
	if err := env.db.Model(&MeterRecord{}).Where("room_id = ? AND period = ?", roomA.ID, "2026-09").
		Update("read_at", "").Error; err != nil {
		t.Fatal(err)
	}
	detail = field(t, decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", billA), nil)), "data").(map[string]interface{})
	if got := field(t, detail, "bill", "read_at"); got != "" {
		t.Fatalf("detail after clearing read_at = %v, want empty (not created_at)", got)
	}
}

func TestPortalBillReceiptReadAt(t *testing.T) {
	f := newPortalFixture(t, "809", "甲", "2026-01-01", "")
	w := f.env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": f.roomID, "period": "2026-02", "read_at": "2026-01-15",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())
	}
	billID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	if err := f.env.db.Model(&Bill{}).Where("id = ?", billID).
		UpdateColumn("created_at", "2026-02-05 09:00:00").Error; err != nil {
		t.Fatal(err)
	}
	w = portalGet(f.env, f.tenant, fmt.Sprintf("/api/rental/portal/bills/%d/receipt", billID))
	if w.Code != http.StatusOK {
		t.Fatalf("portal receipt: %d %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "bill", "read_at"); got != "2026-01-15" {
		t.Fatalf("portal receipt read_at = %v, want 2026-01-15", got)
	}

	// 门户历史账单没有台账记录：返回空串，由单据显示 —，不能拿 created_at。
	legacyID := createBillWithTenant(t, f.env, f.roomID, f.env.personalLedger, "2026-01", "甲")
	w = portalGet(f.env, f.tenant, fmt.Sprintf("/api/rental/portal/bills/%d/receipt", legacyID))
	if w.Code != http.StatusOK {
		t.Fatalf("portal legacy receipt: %d %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "bill", "read_at"); got != "" {
		t.Fatalf("portal legacy receipt read_at = %v, want empty", got)
	}
}

func TestReceiptSettingsReadAtDefaultsOnAndAcceptsToggle(t *testing.T) {
	env := setupEnv(t)
	// 老配置 JSON 没有 read_at 键：归一化后必须默认开启，避免老用户漏掉新字段。
	old, err := decodeReceiptSettings(`{"fields":{"tenant":false},"custom_fields":[]}`)
	if err != nil {
		t.Fatalf("decode old settings: %v", err)
	}
	if !old.Fields["read_at"] {
		t.Fatalf("old settings should default read_at=true, got %+v", old.Fields)
	}
	if old.Fields["tenant"] {
		t.Fatalf("old settings tenant=false should be preserved, got %+v", old.Fields)
	}

	settings := defaultReceiptSettings()
	settings.Fields["read_at"] = false
	w := doJSON(env.r, http.MethodPut, "/api/rental/receipt-settings", env.token, map[string]interface{}{"settings": settings})
	if w.Code != http.StatusOK {
		t.Fatalf("save read_at=false: %d %s", w.Code, w.Body.String())
	}
	got := receiptSettingsFromResponse(t, doJSON(env.r, http.MethodGet, "/api/rental/receipt-settings", env.token, nil))
	if got.Fields["read_at"] {
		t.Fatalf("saved read_at=false not persisted: %+v", got.Fields)
	}
}
