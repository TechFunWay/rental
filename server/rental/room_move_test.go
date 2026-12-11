// room_move_test.go — 房源跨台账移动：整簇数据（含文件）跟着走、权限与目标台账的限制、
// 失败不留下半迁移状态。
package rental

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// uploadAttachmentAs 以指定 token 上传一份租户资料附件（内置的 uploadAttachment
// 固定用 admin token，而这里的数据在共同台账里）。
func uploadAttachmentAs(t *testing.T, env *testEnv, token, path, fileName string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("files", fileName)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	env.r.ServeHTTP(w, req)
	return w
}

// moveFixture 一次性把「一间住了人的房 + 该有的业务数据」建出来，返回房间与租户 id。
// 用真实接口建数据：这样账单、抄表沉淀、附件落盘都是真链路。
func moveFixture(t *testing.T, env *testEnv, token string, ledgerID uint, roomNo string) (uint, uint) {
	t.Helper()
	roomID := env.seedRoomDirect(ledgerID, roomNo)
	w := doJSON(env.r, http.MethodPost,
		fmt.Sprintf("/api/rental/tenants?ledger_id=%d", ledgerID), token,
		map[string]interface{}{
			"room_id": roomID, "name": "迁移租户", "phone": "13800001111",
			"members": []map[string]interface{}{{"name": "迁移成员", "relation": "配偶"}},
		})
	if w.Code != http.StatusOK {
		t.Fatalf("seed tenant: %d %s", w.Code, w.Body.String())
	}
	tenantID := uint(num(field(t, decodeBody(t, w), "data", "id")))

	// 抄表记录 + 账单（账单会沉淀抄表记录、并把租户带进去）
	if w := doJSON(env.r, http.MethodPost,
		fmt.Sprintf("/api/rental/meter-records?ledger_id=%d", ledgerID), token,
		map[string]interface{}{"room_id": roomID, "period": "2026-09", "water": 100, "elec": 200, "gas": 50}); w.Code != http.StatusOK {
		t.Fatalf("seed meter record: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodPost,
		fmt.Sprintf("/api/rental/bills?ledger_id=%d", ledgerID), token,
		map[string]interface{}{"room_id": roomID, "period": "2026-09"}); w.Code != http.StatusOK {
		t.Fatalf("seed bill: %d %s", w.Code, w.Body.String())
	}
	// 收款：直接落一条流水（金额随账单算，走接口容易受账单金额影响；
	// 这里要验的是归属迁移，不是收款链路）
	var bill Bill
	env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&bill)
	if bill.ID == 0 {
		t.Fatal("bill not created")
	}
	if err := env.db.Create(&Payment{
		LedgerID: ledgerID, BillID: bill.ID, Amount: 50, PaidAt: time.Now(), Items: "[]",
	}).Error; err != nil {
		t.Fatalf("seed payment: %v", err)
	}

	// 附件（图片，真落盘）+ 房间照片 + 抄表照片
	if w := uploadAttachmentAs(t, env, token,
		fmt.Sprintf("/api/rental/tenants/%d/attachments?ledger_id=%d", tenantID, ledgerID),
		"身份证.png", pngBytes(t)); w.Code != http.StatusOK {
		t.Fatalf("seed attachment: %d %s", w.Code, w.Body.String())
	}
	if w := uploadRoomPhotos(t, env, token,
		fmt.Sprintf("/api/rental/rooms/%d/photos?ledger_id=%d", roomID, ledgerID),
		map[string][]byte{"客厅.png": pngBytes(t)}); w.Code != http.StatusOK {
		t.Fatalf("seed room photo: %d %s", w.Code, w.Body.String())
	}
	if w := uploadMeterPhotos(t, env, token,
		fmt.Sprintf("/api/rental/rooms/%d/meter-photos?ledger_id=%d", roomID, ledgerID),
		"2026-09", "water", map[string][]byte{"水表.png": pngBytes(t)}); w.Code != http.StatusOK {
		t.Fatalf("seed meter photo: %d %s", w.Code, w.Body.String())
	}
	return roomID, tenantID
}

