import { mkdir, writeFile } from 'node:fs/promises'
import path from 'node:path'
import {
  BASE, OUTPUT_DIR, api, check, clickExpression, clickText, dismissOverlays, ev, getAppVersion,
  getLedgerId, login, openAuthenticatedPage, sleep, startBrowser, stopBrowser, waitFor,
} from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const run = Date.now().toString().slice(-8)
const roomNos = ['CASE-A-' + run, 'CASE-B-' + run, 'CASE-C-' + run, 'CASE-D-' + run]
const roomInputs = [
  { community: '级联小区', building: '1栋', unit: '1单元', floor: '2' },
  { community: '级联小区', building: '1栋', unit: '2单元', floor: '3' },
  { community: '级联小区', building: '2栋', unit: '1单元', floor: '1' },
  { community: '级联二区', building: '9栋', unit: '9单元', floor: '9' },
]
const rooms = []
for (let index = 0; index < roomInputs.length; index++) {
  rooms.push(await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, {
    ...roomInputs[index], house_type: 'estate', room_no: roomNos[index], default_rent: 1000 + index,
  }, token))
}
const tenants = []
for (const [index, room] of [rooms[0], rooms[3]].entries()) {
  tenants.push(await api('POST', `/api/rental/tenants?ledger_id=${ledgerId}`, {
    room_id: room.id, name: `级联租户-${run}-${index}`, deposit: 0,
  }, token))
}
let browser, cdp, session
const roomRequests = []
const exportRequests = []
const paymentRequests = []
const billExportRequests = []
const tenantRequests = []
const tenantExportRequests = []
const errors = []

async function selectExpression(targetCdp, targetSession, expression, value) {
  await ev(targetCdp, targetSession, `(() => {
    const el = (${expression});
    if (!el) throw new Error('missing cascade select');
    el.value = ${JSON.stringify(value)};
    el.dispatchEvent(new Event('change', { bubbles: true }));
  })()`)
  await sleep(650)
}

async function screenshot(targetCdp, targetSession, name) {
  await mkdir(OUTPUT_DIR, { recursive: true })
  const { data } = await targetCdp.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }, targetSession)
  const file = path.join(OUTPUT_DIR, name)
  await writeFile(file, Buffer.from(data, 'base64'))
}

async function navigate(route) {
  await cdp.send('Page.navigate', { url: BASE + route }, session)
  await cdp.waitReady(session)
  await sleep(900)
  await dismissOverlays(cdp, session)
}

