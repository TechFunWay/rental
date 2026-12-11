import { launchSafeBrowser, CDP } from './cdp-safe.mjs'

const BASE = process.env.RENTAL_BASE_URL || 'http://127.0.0.1:18910'
const USER = process.env.RENTAL_E2E_USER || 'weiyi'
const PASS = process.env.RENTAL_E2E_PASS || 'admin123'
const PORT = Number(process.env.RENTAL_E2E_CDP_PORT || 20029)
const run = Date.now().toString().slice(-7)
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const out = []
function check(name, ok, detail = '') {
  out.push({ name, ok: !!ok, detail })
  process.stdout.write(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ' :: ' + detail : ''}\n`)
  if (!ok) throw new Error(name + (detail ? ' :: ' + detail : ''))
}

const browser = await launchSafeBrowser(PORT)
const cdp = await CDP.connect(browser.version)
let session
const errors = []
async function ev(expression) { return cdp.evaluate(session, expression) }
async function waitFor(expression, label, timeout = 20000) {
  const end = Date.now() + timeout
  while (Date.now() < end) {
    try { if (await ev(expression)) return } catch {}
    await sleep(150)
  }
  throw new Error('等待超时:' + label)
}
async function nav(path) {
  await cdp.send('Page.navigate', { url: BASE + path }, session)
  await cdp.waitReady(session)
  await sleep(700)
}
async function api(method, url, body) {
  return ev(`(async()=>{const r=await fetch(${JSON.stringify(url)},{method:${JSON.stringify(method)},headers:{'Content-Type':'application/json','Authorization':'Bearer '+localStorage.getItem('rental.token')},body:${JSON.stringify(body === undefined ? null : JSON.stringify(body))}});return{status:r.status,json:await r.json()}})()`)
}
async function clickTextIncludes(text) {
  const point = await ev(`(()=>{const el=[...document.querySelectorAll('button')].find(x=>(x.innerText||'').includes(${JSON.stringify(text)}));if(!el)return null;el.scrollIntoView({behavior:'instant',block:'center'});const r=el.getBoundingClientRect();return{x:r.x+r.width/2,y:r.y+r.height/2,w:r.width,h:r.height}})()`)
  if (!point || point.w <= 0 || point.h <= 0) throw new Error('找不到可见按钮:' + text)
  await cdp.click(session, point.x, point.y)
  await sleep(500)
}
async function clickInRow(rowText, buttonText) {
  const point = await ev(`(()=>{const row=[...document.querySelectorAll('tr')].find(x=>(x.innerText||'').includes(${JSON.stringify(rowText)}));if(!row)return null;const b=[...row.querySelectorAll('button')].find(x=>(x.innerText||'').trim()===${JSON.stringify(buttonText)});if(!b)return null;b.scrollIntoView({behavior:'instant',block:'center'});const r=b.getBoundingClientRect();return{x:r.x+r.width/2,y:r.y+r.height/2,w:r.width,h:r.height}})()`)
  if (!point || point.w <= 0 || point.h <= 0) throw new Error('找不到行内按钮:' + rowText + '/' + buttonText)
  await cdp.click(session, point.x, point.y)
  await sleep(500)
}
async function clickWithFallback(expression, label) {
  const point = await ev(`(()=>{const el=(${expression});if(!el)return null;el.scrollIntoView({behavior:'instant',block:'center'});const r=el.getBoundingClientRect();return{x:r.x+r.width/2,y:r.y+r.height/2,w:r.width,h:r.height}})()`)
  if (!point || point.w <= 0 || point.h <= 0) throw new Error('找不到可见元素:' + label)
  const hit = await ev(`(()=>{const el=(${expression});const h=document.elementFromPoint(${point.x},${point.y});return!!(h&&el&&(h===el||el.contains(h)||h.contains(el)))})()`)
  if (hit) await cdp.click(session, point.x, point.y)
  else await ev(`(${expression}).click()`)
  await sleep(500)
}

async function dismissOverlays() {
  for (let i = 0; i < 4; i++) {
    const label = await ev(`[...document.querySelectorAll('button')].map(b=>(b.innerText||'').trim()).find(t=>['稍后再说','暂不支持','以后再说'].includes(t))`)
    if (!label) return
    await cdp.clickText(session, label)
    await sleep(200)
  }
}

let roomId = 0, tenantId = 0, defaultFeeId = 0, specialFeeId = 0
const billIds = []
try {
  session = await cdp.open(BASE + '/login', 1440, 900)
  cdp.on('Runtime.exceptionThrown', session, (p) => errors.push(String(p.exceptionDetails?.exception?.description || p.exceptionDetails?.text || 'unknown')))
  await waitFor(`document.querySelectorAll('input').length>=2`, '登录表单')
  await cdp.typeSelector(session, 'input[autocomplete="username"]', USER)
  await cdp.typeSelector(session, 'input[autocomplete="current-password"]', PASS)
  await cdp.pressKey(session, 'Enter')
  await waitFor(`location.pathname.startsWith('/admin') || document.body.innerText.includes('总览')`, '管理后台')
  await sleep(800)
  await dismissOverlays()

  const ledgers = await api('GET', '/api/rental/ledgers/mine')
  const ledgerId = ledgers.json.data[0].id
  const roomNo = 'P2-' + run
  const tenantName = '租户计费验收-' + run
  const room = await api('POST', '/api/rental/rooms', { community: 'P2验收', room_no: roomNo, default_rent: 1000, default_sanitation_fee: 20, default_management_fee: 30, elec_price: 0.8, gas_price: 2.5 })
  roomId = Number(room.json?.data?.id || 0)
  if (!roomId) throw new Error('建房失败:' + JSON.stringify(room.json))
  const tenant = await api('POST', '/api/rental/tenants', {
    room_id: roomId, name: tenantName, move_in_date: '2026-01-01', deposit: 1000,
    rent_override: 800, sanitation_fee_override: 0, management_fee_override: 25,
    elec_price_override: 1.0, gas_price_override: null,
  })
  tenantId = Number(tenant.json?.data?.id || 0)
  if (!tenantId) throw new Error('建租户失败:' + JSON.stringify(tenant.json))

  const firstBill = await api('POST', '/api/rental/bills', { room_id: roomId, period: '2026-12' })
  if (firstBill.json.code !== 0) throw new Error('建单失败:' + JSON.stringify(firstBill.json))
  const bill1 = firstBill.json.data
  billIds.push(bill1.id)
  check('租户租金覆盖优先', bill1.rent === 800, JSON.stringify({ rent: bill1.rent, sanitation: bill1.sanitation_fee, management: bill1.management_fee }))
  check('租户显式0覆盖卫生费', bill1.sanitation_fee === 0, String(bill1.sanitation_fee))
  check('租户管理费覆盖', bill1.management_fee === 25, String(bill1.management_fee))
  check('租户电价覆盖与燃气继承', bill1.elec_price === 1 && bill1.gas_price === 2.5, JSON.stringify({ elec: bill1.elec_price, gas: bill1.gas_price }))
  check('账单记录租户归属', bill1.tenant_id === tenantId, String(bill1.tenant_id))

  const defaultFee = await api('POST', '/api/rental/fee-items', { name: '默认停车费-' + run, cycle: 'monthly', default_amount: 10, enabled: true })
  if (defaultFee.json.code !== 0) throw new Error('建默认费用失败:' + JSON.stringify(defaultFee.json))
  defaultFeeId = defaultFee.json.data.id
  const specialFee = await api('POST', `/api/rental/tenants/${tenantId}/fee-items`, {
    fee_key: 'p2_network_' + run, name: '网络费', amount: 50, cycle: 'monthly', enabled: true, receipt_hidden: false, start_period: '', end_period: '', sort: 1,
  })
  if (specialFee.json.code !== 0) throw new Error('建特殊费用失败:' + JSON.stringify(specialFee.json))
  specialFeeId = specialFee.json.data.id
  const secondBill = await api('POST', '/api/rental/bills', { room_id: roomId, period: '2027-01' })
  if (secondBill.json.code !== 0) throw new Error('建第二单失败:' + JSON.stringify(secondBill.json))
  const bill2 = secondBill.json.data
  billIds.push(bill2.id)
  const detail2 = await api('GET', `/api/rental/bills/${bill2.id}`)
  const items = detail2.json.data?.items || detail2.json.data?.bill_items || []
  const names = items.map((x) => x.name)
  check('租户特殊费用入账', names.includes('网络费'), JSON.stringify(names))
  check('台账默认费用未被特殊费用替换', names.includes('默认停车费-' + run), JSON.stringify(names))

  const settings = {
    fields: { tenant: false, period: true, cycle: true, coverage: true, issue_date: true, paid: false, outstanding: false, issuer: true, remark: true, contact: false, signature: true, readings: true, unit_price: true },
    custom_fields: [{ key: 'p2_note', label: '备注', value: '租户专属收据', enabled: true, sort: 1 }],
  }
  const savedSettings = await api('PUT', `/api/rental/tenants/${tenantId}/receipt-settings`, settings)
  check('租户收据偏好保存', savedSettings.json.code === 0, JSON.stringify(savedSettings.json))
  const thirdBill = await api('POST', '/api/rental/bills', { room_id: roomId, period: '2027-02' })
  if (thirdBill.json.code !== 0) throw new Error('建第三单失败:' + JSON.stringify(thirdBill.json))
  const bill3 = thirdBill.json.data
  billIds.push(bill3.id)
  check('账单保存收据偏好快照', bill3.receipt_settings?.fields?.tenant === false && bill3.receipt_settings?.custom_fields?.[0]?.value === '租户专属收据', JSON.stringify(bill3.receipt_settings))
  const changed = { ...settings, fields: { ...settings.fields, tenant: true } }
  await api('PUT', `/api/rental/tenants/${tenantId}/receipt-settings`, changed)
  const detail3 = await api('GET', `/api/rental/bills/${bill3.id}`)
  check('历史账单收据快照不随租户设置改变', detail3.json.data?.bill?.receipt_settings?.fields?.tenant === false, JSON.stringify(detail3.json.data?.bill?.receipt_settings?.fields))

  await nav('/admin/tenants')
  await dismissOverlays()
  await cdp.typeSelector(session, 'input[placeholder="搜索姓名 / 电话 / 标签…"]', tenantName)
  await cdp.pressKey(session, 'Enter')
  await sleep(800)
  await waitFor(`document.body.innerText.includes(${JSON.stringify(tenantName)})`, '租户列表')
  await clickInRow(tenantName, '编辑')
  await waitFor(`document.body.innerText.includes('租金与单价覆盖（按租户）') && document.body.innerText.includes('常设特殊费用') && document.body.innerText.includes('本租户收据显示')`, '租户 P2 表单')
  await dismissOverlays()
  const rentChecked = await ev(`(()=>{const label=[...document.querySelectorAll('label')].find(x=>(x.innerText||'').includes('自定义房租'));return !!label?.querySelector('input[type=checkbox]')?.checked})()`)
  check('租户表单显示租金覆盖', rentChecked === true)
  const specialVisible = await ev(`document.body.innerText.includes('网络费') && document.body.innerText.includes('50 元 / 月付')`)
  check('租户表单显示特殊费用', specialVisible === true)
  await waitFor(`[...document.querySelectorAll('.dialog-panel input')].some(x=>x.value==='租户专属收据')`, '租户收据自定义字段')
  const receiptVisible = await ev(`[...document.querySelectorAll('.dialog-panel input')].some(x=>x.value==='租户专属收据')`)
  check('租户表单显示收据覆盖', receiptVisible === true)
  await ev(`[...document.querySelectorAll('p')].find(x=>(x.innerText||'').includes('租金与单价覆盖'))?.scrollIntoView({behavior:'instant',block:'center'})`)
  await sleep(300)
  await cdp.screenshot(session, 'p2-tenant-billing-form.png')
  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await sleep(500)
  const mobileOverflow = await ev(`Math.max(document.documentElement.scrollWidth-document.documentElement.clientWidth,(document.querySelector('.dialog-panel')?.scrollWidth||0)-(document.querySelector('.dialog-panel')?.clientWidth||0))`)
  check('P2 表单手机无横向溢出', mobileOverflow <= 0, String(mobileOverflow))
  await cdp.screenshot(session, 'p2-tenant-billing-mobile.png')
  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false }, session)
  await sleep(300)

  await ev(`(()=>{const label=[...document.querySelectorAll('label')].find(x=>(x.innerText||'').includes('自定义房租'));const input=label?.parentElement?.querySelector('input[type=number]');if(!input)throw new Error('missing rent input');const setter=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value')?.set;setter.call(input,'900');input.dispatchEvent(new Event('input',{bubbles:true}));return true})()`)
  await sleep(300)
  await clickWithFallback(`[...document.querySelectorAll('.dialog-panel')].find(d=>d.offsetParent!==null)?.querySelector('button[type="submit"]')`, '保存租户')
  await sleep(2000)
  await dismissOverlays()
  const updatedTenant = await api('GET', `/api/rental/tenants?keyword=${encodeURIComponent(tenantName)}&pageSize=10`)
  const updatedRow = updatedTenant.json.data.items.find((x) => x.id === tenantId)
  check('租户表单保存租金覆盖', updatedRow?.rent_override === 900, String(updatedRow?.rent_override))

  check('页面无 JS 异常', errors.length === 0, errors.join(' | '))
  const shot = await cdp.screenshot(session, 'p2-tenant-billing-e2e.png')
  process.stdout.write('P2_TENANT_BILLING_E2E_PASS count=' + out.length + ' screenshot=' + shot + '\n')
} catch (error) {
  try { if (session) await cdp.screenshot(session, 'p2-tenant-billing-e2e-failure.png') } catch {}
  process.stdout.write('P2_TENANT_BILLING_E2E_FAIL ' + (error.stack || String(error)) + '\n')
  process.exitCode = 1
} finally {
  cdp.close()
  browser.child.kill('SIGTERM')
}