// seedMoveFinancialChildren 补上 F-05 涉及的财务子表：账单自定义明细、退租结算单/明细、
// 自定义订单来源与收款幂等键。返回各子表 ID 与迁移前账单明细总数，供整簇迁移断言使用。
func seedMoveFinancialChildren(t *testing.T, env *testEnv, userID, ledgerID, roomID, tenantID, sourceBillID uint) (uint, uint, uint, uint, uint, int64) {
	t.Helper()
	customBill := Bill{
		UserID: userID, LedgerID: ledgerID, RoomID: roomID,
		Period: "2026-10", RoomNo: "MV1", TenantName: "迁移租户",
		TotalAmount: 88, Payable: 88, PaidAmount: 8, Status: billStatusPartial,
	}
	if err := env.db.Create(&customBill).Error; err != nil {
		t.Fatalf("seed custom order bill: %v", err)
	}

	billItem := BillItem{
		UserID: env.adminID, LedgerID: ledgerID, BillID: sourceBillID,
		FeeKey: "move_custom", Name: "迁移自定义项", Kind: feeKindFixed, Amount: 88,
	}
	if err := env.db.Create(&billItem).Error; err != nil {
		t.Fatalf("seed bill item: %v", err)
	}

	settlement := CheckoutSettlement{
		SettlementNo: fmt.Sprintf("MOVE-%d-%d", roomID, tenantID),
		UserID:       env.adminID, LedgerID: ledgerID, TenantID: tenantID, RoomID: roomID,
		TenantName: "迁移租户", RoomNo: "MV1", ConfirmedAt: time.Now(),
	}
	if err := env.db.Create(&settlement).Error; err != nil {
		t.Fatalf("seed checkout settlement: %v", err)
	}
	settlementItem := CheckoutSettlementItem{
		UserID: env.adminID, LedgerID: ledgerID, SettlementID: settlement.ID,
		FeeKey: "move_settlement", Name: "迁移结算项", Kind: checkoutItemKindCharge, Amount: 88,
	}
	if err := env.db.Create(&settlementItem).Error; err != nil {
		t.Fatalf("seed checkout settlement item: %v", err)
	}

	source := CustomOrderSource{
		SourceBillID: sourceBillID, CustomOrderBillID: customBill.ID, LedgerID: ledgerID,
		SourceSnapshot: "{}",
	}
	if err := env.db.Create(&source).Error; err != nil {
		t.Fatalf("seed custom order source: %v", err)
	}
	if err := env.db.Create(&Payment{
		UserID: userID, LedgerID: ledgerID, BillID: customBill.ID,
		Amount: 8, PaidAt: time.Now(), Items: "[]", Note: "迁移前收款",
	}).Error; err != nil {
		t.Fatalf("seed custom order payment: %v", err)
	}
	payReq := customOrderPayRequest{RequestID: "move-pay", Amount: 8, Note: "迁移前收款"}
	payloadHash, err := customOrderPaymentPayloadHash(&payReq)
	if err != nil {
		t.Fatalf("hash custom order payment request: %v", err)
	}
	paymentRequest := CustomOrderPaymentRequest{
		UserID: userID, LedgerID: ledgerID, BillID: customBill.ID,
		RequestID: payReq.RequestID, PayloadHash: payloadHash,
	}
	if err := env.db.Create(&paymentRequest).Error; err != nil {
		t.Fatalf("seed custom order payment request: %v", err)
	}

	var billItems int64
	env.db.Model(&BillItem{}).Where("bill_id IN ?", []uint{sourceBillID, customBill.ID}).Count(&billItems)
	return customBill.ID, settlement.ID, settlementItem.ID, source.ID, paymentRequest.ID, billItems
}

