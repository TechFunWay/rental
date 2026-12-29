// utils/bill-template-defs.ts — 账单模板的字段目录、占位符协议与示例版式。
//
// 占位符协议（后端 server/rental/bill_template_sanitize.go、编辑器
// components/bill/BillRichEditor.vue 必须同步）：
//   <span class="bill-field" data-field="key" contenteditable="false">【标签】</span>
//   <div class="bill-table" data-field="items_table" contenteditable="false">【费用明细表】</div>
//
// 字段目录只管「有哪些字段、如何生成占位符」，不掺渲染与数据取值逻辑。
import type { Bill, PropertyMeta } from '../api/rental'

export interface BillTemplateItem {
  key: string
  name: string
  kind?: string
  amount: number
  detail?: string
  cycle?: string
  paid?: number
  arrears?: number
  receipt_hidden?: boolean
}

export interface BillTemplateContext {
  bill: Bill
  property: PropertyMeta
  items?: BillTemplateItem[]
}

export interface BillTemplateFieldDef {
  key: string
  label: string
  group: string
  hint: string
}

export const BILL_TEMPLATE_FIELD_GROUPS = [
  '抬头与编号',
  '账单基本信息',
  '房源与租户',
  '费用明细与押金',
  '水表读数与计费',
  '电表读数与计费',
  '燃气表读数与计费',
  '合计与收款',
  '备注与落款',
] as const

export const BILL_TEMPLATE_TABLE_FIELDS = ['items_table', 'items_detail_table', 'items_paid_table'] as const

