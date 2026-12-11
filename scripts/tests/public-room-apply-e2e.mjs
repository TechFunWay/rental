import {
  BASE, api, check, clickText, fillSelector, getLedgerId, login, sleep, startBrowser, stopBrowser, waitFor,
} from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const link = await api('POST', `/api/rental/room-apply-link?ledger_id=${ledgerId}`, undefined, token)
const target = new URL(link.link, BASE).toString()
const run = Date.now().toString().slice(-8)
const community = `公开登记验收-${run}`
const roomNo = `APPLY-${run}`
let browser, cdp, session, applicationId = 0
const errors = []
try {
  ;({ browser, cdp } = await startBrowser())
  session = await cdp.open(target, 375, 667)
  cdp.on('Runtime.exceptionThrown', session, (params) => errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  await waitFor(cdp, session, `document.querySelectorAll('input').length >= 4`, '公开登记表单')
  await fillSelector(cdp, session, 'input[placeholder="如 幸福村 / 幸福小区"]', community)
  await fillSelector(cdp, session, 'input[placeholder="如 202 / 东厢房"]', roomNo)
  await fillSelector(cdp, session, 'input[placeholder="如 王村民"]', '登记验收人')
  await fillSelector(cdp, session, 'input[placeholder="便于管理员联系"]', '13800000000')
  await clickText(cdp, session, '提交登记')
  await waitFor(cdp, session, `document.body.innerText.includes('已提交，等待核对')`, '公开登记提交成功', 20000)
  const pending = await api('GET', `/api/rental/room-applications?status=pending&ledger_id=${ledgerId}`, undefined, token)
  const row = (pending.items || pending.list || pending).find((item) => item.community === community && item.room_no === roomNo)
  check('公开登记进入待核对列表', !!row, JSON.stringify(pending))
  applicationId = row.id
  check('公开登记场景无 JS 异常', errors.length === 0, errors.join(' | '))
  process.stdout.write('PUBLIC_ROOM_APPLY_E2E_PASS\n')
} catch (error) {
  process.stdout.write('PUBLIC_ROOM_APPLY_E2E_FAIL ' + (error.stack || error) + '\n')
  process.exitCode = 1
} finally {
  if (applicationId) {
    try { await api('POST', `/api/rental/room-applications/${applicationId}/reject?ledger_id=${ledgerId}`, { reason: 'E2E临时数据清理' }, token) } catch {}
  }
  await stopBrowser(browser, cdp)
}
