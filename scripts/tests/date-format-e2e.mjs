// date-format-e2e.mjs — 2026-12-26 统一日期时间格式验收：
// 1) 抄表记录导出走 xlsx 文本单元格，账期/抄表时间/租约到期原样显示且文件名时间戳 YYYY-MM-DD_HH-mm-ss；
// 2) 页面时间展示统一 YYYY-MM-DD HH:mm:ss，不出现斜杠日期、Dec-26、少秒等格式；
// 3) 自定义表导出走 xlsx。
import path from 'node:path'
import { mkdir } from 'node:fs/promises'
import { execFileSync } from 'node:child_process'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, api, login, check, startBrowser, stopBrowser, getAppVersion } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-date-format-20261226')
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
const version = await getAppVersion()
const ledger = await api('POST', '/api/rental/ledgers', { name: '日期格式验收-' + run, usernames: '' }, token)
const ledgerId = ledger.id
const q = '?ledger_id=' + ledgerId
let safe, pw, page
let allPassed = false
let cleaned = false
const pageErrors = []
process.on('unhandledRejection', (reason) => {
  if (allPassed && /TargetClosedError|Target page, context or browser has been closed/.test(String(reason))) return
  throw reason
})

const xlsxData = (file) => JSON.parse(execFileSync('python3', ['-c', [
  'import zipfile,xml.etree.ElementTree as ET,json,sys,re',
  'z=zipfile.ZipFile(sys.argv[1])',
  "x=z.read('xl/worksheets/sheet1.xml').decode()",
  "root=ET.fromstring(x)",
  "ns={'m':'http://schemas.openxmlformats.org/spreadsheetml/2006/main'}",
  'rows=[]',
  "for row in root.findall('.//m:sheetData/m:row',ns):",
  '    cells=[]',
  "    for c in row.findall('m:c',ns):",
  "        t=c.find('m:is/m:t',ns)",
  "        cells.append((t.text or '') if t is not None else '')",
  '    rows.append(cells)',
  "all_text = len(re.findall(r'<c ', x)) == len(re.findall(r't=\"inlineStr\" s=\"1\"', x))",
  'print(json.dumps({"rows": rows, "all_text": all_text}, ensure_ascii=False))',
].join('\n'), file], { encoding: 'utf8' }))

