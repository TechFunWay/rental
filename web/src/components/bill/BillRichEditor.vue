<template>
  <div class="rich-editor surface rounded-2xl overflow-hidden">
    <div class="flex flex-wrap items-center gap-1 px-2.5 py-2 border-b border-border bg-muted/30">
      <button
        v-for="cmd in commands"
        :key="cmd.cmd"
        type="button"
        class="editor-btn"
        :title="cmd.title"
        :aria-label="cmd.title"
        :disabled="readonly"
        @mousedown.prevent
        @click="exec(cmd.cmd, cmd.arg)"
        v-html="cmd.icon"
      ></button>
      <span class="w-px h-5 bg-border mx-1"></span>
      <select
        class="editor-select"
        title="段落格式"
        aria-label="段落格式"
        :disabled="readonly"
        @change="exec('formatBlock', ($event.target as HTMLSelectElement).value, true)"
      >
        <option value="p">正文</option>
        <option value="h1">标题 1</option>
        <option value="h2">标题 2</option>
        <option value="h3">标题 3</option>
        <option value="blockquote">引用</option>
      </select>
      <span class="w-px h-5 bg-border mx-1"></span>
      <select
        class="editor-select"
        title="字号（选中文字后设置）"
        aria-label="字号"
        :disabled="readonly"
        @change="onFontSizeChange"
      >
        <option value="">字号</option>
        <option v-for="size in fontSizes" :key="size" :value="String(size)">{{ size }}</option>
      </select>
      <span class="w-px h-5 bg-border mx-1"></span>
      <button type="button" class="editor-btn" title="清除格式" aria-label="清除格式" :disabled="readonly" @mousedown.prevent @click="exec('removeFormat')">
        <svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 18v-6m0-3h.01M5.6 5.6l12.8 12.8M6.2 21h11.6M7 3h10l-3.5 7H10.5L7 3z"/></svg>
      </button>
    </div>
    <div
      ref="editorEl"
      class="editor-body px-4 py-4 sm:px-6 sm:py-5 min-h-[320px] sm:min-h-[420px] max-h-[62vh] overflow-y-auto focus:outline-none"
      :contenteditable="readonly ? 'false' : 'true'"
      role="textbox"
      aria-multiline="true"
      aria-label="模板正文"
      :data-placeholder="placeholder"
      @input="onInput"
      @paste="onPaste"
      @drop.prevent="onDrop"
      @blur="onBlur"
      @mouseup="rememberSelection"
      @keyup="rememberSelection"
    ></div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { sanitizeBillTemplateHTML } from '../../utils/bill-template-sanitize'

const props = withDefaults(defineProps<{ content: string; placeholder?: string; readonly?: boolean }>(), {
  placeholder: '在这里设计账单排版，点右侧字段即可把账单数据插入到光标处…',
  readonly: false,
})
const emit = defineEmits<{ 'update:content': [value: string] }>()

const editorEl = ref<HTMLDivElement>()
let savedRange: Range | null = null
/** 最近一次由编辑器自身输入发出的 HTML：用于区分「父组件回声」与外部重置/加载。 */
let lastLocalHTML: string | null = null
const fontSizes = [9, 10, 11, 12, 14, 16, 18, 20, 24, 30, 36]

