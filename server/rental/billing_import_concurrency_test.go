package rental

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

func allowConcurrentBillingTestDB(t *testing.T, env *testEnv, conns int) {
	t.Helper()
	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(conns)
	sqlDB.SetMaxIdleConns(conns)
}

func TestImmediateTxSerializesConcurrentReadModifyWrite(t *testing.T) {
	env := setupEnv(t)
	allowConcurrentBillingTestDB(t, env, 2)
	roomID := env.seedRoom("TX01", 1000, 0)
	env.seedTenant(roomID, "事务租户")
	billID := env.createBill("TX01", "2026-01")

	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondStarted := make(chan struct{})
	secondEntered := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	defer release()

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- withImmediateTx(env.db, func(tx *gorm.DB) error {
			var bill Bill
			if err := tx.First(&bill, billID).Error; err != nil {
				return err
			}
			bill.PaidAmount = round2(bill.PaidAmount + 10)
			if err := tx.Save(&bill).Error; err != nil {
				return err
			}
			close(firstEntered)
			<-releaseFirst
			return nil
		})
	}()

	select {
	case <-firstEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("first immediate transaction did not reach barrier")
	}

	secondDone := make(chan error, 1)
	go func() {
		close(secondStarted)
		secondDone <- withImmediateTx(env.db, func(tx *gorm.DB) error {
			var bill Bill
			if err := tx.First(&bill, billID).Error; err != nil {
				return err
			}
			close(secondEntered)
			bill.PaidAmount = round2(bill.PaidAmount + 10)
			return tx.Save(&bill).Error
		})
	}()
	<-secondStarted

	select {
	case <-secondEntered:
		t.Error("second transaction entered before first committed; immediate lock was not effective")
	case <-time.After(100 * time.Millisecond):
	}
	release()

	if err := <-firstDone; err != nil {
		t.Fatalf("first transaction: %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second transaction: %v", err)
	}
	var bill Bill
	if err := env.db.First(&bill, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(bill.PaidAmount, 20) {
		t.Fatalf("paid amount = %v, want 20 (lost update)", bill.PaidAmount)
	}
}

func TestConcurrentBillPaymentsAccumulateAtomically(t *testing.T) {
	env := setupEnv(t)
	allowConcurrentBillingTestDB(t, env, 4)
	roomID := env.seedRoom("PAY-CONCURRENT", 1000, 0)
	env.seedTenant(roomID, "并发收款租户")
	billID := env.createBill("PAY-CONCURRENT", "2026-01")

	firstRead := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	defer release()
	var billQueries int32
	callbackName := "test:billing_pay_first_read_barrier"
	if err := env.db.Callback().Query().After("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "FROM `bills`") && atomic.AddInt32(&billQueries, 1) == 1 {
			close(firstRead)
			<-releaseFirst
		}
	}); err != nil {
		t.Fatalf("register query barrier: %v", err)
	}
	defer env.db.Callback().Query().Remove(callbackName)

	path := fmt.Sprintf("/api/rental/bills/%d/pay", billID)
	firstDone := make(chan int, 1)
	go func() {
		firstDone <- doJSON(env.r, http.MethodPost, path, env.token, map[string]interface{}{"amount": 100}).Code
	}()
	select {
	case <-firstRead:
	case <-time.After(5 * time.Second):
		t.Fatal("first payment did not reach bill-read barrier")
	}

	secondDone := make(chan int, 1)
	go func() {
		secondDone <- doJSON(env.r, http.MethodPost, path, env.token, map[string]interface{}{"amount": 100}).Code
	}()
	select {
	case code := <-secondDone:
		if code != http.StatusOK {
			t.Fatalf("second payment status = %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second payment timed out")
	}
	release()
	select {
	case code := <-firstDone:
		if code != http.StatusOK {
			t.Fatalf("first payment status = %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first payment timed out")
	}

	var bill Bill
	if err := env.db.First(&bill, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(bill.PaidAmount, 200) {
		t.Fatalf("paid amount = %v, want 200 (lost update)", bill.PaidAmount)
	}
	var payments []Payment
	if err := env.db.Where("bill_id = ?", billID).Find(&payments).Error; err != nil {
		t.Fatal(err)
	}
	if len(payments) != 2 {
		t.Fatalf("payment count = %d, want 2", len(payments))
	}
	var sum float64
	for i := range payments {
		sum += payments[i].Amount
	}
	if !almostEqual(sum, 200) {
		t.Fatalf("payment sum = %v, want 200", sum)
	}
}

func TestBillUpdatePaidAmountWritesAdjustmentPayments(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("PAY-ADJUST", 1000, 0)
	env.seedTenant(roomID, "调整流水租户")
	billID := env.createBill("PAY-ADJUST", "2026-01")
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{"amount": 100}); w.Code != http.StatusOK {
		t.Fatalf("initial payment: %d %s", w.Code, w.Body.String())
	}

	updatePaid := func(paid float64) {
		t.Helper()
		w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), map[string]interface{}{
			"room_id": roomID, "period": "2026-01", "paid_amount": paid,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("update paid %v: %d %s", paid, w.Code, w.Body.String())
		}
	}
	assertLedger := func(wantPaid float64, wantCount int) {
		t.Helper()
		var bill Bill
		if err := env.db.First(&bill, billID).Error; err != nil {
			t.Fatal(err)
		}
		if !almostEqual(bill.PaidAmount, wantPaid) {
			t.Fatalf("bill paid = %v, want %v", bill.PaidAmount, wantPaid)
		}
		var payments []Payment
		if err := env.db.Where("bill_id = ?", billID).Order("id ASC").Find(&payments).Error; err != nil {
			t.Fatal(err)
		}
		if len(payments) != wantCount {
			t.Fatalf("payment count = %d, want %d", len(payments), wantCount)
		}
		var sum float64
		for i := range payments {
			sum += payments[i].Amount
		}
		if !almostEqual(sum, wantPaid) {
			t.Fatalf("payment sum = %v, want %v", sum, wantPaid)
		}
	}

	updatePaid(250)
	assertLedger(250, 2)
	var adjustment Payment
	if err := env.db.Where("bill_id = ?", billID).Order("id DESC").First(&adjustment).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(adjustment.Amount, 150) {
		t.Fatalf("positive adjustment = %v, want 150", adjustment.Amount)
	}

	updatePaid(0)
	assertLedger(0, 3)
	var negativeAdjustment Payment
	if err := env.db.Where("bill_id = ? AND amount < 0", billID).First(&negativeAdjustment).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(negativeAdjustment.Amount, -250) {
		t.Fatalf("negative adjustment = %v, want -250", negativeAdjustment.Amount)
	}
}

