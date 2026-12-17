package rental

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"smallgo/server/database"
)

func seedMeterP1Record(t *testing.T, env *testEnv, ledgerID, roomID uint, period, readAt string, water, elec, gas float64) MeterRecord {
	t.Helper()
	rec := MeterRecord{
		UserID: env.adminID, LedgerID: ledgerID, RoomID: roomID, Period: period, ReadAt: readAt,
		Water: water, Elec: elec, Gas: gas,
	}
	if err := env.db.Create(&rec).Error; err != nil {
		t.Fatalf("seed meter record: %v", err)
	}
	return rec
}

func meterP1Rooms(t *testing.T, env *testEnv, query string, token ...string) []string {
	t.Helper()
	tok := env.token
	if len(token) > 0 && token[0] != "" {
		tok = token[0]
	}
	w := doJSON(env.r, http.MethodGet, "/api/rental/meter-records?"+query, tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("meter list %s: %d %s", query, w.Code, w.Body.String())
	}
	items := itemsOf(t, w)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.(map[string]interface{})["room_no"].(string))
	}
	return out
}

func TestMeterListSortWhitelistAndFields(t *testing.T) {
	env := setupEnv(t)
	room30 := env.seedRoom("R30", 1000, 0)
	room10 := env.seedRoom("R10", 1000, 0)
	room20 := env.seedRoom("R20", 1000, 0)
	r30 := seedMeterP1Record(t, env, env.personalLedger, room30, "2026-09", "2026-09-05", 30, 300, 3)
	r10 := seedMeterP1Record(t, env, env.personalLedger, room10, "2026-08", "2026-08-20", 10, 100, 1)
	r20 := seedMeterP1Record(t, env, env.personalLedger, room20, "2026-10", "", 20, 200, 2)
	for _, bill := range []Bill{
		{RoomID: room30, LedgerID: env.personalLedger, Period: r30.Period, RoomNo: "R30", TotalAmount: 100},
		{RoomID: room10, LedgerID: env.personalLedger, Period: r10.Period, RoomNo: "R10", TotalAmount: 300},
		{RoomID: room20, LedgerID: env.personalLedger, Period: r20.Period, RoomNo: "R20", TotalAmount: 200},
	} {
		if err := env.db.Create(&bill).Error; err != nil {
			t.Fatalf("seed bill: %v", err)
		}
	}

	cases := []struct {
		field string
		want  []string
	}{
		{"period", []string{"R20", "R30", "R10"}},
		{"read_at", []string{"R30", "R10", "R20"}},
		{"room_no", []string{"R30", "R20", "R10"}},
		{"water", []string{"R30", "R20", "R10"}},
		{"elec", []string{"R30", "R20", "R10"}},
		{"gas", []string{"R30", "R20", "R10"}},
		{"bill_total", []string{"R10", "R20", "R30"}},
	}
	for _, tc := range cases {
		t.Run(tc.field, func(t *testing.T) {
			got := meterP1Rooms(t, env, "sort="+tc.field+"&order=desc")
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Fatalf("sort %s desc = %v, want %v", tc.field, got, tc.want)
			}
		})
	}
	if got := meterP1Rooms(t, env, "sort=not_a_field&order=desc"); fmt.Sprint(got) != fmt.Sprint([]string{"R20", "R30", "R10"}) {
		t.Fatalf("invalid sort fallback = %v", got)
	}
	if got := meterP1Rooms(t, env, "sort=room_no&order=asc&pageSize=1"); fmt.Sprint(got) != fmt.Sprint([]string{"R10"}) {
		t.Fatalf("sort must happen before pagination, got %v", got)
	}
}

func exportMeterP1CSV(t *testing.T, env *testEnv, query string, token ...string) [][]string {
	t.Helper()
	tok := env.token
	if len(token) > 0 && token[0] != "" {
		tok = token[0]
	}
	path := "/api/rental/meter-records/export"
	if query != "" {
		path += "?" + query
	}
	w := doJSON(env.r, http.MethodGet, path, tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("meter export %s: %d %s", query, w.Code, w.Body.String())
	}
	if !strings.HasPrefix(w.Body.String(), "\ufeff") {
		t.Fatal("meter export missing UTF-8 BOM")
	}
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(w.Body.String(), "\ufeff"))).ReadAll()
	if err != nil {
		t.Fatalf("parse meter export: %v\n%s", err, w.Body.String())
	}
	return records
}

