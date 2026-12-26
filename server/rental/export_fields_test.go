package rental

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func exportCSVForTest(t *testing.T, env *testEnv, path string) [][]string {
	t.Helper()
	w := env.do(http.MethodGet, path, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("export %s: %d %s", path, w.Code, w.Body.String())
	}
	return parseBusinessConfigTestCSV(t, w.Body.String())
}

// assertExportSubset 验证自选字段导出：只保留勾选列，且按原导出表头顺序排列，
// 每一行的值都对得上完整导出的同名列。
func assertExportSubset(t *testing.T, full, sub [][]string, requested []string) {
	t.Helper()
	wantHeaders := make([]string, 0, len(requested))
	wantIdx := make([]int, 0, len(requested))
	for i, h := range full[0] {
		for _, label := range requested {
			if h == label {
				wantHeaders = append(wantHeaders, h)
				wantIdx = append(wantIdx, i)
				break
			}
		}
	}
	if strings.Join(sub[0], ",") != strings.Join(wantHeaders, ",") {
		t.Fatalf("subset header = %v, want %v", sub[0], wantHeaders)
	}
	if len(sub) != len(full) {
		t.Fatalf("subset rows = %d, want %d", len(sub), len(full))
	}
	for r := 1; r < len(sub); r++ {
		if len(sub[r]) != len(wantIdx) {
			t.Fatalf("row %d width = %d, want %d", r, len(sub[r]), len(wantIdx))
		}
		for c, idx := range wantIdx {
			if sub[r][c] != full[r][idx] {
				t.Fatalf("row %d col %q = %q, want %q", r, wantHeaders[c], sub[r][c], full[r][idx])
			}
		}
	}
}

