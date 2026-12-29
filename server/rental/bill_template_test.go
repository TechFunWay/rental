package rental

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestSanitizeBillTemplateHTML(t *testing.T) {
	raw := `<p onclick="steal()">标题<script>alert(1)</script>` +
		`<span class="bill-field" data-field="room_no" contenteditable="false" style="color: red; position: fixed; background-image: url(javascript:alert(1))">【房号】</span>` +
		`<div class="bill-table" data-field="items_table" contenteditable="false">【费用明细表】</div>` +
		`<div class="bill-table" data-field="items_paid_table" contenteditable="false">【费用明细表（含已收/欠缴）】</div>` +
		`<div class="bill-table" data-field="items_detail_table" contenteditable="false">【费用明细表（分列读数）】</div>` +
		`<div class="bill-table" data-field="evil_table" contenteditable="false">坏表占位</div>` +
		`<span class="bill-field evil" data-field="room_no">坏占位</span>` +
		`<a href="javascript:alert(1)">坏链接</a><img src=x onerror="x()">` +
		`<table><tr><td colspan="2" onclick="x()">单元格</td></tr></table></p>`
	out, err := SanitizeBillTemplateHTML(raw)
	if err != nil {
		t.Fatalf("sanitize: %v", err)
	}
	for _, bad := range []string{"script", "alert(1)", "onclick", "onerror", "position:", "url(", "evil", "evil_table", "<img", "javascript:"} {
		if strings.Contains(out, bad) {
			t.Errorf("sanitized output still contains %q: %s", bad, out)
		}
	}
	for _, good := range []string{
		`class="bill-field"`, `data-field="room_no"`, `contenteditable="false"`,
		`class="bill-table"`, `data-field="items_table"`, `data-field="items_paid_table"`, `data-field="items_detail_table"`, `style="color: red"`,
		`colspan="2"`, `单元格`, `rel="noopener noreferrer nofollow"`, `target="_blank"`,
	} {
		if !strings.Contains(out, good) {
			t.Errorf("sanitized output lost %q: %s", good, out)
		}
	}
	if strings.Contains(out, `data-field="room_no" contenteditable="false" style="color: red"><span class="bill-field evil"`) {
		t.Errorf("unexpected passthrough: %s", out)
	}
	// 无属性的 class 不应保留（只允许唯一白名单类）。
	if strings.Contains(out, `class="bill-field evil"`) {
		t.Errorf("non-whitelisted class kept: %s", out)
	}
}

