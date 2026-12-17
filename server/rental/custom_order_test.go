package rental

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"smallgo/server/database"
	"smallgo/server/middleware"
	"smallgo/server/sysconfig"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ensureCustomOrderTestRoute 让本文件在根代理接入 rental.go 前后都能独立跑。
// 已接入时直接复用真实路由；未接入时只在测试引擎上补一条同等中间件链的路由。
func ensureCustomOrderTestRoute(env *testEnv) {
	env.t.Helper()
	router, ok := env.r.(*gin.Engine)
	if !ok {
		env.t.Fatalf("test router type = %T, want *gin.Engine", env.r)
	}
	for _, route := range router.Routes() {
		if route.Method == http.MethodPost && route.Path == "/api/rental/custom-orders" {
			return
		}
	}
	secret, err := sysconfig.GetConfig(env.db, "jwt_secret", 0)
	if err != nil || secret == "" {
		env.t.Fatalf("jwt secret: %v", err)
	}
	authGroup := router.Group("/api", middleware.RequireAuth(secret, env.db))
	scoped := authGroup.Group("", resolveLedger(env.db), denyTenantRole())
	setupCustomOrderRoutes(scoped, env.db)
}

func seedCustomOrderRoom(t *testing.T, env *testEnv, ledgerID, userID uint, roomNo string) Room {
	t.Helper()
	room := Room{UserID: userID, LedgerID: ledgerID, RoomNo: roomNo, DefaultRent: 1000}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("create room: %v", err)
	}
	tenant := Tenant{
		UserID: userID, LedgerID: ledgerID, RoomID: room.ID, Name: "自定义订单租户",
		Phone: "13800000000", Active: true, PayCycle: payCycleMonthly, BillingAnchorDay: 1,
	}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	return room
}

func seedCustomOrderSourceBill(t *testing.T, env *testEnv, room Room, period string, total, paid float64, status string) Bill {
	t.Helper()
	bill := Bill{
		UserID: room.UserID, LedgerID: room.LedgerID, RoomID: room.ID, Period: period,
		CoverageStart: period + "-01", CoverageEnd: coverageEndFromPeriod(period),
		BillingAnchorDay: 1, CalculationMode: calculationModeAuto,
		RoomNo: room.RoomNo, TenantName: "自定义订单租户", Rent: total,
		PayCycle: payCycleMonthly, WaterMode: waterModeMeter,
		TotalAmount: total, Payable: total, PaidAmount: paid, Status: status,
		Remark: "历史来源账单",
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatalf("create source bill: %v", err)
	}
	if err := syncBillItems(env.db, &bill, nil); err != nil {
		t.Fatalf("sync source items: %v", err)
	}
	return bill
}

func customOrderRequestBody(roomID uint, sourceIDs []uint, period string) map[string]interface{} {
	return map[string]interface{}{
		"room_id": roomID, "period": period,
		"coverage_start": period + "-01", "coverage_end": coverageEndFromPeriod(period),
		"title": "历史欠账汇总", "source_bill_ids": sourceIDs,
		"settled_amount": 0, "note": "测试备注",
	}
}

