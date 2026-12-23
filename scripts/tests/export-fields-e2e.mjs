// export-fields-e2e.mjs — 2026-12-23 粉丝反馈：导出字段自选
// 真实点击：账单 / 房源 / 租户进入「自选导出」→ 清空 → 搜索勾选 → 导出 →
// 校验下载文件只含所选列且顺序与完整导出一致；租户缺回导必填给出提示且允许导出。
import path from 'node:path'
import { mkdir, readFile } from 'node:fs/promises'
import { execFileSync } from 'node:child_process'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, api, login, check, getAppVersion, startBrowser, stopBrowser } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-export-fields-20261223')
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
const version = await getAppVersion()
const createdLedger = await api('POST', '/api/rental/ledgers', { name: '导出字段测试-' + run, usernames: '' }, token)
const ledgerId = createdLedger.id
const q = 'ledger_id=' + ledgerId
let safe, pw, ctx
let page = null
const pageErrors = []
let ledgerCleanupDone = false
let allPassed = false
process.on('unhandledRejection', (reason) => {
  if (allPassed && /TargetClosedError|Target page, context or browser has been closed/.test(String(reason))) return
  throw reason
})

const xlsxRows = (file) => JSON.parse(execFileSync('python3', ['-c', [
  'import zipfile,xml.etree.ElementTree as ET,json,sys',
  'z=zipfile.ZipFile(sys.argv[1])',
  "root=ET.fromstring(z.read('xl/worksheets/sheet1.xml'))",
  "ns={'m':'http://schemas.openxmlformats.org/spreadsheetml/2006/main'}",
  'out=[]',
  "for row in root.findall('.//m:sheetData/m:row',ns):",
  '    cells=[]',
  "    for c in row.findall('m:c',ns):",
  "        t=c.find('m:is/m:t',ns)",
  "        v=c.find('m:v',ns)",
  "        cells.append((t.text or '') if t is not None else ((v.text or '') if v is not None else ''))",
  '    out.append(cells)',
  'print(json.dumps(out,ensure_ascii=False))',
].join('\n'), file], { encoding: 'utf8' }))

function parseCsvLine(line) {
  const out = []; let cur = ''; let inQ = false
  for (let i = 0; i < line.length; i++) {
    const c = line[i]
    if (inQ) {
      if (c === '"') { if (line[i + 1] === '"') { cur += '"'; i++ } else inQ = false }
      else cur += c
    } else if (c === '"') inQ = true
    else if (c === ',') { out.push(cur); cur = '' }
    else cur += c
  }
  out.push(cur)
  return out
}
const csvHeader = async (file) => parseCsvLine((await readFile(file, 'utf8')).replace(/^\uFEFF/, '').split(/\r?\n/)[0])
const checkedCount = () => page.locator('.modal-panel input[type=checkbox]:checked').count()

async function chooseField(label) {
  const input = page.locator('.modal-panel input[aria-label="搜索导出字段"]')
  await input.fill(label)
  await page.waitForTimeout(150)
  const lab = page.locator('.modal-panel label').filter({ hasText: label }).first()
  const box = lab.locator('input[type=checkbox]')
  check('搜索到字段「' + label + '」', await box.count() === 1)
  await box.check()
  await page.waitForTimeout(80)
}