func TestBillTemplateCRUDAndDefaults(t *testing.T) {
	env := setupEnv(t)
	q := "?ledger_id=" + itoa(env.personalLedger)
	content := `<p>房号：<span class="bill-field" data-field="room_no" contenteditable="false">【房号】</span></p>` +
		`<div class="bill-table" data-field="items_table" contenteditable="false">【费用明细表】</div>`

	// 新建：保存并清洗正文；未传 paper 时旧口径默认 A4。
	w := doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+q, env.token, map[string]interface{}{
		"name": " 标准模板 ", "description": "给租户的收据", "content": content + "<script>x()</script>", "is_default": false,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	firstID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	if firstID == 0 {
		t.Fatal("create returned id=0")
	}
	if got := field(t, decodeBody(t, w), "data", "name").(string); got != "标准模板" {
		t.Errorf("name=%q want trimmed 标准模板", got)
	}
	if got := field(t, decodeBody(t, w), "data", "paper").(string); got != "a4" {
		t.Errorf("default paper=%q want a4", got)
	}
	if got := field(t, decodeBody(t, w), "data", "content").(string); strings.Contains(got, "script") || !strings.Contains(got, `class="bill-field"`) {
		t.Errorf("saved content not sanitized/preserved: %s", got)
	}

	// 列表返回摘要，不含正文。
	w = doJSON(env.r, http.MethodGet, "/api/rental/bill-templates"+q, env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	rawList, _ := json.Marshal(decodeBody(t, w)["data"])
	if !strings.Contains(string(rawList), "标准模板") || strings.Contains(string(rawList), "bill-field") {
		t.Errorf("list summary unexpected: %s", rawList)
	}

	// 详情返回正文。
	w = doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/bill-templates/%d%s", firstID, q), env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "content").(string); !strings.Contains(got, "items_table") {
		t.Errorf("detail content missing table placeholder: %s", got)
	}

	// 第二个模板设为默认：第一个默认被取消。
	w = doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+q, env.token, map[string]interface{}{
		"name": "简洁模板", "description": "", "content": `<p>租户：<span class="bill-field" data-field="tenant_name" contenteditable="false">【租户】</span></p>`, "is_default": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create second: %d %s", w.Code, w.Body.String())
	}
	secondID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	var firstBillTemplate BillTemplate
	if err := env.db.First(&firstBillTemplate, firstID).Error; err != nil {
		t.Fatal(err)
	}
	if firstBillTemplate.IsDefault {
		t.Error("first template should no longer be default")
	}
	var secondBillTemplate BillTemplate
	if err := env.db.First(&secondBillTemplate, secondID).Error; err != nil {
		t.Fatal(err)
	}
	if !secondBillTemplate.IsDefault {
		t.Error("second template should be default")
	}

	// 把第一个设为默认并改为 A5 → 第二个自动取消。
	w = doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/bill-templates/%d%s", firstID, q), env.token, map[string]interface{}{
		"name": "标准模板", "description": "更新说明", "paper": "a5", "content": content, "is_default": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update default: %d %s", w.Code, w.Body.String())
	}
	env.db.First(&firstBillTemplate, firstID)
	env.db.First(&secondBillTemplate, secondID)
	if !firstBillTemplate.IsDefault || secondBillTemplate.IsDefault {
		t.Errorf("default uniqueness broken: first=%v second=%v", firstBillTemplate.IsDefault, secondBillTemplate.IsDefault)
	}
	if firstBillTemplate.Paper != "a5" {
		t.Errorf("first paper=%q want a5", firstBillTemplate.Paper)
	}
	// 旧客户端更新时不传 paper，应保留原有 A5，而不是默默重置为 A4。
	w = doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/bill-templates/%d%s", firstID, q), env.token, map[string]interface{}{
		"name": "标准模板", "description": "更新说明", "content": content, "is_default": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update without paper: %d %s", w.Code, w.Body.String())
	}
	env.db.First(&firstBillTemplate, firstID)
	if firstBillTemplate.Paper != "a5" {
		t.Errorf("update without paper changed paper to %q, want keep a5", firstBillTemplate.Paper)
	}

	// 专用默认切换接口：只改标记，不需要客户端回传正文，也不会动正文内容。
	w = doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/bill-templates/%d/default%s", secondID, q), env.token, map[string]interface{}{"is_default": true})
	if w.Code != http.StatusOK {
		t.Fatalf("set default endpoint: %d %s", w.Code, w.Body.String())
	}
	if got := field(t, decodeBody(t, w), "data", "is_default").(bool); !got {
		t.Error("set default endpoint did not mark template default")
	}
	env.db.First(&firstBillTemplate, firstID)
	env.db.First(&secondBillTemplate, secondID)
	if firstBillTemplate.IsDefault || !secondBillTemplate.IsDefault {
		t.Errorf("set default endpoint uniqueness broken: first=%v second=%v", firstBillTemplate.IsDefault, secondBillTemplate.IsDefault)
	}
	if firstBillTemplate.Content != content {
		t.Errorf("set default endpoint should not rewrite template content: %s", firstBillTemplate.Content)
	}
	// 缺少 is_default 字段必须拒绝，不能默默当 false。
	w = doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/bill-templates/%d/default%s", firstID, q), env.token, map[string]interface{}{})
	if w.Code != http.StatusBadRequest {
		t.Errorf("set default missing field status=%d want 400", w.Code)
	}
	// 取消默认后回落到无默认模板。
	w = doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/bill-templates/%d/default%s", secondID, q), env.token, map[string]interface{}{"is_default": false})
	if w.Code != http.StatusOK {
		t.Fatalf("unset default endpoint: %d %s", w.Code, w.Body.String())
	}
	env.db.First(&secondBillTemplate, secondID)
	if secondBillTemplate.IsDefault {
		t.Error("unset default endpoint left default=true")
	}

	// 复制：名称自动加（副本），默认标记不继承。
	w = doJSON(env.r, http.MethodPost, fmt.Sprintf("/api/rental/bill-templates/%d/duplicate%s", firstID, q), env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("duplicate: %d %s", w.Code, w.Body.String())
	}
	if name := field(t, decodeBody(t, w), "data", "name").(string); name != "标准模板（副本）" {
		t.Errorf("duplicate name=%q", name)
	}
	if isDef := field(t, decodeBody(t, w), "data", "is_default").(bool); isDef {
		t.Error("duplicate should not inherit default")
	}
	if paper := field(t, decodeBody(t, w), "data", "paper").(string); paper != "a5" {
		t.Errorf("duplicate paper=%q want a5", paper)
	}
	w = doJSON(env.r, http.MethodPost, fmt.Sprintf("/api/rental/bill-templates/%d/duplicate%s", firstID, q), env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("duplicate 2: %d %s", w.Code, w.Body.String())
	}
	if name := field(t, decodeBody(t, w), "data", "name").(string); name != "标准模板（副本 2）" {
		t.Errorf("duplicate 2 name=%q", name)
	}

	// 删除：成功，再查 404。
	w = doJSON(env.r, http.MethodDelete, fmt.Sprintf("/api/rental/bill-templates/%d%s", secondID, q), env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	w = doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/bill-templates/%d%s", secondID, q), env.token, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("deleted detail status=%d want 404", w.Code)
	}
}

