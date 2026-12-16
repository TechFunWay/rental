// room_archive_test.go — 房源归档（2026-12-15 粉丝群反馈）
// 有历史账单的房源不能硬删（资金记录必须保留），但解除合作后也不该一直堆在
// 列表里。归档后默认列表/下拉隐藏，账单、收款、抄表数据照旧，可恢复。
package rental

import (
	"fmt"
	"net/http"
	"testing"
)

func TestRoomArchiveHidesFromListsAndPreservesHistory(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AR01", 1000, 100)
	tenantID := env.seedTenant(roomID, "张三")
	bill := createBillFor(t, env, roomID, "2026-12")
	billID := uint(num(bill["id"]))

	// 有在租租户时不能归档：先退租。
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/rooms/%d/archive", roomID), nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("archive with active tenant = %d %s, want 400", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/checkout", tenantID), map[string]interface{}{}); w.Code != http.StatusOK {
		t.Fatalf("checkout: %d %s", w.Code, w.Body.String())
	}

	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/rooms/%d/archive", roomID), nil); w.Code != http.StatusOK {
		t.Fatalf("archive = %d %s, want 200", w.Code, w.Body.String())
	}

	// 默认列表不再出现；只有 status=archived 才能看到，且带归档标记。
	w = env.do(http.MethodGet, "/api/rental/rooms?page=1&pageSize=100", nil)
	for _, raw := range env.items(decodeBody(t, w)) {
		if uint(num(raw.(map[string]interface{})["id"])) == roomID {
			t.Fatalf("archived room still in default room list")
		}
	}
	w = env.do(http.MethodGet, "/api/rental/rooms?status=archived&page=1&pageSize=100", nil)
	if got := len(env.items(decodeBody(t, w))); got != 1 {
		t.Fatalf("archived room list = %d, want 1", got)
	}
	first := env.items(decodeBody(t, w))[0].(map[string]interface{})
	if archived, _ := first["archived"].(bool); !archived {
		t.Fatalf("archived flag missing: %v", first["archived"])
	}

	// 历史账单还在、详情照常能查——归档没有动资金数据。
	var bills int64
	env.db.Model(&Bill{}).Where("room_id = ?", roomID).Count(&bills)
	if bills == 0 {
		t.Fatal("archiving must not delete bills")
	}
	if w := env.do(http.MethodGet, "/api/rental/bills/"+itoa(billID), nil); w.Code != http.StatusOK {
		t.Fatalf("bill detail after archive = %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodGet, "/api/rental/bills/receipts?ids="+itoa(billID), nil); w.Code != http.StatusOK {
		t.Fatalf("receipt after archive = %d %s", w.Code, w.Body.String())
	}

	// 重复归档是幂等的；恢复后回到默认列表。
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/rooms/%d/archive", roomID), nil); w.Code != http.StatusOK {
		t.Fatalf("archive idempotent = %d %s, want 200", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/rooms/%d/restore", roomID), nil); w.Code != http.StatusOK {
		t.Fatalf("restore = %d %s, want 200", w.Code, w.Body.String())
	}
	w = env.do(http.MethodGet, "/api/rental/rooms?page=1&pageSize=100", nil)
	found := false
	for _, raw := range env.items(decodeBody(t, w)) {
		if uint(num(raw.(map[string]interface{})["id"])) == roomID {
			found = true
		}
	}
	if !found {
		t.Fatal("restored room missing from default list")
	}
}

func TestArchivedRoomNotInStats(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AR02", 1000, 0)
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/rooms/%d/archive", roomID), nil); w.Code != http.StatusOK {
		t.Fatalf("archive = %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodGet, "/api/rental/stats", nil); w.Code != http.StatusOK {
		t.Fatalf("stats overview = %d %s", w.Code, w.Body.String())
	} else {
		var total float64
		if v, ok := field(t, decodeBody(t, w), "data", "rooms_total").(float64); ok {
			total = v
		}
		if total != 0 {
			t.Fatalf("rooms_total after archive = %v, want 0", total)
		}
	}
}
