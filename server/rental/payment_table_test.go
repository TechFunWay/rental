package rental

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type paymentFixture struct {
	Community  string
	RoomNo     string
	TenantName string
	Period     string
	PaidAt     time.Time
	Amount     float64
	Note       string
	Items      []PaymentItem
}

type seededPayment struct {
	id     uint
	roomID uint
}

// seedPaymentFixture 直接落库固定快照，避免计费规则干扰排序与导出筛选断言。
func seedPaymentFixture(t *testing.T, env *testEnv, ledgerID uint, fixture paymentFixture) seededPayment {
	t.Helper()
	room := Room{UserID: env.adminID, LedgerID: ledgerID, Community: fixture.Community, RoomNo: fixture.RoomNo}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed payment room: %v", err)
	}
	bill := Bill{
		UserID: env.adminID, LedgerID: ledgerID, RoomID: room.ID,
		RoomNo: fixture.RoomNo, TenantName: fixture.TenantName, Period: fixture.Period, TotalAmount: fixture.Amount,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatalf("seed payment bill: %v", err)
	}
	items := fixture.Items
	if items == nil {
		items = []PaymentItem{}
	}
	payment := Payment{
		UserID: env.adminID, LedgerID: ledgerID, BillID: bill.ID,
		PaidAt: fixture.PaidAt, Amount: fixture.Amount, Items: paymentItemsJSON(items), Note: fixture.Note,
	}
	if err := env.db.Create(&payment).Error; err != nil {
		t.Fatalf("seed payment: %v", err)
	}
	return seededPayment{id: payment.ID, roomID: room.ID}
}

func listPaymentIDs(t *testing.T, env *testEnv, query string) []uint {
	t.Helper()
	path := "/api/rental/payments"
	if query != "" {
		path += "?" + query
	}
	w := doJSON(env.r, http.MethodGet, path, env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list payments %s: %d %s", query, w.Code, w.Body.String())
	}
	items := itemsOf(t, w)
	ids := make([]uint, 0, len(items))
	for _, item := range items {
		ids = append(ids, uint(item.(map[string]interface{})["id"].(float64)))
	}
	return ids
}

func samePaymentIDs(got, want []uint) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func reversedPaymentIDs(ids []uint) []uint {
	out := make([]uint, len(ids))
	for i := range ids {
		out[i] = ids[len(ids)-1-i]
	}
	return out
}

func TestPaymentListSortWhitelistBeforePagination(t *testing.T) {
	env := setupEnv(t)
	fixtures := []paymentFixture{
		{RoomNo: "103", TenantName: "Alice", Period: "2026-03", PaidAt: time.Date(2026, 1, 2, 9, 0, 0, 0, time.Local), Amount: 30},
		{RoomNo: "101", TenantName: "Bob", Period: "2026-01", PaidAt: time.Date(2026, 3, 1, 9, 0, 0, 0, time.Local), Amount: 10},
		{RoomNo: "102", TenantName: "Carol", Period: "2026-02", PaidAt: time.Date(2026, 2, 1, 9, 0, 0, 0, time.Local), Amount: 20},
	}
	seeded := make([]seededPayment, 0, len(fixtures))
	for _, fixture := range fixtures {
		seeded = append(seeded, seedPaymentFixture(t, env, env.personalLedger, fixture))
	}

	cases := []struct {
		field string
		want  []uint
	}{
		{"paid_at", []uint{seeded[0].id, seeded[2].id, seeded[1].id}},
		{"room_no", []uint{seeded[1].id, seeded[2].id, seeded[0].id}},
		{"tenant_name", []uint{seeded[0].id, seeded[1].id, seeded[2].id}},
		{"period", []uint{seeded[1].id, seeded[2].id, seeded[0].id}},
		{"amount", []uint{seeded[1].id, seeded[2].id, seeded[0].id}},
	}
	for _, tc := range cases {
		t.Run(tc.field, func(t *testing.T) {
			got := listPaymentIDs(t, env, "sort="+tc.field+"&order=asc&pageSize=100")
			if !samePaymentIDs(got, tc.want) {
				t.Fatalf("%s ASC = %v, want %v", tc.field, got, tc.want)
			}
			got = listPaymentIDs(t, env, "sort="+tc.field+"&order=desc&pageSize=100")
			if want := reversedPaymentIDs(tc.want); !samePaymentIDs(got, want) {
				t.Fatalf("%s DESC = %v, want %v", tc.field, got, want)
			}
		})
	}

	// 排序必须发生在分页之前：金额升序三页依次返回 10/20/30。
	for i, want := range cases[4].want {
		got := listPaymentIDs(t, env, fmt.Sprintf("sort=amount&order=asc&page=%d&pageSize=1", i+1))
		if len(got) != 1 || got[0] != want {
			t.Fatalf("amount ASC page %d = %v, want [%d]", i+1, got, want)
		}
	}

	defaultWant := []uint{seeded[1].id, seeded[2].id, seeded[0].id}
	for _, query := range []string{
		"",
		"sort=not_a_field&order=desc",
		"sort=" + url.QueryEscape("amount; DROP TABLE payments") + "&order=desc",
	} {
		if got := listPaymentIDs(t, env, query); !samePaymentIDs(got, defaultWant) {
			t.Fatalf("default/invalid sort %q = %v, want %v", query, got, defaultWant)
		}
	}
	if got := listPaymentIDs(t, env, "sort=amount&order=sideways&pageSize=100"); !samePaymentIDs(got, cases[4].want) {
		t.Fatalf("invalid direction should fall back to ASC, got %v, want %v", got, cases[4].want)
	}
}

