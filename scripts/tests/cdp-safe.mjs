import { spawn } from 'node:child_process'
import { existsSync } from 'node:fs'
import { mkdir, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const APP = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const ROOT = APP
const LOCAL_LAUNCHER = path.join(APP, 'scripts', 'tests', 'launch-chromium-safe.sh')
const PARENT_LAUNCHER = path.join(APP, '..', '.agents', 'scripts', 'launch-chromium-safe.sh')
const LAUNCHER = process.env.RENTAL_CHROMIUM_LAUNCHER
  || (existsSync(PARENT_LAUNCHER) ? PARENT_LAUNCHER : LOCAL_LAUNCHER)

function defaultBrowser() {
  if (process.platform === 'darwin') {
    return '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
  }
  if (process.platform === 'win32') {
    const programFilesX86 = process.env['ProgramFiles(x86)'] || 'C:/Program Files (x86)'
    return path.join(programFilesX86, 'Microsoft', 'Edge', 'Application', 'msedge.exe')
  }
  return 'google-chrome'
}

const CHROME = (process.env.BROWSER_BIN || process.env.CHROME_BIN || process.env.CHROMIUM_BIN || defaultBrowser())
  .replaceAll('\\', '/')

function launcherPath() {
  if (process.platform !== 'win32' || !path.isAbsolute(LAUNCHER)) return LAUNCHER
  return path.relative(ROOT, LAUNCHER).split(path.sep).join('/')
}

export async function launchSafeBrowser(port = 19910, extraArgs = []) {
  const profile = path.join(APP, 'tmp', `e2e-profile-${Date.now()}`)
  await mkdir(profile, { recursive: true })
  const profileArg = profile.split(path.sep).join('/')
  const child = spawn('sh', [launcherPath(), CHROME, '--headless=new', `--remote-debugging-port=${port}`, `--user-data-dir=${profileArg}`, '--disable-popup-blocking', ...extraArgs, 'about:blank'], {
    cwd: ROOT,
    env: { ...process.env, HOME: process.env.DSH_REAL_HOME || process.env.HOME || process.env.USERPROFILE },
    stdio: 'ignore',
  })
  const deadline = Date.now() + 20000
  while (Date.now() < deadline) {
    try {
      const res = await fetch(`http://127.0.0.1:${port}/json/version`)
      if (res.ok) return { child, port, profile, version: await res.json() }
    } catch {}
    await new Promise((resolve) => setTimeout(resolve, 200))
  }
  child.kill('SIGTERM')
  throw new Error('安全浏览器启动超时')
}

export class CDP {
  constructor(ws) {
    this.ws = ws
    this.nextId = 1
    this.pending = new Map()
    this.listeners = new Map()
    ws.addEventListener('message', (event) => {
      const msg = JSON.parse(event.data)
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject, method } = this.pending.get(msg.id)
        this.pending.delete(msg.id)
        if (msg.error) reject(new Error(`${method || 'CDP'}: ${msg.error.message} (${msg.error.code})`))
        else resolve(msg.result)
      } else if (msg.method) {
        const key = msg.sessionId ? `${msg.sessionId}:${msg.method}` : msg.method
        for (const fn of this.listeners.get(key) || []) fn(msg.params || {})
      }
    })
  }

  static async connect(version) {
    const ws = new WebSocket(version.webSocketDebuggerUrl)
    await new Promise((resolve, reject) => {
      ws.addEventListener('open', resolve, { once: true })
      ws.addEventListener('error', reject, { once: true })
    })
    return new CDP(ws)
  }

  send(method, params = {}, sessionId) {
    const id = this.nextId++
    const payload = { id, method, params }
    if (sessionId) payload.sessionId = sessionId
    this.ws.send(JSON.stringify(payload))
    return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject, method }))
  }

  on(method, sessionId, fn) {
    const key = sessionId ? `${sessionId}:${method}` : method
    const list = this.listeners.get(key) || []
    list.push(fn)
    this.listeners.set(key, list)
    return () => this.listeners.set(key, list.filter((item) => item !== fn))
  }

  async open(url, width = 1440, height = 900) {
    const { targetId } = await this.send('Target.createTarget', { url: 'about:blank' })
    const { sessionId } = await this.send('Target.attachToTarget', { targetId, flatten: true })
    await this.send('Page.enable', {}, sessionId)
    await this.send('Runtime.enable', {}, sessionId)
    await this.send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: false }, sessionId)
    await this.send('Page.navigate', { url }, sessionId)
    await this.waitReady(sessionId)
    return sessionId
  }

  async waitReady(sessionId, timeout = 15000) {
    const deadline = Date.now() + timeout
    while (Date.now() < deadline) {
      const result = await this.send('Runtime.evaluate', { expression: 'document.readyState', returnByValue: true }, sessionId)
      if (result.result?.value === 'complete') return
      await new Promise((resolve) => setTimeout(resolve, 100))
    }
    throw new Error('页面加载超时')
  }

  async evaluate(sessionId, expression) {
    const result = await this.send('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true }, sessionId)
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.text || '页面脚本异常')
    return result.result?.value
  }

  async click(sessionId, x, y) {
    await this.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 }, sessionId)
    await this.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 }, sessionId)
  }

  async clickSelector(sessionId, selector) {
    const point = await this.evaluate(sessionId, `(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return null; el.scrollIntoView({behavior:'instant', block:'center'}); const r = el.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2, w: r.width, h: r.height }; })()`)
    if (!point || point.w <= 0 || point.h <= 0) throw new Error(`找不到可见元素：${selector}`)
    await this.click(sessionId, point.x, point.y)
  }

  async clickText(sessionId, text, selector = 'button,a') {
    const point = await this.evaluate(sessionId, `(() => { const nodes = [...document.querySelectorAll(${JSON.stringify(selector)})]; const el = nodes.find((n) => (n.innerText || '').trim() === ${JSON.stringify(text)}); if (!el) return null; el.scrollIntoView({behavior:'instant', block:'center'}); const r = el.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2, w: r.width, h: r.height }; })()`)
    if (!point || point.w <= 0 || point.h <= 0) throw new Error(`找不到可见文本：${text}`)
    await this.click(sessionId, point.x, point.y)
  }

  async typeSelector(sessionId, selector, text) {
    await this.evaluate(sessionId, `(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) throw new Error('missing input'); el.focus(); const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set || Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set; if (setter) setter.call(el, ''); else el.value=''; el.dispatchEvent(new Event('input', { bubbles: true })); })()`)
    await this.send('Input.insertText', { text }, sessionId)
  }

  async setFileInputFiles(sessionId, selector, files) {
    await this.send('DOM.enable', {}, sessionId)
    const document = await this.send('DOM.getDocument', {}, sessionId)
    const { nodeId } = await this.send('DOM.querySelector', { nodeId: document.root.nodeId, selector }, sessionId)
    if (!nodeId) throw new Error(`找不到文件输入框：${selector}`)
    await this.send('DOM.setFileInputFiles', { files, nodeId }, sessionId)
  }

  async pressKey(sessionId, key, modifiers = 0) {
    const keyCodes = { Enter: 13, Tab: 9, ArrowLeft: 37, ArrowRight: 39 }
    const normalized = keyCodes[key] || 0
    const text = key === 'Enter' ? '\r' : ''
    await this.send('Input.dispatchKeyEvent', { type: 'keyDown', key, code: key, windowsVirtualKeyCode: normalized, nativeVirtualKeyCode: normalized, modifiers, text }, sessionId)
    await this.send('Input.dispatchKeyEvent', { type: 'keyUp', key, code: key, windowsVirtualKeyCode: normalized, nativeVirtualKeyCode: normalized, modifiers }, sessionId)
  }

  async screenshot(sessionId, name) {
    const { data } = await this.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }, sessionId)
    const file = path.join(APP, 'tmp', name)
    await writeFile(file, Buffer.from(data, 'base64'))
    return file
  }

  close() {
    this.ws.close()
  }
}