try {
  ;({ browser, cdp } = await startBrowser(20051))
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/rooms', width: 1280, height: 900, version })
  await cdp.send('Network.enable', {}, session)
  cdp.on('Runtime.exceptionThrown', session, (params) => errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  cdp.on('Runtime.consoleAPICalled', session, (params) => { if (params.type === 'error') errors.push((params.args || []).map((arg) => arg.value ?? arg.description ?? '').join(' ')) })
  cdp.on('Network.requestWillBeSent', session, (params) => {
    if (params.request.url.includes('/api/rental/rooms')) roomRequests.push(new URL(params.request.url).searchParams)
    if (params.request.url.includes('/api/rental/rooms/export')) exportRequests.push(new URL(params.request.url).searchParams)
    if (params.request.url.includes('/api/rental/payments')) paymentRequests.push(new URL(params.request.url).searchParams)
    if (params.request.url.includes('/api/rental/export')) billExportRequests.push(new URL(params.request.url).searchParams)
    if (params.request.url.includes('/api/rental/tenants/export')) tenantExportRequests.push(new URL(params.request.url).searchParams)
    else if (params.request.url.includes('/api/rental/tenants')) tenantRequests.push(new URL(params.request.url).searchParams)
  })
  await waitFor(cdp, session, `document.body.innerText.includes(${JSON.stringify(roomNos[0])}) && document.body.innerText.includes(${JSON.stringify(roomNos[3])})`, '级联房源列表')

  await selectExpression(cdp, session, `document.querySelector('select[aria-label="区域筛选"]')`, '级联小区')
  check('楼栋选项按小区收窄', await ev(cdp, session, `(() => { const el = document.querySelector('select[aria-label="楼栋筛选"]'); const values = [...el.options].map((o) => o.value); return values.includes('1栋') && values.includes('2栋') && !values.includes('9栋'); })()`))
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="楼栋筛选"]')`, '1栋')
  check('单元选项按楼栋收窄', await ev(cdp, session, `(() => { const el = document.querySelector('select[aria-label="单元筛选"]'); const values = [...el.options].map((o) => o.value); return values.includes('1单元') && values.includes('2单元'); })()`))
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="单元筛选"]')`, '1单元')
  check('楼层选项按单元收窄', await ev(cdp, session, `(() => { const el = document.querySelector('select[aria-label="楼层筛选"]'); const values = [...el.options].map((o) => o.value); return values.includes('2') && !values.includes('3'); })()`))
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="楼层筛选"]')`, '2')
  const lastRoomParams = roomRequests.at(-1)
  check('房源请求携带完整级联参数', lastRoomParams?.get('community') === '级联小区' && lastRoomParams?.get('building') === '1栋' && lastRoomParams?.get('unit') === '1单元' && lastRoomParams?.get('floor') === '2', lastRoomParams?.toString())
  await clickText(cdp, session, '导出房源')
  await sleep(800)
  const exportParams = exportRequests.at(-1)
  check('房源导出携带完整级联参数', exportParams?.get('community') === '级联小区' && exportParams?.get('building') === '1栋' && exportParams?.get('unit') === '1单元' && exportParams?.get('floor') === '2', exportParams?.toString())

  const visibleCombo = `[...document.querySelectorAll('[role="combobox"]')].find((el) => el.getBoundingClientRect().width > 0)`
  await clickExpression(cdp, session, visibleCombo, '打开级联房源下拉')
  await waitFor(cdp, session, `!!document.querySelector('input[type="search"]')`, '级联房源搜索框')
  check('房源选项按完整级联收窄', await ev(cdp, session, `[...document.querySelectorAll('[role="option"]')].some((el) => (el.innerText || '').includes(${JSON.stringify(roomNos[0])})) && ![...document.querySelectorAll('[role="option"]')].some((el) => (el.innerText || '').includes(${JSON.stringify(roomNos[1])}))`))
  await cdp.pressKey(session, 'Escape')

  await selectExpression(cdp, session, `document.querySelector('select[aria-label="区域筛选"]')`, '级联二区')
  check('上游变化清空下游', await ev(cdp, session, `document.querySelector('select[aria-label="楼栋筛选"]').value === '' && document.querySelector('select[aria-label="单元筛选"]').value === '' && document.querySelector('select[aria-label="楼层筛选"]').value === '' && [...document.querySelectorAll('[role="combobox"]')].some((el) => el.getBoundingClientRect().width > 0 && (el.innerText || '').includes('全部房源'))`))
  const resetParams = roomRequests.at(-1)
  check('上游变化请求不带旧下游参数', resetParams?.get('community') === '级联二区' && !resetParams?.get('building') && !resetParams?.get('unit') && !resetParams?.get('floor') && !resetParams?.get('room_id'), resetParams?.toString())

  await navigate('/admin/payments')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="区域筛选"]')`, '级联小区')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="楼栋筛选"]')`, '2栋')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="单元筛选"]')`, '1单元')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="楼层筛选"]')`, '1')
  const paymentParams = paymentRequests.at(-1)
  check('缴费请求携带 building/unit/floor', paymentParams?.get('building') === '2栋' && paymentParams?.get('unit') === '1单元' && paymentParams?.get('floor') === '1', paymentParams?.toString())

  await navigate('/admin/bills')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="区域筛选"]')`, '级联小区')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="楼栋筛选"]')`, '1栋')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="单元筛选"]')`, '1单元')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="楼层筛选"]')`, '2')
  await clickText(cdp, session, '导出')
  await sleep(800)
  const billExportParams = billExportRequests.at(-1)
  check('账单导出携带完整级联参数', billExportParams?.get('community') === '级联小区' && billExportParams?.get('building') === '1栋' && billExportParams?.get('unit') === '1单元' && billExportParams?.get('floor') === '2', billExportParams?.toString())

  await navigate('/admin/tenants')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="区域筛选"]')`, '级联小区')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="楼栋筛选"]')`, '1栋')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="单元筛选"]')`, '1单元')
  await selectExpression(cdp, session, `document.querySelector('select[aria-label="楼层筛选"]')`, '2')
  const tenantParams = tenantRequests.at(-1)
  check('租户列表携带完整级联参数', tenantParams?.get('community') === '级联小区' && tenantParams?.get('building') === '1栋' && tenantParams?.get('unit') === '1单元' && tenantParams?.get('floor') === '2', tenantParams?.toString())
  check('租户列表按级联过滤', await ev(cdp, session, `document.body.innerText.includes(${JSON.stringify(tenants[0].name)}) && !document.body.innerText.includes(${JSON.stringify(tenants[1].name)})`))
  await clickText(cdp, session, '导出')
  await sleep(800)
  const tenantExportParams = tenantExportRequests.at(-1)
  check('租户导出与列表级联参数一致', tenantExportParams?.get('community') === '级联小区' && tenantExportParams?.get('building') === '1栋' && tenantExportParams?.get('unit') === '1单元' && tenantExportParams?.get('floor') === '2', tenantExportParams?.toString())
  check('租户导出按列表显示列输出Excel', tenantExportParams?.get('format') === 'xlsx' && (tenantExportParams?.get('columns') || '') === 'name,phone,room,building,unit,floor,billing,move_in_date,lease_end_date,move_out_date,deposit,active,notes', tenantExportParams?.toString())
  check('租户列表显示楼栋单元楼层列', await ev(cdp, session, `['楼栋','单元','楼层'].every((label) => [...document.querySelectorAll('th')].some((th) => (th.innerText || '').includes(label)))`))
  await clickExpression(cdp, session, `document.querySelector('input[aria-label="选择本页全部租户"]')`, '勾选本页租户')
  await sleep(200)
  check('勾选后导出按钮显示已选数', await ev(cdp, session, `[...document.querySelectorAll('button')].some((el) => (el.innerText || '').startsWith('导出') && (el.innerText || '').includes('已选 1'))`))
  await clickExpression(cdp, session, `[...document.querySelectorAll('button')].find((el) => (el.innerText || '').startsWith('导出'))`, '导出勾选租户')
  await sleep(800)
  const tenantCheckedExport = tenantExportRequests.at(-1)
  check('勾选导出仅包含勾选行', tenantCheckedExport?.get('ids') === String(tenants[0].id) && (tenantCheckedExport?.get('columns') || '').includes('building'), tenantCheckedExport?.toString())
  await clickExpression(cdp, session, `document.querySelector('input[aria-label="选择本页全部租户"]')`, '取消勾选')
  await sleep(300)
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '租户列设置')
  const notesToggle = `[...document.querySelectorAll('label')].find((el) => (el.innerText || '').trim() === '备注')?.querySelector('input[type=checkbox]')`
  await clickExpression(cdp, session, notesToggle, '隐藏备注列')
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '关闭租户列设置')
  await sleep(300)
  await clickText(cdp, session, '导出')
  await sleep(800)
  const tenantExportParams2 = tenantExportRequests.at(-1)
  check('隐藏备注列后导出不含备注', !(tenantExportParams2?.get('columns') || '').split(',').includes('notes') && (tenantExportParams2?.get('columns') || '').includes('building'), tenantExportParams2?.toString())
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '租户列设置')
  await clickText(cdp, session, '恢复默认')
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '关闭租户列设置')
  await sleep(300)

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await navigate('/admin/rooms')
  await clickExpression(cdp, session, `[...document.querySelectorAll('button')].find((el) => el.className.includes('w-full') && el.className.includes('px-3.5'))`, '展开手机级联筛选')
  const mobileOverflow = await ev(cdp, session, `({ scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth, selects: document.querySelectorAll('select[aria-label$="筛选"]').length })`)
  check('375px 级联筛选无横向溢出', mobileOverflow.scroll <= mobileOverflow.client + 1 && mobileOverflow.selects >= 4, JSON.stringify(mobileOverflow))
  await screenshot(cdp, session, 'room-cascade-mobile.png')

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false }, session)
  await navigate('/admin/rooms')
  const desktopOverflow = await ev(cdp, session, `({ scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth })`)
  check('1280px 级联筛选无横向溢出', desktopOverflow.scroll <= desktopOverflow.client + 1, JSON.stringify(desktopOverflow))
  await screenshot(cdp, session, 'room-cascade-desktop.png')

  check('级联场景无 JS/console error', errors.length === 0, errors.join(' | '))
  console.log('ROOM_CASCADE_E2E_PASS ' + JSON.stringify({ mobileOverflow, desktopOverflow }))
} finally {
  for (const tenant of tenants) {
    if (tenant?.id) await api('DELETE', `/api/rental/tenants/${tenant.id}?ledger_id=${ledgerId}`, undefined, token)
  }
  for (const room of rooms) {
    if (room?.id) await api('DELETE', `/api/rental/rooms/${room.id}?ledger_id=${ledgerId}`, undefined, token)
  }
  await stopBrowser(browser, cdp)
}
