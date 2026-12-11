package rental

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestCustomOrderGenericBillGuardsAndListFlags(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-GUARD")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)

	w := env.do(http.MethodPost, "/api/rental/custom-orders", customOrderRequestBody(room.ID, []uint{source.ID}, "2026-02"))
	if w.Code != http.StatusOK {
		t.Fatalf("create custom order: %d %s", w.Code, w.Body.String())
	}
	orderID := uint(num(field(t, decodeBody(t, w), "data", "id")))

	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills?pageSize=100&room_id=%d", room.ID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list bills: %d %s", w.Code, w.Body.String())
	}
	items, _ := field(t, decodeBody(t, w), "data", "items").([]interface{})
	if len(items) != 2 {
		t.Fatalf("bill count = %d, want 2", len(items))
	}
	var sourceRow, orderRow map[string]interface{}
	for _, raw := range items {
		row := raw.(map[string]interface{})
		switch uint(num(row["id"])) {
		case source.ID:
			sourceRow = row
		case orderID:
			orderRow = row
		}
	}
	if sourceRow == nil || sourceRow["copied_to_custom_order"] != true || num(sourceRow["custom_order_bill_id"]) != float64(orderID) {
		t.Fatalf("source transfer flags missing: %#v", sourceRow)
	}
	if orderRow == nil || orderRow["is_custom_order"] != true {
		t.Fatalf("custom order flag missing: %#v", orderRow)
	}

	if w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", source.ID), map[string]interface{}{"period": "2026-01"}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "转移") {
		t.Fatalf("generic source edit = %d, want transfer 400: %s", w.Code, w.Body.String())
	}
	if w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", source.ID), map[string]interface{}{"amount": 1}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "转移") {
		t.Fatalf("generic source pay = %d, want transfer 400: %s", w.Code, w.Body.String())
	}
	if w = env.do(http.MethodDelete, fmt.Sprintf("/api/rental/bills/%d", source.ID), nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "转移") {
		t.Fatalf("generic source delete = %d, want transfer 400: %s", w.Code, w.Body.String())
	}
	if w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", orderID), map[string]interface{}{"period": "2026-02"}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "专用编辑") {
		t.Fatalf("generic custom order edit = %d, want dedicated 400: %s", w.Code, w.Body.String())
	}
	if w = env.do(http.MethodDelete, fmt.Sprintf("/api/rental/bills/%d", orderID), nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "专用删除") {
		t.Fatalf("generic custom order delete = %d, want dedicated 400: %s", w.Code, w.Body.String())
	}

	if w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/custom-orders/%d", orderID), map[string]interface{}{"title": "已改标题", "note": "专用编辑"}); w.Code != http.StatusOK {
		t.Fatalf("dedicated custom order update: %d %s", w.Code, w.Body.String())
	}
	if w = env.do(http.MethodDelete, fmt.Sprintf("/api/rental/custom-orders/%d", orderID), nil); w.Code != http.StatusOK {
		t.Fatalf("dedicated custom order delete: %d %s", w.Code, w.Body.String())
	}
	if target, transferred, err := customOrderTransferTarget(env.db, source.ID); err != nil || transferred {
		t.Fatalf("source should be active after order deletion: target=%d transferred=%v err=%v", target, transferred, err)
	}
}