const commands: { cmd: string; title: string; icon: string; arg?: string }[] = [
  { cmd: 'bold', title: '加粗', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2.5" d="M7 5h6a3.5 3.5 0 010 7H7zm0 7h7a3.5 3.5 0 010 7H7z"/></svg>' },
  { cmd: 'italic', title: '斜体', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15 5h4M5 19h4m3-14l-4 14m9-14l-4 14"/></svg>' },
  { cmd: 'underline', title: '下划线', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M7 4v6a5 5 0 0010 0V4M5 20h14"/></svg>' },
  { cmd: 'strikeThrough', title: '删除线', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 12h14M16 7a4 4 0 00-4-2c-2.2 0-4 1.3-4 3s1.5 2.6 4 3 4 1.3 4 3-1.8 3-4 3a4 4 0 01-4-2"/></svg>' },
  { cmd: 'insertUnorderedList', title: '无序列表', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 6h13M8 12h13M8 18h13M3.5 6h.01M3.5 12h.01M3.5 18h.01"/></svg>' },
  { cmd: 'insertOrderedList', title: '有序列表', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M10 6h11M10 12h11M10 18h11M4 6h1v4M4 10h2M6 18H4v-2l2-2H4"/></svg>' },
  { cmd: 'justifyLeft', title: '左对齐', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 6h16M4 12h10M4 18h16"/></svg>' },
  { cmd: 'justifyCenter', title: '居中', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 6h16M7 12h10M4 18h16"/></svg>' },
  { cmd: 'justifyRight', title: '右对齐', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 6h16M10 12h10M4 18h16"/></svg>' },
  { cmd: 'undo', title: '撤销', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 14L4 9l5-5M4 9h10a6 6 0 010 12h-3"/></svg>' },
  { cmd: 'redo', title: '重做', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15 14l5-5-5-5M20 9H10a6 6 0 000 12h3"/></svg>' },
]

onMounted(() => {
  if (editorEl.value) editorEl.value.innerHTML = props.content || ''
})

watch(
  () => props.content,
  (val) => {
    if (!editorEl.value || val === editorEl.value.innerHTML) return
    // 父组件把编辑器刚发出的内容回声回来时不要重设 innerHTML（会打断输入/光标）；
    // 其他来源（载入示例版式、载入已有模板）必须同步进 DOM，不能依赖焦点或选区判断——
    // 点按钮时焦点与选区都可能还留在编辑器里，依赖它们会把外部重置吞掉。
    if (lastLocalHTML !== null && val === lastLocalHTML) return
    editorEl.value.innerHTML = val || ''
    lastLocalHTML = null
    savedRange = null
  },
)

function exec(cmd: string, arg?: string, preferSavedSelection = false) {
  if (props.readonly) return
  editorEl.value?.focus()
  restoreSelection(preferSavedSelection)
  document.execCommand(cmd, false, arg)
  rememberSelection()
  onInput()
}

function onInput() {
  if (editorEl.value && !props.readonly) {
    lastLocalHTML = editorEl.value.innerHTML
    emit('update:content', lastLocalHTML)
  }
}

function onBlur() {
  rememberSelection()
  onInput()
}

function rememberSelection() {
  const ed = editorEl.value
  const sel = window.getSelection()
  if (!ed || !sel || !sel.rangeCount) return
  const range = sel.getRangeAt(0)
  if (ed.contains(range.commonAncestorContainer)) savedRange = range.cloneRange()
}

function restoreSelection(preferSavedNonCollapsed = false): Range | null {
  const ed = editorEl.value
  if (!ed) return null
  const sel = window.getSelection()
  let live: Range | null = null
  if (sel && sel.rangeCount) {
    const range = sel.getRangeAt(0)
    if (ed.contains(range.commonAncestorContainer)) live = range
  }
  const saved = savedRange && ed.contains(savedRange.commonAncestorContainer) ? savedRange : null
  // 下拉框（段落格式 / 字号）拿到焦点后，部分浏览器会把文档选区折叠到开头；
  // 这类工具栏操作应优先找回用户之前真正选中的非空选区。
  if (preferSavedNonCollapsed && saved && !saved.collapsed && (!live || live.collapsed)) {
    const range = saved.cloneRange()
    if (sel) {
      sel.removeAllRanges()
      sel.addRange(range)
    }
    return range
  }
  if (live) return live
  if (saved) {
    if (sel) {
      sel.removeAllRanges()
      sel.addRange(saved)
    }
    return saved
  }
  return null
}

function onPaste(e: ClipboardEvent) {
  if (props.readonly) return
  e.preventDefault()
  const html = e.clipboardData?.getData('text/html')
  if (html) {
    // 粘贴内容先按模板白名单清洗再进 contenteditable，避免 <img onerror> 等在本页直接执行。
    const safeHtml = sanitizeBillTemplateHTML(html)
    if (safeHtml) document.execCommand('insertHTML', false, safeHtml)
  } else {
    const text = e.clipboardData?.getData('text/plain') || ''
    if (!insertPlainText(text)) return
  }
  rememberSelection()
  onInput()
}

// 拖入内容同样只接受纯文本：不许把网页/文件里的未清洗 HTML 直接塞进编辑器。
function onDrop(e: DragEvent) {
  if (props.readonly) return
  const text = e.dataTransfer?.getData('text/plain') || ''
  if (!text) return
  editorEl.value?.focus()
  restoreSelection()
  if (!insertPlainText(text)) return
  rememberSelection()
  onInput()
}

// 纯文本里的连续空格、行首缩进、行尾空格与换行在普通 HTML 文本节点里会被浏览器折叠，
// 直接 insertText 会让粘贴进来的排版走样。这里把每行空白转成 &nbsp; 保留显示宽度，
// 换行转成 <br>；只保留空格串里的一个普通空格，避免整行变成不可自动换行的长串。
function encodePlainTextLine(line: string): string {
  const escaped = line
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
  return escaped
    .replace(/^ +/, (m) => '&nbsp;'.repeat(m.length))
    .replace(/ +$/, (m) => '&nbsp;'.repeat(m.length))
    .replace(/ {2,}/g, (m) => '&nbsp;'.repeat(m.length - 1) + ' ')
}

function plainTextToEditorHTML(text: string): string {
  const normalized = text.replace(/\r\n?/g, '\n')
  return normalized.split('\n').map(encodePlainTextLine).join('<br>')
}

function insertPlainText(text: string): boolean {
  if (!text) return false
  document.execCommand('insertHTML', false, plainTextToEditorHTML(text))
  return true
}

// 在当前光标处插入占位符（Range API 直插 DOM，避免 execCommand 在表格/复杂结构内静默失效）。
function insertHTML(html: string) {
  if (props.readonly) return
  const ed = editorEl.value
  if (!ed) return
  // 先在聚焦前取回光标：字段面板加了搜索框后，点击芯片时焦点可能在搜索框上，
  // 若先 focus 编辑器，浏览器会把光标重置到开头，导致插错位置甚至覆盖已有占位符。
  let range = restoreSelection()
  const sel = window.getSelection()
  if (!range) {
    ed.focus()
    range = document.createRange()
    range.selectNodeContents(ed)
    range.collapse(false)
  } else {
    ed.focus()
  }
  if (sel) {
    sel.removeAllRanges()
    sel.addRange(range)
  }
  const host: Element | null =
    range.startContainer.nodeType === 1
      ? (range.startContainer as Element)
      : range.startContainer.parentElement
  const holder = host?.closest('.bill-field, .bill-table')
  if (holder && ed.contains(holder)) {
    range = document.createRange()
    range.setStartAfter(holder)
    range.collapse(true)
  }

  // 块级占位符插在 <p> 里时自动拆开段落，保证生成的 HTML 结构合法。
  if (/^<div\b/i.test(html)) {
    let block = host?.closest('p, h1, h2, h3, h4, h5, h6, li, blockquote')
    if (block && ed.contains(block) && block !== ed) {
      const tailRange = range.cloneRange()
      tailRange.setEndAfter(block.lastChild || block)
      const tail = tailRange.extractContents()
      range.setStartAfter(block)
      range.collapse(true)
      const frag = range.createContextualFragment(html)
      const lastInserted = frag.lastChild
      range.insertNode(frag)
      if (lastInserted) {
        const after = document.createRange()
        after.setStartAfter(lastInserted)
        after.collapse(true)
        if (tail.textContent || tail.querySelector('*')) after.insertNode(tail)
        const sel = window.getSelection()
        if (sel) {
          sel.removeAllRanges()
          sel.addRange(after)
        }
        savedRange = after.cloneRange()
      }
      onInput()
      return
    }
  }

  const frag = range.createContextualFragment(html)
  const last = frag.lastChild
  range.deleteContents()
  range.insertNode(frag)
  if (last) {
    const after = document.createRange()
    after.setStartAfter(last)
    after.collapse(true)
    const sel = window.getSelection()
    if (sel) {
      sel.removeAllRanges()
      sel.addRange(after)
    }
    savedRange = after.cloneRange()
  }
  onInput()
}

function onFontSizeChange(e: Event) {
  if (props.readonly) return
  const select = e.target as HTMLSelectElement
  const px = Number(select.value)
  select.value = ''
  if (!px) return
  applyFontSize(px)
}

function isInsidePlaceholder(node: Node, ed: HTMLElement): boolean {
  const el = node.nodeType === 1 ? (node as Element) : node.parentElement
  const holder = el?.closest('.bill-field, .bill-table')
  return !!holder && ed.contains(holder)
}

function applyFontSize(px: number) {
  if (props.readonly) return
  const ed = editorEl.value
  if (!ed) return
  ed.focus()
  const range = restoreSelection(true)
  if (!range) return
  const sel = window.getSelection()
  const targetStyle = px + 'px'

  if (range.collapsed) {
    // 字段/明细表是原子占位符，不允许把字号或零宽字符插进占位符内部。
    if (isInsidePlaceholder(range.startContainer, ed)) return
    const host = range.startContainer.nodeType === 1
      ? (range.startContainer as HTMLElement)
      : range.startContainer.parentElement
    if (host?.style.fontSize === targetStyle) return
    const span = document.createElement('span')
    span.style.fontSize = targetStyle
    span.appendChild(document.createTextNode('\u200B'))
    range.insertNode(span)
    const caret = document.createRange()
    caret.setStart(span.firstChild as Text, 1)
    caret.collapse(true)
    if (sel) {
      sel.removeAllRanges()
      sel.addRange(caret)
    }
    savedRange = caret.cloneRange()
  } else {
    const walker = document.createTreeWalker(ed, NodeFilter.SHOW_TEXT)
    const startContainer = range.startContainer
    const endContainer = range.endContainer
    const startOffset = range.startOffset
    const endOffset = range.endOffset
    // 先记录每个文本节点被选中的精确区间，再拆文本节点包裹；否则会把整段文字一起放大。
    const targets: { node: Text; start: number; end: number }[] = []
    while (walker.nextNode()) {
      const node = walker.currentNode as Text
      if (!node.data || !range.intersectsNode(node)) continue
      const start = node === startContainer ? startOffset : 0
      const end = node === endContainer ? endOffset : node.data.length
      if (end > start) targets.push({ node, start, end })
    }
    const wrapped: HTMLElement[] = []
    for (const target of targets) {
      const parent = target.node.parentElement
      if (!parent || isInsidePlaceholder(target.node, ed)) continue
      if (parent.style.fontSize === targetStyle) continue
      let selectedNode = target.node
      if (target.start > 0) selectedNode = selectedNode.splitText(target.start)
      const selectedLength = target.end - target.start
      if (selectedLength < selectedNode.data.length) selectedNode.splitText(selectedLength)
      const span = document.createElement('span')
      span.style.fontSize = targetStyle
      selectedNode.parentNode?.insertBefore(span, selectedNode)
      span.appendChild(selectedNode)
      wrapped.push(span)
    }
    const first = wrapped[0]
    const last = wrapped[wrapped.length - 1]
    if (first && last && first.firstChild && last.firstChild && sel) {
      const next = document.createRange()
      next.setStart(first.firstChild, 0)
      next.setEnd(last.firstChild, last.firstChild.textContent?.length ?? 0)
      sel.removeAllRanges()
      sel.addRange(next)
      savedRange = next.cloneRange()
    } else {
      rememberSelection()
    }
  }
  onInput()
}

defineExpose({ insertHTML, focus: () => editorEl.value?.focus() })
</script>

<style scoped>
.editor-btn {
  @apply w-10 h-10 sm:w-8 sm:h-8 inline-flex items-center justify-center rounded-lg text-muted-foreground hover:text-brand-600 dark:hover:text-brand-300 hover:bg-muted transition-colors;
}
.editor-btn :deep(svg) {
  @apply w-5 h-5;
}
.editor-select {
  @apply h-10 sm:h-8 px-2 rounded-lg border border-input bg-surface/80 dark:bg-surface/10 text-base sm:text-xs text-foreground focus:outline-none;
}
.editor-body:empty::before {
  content: attr(data-placeholder);
  @apply text-muted-foreground;
}
.editor-body :deep(.bill-field) {
  @apply inline-block px-1.5 rounded-md bg-brand-500/10 text-brand-600 dark:text-brand-300 border border-brand-500/30 text-sm font-medium cursor-default select-none;
}
.editor-body :deep(.bill-field) * {
  @apply pointer-events-none;
}
.editor-body :deep(div.bill-table) {
  @apply my-3 px-4 py-6 rounded-xl border-2 border-dashed border-brand-500/50 bg-brand-500/5 text-brand-600 dark:text-brand-300 text-sm text-center select-none;
}
.editor-body :deep(table) {
  @apply w-full my-3 border-collapse;
}
.editor-body :deep(td),
.editor-body :deep(th) {
  @apply border border-border px-2 py-1.5 align-middle;
}
.editor-body :deep(th) {
  @apply font-semibold;
}
</style>