func TestCustomOrderCopiesArrearsAndSettlement(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO01")
	source1 := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 20, billStatusPartial)
	source2 := seedCustomOrderSourceBill(t, env, room, "2026-02", 50, 0, billStatusUnpaid)

	body := customOrderRequestBody(room.ID, []uint{source1.ID, source2.ID}, "2026-03")
	body["settled_amount"] = 30
	w := env.do(http.MethodPost, "/api/rental/custom-orders", body)
	if w.Code != http.StatusOK {
		t.Fatalf("create custom order: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	id := uint(num(data["id"]))
	if id == 0 || id == source1.ID || id == source2.ID {
		t.Fatalf("custom order must be an independent bill, id=%d", id)
	}
	if data["calculation_mode"] != calculationModeManual {
		t.Fatalf("calculation_mode = %v, want manual", data["calculation_mode"])
	}
	if !almostEqual(num(data["total_amount"]), 130) || !almostEqual(num(data["extra_amount"]), 130) {
		t.Fatalf("total/extra = %v/%v, want 130/130", data["total_amount"], data["extra_amount"])
	}
	if !almostEqual(num(data["payable"]), 130) || !almostEqual(num(data["paid_amount"]), 30) {
		t.Fatalf("payable/paid = %v/%v, want 130/30", data["payable"], data["paid_amount"])
	}
	if !almostEqual(num(data["payable"])-num(data["paid_amount"]), 100) {
		t.Fatalf("net payable = %v, want 100", num(data["payable"])-num(data["paid_amount"]))
	}
	if data["status"] != billStatusPartial {
		t.Fatalf("status = %v, want partial", data["status"])
	}
	if !contains(fmt.Sprint(data["remark"]), "历史欠账汇总") || !contains(fmt.Sprint(data["remark"]), "测试备注") {
		t.Fatalf("remark missing title/note: %v", data["remark"])
	}

	var items []BillItem
	if err := env.db.Where("bill_id = ?", id).Order("id ASC").Find(&items).Error; err != nil {
		t.Fatalf("query custom items: %v", err)
	}
	if len(items) != 2 || !almostEqual(items[0].Amount, 80) || !almostEqual(items[1].Amount, 50) {
		t.Fatalf("custom items = %+v, want arrears 80/50", items)
	}
	if items[0].FeeKey != fmt.Sprintf("custom-order-source:%d", source1.ID) {
		t.Fatalf("first item key = %q", items[0].FeeKey)
	}

	var payments []Payment
	if err := env.db.Where("bill_id = ?", id).Find(&payments).Error; err != nil {
		t.Fatalf("query payments: %v", err)
	}
	if len(payments) != 1 || !almostEqual(payments[0].Amount, 30) {
		t.Fatalf("payments = %+v, want one 30 yuan settlement", payments)
	}
	allocated := paymentItems(payments[0].Items)
	if len(allocated) != 1 || !almostEqual(allocated[0].Amount, 30) {
		t.Fatalf("payment allocation = %+v", allocated)
	}
	detail := field(t, decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", id), nil)), "data").(map[string]interface{})
	rows := detail["items"].([]interface{})
	if len(rows) != 2 {
		t.Fatalf("detail items = %d, want 2", len(rows))
	}
	if !almostEqual(num(rows[0].(map[string]interface{})["paid"]), 30) || !almostEqual(num(rows[0].(map[string]interface{})["arrears"]), 50) {
		t.Fatalf("first item paid/arrears = %v/%v, want 30/50", rows[0].(map[string]interface{})["paid"], rows[0].(map[string]interface{})["arrears"])
	}
	if !almostEqual(num(rows[1].(map[string]interface{})["paid"]), 0) || !almostEqual(num(rows[1].(map[string]interface{})["arrears"]), 50) {
		t.Fatalf("second item paid/arrears = %v/%v, want 0/50", rows[1].(map[string]interface{})["paid"], rows[1].(map[string]interface{})["arrears"])
	}

	var metadata []CustomOrderSource
	if err := env.db.Where("custom_order_bill_id = ?", id).Order("source_bill_id ASC").Find(&metadata).Error; err != nil {
		t.Fatalf("query metadata: %v", err)
	}
	if len(metadata) != 2 || metadata[0].SourceBillID != source1.ID || metadata[1].SourceBillID != source2.ID {
		t.Fatalf("metadata = %+v", metadata)
	}
	var snapshot customOrderSourceSnapshot
	if err := json.Unmarshal([]byte(metadata[0].SourceSnapshot), &snapshot); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if snapshot.BillID != source1.ID || !almostEqual(snapshot.CopiedArrears, 80) || len(snapshot.Items) == 0 {
		t.Fatalf("snapshot = %+v", snapshot)
	}

	var unchanged Bill
	if err := env.db.First(&unchanged, source1.ID).Error; err != nil {
		t.Fatalf("reload source: %v", err)
	}
	if !almostEqual(unchanged.PaidAmount, 20) || unchanged.Status != billStatusPartial {
		t.Fatalf("source bill was modified: %+v", unchanged)
	}
}

func TestCustomOrderIncludeRegularCharges(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-INC")
	source1 := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 20, billStatusPartial)
	source2 := seedCustomOrderSourceBill(t, env, room, "2026-02", 50, 0, billStatusUnpaid)
	body := customOrderRequestBody(room.ID, []uint{source1.ID, source2.ID}, "2026-03")
	body["include_regular_charges"] = true
	body["settled_amount"] = 150
	w := env.do(http.MethodPost, "/api/rental/custom-orders", body)
	if w.Code != http.StatusOK {
		t.Fatalf("create combined custom order: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if !almostEqual(num(data["rent"]), 1000) || !almostEqual(num(data["extra_amount"]), 130) ||
		!almostEqual(num(data["total_amount"]), 1130) || !almostEqual(num(data["payable"]), 1130) ||
		!almostEqual(num(data["paid_amount"]), 150) || data["status"] != billStatusPartial {
		t.Fatalf("combined data = %v", data)
	}
	if !almostEqual(num(data["carry_in"]), 0) {
		t.Fatalf("combined carry_in = %v, want 0 (来源欠款不能被结转重复计入)", data["carry_in"])
	}
	id := uint(num(data["id"]))
	detail := field(t, decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", id), nil)), "data").(map[string]interface{})
	items := detail["items"].([]interface{})
	sum, rent, sourceDebt := 0.0, 0.0, 0.0
	for _, raw := range items {
		row := raw.(map[string]interface{})
		amount := num(row["amount"])
		sum += amount
		if row["key"] == feeKeyRent {
			rent = amount
		}
		if strings.HasPrefix(fmt.Sprint(row["key"]), "custom-order-source:") {
			sourceDebt += amount
		}
	}
	if !almostEqual(round2(sum), 1130) || !almostEqual(rent, 1000) || !almostEqual(sourceDebt, 130) {
		t.Fatalf("combined items sum/rent/sourceDebt = %v/%v/%v, want 1130/1000/130; items=%+v", sum, rent, sourceDebt, items)
	}
	var payments []Payment
	if err := env.db.Where("bill_id = ?", id).Find(&payments).Error; err != nil {
		t.Fatalf("query combined settlement payment: %v", err)
	}
	if len(payments) != 1 || !almostEqual(payments[0].Amount, 150) {
		t.Fatalf("combined settlement payments = %+v, want one 150", payments)
	}
	allocation := paymentItems(payments[0].Items)
	allocated := 0.0
	for _, part := range allocation {
		allocated += part.Amount
	}
	if len(allocation) == 0 || !almostEqual(round2(allocated), 150) {
		t.Fatalf("combined settlement allocation = %+v, want sum 150 (not limited to copied debt 130)", allocation)
	}
	var createLogs []database.AuditLog
	if err := env.db.Where("action = ? AND target_id = ?", customOrderCreateAuditAction, id).Order("id DESC").Find(&createLogs).Error; err != nil {
		t.Fatalf("query combined create audit: %v", err)
	}
	if len(createLogs) != 1 {
		t.Fatalf("combined create audit count = %d, want 1", len(createLogs))
	}
	var auditDetail customOrderAuditDetail
	if err := json.Unmarshal([]byte(createLogs[0].Detail), &auditDetail); err != nil {
		t.Fatalf("decode combined create audit: %v", err)
	}
	if !almostEqual(auditDetail.CopiedArrears, 130) || !almostEqual(auditDetail.RegularCharges, 1000) {
		t.Fatalf("combined audit copied/regular = %v/%v, want 130/1000", auditDetail.CopiedArrears, auditDetail.RegularCharges)
	}
	// 老调用方不传 include_regular_charges 时仍是单独的历史欠款单，不追加本期租金。
	other := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-OLD")
	oldSource := seedCustomOrderSourceBill(t, env, other, "2026-01", 100, 0, billStatusUnpaid)
	w = env.do(http.MethodPost, "/api/rental/custom-orders", customOrderRequestBody(other.ID, []uint{oldSource.ID}, "2026-02"))
	if w.Code != http.StatusOK {
		t.Fatalf("legacy custom order: %d %s", w.Code, w.Body.String())
	}
	oldData := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if !almostEqual(num(oldData["total_amount"]), 100) || !almostEqual(num(oldData["rent"]), 0) {
		t.Fatalf("legacy custom order changed: total=%v rent=%v", oldData["total_amount"], oldData["rent"])
	}
}

func TestCustomOrderIncludeRegularChargesConflict(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO-INC-C")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-02"}); w.Code != http.StatusOK {
		t.Fatalf("generate target bill: %d %s", w.Code, w.Body.String())
	}
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-02")
	body["include_regular_charges"] = true
	if w := env.do(http.MethodPost, "/api/rental/custom-orders", body); w.Code != http.StatusBadRequest {
		t.Fatalf("include regular with existing target = %d, want 400: %s", w.Code, w.Body.String())
	}
}

func TestCustomOrderRejectsDuplicateSource(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO02")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)

	dup := customOrderRequestBody(room.ID, []uint{source.ID, source.ID}, "2026-03")
	if w := env.do(http.MethodPost, "/api/rental/custom-orders", dup); w.Code != http.StatusBadRequest {
		t.Fatalf("duplicate ids in one request = %d, want 400: %s", w.Code, w.Body.String())
	}
	first := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	if w := env.do(http.MethodPost, "/api/rental/custom-orders", first); w.Code != http.StatusOK {
		t.Fatalf("first copy = %d %s", w.Code, w.Body.String())
	}
	second := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-04")
	if w := env.do(http.MethodPost, "/api/rental/custom-orders", second); w.Code != http.StatusBadRequest {
		t.Fatalf("second copy = %d, want 400: %s", w.Code, w.Body.String())
	}
	var bills int64
	if err := env.db.Model(&Bill{}).Where("room_id = ?", room.ID).Count(&bills).Error; err != nil {
		t.Fatalf("count bills: %v", err)
	}
	if bills != 2 {
		t.Fatalf("bill count = %d, want source + one custom order", bills)
	}
}

func TestCustomOrderRejectsCrossLedgerSource(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO03")
	foreign := newPersonalLedger(t, env, "custom-order-foreign")
	foreignBill := seedCustomOrderSourceBill(t, env, room, "2026-02", 80, 0, billStatusUnpaid)
	if err := env.db.Model(&Bill{}).Where("id = ?", foreignBill.ID).Update("org_id", foreign.ledgerID).Error; err != nil {
		t.Fatalf("move source to foreign ledger: %v", err)
	}
	body := customOrderRequestBody(room.ID, []uint{foreignBill.ID}, "2026-03")
	w := env.do(http.MethodPost, "/api/rental/custom-orders", body)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-ledger source = %d, want 404: %s", w.Code, w.Body.String())
	}
	var count int64
	if err := env.db.Model(&CustomOrderSource{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("cross-ledger attempt must not write metadata: count=%d err=%v", count, err)
	}
}

func TestCustomOrderRejectsCrossRoomSource(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO03A")
	otherRoom := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO03B")
	source := seedCustomOrderSourceBill(t, env, otherRoom, "2026-02", 80, 0, billStatusUnpaid)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	w := env.do(http.MethodPost, "/api/rental/custom-orders", body)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-room source = %d, want 404: %s", w.Code, w.Body.String())
	}
}

func TestCustomOrderPermissionDenied(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	ledgerID := createSharedLedger(t, env, env.token, "自定义订单共享台账")
	room := seedCustomOrderRoom(t, env, ledgerID, env.adminID, "CO04")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	path := fmt.Sprintf("/api/rental/custom-orders?ledger_id=%d", ledgerID)

	viewer := newPersonalLedger(t, env, "custom-order-viewer")
	addActiveMember(t, env, ledgerID, viewer.userID, ModulePerms{ModuleBills: PermView, ModuleTenants: PermView})
	if w := doJSON(env.r, http.MethodPost, path, viewer.token, body); w.Code != http.StatusForbidden {
		t.Fatalf("view-only member = %d, want 403: %s", w.Code, w.Body.String())
	}

	editor := newPersonalLedger(t, env, "custom-order-editor")
	addActiveMember(t, env, ledgerID, editor.userID, ModulePerms{ModuleBills: PermEdit})
	if w := doJSON(env.r, http.MethodPost, path, editor.token, body); w.Code != http.StatusForbidden {
		t.Fatalf("member without tenant view = %d, want 403: %s", w.Code, w.Body.String())
	}
}

func TestCustomOrderAllowsOverlappingHistoricalCoverage(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO05")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	overlap := Bill{
		UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-02",
		CoverageStart: "2026-02-01", CoverageEnd: "2026-04-30", CalculationMode: calculationModeAuto,
		RoomNo: room.RoomNo, TenantName: "自定义订单租户", Rent: 10,
		PayCycle: payCycleQuarterly, WaterMode: waterModeMeter,
		TotalAmount: 10, Payable: 10, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&overlap).Error; err != nil {
		t.Fatalf("create overlapping bill: %v", err)
	}
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	w := env.do(http.MethodPost, "/api/rental/custom-orders", body)
	if w.Code != http.StatusOK {
		t.Fatalf("historical coverage overlap must be allowed: %d %s", w.Code, w.Body.String())
	}
}

