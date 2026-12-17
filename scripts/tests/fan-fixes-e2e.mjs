// fan-fixes-e2e.mjs — 2026-12-17 凌晨粉丝截图反馈的浏览器验收
import path from 'node:path'
import { mkdir, readFile } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, startBrowser, stopBrowser, api } from './e2e-helpers.mjs'
const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-fan-fixes')
await mkdir(OUT, { recursive: true })
const token = (await readFile('/tmp/tk.txt', 'utf8')).trim()
let safe, pw, page
let originalTenant = null
let waterChanged = false
let feeId = 0
const check = (name, ok, detail = '') => { console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail ? ' :: ' + detail : '')); if (!ok) throw new Error(name + (detail ? ' :: ' + detail : '')) }
const tenantList = async () => (await api('GET', '/api/rental/tenants?pageSize=100&ledger_id=1', undefined, token)).items
const preview = async (period) => await api('GET', '/api/rental/bills/preview?room_id=1&period=' + period + '&ledger_id=1', undefined, token)
const closePostSaveModal = async () => {
  await page.waitForTimeout(600)
  const ds = page.locator('.dialog-panel:visible')
  const n = await ds.count()
  console.log('POSTSAVE dialogs=' + n)
  for (let i = 0; i < n; i++) console.log('POSTSAVE', (await ds.nth(i).innerText()).slice(0, 90).replace(/\n/g, ' | '))
  const receipt = page.locator('.dialog-panel:visible').filter({ hasText: '入住单据' }).last()
  if (await receipt.count()) { await receipt.getByRole('button', { name: '完成', exact: true }).click(); await page.waitForTimeout(400) }
}
const openEdit = async (name) => {
  const row = page.locator('tbody tr').filter({ hasText: name }).first()
  await row.getByRole('button', { name: '编辑', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('租金与单价覆盖（按租户）'), null, { timeout: 15000 })
  await page.waitForTimeout(300)
  return page.locator('.dialog-panel:visible').filter({ hasText: '编辑租户' }).last()
}
try {
  originalTenant = (await tenantList()).find((t) => t.id === 1)
  if (!originalTenant) throw new Error('tenant 1 missing')
  safe = (await startBrowser(20048)).browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
  const ctx = await pw.newContext({ viewport: { width: 1440, height: 900 } })
  await ctx.addInitScript((d) => { localStorage.setItem('rental.token', d.token); localStorage.setItem('rental.current_ledger', '1'); localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now())); localStorage.setItem('rental.donate_permanent_suppressed', '1') }, { token })
  page = await ctx.newPage()
  const errs = []; page.on('pageerror', (e) => errs.push(String(e)))
  // 1) 账单列表的金额列头误标：实际显示 payable，却不叫应缴
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('抄表账单') && document.body.innerText.includes('本月应缴（元）'), null, { timeout: 20000 })
  const headText = await page.locator('thead').innerText()
  check('账单列表金额列头改为本月应缴且不再出现本月租金', headText.includes('本月应缴（元）') && !headText.includes('本月租金（元）'), headText.slice(0, 160).replace(/\s+/g, ' '))
  await page.screenshot({ path: path.join(OUT, 'fan-bills-label.png') })
  // 2) 抄表记录开票状态筛选（含 UI 与导出同参数）
  const unbilled = await api('GET', '/api/rental/meter-records?pageSize=100&bill_status=unbilled', undefined, token)
  const billed = await api('GET', '/api/rental/meter-records?pageSize=100&bill_status=billed', undefined, token)
  await page.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('抄表记录'), null, { timeout: 20000 })
  await page.waitForTimeout(500)
  const stateSelect = page.locator('select[aria-label="开票状态"]:visible').first()
  check('开票状态筛选下拉可见', (await stateSelect.count()) === 1)
  let respP = page.waitForResponse((r) => r.url().includes('/api/rental/meter-records?') && r.url().includes('bill_status=unbilled') && r.request().method() === 'GET')
  await stateSelect.selectOption('unbilled'); await respP; await page.waitForTimeout(500)
  let rowCount = await page.locator('tbody tr').count()
  check('未开票筛选行数', rowCount === unbilled.items.length, String(rowCount) + '/' + unbilled.items.length + ' total=' + unbilled.total)
  let listText = await page.locator('tbody').innerText()
  check('未开票筛选行显示未开票', listText.includes('未开票'), listText.slice(0, 150).replace(/\n/g, ' | '))
  await page.screenshot({ path: path.join(OUT, 'fan-meter-unbilled-filter.png') })
  respP = page.waitForResponse((r) => r.url().includes('/api/rental/meter-records?') && r.url().includes('bill_status=billed') && r.request().method() === 'GET')
  await stateSelect.selectOption('billed'); await respP; await page.waitForTimeout(500)
  rowCount = await page.locator('tbody tr').count()
  listText = await page.locator('tbody').innerText()
  check('已开票筛选行数且不含未开票', rowCount === billed.items.length && !listText.includes('未开票'), String(rowCount) + '/' + billed.items.length)
  await stateSelect.selectOption(''); await page.waitForTimeout(500)
  // 3) 录入读数 -> 只看租出房间
  await page.getByRole('button', { name: '录入读数', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('只看租出房间'), null, { timeout: 10000 })
  const meterDlg = page.locator('.dialog-panel:visible').filter({ hasText: '录入读数' }).last()
  const rentedBtn = meterDlg.getByRole('button', { name: '只看租出房间', exact: true })
  check('只看租出房间默认关闭', (await rentedBtn.getAttribute('aria-pressed')) === 'false')
  await rentedBtn.click(); await page.waitForTimeout(300)
  check('只看租出房间开启状态', (await rentedBtn.getAttribute('aria-pressed')) === 'true')
  const roomCombo = meterDlg.getByRole('combobox').first()
  await roomCombo.click(); await page.waitForTimeout(250)
  let opts = (await page.locator('[role="option"]:visible').allTextContents()).map((s) => s.trim())
  check('只看租出房间只列出在租房间', opts.some((s) => s.includes('A101')) && opts.some((s) => s.includes('C302')) && !opts.some((s) => s.includes('D401')), opts.join(' | ').slice(0, 300))
  await page.screenshot({ path: path.join(OUT, 'fan-meter-rented-only.png') })
  await page.keyboard.press('Escape'); await page.waitForTimeout(200)
  await rentedBtn.click(); await page.waitForTimeout(200)
  check('只看租出房间可取消', (await rentedBtn.getAttribute('aria-pressed')) === 'false')
  await roomCombo.click(); await page.waitForTimeout(250)
  opts = (await page.locator('[role="option"]:visible').allTextContents()).map((s) => s.trim())
  check('取消筛选后空置房可再选', opts.some((s) => s.includes('D401')), opts.join(' | ').slice(0, 300))
  await page.keyboard.press('Escape'); await page.waitForTimeout(200)
  await meterDlg.getByRole('button', { name: '取消', exact: true }).click(); await page.waitForTimeout(300)
  // 4) 租户 租金与单价覆盖 -> 自定义水费
  await page.goto(BASE + '/admin/tenants', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('租户管理'), null, { timeout: 20000 })
  await page.waitForTimeout(700)
  let td = await openEdit('李雷')
  let wlabel = td.locator('label').filter({ hasText: '自定义水费' }).first()
  check('租户覆盖区出现自定义水费', (await wlabel.count()) === 1)
  await wlabel.scrollIntoViewIfNeeded(); await page.waitForTimeout(200)
  let wcb = wlabel.locator('input[type=checkbox]')
  check('李雷原本未自定义水费', !(await wcb.isChecked()))
  await wcb.check(); await page.waitForTimeout(200)
  let wamount = td.locator('input[aria-label="水费自定义金额"]')
  let wv = await wamount.inputValue(); check('勾选自定义水费后带入全局金额', Number(wv) > 0, wv)
  await wamount.fill('6'); await page.waitForTimeout(150)
  await page.screenshot({ path: path.join(OUT, 'fan-tenant-water-custom.png') })
  respP = page.waitForResponse((r) => r.url().includes('/api/rental/tenants/1') && r.request().method() === 'PUT')
  await td.locator('button[type=submit]').last().click(); let resp = await respP;
  check('保存自定义水费成功', resp.status() === 200, String(resp.status()))
  await page.waitForTimeout(700)
  await closePostSaveModal()
  let afterWater = (await tenantList()).find((t) => t.id === 1)
  check('自定义水费写入租户字段', afterWater.water_mode === 'meter' && Number(afterWater.water_price) === 6, JSON.stringify({ mode: afterWater.water_mode, price: afterWater.water_price }))
  waterChanged = true
  td = await openEdit('李雷')
  wlabel = td.locator('label').filter({ hasText: '自定义水费' }).first(); wcb = wlabel.locator('input[type=checkbox]')
  check('保存后重开仍勾选自定义水费', await wcb.isChecked())
  await wlabel.scrollIntoViewIfNeeded(); await wcb.uncheck(); await page.waitForTimeout(200)
  respP = page.waitForResponse((r) => r.url().includes('/api/rental/tenants/1') && r.request().method() === 'PUT')
  await td.locator('button[type=submit]').last().click(); resp = await respP;
  check('取消自定义水费保存成功', resp.status() === 200, String(resp.status()))
  await page.waitForTimeout(700)
  await closePostSaveModal()
  let restore = (await tenantList()).find((t) => t.id === 1)
  check('取消自定义水费恢复跟随全局', restore.water_mode === '' && Number(restore.water_price) === 0 && Number(restore.water_monthly_fee) === 0, JSON.stringify({ mode: restore.water_mode, price: restore.water_price, monthly: restore.water_monthly_fee }))
  waterChanged = false
  // 5) 常设特殊费用减项：按账期窗口只作用这一期，UI 与预览自动算
  const base5 = await preview('2027-05')
  const base6 = await preview('2027-06')
  const feeName = 'E2E长租优惠' + Date.now().toString().slice(-5)
  const fee = await api('POST', '/api/rental/tenants/1/fee-items', { fee_key: 'e2e_fan_discount_' + Date.now(), name: feeName, amount: 30, direction: 'subtract', cycle: 'monthly', enabled: true, receipt_hidden: false, start_period: '2027-05', end_period: '2027-05', sort: 1 }, token)
  feeId = Number(fee.id)
  check('常设特殊费用创建为减项', fee.direction === 'subtract' && Number(fee.amount) === 30, JSON.stringify({ id: fee.id, direction: fee.direction }))
  const withSub = await preview('2027-05')
  check('常设减项自动扣减本期合计', Number(withSub.bill.extra_amount) === -30 && Math.abs(Number(withSub.bill.total_amount) - (Number(base5.bill.total_amount) - 30)) < 0.011, JSON.stringify({ extra: withSub.bill.extra_amount, total: withSub.bill.total_amount, base: base5.bill.total_amount }))
  check('预览明细包含负数优惠', (withSub.items || []).some((x) => x.name === feeName && Number(x.amount) === -30), JSON.stringify((withSub.items || []).filter((x) => x.name === feeName)))
  const outWindow = await preview('2027-06')
  check('窗口外不产生减项', !(outWindow.items || []).some((x) => x.name === feeName) && Number(outWindow.bill.total_amount) === Number(base6.bill.total_amount), String(outWindow.bill.total_amount))
  td = await openEdit('李雷')
  let sec = td.locator('section[aria-labelledby="tenant-fee-items-title"]')
  await sec.scrollIntoViewIfNeeded(); await page.waitForTimeout(250)
  let secText = await sec.innerText()
  check('常设特殊费用显示可加可减与减项符号', secText.includes('常设特殊费用（可加可减）') && secText.includes(feeName) && secText.includes('− 30 元 / 月付'), secText.slice(0, 300).replace(/\n/g, ' | '))
  await page.screenshot({ path: path.join(OUT, 'fan-tenant-fee-subtract.png') })
  const feeRow = sec.locator('div.rounded-lg').filter({ hasText: feeName }).first()
  await feeRow.getByRole('button', { name: '编辑', exact: true }).click(); await page.waitForTimeout(200)
  let dirSel = sec.locator('select[aria-label="常设特殊费用加减方向"]')
  check('常设费用编辑回填减方向', (await dirSel.inputValue()) === 'subtract')
  await dirSel.selectOption('add'); await page.waitForTimeout(100)
  respP = page.waitForResponse((r) => r.url().includes('/api/rental/tenants/1/fee-items/' + feeId) && r.request().method() === 'PUT')
  await sec.getByRole('button', { name: '保存', exact: true }).click(); resp = await respP;
  check('常设费用改加方向保存成功', resp.status() === 200, String(resp.status()))
  await page.waitForTimeout(600)
  check('常设费用列表改为加项符号', (await sec.innerText()).includes('+ 30 元 / 月付'))
  const withAdd = await preview('2027-05')
  check('常设费用改加后预览合计加回', Number(withAdd.bill.extra_amount) === 30 && Math.abs(Number(withAdd.bill.total_amount) - (Number(base5.bill.total_amount) + 30)) < 0.011, JSON.stringify({ extra: withAdd.bill.extra_amount, total: withAdd.bill.total_amount }))
  await page.goto(BASE + '/admin/tenants', { waitUntil: 'domcontentloaded', timeout: 30000 }); await page.waitForTimeout(700)
  // 6) 账单编辑保存失败时要透出后端原文，并验证负数加减保护
  const beforeBill = await api('GET', '/api/rental/bills/14?ledger_id=1', undefined, token)
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('本月应缴（元）'), null, { timeout: 20000 })
  await page.waitForTimeout(600)
  const billRow = page.locator('tbody tr').filter({ hasText: '2026-12' }).filter({ hasText: 'A102' }).first()
  await billRow.getByRole('button', { name: '编辑', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('编辑账单'), null, { timeout: 15000 })
  await page.waitForTimeout(300)
  const bed = page.locator('.dialog-panel:visible').filter({ hasText: '编辑账单' }).last()
  await bed.getByRole('button', { name: '+ 添加', exact: true }).click(); await page.waitForTimeout(200)
  await bed.locator('input[placeholder="项目名称，如维修费"]').last().fill('E2E负合计检查')
  await bed.locator('input[aria-label$="项目金额"]').last().fill('999999')
  await bed.locator('select[aria-label$="加减方向"]').last().selectOption('subtract')
  respP = page.waitForResponse((r) => r.url().includes('/api/rental/bills/14') && r.request().method() === 'PUT')
  await bed.locator('button[type=submit]').last().click(); resp = await respP;
  check('负合计错误由后端 400 返回', resp.status() === 400, String(resp.status()))
  await page.waitForFunction(() => document.body.innerText.includes('本期费用合计不能为负数，请调小减项金额'), null, { timeout: 10000 })
  const bedText = await bed.innerText()
  check('保存失败显示后端校验文案而非通用报错', bedText.includes('本期费用合计不能为负数，请调小减项金额') && !bedText.includes('保存失败，请重试'), bedText.slice(-160).replace(/\n/g, ' | '))
  await page.screenshot({ path: path.join(OUT, 'fan-bill-save-error.png') })
  await bed.getByRole('button', { name: '取消', exact: true }).click(); await page.waitForTimeout(300)
  const afterBill = await api('GET', '/api/rental/bills/14?ledger_id=1', undefined, token)
  check('失败保存未修改账单', Number(afterBill.bill.total_amount) === Number(beforeBill.bill.total_amount) && (afterBill.items || []).length === (beforeBill.items || []).length, String(afterBill.bill.total_amount))
  check('验收全程无页面脚本异常', errs.length === 0, errs.slice(0, 3).join(' | '))
  console.log('FAN_FIXES_E2E_PASS')
} catch (e) { console.error('FAN_FIXES_E2E_FAIL', e.stack || e.message); process.exitCode = 1 }
finally {
  try { if (waterChanged) await api('PUT', '/api/rental/tenants/1?ledger_id=1', originalTenant, token) } catch (e) { console.error('restore water failed', e.message) }
  try { if (feeId) await api('DELETE', '/api/rental/tenants/1/fee-items/' + feeId + '?ledger_id=1', undefined, token) } catch (e) { console.error('delete fee failed', e.message) }
  try { await page?.context().close() } catch {}
  try { await pw?.close() } catch {}
  await stopBrowser(safe, null)
  process.exit(process.exitCode || 0)
}
