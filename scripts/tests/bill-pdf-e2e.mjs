import { readFile, rm } from 'node:fs/promises'
import path from 'node:path'
import {
  BASE, OUTPUT_DIR, check, cleanupFixture, clickExpression, clickText, createBillFixture,
  dismissOverlays, ev, getLedgerId, getAppVersion, login, openAuthenticatedPage, setDownloadPath,
  sleep, startBrowser, stopBrowser, waitFor, waitForDownload,
} from './e2e-helpers.mjs'

const downloadDir = path.join(OUTPUT_DIR, 'bill-pdf')
await rm(downloadDir, { recursive: true, force: true })

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const fixtures = []
let browser, cdp, session
const errors = []
try {
  fixtures.push(await createBillFixture(token, ledgerId, 'PDF', 'A'))
  fixtures.push(await createBillFixture(token, ledgerId, 'PDF', 'B'))
  ;({ browser, cdp } = await startBrowser())
  await setDownloadPath(cdp, downloadDir)
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/bills', version })
  cdp.on('Runtime.exceptionThrown', session, (params) => errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  await waitFor(cdp, session, `document.querySelectorAll('tbody input[type=checkbox]').length >= 2`, '账单列表')
  await dismissOverlays(cdp, session)
  for (const index of [0, 1]) {
    await clickExpression(cdp, session, `[...document.querySelectorAll('tbody input[type=checkbox]')].filter((el) => el.getBoundingClientRect().width > 0)[${index}]`, `账单复选框 ${index + 1}`)
  }
  await clickExpression(cdp, session, `[...document.querySelectorAll('button')].find((el) => (el.innerText || '').includes('生成 PDF') && el.offsetParent !== null)`, '生成 PDF')
  await waitFor(cdp, session, `[...document.querySelectorAll('.modal-panel,.dialog-panel')].some((el) => el.offsetParent !== null && (el.innerText || '').includes('批量生成账单 PDF'))`, 'PDF 弹窗')
  await clickText(cdp, session, '生成并下载 ZIP')
  const download = await waitForDownload(downloadDir, '.zip', 120000)
  const buffer = await readFile(download)
  const zipText = buffer.toString('latin1')
  check('PDF ZIP 下载有效', buffer.subarray(0, 2).toString() === 'PK' && zipText.includes('.pdf'), `${path.basename(download)} ${buffer.length} bytes`)

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await cdp.send('Page.navigate', { url: BASE + '/admin/bills' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, `[...document.querySelectorAll('input[type=checkbox][aria-label^="选择"]')].some((el) => el.getBoundingClientRect().width > 0)`, '手机账单列表', 10000)
  await clickExpression(cdp, session, `[...document.querySelectorAll('input[type=checkbox][aria-label^="选择"]')].find((el) => el.getBoundingClientRect().width > 0)`, '手机账单复选框')
  await clickExpression(cdp, session, `[...document.querySelectorAll('button')].find((el) => (el.innerText || '').includes('生成 PDF') && el.offsetParent !== null)`, '手机生成 PDF')
  await waitFor(cdp, session, `[...document.querySelectorAll('.modal-panel,.dialog-panel')].some((el) => el.offsetParent !== null && (el.innerText || '').includes('批量生成账单 PDF'))`, '手机 PDF 弹窗')
  const mobileFooter = await ev(cdp, session, `[...document.querySelectorAll('.modal-panel,.dialog-panel')].filter((el) => el.offsetParent !== null && (el.innerText || '').includes('批量生成账单 PDF')).some((el) => [...el.querySelectorAll('button')].some((b) => (b.innerText || '').trim() === '生成并下载 ZIP' && b.getBoundingClientRect().width > 0))`)
  check('手机 PDF 弹窗底部操作可见', mobileFooter)
  check('PDF 场景无 JS 异常', errors.length === 0, errors.join(' | '))
  process.stdout.write('BILL_PDF_E2E_PASS\n')
} catch (error) {
  process.stdout.write('BILL_PDF_E2E_FAIL ' + (error.stack || error) + '\n')
  process.exitCode = 1
} finally {
  await cleanupFixture(token, ledgerId, {
    billIds: fixtures.map((item) => item.bill.id),
    tenantIds: fixtures.map((item) => item.tenant.id),
    roomIds: fixtures.map((item) => item.room.id),
  })
  await stopBrowser(browser, cdp)
}