func TestCustomOrderRejectsInvalidCoverageAndSettlement(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO06")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)

	badRange := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	badRange["coverage_start"] = "2026-03-20"
	badRange["coverage_end"] = "2026-03-10"
	if w := env.do(http.MethodPost, "/api/rental/custom-orders", badRange); w.Code != http.StatusBadRequest {
		t.Fatalf("reversed range = %d, want 400: %s", w.Code, w.Body.String())
	}

	tooMuch := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	tooMuch["settled_amount"] = 100.01
	if w := env.do(http.MethodPost, "/api/rental/custom-orders", tooMuch); w.Code != http.StatusBadRequest {
		t.Fatalf("settlement above debt = %d, want 400: %s", w.Code, w.Body.String())
	}

	paid := seedCustomOrderSourceBill(t, env, room, "2026-02", 50, 50, billStatusPaid)
	paidBody := customOrderRequestBody(room.ID, []uint{paid.ID}, "2026-03")
	if w := env.do(http.MethodPost, "/api/rental/custom-orders", paidBody); w.Code != http.StatusBadRequest {
		t.Fatalf("paid source = %d, want 400: %s", w.Code, w.Body.String())
	}
}

func createCustomOrderForTest(t *testing.T, env *testEnv, body map[string]interface{}) (uint, Bill) {
	t.Helper()
	w := env.do(http.MethodPost, "/api/rental/custom-orders", body)
	if w.Code != http.StatusOK {
		t.Fatalf("create custom order: %d %s", w.Code, w.Body.String())
	}
	id := uint(num(field(t, decodeBody(t, w), "data", "id")))
	var bill Bill
	if err := env.db.First(&bill, id).Error; err != nil {
		t.Fatalf("reload custom order: %v", err)
	}
	return id, bill
}

