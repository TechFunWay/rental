// image-compress-e2e.mjs — 通用图片上传压缩与系统配置（2026-12-26）
import { mkdir, stat, writeFile } from 'node:fs/promises'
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

const APP = path.resolve(import.meta.dirname, '../..')
const FIXTURE_DIR = path.join(APP, 'tmp/e2e-image-compress-20261226')
const BIG_PNG = path.join(FIXTURE_DIR, 'big-photo.png')
const SMALL_PDF = path.join(FIXTURE_DIR, 'test-contract.pdf')
const BIG_PNG_META = { width: 2200, height: 1650 }
const BASE_CONFIG = { enabled: true, level: 'standard' }

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const adminConfigs = await api('GET', '/api/admin/rental/business-configs', undefined, token)
const imageConfig = adminConfigs.find((item) => item.key === 'image_upload')
check('系统 seeded image_upload 配置存在', !!imageConfig)
check('image_upload 默认开启标准档', imageConfig?.value?.enabled === true && imageConfig?.value?.level === 'standard')
const fields = imageConfig?.options?.fields || []
check('image_upload 含开关与三档压缩程度', fields.length === 2 && fields[0].type === 'switch' && fields[1].type === 'radio' && fields[1].options?.length === 3)
check('image_upload 关闭后不应被错误地标成只读', fields.every((field) => !field.readonly))
const originalValue = JSON.parse(JSON.stringify(imageConfig?.value || BASE_CONFIG))
const bigPngSize = (await stat(BIG_PNG)).size
check('测试大图大于 10MB 且小于 20MB', bigPngSize > 10 * 1024 * 1024 && bigPngSize < 20 * 1024 * 1024, `${bigPngSize}`)
await writeFile(SMALL_PDF, '%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 200 200]>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n')
const pdfSize = (await stat(SMALL_PDF)).size

let browser
let cdp
let session
let roomId = 0
let tenantId = 0
let tenantName = ''
const errors = []

async function screenshot(name) {
  await mkdir(OUTPUT_DIR, { recursive: true })
  const { data } = await cdp.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }, session)
  const file = path.join(OUTPUT_DIR, name)
  await writeFile(file, Buffer.from(data, 'base64'))
  return file
}

async function selectInField(labelText, value) {
  const expression = `(() => {
    const card = [...document.querySelectorAll('.modal-shell .rounded-lg')].find((el) => (el.innerText || '').includes(${JSON.stringify(labelText)}));
    return card?.querySelector('select');
  })()`
  await ev(cdp, session, `(() => {
    const el = ${expression};
    if (!el) throw new Error('missing select: ${labelText}');
    el.value = ${JSON.stringify(value)};
    el.dispatchEvent(new Event('change', { bubbles: true }));
  })()`)
  await sleep(180)
}

async function openImageConfigEditor() {
  const expression = `(() => {
    const row = [...document.querySelectorAll('tbody tr, article')].find((el) => el.offsetParent !== null && (el.innerText || '').includes('image_upload'));
    return row && [...row.querySelectorAll('button')].find((el) => (el.innerText || '').trim() === '编辑');
  })()`
  await clickExpression(cdp, session, expression, '编辑 image_upload')
  await waitFor(cdp, session, `!!document.querySelector('.modal-shell') && document.querySelector('.modal-shell').innerText.includes('image_upload')`, 'image_upload 编辑弹窗')
}

async function saveConfig() {
  await clickText(cdp, session, '保存')
  await waitFor(cdp, session, `!document.querySelector('.modal-shell')`, '图片配置弹窗关闭')
  await sleep(250)
}

