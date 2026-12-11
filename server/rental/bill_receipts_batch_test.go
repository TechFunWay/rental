package rental

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"smallgo/server/sysconfig"

	"gorm.io/gorm"
)

func setBatchReceiptHeader(t *testing.T, env *testEnv, ledgerID uint, name, contact, note string) {
	t.Helper()
	for key, value := range map[string]string{
		"rental_property_name": name,
		"rental_contact":       contact,
		"rental_receipt_note":  note,
	} {
		if err := setLedgerConfigValue(env.db, key, value, ledgerID); err != nil {
			t.Fatalf("set receipt header %s: %v", key, err)
		}
	}
}

func setBatchReceiptHiddenFee(t *testing.T, env *testEnv, ledgerID uint, key string) {
	t.Helper()
	result := env.db.Model(&FeeItem{}).
		Where("org_id = ? AND `key` = ?", ledgerID, key).
		Update("receipt_hidden", true)
	if result.Error != nil {
		t.Fatalf("hide receipt fee %s: %v", key, result.Error)
	}
	if result.RowsAffected > 0 {
		return
	}
	if err := env.db.Create(&FeeItem{
		LedgerID: ledgerID, Key: key, Name: key, Kind: feeKindMeter,
		Enabled: true, ReceiptHidden: true,
	}).Error; err != nil {
		t.Fatalf("create hidden receipt fee %s: %v", key, err)
	}
}

func seedBatchReceiptRoom(t *testing.T, env *testEnv, ledgerID uint, roomNo, community string) Room {
	t.Helper()
	room := Room{UserID: env.adminID, LedgerID: ledgerID, RoomNo: roomNo, Community: community}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("create receipt room %s: %v", roomNo, err)
	}
	return room
}

func seedBatchReceiptBill(t *testing.T, env *testEnv, ledgerID uint, room Room, period string, tenantID uint, contacts []BillTenantContact) Bill {
	t.Helper()
	bill := Bill{
		UserID: env.adminID, LedgerID: ledgerID, RoomID: room.ID, RoomNo: room.RoomNo,
		Period: period, TenantID: tenantID, TenantContacts: contacts,
		Rent: 1000, TotalAmount: 1000, Payable: 1000, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatalf("create receipt bill %s: %v", period, err)
	}
	return bill
}

func seedBatchReceiptItem(t *testing.T, env *testEnv, bill Bill, key, name string, amount float64) {
	t.Helper()
	if err := env.db.Create(&BillItem{
		UserID: env.adminID, LedgerID: bill.LedgerID, BillID: bill.ID,
		FeeKey: key, Name: name, Kind: feeKindFixed, Amount: amount,
	}).Error; err != nil {
		t.Fatalf("create receipt item %s/%s: %v", bill.Period, key, err)
	}
}

func seedBatchReceiptPayment(t *testing.T, env *testEnv, bill Bill, paidAt time.Time, amount float64, shares ...PaymentItem) {
	t.Helper()
	if err := env.db.Create(&Payment{
		UserID: env.adminID, LedgerID: bill.LedgerID, BillID: bill.ID,
		PaidAt: paidAt, Amount: amount, Items: paymentItemsJSON(shares),
	}).Error; err != nil {
		t.Fatalf("create receipt payment %s: %v", bill.Period, err)
	}
}

func batchReceiptRows(t *testing.T, w *httptest.ResponseRecorder) []interface{} {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("receipt status = %d, body = %s", w.Code, w.Body.String())
	}
	return field(t, decodeBody(t, w), "data", "bills").([]interface{})
}

func batchReceiptBillByID(t *testing.T, rows []interface{}, id uint) map[string]interface{} {
	t.Helper()
	for _, raw := range rows {
		row := raw.(map[string]interface{})
		bill := row["bill"].(map[string]interface{})
		if uint(num(bill["id"])) == id {
			return row
		}
	}
	t.Fatalf("receipt bill %d not found in %d rows", id, len(rows))
	return nil
}

func batchReceiptItemByKey(t *testing.T, row map[string]interface{}, key string) map[string]interface{} {
	t.Helper()
	for _, raw := range row["items"].([]interface{}) {
		item := raw.(map[string]interface{})
		if item["key"] == key {
			return item
		}
	}
	t.Fatalf("receipt item %s not found", key)
	return nil
}

