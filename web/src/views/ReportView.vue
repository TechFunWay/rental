<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="统计报表" description="按账期区间查看明细：房号、租户、各项费用、交租时间与收款人；支持多维度汇总与筛选">
      <template #actions>
        <button type="button" class="btn-ghost" :disabled="loading || !report" @click="exportCsv">导出当前报表</button>
      </template>
    </PageHeader>

    <!-- 查询条件 -->
    <div class="surface rounded-2xl p-3 sm:p-5 space-y-3">
      <div class="grid grid-cols-2 gap-2.5 lg:grid-cols-4">
        <div>
          <label class="text-[11px] font-semibold text-muted-foreground block mb-1">开始账期</label>
          <DateField v-model="from" type="month" />
        </div>
        <div>
          <label class="text-[11px] font-semibold text-muted-foreground block mb-1">结束账期</label>
          <DateField v-model="to" type="month" />
        </div>
        <div>
          <label class="text-[11px] font-semibold text-muted-foreground block mb-1">缴费状态</label>
          <select v-model="status" class="input-field !py-2 text-base sm:text-sm" aria-label="缴费状态">
            <option value="">全部状态</option>
            <option value="unpaid">未缴纳</option>
            <option value="partial">部分已缴</option>
            <option value="paid">已缴清</option>
            <option value="arrears">欠缴（含部分）</option>
          </select>
        </div>
        <div>
          <label class="text-[11px] font-semibold text-muted-foreground block mb-1">费用项目</label>
          <select v-model="feeKey" class="input-field !py-2 text-base sm:text-sm" aria-label="费用项目">
            <option value="">全部费用项目</option>
            <option v-for="opt in feeFilterOptions" :key="opt.key" :value="opt.key">{{ opt.label }}</option>
          </select>
        </div>
        <div>
          <label class="text-[11px] font-semibold text-muted-foreground block mb-1">收款人</label>
          <select v-model="payee" class="input-field !py-2 text-base sm:text-sm" aria-label="收款人筛选">
            <option value="">全部收款人</option>
            <option v-for="name in payeeOptions" :key="name" :value="name">{{ name }}</option>
          </select>
        </div>
        <div class="col-span-2 lg:col-span-3">
          <label class="text-[11px] font-semibold text-muted-foreground block mb-1">关键词</label>
          <input v-model="keyword" class="input-field !py-2 text-base sm:text-sm" placeholder="搜索房号 / 租户 / 小区…" @keyup.enter="applyFilters" />
        </div>
        <div class="flex items-end">
          <button type="button" class="btn-brand !px-4 !py-2 text-sm w-full" :disabled="loading" @click="applyFilters">{{ loading ? '查询中…' : '查询' }}</button>
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-1.5">
        <span class="text-[11px] text-muted-foreground">快捷：</span>
        <button type="button" class="badge !px-2 !py-1 text-[11px] bg-muted text-muted-foreground hover:text-foreground" @click="applyPreset('month')">本月</button>
        <button type="button" class="badge !px-2 !py-1 text-[11px] bg-muted text-muted-foreground hover:text-foreground" @click="applyPreset('last')">上月</button>
        <button type="button" class="badge !px-2 !py-1 text-[11px] bg-muted text-muted-foreground hover:text-foreground" @click="applyPreset('quarter')">近 3 个月</button>
        <button type="button" class="badge !px-2 !py-1 text-[11px] bg-muted text-muted-foreground hover:text-foreground" @click="applyPreset('year')">今年</button>
        <button type="button" class="btn-ghost !px-3 !py-1.5 !text-xs ml-auto" @click="resetFilters">重置</button>
        <span class="w-full text-[11px] text-muted-foreground">按账单所属账期筛选；交租时间、收款人取该账单的有效收款（已撤回收款不算）。</span>
      </div>
      <p v-if="errorMsg" class="text-sm text-destructive" role="alert">{{ errorMsg }}</p>
    </div>

    <!-- 区间汇总 -->
    <div class="grid grid-cols-2 lg:grid-cols-5 gap-3">
      <div class="surface rounded-2xl p-3 lg:p-4 min-w-0">
        <div class="text-xs text-muted-foreground">账单数</div>
        <div class="mt-1 text-xl font-extrabold tabular-nums text-foreground">{{ summary.bill_count }}<span class="text-[11px] font-normal text-muted-foreground"> 张</span></div>
      </div>
      <div class="surface rounded-2xl p-3 lg:p-4 min-w-0">
        <div class="text-xs text-muted-foreground">本期费用</div>
        <div class="mt-1 text-xl font-extrabold tabular-nums text-foreground">{{ fmtMoney(summary.billed) }}</div>
      </div>
      <div class="surface rounded-2xl p-3 lg:p-4 min-w-0">
        <div class="text-xs text-muted-foreground">已收</div>
        <div class="mt-1 text-xl font-extrabold tabular-nums text-emerald-600 dark:text-emerald-400">{{ fmtMoney(summary.received) }}</div>
        <div class="text-[10px] text-muted-foreground">实收 {{ fmtMoney(summary.actual_received) }}</div>
      </div>
      <div class="surface rounded-2xl p-3 lg:p-4 min-w-0">
        <div class="text-xs text-muted-foreground">欠缴</div>
        <div class="mt-1 text-xl font-extrabold tabular-nums" :class="summary.arrears > 0 ? 'text-rose-500' : 'text-foreground'">{{ fmtMoney(summary.arrears) }}</div>
      </div>
      <div class="surface rounded-2xl p-3 lg:p-4 min-w-0">
        <div class="text-xs text-muted-foreground">收缴率</div>
        <div class="mt-1 text-xl font-extrabold tabular-nums text-foreground">{{ fmtMoney(summary.rate) }}%</div>
      </div>
    </div>

    <!-- 报表主体 -->
    <div class="surface rounded-2xl p-3 sm:p-5 space-y-3">
      <div class="flex flex-wrap items-center gap-1.5" role="tablist" aria-label="统计维度">
        <span class="text-xs font-semibold text-muted-foreground mr-1">统计维度</span>
        <button v-for="d in dimensions" :key="d.key" type="button" role="tab" :aria-selected="dimension === d.key"
          class="rounded-lg px-2.5 py-1.5 text-xs border transition-colors"
          :class="dimension === d.key ? 'border-brand-500 bg-brand-500/10 text-brand-700 dark:text-brand-200 font-semibold' : 'border-border text-muted-foreground hover:text-foreground'"
          @click="changeDimension(d.key)">{{ d.label }}</button>
      </div>
      <p class="text-[11px] leading-relaxed text-muted-foreground">{{ dimensionHint }}</p>
      <p v-if="report?.truncated" class="rounded-lg bg-amber-500/10 px-2.5 py-2 text-[11px] text-amber-700 dark:text-amber-300">结果超过 5000 条，只显示前 5000 条；请缩小账期范围或增加筛选条件。</p>

      <div v-if="loading" class="py-12 text-center text-sm text-muted-foreground">加载中…</div>
      <div v-else-if="!rows.length" class="py-12 text-center text-sm text-muted-foreground">该筛选条件下没有账单数据</div>
      <template v-else>
        <!-- 维度：明细 -->
        <template v-if="dimension === 'detail'">
          <TableScroll class="hidden md:block" label="统计报表明细横向滚动区域">
            <table class="w-full min-w-[1320px] text-xs border-collapse">
              <thead>
                <tr class="text-left text-muted-foreground border-b border-border bg-muted/40">
                  <th class="px-2 py-2 font-medium whitespace-nowrap">账期</th>
                  <th class="px-2 py-2 font-medium whitespace-nowrap">房号</th>
                  <th class="px-2 py-2 font-medium whitespace-nowrap">租户</th>
                  <th class="px-2 py-2 font-medium whitespace-nowrap">状态</th>
                  <th class="px-2 py-2 font-medium whitespace-nowrap">交租时间</th>
                  <th class="px-2 py-2 font-medium whitespace-nowrap">收款人</th>
                  <th class="px-2 py-2 font-medium text-right whitespace-nowrap">本期应缴</th>
                  <th class="px-2 py-2 font-medium text-right whitespace-nowrap">已收</th>
                  <th class="px-2 py-2 font-medium text-right whitespace-nowrap">欠缴</th>
                  <th class="px-2 py-2 font-medium text-right whitespace-nowrap">本期费用</th>
                  <th class="px-2 py-2 font-medium text-right whitespace-nowrap">上期结转</th>
                  <th v-for="c in feeColumns" :key="c.key" class="px-2 py-2 font-medium text-right whitespace-nowrap">{{ c.label }}</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr v-for="r in pagedDetail" :key="r.bill_id" class="hover:bg-muted/20">
                  <td class="px-2 py-2 whitespace-nowrap tabular-nums text-muted-foreground">{{ r.period }}</td>
                  <td class="px-2 py-2 whitespace-nowrap font-semibold text-foreground" :title="r.room_label">{{ r.room_no }}</td>
                  <td class="px-2 py-2 whitespace-nowrap max-w-[140px] truncate text-foreground" :title="r.tenant_name">{{ r.tenant_name || '—' }}</td>
                  <td class="px-2 py-2 whitespace-nowrap"><span class="badge !px-1.5 !py-0.5 text-[10px]" :class="statusClass(r.status)">{{ statusText(r.status) }}</span></td>
                  <td class="px-2 py-2 whitespace-nowrap tabular-nums text-muted-foreground" :title="paymentTitle(r)">{{ fmtDate(r.last_paid_at) }}</td>
                  <td class="px-2 py-2 whitespace-nowrap text-muted-foreground" :title="paymentTitle(r)">{{ r.payees.length ? r.payees.join('、') : (r.last_payee || '—') }}</td>
                  <td class="px-2 py-2 text-right tabular-nums whitespace-nowrap text-foreground">{{ fmtMoney(r.payable) }}</td>
                  <td class="px-2 py-2 text-right tabular-nums whitespace-nowrap text-emerald-600 dark:text-emerald-400">{{ fmtMoney(r.paid_amount) }}</td>
                  <td class="px-2 py-2 text-right tabular-nums whitespace-nowrap" :class="r.arrears > 0.004 ? 'text-rose-500 font-semibold' : 'text-muted-foreground'">{{ r.arrears > 0.004 ? fmtMoney(r.arrears) : '已结清' }}</td>
                  <td class="px-2 py-2 text-right tabular-nums whitespace-nowrap font-semibold text-foreground">{{ fmtMoney(r.total_amount) }}</td>
                  <td class="px-2 py-2 text-right tabular-nums whitespace-nowrap" :class="r.carry_in ? 'text-amber-600 dark:text-amber-300' : 'text-muted-foreground/50'">{{ r.carry_in ? fmtMoney(r.carry_in) : '—' }}</td>
                  <td v-for="c in feeColumns" :key="c.key" class="px-2 py-2 text-right tabular-nums whitespace-nowrap" :class="amountOf(r, c.key) ? 'text-foreground' : 'text-muted-foreground/50'">{{ amountOf(r, c.key) ? fmtMoney(amountOf(r, c.key)) : '—' }}</td>
                </tr>
              </tbody>
            </table>
          </TableScroll>

          <!-- 手机端：明细卡片 -->
          <div class="md:hidden space-y-2">
            <article v-for="r in pagedDetail" :key="r.bill_id" class="rounded-xl border border-border bg-surface/80 p-2.5 space-y-1.5">
              <div class="flex items-start justify-between gap-2">
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span class="text-sm font-semibold text-foreground">{{ r.room_no }}</span>
                    <span class="text-[11px] text-muted-foreground tabular-nums">{{ r.period }}</span>
                    <span class="badge !px-1.5 !py-0.5 text-[10px]" :class="statusClass(r.status)">{{ statusText(r.status) }}</span>
                  </div>
                  <div class="text-[11px] text-muted-foreground truncate">{{ r.tenant_name || '—' }}<span v-if="r.room_label && r.room_label !== r.room_no"> · {{ r.room_label }}</span></div>
                </div>
                <div class="text-right shrink-0">
                  <div class="text-sm font-bold tabular-nums text-foreground">{{ fmtMoney(r.payable) }}</div>
                  <div class="text-[10px] text-muted-foreground">本期应缴</div>
                </div>
              </div>
              <div class="grid grid-cols-3 gap-1.5 text-[11px] tabular-nums">
                <div class="rounded-md bg-muted/50 px-2 py-1"><div class="text-[10px] text-muted-foreground">本期费用</div>{{ fmtMoney(r.total_amount) }}</div>
                <div class="rounded-md bg-muted/50 px-2 py-1"><div class="text-[10px] text-muted-foreground">已收</div><span class="text-emerald-600 dark:text-emerald-400">{{ fmtMoney(r.paid_amount) }}</span></div>
                <div class="rounded-md bg-muted/50 px-2 py-1"><div class="text-[10px] text-muted-foreground">欠缴</div><span :class="r.arrears > 0.004 ? 'text-rose-500 font-semibold' : ''">{{ fmtMoney(r.arrears) }}</span></div>
              </div>
              <div class="flex flex-wrap gap-x-2 gap-y-0.5 text-[11px] text-muted-foreground tabular-nums">
                <span v-for="c in feeColumns" :key="c.key" :class="amountOf(r, c.key) ? 'text-foreground' : 'hidden'">{{ c.label }} {{ fmtMoney(amountOf(r, c.key)) }}</span>
                <span v-if="r.carry_in" class="text-amber-600 dark:text-amber-300">上期结转 {{ fmtMoney(r.carry_in) }}</span>
              </div>
              <div class="border-t border-border/60 pt-1.5 text-[11px] text-muted-foreground space-y-0.5">
                <div v-for="p in r.payments" :key="p.id" class="flex flex-wrap justify-between gap-x-2">
                  <span class="tabular-nums">{{ fmtDate(p.paid_at) }} · {{ p.payee || '未记录' }}</span>
                  <span class="tabular-nums text-foreground">{{ fmtMoney(p.amount) }} 元</span>
                </div>
                <div v-if="!r.payments.length">暂无收款</div>
              </div>
            </article>
          </div>
        </template>

        <!-- 维度：按账期 / 按房源 / 按租户 -->
        <template v-else-if="dimension === 'period' || dimension === 'room' || dimension === 'tenant'">
          <TableScroll class="hidden md:block" label="统计报表汇总横向滚动区域">
            <table class="w-full text-xs border-collapse">
              <thead>
                <tr class="text-left text-muted-foreground border-b border-border bg-muted/40">
                  <th class="px-3 py-2 font-medium">{{ groupColLabel }}</th>
                  <th class="px-3 py-2 font-medium text-right">账单数</th>
                  <th class="px-3 py-2 font-medium text-right">本期费用</th>
                  <th class="px-3 py-2 font-medium text-right">已收</th>
                  <th class="px-3 py-2 font-medium text-right">欠缴</th>
                  <th class="px-3 py-2 font-medium text-right">收缴率</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr v-for="g in pagedGroup" :key="g.key">
                  <td class="px-3 py-2 text-foreground">{{ g.label }}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{{ g.count }}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{{ fmtMoney(g.billed) }}</td>
                  <td class="px-3 py-2 text-right tabular-nums text-emerald-600 dark:text-emerald-400">{{ fmtMoney(g.received) }}</td>
                  <td class="px-3 py-2 text-right tabular-nums" :class="g.arrears > 0.004 ? 'text-rose-500 font-semibold' : 'text-muted-foreground'">{{ fmtMoney(g.arrears) }}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{{ fmtMoney(g.rate) }}%</td>
                </tr>
              </tbody>
            </table>
          </TableScroll>
          <div class="md:hidden space-y-1.5">
            <div v-for="g in pagedGroup" :key="g.key" class="rounded-xl border border-border bg-surface/80 p-2.5">
              <div class="flex items-center justify-between gap-2">
                <span class="text-sm font-semibold text-foreground break-all">{{ g.label }}</span>
                <span class="text-[11px] text-muted-foreground whitespace-nowrap">{{ g.count }} 张</span>
              </div>
              <div class="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] tabular-nums">
                <span class="text-muted-foreground">费用 {{ fmtMoney(g.billed) }}</span>
                <span class="text-emerald-600 dark:text-emerald-400">已收 {{ fmtMoney(g.received) }}</span>
                <span :class="g.arrears > 0.004 ? 'text-rose-500 font-semibold' : 'text-muted-foreground'">欠缴 {{ fmtMoney(g.arrears) }}</span>
                <span class="text-muted-foreground">收缴率 {{ fmtMoney(g.rate) }}%</span>
              </div>
            </div>
          </div>
        </template>

        <!-- 维度：按费用项目 -->
        <template v-else-if="dimension === 'fee'">
          <TableScroll class="hidden md:block" label="统计报表费用项目横向滚动区域">
            <table class="w-full text-xs border-collapse">
              <thead>
                <tr class="text-left text-muted-foreground border-b border-border bg-muted/40">
                  <th class="px-3 py-2 font-medium">费用项目</th>
                  <th class="px-3 py-2 font-medium text-right">金额（元）</th>
                  <th class="px-3 py-2 font-medium text-right">占本期费用</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr v-for="f in pagedFee" :key="f.name">
                  <td class="px-3 py-2 text-foreground">{{ f.name }}</td>
                  <td class="px-3 py-2 text-right tabular-nums" :class="f.amount < 0 ? 'text-rose-500' : ''">{{ fmtMoney(f.amount) }}</td>
                  <td class="px-3 py-2 text-right tabular-nums text-muted-foreground">{{ fmtMoney(f.share) }}%</td>
                </tr>
              </tbody>
            </table>
          </TableScroll>
          <div class="md:hidden space-y-1.5">
            <div v-for="f in pagedFee" :key="f.name" class="flex items-center justify-between gap-2 rounded-xl border border-border bg-surface/80 px-3 py-2 text-xs">
              <span class="text-foreground break-all">{{ f.name }}</span>
              <span class="tabular-nums text-right shrink-0" :class="f.amount < 0 ? 'text-rose-500' : ''">{{ fmtMoney(f.amount) }} 元<span class="text-[10px] text-muted-foreground"> · {{ fmtMoney(f.share) }}%</span></span>
            </div>
          </div>
        </template>

        <!-- 维度：按收款人 -->
        <template v-else>
          <TableScroll class="hidden md:block" label="统计报表收款人横向滚动区域">
            <table class="w-full text-xs border-collapse">
              <thead>
                <tr class="text-left text-muted-foreground border-b border-border bg-muted/40">
                  <th class="px-3 py-2 font-medium">收款人</th>
                  <th class="px-3 py-2 font-medium text-right">收款笔数</th>
                  <th class="px-3 py-2 font-medium text-right">入账金额（元）</th>
                  <th class="px-3 py-2 font-medium text-right">实收金额（元）</th>
                  <th class="px-3 py-2 font-medium whitespace-nowrap">最近收款时间</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr v-for="g in pagedPayee" :key="g.name">
                  <td class="px-3 py-2 text-foreground">{{ g.name }}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{{ g.count }}</td>
                  <td class="px-3 py-2 text-right tabular-nums text-emerald-600 dark:text-emerald-400">{{ fmtMoney(g.amount) }}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{{ fmtMoney(g.actual) }}</td>
                  <td class="px-3 py-2 whitespace-nowrap tabular-nums text-muted-foreground">{{ fmtDate(g.last_paid_at) }}</td>
                </tr>
              </tbody>
            </table>
          </TableScroll>
          <div class="md:hidden space-y-1.5">
            <div v-for="g in pagedPayee" :key="g.name" class="rounded-xl border border-border bg-surface/80 p-2.5">
              <div class="flex items-center justify-between gap-2">
                <span class="text-sm font-semibold text-foreground">{{ g.name }}</span>
                <span class="text-[11px] text-muted-foreground">{{ g.count }} 笔</span>
              </div>
              <div class="mt-1 text-[11px] tabular-nums text-muted-foreground">入账 {{ fmtMoney(g.amount) }} 元 · 实收 {{ fmtMoney(g.actual) }} 元 · 最近 {{ fmtDate(g.last_paid_at) }}</div>
            </div>
          </div>
        </template>

        <Pagination v-if="displayTotal > pageSize" :total="displayTotal" :page="page" :page-size="pageSize" @change="changePage" />
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { formatDateTime } from '../utils/datetime'
import { computed, onMounted, ref } from 'vue'
import PageHeader from '../components/PageHeader.vue'
import DateField from '../components/DateField.vue'
import Pagination from '../components/Pagination.vue'
import TableScroll from '../components/TableScroll.vue'
import { fmtMoney, getAnalyticsReport, type AnalyticsReportResponse, type AnalyticsReportRow } from '../api/rental'

