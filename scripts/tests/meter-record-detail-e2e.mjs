// meter-record-detail-e2e.mjs — 抄表记录详情与表盘照片可见性（2026-12-26）
import { mkdir, writeFile } from 'node:fs/promises'
import path from 'node:path'
import {
  OUTPUT_DIR,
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
const errors = []
let browser
let cdp
let session

async function screenshot(name) {
  await mkdir(OUTPUT_DIR, { recursive: true })
  const { data } = await cdp.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }, session)
  await writeFile(path.join(OUTPUT_DIR, name), Buffer.from(data, 'base64'))
}

async function visibleDetailButton(roomNo, period) {
  return `[...document.querySelectorAll('button')].find((b) => {
    if ((b.innerText || '').trim() !== '详情' || b.offsetParent === null) return false;
    const row = b.closest('tr, .rounded-xl');
    const text = row ? (row.innerText || '') : '';
    return text.includes(${JSON.stringify(roomNo)}) && text.includes(${JSON.stringify(period)});
  })`
}

try {
  ;({ browser, cdp } = await startBrowser())
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/meters', width: 1280, height: 900, version })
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

  await waitFor(cdp, session, `document.body.innerText.includes('抄表记录') && document.body.innerText.includes('2026-11')`, '抄表记录页')
  await sleep(500)
  await dismissOverlays(cdp, session)

  // 找到带表盘照片的 2026-11 A101 记录，点「详情」
  const detailButton = `(() => { const rows = [...document.querySelectorAll('tbody tr')]; const row = rows.find((tr) => (tr.innerText || '').includes('2026-11') && (tr.innerText || '').includes('A101') && (tr.innerText || '').includes('📷')); return row && [...row.querySelectorAll('button')].find((b) => (b.innerText || '').trim() === '详情'); })()`
  check('桌面列表出现详情入口', await ev(cdp, session, `!!${detailButton}`))
  await clickExpression(cdp, session, detailButton, '详情')
  await waitFor(cdp, session, `document.querySelector('.modal-shell')?.innerText.includes('抄表详情')`, '详情弹窗')
  await waitFor(cdp, session, `document.querySelector('.modal-shell')?.innerText.includes('本期用量')`, '详情读数区')
  await waitFor(cdp, session, `(() => { const img = document.querySelector('.modal-shell img[alt="水表照片"]'); return !!img && img.naturalWidth > 0 && img.offsetParent !== null; })()`, '详情表盘照片加载')
  const detailText = await ev(cdp, session, `document.querySelector('.modal-shell').innerText`)
  check('详情展示基本信息与读数', detailText.includes('A101') && detailText.includes('2026-11') && detailText.includes('上期') && detailText.includes('本次') && detailText.includes('本期用量') && detailText.includes('本期账单'))
  const detailPhoto = await ev(cdp, session, `(() => { const img = document.querySelector('.modal-shell img[alt="水表照片"]'); const r = img.getBoundingClientRect(); return { w: img.naturalWidth, h: img.naturalHeight, boxW: Math.round(r.width), boxH: Math.round(r.height), text: img.closest('.modal-shell').innerText }; })()`)
  check('详情显示已上传表盘照片且缩略图足够大', detailPhoto.w > 0 && detailPhoto.boxW >= 64 && detailPhoto.boxH >= 64, JSON.stringify(detailPhoto))
  await screenshot('01-detail-desktop.png')

  // 详情里点缩略图看大图
  await clickExpression(cdp, session, `document.querySelector('.modal-shell button[title] img[alt="水表照片"]')?.closest('button')`, '表盘照片缩略图')
  await waitFor(cdp, session, `(() => { const img = [...document.querySelectorAll('img')].find((i) => (i.className || '').includes('max-h-[80vh]')); return !!img && img.naturalWidth > 0; })()`, '全屏看大图')
  check('点详情照片可打开大图查看', true)
  await clickExpression(cdp, session, `[...document.querySelectorAll('button')].find((b) => (b.innerText || '').trim() === '关闭' && b.offsetParent !== null && (b.closest('[class*="z-[60]"]') || false))`, '关闭大图')
  await sleep(200)

  // 详情里点修改：修改弹窗也要能看到表盘照片
  await clickText(cdp, session, '修改', '.modal-shell button')
  await waitFor(cdp, session, `document.querySelector('.modal-shell')?.innerText.includes('修改读数')`, '修改弹窗')
  await waitFor(cdp, session, `(() => { const img = document.querySelector('.modal-shell img[alt="水表照片"]'); return !!img && img.naturalWidth > 0 && img.offsetParent !== null; })()`, '修改弹窗照片加载')
  const editPhoto = await ev(cdp, session, `(() => { const img = document.querySelector('.modal-shell img[alt="水表照片"]'); const r = img.getBoundingClientRect(); return { w: img.naturalWidth, h: img.naturalHeight, boxW: Math.round(r.width), boxH: Math.round(r.height) }; })()`)
  check('修改弹窗显示已上传表盘照片且缩略图更清晰', editPhoto.w > 0 && editPhoto.boxW >= 64 && editPhoto.boxH >= 64, JSON.stringify(editPhoto))
  await screenshot('02-edit-desktop.png')
  await clickText(cdp, session, '取消', '.modal-shell button')
  await waitFor(cdp, session, `!document.querySelector('.modal-shell')`, '关闭修改弹窗')

  // 手机端 375px：卡片列表 → 详情，无横向溢出，照片可见
  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await cdp.send('Page.navigate', { url: (process.env.RENTAL_BASE_URL || 'http://127.0.0.1:8910') + '/admin/meters' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, `document.body.innerText.includes('抄表记录') && document.body.innerText.includes('2026-11')`, '手机抄表记录页')
  await sleep(500)
  await dismissOverlays(cdp, session)
  const mobileDetail = await visibleDetailButton('A101', '2026-11')
  check('手机列表出现详情入口', await ev(cdp, session, `!!(${mobileDetail})`))
  await clickExpression(cdp, session, mobileDetail, '手机详情')
  await waitFor(cdp, session, `document.querySelector('.modal-shell')?.innerText.includes('抄表详情')`, '手机详情弹窗')
  await waitFor(cdp, session, `(() => { const img = document.querySelector('.modal-shell img[alt="水表照片"]'); return !!img && img.naturalWidth > 0 && img.offsetParent !== null; })()`, '手机详情照片加载')
  const mobileOverflow = await ev(cdp, session, `(() => { const m = document.querySelector('.modal-shell .modal-panel'); const img = document.querySelector('.modal-shell img[alt="水表照片"]'); const r = img.getBoundingClientRect(); return { scrollW: m.scrollWidth, clientW: m.clientWidth, docW: document.documentElement.scrollWidth, boxW: Math.round(r.width), boxH: Math.round(r.height), inView: r.top < window.innerHeight && r.bottom > 0, top: Math.round(r.top), vh: window.innerHeight }; })()`)
  check('手机详情无横向溢出且照片首屏可见', mobileOverflow.scrollW <= mobileOverflow.clientW + 1 && mobileOverflow.docW <= 376 && mobileOverflow.boxW >= 56 && mobileOverflow.boxH >= 56 && mobileOverflow.inView, JSON.stringify(mobileOverflow))
  await screenshot('03-detail-mobile.png')

  check('测试过程无 JS/console/native dialog 错误', errors.length === 0, errors.join(' | '))
  process.stdout.write('METER_RECORD_DETAIL_E2E_PASS\n')
} catch (error) {
  process.stdout.write('METER_RECORD_DETAIL_E2E_FAIL ' + (error.stack || error) + '\n')
  process.exitCode = 1
  try { if (session) await screenshot('meter-record-detail-failure.png') } catch {}
} finally {
  await stopBrowser(browser, cdp)
  process.stdout.write('E2E_ARTIFACTS=' + OUTPUT_DIR + '\n')
}