// TestCustomOrderMergeUnpaidFirstBillCountsDepositOnce 复现粉丝场景：
// 首期 300 房租 + 300 押金 + 10 卫生费 = 610，未支付；次月只应产生 310 本期费用。
// 两张来源单合并后的欠款必须是 920，不能因为首期未支付而把押金再复制一次。
func TestCustomOrderMergeUnpaidFirstBillCountsDepositOnce(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedBillRequestRoom(t, env, "CO-DEPOSIT", 300, 10, 0)
	if err := env.db.Model(&Tenant{}).Where("room_id = ? AND org_id = ?", room.ID, room.LedgerID).
		Update("deposit", 300).Error; err != nil {
		t.Fatalf("seed tenant deposit: %v", err)
	}
	// 旧版本没有内置押金前，房东会自行添加名为「押金」的月付自定义项目。
	// 该存量项目不能被内置押金再次叠加，否则首期与次期都会变成 610。
	legacyDeposit := FeeItem{
		UserID: env.adminID, LedgerID: room.LedgerID, Key: "custom_legacy_deposit",
		Name: "押金", Kind: feeKindFixed, Cycle: payCycleMonthly,
		DefaultAmount: 300, Enabled: true, Sort: 100,
	}
	if err := env.db.Create(&legacyDeposit).Error; err != nil {
		t.Fatalf("seed legacy custom deposit: %v", err)
	}
	if err := setLedgerConfigValue(env.db, carryoverConfigKey, "true", env.personalLedger); err != nil {
		t.Fatalf("enable carryover: %v", err)
	}

	first := createBillFor(t, env, room.ID, "2026-01")
	if num(first["deposit_fee"]) != 300 || num(first["total_amount"]) != 610 {
		t.Fatalf("first bill = deposit %v total %v, want 300/610", first["deposit_fee"], first["total_amount"])
	}

	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-02"})
	if w.Code != http.StatusOK {
		t.Fatalf("generate second bill: %d %s", w.Code, w.Body.String())
	}
	secondList := billsOfRoom(t, env, room.ID, "2026-02")
	if len(secondList) != 1 {
		t.Fatalf("second bill count = %d, want 1", len(secondList))
	}
	second, ok := secondList[0].(map[string]interface{})
	if !ok {
		t.Fatalf("second bill type = %T, want object", secondList[0])
	}
	if num(second["deposit_fee"]) != 0 || num(second["total_amount"]) != 310 {
		t.Fatalf("second bill = deposit %v total %v, want 0/310", second["deposit_fee"], second["total_amount"])
	}
	if num(second["carry_in"]) != 610 || num(second["payable"]) != 920 {
		t.Fatalf("second carry/payable = %v/%v, want 610/920", second["carry_in"], second["payable"])
	}

	sourceIDs := []uint{uint(num(first["id"])), uint(num(second["id"]))}
	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/custom-orders/sources?room_id=%d", room.ID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list custom order sources: %d %s", w.Code, w.Body.String())
	}
	sources, _ := field(t, decodeBody(t, w), "data").([]interface{})
	if len(sources) != 2 {
		t.Fatalf("source count = %d, want 2", len(sources))
	}
	for _, raw := range sources {
		row := raw.(map[string]interface{})
		if row["eligible"] != true {
			t.Fatalf("source should be eligible: %#v", row)
		}
	}

	w = env.do(http.MethodPost, "/api/rental/custom-orders", customOrderRequestBody(room.ID, sourceIDs, "2026-03"))
	if w.Code != http.StatusOK {
		t.Fatalf("merge unpaid first bill: %d %s", w.Code, w.Body.String())
	}
	order := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(order["total_amount"]) != 920 || num(order["payable"]) != 920 {
		t.Fatalf("merged total/payable = %v/%v, want 920/920", order["total_amount"], order["payable"])
	}
	var items []BillItem
	if err := env.db.Where("bill_id = ?", uint(num(order["id"]))).Order("id ASC").Find(&items).Error; err != nil {
		t.Fatalf("query merged items: %v", err)
	}
	if len(items) != 2 || !almostEqual(items[0].Amount, 610) || !almostEqual(items[1].Amount, 310) {
		t.Fatalf("merged items = %+v, want arrears 610/310", items)
	}
}

