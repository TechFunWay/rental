// site-title-zh-e2e.mjs — 确认页面标题与页面正文不再出现英文 rental（2026-12-16）
import { BASE, login, getLedgerId, startBrowser, stopBrowser, openAuthenticatedPage, dismissOverlays, ev, waitFor, sleep } from './e2e-helpers.mjs'

const pass = (name, detail = '') => process.stdout.write('PASS ' + name + (detail ? ' :: ' + detail : '') + '\n')
const assert = (name, ok, detail = '') => { if (!ok) throw new Error(name + (detail ? ' :: ' + detail : '')); pass(name, detail) }

const token = process.env.RENTAL_E2E_TOKEN || await login()
const ledgerId = await getLedgerId(token)
const { browser, cdp } = await startBrowser(20034)
let session
try {
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin', width: 1440, height: 900 })
  await waitFor(cdp, session, "document.readyState === 'complete'", 'dashboard')
  await sleep(500)
  const site = await ev(cdp, session, "JSON.stringify({title: document.title, text: document.body.innerText.slice(0, 5000)})")
  const cfg = await fetch(BASE + '/api/configs/public').then((r) => r.json())
  assert('公开配置 site_title 为中文', cfg?.data?.site_title === '租房管理', String(cfg?.data?.site_title))
  assert('首页 document.title 为租房管理', JSON.parse(site).title === '租房管理', JSON.parse(site).title)
  assert('首页正文不含 rental', !/rental/i.test(JSON.parse(site).text), JSON.parse(site).text.match(/.{0,20}rental.{0,20}/i)?.[0] || '')

  const routes = ['/admin/rooms', '/admin/tenants', '/admin/bills', '/admin/meters', '/admin/meters/custom', '/admin/payments', '/admin/analytics', '/admin/settings', '/admin/profile', '/admin/configs', '/admin/business-configs', '/admin/backups', '/admin/audit', '/admin/users', '/admin/import/tenants', '/admin/import/rooms', '/admin/import/bills']
  const hits = []
  for (const route of routes) {
    await cdp.send('Page.navigate', { url: BASE + route }, session)
    await cdp.waitReady(session)
    await sleep(700)
    await dismissOverlays(cdp, session)
    const info = JSON.parse(await ev(cdp, session, "JSON.stringify({title: document.title, text: document.body.innerText, path: location.pathname})"))
    const hit = (info.text.match(/.{0,30}rental.{0,30}/gi) || [])
    if (hit.length) hits.push(route + ' => ' + JSON.stringify(hit.slice(0, 20)))
    else pass(route + ' 页面无英文 rental', info.title)
  }
  if (hits.length) { process.stdout.write('HITS ' + hits.join('\n') + '\n'); assert('所有页面无英文 rental', false, hits.join(' || ')) }
  pass('全部页面无英文 rental')

  // 登录页也要是中文标题（清掉本地登录态后访问）
  await ev(cdp, session, 'localStorage.clear()')
  await cdp.send('Page.navigate', { url: BASE + '/login' }, session)
  await cdp.waitReady(session)
  await sleep(700)
  const loginInfo = JSON.parse(await ev(cdp, session, "JSON.stringify({title: document.title, text: document.body.innerText})"))
  assert('登录页标题/正文不含 rental', loginInfo.title === '租房管理' && !/rental/i.test(loginInfo.text), loginInfo.title + ' | ' + (loginInfo.text.match(/.{0,20}rental.{0,20}/i)?.[0] || ''))

  process.stdout.write('SITE_TITLE_ZH_E2E_PASS\n')
} catch (e) {
  try { if (session) await cdp.screenshot(session, 'e2e-site-title-zh-failure.png') } catch {}
  process.stdout.write('SITE_TITLE_ZH_E2E_FAIL ' + (e.stack || e) + '\n')
  process.exitCode = 1
} finally {
  await stopBrowser(browser, cdp)
}

