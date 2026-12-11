import { mkdir, writeFile } from 'node:fs/promises'
import path from 'node:path'
import {
  BASE,
  OUTPUT_DIR,
  api,
  check,
  clickExpression,
  clickText,
  dismissOverlays,
  ev,
  getAppVersion,
  getLedgerId,
  login,
  openAuthenticatedPage,
  sleep,
  startBrowser,
  stopBrowser,
  waitFor,
} from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const adminConfigs = await api('GET', '/api/admin/rental/business-configs', undefined, token)
const meterDisplay = adminConfigs.find((item) => item.key === 'meter_display')
check('系统 seeded meter_display 存在', !!meterDisplay)
const meterFields = new Set((meterDisplay?.options?.fields || []).map((field) => field.key))
check(
  'meter_display 使用水电气独立小数位结构',
  ['show_unit', 'water_decimals', 'electric_decimals', 'gas_decimals', 'amount_decimals'].every((key) => meterFields.has(key)),
)
const amountField = meterDisplay?.options?.fields?.find((field) => field.key === 'amount_decimals')
check('金额小数位可编辑且支持三档', !!amountField && !amountField.readonly && amountField.options?.length === 3)
const originalValue = JSON.parse(JSON.stringify(meterDisplay.value))
const updatedValue = {
  ...originalValue,
  show_unit: originalValue.show_unit !== true,
  water_decimals: String(originalValue.water_decimals) === '1' ? '0' : '1',
  amount_decimals: String(originalValue.amount_decimals) === '1' ? '0' : '1',
}

let browser
let cdp
let session
let updatePayload = null
const errors = []