func TestExportFieldsSubsetsAcrossKinds(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "EXP-FIELDS", 1000, 0, 0)
	bill := createBillFor(t, env, room.ID, "2026-08")
	billID := uint(num(bill["id"]))

	for i, p := range []struct {
		amount float64
		payee  string
		paidAt string
	}{{600, "张三", "2026-08-05T09:00"}, {400, "李四", "2026-08-06T10:30"}} {
		w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
			"amount": p.amount, "items": rentalPayItems(p.amount), "paid_at": p.paidAt, "payee": p.payee,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("pay %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	meter := seedMeterP1Record(t, env, env.personalLedger, room.ID, "2026-08", "2026-08-20", 10, 20, 30)
	_ = meter

	// ---- 账单：新增的收款人列 + 自选字段 ----
	fullBills := exportCSVForTest(t, env, "/api/rental/export?period=2026-08")
	var payeeIdx = -1
	for i, h := range fullBills[0] {
		if h == "收款人" {
			payeeIdx = i
		}
	}
	if payeeIdx < 0 {
		t.Fatal("账单导出缺少「收款人」列")
	}
	if got := fullBills[1][payeeIdx]; got != "张三、李四" {
		t.Fatalf("账单导出收款人 = %q, want 张三、李四（按有效收款时间顺序去重）", got)
	}
	// 撤回其中一笔：收款人列不再包含被撤回的收款人（已撤回不算对账依据）。
	detail, pays := billDetailForTest(t, env, billID)
	_ = detail
	secondID := uint(num(pays[0].(map[string]interface{})["id"]))
	if r := reversePaymentForTest(t, env, secondID, map[string]interface{}{"reason": "测试撤回", "request_id": "export-fields-rev"}); r.code != http.StatusOK {
		t.Fatalf("reverse: %d %s", r.code, r.body)
	}
	afterReverse := exportCSVForTest(t, env, "/api/rental/export?period=2026-08")
	if got := afterReverse[1][payeeIdx]; got != "张三" {
		t.Fatalf("撤回收款后账单导出收款人 = %q, want 张三", got)
	}

	selected := []string{"收款人", "房号", "实收合计"}
	q := "/api/rental/export?period=2026-08&fields=" + url.QueryEscape(strings.Join(selected, ","))
	subBills := exportCSVForTest(t, env, q)
	assertExportSubset(t, afterReverse, subBills, selected)

	// ---- 未知名/非法字段必须 400，不能静默少列 ----
	if w := env.do(http.MethodGet, "/api/rental/export?fields="+url.QueryEscape("不存在的字段"), nil); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown export field status = %d, want 400: %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodGet, "/api/rental/export?fields="+url.QueryEscape("房号,不存在"), nil); w.Code != http.StatusBadRequest {
		t.Fatalf("partially unknown export field status = %d, want 400", w.Code)
	}

	// ---- 房源：空结果也按 fields 输出表头 ----
	fullRooms := exportCSVForTest(t, env, fmt.Sprintf("/api/rental/rooms/export?ids=%d", room.ID))
	subRooms := exportCSVForTest(t, env, fmt.Sprintf("/api/rental/rooms/export?ids=%d&fields=%s", room.ID, url.QueryEscape("房源状态,房号")))
	assertExportSubset(t, fullRooms, subRooms, []string{"房源状态", "房号"})
	emptyRoomsOK := exportCSVForTest(t, env, "/api/rental/rooms/export?keyword=EXP-NOT-FOUND&fields="+url.QueryEscape("房源状态,房号"))
	if len(emptyRoomsOK) != 1 || strings.Join(emptyRoomsOK[0], ",") != "房号,房源状态" {
		t.Fatalf("空结果按字段输出表头 = %v", emptyRoomsOK)
	}

	// ---- 租户（全量租住信息字段，不是列表列 key） ----
	var tenant Tenant
	if err := env.db.Where("room_id = ?", room.ID).First(&tenant).Error; err != nil {
		t.Fatalf("取租户: %v", err)
	}
	fullTenants := exportCSVForTest(t, env, fmt.Sprintf("/api/rental/tenants/export?ids=%d", tenant.ID))
	subTenants := exportCSVForTest(t, env, fmt.Sprintf("/api/rental/tenants/export?ids=%d&fields=%s", tenant.ID, url.QueryEscape("姓名,电话,房号")))
	assertExportSubset(t, fullTenants, subTenants, []string{"姓名", "电话", "房号"})

	// ---- 抄表记录 ----
	fullMeters := exportCSVForTest(t, env, fmt.Sprintf("/api/rental/meter-records/export?ids=%d", meter.ID))
	subMeters := exportCSVForTest(t, env, fmt.Sprintf("/api/rental/meter-records/export?ids=%d&fields=%s", meter.ID, url.QueryEscape("房号,账期")))
	assertExportSubset(t, fullMeters, subMeters, []string{"房号", "账期"})
	auditCols := map[string]bool{"创建时间": false, "更新时间": false}
	for i, h := range fullMeters[0] {
		if _, want := auditCols[h]; !want {
			continue
		}
		auditCols[h] = true
		if i >= len(fullMeters[1]) || !regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`).MatchString(fullMeters[1][i]) {
			t.Fatalf("抄表导出 %s 值 = %q，want YYYY-MM-DD HH:mm:ss", h, fullMeters[1][i])
		}
	}
	for h, found := range auditCols {
		if !found {
			t.Fatalf("抄表导出缺少「%s」列: %v", h, fullMeters[0])
		}
	}
	auditSelected := []string{"房号", "账期", "创建时间", "更新时间"}
	auditMeters := exportCSVForTest(t, env, fmt.Sprintf("/api/rental/meter-records/export?ids=%d&fields=%s", meter.ID, url.QueryEscape(strings.Join(auditSelected, ","))))
	assertExportSubset(t, fullMeters, auditMeters, auditSelected)
	// 自定义表读数导出字段清单也要带创建/更新时间，且与前端本地拼表头逐字一致。
	cw := env.do(http.MethodGet, "/api/rental/export-fields/custom-meters", nil)
	if cw.Code != http.StatusOK {
		t.Fatalf("export-fields custom-meters: %d %s", cw.Code, cw.Body.String())
	}
	customFields := field(t, decodeBody(t, cw), "data", "fields").([]interface{})
	customLabels := map[string]bool{}
	for _, raw := range customFields {
		customLabels[raw.(map[string]interface{})["label"].(string)] = true
	}
	for _, want := range []string{"创建时间", "更新时间"} {
		if !customLabels[want] {
			t.Fatalf("自定义表导出字段缺少 %s: %v", want, customLabels)
		}
	}

	// ---- 收款记录 ----
	fullPays := exportCSVForTest(t, env, "/api/rental/payments/export")
	subPays := exportCSVForTest(t, env, "/api/rental/payments/export?fields="+url.QueryEscape("收款人,房号"))
	assertExportSubset(t, fullPays, subPays, []string{"收款人", "房号"})

	// ---- 字段清单接口：与导出表头逐字一致，并标出回导必需列 ----
	for kind, want := range map[string][]string{
		"bills": fullBills[0], "rooms": fullRooms[0], "tenants": fullTenants[0],
		"meters": fullMeters[0], "payments": fullPays[0],
	} {
		w := env.do(http.MethodGet, "/api/rental/export-fields/"+kind, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("export-fields %s: %d %s", kind, w.Code, w.Body.String())
		}
		body := decodeBody(t, w)
		data := field(t, body, "data").(map[string]interface{})
		fields := data["fields"].([]interface{})
		if len(fields) != len(want) {
			t.Fatalf("export-fields %s count = %d, want %d", kind, len(fields), len(want))
		}
		for i, raw := range fields {
			item := raw.(map[string]interface{})
			if item["label"] != want[i] {
				t.Fatalf("export-fields %s[%d] = %v, want %s", kind, i, item["label"], want[i])
			}
		}
	}
	// 必填标记：账单房号、租户姓名
	for _, tc := range []struct {
		kind, label string
		required    bool
	}{{"bills", "房号", true}, {"bills", "收款人", false}, {"tenants", "姓名", true},
		{"meters", "账期", true}, {"meters", "抄表时间", true}, {"meters", "房号", true}, {"meters", "水表读数", false}} {
		fields, _ := exportFieldOptions(tc.kind)
		found := false
		for _, f := range fields {
			if f.Label == tc.label {
				found = true
				if f.Required != tc.required {
					t.Fatalf("%s 字段 %s required = %v, want %v", tc.kind, tc.label, f.Required, tc.required)
				}
			}
		}
		if !found {
			t.Fatalf("%s 缺少字段 %s", tc.kind, tc.label)
		}
	}
}
