import { mkdir, readdir, stat } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { launchSafeBrowser, CDP } from './cdp-safe.mjs'

const APP = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
export const BASE = (process.env.RENTAL_BASE_URL || 'http://127.0.0.1:18910').replace(/\/$/, '')
export const USER = process.env.RENTAL_E2E_USER || 'e2e'
export const PASS = process.env.RENTAL_E2E_PASS || 'E2E12345'
export const OUTPUT_DIR = path.resolve(process.env.RENTAL_E2E_OUTPUT_DIR || path.join(APP, 'tmp', 'e2e-artifacts'))
export const DATA_DIR = process.env.RENTAL_E2E_DATA_DIR ? path.resolve(process.env.RENTAL_E2E_DATA_DIR) : ''

export const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
export function check(name, ok, detail = '') {
  process.stdout.write(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ' :: ' + detail : ''}\n`)
  if (!ok) throw new Error(name + (detail ? ' :: ' + detail : ''))
}

export async function api(method, url, body, token) {
  const headers = {}
  if (token) headers.Authorization = 'Bearer ' + token
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const response = await fetch(BASE + url, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) })
  const text = await response.text()
  let json
  try { json = JSON.parse(text) } catch { throw new Error(`${method} ${url} returned non-JSON: ${text}`) }
  if (!response.ok || json.code !== 0) throw new Error(`${method} ${url} failed: ${response.status} ${text}`)
  return json.data
}

export async function login() {
  const data = await api('POST', '/api/auth/login', { username: USER, password: PASS })
  if (!data?.token) throw new Error('Login response did not include a token')
  return data.token
}

export async function getLedgerId(token) {
  const ledgers = await api('GET', '/api/rental/ledgers/mine', undefined, token)
  const ledgerId = Number(ledgers?.[0]?.id || 0)
  if (!ledgerId) throw new Error('No rental ledger found')
  return ledgerId
}

export async function getAppVersion() {
  try {
    const version = await api('GET', '/api/version')
    return String(version?.version || '')
  } catch {
    return ''
  }
}

export async function startBrowser(port) {
  const browser = await launchSafeBrowser(Number(port || process.env.RENTAL_E2E_CDP_PORT || 20030))
  const cdp = await CDP.connect(browser.version)
  return { browser, cdp }
}

export async function stopBrowser(browser, cdp) {
  try { cdp?.close() } catch {}
  try { browser?.child?.kill('SIGTERM') } catch {}
  await sleep(150)
}

export async function openAuthenticatedPage(cdp, { token, ledgerId, route, width = 1440, height = 900, version = '' }) {
  const source = `(() => {
    localStorage.setItem('rental.token', ${JSON.stringify(token)})
    localStorage.setItem('rental.current_ledger', ${JSON.stringify(String(ledgerId))})
    localStorage.setItem('rental.security_prompt_dismissed_at', String(Date.now()))
    localStorage.setItem('rental.donate_permanent_suppressed', '1')
    ${version ? `localStorage.setItem('rental.donate_supported_version', ${JSON.stringify(version)})` : ''}
    ${version ? `localStorage.setItem('rental.donate_auto_prompt_version', ${JSON.stringify(version)})` : ''}
    ${version ? `localStorage.setItem('rental.donate_banner_dismissed_version', ${JSON.stringify(version)})` : ''}
    Object.defineProperty(window, 'showSaveFilePicker', { value: undefined, configurable: true })
  })()`
  const session = await cdp.open('about:blank', width, height)
  await cdp.send('Page.addScriptToEvaluateOnNewDocument', { source }, session)
  await cdp.send('Page.navigate', { url: BASE + route }, session)
  await cdp.waitReady(session)
  return session
}

export async function ev(cdp, session, expression) {
  return cdp.evaluate(session, expression)
}

export async function waitFor(cdp, session, expression, label, timeout = 20000) {
  const deadline = Date.now() + timeout
  while (Date.now() < deadline) {
    try { if (await ev(cdp, session, expression)) return } catch {}
    await sleep(150)
  }
  throw new Error('等待超时:' + label)
}

export async function clickExpression(cdp, session, expression, label) {
  const point = await ev(cdp, session, `(() => { const el = (${expression}); if (!el) return null; el.scrollIntoView({ behavior: 'instant', block: 'center' }); const r = el.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2, w: r.width, h: r.height }; })()` )
  if (!point || point.w <= 0 || point.h <= 0) throw new Error('找不到可见元素:' + label)
  const hit = await ev(cdp, session, `(() => { const el = (${expression}); const h = document.elementFromPoint(${point.x}, ${point.y}); return !!(h && el && (h === el || el.contains(h) || h.contains(el))); })()` )
  if (hit) await cdp.click(session, point.x, point.y)
  else await ev(cdp, session, `(${expression}).click()` )
  await sleep(300)
}

export async function clickText(cdp, session, text, selector = 'button,a') {
  const expression = `[...document.querySelectorAll(${JSON.stringify(selector)})].find((el) => (el.innerText || '').trim() === ${JSON.stringify(text)} && el.offsetParent !== null)`
  await clickExpression(cdp, session, expression, text)
}

export async function fillSelector(cdp, session, selector, text) {
  await ev(cdp, session, `(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) throw new Error('missing input'); el.focus(); const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype; const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set; if (setter) setter.call(el, ''); else el.value = ''; el.dispatchEvent(new Event('input', { bubbles: true })); })()` )
  await cdp.send('Input.insertText', { text }, session)
  await sleep(150)
}

export async function dismissOverlays(cdp, session) {
  for (let i = 0; i < 4; i++) {
    const label = await ev(cdp, session, `[...document.querySelectorAll('button')].map((b) => (b.innerText || '').trim()).find((t) => ['稍后再说', '暂不支持', '以后再说'].includes(t))`)
    if (!label) return
    await clickText(cdp, session, label)
  }
}

export async function setDownloadPath(cdp, directory) {
  await mkdir(directory, { recursive: true })
  await cdp.send('Browser.setDownloadBehavior', { behavior: 'allow', downloadPath: directory, eventsEnabled: true })
}

export async function waitForDownload(directory, extension, timeout = 60000) {
  const deadline = Date.now() + timeout
  while (Date.now() < deadline) {
    const names = await readdir(directory)
    for (const name of names) {
      if (!name.endsWith(extension) || name.endsWith('.crdownload')) continue
      const file = path.join(directory, name)
      const info = await stat(file)
      if (info.size > 0) return file
    }
    await sleep(200)
  }
  throw new Error(`下载超时:${extension}`)
}

export function currentPeriod() {
  const now = new Date()
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}`
}