// TestLegacyCustomDepositItemChargedOnlyOnceWithoutBuiltinDeposit 覆盖粉丝最可能的实际数据：
// 租户档案没有填内置押金，房东旧版本自行添加了名为「押金」的月付自定义项目。
// 首期 610 应只收这一次，次期只收 310，合并欠账仍为 920。
func TestLegacyCustomDepositItemChargedOnlyOnceWithoutBuiltinDeposit(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedBillRequestRoom(t, env, "CO-LEGACY-DEP", 300, 10, 0)
	legacyDeposit := FeeItem{
		UserID: env.adminID, LedgerID: room.LedgerID, Key: "custom_legacy_deposit",
		Name: "押金", Kind: feeKindFixed, Cycle: payCycleMonthly,
		DefaultAmount: 300, Enabled: true, Sort: 100,
	}
	if err := env.db.Create(&legacyDeposit).Error; err != nil {
		t.Fatalf("seed legacy custom deposit: %v", err)
	}
	if err := setLedgerConfigValue(env.db, carryoverConfigKey, "true", env.personalLedger); err != nil {
		t.Fatalf("enable carryover: %v", err)
	}

	first := createBillFor(t, env, room.ID, "2026-01")
	if num(first["deposit_fee"]) != 0 || num(first["extra_amount"]) != 300 || num(first["total_amount"]) != 610 {
		t.Fatalf("first bill = deposit %v extra %v total %v, want 0/300/610", first["deposit_fee"], first["extra_amount"], first["total_amount"])
	}
	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-02"})
	if w.Code != http.StatusOK {
		t.Fatalf("generate second bill: %d %s", w.Code, w.Body.String())
	}
	secondList := billsOfRoom(t, env, room.ID, "2026-02")
	if len(secondList) != 1 {
		t.Fatalf("second bill count = %d, want 1", len(secondList))
	}
	second, ok := secondList[0].(map[string]interface{})
	if !ok {
		t.Fatalf("second bill type = %T, want object", secondList[0])
	}
	if num(second["extra_amount"]) != 0 || num(second["total_amount"]) != 310 || num(second["carry_in"]) != 610 {
		t.Fatalf("second bill = extra %v total %v carry %v, want 0/310/610", second["extra_amount"], second["total_amount"], second["carry_in"])
	}

	sourceIDs := []uint{uint(num(first["id"])), uint(num(second["id"]))}
	w = env.do(http.MethodPost, "/api/rental/custom-orders", customOrderRequestBody(room.ID, sourceIDs, "2026-03"))
	if w.Code != http.StatusOK {
		t.Fatalf("merge legacy deposit bills: %d %s", w.Code, w.Body.String())
	}
	order := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if num(order["total_amount"]) != 920 || num(order["payable"]) != 920 {
		t.Fatalf("merged total/payable = %v/%v, want 920/920", order["total_amount"], order["payable"])
	}
}

func TestCarryoverSkipsMergedSourceBills(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-CARRY")
	if err := setLedgerConfigValue(env.db, carryoverConfigKey, "true", env.personalLedger); err != nil {
		t.Fatalf("enable carryover: %v", err)
	}
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	w := env.do(http.MethodPost, "/api/rental/custom-orders", customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03"))
	if w.Code != http.StatusOK {
		t.Fatalf("create custom order: %d %s", w.Code, w.Body.String())
	}
	if got := carryInFor(env.db, &room, "2026-02"); !almostEqual(got, 0) {
		t.Fatalf("carry-in for period before custom order = %v, want 0 after source transfer", got)
	}
}

func TestCustomOrderInheritsUniqueTenantReceiptSettings(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-RECEIPT")
	settings := defaultReceiptSettings()
	settings.Fields["tenant"] = false
	tenant := Tenant{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Name: "收据租户", Active: true, MoveInDate: "2026-01-01", ReceiptSettings: &settings}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	if err := env.db.Model(&Bill{}).Where("id = ?", source.ID).Updates(map[string]interface{}{"tenant_id": tenant.ID, "tenant_name": tenant.Name}).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodPost, "/api/rental/custom-orders", customOrderRequestBody(room.ID, []uint{source.ID}, "2026-02"))
	if w.Code != http.StatusOK {
		t.Fatalf("create custom order: %d %s", w.Code, w.Body.String())
	}
	orderID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	var order Bill
	if err := env.db.First(&order, orderID).Error; err != nil {
		t.Fatal(err)
	}
	if order.TenantID != tenant.ID {
		t.Fatalf("tenant_id = %d, want %d", order.TenantID, tenant.ID)
	}
	if order.ReceiptSettings == nil || order.ReceiptSettings.Fields["tenant"] {
		t.Fatalf("receipt settings = %#v, want tenant hidden", order.ReceiptSettings)
	}
}