func paymentCSVRecords(t *testing.T, w *httptest.ResponseRecorder) [][]string {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("payments export: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("Content-Type = %q, want text/csv", w.Header().Get("Content-Type"))
	}
	if !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("Content-Disposition = %q, want attachment", w.Header().Get("Content-Disposition"))
	}
	body := strings.TrimPrefix(w.Body.String(), "\ufeff")
	records, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse payments CSV: %v\n%s", err, body)
	}
	return records
}

func exportPaymentsCSV(t *testing.T, env *testEnv, query string) [][]string {
	t.Helper()
	path := "/api/rental/payments/export"
	if query != "" {
		path += "?" + query
	}
	w := doJSON(env.r, http.MethodGet, path, env.token, nil)
	return paymentCSVRecords(t, w)
}

func paymentListSignatures(t *testing.T, env *testEnv, query string) []string {
	t.Helper()
	w := doJSON(env.r, http.MethodGet, "/api/rental/payments?"+query, env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list payments for export comparison: %d %s", w.Code, w.Body.String())
	}
	items := itemsOf(t, w)
	out := make([]string, 0, len(items))
	for _, item := range items {
		row := item.(map[string]interface{})
		out = append(out, fmt.Sprintf("%v|%v|%v|%.2f", row["room_no"], row["tenant_name"], row["period"], num(row["amount"])))
	}
	return out
}

func paymentCSVSignatures(records [][]string) []string {
	out := make([]string, 0, len(records)-1)
	for _, row := range records[1:] {
		out = append(out, strings.Join([]string{row[1], row[2], row[3], row[5]}, "|"))
	}
	return out
}

func TestPaymentsExportMatchesListFiltersAndFields(t *testing.T) {
	env := setupEnv(t)
	seedPaymentFixture(t, env, env.personalLedger, paymentFixture{
		Community: "阳光小区", RoomNo: "101", TenantName: "张三", Period: "2026-01",
		PaidAt: time.Date(2026, 1, 15, 10, 30, 0, 0, time.Local), Amount: 100, Note: "一月房租",
		Items: []PaymentItem{{Key: feeKeyRent, Name: "租金", Amount: 100}},
	})
	b := seedPaymentFixture(t, env, env.personalLedger, paymentFixture{
		Community: "阳光小区", RoomNo: "102", TenantName: "李四", Period: "2026-02",
		PaidAt: time.Date(2026, 2, 15, 10, 30, 0, 0, time.Local), Amount: 200, Note: "=1+1",
		Items: []PaymentItem{{Key: feeKeyRent, Name: "租金", Amount: 150}, {Key: feeKeyWater, Name: "水费", Amount: 50}},
	})
	seedPaymentFixture(t, env, env.personalLedger, paymentFixture{
		Community: "朝阳小区", RoomNo: "201", TenantName: "王五", Period: "2026-03",
		PaidAt: time.Date(2026, 3, 15, 10, 30, 0, 0, time.Local), Amount: 300, Note: "三月",
	})
	seedPaymentFixture(t, env, env.personalLedger, paymentFixture{
		Community: "阳光小区", RoomNo: "103", TenantName: "赵六", Period: "2026-02",
		PaidAt: time.Date(2026, 4, 1, 10, 30, 0, 0, time.Local), Amount: 400, Note: "四月",
	})

	var before int64
	if err := env.db.Model(&Payment{}).Count(&before).Error; err != nil {
		t.Fatalf("count payments before export: %v", err)
	}

	cases := []struct {
		name   string
		params url.Values
	}{
		{"paid month", url.Values{"period_from": {"2026-02"}, "period_to": {"2026-02"}}},
		{"keyword room", url.Values{"keyword": {"101"}}},
		{"keyword tenant", url.Values{"keyword": {"李四"}}},
		{"keyword note", url.Values{"keyword": {"1+1"}}},
		{"room", url.Values{"room_id": {fmt.Sprint(b.roomID)}}},
		{"community", url.Values{"community": {"阳光小区"}}},
		{"combined", url.Values{
			"period_from": {"2026-01"}, "period_to": {"2026-03"},
			"community": {"阳光小区"}, "room_id": {fmt.Sprint(b.roomID)},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query := tc.params.Encode()
			list := paymentListSignatures(t, env, query+"&pageSize=100")
			// 导出忽略分页参数：故意只请求一页，仍应拿到全部匹配行。
			records := exportPaymentsCSV(t, env, query+"&page=1&pageSize=1")
			got := paymentCSVSignatures(records)
			if fmt.Sprint(got) != fmt.Sprint(list) {
				t.Fatalf("export signatures = %v, list = %v", got, list)
			}
		})
	}

	records := exportPaymentsCSV(t, env, "")
	// 2026-12-13 起导出多带三列：实收金额、收款方式、凭证张数（粉丝要求以实收对账）；
	// 2026-12-22 起在收款方式之后加「收款人」（粉丝要能查经办人）。
	wantHeader := []string{"收款时间", "房号", "租户", "账期", "缴费明细", "入账金额（元）", "实收金额（元）", "收款方式", "收款人", "凭证张数", "备注", "收款状态", "撤回时间", "撤回理由", "撤回人"}
	if len(records) == 0 || fmt.Sprint(records[0]) != fmt.Sprint(wantHeader) {
		t.Fatalf("export header = %v, want %v", records, wantHeader)
	}
	if len(records) != 5 {
		t.Fatalf("export rows = %d, want 4 data rows", len(records)-1)
	}
	var rowB []string
	for _, row := range records[1:] {
		if row[1] == "102" {
			rowB = row
			break
		}
	}
	if len(rowB) != 15 {
		t.Fatalf("missing exported room 102: %v", records)
	}
	// 未填实收的老流水：实收=入账、方式未记录、凭证 0 张 —— 历史数字一位不变。
	if rowB[0] != "2026-02-15 10:30:00" || rowB[4] != "租金 150.00 元；水费 50.00 元" || rowB[5] != "200.00" ||
		rowB[6] != "200.00" || rowB[7] != "未记录" || rowB[8] != "" || rowB[9] != "0" || rowB[10] != "'=1+1" ||
		rowB[11] != "有效" || rowB[12] != "" || rowB[13] != "" || rowB[14] != "" {
		t.Fatalf("exported room 102 fields = %v", rowB)
	}

	if empty := exportPaymentsCSV(t, env, "keyword="+url.QueryEscape("不存在")); len(empty) != 1 || fmt.Sprint(empty[0]) != fmt.Sprint(wantHeader) {
		t.Fatalf("empty export should contain header only: %v", empty)
	}
	var after int64
	if err := env.db.Model(&Payment{}).Count(&after).Error; err != nil {
		t.Fatalf("count payments after export: %v", err)
	}
	if after != before {
		t.Fatalf("export changed payment count: before=%d after=%d", before, after)
	}
}