func TestCustomOrderRetryIsIdempotentAndAudited(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO07")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 20, billStatusPartial)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")

	id, bill := createCustomOrderForTest(t, env, body)
	w := env.do(http.MethodPost, "/api/rental/custom-orders", body)
	if w.Code != http.StatusOK {
		t.Fatalf("retry create: %d %s", w.Code, w.Body.String())
	}
	retriedID := uint(num(field(t, decodeBody(t, w), "data", "id")))
	if retriedID != id {
		t.Fatalf("retry returned bill %d, want original %d", retriedID, id)
	}
	var billCount int64
	if err := env.db.Model(&Bill{}).Where("room_id = ?", room.ID).Count(&billCount).Error; err != nil {
		t.Fatalf("count bills: %v", err)
	}
	if billCount != 2 {
		t.Fatalf("bill count after retry = %d, want source + one custom order", billCount)
	}

	var logs []database.AuditLog
	if err := env.db.Where("action = ? AND target_id = ?", customOrderCreateAuditAction, id).
		Order("id DESC").Find(&logs).Error; err != nil {
		t.Fatalf("query audit logs: %v", err)
	}
	if len(logs) != 2 {
		t.Fatalf("create audit entries = %d, want one per request", len(logs))
	}
	var detail customOrderAuditDetail
	if err := json.Unmarshal([]byte(logs[0].Detail), &detail); err != nil {
		t.Fatalf("decode audit detail: %v", err)
	}
	if detail.Result != "success" || detail.RequestID == "" || len(detail.SourceBillIDs) != 1 ||
		detail.SourceBillIDs[0] != source.ID || !almostEqual(detail.CopiedArrears, bill.TotalAmount) {
		t.Fatalf("audit detail = %+v", detail)
	}
}