func TestBillPaymentRollsBackWhenCarryoverPropagationFails(t *testing.T) {
	env := setupEnv(t)
	enableCarryover(t, env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "PAY-ROLLBACK")
	for _, period := range []string{"2026-01", "2026-02"} {
		if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": period}); w.Code != http.StatusOK {
			t.Fatalf("generate %s: %d %s", period, w.Code, w.Body.String())
		}
	}
	var first Bill
	if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2026-01").First(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Exec("CREATE TRIGGER fail_carry_update BEFORE UPDATE OF carry_in ON bills BEGIN SELECT RAISE(ABORT, 'forced carryover failure'); END;").Error; err != nil {
		t.Fatalf("create carryover failure trigger: %v", err)
	}
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", first.ID), map[string]interface{}{"amount": 100})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("payment with failed carryover = %d, want 500: %s", w.Code, w.Body.String())
	}
	var after Bill
	if err := env.db.First(&after, first.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(after.PaidAmount, 0) {
		t.Fatalf("paid amount after rollback = %v, want 0", after.PaidAmount)
	}
	var paymentCount int64
	if err := env.db.Model(&Payment{}).Where("bill_id = ?", first.ID).Count(&paymentCount).Error; err != nil {
		t.Fatal(err)
	}
	if paymentCount != 0 {
		t.Fatalf("payment count after rollback = %d, want 0", paymentCount)
	}
}