func TestPaymentsExportPermissionAndLedgerScope(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "payment-owner")
	viewer := newPersonalLedger(t, env, "payment-viewer")
	shared := createSharedLedger(t, env, owner.token, "收款共享台账")
	inviteAndAccept(t, env, owner.token, viewer.token, shared, "payment-viewer")
	seedPaymentFixture(t, env, shared, paymentFixture{
		Community: "共享小区", RoomNo: "S1", TenantName: "共享租户", Period: "2026-01",
		PaidAt: time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local), Amount: 88,
	})
	seedPaymentFixture(t, env, viewer.ledgerID, paymentFixture{
		Community: "个人小区", RoomNo: "P1", TenantName: "个人租户", Period: "2026-01",
		PaidAt: time.Date(2026, 1, 2, 9, 0, 0, 0, time.Local), Amount: 66,
	})

	path := "/api/rental/payments/export?ledger_id=" + itoa(shared)
	if w := doJSON(env.r, http.MethodPut,
		"/api/rental/ledgers/"+itoa(shared)+"/members/"+itoa(viewer.userID), owner.token,
		map[string]interface{}{"perms": map[string]string{}}); w.Code != http.StatusOK {
		t.Fatalf("clear viewer perms: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodGet, path, viewer.token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer without payments permission = %d, want 403", w.Code)
	}
	if w := doJSON(env.r, http.MethodPut,
		"/api/rental/ledgers/"+itoa(shared)+"/members/"+itoa(viewer.userID), owner.token,
		map[string]interface{}{"perms": map[string]string{ModulePayments: PermView}}); w.Code != http.StatusOK {
		t.Fatalf("grant payments view: %d %s", w.Code, w.Body.String())
	}
	w := doJSON(env.r, http.MethodGet, path, viewer.token, nil)
	records := paymentCSVRecords(t, w)
	if len(records) != 2 || records[1][1] != "S1" {
		t.Fatalf("shared ledger export = %v, want only S1", records)
	}
	if w := doJSON(env.r, http.MethodGet,
		"/api/rental/payments/export?ledger_id="+itoa(owner.ledgerID), viewer.token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("export foreign personal ledger = %d, want 403", w.Code)
	}
	if w := doJSON(env.r, http.MethodGet, path, "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous payments export = %d, want 401", w.Code)
	}
}
