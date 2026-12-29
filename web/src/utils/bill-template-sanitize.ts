// utils/bill-template-sanitize.ts — 账单模板客户端白名单清洗。
//
// 与服务端 server/rental/bill_template_sanitize.go 保持同一套白名单口径：
//   - 保存/读取由服务端清洗；编辑器粘贴与实时预览发生在保存之前，需要先在浏览器端清洗，
//     避免 <img onerror>、<script>、危险样式在模板保存前就执行。
//   - 与后端一样，危险标签连内容删除，白名单外但无危险的标签降级为子节点；
//     只保留白名单属性、链接协议、colspan/rowspan（1–50）与 style 白名单声明。
// 改白名单时必须与服务端同步，并补 scripts/tests/bill-template-e2e.mjs 的粘贴安全断言。

// 客户端预览兜底清洗：与服务端 bill_template_sanitize.go 同一套白名单。
// 服务端在保存/读取时已清洗；编辑器实时预览与粘贴发生在保存之前，必须先清洗再进 v-html / contenteditable，
// 否则粘贴来的 <img onerror>、脚本样式会在当前页面直接执行。
const BILL_PREVIEW_DROP_TAGS = new Set(['script', 'style', 'iframe', 'object', 'embed', 'noscript', 'template', 'svg', 'math'])
const BILL_PREVIEW_ALLOWED_TAGS = new Set([
  'p', 'div', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'ul', 'ol', 'li', 'blockquote',
  'br', 'hr', 'table', 'thead', 'tbody', 'tfoot', 'tr', 'th', 'td',
  'span', 'strong', 'b', 'em', 'i', 'u', 's', 'sub', 'sup', 'a',
])
const BILL_PREVIEW_ALLOWED_STYLE_PROPS = new Set([
  'text-align', 'text-indent', 'font-weight', 'font-style', 'text-decoration', 'color',
  'background-color', 'background', 'font-size', 'line-height', 'letter-spacing',
  'margin', 'margin-top', 'margin-right', 'margin-bottom', 'margin-left',
  'padding', 'padding-top', 'padding-right', 'padding-bottom', 'padding-left',
  'width', 'min-width', 'max-width', 'height', 'border', 'border-top', 'border-right',
  'border-bottom', 'border-left', 'border-collapse', 'border-color', 'border-width',
  'border-style', 'border-radius', 'vertical-align', 'white-space', 'overflow-wrap', 'word-break',
])

function cleanBillPreviewStyle(val: string): string {
  const kept: string[] = []
  for (const decl of val.split(';')) {
    const idx = decl.indexOf(':')
    if (idx < 0) continue
    const prop = decl.slice(0, idx).trim().toLowerCase()
    const value = decl.slice(idx + 1).trim()
    if (!value || !BILL_PREVIEW_ALLOWED_STYLE_PROPS.has(prop)) continue
    const lower = value.toLowerCase()
    if (/[<>{}`\\]/.test(lower) || ['url(', 'expression', 'javascript:', '@', '/*', '*/', 'behavior', '-moz-binding'].some((bad) => lower.includes(bad))) continue
    kept.push(`${prop}: ${value}`)
  }
  return kept.join('; ')
}

function cleanBillTemplateTree(parent: Node): void {
  Array.from(parent.childNodes).forEach((node) => {
    if (node.nodeType === 8) { node.remove(); return }
    if (node.nodeType !== 1) return
    const el = node as HTMLElement
    const tag = el.tagName.toLowerCase()
    if (BILL_PREVIEW_DROP_TAGS.has(tag)) { el.remove(); return }
    cleanBillTemplateTree(el)
    if (!BILL_PREVIEW_ALLOWED_TAGS.has(tag)) {
      // 与后端一致：无危险但不在白名单的标签降级为其子节点。
      while (el.firstChild) parent.insertBefore(el.firstChild, el)
      el.remove()
      return
    }
    const isField = tag === 'span' && el.getAttribute('class') === 'bill-field'
    const isTable = tag === 'div' && el.getAttribute('class') === 'bill-table'
    for (const attr of Array.from(el.attributes)) {
      const key = attr.name.toLowerCase()
      if (key === 'class') {
        if (!isField && !isTable) el.removeAttribute(attr.name)
      } else if (key === 'data-field') {
        const validKey = /^[A-Za-z0-9_]{1,40}$/.test(attr.value)
        const validTable = !isTable || attr.value === 'items_table' || attr.value === 'items_paid_table' || attr.value === 'items_detail_table'
        if (!(isField || isTable) || !validKey || !validTable) el.removeAttribute(attr.name)
      } else if (key === 'contenteditable') {
        if (!(isField || isTable) || attr.value.trim().toLowerCase() !== 'false') el.removeAttribute(attr.name)
      } else if (key === 'colspan' || key === 'rowspan') {
        const n = Number(attr.value)
        if ((tag !== 'td' && tag !== 'th') || !/^\d+$/.test(attr.value) || !Number.isInteger(n) || n < 1 || n > 50) el.removeAttribute(attr.name)
      } else if (key === 'href') {
        const v = attr.value.trim().toLowerCase()
        if (tag !== 'a' || !(v.startsWith('#') || v.startsWith('http://') || v.startsWith('https://') || v.startsWith('mailto:'))) el.removeAttribute(attr.name)
      } else if (key === 'style') {
        const cleaned = cleanBillPreviewStyle(attr.value)
        if (cleaned) el.setAttribute('style', cleaned)
        else el.removeAttribute(attr.name)
      } else {
        el.removeAttribute(attr.name)
      }
    }
    if (tag === 'a' && el.hasAttribute('href')) {
      el.setAttribute('rel', 'noopener noreferrer nofollow')
      el.setAttribute('target', '_blank')
    }
  })
}

export function sanitizeBillTemplateHTML(html: string): string {
  if (!html) return ''
  const doc = new DOMParser().parseFromString(`<div id="bill-template-sanitize-root">${html}</div>`, 'text/html')
  const root = doc.getElementById('bill-template-sanitize-root')
  if (!root) return ''
  cleanBillTemplateTree(root)
  return root.innerHTML
}