func TestCustomOrderDeleteReleasesUnpaidSources(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO08")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	id, _ := createCustomOrderForTest(t, env, body)

	w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/custom-orders/%d", id), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete unpaid custom order: %d %s", w.Code, w.Body.String())
	}
	var metadataCount int64
	if err := env.db.Model(&CustomOrderSource{}).Where("custom_order_bill_id = ?", id).Count(&metadataCount).Error; err != nil {
		t.Fatalf("count metadata: %v", err)
	}
	if metadataCount != 0 {
		t.Fatalf("metadata rows after delete = %d, want 0", metadataCount)
	}
	var auditCount int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_id = ? AND detail LIKE ?", customOrderDeleteAuditAction, id, `%"result":"success"%`).
		Count(&auditCount).Error; err != nil {
		t.Fatalf("count delete audit: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("delete audit count = %d, want 1", auditCount)
	}
	var sourceAfter Bill
	if err := env.db.First(&sourceAfter, source.ID).Error; err != nil {
		t.Fatalf("source missing after release: %v", err)
	}
	if !almostEqual(sourceAfter.TotalAmount, 100) || sourceAfter.Status != billStatusUnpaid {
		t.Fatalf("source changed after release: %+v", sourceAfter)
	}

	retryBody := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-04")
	if _, recreated := createCustomOrderForTest(t, env, retryBody); recreated.ID == id {
		t.Fatalf("recreated custom order reused deleted id %d", id)
	}
}