func TestBillReceiptsBatchKeepsSingleLedgerDataAndHeader(t *testing.T) {
	env := setupEnv(t)
	ledgerID := env.personalLedger
	setBatchReceiptHeader(t, env, ledgerID, "批量房东", "13800000000", "谢谢惠顾")
	setBatchReceiptHiddenFee(t, env, ledgerID, feeKeyWater)

	userSettings := defaultReceiptSettings()
	userSettings.Fields["issuer"] = false
	if err := sysconfig.UpdateConfig(env.db, receiptSettingsConfigKey, mustReceiptSettingsJSON(userSettings), env.adminID); err != nil {
		t.Fatal(err)
	}
	tenantSettings := defaultReceiptSettings()
	tenantSettings.Fields["issuer"] = true
	room := seedBatchReceiptRoom(t, env, ledgerID, "101", "阳光小区")
	tenant := Tenant{
		UserID: env.adminID, LedgerID: ledgerID, RoomID: room.ID, Name: "张三",
		ReceiptSettings: &tenantSettings,
	}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}

	contacts := []BillTenantContact{{TenantID: tenant.ID, Name: "张三", Phone: "13900000000", IDCardMasked: "110101********1234"}}
	first := seedBatchReceiptBill(t, env, ledgerID, room, "2026-01", tenant.ID, contacts)
	second := seedBatchReceiptBill(t, env, ledgerID, room, "2026-02", 0, nil)
	seedBatchReceiptItem(t, env, first, feeKeyRent, "租金", 1000)
	seedBatchReceiptItem(t, env, first, feeKeyWater, "水费", 50)
	seedBatchReceiptItem(t, env, second, feeKeyRent, "租金", 800)
	seedBatchReceiptPayment(t, env, first, time.Date(2026, 1, 3, 9, 0, 0, 0, time.Local), 400, PaymentItem{Key: feeKeyRent, Amount: 400})
	seedBatchReceiptPayment(t, env, first, time.Date(2026, 1, 4, 9, 0, 0, 0, time.Local), 620, PaymentItem{Key: feeKeyRent, Amount: 600}, PaymentItem{Key: feeKeyWater, Amount: 20})

	// 构造另一台账的孤儿明细/收款：显式请求个人台账时必须继续不可见。
	otherLedger := createSharedLedger(t, env, env.token, "收据隔离台账")
	if err := env.db.Create(&BillItem{
		UserID: env.adminID, LedgerID: otherLedger, BillID: first.ID,
		FeeKey: "orphan", Name: "跨台账孤儿", Kind: feeKindFixed, Amount: 999,
	}).Error; err != nil {
		t.Fatal(err)
	}
	seedBatchReceiptPayment(t, env, Bill{ID: first.ID, LedgerID: otherLedger, Period: first.Period}, time.Now(), 999, PaymentItem{Key: feeKeyRent, Amount: 999})

	path := fmt.Sprintf("/api/rental/bills/receipts?ledger_id=%d&ids=%d,%d", ledgerID, second.ID, first.ID)
	w := doJSON(env.r, http.MethodGet, path, env.token, nil)
	rows := batchReceiptRows(t, w)
	if len(rows) != 2 {
		t.Fatalf("receipt rows = %d, want 2", len(rows))
	}
	if got := field(t, decodeBody(t, w), "data", "property", "name"); got != "批量房东" {
		t.Fatalf("property name = %v", got)
	}
	if got := field(t, decodeBody(t, w), "data", "property", "contact"); got != "13800000000" {
		t.Fatalf("property contact = %v", got)
	}
	if got := field(t, decodeBody(t, w), "data", "property", "note"); got != "谢谢惠顾" {
		t.Fatalf("property note = %v", got)
	}
	if got := field(t, batchReceiptBillByID(t, rows, first.ID), "bill", "period"); got != "2026-01" {
		t.Fatalf("first sorted period = %v", got)
	}
	firstRow := batchReceiptBillByID(t, rows, first.ID)
	if got := field(t, firstRow, "bill", "community"); got != "阳光小区" {
		t.Fatalf("community = %v", got)
	}
	if got := field(t, firstRow, "bill", "receipt_settings", "fields", "issuer"); got != true {
		t.Fatalf("tenant receipt settings fallback = %v, want true", got)
	}
	if got := field(t, firstRow, "bill", "tenant_contacts"); got == nil {
		t.Fatal("tenant contacts missing for owner")
	}
	if got := field(t, batchReceiptBillByID(t, rows, second.ID), "bill", "receipt_settings", "fields", "issuer"); got != false {
		t.Fatalf("user receipt settings fallback = %v, want false", got)
	}
	if len(firstRow["items"].([]interface{})) != 2 {
		t.Fatalf("first bill items leaked cross-ledger row: %+v", firstRow["items"])
	}
	rent := batchReceiptItemByKey(t, firstRow, feeKeyRent)
	if num(rent["paid"]) != 1000 || num(rent["arrears"]) != 0 || rent["receipt_hidden"] != false {
		t.Fatalf("rent row = %+v", rent)
	}
	water := batchReceiptItemByKey(t, firstRow, feeKeyWater)
	if num(water["paid"]) != 20 || num(water["arrears"]) != 30 || water["receipt_hidden"] != true {
		t.Fatalf("water row = %+v", water)
	}
}