func TestValidateBillRequestAmountsFiniteAndBounded(t *testing.T) {
	nan := math.NaN()
	inf := math.Inf(1)
	neg := -1.0
	highMoney := 1_000_000_001.0
	highPrice := 1_000_001.0
	highMeter := 1_000_000_001.0
	cases := []struct {
		name string
		req  billRequest
	}{
		{"water price nan", billRequest{WaterPrice: &nan}},
		{"elec price inf", billRequest{ElecPrice: &inf}},
		{"gas price negative", billRequest{GasPrice: &neg}},
		{"peak price too high", billRequest{ElecPeakPrice: &highPrice}},
		{"valley price too high", billRequest{ElecValleyPrice: &highPrice}},
		{"water reading negative", billRequest{WaterNow: &neg}},
		{"elec reading too high", billRequest{ElecNow: &highMeter}},
		{"gas reading inf", billRequest{GasNow: &inf}},
		{"paid amount too high", billRequest{PaidAmount: &highMoney}},
		{"bill amount negative", billRequest{BillWaterAmount: &neg}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateBillRequestAmounts(&tc.req); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func billingImportCSV(rows ...string) string {
	return strings.Join(billColumns, ",") + "\n" + strings.Join(rows, "\n") + "\n"
}

func billingImportCSVRow(roomNo, tenant, period string, rent, paid float64) string {
	return strings.Join([]string{
		roomNo, tenant, period, formatPrice(rent),
		"0", "0", "0", "0", "0", "0",
		"5", "1.2", "3.5", "0", "0", formatPrice(paid), "并发回归导入", "按吨", "月付",
	}, ",")
}

func TestCSVImportRejectsTransferredSourceAndCustomOrder(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CSV-GUARD")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	id, order := createCustomOrderForTest(t, env, customOrderRequestBody(room.ID, []uint{source.ID}, "2026-02"))

	w := env.importCSVBody(billingImportCSV(
		billingImportCSVRow(room.RoomNo, "禁止修改", "2026-01", 999, 0),
		billingImportCSVRow(room.RoomNo, "禁止修改", "2026-02", 999, 0),
	))
	if w.Code != http.StatusOK {
		t.Fatalf("import status: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(data["failed"]) != 2 || num(data["updated"]) != 0 || num(data["created"]) != 0 {
		t.Fatalf("import result = %v, want two guarded failures", data)
	}
	var sourceAfter Bill
	if err := env.db.First(&sourceAfter, source.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(sourceAfter.Rent, 100) || !almostEqual(sourceAfter.TotalAmount, 100) {
		t.Fatalf("transferred source was modified: %+v", sourceAfter)
	}
	var orderAfter Bill
	if err := env.db.First(&orderAfter, id).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(orderAfter.Rent, order.Rent) || !almostEqual(orderAfter.TotalAmount, order.TotalAmount) {
		t.Fatalf("custom order was modified: before=%+v after=%+v", order, orderAfter)
	}
}

func TestCSVImportNewBillSetsCoverageAndRejectsOverlap(t *testing.T) {
	t.Run("new bill coverage", func(t *testing.T) {
		env := setupEnv(t)
		w := env.importCSVBody(billingImportCSV(billingImportCSVRow("CSV-COV", "覆盖租户", "2026-04", 1000, 0)))
		if w.Code != http.StatusOK {
			t.Fatalf("import: %d %s", w.Code, w.Body.String())
		}
		var bill Bill
		if err := env.db.Where("room_no = ? AND period = ?", "CSV-COV", "2026-04").First(&bill).Error; err != nil {
			t.Fatal(err)
		}
		if bill.CoverageStart == "" || bill.CoverageEnd == "" {
			t.Fatalf("new CSV bill missing coverage: %+v", bill)
		}
		if _, ok := parseCoverageDate(bill.CoverageStart, false); !ok {
			t.Fatalf("invalid coverage start %q", bill.CoverageStart)
		}
		if _, ok := parseCoverageDate(bill.CoverageEnd, true); !ok {
			t.Fatalf("invalid coverage end %q", bill.CoverageEnd)
		}
	})

	t.Run("overlap rejected", func(t *testing.T) {
		env := setupEnv(t)
		roomID := env.seedRoom("CSV-OVERLAP", 1000, 0)
		w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
			"room_id": roomID, "period": "2026-01",
			"coverage_start": "2026-01-01", "coverage_end": "2026-03-31",
		})
		if w.Code != http.StatusOK {
			t.Fatalf("seed overlapping bill: %d %s", w.Code, w.Body.String())
		}
		w = env.importCSVBody(billingImportCSV(billingImportCSVRow("CSV-OVERLAP", "重叠租户", "2026-02", 1000, 0)))
		if w.Code != http.StatusOK {
			t.Fatalf("import status: %d %s", w.Code, w.Body.String())
		}
		data := field(t, decodeBody(t, w), "data").(map[string]interface{})
		if num(data["failed"]) != 1 {
			t.Fatalf("overlap import result = %v, want failed=1", data)
		}
		errors := data["errors"].([]interface{})
		if len(errors) != 1 || !strings.Contains(errors[0].(map[string]interface{})["reason"].(string), "重叠") {
			t.Fatalf("overlap error = %v", errors)
		}
		var count int64
		if err := env.db.Model(&Bill{}).Where("room_id = ? AND period = ?", roomID, "2026-02").Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("overlapping import created %d bills", count)
		}
	})
}

func TestCSVImportRowRollsBackBillItemsPaymentAndTenantOnFailure(t *testing.T) {
	env := setupEnv(t)
	if err := env.db.Exec("CREATE TRIGGER fail_tenant_insert BEFORE INSERT ON tenants BEGIN SELECT RAISE(ABORT, 'forced tenant failure'); END;").Error; err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	w := env.importCSVBody(billingImportCSV(billingImportCSVRow("CSV-ROLLBACK", "回滚租户", "2026-01", 1000, 50)))
	if w.Code != http.StatusOK {
		t.Fatalf("import status: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(data["failed"]) != 1 {
		t.Fatalf("rollback import result = %v, want failed=1", data)
	}
	errors := data["errors"].([]interface{})
	if len(errors) != 1 || !strings.Contains(errors[0].(map[string]interface{})["reason"].(string), "forced tenant failure") {
		t.Fatalf("rollback error = %v", errors)
	}
	for _, tc := range []struct {
		name  string
		model interface{}
	}{
		{"rooms", &Room{}},
		{"bills", &Bill{}},
		{"bill_items", &BillItem{}},
		{"payments", &Payment{}},
		{"tenants", &Tenant{}},
	} {
		var count int64
		if err := env.db.Model(tc.model).Count(&count).Error; err != nil {
			t.Fatalf("count %s: %v", tc.name, err)
		}
		if count != 0 {
			t.Fatalf("%s count = %d after rollback, want 0", tc.name, count)
		}
	}
}

func TestCustomOrderCarryoverRebuiltAfterMergeAndDelete(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	enableCarryover(t, env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-CARRY-REBUILD")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	second := seedCustomOrderSourceBill(t, env, room, "2026-02", 100, 0, billStatusUnpaid)
	if err := env.db.Model(&Bill{}).Where("id = ?", second.ID).
		Updates(map[string]interface{}{"carry_in": 100, "payable": 200}).Error; err != nil {
		t.Fatalf("seed second carryover: %v", err)
	}

	id, custom := createCustomOrderForTest(t, env, customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03"))
	var secondAfterMerge Bill
	if err := env.db.First(&secondAfterMerge, second.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(secondAfterMerge.CarryIn, 0) || !almostEqual(secondAfterMerge.Payable, 100) {
		t.Fatalf("second bill after merge carry/payable = %v/%v, want 0/100", secondAfterMerge.CarryIn, secondAfterMerge.Payable)
	}
	if !almostEqual(custom.CarryIn, 100) || !almostEqual(custom.Payable, 200) {
		t.Fatalf("custom order chain carry/payable = %v/%v, want 100/200", custom.CarryIn, custom.Payable)
	}

	w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/custom-orders/%d", id), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete custom order: %d %s", w.Code, w.Body.String())
	}
	var secondAfterDelete Bill
	if err := env.db.First(&secondAfterDelete, second.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !almostEqual(secondAfterDelete.CarryIn, 100) || !almostEqual(secondAfterDelete.Payable, 200) {
		t.Fatalf("second bill after delete carry/payable = %v/%v, want 100/200", secondAfterDelete.CarryIn, secondAfterDelete.Payable)
	}
	if target, transferred, err := customOrderTransferTarget(env.db, source.ID); err != nil || transferred {
		t.Fatalf("source should be active after delete: target=%d transferred=%v err=%v", target, transferred, err)
	}
}

func TestConcurrentCustomOrderCreateIsIdempotent(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	allowConcurrentBillingTestDB(t, env, 4)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-CONCURRENT")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			results <- doJSON(env.r, http.MethodPost, "/api/rental/custom-orders", env.token, body)
		}()
	}
	close(start)
	ids := make([]uint, 0, 2)
	for i := 0; i < 2; i++ {
		select {
		case w := <-results:
			if w.Code != http.StatusOK {
				t.Fatalf("concurrent create status %d: %s", w.Code, w.Body.String())
			}
			ids = append(ids, uint(num(field(t, decodeBody(t, w), "data", "id"))))
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent custom order create timed out")
		}
	}
	if ids[0] != ids[1] {
		t.Fatalf("concurrent create returned different ids: %v", ids)
	}
	var metadataCount int64
	if err := env.db.Model(&CustomOrderSource{}).Where("source_bill_id = ?", source.ID).Count(&metadataCount).Error; err != nil {
		t.Fatal(err)
	}
	if metadataCount != 1 {
		t.Fatalf("metadata count = %d, want 1", metadataCount)
	}
}