func TestCustomOrderDeleteRejectedAfterSettlement(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO09")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	body["settled_amount"] = 30
	id, _ := createCustomOrderForTest(t, env, body)

	w := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/custom-orders/%d", id), nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("delete settled custom order = %d, want 400: %s", w.Code, w.Body.String())
	}
	var billCount, paymentCount, metadataCount int64
	if err := env.db.Model(&Bill{}).Where("id = ?", id).Count(&billCount).Error; err != nil {
		t.Fatalf("count bill: %v", err)
	}
	if err := env.db.Model(&Payment{}).Where("bill_id = ?", id).Count(&paymentCount).Error; err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if err := env.db.Model(&CustomOrderSource{}).Where("custom_order_bill_id = ?", id).Count(&metadataCount).Error; err != nil {
		t.Fatalf("count metadata: %v", err)
	}
	if billCount != 1 || paymentCount != 1 || metadataCount != 1 {
		t.Fatalf("settled order changed after rejected delete: bills=%d payments=%d metadata=%d", billCount, paymentCount, metadataCount)
	}
}

func TestCustomOrderUpdateOnlyMetadata(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO10")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 20, billStatusPartial)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	id, before := createCustomOrderForTest(t, env, body)

	w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/custom-orders/%d", id), map[string]interface{}{
		"title": "修订后的标题", "note": "修订备注", "total_amount": 99999, "paid_amount": 99999,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update custom order: %d %s", w.Code, w.Body.String())
	}
	var after Bill
	if err := env.db.First(&after, id).Error; err != nil {
		t.Fatalf("reload updated order: %v", err)
	}
	if after.Remark != customOrderRemark("修订后的标题", "修订备注") ||
		!almostEqual(after.TotalAmount, before.TotalAmount) || !almostEqual(after.PaidAmount, before.PaidAmount) {
		t.Fatalf("updated order = %+v, before = %+v", after, before)
	}
	var auditCount int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("action = ? AND target_id = ? AND detail LIKE ?", customOrderUpdateAuditAction, id, `%"result":"success"%`).
		Count(&auditCount).Error; err != nil {
		t.Fatalf("count update audit: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("update audit count = %d, want 1", auditCount)
	}
}