func TestRoomMoveCarriesWholeCluster(t *testing.T) {
	env := setupEnv(t)
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	t.Cleanup(func() { attachmentsDirOverride = "" })

	owner := newPersonalLedger(t, env, "move-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "搬迁A台账")
	ledgerB := createSharedLedger(t, env, owner.token, "搬迁B台账")
	roomID, tenantID := moveFixture(t, env, owner.token, ledgerA, "MV1")
	var sourceBill Bill
	env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&sourceBill)
	customBillID, settlementID, settlementItemID, sourceID, paymentRequestID, billItemCount := seedMoveFinancialChildren(
		t, env, owner.userID, ledgerA, roomID, tenantID, sourceBill.ID)

	// 迁移前的文件都在 A 目录下
	var att TenantAttachment
	env.db.Where("tenant_id = ?", tenantID).First(&att)
	var roomPhoto RoomPhoto
	env.db.Where("room_id = ?", roomID).First(&roomPhoto)
	var meterPhoto MeterPhoto
	env.db.Where("room_id = ?", roomID).First(&meterPhoto)
	prefixA := fmt.Sprintf("ledger-%d/", ledgerA)
	for _, rel := range []string{att.FilePath, roomPhoto.FilePath, meterPhoto.FilePath} {
		if len(rel) < len(prefixA) || rel[:len(prefixA)] != prefixA {
			t.Fatalf("迁移前的路径应带 A 前缀：%s", rel)
		}
		if !fileExists(attachmentAbsPath(rel)) {
			t.Fatalf("迁移前的文件不存在：%s", rel)
		}
	}

	// 租户若已绑定登录账号：搬家后门户仍要能找到他（账号关联与台账无关，
	// 门户可见范围由档案自己推导——这条链路不能被搬家弄断）
	linkedID, _ := mkUser(t, env, "move-tenant-account", UserStatusActive)
	if err := env.db.Model(&Tenant{}).Where("id = ?", tenantID).
		Update("account_user_id", linkedID).Error; err != nil {
		t.Fatalf("link tenant account: %v", err)
	}

	w := doJSON(env.r, http.MethodPost,
		fmt.Sprintf("/api/rental/rooms/%d/move?ledger_id=%d", roomID, ledgerA), owner.token,
		map[string]interface{}{"target_ledger_id": ledgerB})
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}
	if t2, ok := portalTenant(env.db, linkedID); !ok || t2.LedgerID != ledgerB || t2.ID != tenantID {
		t.Errorf("搬家后门户应仍能解析到该档案：ok=%v ledger=%v", ok, t2.LedgerID)
	}
	counts := field(t, decodeBody(t, w), "data", "counts").(map[string]interface{})
	if num(counts["tenants"]) != 1 || num(counts["members"]) != 1 || num(counts["bills"]) != 2 ||
		num(counts["payments"]) != 2 || num(counts["bill_items"]) != float64(billItemCount) ||
		num(counts["checkout_settlements"]) != 1 || num(counts["checkout_settlement_items"]) != 1 ||
		num(counts["custom_order_sources"]) != 1 || num(counts["custom_order_payment_requests"]) != 1 ||
		num(counts["attachments"]) != 1 ||
		num(counts["room_photos"]) != 1 || num(counts["meter_photos"]) != 1 {
		t.Errorf("迁移件数不对：%v", counts)
	}

	// 库里：整簇数据的台账都变成 B
	if got := ledgerOf(t, env, &Room{}, roomID); got != ledgerB {
		t.Errorf("room.org_id = %d, want %d", got, ledgerB)
	}
	if got := ledgerOf(t, env, &Tenant{}, tenantID); got != ledgerB {
		t.Errorf("tenant.org_id = %d, want %d", got, ledgerB)
	}
	var member TenantMember
	env.db.Where("tenant_id = ?", tenantID).First(&member)
	if member.LedgerID != ledgerB {
		t.Errorf("member.org_id = %d, want %d", member.LedgerID, ledgerB)
	}
	var rec MeterRecord
	env.db.Where("room_id = ?", roomID).First(&rec)
	if rec.LedgerID != ledgerB {
		t.Errorf("meter_record.org_id = %d, want %d", rec.LedgerID, ledgerB)
	}
	var bill Bill
	env.db.Where("room_id = ?", roomID).First(&bill)
	if bill.LedgerID != ledgerB {
		t.Errorf("bill.org_id = %d, want %d", bill.LedgerID, ledgerB)
	}
	var payment Payment
	env.db.Where("bill_id = ?", bill.ID).First(&payment)
	if payment.LedgerID != ledgerB {
		t.Errorf("payment.org_id = %d, want %d", payment.LedgerID, ledgerB)
	}
	var billItem BillItem
	env.db.Where("bill_id = ? AND fee_key = ?", sourceBill.ID, "move_custom").First(&billItem)
	for _, tc := range []struct {
		name  string
		model interface{}
		id    uint
	}{
		{"bill_item", &BillItem{}, billItem.ID},
		{"checkout_settlement", &CheckoutSettlement{}, settlementID},
		{"checkout_settlement_item", &CheckoutSettlementItem{}, settlementItemID},
		{"custom_order_source", &CustomOrderSource{}, sourceID},
		{"custom_order_payment_request", &CustomOrderPaymentRequest{}, paymentRequestID},
	} {
		if got := ledgerOf(t, env, tc.model, tc.id); got != ledgerB {
			t.Errorf("%s.org_id = %d, want %d", tc.name, got, ledgerB)
		}
	}
	assertNoOldOrphans := func(name string, model interface{}, where string, args ...interface{}) {
		t.Helper()
		var oldCount int64
		env.db.Model(model).Where(where, args...).Where("org_id = ?", ledgerA).Count(&oldCount)
		if oldCount != 0 {
			t.Errorf("%s 在旧台账残留 %d 条孤儿记录", name, oldCount)
		}
	}
	assertNoOldOrphans("bill_items", &BillItem{}, "bill_id IN ?", []uint{sourceBill.ID, customBillID})
	assertNoOldOrphans("checkout_settlements", &CheckoutSettlement{}, "tenant_id = ?", tenantID)
	assertNoOldOrphans("checkout_settlement_items", &CheckoutSettlementItem{}, "settlement_id = ?", settlementID)
	assertNoOldOrphans("custom_order_sources", &CustomOrderSource{}, "id = ?", sourceID)
	assertNoOldOrphans("custom_order_payment_requests", &CustomOrderPaymentRequest{}, "id = ?", paymentRequestID)

	// 幂等键随订单迁移后，重放迁移前的同一请求不能再产生一笔收款。
	w = doJSON(env.r, http.MethodPost,
		fmt.Sprintf("%s?ledger_id=%d", customOrderPayPath(customBillID), ledgerB), owner.token,
		map[string]interface{}{"amount": 8, "note": "迁移前收款", "request_id": "move-pay"})
	if w.Code != http.StatusOK {
		t.Fatalf("replay custom order payment after move: %d %s", w.Code, w.Body.String())
	}
	var customPayments []Payment
	if err := env.db.Where("bill_id = ? AND org_id = ?", customBillID, ledgerB).Find(&customPayments).Error; err != nil {
		t.Fatal(err)
	}
	if len(customPayments) != 1 || !almostEqual(customPayments[0].Amount, 8) {
		t.Fatalf("custom order payments after replay = %+v, want original single payment", customPayments)
	}

	// 盘上：文件挪到 B 目录，老路径不再有文件；库里的相对路径同步改了
	prefixB := fmt.Sprintf("ledger-%d/", ledgerB)
	var att2 TenantAttachment
	env.db.First(&att2, att.ID)
	var roomPhoto2 RoomPhoto
	env.db.First(&roomPhoto2, roomPhoto.ID)
	var meterPhoto2 MeterPhoto
	env.db.First(&meterPhoto2, meterPhoto.ID)
	for _, rel := range []string{att2.FilePath, roomPhoto2.FilePath, meterPhoto2.FilePath} {
		if len(rel) < len(prefixB) || rel[:len(prefixB)] != prefixB {
			t.Fatalf("迁移后路径应带 B 前缀：%s", rel)
		}
		if !fileExists(attachmentAbsPath(rel)) {
			t.Fatalf("迁移后的文件不存在：%s", rel)
		}
	}
	if fileExists(attachmentAbsPath(att.FilePath)) {
		t.Errorf("A 目录下的老文件应已被搬走：%s", att.FilePath)
	}
	// 附件仍可读（前缀校验通过）
	if w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/attachments/%d/file?ledger_id=%d", att.ID, ledgerB), owner.token, nil); w.Code != http.StatusOK {
		t.Errorf("迁移后读附件 = %d, want 200", w.Code)
	}

	// 可见性：A 里查不到这间房，B 里能查到
	listA, listB := []interface{}{}, []interface{}{}
	listA = env.items(decodeBody(t, doJSON(env.r, http.MethodGet,
		fmt.Sprintf("/api/rental/rooms?ledger_id=%d&keyword=MV1", ledgerA), owner.token, nil)))
	listB = env.items(decodeBody(t, doJSON(env.r, http.MethodGet,
		fmt.Sprintf("/api/rental/rooms?ledger_id=%d&keyword=MV1", ledgerB), owner.token, nil)))
	if len(listA) != 0 || len(listB) != 1 {
		t.Errorf("迁移后可见性不对：A=%d B=%d", len(listA), len(listB))
	}
	// 账单也跟着走：A 里没有该房账单，B 里有
	var billsInA, billsInB int64
	env.db.Model(&Bill{}).Where("room_id = ? AND org_id = ?", roomID, ledgerA).Count(&billsInA)
	env.db.Model(&Bill{}).Where("room_id = ? AND org_id = ?", roomID, ledgerB).Count(&billsInB)
	if billsInA != 0 || billsInB != 2 {
		t.Errorf("账单归属不对：A=%d B=%d", billsInA, billsInB)
	}

	// 权限与可见性：旧台账不能再读账单/结算单，目标台账可以，且账单明细完整。
	if w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/bills/%d?ledger_id=%d", sourceBill.ID, ledgerA), owner.token, nil); w.Code != http.StatusNotFound {
		t.Errorf("旧台账读迁移账单 = %d, want 404", w.Code)
	}
	detailB := decodeBody(t, doJSON(env.r, http.MethodGet,
		fmt.Sprintf("/api/rental/bills/%d?ledger_id=%d", sourceBill.ID, ledgerB), owner.token, nil))
	foundCustomItem := false
	for _, raw := range field(t, detailB, "data", "items").([]interface{}) {
		if raw.(map[string]interface{})["key"] == "move_custom" {
			foundCustomItem = true
		}
	}
	if !foundCustomItem {
		t.Error("目标台账账单详情缺少随迁的自定义明细")
	}
	if w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/preview?ledger_id=%d", tenantID, ledgerA), owner.token, nil); w.Code != http.StatusNotFound {
		t.Errorf("旧台账读迁移结算单 = %d, want 404", w.Code)
	}
	checkoutB := decodeBody(t, doJSON(env.r, http.MethodGet,
		fmt.Sprintf("/api/rental/tenants/%d/checkout-settlement/preview?ledger_id=%d", tenantID, ledgerB), owner.token, nil))
	if field(t, checkoutB, "data", "confirmed") != true {
		t.Error("目标台账应读到已确认的随迁结算单")
	}

	// 统计随归属迁移：A 归零，B 保留房间、在租人数与 2026-10 自定义订单账单。
	// 2026-09 来源单已合并，按现有 activeBillScope 口径不再重复计入统计。
	statsOf := func(ledgerID uint) map[string]interface{} {
		t.Helper()
		w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/stats?ledger_id=%d&period=2026-10", ledgerID), owner.token, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("stats ledger %d: %d %s", ledgerID, w.Code, w.Body.String())
		}
		return field(t, decodeBody(t, w), "data").(map[string]interface{})
	}
	statsA, statsB := statsOf(ledgerA), statsOf(ledgerB)
	if num(statsA["rooms_total"]) != 0 || num(statsA["tenants_active"]) != 0 || num(statsA["members_active"]) != 0 {
		t.Errorf("旧台账统计未归零：%v", statsA)
	}
	if num(statsB["rooms_total"]) != 1 || num(statsB["rooms_occupied"]) != 1 ||
		num(statsB["tenants_active"]) != 1 || num(statsB["members_active"]) != 1 {
		t.Errorf("目标台账房源/在租统计不一致：%v", statsB)
	}
	monthA := statsA["month"].(map[string]interface{})
	monthB := statsB["month"].(map[string]interface{})
	if num(monthA["bill_count"]) != 0 || num(monthB["bill_count"]) != 1 {
		t.Errorf("目标月份账单统计不一致：A=%v B=%v", monthA, monthB)
	}
}