func TestBillTemplateValidation(t *testing.T) {
	env := setupEnv(t)
	q := "?ledger_id=" + itoa(env.personalLedger)
	base := map[string]interface{}{
		"name": "合法模板", "description": "", "content": `<p>房号：<span class="bill-field" data-field="room_no">【房号】</span></p>`, "is_default": false,
	}
	mutate := func(key string, value interface{}) map[string]interface{} {
		m := map[string]interface{}{}
		for k, v := range base {
			m[k] = v
		}
		m[key] = value
		return m
	}
	badCases := []struct {
		name string
		body map[string]interface{}
	}{
		{"空名称", mutate("name", "   ")},
		{"名称过长", mutate("name", strings.Repeat("长", billTemplateNameMaxRunes+1))},
		{"说明过长", mutate("description", strings.Repeat("说", billTemplateDescMaxRunes+1))},
		{"不支持的纸张", mutate("paper", "a3")},
		{"空正文", mutate("content", "   ")},
		{"只有脚本", mutate("content", "<script>alert(1)</script>")},
		{"只有空段落", mutate("content", "<p><br></p>")},
		{"只有空白字符", mutate("content", "<p>&nbsp;\u200b</p>")},
		{"正文过大", mutate("content", "<p>"+strings.Repeat("a", billTemplateContentMaxBytes+1)+"</p>")},
	}
	for _, tc := range badCases {
		w := doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+q, env.token, tc.body)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s status=%d want 400 body=%s", tc.name, w.Code, w.Body.String())
		}
	}

	// 成功创建后再用同名创建/改名 → 400。
	w := doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+q, env.token, base)
	if w.Code != http.StatusOK {
		t.Fatalf("create base: %d %s", w.Code, w.Body.String())
	}
	firstID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	w = doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+q, env.token, base)
	if w.Code != http.StatusBadRequest {
		t.Errorf("duplicate name create status=%d want 400", w.Code)
	}
	w = doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+q, env.token, mutate("name", "另一模板"))
	if w.Code != http.StatusOK {
		t.Fatalf("create other: %d %s", w.Code, w.Body.String())
	}
	otherID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	update := mutate("name", "合法模板")
	w = doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/bill-templates/%d%s", otherID, q), env.token, update)
	if w.Code != http.StatusBadRequest {
		t.Errorf("duplicate name update status=%d want 400", w.Code)
	}
	// 更新自己保持同名允许。
	w = doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/bill-templates/%d%s", firstID, q), env.token, update)
	if w.Code != http.StatusOK {
		t.Errorf("update self same name status=%d want 200: %s", w.Code, w.Body.String())
	}
}

