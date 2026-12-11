// checkin_receipt_test.go — 入住押金单/入住收据聚合接口回归测试。
package rental

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestCheckinReceiptReturnsMaskedTenantHeaderAndFirstBill(t *testing.T) {
	env := setupEnv(t)
	roomID := seedRentRoom(t, env, "CR01", 1500)
	if err := setLedgerConfigValue(env.db, "rental_property_name", "安心公寓", env.personalLedger); err != nil {
		t.Fatal(err)
	}
	if err := setLedgerConfigValue(env.db, "rental_contact", "13800000000", env.personalLedger); err != nil {
		t.Fatal(err)
	}
	if err := setLedgerConfigValue(env.db, "rental_receipt_note", "请妥善保管入住单据", env.personalLedger); err != nil {
		t.Fatal(err)
	}

	const fullID = "110101199001011234"
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "入住租户", "phone": "13900000000", "id_card": fullID,
		"move_in_date": "2026-11-05", "lease_end_date": "2027-11-04",
		"deposit_items":     []DepositItem{{Name: "租房押金", Amount: 1500}, {Name: "钥匙押金", Amount: 200}},
		"create_first_bill": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	tenantID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/checkin-receipt", tenantID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("checkin receipt: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), fullID) {
		t.Fatalf("response leaked full ID card: %s", w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	tenant := data["tenant"].(map[string]interface{})
	if tenant["id_card_masked"] != "110101********1234" {
		t.Fatalf("masked id = %v", tenant["id_card_masked"])
	}
	if num(tenant["deposit"]) != 1700 || len(tenant["deposit_items"].([]interface{})) != 2 {
		t.Fatalf("tenant deposit snapshot = %v", tenant)
	}
	property := data["property"].(map[string]interface{})
	if property["name"] != "安心公寓" || property["contact"] != "13800000000" || property["note"] != "请妥善保管入住单据" {
		t.Fatalf("property header = %v", property)
	}
	room := data["room"].(map[string]interface{})
	if room["room_no"] != "CR01" || num(room["default_rent"]) != 1500 {
		t.Fatalf("room snapshot = %v", room)
	}
	bill, ok := data["first_bill"].(map[string]interface{})
	if !ok || bill["period"] != "2026-11" || num(bill["rent"]) != 1500 || num(bill["deposit_fee"]) != 1700 {
		t.Fatalf("first bill = %v", data["first_bill"])
	}
	items := data["items"].([]interface{})
	amounts := map[string]float64{}
	for _, raw := range items {
		item := raw.(map[string]interface{})
		amounts[item["key"].(string)] = num(item["amount"])
	}
	var depositItemsTotal float64
	for key, amount := range amounts {
		if key == feeKeyDeposit || strings.HasPrefix(key, feeKeyDeposit+":") {
			depositItemsTotal += amount
		}
	}
	if amounts[feeKeyRent] != 1500 || depositItemsTotal != 1700 {
		t.Fatalf("first bill items = %v", items)
	}
}

func TestCheckinReceiptWithoutFirstBill(t *testing.T) {
	env := setupEnv(t)
	roomID := seedRentRoom(t, env, "CR02", 1200)
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "暂未开账租户", "deposit": 1200, "move_in_date": "2026-11-01",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	tenantID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/checkin-receipt", tenantID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("checkin receipt: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if data["first_bill"] != nil {
		t.Fatalf("first_bill = %v, want nil", data["first_bill"])
	}
	if items, ok := data["items"].([]interface{}); !ok || len(items) != 0 {
		t.Fatalf("items = %v, want empty", data["items"])
	}
}

func TestCheckinReceiptDoesNotReuseOtherTenantBill(t *testing.T) {
	env := setupEnv(t)
	roomID := seedRentRoom(t, env, "CR03", 1000)
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "当前租户", "deposit": 1000, "move_in_date": "2026-11-01",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	tenantID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	otherBill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
		Period: "2026-11", RoomNo: "CR03", TenantName: "上一任租户",
		Rent: 9999, TotalAmount: 9999, Payable: 9999, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&otherBill).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/rental/tenants/%d/checkin-receipt", tenantID)
	w = env.do(http.MethodGet, path, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("checkin receipt: %d %s", w.Code, w.Body.String())
	}
	if data := field(t, decodeBody(t, w), "data").(map[string]interface{}); data["first_bill"] != nil {
		t.Fatalf("first_bill = %v, must not reuse other tenant bill", data["first_bill"])
	}

	matchingBill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID,
		Period: "2026-12", RoomNo: "CR03", TenantID: tenantID, TenantName: "当前租户、同住家属",
		Rent: 1000, TotalAmount: 1000, Payable: 1000, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&matchingBill).Error; err != nil {
		t.Fatal(err)
	}
	w = env.do(http.MethodGet, path, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("checkin receipt: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	bill, ok := data["first_bill"].(map[string]interface{})
	if !ok || num(bill["id"]) != float64(matchingBill.ID) {
		t.Fatalf("first_bill = %v, want matching bill %d", data["first_bill"], matchingBill.ID)
	}
}

func TestCheckinReceiptRequiresTenantAndBillView(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "checkin-owner")
	shared := createSharedLedger(t, env, owner.token, "checkin-ledger")
	ledgerQ := "?ledger_id=" + itoa(shared)

	w := doJSON(env.r, http.MethodPost, "/api/rental/rooms"+ledgerQ, owner.token, map[string]interface{}{
		"community": "A区", "room_no": "CR90", "default_rent": 800,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("seed room: %d %s", w.Code, w.Body.String())
	}
	roomID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	w = doJSON(env.r, http.MethodPost, "/api/rental/tenants"+ledgerQ, owner.token, map[string]interface{}{
		"room_id": roomID, "name": "权限租户", "deposit": 800, "move_in_date": "2026-11-01", "create_first_bill": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	tenantID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	w = doJSON(env.r, http.MethodPost, "/api/auth/register", "", map[string]interface{}{
		"username": "checkin-emp", "password": "secret123",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("register emp: %d %s", w.Code, w.Body.String())
	}
	empID := uint(field(t, decodeBody(t, w), "data", "user", "id").(float64))
	empToken := field(t, decodeBody(t, w), "data", "token").(string)
	inviteAndAccept(t, env, owner.token, empToken, shared, "checkin-emp")

	setPerms := func(perms ModulePerms) {
		t.Helper()
		if w := doJSON(env.r, http.MethodPut,
			"/api/rental/ledgers/"+itoa(shared)+"/members/"+itoa(empID), owner.token,
			map[string]interface{}{"perms": perms}); w.Code != http.StatusOK {
			t.Fatalf("set perms %v: %d %s", perms, w.Code, w.Body.String())
		}
	}
	path := fmt.Sprintf("/api/rental/tenants/%d/checkin-receipt%s", tenantID, ledgerQ)

	// 只有租户查看权：接口必须拒绝，不能借租户权限读取账单金额。
	setPerms(ModulePerms{ModuleRooms: PermView, ModuleTenants: PermView})
	if w := doJSON(env.r, http.MethodGet, path, empToken, nil); w.Code != http.StatusForbidden {
		t.Fatalf("without bill view = %d, want 403: %s", w.Code, w.Body.String())
	}

	// 补齐账单查看权后允许读取。
	setPerms(ModulePerms{ModuleRooms: PermView, ModuleTenants: PermView, ModuleBills: PermView})
	if w := doJSON(env.r, http.MethodGet, path, empToken, nil); w.Code != http.StatusOK {
		t.Fatalf("with both view perms = %d, want 200: %s", w.Code, w.Body.String())
	}
}