try {
  // 测试数据：一个独立台账 + 房源/租户/账单/收款（末尾含收款人）
  const roomNo = 'EXPF-' + run
  const tenantName = '导出字段租户' + run
  const payee = '导出收款人' + run
  const room = await api('POST', '/api/rental/rooms?' + q, { room_no: roomNo, default_rent: 1000, community: '导出字段小区' + run }, token)
  const tenant = await api('POST', '/api/rental/tenants?' + q, { room_id: room.id, name: tenantName, phone: '13800001234' }, token)
  await api('POST', '/api/rental/bills?' + q, { room_id: room.id, period: '2026-08' }, token)
  const billsList = await api('GET', '/api/rental/bills?' + q + '&period_from=2026-08&period_to=2026-08', undefined, token)
  const bill = (billsList.items || []).find((x) => x.room_no === roomNo)
  check('准备：测试账单存在', !!bill, JSON.stringify(Object.keys(billsList).slice(0, 10)))
  await api('POST', '/api/rental/bills/' + bill.id + '/pay?' + q, {
    amount: 600, items: [{ key: 'rent', name: '租金', amount: 600 }],
    paid_at: '2026-08-05T09:00', payee,
  }, token)

  const boot = await startBrowser(9361)
  safe = boot.browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
  ctx = await pw.newContext({ viewport: { width: 1440, height: 900 }, acceptDownloads: true })
  await ctx.addInitScript((d) => {
    localStorage.setItem('rental.token', d.token)
    localStorage.setItem('rental.current_ledger', String(d.ledgerId))
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    localStorage.setItem('rental.donate_supported_version', d.version)
    localStorage.setItem('rental.donate_auto_prompt_version', d.version)
    localStorage.setItem('rental.donate_banner_dismissed_version', d.version)
    Object.defineProperty(window, 'showSaveFilePicker', { value: undefined, configurable: true })
  }, { token, ledgerId, version })
  page = await ctx.newPage()
  page.on('pageerror', (e) => pageErrors.push(String(e)))

  // ================= 账单 =================
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('抄表账单') && document.body.innerText.includes('自选导出'), null, { timeout: 20000 })
  await page.getByRole('button', { name: '自选导出', exact: true }).click()
  await page.getByText('自选导出字段 · 账单').waitFor({ timeout: 15000 })
  await page.waitForFunction(() => document.querySelectorAll('.modal-panel input[type=checkbox]').length > 50, null, { timeout: 10000 })
  const billFields = await page.locator('.modal-panel input[type=checkbox]').count()
  check('账单字段弹窗：可选字段数量 > 50', billFields > 50, String(billFields))
  check('账单字段弹窗：默认全选', (await checkedCount()) === billFields, String(await checkedCount()))
  check('账单字段弹窗：提示回导必需列', (await page.locator('.modal-panel').innerText()).includes('回导必需'))
  await page.screenshot({ path: path.join(OUT, 'bills-fields-modal-1440.png') })

  await page.getByRole('button', { name: '清空', exact: true }).click()
  check('账单字段弹窗：清空后计数 0 且导出按钮禁用', (await checkedCount()) === 0 && await page.getByTestId('export-fields-confirm').isDisabled())
  await chooseField('房号')
  await chooseField('收款时间')
  await chooseField('收款人')
  await chooseField('实收合计')
  await page.locator('.modal-panel input[aria-label="搜索导出字段"]').fill('')
  await page.waitForTimeout(200)
  const billModalText = await page.locator('.modal-panel').innerText()
  check('账单字段弹窗：已选 4 / ' + billFields, billModalText.includes('已选 4 / ' + billFields), billModalText.slice(0, 120))
  await page.screenshot({ path: path.join(OUT, 'bills-fields-selected-1440.png') })
  {
    const [dl] = await Promise.all([
      page.waitForEvent('download', { timeout: 30000 }),
      page.getByTestId('export-fields-confirm').click(),
    ])
    const file = await dl.path()
    const rows = xlsxRows(file)
    check('账单自选导出表头 = 房号/收款时间/收款人/实收合计', JSON.stringify(rows[0]) === JSON.stringify(['房号', '收款时间', '收款人', '实收合计']), JSON.stringify(rows[0]))
    check('账单自选导出数据行含房号与收款人', rows.length >= 2 && rows[1][0] === roomNo && rows[1].includes(payee), JSON.stringify(rows[1]))
    check('账单自选导出不含未选列（如 水费模式）', !JSON.stringify(rows).includes('水费模式'))
  }
  await page.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 8000 })
  check('账单导出后弹窗关闭', (await page.locator('.modal-panel').count()) === 0)

  // 再次打开：记住上次勾选 4 项
  await page.getByRole('button', { name: '自选导出', exact: true }).click()
  await page.waitForFunction(() => document.querySelectorAll('.modal-panel input[type=checkbox]').length > 50, null, { timeout: 10000 })
  await page.waitForTimeout(300)
  const checkedAgain = await checkedCount()
  check('账单字段弹窗：记住上次选择的 4 列', checkedAgain === 4, String(checkedAgain))
  await page.getByRole('button', { name: '取消', exact: true }).click()
  await page.waitForTimeout(200)

  // ================= 房源 =================
  await page.goto(BASE + '/admin/rooms', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('房源管理') && document.body.innerText.includes('自选导出'), null, { timeout: 20000 })
  await page.getByRole('button', { name: '自选导出', exact: true }).click()
  await page.getByText('自选导出字段 · 房源').waitFor({ timeout: 15000 })
  await page.waitForFunction(() => document.querySelectorAll('.modal-panel input[type=checkbox]').length > 20, null, { timeout: 10000 })
  const roomFields = await page.locator('.modal-panel input[type=checkbox]').count()
  check('房源字段弹窗：可选字段 > 20', roomFields > 20, String(roomFields))
  await page.getByRole('button', { name: '全选', exact: true }).click()
  await page.getByRole('button', { name: '清空', exact: true }).click()
  await chooseField('房号')
  await chooseField('在租租户')
  {
    const [dl] = await Promise.all([
      page.waitForEvent('download', { timeout: 30000 }),
      page.getByTestId('export-fields-confirm').click(),
    ])
    const file = await dl.path()
    const header = await csvHeader(file)
    const text = await readFile(file, 'utf8')
    check('房源自选导出表头 = 房号/在租租户', JSON.stringify(header) === JSON.stringify(['房号', '在租租户']), JSON.stringify(header))
    check('房源自选导出含当前租户', text.includes(roomNo) && text.includes(tenantName), text.slice(0, 160))
  }

  // ================= 租户 =================
  await page.goto(BASE + '/admin/tenants', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.body.innerText.includes('租户管理') && document.body.innerText.includes('自选导出'), null, { timeout: 20000 })
  await page.getByRole('button', { name: '自选导出', exact: true }).click()
  await page.getByText('自选导出字段 · 租户').waitFor({ timeout: 15000 })
  await page.waitForFunction(() => document.querySelectorAll('.modal-panel input[type=checkbox]').length > 20, null, { timeout: 10000 })
  const tenantFields = await page.locator('.modal-panel input[type=checkbox]').count()
  await page.getByRole('button', { name: '清空', exact: true }).click()
  await chooseField('姓名')
  await chooseField('电话')
  await page.locator('.modal-panel input[aria-label="搜索导出字段"]').fill('')
  await page.waitForTimeout(200)
  const tenantModal = await page.locator('.modal-panel').innerText()
  check('租户字段弹窗：缺少房号时提示回导必需', tenantModal.includes('未勾选回导必需列') && tenantModal.includes('房号'), tenantModal.slice(-200))
  await page.screenshot({ path: path.join(OUT, 'tenants-fields-missing-required-1440.png') })
  {
    const [dl] = await Promise.all([
      page.waitForEvent('download', { timeout: 30000 }),
      page.getByTestId('export-fields-confirm').click(),
    ])
    const file = await dl.path()
    const rows = xlsxRows(file)
    check('租户自选导出表头 = 姓名/电话', JSON.stringify(rows[0]) === JSON.stringify(['姓名', '电话']), JSON.stringify(rows[0]))
    check('租户自选导出含当前租户及电话', rows.some((r) => r[0] === tenantName && r[1] === '13800001234'), JSON.stringify(rows.slice(0, 3)))
  }

  // ================= 收款 / 抄表：入口与字段加载 =================
  for (const [route, kindLabel, sampleField] of [['/admin/payments', '收款记录', '收款人'], ['/admin/meters', '抄表记录', '账期']]) {
    await page.goto(BASE + route, { waitUntil: 'domcontentloaded' })
    await page.waitForFunction(() => document.body.innerText.includes('自选导出'), null, { timeout: 20000 })
    await page.getByRole('button', { name: '自选导出', exact: true }).click()
    await page.getByText('自选导出字段 · ' + kindLabel).waitFor({ timeout: 15000 })
    await page.waitForFunction(() => document.querySelectorAll('.modal-panel input[type=checkbox]').length > 5, null, { timeout: 10000 })
    const text = await page.locator('.modal-panel').innerText()
    check(kindLabel + '字段弹窗可打开并含「' + sampleField + '」', text.includes(sampleField), text.slice(0, 80))
    await page.getByRole('button', { name: '取消', exact: true }).click()
    await page.waitForTimeout(200)
  }

  // ================= 375 宽度：按钮与弹窗无横向溢出 =================
  await page.goto(BASE + '/admin/bills', { waitUntil: 'domcontentloaded' })
  await page.setViewportSize({ width: 375, height: 667 })
  await page.waitForTimeout(800)
  let layout = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('375 宽账单页无横向溢出（含自选导出按钮）', layout.sw <= layout.cw + 1, JSON.stringify(layout))
  await page.getByRole('button', { name: '自选导出', exact: true }).click()
  await page.waitForFunction(() => document.querySelectorAll('.modal-panel input[type=checkbox]').length > 50, null, { timeout: 10000 })
  await page.waitForTimeout(300)
  layout = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('375 宽字段弹窗无横向溢出', layout.sw <= layout.cw + 1, JSON.stringify(layout))
  await page.screenshot({ path: path.join(OUT, 'bills-fields-modal-375.png') })
  await page.getByRole('button', { name: '取消', exact: true }).click()

  check('页面无 JS 运行时报错', pageErrors.length === 0, pageErrors.join(' | ').slice(0, 300))

  // cleanup ledger (cascade) - do not fail test if cleanup refused
  ledgerCleanupDone = true
  await api('DELETE', '/api/rental/ledgers/' + ledgerId + '?cascade=true', undefined, token).catch((e) => console.log('cleanup ignored:', String(e).slice(0, 120)))
  console.log('EXPORT_FIELDS_E2E_PASS ' + version + ' ledger=' + ledgerId)
  allPassed = true
} finally {
  try { await ctx?.close() } catch {}
  try { await pw?.close() } catch {}
  try { await stopBrowser(safe, null) } catch {}
  if (!ledgerCleanupDone) {
    try { await api('DELETE', '/api/rental/ledgers/' + ledgerId + '?cascade=true', undefined, token) } catch {}
  }
}
process.exit(0)