func TestBillTemplateLedgerIsolationAndPerms(t *testing.T) {
	env := setupEnv(t)
	ownerIDS := env.personalLedger
	w := doJSON(env.r, http.MethodPost, "/api/rental/bill-templates?ledger_id="+itoa(ownerIDS), env.token, map[string]interface{}{
		"name": "我的模板", "description": "", "content": `<p><span class="bill-field" data-field="room_no">【房号】</span></p>`,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create owner template: %d %s", w.Code, w.Body.String())
	}
	tplID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	// 另一个用户看不到，也读不到、改不了。
	w = doJSON(env.r, http.MethodPost, "/api/auth/register", "", map[string]interface{}{
		"username": "other-user", "password": "secret123",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("register other: %d %s", w.Code, w.Body.String())
	}
	otherToken := field(t, decodeBody(t, w), "data", "token").(string)
	otherID := uint(field(t, decodeBody(t, w), "data", "user", "id").(float64))

	w = doJSON(env.r, http.MethodGet, "/api/rental/bill-templates", otherToken, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("other list: %d %s", w.Code, w.Body.String())
	}
	if n := len(itemsOf(t, w)); n != 0 {
		t.Errorf("other user sees %d foreign templates, want 0", n)
	}
	w = doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/bill-templates/%d?ledger_id=%d", tplID, ownerIDS), otherToken, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("other GET foreign ledger status=%d want 403", w.Code)
	}
	w = doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/bill-templates/%d", tplID), otherToken, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("other GET foreign id status=%d want 404", w.Code)
	}

	// 共同台账：只读成员能看列表/详情，不能新建/修改/复制/删除。
	shared := createSharedLedger(t, env, env.token, "模板权限台账")
	addActiveMember(t, env, shared, otherID, ModulePerms{ModuleBills: PermView})
	sq := "?ledger_id=" + itoa(shared)
	w = doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+sq, env.token, map[string]interface{}{
		"name": "共享模板", "description": "", "content": `<p><span class="bill-field" data-field="room_no">【房号】</span></p>`,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create shared template: %d %s", w.Code, w.Body.String())
	}
	sharedTplID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	w = doJSON(env.r, http.MethodGet, "/api/rental/bill-templates"+sq, otherToken, nil)
	if w.Code != http.StatusOK || len(itemsOf(t, w)) != 1 {
		t.Errorf("viewer shared list status=%d body=%s", w.Code, w.Body.String())
	}
	w = doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/bill-templates/%d%s", sharedTplID, sq), otherToken, nil)
	if w.Code != http.StatusOK {
		t.Errorf("viewer detail status=%d want 200", w.Code)
	}
	w = doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+sq, otherToken, map[string]interface{}{
		"name": "无权新建", "description": "", "content": `<p>x</p>`,
	})
	if w.Code != http.StatusForbidden {
		t.Errorf("viewer create status=%d want 403", w.Code)
	}
	w = doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/bill-templates/%d%s", sharedTplID, sq), otherToken, map[string]interface{}{
		"name": "无权修改", "description": "", "content": `<p>x</p>`,
	})
	if w.Code != http.StatusForbidden {
		t.Errorf("viewer update status=%d want 403", w.Code)
	}
	w = doJSON(env.r, http.MethodPut, fmt.Sprintf("/api/rental/bill-templates/%d/default%s", sharedTplID, sq), otherToken, map[string]interface{}{"is_default": true})
	if w.Code != http.StatusForbidden {
		t.Errorf("viewer set default status=%d want 403", w.Code)
	}
	w = doJSON(env.r, http.MethodPost, fmt.Sprintf("/api/rental/bill-templates/%d/duplicate%s", sharedTplID, sq), otherToken, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("viewer duplicate status=%d want 403", w.Code)
	}
	w = doJSON(env.r, http.MethodDelete, fmt.Sprintf("/api/rental/bill-templates/%d%s", sharedTplID, sq), otherToken, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("viewer delete status=%d want 403", w.Code)
	}

	// 编辑档可新建/修改/复制但仍不能删除（full 才能删）；用新成员验证更干净。
	w = doJSON(env.r, http.MethodPost, "/api/auth/register", "", map[string]interface{}{
		"username": "editor-user", "password": "secret123",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("register editor: %d %s", w.Code, w.Body.String())
	}
	editorToken := field(t, decodeBody(t, w), "data", "token").(string)
	editorID := uint(field(t, decodeBody(t, w), "data", "user", "id").(float64))
	addActiveMember(t, env, shared, editorID, ModulePerms{ModuleBills: PermEdit})
	w = doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+sq, editorToken, map[string]interface{}{
		"name": "编辑新建", "description": "", "content": `<p><span class="bill-field" data-field="tenant_name">【租户】</span></p>`,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("editor create: %d %s", w.Code, w.Body.String())
	}
	w = doJSON(env.r, http.MethodDelete, fmt.Sprintf("/api/rental/bill-templates/%d%s", sharedTplID, sq), editorToken, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("editor delete status=%d want 403", w.Code)
	}
}

