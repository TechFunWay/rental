// tenant-full-info-e2e.mjs — 租户列表全量字段 + 导出与模板表头一致 + 导入预览识别（2026-12-16）
import path from 'node:path'
import { mkdir, readdir, rm } from 'node:fs/promises'
import { execFileSync } from 'node:child_process'
import {
  BASE, login, getLedgerId, startBrowser, stopBrowser, openAuthenticatedPage,
  setDownloadPath, waitForDownload, dismissOverlays, ev, waitFor, clickExpression, sleep,
} from './e2e-helpers.mjs'

const ART = path.resolve(import.meta.dirname, '../../tmp/e2e-full-info')
const EXPECTED_HEADER = [
  '小区', '房号', '姓名', '电话', '身份证号', '入住日期', '租约到期日', '押金', '水费模式', '水费单价',
  '水费包月金额', '缴费周期', '缴费日', '提前提醒天数', '备注', '在租状态', '出生日期', '年龄', '性别',
  '楼栋', '单元', '楼层', '身份证住址', '紧急联系人', '紧急联系电话', '标签', '退租日期', '押金明细',
  '入住水表', '入住电表', '入住燃气表', '出账日锚点', '整单按周期出账', '不参与计费项目',
]
const pass = (name, detail = '') => process.stdout.write('PASS ' + name + (detail ? ' :: ' + detail : '') + '\n')
const assert = (name, ok, detail = '') => { if (!ok) throw new Error(name + (detail ? ' :: ' + detail : '')); pass(name, detail) }
const sheetTexts = (file) => JSON.parse(execFileSync('python3', ['-c', "import zipfile,re,json,sys\nz=zipfile.ZipFile(sys.argv[1])\nx=z.read('xl/worksheets/sheet1.xml').decode()\nprint(json.dumps(re.findall(r'<t[^>]*>(.*?)</t>', x), ensure_ascii=False))", file], { encoding: 'utf8' }))