async function setConfigViaUI({ enabled, level }) {
  await cdp.send('Page.navigate', { url: BASE + '/admin/business-configs' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, `document.body.innerText.includes('业务配置') && [...document.querySelectorAll('tbody tr, article')].some((el) => (el.innerText || '').includes('image_upload'))`, '业务配置页加载')
  await dismissOverlays(cdp, session)
  await openImageConfigEditor()
  const switchExpr = `(() => {
    const card = [...document.querySelectorAll('.modal-shell .rounded-lg')].find((el) => (el.innerText || '').includes('自动压缩图片'));
    return card?.querySelector('[role="switch"]');
  })()`
  const checked = await ev(cdp, session, `(${switchExpr})?.getAttribute('aria-checked') === 'true'`)
  if (checked !== enabled) {
    await clickExpression(cdp, session, switchExpr, '切换图片压缩开关')
    await sleep(120)
  }
  if (level) await selectInField('压缩程度', level)
  await saveConfig()
  const after = (await api('GET', '/api/admin/rental/business-configs', undefined, token)).find((item) => item.key === 'image_upload')
  check(`保存配置 enabled=${enabled}${level ? ' level=' + level : ''}`, after?.value?.enabled === enabled && (!level || after?.value?.level === level), JSON.stringify(after?.value))
}

function imageDimensions(buf) {
  if (buf.length > 24 && buf[0] === 0x89 && buf[1] === 0x50 && buf[2] === 0x4e && buf[3] === 0x47) {
    return { mime: 'image/png', width: buf.readUInt32BE(16), height: buf.readUInt32BE(20) }
  }
  if (buf[0] === 0xff && buf[1] === 0xd8) {
    let off = 2
    while (off + 9 < buf.length) {
      if (buf[off] !== 0xff) { off += 1; continue }
      const marker = buf[off + 1]
      if ([0xc0, 0xc1, 0xc2, 0xc3].includes(marker)) {
        return { mime: 'image/jpeg', height: buf.readUInt16BE(off + 5), width: buf.readUInt16BE(off + 7) }
      }
      const len = buf.readUInt16BE(off + 2)
      if (len < 2) break
      off += 2 + len
    }
  }
  return { mime: 'unknown' }
}

async function waitContractCount(want) {
  for (let i = 0; i < 80; i++) {
    const list = await api('GET', `/api/rental/tenants/${tenantId}/contracts?ledger_id=${ledgerId}`, undefined, token)
    if (list.length >= want) return list
    await sleep(250)
  }
  throw new Error(`等待合同上传超时（期望 ${want}）`)
}

async function fetchContractFile(contractId) {
  const res = await fetch(`${BASE}/api/rental/contracts/${contractId}/file?ledger_id=${ledgerId}`, {
    headers: { Authorization: 'Bearer ' + token },
  })
  if (!res.ok) throw new Error(`下载合同文件失败 HTTP ${res.status}`)
  return Buffer.from(await res.arrayBuffer())
}

async function openContractModalAndUpload(filePath) {
  await cdp.send('Page.navigate', { url: BASE + '/admin/tenants' }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, `document.body.innerText.includes('登记租户')`, '租户页加载')
  await dismissOverlays(cdp, session)
  const search = 'input[placeholder*="搜索姓名"]'
  await ev(cdp, session, `(() => { const el = document.querySelector(${JSON.stringify(search)}); if (!el) throw new Error('missing tenant search'); const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set; setter.call(el, ''); el.dispatchEvent(new Event('input', { bubbles: true })); })()`)
  await cdp.typeSelector(session, search, tenantName)
  await cdp.pressKey(session, 'Enter')
  await waitFor(cdp, session, `[...document.querySelectorAll('tbody tr, article')].some((el) => (el.innerText || '').includes(${JSON.stringify(tenantName)}))`, '搜到夹具租户')
  await clickExpression(cdp, session, `(() => {
    const row = [...document.querySelectorAll('tbody tr, article')].find((el) => (el.innerText || '').includes(${JSON.stringify(tenantName)}));
    return row && [...row.querySelectorAll('button')].find((el) => (el.innerText || '').trim().startsWith('合同'));
  })()`, '打开合同弹窗')
  await waitFor(cdp, session, `!!document.querySelector('.modal-shell') && document.querySelector('.modal-shell').innerText.includes('租赁合同') && document.querySelector('.modal-shell input[type="file"]')`, '合同弹窗')
  await cdp.setFileInputFiles(session, '.modal-shell input[type="file"]', [filePath])
}

try {
  ;({ browser, cdp } = await startBrowser())
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/business-configs', width: 1280, height: 900, version })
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
  await waitFor(cdp, session, `document.body.innerText.includes('业务配置') && [...document.querySelectorAll('tbody tr, article')].some((el) => (el.innerText || '').includes('image_upload'))`, '业务配置页加载')
  await dismissOverlays(cdp, session)
  check('列表展示图片上传配置名', await ev(cdp, session, `document.body.innerText.includes('图片上传：自动压缩与清晰度')`))
  await openImageConfigEditor()
  check('弹窗含压缩开关与三档压缩程度', await ev(cdp, session, `(() => { const text = document.querySelector('.modal-shell').innerText; return text.includes('自动压缩图片') && text.includes('清晰优先') && text.includes('标准') && text.includes('省空间') && document.querySelector('.modal-shell select')?.value === 'standard'; })()`))
  await screenshot('01-config-desktop-standard.png')

  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 375, height: 667, deviceScaleFactor: 1, mobile: true }, session)
  await sleep(300)
  check('375px 弹窗无横向溢出', await ev(cdp, session, `document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1`))
  await screenshot('02-config-mobile.png')
  await cdp.send('Emulation.setDeviceMetricsOverride', { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false }, session)
  await clickText(cdp, session, '取消')
  await waitFor(cdp, session, `!document.querySelector('.modal-shell')`, '取消关闭弹窗')

  // 创建夹具租户，用合同上传走真实前后端验证三档压缩、关闭压缩与 PDF 直传。
  const stamp = Date.now().toString().slice(-7)
  tenantName = `压缩E2E-${stamp}`
  const room = await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, { community: 'E2E验收', room_no: `IMG-${stamp}`, default_rent: 300 }, token)
  roomId = room.id
  const tenant = await api('POST', `/api/rental/tenants?ledger_id=${ledgerId}`, { room_id: room.id, name: tenantName, deposit: 0 }, token)
  tenantId = tenant.id

  const profiles = [
    { enabled: true, level: 'standard', maxSide: 1600 },
    { enabled: true, level: 'compact', maxSide: 1280 },
    { enabled: true, level: 'high', maxSide: 1920 },
  ]
  let expectedCount = 0
  for (const profile of profiles) {
    await setConfigViaUI(profile)
    await openContractModalAndUpload(BIG_PNG)
    expectedCount += 1
    const list = await waitContractCount(expectedCount)
    const contract = list[list.length - 1]
    const bytes = await fetchContractFile(contract.id)
    const dims = imageDimensions(bytes)
    const ratio = Math.max(BIG_PNG_META.width, BIG_PNG_META.height)
    const expectedWidth = Math.round(BIG_PNG_META.width * profile.maxSide / ratio)
    const expectedHeight = Math.round(BIG_PNG_META.height * profile.maxSide / ratio)
    check(`${profile.level} 档输出 JPEG 且尺寸缩到 ${profile.maxSide}`, contract.mime_type === 'image/jpeg' && contract.file_name.endsWith('.jpg') && dims.mime === 'image/jpeg' && dims.width === expectedWidth && dims.height === expectedHeight, `${contract.file_name} ${dims.width}x${dims.height}`)
    check(`${profile.level} 档体积显著变小且保留几百 KB 以上清晰度`, contract.file_size < bigPngSize / 4 && contract.file_size > 150 * 1024, `${contract.file_size} vs ${bigPngSize}`)
  }

  // 开启了压缩时 PDF 仍原样上传
  await openContractModalAndUpload(SMALL_PDF)
  expectedCount += 1
  const afterPdf = await waitContractCount(expectedCount)
  const pdfContract = afterPdf[afterPdf.length - 1]
  check('PDF 不压缩且保持原文件名/大小/类型', pdfContract.mime_type === 'application/pdf' && pdfContract.file_name === 'test-contract.pdf' && pdfContract.file_size === pdfSize, JSON.stringify({ name: pdfContract.file_name, size: pdfContract.file_size, mime: pdfContract.mime_type }))

  // 关闭压缩后按原图上传
  await setConfigViaUI({ enabled: false })
  await openContractModalAndUpload(BIG_PNG)
  expectedCount += 1
  const afterDisabled = await waitContractCount(expectedCount)
  const originalContract = afterDisabled[afterDisabled.length - 1]
  check('关闭压缩时按原图上传（PNG/尺寸/大小不变）', originalContract.mime_type === 'image/png' && originalContract.file_name === 'big-photo.png' && originalContract.file_size === bigPngSize, JSON.stringify({ name: originalContract.file_name, size: originalContract.file_size, mime: originalContract.mime_type }))
  const rawBytes = await fetchContractFile(originalContract.id)
  const rawDims = imageDimensions(rawBytes)
  check('关闭压缩时保留原图分辨率', rawDims.width === BIG_PNG_META.width && rawDims.height === BIG_PNG_META.height, `${rawDims.width}x${rawDims.height}`)

  // 公开房源登记：>10MB 的原图压缩后才过 10MB 预校验，选择后直接有预览且分辨率 1600
  const link = await api('POST', `/api/rental/room-apply-link?ledger_id=${ledgerId}`, undefined, token)
  check('生成公开房源登记链接', !!link?.token)
  await cdp.send('Page.navigate', { url: `${BASE}/room-apply/${link.token}` }, session)
  await cdp.waitReady(session)
  await waitFor(cdp, session, `document.querySelector('input[type="file"]') && document.body.innerText.includes('房屋照片')`, '公开房源登记页')
  await dismissOverlays(cdp, session)
  await cdp.setFileInputFiles(session, 'input[type="file"]', [BIG_PNG])
  await waitFor(cdp, session, `document.querySelector('img[alt="房屋照片"]')`, '公开登记页大图压缩后出现预览', 30000)
  const publicPhoto = await ev(cdp, session, `(() => { const img = document.querySelector('img[alt="房屋照片"]'); return { w: img.naturalWidth, h: img.naturalHeight, text: document.body.innerText }; })()`)
  check('公开登记页 >10MB 大图压缩到 1600x1200 后正常预览', publicPhoto.w === 1600 && publicPhoto.h === 1200 && !publicPhoto.text.includes('单张照片需在 10MB 以内'), JSON.stringify({ w: publicPhoto.w, h: publicPhoto.h }))
  await screenshot('03-room-apply-compressed-desktop.png')

  check('上传测试过程无 JS/console/native dialog 错误', errors.length === 0, errors.join(' | '))
  process.stdout.write('IMAGE_COMPRESS_E2E_PASS ' + JSON.stringify({ bigPngSize, pdfSize }) + '\n')
} catch (error) {
  process.stdout.write('IMAGE_COMPRESS_E2E_FAIL ' + (error.stack || error) + '\n')
  process.exitCode = 1
  try { if (session) await screenshot('image-compress-e2e-failure.png') } catch {}
} finally {
  try {
    await api('PUT', `/api/admin/rental/business-configs/${imageConfig.id}`, { value: originalValue }, token)
  } catch {}
  if (tenantId) { try { await api('DELETE', `/api/rental/tenants/${tenantId}?ledger_id=${ledgerId}`, undefined, token) } catch {} }
  if (roomId) { try { await api('DELETE', `/api/rental/rooms/${roomId}?ledger_id=${ledgerId}`, undefined, token) } catch {} }
  await stopBrowser(browser, cdp)
  process.stdout.write('E2E_ARTIFACTS=' + OUTPUT_DIR + '\n')
}
