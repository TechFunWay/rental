package rental

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"testing"

	"smallgo/server/database"
)

func createTenantFeeForTest(t *testing.T, env *testEnv, tenantID uint, body map[string]interface{}) TenantFeeItem {
	t.Helper()
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantID), body)
	if w.Code != http.StatusOK {
		t.Fatalf("create tenant fee: %d %s", w.Code, w.Body.String())
	}
	var payload struct {
		Data TenantFeeItem `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode tenant fee: %v", err)
	}
	return payload.Data
}

func tenantFeeStringPtr(value string) *string { return &value }

func TestTenantFeeItemModelCRUDAndAudit(t *testing.T) {
	env := setupEnv(t)
	if !env.db.Migrator().HasTable(&TenantFeeItem{}) {
		t.Fatal("tenant_fee_items 未注册 AutoMigrate")
	}
	if !env.db.Migrator().HasIndex(&TenantFeeItem{}, "idx_rental_tenant_fee_key") {
		t.Fatal("租户特殊费用缺少 (org_id, tenant_id, fee_key) 唯一索引")
	}
	roomID := env.seedRoom("TF01", 1000, 0)
	tenantID := env.seedTenant(roomID, "特殊费租户")

	item := createTenantFeeForTest(t, env, tenantID, map[string]interface{}{
		"fee_key": "parking", "name": "停车费", "amount": 12.34,
		"cycle": "quarterly", "enabled": false, "receipt_hidden": true,
		"start_period": "2026-10", "end_period": "2026-12", "sort": 5,
	})
	if item.TenantID != tenantID || item.LedgerID != env.personalLedger || item.FeeKey != "parking" {
		t.Fatalf("created tenant fee identity = %+v", item)
	}
	if item.Enabled || !item.ReceiptHidden || !almostEqual(item.Amount, 12.34) || item.Cycle != payCycleQuarterly {
		t.Fatalf("created tenant fee values = %+v", item)
	}

	w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list tenant fees: %d %s", w.Code, w.Body.String())
	}
	listed := field(t, decodeBody(t, w), "data", "items").([]interface{})
	if len(listed) != 1 {
		t.Fatalf("listed tenant fees = %d, want 1", len(listed))
	}

	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, item.ID), map[string]interface{}{
		"name": "停车位费", "amount": 20, "enabled": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update tenant fee: %d %s", w.Code, w.Body.String())
	}
	var updated TenantFeeItem
	if err := env.db.First(&updated, item.ID).Error; err != nil {
		t.Fatalf("reload updated tenant fee: %v", err)
	}
	if updated.Name != "停车位费" || !updated.Enabled || !almostEqual(updated.Amount, 20) {
		t.Fatalf("updated tenant fee = %+v", updated)
	}

	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantID), map[string]interface{}{
		"fee_key": "parking", "name": "重复停车费", "amount": 1,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("duplicate fee_key = %d, want 400: %s", w.Code, w.Body.String())
	}

	w = env.do(http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, item.ID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete tenant fee: %d %s", w.Code, w.Body.String())
	}
	for _, action := range []string{tenantFeeCreateAuditAction, tenantFeeUpdateAuditAction, tenantFeeDeleteAuditAction} {
		var count int64
		if err := env.db.Model(&database.AuditLog{}).Where("action = ? AND target_id = ?", action, item.ID).Count(&count).Error; err != nil {
			t.Fatalf("count audit %s: %v", action, err)
		}
		if count != 1 {
			t.Fatalf("audit %s count = %d, want 1", action, count)
		}
	}
}

func TestTenantFeeItemValidation(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF02", 800, 0)
	tenantID := env.seedTenant(roomID, "校验租户")
	badBodies := []map[string]interface{}{
		{"name": "押金", "amount": 300},
		{"name": "租房保证金", "amount": 300},
		{"name": "负数", "amount": -1},
		{"name": "超出上限", "amount": maxTenantFeeAmount + 0.01},
		{"name": "非法周期", "amount": 1, "cycle": "weekly"},
		{"name": "非法方向", "amount": 1, "direction": "minus"},
		{"name": "非法开始", "amount": 1, "start_period": "2026-13"},
		{"name": "非法结束", "amount": 1, "end_period": "2026-1"},
		{"name": "窗口倒置", "amount": 1, "start_period": "2026-12", "end_period": "2026-10"},
		{"name": "保留键", "amount": 1, "fee_key": feeKeyRent},
		{"name": "保留键带空白", "amount": 1, "fee_key": " rent "},
		{"name": "保留前缀", "amount": 1, "fee_key": "deposit:1"},
	}
	for _, body := range badBodies {
		w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantID), body)
		if w.Code != http.StatusBadRequest {
			t.Errorf("invalid body %+v = %d, want 400: %s", body, w.Code, w.Body.String())
		}
	}
	for _, amount := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), math.MaxFloat64, maxTenantFeeAmount + 1} {
		item := TenantFeeItem{}
		req := tenantFeeItemRequest{Name: tenantFeeStringPtr("非有限金额"), Amount: &amount}
		if err := applyTenantFeeItemRequest(&item, &req, true); err == nil {
			t.Errorf("amount %v 应被拒绝", amount)
		}
	}
	zero := createTenantFeeForTest(t, env, tenantID, map[string]interface{}{"name": "零金额", "amount": 0, "cycle": ""})
	if !almostEqual(zero.Amount, 0) || zero.Cycle != payCycleMonthly || zero.Direction != billExtraDirectionAdd {
		t.Fatalf("zero/default tenant fee = %+v", zero)
	}
	limit := createTenantFeeForTest(t, env, tenantID, map[string]interface{}{"name": "上限金额", "amount": maxTenantFeeAmount})
	if !almostEqual(limit.Amount, maxTenantFeeAmount) {
		t.Fatalf("amount at limit = %v, want %v", limit.Amount, maxTenantFeeAmount)
	}
}

func TestTenantFeeArithmeticRejectsOverflow(t *testing.T) {
	if _, err := feeChargeAmount(1e308, 12); err == nil {
		t.Fatal("周期乘法溢出必须返回 error")
	}
	if _, err := feeChargeAmount(1e307, 1); err == nil {
		t.Fatal("分值舍入溢出必须返回 error")
	}
	if _, err := addFeeAmount(math.MaxFloat64, math.MaxFloat64); err == nil {
		t.Fatal("费用累计溢出必须返回 error")
	}
}

func TestTenantFeeItemPermissionsAndLedgerIsolation(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "tf-owner")
	shared := createSharedLedger(t, env, owner.token, "特殊费权限台账")
	ledgerQ := "?ledger_id=" + itoa(shared)
	roomID := uint(field(t, decodeBody(t, doJSON(env.r, http.MethodPost, "/api/rental/rooms"+ledgerQ, owner.token,
		map[string]interface{}{"room_no": "TF03", "default_rent": 900})), "data", "id").(float64))
	tenantID := uint(field(t, decodeBody(t, doJSON(env.r, http.MethodPost, "/api/rental/tenants"+ledgerQ, owner.token,
		map[string]interface{}{"room_id": roomID, "name": "共享租户"})), "data", "id").(float64))
	createSharedFee := doJSON(env.r, http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantID)+ledgerQ, owner.token,
		map[string]interface{}{"name": "共享特殊费", "amount": 10})
	if createSharedFee.Code != http.StatusOK {
		t.Fatalf("create shared tenant fee: %d %s", createSharedFee.Code, createSharedFee.Body.String())
	}
	var item TenantFeeItem
	if err := json.Unmarshal(createSharedFee.Body.Bytes(), &struct {
		Data *TenantFeeItem `json:"data"`
	}{Data: &item}); err != nil {
		t.Fatalf("decode shared tenant fee: %v", err)
	}

	outsider := newPersonalLedger(t, env, "tf-outsider")
	if w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantID)+"?ledger_id="+itoa(shared), outsider.token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("outsider scoped read = %d, want 403", w.Code)
	}
	if w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantID), outsider.token, nil); w.Code != http.StatusNotFound {
		t.Fatalf("outsider unscoped read = %d, want 404", w.Code)
	}

	member := newPersonalLedger(t, env, "tf-member")
	addActiveMember(t, env, shared, member.userID, ModulePerms{ModuleTenants: PermView})
	path := fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantID) + ledgerQ
	if w := doJSON(env.r, http.MethodGet, path, member.token, nil); w.Code != http.StatusOK {
		t.Fatalf("viewer read = %d, want 200: %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodPost, path, member.token, map[string]interface{}{"name": "禁止写", "amount": 1}); w.Code != http.StatusForbidden {
		t.Fatalf("viewer create = %d, want 403", w.Code)
	}
	if w := doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, item.ID)+ledgerQ, member.token, map[string]interface{}{"amount": 2}); w.Code != http.StatusForbidden {
		t.Fatalf("viewer update = %d, want 403", w.Code)
	}
	if w := doJSON(env.r, http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, item.ID)+ledgerQ, member.token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer delete = %d, want 403", w.Code)
	}

	if w := doJSON(env.r, http.MethodPut, "/api/rental/ledgers/"+itoa(shared)+"/members/"+itoa(member.userID), owner.token,
		map[string]interface{}{"perms": ModulePerms{ModuleTenants: PermEdit}}); w.Code != http.StatusOK {
		t.Fatalf("grant edit: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodPost, path, member.token, map[string]interface{}{"name": "编辑者可写", "amount": 3}); w.Code != http.StatusOK {
		t.Fatalf("editor create = %d, want 200: %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodDelete, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, item.ID)+ledgerQ, member.token, nil); w.Code != http.StatusOK {
		t.Fatalf("editor delete = %d, want 200: %s", w.Code, w.Body.String())
	}

	tenant2 := uint(field(t, decodeBody(t, doJSON(env.r, http.MethodPost, "/api/rental/tenants"+ledgerQ, owner.token,
		map[string]interface{}{"room_id": roomID, "name": "同房第二租户"})), "data", "id").(float64))
	if w := doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenant2, item.ID)+ledgerQ, owner.token, map[string]interface{}{"amount": 5}); w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant item update = %d, want 404", w.Code)
	}
}

func TestTenantSpecialFeesAppendSameKeyOverrideWindowAndReceiptHidden(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF04", 1000, 0)
	tenantID := env.seedTenant(roomID, "优先级租户")
	w := env.do(http.MethodPost, "/api/rental/fee-items", map[string]interface{}{
		"name": "台账宽带费", "default_amount": 50, "cycle": "monthly",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create ledger fee: %d %s", w.Code, w.Body.String())
	}
	ledgerKey := field(t, decodeBody(t, w), "data", "key").(string)
	special := createTenantFeeForTest(t, env, tenantID, map[string]interface{}{
		"fee_key": "parking", "name": "租户停车费", "amount": 20, "cycle": "monthly",
		"receipt_hidden": true, "start_period": "2026-10", "end_period": "2026-12",
	})
	expect := map[string]float64{"2026-09": 50, "2026-10": 70, "2026-11": 70, "2026-12": 70, "2027-01": 50}
	for period, want := range expect {
		if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": period}); w.Code != http.StatusOK {
			t.Fatalf("generate %s: %d %s", period, w.Code, w.Body.String())
		}
		bill := env.fetchBill(period, "TF04")
		if got := num(bill["extra_amount"]); !almostEqual(got, want) {
			t.Errorf("%s extra = %v, want %v（不同 key 追加，窗口外只保留台账默认）", period, got, want)
		}
		if period == "2026-10" {
			w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", uint(bill["id"].(float64))), nil)
			detail := field(t, decodeBody(t, w), "data").(map[string]interface{})
			foundLedger, foundTenant := false, false
			for _, raw := range detail["items"].([]interface{}) {
				row := raw.(map[string]interface{})
				if row["key"] == ledgerKey {
					foundLedger = true
				}
				if row["key"] == special.FeeKey {
					foundTenant = true
					if row["receipt_hidden"] != true || !almostEqual(num(row["amount"]), 20) {
						t.Fatalf("special fee bill row = %+v", row)
					}
				}
			}
			if !foundLedger || !foundTenant {
				t.Fatalf("bill items missing ledger=%v tenant=%v", foundLedger, foundTenant)
			}
		}
	}

	// 同名 key：租户记录覆盖台账默认；停用后仍抑制台账默认。
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, special.ID), map[string]interface{}{
		"fee_key": ledgerKey, "name": "租户覆盖宽带", "amount": 80, "enabled": true,
		"start_period": "", "end_period": "",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("override same key: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2027-02"}); w.Code != http.StatusOK {
		t.Fatalf("generate override: %d %s", w.Code, w.Body.String())
	}
	if got := num(env.fetchBill("2027-02", "TF04")["extra_amount"]); !almostEqual(got, 80) {
		t.Fatalf("same-key extra = %v, want 80", got)
	}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, special.ID), map[string]interface{}{"enabled": false})
	if w.Code != http.StatusOK {
		t.Fatalf("disable override: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2027-03"}); w.Code != http.StatusOK {
		t.Fatalf("generate disabled: %d %s", w.Code, w.Body.String())
	}
	if got := num(env.fetchBill("2027-03", "TF04")["extra_amount"]); !almostEqual(got, 0) {
		t.Fatalf("disabled same-key extra = %v, want 0（台账默认也被抑制）", got)
	}
}

func TestTenantSpecialFeesExplicitExtraItemsWin(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF05", 600, 0)
	tenantID := env.seedTenant(roomID, "显式费用租户")
	createTenantFeeForTest(t, env, tenantID, map[string]interface{}{"name": "租户固定费", "amount": 25})
	if w := env.do(http.MethodPost, "/api/rental/fee-items", map[string]interface{}{"name": "台账固定费", "default_amount": 40}); w.Code != http.StatusOK {
		t.Fatalf("create ledger fee: %d %s", w.Code, w.Body.String())
	}
	for i, period := range []string{"2026-10", "2026-11"} {
		extra := []map[string]interface{}{}
		want := 0.0
		if i == 0 {
			extra = append(extra, map[string]interface{}{"key": "manual", "name": "手动费", "amount": 99})
			want = 99
		}
		w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
			"room_id": roomID, "period": period, "extra_items": extra,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("create %s: %d %s", period, w.Code, w.Body.String())
		}
		bill := env.fetchBill(period, "TF05")
		if got := num(bill["extra_amount"]); !almostEqual(got, want) {
			t.Fatalf("%s extra = %v, want %v（显式 extra_items 最高优先）", period, got, want)
		}
	}
}

func TestTenantSpecialFeesSnapshotSurvivesLaterEdits(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF06", 700, 0)
	tenantID := env.seedTenant(roomID, "快照租户")
	special := createTenantFeeForTest(t, env, tenantID, map[string]interface{}{"name": "原始特殊费", "amount": 30, "receipt_hidden": true})
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-10"}); w.Code != http.StatusOK {
		t.Fatalf("generate: %d %s", w.Code, w.Body.String())
	}
	bill := env.fetchBill("2026-10", "TF06")
	billID := uint(bill["id"].(float64))
	w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, special.ID), map[string]interface{}{
		"name": "修改后特殊费", "amount": 99, "receipt_hidden": false,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update special fee: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/bills/%d", billID), map[string]interface{}{
		"room_id": roomID, "period": "2026-10", "remark": "只改备注",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("edit old bill: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", billID), nil)
	detail := field(t, decodeBody(t, w), "data").(map[string]interface{})
	found := false
	for _, raw := range detail["items"].([]interface{}) {
		row := raw.(map[string]interface{})
		if row["key"] == special.FeeKey {
			found = true
			if row["name"] != "原始特殊费" || !almostEqual(num(row["amount"]), 30) {
				t.Fatalf("historical snapshot rewritten: %+v", row)
			}
			if row["receipt_hidden"] != true {
				t.Fatalf("historical receipt snapshot rewritten: %+v", row)
			}
		}
	}
	if !found {
		t.Fatal("historical bill item missing")
	}
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-11"}); w.Code != http.StatusOK {
		t.Fatalf("generate next: %d %s", w.Code, w.Body.String())
	}
	next := env.fetchBill("2026-11", "TF06")
	if !almostEqual(num(next["extra_amount"]), 99) {
		t.Fatalf("new bill extra = %v, want 99", num(next["extra_amount"]))
	}
	w = env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", uint(next["id"].(float64))), nil)
	nextDetail := field(t, decodeBody(t, w), "data").(map[string]interface{})
	for _, raw := range nextDetail["items"].([]interface{}) {
		row := raw.(map[string]interface{})
		if row["key"] == special.FeeKey && row["receipt_hidden"] != false {
			t.Fatalf("new bill must use updated receipt snapshot: %+v", row)
		}
	}
}

func TestTenantSpecialFeesCycleAnchor(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF07", 500, 0)
	tenantID := env.seedTenant(roomID, "周期租户")
	createTenantFeeForTest(t, env, tenantID, map[string]interface{}{
		"name": "季付特殊费", "amount": 10, "cycle": "quarterly",
	})
	expect := []struct {
		period string
		want   float64
	}{
		{"2026-10", 30},
		{"2026-11", 0},
		{"2026-12", 0},
		{"2027-01", 30},
	}
	for _, step := range expect {
		if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": step.period}); w.Code != http.StatusOK {
			t.Fatalf("generate %s: %d %s", step.period, w.Code, w.Body.String())
		}
		if got := num(env.fetchBill(step.period, "TF07")["extra_amount"]); !almostEqual(got, step.want) {
			t.Errorf("%s extra = %v, want %v", step.period, got, step.want)
		}
	}
}

func TestTenantFeeKeyConflictRejectedInCRUDTransaction(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF08", 900, 0)
	tenantA := env.seedTenant(roomID, "冲突租户甲")
	tenantB := env.seedTenant(roomID, "冲突租户乙")
	first := createTenantFeeForTest(t, env, tenantA, map[string]interface{}{
		"fee_key": "parking", "name": "甲停车费", "amount": 10,
	})

	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantB), map[string]interface{}{
		"fee_key": "parking", "name": "乙停车费", "amount": 20,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("same-room duplicate create = %d, want 400: %s", w.Code, w.Body.String())
	}
	var count int64
	if err := env.db.Model(&TenantFeeItem{}).Where("tenant_id = ? AND fee_key = ?", tenantB, "parking").Count(&count).Error; err != nil {
		t.Fatalf("count rejected fee: %v", err)
	}
	if count != 0 {
		t.Fatalf("rejected fee persisted, count = %d", count)
	}

	other := createTenantFeeForTest(t, env, tenantB, map[string]interface{}{
		"fee_key": "broadband", "name": "乙宽带费", "amount": 30,
	})
	w = env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantB, other.ID), map[string]interface{}{
		"fee_key": "parking", "name": "乙停车费", "amount": 20,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("same-room duplicate update = %d, want 400: %s", w.Code, w.Body.String())
	}
	var reloaded TenantFeeItem
	if err := env.db.First(&reloaded, other.ID).Error; err != nil {
		t.Fatalf("reload rejected update: %v", err)
	}
	if reloaded.FeeKey != "broadband" || !almostEqual(reloaded.Amount, 30) {
		t.Fatalf("rejected update changed row: %+v", reloaded)
	}
	if first.TenantID != tenantA {
		t.Fatalf("first fee tenant changed: %+v", first)
	}
}

func TestTenantFeeKeyConflictAllowsNonOverlappingTenancy(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF09", 900, 0)
	oldTenant := env.seedTenant(roomID, "旧租户")
	newTenant := env.seedTenant(roomID, "新租户")
	if err := env.db.Model(&Tenant{}).Where("id = ?", oldTenant).Updates(map[string]interface{}{
		"active": false, "move_in_date": "2026-01-01", "move_out_date": "2026-09-30",
	}).Error; err != nil {
		t.Fatalf("mark old tenant moved out: %v", err)
	}
	if err := env.db.Model(&Tenant{}).Where("id = ?", newTenant).Updates(map[string]interface{}{
		"active": true, "move_in_date": "2026-10-01", "move_out_date": "",
	}).Error; err != nil {
		t.Fatalf("set new tenant dates: %v", err)
	}
	createTenantFeeForTest(t, env, oldTenant, map[string]interface{}{
		"fee_key": "parking", "name": "旧停车费", "amount": 10,
	})
	createTenantFeeForTest(t, env, newTenant, map[string]interface{}{
		"fee_key": "parking", "name": "新停车费", "amount": 20,
	})
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatalf("reload room: %v", err)
	}
	items, extra, _, err := tenantSpecialBillItems(env.db, &room, "2026-10")
	if err != nil {
		t.Fatalf("non-overlapping tenancy must not conflict: %v", err)
	}
	if len(items) != 1 || items[0].Name != "新停车费" || !almostEqual(extra, 20) {
		t.Fatalf("target-period tenant fees = %+v / %v, want only new tenant", items, extra)
	}
}

func TestTenantSpecialFeesGenerationRejectsSameKeyConflict(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF10", 900, 0)
	tenantA := env.seedTenant(roomID, "冲突甲")
	tenantB := env.seedTenant(roomID, "冲突乙")
	for _, tenantID := range []uint{tenantA, tenantB} {
		if err := env.db.Create(&TenantFeeItem{
			UserID: env.adminID, LedgerID: env.personalLedger, TenantID: tenantID,
			FeeKey: "parking", Name: "直接入库冲突费", Amount: 10, Cycle: payCycleMonthly, Enabled: true,
		}).Error; err != nil {
			t.Fatalf("seed conflicting fee: %v", err)
		}
	}
	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-10"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("generate conflicting fees = %d, want 400: %s", w.Code, w.Body.String())
	}
	var count int64
	if err := env.db.Model(&Bill{}).Where("room_id = ? AND period = ?", roomID, "2026-10").Count(&count).Error; err != nil {
		t.Fatalf("count bills after conflict: %v", err)
	}
	if count != 0 {
		t.Fatalf("conflicting bill persisted, count = %d", count)
	}
}

func TestTenantSpecialFeesQueryFailuresReturnError(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF11", 900, 0)
	tenantID := env.seedTenant(roomID, "查询失败租户")
	createTenantFeeForTest(t, env, tenantID, map[string]interface{}{"name": "特殊费", "amount": 10})
	var room Room
	if err := env.db.First(&room, roomID).Error; err != nil {
		t.Fatalf("reload room: %v", err)
	}
	if err := env.db.Migrator().DropTable(&TenantFeeItem{}); err != nil {
		t.Fatalf("drop tenant fee table: %v", err)
	}
	if _, _, _, err := tenantSpecialBillItems(env.db, &room, "2026-10"); err == nil {
		t.Fatal("tenant fee query failure must return error")
	}
}

func TestTenantSpecialDepositItemChargedOnlyOnce(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF-DEP", 300, 0)
	env.setRoomFees(roomID, "TF-DEP", 300, 10, 0, 0)
	tenantID := env.seedTenant(roomID, "旧押金租户")
	if err := env.db.Create(&TenantFeeItem{
		UserID: env.adminID, LedgerID: env.personalLedger, TenantID: tenantID,
		FeeKey: "tenant_legacy_deposit", Name: "押金", Amount: 300,
		Cycle: payCycleMonthly, Enabled: true,
	}).Error; err != nil {
		t.Fatalf("seed legacy tenant deposit: %v", err)
	}
	for _, period := range []string{"2026-10", "2026-11"} {
		w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": period})
		if w.Code != http.StatusOK {
			t.Fatalf("generate %s: %d %s", period, w.Code, w.Body.String())
		}
	}
	first := env.fetchBill("2026-10", "TF-DEP")
	second := env.fetchBill("2026-11", "TF-DEP")
	if num(first["extra_amount"]) != 300 || num(first["total_amount"]) != 610 {
		t.Fatalf("first extra/total = %v/%v, want 300/610", first["extra_amount"], first["total_amount"])
	}
	if num(second["extra_amount"]) != 0 || num(second["total_amount"]) != 310 {
		t.Fatalf("second extra/total = %v/%v, want 0/310", second["extra_amount"], second["total_amount"])
	}
}

func TestTenantSpecialFeesSubtractDirection(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF-SUB", 1000, 0)
	tenantID := env.seedTenant(roomID, "减项租户")
	discount := createTenantFeeForTest(t, env, tenantID, map[string]interface{}{
		"fee_key": "longstay-discount", "name": "长租优惠", "amount": 30, "direction": "subtract",
	})
	if discount.Direction != billExtraDirectionSubtract {
		t.Fatalf("created direction = %q, want subtract", discount.Direction)
	}
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-10"}); w.Code != http.StatusOK {
		t.Fatalf("generate with subtract fee: %d %s", w.Code, w.Body.String())
	}
	bill := env.fetchBill("2026-10", "TF-SUB")
	if !almostEqual(num(bill["extra_amount"]), -30) || !almostEqual(num(bill["total_amount"]), 970) {
		t.Fatalf("subtract extra/total = %v/%v, want -30/970", bill["extra_amount"], bill["total_amount"])
	}
	if !almostEqual(num(bill["payable"]), 970) {
		t.Fatalf("subtract payable = %v, want 970", bill["payable"])
	}
	detail := field(t, decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", uint(num(bill["id"]))), nil)), "data").(map[string]interface{})
	found := false
	for _, raw := range detail["items"].([]interface{}) {
		row := raw.(map[string]interface{})
		if row["key"] == "longstay-discount" {
			found = true
			if !almostEqual(num(row["amount"]), -30) || !contains(fmt.Sprint(row["detail"]), "减项抵扣") {
				t.Fatalf("subtract item = %+v, want amount -30 and 减项抵扣 detail", row)
			}
		}
	}
	if !found {
		t.Fatal("subtract tenant fee item missing from bill detail")
	}
	// 编辑方向后下一张新账单按加项计；改的是后续新账单，不改已开出的 2026-10。
	if w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, discount.ID), map[string]interface{}{"direction": "add"}); w.Code != http.StatusOK {
		t.Fatalf("change tenant fee direction: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-11"}); w.Code != http.StatusOK {
		t.Fatalf("generate after direction change: %d %s", w.Code, w.Body.String())
	}
	next := env.fetchBill("2026-11", "TF-SUB")
	if !almostEqual(num(next["extra_amount"]), 30) || !almostEqual(num(next["total_amount"]), 1030) {
		t.Fatalf("add-direction extra/total = %v/%v, want 30/1030", next["extra_amount"], next["total_amount"])
	}
	if got := num(env.fetchBill("2026-10", "TF-SUB")["total_amount"]); !almostEqual(got, 970) {
		t.Fatalf("old bill total changed to %v, want 970 snapshot", got)
	}
	if w := env.do(http.MethodPut, fmt.Sprintf("/api/rental/tenants/%d/fee-items/%d", tenantID, discount.ID), map[string]interface{}{"direction": "minus"}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid direction = %d, want 400: %s", w.Code, w.Body.String())
	}
}

func TestTenantSpecialFeeSubtractCannotMakeNegativeTotal(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("TF-NEG", 100, 0)
	tenantID := env.seedTenant(roomID, "负合计租户")
	createTenantFeeForTest(t, env, tenantID, map[string]interface{}{
		"fee_key": "over-discount", "name": "过大优惠", "amount": 200, "direction": "subtract",
	})
	w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-10"})
	if w.Code == http.StatusOK {
		t.Fatalf("generate with oversized subtract returned 200: %s", w.Body.String())
	}
	var count int64
	if err := env.db.Model(&Bill{}).Where("room_id = ? AND period = ?", roomID, "2026-10").Count(&count).Error; err != nil {
		t.Fatalf("count bills: %v", err)
	}
	if count != 0 {
		t.Fatalf("negative-total bill persisted: %d", count)
	}
}
