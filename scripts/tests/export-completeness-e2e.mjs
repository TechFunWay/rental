// export-completeness-e2e.mjs — 其他列表导出补全的无头点击验收（2026-12-16）
import path from 'node:path'
import { mkdir, readFile, rm, readdir } from 'node:fs/promises'
import { execFileSync } from 'node:child_process'
import {
  BASE, login, getLedgerId, startBrowser, stopBrowser, openAuthenticatedPage,
  setDownloadPath, waitForDownload, dismissOverlays, ev, waitFor, clickExpression, sleep,
} from './e2e-helpers.mjs'

const ROOT = path.resolve(import.meta.dirname, '../../tmp/e2e-export-completeness')
const pass = (name, detail = '') => process.stdout.write('PASS ' + name + (detail ? ' :: ' + detail : '') + '\n')
const assert = (name, ok, detail = '') => { if (!ok) throw new Error(name + (detail ? ' :: ' + detail : '')); pass(name, detail) }
const xlsxTexts = (file) => JSON.parse(execFileSync('python3', ['-c', "import zipfile,re,json,sys\nz=zipfile.ZipFile(sys.argv[1])\nx=z.read('xl/worksheets/sheet1.xml').decode()\nprint(json.dumps(re.findall(r'<t[^>]*>(.*?)</t>', x), ensure_ascii=False))", file], { encoding: 'utf8' }))
const xlsxRows = (file) => JSON.parse(execFileSync('python3', ['-c', [
  'import zipfile,xml.etree.ElementTree as ET,json,sys',
  'z=zipfile.ZipFile(sys.argv[1])',
  "root=ET.fromstring(z.read('xl/worksheets/sheet1.xml'))",
  "ns={'m':'http://schemas.openxmlformats.org/spreadsheetml/2006/main'}",
  'out=[]',
  "for row in root.findall('.//m:sheetData/m:row',ns):",
  '    cells=[]',
  "    for c in row.findall('m:c',ns):",
  "        t=c.find('m:is/m:t',ns)",
  "        v=c.find('m:v',ns)",
  "        cells.append((t.text or '') if t is not None else ((v.text or '') if v is not None else ''))",
  '    out.append(cells)',
  'print(json.dumps(out,ensure_ascii=False))',
].join('\n'), file], { encoding: 'utf8' }))
const headerOf = async (file) => (await readFile(file, 'utf8')).replace(/^\ufeff/, '').split(/\r?\n/)[0].split(',').map((s) => s.replace(/^"|"$/g, '').replace(/""/g, '"'))

