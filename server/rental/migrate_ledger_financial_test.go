// migrate_ledger_financial_test.go — 0.9.8 财务子表台账回填迁移验收。
package rental

import (
	"fmt"
	"testing"

	"smallgo/server/database"
)

func TestFinancialChildLedgerBackfillUpgrade(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "backfill-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "回填旧台账")
	ledgerB := createSharedLedger(t, env, owner.token, "回填父表台账")

	roomID := env.seedRoomDirect(ledgerB, "BACKFILL")
	tenant := Tenant{UserID: env.adminID, LedgerID: ledgerB, RoomID: roomID, Name: "回填租户", Active: true}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	sourceBill := Bill{
		UserID: env.adminID, LedgerID: ledgerB, RoomID: roomID, Period: "2026-09", RoomNo: "BACKFILL",
		TenantName: tenant.Name, TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&sourceBill).Error; err != nil {
		t.Fatalf("seed source bill: %v", err)
	}
	customBill := Bill{
		UserID: env.adminID, LedgerID: ledgerB, RoomID: roomID, Period: "2026-10", RoomNo: "BACKFILL",
		TenantName: tenant.Name, TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&customBill).Error; err != nil {
		t.Fatalf("seed custom bill: %v", err)
	}

	// 模拟 F-05：父表已在 B，四类财务子表仍留在 A。
	billItem := BillItem{
		UserID: env.adminID, LedgerID: ledgerA, BillID: sourceBill.ID,
		FeeKey: "backfill_item", Name: "回填明细", Kind: feeKindFixed, Amount: 100,
	}
	if err := env.db.Create(&billItem).Error; err != nil {
		t.Fatalf("seed bill item: %v", err)
	}
	settlement := CheckoutSettlement{
		SettlementNo: fmt.Sprintf("BACKFILL-%d", tenant.ID),
		UserID:       env.adminID, LedgerID: ledgerA, TenantID: tenant.ID, RoomID: roomID,
		TenantName: tenant.Name, RoomNo: "BACKFILL",
	}
	if err := env.db.Create(&settlement).Error; err != nil {
		t.Fatalf("seed settlement: %v", err)
	}
	settlementItem := CheckoutSettlementItem{
		UserID: env.adminID, LedgerID: ledgerA, SettlementID: settlement.ID,
		FeeKey: "backfill_settlement", Name: "回填结算项", Kind: checkoutItemKindCharge, Amount: 100,
	}
	if err := env.db.Create(&settlementItem).Error; err != nil {
		t.Fatalf("seed settlement item: %v", err)
	}
	source := CustomOrderSource{
		SourceBillID: sourceBill.ID, CustomOrderBillID: customBill.ID, LedgerID: ledgerA,
		SourceSnapshot: "{}",
	}
	if err := env.db.Create(&source).Error; err != nil {
		t.Fatalf("seed custom order source: %v", err)
	}
	payReq := customOrderPayRequest{RequestID: "backfill-pay", Amount: 10}
	payloadHash, err := customOrderPaymentPayloadHash(&payReq)
	if err != nil {
		t.Fatalf("hash custom order payment request: %v", err)
	}
	paymentRequest := CustomOrderPaymentRequest{
		UserID: env.adminID, LedgerID: ledgerA, BillID: customBill.ID,
		RequestID: payReq.RequestID, PayloadHash: payloadHash,
	}
	if err := env.db.Create(&paymentRequest).Error; err != nil {
		t.Fatalf("seed custom order payment request: %v", err)
	}
	billPayReq := billPayRequest{RequestID: "backfill-bill-pay", Amount: 10}
	billPayloadHash, err := billPaymentPayloadHash(&billPayReq)
	if err != nil {
		t.Fatalf("hash bill payment request: %v", err)
	}
	billPaymentRequest := BillPaymentRequest{
		UserID: env.adminID, LedgerID: ledgerA, BillID: sourceBill.ID,
		RequestID: billPayReq.RequestID, PayloadHash: billPayloadHash,
	}
	if err := env.db.Create(&billPaymentRequest).Error; err != nil {
		t.Fatalf("seed bill payment request: %v", err)
	}

	var upgrade database.Upgrade
	found := false
	for _, candidate := range database.Upgrades {
		if candidate.Version == "0.9.8" {
			upgrade = candidate
			found = true
			break
		}
	}
	if !found {
		t.Fatal("0.9.8 financial child ledger upgrade is not registered")
	}
	if err := database.RunUpgrades(env.db, "0.9.8", []database.Upgrade{upgrade}); err != nil {
		t.Fatalf("run 0.9.8 upgrade: %v", err)
	}

	assertLedger := func(name string, model interface{}, id uint) {
		t.Helper()
		var got uint
		switch model.(type) {
		case *BillItem:
			var x BillItem
			env.db.First(&x, id)
			got = x.LedgerID
		case *CheckoutSettlement:
			var x CheckoutSettlement
			env.db.First(&x, id)
			got = x.LedgerID
		case *CheckoutSettlementItem:
			var x CheckoutSettlementItem
			env.db.First(&x, id)
			got = x.LedgerID
		case *CustomOrderSource:
			var x CustomOrderSource
			env.db.First(&x, id)
			got = x.LedgerID
		case *CustomOrderPaymentRequest:
			var x CustomOrderPaymentRequest
			env.db.First(&x, id)
			got = x.LedgerID
		case *BillPaymentRequest:
			var x BillPaymentRequest
			env.db.First(&x, id)
			got = x.LedgerID
		default:
			t.Fatalf("unsupported model %T", model)
		}
		if got != ledgerB {
			t.Errorf("%s org_id = %d, want %d", name, got, ledgerB)
		}
	}
	assertLedger("bill_item", &BillItem{}, billItem.ID)
	assertLedger("checkout_settlement", &CheckoutSettlement{}, settlement.ID)
	assertLedger("checkout_settlement_item", &CheckoutSettlementItem{}, settlementItem.ID)
	assertLedger("custom_order_source", &CustomOrderSource{}, source.ID)
	assertLedger("custom_order_payment_request", &CustomOrderPaymentRequest{}, paymentRequest.ID)
	assertLedger("bill_payment_request", &BillPaymentRequest{}, billPaymentRequest.ID)

	for _, table := range []string{
		"checkout_settlements", "checkout_settlement_items", "custom_order_sources", "custom_order_payment_requests", "bill_payment_requests",
	} {
		found := false
		for _, scoped := range ledgerScopedTables {
			if scoped == table {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("ledgerScopedTables missing %s", table)
		}
	}

	for _, index := range []string{
		"idx_rental_bill_item_ledger_bill",
		"idx_checkout_settlements_ledger_tenant",
		"idx_checkout_settlements_ledger_room",
		"idx_checkout_settlement_items_ledger_settlement",
		"idx_rental_custom_order_source_ledger_order",
		"idx_rental_custom_order_payment_request_ledger_bill",
		"idx_rental_bill_payment_request_ledger_bill",
	} {
		var count int64
		env.db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", index).Scan(&count)
		if count != 1 {
			t.Errorf("index %s count = %d, want 1", index, count)
		}
	}

	var upgradeCount int64
	env.db.Model(&database.UpgradeRecord{}).Where("version = ?", "0.9.8").Count(&upgradeCount)
	if upgradeCount != 1 {
		t.Errorf("0.9.8 upgrade records = %d, want 1", upgradeCount)
	}

	// 迁移函数本身可重复执行，不改变已回填结果。
	if err := upgrade.Upgrade(env.db); err != nil {
		t.Fatalf("re-run 0.9.8 upgrade: %v", err)
	}
	assertLedger("bill_item", &BillItem{}, billItem.ID)
	assertLedger("checkout_settlement", &CheckoutSettlement{}, settlement.ID)
	assertLedger("checkout_settlement_item", &CheckoutSettlementItem{}, settlementItem.ID)
	assertLedger("custom_order_source", &CustomOrderSource{}, source.ID)
	assertLedger("custom_order_payment_request", &CustomOrderPaymentRequest{}, paymentRequest.ID)
	assertLedger("bill_payment_request", &BillPaymentRequest{}, billPaymentRequest.ID)
}

func TestPaymentRequestLedgerBackfillUpgrade(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "payment-request-backfill-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "幂等键旧台账")
	ledgerB := createSharedLedger(t, env, owner.token, "幂等键父表台账")
	roomID := env.seedRoomDirect(ledgerB, "PAY-BACKFILL")
	bill := Bill{
		UserID: owner.userID, LedgerID: ledgerB, RoomID: roomID, Period: "2026-12", RoomNo: "PAY-BACKFILL",
		TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	payReq := billPayRequest{RequestID: "upgrade-bill-pay", Amount: 10}
	payloadHash, err := billPaymentPayloadHash(&payReq)
	if err != nil {
		t.Fatal(err)
	}
	request := BillPaymentRequest{
		UserID: owner.userID, LedgerID: ledgerA, BillID: bill.ID,
		RequestID: payReq.RequestID, PayloadHash: payloadHash,
	}
	if err := env.db.Create(&request).Error; err != nil {
		t.Fatal(err)
	}

	var upgrade database.Upgrade
	found := false
	for _, candidate := range database.Upgrades {
		if candidate.Version == "0.9.31" {
			upgrade = candidate
			found = true
			break
		}
	}
	if !found {
		t.Fatal("0.9.31 payment request ledger upgrade is not registered")
	}
	if err := database.RunUpgrades(env.db, "0.9.31", []database.Upgrade{upgrade}); err != nil {
		t.Fatalf("run 0.9.31 upgrade: %v", err)
	}
	var got BillPaymentRequest
	if err := env.db.First(&got, request.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.LedgerID != ledgerB {
		t.Fatalf("bill payment request org_id = %d, want %d", got.LedgerID, ledgerB)
	}
	var indexCount int64
	if err := env.db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?",
		"idx_rental_bill_payment_request_ledger_bill").Scan(&indexCount).Error; err != nil {
		t.Fatal(err)
	}
	if indexCount != 1 {
		t.Fatalf("0.9.31 composite index count = %d, want 1", indexCount)
	}
	var upgradeCount int64
	if err := env.db.Model(&database.UpgradeRecord{}).Where("version = ?", "0.9.31").Count(&upgradeCount).Error; err != nil {
		t.Fatal(err)
	}
	if upgradeCount != 1 {
		t.Fatalf("0.9.31 upgrade records = %d, want 1", upgradeCount)
	}
	if err := upgrade.Upgrade(env.db); err != nil {
		t.Fatalf("re-run 0.9.31 upgrade: %v", err)
	}
	if err := env.db.First(&got, request.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.LedgerID != ledgerB {
		t.Fatalf("bill payment request org_id after re-run = %d, want %d", got.LedgerID, ledgerB)
	}
}
