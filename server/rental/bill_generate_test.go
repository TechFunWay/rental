package rental

import (
	"net/http"
	"strings"
	"testing"
)

// createHistoricalBillForCoverage 通过真实建单接口造一张历史账单，可选立即收清。
// 返回账单 ID 与接口回显，便于后续断言历史单未被新单覆盖。
func createHistoricalBillForCoverage(t *testing.T, env *testEnv, roomID uint, period, start, end string, pay bool) map[string]interface{} {
	t.Helper()
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": roomID, "period": period,
		"coverage_start": start, "coverage_end": end,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create historical bill: %d %s", w.Code, w.Body.String())
	}
	bill := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if pay {
		id := uint(num(bill["id"]))
		w = env.do(http.MethodPost, "/api/rental/bills/"+itoa(id)+"/pay", map[string]interface{}{
			"amount": num(bill["payable"]),
		})
		if w.Code != http.StatusOK {
			t.Fatalf("pay historical bill: %d %s", w.Code, w.Body.String())
		}
		bill = field(t, decodeBody(t, w), "data").(map[string]interface{})
	}
	return bill
}

func TestBillGenerateSkipsPaidHistoricalPeriod(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "HD01", 1000, 20, 30)
	paid := createHistoricalBillForCoverage(t, env, room.ID, "2026-11", "2026-11-01", "2026-11-30", true)
	if paid["status"] != billStatusPaid {
		t.Fatalf("fixture status = %v, want paid", paid["status"])
	}

	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-11"})
	if w.Code != http.StatusOK {
		t.Fatalf("generate paid period: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(data["created"]) != 0 || num(data["skipped"]) != 1 {
		t.Fatalf("generate result = %v, want created=0 skipped=1", data)
	}
	if got := len(billsOfRoom(t, env, room.ID, "2026-11")); got != 1 {
		t.Fatalf("paid historical period must stay unique, got %d bills", got)
	}
}

// TestBillGenerateSkipsPaidHistoricalCoverage 复现历史周期单已收后，自动补历史月
// 仍借 legacy monthly overlay 生成新未缴单的问题。
func TestBillGenerateSkipsPaidHistoricalCoverage(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "HD02", 1000, 20, 30)
	createHistoricalBillForCoverage(t, env, room.ID, "2026-09", "2026-09-01", "2026-11-30", true)

	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-11"})
	if w.Code != http.StatusOK {
		t.Fatalf("generate overlapping historical month: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(data["created"]) != 0 || num(data["skipped"]) != 1 {
		t.Fatalf("generate result = %v, want created=0 skipped=1", data)
	}
	var count int64
	if err := env.db.Model(&Bill{}).Where("room_id = ?", room.ID).Count(&count).Error; err != nil {
		t.Fatalf("count bills: %v", err)
	}
	if count != 1 {
		t.Fatalf("paid historical coverage must not gain an unpaid overlay, got %d bills", count)
	}
}

func TestBillCreateRejectsCustomCoverageOverlap(t *testing.T) {
	for _, tc := range []struct {
		name string
		pay  bool
	}{
		{name: "未收历史单", pay: false},
		{name: "已收历史单", pay: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupEnv(t)
			room := seedBillRequestRoom(t, env, "HD03", 1000, 20, 30)
			createHistoricalBillForCoverage(t, env, room.ID, "2026-10", "2026-10-01", "2026-11-30", tc.pay)

			w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
				"room_id": room.ID, "period": "2026-11",
				"coverage_start": "2026-11-01", "coverage_end": "2026-11-30",
			})
			if w.Code != http.StatusBadRequest {
				t.Fatalf("overlapping custom coverage = %d, want 400: %s", w.Code, w.Body.String())
			}
			if body := w.Body.String(); !strings.Contains(body, "重叠") {
				t.Fatalf("overlap error must be explicit, got %s", body)
			}
			var count int64
			if err := env.db.Model(&Bill{}).Where("room_id = ?", room.ID).Count(&count).Error; err != nil {
				t.Fatalf("count bills: %v", err)
			}
			if count != 1 {
				t.Fatalf("overlapping custom bill must not persist, got %d bills", count)
			}
		})
	}
}

// TestBillCreateRejectsOverlapWithLegacyEmptyCoverage 老账单没有 coverage 快照时，
// 必须按账期整月参与防重，不能被旧校验直接跳过。
func TestBillCreateRejectsOverlapWithLegacyEmptyCoverage(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "HD04", 1000, 20, 30)
	legacy := Bill{
		UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID,
		Period: "2026-11", RoomNo: room.RoomNo, Rent: 1000,
		TotalAmount: 1000, Payable: 1000, PaidAmount: 1000, Status: billStatusPaid,
	}
	if err := env.db.Create(&legacy).Error; err != nil {
		t.Fatalf("seed legacy bill: %v", err)
	}

	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"coverage_start": "2026-10-01", "coverage_end": "2026-11-30",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("legacy overlap create = %d, want 400: %s", w.Code, w.Body.String())
	}
	if body := w.Body.String(); !strings.Contains(body, "重叠") {
		t.Fatalf("legacy overlap error must be explicit, got %s", body)
	}
}