func TestBillReceiptsBatchRejectsMixedLedgers(t *testing.T) {
	env := setupEnv(t)
	personal := env.personalLedger
	shared := createSharedLedger(t, env, env.token, "混合抬头台账")
	setBatchReceiptHeader(t, env, personal, "个人房东", "13800000001", "个人备注")
	setBatchReceiptHeader(t, env, shared, "共同房东", "13800000002", "共同备注")
	room := seedBatchReceiptRoom(t, env, personal, "201", "个人小区")
	personalBill := seedBatchReceiptBill(t, env, personal, room, "2026-01", 0, nil)
	sharedBill := seedBatchReceiptBill(t, env, shared, room, "2026-02", 0, nil)

	path := fmt.Sprintf("/api/rental/bills/receipts?ids=%d,%d", personalBill.ID, sharedBill.ID)
	w := doJSON(env.r, http.MethodGet, path, env.token, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "多个台账") {
		t.Fatalf("mixed ledgers = %d %s, want 400 mentioning multiple ledgers", w.Code, w.Body.String())
	}

	path = fmt.Sprintf("/api/rental/bills/receipts?ledger_id=%d&ids=%d,%d", personal, personalBill.ID, sharedBill.ID)
	rows := batchReceiptRows(t, doJSON(env.r, http.MethodGet, path, env.token, nil))
	if len(rows) != 1 || uint(num(rows[0].(map[string]interface{})["bill"].(map[string]interface{})["id"])) != personalBill.ID {
		t.Fatalf("scoped mixed ids = %+v, want only personal bill", rows)
	}
	if got := field(t, decodeBody(t, doJSON(env.r, http.MethodGet, path, env.token, nil)), "data", "property", "name"); got != "个人房东" {
		t.Fatalf("personal header = %v", got)
	}

	path = fmt.Sprintf("/api/rental/bills/receipts?ids=%d", sharedBill.ID)
	w = doJSON(env.r, http.MethodGet, path, env.token, nil)
	rows = batchReceiptRows(t, w)
	if len(rows) != 1 || field(t, decodeBody(t, w), "data", "property", "name") != "共同房东" {
		t.Fatalf("shared-only receipt header/rows = %+v / %s", rows, w.Body.String())
	}
}

func TestBillReceiptsBatchFiltersTenantContactsByPermission(t *testing.T) {
	env := setupEnv(t)
	shared := createSharedLedger(t, env, env.token, "收据权限台账")
	room := seedBatchReceiptRoom(t, env, shared, "301", "权限小区")
	contacts := []BillTenantContact{{Name: "李四", Phone: "13700000000"}}
	bill := seedBatchReceiptBill(t, env, shared, room, "2026-03", 0, contacts)
	memberID, memberToken := mkUser(t, env, "receipt-bill-viewer", UserStatusActive)
	addActiveMember(t, env, shared, memberID, ModulePerms{ModuleBills: PermView})

	path := fmt.Sprintf("/api/rental/bills/receipts?ledger_id=%d&ids=%d", shared, bill.ID)
	w := doJSON(env.r, http.MethodGet, path, memberToken, nil)
	rows := batchReceiptRows(t, w)
	if len(rows) != 1 {
		t.Fatalf("member receipt rows = %d", len(rows))
	}
	billMap := rows[0].(map[string]interface{})["bill"].(map[string]interface{})
	if _, exists := billMap["tenant_contacts"]; exists {
		t.Fatalf("tenant contacts leaked without tenant permission: %+v", billMap["tenant_contacts"])
	}

	w = doJSON(env.r, http.MethodGet, path, env.token, nil)
	rows = batchReceiptRows(t, w)
	if got := field(t, rows[0].(map[string]interface{}), "bill", "tenant_contacts"); got == nil {
		t.Fatal("owner should retain tenant contacts")
	}
}

