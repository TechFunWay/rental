// deposit_items_test.go — 押金细分（GitHub issue #9，2026-12-03 粉丝需求）。
//
// 用户原话：「押金 还有细分 钥匙押金 租房押金」。
//
// 口径：Tenant.DepositItems 逐笔登记，Deposit 恒为明细合计；没填明细时
// 只用 Deposit 合计（存量行为不变）。账单押金仍是一笔总金额，但明细行按
// 逐笔拆开展示（fee_key 用 deposit:1、deposit:2，因为 (bill_id, fee_key) 唯一）。
package rental

import (
	"net/http"
	"testing"
)

// TestDepositItemsSumIntoDeposit 填了明细就以明细求和为准，覆盖手填合计。
func TestDepositItemsSumIntoDeposit(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("DEP01", 1000, 100)

	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "押金租户",
		// 手填合计故意写错（9999），明细才是真实来源。
		"deposit": 9999,
		"deposit_items": []map[string]interface{}{
			{"name": "租房押金", "amount": 3000},
			{"name": "钥匙押金", "amount": 200},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("建租户: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if got := num(data["deposit"]); got != 3200 {
		t.Errorf("押金合计应为明细之和 3200，实得 %v", got)
	}
	items, _ := data["deposit_items"].([]interface{})
	if len(items) != 2 {
		t.Fatalf("应有 2 笔押金明细，实得 %d", len(items))
	}
}

// TestDepositItemsEmptyKeepsFlat 不填明细时只用合计（存量行为不变）。
func TestDepositItemsEmptyKeepsFlat(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("DEP02", 1000, 100)

	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "老式租户", "deposit": 2500,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("建租户: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if got := num(data["deposit"]); got != 2500 {
		t.Errorf("无明细时押金应为 2500，实得 %v", got)
	}
}

// TestDepositItemsBillBreakdown 首张账单按明细逐笔出行，且合计等于押金。
func TestDepositItemsBillBreakdown(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("DEP03", 1000, 100)

	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "分笔押金",
		"deposit_items": []map[string]interface{}{
			{"name": "租房押金", "amount": 3000},
			{"name": "钥匙押金", "amount": 200},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("建租户: %d %s", w.Code, w.Body.String())
	}

	bill := createBillFor(t, env, roomID, "2026-10")
	if got := num(bill["deposit_fee"]); got != 3200 {
		t.Fatalf("账单押金应为 3200，实得 %v", got)
	}

	// 明细里应有两行押金（deposit:1 / deposit:2），合计 3200。
	billID := uint(num(bill["id"]))
	w = doJSON(env.r, http.MethodGet, "/api/rental/bills/"+itoa(billID), env.token, nil)
	items, _ := field(t, decodeBody(t, w), "data", "items").([]interface{})
	var sum float64
	var keys []string
	for _, raw := range items {
		it := raw.(map[string]interface{})
		k, _ := it["key"].(string)
		if k == feeKeyDeposit || (len(k) > 8 && k[:8] == "deposit:") {
			sum += num(it["amount"])
			keys = append(keys, k)
		}
	}
	if len(keys) != 2 {
		t.Errorf("应有 2 行押金明细，实得 %d 行：%v", len(keys), keys)
	}
	if sum != 3200 {
		t.Errorf("押金明细合计应为 3200，实得 %v", sum)
	}
}

// TestDepositItemsSnapshotStable 开票后改租户押金明细，不影响历史账单拆行。
func TestDepositItemsSnapshotStable(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("DEP05", 1000, 100)
	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "快照押金",
		"deposit_items": []map[string]interface{}{
			{"name": "租房押金", "amount": 3000},
			{"name": "钥匙押金", "amount": 200},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("建租户: %d %s", w.Code, w.Body.String())
	}
	bill := createBillFor(t, env, roomID, "2026-12")
	billID := uint(num(bill["id"]))
	// 模拟房东事后改了租户明细与合计。
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", roomID).
		Updates(map[string]interface{}{"deposit": 1, "deposit_items": "[{\"name\":\"改过的押金\",\"amount\":1}]"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Bill{}).Where("id = ?", billID).
		Updates(map[string]interface{}{"deposit_fee": 3200, "deposit_items": "[{\"name\":\"租房押金\",\"amount\":3000},{\"name\":\"钥匙押金\",\"amount\":200}]"}).Error; err != nil {
		t.Fatal(err)
	}
	var snap Bill
	if err := env.db.First(&snap, billID).Error; err != nil {
		t.Fatal(err)
	}
	if err := syncBillItemsOnUpdate(env.db, &snap); err != nil {
		t.Fatal(err)
	}
	w = doJSON(env.r, http.MethodGet, "/api/rental/bills/"+itoa(billID), env.token, nil)
	items, _ := field(t, decodeBody(t, w), "data", "items").([]interface{})
	var names []string
	var sum float64
	for _, raw := range items {
		it := raw.(map[string]interface{})
		key, _ := it["key"].(string)
		if key == "deposit:1" || key == "deposit:2" {
			names = append(names, it["name"].(string))
			sum += num(it["amount"])
		}
	}
	if len(names) != 2 || names[0] != "租房押金" || names[1] != "钥匙押金" || sum != 3200 {
		t.Errorf("历史账单押金拆行应保持快照，实得 names=%v sum=%v", names, sum)
	}
}

// TestDepositItemsNegativeAndEmptyDropped 负数金额与空名行被丢弃。
func TestDepositItemsNegativeAndEmptyDropped(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("DEP04", 1000, 100)

	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "脏数据",
		"deposit_items": []map[string]interface{}{
			{"name": "租房押金", "amount": 1000},
			{"name": "乱填的负数", "amount": -500},
			{"name": "", "amount": 0},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("建租户: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	items, _ := data["deposit_items"].([]interface{})
	// 负数归零后 name 非空仍保留（金额 0），空名+0 的被丢弃。
	var positive int
	for _, raw := range items {
		if num(raw.(map[string]interface{})["amount"]) > 0 {
			positive++
		}
	}
	if positive != 1 {
		t.Errorf("应只有 1 笔正数押金，实得 %d", positive)
	}
	if got := num(data["deposit"]); got != 1000 {
		t.Errorf("押金合计应只算正数 1000，实得 %v", got)
	}
}
