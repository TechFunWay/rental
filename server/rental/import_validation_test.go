package rental

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func billImportValidationRow(roomNo string) []string {
	row := make([]string, len(billColumns))
	row[0], row[1], row[2], row[3] = roomNo, "校验租户", "2026-10", "1000"
	for i := 4; i <= 9; i++ {
		row[i] = "0"
	}
	row[10], row[11], row[12] = "5", "1.2", "3.5"
	row[13], row[14], row[15] = "0", "0", "0"
	row[17], row[18] = "按吨", "月付"
	return row
}

func billImportValidationCSV(rows ...[]string) string {
	lines := []string{strings.Join(billColumns, ",")}
	for _, row := range rows {
		lines = append(lines, strings.Join(row, ","))
	}
	return strings.Join(lines, "\n") + "\n"
}

func billImportInvalidValues(field int) []string {
	overLimit := "1000000000.01"
	if field >= 10 && field <= 12 {
		overLimit = "1000000.01"
	}
	return []string{"NaN", "Inf", "-Inf", "-1", "not-a-number", overLimit}
}

func TestBillImportRejectsInvalidNumbersBeforeWriting(t *testing.T) {
	env := setupEnv(t)
	var rows [][]string
	for field := 3; field <= 15; field++ {
		for j, raw := range billImportInvalidValues(field) {
			row := billImportValidationRow(fmt.Sprintf("BAD-%02d-%02d", field, j))
			row[field] = raw
			rows = append(rows, row)
		}
	}

	w := env.importCSVBody(billImportValidationCSV(rows...))
	if w.Code != http.StatusOK {
		t.Fatalf("import status = %d, want 200: %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(data["failed"]) != float64(len(rows)) || num(data["created"]) != 0 || num(data["updated"]) != 0 {
		t.Fatalf("import result = %v, want all %d rows rejected", data, len(rows))
	}
	errors := data["errors"].([]interface{})
	if len(errors) == 0 {
		t.Fatal("missing row error details")
	}
	first := errors[0].(map[string]interface{})
	if num(first["line"]) != 2 || !strings.Contains(first["reason"].(string), "租金必须是有限数字") {
		t.Fatalf("first error = %v, want line 2 and finite-number reason", first)
	}

	for _, tc := range []struct {
		name  string
		model interface{}
	}{
		{"rooms", &Room{}},
		{"bills", &Bill{}},
		{"payments", &Payment{}},
	} {
		var count int64
		if err := env.db.Model(tc.model).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("invalid import wrote %d %s rows", count, tc.name)
		}
	}
}

func TestBillImportInvalidNumbersLeaveExistingBillUnchanged(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("IMPORT-EXISTING", 1000, 0)
	created := createBillWith(t, env, roomID, "2026-10", map[string]interface{}{
		"rent": 1000, "water_last": 10, "water_now": 20,
		"elec_last": 100, "elec_now": 150, "gas_last": 5, "gas_now": 8,
		"water_price": 5, "elec_price": 1.2, "gas_price": 3.5,
		"sanitation_fee": 10, "management_fee": 20,
	})
	billID := uint(num(created["id"]))
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{"amount": 300})
	if w.Code != http.StatusOK {
		t.Fatalf("pay bill: %d %s", w.Code, w.Body.String())
	}

	var before Bill
	if err := env.db.First(&before, billID).Error; err != nil {
		t.Fatal(err)
	}
	var beforePayments []Payment
	if err := env.db.Where("bill_id = ? AND org_id = ?", billID, env.personalLedger).Order("id ASC").Find(&beforePayments).Error; err != nil {
		t.Fatal(err)
	}

	var rows [][]string
	for field := 3; field <= 15; field++ {
		for _, raw := range billImportInvalidValues(field) {
			row := billImportValidationRow("IMPORT-EXISTING")
			row[3] = "9999"
			row[field] = raw
			rows = append(rows, row)
		}
	}
	w = env.importCSVBody(billImportValidationCSV(rows...))
	if w.Code != http.StatusOK {
		t.Fatalf("import status = %d, want 200: %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(data["failed"]) != float64(len(rows)) || num(data["updated"]) != 0 || num(data["created"]) != 0 {
		t.Fatalf("import result = %v, want all %d existing-bill rows rejected", data, len(rows))
	}

	var after Bill
	if err := env.db.First(&after, billID).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("existing bill changed after invalid import:\nbefore=%+v\nafter=%+v", before, after)
	}
	var afterPayments []Payment
	if err := env.db.Where("bill_id = ? AND org_id = ?", billID, env.personalLedger).Order("id ASC").Find(&afterPayments).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beforePayments, afterPayments) {
		t.Fatalf("payment history changed after invalid import:\nbefore=%+v\nafter=%+v", beforePayments, afterPayments)
	}
}

