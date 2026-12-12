// bill_due_first_test.go — 账单列表「按租约到期优先（催缴视图）」（2026-12-11 issue #16）。
package rental

import (
	"net/http"
	"testing"
)

func setBillDueFirst(t *testing.T, env *testEnv, value string) {
	t.Helper()
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("补种业务配置: %v", err)
	}
	if err := env.db.Model(&BusinessConfig{}).
		Where("`key` = ?", billDueFirstBusinessConfigKey).
		Update("value", value).Error; err != nil {
		t.Fatalf("设置账单到期优先: %v", err)
	}
}

func firstBillRoomNos(t *testing.T, env *testEnv, n int) []string {
	t.Helper()
	w := env.do(http.MethodGet, "/api/rental/bills?page=1&pageSize="+itoa(uint(n)), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("账单列表: %d %s", w.Code, w.Body.String())
	}
	items := field(t, decodeBody(t, w), "data", "items").([]interface{})
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.(map[string]interface{})["room_no"].(string))
	}
	return out
}

// TestBillDueFirstOrdering 开启后按租约到期日从近到远，未填到期日的排最后。
func TestBillDueFirstOrdering(t *testing.T) {
	env := setupEnv(t)
	late := seedBillRequestRoom(t, env, "BF01", 1000, 0, 0)
	early := seedBillRequestRoom(t, env, "BF02", 1000, 0, 0)
	none := seedBillRequestRoom(t, env, "BF03", 1000, 0, 0)
	env.db.Model(&Tenant{}).Where("room_id = ?", late.ID).Update("lease_end_date", "2027-12-31")
	env.db.Model(&Tenant{}).Where("room_id = ?", early.ID).Update("lease_end_date", "2026-12-31")
	_ = none

	for _, r := range []*Room{late, early, none} {
		if w := env.do(http.MethodPost, "/api/rental/bills/generate", map[string]interface{}{"period": "2026-12", "room_id": r.ID}); w.Code != http.StatusOK && w.Code != http.StatusNotFound {
			// 单房生成接口可能不接受 room_id，忽略，后面直接按列表断言
		}
		if _, _, err := generateBillForRoom(env.db, r, "2026-12", env.adminID); err != nil {
			t.Fatalf("建账 %s: %v", r.RoomNo, err)
		}
	}

	// 关闭：默认账期倒序，房号升序
	setBillDueFirst(t, env, "false")
	off := firstBillRoomNos(t, env, 3)
	if len(off) != 3 {
		t.Fatalf("账单数 = %d, want 3: %v", len(off), off)
	}

	// 开启：BF02(2026-12-31) → BF01(2027-12-31) → BF03(无到期日)
	setBillDueFirst(t, env, "true")
	on := firstBillRoomNos(t, env, 3)
	want := []string{"BF02", "BF01", "BF03"}
	for i := range want {
		if i >= len(on) || on[i] != want[i] {
			t.Fatalf("到期优先顺序 = %v, want %v", on, want)
		}
	}

	// 列表要带出到期时间，供催缴视图显示
	w := env.do(http.MethodGet, "/api/rental/bills?page=1&pageSize=1", nil)
	items := field(t, decodeBody(t, w), "data", "items").([]interface{})
	if len(items) != 1 {
		t.Fatalf("明细条数 = %d", len(items))
	}
	if got, _ := items[0].(map[string]interface{})["lease_end_date"].(string); got != "2026-12-31" {
		t.Errorf("lease_end_date = %q, want 2026-12-31", got)
	}
}
