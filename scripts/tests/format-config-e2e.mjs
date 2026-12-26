import {
  BASE, api, check, clickExpression, clickText, cleanupFixture, createBillFixture, dismissOverlays,
  ev, fillSelector, getAppVersion, getLedgerId, login, openAuthenticatedPage, sleep, startBrowser,
  stopBrowser, waitFor,
} from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const configs = await api('GET', '/api/admin/rental/business-configs', undefined, token)
const meterConfig = configs.find((item) => item.key === 'meter_display')
const originalValue = JSON.parse(JSON.stringify(meterConfig.value))
const fixture = await createBillFixture(token, ledgerId, 'FMT')
await api('PUT', `/api/rental/bills/${fixture.bill.id}?ledger_id=${ledgerId}`, { room_id: fixture.room.id, period: fixture.bill.period, calculation_mode: 'manual', total_amount: 123.45 }, token)
await api('POST', `/api/rental/bills/${fixture.bill.id}/pay?ledger_id=${ledgerId}`, { amount: 123.45, note: '格式配置验收' }, token)
await api('PUT', `/api/rental/tenants/${fixture.tenant.id}?ledger_id=${ledgerId}`, { room_id: fixture.room.id, name: fixture.tenant.name, deposit: 12.34 }, token)
const stats = await api('GET', `/api/rental/stats?ledger_id=${ledgerId}`, undefined, token)
const analytics = await api('GET', `/api/rental/analytics?ledger_id=${ledgerId}&months=12`, undefined, token)
const tenantUser = await api('POST', '/api/auth/register', {
  username: 'fmt_tenant_' + Date.now().toString().slice(-8),
  password: 'FormatTenant123!',
  phone: '138' + Date.now().toString().slice(-8),
  role: 'tenant',
})
await api('POST', `/api/rental/tenants/${fixture.tenant.id}/account?ledger_id=${ledgerId}`, { user_id: tenantUser.user.id }, token)
let browser, cdp, adminSession, portalSession
const adminErrors = []
const portalErrors = []
const portalRequests = []

async function navigate(session, route) {
  await cdp.send('Page.navigate', { url: BASE + route }, session)
  await cdp.waitReady(session)
  await sleep(800)
  await dismissOverlays(cdp, session)
}

async function setFormat(amountDecimals) {
  const value = {
    ...originalValue,
    show_unit: true,
    water_decimals: 1,
    electric_decimals: 2,
    gas_decimals: 0,
    amount_decimals: amountDecimals,
  }
  await api('PUT', `/api/admin/rental/business-configs/${meterConfig.id}`, { value }, token)
  return value
}