export const BILL_TEMPLATE_FIELDS: BillTemplateFieldDef[] = [
  // 抬头与编号
  { key: 'property_name', label: '出租方/抬头', group: '抬头与编号', hint: '台账设置里的单据抬头名称' },
  { key: 'bill_title', label: '单据标题', group: '抬头与编号', hint: '固定文案：租金及费用收缴凭证' },
  { key: 'receipt_no', label: '单据编号', group: '抬头与编号', hint: '账单的单据编号' },
  { key: 'bill_id', label: '账单ID', group: '抬头与编号', hint: '系统内部账单编号' },
  { key: 'issue_date', label: '开票日期', group: '抬头与编号', hint: '打印时的当天日期' },

  // 账单基本信息
  { key: 'period', label: '账期', group: '账单基本信息', hint: '如 2026-12' },
  { key: 'period_label', label: '账期中文', group: '账单基本信息', hint: '如 2026 年 12 月' },
  { key: 'period_year', label: '账期年份', group: '账单基本信息', hint: '如 2026' },
  { key: 'period_month', label: '账期月份', group: '账单基本信息', hint: '如 12' },
  { key: 'coverage', label: '计租区间', group: '账单基本信息', hint: '如 2026-12-01 至 2026-12-31' },
  { key: 'read_at', label: '抄表日期', group: '账单基本信息', hint: '实际抄表/记读数日期（非录入时间）；未填显示 —' },
  { key: 'coverage_start', label: '计租开始日期', group: '账单基本信息', hint: '如 2026-12-01' },
  { key: 'coverage_end', label: '计租结束日期', group: '账单基本信息', hint: '如 2026-12-31' },
  { key: 'billing_months', label: '计费月数', group: '账单基本信息', hint: '本张账单覆盖的月数' },
  { key: 'bill_type', label: '账单周期类型', group: '账单基本信息', hint: '月账单 / 两月账单 / 季账单 / 半年账单 / 年账单' },
  { key: 'cycle', label: '缴费周期', group: '账单基本信息', hint: '月付 / 两月付 / 季付 / 半年付 / 年付' },
  { key: 'cycle_billing_text', label: '出账方式', group: '账单基本信息', hint: '按月出账 / 整单按缴费周期出账' },
  { key: 'calculation_mode_text', label: '计费方式', group: '账单基本信息', hint: '自动计费 / 按实际天数 / 按固定 30 天 / 手动金额' },
  { key: 'billing_anchor_day', label: '出账日锚点', group: '账单基本信息', hint: '如 1 日 / 15 日' },
  { key: 'bill_nature', label: '账单类型', group: '账单基本信息', hint: '普通账单 / 合并欠账订单 / 已转入自定义订单的来源单' },
  { key: 'issuer_name', label: '开单人', group: '账单基本信息', hint: '开票时快照的开单人' },

  // 房源与租户
  { key: 'room_label', label: '房源位置/房号', group: '房源与租户', hint: '开票快照的完整房源位置' },
  { key: 'room_no', label: '房号', group: '房源与租户', hint: '合同/房源上的房号' },
  { key: 'community', label: '小区', group: '房源与租户', hint: '房源所在小区' },
  { key: 'room_id', label: '房源ID', group: '房源与租户', hint: '系统内部房源编号' },
  { key: 'tenant_id', label: '租户ID', group: '房源与租户', hint: '系统内部租户编号' },
  { key: 'tenant_name', label: '租户', group: '房源与租户', hint: '租户姓名' },
  { key: 'tenant_phone', label: '租户电话', group: '房源与租户', hint: '首个居住人联系电话' },
  { key: 'resident_count', label: '居住人数', group: '房源与租户', hint: '账单居住人联系信息中的条数' },
  { key: 'tenant_contacts', label: '居住人联系信息', group: '房源与租户', hint: '多行：姓名、电话、脱敏证件号' },

  // 费用明细与押金
  { key: 'items_table', label: '费用明细表', group: '费用明细与押金', hint: '按账单实际项目自动生成整张明细表（项目、说明、金额）' },
  { key: 'items_detail_table', label: '费用明细表（分列读数）', group: '费用明细与押金', hint: '与系统默认收费单据同款明细表：项目、上月读数、本月读数、用量、单价、金额分列展示' },
  { key: 'items_paid_table', label: '费用明细表（含已收/欠缴）', group: '费用明细与押金', hint: '按费用项目列出应收、已收与欠缴，含合计行' },
  { key: 'items_text', label: '费用明细文字清单', group: '费用明细与押金', hint: '多行纯文本费用项目与金额，适合简洁版式' },
  { key: 'fee_items_count', label: '费用项目数', group: '费用明细与押金', hint: '账单明细中单列的费用项目数量' },
  { key: 'rent', label: '租金', group: '费用明细与押金', hint: '金额数字，不含 ￥' },
  { key: 'water_fee', label: '水费', group: '费用明细与押金', hint: '金额数字，不含 ￥' },
  { key: 'elec_fee', label: '电费', group: '费用明细与押金', hint: '金额数字，不含 ￥' },
  { key: 'gas_fee', label: '燃气费', group: '费用明细与押金', hint: '金额数字，不含 ￥' },
  { key: 'sanitation_fee', label: '卫生费', group: '费用明细与押金', hint: '金额数字，不含 ￥' },
  { key: 'management_fee', label: '管理费', group: '费用明细与押金', hint: '金额数字，不含 ￥' },
  { key: 'deposit_fee', label: '押金', group: '费用明细与押金', hint: '金额数字，不含 ￥' },
  { key: 'deposit_items_text', label: '押金明细', group: '费用明细与押金', hint: '多行押金项目、金额与备注' },
  { key: 'extra_amount', label: '其他费用', group: '费用明细与押金', hint: '自定义收费项目合计金额' },
  { key: 'extra_items_text', label: '自定义费用明细', group: '费用明细与押金', hint: '多行列出自定义收费项目与金额' },
  { key: 'excluded_fees_text', label: '不参与计费项目', group: '费用明细与押金', hint: '租户级勾选不参与计费的项目' },
  { key: 'disabled_fees_text', label: '已停用收费项目', group: '费用明细与押金', hint: '台账已停用、本期不计费的项目' },

  // 水表读数与计费
  { key: 'water_reading', label: '水表读数', group: '水表读数与计费', hint: '上次 → 本次读数；包月显示包月' },
  { key: 'water_last', label: '上次水表读数', group: '水表读数与计费', hint: '只输出数字' },
  { key: 'water_now', label: '本次水表读数', group: '水表读数与计费', hint: '只输出数字' },
  { key: 'water_usage', label: '水用量（吨）', group: '水表读数与计费', hint: '只输出数字；包月显示 —' },
  { key: 'water_price', label: '水价', group: '水表读数与计费', hint: '元/吨；包月为元/月' },
  { key: 'water_mode_text', label: '水费计费方式', group: '水表读数与计费', hint: '按吨（用量×单价）/ 包月 / 按金额' },
  { key: 'water_bill_amount', label: '水费按金额计费值', group: '水表读数与计费', hint: '按账单金额计费时显示金额，否则 —' },
  { key: 'water_calc', label: '水费计算过程', group: '水表读数与计费', hint: '如 30.00 吨 × 4.50 元/吨 = 135.00 元' },

  // 电表读数与计费
  { key: 'elec_reading', label: '电表读数', group: '电表读数与计费', hint: '上次 → 本次；峰谷分时分别列出' },
  { key: 'elec_last', label: '上次电表读数', group: '电表读数与计费', hint: '非峰谷时的上次读数，只输出数字' },
  { key: 'elec_now', label: '本次电表读数', group: '电表读数与计费', hint: '非峰谷时的本次读数，只输出数字' },
  { key: 'elec_usage', label: '电用量（度）', group: '电表读数与计费', hint: '只输出数字；峰谷分时输出峰+谷合计' },
  { key: 'elec_price', label: '电价', group: '电表读数与计费', hint: '元/度；峰谷分时展示峰/谷价' },
  { key: 'elec_mode_text', label: '电费计费方式', group: '电表读数与计费', hint: '按读数（用量×单价）/ 峰谷分时 / 按金额' },
  { key: 'elec_tou_text', label: '峰谷分时', group: '电表读数与计费', hint: '峰谷分时 / 单一电价' },
  { key: 'elec_peak_last', label: '上次峰读数', group: '电表读数与计费', hint: '仅峰谷分时，只输出数字' },
  { key: 'elec_peak_now', label: '本次峰读数', group: '电表读数与计费', hint: '仅峰谷分时，只输出数字' },
  { key: 'elec_peak_usage', label: '峰用量（度）', group: '电表读数与计费', hint: '仅峰谷分时，只输出数字' },
  { key: 'elec_peak_price', label: '峰电价', group: '电表读数与计费', hint: '元/度；仅峰谷分时' },
  { key: 'elec_peak_fee', label: '峰电费', group: '电表读数与计费', hint: '仅峰谷分时，金额数字' },
  { key: 'elec_valley_last', label: '上次谷读数', group: '电表读数与计费', hint: '仅峰谷分时，只输出数字' },
  { key: 'elec_valley_now', label: '本次谷读数', group: '电表读数与计费', hint: '仅峰谷分时，只输出数字' },
  { key: 'elec_valley_usage', label: '谷用量（度）', group: '电表读数与计费', hint: '仅峰谷分时，只输出数字' },
  { key: 'elec_valley_price', label: '谷电价', group: '电表读数与计费', hint: '元/度；仅峰谷分时' },
  { key: 'elec_valley_fee', label: '谷电费', group: '电表读数与计费', hint: '仅峰谷分时，金额数字' },
  { key: 'elec_bill_amount', label: '电费按金额计费值', group: '电表读数与计费', hint: '按账单金额计费时显示金额，否则 —' },
  { key: 'elec_calc', label: '电费计算过程', group: '电表读数与计费', hint: '按读数、峰谷分时或按金额的计费过程' },

  // 燃气表读数与计费
  { key: 'gas_reading', label: '燃气表读数', group: '燃气表读数与计费', hint: '上次 → 本次读数' },
  { key: 'gas_last', label: '上次燃气读数', group: '燃气表读数与计费', hint: '只输出数字' },
  { key: 'gas_now', label: '本次燃气读数', group: '燃气表读数与计费', hint: '只输出数字' },
  { key: 'gas_usage', label: '燃气用量（方）', group: '燃气表读数与计费', hint: '只输出数字' },
  { key: 'gas_price', label: '燃气价', group: '燃气表读数与计费', hint: '元/方' },
  { key: 'gas_mode_text', label: '燃气费计费方式', group: '燃气表读数与计费', hint: '按读数（用量×单价）/ 按金额' },
  { key: 'gas_bill_amount', label: '燃气费按金额计费值', group: '燃气表读数与计费', hint: '按账单金额计费时显示金额，否则 —' },
  { key: 'gas_calc', label: '燃气费计算过程', group: '燃气表读数与计费', hint: '如 5.00 方 × 3.50 元/方 = 17.50 元' },

  // 合计与收款
  { key: 'total_amount', label: '本期费用合计', group: '合计与收款', hint: '租金及其他费用合计（不含结转）' },
  { key: 'total_amount_upper', label: '本期费用合计大写', group: '合计与收款', hint: '如 壹仟陆佰捌拾贰元整' },
  { key: 'carry_in', label: '上期结转', group: '合计与收款', hint: '正数为少交、负数为多交' },
  { key: 'carry_in_text', label: '上期结转说明', group: '合计与收款', hint: '如 少交 100.00 元（结转本期）/ 无结转' },
  { key: 'payable', label: '本期应缴', group: '合计与收款', hint: '本期费用合计 + 上期结转' },
  { key: 'payable_upper', label: '应缴金额大写', group: '合计与收款', hint: '如 壹仟伍佰元整' },
  { key: 'paid_amount', label: '已收金额', group: '合计与收款', hint: '入账的已收合计' },
  { key: 'paid_amount_upper', label: '已收金额大写', group: '合计与收款', hint: '如 壹仟元整' },
  { key: 'actual_received', label: '实收金额', group: '合计与收款', hint: '扣掉抹零/少收后的实收' },
  { key: 'actual_received_upper', label: '实收金额大写', group: '合计与收款', hint: '如实收金额大写' },
  { key: 'actual_gap', label: '实收差额', group: '合计与收款', hint: '入账 − 实收的抹零/少收差额' },
  { key: 'arrears', label: '欠缴金额', group: '合计与收款', hint: '本期应缴 − 已收，未欠为 0.00' },
  { key: 'arrears_upper', label: '欠缴金额大写', group: '合计与收款', hint: '欠缴金额的大写' },
  { key: 'overpaid', label: '多收金额', group: '合计与收款', hint: '已收 − 本期应缴，大于 0 时显示' },
  { key: 'status_text', label: '缴费状态', group: '合计与收款', hint: '已缴清 / 部分已缴 / 未缴清' },
  { key: 'paid_date', label: '收款日期', group: '合计与收款', hint: '最近一次收款日期，未收为 —' },
  { key: 'paid_datetime', label: '收款时间', group: '合计与收款', hint: '最近一次收款日期与时分，未收为 —' },

  // 备注与落款
  { key: 'remark', label: '账单备注', group: '备注与落款', hint: '账单上填写的备注，可多行' },
  { key: 'statement', label: '书面声明', group: '备注与落款', hint: '账单级书面声明，可多行' },
  { key: 'property_contact', label: '联系电话', group: '备注与落款', hint: '台账设置里的联系电话' },
  { key: 'property_note', label: '房源/收据说明', group: '备注与落款', hint: '台账设置里的收据说明' },
  { key: 'signature', label: '收款确认签字栏', group: '备注与落款', hint: '收款确认（出租方签字）：＿＿＿＿＿＿' },
  { key: 'tenant_signature', label: '承租方签字栏', group: '备注与落款', hint: '承租方签字：＿＿＿＿＿＿' },
  { key: 'signature_date', label: '签字日期栏', group: '备注与落款', hint: '日期：＿＿＿＿年＿＿月＿＿日' },
]

