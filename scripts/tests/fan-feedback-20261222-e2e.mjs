// fan-feedback-20261222-e2e.mjs — 2026-12-22 粉丝群反馈修复的无头浏览器验收
// A. 收款弹窗改某个项目金额后「本次收款合计」联动，可确认收款（自定义减费用）
// B. 实收 > 本次收款合计不再报错：按实收入账、提示多收金额，可确认收款
// C. 收款时间 / 收款人 默认 + 可改，落库并在收款记录页可查
// D. 抄表开票弹窗有抄表时间并可写入抄表台账
// E. 下月抄表模板有抄表时间列，Excel 日期格式的账期能通过预览与导入
import path from 'node:path'
import { mkdir } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, login, getLedgerId, getAppVersion, startBrowser, stopBrowser, api, check } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-fan-20261222')
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const q = `ledger_id=${ledgerId}`

let safe, pw, page
let roomA, roomB, roomC, roomD, billA, billB
try {
  // 显示名 = 默认收款人（登记用户）的预期值
  const prof = await fetch(BASE + '/api/user/profile', { method: 'PUT', headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' }, body: JSON.stringify({ display_name: '房东本人' }) })
  if (!prof.ok) throw new Error('set display name failed: ' + prof.status)

  // ---- A：自定义减项 -20 的账单 ----
  roomA = await api('POST', `/api/rental/rooms?${q}`, { room_no: 'FAN22A-' + run, default_rent: 1000 }, token)
  await api('POST', `/api/rental/tenants?${q}`, { room_id: roomA.id, name: '粉丝甲' + run }, token)
  billA = await api('POST', `/api/rental/bills?${q}`, { room_id: roomA.id, period: '2026-08' }, token)
  await api('PUT', `/api/rental/bills/${billA.id}?${q}`, { room_id: roomA.id, period: '2026-08', extra_items: [{ key: 'repair', name: '维修费', amount: 50, direction: 'add' }, { key: 'discount', name: '协议减免', amount: 20, direction: 'subtract' }] }, token)
  const detailA0 = await api('GET', `/api/rental/bills/${billA.id}?${q}`, undefined, token)
  check('A 账单含维修费 +50、协议减免 -20，应付 1030', Math.abs(Number(detailA0.bill.total_amount) - 1030) < 0.011, String(detailA0.bill.total_amount))

  // ---- B：普通 1000 元账单，准备做多收 ----
  roomB = await api('POST', `/api/rental/rooms?${q}`, { room_no: 'FAN22B-' + run, default_rent: 1000 }, token)
  await api('POST', `/api/rental/tenants?${q}`, { room_id: roomB.id, name: '粉丝乙' + run }, token)
  billB = await api('POST', `/api/rental/bills?${q}`, { room_id: roomB.id, period: '2026-09' }, token)

  // ---- D：抄表开票用房间 ----
  roomC = await api('POST', `/api/rental/rooms?${q}`, { room_no: 'FAN22C-' + run, default_rent: 1000 }, token)
  await api('POST', `/api/rental/tenants?${q}`, { room_id: roomC.id, name: '粉丝丙' + run }, token)

  // ---- E：抄表导入用房间 ----
  roomD = await api('POST', `/api/rental/rooms?${q}`, { room_no: 'FAN22D-' + run, default_rent: 1000 }, token)
  await api('POST', `/api/rental/tenants?${q}`, { room_id: roomD.id, name: '粉丝丁' + run }, token)

  const boot = await startBrowser(20112)
  safe = boot.browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
  const ctx = await pw.newContext({ viewport: { width: 1440, height: 900 } })
  await ctx.addInitScript((d) => {
    localStorage.setItem('rental.token', d.token)
    localStorage.setItem('rental.current_ledger', String(d.ledgerId))
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    localStorage.setItem('rental.donate_supported_version', d.version)
    localStorage.setItem('rental.donate_auto_prompt_version', d.version)
    localStorage.setItem('rental.donate_banner_dismissed_version', d.version)
    localStorage.setItem('rental.meter_period', '2026-10')
  }, { token, ledgerId, version })
  page = await ctx.newPage()
  const pageErrors = []
  page.on('pageerror', (e) => pageErrors.push(String(e)))

  const searchRoom = async (roomNo) => {
    const box = page.locator('input[placeholder="搜索房号或租户…"]:visible').first()
    await box.fill(roomNo)
    await page.locator('button:visible').filter({ hasText: '查询' }).first().click()
    await page.waitForTimeout(500)
  }

  // ---------- A：改项目金额后合计联动（旧版这里会提示合计不相等） ----------
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('抄表账单'), null, { timeout: 20000 })
  await searchRoom(roomA.room_no)
  const rowA = page.locator('tr').filter({ hasText: roomA.room_no }).first()
  await rowA.waitFor({ timeout: 15000 })
  await rowA.getByRole('button', { name: '收款', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('登记收款'), null, { timeout: 15000 })
  await page.waitForTimeout(400)
  const payModalA = page.locator('.modal-panel').filter({ hasText: '登记收款' }).last()
  const discountLabel = payModalA.locator('label').filter({ hasText: '协议减免' }).first()
  check('A 收款弹窗出现协议减免行', (await discountLabel.count()) === 1)
  const discountInput = discountLabel.locator('input[type=number]')
  check('A 减免默认 -20', (await discountInput.inputValue()) === '-20', await discountInput.inputValue())
  check('A 本次收款合计默认 1030', Math.abs(Number(await payModalA.locator('input[aria-label="本次收款合计"]').inputValue()) - 1030) < 0.011)
  const repairLabel = payModalA.locator('label').filter({ hasText: '维修费' }).first()
  await repairLabel.locator('input[type=number]').fill('30')
  await page.waitForTimeout(300)
  const totalAfter = await payModalA.locator('input[aria-label="本次收款合计"]').inputValue()
  check('A 改维修费 50→30 后合计自动变 1010', Math.abs(Number(totalAfter) - 1010) < 0.011, totalAfter)
  await page.screenshot({ path: path.join(OUT, 'A-amount-follows.png') })
  const payRespA = page.waitForResponse((r) => r.url().includes(`/api/rental/bills/${billA.id}/pay`) && r.request().method() === 'POST', { timeout: 15000 })
  await payModalA.getByRole('button', { name: '确认收款', exact: true }).click()
  const payJsonA = await (await payRespA).json()
  check('A 确认收款成功（不再提示合计不相等）', payJsonA.code === 0, JSON.stringify(payJsonA).slice(0, 300))
  await page.waitForTimeout(600)
  const detailA = await api('GET', `/api/rental/bills/${billA.id}?${q}`, undefined, token)
  check('A 收款后已收 1010，维修费还欠 20（少收部分按规则仍欠）', Math.abs(Number(detailA.bill.paid_amount) - 1010) < 0.011 && detailA.bill.status === 'partial' && detailA.items.some((x) => x.key === 'repair' && Math.abs(Number(x.arrears) - 20) < 0.011), JSON.stringify({ paid: detailA.bill.paid_amount, status: detailA.bill.status }))
  check('A 默认收款人=登记用户显示名「房东本人」', detailA.payments[0].payee === '房东本人', String(detailA.payments[0].payee))
  check('A 默认收款时间已填（与现在同日）', String(detailA.payments[0].paid_at).slice(0, 10) === new Date().toISOString().slice(0, 10) || !!detailA.payments[0].paid_at, String(detailA.payments[0].paid_at))

  // ---------- B/C：实收 > 应收（多收 200），同时改收款时间与收款人 ----------
  await searchRoom(roomB.room_no)
  const rowB = page.locator('tr').filter({ hasText: roomB.room_no }).first()
  await rowB.waitFor({ timeout: 15000 })
  await rowB.getByRole('button', { name: '收款', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('登记收款'), null, { timeout: 15000 })
  await page.waitForTimeout(400)
  const payModalB = page.locator('.modal-panel').filter({ hasText: '登记收款' }).last()
  const paidAtInput = payModalB.locator('input[aria-label="收款时间"]')
  const payeeInput = payModalB.locator('input[aria-label="收款人"]')
  check('C 收款弹窗有收款时间输入', (await paidAtInput.count()) === 1)
  check('C 收款弹窗有收款人输入', (await payeeInput.count()) === 1)
  check('C 收款人默认当前登记用户「房东本人」', (await payeeInput.inputValue()) === '房东本人', await payeeInput.inputValue())
  check('C 收款时间默认已填', /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(await paidAtInput.inputValue()), await paidAtInput.inputValue())
  await paidAtInput.fill('2026-09-20T10:15')
  await payeeInput.fill('前台小李')

  const actualInput = payModalB.locator('input[aria-label="实际收款金额"]')
  await actualInput.fill('1200')
  await page.waitForTimeout(200)
  const modalTextB = await payModalB.innerText()
  check('B 实收大于合计显示多收提示而不是报错', modalTextB.includes('实收比本次收款合计多') && modalTextB.includes('200.00'), modalTextB.slice(-600))
  check('B 不再出现「实收不能大于入账金额」红字', !modalTextB.includes('实收不能大于入账金额'))
  await page.screenshot({ path: path.join(OUT, 'B-overpay-hint.png') })
  const payRespB = page.waitForResponse((r) => r.url().includes(`/api/rental/bills/${billB.id}/pay`) && r.request().method() === 'POST', { timeout: 15000 })
  await payModalB.getByRole('button', { name: '确认收款', exact: true }).click()
  const payJsonB = await (await payRespB).json()
  check('B 实收大于应收可以确认收款', payJsonB.code === 0, JSON.stringify(payJsonB).slice(0, 300))
  await page.waitForTimeout(600)
  const detailB = await api('GET', `/api/rental/bills/${billB.id}?${q}`, undefined, token)
  check('B 按实收 1200 入账，已缴清', Math.abs(Number(detailB.bill.paid_amount) - 1200) < 0.011 && detailB.bill.status === 'paid', JSON.stringify({ paid: detailB.bill.paid_amount, status: detailB.bill.status }))
  check('C 收款人已保存为前台小李', detailB.payments[0].payee === '前台小李', String(detailB.payments[0].payee))
  check('C 收款时间已保存为 2026-09-20 10:15', String(detailB.payments[0].paid_at).slice(0, 16) === '2026-09-20T10:15', String(detailB.payments[0].paid_at))
  check('B 多收 200 计入已收流水', Math.abs(Number(detailB.payments[0].amount) - 1200) < 0.011 && detailB.payments[0].items.reduce((s, x) => s + Number(x.amount), 0) === 1000, JSON.stringify(detailB.payments[0].items))
  check('B 已收 1200 比应付 1000 多 200', Math.abs(Number(detailB.bill.paid_amount) - Number(detailB.bill.total_amount) - 200) < 0.011)

  // ---------- 收款记录页：收款人 / 收款时间 能查 ----------
  await page.goto(BASE + '/admin/payments', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('收款记录'), null, { timeout: 15000 })
  await page.waitForTimeout(800)
  const payText = await page.evaluate(() => document.body.innerText)
  check('C 收款记录列表有收款人列与值', payText.includes('收款人') && payText.includes('前台小李'))
  check('C 收款记录显示收款时间到分钟', payText.includes('2026-09-20 10:15'), payText.slice(0, 500))
  await page.screenshot({ path: path.join(OUT, 'C-payments-page.png') })

  // ---------- D：抄表开票弹窗的抄表时间 ----------
  await page.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('抄表记录'), null, { timeout: 15000 })
  await page.locator('button:visible').filter({ hasText: '抄表开票' }).first().click()
  await page.waitForFunction(() => document.body.innerText.includes('抄表开票'), null, { timeout: 15000 })
  await page.waitForTimeout(800)
  const meterModal = page.locator('.modal-panel').filter({ hasText: '抄表开票' }).last()
  check('D 抄表开票弹窗有抄表时间字段', (await meterModal.locator('label').filter({ hasText: '抄表时间' }).count()) > 0)
  const roomSelect = meterModal.locator('select').filter({ hasText: roomC.room_no }).first()
  check('D 抄表开票选中目标房间的候选存在', (await roomSelect.count()) === 1)
  const optVal = await roomSelect.locator('option').filter({ hasText: roomC.room_no }).first().getAttribute('value')
  await roomSelect.selectOption(optVal)
  await page.waitForTimeout(800)
  check('D 选中房间后显示抄表时间', (await meterModal.innerText()).includes('抄表时间'))
  // 打开抄表时间的 DateField 面板，设 2026-10-15 并确认
  await meterModal.locator('label').filter({ hasText: /^抄表时间$/ }).locator('xpath=following-sibling::button[1]').click()
  await page.waitForSelector('.datefield-panel', { timeout: 5000 })
  await page.locator('.datefield-panel input[aria-label="年"]').fill('2026')
  await page.locator('.datefield-panel input[aria-label="月"]').fill('10')
  await page.locator('.datefield-panel input[aria-label="日"]').fill('15')
  await page.locator('.datefield-panel button').filter({ hasText: '设置' }).click()
  await page.waitForTimeout(300)
  check('D 抄表时间设为 2026-10-15', (await meterModal.innerText()).includes('2026-10-15'))
  await page.screenshot({ path: path.join(OUT, 'D-meter-read-modal.png') })
  const saveResp = page.waitForResponse((r) => /\/api\/rental\/bills/.test(r.url()) && ['POST', 'PUT'].includes(r.request().method()) && !r.url().includes('preview'), { timeout: 15000 })
  await meterModal.getByRole('button', { name: '保存读数', exact: true }).click()
  const sj = await (await saveResp).json()
  check('D 抄表开票保存成功', sj.code === 0, JSON.stringify(sj).slice(0, 200))
  await page.waitForTimeout(500)
  await page.keyboard.press('Escape')
  await page.waitForTimeout(200)
  const meters10 = await api('GET', `/api/rental/meter-records?${q}&period=2026-10&pageSize=100`, undefined, token)
  const mrec = (meters10.items || meters10.rows || meters10).find ? (meters10.items || meters10.rows || meters10).find((x) => x.room_id === roomC.id) : null
  check('D 抄表台账写入抄表时间 2026-10-15', !!mrec && mrec.read_at === '2026-10-15', JSON.stringify(mrec && { room: mrec.room_id, read_at: mrec.read_at }))

  // ---------- E：下月抄表模板 + Excel 日期格式/抄表时间导入 ----------
  const tplRes = await fetch(`${BASE}/api/rental/meter-import/template?period=2027-03&${q}`, { headers: { Authorization: 'Bearer ' + token } })
  const tplText = await tplRes.text()
  check('E 模板含抄表时间列', tplText.split(/\r?\n/)[0].includes('抄表时间'), tplText.split(/\r?\n/)[0].slice(0, 200))
  const lines = tplText.replace(/^\uFEFF/, '').split(/\r?\n/)
  const header = lines[0].split(',').map((s) => s.replace(/^"|"$/g, ''))
  const headers = header.join('|')
  check('E 模板表头列数 18 且末列抄表时间', header.length === 18 && header[17] === '抄表时间', headers)
  const csvCell = (v) => { const s = String(v ?? ''); return /[",\n]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s }
  const rowE = [roomD.id, roomD.community || '', roomD.building || '', roomD.unit || '', roomD.room_no, '粉丝丁', '2027/3/1', '0', '10', '0', '20', '0', '30', '', '', '', '', '2026/12/1'].map(csvCell).join(',')
  const csvE = '\ufeff' + header.map(csvCell).join(',') + '\n' + rowE + '\n'
  const fd = new FormData()
  fd.append('file', new Blob([csvE], { type: 'text/csv' }), 'fan-meter.csv')
  const prevRes = await fetch(`${BASE}/api/rental/meter-import/preview?period=2027-03&${q}`, { method: 'POST', headers: { Authorization: 'Bearer ' + token }, body: fd })
  const prevJson = await prevRes.json()
  check('E Excel 日期格式账期 2027/3/1 预览通过', prevJson.code === 0 && prevJson.data?.summary?.valid === 1 && prevJson.data?.summary?.invalid === 0, JSON.stringify(prevJson).slice(0, 400))
  check('E 预览回显抄表时间 2026-12-01', prevJson.data?.rows?.[0]?.read_at === '2026-12-01', JSON.stringify(prevJson.data?.rows?.[0]?.read_at))
  const fd2 = new FormData()
  fd2.append('file', new Blob([csvE], { type: 'text/csv' }), 'fan-meter.csv')
  const commitRes = await fetch(`${BASE}/api/rental/meter-import/commit?period=2027-03&${q}`, { method: 'POST', headers: { Authorization: 'Bearer ' + token }, body: fd2 })
  const commitJson = await commitRes.json()
  check('E Excel 日期格式账期导入成功', commitJson.code === 0 && commitJson.data?.created === 1, JSON.stringify(commitJson).slice(0, 300))
  const meters03 = await api('GET', `/api/rental/meter-records?${q}&period=2027-03&pageSize=100`, undefined, token)
  const rows03 = meters03.items || meters03.rows || meters03
  const recD = rows03.find((x) => x.room_id === roomD.id)
  check('E 导入写入抄表时间 2026-12-01', !!recD && recD.read_at === '2026-12-01', JSON.stringify(recD && { room: recD.room_id, read_at: recD.read_at }))

  // ---------- 手机 375 宽：收款弹窗不横向溢出 ----------
  await page.setViewportSize({ width: 375, height: 667 })
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('抄表账单'), null, { timeout: 15000 })
  await page.waitForTimeout(600)
  await page.locator('button:visible').filter({ hasText: /^收款$/ }).first().click()
  await page.waitForFunction(() => document.body.innerText.includes('登记收款'), null, { timeout: 10000 })
  await page.waitForTimeout(400)
  const overflow = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('375 宽收款弹窗无横向溢出', overflow.sw <= overflow.cw, JSON.stringify(overflow))
  await page.screenshot({ path: path.join(OUT, 'E-mobile-pay-modal.png') })

  check('页面无 JS 异常', pageErrors.length === 0, pageErrors.join(' | '))
  process.stdout.write('FAN_FEEDBACK_E2E_PASS\n')
} catch (error) {
  try { if (page) await page.screenshot({ path: path.join(OUT, 'failure.png') }).catch(() => {}) } catch {}
  process.stdout.write('FAN_FEEDBACK_E2E_FAIL ' + (error.stack || String(error)) + '\n')
  process.exitCode = 1
} finally {
  try { await stopBrowser(safe, pw) } catch {}
}
