// bill_template_sanitize.go — 账单模板富文本白名单清洗。
//
// 模板正文来自 contenteditable 编辑器（本质是用户输入的 HTML），保存前必须
// 过滤掉脚本、事件属性与危险样式，前端再渲染成单据 HTML 才安全。
//
// 占位符协议（与前端 utils/bill-template.ts、components/bill/BillRichEditor.vue 一致）：
//
//	<span class="bill-field" data-field="key" contenteditable="false">【标签】</span>
//	<div class="bill-table" data-field="items_table" contenteditable="false">【费用明细表】</div>
//	<div class="bill-table" data-field="items_paid_table" contenteditable="false">【费用明细表（含已收/欠缴）】</div>
//	<div class="bill-table" data-field="items_detail_table" contenteditable="false">【费用明细表（分列读数）】</div>
//
// 改一处必须三处同步。
package rental

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// 允许的块级表格占位符；只认白名单内的 key，防止任意 data-field 透传。
var billTemplateTableFields = map[string]bool{
	"items_table": true, "items_paid_table": true, "items_detail_table": true,
}

var billTemplateDropWithContent = map[string]bool{
	"script": true, "style": true, "iframe": true, "object": true,
	"embed": true, "noscript": true, "template": true, "svg": true, "math": true,
}

var billTemplateAllowedElements = map[string]bool{
	"p": true, "div": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "ul": true, "ol": true, "li": true, "blockquote": true,
	"br": true, "hr": true, "table": true, "thead": true, "tbody": true,
	"tfoot": true, "tr": true, "th": true, "td": true,
	"span": true, "strong": true, "b": true, "em": true, "i": true, "u": true,
	"s": true, "sub": true, "sup": true, "a": true,
}

// 允许的 style 属性：覆盖富文本编辑器排版、导入/粘贴的表格与账单常用版式。
var billTemplateAllowedStyleProps = map[string]bool{
	"text-align": true, "text-indent": true, "font-weight": true,
	"font-style": true, "text-decoration": true, "color": true,
	"background-color": true, "background": true, "font-size": true,
	"line-height": true, "letter-spacing": true,
	"margin": true, "margin-top": true, "margin-right": true,
	"margin-bottom": true, "margin-left": true,
	"padding": true, "padding-top": true, "padding-right": true,
	"padding-bottom": true, "padding-left": true,
	"width": true, "min-width": true, "max-width": true, "height": true,
	"border": true, "border-top": true, "border-right": true,
	"border-bottom": true, "border-left": true, "border-collapse": true,
	"border-color": true, "border-width": true, "border-style": true,
	"border-radius": true, "vertical-align": true, "white-space": true,
	"overflow-wrap": true, "word-break": true,
}

// SanitizeBillTemplateHTML 清洗账单模板正文，返回白名单内的安全 HTML。
func SanitizeBillTemplateHTML(src string) (string, error) {
	nodes, err := billTemplateParseFragment(src)
	if err != nil {
		return "", err
	}
	cleaned := make([]*html.Node, 0, len(nodes))
	for _, node := range nodes {
		if out := cleanBillTemplateNode(node); out != nil {
			cleaned = append(cleaned, out)
		}
	}
	var sb strings.Builder
	for _, node := range cleaned {
		if err := html.Render(&sb, node); err != nil {
			return "", err
		}
	}
	return sb.String(), nil
}

func billTemplateParseFragment(src string) ([]*html.Node, error) {
	context := &html.Node{
		Type:     html.ElementNode,
		Data:     "div",
		DataAtom: atom.Div,
	}
	return html.ParseFragment(strings.NewReader(src), context)
}

func billTemplateWrapSequence(nodes []*html.Node) *html.Node {
	if len(nodes) == 0 {
		return nil
	}
	for i, node := range nodes {
		node.Parent = nil
		node.PrevSibling = nil
		node.NextSibling = nil
		if i > 0 {
			node.PrevSibling = nodes[i-1]
			nodes[i-1].NextSibling = node
		}
	}
	return nodes[0]
}

func cleanBillTemplateNode(node *html.Node) *html.Node {
	switch node.Type {
	case html.TextNode:
		return &html.Node{Type: html.TextNode, Data: node.Data}
	case html.ElementNode:
	default:
		return nil // 注释、doctype 等一律丢弃
	}

	tag := strings.ToLower(node.Data)
	if billTemplateDropWithContent[tag] {
		return nil
	}
	if node.DataAtom != 0 && node.DataAtom != atom.Lookup([]byte(tag)) {
		return nil
	}

	if !billTemplateAllowedElements[tag] {
		// 白名单外但无危险的标签：降级为其子节点。
		var children []*html.Node
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if out := cleanBillTemplateNode(child); out != nil {
				children = append(children, out)
			}
		}
		return billTemplateWrapSequence(children)
	}

	out := &html.Node{Type: html.ElementNode, Data: tag, DataAtom: node.DataAtom}
	// 先看 class 是否为合法占位符：只有占位符才保留 data-field/contenteditable。
	placeholder := false
	placeholderTag := ""
	for _, attr := range node.Attr {
		if strings.ToLower(attr.Key) == "class" {
			if tag == "span" && attr.Val == "bill-field" {
				placeholder = true
				placeholderTag = "field"
			} else if tag == "div" && attr.Val == "bill-table" {
				placeholder = true
				placeholderTag = "table"
			}
		}
	}
	for _, attr := range node.Attr {
		if kept, ok := cleanBillTemplateAttr(tag, attr, placeholder, placeholderTag); ok {
			out.Attr = append(out.Attr, kept)
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if cleaned := cleanBillTemplateNode(child); cleaned != nil {
			out.AppendChild(cleaned)
		}
	}
	if tag == "a" {
		out.Attr = append(out.Attr,
			html.Attribute{Key: "rel", Val: "noopener noreferrer nofollow"},
			html.Attribute{Key: "target", Val: "_blank"},
		)
	}
	return out
}