type DimensionKey = 'detail' | 'period' | 'room' | 'tenant' | 'fee' | 'payee'
interface GroupRow { key: string; label: string; count: number; billed: number; received: number; arrears: number; rate: number }
interface FeeRow { name: string; amount: number; share: number }
interface PayeeRow { name: string; count: number; amount: number; actual: number; last_paid_at: string }

const dimensions: { key: DimensionKey; label: string }[] = [
  { key: 'detail', label: '明细' },
  { key: 'period', label: '按账期' },
  { key: 'room', label: '按房源' },
  { key: 'tenant', label: '按租户' },
  { key: 'fee', label: '按费用项目' },
  { key: 'payee', label: '按收款人' },
]

const feeColumns: { key: string; label: string }[] = [
  { key: 'rent', label: '租金' },
  { key: 'water_fee', label: '水费' },
  { key: 'elec_fee', label: '电费' },
  { key: 'gas_fee', label: '燃气费' },
  { key: 'sanitation_fee', label: '卫生费' },
  { key: 'management_fee', label: '管理费' },
  { key: 'deposit_fee', label: '押金' },
  { key: 'extra_amount', label: '其他费用' },
]
const feeFilterOptions = [
  { key: 'rent', label: '租金' }, { key: 'water', label: '水费' }, { key: 'elec', label: '电费' },
  { key: 'gas', label: '燃气费' }, { key: 'sanitation', label: '卫生费' }, { key: 'management', label: '管理费' },
  { key: 'deposit', label: '押金' }, { key: 'extra', label: '其他费用' },
]
const fallbackFeeLabels: Record<string, string> = {
  rent: '租金', water_fee: '水费', elec_fee: '电费', gas_fee: '燃气费',
  sanitation_fee: '卫生费', management_fee: '管理费', deposit_fee: '押金', extra_amount: '其他费用',
}

