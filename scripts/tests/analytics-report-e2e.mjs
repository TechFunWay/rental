// analytics-report-e2e.mjs — 2026-12-22 统计报表（粉丝需求）无头浏览器验收
// 明细列（房号/租户/各项费用/交租时间/收款人）+ 条件筛选 + 5 个汇总维度 + 导出 + 375 宽。
import path from 'node:path'
import { mkdir, readFile } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, login, getLedgerId, getAppVersion, startBrowser, stopBrowser, api, check } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-analytics-report-20261222')
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
// 每轮新建独立台账，避免上一轮的账单影响汇总断言。
const createdLedger = await api('POST', '/api/rental/ledgers', { name: '统计报表测试-' + run }, token)
const ledgerId = createdLedger.id
const version = await getAppVersion()
const q = `ledger_id=${ledgerId}`
const roomNoA = 'RPT-A-' + run
const roomNoB = 'RPT-B-' + run
const tenantA = '报表甲' + run
const tenantB = '报表乙' + run

let safe, pw, page
let allPassed = false
// 下载按钮关闭后 Playwright 的 CDP 连接可能抛出 TargetClosedError；只在全部断言已通过、
// 正在收尾时忽略它，真实断言失败仍走 catch 的 FAIL 分支。
process.on('unhandledRejection', (reason) => {
  if (allPassed && /TargetClosedError|Target page, context or browser has been closed/.test(String(reason))) return
  throw reason
})
try {
  // 数据：A 8 月 租金 1000 + 水费 50 + 维修费 20 = 1070，已收 700（两笔）；B 8 月 800 未缴；A 9 月 1000 未缴。
  const roomA = await api('POST', `/api/rental/rooms?${q}`, { room_no: roomNoA, default_rent: 1000 }, token)
  await api('POST', `/api/rental/tenants?${q}`, { room_id: roomA.id, name: tenantA }, token)
  const billA = await api('POST', `/api/rental/bills?${q}`, { room_id: roomA.id, period: '2026-08' }, token)
  const w = await api('PUT', `/api/rental/bills/${billA.id}?${q}`, { room_id: roomA.id, period: '2026-08', water_now: 10, water_price: 5, extra_items: [{ key: 'repair', name: '维修费', amount: 20, direction: 'add' }] }, token)
  const billAEdit = await api('GET', `/api/rental/bills/${billA.id}?${q}`, undefined, token)
  check('准备：A 账单 租金1000+水费50+维修费20=1070', Math.abs(Number(billAEdit.bill.total_amount) - 1070) < 0.011, String(billAEdit.bill.total_amount))
  for (const pay of [
    { amount: 500, items: [{ key: 'rent', name: '租金', amount: 500 }], payee: '张三', paid_at: '2026-08-05T09:00' },
    { amount: 200, items: [{ key: 'rent', name: '租金', amount: 200 }], payee: '李四', paid_at: '2026-08-06T10:30' },
  ]) await api('POST', `/api/rental/bills/${billA.id}/pay?${q}`, pay, token)
  const roomB = await api('POST', `/api/rental/rooms?${q}`, { room_no: roomNoB, default_rent: 800 }, token)
  await api('POST', `/api/rental/tenants?${q}`, { room_id: roomB.id, name: tenantB }, token)
  await api('POST', `/api/rental/bills?${q}`, { room_id: roomB.id, period: '2026-08' }, token)
  await api('POST', `/api/rental/bills?${q}`, { room_id: roomA.id, period: '2026-09' }, token)

  const boot = await startBrowser(20116)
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

  const waitReport = async (action) => {
    const p = page.waitForResponse((r) => r.url().includes('/api/rental/analytics/report') && r.request().method() === 'GET', { timeout: 15000 })
    await action()
    const json = await (await p).json()
    if (json.code !== 0) throw new Error('report API failed: ' + JSON.stringify(json).slice(0, 300))
    return json.data
  }
  const clickQuery = async () => waitReport(() => page.getByRole('button', { name: /^查询$/ }).click())
  const clickThisYear = async () => waitReport(() => page.getByRole('button', { name: '今年', exact: true }).click())
  const resetToThisYear = async () => { await waitReport(() => page.getByRole('button', { name: '重置', exact: true }).click()); await clickThisYear() }

  await page.goto(BASE + '/admin/reports', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('统计报表') && document.body.innerText.includes('按账期区间查看明细'), null, { timeout: 15000 })
  await page.waitForFunction(() => document.body.innerText.includes('该筛选条件下没有账单数据'), null, { timeout: 15000 })
  check('报表页入口与说明可见', (await page.locator('a[href="/admin/reports"]:visible').count()) >= 1 || (await page.evaluate(() => location.pathname === '/admin/reports')))
  const initial = await page.evaluate(() => document.body.innerText)
  check('默认本月无数据有空态', initial.includes('该筛选条件下没有账单数据'))
  const detailData = await clickThisYear()
  check('今年区间返回 3 张账单', detailData.total === 3 && detailData.rows.length === 3, JSON.stringify({ total: detailData.total }))
  check('明细返回房号/租户/各项费用/交租时间/收款人', detailData.rows.some((r) => r.room_no === roomNoA && r.tenant_name === tenantA && r.rent === 1000 && r.water_fee === 50 && r.extra_amount === 20 && r.last_payee === '李四' && r.last_paid_at && r.payees.join('、') === '张三、李四'), JSON.stringify(detailData.rows.map((r) => [r.room_no, r.last_payee])))
  check('区间汇总：3 张 / 费用 2870 / 已收 700 / 欠缴 2170 / 收缴率 24.39%', detailData.summary.bill_count === 3 && Math.abs(detailData.summary.billed - 2870) < 0.011 && Math.abs(detailData.summary.received - 700) < 0.011 && Math.abs(detailData.summary.arrears - 2170) < 0.011 && Math.abs(detailData.summary.rate - 24.39) < 0.011, JSON.stringify(detailData.summary))
  const tableText = await page.locator('table:visible').first().innerText()
  for (const h of ['账期', '房号', '租户', '租金', '水费', '电费', '燃气费', '卫生费', '管理费', '押金', '其他费用', '交租时间', '收款人']) check('明细表头含 ' + h, tableText.includes(h))
  for (const cell of [roomNoA, tenantA, roomNoB, tenantB, '1,000.00', '50.00', '20.00', '1,070.00', '700.00', '370.00', '2026-08-06 10:30:00', '张三、李四']) check('明细表含 ' + cell, tableText.includes(cell), cell)
  await page.screenshot({ path: path.join(OUT, 'A-report-detail.png') })

  // ---- 查询条件 ----
  await page.locator('select[aria-label="缴费状态"]').selectOption('partial')
  const partial = await clickQuery()
  check('状态=部分已缴 → 只有 A 的 8 月单', partial.total === 1 && partial.rows[0].room_no === roomNoA && partial.rows[0].period === '2026-08', JSON.stringify(partial.rows.map((r) => r.room_no)))
  await resetToThisYear()
  await page.locator('input[placeholder*="搜索房号"]').fill(tenantB)
  const kw = await clickQuery()
  check('关键词=租户名 → 只有 B 的账单', kw.total === 1 && kw.rows[0].room_no === roomNoB, JSON.stringify(kw.rows.map((r) => r.room_no)))
  await resetToThisYear()
  await page.locator('select[aria-label="费用项目"]').selectOption('water')
  const water = await clickQuery()
  check('费用项目=水费 → 只留下有水费的 A 8 月单', water.total === 1 && water.rows[0].room_no === roomNoA && water.rows[0].water_fee === 50, JSON.stringify(water.rows.map((r) => r.room_no)))
  await resetToThisYear()
  await page.locator('select[aria-label="收款人筛选"]').selectOption('张三')
  const payee1 = await clickQuery()
  check('收款人=张三 → 只有 A 8 月单', payee1.total === 1 && payee1.rows[0].room_no === roomNoA, JSON.stringify(payee1.rows.map((r) => r.room_no)))
  await resetToThisYear()

  // ---- 不同维度 ----
  await page.getByRole('tab', { name: '按账期' }).click()
  let txt = await page.locator('table:visible').first().innerText()
  check('维度 按账期：出现 2026-08 (1870) 与 2026-09 (1000) 汇总', txt.includes('2026-08') && txt.includes('2026-09') && txt.includes('1,870.00') && txt.includes('1,000.00'), txt.slice(0, 400))
  await page.getByRole('tab', { name: '按房源' }).click()
  txt = await page.locator('table:visible').first().innerText()
  check('维度 按房源：出现 A/B 两间房', txt.includes(roomNoA) && txt.includes(roomNoB) && txt.includes('2,070.00'), txt.slice(0, 400))
  await page.getByRole('tab', { name: '按租户' }).click()
  txt = await page.locator('table:visible').first().innerText()
  check('维度 按租户：出现甲/乙租户', txt.includes(tenantA) && txt.includes(tenantB), txt.slice(0, 400))
  await page.getByRole('tab', { name: '按费用项目' }).click()
  txt = await page.locator('table:visible').first().innerText()
  check('维度 按费用项目：租金/水费/维修费都在', txt.includes('租金') && txt.includes('水费') && txt.includes('维修费'), txt.slice(0, 500))
  check('费用项目：租金合计 2800、水费 50、维修费 20', txt.includes('2,800.00') && txt.includes('50.00') && txt.includes('20.00'), txt.slice(0, 500))
  await page.screenshot({ path: path.join(OUT, 'B-report-fee-dimension.png') })
  await page.getByRole('tab', { name: '按收款人' }).click()
  txt = await page.locator('table:visible').first().innerText()
  check('维度 按收款人：张三 500 / 李四 200 各 1 笔', txt.includes('张三') && txt.includes('李四') && txt.includes('500.00') && txt.includes('200.00'), txt.slice(0, 500))

  // ---- 导出明细 CSV ----
  await page.getByRole('tab', { name: '明细' }).click()
  const [download] = await Promise.all([page.waitForEvent('download', { timeout: 15000 }), page.getByRole('button', { name: '导出当前报表', exact: true }).click()])
  const downloadPath = await download.path()
  const csv = await readFile(downloadPath, 'utf8')
  check('导出 CSV 含表头与明细', csv.includes('交租时间') && csv.includes('收款人') && csv.includes('其他费用') && csv.includes(roomNoA) && csv.includes('李四') && csv.includes('2026-08-06 10:30:00'), csv.slice(0, 200))
  await page.screenshot({ path: path.join(OUT, 'C-report-detail-after.png') })

  // ---- 手机 375 ----
  await page.setViewportSize({ width: 375, height: 667 })
  await page.waitForTimeout(400)
  const mobileOverflow = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('375 宽统计报表无横向溢出', mobileOverflow.sw <= mobileOverflow.cw, JSON.stringify(mobileOverflow))
  const mtext = await page.evaluate(() => document.body.innerText)
  check('375 宽明细卡片含房号/租户/费用/收款人', mtext.includes(roomNoA) && mtext.includes(tenantA) && mtext.includes('李四') && mtext.includes('2026-08-06 10:30:00'))
  await page.screenshot({ path: path.join(OUT, 'D-report-mobile.png') })
  check('页面无 JS 异常', pageErrors.length === 0, pageErrors.join(' | '))
  allPassed = true
  // 先关闭页面/连接再停浏览器，避免下载后的 TargetClosedError 把通过的轮次变成退出码 1。
  try { await page.close() } catch {}
  try { await pw.close() } catch {}
  try { safe?.child?.kill('SIGTERM') } catch {}
  safe = null; pw = null; page = null
  process.stdout.write('ANALYTICS_REPORT_E2E_PASS\n')
  // Playwright 在下载后的连接清理可能留下未释放的句柄；断言已全部通过时直接正常退出。
  setTimeout(() => process.exit(0), 200)
} catch (error) {
  try { if (page) await page.screenshot({ path: path.join(OUT, 'failure.png') }).catch(() => {}) } catch {}
  process.stdout.write('ANALYTICS_REPORT_E2E_FAIL ' + (error.stack || String(error)) + '\n')
  process.exitCode = 1
} finally {
  try { await stopBrowser(safe, pw) } catch {}
}
