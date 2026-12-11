import { mkdir, writeFile } from 'node:fs/promises'
import path from 'node:path'
import {
  BASE, OUTPUT_DIR, api, check, clickExpression, clickText, dismissOverlays, ev, fillSelector, getAppVersion,
  getLedgerId, login, openAuthenticatedPage, sleep, startBrowser, stopBrowser, waitFor,
} from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const run = Date.now().toString().slice(-8)
const estateRoomNo = 'ESTATE-' + run
const ruralRoomNo = 'RURAL-' + run
const uiRoomNo = 'UI-' + run
const estate = await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, {
  house_type: 'estate', community: '形态验收', room_no: estateRoomNo,
  building: '1栋', unit: '1单元', floor: '3', default_rent: 1200,
}, token)
const rural = await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, {
  house_type: 'rural', community: '形态验收村', room_no: ruralRoomNo,
  building: '', unit: '', floor: '', default_rent: 900,
}, token)
let browser, cdp, session
let lastHouseTypeQuery = ''
let updatePayload = null
let createPayload = null
const errors = []

async function selectExpression(targetCdp, targetSession, expression, value) {
  await ev(targetCdp, targetSession, `(() => {
    const el = (${expression});
    if (!el) throw new Error('missing select');
    el.value = ${JSON.stringify(value)};
    el.dispatchEvent(new Event('change', { bubbles: true }));
  })()`)
  await sleep(900)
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
  await sleep(800)
  await dismissOverlays(cdp, session)
}

async function openRoomEditor(roomNo) {
  const expression = `(() => {
    const row = [...document.querySelectorAll('tbody tr')].find((el) => (el.innerText || '').includes(${JSON.stringify(roomNo)}));
    return row && [...row.querySelectorAll('button')].find((el) => (el.innerText || '').trim() === '编辑');
  })()`
  await clickExpression(cdp, session, expression, '编辑 ' + roomNo)
  await waitFor(cdp, session, `!!document.querySelector('.modal-shell')`, '房源编辑弹窗')
}

async function openRoomDetail(roomNo) {
  const expression = `(() => {
    const row = [...document.querySelectorAll('tbody tr')].find((el) => (el.innerText || '').includes(${JSON.stringify(roomNo)}));
    return row && [...row.querySelectorAll('button')].find((el) => (el.innerText || '').trim() === '详情');
  })()`
  await clickExpression(cdp, session, expression, '详情 ' + roomNo)
  await waitFor(cdp, session, `[...document.querySelectorAll('.dialog-panel')].some((el) => (el.innerText || '').includes('房源详情'))`, '房源详情弹窗')
}

