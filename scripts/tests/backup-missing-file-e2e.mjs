import { readdir, unlink } from 'node:fs/promises'
import path from 'node:path'
import {
  BASE, DATA_DIR, api, check, cleanupFixture, dismissOverlays, getLedgerId, getAppVersion, login,
  openAuthenticatedPage, startBrowser, stopBrowser, waitFor,
} from './e2e-helpers.mjs'

if (!DATA_DIR) throw new Error('RENTAL_E2E_DATA_DIR is required for backup missing-file coverage')

async function walk(directory) {
  const output = []
  for (const entry of await readdir(directory, { withFileTypes: true })) {
    const file = path.join(directory, entry.name)
    if (entry.isDirectory()) output.push(...await walk(file))
    else output.push(file)
  }
  return output
}

const token = await login()
const ledgerId = await getLedgerId(token)
const version = await getAppVersion()
const run = Date.now().toString().slice(-8)
const room = await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, {
  community: '备份验收', room_no: `BACKUP-${run}`, default_rent: 300, default_sanitation_fee: 10,
}, token)
const tenant = await api('POST', `/api/rental/tenants?ledger_id=${ledgerId}`, {
  room_id: room.id, name: `备份验收租户-${run}`, deposit: 300,
}, token)
let browser, cdp, session
const errors = []
try {
  const form = new FormData()
  form.append('files', new Blob(['%PDF-1.4 test contract'], { type: 'application/pdf' }), 'lease.pdf')
  const upload = await fetch(`${BASE}/api/rental/tenants/${tenant.id}/contracts`, {
    method: 'POST', headers: { Authorization: 'Bearer ' + token }, body: form,
  })
  if (!upload.ok) throw new Error('合同上传失败:' + await upload.text())
  const contractsDir = path.join(DATA_DIR, 'contracts')
  const contractFiles = (await walk(contractsDir)).filter((file) => file.toLowerCase().endsWith('.pdf'))
  check('合同附件已写入临时数据目录', contractFiles.length === 1, JSON.stringify(contractFiles))
  await unlink(contractFiles[0])

  const created = await api('POST', '/api/rental/backups/full', undefined, token)
  check('全盘备份记录缺失文件', created.missing_files === 1, JSON.stringify(created))
  const list = await api('GET', '/api/rental/backups/full', undefined, token)
  const item = (list.items || []).find((entry) => entry.name === created.name)
  check('备份列表标记缺失文件', item?.valid === true && item.missing_files === 1, JSON.stringify(item))

  ;({ browser, cdp } = await startBrowser())
  session = await openAuthenticatedPage(cdp, { token, ledgerId, route: '/admin/backups', version })
  cdp.on('Runtime.exceptionThrown', session, (params) => errors.push(String(params.exceptionDetails?.exception?.description || params.exceptionDetails?.text || 'unknown')))
  await waitFor(cdp, session, `document.body.innerText.includes(${JSON.stringify(created.name)}) && document.body.innerText.includes('1 个文件缺失')`, '备份缺失文件提示', 30000)
  await dismissOverlays(cdp, session)
  check('备份缺失文件场景无 JS 异常', errors.length === 0, errors.join(' | '))
  process.stdout.write('BACKUP_MISSING_FILE_E2E_PASS\n')
} catch (error) {
  process.stdout.write('BACKUP_MISSING_FILE_E2E_FAIL ' + (error.stack || error) + '\n')
  process.exitCode = 1
} finally {
  await cleanupFixture(token, ledgerId, { tenantIds: [tenant.id], roomIds: [room.id] })
  await stopBrowser(browser, cdp)
}
