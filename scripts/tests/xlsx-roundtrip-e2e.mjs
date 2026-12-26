import { readFile, rm } from 'node:fs/promises'
import path from 'node:path'
import {
  OUTPUT_DIR, api, check, cleanupFixture, clickText, createBillFixture, dismissOverlays,
  ev, fillSelector, getLedgerId, getAppVersion, login, openAuthenticatedPage, setDownloadPath,
  sleep, startBrowser, stopBrowser, waitFor, waitForDownload,
} from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const fixture = await createBillFixture(token, ledgerId, 'XLSX')
const downloadDir = path.join(OUTPUT_DIR, 'xlsx-roundtrip')
await rm(downloadDir, { recursive: true, force: true })
let browser, cdp, session
const errors = []
try {
  ;({ browser, cdp } = await startBrowser())
  await setDownloadPath(cdp, downloadDir)
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/bills', version })
  cdp.on('Runtime.exceptionThrown', session, (params) => errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  await waitFor(cdp, session, `document.querySelectorAll('tbody tr').length > 0`, '账单列表')
  await dismissOverlays(cdp, session)
  await fillSelector(cdp, session, 'input[placeholder="搜索房号或租户…"]', fixture.room.room_no)
  await cdp.pressKey(session, 'Enter')
  await waitFor(cdp, session, `document.body.innerText.includes(${JSON.stringify(fixture.room.room_no)})`, '筛选验收账单')
  await clickText(cdp, session, '导出')
  const download = await waitForDownload(downloadDir, '.xlsx', 60000)
  const buffer = await readFile(download)
  check('XLSX 导出有效', buffer.subarray(0, 2).toString() === 'PK' && buffer.toString('latin1').includes('xl/worksheets'), `${path.basename(download)} ${buffer.length} bytes`)

  await api('DELETE', `/api/rental/bills/${fixture.bill.id}?ledger_id=${ledgerId}`, undefined, token)
  // 账单导入已改为 /admin/import/bills 独立页面（2026-12-14 起不再用弹窗）。
  await clickText(cdp, session, '导入')
  await waitFor(cdp, session, `location.pathname.includes('/admin/import/bills') && document.body.innerText.includes('导入账单（CSV / XLSX 模板）')`, '导入账单页面')
  await cdp.setFileInputFiles(session, 'input[type=file]', [download])
  await waitFor(cdp, session, `[...document.querySelectorAll('button')].some(b=>(b.innerText||'').trim()==='导入预览' && !b.disabled)`, '文件已选')
  await clickText(cdp, session, '导入预览')
  await waitFor(cdp, session, `[...document.querySelectorAll('button')].some(b=>(b.innerText||'').trim().startsWith('确定导入'))`, '导入预览结果', 30000)
  await ev(cdp, session, `[...document.querySelectorAll('button')].find(b=>(b.innerText||'').trim().startsWith('确定导入'))?.click()`)
  await waitFor(cdp, session, `/新增 1|导入完成/.test(document.body.innerText)`, '导入完成提示', 30000)
  const list = await api('GET', `/api/rental/bills?keyword=${encodeURIComponent(fixture.room.room_no)}&pageSize=100&ledger_id=${ledgerId}`, undefined, token)
  const rows = list.items || list.list || list
  const restored = rows.find((bill) => bill.period === fixture.bill.period)
  check('XLSX 往返账期与金额一致', rows.length === 1 && restored?.total_amount === 310, JSON.stringify(rows.map((bill) => ({ period: bill.period, total: bill.total_amount }))))
  check('XLSX 场景无 JS 异常', errors.length === 0, errors.join(' | '))
  process.stdout.write('XLSX_ROUNDTRIP_E2E_PASS\n')
} catch (error) {
  process.stdout.write('XLSX_ROUNDTRIP_E2E_FAIL ' + (error.stack || error) + '\n')
  process.exitCode = 1
} finally {
  await cleanupFixture(token, ledgerId, { billIds: [fixture.bill.id], tenantIds: [fixture.tenant.id], roomIds: [fixture.room.id] })
  await stopBrowser(browser, cdp)
}
