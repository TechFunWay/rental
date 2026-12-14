<template>
  <div class="bill-pdf-document">
    <div class="pdf-title">
      <h1>{{ property.name || '租金收费单据' }}</h1>
      <p>{{ bill.period }} 租金及费用收缴凭证</p>
      <p>单据编号：{{ bill.receipt_no || '—' }}</p>
    </div>

    <div class="pdf-info">
      <div><span>房号</span><strong>{{ bill.room_label || bill.room_no || '—' }}</strong></div>
      <div><span>租户</span><strong>{{ bill.tenant_name || '—' }}</strong></div>
      <div><span>账期</span><strong>{{ bill.period }}</strong></div>
      <div><span>缴费周期</span><strong>{{ cycleText }}</strong></div>
      <div v-if="bill.issuer_name"><span>开单人</span><strong>{{ bill.issuer_name }}</strong></div>
      <div><span>开票日期</span><strong>{{ today }}</strong></div>
    </div>

    <div v-if="bill.tenant_contacts?.length" class="pdf-contacts">
      <div class="pdf-section-title">居住人联系信息</div>
      <div v-for="(contact, index) in bill.tenant_contacts" :key="index" class="pdf-contact-line">
        {{ contact.name || '—' }}<template v-if="contact.phone">　电话：{{ contact.phone }}</template><template v-if="contact.id_card_masked">　证件号：{{ contact.id_card_masked }}</template>
      </div>
    </div>

    <table class="pdf-table">
      <thead>
        <tr><th>项目</th><th>计费说明</th><th class="num">金额（元）</th></tr>
      </thead>
      <tbody>
        <tr v-for="item in items" :key="item.key">
          <td>{{ item.name }}</td>
          <td>{{ item.detail || '—' }}</td>
          <td class="num">{{ formatMoney(item.amount) }}</td>
        </tr>
      </tbody>
      <tfoot>
        <tr><td colspan="2">本期费用合计（含租金与其他费用）</td><td class="num">{{ formatMoney(bill.total_amount) }}</td></tr>
        <tr v-if="bill.carry_in"><td colspan="2">{{ bill.carry_in > 0 ? '加：上期少交结转' : '减：上期多交结转' }}</td><td class="num">{{ bill.carry_in > 0 ? '+' : '-' }}{{ formatMoney(Math.abs(bill.carry_in)) }}</td></tr>
        <tr><td colspan="2">本期应缴</td><td class="num">{{ formatMoney(payable) }}</td></tr>
        <tr><td colspan="2">已收金额</td><td class="num">{{ formatMoney(bill.paid_amount) }}</td></tr>
        <!-- 实收与差额（2026-12-14）：与 RentalReceipt 同规则，无差额不加行 -->
        <tr v-if="actualGap > 0"><td colspan="2">实收金额（较已收少 {{ formatMoney(actualGap) }}）</td><td class="num">{{ formatMoney(actualReceived) }}</td></tr>
        <tr><td colspan="2">欠缴金额</td><td class="num">{{ formatMoney(arrears) }}</td></tr>
      </tfoot>
    </table>

    <div class="pdf-notes">
      <p v-if="bill.remark">备注：{{ bill.remark }}</p>
      <p v-if="bill.statement">书面声明：{{ bill.statement }}</p>
      <p v-if="property.note">{{ property.note }}</p>
      <p>联系电话：{{ property.contact || '—' }}</p>
    </div>
    <div class="pdf-sign">收款确认（出租方签字）：＿＿＿＿＿＿</div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { actualGapOf, actualReceivedOf, payableOf, arrearsOf, type Bill, type PropertyMeta } from '../api/rental'
import { coveredMonths, cycleLabel } from '../utils/cycle'
import { formatMoney } from '../utils/meterDisplay'

const props = defineProps<{
  bill: Bill
  property: PropertyMeta
  items: { key: string; name: string; amount: number; detail: string }[]
}>()

const payable = computed(() => payableOf(props.bill))
const arrears = computed(() => arrearsOf(props.bill))
const actualGap = computed(() => actualGapOf(props.bill))
const actualReceived = computed(() => actualReceivedOf(props.bill))
const today = computed(() => new Date().toLocaleDateString('zh-CN'))
const cycleText = computed(() => {
  const months = coveredMonths(props.bill.period, props.bill.pay_cycle, props.bill.coverage_end, props.bill.coverage_start)
  return months > 1 ? cycleLabel(props.bill.pay_cycle) : '月付'
})
</script>

<style scoped>
.bill-pdf-document {
  width: 794px;
  min-height: 1123px;
  box-sizing: border-box;
  padding: 42px;
  background: #fff;
  color: #111827;
  font-family: Arial, "Microsoft YaHei", "PingFang SC", sans-serif;
  font-size: 14px;
  line-height: 1.6;
}
.pdf-title { text-align: center; border-bottom: 2px dashed #9ca3af; padding-bottom: 18px; margin-bottom: 22px; }
.pdf-title h1 { margin: 0 0 6px; font-size: 26px; font-weight: 700; }
.pdf-title p { margin: 2px 0; color: #4b5563; font-size: 12px; }
.pdf-info { display: grid; grid-template-columns: 1fr 1fr; gap: 6px 24px; margin-bottom: 22px; }
.pdf-info div { display: flex; gap: 12px; align-items: flex-start; min-width: 0; }
.pdf-info span { width: 70px; color: #6b7280; flex-shrink: 0; }
.pdf-info strong { font-weight: 600; min-width: 0; word-break: break-word; overflow-wrap: anywhere; }
.pdf-contacts { border: 1px solid #d1d5db; border-radius: 8px; padding: 12px; margin-bottom: 18px; }
.pdf-section-title { font-weight: 700; margin-bottom: 4px; }
.pdf-contact-line { color: #374151; font-size: 12px; }
.pdf-table { width: 100%; border-collapse: collapse; table-layout: fixed; margin: 8px 0 22px; }
.pdf-table th, .pdf-table td { border: 1px solid #d1d5db; padding: 8px 10px; vertical-align: top; word-break: break-word; }
.pdf-table th { background: #f3f4f6; text-align: left; font-weight: 600; }
.pdf-table th:first-child, .pdf-table td:first-child { width: 30%; }
.pdf-table th:last-child, .pdf-table td:last-child { width: 20%; }
.pdf-table .num { text-align: right; white-space: nowrap; font-variant-numeric: tabular-nums; }
.pdf-table tfoot td { font-weight: 600; }
.pdf-notes { color: #4b5563; font-size: 12px; }
.pdf-notes p { margin: 4px 0; white-space: pre-line; }
.pdf-sign { text-align: right; margin-top: 28px; color: #374151; font-size: 12px; }
</style>