func TestRoomMovePreservesBillPaymentIdempotency(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "move-bill-pay-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "账单收款迁移A")
	ledgerB := createSharedLedger(t, env, owner.token, "账单收款迁移B")
	roomID := env.seedRoomDirect(ledgerA, "MV-PAY")
	bill := Bill{
		UserID: owner.userID, LedgerID: ledgerA, RoomID: roomID,
		Period: "2026-11", RoomNo: "MV-PAY", CalculationMode: calculationModeManual,
		TotalAmount: 100, Payable: 100, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	payBody := map[string]interface{}{"amount": 30, "note": "迁移前收款", "request_id": "move-bill-pay"}
	w := doBillPayRequest(t, env, http.MethodPost,
		fmt.Sprintf("/api/rental/bills/%d/pay?ledger_id=%d", bill.ID, ledgerA), owner.token, "", payBody)
	if w.Code != http.StatusOK {
		t.Fatalf("pay before move: %d %s", w.Code, w.Body.String())
	}
	var request BillPaymentRequest
	if err := env.db.Where("user_id = ? AND org_id = ? AND bill_id = ? AND request_id = ?",
		owner.userID, ledgerA, bill.ID, "move-bill-pay").First(&request).Error; err != nil {
		t.Fatal(err)
	}

	w = doJSON(env.r, http.MethodPost,
		fmt.Sprintf("/api/rental/rooms/%d/move?ledger_id=%d", roomID, ledgerA), owner.token,
		map[string]interface{}{"target_ledger_id": ledgerB})
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}
	counts := field(t, decodeBody(t, w), "data", "counts").(map[string]interface{})
	if num(counts["bill_payment_requests"]) != 1 {
		t.Fatalf("moved bill payment request count = %v, want 1", counts["bill_payment_requests"])
	}
	var moved BillPaymentRequest
	if err := env.db.First(&moved, request.ID).Error; err != nil {
		t.Fatal(err)
	}
	if moved.LedgerID != ledgerB || moved.BillID != bill.ID || moved.RequestID != "move-bill-pay" {
		t.Fatalf("moved bill payment request = %+v", moved)
	}

	w = doBillPayRequest(t, env, http.MethodPost,
		fmt.Sprintf("/api/rental/bills/%d/pay?ledger_id=%d", bill.ID, ledgerB), owner.token, "", payBody)
	if w.Code != http.StatusOK {
		t.Fatalf("replay bill payment after move: %d %s", w.Code, w.Body.String())
	}
	var payments []Payment
	if err := env.db.Where("bill_id = ? AND org_id = ?", bill.ID, ledgerB).Find(&payments).Error; err != nil {
		t.Fatal(err)
	}
	if len(payments) != 1 || !almostEqual(payments[0].Amount, 30) {
		t.Fatalf("payments after moved replay = %+v, want original single payment", payments)
	}
}

