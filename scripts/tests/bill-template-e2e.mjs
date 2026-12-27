// bill-template-e2e.mjs — 账单模板（2026-12-26 粉丝需求）
// 覆盖：模板列表空态 → 新建模板（字段插入/实时预览/设为默认）→ 复制/切换默认/删除 →
// 单据弹窗套用真实账单并支持切换系统默认/复制文本/导出 TXT →
// 批量打印套用模板、导出全部文本、页面切换模板 → 批量 PDF 套用模板 →
// 跨台账模板隔离 → 手机端 375×667 列表/编辑器/单据弹窗排版与无横向溢出。
import path from 'node:path'
import { mkdir, readFile } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import {
  BASE, api, login, check, getAppVersion, startBrowser, stopBrowser, createBillFixture,
} from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-bill-template-20261226')
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
const version = await getAppVersion()

let safe, pw, browser, desktopCtx, mobileCtx, desktop, mobile
const pageErrors = []
let ledgerId = 0
let otherLedgerId = 0
let templateId = 0
let copyId = 0
let templateBId = 0
let fixtureA, fixtureB
let allPassed = false

process.on('unhandledRejection', (reason) => {
  if (allPassed && /TargetClosedError|Target page, context or browser has been closed/.test(String(reason))) return
  throw reason
})

const normalized = (text) => String(text || '').replace(/\s+/g, ' ').trim()

async function attachAuth(page, targetLedgerId) {
  await page.addInitScript((d) => {
    localStorage.setItem('rental.token', d.token)
    localStorage.setItem('rental.current_ledger', String(d.ledgerId))
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    localStorage.setItem('rental.donate_supported_version', d.version)
    localStorage.setItem('rental.donate_auto_prompt_version', d.version)
    localStorage.setItem('rental.donate_banner_dismissed_version', d.version)
    Object.defineProperty(window, 'showSaveFilePicker', { value: undefined, configurable: true })
  }, { token, ledgerId: targetLedgerId, version })
  page.on('pageerror', (error) => pageErrors.push(String(error)))
}

async function dismissExtraModals(page) {
  for (const label of ['稍后再说', '以后再说', '知道了']) {
    const btn = page.getByRole('button', { name: label, exact: true }).first()
    if (await btn.isVisible().catch(() => false)) await btn.click().catch(() => {})
  }
}

async function waitText(page, text, timeout = 15000) {
  await page.waitForFunction((t) => document.body.innerText.includes(t), text, { timeout })
}

async function templateListViaApi() {
  return api('GET', `/api/rental/bill-templates?ledger_id=${ledgerId}`, undefined, token)
}

async function saveDownload(download, filename) {
  const target = path.join(OUT, filename)
  await download.saveAs(target)
  return readFile(target, 'utf8')
}

