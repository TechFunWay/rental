package rental

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestBillReceiptsFilterBySelectedIDs(t *testing.T) {
	env := setupEnv(t)
	roomID := seedRoom(t, env, "PDF-001")
	first := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, RoomNo: "PDF-001", Period: "2026-01", TotalAmount: 310}
	second := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, RoomNo: "PDF-001", Period: "2026-02", TotalAmount: 310}
	if err := env.db.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/bills/receipts?ids=%d,%d", first.ID, second.ID), env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("receipts: %d %s", w.Code, w.Body.String())
	}
	data := decodeBody(t, w)["data"].(map[string]interface{})
	rows := data["bills"].([]interface{})
	if len(rows) != 2 {
		t.Fatalf("rows=%d want 2", len(rows))
	}
}

func TestBillReceiptsRejectInvalidSelectedIDs(t *testing.T) {
	env := setupEnv(t)
	for _, raw := range []string{"abc", "0", "1,2,", strings.Repeat("1,", 500) + "1"} {
		w := doJSON(env.r, http.MethodGet, "/api/rental/bills/receipts?ids="+raw, env.token, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("ids=%q status=%d want 400", raw, w.Code)
		}
	}
}
