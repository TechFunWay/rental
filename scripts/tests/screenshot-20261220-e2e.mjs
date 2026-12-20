// screenshot-20261220-e2e.mjs — 周五粉丝截图 3 个界面问题的无头浏览器验收：
//  A. 带自定义表的账单：编辑弹窗不再把 custom_meter_* 当自定义费用提交，能保存；
//  B. 账单有自定义减项（协议减免 −20）时：收款弹窗默认勾选、合计=欠缴额、能确认收款；
//  C. 有上期多交结转时：收款弹窗出现「上期多交结转」行，勾选合计 = 欠缴额，能确认；
//  D. 退租结算：把电费清空（v-model.number 得 ''）后，费用合计不能变成 3501.5 万。
import path from 'node:path'
import { mkdir } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, login, getLedgerId, getAppVersion, startBrowser, stopBrowser, api, check } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-screenshot-20261220')
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const q = `ledger_id=${ledgerId}`

let safe, pw, page
let roomA, tenantA, roomB, tenantB, billA, billB1, billB2, meter
try {
  // 开启结转（台账设置接口）——给 C 场景造上期多交 100。
  await api('PUT', `/api/rental/ledgers/${ledgerId}/settings`, { settings: { rental_carryover_enabled: 'true' } }, token)
  // A/B: 1000 房租 + 自定义表 36 = 1036；之后加协议减免 -20 → 1016。
  roomA = await api('POST', `/api/rental/rooms?${q}`, { room_no: 'F20A-' + run, default_rent: 1000 }, token)
  tenantA = await api('POST', `/api/rental/tenants?${q}`, { room_id: roomA.id, name: '截图甲' + run }, token)
  meter = await api('POST', `/api/rental/custom-meters?${q}`, { name: '商业水表', unit: '度', price: 4.5, room_id: roomA.id }, token)
  await api('POST', `/api/rental/custom-meter-readings?${q}`, { meter_id: meter.id, period: '2026-08', now: 8 }, token)
  billA = await api('POST', `/api/rental/bills?${q}`, { room_id: roomA.id, period: '2026-08' }, token)
  check('A 账单含自定义表 36 元', Math.abs(Number(billA.total_amount) - 1036) < 0.011, String(billA.total_amount))
  // C: 一月收 1100（多交 100）→ 二月 carry_in=-100、payable=900。
  roomB = await api('POST', `/api/rental/rooms?${q}`, { room_no: 'F20B-' + run, default_rent: 1000 }, token)
  tenantB = await api('POST', `/api/rental/tenants?${q}`, { room_id: roomB.id, name: '截图乙' + run }, token)
  billB1 = await api('POST', `/api/rental/bills?${q}`, { room_id: roomB.id, period: '2026-01' }, token)
  await api('POST', `/api/rental/bills/${billB1.id}/pay?${q}`, { amount: 1100 }, token)
  billB2 = await api('POST', `/api/rental/bills?${q}`, { room_id: roomB.id, period: '2026-02' }, token)
  check('C 二月 carry_in=-100 payable=900', Math.abs(Number(billB2.carry_in) + 100) < 0.011 && Math.abs(Number(billB2.payable) - 900) < 0.011, JSON.stringify({ carry_in: billB2.carry_in, payable: billB2.payable }))
  // D: 另建一个有未结账单的租户，退租结算的建议金额里才有非零项。
  const roomC = await api('POST', `/api/rental/rooms?${q}`, { room_no: 'F20C-' + run, default_rent: 1000 }, token)
  const tenantC = await api('POST', `/api/rental/tenants?${q}`, { room_id: roomC.id, name: '截图丙' + run }, token)
  await api('POST', `/api/rental/bills?${q}`, { room_id: roomC.id, period: '2026-03' }, token)

  const boot = await startBrowser(20061)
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
  }, { token, ledgerId, version })
  page = await ctx.newPage()
  const pageErrors = []
  page.on('pageerror', (e) => pageErrors.push(String(e)))

  // ---------- A: 编辑带自定义表的账单 ----------
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('抄表账单'), null, { timeout: 20000 })
  await page.locator('input[placeholder="搜索房号或租户…"]:visible').first().fill(roomA.room_no)
  await page.locator('button:visible').filter({ hasText: '查询' }).first().click()
  const rowA = page.locator('tr').filter({ hasText: roomA.room_no }).first()
  await rowA.waitFor({ timeout: 15000 })
  await rowA.getByRole('button', { name: '编辑', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('编辑账单'), null, { timeout: 15000 })
  await page.waitForTimeout(300)
  const editModal = page.locator('.modal-panel').filter({ hasText: '编辑账单' }).last()
  const editText = await editModal.innerText()
  check('A 编辑弹窗打开', editText.includes('本单自定义费用'))
  check('A 自定义表不再当成可编辑自定义费用（无 商业水表 行）', (await editModal.locator('input[placeholder="项目名称，如维修费"]').count()) === 0, String(await editModal.locator('input[placeholder="项目名称，如维修费"]').count()))
  check('A 提示系统明细 36 元计入合计', editText.includes('另有系统按抄表生成的明细') && editText.includes('36.00'), editText.slice(-400).replace(/\n/g, ' | '))
  const editorA = editModal.locator('section[aria-labelledby="bill-extra-items-title"]')
  await editorA.getByRole('button', { name: '+ 添加' }).click()
  await page.waitForTimeout(200)
  await editModal.locator('input[aria-label="第 1 个项目名称"]').fill('协议减免')
  await editModal.locator('select[aria-label="第 1 个项目加减方向"]').selectOption('subtract')
  await editModal.locator('input[aria-label="第 1 个项目金额"]').fill('20')
  await page.waitForTimeout(200)
  const totalLabel = await editModal.innerText()
  check('A 编辑弹窗应付合计 1,016.00', totalLabel.includes('1,016.00'), totalLabel.slice(-300).replace(/\n/g, ' | '))
  await page.screenshot({ path: path.join(OUT, 'A-edit-bill-custom-meter.png') })
  const putResp = page.waitForResponse((r) => r.url().includes(`/api/rental/bills/${billA.id}`) && r.request().method() === 'PUT', { timeout: 15000 })
  await editModal.getByRole('button', { name: '保存', exact: true }).click()
  const putJson = await (await putResp).json()
  check('A 保存成功（不再报 custom_meter 保留 key）', putJson.code === 0, JSON.stringify(putJson).slice(0, 300))
  await page.waitForTimeout(600)
  let detailA = (await api('GET', `/api/rental/bills/${billA.id}?${q}`, undefined, token))
  const keysA = detailA.items.map((x) => x.key)
  check('A 保存后自定义表明细仍在且 36 元', detailA.items.some((x) => x.key.startsWith('custom_meter_') && Math.abs(Number(x.amount) - 36) < 0.011), JSON.stringify(keysA))
  check('A 保存后减免明细 −20 且 extra_amount=16', Math.abs(Number(detailA.bill.extra_amount) - 16) < 0.011 && Math.abs(Number(detailA.bill.total_amount) - 1016) < 0.011, JSON.stringify({ extra: detailA.bill.extra_amount, total: detailA.bill.total_amount }))

  // ---------- B: 登记收款默认勾选减项，能确认收款 ----------
  const rowA2 = page.locator('tr').filter({ hasText: roomA.room_no }).first()
  await rowA2.getByRole('button', { name: '收款', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('登记收款'), null, { timeout: 15000 })
  await page.waitForTimeout(400)
  const payModal = page.locator('.modal-panel').filter({ hasText: '登记收款' }).last()
  const discountLabel = payModal.locator('label').filter({ hasText: '协议减免' }).first()
  check('B 收款弹窗出现协议减免行', (await discountLabel.count()) === 1)
  check('B 协议减免默认勾选', await discountLabel.locator('input[type=checkbox]').isChecked())
  const payInputVal = await payModal.locator('input[aria-label="本次收款合计"]').inputValue()
  check('B 本次收款合计 = 1016', Math.abs(Number(payInputVal) - 1016) < 0.011, payInputVal)
  await page.screenshot({ path: path.join(OUT, 'B-pay-negative-extra.png') })
  const payRespP = page.waitForResponse((r) => r.url().includes(`/api/rental/bills/${billA.id}/pay`) && r.request().method() === 'POST', { timeout: 15000 })
  await payModal.getByRole('button', { name: '确认收款', exact: true }).click()
  const payJson = await (await payRespP).json()
  check('B 确认收款成功（负数分摊被接受）', payJson.code === 0, JSON.stringify(payJson).slice(0, 300))
  await page.waitForTimeout(600)
  detailA = await api('GET', `/api/rental/bills/${billA.id}?${q}`, undefined, token)
  check('B 收款后已收 1016 / 已缴清', Math.abs(Number(detailA.bill.paid_amount) - 1016) < 0.011 && detailA.bill.status === 'paid', JSON.stringify({ paid: detailA.bill.paid_amount, status: detailA.bill.status }))
  check('B 收款后各项欠缴为 0', detailA.items.every((x) => Math.abs(Number(x.arrears)) < 0.011), JSON.stringify(detailA.items.map((x) => [x.key, x.arrears])))
  const payRowA = (detailA.payments || []).flatMap((p) => p.items || []).find((x) => x.name === '协议减免')
  check('B 收款流水分摊含协议减免 −20', !!payRowA && Math.abs(Number(payRowA.amount) + 20) < 0.011, JSON.stringify(payRowA))

  // ---------- C: 上期多交结转虚拟行 ----------
  await page.locator('input[placeholder="搜索房号或租户…"]:visible').first().fill(roomB.room_no)
  await page.locator('button:visible').filter({ hasText: '查询' }).first().click()
  await page.waitForTimeout(500)
  const rowB2 = page.locator('tr').filter({ hasText: roomB.room_no }).filter({ hasText: '2026-02' }).first()
  await rowB2.waitFor({ timeout: 15000 })
  await rowB2.getByRole('button', { name: '收款', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('登记收款'), null, { timeout: 15000 })
  await page.waitForTimeout(400)
  const payModalB = page.locator('.modal-panel').filter({ hasText: '登记收款' }).last()
  const payTextB = await payModalB.innerText()
  check('C 收款弹窗出现上期多交结转行', payTextB.includes('上期多交结转'), payTextB.slice(0, 600).replace(/\n/g, ' | '))
  const carryLabel = payModalB.locator('label').filter({ hasText: '上期多交结转' }).first()
  check('C 上期多交结转默认勾选', await carryLabel.locator('input[type=checkbox]').isChecked())
  const payInputB = await payModalB.locator('input[aria-label="本次收款合计"]').inputValue()
  check('C 本次收款合计 = 900（=欠缴额）', Math.abs(Number(payInputB) - 900) < 0.011, payInputB)
  await page.screenshot({ path: path.join(OUT, 'C-pay-carry-in.png') })
  const payRespB = page.waitForResponse((r) => r.url().includes(`/api/rental/bills/${billB2.id}/pay`) && r.request().method() === 'POST', { timeout: 15000 })
  await payModalB.getByRole('button', { name: '确认收款', exact: true }).click()
  const payJsonB = await (await payRespB).json()
  check('C 上期结转参与按项目收款后确认成功', payJsonB.code === 0, JSON.stringify(payJsonB).slice(0, 300))
  await page.waitForTimeout(500)
  const detailB2 = await api('GET', `/api/rental/bills/${billB2.id}?${q}`, undefined, token)
  check('C 收款后已收 900 / 已缴清', Math.abs(Number(detailB2.bill.paid_amount) - 900) < 0.011 && detailB2.bill.status === 'paid', JSON.stringify({ paid: detailB2.bill.paid_amount, status: detailB2.bill.status }))

  // ---------- D: 退租结算空输入不再拼接成 3501.5 万 ----------
  await page.goto(BASE + '/admin/tenants', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('租户管理'), null, { timeout: 20000 })
  await page.locator('input[placeholder="搜索姓名 / 电话 / 标签…"]:visible').first().fill(tenantC.name)
  await page.locator('button:visible').filter({ hasText: '搜索' }).first().click()
  await page.waitForTimeout(500)
  const trow = page.locator('tr').filter({ hasText: tenantC.name }).first()
  await trow.waitFor({ timeout: 15000 })
  await trow.getByRole('button', { name: /更多操作/ }).click()
  await page.locator('[role="menu"]').getByRole('button', { name: '退租结算', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('确认结算金额'), null, { timeout: 15000 })
  await page.waitForTimeout(500)
  const settle = page.locator('.modal-panel').filter({ hasText: '退租结算' }).last()
  const elecInput = settle.locator('label').filter({ hasText: /^电费/ }).locator('input').first()
  await elecInput.fill('')
  await page.waitForTimeout(400)
  const settleText = await settle.innerText()
  const m = settleText.match(/费用合计\s*￥([\d,]+\.\d+)/)
  const charges = m ? Number(m[1].replace(/,/g, '')) : NaN
  check('D 清空电费后费用合计是有限的小数额（不是 3501.5 万）', Number.isFinite(charges) && charges > 0 && charges < 100000, String(charges))
  check('D 页面没有 35,015,000 这类天文数字', !settleText.includes('35,015,000') && !settleText.includes('35,014,700'), settleText.slice(0, 300).replace(/\n/g, ' | '))
  await page.screenshot({ path: path.join(OUT, 'D-settlement-empty-input.png') })
  await page.setViewportSize({ width: 375, height: 667 })
  await page.waitForTimeout(300)
  const ov = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, iw: window.innerWidth }))
  check('D 375 宽退租结算弹窗无横向溢出', ov.sw <= ov.iw + 1, JSON.stringify(ov))
  await page.screenshot({ path: path.join(OUT, 'D-settlement-mobile-375.png') })

  check('全程无页面脚本异常', pageErrors.length === 0, pageErrors.join(' | '))
  console.log('SCREENSHOT_20261220_E2E_PASS')
} catch (e) {
  try { if (page) await page.screenshot({ path: path.join(OUT, 'fail.png') }) } catch {}
  console.log('SCREENSHOT_20261220_E2E_FAIL ' + (e.stack || e))
  process.exitCode = 1
} finally {
  try { await pw?.close() } catch {}
  try { await stopBrowser(safe, null) } catch {}
  process.exit(process.exitCode || 0)
}