try {
  // ---------- 准备验收专用台账、房源/租户/账单与跨台账隔离用台账 ----------
  const created = await api('POST', '/api/rental/ledgers', { name: '账单模板验收-' + run, usernames: '' }, token)
  ledgerId = Number(created.id)
  check('创建验收专用台账', ledgerId > 0, String(ledgerId))
  fixtureA = await createBillFixture(token, ledgerId, 'BT', 'A')
  fixtureB = await createBillFixture(token, ledgerId, 'BT', 'B')
  check('创建两张验收账单', fixtureA.bill.id > 0 && fixtureB.bill.id > 0)
  const otherLedger = await api('POST', '/api/rental/ledgers', { name: '账单模板隔离-' + run, usernames: '' }, token)
  otherLedgerId = Number(otherLedger.id)

  const boot = await startBrowser(9381)
  safe = boot.browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
  browser = pw
  desktopCtx = await browser.newContext({
    viewport: { width: 1440, height: 900 },
    permissions: ['clipboard-read', 'clipboard-write'],
    acceptDownloads: true,
  })
  desktop = await desktopCtx.newPage()
  await attachAuth(desktop, ledgerId)
  mobileCtx = await browser.newContext({ viewport: { width: 375, height: 667 }, acceptDownloads: true })
  mobile = await mobileCtx.newPage()
  await attachAuth(mobile, ledgerId)

  // ---------- 1. 抄表账单入口 → 账单模板列表空态 ----------
  await desktop.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded' })
  await waitText(desktop, '抄表账单')
  await dismissExtraModals(desktop)
  await desktop.waitForFunction((roomNo) => document.body.innerText.includes(roomNo), fixtureA.room.room_no, { timeout: 15000 })
  const templateEntry = desktop.getByRole('button', { name: '账单模板', exact: true }).first()
  check('抄表账单工具栏出现「账单模板」入口', await templateEntry.isVisible())
  await templateEntry.click()
  await desktop.waitForURL('**/admin/bill-templates', { timeout: 10000 })
  await waitText(desktop, '还没有自定义账单模板')
  check('模板列表空态可见且提供新建入口', await desktop.getByRole('button', { name: '新建第一个模板', exact: true }).isVisible())
  await desktop.screenshot({ path: path.join(OUT, '01-templates-empty-desktop.png') })

  // ---------- 2. 新建模板：名称/说明/默认标记/字段插入/固定文字/实时预览 ----------
  await desktop.getByRole('button', { name: '新建第一个模板', exact: true }).click()
  await desktop.waitForURL('**/admin/bill-templates/new', { timeout: 10000 })
  await waitText(desktop, '新建账单模板')
  await desktop.locator('#bill-template-name').waitFor({ timeout: 10000 })
  const starterCount = await desktop.evaluate(() => {
    const m = document.body.innerText.match(/已插入\s*(\d+)\s*个账单字段/)
    return m ? Number(m[1]) : 0
  })
  const starterEditorHTML = await desktop.locator('.editor-body').innerHTML()
  check('新建模板默认带示例版式与账单字段占位符', starterCount >= 10 && starterEditorHTML.includes('data-field="property_name"') && starterEditorHTML.includes('data-field="items_table"'), `count=${starterCount}`)
  const previewBefore = normalized(await desktop.locator('.bill-template-receipt').innerText())
  check('实时预览用示例账单渲染出数据', previewBefore.includes('幸福花园公寓') && previewBefore.includes('张三') && previewBefore.includes('1,682.00'), previewBefore.slice(0, 240))

  // 新建页未改动正文时点「载入示例版式」只提示，不弹无效确认框
  await desktop.getByRole('button', { name: '载入示例版式', exact: true }).click()
  await waitText(desktop, '当前已是示例版式')
  check('新建页正文仍是示例版式时点击载入只提示不弹确认', !(await desktop.locator('.dialog-panel').count()))

  // 字号设置只作用于选中的文字：选中「本期费用」4 个字设 24px，不得把整段「合计：￥」一起放大
  const fontSizePicked = await desktop.locator('.editor-body').evaluate((el) => {
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
    let node
    while ((node = walker.nextNode())) {
      if (node.data === '本期费用合计：￥') {
        const range = document.createRange()
        range.setStart(node, 0)
        range.setEnd(node, 4)
        const sel = window.getSelection()
        sel.removeAllRanges()
        sel.addRange(range)
        el.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }))
        el.dispatchEvent(new KeyboardEvent('keyup', { bubbles: true }))
        return true
      }
    }
    return false
  })
  check('编辑器里找到测试字号局部选区的普通文本', fontSizePicked)
  await desktop.locator('.rich-editor select').nth(1).selectOption('24')
  await desktop.waitForFunction(() => {
    const p = [...document.querySelectorAll('.editor-body p')].find((x) => x.innerText.includes('本期费用合计'))
    return p?.innerHTML.includes('</span>合计：￥')
  }, null, { timeout: 5000 })
  const fontSizeState = await desktop.locator('.editor-body').evaluate((el) => {
    const spans = [...el.querySelectorAll('span[style*="font-size"]')].map((s) => ({ text: s.innerText, style: s.getAttribute('style') || '' }))
    const p = [...el.querySelectorAll('p')].find((x) => x.innerText.includes('本期费用合计'))
    return { spans, html: p?.innerHTML || '' }
  })
  check('字号只包裹选中的「本期费用」而不是整段文字',
    fontSizeState.spans.length === 1 && fontSizeState.spans[0].text === '本期费用' && fontSizeState.spans[0].style.includes('24px')
    && fontSizeState.html.includes('</span>合计：￥'), JSON.stringify(fontSizeState))
  await desktop.getByRole('button', { name: '载入示例版式', exact: true }).click()
  const fontResetConfirm = desktop.locator('.dialog-panel')
  await fontResetConfirm.waitFor({ timeout: 5000 })
  await fontResetConfirm.getByRole('button', { name: '确认', exact: true }).click()
  await desktop.waitForFunction(() => !document.querySelector('.dialog-panel') && !document.querySelector('.editor-body span[style*="font-size"]'), null, { timeout: 5000 })

  await desktop.locator('#bill-template-name').fill('房东专用收据')
  await desktop.locator('#bill-template-desc').fill('带大写金额与签字栏，月末发给租户')
  await desktop.getByLabel('设为当前台账的默认模板').check()

  // 有未保存修改时从侧边栏离开先弹确认，取消后保留输入
  await desktop.locator('nav').getByRole('link', { name: '抄表账单' }).click()
  const leaveConfirm = desktop.locator('.dialog-panel')
  await leaveConfirm.waitFor({ timeout: 5000 })
  check('有未保存修改时离开编辑页先弹确认并说明会丢失修改',
    (await leaveConfirm.innerText()).includes('离开编辑页？') && (await leaveConfirm.innerText()).includes('未保存的修改'))
  await leaveConfirm.getByRole('button', { name: '取消', exact: true }).click()
  await desktop.waitForFunction(() => !document.querySelector('.dialog-panel'), null, { timeout: 5000 })
  check('取消离页后仍停留在编辑页且名称说明保留',
    desktop.url().endsWith('/admin/bill-templates/new')
    && (await desktop.locator('#bill-template-name').inputValue()) === '房东专用收据'
    && (await desktop.locator('#bill-template-desc').inputValue()) === '带大写金额与签字栏，月末发给租户')

  // 正文末尾追加固定文案（含普通方括号）与粘贴安全测试，再点字段芯片插入「租户电话」
  await desktop.locator('.editor-body').evaluate((el) => {
    el.focus()
    const range = document.createRange()
    range.selectNodeContents(el)
    range.collapse(false)
    const sel = window.getSelection()
    sel.removeAllRanges()
    sel.addRange(range)
  })
  await desktop.keyboard.press('Enter')
  await desktop.keyboard.insertText('固定备注：请按时交租')
  await desktop.getByRole('button', { name: '租户电话', exact: true }).click()
  await desktop.waitForFunction((n) => {
    const m = document.body.innerText.match(/已插入\s*(\d+)\s*个账单字段/)
    return m && Number(m[1]) === n
  }, starterCount + 1, { timeout: 5000 })
  const editedHTML = await desktop.locator('.editor-body').innerHTML()
  check('点击字段芯片在光标处插入占位符且固定文字写入正文', editedHTML.includes('data-field="tenant_phone"') && editedHTML.includes('固定备注：请按时交租'))
  await desktop.waitForFunction(() => document.querySelector('.bill-template-receipt')?.innerText.includes('固定备注：请按时交租'), null, { timeout: 5000 })
  const previewAfter = normalized(await desktop.locator('.bill-template-receipt').innerText())
  check('插入字段后的实时预览同步更新（示例电话）', previewAfter.includes('138****5678'), previewAfter.slice(-260, -40))

  // 模板正文普通【】不得被当成占位符替换或计数字段
  await desktop.keyboard.insertText('【手写方括号原样保留】')
  await desktop.waitForTimeout(250)
  const bracketState = await desktop.evaluate(() => {
    const m = document.body.innerText.match(/已插入\s*(\d+)\s*个账单字段/)
    return {
      count: m ? Number(m[1]) : 0,
      editorText: document.querySelector('.editor-body')?.innerText || '',
      previewText: document.querySelector('.bill-template-receipt')?.innerText || '',
    }
  })
  check('模板中的普通【】按文字原样保留、不误当占位符',
    bracketState.count === starterCount + 1 && bracketState.editorText.includes('【手写方括号原样保留】') && bracketState.previewText.includes('【手写方括号原样保留】'),
    JSON.stringify({ count: bracketState.count, editor: bracketState.editorText.slice(-60), preview: bracketState.previewText.slice(-80) }))

  // 粘贴含脚本/事件属性的富文本：编辑器与实时预览都必须先清洗，不能执行脚本
  await desktop.locator('.editor-body').evaluate((el) => {
    el.focus()
    const range = document.createRange()
    range.selectNodeContents(el)
    range.collapse(false)
    const sel = window.getSelection()
    sel.removeAllRanges()
    sel.addRange(range)
    const dt = new DataTransfer()
    dt.setData('text/html', '<p>安全粘贴内容</p><img src="x" onerror="window.__billXss=1"><script>window.__billXss=2<\/script>')
    dt.setData('text/plain', '安全粘贴内容')
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }))
  })
  await desktop.waitForTimeout(400)
  const pasteSafety = await desktop.evaluate(() => ({
    xss: window.__billXss || 0,
    editorHTML: document.querySelector('.editor-body')?.innerHTML || '',
    editorText: document.querySelector('.editor-body')?.innerText || '',
    previewHTML: document.querySelector('.bill-template-receipt')?.innerHTML || '',
  }))
  check('粘贴含脚本/事件属性的 HTML 会被清洗，不进入编辑器与预览',
    pasteSafety.xss === 0 && pasteSafety.editorText.includes('安全粘贴内容')
    && !pasteSafety.editorHTML.includes('<img') && !pasteSafety.editorHTML.includes('<script')
    && !pasteSafety.previewHTML.includes('<img') && !pasteSafety.previewHTML.includes('<script') && !pasteSafety.previewHTML.includes('onerror'),
    JSON.stringify({ xss: pasteSafety.xss, editor: pasteSafety.editorText.slice(-60) }))

  // 载入示例版式：确认后编辑器 DOM 与预览必须一起重置（不能只改预览不改编辑器）
  await desktop.getByRole('button', { name: '载入示例版式', exact: true }).click()
  const resetConfirm = desktop.locator('.dialog-panel')
  await resetConfirm.waitFor({ timeout: 5000 })
  check('载入示例版式先弹出确认框并说明会丢失未保存修改', normalized(await resetConfirm.innerText()).includes('未保存的修改会丢失'))
  await resetConfirm.getByRole('button', { name: '确认', exact: true }).click()
  await desktop.waitForFunction((n) => {
    const m = document.body.innerText.match(/已插入\s*(\d+)\s*个账单字段/)
    const editor = document.querySelector('.editor-body')
    const preview = document.querySelector('.bill-template-receipt')
    return !!m && Number(m[1]) === n && !!editor && editor.innerHTML.includes('data-field="property_name"')
      && !editor.innerText.includes('固定备注：请按时交租') && !editor.innerText.includes('安全粘贴内容')
      && !!preview && preview.innerText.includes('幸福花园公寓') && !preview.innerText.includes('固定备注：请按时交租')
  }, starterCount, { timeout: 5000 })
  const afterReset = await desktop.evaluate(() => ({
    editorHTML: document.querySelector('.editor-body')?.innerHTML || '',
    editorText: document.querySelector('.editor-body')?.innerText || '',
    previewText: document.querySelector('.bill-template-receipt')?.innerText || '',
  }))
  check('确认载入示例版式后编辑器 DOM 与实时预览同步重置', afterReset.editorHTML.includes('data-field="items_table"') && !afterReset.editorHTML.includes('data-field="tenant_phone"') && !afterReset.previewText.includes('固定备注：请按时交租'))

  // 手动清空正文（contenteditable 会残留 <br>）：保存必须拦截；空白状态下载入示例版式应直接恢复、不再弹确认
  await desktop.locator('.editor-body').click()
  await desktop.keyboard.press('Meta+A')
  await desktop.keyboard.press('Backspace')
  await desktop.waitForTimeout(200)
  const blankState = await desktop.evaluate(() => ({
    html: document.querySelector('.editor-body')?.innerHTML || '',
    text: (document.querySelector('.editor-body')?.innerText || '').trim(),
  }))
  await desktop.getByRole('button', { name: '保存模板', exact: true }).click()
  await desktop.locator('p.text-destructive').filter({ hasText: '模板正文不能为空' }).waitFor({ timeout: 5000 })
  check('清空正文后保存（含 contenteditable 残留 br）被拦截并提示', desktop.url().endsWith('/admin/bill-templates/new') && blankState.text === '', JSON.stringify(blankState))
  await desktop.getByRole('button', { name: '载入示例版式', exact: true }).click()
  await desktop.waitForFunction((n) => {
    const m = document.body.innerText.match(/已插入\s*(\d+)\s*个账单字段/)
    const editor = document.querySelector('.editor-body')
    return !!m && Number(m[1]) === n && !!editor && editor.innerHTML.includes('data-field="property_name"')
      && !document.querySelector('.dialog-panel')
  }, starterCount, { timeout: 5000 })
  check('正文为空时载入示例版式直接恢复并清掉错误提示', !(await desktop.locator('p.text-destructive').filter({ hasText: '模板正文不能为空' }).isVisible().catch(() => false)))

  // 重置后重新追加固定文案（含普通【】）、粘贴安全内容和租户电话字段，作为最终保存的模板
  await desktop.locator('.editor-body').evaluate((el) => {
    el.focus()
    const range = document.createRange()
    range.selectNodeContents(el)
    range.collapse(false)
    const sel = window.getSelection()
    sel.removeAllRanges()
    sel.addRange(range)
  })
  await desktop.keyboard.press('Enter')
  await desktop.keyboard.insertText('固定备注：请按时交租【手写方括号原样保留】')
  await desktop.getByRole('button', { name: '租户电话', exact: true }).click()
  await desktop.waitForFunction((n) => {
    const m = document.body.innerText.match(/已插入\s*(\d+)\s*个账单字段/)
    return m && Number(m[1]) === n
  }, starterCount + 1, { timeout: 5000 })
  const editedHTML2 = await desktop.locator('.editor-body').innerHTML()
  check('重置后重新编辑模板正文与字段正常', editedHTML2.includes('data-field="tenant_phone"') && editedHTML2.includes('固定备注：请按时交租【手写方括号原样保留】'))
  await desktop.waitForFunction(() => {
    const t = document.querySelector('.bill-template-receipt')?.innerText || ''
    return t.includes('固定备注：请按时交租【手写方括号原样保留】') && t.includes('138****5678')
  }, null, { timeout: 5000 })

  // 字段全面性：至少 100 个字段、按 9 组展示、支持搜索过滤，新增的已收/欠缴表与计算过程可插入并渲染
  const fieldPanel = desktop.locator('aside.surface')
  const asideText = normalized(await fieldPanel.innerText())
  const fieldCountMatch = asideText.match(/可用字段清单（共\s*(\d+)\s*个/)
  const fieldCount = fieldCountMatch ? Number(fieldCountMatch[1]) : 0
  check('账单字段清单全面（不少于 100 个字段）', fieldCount >= 100, `count=${fieldCount}`)
  const groupCount = await fieldPanel.locator('h3').count()
  check('账单字段按九组分类展示', groupCount >= 9, `groups=${groupCount}`)
  const search = desktop.locator('#bill-template-field-search')
  await search.fill('谷电费')
  const searchFiltered = await desktop.evaluate(() => {
    const visible = [...document.querySelectorAll('aside.surface button.field-chip')].filter((el) => el.offsetParent !== null).map((el) => el.innerText.trim())
    return { visible, label: document.querySelector('aside.surface')?.innerText || '' }
  })
  check('字段面板支持关键词搜索过滤', searchFiltered.visible.includes('谷电费') && searchFiltered.visible.length <= 2 && /匹配\s*\d+\s*个/.test(searchFiltered.label), JSON.stringify(searchFiltered.visible.slice(0, 4)))
  await search.fill('')
  await desktop.getByRole('button', { name: '费用明细表（含已收/欠缴）', exact: true }).click()
  await desktop.getByRole('button', { name: '水费计算过程', exact: true }).click()
  await desktop.waitForTimeout(600)
  const expandedState = await desktop.evaluate(() => {
    const m = document.body.innerText.match(/已插入\s*(\d+)\s*个账单字段/)
    return {
      headerCount: m ? Number(m[1]) : 0,
      domCount: document.querySelectorAll('.editor-body .bill-field[data-field], .editor-body .bill-table[data-field]').length,
      keys: [...document.querySelectorAll('.editor-body [data-field]')].map((el) => el.getAttribute('data-field')),
    }
  })
  check('插入字段后占位计数同步更新', expandedState.headerCount === starterCount + 3 && expandedState.domCount === starterCount + 3, JSON.stringify(expandedState))
  const expandedHTML = await desktop.locator('.editor-body').innerHTML()
  check('新增全面字段可插入正文（已收/欠缴表与水费计算过程）', expandedHTML.includes('data-field="items_paid_table"') && expandedHTML.includes('data-field="water_calc"'))
  await desktop.waitForTimeout(800)
  const previewExpanded = normalized(await desktop.locator('.bill-template-receipt').innerText())
  check('新增字段在实时预览中正确套用示例数据',
    previewExpanded.includes('已收金额（元）') && previewExpanded.includes('欠缴金额（元）')
    && previewExpanded.includes('10.00 吨 × 4.50 元/吨 = 45.00 元')
    && previewExpanded.includes('500.00') && previewExpanded.includes('1,000.00') && previewExpanded.includes('682.00'),
    previewExpanded.slice(-520))
  await desktop.evaluate(() => window.scrollTo(0, 0))
  await desktop.waitForTimeout(200)
  await desktop.screenshot({ path: path.join(OUT, '02-template-editor-desktop.png') })
  await desktop.locator('.bill-template-receipt').scrollIntoViewIfNeeded()
  await desktop.waitForTimeout(200)
  await desktop.screenshot({ path: path.join(OUT, '02b-preview-expanded-desktop.png') })

  // 空格 / 下划线 / 换行：直接键入与粘贴纯文本都要在实时预览、复制文本与导出 TXT 中保留。
  await desktop.locator('.editor-body').evaluate((el) => {
    el.focus()
    const range = document.createRange()
    range.selectNodeContents(el)
    range.collapse(false)
    const sel = window.getSelection()
    sel.removeAllRanges()
    sel.addRange(range)
  })
  await desktop.keyboard.press('Enter')
  await desktop.keyboard.type('空格  两个____下划线')
  await desktop.keyboard.press('Enter')
  await desktop.evaluate(() => {
    const el = document.querySelector('.editor-body')
    const dt = new DataTransfer()
    dt.setData('text/plain', '粘贴  空格\n\n____粘贴下划线____')
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }))
  })
  await desktop.waitForTimeout(400)
  const spacingState = await desktop.evaluate(() => ({
    editorHTML: document.querySelector('.editor-body')?.innerHTML || '',
    previewText: (document.querySelector('.bill-template-receipt')?.innerText || '').replace(/\u00a0/g, ' '),
  }))
  check('直接输入与粘贴的空格、下划线、换行在编辑器和实时预览中保留',
    /空格&nbsp; 两个____下划线/.test(spacingState.editorHTML)
    && spacingState.previewText.includes('空格  两个____下划线')
    && spacingState.previewText.includes('粘贴  空格\n\n____粘贴下划线____'),
    JSON.stringify(spacingState.previewText.slice(-120)))

  await desktop.getByRole('button', { name: '保存模板', exact: true }).click()
  await desktop.waitForURL('**/admin/bill-templates', { timeout: 10000 })
  await desktop.locator('article').first().waitFor({ timeout: 10000 })
  await waitText(desktop, '房东专用收据')
  await desktop.waitForTimeout(350)
  const list1 = await templateListViaApi()
  const items1 = list1.items || []
  templateId = Number(items1[0]?.id || 0)
  check('保存后模板列表出现新模板且为默认模板', items1.length === 1 && items1[0].name === '房东专用收据' && items1[0].is_default === true, JSON.stringify(items1))
  const detail1 = await api('GET', `/api/rental/bill-templates/${templateId}?ledger_id=${ledgerId}`, undefined, token)
  check('保存的正文包含字段占位与固定文案（含普通【】）', detail1.content.includes('data-field="tenant_phone"') && detail1.content.includes('固定备注：请按时交租【手写方括号原样保留】') && detail1.content.includes('data-field="items_paid_table"') && detail1.content.includes('data-field="water_calc"'))
  await desktop.screenshot({ path: path.join(OUT, '03-templates-list-desktop.png') })

  // 已保存模板在列表直接点「预览」看渲染效果（示例账单数据），不必进入编辑页
  const previewCard = desktop.locator('article').filter({ has: desktop.locator('h3', { hasText: /^房东专用收据$/ }) })
  await previewCard.getByRole('button', { name: '预览', exact: true }).click()
  const listPreviewModal = desktop.locator('.modal-panel')
  await listPreviewModal.waitFor({ timeout: 10000 })
  await listPreviewModal.locator('.bill-template-receipt').waitFor({ timeout: 10000 })
  const listPreviewText = normalized(await listPreviewModal.innerText())
  check('模板列表可打开预览弹窗看已保存模板效果（套用示例账单）',
    (await listPreviewModal.locator('h3').first().innerText()).includes('模板预览 · 房东专用收据')
      && listPreviewText.includes('示例账单数据')
      && listPreviewText.includes('固定备注：请按时交租【手写方括号原样保留】')
      && listPreviewText.includes('幸福花园公寓') && listPreviewText.includes('张三')
      && listPreviewText.includes('10.00 吨 × 4.50 元/吨 = 45.00 元'),
    listPreviewText.slice(0, 600))
  await desktop.screenshot({ path: path.join(OUT, '03a-template-preview-desktop.png') })
  await listPreviewModal.getByRole('button', { name: '关闭', exact: true }).click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 5000 })

  // 跨台账隔离（API 层验证：另一台账访问该模板按 404）
  const crossRes = await fetch(`${BASE}/api/rental/bill-templates/${templateId}?ledger_id=${otherLedgerId}`, { headers: { Authorization: 'Bearer ' + token } })
  check('其他台账不能读取本台账账单模板', crossRes.status === 404 || crossRes.status === 403, `status=${crossRes.status}`)

  // ---------- 3. 复制 → 设为默认 → 取消/切换默认 → 删除 ----------
  await desktop.locator('article').filter({ hasText: '房东专用收据' }).getByRole('button', { name: '复制', exact: true }).click()
  await desktop.waitForURL(/\/admin\/bill-templates\/\d+$/, { timeout: 10000 })
  await desktop.waitForFunction(() => document.querySelector('#bill-template-name')?.value === '房东专用收据（副本）', null, { timeout: 10000 })
  copyId = Number(desktop.url().split('/').pop())
  const copyDefault = await desktop.getByLabel('设为当前台账的默认模板').isChecked()
  check('复制模板自动命名且不继承默认标记', copyId > 0 && copyId !== templateId && copyDefault === false, `copyId=${copyId}`)
  // 同名保存应被拒绝并把原因显示在表单上，不能静默失败
  await desktop.locator('#bill-template-name').fill('房东专用收据')
  await desktop.getByRole('button', { name: '保存模板', exact: true }).click()
  await desktop.locator('p.text-destructive').filter({ hasText: '同名' }).waitFor({ timeout: 10000 })
  check('模板改名与已有模板重名时留在编辑器并提示原因', desktop.url().includes(`/admin/bill-templates/${copyId}`) && normalized(await desktop.locator('p.text-destructive').first().innerText()).includes('同名'))
  await desktop.locator('#bill-template-name').fill('房东专用收据-简版')
  await desktop.getByRole('button', { name: '保存模板', exact: true }).click()
  await desktop.waitForURL('**/admin/bill-templates', { timeout: 10000 })
  await desktop.locator('article').filter({ hasText: '房东专用收据-简版' }).waitFor({ timeout: 10000 })

  const copyCard = desktop.locator('article').filter({ hasText: '房东专用收据-简版' })
  await copyCard.getByRole('button', { name: '设为默认', exact: true }).click()
  await desktop.waitForFunction(() => {
    const card = [...document.querySelectorAll('article')].find((el) => el.innerText.includes('房东专用收据-简版'))
    return !!card && card.innerText.includes('默认模板')
  }, null, { timeout: 10000 })
  const afterSetDefault = await templateListViaApi()
  const defaultIds = (afterSetDefault.items || []).filter((t) => t.is_default).map((t) => t.id)
  check('切换默认模板后同台账仅保留一个默认', defaultIds.length === 1 && defaultIds[0] === copyId, JSON.stringify(afterSetDefault.items))

  // 用精确文本匹配卡片标题，避免把副本也算进来
  const originalCardExact = desktop.locator('article').filter({ has: desktop.locator('h3', { hasText: /^房东专用收据$/ }) })
  await originalCardExact.getByRole('button', { name: '设为默认', exact: true }).click()
  await desktop.waitForFunction(() => {
    const card = [...document.querySelectorAll('article')].find((el) => el.querySelector('h3')?.innerText.trim() === '房东专用收据')
    return !!card && card.innerText.includes('默认模板')
  }, null, { timeout: 10000 })
  const afterRestore = await templateListViaApi()
  check('默认模板可切回原模板', (afterRestore.items || []).filter((t) => t.is_default).map((t) => t.id).join(',') === String(templateId))

  await copyCard.getByRole('button', { name: '删除', exact: true }).click()
  const confirm = desktop.locator('.dialog-panel')
  await confirm.waitFor({ timeout: 5000 })
  check('删除模板弹出美化确认框并说明不影响账单', normalized(await confirm.innerText()).includes('删除账单模板') && normalized(await confirm.innerText()).includes('不影响已生成的账单'))
  await confirm.getByRole('button', { name: '确认', exact: true }).click()
  await desktop.waitForFunction(() => document.querySelectorAll('article').length === 1, null, { timeout: 10000 })
  const afterDelete = await templateListViaApi()
  check('删除后模板列表只剩原模板', (afterDelete.items || []).length === 1 && afterDelete.items[0].id === templateId, JSON.stringify(afterDelete.items))

  // 创建第二份自定义模板（B 版），用于验证自定义模板 A→B 互切后预览与打印暂存区同步更新
  const templateB = await api('POST', `/api/rental/bill-templates?ledger_id=${ledgerId}`, {
    name: 'B版对比模板',
    description: '仅用于模板切换回归验证',
    content: '<p>B版专属标记</p><p>固定备注：请按时交租</p>',
    is_default: false,
  }, token)
  templateBId = Number(templateB?.id || 0)
  check('创建第二份自定义模板用于切换验证', templateBId > 0 && templateBId !== templateId)

  // ---------- 4. 单据弹窗套用模板：默认选中、自定义模板互切、切换系统默认、复制文本、导出 TXT、保存 PDF ----------
  await desktop.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded' })
  await waitText(desktop, '抄表账单')
  await dismissExtraModals(desktop)
  await desktop.waitForFunction((roomNo) => document.body.innerText.includes(roomNo), fixtureA.room.room_no, { timeout: 15000 })
  const rowA = desktop.locator('table tbody tr').filter({ hasText: fixtureA.room.room_no }).first()
  await rowA.getByRole('button', { name: '单据', exact: true }).click()
  const receiptModal = desktop.locator('.modal-panel')
  await receiptModal.waitFor({ timeout: 10000 })
  await receiptModal.locator('#receipt-template-select').waitFor({ timeout: 10000 })
  await desktop.waitForFunction((id) => document.querySelector('#receipt-template-select')?.value === String(id), templateId, { timeout: 10000 })
  await receiptModal.locator('.bill-template-receipt').waitFor({ timeout: 15000 })
  const receiptText = normalized(await receiptModal.locator('.bill-template-receipt').innerText())
  check('打开收费单据默认套用默认模板并带入当前账单数据',
    receiptText.includes(fixtureA.room.room_no)
    && receiptText.includes(fixtureA.tenant.name)
    && receiptText.includes('310.00')
    && receiptText.includes('叁佰壹拾元整')
    && receiptText.includes('固定备注：请按时交租'),
    receiptText.slice(0, 360))
  const stageHasTemplate = await desktop.evaluate(() => !!document.querySelector('.bill-pdf-stage .bill-template-receipt'))
  check('单张 PDF 隐藏渲染台同步使用自定义模板', stageHasTemplate)
  await desktop.waitForFunction(() => !!document.querySelector('#print-root .bill-template-receipt'), null, { timeout: 5000 })
  check('打印暂存区（Ctrl+P / 打印按钮）同步使用自定义模板', true)
  await desktop.waitForTimeout(450)
  await desktop.screenshot({ path: path.join(OUT, '04-receipt-template-desktop.png') })

  // 自定义模板 A → B：预览、隐藏 PDF 渲染台与打印暂存区都必须换成 B
  await receiptModal.locator('#receipt-template-select').selectOption(String(templateBId))
  await desktop.waitForFunction(() => {
    const modal = document.querySelector('.modal-panel')
    return (modal?.querySelector('.bill-template-receipt')?.innerText || '').includes('B版专属标记')
  }, null, { timeout: 10000 })
  await desktop.waitForFunction(() => {
    const stage = document.querySelector('.bill-pdf-stage .bill-template-receipt')
    const staged = document.querySelector('#print-root .bill-template-receipt')
    return (stage?.innerText || '').includes('B版专属标记') && (staged?.innerText || '').includes('B版专属标记')
  }, null, { timeout: 5000 })
  const receiptPrintB = await desktop.evaluate(() => document.querySelector('#print-root')?.innerText || '')
  check('单张单据自定义模板 A→B 切换后打印暂存区同步为 B 模板', receiptPrintB.includes('B版专属标记') && !receiptPrintB.includes('已收金额（元）'), receiptPrintB.slice(0, 100))

  // 真正切到打印媒体查询：只显示 #print-root，且打印内容为 B 模板（不把弹窗/页面印出来）
  await desktop.emulateMedia({ media: 'print' })
  const printMediaState = await desktop.evaluate(() => {
    const root = document.getElementById('print-root')
    const visibleBodyChildren = [...document.body.children].filter((el) => el.id !== 'print-root' && getComputedStyle(el).display !== 'none').length
    return {
      bodyFlag: document.body.classList.contains('print-stage-active'),
      rootDisplay: root ? getComputedStyle(root).display : '',
      visibleBodyChildren,
      rootText: root?.innerText || '',
    }
  })
  await desktop.emulateMedia({ media: 'screen' })
  check('打印媒体下仅输出打印暂存区，内容为当前 B 模板',
    printMediaState.bodyFlag && printMediaState.rootDisplay === 'block' && printMediaState.visibleBodyChildren === 0
    && printMediaState.rootText.includes('B版专属标记') && !printMediaState.rootText.includes('已收金额（元）'),
    JSON.stringify({ flag: printMediaState.bodyFlag, display: printMediaState.rootDisplay, others: printMediaState.visibleBodyChildren }))

  // 切换回系统默认收费单据
  await receiptModal.locator('#receipt-template-select').selectOption('0')
  await desktop.waitForFunction(() => !document.querySelector('.bill-template-receipt'), null, { timeout: 5000 })
  check('单据弹窗可随时切回系统默认收费单据', await receiptModal.locator('.receipt').count() > 0 && !normalized(await receiptModal.innerText()).includes('固定备注：请按时交租'))
  // 再切回自定义模板 A，打印暂存区也要同步回 A
  await receiptModal.locator('#receipt-template-select').selectOption(String(templateId))
  await receiptModal.locator('.bill-template-receipt').waitFor({ timeout: 10000 })
  check('切回自定义模板后重新加载模板正文', normalized(await receiptModal.locator('.bill-template-receipt').innerText()).includes('固定备注：请按时交租'))
  await desktop.waitForFunction(() => {
    const staged = document.querySelector('#print-root .bill-template-receipt')
    return !!staged && staged.innerText.includes('固定备注：请按时交租') && !staged.innerText.includes('B版专属标记')
  }, null, { timeout: 5000 })
  check('切回模板 A 后打印暂存区同步还原', true)

  await receiptModal.getByRole('button', { name: '📋 复制文本', exact: true }).click()
  await desktop.waitForTimeout(400)
  const clipboardText = await desktop.evaluate(() => navigator.clipboard.readText().catch(() => ''))
  check('复制文本按自定义模板输出真实账单内容',
    clipboardText.includes(fixtureA.room.room_no) && clipboardText.includes(fixtureA.tenant.name) && clipboardText.includes('固定备注：请按时交租') && clipboardText.includes('310.00')
    && clipboardText.includes('空格  两个____下划线') && clipboardText.includes('粘贴  空格\n\n____粘贴下划线____'),
    clipboardText.slice(0, 260))

  const txtBtn = receiptModal.getByRole('button', { name: '⬇ 导出 TXT', exact: true })
  await txtBtn.waitFor({ state: 'visible', timeout: 10000 })
  for (let i = 0; i < 40; i++) { if (!(await txtBtn.isDisabled().catch(() => true))) break; await desktop.waitForTimeout(200) }
  const txtDownloadPromise = desktop.waitForEvent('download', { timeout: 20000 })
  await txtBtn.click()
  const txtDownload = await txtDownloadPromise
  const txtContent = await saveDownload(txtDownload, 'receipt-export.txt')
  check('导出 TXT 按自定义模板输出', txtDownload.suggestedFilename().endsWith('.txt') && txtContent.includes('固定备注：请按时交租') && txtContent.includes(fixtureA.room.room_no) && txtContent.includes('310.00')
    && txtContent.includes('空格  两个____下划线') && txtContent.includes('粘贴  空格\n\n____粘贴下划线____'))

  const singlePdfPromise = desktop.waitForEvent('download', { timeout: 60000 })
  await receiptModal.getByRole('button', { name: '⬇ 保存 PDF', exact: true }).click()
  const singlePdfDownload = await singlePdfPromise
  const singlePdfPath = path.join(OUT, 'receipt-bill.pdf')
  await singlePdfDownload.saveAs(singlePdfPath)
  const singlePdfBuf = await readFile(singlePdfPath)
  check('单张「保存 PDF」按自定义模板生成有效 PDF', singlePdfDownload.suggestedFilename().endsWith('.pdf') && singlePdfBuf.subarray(0, 5).toString() === '%PDF-' && singlePdfBuf.length > 5000,
    `${singlePdfDownload.suggestedFilename()} ${singlePdfBuf.length} bytes`)
  await receiptModal.locator('button.btn-ghost').filter({ hasText: /^关闭$/ }).click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 5000 })
  const afterReceiptClose = await desktop.evaluate(() => ({
    active: document.body.classList.contains('print-stage-active'),
    pages: document.querySelectorAll('#print-root .print-page').length,
  }))
  check('关闭单据弹窗后打印暂存区清空、不残留旧单据克隆', !afterReceiptClose.active && afterReceiptClose.pages === 0, JSON.stringify(afterReceiptClose))

  // ---------- 5. 批量打印：选中模板、预览两张、切换样式、导出全部文本 ----------
  await desktop.getByRole('button', { name: '打印单据', exact: true }).first().click()
  const batchModal = desktop.locator('.modal-panel')
  await batchModal.waitFor({ timeout: 10000 })
  await batchModal.locator('#batch-template-select').waitFor({ timeout: 10000 })
  await desktop.waitForFunction((id) => document.querySelector('#batch-template-select')?.value === String(id), templateId, { timeout: 10000 })
  check('批量打印弹窗默认选中默认模板', true)
  await batchModal.getByRole('button', { name: '查询预览', exact: true }).click()
  await batchModal.getByText('共').first().waitFor({ timeout: 15000 })
  await desktop.waitForFunction(() => /共\s*2\s*张单据/.test(document.querySelector('.modal-panel')?.innerText || ''), null, { timeout: 15000 })
  await batchModal.getByRole('button', { name: '开始打印', exact: true }).click()
  const overlay = desktop.locator('.batch-print')
  await overlay.waitFor({ timeout: 10000 })
  await desktop.waitForFunction(() => document.querySelectorAll('.batch-print .bill-template-receipt').length === 2, null, { timeout: 15000 })
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 5000 })
  await desktop.waitForTimeout(350)
  const overlayText = normalized(await overlay.innerText())
  check('批量打印预览两张单据均套用自定义模板',
    overlayText.includes(fixtureA.room.room_no) && overlayText.includes(fixtureB.room.room_no)
    && overlayText.includes(fixtureA.tenant.name) && overlayText.includes(fixtureB.tenant.name)
    && overlayText.includes('固定备注：请按时交租'),
    overlayText.slice(0, 240))
  await desktop.waitForFunction(() => document.querySelectorAll('#print-root .bill-template-receipt').length === 2, null, { timeout: 5000 })
  check('批量打印暂存区两张单据都使用自定义模板', true)
  await desktop.screenshot({ path: path.join(OUT, '05-batch-print-template-desktop.png') })

  // 批量打印层自定义模板 A→B：预览两张与打印暂存两张都必须一起换成 B
  await overlay.locator('select[aria-label="批量打印模板"]').selectOption(String(templateBId))
  await desktop.waitForFunction(() => {
    const nodes = [...document.querySelectorAll('.batch-print .bill-template-receipt')]
    return nodes.length === 2 && nodes.every((n) => n.innerText.includes('B版专属标记'))
  }, null, { timeout: 10000 })
  await desktop.waitForFunction(() => {
    const nodes = [...document.querySelectorAll('#print-root .bill-template-receipt')]
    return nodes.length === 2 && nodes.every((n) => n.innerText.includes('B版专属标记'))
  }, null, { timeout: 5000 })
  check('批量打印层自定义模板 A→B 切换后两张打印暂存同步为 B 模板', true)

  // 页面内直接切回系统默认，再切回模板
  await overlay.locator('select[aria-label="批量打印模板"]').selectOption('0')
  await desktop.waitForFunction(() => document.querySelectorAll('.batch-print .bill-template-receipt').length === 0 && document.querySelectorAll('.batch-print .receipt').length === 2, null, { timeout: 10000 })
  check('批量打印层可即时切换回系统默认收费单据', true)
  await overlay.locator('select[aria-label="批量打印模板"]').selectOption(String(templateId))
  await desktop.waitForFunction(() => document.querySelectorAll('.batch-print .bill-template-receipt').length === 2, null, { timeout: 10000 })
  await desktop.waitForFunction(() => {
    const nodes = [...document.querySelectorAll('#print-root .bill-template-receipt')]
    return nodes.length === 2 && nodes.every((n) => !n.innerText.includes('B版专属标记') && n.innerText.includes('固定备注：请按时交租'))
  }, null, { timeout: 5000 })
  check('批量打印切回模板 A 后打印暂存同步还原', true)
  const batchTxtPromise = desktop.waitForEvent('download', { timeout: 15000 })
  await overlay.getByRole('button', { name: '⬇ 导出全部文本', exact: true }).click()
  const batchTxtDownload = await batchTxtPromise
  const batchTxt = await saveDownload(batchTxtDownload, 'batch-receipt.txt')
  check('导出全部文本按自定义模板输出两张单据',
    batchTxt.includes(fixtureA.room.room_no) && batchTxt.includes(fixtureB.room.room_no) && batchTxt.includes('固定备注：请按时交租')
    && (batchTxt.match(/固定备注：请按时交租/g) || []).length === 2)
  await overlay.getByRole('button', { name: '关闭', exact: true }).click()
  await desktop.waitForFunction(() => !document.querySelector('.batch-print'), null, { timeout: 5000 })
  await api('DELETE', `/api/rental/bill-templates/${templateBId}?ledger_id=${ledgerId}`, undefined, token)
  templateBId = 0

  // ---------- 6. 批量 PDF：套用模板生成 ZIP ----------
  const checkboxes = desktop.locator('table tbody input[type=checkbox]')
  const cbCount = await checkboxes.count()
  check('账单列表可勾选两张验收账单', cbCount >= 2)
  for (const i of [0, 1]) await checkboxes.nth(i).check()
  await desktop.getByRole('button', { name: /生成 PDF（2）/, exact: false }).first().click()
  const pdfModal = desktop.locator('.modal-panel')
  await pdfModal.waitFor({ timeout: 10000 })
  await waitText(desktop, '批量生成账单 PDF')
  await pdfModal.locator('#bill-pdf-template-select').waitFor({ timeout: 10000 })
  await desktop.waitForFunction((id) => {
    const sel = document.querySelector('#bill-pdf-template-select')
    return !!sel && sel.value === String(id) && !sel.disabled
  }, templateId, { timeout: 15000 })
  const zipPromise = desktop.waitForEvent('download', { timeout: 180000 })
  await pdfModal.getByRole('button', { name: '生成并下载 ZIP', exact: true }).click()
  const zipDownload = await zipPromise
  const zipPath = path.join(OUT, 'batch-bill-pdf.zip')
  await zipDownload.saveAs(zipPath)
  const zipBuf = await readFile(zipPath)
  check('批量 PDF 按自定义模板生成 ZIP 且有效',
    zipBuf.subarray(0, 2).toString() === 'PK' && zipBuf.toString('latin1').includes('.pdf'),
    `${zipDownload.suggestedFilename()} ${zipBuf.length} bytes`)
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 10000 })

  // 不存在的模板详情：应给出友好错误与返回入口，不白屏
  await desktop.goto(BASE + '/admin/bill-templates/999999999', { waitUntil: 'domcontentloaded' })
  await waitText(desktop, '模板不存在或已被删除')
  check('打开不存在/已删除的模板显示友好错误与返回模板列表入口',
    await desktop.getByRole('button', { name: '返回模板列表', exact: true }).first().isVisible()
    && await desktop.getByRole('button', { name: '重试', exact: true }).isVisible())
  await desktop.screenshot({ path: path.join(OUT, '09-template-not-found-desktop.png') })

  // ---------- 7. 手机端 375×667：模板列表 / 编辑器 / 抄表账单单据弹窗 ----------
  await mobile.goto(BASE + '/admin/bill-templates', { waitUntil: 'domcontentloaded' })
  await waitText(mobile, '房东专用收据')
  await dismissExtraModals(mobile)
  const mListOverflow = await mobile.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('手机端模板列表无横向溢出', mListOverflow.sw <= mListOverflow.cw + 1, JSON.stringify(mListOverflow))
  check('手机端模板列表新建按钮可见', await mobile.getByRole('button', { name: '新建模板', exact: true }).isVisible())
  await mobile.screenshot({ path: path.join(OUT, '06-templates-list-mobile.png') })

  const mPreviewCard = mobile.locator('article').filter({ has: mobile.locator('h3', { hasText: /^房东专用收据$/ }) })
  await mPreviewCard.getByRole('button', { name: '预览', exact: true }).click()
  const mPreviewModal = mobile.locator('.modal-panel')
  await mPreviewModal.waitFor({ timeout: 10000 })
  await mPreviewModal.locator('.bill-template-receipt').waitFor({ timeout: 10000 })
  await mobile.waitForTimeout(300)
  const mPreviewInfo = await mobile.evaluate(() => {
    const panel = document.querySelector('.modal-panel')
    return {
      sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth,
      panelSw: panel?.scrollWidth || 0, panelCw: panel?.clientWidth || 0,
      text: document.querySelector('.modal-panel .bill-template-receipt')?.innerText || '',
      rect: panel ? panel.getBoundingClientRect().toJSON() : null,
    }
  })
  check('手机端模板列表预览弹窗显示模板效果且无溢出',
    mPreviewInfo.text.includes('固定备注：请按时交租【手写方括号原样保留】') && mPreviewInfo.text.includes('幸福花园公寓')
      && mPreviewInfo.sw <= mPreviewInfo.cw + 1 && mPreviewInfo.panelSw <= mPreviewInfo.panelCw + 1
      && !!mPreviewInfo.rect && mPreviewInfo.rect.left >= 0 && mPreviewInfo.rect.right <= 375,
    JSON.stringify({ sw: mPreviewInfo.sw, cw: mPreviewInfo.cw, panelSw: mPreviewInfo.panelSw, panelCw: mPreviewInfo.panelCw, rect: mPreviewInfo.rect }))
  await mobile.screenshot({ path: path.join(OUT, '06b-template-preview-mobile.png') })
  await mPreviewModal.getByRole('button', { name: '关闭', exact: true }).click()
  await mobile.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 5000 })

  await mobile.getByRole('button', { name: '编辑', exact: true }).first().click()
  await mobile.waitForURL(/\/admin\/bill-templates\/\d+$/, { timeout: 10000 })
  await mobile.locator('#bill-template-name').waitFor({ timeout: 10000 })
  await waitText(mobile, '实时预览')
  await mobile.evaluate(() => window.scrollTo(0, 0))
  await mobile.waitForTimeout(500)
  const mEditor = await mobile.evaluate(() => {
    const name = document.querySelector('#bill-template-name')
    const desc = document.querySelector('#bill-template-desc')
    const fieldSearch = document.querySelector('#bill-template-field-search')
    const rect = (el) => el ? el.getBoundingClientRect().toJSON() : null
    return {
      sw: document.documentElement.scrollWidth,
      cw: document.documentElement.clientWidth,
      nameFont: name ? parseFloat(getComputedStyle(name).fontSize) : 0,
      descFont: desc ? parseFloat(getComputedStyle(desc).fontSize) : 0,
      fieldSearchFont: fieldSearch ? parseFloat(getComputedStyle(fieldSearch).fontSize) : 0,
      nameRect: rect(name),
      editorVisible: !!document.querySelector('.editor-body'),
      previewVisible: !!document.querySelector('.bill-template-receipt'),
      previewText: document.querySelector('.bill-template-receipt')?.innerText || '',
    }
  })
  check('手机端模板编辑器无横向溢出', mEditor.sw <= mEditor.cw + 1, JSON.stringify({ sw: mEditor.sw, cw: mEditor.cw }))
  check('手机端模板名称/说明/字段搜索输入框字号不小于 16px', mEditor.nameFont >= 16 && mEditor.descFont >= 16 && mEditor.fieldSearchFont >= 16, JSON.stringify({ nameFont: mEditor.nameFont, descFont: mEditor.descFont, fieldSearchFont: mEditor.fieldSearchFont }))
  check('手机端模板编辑器与实时预览可见', mEditor.editorVisible && mEditor.previewVisible && mEditor.previewText.includes('固定备注：请按时交租'))
  check('手机端模板名称输入框完整落在视口内', mEditor.nameRect && mEditor.nameRect.left >= 0 && mEditor.nameRect.right <= 375, JSON.stringify(mEditor.nameRect))
  await mobile.screenshot({ path: path.join(OUT, '07-template-editor-mobile.png') })
  await mobile.locator('#bill-template-field-search').scrollIntoViewIfNeeded()
  await mobile.waitForTimeout(200)
  await mobile.screenshot({ path: path.join(OUT, '07b-template-fields-mobile.png') })

  await mobile.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded' })
  await waitText(mobile, '抄表账单')
  await dismissExtraModals(mobile)
  await mobile.waitForFunction((roomNo) => document.body.innerText.includes(roomNo), fixtureA.room.room_no, { timeout: 15000 })
  const mBillsOverflow = await mobile.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('手机端抄表账单页无横向溢出', mBillsOverflow.sw <= mBillsOverflow.cw + 1, JSON.stringify(mBillsOverflow))
  const mReceiptBtn = mobile.locator('button:visible').filter({ hasText: /^单据$/ }).first()
  await mReceiptBtn.click()
  const mModal = mobile.locator('.modal-panel')
  await mModal.waitFor({ timeout: 10000 })
  await mModal.locator('.bill-template-receipt').waitFor({ timeout: 15000 })
  await mobile.waitForTimeout(500)
  const mReceipt = await mobile.evaluate(() => {
    const panel = document.querySelector('.modal-panel')
    const select = panel?.querySelector('#receipt-template-select')
    const receipt = panel?.querySelector('.bill-template-receipt')
    return {
      panelSw: panel?.scrollWidth || 0,
      panelCw: panel?.clientWidth || 0,
      docSw: document.documentElement.scrollWidth,
      docCw: document.documentElement.clientWidth,
      selectFont: select ? parseFloat(getComputedStyle(select).fontSize) : 0,
      receiptText: receipt?.innerText || '',
      receiptSw: receipt?.scrollWidth || 0,
      receiptCw: receipt?.clientWidth || 0,
    }
  })
  const mReceiptText = normalized(mReceipt.receiptText)
  check('手机端单据弹窗套用自定义模板并带入真实账单',
    mReceiptText.includes('固定备注：请按时交租') && mReceiptText.includes('310.00')
    && (mReceiptText.includes(fixtureA.room.room_no) && mReceiptText.includes(fixtureA.tenant.name)
      || mReceiptText.includes(fixtureB.room.room_no) && mReceiptText.includes(fixtureB.tenant.name)),
    mReceiptText.slice(0, 260))
  check('手机端单据弹窗无横向溢出', mReceipt.panelSw <= mReceipt.panelCw + 1 && mReceipt.docSw <= mReceipt.docCw + 1 && mReceipt.receiptSw <= mReceipt.receiptCw + 1,
    JSON.stringify({ panelSw: mReceipt.panelSw, panelCw: mReceipt.panelCw, docSw: mReceipt.docSw, docCw: mReceipt.docCw, rsw: mReceipt.receiptSw, rcw: mReceipt.receiptCw }))
  check('手机端单据样式下拉字号不小于 16px', mReceipt.selectFont >= 16, String(mReceipt.selectFont))
  await mobile.screenshot({ path: path.join(OUT, '08-receipt-template-mobile.png') })

  check('浏览器全程无页面脚本异常', pageErrors.length === 0, pageErrors.join(' | '))
  console.log('BILL_TEMPLATE_E2E_PASS')
  allPassed = true
} catch (error) {
  console.log('BILL_TEMPLATE_E2E_FAIL', error?.stack || error)
  try { await desktop?.screenshot({ path: path.join(OUT, '99-desktop-failure.png') }) } catch {}
  try { await mobile?.screenshot({ path: path.join(OUT, '99-mobile-failure.png') }) } catch {}
  process.exitCode = 1
} finally {
  try { await desktopCtx?.close() } catch {}
  try { await mobileCtx?.close() } catch {}
  try { await browser?.close() } catch {}
  try { if (safe) await stopBrowser(safe, null) } catch {}
  for (const id of [ledgerId, otherLedgerId]) {
    if (!id) continue
    try { await api('DELETE', `/api/rental/ledgers/${id}?cascade=true`, undefined, token) } catch (error) { console.log('CLEANUP_FAILED', id, String(error).slice(0, 160)) }
  }
}
if (allPassed) process.exit(0)