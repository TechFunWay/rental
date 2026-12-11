import { mkdir, writeFile } from 'node:fs/promises'
import path from 'node:path'
import {
  BASE, OUTPUT_DIR, api, check, clickExpression, dismissOverlays, ev, fillSelector, getAppVersion,
  getLedgerId, login, openAuthenticatedPage, sleep, startBrowser, stopBrowser, waitFor,
} from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const run = Date.now().toString().slice(-8)
const roomNo = 'SEARCH-' + run
const tenantName = '搜索租户' + run
const room = await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, {
  house_type: 'estate', community: '搜索验收小区', room_no: roomNo,
  building: '2栋', unit: '3单元', floor: '5', default_rent: 1000,
}, token)
const extraRooms = []
for (let index = 0; index < 55; index++) {
  extraRooms.push(await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, {
    house_type: 'estate', community: '搜索验收小区', room_no: `BULK-${run}-${index}`,
    building: `${(index % 5) + 1}栋`, unit: `${(index % 3) + 1}单元`, floor: String((index % 10) + 1), default_rent: 800,
  }, token))
}
const tenant = await api('POST', `/api/rental/tenants?ledger_id=${ledgerId}`, {
  room_id: room.id, name: tenantName, deposit: 0, create_first_bill: false,
}, token)
let browser, cdp, session
const paymentRequests = []
const errors = []

async function screenshot(targetCdp, targetSession, name) {
  await mkdir(OUTPUT_DIR, { recursive: true })
  const { data } = await targetCdp.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }, targetSession)
  const file = path.join(OUTPUT_DIR, name)
  await writeFile(file, Buffer.from(data, 'base64'))
}

async function openRoomSelect() {
  const trigger = `[...document.querySelectorAll('[role="combobox"]')].find((el) => el.getBoundingClientRect().width > 0)`
  await clickExpression(cdp, session, trigger, '打开房源下拉')
  await waitFor(cdp, session, `!!document.querySelector('input[type="search"]')`, '房源搜索框')
}

async function searchRoom(text) {
  await fillSelector(cdp, session, 'input[type="search"]', text)
  await sleep(250)
}