func TestBillTemplateLedgerLimit(t *testing.T) {
	env := setupEnv(t)
	q := "?ledger_id=" + itoa(env.personalLedger)
	for i := 0; i < billTemplateMaxPerLedger; i++ {
		if err := env.db.Create(&BillTemplate{
			UserID: 1, LedgerID: env.personalLedger,
			Name: fmt.Sprintf("配额模板 %02d", i+1), Content: "<p>占位内容</p>",
		}).Error; err != nil {
			t.Fatalf("seed template %d: %v", i, err)
		}
	}
	body := map[string]interface{}{
		"name": "超出配额", "description": "", "content": "<p>占位内容</p>", "is_default": false,
	}
	w := doJSON(env.r, http.MethodPost, "/api/rental/bill-templates"+q, env.token, body)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "最多保存") {
		t.Errorf("over-limit create status=%d body=%s", w.Code, w.Body.String())
	}
	var first BillTemplate
	if err := env.db.Where("org_id = ?", env.personalLedger).First(&first).Error; err != nil {
		t.Fatal(err)
	}
	w = doJSON(env.r, http.MethodPost, fmt.Sprintf("/api/rental/bill-templates/%d/duplicate%s", first.ID, q), env.token, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "最多保存") {
		t.Errorf("over-limit duplicate status=%d body=%s", w.Code, w.Body.String())
	}
}

// 数据库唯一索引兜底并发创建同名模板：应用层事务检查之外，唯一约束必须按台账生效，
// 且不同台账允许使用同一个模板名称。
func TestBillTemplateNameUniqueConstraint(t *testing.T) {
	env := setupEnv(t)
	first := BillTemplate{LedgerID: env.personalLedger, Name: "唯一名模板", Content: "<p>一</p>"}
	if err := env.db.Create(&first).Error; err != nil {
		t.Fatalf("seed first: %v", err)
	}
	dup := BillTemplate{LedgerID: env.personalLedger, Name: "唯一名模板", Content: "<p>二</p>"}
	if err := env.db.Create(&dup).Error; err == nil {
		t.Fatal("expected unique constraint error for duplicate name in same ledger")
	}
	other := BillTemplate{LedgerID: env.personalLedger + 1, Name: "唯一名模板", Content: "<p>三</p>"}
	if err := env.db.Create(&other).Error; err != nil {
		t.Fatalf("same name should be allowed in another ledger: %v", err)
	}
}
