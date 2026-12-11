import {
  BASE, api, check, cleanupFixture, clickExpression, clickText, createBillFixture, dismissOverlays, ev,
  getLedgerId, getAppVersion, login, openAuthenticatedPage, sleep, startBrowser, stopBrowser, waitFor,
} from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const fixture = await createBillFixture(token, ledgerId, 'TABLE')
await api('POST', `/api/rental/bills/${fixture.bill.id}/pay?ledger_id=${ledgerId}`, { amount: 100, note: '列设置验收收款' }, token)
let browser, cdp, session
const errors = []
try {
  ;({ browser, cdp } = await startBrowser())
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/bills', version })
  cdp.on('Runtime.exceptionThrown', session, (params) => errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  await waitFor(cdp, session, `document.querySelectorAll('table').length > 0`, '账单表格')
  await dismissOverlays(cdp, session)
  const before = await ev(cdp, session, `document.querySelectorAll('table')[0].querySelectorAll('thead th').length`)
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '列设置')
  const waterToggle = `[...document.querySelectorAll('label')].find((el) => (el.innerText || '').trim() === '水费')?.querySelector('input[type=checkbox]')`
  const stickyToggle = `[...document.querySelectorAll('label')].find((el) => (el.innerText || '').trim() === '固定操作列')?.querySelector('input[type=checkbox]')`
  if (await ev(cdp, session, `!!(${waterToggle}) && (${waterToggle}).checked`)) await clickExpression(cdp, session, waterToggle, '隐藏水费列')
  if (await ev(cdp, session, `!!(${stickyToggle}) && !(${stickyToggle}).checked`)) await clickExpression(cdp, session, stickyToggle, '固定操作列')
  await sleep(400)
  const after = await ev(cdp, session, `document.querySelectorAll('table')[0].querySelectorAll('thead th').length`)
  check('水费列可隐藏', after === before - 1, `${before}->${after}`)
  check('水费表头已隐藏', await ev(cdp, session, `![...document.querySelectorAll('table')[0].querySelectorAll('th')].some((el) => (el.innerText || '').includes('水费（元）'))`))
  const sticky = await ev(cdp, session, `(() => { const th = [...document.querySelectorAll('table')[0].querySelectorAll('th')].filter((el) => (el.innerText || '').includes('操作')).at(-1); return th ? { cls: th.className, position: getComputedStyle(th).position, right: getComputedStyle(th).right } : null; })()`)
  check('固定操作列样式生效', sticky?.cls.includes('sticky-action-column') && sticky.position === 'sticky' && sticky.right === '0px', JSON.stringify(sticky))

  await cdp.send('Page.reload', { ignoreCache: true }, session)
  await cdp.waitReady(session)
  await sleep(900)
  check('列设置刷新后保持', await ev(cdp, session, `![...document.querySelectorAll('table')[0].querySelectorAll('th')].some((el) => (el.innerText || '').includes('水费（元）')) && [...document.querySelectorAll('table')[0].querySelectorAll('th')].filter((el) => (el.innerText || '').includes('操作')).at(-1)?.className.includes('sticky-action-column')`))
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '列设置')
  await clickText(cdp, session, '恢复默认')
  await sleep(400)
  check('列设置可恢复默认', await ev(cdp, session, `[...document.querySelectorAll('table')[0].querySelectorAll('th')].some((el) => (el.innerText || '').includes('水费（元）')) && ![...document.querySelectorAll('table')[0].querySelectorAll('th')].filter((el) => (el.innerText || '').includes('操作')).at(-1)?.className.includes('sticky-action-column')`))

  const routes = ['/admin/tenants', '/admin/rooms', '/admin/meters', '/admin/payments', '/admin/users', '/admin/audit', '/admin/backups']
  for (const route of routes) {
    await cdp.send('Page.navigate', { url: BASE + route }, session)
    await cdp.waitReady(session)
    await waitFor(cdp, session, `!!document.querySelector('button[aria-label="列设置"]')`, '列设置入口 ' + route, 10000)
    check('列设置入口存在 ' + route, await ev(cdp, session, `!!document.querySelector('button[aria-label="列设置"]') && document.querySelector('button[aria-label="列设置"]').getBoundingClientRect().width > 0`))
  }

  await cdp.send('Page.navigate', { url: BASE + '/admin/tenants' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, `!!document.querySelector('.table-scroll-body') && !!document.querySelector('button[aria-label="列设置"]')`, '租户表格', 10000)
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '租户列设置')
  const tenantStickyToggle = `[...document.querySelectorAll('label')].find((el) => (el.innerText || '').trim() === '固定操作列')?.querySelector('input[type=checkbox]')`
  if (await ev(cdp, session, `!!(${tenantStickyToggle}) && !(${tenantStickyToggle}).checked`)) await clickExpression(cdp, session, tenantStickyToggle, '租户固定操作列')
  await sleep(300)
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '关闭租户列设置')
  await waitFor(cdp, session, `!!document.querySelector('th.sticky-action-column')`, '租户固定操作列', 10000)
  const tenantSticky = await ev(cdp, session, `(async () => {
    const body = document.querySelector('.table-scroll-body')
    const th = document.querySelector('th.sticky-action-column')
    if (!body || !th) return null
    const before = th.getBoundingClientRect().x
    body.scrollLeft = 400
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
    const after = th.getBoundingClientRect().x
    return { before, after, left: body.scrollLeft, position: getComputedStyle(th).position, right: getComputedStyle(th).right }
  })()`)
  check('租户固定操作列滚动后位置不变', tenantSticky?.position === 'sticky' && tenantSticky?.right === '0px' && Math.abs(tenantSticky.before - tenantSticky.after) < 1, JSON.stringify(tenantSticky))

  // 房源页同样要固定，且最后一个按钮（删除）必须完整在固定列内、与右边缘留出内边距
  // —— 2026-12-10 用户反馈「房源页删除被裁掉、滚动后贴边」，用例锁死这一行为。
  await cdp.send('Page.navigate', { url: BASE + '/admin/rooms' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, `!!document.querySelector('.table-scroll-body') && !!document.querySelector('button[aria-label="列设置"]')`, '房源表格', 10000)
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '房源列设置')
  const roomStickyToggle = `[...document.querySelectorAll('label')].find((el) => (el.innerText || '').trim() === '固定操作列')?.querySelector('input[type=checkbox]')`
  if (await ev(cdp, session, `!!(${roomStickyToggle}) && !(${roomStickyToggle}).checked`)) await clickExpression(cdp, session, roomStickyToggle, '房源固定操作列')
  await sleep(300)
  await clickExpression(cdp, session, `document.querySelector('button[aria-label="列设置"]')`, '关闭房源列设置')
  await waitFor(cdp, session, `!!document.querySelector('th.sticky-action-column')`, '房源固定操作列', 10000)
  const roomSticky = await ev(cdp, session, `(async () => {
    const body = document.querySelector('.table-scroll-body')
    body.scrollLeft = body.scrollWidth
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
    const th = document.querySelector('th.sticky-action-column')
    const tds = [...document.querySelectorAll('tbody td.sticky-action-column')]
    const br = body.getBoundingClientRect()
    let minGap = null
    for (const td of tds) {
      const btns = [...td.querySelectorAll('button')]
      if (!btns.length) continue
      const gap = Math.round(br.right - btns[btns.length - 1].getBoundingClientRect().right)
      if (minGap === null || gap < minGap) minGap = gap
    }
    return { position: th ? getComputedStyle(th).position : null, thWidth: th ? Math.round(th.getBoundingClientRect().width) : 0, minGap, aligned: th ? Math.abs(th.getBoundingClientRect().right - br.right) < 2 : false }
  })()`)
  check('房源固定操作列贴右且删除不贴边', roomSticky?.position === 'sticky' && roomSticky?.aligned && roomSticky.minGap >= 12, JSON.stringify(roomSticky))
  check('房源操作列宽度足够容纳全部按钮', (roomSticky?.thWidth ?? 0) >= 240, JSON.stringify(roomSticky))

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await cdp.send('Page.navigate', { url: BASE + '/admin/bills' }, session)
  await cdp.waitReady(session)
  await sleep(700)
  check('手机账单无横向溢出', await ev(cdp, session, `document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1`))
  check('手机隐藏桌面列设置按钮', await ev(cdp, session, `!document.querySelector('button[aria-label="列设置"]') || document.querySelector('button[aria-label="列设置"]').getBoundingClientRect().width === 0`))
  check('表格列设置场景无 JS 异常', errors.length === 0, errors.join(' | '))
  process.stdout.write('TABLE_SETTINGS_E2E_PASS\n')
} catch (error) {
  process.stdout.write('TABLE_SETTINGS_E2E_FAIL ' + (error.stack || error) + '\n')
  process.exitCode = 1
} finally {
  await cleanupFixture(token, ledgerId, { billIds: [fixture.bill.id], tenantIds: [fixture.tenant.id], roomIds: [fixture.room.id] })
  await stopBrowser(browser, cdp)
}