func TestBillImportPaidAmountDistinguishesBlankMissingAndZero(t *testing.T) {
	for _, tc := range []struct {
		name               string
		paid               string
		omitTrailing       bool
		wantPaid           float64
		wantPaymentCount   int
		wantLastAdjustment float64
	}{
		{name: "empty cell preserves payment", paid: "", wantPaid: 300, wantPaymentCount: 1},
		{name: "missing trailing fields preserve payment", paid: "", omitTrailing: true, wantPaid: 300, wantPaymentCount: 1},
		{name: "explicit zero clears payment", paid: "0", wantPaid: 0, wantPaymentCount: 2, wantLastAdjustment: -300},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupEnv(t)
			env.seedRoom("IMPORT-PAID", 1000, 0)
			billID := env.createBill("IMPORT-PAID", "2026-10")
			w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{"amount": 300})
			if w.Code != http.StatusOK {
				t.Fatalf("pay bill: %d %s", w.Code, w.Body.String())
			}
			var before Bill
			if err := env.db.First(&before, billID).Error; err != nil {
				t.Fatal(err)
			}

			row := billImportValidationRow("IMPORT-PAID")
			row[3], row[15], row[16] = "1200", tc.paid, "已收金额语义回归"
			if tc.omitTrailing {
				row = row[:15]
			}
			w = env.importCSVBody(billImportValidationCSV(row))
			if w.Code != http.StatusOK {
				t.Fatalf("import status = %d, want 200: %s", w.Code, w.Body.String())
			}
			data := field(t, decodeBody(t, w), "data").(map[string]interface{})
			if num(data["updated"]) != 1 || num(data["failed"]) != 0 {
				t.Fatalf("import result = %v, want updated=1 failed=0", data)
			}

			var after Bill
			if err := env.db.First(&after, billID).Error; err != nil {
				t.Fatal(err)
			}
			if !almostEqual(after.PaidAmount, tc.wantPaid) || !almostEqual(after.Rent, 1200) {
				t.Fatalf("bill paid/rent = %v/%v, want %v/1200", after.PaidAmount, after.Rent, tc.wantPaid)
			}
			if tc.wantLastAdjustment == 0 && (before.PaidAt == nil || after.PaidAt == nil || !before.PaidAt.Equal(*after.PaidAt)) {
				t.Fatalf("blank paid amount changed paid_at: before=%v after=%v", before.PaidAt, after.PaidAt)
			}

			var payments []Payment
			if err := env.db.Where("bill_id = ? AND org_id = ?", billID, after.LedgerID).Order("id ASC").Find(&payments).Error; err != nil {
				t.Fatal(err)
			}
			if len(payments) != tc.wantPaymentCount {
				t.Fatalf("payment count = %d, want %d: %+v", len(payments), tc.wantPaymentCount, payments)
			}
			if tc.wantLastAdjustment != 0 && !almostEqual(payments[len(payments)-1].Amount, tc.wantLastAdjustment) {
				t.Fatalf("last adjustment = %v, want %v", payments[len(payments)-1].Amount, tc.wantLastAdjustment)
			}
			var sum float64
			for _, payment := range payments {
				sum += payment.Amount
			}
			if !almostEqual(sum, tc.wantPaid) {
				t.Fatalf("payment sum = %v, want %v", sum, tc.wantPaid)
			}
		})
	}
}

func TestBillImportDistinguishesBlankAndZeroUnitPrice(t *testing.T) {
	for _, tc := range []struct {
		name      string
		price     string
		wantPrice float64
		wantFee   float64
	}{
		{name: "blank uses room default", price: "", wantPrice: 1.2, wantFee: 120},
		{name: "explicit zero means free", price: "0", wantPrice: 0, wantFee: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupEnv(t)
			roomID := env.seedRoom("IMPORT-PRICE", 1000, 0)
			w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/rooms/%d", roomID), map[string]interface{}{
				"room_no": "IMPORT-PRICE", "default_rent": 1000, "elec_price": 1.2,
			})
			if w.Code != http.StatusOK {
				t.Fatalf("set room price: %d %s", w.Code, w.Body.String())
			}

			row := billImportValidationRow("IMPORT-PRICE")
			row[7], row[11] = "100", tc.price
			w = env.importCSVBody(billImportValidationCSV(row))
			if w.Code != http.StatusOK {
				t.Fatalf("import status = %d, want 200: %s", w.Code, w.Body.String())
			}
			data := field(t, decodeBody(t, w), "data").(map[string]interface{})
			if num(data["created"]) != 1 || num(data["failed"]) != 0 {
				t.Fatalf("import result = %v, want created=1 failed=0", data)
			}
			var bill Bill
			if err := env.db.Where("room_no = ? AND period = ?", "IMPORT-PRICE", "2026-10").First(&bill).Error; err != nil {
				t.Fatal(err)
			}
			if !almostEqual(bill.ElecPrice, tc.wantPrice) || !almostEqual(bill.ElecFee, tc.wantFee) {
				t.Fatalf("elec price/fee = %v/%v, want %v/%v", bill.ElecPrice, bill.ElecFee, tc.wantPrice, tc.wantFee)
			}
		})
	}
}
