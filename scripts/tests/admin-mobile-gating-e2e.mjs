// admin-mobile-gating-e2e.mjs — 2026-12-22 用户反馈：
// 1) 手机端用户管理/操作日志改卡片且无横向滚动；
// 2) 支持作者/项目地址/GitHub/升级功能只对超级管理员显示（普通管理员即使有 update 权限也不显示）；
// 3) 桌面侧栏左下角重复登录信息移除，右上角头像与退出登录正常。
import path from 'node:path'
import { mkdir } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, api, check, login, getLedgerId, getAppVersion, startBrowser, stopBrowser } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-admin-mobile-gating-20261222')
await mkdir(OUT, { recursive: true })
const version = await getAppVersion()
const superToken = await login()
const superLedger = await getLedgerId(superToken)
const stamp = String(Date.now()).slice(-8)
const staffName = 'staffadmin' + stamp
const plainName = 'plainuser' + stamp
const errors = []
let safe, pw
const contexts = []

async function register(name, phone) {
  const d = await api('POST', '/api/auth/register', { username: name, password: 'E2E12345', phone })
  return d.user
}
async function loginAs(name) {
  const d = await api('POST', '/api/auth/login', { username: name, password: 'E2E12345' })
  const ledgers = await api('GET', '/api/rental/ledgers/mine', undefined, d.token)
  return { token: d.token, ledgerId: Number(ledgers[0]?.id || 0) }
}
async function makePage(token, ledgerId, width, height, tag) {
  const ctx = await pw.newContext({ viewport: { width, height } })
  contexts.push(ctx)
  await ctx.addInitScript((d) => {
    localStorage.setItem('rental.token', d.token)
    localStorage.setItem('rental.current_ledger', String(d.ledgerId))
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    localStorage.setItem('rental.donate_supported_version', d.version)
    localStorage.setItem('rental.donate_auto_prompt_version', d.version)
    localStorage.setItem('rental.donate_banner_dismissed_version', d.version)
  }, { token, ledgerId, version })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => errors.push(tag + ': ' + String(e)))
  return { ctx, page }
}
async function waitText(page, text, timeout = 15000) {
  await page.waitForFunction((t) => document.body.innerText.includes(t), text, { timeout })
}
async function overflow(page) {
  return page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth, body: document.body.scrollWidth }))
}

