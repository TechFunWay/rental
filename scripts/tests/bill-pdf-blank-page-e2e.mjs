// bill-pdf-blank-page-e2e.mjs — 2026-12-22 粉丝反馈：PDF 内容约半页却有两页，第二页空白。
// 用无头 Edge 走「账单 → 单据 → 保存 PDF」真实下载，读 PDF 里 /Type /Page 对象数验证只有 1 页。
import path from 'node:path'
import { readFile } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, login, getLedgerId, getAppVersion, startBrowser, stopBrowser, api, check, createBillFixture, cleanupFixture } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-bill-pdf-blank-20261222')
import { mkdir } from 'node:fs/promises'
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
let safe, pw, page, fixture
let allPassed = false
// 下载后的 Playwright 连接清理可能抛 TargetClosedError；只在断言全通过后忽略这个收尾噪音。
process.on('unhandledRejection', (reason) => {
  if (allPassed && /TargetClosedError|Target page, context or browser has been closed/.test(String(reason))) return
  throw reason
})
function pdfPageCount(buf) {
  const text = buf.toString('latin1')
  const pages = (text.match(/\/Type\s*\/Page\b/g) || []).length
  const counts = [...text.matchAll(/\/Count\s+(\d+)/g)].map((m) => Number(m[1]))
  return { pages, counts }
}
try {
  fixture = await createBillFixture(token, ledgerId, 'PDFBLANK', run)
  const boot = await startBrowser(20118)
  safe = boot.browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
  const ctx = await pw.newContext({ viewport: { width: 1440, height: 900 }, acceptDownloads: true })
  await ctx.addInitScript((d) => {
    localStorage.setItem('rental.token', d.token)
    localStorage.setItem('rental.current_ledger', String(d.ledgerId))
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    localStorage.setItem('rental.donate_supported_version', d.version)
    localStorage.setItem('rental.donate_auto_prompt_version', d.version)
    localStorage.setItem('rental.donate_banner_dismissed_version', d.version)
  }, { token, ledgerId, version })
  page = await ctx.newPage()
  const pageErrors = []
  page.on('pageerror', (e) => pageErrors.push(String(e)))
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('抄表账单'), null, { timeout: 15000 })
  const box = page.locator('input[placeholder="搜索房号或租户…"]:visible').first()
  await box.fill(fixture.room.room_no)
  await page.locator('button:visible').filter({ hasText: '查询' }).first().click()
  await page.waitForTimeout(500)
  const row = page.locator('tbody tr').filter({ hasText: fixture.room.room_no }).first()
  await row.waitFor({ timeout: 15000 })
  await row.getByRole('button', { name: '单据', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('收费单据'), null, { timeout: 10000 })
  await page.waitForTimeout(500)
  const dim = await page.evaluate(() => {
    const el = document.querySelector('.bill-pdf-document')
    if (!el) return null
    const r = el.getBoundingClientRect()
    const cs = getComputedStyle(el)
    return { width: r.width, height: r.height, scrollHeight: el.scrollHeight, minHeight: cs.minHeight, padding: cs.padding, boxSizing: cs.boxSizing }
  })
  check('拿到离屏 PDF 单据渲染台', !!dim, JSON.stringify(dim))
  console.log('PDF_DOM', JSON.stringify(dim))
  const [download] = await Promise.all([
    page.waitForEvent('download', { timeout: 30000 }),
    page.getByRole('button', { name: /保存 PDF/ }).click(),
  ])
  const pdfPath = await download.path()
  const buf = await readFile(pdfPath)
  const pc = pdfPageCount(buf)
  console.log('PDF_RESULT', JSON.stringify({ bytes: buf.length, ...pc, name: download.suggestedFilename() }))
  check('PDF 内容只有一页（无第二张空白页）', pc.pages === 1, 'page objects=' + pc.pages + ' counts=' + JSON.stringify(pc.counts))
  await page.screenshot({ path: path.join(OUT, 'A-receipt-modal.png') })
  check('页面无 JS 异常', pageErrors.length === 0, pageErrors.join(' | '))
  allPassed = true
  process.stdout.write('BILL_PDF_BLANK_E2E_PASS\n')
  // 留时间给 finally 清理 fixture 并关浏览器，再正常退出。
  setTimeout(() => process.exit(0), 1500)
} catch (error) {
  try { if (page) await page.screenshot({ path: path.join(OUT, 'failure.png') }).catch(() => {}) } catch {}
  process.stdout.write('BILL_PDF_BLANK_E2E_FAIL ' + (error.stack || String(error)) + '\n')
  process.exitCode = 1
} finally {
  try { if (fixture) await cleanupFixture(token, ledgerId, { billIds: [fixture.bill.id], tenantIds: [fixture.tenant.id], roomIds: [fixture.room.id] }) } catch {}
  try { await stopBrowser(safe, pw) } catch {}
}