func TestCustomOrderSourceOptionsMarkCopiedAndEligible(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO11")
	source := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 0, billStatusUnpaid)
	other := seedCustomOrderSourceBill(t, env, room, "2026-02", 50, 0, billStatusUnpaid)
	body := customOrderRequestBody(room.ID, []uint{source.ID}, "2026-03")
	id, _ := createCustomOrderForTest(t, env, body)

	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/custom-orders/sources?room_id=%d", room.ID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list source options: %d %s", w.Code, w.Body.String())
	}
	rows := field(t, decodeBody(t, w), "data").([]interface{})
	seenSource, seenOther, seenCustom := false, false, false
	for _, raw := range rows {
		row := raw.(map[string]interface{})
		switch uint(num(row["id"])) {
		case source.ID:
			seenSource = true
			if row["copied_to_custom_order"] != true || row["eligible"] != false || uint(num(row["custom_order_bill_id"])) != id {
				t.Fatalf("copied source option = %+v", row)
			}
		case other.ID:
			seenOther = true
			if row["copied_to_custom_order"] != false || row["eligible"] != true {
				t.Fatalf("eligible source option = %+v", row)
			}
		case id:
			seenCustom = true
			if row["is_custom_order"] != true || row["eligible"] != false {
				t.Fatalf("custom order option = %+v", row)
			}
		}
	}
	if !seenSource || !seenOther || !seenCustom {
		t.Fatalf("source options missing rows: source=%v other=%v custom=%v", seenSource, seenOther, seenCustom)
	}
}

func TestCustomOrderRejectsTooManySources(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO12")
	ids := make([]uint, maxCustomOrderSources+1)
	for i := range ids {
		ids[i] = uint(i + 1)
	}
	w := env.do(http.MethodPost, "/api/rental/custom-orders", customOrderRequestBody(room.ID, ids, "2026-03"))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "100") {
		t.Fatalf("too many sources = %d %s, want 400 mentioning 100", w.Code, w.Body.String())
	}
}

func TestCustomOrderCarryoverDebtNotDuplicated(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO13")
	first := seedCustomOrderSourceBill(t, env, room, "2026-01", 100, 40, billStatusPartial)
	second := seedCustomOrderSourceBill(t, env, room, "2026-02", 50, 0, billStatusUnpaid)
	if err := env.db.Model(&Bill{}).Where("id = ?", second.ID).
		Updates(map[string]interface{}{"carry_in": 60, "payable": 110}).Error; err != nil {
		t.Fatalf("set carryover: %v", err)
	}

	id, bill := createCustomOrderForTest(t, env, customOrderRequestBody(room.ID, []uint{first.ID, second.ID}, "2026-03"))
	if !almostEqual(bill.TotalAmount, 110) || !almostEqual(bill.Payable, 110) {
		t.Fatalf("custom order total/payable = %v/%v, want 110/110 (carry-in must not be copied twice)", bill.TotalAmount, bill.Payable)
	}
	var active []Bill
	if err := env.db.Model(&Bill{}).Scopes(activeBillScope).Where("room_id = ?", room.ID).Find(&active).Error; err != nil {
		t.Fatalf("query active bills: %v", err)
	}
	if len(active) != 1 || active[0].ID != id {
		t.Fatalf("active bills = %+v, want only custom order %d", active, id)
	}
}

func TestCustomOrderCreationBatchesSourceMetadataQueries(t *testing.T) {
	env := setupEnv(t)
	ensureCustomOrderTestRoute(env)
	room := seedCustomOrderRoom(t, env, env.personalLedger, env.adminID, "CO14")
	sourceIDs := make([]uint, 0, 5)
	for i := 0; i < 5; i++ {
		source := seedCustomOrderSourceBill(t, env, room, fmt.Sprintf("2026-%02d", i+1), 100, 0, billStatusUnpaid)
		sourceIDs = append(sourceIDs, source.ID)
	}

	queryCount := 0
	callbackName := "test:custom_order_source_query_count"
	if err := env.db.Callback().Query().After("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "custom_order_sources") {
			queryCount++
		}
	}); err != nil {
		t.Fatalf("register query counter: %v", err)
	}
	defer env.db.Callback().Query().Remove(callbackName)

	createCustomOrderForTest(t, env, customOrderRequestBody(room.ID, sourceIDs, "2026-06"))
	if queryCount < 1 || queryCount > 2 {
		t.Fatalf("custom_order_sources SELECT count = %d, want 1-2 batched queries", queryCount)
	}
}