func TestMeterExportFiltersSelectedIDsAndScope(t *testing.T) {
	env := setupEnv(t)
	roomA := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "阳光小区", RoomNo: "101"}
	roomB := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "阳光小区", RoomNo: "102"}
	roomC := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "翡翠湾", RoomNo: "201"}
	for i := range []*Room{&roomA, &roomB, &roomC} {
		if err := env.db.Create([]*Room{&roomA, &roomB, &roomC}[i]).Error; err != nil {
			t.Fatalf("seed room: %v", err)
		}
	}
	a := seedMeterP1Record(t, env, env.personalLedger, roomA.ID, "2026-08", "2026-08-01", 1, 10, 1)
	b := seedMeterP1Record(t, env, env.personalLedger, roomB.ID, "2026-09", "2026-09-01", 2, 20, 2)
	seedMeterP1Record(t, env, env.personalLedger, roomC.ID, "2026-09", "2026-09-02", 3, 30, 3)
	if err := env.db.Model(&MeterRecord{}).Where("id = ?", a.ID).Update("note", "=SUM(A1)").Error; err != nil {
		t.Fatal(err)
	}

	records := exportMeterP1CSV(t, env, "period_from=2026-08&period_to=2026-09&community=阳光小区")
	if len(records) != 3 || len(records[0]) != len(meterExportColumns) {
		t.Fatalf("filtered export shape = %d rows x %d cols, want 3 x %d", len(records), len(records[0]), len(meterExportColumns))
	}
	if got := len(meterP1Rooms(t, env, "period_from=2026-08&period_to=2026-09&community=阳光小区")); got != 2 {
		t.Fatalf("list/export filter mismatch: list=%d export=%d", got, len(records)-1)
	}
	foundFormulaCell := false
	for _, row := range records[1:] {
		for _, cell := range row {
			if cell == "'=SUM(A1)" {
				foundFormulaCell = true
			}
		}
	}
	if !foundFormulaCell {
		t.Fatalf("CSV formula injection guard missing: %v", records)
	}

	selected := exportMeterP1CSV(t, env, fmt.Sprintf("ids=%d&ids=%d,%d", a.ID, b.ID, a.ID))
	if len(selected) != 3 {
		t.Fatalf("selected export rows = %d, want header + 2 unique rows", len(selected))
	}

	other := newPersonalLedger(t, env, "meter-export-other")
	otherRoom := Room{UserID: other.userID, LedgerID: other.ledgerID, RoomNo: "OTHER"}
	if err := env.db.Create(&otherRoom).Error; err != nil {
		t.Fatal(err)
	}
	foreign := seedMeterP1Record(t, env, other.ledgerID, otherRoom.ID, "2026-10", "", 9, 9, 9)
	scoped := exportMeterP1CSV(t, env, fmt.Sprintf("ids=%d,%d", a.ID, foreign.ID))
	if len(scoped) != 2 {
		t.Fatalf("cross-ledger selected export leaked foreign row: %v", scoped)
	}
}

func TestMeterExportPermission(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "meter-export-owner")
	shared := createSharedLedger(t, env, owner.token, "抄表导出权限台账")
	room := Room{UserID: owner.userID, LedgerID: shared, RoomNo: "M1"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	seedMeterP1Record(t, env, shared, room.ID, "2026-10", "", 1, 2, 3)

	viewerID, viewerToken := mkUser(t, env, "meter-export-viewer", UserStatusActive)
	addActiveMember(t, env, shared, viewerID, ModulePerms{ModuleMeters: PermView})
	if records := exportMeterP1CSV(t, env, "ledger_id="+itoa(shared), viewerToken); len(records) != 2 {
		t.Fatalf("viewer export rows = %d, want header + 1", len(records))
	}
	noPermID, noPermToken := mkUser(t, env, "meter-export-noperm", UserStatusActive)
	addActiveMember(t, env, shared, noPermID, ModulePerms{ModuleRooms: PermView})
	w := doJSON(env.r, http.MethodGet, "/api/rental/meter-records/export?ledger_id="+itoa(shared), noPermToken, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("export without meters permission = %d, want 403", w.Code)
	}
}

