// export-filters-e2e.mjs — 校验所有列表页「导出」严格按查询表单条件导出（2026-12-10 用户要求）。
//
// 口径：同一组筛选条件下，导出文件的数据行数必须与列表接口的 total 一致；
// 无匹配条件时必须两边都是 0，不能出现「列表 0 条、导出却有数据」。
// 纯接口校验，不需要浏览器，秒级完成。
import { check, login, getLedgerId, api, BASE } from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const run = Date.now().toString().slice(-8)
const community = '导出校验小区' + run
const tag = '导出校验' + run

const room = await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, {
  house_type: 'estate', community, room_no: 'EXP-' + run, building: '9栋', unit: '9单元', floor: '9', default_rent: 1000,
}, token)
const tenant = await api('POST', `/api/rental/tenants?ledger_id=${ledgerId}`, {
  room_id: room.id, name: '导出校验租户' + run, deposit: 0, create_first_bill: false, tags: [tag],
}, token)
const bill = await api('POST', `/api/rental/bills?ledger_id=${ledgerId}`, {
  room_id: room.id, period: '2026-09', room_no: room.room_no, rent: 1000, water_last: 0, water_now: 0, elec_last: 0, elec_now: 0, gas_last: 0, gas_now: 0,
}, token).catch(() => null)
await api('POST', `/api/rental/payments?ledger_id=${ledgerId}`, {
  bill_id: bill?.id || 0, amount: 100, note: '导出校验收款' + run, paid_at: '2026-09-10 10:00:00',
}, token).catch(() => null)

const enc = encodeURIComponent
async function exportRows(path) {
  const response = await fetch(BASE + path, { headers: { Authorization: 'Bearer ' + token } })
  if (!response.ok) throw new Error('export failed: ' + path + ' ' + response.status)
  const buf = Buffer.from(await response.arrayBuffer())
  if (buf.slice(0, 2).toString() === 'PK') {
    const { execSync } = await import('node:child_process')
    const fs = await import('node:fs')
    fs.writeFileSync('/tmp/_export_filters.xlsx', buf)
    const out = execSync("python3 -c \"import zipfile,re;s=zipfile.ZipFile('/tmp/_export_filters.xlsx').read('xl/worksheets/sheet1.xml').decode();print(len(re.findall(r'<row[^>]*>',s)))\"").toString().trim()
    return Number(out) - 1
  }
  const text = buf.toString('utf8').replace(/^\uFEFF/, '')
  return text.split(/\r?\n/).filter((line) => line.length > 0).length - 1
}

async function listTotal(path) {
  const data = await api('GET', path + (path.includes('?') ? '&' : '?') + 'page=1&pageSize=1', undefined, token)
  return Number(data.total)
}

const cases = [
  { name: '房源按小区', list: `/api/rental/rooms?ledger_id=${ledgerId}&community=${enc(community)}`, export: `/api/rental/rooms/export?ledger_id=${ledgerId}&community=${enc(community)}` },
  { name: '房源按楼栋', list: `/api/rental/rooms?ledger_id=${ledgerId}&building=${enc('9栋')}`, export: `/api/rental/rooms/export?ledger_id=${ledgerId}&building=${enc('9栋')}` },
  { name: '租户按标签', list: `/api/rental/tenants?ledger_id=${ledgerId}&tag=${enc(tag)}`, export: `/api/rental/tenants/export?ledger_id=${ledgerId}&tag=${enc(tag)}&columns=name,room` },
  { name: '租户按关键字', list: `/api/rental/tenants?ledger_id=${ledgerId}&keyword=${enc('导出校验租户' + run)}`, export: `/api/rental/tenants/export?ledger_id=${ledgerId}&keyword=${enc('导出校验租户' + run)}&columns=name` },
  { name: '账单按账期', list: `/api/rental/bills?ledger_id=${ledgerId}&period_from=2026-09&period_to=2026-09`, export: `/api/rental/export?ledger_id=${ledgerId}&period_from=2026-09&period_to=2026-09&format=xlsx` },
  { name: '收款按关键字', list: `/api/rental/payments?ledger_id=${ledgerId}&keyword=${enc('导出校验收款' + run)}`, export: `/api/rental/payments/export?ledger_id=${ledgerId}&keyword=${enc('导出校验收款' + run)}` },
  { name: '无匹配也应导出 0 条(房源)', list: `/api/rental/rooms?ledger_id=${ledgerId}&community=${enc('不存在的导出小区' + run)}`, export: `/api/rental/rooms/export?ledger_id=${ledgerId}&community=${enc('不存在的导出小区' + run)}` },
  { name: '无匹配也应导出 0 条(租户)', list: `/api/rental/tenants?ledger_id=${ledgerId}&keyword=${enc('不存在租户' + run)}`, export: `/api/rental/tenants/export?ledger_id=${ledgerId}&keyword=${enc('不存在租户' + run)}&columns=name` },
]

try {
  for (const item of cases) {
    const total = await listTotal(item.list)
    const rows = await exportRows(item.export)
    check(`${item.name}：导出与列表一致`, total === rows, `list=${total} export=${rows}`)
  }
  process.stdout.write('EXPORT_FILTERS_E2E_PASS\n')
} finally {
  if (tenant?.id) await api('DELETE', `/api/rental/tenants/${tenant.id}?ledger_id=${ledgerId}`, undefined, token).catch(() => {})
  if (bill?.id) await api('DELETE', `/api/rental/bills/${bill.id}?ledger_id=${ledgerId}`, undefined, token).catch(() => {})
  if (room?.id) await api('DELETE', `/api/rental/rooms/${room.id}?ledger_id=${ledgerId}`, undefined, token).catch(() => {})
}
