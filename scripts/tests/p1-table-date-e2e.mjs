import { launchSafeBrowser, CDP } from './cdp-safe.mjs'

const BASE = process.env.RENTAL_BASE_URL || 'http://127.0.0.1:18910'
const USER = process.env.RENTAL_E2E_USER || 'weiyi'
const PASS = process.env.RENTAL_E2E_PASS || 'admin123'
const PORT = Number(process.env.RENTAL_E2E_CDP_PORT || 20028)
const run = Date.now().toString().slice(-7)
const billPeriod = `2099-${String((Number(run) % 12) + 1).padStart(2, '0')}`
const billStart = `${billPeriod}-01`
const billEnd = `${billPeriod}-${new Date(2099, Number(billPeriod.slice(5)), 0).getDate()}`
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
async function dismissOverlays() {
  for (let i = 0; i < 4; i++) {
    const label = await ev(`[...document.querySelectorAll('button')].map(b=>(b.innerText||'').trim()).find(t=>['稍后再说','暂不支持','以后再说'].includes(t))`)
    if (!label) return
    await cdp.clickText(session, label)
    await sleep(200)
  }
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
  const rooms = await api('GET', `/api/rental/rooms?pageSize=1&ledger_id=${ledgerId}`)
  const room = rooms.json.data.items[0]
  const meterIds = []
  for (const period of ['2031-01', '2031-02']) {
    const created = await api('POST', '/api/rental/meter-records', {
      room_id: room.id, period, water: 10, elec: 20, gas: 30, note: 'P1-E2E-' + run,
    })
    if (created.json.code !== 0) throw new Error('创建抄表测试记录失败:' + JSON.stringify(created.json))
    const list = await api('GET', `/api/rental/meter-records?period=${period}&room_id=${room.id}&ledger_id=${ledgerId}`)
    const rec = list.json.data.items.find((x) => x.note === 'P1-E2E-' + run)
    if (!rec) throw new Error('找不到新建抄表记录')
    meterIds.push(rec.id)
  }

  await nav('/admin/meters')
  await waitFor(`document.body.innerText.includes('抄表记录') && document.querySelectorAll('tbody tr').length>0`, '抄表列表')
  await waitFor(`!!document.querySelector('.table-scroll-top') && !!document.querySelector('.table-scroll-bottom')`, '抄表滚动条', 10000)
  const bars = await ev(`(()=>{const t=document.querySelector('.table-scroll-top');const b=document.querySelector('.table-scroll-bottom');return{top:!!t,bottom:!!b,topPos:t?getComputedStyle(t).position:'',bottomPos:b?getComputedStyle(b).position:''}})()`)
  check('抄表顶部/底部滚动条常显', bars.top && bars.bottom && bars.topPos === 'sticky' && bars.bottomPos === 'sticky', JSON.stringify(bars))
  const sortBefore = await ev(`[...document.querySelectorAll('th')].find(x=>(x.innerText||'').includes('账期'))?.getAttribute('aria-sort')`)
  await ev(`[...document.querySelectorAll('th button')].find(b=>(b.innerText||'').trim().startsWith('账期'))?.click()`)
  await sleep(700)
  const sortAfter = await ev(`[...document.querySelectorAll('th')].find(x=>(x.innerText||'').includes('账期'))?.getAttribute('aria-sort')`)
  check('抄表账期排序可切换', sortAfter === 'ascending' || sortAfter === 'descending', `${sortBefore}->${sortAfter}`)
  await ev(`[...document.querySelectorAll('th button')].find(b=>(b.innerText||'').trim().startsWith('账期'))?.click()`)
  await sleep(700)
  const widthExpr = `(()=>{const th=document.querySelector('[aria-label=\"调整账期列宽\"]')?.closest('th');if(!th)return '';const idx=[...th.parentElement.children].indexOf(th);return document.querySelectorAll('colgroup col')[idx]?.style.width||''})()`
  const widthBefore = await ev(widthExpr)
  await ev(`(()=>{const el=document.querySelector('[aria-label="调整账期列宽"]');el?.focus()})()`)
  await cdp.pressKey(session, 'ArrowRight')
  await sleep(300)
  const widthAfter = await ev(widthExpr)
  check('抄表列宽键盘可调', widthBefore !== widthAfter, `${widthBefore}->${widthAfter}`)
  for (const period of ['2031-01', '2031-02']) {
    await ev(`(()=>{const el=[...document.querySelectorAll('tbody input[type=checkbox]')].find(x=>(x.getAttribute('aria-label')||'').endsWith(${JSON.stringify(period)}));if(!el)throw new Error('missing checkbox ${period}');el.click()})()`)
  }
  await sleep(300)
  check('抄表全选/勾选状态', (await ev(`[...document.querySelectorAll('button')].some(b=>(b.innerText||'').includes('批量删除（已选 2）'))`)) === true)
  check('抄表勾选导出入口', (await ev(`[...document.querySelectorAll('button')].some(b=>(b.innerText||'').includes('导出（已选 2）'))`)) === true)
  const meterCsv = await ev(`(async()=>{const r=await fetch('/api/rental/meter-records/export?ids=${meterIds.join(',')}&ledger_id=${ledgerId}',{headers:{Authorization:'Bearer '+localStorage.getItem('rental.token')}});return{status:r.status,text:await r.text()}})()`)
  check('抄表勾选 IDs 导出', meterCsv.status === 200 && meterCsv.text.includes('P1-E2E-' + run) && meterCsv.text.includes('2031-01'), 'CSV')
  await dismissOverlays()
  await ev(`[...document.querySelectorAll('button')].find(b=>(b.innerText||'').trim().startsWith('批量删除'))?.click()`)
  await waitFor(`!!document.querySelector('.dialog-panel')`, '批量删除确认弹窗')
  await cdp.clickSelector(session, '.dialog-panel button.bg-destructive')
  await sleep(1200)
  const afterDelete = await api('GET', `/api/rental/meter-records?period_from=2031-01&period_to=2031-02&ledger_id=${ledgerId}`)
  check('抄表批量删除生效', !afterDelete.json.data.items.some((x) => meterIds.includes(x.id)), JSON.stringify(afterDelete.json.data.items.map((x) => x.id)))

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 800, height: 900, deviceScaleFactor: 1, mobile: false }, session)
  await nav('/admin/payments')
  await waitFor(`document.body.innerText.includes('收款记录') && document.querySelectorAll('tbody tr').length>0`, '收款列表')
  await waitFor(`!!document.querySelector('.table-scroll-top') && !!document.querySelector('.table-scroll-bottom')`, '收款滚动条', 10000)
  const paymentBars = await ev(`(()=>{const t=document.querySelector('.table-scroll-top');const b=document.querySelector('.table-scroll-bottom');return{top:!!t,bottom:!!b,topPos:t?getComputedStyle(t).position:'',bottomPos:b?getComputedStyle(b).position:''}})()`)
  check('收款顶部/底部滚动条常显', paymentBars.top && paymentBars.bottom && paymentBars.topPos === 'sticky' && paymentBars.bottomPos === 'sticky', JSON.stringify(paymentBars))
  await clickTextIncludes('金额（元）')
  await sleep(700)
  const paymentSort = await ev(`[...document.querySelectorAll('th')].find(x=>(x.innerText||'').includes('金额（元）'))?.getAttribute('aria-sort')`)
  check('收款金额排序可切换', paymentSort === 'ascending' || paymentSort === 'descending', String(paymentSort))
  check('收款导出入口', (await ev(`[...document.querySelectorAll('button')].some(b=>(b.innerText||'').includes('导出记录'))`)) === true)
  const paymentCsv = await ev(`(async()=>{const r=await fetch('/api/rental/payments/export?ledger_id=${ledgerId}',{headers:{Authorization:'Bearer '+localStorage.getItem('rental.token')}});return{status:r.status,text:await r.text()}})()`)
  check('收款 CSV 导出', paymentCsv.status === 200 && paymentCsv.text.includes('收款时间') && paymentCsv.text.includes('金额'), 'CSV')
  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false }, session)

  const tempBill = await api('POST', '/api/rental/bills', { room_id: room.id, period: billPeriod, rent: 1000 })
  if (tempBill.json.code !== 0) throw new Error('创建日期测试账单失败:' + JSON.stringify(tempBill.json))
  const tempBillId = tempBill.json.data.id
  await nav('/admin/bills')
  await waitFor(`document.body.innerText.includes('抄表账单') && document.querySelectorAll('tbody tr').length>0`, '账单列表')
  await clickInRow(billPeriod, '编辑')
  await waitFor(`!!document.querySelector('.dialog-panel') && document.body.innerText.includes(${JSON.stringify(billStart)}) && document.body.innerText.includes(${JSON.stringify(billEnd)})`, '账单日期点选')
  const dateValues = await ev(`[...document.querySelectorAll('.dialog-panel button')].map(x=>(x.innerText||'').trim())`)
  check('账单覆盖日期为 DateField', dateValues.some(x=>x.includes(billStart)) && dateValues.some(x=>x.includes(billEnd)), JSON.stringify(dateValues))
  await clickTextIncludes(billStart)
  await waitFor(`!!document.querySelector('.datefield-panel')`, '日期选择面板')
  check('日期选择面板可打开', (await ev(`document.querySelector('.datefield-panel')?.innerText.includes('选择日期')`)) === true)
  await cdp.clickText(session, '设置')
  await sleep(300)
  await ev(`document.querySelector('.dialog-panel button[aria-label="关闭"]')?.click()`)
  await sleep(300)
  await api('DELETE', `/api/rental/bills/${tempBillId}?ledger_id=${ledgerId}`)

  const csv = [
    '房号,租户名,月份,租金,上月水表,本月水表,上月电表,本月电表,上月燃气表,本月燃气表,水费单价,电费单价,燃气单价,卫生费,管理费,已收金额,备注',
    `P1-A${run},租户A,2026-10,1000,0,0,0,0,0,0,0,0,0,0,0,0,日期兼容A`,
    `P1-B${run},租户B,2026/11,1000,0,0,0,0,0,0,0,0,0,0,0,0,日期兼容B`,
    `P1-C${run},租户C,2026-12-01,1000,0,0,0,0,0,0,0,0,0,0,0,0,日期兼容C`,
    `P1-D${run},租户D,46388,1000,0,0,0,0,0,0,0,0,0,0,0,0,日期兼容D`,
    `P1-E${run},租户E,2026-13-01,1000,0,0,0,0,0,0,0,0,0,0,0,0,非法日期`,
  ].join('\n')
  const imported = await ev(`(async()=>{const fd=new FormData();fd.append('file',new File([${JSON.stringify(csv)}],'p1-date.csv',{type:'text/csv'}));const r=await fetch('/api/rental/import?ledger_id=${ledgerId}',{method:'POST',headers:{Authorization:'Bearer '+localStorage.getItem('rental.token')},body:fd});return{status:r.status,json:await r.json()}})()`)
  check('CSV 多格式日期导入', imported.status === 200 && imported.json.data?.created === 4 && imported.json.data?.failed === 1, JSON.stringify(imported.json))
  check('CSV 非法日期带行号/原值', imported.json.data?.errors?.[0]?.line === 6 && String(imported.json.data.errors[0].reason).includes('2026-13-01'), JSON.stringify(imported.json.data?.errors?.[0]))
  const importedBills = await api('GET', `/api/rental/bills?keyword=P1-&period_from=2026-10&period_to=2027-01&pageSize=100&ledger_id=${ledgerId}`)
  const periods = importedBills.json.data.items.filter((x) => String(x.room_no).startsWith('P1-')).map((x) => x.period).sort()
  check('CSV 日期归一化结果', JSON.stringify(periods) === JSON.stringify(['2026-10','2026-11','2026-12','2027-01']), JSON.stringify(periods))

  check('页面无 JS 异常', errors.length === 0, errors.join(' | '))
  const shot = await cdp.screenshot(session, 'p1-table-date-e2e.png')
  process.stdout.write('P1_TABLE_DATE_E2E_PASS count=' + out.length + ' screenshot=' + shot + '\n')
} catch (error) {
  try { if (session) await cdp.screenshot(session, 'p1-table-date-e2e-failure.png') } catch {}
  process.stdout.write('P1_TABLE_DATE_E2E_FAIL ' + (error.stack || String(error)) + '\n')
  process.exitCode = 1
} finally {
  cdp.close()
  browser.child.kill('SIGTERM')
}