try {
  ;({ browser, cdp } = await startBrowser(20050))
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/payments', width: 1280, height: 900, version })
  await cdp.send('Network.enable', {}, session)
  cdp.on('Runtime.exceptionThrown', session, (params) => errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  cdp.on('Runtime.consoleAPICalled', session, (params) => { if (params.type === 'error') errors.push((params.args || []).map((arg) => arg.value ?? arg.description ?? '').join(' ')) })
  cdp.on('Network.requestWillBeSent', session, (params) => {
    if (params.request.url.includes('/api/rental/payments')) {
      paymentRequests.push(new URL(params.request.url).searchParams.get('room_id') || '')
    }
  })
  await waitFor(cdp, session, `document.body.innerText.includes('收款记录')`, '收款记录页')
  await dismissOverlays(cdp, session)

  await openRoomSelect()
  const initialOptionCount = await ev(cdp, session, `document.querySelectorAll('[role="option"]').length`)
  check('RoomSelect 限量渲染', initialOptionCount <= 51 && initialOptionCount >= 50, String(initialOptionCount))
  await ev(cdp, session, `(() => { const list = document.querySelector('[role="listbox"]'); list.scrollTop = list.scrollHeight; list.dispatchEvent(new Event('scroll', { bubbles: true })); })()`)
  await sleep(350)
  const loadedOptionCount = await ev(cdp, session, `document.querySelectorAll('[role="option"]').length`)
  check('RoomSelect 滚动加载更多', loadedOptionCount > initialOptionCount, `${initialOptionCount} -> ${loadedOptionCount}`)
  await searchRoom(roomNo)
  check('按房号搜索', await ev(cdp, session, `[...document.querySelectorAll('[role="option"]')].some((el) => (el.innerText || '').includes(${JSON.stringify(roomNo)}))`))
  await searchRoom('搜索验收小区')
  check('按小区搜索', await ev(cdp, session, `[...document.querySelectorAll('[role="option"]')].some((el) => (el.innerText || '').includes('搜索验收小区'))`))
  await searchRoom('2栋 3单元 5')
  check('按楼栋单元楼层搜索', await ev(cdp, session, `[...document.querySelectorAll('[role="option"]')].some((el) => (el.innerText || '').includes(${JSON.stringify(roomNo)}))`))
  await searchRoom(tenantName)
  check('按租户搜索', await ev(cdp, session, `[...document.querySelectorAll('[role="option"]')].some((el) => (el.innerText || '').includes(${JSON.stringify(roomNo)}))`))

  await searchRoom(roomNo)
  await cdp.pressKey(session, 'ArrowDown')
  await cdp.pressKey(session, 'Enter')
  await waitFor(cdp, session, `!document.querySelector('input[type="search"]')`, '键盘选择后关闭')
  await sleep(800)
  check('键盘回车选择房源', await ev(cdp, session, `[...document.querySelectorAll('[role="combobox"]')].some((el) => (el.innerText || '').includes(${JSON.stringify(roomNo)}))`))
  check('选择后无 JS 异常', errors.length === 0, errors.join(' | '))
  check('筛选请求携带 room_id', paymentRequests.includes(String(room.id)), JSON.stringify(paymentRequests))

  await openRoomSelect()
  await cdp.pressKey(session, 'Escape')
  check('Escape 关闭下拉', await ev(cdp, session, `!document.querySelector('input[type="search"]')`))
  await openRoomSelect()
  await clickExpression(cdp, session, `document.querySelector('h1')`, '点击外部关闭')
  check('点击外部关闭下拉', await ev(cdp, session, `!document.querySelector('input[type="search"]')`))

  await clickExpression(cdp, session, `document.querySelector('button[aria-label="清空房源"]')`, '清空房源')
  await sleep(700)
  check('清空后恢复全部房源', await ev(cdp, session, `[...document.querySelectorAll('[role="combobox"]')].some((el) => (el.innerText || '').includes('全部房源'))`))
  check('清空后请求不带 room_id', paymentRequests.at(-1) === '', JSON.stringify(paymentRequests))

  await openRoomSelect()
  await clickExpression(cdp, session, `[...document.querySelectorAll('[role="option"]')].find((el) => (el.innerText || '').trim() === '全部房源')`, '选择全部房源')
  await sleep(500)
  check('全部房源选项可选中', await ev(cdp, session, `[...document.querySelectorAll('[role="combobox"]')].some((el) => (el.innerText || '').includes('全部房源'))`))

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await cdp.send('Page.navigate', { url: BASE + '/admin/payments' }, session)
  await cdp.waitReady(session)
  await sleep(800)
  await dismissOverlays(cdp, session)
  await clickExpression(cdp, session, `[...document.querySelectorAll('button')].find((el) => el.className.includes('w-full') && el.className.includes('px-3.5'))`, '展开手机筛选')
  await openRoomSelect()
  await searchRoom(roomNo)
  const mobileOverflow = await ev(cdp, session, `({ scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth, option: !!document.querySelector('[role="option"]') })`)
  check('375px 房源下拉无横向溢出', mobileOverflow.scroll <= mobileOverflow.client + 1 && mobileOverflow.option, JSON.stringify(mobileOverflow))
  await screenshot(cdp, session, 'room-select-mobile.png')
  await cdp.pressKey(session, 'Escape')

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false }, session)
  await cdp.send('Page.navigate', { url: BASE + '/admin/tenants' }, session)
  await cdp.waitReady(session)
  await sleep(800)
  await dismissOverlays(cdp, session)
  await clickExpression(cdp, session, `[...document.querySelectorAll('button')].find((el) => (el.innerText || '').includes('登记租户'))`, '登记租户')
  await waitFor(cdp, session, `!!document.querySelector('.modal-shell')`, '登记租户弹窗')
  await clickExpression(cdp, session, `[...document.querySelectorAll('.modal-shell label')].find((el) => (el.innerText || '').includes('显示已租房间'))?.querySelector('input[type="checkbox"]')`, '显示已租房间')
  const formTrigger = `document.querySelector('.modal-shell [role="combobox"]')`
  await clickExpression(cdp, session, formTrigger, '打开表单房源下拉')
  // 面板 teleport 到 body（避开弹窗 overflow-hidden 裁剪），选项在 document 层查找。
  await waitFor(cdp, session, `!!document.querySelector('input[type="search"]')`, '表单房源搜索框')
  await fillSelector(cdp, session, 'input[type="search"]', roomNo)
  await sleep(250)
  check('表单房源下拉可搜索', await ev(cdp, session, `[...document.querySelectorAll('[role="option"]')].some((el) => (el.innerText || '').includes(${JSON.stringify(roomNo)}))`))
  await cdp.pressKey(session, 'ArrowDown')
  await cdp.pressKey(session, 'Enter')
  check('表单房源下拉可选择', await ev(cdp, session, `[...document.querySelectorAll('.modal-shell [role="combobox"]')].some((el) => (el.innerText || '').includes(${JSON.stringify(roomNo)}))`))

  check('房源搜索场景无 JS 异常', errors.length === 0, errors.join(' | '))
  console.log('ROOM_SELECT_E2E_PASS ' + JSON.stringify({ roomNo, tenantName, mobileOverflow }))
} finally {
  if (tenant?.id) await api('DELETE', `/api/rental/tenants/${tenant.id}?ledger_id=${ledgerId}`, undefined, token)
  if (room?.id) await api('DELETE', `/api/rental/rooms/${room.id}?ledger_id=${ledgerId}`, undefined, token)
  for (const extra of extraRooms) {
    if (extra?.id) await api('DELETE', `/api/rental/rooms/${extra.id}?ledger_id=${ledgerId}`, undefined, token)
  }
  await stopBrowser(browser, cdp)
}