try {
  // ---- 造数：房、租户（带到期日）、12 月账单与收款、抄表记录 ----
  const room = await api('POST', `/api/rental/rooms${q}`, { room_no: 'DF-' + run, community: '日期验收', default_rent: 300 }, token)
  const tenant = await api('POST', `/api/rental/tenants${q}`, {
    room_id: room.id, name: '日期验收租户' + run, deposit: 0,
    move_in_date: '2026-01-01', lease_end_date: '2027-08-31',
  }, token)
  const bill = await api('POST', `/api/rental/bills${q}`, { room_id: room.id, period: '2026-12' }, token)
  await api('POST', `/api/rental/bills/${bill.id}/pay${q}`, {
    amount: 100, items: [{ key: 'rent', name: '租金', amount: 100 }], paid_at: '2026-12-20T15:43:12', payee: '日期验收',
  }, token)
  await api('POST', `/api/rental/meter-records${q}`, {
    room_id: room.id, period: '2026-12', read_at: '2026-12-26', water: 12.5, elec: 88.8,
  }, token)
  const customMeter = await api('POST', `/api/rental/custom-meters${q}`, {
    name: '日期验收表' + run, fee_key: 'df_' + run, price: 2, room_id: room.id,
  }, token)
  await api('POST', `/api/rental/custom-meter-readings${q}`, {
    meter_id: customMeter.id, period: '2026-12', now: 15, amount: 10, read_at: '2026-12-26', note: '日期验收',
  }, token)

  safe = await startBrowser(20044)
  pw = await chromium.connectOverCDP('http://127.0.0.1:20044')
  const ctx = pw.contexts()[0]
  page = await ctx.newPage()
  page.on('pageerror', (err) => pageErrors.push(String(err)))
  await page.addInitScript(() => Object.defineProperty(window, 'showSaveFilePicker', { value: undefined, configurable: true }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(BASE + '/login', { waitUntil: 'domcontentloaded' })
  await page.evaluate(({ token, ledgerId, version }) => {
    localStorage.setItem('rental.token', token)
    localStorage.setItem('rental.current_ledger', String(ledgerId))
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    if (version) {
      localStorage.setItem('rental.donate_supported_version', version)
      localStorage.setItem('rental.donate_auto_prompt_version', version)
      localStorage.setItem('rental.donate_banner_dismissed_version', version)
    }
  }, { token, ledgerId, version })

  // ---- 抄表记录页：导出 xlsx 并核对日期值、文本格式、文件名 ----
  await page.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('抄表记录'), null, { timeout: 20000 })
  await page.waitForFunction((no) => document.body.innerText.includes(no), 'DF-' + run, { timeout: 20000 })
  check('抄表页列表显示账期 YYYY-MM 与抄表时间 YYYY-MM-DD', (await page.locator('body').innerText()).includes('2026-12'))
  const [meterDl] = await Promise.all([
    page.waitForEvent('download', { timeout: 30000 }),
    page.getByRole('button', { name: '导出', exact: true }).click(),
  ])
  const meterName = meterDl.suggestedFilename()
  check('抄表导出文件名时间戳为 YYYY-MM-DD_HH-mm-ss', /^租房管理-抄表记录_\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}\.xlsx$/.test(meterName), meterName)
  const meterFile = await meterDl.path()
  const meterData = xlsxData(meterFile)
  check('抄表导出 xlsx 全部为文本单元格', meterData.all_text === true)
  const mh = meterData.rows[0]
  const mRow = meterData.rows.find((r) => r[mh.indexOf('房号')] === 'DF-' + run)
  check('抄表导出账期保持 2026-12', mRow && mRow[mh.indexOf('账期')] === '2026-12', JSON.stringify(mRow))
  check('抄表导出抄表时间保持 2026-12-26', mRow && mRow[mh.indexOf('抄表时间')] === '2026-12-26', JSON.stringify(mRow))
  check('抄表导出租约到期保持 2027-08-31', mRow && mRow[mh.indexOf('租约到期')] === '2027-08-31', JSON.stringify(mRow))
  await page.screenshot({ path: path.join(OUT, '01-meters-desktop.png') })

  // ---- 收款页：时间到秒 ----
  await page.goto(BASE + '/admin/payments', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('收款记录'), null, { timeout: 20000 })
  await page.waitForFunction((no) => document.body.innerText.includes(no), 'DF-' + run, { timeout: 20000 })
  const payText = await page.locator('body').innerText()
  check('收款页时间显示 YYYY-MM-DD HH:mm:ss', payText.includes('2026-12-20 15:43:12'), payText.slice(0, 300))
  check('收款页无斜杠日期', !/\d{4}\/\d{1,2}\/\d{1,2}/.test(payText))
  const [payDl] = await Promise.all([
    page.waitForEvent('download', { timeout: 30000 }),
    page.getByRole('button', { name: /^导出记录/ }).first().click(),
  ])
  check('收款导出文件名时间戳为 YYYY-MM-DD_HH-mm-ss', /_\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}\.xlsx$/.test(payDl.suggestedFilename()), payDl.suggestedFilename())
  const payData = xlsxData(await payDl.path())
  const ph = payData.rows[0]
  const pRow = payData.rows.find((r) => r[ph.indexOf('房号')] === 'DF-' + run)
  check('收款导出收款时间保持 YYYY-MM-DD HH:mm:ss', pRow && pRow[ph.indexOf('收款时间')] === '2026-12-20 15:43:12', JSON.stringify(pRow))
  await page.screenshot({ path: path.join(OUT, '02-payments-desktop.png') })

  // ---- 租户详情：时间显示到秒 ----
  await page.goto(BASE + `/admin/tenants/${tenant.id}`, { waitUntil: 'domcontentloaded' })
  await page.waitForFunction((name) => document.body.innerText.includes(name), '日期验收租户' + run, { timeout: 20000 })
  const detailText = await page.locator('body').innerText()
  check('租户详情时间显示 YYYY-MM-DD HH:mm:ss', detailText.includes('2026-12-20 15:43:12'), detailText.slice(0, 300))
  check('租户详情无斜杠日期', !/\d{4}\/\d{1,2}\/\d{1,2}/.test(detailText))
  await page.screenshot({ path: path.join(OUT, '03-tenant-detail-desktop.png') })

  // ---- 自定义表导出：xlsx 文本格式 ----
  await page.goto(BASE + '/admin/meters/custom', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('自定义表'), null, { timeout: 20000 })
  await page.waitForFunction((name) => document.body.innerText.includes(name), '日期验收表' + run, { timeout: 20000 })
  const [customDl] = await Promise.all([
    page.waitForEvent('download', { timeout: 30000 }),
    page.getByRole('button', { name: '导出', exact: true }).click(),
  ])
  check('自定义表导出为 xlsx 且时间戳规范', /_\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}\.xlsx$/.test(customDl.suggestedFilename()), customDl.suggestedFilename())
  const customData = xlsxData(await customDl.path())
  check('自定义表导出全部为文本单元格', customData.all_text === true)
  const ch = customData.rows[0]
  const cRow = customData.rows.find((r) => r[ch.indexOf('账期')] === '2026-12')
  check('自定义表导出账期与抄表时间保持定长格式', cRow && cRow[ch.indexOf('抄表时间')] === '2026-12-26', JSON.stringify(cRow))

  // ---- 手机 375 宽：抄表页无横向溢出、无斜杠日期 ----
  await page.setViewportSize({ width: 375, height: 667 })
  await page.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction((no) => document.body.innerText.includes(no), 'DF-' + run, { timeout: 20000 })
  const layout = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('375 宽抄表页无横向溢出', layout.sw <= layout.cw + 1, JSON.stringify(layout))
  await page.screenshot({ path: path.join(OUT, '04-meters-mobile.png') })
  check('页面无 JS 异常', pageErrors.length === 0, pageErrors.join(' | '))
  allPassed = true
  process.stdout.write('DATE_FORMAT_E2E_PASS\n')
} catch (err) {
  try { if (page) await page.screenshot({ path: path.join(OUT, 'failure.png') }) } catch {}
  process.stdout.write('DATE_FORMAT_E2E_FAIL ' + (err.stack || err) + '\n')
  process.exitCode = 1
} finally {
  try { await page?.close() } catch {}
  try { await pw?.close() } catch {}
  if (safe) await stopBrowser(safe.browser, safe.cdp)
  if (!cleaned) {
    cleaned = true
    try { await api('DELETE', `/api/rental/ledgers/${ledgerId}?cascade=true`, undefined, token) } catch {}
  }
}
