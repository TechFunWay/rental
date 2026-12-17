// custom-order-include-e2e.mjs — 合并欠账计入目标账期本期正常费用（粉丝截图场景回放）
import path from 'node:path'
import { mkdir, readFile } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, startBrowser, stopBrowser, api, getLedgerId } from './e2e-helpers.mjs'
const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-custom-order-include')
await mkdir(OUT, { recursive: true })
const token = (await readFile('/tmp/tk.txt', 'utf8')).trim()
const ledgerId = await getLedgerId(token)
const check = (name, ok, detail = '') => { console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail ? ' :: ' + detail : '')); if (!ok) throw new Error(name + (detail ? ' :: ' + detail : '')) }
let safe, pw, page
let roomId = 0, tenantId = 0, sourceBillId = 0, customBillId = 0
let roomNo = ''
try {
  const stamp = Date.now().toString().slice(-7)
  roomNo = 'FANINC-' + stamp
  const room = await api('POST', '/api/rental/rooms?ledger_id=' + ledgerId, { room_no: roomNo, default_rent: 320, default_sanitation_fee: 0, default_management_fee: 0 }, token)
  roomId = Number(room.id)
  const tenant = await api('POST', '/api/rental/tenants?ledger_id=' + ledgerId, { room_id: roomId, name: 'FAN合并测试-' + stamp, move_in_date: '2026-01-01' }, token)
  tenantId = Number(tenant.id)
  const source = await api('POST', '/api/rental/bills?ledger_id=' + ledgerId, { room_id: roomId, period: '2026-11' }, token)
  sourceBillId = Number(source.id)
  check('准备粉丝场景：来源单本期费用=320', Number(source.total_amount) === 320 && Number(source.rent) === 320, JSON.stringify({ id: source.id, total: source.total_amount, rent: source.rent }))
  safe = (await startBrowser(20050)).browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
  const ctx = await pw.newContext({ viewport: { width: 1440, height: 900 } })
  await ctx.addInitScript((d) => { localStorage.setItem('rental.token', d.token); localStorage.setItem('rental.current_ledger', String(d.ledgerId)); localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now())); localStorage.setItem('rental.donate_permanent_suppressed', '1') }, { token, ledgerId })
  page = await ctx.newPage()
  const errs = []; page.on('pageerror', (e) => errs.push(String(e)))
  await page.goto(BASE + '/admin/tenants', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('租户管理'), null, { timeout: 20000 })
  await page.waitForTimeout(700)
  await page.getByRole('button', { name: '合并欠账', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('自定义订单 / 合并欠账'), null, { timeout: 10000 })
  const modal = page.locator('.dialog-panel:visible').filter({ hasText: '自定义订单 / 合并欠账' }).last()
  const roomCombo = modal.getByRole('combobox').first()
  await roomCombo.click(); await page.waitForTimeout(250)
  const search = page.getByPlaceholder('搜索房号 / 区域 / 楼栋 / 租户').last()
  await search.fill(roomNo); await page.waitForTimeout(350)
  await page.locator('[role="option"]:visible').filter({ hasText: roomNo }).first().click()
  await page.waitForFunction((rn) => document.body.innerText.includes(rn) && document.body.innerText.includes('来源账单'), roomNo, { timeout: 15000 })
  await page.waitForTimeout(800)
  let modalText = await modal.innerText()
  check('弹窗显示计入本期正常费用勾选项且默认勾选', modalText.includes('计入目标账期的本期正常费用') && await modal.locator('label').filter({ hasText: '计入目标账期的本期正常费用' }).locator('input[type=checkbox]').isChecked())
  await page.waitForFunction(() => document.body.innerText.includes('本期正常费用：￥320.00'), null, { timeout: 15000 })
  check('目标账期正常费用自动算出 320', (await modal.innerText()).includes('本期正常费用：￥320.00'))
  const sourceLabel = modal.locator('label').filter({ hasText: '2026-11' }).first()
  check('来源账单已出现', (await sourceLabel.count()) === 1, `count=${await sourceLabel.count()}`)
  await sourceLabel.locator('input[type=checkbox]').check(); await page.waitForTimeout(500)
  await page.waitForFunction(() => document.body.innerText.includes('640.00'), null, { timeout: 5000 })
  modalText = await modal.innerText()
  check('默认勾选后预览应付 = 旧欠320 + 本期320 = 640', modalText.includes('640.00'), modalText.replace(/\n/g, ' | ').slice(-700))
  await page.screenshot({ path: path.join(OUT, 'fan-custom-order-include-preview.png') })
  const incCb = modal.locator('label').filter({ hasText: '计入目标账期的本期正常费用' }).locator('input[type=checkbox]')
  await incCb.uncheck(); await page.waitForTimeout(200)
  modalText = await modal.innerText()
  check('取消计入本期费用后回到旧口径 320', modalText.includes('320.00') && !modalText.includes('640.00') && modalText.includes('当前只合并历史欠账'), modalText.replace(/\n/g, ' | ').slice(-500))
  await incCb.check(); await page.waitForTimeout(200)
  check('重新勾选后回到 640', (await modal.innerText()).includes('640.00'))
  await modal.getByPlaceholder('如：2026 年历史欠账合并').fill('FAN截图场景合并')
  let respP = page.waitForResponse((r) => r.url().includes('/api/rental/custom-orders') && r.request().method() === 'POST')
  await modal.getByRole('button', { name: '生成合并欠账订单', exact: true }).click()
  let resp = await respP; const payload = await resp.json()
  check('合并欠账创建成功', resp.status() === 200 && payload.code === 0, String(resp.status()))
  customBillId = Number(payload.data?.id || 0)
  check('新单应付 = 本期租金320 + 旧欠320 = 640', Number(payload.data?.total_amount) === 640 && Number(payload.data?.rent) === 320 && Number(payload.data?.extra_amount) === 320, JSON.stringify({ total: payload.data?.total_amount, rent: payload.data?.rent, extra: payload.data?.extra_amount, payable: payload.data?.payable }))
  await page.waitForTimeout(500)
  const detail = await api('GET', '/api/rental/bills/' + customBillId + '?ledger_id=' + ledgerId, undefined, token)
  const items = detail.items || []
  const rentItem = items.find((x) => x.key === 'rent')
  const debtItems = items.filter((x) => String(x.key).startsWith('custom-order-source:'))
  const itemSum = items.reduce((sum, x) => sum + Number(x.amount || 0), 0)
  check('明细含本期租金320和历史欠账320，合计=640', Number(rentItem?.amount) === 320 && debtItems.length === 1 && Number(debtItems[0].amount) === 320 && Math.abs(itemSum - 640) < 0.005, JSON.stringify(items.map((x) => ({ key: x.key, name: x.name, amount: x.amount }))))
  check('未重复带入上期结转', Number(payload.data?.carry_in) === 0, String(payload.data?.carry_in))
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('本月应缴（元）'), null, { timeout: 15000 })
  await page.waitForTimeout(500)
  check('账单列表出现新合并单行', (await page.locator('body').innerText()).includes('FAN截图场景合并') || (await page.locator('body').innerText()).includes(roomNo))
  check('验收全程无页面脚本异常', errs.length === 0, errs.slice(0, 3).join(' | '))
  console.log('CUSTOM_ORDER_INCLUDE_E2E_PASS')
} catch (e) { console.error('CUSTOM_ORDER_INCLUDE_E2E_FAIL', e.stack || e.message); process.exitCode = 1 }
finally {
  try { if (customBillId) await api('DELETE', '/api/rental/custom-orders/' + customBillId + '?ledger_id=' + ledgerId, undefined, token) } catch (e) { console.error('delete custom order failed', e.message) }
  try { if (sourceBillId) await api('DELETE', '/api/rental/bills/' + sourceBillId + '?ledger_id=' + ledgerId, undefined, token) } catch (e) { console.error('delete source bill failed', e.message) }
  try { if (tenantId) await api('DELETE', '/api/rental/tenants/' + tenantId + '?ledger_id=' + ledgerId, undefined, token) } catch (e) { console.error('delete tenant failed', e.message) }
  try { if (roomId) await api('DELETE', '/api/rental/rooms/' + roomId + '?ledger_id=' + ledgerId, undefined, token) } catch (e) { console.error('delete room failed', e.message) }
  try { await page?.context().close() } catch {}
  try { await pw?.close() } catch {}
  await stopBrowser(safe, null)
  process.exit(process.exitCode || 0)
}