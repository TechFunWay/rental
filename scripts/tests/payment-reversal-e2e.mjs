// payment-reversal-e2e.mjs — 2026-12-22 收款撤回与补缴体验，无头浏览器验收：
// A. 收款记录页撤回：必填理由、撤回后记录留痕（已撤回+时间+理由+撤回人）、账单回未缴；
// B. 账单详情里也可撤回；原收款流水仍显示已撤回；
// C. 部分收款 → 出现「补缴」入口与说明；开启结转后下期账单自动并入，补缴后结转归零。
import path from 'node:path'
import { mkdir } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, login, getLedgerId, getAppVersion, startBrowser, stopBrowser, api, check } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-payment-reversal-20261222')
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const q = `ledger_id=${ledgerId}`

let safe, pw, page
try {
  // 每轮从「未开启结转」起步，保证可重复跑。
  await api('PUT', `/api/rental/ledgers/${ledgerId}/settings`, { settings: { rental_carryover_enabled: 'false' } }, token)
  // 准备：两间房、两张账单。
  const roomA = await api('POST', `/api/rental/rooms?${q}`, { room_no: 'REV-A-' + run, default_rent: 1000 }, token)
  await api('POST', `/api/rental/tenants?${q}`, { room_id: roomA.id, name: '撤回甲' + run }, token)
  const billA = await api('POST', `/api/rental/bills?${q}`, { room_id: roomA.id, period: '2026-08' }, token)
  const roomC = await api('POST', `/api/rental/rooms?${q}`, { room_no: 'REV-C-' + run, default_rent: 1000 }, token)
  await api('POST', `/api/rental/tenants?${q}`, { room_id: roomC.id, name: '补缴丙' + run }, token)
  const billC = await api('POST', `/api/rental/bills?${q}`, { room_id: roomC.id, period: '2026-09' }, token)

  // A 准备：给 A 记一笔 600 收款（按租金项目分摊）。
  await api('POST', `/api/rental/bills/${billA.id}/pay?${q}`, { amount: 600, items: [{ key: 'rent', name: '租金', amount: 600 }], paid_at: '2026-08-05T09:00', payee: '张会计' }, token)
  const detailA0 = await api('GET', `/api/rental/bills/${billA.id}?${q}`, undefined, token)
  check('准备：A 账单已收 600 / 部分已缴', Math.abs(Number(detailA0.bill.paid_amount) - 600) < 0.011 && detailA0.bill.status === 'partial', JSON.stringify({ paid: detailA0.bill.paid_amount, status: detailA0.bill.status }))
  const payA0 = detailA0.payments[0].id

  const boot = await startBrowser(20115)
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

  const searchPayments = async (kw) => {
    const box = page.locator('input[placeholder*="搜索房号"]:visible').first()
    await box.fill(kw)
    await page.locator('button:visible').filter({ hasText: /^查询$/ }).first().click()
    await page.waitForTimeout(500)
  }
  const searchBills = async (kw) => {
    const box = page.locator('input[placeholder="搜索房号或租户…"]:visible').first()
    await box.fill(kw)
    await page.locator('button:visible').filter({ hasText: '查询' }).first().click()
    await page.waitForTimeout(500)
  }

  // ---------- A：收款记录页撤回 ----------
  await page.goto(BASE + '/admin/payments', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('收款记录'), null, { timeout: 15000 })
  await searchPayments(roomA.room_no)
  let rowA = page.locator('tbody tr').filter({ hasText: roomA.room_no }).first()
  await rowA.waitFor({ timeout: 15000 })
  check('A 收款记录行有撤回按钮', (await rowA.getByRole('button', { name: '撤回', exact: true }).count()) === 1)
  await page.screenshot({ path: path.join(OUT, 'A-payments-before-reverse.png') })
  await rowA.getByRole('button', { name: '撤回', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('撤回收款'), null, { timeout: 10000 })
  const revModal = page.locator('.modal-panel').filter({ hasText: '撤回理由' }).last()
  await revModal.waitFor({ timeout: 10000 })
  const revText = await revModal.innerText()
  check('A 撤回弹窗说明会回到收款前状态', revText.includes('回到这笔收款登记前的状态'))
  check('A 撤回弹窗要求填撤回理由', revText.includes('撤回理由 *'))
  check('A 弹窗显示原收款金额与时间', revText.includes('600.00') && revText.includes('2026-08-05 09:00:00'), revText.slice(0, 400))
  await revModal.getByRole('button', { name: '确认撤回', exact: true }).click()
  await page.waitForTimeout(300)
  check('A 不填理由不能撤回', (await revModal.innerText()).includes('请填写撤回理由'))
  await revModal.locator('textarea').fill('点错账单')
  await page.waitForTimeout(200)
  check('A 输入理由后错误提示消失', !(await revModal.innerText()).includes('请填写撤回理由'))
  await page.screenshot({ path: path.join(OUT, 'A-reverse-modal.png') })
  const revRespP = page.waitForResponse((r) => r.url().includes(`/api/rental/payments/${payA0}/reverse`) && r.request().method() === 'POST', { timeout: 15000 })
  await revModal.getByRole('button', { name: '确认撤回', exact: true }).click()
  const revJson = await (await revRespP).json()
  check('A 撤回接口成功', revJson.code === 0, JSON.stringify(revJson).slice(0, 300))
  await page.waitForTimeout(700)
  const pageTextA = await page.evaluate(() => document.body.innerText)
  check('A 撤回后行仍保留并显示已撤回', pageTextA.includes('已撤回') && pageTextA.includes('点错账单') && pageTextA.includes('撤回人'))
  check('A 撤回后记录显示撤回时间', pageTextA.includes('2026-'))
  await page.screenshot({ path: path.join(OUT, 'A-payments-reversed.png') })
  const detailA1 = await api('GET', `/api/rental/bills/${billA.id}?${q}`, undefined, token)
  check('A 撤回后记录显示的撤回人与接口一致', pageTextA.includes('撤回人 ' + detailA1.payments[0].reversed_by_name), String(detailA1.payments[0].reversed_by_name || ''))
  check('A 账单回未缴：已收 0、状态 unpaid、付款时间清空', Number(detailA1.bill.paid_amount) === 0 && detailA1.bill.status === 'unpaid' && detailA1.bill.paid_at == null, JSON.stringify({ paid: detailA1.bill.paid_amount, status: detailA1.bill.status, paid_at: detailA1.bill.paid_at }))
  check('A 原收款流水仍留痕：reversed_at/理由/操作人', !!detailA1.payments[0].reversed_at && detailA1.payments[0].reverse_reason === '点错账单' && !!detailA1.payments[0].reversed_by_name, JSON.stringify(detailA1.payments[0]).slice(0, 400))
  check('A 项目分摊回滚：租金欠缴恢复 1000', detailA1.items.find((x) => x.key === 'rent')?.arrears === 1000, JSON.stringify(detailA1.items.map((x) => [x.key, x.arrears])))
  const revRowA = page.locator('tbody tr').filter({ hasText: roomA.room_no })
  check('A 已撤回的行不能再点撤回', (await revRowA.getByRole('button', { name: '撤回', exact: true }).count()) === 0)

  // ---------- B：账单详情内撤回 ----------
  await api('POST', `/api/rental/bills/${billA.id}/pay?${q}`, { amount: 600, items: [{ key: 'rent', name: '租金', amount: 600 }] }, token)
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('抄表账单'), null, { timeout: 15000 })
  await searchBills(roomA.room_no)
  let rowABill = page.locator('tbody tr').filter({ hasText: roomA.room_no }).first()
  await rowABill.getByRole('button', { name: '详情', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('账单详情'), null, { timeout: 10000 })
  await page.waitForTimeout(400)
  const detailModal = page.locator('.modal-panel').filter({ hasText: '账单详情' }).last()
  const detailTextB = await detailModal.innerText()
  check('B 账单详情流水有撤回收款入口', detailTextB.includes('收款流水') && (await detailModal.getByRole('button', { name: '撤回收款', exact: true }).count()) === 1, detailTextB.slice(-500))
  await detailModal.getByRole('button', { name: '撤回收款', exact: true }).click()
  const revModalB = page.locator('.modal-panel').filter({ hasText: '撤回理由' }).last()
  await revModalB.waitFor({ timeout: 10000 })
  await revModalB.locator('textarea').fill('重复登记')
  const revRespB = page.waitForResponse((r) => r.url().includes('/reverse') && r.request().method() === 'POST', { timeout: 15000 })
  await revModalB.getByRole('button', { name: '确认撤回', exact: true }).click()
  const revJsonB = await (await revRespB).json()
  check('B 账单详情内撤回成功', revJsonB.code === 0, JSON.stringify(revJsonB).slice(0, 200))
  await page.waitForTimeout(700)
  const detailA2 = await api('GET', `/api/rental/bills/${billA.id}?${q}`, undefined, token)
  check('B 详情内撤回后账单也回未缴', detailA2.bill.status === 'unpaid' && Number(detailA2.bill.paid_amount) === 0)
  // 重新打开详情：原流水留痕仍可查，且已撤回流水没有撤回按钮。
  await searchBills(roomA.room_no)
  await page.locator('tbody tr').filter({ hasText: roomA.room_no }).first().getByRole('button', { name: '详情', exact: true }).click()
  await page.waitForTimeout(500)
  const detailModal2 = page.locator('.modal-panel').filter({ hasText: '账单详情' }).last()
  const detailText2 = await detailModal2.innerText()
  check('B 详情显示已撤回与理由', detailText2.includes('已撤回') && detailText2.includes('重复登记'))
  check('B 已撤回流水不再显示撤回按钮', (await detailModal2.getByRole('button', { name: '撤回收款', exact: true }).count()) === 0)
  await page.screenshot({ path: path.join(OUT, 'B-bill-detail-reversed.png') })
  await detailModal2.getByRole('button', { name: '关闭', exact: true }).last().click()
  await page.waitForTimeout(300)

  // ---------- C：部分收款 → 补缴入口 → 结转 ----------
  await searchBills(roomC.room_no)
  const rowCBill = page.locator('tbody tr').filter({ hasText: roomC.room_no }).first()
  await rowCBill.getByRole('button', { name: '收款', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('登记收款'), null, { timeout: 10000 })
  await page.waitForTimeout(400)
  const payModalC = page.locator('.modal-panel').filter({ hasText: '登记收款' }).last()
  const cText0 = await payModalC.innerText()
  check('C 默认未开启结转时提示不会自动并入下期', cText0.includes('当前未开启「少交多交结转次月」'))
  await payModalC.locator('input[aria-label="本次收款合计"]').fill('400')
  const rentLabelC = payModalC.locator('label').filter({ hasText: /^\s*租金/ }).first()
  await rentLabelC.locator('input[type=number]').fill('400')
  await page.waitForTimeout(300)
  const respCP = page.waitForResponse((r) => r.url().includes(`/api/rental/bills/${billC.id}/pay`) && r.request().method() === 'POST', { timeout: 15000 })
  await payModalC.getByRole('button', { name: '确认收款', exact: true }).click()
  const cPayJson = await (await respCP).json()
  check('C 部分收款 400 成功', cPayJson.code === 0, JSON.stringify(cPayJson).slice(0, 200))
  await page.waitForTimeout(600)
  const searchBoxC = page.locator('input[placeholder="搜索房号或租户…"]:visible').first()
  await searchBoxC.fill(roomC.room_no)
  await page.locator('button:visible').filter({ hasText: '查询' }).first().click()
  await page.waitForTimeout(500)
  const rowCPartial = page.locator('tbody tr').filter({ hasText: roomC.room_no }).first()
  check('C 部分已缴的账单出现「补缴」按钮', (await rowCPartial.getByRole('button', { name: '补缴', exact: true }).count()) === 1 && (await rowCPartial.innerText()).includes('部分已缴'))
  const cAfterPartial = await api('GET', `/api/rental/bills/${billC.id}?${q}`, undefined, token)
  check('C 账单为部分已缴、欠 600', cAfterPartial.bill.status === 'partial' && Math.abs(Number(cAfterPartial.bill.paid_amount) - 400) < 0.011)
  await rowCPartial.getByRole('button', { name: '补缴', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('登记收款'), null, { timeout: 10000 })
  await page.waitForTimeout(300)
  check('C 补缴弹窗默认填剩余欠款 600', Math.abs(Number(await page.locator('.modal-panel').filter({ hasText: '登记收款' }).last().locator('input[aria-label="本次收款合计"]').inputValue()) - 600) < 0.011)
  await page.locator('.modal-panel').filter({ hasText: '登记收款' }).last().getByRole('button', { name: '取消', exact: true }).click()
  await page.waitForTimeout(300)

  // 开启结转：下期账单自动并入剩余 600。
  await api('PUT', `/api/rental/ledgers/${ledgerId}/settings`, { settings: { rental_carryover_enabled: 'true' } }, token)
  const billCNext = await api('POST', `/api/rental/bills?${q}`, { room_id: roomC.id, period: '2026-10' }, token)
  check('C 下期账单自动并入上期欠 600（carry_in=600, payable=1600）', Math.abs(Number(billCNext.carry_in) - 600) < 0.011 && Math.abs(Number(billCNext.payable) - 1600) < 0.011, JSON.stringify({ carry: billCNext.carry_in, payable: billCNext.payable }))
  await page.reload({ waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('抄表账单'), null, { timeout: 15000 })
  await searchBills(roomC.room_no)
  const rowCOld = page.locator('tbody tr').filter({ hasText: roomC.room_no }).filter({ hasText: '2026-09' }).first()
  await rowCOld.getByRole('button', { name: '补缴', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('登记收款'), null, { timeout: 10000 })
  await page.waitForTimeout(400)
  const payModalC2 = page.locator('.modal-panel').filter({ hasText: '登记收款' }).last()
  check('C 开启结转后补缴弹窗提示已开启', (await payModalC2.innerText()).includes('已开启「少交多交结转次月」'))
  await payModalC2.getByRole('button', { name: '确认收款', exact: true }).click()
  await page.waitForTimeout(700)
  const cAfterFull = await api('GET', `/api/rental/bills/${billC.id}?${q}`, undefined, token)
  check('C 补缴 600 后已缴清', cAfterFull.bill.status === 'paid' && Math.abs(Number(cAfterFull.bill.paid_amount) - 1000) < 0.011, JSON.stringify({ paid: cAfterFull.bill.paid_amount, status: cAfterFull.bill.status }))
  const nextAfter = await api('GET', `/api/rental/bills/${billCNext.id}?${q}`, undefined, token)
  check('C 补缴后下期结转自动归零、应付回到 1000', Math.abs(Number(nextAfter.bill.carry_in)) < 0.011 && Math.abs(Number(nextAfter.bill.payable) - 1000) < 0.011, JSON.stringify({ carry: nextAfter.bill.carry_in, payable: nextAfter.bill.payable }))
  await page.screenshot({ path: path.join(OUT, 'C-topup-flow.png') })

  // ---------- 手机 375：已撤回记录不横向溢出 ----------
  await page.setViewportSize({ width: 375, height: 667 })
  await page.goto(BASE + '/admin/payments', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('收款记录'), null, { timeout: 15000 })
  await page.waitForTimeout(800)
  const overflow = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('375 宽收款记录页无横向溢出', overflow.sw <= overflow.cw, JSON.stringify(overflow))
  const mobileText = await page.evaluate(() => document.body.innerText)
  check('375 宽手机端也显示已撤回/理由', mobileText.includes('已撤回') && mobileText.includes('点错账单'))
  await page.screenshot({ path: path.join(OUT, 'D-mobile-payments.png') })

  check('页面无 JS 异常', pageErrors.length === 0, pageErrors.join(' | '))
  process.stdout.write('PAYMENT_REVERSAL_E2E_PASS\n')
} catch (error) {
  try { if (page) await page.screenshot({ path: path.join(OUT, 'failure.png') }).catch(() => {}) } catch {}
  process.stdout.write('PAYMENT_REVERSAL_E2E_FAIL ' + (error.stack || String(error)) + '\n')
  process.exitCode = 1
} finally {
  try { await stopBrowser(safe, pw) } catch {}
}