await mkdir(ART, { recursive: true })
for (const n of await readdir(ART)) { try { await rm(path.join(ART, n), { force: true, recursive: true }) } catch {} }
const token = await login()
const ledgerId = await getLedgerId(token)
const { browser, cdp } = await startBrowser(20032)
let session
const pageErrors = []
try {
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/tenants', width: 1440, height: 900 })
  cdp.on('Runtime.exceptionThrown', session, (p) => pageErrors.push(p?.exceptionDetails?.text || 'exception'))
  await waitFor(cdp, session, "document.body.innerText.includes('登记租户')", '租户列表加载')
  await dismissOverlays(cdp, session)
  await waitFor(cdp, session, "document.querySelectorAll('table thead th').length > 10", '表头渲染')

  const headers = await ev(cdp, session, "[...document.querySelectorAll('table thead th')].map(th=>th.innerText.trim())")
  for (const need of ['身份证号','身份证住址','紧急联系人','紧急联系电话','出生日期','性别','年龄','标签','小区','房号','租约到期日','押金明细','入住水表','出账日锚点','整单按周期出账','不参与计费项目','在租状态']) {
    assert('表头含 ' + need, headers.some(h => h.includes(need)), headers.join(' | ').slice(0, 200))
  }
  assert('表头不再叫房源', !headers.includes('房源'), headers.join('|').slice(0, 200))
  assert('表头不再叫到期时间', !headers.includes('到期时间'))

  const liLei = await ev(cdp, session, `(() => {
    const norm = (s) => (s || '').replace(/[↑↓↕]/g, '').trim()
    const ths = [...document.querySelectorAll('table thead th')].map((th) => norm(th.innerText))
    const tr = [...document.querySelectorAll('table tbody tr')].find((tr) => tr.textContent.includes('李雷'))
    if (!tr) return null
    const tds = [...tr.querySelectorAll('td')].map((td) => (td.textContent || '').trim())
    const m = {}
    ths.forEach((h, i) => { if (h) m[h] = tds[i] ?? '' })
    return m
  })()`)
  assert('找到了李雷所在行', !!liLei)
  for (const [k, v] of Object.entries({
    '姓名': '李雷', '在租状态': '在租', '电话': '13700000001', '身份证号': '110101199001011234',
    '身份证住址': '北京市东城区建国门街道示例路 1 号', '紧急联系人': '李国强', '紧急联系电话': '13900000011',
    '出生日期': '1990-01-01', '性别': '男', '年龄': '36', '小区': '阳光花园', '楼栋': 'A栋', '房号': 'A101',
    '入住日期': '2026-09-01', '租约到期日': '2027-08-31', '押金明细': '租房押金 1,200.00；钥匙押金 300.00',
    '水费模式': '按吨', '水费单价': '5.00', '缴费周期': '季付', '提前提醒天数': '3',
    '出账日锚点': '5', '整单按周期出账': '是', '不参与计费项目': '水费',
    '入住水表': '100', '入住电表': '3500', '入住燃气表': '210',
  })) {
    assert('李雷行 ' + k + ' = ' + v, (liLei[k] || '').replace(/\s+/g, '') === v.replace(/\s+/g, ''), JSON.stringify(liLei[k]))
  }
  const tagCell = (liLei['标签'] || '').replace(/\s+/g, '')
  assert('李雷行 标签', tagCell.includes('优质') && tagCell.includes('长租'), liLei['标签'])

  assert('桌面无页面横向溢出', await ev(cdp, session, 'document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1'))
  await cdp.screenshot(session, 'e2e-full-info-desktop.png')
  pass('桌面截图已保存')

  // —— 点击「导出」，校验下载的 xlsx 表头与模板逐字一致 ——
  await setDownloadPath(cdp, ART)
  const clicked = await clickExpression(cdp, session,
    "[...document.querySelectorAll('button')].find(b => (b.innerText||'').trim().startsWith('导出'))",
    '导出按钮')
  assert('导出按钮已点击', clicked !== false)
  const file = await waitForDownload(ART, '.xlsx', 30000)
  pass('下载文件', file)
  const texts = sheetTexts(file)
  const header = texts.slice(0, 34)
  assert('导出表头 = 导入模板表头（34列）', JSON.stringify(header) === JSON.stringify(EXPECTED_HEADER), JSON.stringify(header))
  const joinAll = texts.join('|')
  assert('导出包含身份证号', joinAll.includes('110101199001011234'))
  assert('导出包含地址/紧急联系人', joinAll.includes('北京市东城区建国门街道示例路 1 号') && joinAll.includes('李国强'))
  assert('导出包含押金明细', joinAll.includes('租房押金:1200.00；钥匙押金:300.00'))

  // —— 导入预览页：上传刚导出的文件，表头按名识别到新字段 ——
  await cdp.send('Page.navigate', { url: BASE + '/admin/import/tenants' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, "document.body.innerText.includes('下载导入模板')", '导入页加载')
  await dismissOverlays(cdp, session)
  await cdp.setFileInputFiles(session, 'input[type=file]', [file])
  await sleep(300)
  await clickExpression(cdp, session,
    "[...document.querySelectorAll('button')].find(b => (b.innerText||'').trim() === '导入预览')", '导入预览')
  await waitFor(cdp, session, "document.body.innerText.includes('总行数')", '预览结果', 30000)
  const previewText = await ev(cdp, session, 'document.body.innerText')
  assert('预览含全量列（身份证号/紧急联系人）', previewText.includes('身份证号') && previewText.includes('紧急联系人'))
  assert('预览识别到李雷', previewText.includes('李雷'))
  assert('预览无表头错误提示', !previewText.includes('表头缺少必需列'), previewText.slice(0, 200))
  await cdp.screenshot(session, 'e2e-full-info-import-preview.png')
  pass('导入预览截图已保存')

  // —— 手机 375×667：全量资料可展开、无横向溢出 ——
  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await cdp.send('Page.navigate', { url: BASE + '/admin/tenants' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, "document.body.innerText.includes('登记租户')", '手机租户页')
  await dismissOverlays(cdp, session)
  assert('手机无页面横向溢出', await ev(cdp, session, 'document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1'))
  const hasDetails = await ev(cdp, session, "document.querySelectorAll('details').length > 0 && [...document.querySelectorAll('details summary')].some(s => s.innerText.includes('全部资料'))")
  assert('手机卡片有「全部资料」', hasDetails)
  await clickExpression(cdp, session, "[...document.querySelectorAll('details')].find(d => (d.closest('div[class*=\"rounded-xl\"]') || {}).textContent?.includes('李雷'))?.querySelector('summary')", '李雷的全部资料')
  await sleep(200)
  const mobileText = await ev(cdp, session, 'document.body.innerText')
  assert('手机展开含身份证地址紧急联系人', mobileText.includes('北京市东城区建国门街道示例路 1 号') && mobileText.includes('李国强') && mobileText.includes('110101199001011234'))
  await cdp.screenshot(session, 'e2e-full-info-mobile.png')
  pass('手机截图已保存')

  assert('无页面脚本异常', pageErrors.length === 0, pageErrors.join(' | '))
  process.stdout.write('TENANT_FULL_INFO_E2E_PASS\n')
} catch (e) {
  try { if (session) await cdp.screenshot(session, 'e2e-full-info-failure.png') } catch {}
  process.stdout.write('TENANT_FULL_INFO_E2E_FAIL ' + (e.stack || e) + '\n')
  process.exitCode = 1
} finally {
  await stopBrowser(browser, cdp)
  process.stdout.write('ART=' + ART + '\n')
}
