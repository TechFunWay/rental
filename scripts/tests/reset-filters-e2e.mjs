import {
  BASE, api, check, clickText, dismissOverlays, ev, fillSelector, getAppVersion, getLedgerId,
  login, openAuthenticatedPage, sleep, startBrowser, stopBrowser, waitFor,
} from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
let browser, cdp, session
const errors = []

async function navigate(route) {
  await cdp.send('Page.navigate', { url: BASE + route }, session)
  await cdp.waitReady(session)
  await sleep(500)
  await dismissOverlays(cdp, session)
}

async function chooseOption(optionText) {
  await ev(cdp, session, `(() => {
    const select = [...document.querySelectorAll('select')].find((el) => [...el.options].some((o) => o.textContent.trim() === ${JSON.stringify(optionText)}))
    if (!select) return false
    select.selectedIndex = 1
    select.dispatchEvent(new Event('change', { bubbles: true }))
    return true
  })()`)
}

async function resetCase(route, optionText, placeholder) {
  await navigate(route)
  if (optionText) await chooseOption(optionText)
  if (placeholder) await fillSelector(cdp, session, `input[placeholder="${placeholder}"]`, '重置验收')
  await clickText(cdp, session, route.includes('users') || route.includes('rooms') || route.includes('tenants') ? '搜索' : route.includes('audit') ? '筛选' : '查询')
  await clickText(cdp, session, '重置')
  await sleep(300)
  if (optionText) {
    const value = await ev(cdp, session, `(() => { const s = [...document.querySelectorAll('select')].find((el) => [...el.options].some((o) => o.textContent.trim() === ${JSON.stringify(optionText)})); return s ? s.value : null })()`)
    check(route + ' 重置清空下拉', value === '', JSON.stringify(value))
  }
  if (placeholder) {
    const value = await ev(cdp, session, `document.querySelector(${JSON.stringify('input[placeholder="' + placeholder + '"]')})?.value ?? null`)
    check(route + ' 重置清空关键词', value === '', JSON.stringify(value))
  }
}

try {
  ;({ browser, cdp } = await startBrowser(20056))
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/bills', width: 1280, height: 900, version })
  cdp.on('Runtime.exceptionThrown', session, (params) => errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  await resetCase('/admin/bills', '全部类型')
  await resetCase('/admin/rooms', '全部类型')
  await resetCase('/admin/tenants', null, '搜索姓名 / 电话 / 标签…')
  await resetCase('/admin/meters', '全部区域')
  await resetCase('/admin/payments', '全部区域')
  await resetCase('/admin/users', null, '搜索昵称/用户名...')
  await resetCase('/admin/audit', null, '用户名')
  check('查询重置场景无 JS 异常', errors.length === 0, errors.join(' | '))
  process.stdout.write('RESET_FILTERS_E2E_PASS\n')
} finally {
  await stopBrowser(browser, cdp)
}