func cleanBillTemplateAttr(tag string, attr html.Attribute, placeholder bool, placeholderTag string) (html.Attribute, bool) {
	key := strings.ToLower(attr.Key)
	switch key {
	case "class":
		if tag == "span" && attr.Val == "bill-field" {
			return html.Attribute{Key: "class", Val: attr.Val}, true
		}
		if tag == "div" && attr.Val == "bill-table" {
			return html.Attribute{Key: "class", Val: attr.Val}, true
		}
		return html.Attribute{}, false
	case "data-field":
		if !placeholder || !billTemplateFieldKeyValid(attr.Val) {
			return html.Attribute{}, false
		}
		if placeholderTag == "table" && !billTemplateTableFields[attr.Val] {
			return html.Attribute{}, false
		}
		return html.Attribute{Key: "data-field", Val: attr.Val}, true
	case "contenteditable":
		if placeholder && strings.EqualFold(strings.TrimSpace(attr.Val), "false") {
			return html.Attribute{Key: "contenteditable", Val: "false"}, true
		}
		return html.Attribute{}, false
	case "colspan", "rowspan":
		if tag != "td" && tag != "th" {
			return html.Attribute{}, false
		}
		n := 0
		for _, r := range attr.Val {
			if r < '0' || r > '9' {
				return html.Attribute{}, false
			}
			n = n*10 + int(r-'0')
			if n > 50 {
				return html.Attribute{}, false
			}
		}
		if n < 1 {
			return html.Attribute{}, false
		}
		return html.Attribute{Key: key, Val: attr.Val}, true
	case "href":
		if tag != "a" || !billTemplateSafeURL(attr.Val) {
			return html.Attribute{}, false
		}
		return html.Attribute{Key: "href", Val: attr.Val}, true
	case "style":
		val := cleanBillTemplateStyle(attr.Val)
		if val == "" {
			return html.Attribute{}, false
		}
		return html.Attribute{Key: "style", Val: val}, true
	default:
		return html.Attribute{}, false
	}
}

// cleanBillTemplateStyle 逐条过滤 style 声明，只保留白名单属性且值不含危险片段。
func cleanBillTemplateStyle(val string) string {
	var kept []string
	for _, decl := range strings.Split(val, ";") {
		decl = strings.TrimSpace(decl)
		if decl == "" {
			continue
		}
		parts := strings.SplitN(decl, ":", 2)
		if len(parts) != 2 {
			continue
		}
		prop := strings.ToLower(strings.TrimSpace(parts[0]))
		value := strings.TrimSpace(parts[1])
		if !billTemplateAllowedStyleProps[prop] || value == "" {
			continue
		}
		lower := strings.ToLower(value)
		if strings.ContainsAny(lower, "<>{}`\\") ||
			strings.Contains(lower, "url(") ||
			strings.Contains(lower, "expression") ||
			strings.Contains(lower, "javascript:") ||
			strings.Contains(lower, "@") ||
			strings.Contains(lower, "/*") ||
			strings.Contains(lower, "*/") ||
			strings.Contains(lower, "behavior") ||
			strings.Contains(lower, "-moz-binding") {
			continue
		}
		kept = append(kept, prop+": "+value)
	}
	return strings.Join(kept, "; ")
}

func billTemplateSafeURL(val string) bool {
	v := strings.TrimSpace(strings.ToLower(val))
	if strings.HasPrefix(v, "#") {
		return true
	}
	for _, prefix := range []string{"http://", "https://", "mailto:"} {
		if strings.HasPrefix(v, prefix) {
			return true
		}
	}
	return false
}

func billTemplateFieldKeyValid(key string) bool {
	if key == "" || len(key) > 40 {
		return false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
		default:
			return false
		}
	}
	return true
}

// billTemplateContentMeaningful 判断清洗后的模板正文是否有实际内容：
// 至少有一段非空白文字，或一个合法字段/表格占位符；只剩 <br>、&nbsp;、零宽字符视为空。
func billTemplateContentMeaningful(content string) bool {
	nodes, err := billTemplateParseFragment(content)
	if err != nil {
		return false
	}
	for _, node := range nodes {
		if billTemplateNodeMeaningful(node) {
			return true
		}
	}
	return false
}

func billTemplateNodeMeaningful(node *html.Node) bool {
	switch node.Type {
	case html.TextNode:
		text := strings.NewReplacer("\u00a0", " ", "\u200b", "").Replace(node.Data)
		return strings.TrimSpace(text) != ""
	case html.ElementNode:
		if billTemplatePlaceholderKey(node) != "" {
			return true
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if billTemplateNodeMeaningful(child) {
				return true
			}
		}
	}
	return false
}

func billTemplatePlaceholderKey(node *html.Node) string {
	var class, field string
	for _, attr := range node.Attr {
		switch strings.ToLower(attr.Key) {
		case "class":
			class = attr.Val
		case "data-field":
			field = attr.Val
		}
	}
	if node.Data == "span" && class == "bill-field" && billTemplateFieldKeyValid(field) {
		return field
	}
	if node.Data == "div" && class == "bill-table" && billTemplateTableFields[field] {
		return field
	}
	return ""
}
