package rental

import (
	"fmt"
	"net/http"
	"testing"
)

func TestBuildListOrderWhitelistAndDirection(t *testing.T) {
	allowed := map[string]string{"name": "name", "deposit": "deposit"}
	cases := []struct {
		name  string
		sort  string
		order string
		want  string
	}{
		{name: "default", want: "active DESC, id DESC"},
		{name: "invalid field", sort: "name; DROP TABLE tenants", order: "desc", want: "active DESC, id DESC"},
		{name: "ascending", sort: "name", order: "asc", want: "name ASC, id DESC"},
		{name: "descending", sort: "deposit", order: "desc", want: "deposit DESC, id DESC"},
		{name: "invalid direction", sort: "name", order: "sideways", want: "name ASC, id DESC"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildListOrder(allowed, "active DESC, id DESC", "id DESC", tc.sort, tc.order)
			if got != tc.want {
				t.Fatalf("buildListOrder(%q, %q) = %q, want %q", tc.sort, tc.order, got, tc.want)
			}
		})
	}
}

func TestRoomListSortByRent(t *testing.T) {
	env := setupEnv(t)
	for i, rent := range []int{1000, 3000, 2000} {
		if w := env.do(http.MethodPost, "/api/rental/rooms", map[string]interface{}{
			"room_no": fmt.Sprintf("S%02d", i+1), "default_rent": rent,
		}); w.Code != http.StatusOK {
			t.Fatalf("seed room: %d %s", w.Code, w.Body.String())
		}
	}

	assertRoomOrder := func(query string, want []string) {
		t.Helper()
		w := doJSON(env.r, http.MethodGet, "/api/rental/rooms?"+query, env.token, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("list rooms: %d %s", w.Code, w.Body.String())
		}
		items := itemsOf(t, w)
		got := make([]string, 0, len(items))
		for _, item := range items {
			got = append(got, item.(map[string]interface{})["room_no"].(string))
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("room order = %v, want %v", got, want)
		}
	}

	assertRoomOrder("sort=default_rent&order=desc", []string{"S02", "S03", "S01"})
	assertRoomOrder("sort=default_rent&order=asc", []string{"S01", "S03", "S02"})
	assertRoomOrder("sort=not_a_field&order=desc", []string{"S01", "S02", "S03"})
}

func TestTenantListSortByRoomNoBeforePagination(t *testing.T) {
	env := setupEnv(t)
	roomIDs := make([]uint, 0, 3)
	for _, roomNo := range []string{"303", "101", "202"} {
		roomIDs = append(roomIDs, env.seedRoom(roomNo, 1000, 0))
	}
	for i, roomID := range roomIDs {
		env.seedTenant(roomID, fmt.Sprintf("租户%d", i+1))
	}

	w := doJSON(env.r, http.MethodGet, "/api/rental/tenants?sort=room_no&order=asc&page=1&pageSize=1", env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list tenants: %d %s", w.Code, w.Body.String())
	}
	items := itemsOf(t, w)
	if len(items) != 1 {
		t.Fatalf("page size 1 returned %d rows", len(items))
	}
	got := items[0].(map[string]interface{})["room_no"]
	if got != "101" {
		t.Fatalf("first tenant room_no = %v, want 101 (SQL sort must happen before pagination)", got)
	}
}

func TestBillListSortUsesPayableFallback(t *testing.T) {
	env := setupEnv(t)
	for i, roomNo := range []string{"B01", "B02", "B03"} {
		roomID := env.seedRoom(roomNo, 1000, 0)
		var room Room
		if err := env.db.First(&room, roomID).Error; err != nil {
			t.Fatalf("load room: %v", err)
		}
		total := []float64{100, 999, 200}[i]
		payable := []float64{0, 300, 0}[i]
		paid := []float64{80, 250, 250}[i]
		if err := env.db.Create(&Bill{
			RoomID: roomID, LedgerID: room.LedgerID, RoomNo: roomNo, TenantName: roomNo, Period: "2026-09",
			TotalAmount: total, Payable: payable, PaidAmount: paid, Status: "unpaid",
		}).Error; err != nil {
			t.Fatalf("seed bill: %v", err)
		}
	}

	w := doJSON(env.r, http.MethodGet, "/api/rental/bills?sort=payable&order=desc", env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list bills: %d %s", w.Code, w.Body.String())
	}
	items := itemsOf(t, w)
	got := make([]string, 0, len(items))
	for _, item := range items {
		got = append(got, item.(map[string]interface{})["room_no"].(string))
	}
	want := []string{"B02", "B03", "B01"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("bill order = %v, want %v (payable=0 must fall back to total_amount)", got, want)
	}

	w = doJSON(env.r, http.MethodGet, "/api/rental/bills?sort=arrears&order=desc", env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list bills by arrears: %d %s", w.Code, w.Body.String())
	}
	items = itemsOf(t, w)
	got = got[:0]
	for _, item := range items {
		got = append(got, item.(map[string]interface{})["room_no"].(string))
	}
	want = []string{"B02", "B01", "B03"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("bill arrears order = %v, want %v (fallback and zero clamp)", got, want)
	}
}