async function rawStatus(method, url, body) {
  const response = await fetch(BASE + url, {
    method,
    headers: {
      'Content-Type': 'application/json',
      Authorization: 'Bearer ' + token,
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  return response.status
}

async function selectExpression(targetCdp, targetSession, expression, value) {
  await ev(targetCdp, targetSession, `(() => {
    const el = (${expression});
    if (!el) throw new Error('missing select');
    el.value = ${JSON.stringify(value)};
    el.dispatchEvent(new Event('change', { bubbles: true }));
  })()`)
  await sleep(180)
}

async function screenshot(targetCdp, targetSession, name) {
  await mkdir(OUTPUT_DIR, { recursive: true })
  const { data } = await targetCdp.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }, targetSession)
  const file = path.join(OUTPUT_DIR, name)
  await writeFile(file, Buffer.from(data, 'base64'))
  return file
}

async function navigate(route) {
  await cdp.send('Page.navigate', { url: BASE + route }, session)
  await cdp.waitReady(session)
  await sleep(700)
  await dismissOverlays(cdp, session)
}

async function openMeterDisplayEditor() {
  const expression = `(() => {
    const row = [...document.querySelectorAll('tbody tr, article')].find((el) => el.offsetParent !== null && (el.innerText || '').includes('meter_display'));
    return row && [...row.querySelectorAll('button')].find((el) => (el.innerText || '').trim() === '编辑');
  })()`
  await clickExpression(cdp, session, expression, '编辑 meter_display')
  await waitFor(cdp, session, `!!document.querySelector('.modal-shell')`, 'meter_display 编辑弹窗')
}

async function save() {
  await clickText(cdp, session, '保存')
  await waitFor(cdp, session, `!document.querySelector('.modal-shell')`, 'meter_display 编辑弹窗关闭')
  await sleep(250)
}

try {
  ;({ browser, cdp } = await startBrowser())
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/business-configs', width: 1280, height: 900, version })
  await cdp.send('Network.enable', {}, session)
  cdp.on('Runtime.exceptionThrown', session, (params) => {
    errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown'))
  })
  cdp.on('Runtime.consoleAPICalled', session, (params) => {
    if (params.type !== 'error') return
    const text = (params.args || []).map((arg) => arg.value ?? arg.description ?? '').join(' ')
    if (!text.includes('favicon')) errors.push(text)
  })
  cdp.on('Page.javascriptDialogOpening', session, async (params) => {
    errors.push('native dialog: ' + params.type)
    await cdp.send('Page.handleJavaScriptDialog', { accept: false }, session).catch(() => {})
  })
  cdp.on('Network.requestWillBeSent', session, (params) => {
    if (params.request.method === 'PUT' && params.request.url.includes('/api/admin/rental/business-configs/')) {
      try { updatePayload = JSON.parse(params.request.postData || '{}') } catch { updatePayload = null }
    }
  })

  await waitFor(cdp, session, `document.body.innerText.includes('业务配置')`, '业务配置页面')
  await dismissOverlays(cdp, session)
  check('页面显示系统配置提示', await ev(cdp, session, `document.body.innerText.includes('系统配置，仅支持修改配置值')`))
  check('列表无排序列', await ev(cdp, session, `!document.querySelector('thead')?.innerText.includes('排序')`))
  check('列表六列支持点击排序', await ev(cdp, session, `['配置名称','配置键','类型','配置值摘要','说明','状态'].every((label) => [...document.querySelectorAll('thead button')].some((el) => (el.innerText || '').includes(label)))`))
  await clickExpression(cdp, session, `document.querySelector('thead th:first-child button')`, '配置名称表头')
  check('配置名称表头切换降序', await ev(cdp, session, `document.querySelector('thead th')?.getAttribute('aria-sort') === 'descending'`))
  check('页面无新增配置按钮', await ev(cdp, session, `![...document.querySelectorAll('button')].some((el) => (el.innerText || '').trim() === '新增配置')`))
  check('页面无删除按钮', await ev(cdp, session, `![...document.querySelectorAll('button')].some((el) => (el.innerText || '').trim() === '删除')`))
  check('POST 创建接口返回 404', await rawStatus('POST', '/api/admin/rental/business-configs', {}) === 404)
  check('DELETE 删除接口返回 404', await rawStatus('DELETE', '/api/admin/rental/business-configs/999999999') === 404)

  await openMeterDisplayEditor()
  check('编辑态名称只读文本', await ev(cdp, session, `!document.querySelector('.modal-shell input[maxlength="80"]') && document.querySelector('.modal-shell').innerText.includes(${JSON.stringify(meterDisplay.name)})`))
  check('编辑态配置键只读文本', await ev(cdp, session, `!document.querySelector('.modal-shell input[maxlength="64"]') && document.querySelector('.modal-shell').innerText.includes('meter_display')`))
  check('编辑态类型只读文本', await ev(cdp, session, `!document.querySelector('.modal-shell [aria-label="类型"]') && document.querySelector('.modal-shell').innerText.includes('JSON')`))
  check('编辑态无配置结构区', await ev(cdp, session, `!document.querySelector('.modal-shell').innerText.includes('配置结构')`))
  check('JSON 字段键不作为输入框', await ev(cdp, session, `!document.querySelector('.modal-shell input[aria-label="字段键"]')`))
  check('JSON 字段名称为主显示', await ev(cdp, session, `document.querySelector('.modal-shell').innerText.includes('读数后显示单位') && document.querySelector('.modal-shell').innerText.includes('show_unit')`))

  const showUnitSwitch = `(() => {
    const label = [...document.querySelectorAll('.modal-shell label')].find((el) => (el.innerText || '').trim() === '读数后显示单位');
    return label?.closest('.rounded-lg')?.querySelector('[role="switch"]');
  })()`
  check('开关开启旋钮不越界', await ev(cdp, session, `(() => { const sw = ${showUnitSwitch}; const knob = sw?.querySelector('span'); if (!sw || !knob) return false; const a = sw.getBoundingClientRect(); const b = knob.getBoundingClientRect(); return b.left >= a.left - 0.5 && b.right <= a.right + 0.5; })()`))
  await clickExpression(cdp, session, showUnitSwitch, '切换读数单位显示')
  check('开关关闭旋钮左对齐', await ev(cdp, session, `(() => { const sw = ${showUnitSwitch}; const knob = sw?.querySelector('span'); if (!sw || !knob) return false; const a = sw.getBoundingClientRect(); const b = knob.getBoundingClientRect(); return Math.abs(b.left - a.left) <= 3; })()`))
  const waterSelect = `(() => {
    const label = [...document.querySelectorAll('.modal-shell label')].find((el) => (el.innerText || '').trim() === '水表读数小数位');
    return label?.closest('.rounded-lg')?.querySelector('select');
  })()`
  await selectExpression(cdp, session, waterSelect, updatedValue.water_decimals)
  const amountSelect = `(() => {
    const label = [...document.querySelectorAll('.modal-shell label')].find((el) => (el.innerText || '').trim() === '金额小数位');
    return label?.closest('.rounded-lg')?.querySelector('select');
  })()`
  await selectExpression(cdp, session, amountSelect, updatedValue.amount_decimals)
  check('JSON 预览实时更新', (await ev(cdp, session, `document.querySelector('.modal-shell pre')?.innerText || ''`)).includes(updatedValue.water_decimals))
  await save()

  check('PUT 仅提交 value', JSON.stringify(Object.keys(updatePayload || {}).sort()) === JSON.stringify(['value']), JSON.stringify(updatePayload))
  check('PUT 提交更新后的 show_unit', updatePayload?.value?.show_unit === updatedValue.show_unit)
  check('PUT 提交更新后的 water_decimals', String(updatePayload?.value?.water_decimals) === updatedValue.water_decimals)
  check('PUT 提交更新后的 amount_decimals', String(updatePayload?.value?.amount_decimals) === updatedValue.amount_decimals)

  const afterAdmin = await api('GET', '/api/admin/rental/business-configs', undefined, token)
  const savedMeter = afterAdmin.find((item) => item.key === 'meter_display')
  check('管理接口读取更新值', savedMeter?.value?.show_unit === updatedValue.show_unit && String(savedMeter?.value?.water_decimals) === updatedValue.water_decimals && String(savedMeter?.value?.amount_decimals) === updatedValue.amount_decimals)
  const publicConfigs = await api('GET', '/api/rental/business-configs', undefined, token)
  const publicMeter = publicConfigs.find((item) => item.key === 'meter_display')
  check('公开接口读取更新值', publicMeter?.value?.show_unit === updatedValue.show_unit && String(publicMeter?.value?.water_decimals) === updatedValue.water_decimals && String(publicMeter?.value?.amount_decimals) === updatedValue.amount_decimals)

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await navigate('/admin/business-configs')
  await waitFor(cdp, session, `document.body.innerText.includes('业务配置')`, '手机业务配置页面')
  const mobileOverflow = await ev(cdp, session, `({ scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth })`)
  check('375px 页面无横向溢出', mobileOverflow.scroll <= mobileOverflow.client + 1, JSON.stringify(mobileOverflow))
  check('375px 无新增/删除按钮', await ev(cdp, session, `![...document.querySelectorAll('button')].some((el) => ['新增配置', '删除'].includes((el.innerText || '').trim()))`))
  await screenshot(cdp, session, 'business-config-mobile-list.png')
  await openMeterDisplayEditor()
  await sleep(350)
  const mobileModalOverflow = await ev(cdp, session, `({ scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth, modal: !!document.querySelector('.modal-shell') })`)
  check('375px 弹窗无横向溢出', mobileModalOverflow.modal && mobileModalOverflow.scroll <= mobileModalOverflow.client + 1, JSON.stringify(mobileModalOverflow))
  await screenshot(cdp, session, 'business-config-mobile-modal.png')
  await clickText(cdp, session, '取消')

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false }, session)
  await navigate('/admin/business-configs')
  await waitFor(cdp, session, `document.body.innerText.includes('业务配置')`, '桌面业务配置页面')
  check('1280px 桌面表格可见', await ev(cdp, session, `!!document.querySelector('table') && document.querySelector('table').getBoundingClientRect().width > 0`))
  const desktopOverflow = await ev(cdp, session, `({ scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth })`)
  check('1280px 页面无横向溢出', desktopOverflow.scroll <= desktopOverflow.client + 1, JSON.stringify(desktopOverflow))
  await screenshot(cdp, session, 'business-config-desktop-list.png')

  check('业务配置场景无 JS/console/native dialog 错误', errors.length === 0, errors.join(' | '))
  process.stdout.write('BUSINESS_CONFIG_E2E_PASS ' + JSON.stringify({ meterDisplayId: meterDisplay.id, mobileOverflow, desktopOverflow }) + '\n')
} catch (error) {
  process.stdout.write('BUSINESS_CONFIG_E2E_FAIL ' + (error.stack || error) + '\n')
  process.exitCode = 1
  try { if (session) await screenshot(cdp, session, 'business-config-e2e-failure.png') } catch {}
} finally {
  try {
    await api('PUT', '/api/admin/rental/business-configs/' + meterDisplay.id, { value: originalValue }, token)
  } catch (error) {
    process.stdout.write('BUSINESS_CONFIG_E2E_RESTORE_WARN ' + (error.message || error) + '\n')
    process.exitCode = 1
  }
  await stopBrowser(browser, cdp)
}