func TestBillReceiptsBatchQueries500BillsInBatchesAndKeepsLimit(t *testing.T) {
	env := setupEnv(t)
	ledgerID := env.personalLedger
	setBatchReceiptHeader(t, env, ledgerID, "性能房东", "13600000000", "批量备注")
	setBatchReceiptHiddenFee(t, env, ledgerID, feeKeyRent)
	room := seedBatchReceiptRoom(t, env, ledgerID, "401", "性能小区")

	const total = 501
	bills := make([]Bill, 0, total)
	for i := 0; i < total; i++ {
		bills = append(bills, Bill{
			UserID: env.adminID, LedgerID: ledgerID, RoomID: room.ID, RoomNo: room.RoomNo,
			Period: fmt.Sprintf("%04d-%02d", 1980+i/12, i%12+1),
			Rent:   100, TotalAmount: 100, Payable: 100, PaidAmount: 40, Status: billStatusPartial,
		})
	}
	for start := 0; start < len(bills); start += 50 {
		end := start + 50
		if end > len(bills) {
			end = len(bills)
		}
		chunk := bills[start:end]
		if err := env.db.Create(&chunk).Error; err != nil {
			t.Fatalf("create receipt bills %d:%d: %v", start, end, err)
		}
	}

	items := make([]BillItem, 0, total)
	payments := make([]Payment, 0, total)
	baseTime := time.Date(1980, 1, 1, 0, 0, 0, 0, time.Local)
	for i, bill := range bills {
		items = append(items, BillItem{
			UserID: env.adminID, LedgerID: ledgerID, BillID: bill.ID,
			FeeKey: feeKeyRent, Name: "租金", Kind: feeKindFixed, Amount: 100,
		})
		payments = append(payments, Payment{
			UserID: env.adminID, LedgerID: ledgerID, BillID: bill.ID,
			PaidAt: baseTime.Add(time.Duration(i) * time.Minute), Amount: 40,
			Items: paymentItemsJSON([]PaymentItem{{Key: feeKeyRent, Amount: 40}}),
		})
	}
	for start := 0; start < len(items); start += 50 {
		end := start + 50
		if end > len(items) {
			end = len(items)
		}
		itemChunk := items[start:end]
		paymentChunk := payments[start:end]
		if err := env.db.Create(&itemChunk).Error; err != nil {
			t.Fatalf("create receipt items %d:%d: %v", start, end, err)
		}
		if err := env.db.Create(&paymentChunk).Error; err != nil {
			t.Fatalf("create receipt payments %d:%d: %v", start, end, err)
		}
	}

	queryCount := 0
	tableCounts := map[string]int{"bill_items": 0, "payments": 0, "fee_items": 0}
	callbackName := "test:bill_receipts_batch_query_count"
	if err := env.db.Callback().Query().After("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		queryCount++
		sql := strings.ToLower(tx.Statement.SQL.String())
		for table := range tableCounts {
			if strings.Contains(sql, table) {
				tableCounts[table]++
			}
		}
	}); err != nil {
		t.Fatalf("register query counter: %v", err)
	}
	defer env.db.Callback().Query().Remove(callbackName)

	w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/bills/receipts?ledger_id=%d&from=1980-01&to=2021-09", ledgerID), env.token, nil)
	rows := batchReceiptRows(t, w)
	if len(rows) != 500 {
		t.Fatalf("receipt rows = %d, want 500 (limit)", len(rows))
	}
	if got := field(t, rows[0].(map[string]interface{}), "bill", "period"); got != "1980-01" {
		t.Fatalf("first period = %v", got)
	}
	if got := field(t, rows[499].(map[string]interface{}), "bill", "period"); got != "2021-08" {
		t.Fatalf("last period = %v, want 2021-08", got)
	}
	for i, raw := range rows {
		row := raw.(map[string]interface{})
		item := batchReceiptItemByKey(t, row, feeKeyRent)
		if num(item["paid"]) != 40 || num(item["arrears"]) != 60 || item["receipt_hidden"] != true {
			t.Fatalf("row %d item = %+v", i, item)
		}
	}
	for table, count := range tableCounts {
		if count != 1 {
			t.Fatalf("%s SELECT count = %d, want 1 batched query", table, count)
		}
	}
	if queryCount > 30 {
		t.Fatalf("total SELECT count = %d for 500 bills, want <= 30 constant queries", queryCount)
	}
	t.Logf("500 张账单单据查询：总 SELECT=%d, bill_items=%d, payments=%d, fee_items=%d", queryCount, tableCounts["bill_items"], tableCounts["payments"], tableCounts["fee_items"])
}

func TestParseBillReceiptIDsRejectsMoreThan500(t *testing.T) {
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = fmt.Sprintf("%d", i+1)
	}
	if _, _, err := parseBillReceiptIDs(strings.Join(ids, ",")); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("501 ids error = %v, want 500 limit", err)
	}
}
