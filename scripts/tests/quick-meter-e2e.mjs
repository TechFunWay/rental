// quick-meter-e2e.mjs — 连续抄表（2026-12-26 粉丝需求）
// 真实点击：抄表记录页 → 连续抄表 → 选房号/右侧录读数 → 回车跳下一间 → 底部统一保存。
// 覆盖：已有记录保留其他表种/抄表时间/备注/账单金额；新记录默认今天；上期/底数旁显与双按钮换表确认框（等于放行、小于先提示不写入已录、回车/下一间/切房/保存均弹出「重新录入 / 换表继续」、换表继续才入已录并带 meter_replaced 保存、底数回退）；
// 负数校验；类型切换清空保护；列表改值/移除；手机端 375px 排版与溢出。
import path from 'node:path'
import { mkdir } from 'node:fs/promises'
import { chromium } from '/Users/yiwei/develop/gitea/techfunway-agent/tmp/node_modules/playwright-core/index.mjs'
import { BASE, api, login, check, getAppVersion, startBrowser, stopBrowser } from './e2e-helpers.mjs'

const OUT = path.resolve(import.meta.dirname, '../../tmp/e2e-quick-meter-20261226')
await mkdir(OUT, { recursive: true })
const run = String(Date.now()).slice(-6)
const token = await login()
const version = await getAppVersion()
const now = new Date()
const currentMonth = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}`
const today = `${currentMonth}-${String(now.getDate()).padStart(2, '0')}`
const shiftMonth = (period, delta) => {
  const [y, m] = period.split('-').map(Number)
  const d = new Date(y, m - 1 + delta, 1)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}
const period = shiftMonth(currentMonth, -1)
const prevPeriod = shiftMonth(period, -1)

let safe, pw, browser, desktopCtx, mobileCtx
let desktop, mobile
const pageErrors = []
let ledgerId = 0
let roomA101, roomA102, roomB201, roomB202
let allPassed = false
process.on('unhandledRejection', (reason) => {
  if (allPassed && /TargetClosedError|Target page, context or browser has been closed/.test(String(reason))) return
  throw reason
})

function normalized(text) {
  return String(text || '').replace(/\s+/g, ' ').trim()
}

function belowDialog(page) {
  return page.locator('.modal-panel').filter({ hasText: '换表继续' })
}

async function waitOuterText(page, text, timeout = 5000) {
  await page.waitForFunction((t) => {
    const panels = [...document.querySelectorAll('.modal-panel')]
    const outer = panels.find((p) => !(p.innerText || '').includes('换表继续'))
    return !!outer && (outer.innerText || '').includes(t)
  }, text, { timeout })
}

async function waitBelowDialog(page) {
  const dialog = belowDialog(page)
  await dialog.waitFor({ state: 'visible', timeout: 5000 })
  return dialog
}

async function waitBelowDialogClosed(page) {
  await page.waitForFunction(() => ![...document.querySelectorAll('.modal-panel')].some((p) => (p.innerText || '').includes('换表继续')), null, { timeout: 5000 })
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

async function waitModalReady(page) {
  await page.locator('.modal-panel').waitFor({ timeout: 10000 })
  await page.locator('.modal-panel button[role="combobox"][aria-label="选择房号"]:not([disabled])').waitFor({ timeout: 15000 })
  // 手机端是贴底滑出动画（280ms），等落稳后再量尺寸/截图。
  await page.waitForTimeout(450)
}

async function chooseRoom(page, modal, roomNo, query = roomNo, viaKeyboard = false, expectSelected = true) {
  await modal.locator('button[role="combobox"][aria-label="选择房号"]').click()
  const search = page.getByPlaceholder('搜索房号 / 区域 / 楼栋 / 租户')
  await search.waitFor({ state: 'visible', timeout: 5000 })
  await search.fill(query)
  if (viaKeyboard) {
    await search.press('Enter')
  } else {
    const option = page.locator('ul[role="listbox"] li[role="option"]').filter({ hasText: roomNo }).first()
    await option.waitFor({ state: 'visible', timeout: 5000 })
    await option.click()
  }
  if (expectSelected) {
    await page.waitForFunction((text) => {
      const trigger = document.querySelector('.modal-panel button[role="combobox"][aria-label="选择房号"]')
      return trigger && trigger.innerText.includes(text)
    }, roomNo, { timeout: 5000 })
  }
}

async function pickerText(modal) {
  return normalized(await modal.locator('button[role="combobox"][aria-label="选择房号"]').innerText())
}

async function waitRecord(page, ledgerQuery, roomId, predicate, timeout = 15000) {
  const deadline = Date.now() + timeout
  let last = null
  while (Date.now() < deadline) {
    const res = await api('GET', `/api/rental/meter-records?page=1&page_size=100&${ledgerQuery}`, undefined, token)
    const rows = res.items || res.list || []
    last = rows.find((r) => r.room_id === roomId && r.period === period) || null
    if (last && predicate(last)) return last
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  throw new Error('等待抄表记录保存超时: ' + JSON.stringify(last))
}

try {
  const createdLedger = await api('POST', '/api/rental/ledgers', { name: '连续抄表验收-' + run, usernames: '' }, token)
  ledgerId = Number(createdLedger.id)
  check('创建验收专用台账', ledgerId > 0, String(ledgerId))
  const q = 'ledger_id=' + ledgerId
  const roomNoA101 = 'A101-' + run
  const roomNoA102 = 'A102-' + run
  const roomNoB201 = 'B201-' + run
  const roomNoB202 = 'B202-' + run
  roomA101 = await api('POST', '/api/rental/rooms?' + q, { room_no: roomNoA101, community: '阳光花园', building: '1栋', unit: '1单元', floor: '1', default_rent: 1000 }, token)
  roomA102 = await api('POST', '/api/rental/rooms?' + q, { room_no: roomNoA102, community: '阳光花园', building: '1栋', unit: '1单元', floor: '1', default_rent: 1000 }, token)
  roomB201 = await api('POST', '/api/rental/rooms?' + q, { room_no: roomNoB201, community: '阳光花园', building: '2栋', unit: '1单元', floor: '2', default_rent: 1000, initial_water: 10 }, token)
  roomB202 = await api('POST', '/api/rental/rooms?' + q, { room_no: roomNoB202, community: '阳光花园', building: '2栋', unit: '1单元', floor: '2', default_rent: 1000 }, token)

  // A101 本期已有完整记录（验证部分更新不破坏其他字段）；A102 有上期读数（验证上期旁显与下限拦截）；B201 无上期但有底数 10
  await api('POST', '/api/rental/meter-records?' + q, {
    room_id: roomA101.id, period, water: 100, elec: 200, gas: 30,
    read_at: period + '-20', note: '旧备注', bill_water_amount: 12.5,
  }, token)
  await api('POST', '/api/rental/meter-records?' + q, {
    room_id: roomA102.id, period: prevPeriod, water: 50, elec: 0, gas: 0, read_at: prevPeriod + '-20',
  }, token)

  const boot = await startBrowser(9373)
  safe = boot.browser
  pw = await chromium.connectOverCDP('http://127.0.0.1:' + safe.port)
  browser = pw
  desktopCtx = await pw.newContext({ viewport: { width: 1440, height: 900 } })
  desktop = await desktopCtx.newPage()
  await attachAuth(desktop, ledgerId)

  await desktop.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded' })
  await desktop.waitForFunction(() => document.body.innerText.includes('抄表记录') && document.body.innerText.includes('连续抄表'), null, { timeout: 20000 })
  await dismissExtraModals(desktop)
  check('抄表记录工具栏出现「连续抄表」入口', await desktop.getByRole('button', { name: '连续抄表', exact: true }).isVisible())
  await desktop.screenshot({ path: path.join(OUT, '01-meters-toolbar-desktop.png') })

  await desktop.getByRole('button', { name: '连续抄表', exact: true }).click()
  const dModal = desktop.locator('.modal-panel').filter({ hasNotText: '换表继续' })
  await waitModalReady(desktop)
  const openText = normalized(await dModal.innerText())
  check('默认账期与页面录入读数一致（上个月）', openText.includes('账期 ' + period), openText.slice(0, 300))
  check('表种默认选中水表且可切换', (await dModal.getByRole('button', { name: '水表', exact: true }).getAttribute('aria-pressed')) === 'true' && (await dModal.getByRole('button', { name: '电表', exact: true }).isVisible()) && (await dModal.getByRole('button', { name: '燃气表', exact: true }).isVisible()))
  check('说明明确与录入读数共用保存逻辑', openText.includes('与「录入读数」共用同一保存逻辑'))
  const dReadAt = dModal.locator('button[aria-label="选择抄表时间"]')
  check('连续抄表提供抄表时间选择且默认今天', (await dReadAt.isVisible()) && normalized(await dReadAt.innerText()).includes(today), await dReadAt.innerText())

  const dSelect = dModal.locator('button[role="combobox"][aria-label="选择房号"]')
  const dInput = dModal.locator('input[aria-label="当前表种读数"]')
  const dConfirm = dModal.getByRole('button', { name: /确定保存/ })
  check('未录读数时确定保存不可点', await dConfirm.isDisabled())
  // 房号多时直接打字搜索：点击房号框出现搜索输入框，输入房号只剩匹配项，回车选中
  await dSelect.click()
  const dSearch = desktop.getByPlaceholder('搜索房号 / 区域 / 楼栋 / 租户')
  await dSearch.fill('不存在的房号zzz')
  await desktop.waitForFunction(() => document.body.innerText.includes('无匹配房源'), null, { timeout: 5000 })
  check('房号搜索无匹配时给出明确空态', normalized(await desktop.locator('body').innerText()).includes('无匹配房源'))
  await dSearch.fill(roomNoA101)
  const filteredOptions = await desktop.locator('ul[role="listbox"] li[role="option"]').allInnerTexts()
  check('房号选择支持输入搜索并只保留匹配项', filteredOptions.length === 1 && filteredOptions[0].includes(roomNoA101), JSON.stringify(filteredOptions))
  await desktop.screenshot({ path: path.join(OUT, '02a-room-search-desktop.png') })
  await dSearch.press('Enter')
  await desktop.waitForFunction((text) => document.querySelector('.modal-panel button[role="combobox"][aria-label="选择房号"]')?.innerText.includes(text), roomNoA101, { timeout: 5000 })
  await desktop.waitForTimeout(150)
  const focusAfterSelect = await desktop.evaluate(() => document.activeElement?.getAttribute('aria-label') || '')
  check('选完房号焦点自动落到读数框', focusAfterSelect === '当前表种读数', focusAfterSelect)
  const hintA101 = normalized(await dModal.innerText())
  check('已有记录提示本期已有读数', hintA101.includes('本期已有 100.00 吨'), hintA101.slice(0, 500))

  await dInput.fill('120')
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('120.00 吨'), null, { timeout: 5000 })
  check('录入读数后立即进入已录列表', normalized(await dModal.innerText()).includes('已录 1 间') && normalized(await dModal.innerText()).includes('确定保存 1 间'))
  await dInput.press('Enter')
  await desktop.waitForFunction((text) => document.querySelector('.modal-panel button[role="combobox"][aria-label="选择房号"]')?.innerText.includes(text), roomNoA102, { timeout: 5000 })
  const focusAfterNext = await desktop.evaluate(() => document.activeElement?.getAttribute('aria-label') || '')
  check('回车自动跳到下一间未录房间并聚焦读数框', focusAfterNext === '当前表种读数', focusAfterNext)
  check('下一间读数框为空', (await dInput.inputValue()) === '')
  check('下一间提示上期读数', normalized(await dModal.innerText()).includes('上期 50.00 吨'))
  const prevReadAtText = prevPeriod + '-20'
  check('上期读数旁显示上期抄表时间', normalized(await dModal.innerText()).includes('上期抄表 ' + prevReadAtText), normalized(await dModal.innerText()).slice(0, 600))

  // 等于上期允许；小于上期先只提示、不写入已录，等回车/下一间/切房/保存时弹双按钮确认框
  await dInput.fill('50')
  await waitOuterText(desktop, '已录 2 间')
  await dInput.fill('40')
  await waitOuterText(desktop, '读数小于上期 50.00 吨，需确认是否换表')
  const belowDraft = normalized(await dModal.innerText())
  check('输入小于上期只提示且不计入已录，不提前弹窗打断', belowDraft.includes('已录 1 间') && !belowDraft.includes('已录 2 间') && !belowDraft.includes('水表读数不能小于') && (await belowDialog(desktop).count()) === 0 && !(await dConfirm.isDisabled()), belowDraft.slice(0, 600))
  await desktop.waitForTimeout(250)
  const belowStyles = await desktop.evaluate(() => {
    const input = document.querySelector('.modal-panel input[aria-label="当前表种读数"]')
    const span = [...document.querySelectorAll('.modal-panel span')].find((el) => el.textContent?.includes('读数小于上期'))
    return {
      border: input ? getComputedStyle(input).borderTopColor : '',
      text: span ? getComputedStyle(span).color : '',
    }
  })
  const isRed = (color) => {
    const m = String(color).match(/rgba?\((\d+),\s*(\d+),\s*(\d+)/)
    return !!m && Number(m[1]) > 150 && Number(m[1]) > Number(m[2]) * 2 && Number(m[1]) > Number(m[3]) * 2
  }
  check('低于上期提示文字与输入框边框显示为红色', isRed(belowStyles.border) && isRed(belowStyles.text), JSON.stringify(belowStyles))
  // 低于上期时改选其它房间也必须先弹确认框，不能把未确认读数丢掉或直接切走
  await chooseRoom(desktop, dModal, roomNoA101, roomNoA101, false, false)
  const belowDialogSwitch = await waitBelowDialog(desktop)
  check('小于上期改选房间也弹双按钮确认框', normalized(await belowDialogSwitch.innerText()).includes('当前读数 40.00 吨，小于上期 50.00 吨') && (await pickerText(dModal)).includes(roomNoA102), normalized(await belowDialogSwitch.innerText()))
  await belowDialogSwitch.getByRole('button', { name: '重新录入', exact: true }).click()
  await waitBelowDialogClosed(desktop)
  check('切房确认选重新录入后留在原房间并清空', (await pickerText(dModal)).includes(roomNoA102) && (await dInput.inputValue()) === '')
  await dInput.fill('40')
  await waitOuterText(desktop, '读数小于上期 50.00 吨，需确认是否换表')
  await dModal.getByRole('button', { name: '下一间', exact: true }).click()
  const belowDialogA102 = await waitBelowDialog(desktop)
  const dialogTextA102 = normalized(await belowDialogA102.innerText())
  check('小于上期点下一间弹出双按钮确认框', dialogTextA102.includes('读数小于上期') && dialogTextA102.includes('当前读数 40.00 吨，小于上期 50.00 吨') && dialogTextA102.includes('重新录入') && dialogTextA102.includes('换表继续'), dialogTextA102)
  await desktop.waitForTimeout(320)
  await desktop.screenshot({ path: path.join(OUT, '02b-below-previous-desktop.png') })
  check('确认弹窗未关闭前不切换房间也不写入已录', (await pickerText(dModal)).includes(roomNoA102) && normalized(await dModal.innerText()).includes('已录 1 间'))
  await belowDialogA102.getByRole('button', { name: '重新录入', exact: true }).click()
  await waitBelowDialogClosed(desktop)
  await desktop.waitForTimeout(120)
  const focusAfterReselect = await desktop.evaluate(() => document.activeElement?.getAttribute('aria-label') || '')
  check('重新录入关闭弹窗、清空读数并重新聚焦', (await dInput.inputValue()) === '' && focusAfterReselect === '当前表种读数' && (await pickerText(dModal)).includes(roomNoA102), focusAfterReselect)
  await dInput.fill('60')
  await waitOuterText(desktop, '已录 2 间')
  check('重新录入合法读数后恢复计入已录', normalized(await dModal.innerText()).includes('确定保存 2 间'))
  await dModal.getByRole('button', { name: '下一间', exact: true }).click()
  await desktop.waitForFunction((text) => document.querySelector('.modal-panel button[role="combobox"][aria-label="选择房号"]')?.innerText.includes(text), roomNoB201, { timeout: 5000 })
  check('下一间按钮跳到 B201 且无上期回退底数', normalized(await dModal.innerText()).includes('底数 10.00 吨'))

  // B201 底数 10：录 5，回车弹框，选「换表继续」后写入已录并自动跳到下一间
  await dInput.fill('5')
  await waitOuterText(desktop, '读数小于底数 10.00 吨，需确认是否换表')
  check('小于底数同样先提示且不计入已录', normalized(await dModal.innerText()).includes('已录 2 间'))
  await dInput.press('Enter')
  const belowDialogB201 = await waitBelowDialog(desktop)
  const dialogTextB201 = normalized(await belowDialogB201.innerText())
  check('回车弹出小于底数确认框', dialogTextB201.includes('读数小于底数') && dialogTextB201.includes('当前读数 5.00 吨，小于底数 10.00 吨'), dialogTextB201)
  await belowDialogB201.getByRole('button', { name: '换表继续', exact: true }).click()
  await desktop.waitForFunction((text) => document.querySelector('.modal-panel button[role="combobox"][aria-label="选择房号"]')?.innerText.includes(text), roomNoB202, { timeout: 5000 })
  await waitOuterText(desktop, '已录 3 间')
  const afterReplaceB201 = normalized(await dModal.innerText())
  await desktop.waitForTimeout(250)
  const belowBadge = await desktop.evaluate(() => {
    const spans = [...document.querySelectorAll('.modal-panel span')]
    const badge = spans.find((el) => el.textContent?.trim().startsWith('小于'))
    const old = spans.find((el) => el.textContent?.trim() === '换表')
    return { hasBadge: !!badge, text: badge ? badge.textContent?.trim() : '', color: badge ? getComputedStyle(badge).color : '', hasOld: !!old }
  })
  check('换表继续后写入已录、显示上期、标红「小于 5.00 吨」且不显示换表并自动进入下一间', afterReplaceB201.includes('底数 10.00 吨 → 5.00 吨 小于 5.00 吨') && afterReplaceB201.includes('已录 3 间') && afterReplaceB201.includes('已录 3 间') && belowBadge.hasBadge && belowBadge.text === '小于 5.00 吨' && !belowBadge.hasOld && isRed(belowBadge.color), afterReplaceB201.slice(0, 900) + ' ' + JSON.stringify(belowBadge))

  // B202 负数校验 + 阻止切房
  await dInput.fill('-5')
  await waitOuterText(desktop, '不能为负数')
  const afterNegative = normalized(await dModal.innerText())
  check('负数读数提示错误且不计入已录', afterNegative.includes('不能为负数') && afterNegative.includes('已录 3 间'), afterNegative.slice(0, 600))
  await chooseRoom(desktop, dModal, roomNoB201, roomNoB201, false, false)
  await waitOuterText(desktop, '请先修正或清空当前读数')
  check('负数未修正时阻止切换房间', (await pickerText(dModal)).includes(roomNoB202), await pickerText(dModal))
  await dInput.fill('80')
  await waitOuterText(desktop, '已录全部 4 间')
  check('全部录完提示并显示确定保存 4 间', normalized(await dModal.innerText()).includes('确定保存 4 间'))

  // 改已录条目 + 保存前弹窗重新录入 + 移除再补录
  await dModal.getByRole('button', { name: '编辑 ' + roomNoA102 + ' · 阳光花园 1栋 1单元 1层', exact: true }).click()
  check('点击已录条目可回填修改', (await pickerText(dModal)).includes(roomNoA102) && (await dInput.inputValue()) === '60')
  await dInput.fill('40')
  await waitOuterText(desktop, '读数小于上期 50.00 吨，需确认是否换表')
  const editBackwards = normalized(await dModal.innerText())
  check('改小已录房间先移出已录并提示，保存可点但会先弹确认', editBackwards.includes('上期 50.00 吨') && editBackwards.includes('已录 3 间') && !editBackwards.includes('已录全部 4 间') && !(await dConfirm.isDisabled()), editBackwards.slice(0, 600))
  await dConfirm.click()
  const belowDialogSave = await waitBelowDialog(desktop)
  check('点保存也先弹换表确认框而不是直接提交', normalized(await belowDialogSave.innerText()).includes('当前读数 40.00 吨，小于上期 50.00 吨') && normalized(await dModal.innerText()).includes('已录 3 间'), normalized(await belowDialogSave.innerText()))
  await belowDialogSave.getByRole('button', { name: '重新录入', exact: true }).click()
  await waitBelowDialogClosed(desktop)
  check('保存前选重新录入不会提交并清空输入', (await dInput.inputValue()) === '' && normalized(await dModal.innerText()).includes('已录 3 间') && !normalized(await dModal.innerText()).includes('成功 '), normalized(await dModal.innerText()).slice(0, 500))
  await dInput.fill('65')
  await waitOuterText(desktop, '已录全部 4 间')
  check('改回合法读数后恢复全部已录并允许保存', !(await dConfirm.isDisabled()))
  await dModal.getByRole('button', { name: '移除 ' + roomNoB202 + ' · 阳光花园 2栋 1单元 2层', exact: true }).click()
  await waitOuterText(desktop, '已录 3 间')
  check('移除已录条目后计数更新', normalized(await dModal.innerText()).includes('确定保存 3 间'))
  await chooseRoom(desktop, dModal, roomNoB202)
  await dInput.fill('80')
  await waitOuterText(desktop, '确定保存 4 间')

  await dModal.getByRole('button', { name: '电表', exact: true }).click()
  const switchGuard = normalized(await dModal.innerText())
  check('已有录入时切换表种出现清空确认条', switchGuard.includes('切换为电表会清空已录入的 4 条水表读数'), switchGuard.slice(0, 500))
  await dModal.getByRole('button', { name: '暂不切换', exact: true }).click()
  check('取消切换后保留已录 4 间', normalized(await dModal.innerText()).includes('确定保存 4 间') && (await dModal.getByRole('button', { name: '水表', exact: true }).getAttribute('aria-pressed')) === 'true')
  await desktop.screenshot({ path: path.join(OUT, '02-quick-meter-desktop.png') })

  const savedPayloads = []
  desktop.on('request', (req) => {
    if (req.method() === 'POST' && req.url().includes('/api/rental/meter-records')) {
      try { savedPayloads.push(req.postDataJSON()) } catch {}
    }
  })
  await dConfirm.click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 15000 })

  const recA101 = await waitRecord(desktop, q, roomA101.id, (r) => r.water === 120)
  check('已有记录：水表更新 120，电 200 / 燃气 30 / 抄表时间 / 备注 / 账单金额全部保留',
    recA101.water === 120 && recA101.elec === 200 && recA101.gas === 30 && recA101.read_at === period + '-20' && recA101.note === '旧备注' && Number(recA101.bill_water_amount) === 12.5,
    JSON.stringify(recA101))
  const recA102 = await waitRecord(desktop, q, roomA102.id, (r) => r.water === 65)
  check('新记录：水表 65，其他表种 0，抄表时间默认今天', recA102.elec === 0 && recA102.gas === 0 && recA102.read_at === today && recA102.note === '', JSON.stringify(recA102))
  const recB201 = await waitRecord(desktop, q, roomB201.id, (r) => r.water === 5)
  const recB202 = await waitRecord(desktop, q, roomB202.id, (r) => r.water === 80)
  check('连续录入 4 间全部保存成功（含换表后低于底数的 B201 保存为 5、用量按 0 计）',
    recB201.water === 5 && recB201.prev_water === 10 && recB201.usage_water === 0 && recB202.water === 80 && recB201.read_at === today && recB202.read_at === today,
    JSON.stringify([recB201, recB202]))
  check('连续抄表请求均带上期校验，仅换表继续的 B201 带 meter_replaced=true',
    savedPayloads.length === 4 && savedPayloads.every((p) => p && p.check_previous === true && typeof p.room_id === 'number')
      && savedPayloads.find((p) => p.room_id === roomB201.id)?.meter_replaced === true
      && savedPayloads.filter((p) => p.room_id !== roomB201.id).every((p) => p.meter_replaced === false),
    JSON.stringify(savedPayloads))
  const billsRes = await api('GET', `/api/rental/bills?page=1&page_size=100&${q}`, undefined, token)
  check('连续抄表不生成账单', (billsRes.items || billsRes.list || []).length === 0)

  // 第二轮：电表入口（不录水表场景），验证切换表种后输入与保存
  await desktop.getByRole('button', { name: '连续抄表', exact: true }).click()
  await waitModalReady(desktop)
  await dModal.getByRole('button', { name: '电表', exact: true }).click()
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('先选房间号，再在右侧录电表读数'), null, { timeout: 5000 })
  check('无已录条目时切换表种直接生效', (await dModal.getByRole('button', { name: '电表', exact: true }).getAttribute('aria-pressed')) === 'true')
  await chooseRoom(desktop, dModal, roomNoA101)
  await dInput.fill('210')
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('210.00 度'), null, { timeout: 5000 })
  await dModal.getByRole('button', { name: '水表', exact: true }).click()
  check('电表录入后切换水表也有清空保护', normalized(await dModal.innerText()).includes('切换为水表会清空已录入的 1 条电表读数'))
  await dModal.getByRole('button', { name: '暂不切换', exact: true }).click()
  await dConfirm.click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 15000 })
  const recA101Elec = await waitRecord(desktop, q, roomA101.id, (r) => r.elec === 210)
  check('电表保存只更新电表，保留水表/燃气/备注/抄表时间/账单金额',
    recA101Elec.water === 120 && recA101Elec.elec === 210 && recA101Elec.gas === 30 && recA101Elec.read_at === period + '-20' && recA101Elec.note === '旧备注' && Number(recA101Elec.bill_water_amount) === 12.5,
    JSON.stringify(recA101Elec))

  // 第三轮：有已录数据时确认「清空并切换」确实清空并切换表种（不保存）
  await desktop.getByRole('button', { name: '连续抄表', exact: true }).click()
  await waitModalReady(desktop)
  await chooseRoom(desktop, dModal, roomNoA102)
  await dInput.fill('66')
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('已录 1 间'), null, { timeout: 5000 })
  await dModal.getByRole('button', { name: '电表', exact: true }).click()
  await dModal.getByRole('button', { name: '清空并切换', exact: true }).click()
  const afterSwitch = normalized(await dModal.innerText())
  check('确认清空并切换后表种变为电表且已录列表清空', (await dModal.getByRole('button', { name: '电表', exact: true }).getAttribute('aria-pressed')) === 'true' && afterSwitch.includes('已录 0 间') && !afterSwitch.includes('切换为电表会清空'), afterSwitch.slice(0, 400))
  await dModal.getByRole('button', { name: '取消', exact: true }).click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 5000 })

  // 第三轮补充：右上角账期可选择（回退一个月再切回），切换后重载该账期本期/上期数据；已录条目切换前确认
  await desktop.getByRole('button', { name: '连续抄表', exact: true }).click()
  await waitModalReady(desktop)
  const periodBtn = dModal.locator('button[aria-label="选择账期"]')
  check('右上角账期是可选择的月份控件并显示当前账期', (await periodBtn.isVisible()) && normalized(await periodBtn.innerText()).includes(period), await periodBtn.innerText())
  const pickPeriod = async (label) => {
    await periodBtn.click()
    await desktop.locator('button[aria-label="' + label + '"]').click()
    await desktop.getByRole('button', { name: '设置', exact: true }).click()
  }
  const waitPeriod = async (value) => {
    await desktop.waitForFunction((p) => document.querySelector('.modal-panel button[aria-label="选择账期"]')?.innerText.includes(p), value, { timeout: 8000 })
    await dModal.locator('button[role="combobox"][aria-label="选择房号"]:not([disabled])').waitFor({ timeout: 8000 })
    await desktop.waitForTimeout(200)
  }
  await pickPeriod('月减一')
  await waitPeriod(prevPeriod)
  await chooseRoom(desktop, dModal, roomNoA102)
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('本期已有 50.00 吨'), null, { timeout: 5000 })
  check('切换账期后重新加载该账期的本期记录', normalized(await dModal.innerText()).includes('本期已有 50.00 吨'), normalized(await dModal.innerText()).slice(0, 500))
  await dInput.fill('55')
  await waitOuterText(desktop, '已录 1 间')
  await pickPeriod('月加一')
  await waitOuterText(desktop, '切换账期为 ' + period + ' 会清空已录入的 1 条读数')
  check('有已录条目切换账期先确认且账期仍保持原值', normalized(await periodBtn.innerText()).includes(prevPeriod) && normalized(await dModal.innerText()).includes('已录 1 间'), normalized(await dModal.innerText()).slice(0, 500))
  await dModal.getByRole('button', { name: '暂不切换', exact: true }).click()
  check('暂不切换后账期与已录均保留', normalized(await periodBtn.innerText()).includes(prevPeriod) && normalized(await dModal.innerText()).includes('已录 1 间') && !normalized(await dModal.innerText()).includes('会清空已录入'))
  await pickPeriod('月加一')
  await waitOuterText(desktop, '切换账期为 ' + period + ' 会清空已录入的 1 条读数')
  await dModal.getByRole('button', { name: '清空并切换', exact: true }).click()
  await waitPeriod(period)
  const afterPeriodSwitch = normalized(await dModal.innerText())
  check('确认清空并切换后账期更新、已录列表清空', normalized(await periodBtn.innerText()).includes(period) && afterPeriodSwitch.includes('已录 0 间'), afterPeriodSwitch.slice(0, 400))
  await chooseRoom(desktop, dModal, roomNoA102)
  await desktop.waitForFunction((t) => document.querySelector('.modal-panel')?.innerText.includes(t), '上期抄表 ' + prevReadAtText, { timeout: 5000 }).catch(() => {})
  check('切回原账期后上期抄表时间重新显示', normalized(await dModal.innerText()).includes('上期抄表 ' + prevReadAtText), normalized(await dModal.innerText()).slice(0, 500))
  await dModal.getByRole('button', { name: '取消', exact: true }).click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 5000 })

  // 第四轮：部分失败时保留失败条目并可修正重试
  await desktop.getByRole('button', { name: '连续抄表', exact: true }).click()
  await waitModalReady(desktop)
  await chooseRoom(desktop, dModal, roomNoB201)
  await dInput.fill('92')
  await chooseRoom(desktop, dModal, roomNoB202)
  await dInput.fill('93')
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('确定保存 2 间'), null, { timeout: 5000 })
  let failOnce = true
  const meterPostPattern = '**/api/rental/meter-records**'
  await desktop.route(meterPostPattern, async (route) => {
    const req = route.request()
    if (failOnce && req.method() === 'POST') {
      let body = null
      try { body = req.postDataJSON() } catch {}
      if (body && Number(body.room_id) === roomB201.id) {
        failOnce = false
        await route.fulfill({ status: 500, contentType: 'application/json', body: JSON.stringify({ code: 500, message: '模拟保存失败' }) })
        return
      }
    }
    await route.continue()
  })
  await dConfirm.click()
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('成功 1 间，失败 1 间'), null, { timeout: 15000 })
  const partialText = normalized(await dModal.innerText())
  check('部分失败时提示成功/失败数量并保留失败条目', partialText.includes('成功 1 间，失败 1 间') && partialText.includes('已录 1 间') && partialText.includes('模拟保存失败') && partialText.includes('确定保存 1 间'), partialText.slice(0, 700))
  check('部分失败后自动定位失败房间', (await pickerText(dModal)).includes(roomNoB201) && (await dInput.inputValue()) === '92')
  // 已成功房间本地记录同步为最新：再选中它时应显示更新后的本期读数，而不是旧值/空白
  await chooseRoom(desktop, dModal, roomNoB202)
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('本期已有 93.00 吨'), null, { timeout: 5000 })
  check('部分失败后选中已成功房间显示最新本期读数', normalized(await dModal.innerText()).includes('本期已有 93.00 吨'), (await dModal.innerText()).slice(0, 500))
  await desktop.unroute(meterPostPattern)
  await dConfirm.click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 15000 })
  const recB201Fixed = await waitRecord(desktop, q, roomB201.id, (r) => r.water === 92)
  const recB202Fixed = await waitRecord(desktop, q, roomB202.id, (r) => r.water === 93)
  check('修正重试后失败房间补存成功且已成功房间不重复写入', recB201Fixed.water === 92 && recB202Fixed.water === 93, JSON.stringify([recB201Fixed, recB202Fixed]))

  // 第五轮：连续抄表可选择抄表时间；改选日期后本次保存的新记录与已有记录都按所选日期写入
  await desktop.getByRole('button', { name: '连续抄表', exact: true }).click()
  await waitModalReady(desktop)
  const rdModal = desktop.locator('.modal-panel').filter({ hasNotText: '换表继续' })
  const rdReadAt = rdModal.locator('button[aria-label="选择抄表时间"]')
  check('重新打开连续抄表时抄表时间恢复默认今天', normalized(await rdReadAt.innerText()).includes(today), await rdReadAt.innerText())
  await pickPeriod('月减一')
  await waitPeriod(prevPeriod)
  const chosenReadAt = prevPeriod + '-05'
  await chooseRoom(desktop, rdModal, roomNoB202)
  await dInput.fill('70')
  await waitOuterText(desktop, '已录 1 间')
  await chooseRoom(desktop, rdModal, roomNoA102)
  await dInput.fill('60')
  await desktop.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('确定保存 2 间'), null, { timeout: 5000 })
  await rdReadAt.click()
  const [rdY, rdM, rdD] = chosenReadAt.split('-')
  await desktop.locator('input[aria-label="年"]').fill(rdY)
  await desktop.locator('input[aria-label="月"]').fill(rdM)
  await desktop.locator('input[aria-label="日"]').fill(rdD)
  await desktop.getByRole('button', { name: '设置', exact: true }).click()
  await desktop.waitForFunction((v) => document.querySelector('.modal-panel button[aria-label="选择抄表时间"]')?.innerText.includes(v), chosenReadAt, { timeout: 5000 })
  check('连续抄表可选择抄表时间并回显所选日期', normalized(await rdReadAt.innerText()).includes(chosenReadAt), await rdReadAt.innerText())
  await rdModal.getByRole('button', { name: '确定保存 2 间', exact: true }).click()
  await desktop.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 15000 })
  const prevRowsRes = await api('GET', `/api/rental/meter-records?page=1&page_size=100&${q}`, undefined, token)
  const prevRows = prevRowsRes.items || prevRowsRes.list || []
  const recPrevB202 = prevRows.find((r) => r.room_id === roomB202.id && r.period === prevPeriod)
  const recPrevA102 = prevRows.find((r) => r.room_id === roomA102.id && r.period === prevPeriod)
  check('选择抄表时间后新记录与已有记录均按所选日期保存',
    recPrevB202?.water === 70 && recPrevB202?.read_at === chosenReadAt && recPrevA102?.water === 60 && recPrevA102?.read_at === chosenReadAt,
    JSON.stringify({ B202: recPrevB202, A102: recPrevA102, chosenReadAt }))

  // ---------- 手机端 375px ----------
  mobileCtx = await pw.newContext({ viewport: { width: 375, height: 667 } })
  mobile = await mobileCtx.newPage()
  await attachAuth(mobile, ledgerId)
  await mobile.goto(BASE + '/admin/meters', { waitUntil: 'domcontentloaded' })
  await mobile.waitForFunction(() => document.body.innerText.includes('抄表记录') && document.body.innerText.includes('连续抄表'), null, { timeout: 20000 })
  await dismissExtraModals(mobile)
  const mPageOverflow = await mobile.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }))
  check('手机端抄表记录页无横向溢出', mPageOverflow.sw <= mPageOverflow.cw + 1, JSON.stringify(mPageOverflow))
  await mobile.getByRole('button', { name: '连续抄表', exact: true }).click()
  const mModal = mobile.locator('.modal-panel').filter({ hasNotText: '换表继续' })
  await waitModalReady(mobile)
  await mModal.locator('button[role="combobox"][aria-label="选择房号"]').click()
  const mSearch = mobile.getByPlaceholder('搜索房号 / 区域 / 楼栋 / 租户')
  await mSearch.fill(roomNoB201)
  const mFiltered = await mobile.locator('ul[role="listbox"] li[role="option"]').allInnerTexts()
  check('手机端房号搜索同样生效', mFiltered.length === 1 && mFiltered[0].includes(roomNoB201), JSON.stringify(mFiltered))
  const mPanelMetrics = await mobile.evaluate(() => {
    const input = document.querySelector('body input[type="search"]')
    const panel = input?.closest('div.fixed')
    const rect = panel?.getBoundingClientRect()
    return {
      panelRect: rect ? rect.toJSON() : null,
      inputFont: input ? parseFloat(getComputedStyle(input).fontSize) : 0,
      sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth,
    }
  })
  check('手机端房号搜索面板完整在视口内且搜索字号不小于 16px', !!mPanelMetrics.panelRect && mPanelMetrics.panelRect.left >= 0 && mPanelMetrics.panelRect.right <= 375 && mPanelMetrics.panelRect.bottom <= 667 && mPanelMetrics.inputFont >= 16 && mPanelMetrics.sw <= mPanelMetrics.cw + 1, JSON.stringify(mPanelMetrics))
  await mobile.screenshot({ path: path.join(OUT, '03a-room-search-mobile.png') })
  await mSearch.press('Enter')
  await mobile.waitForFunction((text) => document.querySelector('.modal-panel button[role="combobox"][aria-label="选择房号"]')?.innerText.includes(text), roomNoB201, { timeout: 5000 })
  const mInput = mModal.locator('input[aria-label="当前表种读数"]')
  check('手机端读数框旁显示底数/上期基线', normalized(await mModal.innerText()).includes('底数 10.00 吨'))
  await mInput.fill('5')
  await waitOuterText(mobile, '读数小于底数 10.00 吨，需确认是否换表')
  check('手机端小于底数先提示且不计入已录', normalized(await mModal.innerText()).includes('已录 0 间') && !(await mModal.getByRole('button', { name: /确定保存/ }).isDisabled()))
  await mInput.press('Enter')
  const mBelowDialog = await waitBelowDialog(mobile)
  await mobile.waitForTimeout(350)
  const mDialogInfo = await mobile.evaluate(() => {
    const panels = [...document.querySelectorAll('.modal-panel')]
    const dlg = panels.find((p) => (p.innerText || '').includes('换表继续'))
    const rect = dlg?.getBoundingClientRect()
    const btns = [...(dlg?.querySelectorAll('button') || [])].filter((b) => ['重新录入', '换表继续'].includes((b.innerText || '').trim()))
    const btnRects = btns.map((b) => b.getBoundingClientRect().toJSON())
    return {
      text: dlg?.innerText || '', rect: rect ? rect.toJSON() : null,
      btnCount: btns.length, btnRects,
      sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth,
    }
  })
  check('手机端回车弹出换表确认框，双按钮一屏可见且无横向溢出',
    mDialogInfo.text.includes('读数小于底数') && mDialogInfo.text.includes('当前读数 5.00 吨，小于底数 10.00 吨')
      && mDialogInfo.btnCount === 2 && !!(mDialogInfo.rect) && mDialogInfo.rect.left >= 0 && mDialogInfo.rect.right <= 375 && mDialogInfo.rect.bottom <= 667
      && mDialogInfo.btnRects.every((r) => r.bottom <= 667 && r.left >= 0 && r.right <= 375) && mDialogInfo.sw <= mDialogInfo.cw + 1,
    JSON.stringify(mDialogInfo))
  await mobile.screenshot({ path: path.join(OUT, '03b-below-confirm-mobile.png') })
  await mBelowDialog.getByRole('button', { name: '重新录入', exact: true }).click()
  await waitBelowDialogClosed(mobile)
  await mobile.waitForTimeout(120)
  check('手机端重新录入关闭弹窗并清空读数', (await mInput.inputValue()) === '' && normalized(await mModal.innerText()).includes('已录 0 间'))
  await mInput.fill('90')
  await waitOuterText(mobile, '已录 1 间')
  // 不按回车，直接改选下一间：上一间已录值不能丢，新房间输入框应为空
  await chooseRoom(mobile, mModal, roomNoB202)
  check('手机端直接切换房号时保留上一间读数且新房间输入框为空', (await mInput.inputValue()) === '' && normalized(await mModal.innerText()).includes('已录 1 间'))
  await mInput.fill('91')
  await mobile.waitForFunction(() => document.querySelector('.modal-panel')?.innerText.includes('确定保存 2 间'), null, { timeout: 5000 })

  const mMetrics = await mobile.evaluate(() => {
    const panel = document.querySelector('.modal-panel')
    const select = panel?.querySelector('button[role="combobox"][aria-label="选择房号"]')
    const input = panel?.querySelector('input[aria-label="当前表种读数"]')
    const confirm = [...(panel?.querySelectorAll('button') || [])].find((b) => (b.innerText || '').includes('确定保存'))
    const period = panel?.querySelector('button[aria-label="选择账期"]')
    const readAt = panel?.querySelector('button[aria-label="选择抄表时间"]')
    const readAtTextEl = readAt?.querySelector('span')
    const rect = (el) => el ? el.getBoundingClientRect().toJSON() : null
    return {
      panelSw: panel?.scrollWidth || 0, panelCw: panel?.clientWidth || 0,
      docSw: document.documentElement.scrollWidth, docCw: document.documentElement.clientWidth,
      selectFont: select ? parseFloat(getComputedStyle(select).fontSize) : 0,
      inputFont: input ? parseFloat(getComputedStyle(input).fontSize) : 0,
      selectRect: rect(select), inputRect: rect(input), confirmRect: rect(confirm), panelRect: rect(panel),
      periodText: period?.innerText || '', periodSw: period?.scrollWidth || 0, periodCw: period?.clientWidth || 0,
      periodRect: rect(period),
      readAtText: readAt?.innerText || '', readAtSw: readAt?.scrollWidth || 0, readAtCw: readAt?.clientWidth || 0,
      readAtSpanSw: readAtTextEl?.scrollWidth || 0, readAtSpanCw: readAtTextEl?.clientWidth || 0,
      readAtRect: rect(readAt),
    }
  })
  check('手机端连续抄表弹窗无横向溢出', mMetrics.panelSw <= mMetrics.panelCw + 1 && mMetrics.docSw <= mMetrics.docCw + 1, JSON.stringify({ panelSw: mMetrics.panelSw, panelCw: mMetrics.panelCw, docSw: mMetrics.docSw, docCw: mMetrics.docCw }))
  check('手机端输入框与下拉字号不小于 16px', mMetrics.selectFont >= 16 && mMetrics.inputFont >= 16, JSON.stringify({ selectFont: mMetrics.selectFont, inputFont: mMetrics.inputFont }))
  check('手机端房号选择在左、读数框在右且同一行', mMetrics.selectRect && mMetrics.inputRect && mMetrics.inputRect.left > mMetrics.selectRect.left && Math.abs(mMetrics.inputRect.top - mMetrics.selectRect.top) <= 2, JSON.stringify({ s: mMetrics.selectRect, i: mMetrics.inputRect }))
  check('手机端确定保存按钮完整落在视口内', mMetrics.confirmRect && mMetrics.confirmRect.bottom <= 667 && mMetrics.confirmRect.right <= 375, JSON.stringify(mMetrics.confirmRect))
  check('手机端右上角账期控件完整显示且不截断', mMetrics.periodText.includes(period) && mMetrics.periodSw <= mMetrics.periodCw + 1 && mMetrics.periodRect && mMetrics.periodRect.right <= 375, JSON.stringify({ text: mMetrics.periodText, sw: mMetrics.periodSw, cw: mMetrics.periodCw, rect: mMetrics.periodRect }))
  check('手机端抄表时间控件默认今天且完整显示在视口内', mMetrics.readAtText.includes(today) && mMetrics.readAtSw <= mMetrics.readAtCw + 1 && mMetrics.readAtSpanSw <= mMetrics.readAtSpanCw + 1 && mMetrics.readAtRect && mMetrics.readAtRect.left >= 0 && mMetrics.readAtRect.right <= 375, JSON.stringify({ text: mMetrics.readAtText, sw: mMetrics.readAtSw, cw: mMetrics.readAtCw, spanSw: mMetrics.readAtSpanSw, spanCw: mMetrics.readAtSpanCw, rect: mMetrics.readAtRect }))
  await mobile.screenshot({ path: path.join(OUT, '03-quick-meter-mobile.png') })

  await mModal.getByRole('button', { name: '确定保存 2 间', exact: true }).click()
  await mobile.waitForFunction(() => !document.querySelector('.modal-panel'), null, { timeout: 15000 })
  const mB201 = await waitRecord(mobile, q, roomB201.id, (r) => r.water === 90)
  const mB202 = await waitRecord(mobile, q, roomB202.id, (r) => r.water === 91)
  check('手机端连续录入 2 间保存成功', mB201.water === 90 && mB202.water === 91, JSON.stringify([mB201, mB202]))

  check('浏览器全程无页面脚本异常', pageErrors.length === 0, pageErrors.join(' | '))
  console.log('QUICK_METER_E2E_PASS')
  allPassed = true
} finally {
  try { await desktopCtx?.close() } catch {}
  try { await mobileCtx?.close() } catch {}
  try { await browser?.close() } catch {}
  try { if (safe) await stopBrowser(safe, null) } catch {}
  if (ledgerId) {
    try {
      await api('DELETE', `/api/rental/ledgers/${ledgerId}?cascade=true`, undefined, token)
    } catch (error) {
      console.log('CLEANUP_FAILED', String(error).slice(0, 200))
    }
  }
}
if (allPassed) process.exit(0)
