package rental

import (
	"bytes"
	"net/http"
	"testing"
)

func TestBillExportMatchesListFilters(t *testing.T) {
	env := setupEnv(t)
	roomA := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "导出甲小区", RoomNo: "EXP-A"}
	roomB := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "导出乙小区", RoomNo: "EXP-B"}
	if err := env.db.Create(&roomA).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&roomB).Error; err != nil {
		t.Fatal(err)
	}
	bills := []Bill{
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomA.ID, RoomNo: roomA.RoomNo, Period: "2026-01", PayCycle: "monthly", Status: "unpaid", TenantName: "Alpha", TotalAmount: 100},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomA.ID, RoomNo: roomA.RoomNo, Period: "2026-02", PayCycle: "quarterly", Status: "paid", TenantName: "Beta", TotalAmount: 200},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomB.ID, RoomNo: roomB.RoomNo, Period: "2026-01", PayCycle: "monthly", Status: "unpaid", TenantName: "Alpha", TotalAmount: 300},
	}
	if err := env.db.Create(&bills).Error; err != nil {
		t.Fatal(err)
	}
	w := doJSON(env.r, http.MethodGet, "/api/rental/export?format=xlsx&ledger_id="+itoa(env.personalLedger)+"&community="+roomA.Community+"&status=unpaid&keyword=Alpha&bill_type=monthly", env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("export: %d %s", w.Code, w.Body.String())
	}
	records, err := readXLSXRecords(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("export rows = %d, want 2: %+v", len(records), records)
	}
	if records[1][0] != roomA.RoomNo || records[1][2] != "2026-01" {
		t.Fatalf("unexpected export row: %+v", records[1])
	}
}

func TestParseRoomNumberRejectsNonFiniteAndOverflow(t *testing.T) {
	for _, raw := range []string{"NaN", "Inf", "+Inf", "-1", "1000000001"} {
		if _, _, msg := parseRoomNumber("测试字段", raw); msg == "" {
			t.Errorf("parseRoomNumber(%q) should fail", raw)
		}
	}
	if v, set, msg := parseRoomNumber("测试字段", "12.5"); msg != "" || !set || v != 12.5 {
		t.Fatalf("valid number = %v/%v/%q", v, set, msg)
	}
}