await mkdir(ROOT, { recursive: true })
for (const n of await readdir(ROOT)) { try { await rm(path.join(ROOT, n), { recursive: true, force: true }) } catch {} }
const token = await login()
const ledgerId = await getLedgerId(token)
const { browser, cdp } = await startBrowser(20033)
let session
const pageErrors = []
try {
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/rooms', width: 1440, height: 900 })
  cdp.on('Runtime.exceptionThrown', session, (p) => pageErrors.push(p?.exceptionDetails?.text || 'exception'))

  // ===== 房源导出 =====
  await waitFor(cdp, session, "document.body.innerText.includes('导出房源')", '房源页加载')
  await dismissOverlays(cdp, session)
  const roomDir = path.join(ROOT, 'rooms')
  await setDownloadPath(cdp, roomDir)
  await clickExpression(cdp, session, "[...document.querySelectorAll('button')].find(b => (b.innerText||'').trim().startsWith('导出房源'))", '导出房源')
  const roomFile = await waitForDownload(roomDir, '.xlsx', 30000)
  const roomRows = xlsxRows(roomFile)
  const roomHeader = roomRows[0]
  for (const h of ['在租租户','房源状态','标签','房东姓名','房东联系电话','介绍费方式','介绍费金额','峰谷分时','峰时电价','谷时电价','峰时电表底数','谷时电表底数','房源照片数']) {
    assert('房源导出含 ' + h, roomHeader.includes(h))
  }
  const roomLine = roomRows.find((r) => r[0] === 'A101') || []
  assert('房源导出在租租户有李雷', roomLine.includes('李雷'), JSON.stringify(roomLine).slice(0, 200))
  assert('房源导出状态为在租', roomLine.includes('在租'), roomLine.slice(0, 200).join('|'))

  // ===== 账单导出 =====
  await cdp.send('Page.navigate', { url: BASE + '/admin/bills' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, "document.body.innerText.includes('抄表账单')", '账单页加载')
  await dismissOverlays(cdp, session)
  const billDir = path.join(ROOT, 'bills')
  await setDownloadPath(cdp, billDir)
  await clickExpression(cdp, session, "[...document.querySelectorAll('button')].find(b => (b.innerText||'').trim() === '导出')", '账单导出')
  const billFile = await waitForDownload(billDir, '.xlsx', 30000)
  const billTexts = xlsxTexts(billFile)
  const billHeader = billTexts.slice(0, 60)
  for (const h of ['小区','到期时间','覆盖起始日','覆盖截止日','水费','电费','燃气费','押金','押金明细','其他收费','本期费用合计','上期结转','本期应缴','欠缴','状态','计费方式','出账日锚点','整单按周期出账','峰谷分时','按金额计水费','不参与计费项目','停用收费项目','单据编号','开单人','开单时间','收款时间','实收合计','账单类型']) {
    assert('账单导出含 ' + h, billHeader.includes(h), billHeader.join('|').slice(0, 200))
  }
  assert('账单导出首列仍是 房号', billHeader[0] === '房号' && billHeader[1] === '租户名' && billHeader[2] === '月份')
  assert('账单导出有数据', billTexts.length > 60 && billTexts.includes('已缴清'), 'len=' + billTexts.length)

  // ===== 抄表导出 =====
  await cdp.send('Page.navigate', { url: BASE + '/admin/meters' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, "document.body.innerText.includes('抄表记录')", '抄表页加载')
  await dismissOverlays(cdp, session)
  const meterDir = path.join(ROOT, 'meters')
  await setDownloadPath(cdp, meterDir)
  await clickExpression(cdp, session, "[...document.querySelectorAll('button')].find(b => (b.innerText||'').trim() === '导出')", '抄表导出')
  const meterFile = await waitForDownload(meterDir, '.xlsx', 30000)
  const meterRows = xlsxRows(meterFile)
  const meterHeader = meterRows[0]
  for (const h of ['租约到期','是否自动生成','按金额计水费','按金额计电费','按金额计燃气费']) {
    assert('抄表导出含 ' + h, meterHeader.includes(h))
  }
  assert('抄表导出有到期日期', meterRows.slice(1).some((r) => r.includes('2027-08-31')), JSON.stringify(meterRows[1] || []).slice(0, 200))
  const meterPeriodIdx = meterHeader.indexOf('账期')
  const meterReadIdx = meterHeader.indexOf('抄表时间')
  assert('抄表导出账期为 YYYY-MM 文本', meterRows.slice(1).some((r) => /^\d{4}-\d{2}$/.test(r[meterPeriodIdx] || '')), JSON.stringify(meterRows[1] || []).slice(0, 200))
  assert('抄表导出抄表时间为 YYYY-MM-DD 文本', meterRows.slice(1).every((r) => !r[meterReadIdx] || /^\d{4}-\d{2}-\d{2}$/.test(r[meterReadIdx])), JSON.stringify(meterRows[1] || []).slice(0, 200))

  // ===== 收款导出（核对：本来就齐，只做回归） =====
  await cdp.send('Page.navigate', { url: BASE + '/admin/payments' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, "document.body.innerText.includes('导出记录')", '收款页加载')
  await dismissOverlays(cdp, session)
  const payDir = path.join(ROOT, 'payments')
  await setDownloadPath(cdp, payDir)
  await clickExpression(cdp, session, "[...document.querySelectorAll('button')].find(b => (b.innerText||'').trim().startsWith('导出记录'))", '收款导出')
  const payFile = await waitForDownload(payDir, '.xlsx', 30000)
  const payRows = xlsxRows(payFile)
  const payHeader = payRows[0]
  assert('收款导出含列表全部列', ['收款时间','房号','租户','账期','缴费明细','入账金额（元）','实收金额（元）','收款方式','凭证张数','备注'].every(h => payHeader.includes(h)), payHeader.join('|'))
  const paidIdx = payHeader.indexOf('收款时间')
  assert('收款导出收款时间为 YYYY-MM-DD HH:mm:ss', payRows.slice(1).every((r) => !r[paidIdx] || /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(r[paidIdx])), JSON.stringify(payRows[1] || []).slice(0, 200))

  // ===== 自定义表导出 =====
  await cdp.send('Page.navigate', { url: BASE + '/admin/meters/custom' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, "document.body.innerText.includes('公摊热水表')", '自定义表页加载', 30000)
  await dismissOverlays(cdp, session)
  const customDir = path.join(ROOT, 'custom')
  await setDownloadPath(cdp, customDir)
  await clickExpression(cdp, session, "[...document.querySelectorAll('button')].find(b => (b.innerText||'').trim() === '导出')", '自定义表导出')
  const customFile = await waitForDownload(customDir, '.xlsx', 30000)
  const customRows = xlsxRows(customFile)
  const customHeader = customRows[0]
  for (const h of ['分摊方式','分摊人数','分摊明细','照片数']) {
    assert('自定义表导出含 ' + h, customHeader.includes(h), customHeader.join('|'))
  }
  const customText = JSON.stringify(customRows)
  assert('自定义表导出有 2026-12 读数', customRows.slice(1).some((r) => r[0] === '2026-12') && !customText.includes('公摊'), JSON.stringify(customRows[1] || []).slice(0, 200))

  assert('无页面脚本异常', pageErrors.length === 0, pageErrors.join(' | '))
  await cdp.screenshot(session, 'e2e-export-completeness.png')
  process.stdout.write('EXPORT_COMPLETENESS_E2E_PASS\n')
} catch (e) {
  try { if (session) await cdp.screenshot(session, 'e2e-export-completeness-failure.png') } catch {}
  process.stdout.write('EXPORT_COMPLETENESS_E2E_FAIL ' + (e.stack || e) + '\n')
  process.exitCode = 1
} finally {
  await stopBrowser(browser, cdp)
}