// TestRegisterFirstBillSkipsPaidHistoricalCoverage 自动首期与一键生成共用同一
// 防重出口：历史周期单已收时，登记租户仍成功，但不得再产生未缴首期单。
func TestRegisterFirstBillSkipsPaidHistoricalCoverage(t *testing.T) {
	env := setupEnv(t)
	roomID := seedRentRoom(t, env, "HD05", 1000)
	createHistoricalBillForCoverage(t, env, roomID, "2026-10", "2026-10-01", "2026-12-31", true)

	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "历史防重租户", "move_in_date": "2026-11-05",
		"create_first_bill": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("register tenant: %d %s", w.Code, w.Body.String())
	}
	var count int64
	if err := env.db.Model(&Bill{}).Where("room_id = ?", roomID).Count(&count).Error; err != nil {
		t.Fatalf("count bills: %v", err)
	}
	if count != 1 {
		t.Fatalf("auto first bill must skip paid historical coverage, got %d bills", count)
	}
}

func TestBillCreateDuplicatePaidPeriodReturnsExplicitError(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "HD06", 1000, 20, 30)
	createHistoricalBillForCoverage(t, env, room.ID, "2026-11", "2026-11-01", "2026-11-30", true)

	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-11",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("duplicate paid period = %d, want 400: %s", w.Code, w.Body.String())
	}
	if body := w.Body.String(); !strings.Contains(body, "已存在") {
		t.Fatalf("duplicate error must be explicit, got %s", body)
	}
}

func TestGenerateBillForRoomHandlesLegacyZeroLedger(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: LegacySharedLedgerID, RoomNo: "HD07", DefaultRent: 1000}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed legacy room: %v", err)
	}
	legacy := Bill{
		UserID: env.adminID, LedgerID: LegacySharedLedgerID, RoomID: room.ID,
		Period: "2026-11", RoomNo: room.RoomNo, Rent: 1000,
		TotalAmount: 1000, Payable: 1000, PaidAmount: 1000, Status: billStatusPaid,
	}
	if err := env.db.Create(&legacy).Error; err != nil {
		t.Fatalf("seed legacy bill: %v", err)
	}
	bill, created, err := generateBillForRoom(env.db, &room, "2026-11", env.adminID)
	if err != nil {
		t.Fatalf("generate legacy zero ledger: %v", err)
	}
	if created || bill != nil {
		t.Fatalf("legacy org_id=0 bill must block generation, got bill=%v created=%v", bill, created)
	}
}

func TestGenerateBillForRoomFallsBackToLegacyRoomNo(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "HD08", DefaultRent: 1000}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed room: %v", err)
	}
	legacy := Bill{
		UserID: env.adminID, LedgerID: room.LedgerID, RoomID: 0,
		Period: "2026-11", RoomNo: room.RoomNo, Rent: 1000,
		TotalAmount: 1000, Payable: 1000, PaidAmount: 1000, Status: billStatusPaid,
	}
	if err := env.db.Create(&legacy).Error; err != nil {
		t.Fatalf("seed room-no-only bill: %v", err)
	}

	bill, created, err := generateBillForRoom(env.db, &room, "2026-11", env.adminID)
	if err != nil {
		t.Fatalf("generate room-no fallback: %v", err)
	}
	if created || bill != nil {
		t.Fatalf("legacy room_no bill must block generation, got bill=%v created=%v", bill, created)
	}
}

func TestGenerateBillForRoomKeepsLedgerIsolation(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "HD09", DefaultRent: 1000}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed room: %v", err)
	}
	other := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger + 1, RoomID: 0,
		Period: "2026-11", RoomNo: room.RoomNo, Rent: 1000,
		TotalAmount: 1000, Payable: 1000, Status: billStatusPaid,
	}
	if err := env.db.Create(&other).Error; err != nil {
		t.Fatalf("seed other-ledger bill: %v", err)
	}

	found, err := findBillForPeriod(env.db, &room, "2026-11")
	if err != nil {
		t.Fatalf("find bill: %v", err)
	}
	if found != nil {
		t.Fatalf("other ledger bill must not block current ledger, got %#v", found)
	}
}

func TestGenerateBillForRoomDoesNotRelyOnUniqueIndex(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "HD10", 1000, 20, 30)
	createHistoricalBillForCoverage(t, env, room.ID, "2026-11", "2026-11-01", "2026-11-30", true)
	for _, idx := range []string{"idx_rental_bill_ledger_period", "idx_rental_bill_room_period"} {
		if err := env.db.Exec("DROP INDEX IF EXISTS " + idx).Error; err != nil {
			t.Fatalf("drop %s: %v", idx, err)
		}
	}

	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-11"})
	if w.Code != http.StatusOK {
		t.Fatalf("generate without unique index: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(data["created"]) != 0 || num(data["skipped"]) != 1 {
		t.Fatalf("generate without unique index = %v, want created=0 skipped=1", data)
	}
}

func TestBillCreateRejectsCoverageStartPeriodMismatch(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "HD11", 1000, 20, 30)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-11",
		"coverage_start": "2026-10-31", "coverage_end": "2026-11-05",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("coverage/period mismatch = %d, want 400: %s", w.Code, w.Body.String())
	}
	if body := w.Body.String(); !strings.Contains(body, "起始月必须与账期一致") {
		t.Fatalf("mismatch error must be explicit, got %s", body)
	}
}