try {
  // 专用测试账号：非超管管理员（带 update 权限）与普通用户。
  const staff = await register(staffName, '139' + stamp)
  const plain = await register(plainName, '138' + stamp)
  await api('PUT', '/api/users/' + staff.id, { role: 'admin' }, superToken)
  await api('PUT', '/api/admins/' + staff.id + '/perms', { perms: ['users', 'configs', 'backup', 'audit', 'update', 'upgrade'] }, superToken)
  const staffAuth = await loginAs(staffName)
  const plainAuth = await loginAs(plainName)
  check('准备：非超管管理员全权限与普通用户', !!staffAuth.ledgerId && !!plainAuth.ledgerId)
  const boot = await startBrowser(9343)
  safe = boot.browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)

  // ---------- A. 超级管理员桌面：支持作者 / GitHub / 升级可见；左下用户卡移除 ----------
  const a = await makePage(superToken, superLedger, 1440, 900, 'super')
  let page = a.page
  await page.goto(BASE + '/admin', { waitUntil: 'domcontentloaded' })
  await waitText(page, '总览')
  await page.waitForTimeout(800)
  const asideText = await page.locator('aside').innerText()
  check('超管侧栏可见支持作者', asideText.includes('支持作者'))
  check('超管侧栏可见 GitHub 项目主页', (await page.locator('aside a[href="https://github.com/TechFunWay/rental"]').count()) === 1)
  check('超管顶栏版本号是更新入口', (await page.locator('button[title^="版本与更新"]').count()) === 1)
  check('侧栏左下角用户卡已移除（无退出登录）', (await page.locator('aside button[title="退出登录"]').count()) === 0 && !asideText.includes('超级管理员'))
  check('右上角仍显示登录用户名', (await page.locator('header').innerText()).includes('e2e'))
  await page.locator('button[title^="版本与更新"]').click()
  await page.waitForTimeout(400)
  check('超管可打开版本与更新弹窗', (await page.locator('.modal-panel').filter({ hasText: '版本与更新' }).count()) > 0)
  await page.screenshot({ path: path.join(OUT, 'A-superadmin-update-dialog.png') })
  await page.goto(BASE + '/admin/settings', { waitUntil: 'domcontentloaded' })
  await waitText(page, '偏好设置')
  await page.waitForTimeout(600)
  let body = await page.locator('body').innerText()
  check('超管偏好设置可见帮助与反馈', body.includes('帮助与反馈') && body.includes('GitHub 项目主页'))
  check('超管偏好设置可见支持开发者', body.includes('支持开发者'))
  await page.goto(BASE + '/admin/configs', { waitUntil: 'domcontentloaded' })
  await waitText(page, '系统配置')
  await page.waitForTimeout(500)
  body = await page.locator('body').innerText()
  check('超管系统配置可见版本与更新', body.includes('版本与更新') && body.includes('检查更新'))
  await page.goto(BASE + '/admin', { waitUntil: 'domcontentloaded' })
  await waitText(page, '总览')
  await page.waitForTimeout(500)
  await page.screenshot({ path: path.join(OUT, 'B-superadmin-desktop.png') })
  await a.ctx.close()

  // ---------- B. 非超管管理员（有 update 权限）：所有相关入口都不显示 ----------
  const b = await makePage(staffAuth.token, staffAuth.ledgerId, 1440, 900, 'staff')
  page = b.page
  const staffRequests = []
  page.on('request', (req) => staffRequests.push(req.url()))
  await page.goto(BASE + '/admin', { waitUntil: 'domcontentloaded' })
  await waitText(page, '总览')
  await page.waitForTimeout(800)
  const staffAside = await page.locator('aside').innerText()
  check('非超管管理员侧栏无支持作者', !staffAside.includes('支持作者'))
  check('非超管管理员侧栏无 GitHub 入口', !staffAside.includes('GitHub 项目主页') && (await page.locator('aside a[href="https://github.com/TechFunWay/rental"]').count()) === 0)
  check('非超管管理员无版本更新按钮', (await page.locator('button[title^="版本与更新"]').count()) === 0)
  check('非超管管理员不调用版本检查接口', !staffRequests.some((u) => u.includes('/api/version/check')))
  check('非超管管理员侧栏仍有系统管理（权限未被误删）', staffAside.includes('用户管理') && staffAside.includes('系统配置') && staffAside.includes('操作日志'))
  await page.screenshot({ path: path.join(OUT, 'C-staffadmin-desktop.png') })
  await page.goto(BASE + '/admin/settings', { waitUntil: 'domcontentloaded' })
  await waitText(page, '偏好设置')
  await page.waitForTimeout(500)
  body = await page.locator('body').innerText()
  check('非超管管理员偏好设置无帮助与反馈/支持开发者', !body.includes('帮助与反馈') && !body.includes('GitHub 项目主页') && !body.includes('支持开发者'))
  await page.goto(BASE + '/admin/configs', { waitUntil: 'domcontentloaded' })
  await waitText(page, '系统配置')
  await page.waitForTimeout(400)
  body = await page.locator('body').innerText()
  check('非超管管理员系统配置无版本与更新', !body.includes('版本与更新') && !body.includes('检查更新'))
  await b.ctx.close()

  // ---------- C. 普通用户：同样看不到这些入口 ----------
  const c = await makePage(plainAuth.token, plainAuth.ledgerId, 1440, 900, 'plain')
  page = c.page
  await page.goto(BASE + '/admin', { waitUntil: 'domcontentloaded' })
  await waitText(page, '总览')
  await page.waitForTimeout(800)
  body = await page.locator('body').innerText()
  check('普通用户页面无支持作者/更新入口', !body.includes('支持作者') && (await page.locator('button[title^="版本与更新"]').count()) === 0 && (await page.locator('a[href="https://github.com/TechFunWay/rental"]').count()) === 0)
  await page.goto(BASE + '/admin/settings', { waitUntil: 'domcontentloaded' })
  await waitText(page, '偏好设置')
  await page.waitForTimeout(500)
  body = await page.locator('body').innerText()
  check('普通用户偏好设置无帮助与反馈/支持开发者', !body.includes('帮助与反馈') && !body.includes('支持开发者') && !body.includes('GitHub 项目主页'))
  await c.ctx.close()

  // ---------- D. 手机 375：用户管理卡片、操作日志卡片；无横向滚动 ----------
  const m = await makePage(superToken, superLedger, 375, 667, 'mobile')
  page = m.page
  await page.goto(BASE + '/admin/users', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('用户列表') && document.body.innerText.includes('e2e'), null, { timeout: 15000 })
  await page.waitForTimeout(700)
  let o = await overflow(page)
  check('375 用户管理无横向滚动', o.sw <= o.cw && o.body <= o.cw, JSON.stringify(o))
  check('375 用户管理桌面表格已隐藏', (await page.locator('table:visible').count()) === 0)
  const staffCard = page.locator('main ul li').filter({ hasText: staffName }).first()
  check('375 用户管理渲染卡片（含新建管理员）', (await staffCard.count()) === 1)
  for (const label of ['显示名', '禁用', '重置密码', '权限', '删除']) {
    check('375 用户卡有「' + label + '」操作', (await staffCard.getByRole('button', { name: label, exact: true }).count()) === 1)
  }
  await staffCard.getByRole('button', { name: '显示名', exact: true }).click()
  await waitText(page, '编辑显示名')
  check('375 用户卡显示名操作可打开弹窗', (await page.locator('.modal-panel').filter({ hasText: '编辑显示名' }).count()) > 0)
  await page.locator('.modal-panel').filter({ hasText: '编辑显示名' }).last().getByRole('button', { name: '取消', exact: true }).click()
  await page.waitForTimeout(200)
  await page.evaluate(() => window.scrollTo(0, 0))
  await page.waitForTimeout(200)
  await page.screenshot({ path: path.join(OUT, 'D-users-mobile.png') })
  await page.goto(BASE + '/admin/audit', { waitUntil: 'domcontentloaded' })
  await waitText(page, '操作日志')
  await page.waitForTimeout(900)
  o = await overflow(page)
  check('375 操作日志无横向滚动', o.sw <= o.cw && o.body <= o.cw, JSON.stringify(o))
  check('375 操作日志桌面表格已隐藏', (await page.locator('table:visible').count()) === 0)
  const auditCards = page.locator('main ul li')
  check('375 操作日志渲染卡片列表', (await auditCards.count()) > 0)
  body = await page.locator('body').innerText()
  check('375 操作日志卡片含操作/对象/详情/IP', body.includes('操作') && body.includes('对象') && body.includes('详情') && body.includes('IP'))
  await page.screenshot({ path: path.join(OUT, 'E-audit-mobile.png') })

  // 桌面 1440 仍用表格（两页共有的响应式断点）
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(BASE + '/admin/users', { waitUntil: 'domcontentloaded' })
  await waitText(page, '用户列表')
  await page.waitForTimeout(700)
  check('1440 用户管理仍显示桌面表格', (await page.locator('table:visible').count()) === 1)
  await page.goto(BASE + '/admin/audit', { waitUntil: 'domcontentloaded' })
  await waitText(page, '操作日志')
  await page.waitForTimeout(700)
  check('1440 操作日志仍显示桌面表格', (await page.locator('table:visible').count()) === 1)
  await page.screenshot({ path: path.join(OUT, 'F-audit-desktop.png') })
  await m.ctx.close()
  check('全部页面无 JS 异常', errors.length === 0, errors.join(' | '))
  process.stdout.write('ADMIN_MOBILE_GATING_E2E_PASS\n')
} catch (err) {
  try { if (typeof page !== 'undefined' && page) await page.screenshot({ path: path.join(OUT, 'failure.png') }).catch(() => {}) } catch {}
  process.stdout.write('ADMIN_MOBILE_GATING_E2E_FAIL ' + (err.stack || String(err)) + '\n')
  process.exitCode = 1
} finally {
  for (const c of contexts) { try { await c.close() } catch {} }
  try { await stopBrowser(safe, pw ? { close() {} } : null) } catch {}
  try { await pw?.close() } catch {}
}