try {
  ;({ browser, cdp } = await startBrowser(20052))
  adminSession = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin', width: 1280, height: 900, version })
  cdp.on('Runtime.exceptionThrown', adminSession, (params) => adminErrors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  cdp.on('Runtime.consoleAPICalled', adminSession, (params) => { if (params.type === 'error') adminErrors.push((params.args || []).map((arg) => arg.value ?? arg.description ?? '').join(' ')) })

  for (const decimals of [0, 1, 2]) {
    await setFormat(decimals)
    // 管理端金额统一带千分位（如 7,233 / 7,233.5），按当前小数位同步生成期望文案。
    const fmt = (n, d) => Number(n).toLocaleString('en-US', { minimumFractionDigits: d, maximumFractionDigits: d })
    const expectedDashboard = fmt(stats.month.total, decimals)
    const expectedAnalytics = fmt(analytics.summary.billed, decimals)
    const expectedBill = fmt(123.45, decimals)
    const expectedZero = fmt(0, decimals)
    const expectedDeposit = fmt(12.34, decimals)

    await navigate(adminSession, '/admin')
    await waitFor(cdp, adminSession, `document.body.innerText.includes('总览')`, '总览页')
    check('API fmtMoney ' + decimals + ' 位', await ev(cdp, adminSession, `[...document.querySelectorAll('.badge')].some((el) => (el.innerText || '').trim() === '应收 ' + ${JSON.stringify(expectedDashboard)} + ' 元')`))

    await navigate(adminSession, '/admin/payments')
    await waitFor(cdp, adminSession, `document.body.innerText.includes('收款记录')`, '收款记录页')
    await fillSelector(cdp, adminSession, 'input[placeholder="搜索房号 / 租户 / 备注 / 收款人…"]', fixture.room.room_no)
    await clickText(cdp, adminSession, '查询')
    await sleep(500)
    check('Payments formatMoney ' + decimals + ' 位', await ev(cdp, adminSession, `[...document.querySelectorAll('strong')].some((el) => (el.innerText || '').trim() === ${JSON.stringify(expectedBill)})`))

    await navigate(adminSession, '/admin/analytics')
    await waitFor(cdp, adminSession, `document.body.innerText.includes('统计分析')`, '统计分析页')
    check('Analytics formatMoney ' + decimals + ' 位', await ev(cdp, adminSession, `document.body.innerText.includes(${JSON.stringify(expectedAnalytics)})`))

    await navigate(adminSession, '/admin/tenants')
    await waitFor(cdp, adminSession, `document.body.innerText.includes(${JSON.stringify(fixture.tenant.name)})`, '租户列表')
    check('Tenants formatMoney ' + decimals + ' 位', await ev(cdp, adminSession, `document.body.innerText.includes(${JSON.stringify(expectedDeposit)})`))

    await navigate(adminSession, '/admin/meters')
    await waitFor(cdp, adminSession, `document.body.innerText.includes(${JSON.stringify(fixture.room.room_no)})`, '抄表列表')
    check('MeterRecords formatMoney ' + decimals + ' 位', await ev(cdp, adminSession, `document.body.innerText.includes(${JSON.stringify(expectedBill)})`))

    if (decimals === 0) {
      await clickText(cdp, adminSession, '录入读数')
      await waitFor(cdp, adminSession, `!!document.querySelector('.modal-shell')`, '录入读数弹窗')
      const steps = await ev(cdp, adminSession, `[...document.querySelectorAll('.modal-shell input[type="number"]')].slice(0, 6).map((el) => el.step)`)
      check('读数输入按水电气小数位', steps[0] === '0.1' && steps[1] === '0.01' && steps[2] === '1', JSON.stringify(steps))
      check('金额输入按 amount_decimals', steps[3] === '1' && steps[4] === '1' && steps[5] === '1', JSON.stringify(steps))
      await clickExpression(cdp, adminSession, `[...document.querySelectorAll('.modal-shell button')].find((el) => (el.innerText || '').trim() === '取消')`, '取消录入读数')

      await navigate(adminSession, '/admin/rooms')
      await clickExpression(cdp, adminSession, `[...document.querySelectorAll('button')].find((el) => (el.innerText || '').includes('新增房源'))`, '新增房源')
      await waitFor(cdp, adminSession, `!!document.querySelector('.modal-shell')`, '新增房源弹窗')
      check('房源表单历史金额 novalidate', await ev(cdp, adminSession, `document.querySelector('.modal-shell form')?.hasAttribute('novalidate')`))
      const roomSteps = await ev(cdp, adminSession, `[...document.querySelectorAll('.modal-shell input[type="number"]')].map((el) => el.step)`)
      check('房源金额与读数 step 按配置', roomSteps.includes('1') && roomSteps.includes('0.1') && roomSteps.includes('0.01'), JSON.stringify(roomSteps))
      await clickExpression(cdp, adminSession, `[...document.querySelectorAll('.modal-shell button')].find((el) => (el.innerText || '').trim() === '取消')`, '取消新增房源')

      await navigate(adminSession, '/admin/tenants')
      await waitFor(cdp, adminSession, `document.body.innerText.includes(${JSON.stringify(fixture.tenant.name)})`, '租户列表')
      const tenantEdit = `(() => { const row = [...document.querySelectorAll('tbody tr')].find((el) => (el.innerText || '').includes(${JSON.stringify(fixture.tenant.name)})); return row && [...row.querySelectorAll('button')].find((el) => (el.innerText || '').trim() === '编辑'); })()`
      await clickExpression(cdp, adminSession, tenantEdit, '编辑租户')
      await waitFor(cdp, adminSession, `!!document.querySelector('.modal-shell')`, '编辑租户弹窗')
      check('租户表单历史金额 novalidate', await ev(cdp, adminSession, `document.querySelector('.modal-shell form')?.hasAttribute('novalidate')`))
      const tenantSteps = await ev(cdp, adminSession, `[...document.querySelectorAll('.modal-shell input[type="number"]')].map((el) => el.step)`)
      check('租户金额与读数 step 按配置', tenantSteps.includes('1') && tenantSteps.includes('0.1') && tenantSteps.includes('0.01'), JSON.stringify(tenantSteps))
      await clickExpression(cdp, adminSession, `[...document.querySelectorAll('.modal-shell button')].find((el) => (el.innerText || '').trim() === '取消')`, '取消编辑租户')
      // 续租已收进租户行的「更多」下拉（2026-12-10 操作按钮过多折叠），先点更多再点续租。
      const moreBtn = `(() => { const row = [...document.querySelectorAll('tbody tr')].find((el) => (el.innerText || '').includes(${JSON.stringify(fixture.tenant.name)})); return row && [...row.querySelectorAll('button')].find((el) => (el.innerText || '').trim().startsWith('更多')); })()`
      await clickExpression(cdp, adminSession, moreBtn, '打开更多操作')
      await sleep(300)
      const renew = `[...document.querySelectorAll('[role="menu"] button')].find((el) => (el.innerText || '').trim() === '续租')`
      await clickExpression(cdp, adminSession, renew, '打开续租')
      await waitFor(cdp, adminSession, `!!document.querySelector('.modal-shell')`, '续租弹窗')
      await clickExpression(cdp, adminSession, `[...document.querySelectorAll('.modal-shell label')].find((el) => (el.innerText || '').includes('顺便调整月租金'))`, '勾选调整租金')
      check('续租租金 step 按配置', await ev(cdp, adminSession, `document.querySelector('.modal-shell input[placeholder="新租金"]')?.step === '1'`))
      await clickExpression(cdp, adminSession, `[...document.querySelectorAll('.modal-shell button')].find((el) => (el.innerText || '').trim() === '取消')`, '取消续租')

      await navigate(adminSession, '/admin/bills')
      await waitFor(cdp, adminSession, `document.body.innerText.includes(${JSON.stringify(fixture.room.room_no)})`, '账单列表')
      const edit = `(() => { const row = [...document.querySelectorAll('tbody tr')].find((el) => (el.innerText || '').includes(${JSON.stringify(fixture.room.room_no)})); return row && [...row.querySelectorAll('button')].find((el) => (el.innerText || '').trim() === '编辑'); })()`
      await clickExpression(cdp, adminSession, edit, '编辑历史金额账单')
      await waitFor(cdp, adminSession, `!!document.querySelector('.modal-shell')`, '编辑账单弹窗')
      check('历史金额编辑表单 novalidate', await ev(cdp, adminSession, `document.querySelector('.modal-shell form')?.hasAttribute('novalidate')`))
      check('历史金额保留两位且 step 不阻断', await ev(cdp, adminSession, `document.querySelector('.modal-shell input[type="number"]')?.value === '123.45' && document.querySelector('.modal-shell input[type="number"]')?.step === '1'`))
      await clickText(cdp, adminSession, '保存')
      await waitFor(cdp, adminSession, `!document.querySelector('.modal-shell')`, '历史金额保存关闭')
      const savedBill = await api('GET', `/api/rental/bills/${fixture.bill.id}?ledger_id=${ledgerId}`, undefined, token)
      check('历史金额保存成功', savedBill.bill?.total_amount === 123.45, String(savedBill.bill?.total_amount))
    }
  }

  await setFormat(0)
  portalSession = await openAuthenticatedPage(cdp, { token: tenantUser.token, ledgerId: 0, route: '/portal/bills', width: 1280, height: 900, version })
  cdp.on('Runtime.exceptionThrown', portalSession, (params) => portalErrors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  cdp.on('Runtime.consoleAPICalled', portalSession, (params) => { if (params.type === 'error') portalErrors.push((params.args || []).map((arg) => arg.value ?? arg.description ?? '').join(' ')) })
  cdp.on('Network.requestWillBeSent', portalSession, (params) => portalRequests.push(params.request.url))
  await waitFor(cdp, portalSession, `document.body.innerText.includes('我的账单') && document.body.innerText.includes(${JSON.stringify(fixture.room.room_no)})`, '门户账单')
  check('门户金额按 amount_decimals 显示', await ev(cdp, portalSession, `document.body.innerText.includes('123') && !document.body.innerText.includes('123.45')`))
  check('门户不请求完整业务配置', !portalRequests.some((url) => url.includes('/api/rental/business-configs')), JSON.stringify(portalRequests))

  check('管理端格式场景无 JS/console error', adminErrors.length === 0, adminErrors.join(' | '))
  check('门户格式场景无 JS/console error', portalErrors.length === 0, portalErrors.join(' | '))
  console.log('FORMAT_CONFIG_E2E_PASS ' + JSON.stringify({ billTotal: 123.45, deposit: 12.34, precisions: [0, 1, 2] }))
} finally {
  await api('PUT', `/api/admin/rental/business-configs/${meterConfig.id}`, { value: originalValue }, token)
  await cleanupFixture(token, ledgerId, { billIds: [fixture.bill.id], tenantIds: [fixture.tenant.id], roomIds: [fixture.room.id] })
  await stopBrowser(browser, cdp)
}