// TestRoomMoveRollsBackFinancialChildrenOnFailure 验证新增财务子表也参与同一事务：
// 任一子表更新失败时，数据库与已搬迁的附件都必须回到旧台账。
func TestRoomMoveRollsBackFinancialChildrenOnFailure(t *testing.T) {
	env := setupEnv(t)
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	t.Cleanup(func() { attachmentsDirOverride = "" })

	owner := newPersonalLedger(t, env, "move-rollback-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "回滚A台账")
	ledgerB := createSharedLedger(t, env, owner.token, "回滚B台账")
	roomID, tenantID := moveFixture(t, env, owner.token, ledgerA, "MV-RB")
	var sourceBill Bill
	env.db.Where("room_id = ? AND period = ?", roomID, "2026-09").First(&sourceBill)
	customBillID, settlementID, settlementItemID, sourceID, paymentRequestID, _ := seedMoveFinancialChildren(
		t, env, owner.userID, ledgerA, roomID, tenantID, sourceBill.ID)
	billPayReq := billPayRequest{RequestID: "rollback-bill-pay", Amount: 10}
	billPayloadHash, err := billPaymentPayloadHash(&billPayReq)
	if err != nil {
		t.Fatal(err)
	}
	billPaymentRequest := BillPaymentRequest{
		UserID: owner.userID, LedgerID: ledgerA, BillID: sourceBill.ID,
		RequestID: billPayReq.RequestID, PayloadHash: billPayloadHash,
	}
	if err := env.db.Create(&billPaymentRequest).Error; err != nil {
		t.Fatal(err)
	}
	var billItem BillItem
	env.db.Where("bill_id = ? AND fee_key = ?", sourceBill.ID, "move_custom").First(&billItem)
	var attachment TenantAttachment
	env.db.Where("tenant_id = ?", tenantID).First(&attachment)

	if err := env.db.Exec(`CREATE TRIGGER fail_room_move_custom_order_payment_request
		BEFORE UPDATE OF org_id ON custom_order_payment_requests
		BEGIN SELECT RAISE(ABORT, 'forced room move failure'); END`).Error; err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	w := doJSON(env.r, http.MethodPost,
		fmt.Sprintf("/api/rental/rooms/%d/move?ledger_id=%d", roomID, ledgerA), owner.token,
		map[string]interface{}{"target_ledger_id": ledgerB})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("move with forced failure = %d, want 500: %s", w.Code, w.Body.String())
	}

	for _, tc := range []struct {
		name  string
		model interface{}
		id    uint
	}{
		{"room", &Room{}, roomID},
		{"tenant", &Tenant{}, tenantID},
		{"bill_item", &BillItem{}, billItem.ID},
		{"checkout_settlement", &CheckoutSettlement{}, settlementID},
		{"checkout_settlement_item", &CheckoutSettlementItem{}, settlementItemID},
		{"custom_order_source", &CustomOrderSource{}, sourceID},
		{"custom_order_payment_request", &CustomOrderPaymentRequest{}, paymentRequestID},
		{"bill_payment_request", &BillPaymentRequest{}, billPaymentRequest.ID},
	} {
		if got := ledgerOf(t, env, tc.model, tc.id); got != ledgerA {
			t.Errorf("%s 回滚后 org_id = %d, want %d", tc.name, got, ledgerA)
		}
	}
	var customBill Bill
	env.db.First(&customBill, customBillID)
	if customBill.LedgerID != ledgerA {
		t.Errorf("custom bill 回滚后 org_id = %d, want %d", customBill.LedgerID, ledgerA)
	}
	var attachmentAfter TenantAttachment
	env.db.First(&attachmentAfter, attachment.ID)
	if attachmentAfter.FilePath != attachment.FilePath || !fileExists(attachmentAbsPath(attachmentAfter.FilePath)) {
		t.Errorf("附件回滚后路径/文件不一致：before=%s after=%s exists=%v",
			attachment.FilePath, attachmentAfter.FilePath, fileExists(attachmentAbsPath(attachmentAfter.FilePath)))
	}
}