const FIELD_LABEL: Record<string, string> = Object.fromEntries(BILL_TEMPLATE_FIELDS.map((f) => [f.key, f.label]))

/** 生成可插入编辑器的字段占位 HTML（Table 字段为块级 div）。 */
export function billFieldPlaceholderHTML(key: string): string {
  const label = FIELD_LABEL[key] || key
  if ((BILL_TEMPLATE_TABLE_FIELDS as readonly string[]).includes(key)) {
    return `<div class="bill-table" data-field="${key}" contenteditable="false">【${label}】</div>`
  }
  return `<span class="bill-field" data-field="${key}" contenteditable="false">【${label}】</span>`
}

/** 模板正文里已插入的字段占位数量（用于编辑器提示）。 */
export function countBillTemplatePlaceholders(content: string): number {
  try {
    const doc = new DOMParser().parseFromString(`<div id="root">${content || ''}</div>`, 'text/html')
    return doc.querySelectorAll('#root .bill-field[data-field], #root .bill-table[data-field]').length
  } catch {
    return 0
  }
}

/** 新建模板时预置的示例版式：可直接保存，也可在此基础上改字体/对齐/删减字段。 */
export const STARTER_BILL_TEMPLATE_CONTENT = [
  `<h2 style="text-align: center;">${billFieldPlaceholderHTML('property_name')}</h2>`,
  `<p style="text-align: center;">${billFieldPlaceholderHTML('bill_title')}</p>`,
  `<p style="text-align: right;">单据编号：${billFieldPlaceholderHTML('receipt_no')}　开票日期：${billFieldPlaceholderHTML('issue_date')}</p>`,
  `<p>房号：${billFieldPlaceholderHTML('room_label')}　租户：${billFieldPlaceholderHTML('tenant_name')}　账期：${billFieldPlaceholderHTML('period')}</p>`,
  `<p>计租区间：${billFieldPlaceholderHTML('coverage')}　缴费周期：${billFieldPlaceholderHTML('cycle')}　开单人：${billFieldPlaceholderHTML('issuer_name')}</p>`,
  billFieldPlaceholderHTML('items_table'),
  `<p style="text-align: right;">本期费用合计：￥${billFieldPlaceholderHTML('total_amount')}</p>`,
  `<p style="text-align: right; font-weight: bold;">本期应缴：￥${billFieldPlaceholderHTML('payable')}（大写：${billFieldPlaceholderHTML('payable_upper')}）</p>`,
  `<p style="text-align: right;">已收：￥${billFieldPlaceholderHTML('paid_amount')}　欠缴：￥${billFieldPlaceholderHTML('arrears')}　状态：${billFieldPlaceholderHTML('status_text')}</p>`,
  `<p>备注：${billFieldPlaceholderHTML('remark')}</p>`,
  `<p>${billFieldPlaceholderHTML('statement')}</p>`,
  `<p>联系电话：${billFieldPlaceholderHTML('property_contact')}　${billFieldPlaceholderHTML('signature')}</p>`,
].join('')


/** 判断模板正文是否为空：contenteditable 清空后常残留 <br>、&nbsp; 或零宽字符。 */
export function isBlankBillTemplateHTML(html: string): boolean {
  if (!html || !html.trim()) return true
  const doc = new DOMParser().parseFromString(`<div id="bill-template-blank-check">${html}</div>`, 'text/html')
  const root = doc.getElementById('bill-template-blank-check')
  if (!root) return true
  if (root.querySelector('.bill-field[data-field], .bill-table[data-field]')) return false
  return (root.textContent || '').replace(/[\u00a0\u200b]/g, ' ').trim() === ''
}