try {
  ;({ browser, cdp } = await startBrowser(20049))
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/rooms', width: 1280, height: 900, version })
  await cdp.send('Network.enable', {}, session)
  cdp.on('Runtime.exceptionThrown', session, (params) => errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  cdp.on('Network.requestWillBeSent', session, (params) => {
    if (params.request.url.includes('/api/rental/rooms')) {
      lastHouseTypeQuery = new URL(params.request.url).searchParams.get('house_type') || ''
    }
    if (params.request.method === 'PUT' && params.request.url.includes('/api/rental/rooms/')) {
      try { updatePayload = JSON.parse(params.request.postData || '{}') } catch { updatePayload = null }
    }
    if (params.request.method === 'POST' && params.request.url.includes('/api/rental/rooms')) {
      try { createPayload = JSON.parse(params.request.postData || '{}') } catch { createPayload = null }
    }
  })

  await waitFor(cdp, session, `document.body.innerText.includes(${JSON.stringify(estateRoomNo)}) && document.body.innerText.includes(${JSON.stringify(ruralRoomNo)})`, '两种形态房源列表')
  // 抄表底数（水/电/燃气）必须出现在列表表头与列设置里（2026-12-10 用户要求补全水的信息）
  check('列表显示抄表底数列', await ev(cdp, session, `[...document.querySelectorAll('thead th')].some((th) => (th.innerText || '').includes('抄表底数'))`))
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '打开列设置')
  await sleep(300)
  check('列设置含抄表底数', await ev(cdp, session, `[...document.querySelectorAll('label')].some((el) => (el.innerText || '').includes('抄表底数'))`))
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '关闭列设置')
  await sleep(200)
  check('列表显示小区住宅徽标', await ev(cdp, session, `document.body.innerText.includes('小区住宅')`))
  check('列表显示自建房民房徽标', await ev(cdp, session, `document.body.innerText.includes('自建房 / 民房')`))

  const styleSelect = `[...document.querySelectorAll('select')].find((el) => [...el.options].some((option) => (option.textContent || '').trim() === '全部类型'))`
  await selectExpression(cdp, session, styleSelect, 'estate')
  check('类型筛选请求携带 house_type', lastHouseTypeQuery === 'estate', lastHouseTypeQuery)
  await waitFor(cdp, session, `document.body.innerText.includes(${JSON.stringify(estateRoomNo)}) && !document.body.innerText.includes(${JSON.stringify(ruralRoomNo)})`, '小区住宅筛选结果')
  await selectExpression(cdp, session, styleSelect, 'rural')
  check('民房筛选请求携带 house_type', lastHouseTypeQuery === 'rural', lastHouseTypeQuery)
  await waitFor(cdp, session, `document.body.innerText.includes(${JSON.stringify(ruralRoomNo)}) && !document.body.innerText.includes(${JSON.stringify(estateRoomNo)})`, '自建房民房筛选结果')
  await selectExpression(cdp, session, styleSelect, '')

  await clickExpression(cdp, session, `[...document.querySelectorAll('button')].find((el) => (el.innerText || '').includes('新增房源'))`, '新增房源')
  await waitFor(cdp, session, `!!document.querySelector('.modal-shell')`, '新增房源弹窗')
  await clickExpression(cdp, session, `[...document.querySelectorAll('.modal-shell button')].find((el) => (el.innerText || '').trim() === '自建房 / 民房')`, '选择自建房民房')
  check('新增弹窗显示所在区域', await ev(cdp, session, `document.querySelector('.modal-shell').innerText.includes('所在区域')`))
  await fillSelector(cdp, session, '.modal-shell input[placeholder="如 双联村 / XX路XX号，可留空"]', '形态验收村')
  await fillSelector(cdp, session, '.modal-shell input[placeholder="如 1栋"]', 'A栋')
  await fillSelector(cdp, session, '.modal-shell input[placeholder="如 1单元"]', 'A单元')
  await fillSelector(cdp, session, '.modal-shell input[placeholder="如 3"]', '2')
  await fillSelector(cdp, session, '.modal-shell input[placeholder^="如 101"]', uiRoomNo)
  await clickText(cdp, session, '保存')
  await waitFor(cdp, session, `!document.querySelector('.modal-shell')`, '新增房源保存')
  await waitFor(cdp, session, `document.body.innerText.includes(${JSON.stringify(uiRoomNo)})`, '新增民房房源行')
  check('新增提交 house_type', createPayload?.house_type === 'rural', JSON.stringify(createPayload))
  check('民房新增提交选填位置字段', createPayload?.building === 'A栋' && createPayload?.unit === 'A单元' && createPayload?.floor === '2', JSON.stringify(createPayload))

  await openRoomEditor(estateRoomNo)
  check('编辑回显小区住宅', await ev(cdp, session, `[...document.querySelectorAll('.modal-shell button')].find((el) => (el.innerText || '').trim() === '小区住宅')?.className.includes('bg-brand-500/10')`))
  check('小区住宅显示楼栋输入', await ev(cdp, session, `!!document.querySelector('.modal-shell input[placeholder="如 1栋"]')`))
  await clickText(cdp, session, '保存')
  await waitFor(cdp, session, `!document.querySelector('.modal-shell')`, '小区住宅编辑保存')
  check('编辑提交 house_type', updatePayload?.house_type === 'estate', JSON.stringify(updatePayload))

  await openRoomEditor(ruralRoomNo)
  check('编辑回显自建房民房', await ev(cdp, session, `[...document.querySelectorAll('.modal-shell button')].find((el) => (el.innerText || '').trim() === '自建房 / 民房')?.className.includes('bg-brand-500/10')`))
  check('民房仍显示楼栋单元楼层', await ev(cdp, session, `!!document.querySelector('.modal-shell input[placeholder="如 1栋"]') && !!document.querySelector('.modal-shell input[placeholder="如 1单元"]') && !!document.querySelector('.modal-shell input[placeholder="如 3"]')`))
  check('PC 位置字段两行布局', await ev(cdp, session, `(() => { const building = document.querySelector('.modal-shell input[placeholder="如 1栋"]').getBoundingClientRect(); const unit = document.querySelector('.modal-shell input[placeholder="如 1单元"]').getBoundingClientRect(); const floor = document.querySelector('.modal-shell input[placeholder="如 3"]').getBoundingClientRect(); const room = document.querySelector('.modal-shell input[placeholder^="如 101"]').getBoundingClientRect(); return Math.abs(building.top - unit.top) < 2 && Math.abs(floor.top - room.top) < 2 && floor.top > building.top; })()`))
  await clickExpression(cdp, session, `[...document.querySelectorAll('.modal-shell button')].find((el) => (el.innerText || '').trim() === '取消')`, '取消民房编辑')

  await openRoomDetail(ruralRoomNo)
  check('详情显示房源类型', await ev(cdp, session, `document.querySelector('.dialog-panel')?.innerText.includes('房源类型') && document.querySelector('.dialog-panel')?.innerText.includes('自建房 / 民房')`))
  await clickExpression(cdp, session, `[...document.querySelectorAll('.dialog-panel button')].find((el) => (el.innerText || '').trim() === '关闭')`, '关闭房源详情')

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await navigate('/admin/rooms')
  await waitFor(cdp, session, `document.body.innerText.includes(${JSON.stringify(ruralRoomNo)})`, '手机房源列表')
  const mobileOverflow = await ev(cdp, session, `({ scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth })`)
  check('375px 房源页无横向溢出', mobileOverflow.scroll <= mobileOverflow.client + 1, JSON.stringify(mobileOverflow))
  check('375px 卡片显示类型徽标', await ev(cdp, session, `document.body.innerText.includes('自建房 / 民房')`))
  await screenshot(cdp, session, 'room-house-style-mobile.png')

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false }, session)
  await navigate('/admin/rooms')
  await waitFor(cdp, session, `document.body.innerText.includes(${JSON.stringify(estateRoomNo)})`, '桌面房源列表')
  check('1280px 桌面表格可见', await ev(cdp, session, `!!document.querySelector('table') && document.querySelector('table').getBoundingClientRect().width > 0`))
  check('1280px 显示楼栋单元楼层列', await ev(cdp, session, `['楼栋','单元','楼层'].every((label) => [...document.querySelectorAll('th')].some((th) => (th.innerText || '').includes(label)))`))
  const desktopOverflow = await ev(cdp, session, `({ scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth })`)
  check('1280px 房源页无横向溢出', desktopOverflow.scroll <= desktopOverflow.client + 1, JSON.stringify(desktopOverflow))
  await screenshot(cdp, session, 'room-house-style-desktop.png')

  check('房源类型场景无 JS 异常', errors.length === 0, errors.join(' | '))
  console.log('ROOM_HOUSE_STYLE_E2E_PASS ' + JSON.stringify({ estateRoomNo, ruralRoomNo, mobileOverflow, desktopOverflow }))
} finally {
  const current = await api('GET', `/api/rental/rooms?ledger_id=${ledgerId}&pageSize=100`, undefined, token)
  for (const item of current.items || []) {
    if (item.room_no === uiRoomNo) await api('DELETE', `/api/rental/rooms/${item.id}?ledger_id=${ledgerId}`, undefined, token)
  }
  for (const room of [estate, rural]) {
    if (room?.id) await api('DELETE', `/api/rental/rooms/${room.id}?ledger_id=${ledgerId}`, undefined, token)
  }
  await stopBrowser(browser, cdp)
}