// TestRoomMovePermissions 移动的权限口径：旧台账要完全档、目标台账要操作档，
// 目标必须是共同台账。
func TestRoomMovePermissions(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "move-perm-owner")
	ledgerA := createSharedLedger(t, env, owner.token, "权限A台账")
	ledgerB := createSharedLedger(t, env, owner.token, "权限B台账")
	roomID := env.seedRoomDirect(ledgerA, "MV2")

	move := func(token string, target uint) int {
		w := doJSON(env.r, http.MethodPost,
			fmt.Sprintf("/api/rental/rooms/%d/move?ledger_id=%d", roomID, ledgerA), token,
			map[string]interface{}{"target_ledger_id": target})
		return w.Code
	}

	// 目标必须是共同台账：给自己（owner 的个人台账）搬 → 400
	if code := move(owner.token, owner.ledgerID); code != http.StatusBadRequest {
		t.Errorf("搬到个人台账 = %d, want 400", code)
	}
	// 目标台账不存在 → 400
	if code := move(owner.token, 99999); code != http.StatusBadRequest {
		t.Errorf("目标不存在 = %d, want 400", code)
	}
	// 同一个台账 → 400
	if code := move(owner.token, ledgerA); code != http.StatusBadRequest {
		t.Errorf("搬到原台账 = %d, want 400", code)
	}

	// 只有 A 的编辑档：移出需要完全档 → 403
	editorID, editorTok := mkUser(t, env, "move-editor", UserStatusActive)
	addActiveMember(t, env, ledgerA, editorID, ModulePerms{ModuleRooms: PermEdit})
	if code := move(editorTok, ledgerB); code != http.StatusForbidden {
		t.Errorf("编辑档移出 = %d, want 403", code)
	}
	// 有 A 的完全档、但 B 只有查看档 → 403
	viewOnlyID, viewOnlyTok := mkUser(t, env, "move-view-only", UserStatusActive)
	addActiveMember(t, env, ledgerA, viewOnlyID, ModulePerms{ModuleRooms: PermFull})
	addActiveMember(t, env, ledgerB, viewOnlyID, ModulePerms{ModuleRooms: PermView})
	if code := move(viewOnlyTok, ledgerB); code != http.StatusForbidden {
		t.Errorf("目标只有查看档 = %d, want 403", code)
	}
	// 不是 B 的成员 → 403
	outsiderID, outsiderTok := mkUser(t, env, "move-outsider", UserStatusActive)
	addActiveMember(t, env, ledgerA, outsiderID, ModulePerms{ModuleRooms: PermFull})
	if code := move(outsiderTok, ledgerB); code != http.StatusForbidden {
		t.Errorf("非目标台账成员 = %d, want 403", code)
	}
	// 看不到的房源（别的台账）→ 404
	var bRoom uint = env.seedRoomDirect(ledgerB, "MV3")
	w := doJSON(env.r, http.MethodPost,
		fmt.Sprintf("/api/rental/rooms/%d/move?ledger_id=%d", bRoom, ledgerA), owner.token,
		map[string]interface{}{"target_ledger_id": ledgerB})
	if w.Code != http.StatusNotFound {
		t.Errorf("移到看不见的房源 = %d, want 404", w.Code)
	}
	// 两边都够：A 完全 + B 操作 → 200
	editorFullID, editorFullTok := mkUser(t, env, "move-full-both", UserStatusActive)
	addActiveMember(t, env, ledgerA, editorFullID, ModulePerms{ModuleRooms: PermFull})
	addActiveMember(t, env, ledgerB, editorFullID, ModulePerms{ModuleRooms: PermEdit})
	if code := move(editorFullTok, ledgerB); code != http.StatusOK {
		t.Errorf("A 完全 + B 操作 = %d, want 200", code)
	}
	if got := ledgerOf(t, env, &Room{}, roomID); got != ledgerB {
		t.Errorf("迁移后 room.org_id = %d, want %d", got, ledgerB)
	}
}

