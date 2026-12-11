// custom-order-pay-e2e.mjs — 合并欠账（自定义订单）收款必须走专用接口（2026-12-10 用户报「登记失败，请重试」）。
// 口径：普通 /bills/:id/pay 对自定义订单返回 400 且提示「使用合并欠账专用收款入口」；
// 专用 /custom-orders/:id/pay 正常收款并更新已收金额。锁死这条链路，防止前端又接错接口。
import { api, check, login, getLedgerId, BASE } from './e2e-helpers.mjs'

const token = await login()
const ledgerId = await getLedgerId(token)
const run = Date.now().toString().slice(-6)

const call = async (method, path, body) => {
  const headers = { Authorization: 'Bearer ' + token }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const response = await fetch(BASE + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) })
  return { status: response.status, json: await response.json().catch(() => null) }
}

const room = await api('POST', `/api/rental/rooms?ledger_id=${ledgerId}`, {
  house_type: 'estate', community: '收款回归小区' + run, room_no: 'PAYE2E-' + run, default_rent: 1000,
}, token)
await api('POST', `/api/rental/tenants?ledger_id=${ledgerId}`, {
  room_id: room.id, name: '收款回归租户' + run, deposit: 0, create_first_bill: false,
}, token)
const sourceIds = []
for (const period of ['2026-05', '2026-06']) {
  const bill = await api('POST', `/api/rental/bills?ledger_id=${ledgerId}`, {
    room_id: room.id, period, room_no: room.room_no, rent: 300,
    water_last: 0, water_now: 0, elec_last: 0, elec_now: 0, gas_last: 0, gas_now: 0,
  }, token)
  sourceIds.push(bill.id)
}
const orderRes = await call('POST', `/api/rental/custom-orders?ledger_id=${ledgerId}`, {
  room_id: room.id, period: '2026-08', coverage_start: '2026-08-01', coverage_end: '2026-08-31',
  title: '收款回归合并欠账', source_bill_ids: sourceIds, settled_amount: 0, note: '',
})
check('合并欠账创建成功', orderRes.status === 200 && orderRes.json?.code === 0, JSON.stringify(orderRes.json).slice(0, 160))
const orderId = orderRes.json?.data?.id
const detail = await call('GET', `/api/rental/bills/${orderId}?ledger_id=${ledgerId}`)
const items = (detail.json?.data?.items || []).map((it) => ({ key: it.key, name: it.name, amount: it.arrears })).filter((it) => it.amount > 0)
const amount = Math.round(items.reduce((sum, it) => sum + it.amount, 0) * 100) / 100
check('合并欠账明细带来源项', items.length === sourceIds.length && amount > 0, JSON.stringify({ items: items.length, amount }))

const wrong = await call('POST', `/api/rental/bills/${orderId}/pay?ledger_id=${ledgerId}`, { amount, note: '', items })
check('普通收款入口拒绝自定义订单（提示走专用入口）', wrong.status === 400 && String(wrong.json?.message || '').includes('合并欠账专用收款入口'), JSON.stringify(wrong.json))

const right = await call('POST', `/api/rental/custom-orders/${orderId}/pay?ledger_id=${ledgerId}`, { amount, note: '收款回归', items })
check('自定义订单专用收款成功', right.status === 200 && right.json?.code === 0, JSON.stringify(right.json).slice(0, 160))
const after = await call('GET', `/api/rental/bills/${orderId}?ledger_id=${ledgerId}`)
check('收款后已收金额更新', Math.abs((after.json?.data?.bill?.paid_amount || 0) - amount) < 0.01, String(after.json?.data?.bill?.paid_amount))

// 清理：删自定义订单（有收款则不允许，改为直接清理相关账单与房间）
await call('DELETE', `/api/rental/custom-orders/${orderId}?ledger_id=${ledgerId}`)
for (const id of [orderId, ...sourceIds]) await call('DELETE', `/api/rental/bills/${id}?ledger_id=${ledgerId}`)
await call('DELETE', `/api/rental/rooms/${room.id}?ledger_id=${ledgerId}`)
process.stdout.write('CUSTOM_ORDER_PAY_E2E_PASS\n')
