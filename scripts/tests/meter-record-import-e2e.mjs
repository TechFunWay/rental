// meter-record-import-e2e.mjs — 抄表记录批量导入（2026-12-26 粉丝需求）
// 真实点击：抄表记录页 → 导入读数 → 下载模板 → 上传 CSV → 预览（灵活表头/部分错误）
// → 确认导入 → 结果汇总 → 列表刷新；再验证手机端 375px 布局与二次更新。
import path from 'node:path'
import { mkdir, writeFile } from 'node:fs/promises'
import { execFileSync } from 'node:child_process'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, api, login, check, getAppVersion, startBrowser, stopBrowser } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-meter-record-import-20261226')
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
const version = await getAppVersion()
const now = new Date()
const period = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}`
const today = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`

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

const csvCell = (value) => /[",\r\n]/.test(String(value)) ? '"' + String(value).replaceAll('"', '""') + '"' : String(value)
const toCSV = (rows) => '\uFEFF' + rows.map((row) => row.map(csvCell).join(',')).join('\r\n') + '\r\n'

let safe, pw, browser, desktopCtx, mobileCtx
let desktop, mobile
const pageErrors = []
let ledgerId = 0
let roomA, roomB, roomC1, roomC2
let allPassed = false
process.on('unhandledRejection', (reason) => {
  if (allPassed && /TargetClosedError|Target page, context or browser has been closed/.test(String(reason))) return
  throw reason
})

function normalized(text) {
  return String(text || '').replace(/\s+/g, ' ').trim()
}

async function summaryMap(page) {
  return page.evaluate(() => {
    const root = document.querySelector('.modal-panel [aria-live]')
    const out = {}
    for (const cell of root?.children || []) {
      const label = cell.querySelector('div:nth-child(1)')?.textContent?.trim()
      const value = cell.querySelector('div:nth-child(2)')?.textContent?.trim()
      if (label) out[label] = value
    }
    return out
  })
}

async function attachAuth(page, targetLedgerId) {
  await page.addInitScript((d) => {
    localStorage.setItem('rental.token', d.token)
    localStorage.setItem('rental.current_ledger', String(d.ledgerId))
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    localStorage.setItem('rental.donate_supported_version', d.version)
    localStorage.setItem('rental.donate_auto_prompt_version', d.version)
    localStorage.setItem('rental.donate_banner_dismissed_version', d.version)
    Object.defineProperty(window, 'showSaveFilePicker', { value: undefined, configurable: true })
  }, { token, ledgerId: targetLedgerId, version })
  page.on('pageerror', (error) => pageErrors.push(String(error)))
}

async function dismissExtraModals(page) {
  for (const label of ['稍后再说', '以后再说', '知道了']) {
    const btn = page.getByRole('button', { name: label, exact: true }).first()
    if (await btn.isVisible().catch(() => false)) await btn.click().catch(() => {})
  }
}

try {
  const createdLedger = await api('POST', '/api/rental/ledgers', { name: '抄表导入验收-' + run, usernames: '' }, token)
  ledgerId = Number(createdLedger.id)
  check('创建验收专用台账', ledgerId > 0, String(ledgerId))
  const q = 'ledger_id=' + ledgerId
  const roomNoA = 'MR-A' + run
  const roomNoB = 'MR-B' + run
  const dupNo = 'MR-D' + run
  roomA = await api('POST', '/api/rental/rooms?' + q, { room_no: roomNoA, community: '一期', building: '1栋', unit: '1单元', default_rent: 1000 }, token)
  roomB = await api('POST', '/api/rental/rooms?' + q, { room_no: roomNoB, community: '二期', building: '2栋', default_rent: 1000 }, token)
  roomC1 = await api('POST', '/api/rental/rooms?' + q, { room_no: dupNo, community: 'A区', building: '1栋', default_rent: 900 }, token)
  roomC2 = await api('POST', '/api/rental/rooms?' + q, { room_no: dupNo, community: 'B区', building: '2栋', default_rent: 900 }, token)
  await api('POST', '/api/rental/meter-records?' + q, {
    room_id: roomA.id, period, water: 100, elec: 200, gas: 30, read_at: '2026-11-20', note: '旧备注',
  }, token)

  const csvPath = path.join(OUT, '现场读数.csv')
  await writeFile(csvPath, toCSV([
    ['2026 年现场抄表清单'],
    ['抄表日期', '备注', '电表(度)', '房间号', '多余列'],
    ['2026/12/3', '', '1,234.5度', roomNoA, '忽略我'],
    ['', '', '88', roomNoB, '忽略我'],
    ['', '', '66', dupNo, '忽略我'],
    ['', '', '-5', roomNoB, ''],
    ['', '', '99', roomNoB, ''],
  ]))
  const mobileCsvPath = path.join(OUT, '手机端补录.csv')
  await writeFile(mobileCsvPath, toCSV([
    ['房号', '水表读数', '电表读数'],
    [roomNoB, '55', ''],
  ]))
  const multiCsvPath = path.join(OUT, '多表一起导入.csv')
  await writeFile(multiCsvPath, toCSV([
    ['房源ID', '燃气表读数', '水表读数', '电表读数'],
    [roomC1.id, '33', '11', '22'],
  ]))

  const boot = await startBrowser(9372)
  safe = boot.browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
  browser = pw
  desktopCtx = await pw.newContext({ viewport: { width: 1440, height: 900 }, acceptDownloads: true })
  desktop = await desktopCtx.newPage()
  await attachAuth(desktop, ledgerId)

  await desktop.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded' })
  await desktop.waitForFunction(() => document.body.innerText.includes('抄表记录') && document.body.innerText.includes('导入读数'), null, { timeout: 20000 })
  await dismissExtraModals(desktop)
  check('抄表记录工具栏出现「导入读数」入口', await desktop.getByRole('button', { name: '导入读数', exact: true }).isVisible())
  await desktop.screenshot({ path: path.join(OUT, '01-meters-toolbar-desktop.png') })

  await desktop.getByRole('button', { name: '导入读数', exact: true }).click()
  await desktop.locator('.modal-panel').waitFor({ timeout: 10000 })
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('文件与账期'), null, { timeout: 10000 })
  const step1Text = await desktop.locator('.modal-panel').innerText()
  check('第一步说明明确不生成或修改账单', step1Text.includes('不生成或修改账单'))
  check('第一步说明支持只导入一种表或多种一起导入', step1Text.includes('只导入水表') && step1Text.includes('只导入电表') && step1Text.includes('多种一起导入'), step1Text.slice(0, 600))
  check('第一步说明包含可识别表头提示', step1Text.includes('房号') && step1Text.includes('水表读数') && step1Text.includes('列顺序不限'))

  const [download] = await Promise.all([
    desktop.waitForEvent('download', { timeout: 30000 }),
    desktop.getByRole('button', { name: /下载 Excel 模板/ }).click(),
  ])
  const templatePath = path.join(OUT, '抄表记录导入模板.xlsx')
  await download.saveAs(templatePath)
  const templateRows = xlsxRows(templatePath)
  check('模板表头包含房号与三项读数', templateRows[0].includes('房号') && templateRows[0].includes('水表读数') && templateRows[0].includes('电表读数') && templateRows[0].includes('燃气表读数'), JSON.stringify(templateRows[0]))
  check('模板带出当前台账房源与默认账期', templateRows.some((row) => row.includes(roomNoA) && row.includes(period)), JSON.stringify(templateRows.slice(0, 3)))

  await desktop.locator('.modal-panel input[type="file"]').setInputFiles(csvPath)
  await desktop.getByRole('button', { name: '上传并预览', exact: true }).click()
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('已识别表头'), null, { timeout: 25000 })
  const summary = await summaryMap(desktop)
  check('预览汇总：总行数 5', summary['总行数'] === '5', JSON.stringify(summary))
  check('预览汇总：可导入 2', summary['可导入'] === '2', JSON.stringify(summary))
  check('预览汇总：有错误 3', summary['有错误'] === '3', JSON.stringify(summary))
  check('预览汇总：新增 1 / 更新 1', summary['新增'] === '1' && summary['更新'] === '1', JSON.stringify(summary))
  const previewText = await desktop.locator('.modal-panel').innerText()
  const previewTable = await desktop.evaluate(() => {
    const table = document.querySelector('.modal-panel table')
    const rows = [...(table?.querySelectorAll('tbody tr') || [])]
    return {
      headers: [...(table?.querySelectorAll('thead th') || [])].map((th) => th.textContent?.trim() || ''),
      lineCells: rows.map((tr) => tr.querySelector('td:nth-child(1)')?.textContent?.trim() || ''),
      roomCells: rows.map((tr) => tr.querySelector('td:nth-child(2)')?.textContent?.trim() || ''),
    }
  })
  check('桌面预览表头有独立行号列', JSON.stringify(previewTable.headers) === JSON.stringify(['行号', '房源', '账期 / 抄表时间', '本次读数', '类型', '校验']), JSON.stringify(previewTable.headers))
  check('桌面预览每行行号独立显示', previewTable.lineCells.length === 5 && previewTable.lineCells.every((text, i) => text === `第 ${i + 3} 行`), JSON.stringify(previewTable.lineCells))
  check('桌面预览房源列不再混入行号', previewTable.roomCells.length === 5 && previewTable.roomCells.every((text) => text.length > 0 && !text.includes('行')), JSON.stringify(previewTable.roomCells))
  check('预览显示电表别名识别', previewText.includes('电表读数（文件列名「电表(度)」）'), previewText.slice(0, 500))
  check('预览提示只导入 2 条有效记录', previewText.includes('只会导入其余 2 条有效记录'))
  check('预览显示重名房源错误', previewText.includes('匹配到多套房源'))
  check('预览显示负数错误', previewText.includes('不能为负数'))
  check('预览显示同房同账期重复行错误', previewText.includes('与第 4 行重复'))
  check('预览有部分错误时仍允许确认导入', !(await desktop.getByRole('button', { name: /确认导入 2 条/ }).isDisabled()))
  await desktop.screenshot({ path: path.join(OUT, '02-preview-desktop.png') })

  await desktop.getByRole('button', { name: /确认导入 2 条/ }).click()
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('导入完成'), null, { timeout: 25000 })
  const doneText = normalized(await desktop.locator('.modal-panel').innerText())
  check('导入结果：新增 1 条', doneText.includes('新增 1 条'), doneText.slice(0, 500))
  check('导入结果：更新 1 条', doneText.includes('更新 1 条'), doneText.slice(0, 500))
  check('导入结果：未导入 3 条', doneText.includes('未导入 3 条'), doneText.slice(0, 500))
  check('导入结果列出未导入原因', doneText.includes('匹配到多套房源') && doneText.includes('不能为负数') && doneText.includes('重复'), doneText.slice(0, 700))
  await desktop.screenshot({ path: path.join(OUT, '03-result-desktop.png') })
  const reselectBtn = desktop.getByRole('button', { name: '重新选择文件', exact: true })
  check('部分行未导入时结果页提供「重新选择文件」入口', await reselectBtn.isVisible())
  await reselectBtn.click()
  await desktop.waitForFunction((p) => {
    const panel = document.querySelector('.modal-panel')?.innerText || ''
    return panel.includes('文件与账期') && panel.includes('默认账期') && panel.includes(p) && !panel.includes('导入完成')
  }, period, { timeout: 10000 })
  check('重新选择文件回到第一步、保留账期且清空旧文件',
    (await desktop.locator('.modal-panel').innerText()).includes('点击选择 Excel / CSV 文件')
    && await desktop.getByRole('button', { name: '上传并预览', exact: true }).isDisabled())
  await desktop.locator('.modal-panel').getByRole('button', { name: '取消', exact: true }).click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 10000 })

  await desktop.waitForFunction((roomNo) => document.body.innerText.includes(roomNo), roomNoB, { timeout: 15000 })
  const rowsRes = await api('GET', `/api/rental/meter-records?page=1&page_size=100&${q}`, undefined, token)
  const rows = rowsRes.items || rowsRes.list || []
  const recA = rows.find((r) => r.room_id === roomA.id && r.period === period)
  const recB = rows.find((r) => r.room_id === roomB.id && r.period === period)
  check('接口核对：已有记录只覆盖电表和抄表时间，保留水/气/备注', !!recA && recA.water === 100 && recA.elec === 1234.5 && recA.gas === 30 && recA.read_at === '2026-12-03' && recA.note === '旧备注', JSON.stringify(recA))
  check('接口核对：新记录电表 88、抄表时间默认今天', !!recB && recB.water === 0 && recB.elec === 88 && recB.gas === 0 && recB.read_at === today, JSON.stringify(recB))
  check('接口核对：错误行均未写入，只新增/更新 2 条', rows.length === 2, JSON.stringify(rows.map((r) => [r.room_id, r.period, r.water, r.elec])))
  const billsRes = await api('GET', `/api/rental/bills?page=1&page_size=100&${q}`, undefined, token)
  const bills = billsRes.items || billsRes.list || []
  check('导入不生成账单', bills.length === 0, JSON.stringify(bills.slice(0, 2)))

  // ---------- 多表种一起导入（桌面端） ----------
  await desktop.getByRole('button', { name: '导入读数', exact: true }).click()
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('文件与账期'), null, { timeout: 10000 })
  await desktop.locator('.modal-panel input[type="file"]').setInputFiles(multiCsvPath)
  await desktop.getByRole('button', { name: '上传并预览', exact: true }).click()
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('已识别表头'), null, { timeout: 25000 })
  const multiSummary = await summaryMap(desktop)
  check('多表一起导入预览：总 1 / 可导入 1 / 新增 1', multiSummary['总行数'] === '1' && multiSummary['可导入'] === '1' && multiSummary['新增'] === '1', JSON.stringify(multiSummary))
  const multiPreviewText = await desktop.locator('.modal-panel').innerText()
  check('多表一起导入预览显示三种读数（乱序表头）', multiPreviewText.includes('水 11') && multiPreviewText.includes('电 22') && multiPreviewText.includes('燃气 33'), multiPreviewText.slice(0, 600))
  await desktop.screenshot({ path: path.join(OUT, '03a-preview-multi-desktop.png') })
  await desktop.getByRole('button', { name: /确认导入 1 条/ }).click()
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('导入完成'), null, { timeout: 25000 })
  const multiDone = normalized(await desktop.locator('.modal-panel').innerText())
  check('多表一起导入结果：新增 1 条、未导入 0 条', multiDone.includes('新增 1 条') && multiDone.includes('未导入 0 条'), multiDone.slice(0, 500))
  await desktop.screenshot({ path: path.join(OUT, '03b-result-multi-desktop.png') })
  await desktop.getByRole('button', { name: '完成', exact: true }).click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 10000 })
  const rowsAfterMulti = await api('GET', `/api/rental/meter-records?page=1&page_size=100&${q}`, undefined, token)
  const multiRec = (rowsAfterMulti.items || rowsAfterMulti.list || []).find((r) => r.room_id === roomC1.id && r.period === period)
  check('接口核对：多表一起导入写入水 11 / 电 22 / 燃气 33', !!multiRec && multiRec.water === 11 && multiRec.elec === 22 && multiRec.gas === 33 && multiRec.read_at === today, JSON.stringify(multiRec))

  // ---------- 手机端 375px ----------
  mobileCtx = await pw.newContext({ viewport: { width: 375, height: 667 }, acceptDownloads: true })
  mobile = await mobileCtx.newPage()
  await attachAuth(mobile, ledgerId)
  await mobile.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded' })
  await mobile.waitForFunction(() => document.body.innerText.includes('抄表记录') && document.body.innerText.includes('导入读数'), null, { timeout: 20000 })
  await dismissExtraModals(mobile)
  const mPageOverflow = await mobile.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('手机端抄表记录页无横向溢出', mPageOverflow.sw <= mPageOverflow.cw + 1, JSON.stringify(mPageOverflow))
  await mobile.screenshot({ path: path.join(OUT, '04-meters-mobile.png') })

  await mobile.getByRole('button', { name: '导入读数', exact: true }).click()
  await mobile.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('文件与账期'), null, { timeout: 10000 })
  await mobile.locator('.modal-panel input[type="file"]').setInputFiles(mobileCsvPath)
  await mobile.getByRole('button', { name: '上传并预览', exact: true }).click()
  await mobile.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('已识别表头'), null, { timeout: 25000 })
  const mSummary = await summaryMap(mobile)
  check('手机端预览：总 1 / 可导入 1 / 更新 1', mSummary['总行数'] === '1' && mSummary['可导入'] === '1' && mSummary['更新'] === '1', JSON.stringify(mSummary))
  const mPreviewOverflow = await mobile.evaluate(() => {
    const panel = document.querySelector('.modal-panel')
    return { sw: panel.scrollWidth, cw: panel.clientWidth, docSw: document.documentElement.scrollWidth, docCw: document.documentElement.clientWidth }
  })
  check('手机端导入弹窗无横向溢出', mPreviewOverflow.sw <= mPreviewOverflow.cw + 1 && mPreviewOverflow.docSw <= mPreviewOverflow.docCw + 1, JSON.stringify(mPreviewOverflow))
  const mPreviewText = await mobile.locator('.modal-panel').innerText()
  const mMobileLineBadge = await mobile.locator('.modal-panel article span', { hasText: /^第 \d+ 行$/ }).first().textContent().catch(() => '')
  check('手机端行号独立成徽标', normalized(mMobileLineBadge) === '第 2 行', String(mMobileLineBadge))
  check('手机端预览显示水表 55 且仅覆盖本次填写项', mPreviewText.includes('水 55') && mPreviewText.includes('更新'), mPreviewText.slice(0, 500))
  await mobile.screenshot({ path: path.join(OUT, '05-preview-mobile.png') })

  await mobile.getByRole('button', { name: /确认导入 1 条/ }).click()
  await mobile.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('导入完成'), null, { timeout: 25000 })
  const mDone = normalized(await mobile.locator('.modal-panel').innerText())
  check('手机端导入结果：更新 1 条、未导入 0 条', mDone.includes('更新 1 条') && mDone.includes('未导入 0 条'), mDone.slice(0, 400))
  const mDoneOverflow = await mobile.evaluate(() => ({
    sw: document.querySelector('.modal-panel')?.scrollWidth || 0,
    cw: document.querySelector('.modal-panel')?.clientWidth || 0,
  }))
  check('手机端导入结果无横向溢出', mDoneOverflow.sw <= mDoneOverflow.cw + 1, JSON.stringify(mDoneOverflow))
  await mobile.screenshot({ path: path.join(OUT, '06-result-mobile.png') })
  await mobile.getByRole('button', { name: '完成', exact: true }).click()
  await mobile.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 10000 })

  const rowsAfterMobile = await api('GET', `/api/rental/meter-records?page=1&page_size=100&${q}`, undefined, token)
  const listAfter = rowsAfterMobile.items || rowsAfterMobile.list || []
  const recB2 = listAfter.find((r) => r.room_id === roomB.id && r.period === period)
  check('手机端只更新水表 55，保留电表 88 与抄表时间', !!recB2 && recB2.water === 55 && recB2.elec === 88 && recB2.gas === 0 && recB2.read_at === today, JSON.stringify(recB2))
  check('浏览器全程无页面脚本异常', pageErrors.length === 0, pageErrors.join(' | '))
  console.log('METER_RECORD_IMPORT_E2E_PASS')
  allPassed = true
} finally {
  try { await desktopCtx?.close() } catch {}
  try { await mobileCtx?.close() } catch {}
  try { await browser?.close() } catch {}
  try { if (safe) await stopBrowser(safe, null) } catch {}
  if (ledgerId) {
    try {
      // 验收专用台账用级联删除，确保 8910 真实实例不残留任何测试房客/读数。
      await api('DELETE', `/api/rental/ledgers/${ledgerId}?cascade=true`, undefined, token)
    } catch (error) {
      console.log('CLEANUP_FAILED', String(error).slice(0, 200))
    }
  }
}
if (allPassed) process.exit(0)