export async function createBillFixture(token, ledgerId, prefix, suffix = '', period = currentPeriod()) {
  const run = `${Date.now().toString().slice(-8)}${suffix}`
  const room = await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, {
    community: 'E2E验收', room_no: `${prefix}-${run}`, default_rent: 300, default_sanitation_fee: 10,
  }, token)
  const tenant = await api('POST', `/api/rental/tenants?ledger_id=${ledgerId}`, {
    room_id: room.id, name: `E2E租户-${run}`, deposit: 0,
  }, token)
  const bill = await api('POST', `/api/rental/bills?ledger_id=${ledgerId}`, { room_id: room.id, period }, token)
  return { room, tenant, bill }
}

export async function cleanupFixture(token, ledgerId, { billIds = [], tenantIds = [], roomIds = [] } = {}) {
  for (const id of billIds) { try { await api('DELETE', `/api/rental/bills/${id}?ledger_id=${ledgerId}`, undefined, token) } catch {} }
  for (const id of tenantIds) { try { await api('DELETE', `/api/rental/tenants/${id}?ledger_id=${ledgerId}`, undefined, token) } catch {} }
  for (const id of roomIds) { try { await api('DELETE', `/api/rental/rooms/${id}?ledger_id=${ledgerId}`, undefined, token) } catch {} }
}