func TestMeterBatchDeleteDedupePartialAuditAndNoCascade(t *testing.T) {
	env := setupEnv(t)
	room := env.seedRoom("M-batch", 1000, 0)
	a := seedMeterP1Record(t, env, env.personalLedger, room, "2026-08", "", 1, 2, 3)
	b := seedMeterP1Record(t, env, env.personalLedger, room, "2026-09", "", 4, 5, 6)
	bill := Bill{RoomID: room, LedgerID: env.personalLedger, Period: a.Period, RoomNo: "M-batch", TotalAmount: 88}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	photo := MeterPhoto{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room, Period: a.Period, Meter: "water", FileName: "meter.png"}
	if err := env.db.Create(&photo).Error; err != nil {
		t.Fatal(err)
	}

	w := env.do(http.MethodPost, "/api/rental/meter-records/batch-delete", map[string]interface{}{
		"ids": []uint{a.ID, a.ID, b.ID, 999999},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("batch delete: %d %s", w.Code, w.Body.String())
	}
	if got := int(field(t, decodeBody(t, w), "data", "deleted").(float64)); got != 2 {
		t.Fatalf("deleted = %d, want 2 (dedupe + missing skipped)", got)
	}
	var count int64
	env.db.Model(&MeterRecord{}).Where("id IN ?", []uint{a.ID, b.ID}).Count(&count)
	if count != 0 {
		t.Fatalf("meter records left after batch delete = %d", count)
	}
	env.db.Model(&Bill{}).Where("id = ?", bill.ID).Count(&count)
	if count != 1 {
		t.Fatal("batch delete must not cascade into bills")
	}
	env.db.Model(&MeterPhoto{}).Where("id = ?", photo.ID).Count(&count)
	if count != 1 {
		t.Fatal("batch delete must not cascade into meter photos")
	}
	var logs []database.AuditLog
	if err := env.db.Where("action = ?", "rental_meter_batch_delete").Find(&logs).Error; err != nil || len(logs) != 1 {
		t.Fatalf("batch delete audit logs = %d, err=%v", len(logs), err)
	}
}

func TestMeterBatchDeleteLimitPermissionAndLedgerScope(t *testing.T) {
	env := setupEnv(t)
	tooMany := make([]uint, meterBatchDeleteMaxIDs+1)
	for i := range tooMany {
		tooMany[i] = uint(i + 1)
	}
	if w := env.do(http.MethodPost, "/api/rental/meter-records/batch-delete", map[string]interface{}{"ids": tooMany}); w.Code != http.StatusBadRequest {
		t.Fatalf("batch delete over limit = %d, want 400", w.Code)
	}

	owner := newPersonalLedger(t, env, "meter-batch-owner")
	shared := createSharedLedger(t, env, owner.token, "抄表批量权限台账")
	room := Room{UserID: owner.userID, LedgerID: shared, RoomNo: "M1"}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	rec := seedMeterP1Record(t, env, shared, room.ID, "2026-10", "", 1, 2, 3)
	editorID, editorToken := mkUser(t, env, "meter-batch-editor", UserStatusActive)
	addActiveMember(t, env, shared, editorID, ModulePerms{ModuleMeters: PermEdit})
	w := doJSON(env.r, http.MethodPost, "/api/rental/meter-records/batch-delete?ledger_id="+itoa(shared), editorToken, map[string]interface{}{"ids": []uint{rec.ID}})
	if w.Code != http.StatusForbidden {
		t.Fatalf("batch delete with edit only = %d, want 403", w.Code)
	}

	other := newPersonalLedger(t, env, "meter-batch-other")
	otherRoom := Room{UserID: other.userID, LedgerID: other.ledgerID, RoomNo: "OTHER"}
	if err := env.db.Create(&otherRoom).Error; err != nil {
		t.Fatal(err)
	}
	foreign := seedMeterP1Record(t, env, other.ledgerID, otherRoom.ID, "2026-10", "", 9, 9, 9)
	memberID, memberToken := mkUser(t, env, "meter-batch-full", UserStatusActive)
	addActiveMember(t, env, shared, memberID, ModulePerms{ModuleMeters: PermFull})
	w = doJSON(env.r, http.MethodPost, "/api/rental/meter-records/batch-delete?ledger_id="+itoa(shared), memberToken, map[string]interface{}{"ids": []uint{rec.ID, foreign.ID}})
	if w.Code != http.StatusOK {
		t.Fatalf("partial batch delete: %d %s", w.Code, w.Body.String())
	}
	if got := int(field(t, decodeBody(t, w), "data", "deleted").(float64)); got != 1 {
		t.Fatalf("partial deleted = %d, want 1", got)
	}
	var count int64
	env.db.Model(&MeterRecord{}).Where("id = ?", foreign.ID).Count(&count)
	if count != 1 {
		t.Fatal("cross-ledger record was deleted")
	}
}

func TestMeterBatchDeleteRollback(t *testing.T) {
	env := setupEnv(t)
	room := env.seedRoom("M-rollback", 1000, 0)
	a := seedMeterP1Record(t, env, env.personalLedger, room, "2026-08", "", 1, 2, 3)
	b := seedMeterP1Record(t, env, env.personalLedger, room, "2026-09", "", 4, 5, 6)
	if err := env.db.Exec(fmt.Sprintf("CREATE TRIGGER fail_meter_delete BEFORE DELETE ON meter_records WHEN OLD.id = %d BEGIN SELECT RAISE(ABORT, 'forced delete failure'); END", b.ID)).Error; err != nil {
		t.Fatalf("create fail trigger: %v", err)
	}
	w := env.do(http.MethodPost, "/api/rental/meter-records/batch-delete", map[string]interface{}{"ids": []uint{a.ID, b.ID}})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("forced batch delete = %d, want 500: %s", w.Code, w.Body.String())
	}
	var count int64
	env.db.Model(&MeterRecord{}).Where("id IN ?", []uint{a.ID, b.ID}).Count(&count)
	if count != 2 {
		t.Fatalf("rollback left %d records, want 2", count)
	}
	env.db.Model(&database.AuditLog{}).Where("action = ?", "rental_meter_batch_delete").Count(&count)
	if count != 0 {
		t.Fatal("failed batch delete must not write success audit")
	}
}