function monthNow(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}
function shiftMonth(period: string, delta: number): string {
  const [y, m] = period.split('-').map(Number)
  const d = new Date(y, (m || 1) - 1 + delta, 1)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

const from = ref(monthNow())
const to = ref(monthNow())
const status = ref('')
const feeKey = ref('')
const keyword = ref('')
const payee = ref('')
const dimension = ref<DimensionKey>('detail')
const report = ref<AnalyticsReportResponse | null>(null)
const loading = ref(false)
const errorMsg = ref('')
const page = ref(1)
const pageSize = 20

const rows = computed(() => report.value?.rows || [])
const summary = computed(() => report.value?.summary || { bill_count: 0, billed: 0, payable: 0, received: 0, actual_received: 0, arrears: 0, rate: 0 })
const payeeOptions = computed(() => {
  const list = [...(report.value?.payees || [])]
  if (payee.value && !list.includes(payee.value)) list.push(payee.value)
  return list
})
const groupColLabel = computed(() => dimension.value === 'period' ? '账期' : dimension.value === 'room' ? '房源' : '租户')
const dimensionHint = computed(() => ({
  detail: '明细：每张账单一行，列出状态、交租时间、收款人、已收/欠缴与各项费用。表格列较多时可左右滑动查看全部费用列。',
  period: '按账期汇总：每个账期的账单数、本期费用、已收、欠缴与收缴率。',
  room: '按房源汇总：每间房的账单数、本期费用、已收、欠缴与收缴率。',
  tenant: '按租户汇总：每位租户的账单数、本期费用、已收、欠缴与收缴率。',
  fee: '按费用项目汇总：汇总所选区间内全部账单明细的每个收费项目（含自定义项目与减项）。',
  payee: '按收款人汇总：只统计所选账单的有效收款（已撤回收款不算）。',
}[dimension.value]))

function amountOf(row: AnalyticsReportRow, key: string): number {
  return Number((row as unknown as Record<string, unknown>)[key] || 0)
}
function statusText(s: string): string {
  return s === 'paid' ? '已缴清' : s === 'partial' ? '部分已缴' : '未缴纳'
}
function statusClass(s: string): string {
  return s === 'paid'
    ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-300'
    : s === 'partial' ? 'bg-amber-500/10 text-amber-600 dark:text-amber-300'
    : 'bg-rose-500/10 text-rose-600 dark:text-rose-300'
}
function fmtDate(s: string | null | undefined): string {
  return formatDateTime(s, '—')
}
function paymentTitle(row: AnalyticsReportRow): string {
  if (!row.payments.length) return '暂无有效收款'
  return row.payments.map((p) => `${fmtDate(p.paid_at)} ${p.payee || '未记录'} ${fmtMoney(p.amount)} 元`).join('；')
}

const groupRows = computed<GroupRow[]>(() => {
  if (dimension.value !== 'period' && dimension.value !== 'room' && dimension.value !== 'tenant') return []
  const map = new Map<string, GroupRow>()
  for (const r of rows.value) {
    let key = ''; let label = ''
    if (dimension.value === 'period') { key = r.period; label = r.period }
    else if (dimension.value === 'room') { key = String(r.room_id); label = r.room_label || r.room_no }
    else { key = r.tenant_name || '未记录租户'; label = r.tenant_name || '未记录租户' }
    let g = map.get(key)
    if (!g) { g = { key, label, count: 0, billed: 0, received: 0, arrears: 0, rate: 0 }; map.set(key, g) }
    g.count += 1
    g.billed = Math.round((g.billed + r.total_amount) * 100) / 100
    g.received = Math.round((g.received + r.paid_amount) * 100) / 100
    g.arrears = Math.round((g.arrears + r.arrears) * 100) / 100
  }
  const list = [...map.values()]
  for (const g of list) g.rate = g.billed > 0 ? Math.round(g.received / g.billed * 10000) / 100 : 0
  if (dimension.value === 'period') return list.sort((a, b) => a.key.localeCompare(b.key))
  return list.sort((a, b) => b.billed - a.billed || a.label.localeCompare(b.label))
})

const feeRows = computed<FeeRow[]>(() => {
  if (dimension.value !== 'fee') return []
  const map = new Map<string, FeeRow>()
  for (const r of rows.value) {
    const items = r.fee_items && r.fee_items.length
      ? r.fee_items.map((it) => ({ name: it.name || it.key || '未命名', amount: Number(it.amount) || 0 }))
      : feeColumns.map((c) => ({ name: c.label, amount: amountOf(r, c.key) })).filter((it) => Math.abs(it.amount) > 0.0001)
    for (const it of items) {
      let g = map.get(it.name)
      if (!g) { g = { name: it.name, amount: 0, share: 0 }; map.set(it.name, g) }
      g.amount = Math.round((g.amount + it.amount) * 100) / 100
    }
  }
  const list = [...map.values()]
  for (const g of list) g.share = summary.value.billed > 0 ? Math.round(g.amount / summary.value.billed * 10000) / 100 : 0
  return list.sort((a, b) => Math.abs(b.amount) - Math.abs(a.amount) || a.name.localeCompare(b.name))
})

const payeeRows = computed<PayeeRow[]>(() => {
  if (dimension.value !== 'payee') return []
  const map = new Map<string, PayeeRow>()
  for (const r of rows.value) {
    for (const p of r.payments) {
      const name = p.payee || '未记录'
      let g = map.get(name)
      if (!g) { g = { name, count: 0, amount: 0, actual: 0, last_paid_at: '' }; map.set(name, g) }
      g.count += 1
      g.amount = Math.round((g.amount + p.amount) * 100) / 100
      g.actual = Math.round((g.actual + p.actual_amount) * 100) / 100
      if (!g.last_paid_at || p.paid_at > g.last_paid_at) g.last_paid_at = p.paid_at
    }
  }
  return [...map.values()].sort((a, b) => b.amount - a.amount || a.name.localeCompare(b.name))
})

const displayTotal = computed(() => {
  if (dimension.value === 'detail') return rows.value.length
  if (dimension.value === 'fee') return feeRows.value.length
  if (dimension.value === 'payee') return payeeRows.value.length
  return groupRows.value.length
})
const pageStart = computed(() => (page.value - 1) * pageSize)
const pageEnd = computed(() => pageStart.value + pageSize)
const pagedDetail = computed(() => rows.value.slice(pageStart.value, pageEnd.value))
const pagedGroup = computed(() => groupRows.value.slice(pageStart.value, pageEnd.value))
const pagedFee = computed(() => feeRows.value.slice(pageStart.value, pageEnd.value))
const pagedPayee = computed(() => payeeRows.value.slice(pageStart.value, pageEnd.value))

function changePage(next: number) { page.value = next }
function changeDimension(next: DimensionKey) { dimension.value = next; page.value = 1 }

async function load() {
  if (!from.value || !to.value) { errorMsg.value = '请选择开始和结束账期'; return }
  if (from.value > to.value) { errorMsg.value = '开始账期不能晚于结束账期'; return }
  loading.value = true
  errorMsg.value = ''
  try {
    const res = await getAnalyticsReport({
      period_from: from.value, period_to: to.value,
      status: status.value || undefined, keyword: keyword.value.trim() || undefined,
      fee_key: feeKey.value || undefined, payee: payee.value || undefined,
    })
    if (res.data?.code === 0) {
      report.value = res.data.data
      page.value = 1
    } else {
      errorMsg.value = res.data?.message || '查询失败'
    }
  } catch (e: unknown) {
    const message = (e as { response?: { data?: { message?: string } } })?.response?.data?.message
    errorMsg.value = message || '查询失败，请重试'
  } finally { loading.value = false }
}
function applyFilters() { void load() }
function resetFilters() {
  from.value = monthNow(); to.value = monthNow(); status.value = ''; feeKey.value = ''; keyword.value = ''; payee.value = ''
  dimension.value = 'detail'; page.value = 1; void load()
}
function applyPreset(kind: 'month' | 'last' | 'quarter' | 'year') {
  const now = monthNow()
  if (kind === 'month') { from.value = now; to.value = now }
  else if (kind === 'last') { const p = shiftMonth(now, -1); from.value = p; to.value = p }
  else if (kind === 'quarter') { from.value = shiftMonth(now, -2); to.value = now }
  else { from.value = now.slice(0, 4) + '-01'; to.value = now }
  page.value = 1; void load()
}

function csvCell(v: unknown): string {
  const s = String(v ?? '')
  return /[",\n]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s
}
function downloadCsv(lines: (string | number)[][]) {
  const csv = '\ufeff' + lines.map((r) => r.map(csvCell).join(',')).join('\r\n')
  const blob = new Blob([csv], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `租房管理-统计报表-${from.value}_${to.value}-${dimension.value}.csv`
  document.body.appendChild(a); a.click(); a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
function exportCsv() {
  if (!report.value) return
  if (dimension.value === 'detail') {
    downloadCsv([
      ['账期', '房号', '房源', '租户', ...feeColumns.map((c) => c.label), '本期费用', '上期结转', '本期应缴', '已收', '实收合计', '欠缴', '状态', '交租时间', '收款人'],
      ...rows.value.map((r) => [r.period, r.room_no, r.room_label, r.tenant_name, ...feeColumns.map((c) => amountOf(r, c.key)), r.total_amount, r.carry_in, r.payable, r.paid_amount, r.actual_received, r.arrears, statusText(r.status), fmtDate(r.last_paid_at), r.payees.join('、') || r.last_payee]),
    ])
  } else if (dimension.value === 'fee') {
    downloadCsv([['费用项目', '金额（元）', '占本期费用(%)'], ...feeRows.value.map((f) => [f.name, f.amount, f.share])])
  } else if (dimension.value === 'payee') {
    downloadCsv([['收款人', '收款笔数', '入账金额（元）', '实收金额（元）', '最近收款时间'], ...payeeRows.value.map((g) => [g.name, g.count, g.amount, g.actual, fmtDate(g.last_paid_at)])])
  } else {
    downloadCsv([[groupColLabel.value, '账单数', '本期费用', '已收', '欠缴', '收缴率(%)'], ...groupRows.value.map((g) => [g.label, g.count, g.billed, g.received, g.arrears, g.rate])])
  }
}

onMounted(load)
</script>
