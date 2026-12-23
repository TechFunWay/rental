// ledger-fee-items-e2e.mjs — 2026-12-23 新台账收费项目 seed 回归
// 真实点击：台账切换器 → 新建共同台账 → 自动切到新台账；偏好设置必须自动补齐
// 内置六项（租金/水费/电费/燃气费/卫生费/管理费），1440 与 375 均可见无溢出。
import path from 'node:path'
import { mkdir } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, login, getLedgerId, getAppVersion, startBrowser, stopBrowser, api, check } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-ledger-fee-items-20261223')
await mkdir(OUT, { recursive: true })
const version = await getAppVersion()
const token = await login()
const ledgerId0 = await getLedgerId(token)
const feeNames = ['租金', '水费', '电费', '燃气费', '卫生费', '管理费']
const run = String(Date.now()).slice(-6)
const ledgerName = '收费项回归-' + run

let safe, pw, page
let newLedgerId = 0
let completed = false
try {
  const boot = await startBrowser(20119)
  safe = boot.browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
  const ctx = await pw.newContext({ viewport: { width: 1440, height: 900 } })
  await ctx.addInitScript((d) => {
    localStorage.setItem('rental.token', d.token)
    localStorage.setItem('rental.current_ledger', String(d.ledgerId))
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    localStorage.setItem('rental.donate_supported_version', d.version)
    localStorage.setItem('rental.donate_auto_prompt_version', d.version)
    localStorage.setItem('rental.donate_banner_dismissed_version', d.version)
  }, { token, ledgerId: ledgerId0, version })
  page = await ctx.newPage()
  const pageErrors = []
  page.on('pageerror', (e) => pageErrors.push(String(e)))

  await page.goto(BASE + '/admin/settings', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction((names) => {
    const t = document.body.innerText || ''
    return t.includes('收费项目') && names.every((n) => t.includes(n))
  }, feeNames, { timeout: 20000 })
  const oldText = await page.evaluate(() => document.body.innerText)
  check('偏好设置旧台账已显示收费项目列表', feeNames.every((n) => oldText.includes(n)))
  check('当前版本号归属 0.15.x', /^0\.15\./.test(version), version)

  await page.locator('button[aria-haspopup="listbox"]').first().click()
  await page.getByRole('button', { name: /新建共同台账/ }).click()
  await page.getByPlaceholder('例如：A区合租、老家房子').fill(ledgerName)
  const postP = page.waitForResponse((r) => r.url().endsWith('/api/rental/ledgers') && r.request().method() === 'POST', { timeout: 15000 })
  await page.getByRole('button', { name: '创建台账', exact: true }).click()
  const postRes = await postP
  const postJson = await postRes.json()
  newLedgerId = Number(postJson?.data?.id || 0)
  check('通过界面新建共同台账成功', postRes.status() === 200 && postJson.code === 0 && newLedgerId > 0, JSON.stringify(postJson).slice(0, 160))

  await page.waitForFunction((d) => {
    const t = document.body.innerText || ''
    return t.includes(d.name) && d.names.every((n) => t.includes(n))
  }, { name: ledgerName, names: feeNames }, { timeout: 20000 })
  const newText = await page.evaluate(() => document.body.innerText)
  check('新台账自动切换并显示名称', newText.includes(ledgerName))
  check('新台账收费项目自动补齐内置六项', feeNames.every((n) => newText.includes(n)), feeNames.join(','))
  await page.waitForTimeout(500)
  const feeCard = page.locator('div.surface').filter({ has: page.locator('h3', { hasText: '收费项目' }) }).first()
  const rowCount = await feeCard.locator('table:visible tbody tr').count()
  const desktopLayout = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('1440 宽无横向溢出', desktopLayout.sw <= desktopLayout.cw + 1, JSON.stringify(desktopLayout))
  await feeCard.scrollIntoViewIfNeeded()
  await page.waitForTimeout(250)
  await page.screenshot({ path: path.join(OUT, 'ledger-fee-items-desktop-1440.png') })
  check('桌面端收费项目表格 6 行', rowCount === 6, String(rowCount))
  const apiFees = await api('GET', '/api/rental/fee-items?ledger_id=' + newLedgerId, undefined, token)
  check('接口返回新台账 6 个内置收费项目', Array.isArray(apiFees) && apiFees.length === 6 && apiFees.every((x) => x.built_in), JSON.stringify((apiFees || []).map((x) => x.name)))

  await page.setViewportSize({ width: 375, height: 667 })
  await page.waitForTimeout(400)
  const layout = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth, text: document.body.innerText }))
  check('375 宽无横向溢出', layout.sw <= layout.cw + 1, JSON.stringify({ sw: layout.sw, cw: layout.cw }))
  check('375 宽手机卡片仍显示六项收费项目', feeNames.every((n) => layout.text.includes(n)))
  await feeCard.scrollIntoViewIfNeeded()
  await page.waitForTimeout(250)
  await page.screenshot({ path: path.join(OUT, 'ledger-fee-items-mobile-375.png') })

  check('无 JS 运行时报错', pageErrors.length === 0, pageErrors.join(' | ').slice(0, 400))
  completed = true
  console.log('ALL_PASS ' + version + ' ledger=' + newLedgerId)
} finally {
  try { await pw?.close() } catch {}
  try { await stopBrowser(safe, null) } catch {}
  if (completed && newLedgerId) {
    try {
      const r = await fetch(BASE + '/api/rental/ledgers/' + newLedgerId, { method: 'DELETE', headers: { Authorization: 'Bearer ' + token } })
      console.log('cleanup ledger', newLedgerId, r.status)
    } catch (e) { console.log('cleanup skipped', String(e)) }
  }
}
process.exit(0)