func ledgerOf(t *testing.T, env *testEnv, model interface{}, id uint) uint {
	t.Helper()
	switch model.(type) {
	case *Room:
		var r Room
		if err := env.db.First(&r, id).Error; err != nil {
			t.Fatalf("load room: %v", err)
		}
		return r.LedgerID
	case *Tenant:
		var x Tenant
		if err := env.db.First(&x, id).Error; err != nil {
			t.Fatalf("load tenant: %v", err)
		}
		return x.LedgerID
	case *BillItem:
		var x BillItem
		if err := env.db.First(&x, id).Error; err != nil {
			t.Fatalf("load bill item: %v", err)
		}
		return x.LedgerID
	case *CheckoutSettlement:
		var x CheckoutSettlement
		if err := env.db.First(&x, id).Error; err != nil {
			t.Fatalf("load checkout settlement: %v", err)
		}
		return x.LedgerID
	case *CheckoutSettlementItem:
		var x CheckoutSettlementItem
		if err := env.db.First(&x, id).Error; err != nil {
			t.Fatalf("load checkout settlement item: %v", err)
		}
		return x.LedgerID
	case *CustomOrderSource:
		var x CustomOrderSource
		if err := env.db.First(&x, id).Error; err != nil {
			t.Fatalf("load custom order source: %v", err)
		}
		return x.LedgerID
	case *CustomOrderPaymentRequest:
		var x CustomOrderPaymentRequest
		if err := env.db.First(&x, id).Error; err != nil {
			t.Fatalf("load custom order payment request: %v", err)
		}
		return x.LedgerID
	case *BillPaymentRequest:
		var x BillPaymentRequest
		if err := env.db.First(&x, id).Error; err != nil {
			t.Fatalf("load bill payment request: %v", err)
		}
		return x.LedgerID
	}
	t.Fatalf("unsupported model %T", model)
	return 0
}
