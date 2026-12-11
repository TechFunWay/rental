package rental

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"
)

func TestLedgerColumnCacheConcurrentColdStart(t *testing.T) {
	env := setupEnv(t)
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			table := fmt.Sprintf("review_cold_table_%d", i%8)
			_ = ledgerColumnReady(env.db, table)
		}(i)
	}
	wg.Wait()
}

func TestStatsMonthOutstandingClampedAtZero(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "STATS-CLAMP", 100, 0, 0)
	period := time.Now().Format("2006-01")
	bill := Bill{
		UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: period,
		RoomNo: room.RoomNo, CalculationMode: calculationModeAuto,
		TotalAmount: 100, Payable: 100, PaidAmount: 150, Status: billStatusPaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatalf("create overpaid bill: %v", err)
	}
	w := env.do(http.MethodGet, "/api/rental/stats?period="+period, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stats: %d %s", w.Code, w.Body.String())
	}
	month := field(t, decodeBody(t, w), "data", "month").(map[string]interface{})
	if got := num(month["outstanding"]); got != 0 {
		t.Fatalf("month outstanding = %v, want 0", got)
	}
}

func TestPaymentDueUsesActualBillPayableAndCoverageEnd(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "DUE-ACTUAL", 100, 0, 0)
	period := time.Now().Format("2006-01")
	start := period + "-01"
	end := period + "-28"
	bill := Bill{
		UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: period,
		RoomNo: room.RoomNo, CalculationMode: calculationModeManual,
		CoverageStart: start, CoverageEnd: end, TotalAmount: 80, CarryIn: 20,
		Payable: 100, PaidAmount: 30, Status: billStatusPartial,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatalf("create bill: %v", err)
	}
	cfg := effectiveRoomBilling(env.db, room)
	cfg.PayDay = 15
	cfg.RemindDays = 30
	today := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	item := nextPaymentDue(env.db, room, cfg, today)
	if item == nil {
		t.Fatal("expected payment due item")
	}
	if item.BillID != bill.ID || item.ExpectedAmount != 100 {
		t.Fatalf("payment due bill/amount = %d/%v, want %d/100", item.BillID, item.ExpectedAmount, bill.ID)
	}
	if item.DueDate != "2026-12-29" {
		t.Fatalf("payment due date = %s, want 2026-12-29", item.DueDate)
	}
}
