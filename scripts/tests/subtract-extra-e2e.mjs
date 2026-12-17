// subtract-extra-e2e.mjs — 抄表「本单自定义费用」支持加/减的浏览器验收（2026-12-17）
import path from 'node:path'
import { mkdir } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, login, getLedgerId, startBrowser, stopBrowser, api } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-subtract-extra')
await mkdir(OUT, { recursive: true })
const token = await login()
const ledgerId = await getLedgerId(token)
const { browser: safe } = await startBrowser(20041)
const pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
let page
let createdBillId = 0
const PASS = (s, d='') => console.log('PASS ' + s + (d ? ' :: ' + d : ''))
const fail = (s, d='') => { throw new Error(s + (d ? ' :: ' + d : '')) }
const check = (s, ok, d='') => { if (!ok) fail(s, d); PASS(s, d) }
const readTotal = async () => {
  const raw = await page.evaluate(() => {
    const t = document.body.innerText
    const m = t.match(/本期应缴（含租金与其他费用）\s*([-\d,]+(?:\.\d+)?)\s*元/)
    return m ? m[1].replace(/,/g,'') : ''
  })
  if (!raw) fail('读不到本期应缴')
  return Number(raw)
}
try {
  const ctx = await pw.newContext({ viewport: { width: 1440, height: 900 } })
  await ctx.addInitScript((d) => {
    localStorage.setItem('rental.token', d.token)
    localStorage.setItem('rental.current_ledger', String(d.ledgerId))
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    localStorage.setItem('rental.donate_supported_version', '0.12.1')
  }, { token, ledgerId })
  page = await ctx.newPage()
  const errs = []; page.on('pageerror', e => errs.push(String(e)))
await page.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('抄表记录'), null, { timeout: 20000 })
  await page.getByRole('button', { name: /抄表开票/ }).click()
  await page.waitForFunction(() => document.body.innerText.includes('录入本月读数'), null, { timeout: 15000 })
  await page.waitForTimeout(600)

  const periodDiv = page.locator('div').filter({ has: page.locator('label', { hasText: /^账期$/ }) }).last()
  await periodDiv.locator('button').first().click()
  await page.waitForFunction(() => document.body.innerText.includes('选择月份'), null, { timeout: 5000 })
  await page.locator('input[aria-label="年"]').fill('2027')
  await page.locator('input[aria-label="月"]').fill('4')
  await page.getByRole('button', { name: '设置', exact: true }).click()
  await page.waitForTimeout(1200)
  const cand = await page.locator('select').evaluateAll(els => els.map(e => [...e.options].map(o=>o.textContent.trim()).filter(Boolean).join(' / ')).filter(t=>t.includes('A101')||t.includes('在租')))
  console.log('candidates:', cand.slice(-1).join(' | ').slice(0,300))
  const modalTextBefore = await page.locator('body').innerText()
  PASS('打开抄表开票并切到 2027-04', modalTextBefore.includes('本单自定义费用'))

  const totalBefore = await readTotal()
  PASS('初始本期应缴', String(totalBefore))

  await page.getByRole('button', { name: '+ 添加', exact: true }).click()
  await page.waitForTimeout(200)
  await page.locator('input[placeholder="费用名称"]').last().fill('停车费')
  await page.locator('input[placeholder="金额（正数）"]').last().fill('40')
  await page.locator('select[aria-label="加减方向"]').last().selectOption('add')
  await page.getByRole('button', { name: '+ 添加', exact: true }).click()
  await page.waitForTimeout(200)
  await page.locator('input[placeholder="费用名称"]').last().fill('长租优惠')
  await page.locator('input[placeholder="金额（正数）"]').last().fill('30')
  await page.locator('select[aria-label="加减方向"]').last().selectOption('subtract')
  await page.waitForTimeout(300)
  const totalAfter = await readTotal()
  PASS('加减两项后的本期应缴', String(totalAfter))
  check('减项被扣除 30 元', Math.abs((totalAfter - totalBefore) - 10) < 0.011, String(totalAfter - totalBefore))
  await page.screenshot({ path: path.join(OUT, 'subtract-desktop-after-add.png') })

  await page.locator('select[aria-label="加减方向"]').last().selectOption('add')
  await page.waitForTimeout(200)
  const totalFlip = await readTotal()
  check('减改加后自动 +60', Math.abs(totalFlip - totalAfter - 60) < 0.011, String(totalFlip - totalAfter))
  await page.locator('select[aria-label="加减方向"]').last().selectOption('subtract')
  await page.waitForTimeout(200)
  const totalBack = await readTotal()
  check('再改回减自动恢复', Math.abs(totalBack - totalAfter) < 0.011, String(totalBack - totalAfter))
  await page.screenshot({ path: path.join(OUT, 'subtract-desktop-before-save.png') })

  await page.getByRole('button', { name: '保存读数', exact: true }).click()
  await page.waitForTimeout(1200)

  const bills = await api('GET', '/api/rental/bills?ledger_id=' + ledgerId + '&period=2027-04&pageSize=50', undefined, token)
  const items = bills.items || []
  const bill = items.find(b => Math.abs(Number(b.extra_amount) - 10) < 0.001)
  if (!bill) fail('落库账单未找到 extra_amount=10', JSON.stringify(items.map(b=>({id:b.id,room_no:b.room_no,period:b.period,extra:b.extra_amount,total:b.total_amount}))))
  createdBillId = bill.id
  check('落库 extra_amount=10', Math.abs(Number(bill.extra_amount)-10) < 0.001, JSON.stringify(bill.extra_amount))
  check('落库 total_amount=' + totalAfter, Math.abs(Number(bill.total_amount)-totalAfter) < 0.011, String(bill.total_amount))
  const detail = await api('GET', '/api/rental/bills/' + bill.id + '?ledger_id=' + ledgerId, undefined, token)
  const di = detail.items.find(i => i.name === '长租优惠')
  check('账单明细含减项 -30', !!di && Math.abs(Number(di.amount) + 30) < 0.001, JSON.stringify(di || detail.items))
  check('无页面脚本异常', errs.length === 0, errs.join(' | '))
  // 账单编辑弹窗里也要能看到负明细、修改方向并自动改小计
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('抄表账单'), null, { timeout: 20000 })
  await page.waitForTimeout(600)
  const row = page.locator('tbody tr').filter({ hasText: bill.room_no }).filter({ hasText: '2027-04' }).first()
  await row.getByRole('button', { name: '编辑', exact: true }).click()
  await page.waitForFunction(() => document.body.innerText.includes('本单自定义费用'), null, { timeout: 15000 })
  await page.waitForTimeout(500)
  check('账单编辑显示两条自定义费用', (await page.locator('input[placeholder="项目名称，如维修费"]').count()) === 2)
  const dirs = page.locator('select[aria-label$="加减方向"]')
  check('编辑回填减项方向', (await dirs.nth(1).inputValue()) === 'subtract', await dirs.nth(1).inputValue())
  check('编辑回填金额为绝对值', (await page.locator('input[aria-label$="项目金额"]').nth(1).inputValue()) === '30', await page.locator('input[aria-label$="项目金额"]').nth(1).inputValue())
  const editorText = async () => await page.locator('section[aria-labelledby="bill-extra-items-title"]').innerText()
  check('编辑小计含加减为 10', /10\.00\s*元/.test(await editorText()), (await editorText()).replace(/\n/g,' | ').slice(-200))
  await dirs.nth(1).selectOption('add')
  await page.waitForTimeout(200)
  check('编辑中减改加小计变 70', /70\.00\s*元/.test(await editorText()), (await editorText()).replace(/\n/g,' | ').slice(-200))
  await dirs.nth(1).selectOption('subtract')
  await page.waitForTimeout(200)
  check('编辑中再改回减小计 10', /10\.00\s*元/.test(await editorText()))
  await page.screenshot({ path: path.join(OUT, 'subtract-bill-edit.png') })

  // 375 手机宽度无横向溢出（弹窗新增一行加减选择后）
  await page.setViewportSize({ width: 375, height: 667 })
  await page.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded', timeout: 30000 })
  await page.waitForFunction(() => document.body.innerText.includes('抄表记录'), null, { timeout: 20000 })
  await page.getByRole('button', { name: /抄表开票/ }).click()
  await page.waitForFunction(() => document.body.innerText.includes('录入本月读数'), null, { timeout: 15000 })
  await page.waitForTimeout(400)
  await page.getByRole('button', { name: '+ 添加', exact: true }).click()
  await page.waitForTimeout(200)
  const ov = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, iw: window.innerWidth }))
  check('375 宽无横向溢出', ov.sw <= ov.iw + 1, JSON.stringify(ov))
  await page.screenshot({ path: path.join(OUT, 'subtract-mobile.png') })
  console.log('SUBTRACT_EXTRA_E2E_PASS')
} catch (e) {
  try { if (page) await page.screenshot({ path: path.join(OUT, 'subtract-fail.png') }) } catch {}
  console.log('SUBTRACT_EXTRA_E2E_FAIL ' + (e.stack || e))
  process.exitCode = 1
} finally {
  if (createdBillId) {
    try { await api('DELETE', '/api/rental/bills/' + createdBillId + '?ledger_id=' + ledgerId, undefined, token); console.log('cleanup bill', createdBillId) } catch (e) { console.log('cleanup failed', e.message) }
  }
  try { await page?.context().close() } catch {}
  try { await pw.close() } catch {}
  await stopBrowser(safe, null)
  process.exit(process.exitCode || 0)
}
