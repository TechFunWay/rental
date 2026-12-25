<template>
  <div class="page-container animate-fade-in space-y-3 sm:space-y-4">
    <PageHeader :title="pageTitle" description="租户资料、累计入住天数、每月账单、水电用量与交租记录一页看全">
      <template #actions>
        <RouterLink to="/admin/tenants" class="btn-ghost">← 返回租户列表</RouterLink>
        <RouterLink
          v-if="detail"
          :to="{ path: '/admin/bills', query: { keyword: detail.tenant.name } }"
          class="btn-brand"
        >查看全部账单</RouterLink>
      </template>
    </PageHeader>

    <div v-if="loading" class="surface rounded-2xl py-12 text-center text-sm text-muted-foreground">加载中…</div>

    <div v-else-if="errorMsg" class="surface rounded-2xl p-6 text-center space-y-3">
      <p class="text-sm text-destructive" role="alert">{{ errorMsg }}</p>
      <RouterLink to="/admin/tenants" class="btn-brand inline-flex">返回租户列表</RouterLink>
    </div>

    <template v-else-if="detail">
      <!-- 租户资料 -->
      <div class="surface rounded-2xl p-3 sm:p-5 space-y-3">
        <div class="flex flex-wrap items-start justify-between gap-2">
          <div class="flex items-center gap-2.5 min-w-0">
            <div class="w-9 h-9 sm:w-10 sm:h-10 rounded-full bg-brand-500/10 text-brand-600 dark:text-brand-300 flex items-center justify-center text-sm sm:text-base font-bold shrink-0">
              {{ (detail.tenant.name || '租').slice(0, 1) }}
            </div>
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-1.5">
                <h2 class="text-base sm:text-lg font-bold text-foreground break-words">{{ detail.tenant.name || '未命名租户' }}</h2>
                <span v-if="detail.tenant.active" class="badge bg-emerald-500/10 text-emerald-600 dark:text-emerald-300">在租</span>
                <span v-else class="badge bg-muted text-muted-foreground">已退租</span>
                <span v-for="tag in detail.tenant.tags || []" :key="tag" class="badge bg-brand-500/10 text-brand-600 dark:text-brand-300">{{ tag }}</span>
              </div>
              <div class="mt-0.5 text-xs text-muted-foreground break-words">{{ detail.tenant.room_label || detail.tenant.room_no || '未关联房源' }}</div>
            </div>
          </div>
          <div class="text-[11px] text-muted-foreground sm:text-right">
            累计入住 <span class="font-semibold text-foreground tabular-nums">{{ detail.stats.stay_days }}</span> 天
            <span v-if="detail.stats.stay_days >= 30">（约 {{ stayMonths }} 个月）</span>
          </div>
        </div>

        <div class="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-x-3 gap-y-2 text-xs">
          <div class="min-w-0">
            <div class="text-[11px] text-muted-foreground">电话</div>
            <div class="mt-0.5 text-foreground tabular-nums break-words">{{ detail.tenant.phone || '—' }}</div>
          </div>
          <div class="min-w-0">
            <div class="text-[11px] text-muted-foreground">入住日期</div>
            <div class="mt-0.5 text-foreground tabular-nums">{{ detail.tenant.move_in_date || '—' }}</div>
          </div>
          <div class="min-w-0">
            <div class="text-[11px] text-muted-foreground">租约到期</div>
            <div class="mt-0.5 text-foreground tabular-nums">{{ detail.tenant.lease_end_date || '—' }}</div>
          </div>
          <div class="min-w-0">
            <div class="text-[11px] text-muted-foreground">退租日期</div>
            <div class="mt-0.5 text-foreground tabular-nums">{{ detail.tenant.move_out_date || '—' }}</div>
          </div>
          <div class="min-w-0">
            <div class="text-[11px] text-muted-foreground">押金</div>
            <div class="mt-0.5 text-foreground tabular-nums">{{ detail.tenant.deposit ? `${fmtMoney(detail.tenant.deposit)} 元` : '—' }}</div>
          </div>
          <div class="min-w-0">
            <div class="text-[11px] text-muted-foreground">账单账期</div>
            <div class="mt-0.5 text-foreground tabular-nums">{{ periodRangeText }}</div>
          </div>
        </div>
        <div v-if="detail.tenant.notes" class="rounded-lg bg-muted/40 px-2.5 py-2 text-[11px] leading-5 text-muted-foreground break-words">
          备注：{{ detail.tenant.notes }}
        </div>
      </div>

      <!-- 汇总统计 -->
      <div class="grid grid-cols-2 lg:grid-cols-3 xl:grid-cols-6 gap-2.5 sm:gap-3">
        <div class="surface rounded-2xl p-3 sm:p-4 min-w-0">
          <div class="text-[11px] sm:text-xs text-muted-foreground">累计入住</div>
          <div class="mt-1 text-lg sm:text-xl font-extrabold tabular-nums text-foreground">{{ detail.stats.stay_days }}<span class="text-[11px] font-normal text-muted-foreground"> 天</span></div>
          <div class="mt-0.5 text-[10px] sm:text-[11px] text-muted-foreground">{{ detail.stats.stay_ongoing ? '在租中，算到今天' : '已退租，算到退租日' }}</div>
        </div>
        <div class="surface rounded-2xl p-3 sm:p-4 min-w-0">
          <div class="text-[11px] sm:text-xs text-muted-foreground">账单笔数</div>
          <div class="mt-1 text-lg sm:text-xl font-extrabold tabular-nums text-foreground">{{ detail.stats.bill_count }}<span class="text-[11px] font-normal text-muted-foreground"> 张</span></div>
          <div class="mt-0.5 text-[10px] sm:text-[11px] text-muted-foreground">已缴清 {{ detail.stats.paid_bill_count }} · 未结清 {{ detail.stats.unpaid_bill_count }}</div>
        </div>
        <div class="surface rounded-2xl p-3 sm:p-4 min-w-0">
          <div class="text-[11px] sm:text-xs text-muted-foreground">累计应缴</div>
          <div class="mt-1 text-lg sm:text-xl font-extrabold tabular-nums text-foreground break-words">¥{{ fmtMoney(detail.stats.payable_total) }}</div>
          <div class="mt-0.5 text-[10px] sm:text-[11px] text-muted-foreground">本期费用合计 ¥{{ fmtMoney(detail.stats.billed_total) }}</div>
        </div>
        <div class="surface rounded-2xl p-3 sm:p-4 min-w-0">
          <div class="text-[11px] sm:text-xs text-muted-foreground">已收金额</div>
          <div class="mt-1 text-lg sm:text-xl font-extrabold tabular-nums text-emerald-600 dark:text-emerald-400 break-words">¥{{ fmtMoney(detail.stats.paid_total) }}</div>
          <div class="mt-0.5 text-[10px] sm:text-[11px] text-muted-foreground">实收 ¥{{ fmtMoney(detail.stats.actual_received) }} · 收缴率 {{ detail.stats.paid_rate }}%</div>
        </div>
        <div class="surface rounded-2xl p-3 sm:p-4 min-w-0">
          <div class="text-[11px] sm:text-xs text-muted-foreground">累计欠缴</div>
          <div class="mt-1 text-lg sm:text-xl font-extrabold tabular-nums break-words" :class="detail.stats.arrears_total > 0 ? 'text-rose-500' : 'text-foreground'">¥{{ fmtMoney(detail.stats.arrears_total) }}</div>
          <div class="mt-0.5 text-[10px] sm:text-[11px] text-muted-foreground">{{ detail.stats.arrears_total > 0 ? `${detail.stats.unpaid_bill_count} 张账单未结清` : '账单已结清' }}</div>
        </div>
        <div class="surface rounded-2xl p-3 sm:p-4 min-w-0">
          <div class="text-[11px] sm:text-xs text-muted-foreground">交租记录</div>
          <div class="mt-1 text-lg sm:text-xl font-extrabold tabular-nums text-foreground">{{ detail.stats.payment_count }}<span class="text-[11px] font-normal text-muted-foreground"> 笔</span></div>
          <div class="mt-0.5 text-[10px] sm:text-[11px] text-muted-foreground break-words">最近交租 {{ fmtDateTime(detail.stats.last_paid_at) }}</div>
        </div>
      </div>

      <!-- 水电使用情况 -->
      <div class="surface rounded-2xl p-3 sm:p-5 space-y-3">
        <div class="flex flex-wrap items-baseline justify-between gap-1">
          <h3 class="text-sm sm:text-base font-bold text-foreground">水电使用情况</h3>
          <span class="text-[11px] text-muted-foreground">按账单抄表读数汇总（换表回退按 0 计）</span>
        </div>
        <div class="grid grid-cols-3 gap-2 sm:gap-3">
          <div v-for="u in utilityTiles" :key="u.key" class="rounded-xl border border-border bg-muted/20 p-2.5 sm:p-3 min-w-0">
            <div class="flex items-center justify-between gap-1 text-[11px] sm:text-xs">
              <span class="font-semibold text-foreground">{{ u.label }}</span>
              <span class="text-muted-foreground tabular-nums">¥{{ fmtMoney(u.fee) }}</span>
            </div>
            <div class="mt-1 text-[13px] sm:text-xl font-extrabold tabular-nums text-foreground leading-tight break-words">{{ fmtNum(u.usage) }}<span class="ml-0.5 text-[10px] sm:text-[11px] font-normal text-muted-foreground">{{ u.unit }}</span></div>
            <template v-if="trendMonths.length">
              <div class="mt-2 hidden sm:flex items-end gap-1 h-9" aria-hidden="true">
                <div
                  v-for="m in trendMonths"
                  :key="`${u.key}-${m.bill_id}`"
                  class="flex-1 rounded-t"
                  :class="u.barClass"
                  :style="{ height: barHeight(m[u.usageKey], trendMax[u.key]) + 'px' }"
                  :title="`${m.period} · ${fmtNum(m[u.usageKey])} ${u.unit}`"
                ></div>
              </div>
              <div class="mt-1 text-[10px] text-muted-foreground">近 {{ trendMonths.length }} 个月用量</div>
            </template>
            <div v-else class="mt-1 text-[10px] text-muted-foreground">暂无账单用量</div>
          </div>
        </div>
      </div>

      <!-- 每月账单 -->
      <div class="surface rounded-2xl p-3 sm:p-5 space-y-3">
        <div class="flex flex-wrap items-baseline justify-between gap-1">
          <h3 class="text-sm sm:text-base font-bold text-foreground">每月账单情况</h3>
          <span class="text-[11px] text-muted-foreground">共 {{ monthly.length }} 个月 · 按账期倒序</span>
        </div>
        <p v-if="truncationNotice" class="rounded-lg bg-amber-500/10 px-2.5 py-2 text-[11px] text-amber-700 dark:text-amber-300">
          {{ truncationNotice }}
        </p>

        <div v-if="monthly.length === 0" class="rounded-xl border border-dashed border-border py-8 text-center text-sm text-muted-foreground">
          暂无账单记录
        </div>
        <template v-else>
          <!-- 桌面表格 -->
          <TableScroll class="hidden md:block" label="租户每月账单横向滚动区域">
            <table class="w-full text-sm min-w-[1040px]" data-testid="monthly-table">
              <thead>
                <tr class="text-left text-muted-foreground border-b border-border">
                  <th class="py-2 pr-3 font-medium whitespace-nowrap">账期</th>
                  <th class="py-2 px-2 font-medium whitespace-nowrap">状态</th>
                  <th class="py-2 px-2 font-medium whitespace-nowrap text-right">应缴</th>
                  <th class="py-2 px-2 font-medium whitespace-nowrap text-right">已收</th>
                  <th class="py-2 px-2 font-medium whitespace-nowrap text-right">欠缴</th>
                  <th class="py-2 px-2 font-medium whitespace-nowrap text-right">水（吨）</th>
                  <th class="py-2 px-2 font-medium whitespace-nowrap text-right">电（度）</th>
                  <th class="py-2 px-2 font-medium whitespace-nowrap text-right">燃气（方）</th>
                  <th class="py-2 px-2 font-medium whitespace-nowrap">交租时间</th>
                  <th class="py-2 px-2 font-medium whitespace-nowrap">收款人</th>
                  <th class="py-2 pl-2 font-medium whitespace-nowrap">账单</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr v-for="m in visibleMonthly" :key="m.bill_id" class="hover:bg-muted/30 transition-colors">
                  <td class="py-2.5 pr-3 whitespace-nowrap">
                    <div class="font-semibold text-foreground tabular-nums">{{ m.period }}</div>
                    <div v-if="m.coverage_start || m.coverage_end" class="text-[10px] text-muted-foreground tabular-nums">{{ coverageText(m) }}</div>
                  </td>
                  <td class="py-2.5 px-2 whitespace-nowrap">
                    <span class="badge" :class="statusClass(m.status)">{{ statusLabel(m.status) }}</span>
                  </td>
                  <td class="py-2.5 px-2 text-right tabular-nums whitespace-nowrap">{{ fmtMoney(m.payable) }}</td>
                  <td class="py-2.5 px-2 text-right tabular-nums whitespace-nowrap text-emerald-600 dark:text-emerald-400">{{ fmtMoney(m.paid_amount) }}</td>
                  <td class="py-2.5 px-2 text-right tabular-nums whitespace-nowrap" :class="m.arrears > 0 ? 'text-rose-500 font-semibold' : 'text-muted-foreground'">{{ fmtMoney(m.arrears) }}</td>
                  <td class="py-2.5 px-2 text-right tabular-nums whitespace-nowrap">{{ fmtNum(m.water_usage) }}</td>
                  <td class="py-2.5 px-2 text-right tabular-nums whitespace-nowrap">{{ fmtNum(m.elec_usage) }}</td>
                  <td class="py-2.5 px-2 text-right tabular-nums whitespace-nowrap">{{ fmtNum(m.gas_usage) }}</td>
                  <td class="py-2.5 px-2 text-xs text-muted-foreground tabular-nums whitespace-nowrap">{{ fmtDateTime(m.paid_at) }}</td>
                  <td class="py-2.5 px-2 text-xs text-muted-foreground whitespace-nowrap">{{ m.payees.length ? m.payees.join('、') : '—' }}</td>
                  <td class="py-2.5 pl-2 whitespace-nowrap">
                    <RouterLink :to="billLink(m.period)" class="text-brand-600 dark:text-brand-300 hover:underline">查看</RouterLink>
                  </td>
                </tr>
              </tbody>
            </table>
          </TableScroll>

          <!-- 手机卡片 -->
          <div class="md:hidden space-y-1.5" data-testid="monthly-cards">
            <div v-for="m in visibleMonthly" :key="`m-${m.bill_id}`" class="rounded-xl border border-border bg-surface/80 px-3 py-2.5 space-y-1.5">
              <div class="flex items-start justify-between gap-2">
                <div class="min-w-0">
                  <div class="text-sm font-semibold text-foreground tabular-nums">{{ m.period }}</div>
                  <div v-if="m.coverage_start || m.coverage_end" class="text-[10px] text-muted-foreground tabular-nums">{{ coverageText(m) }}</div>
                </div>
                <span class="badge shrink-0" :class="statusClass(m.status)">{{ statusLabel(m.status) }}</span>
              </div>
              <div class="flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] tabular-nums">
                <span class="text-muted-foreground">应缴 <span class="font-semibold text-foreground">{{ fmtMoney(m.payable) }}</span></span>
                <span class="text-muted-foreground">已收 <span class="font-semibold text-emerald-600 dark:text-emerald-400">{{ fmtMoney(m.paid_amount) }}</span></span>
                <span v-if="m.arrears > 0" class="text-muted-foreground">欠缴 <span class="font-semibold text-rose-500">{{ fmtMoney(m.arrears) }}</span></span>
              </div>
              <div class="text-[11px] text-muted-foreground tabular-nums break-words">
                水 {{ fmtNum(m.water_usage) }} 吨 · 电 {{ fmtNum(m.elec_usage) }} 度 · 燃气 {{ fmtNum(m.gas_usage) }} 方
              </div>
              <div class="flex items-center justify-between gap-2 text-[11px]">
                <span class="min-w-0 text-muted-foreground tabular-nums break-words">
                  交租 {{ fmtDateTime(m.paid_at) }}<template v-if="m.payees.length"> · {{ m.payees.join('、') }}</template>
                </span>
                <RouterLink :to="billLink(m.period)" class="shrink-0 text-brand-600 dark:text-brand-300">查看账单 ›</RouterLink>
              </div>
            </div>
          </div>

          <button
            v-if="monthly.length > defaultShowCount"
            type="button"
            class="btn-ghost !py-1.5 !text-xs w-full sm:w-auto"
            @click="showAllMonthly = !showAllMonthly"
          >{{ showAllMonthly ? '收起账单' : `展开全部 ${monthly.length} 个月` }}</button>
        </template>
      </div>

      <!-- 交租记录 -->
      <div class="surface rounded-2xl p-3 sm:p-5 space-y-3">
        <div class="flex flex-wrap items-baseline justify-between gap-1">
          <h3 class="text-sm sm:text-base font-bold text-foreground">交租记录</h3>
          <span class="text-[11px] text-muted-foreground">共 {{ payments.length }} 笔有效收款 · 已撤回收款不计入</span>
        </div>
        <div v-if="payments.length === 0" class="rounded-xl border border-dashed border-border py-8 text-center text-sm text-muted-foreground">
          暂无交租记录
        </div>
        <template v-else>
          <div class="divide-y divide-border rounded-xl border border-border overflow-hidden" data-testid="payments-list">
            <div v-for="p in visiblePayments" :key="p.id" class="px-3 py-2.5 flex items-start justify-between gap-3">
              <div class="min-w-0 space-y-1">
                <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <span class="text-sm font-bold text-foreground tabular-nums">{{ fmtMoney(p.actual_amount) }} 元</span>
                  <span v-if="Math.abs(p.actual_amount - p.amount) > 0.004" class="text-[11px] text-muted-foreground line-through tabular-nums">{{ fmtMoney(p.amount) }}</span>
                  <span v-if="p.period" class="badge bg-brand-500/10 text-brand-600 dark:text-brand-300">{{ p.period }}</span>
                  <span class="text-[11px] text-muted-foreground">{{ p.pay_method_label }}</span>
                </div>
                <div class="text-[11px] text-muted-foreground tabular-nums break-words">
                  {{ fmtDateTime(p.paid_at) }} · 收款人 {{ p.payee || '未记录' }}<template v-if="p.note"> · {{ p.note }}</template>
                </div>
              </div>
              <RouterLink v-if="p.period" :to="billLink(p.period)" class="shrink-0 text-[11px] text-brand-600 dark:text-brand-300 hover:underline">查看账单 ›</RouterLink>
            </div>
          </div>
          <button
            v-if="payments.length > defaultShowCount"
            type="button"
            class="btn-ghost !py-1.5 !text-xs w-full sm:w-auto"
            @click="showAllPayments = !showAllPayments"
          >{{ showAllPayments ? '收起交租记录' : `展开全部 ${payments.length} 笔` }}</button>
        </template>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import PageHeader from '../components/PageHeader.vue'
import TableScroll from '../components/TableScroll.vue'
import { fmtMoney, getTenantOverview, type TenantOverviewData, type TenantOverviewMonth } from '../api/rental'

const defaultShowCount = 12
const route = useRoute()
const loading = ref(true)
const errorMsg = ref('')
const detail = ref<TenantOverviewData | null>(null)
const showAllMonthly = ref(false)
const showAllPayments = ref(false)

const pageTitle = computed(() => {
  const name = detail.value?.tenant.name
  return name ? `租户详情 · ${name}` : '租户详情'
})
const monthly = computed(() => detail.value?.monthly || [])
const payments = computed(() => detail.value?.payments || [])
const visibleMonthly = computed(() => (showAllMonthly.value ? monthly.value : monthly.value.slice(0, defaultShowCount)))
const visiblePayments = computed(() => (showAllPayments.value ? payments.value : payments.value.slice(0, defaultShowCount)))
const truncationNotice = computed(() => {
  const d = detail.value
  if (!d) return ''
  if (d.truncated_bills && d.truncated_payments) {
    return '历史记录较多：本页统计仅基于最近 1000 张账单与最近 1000 笔有效收款，更早的记录请到账单列表按账期查询。'
  }
  if (d.truncated_bills) {
    return '该租户账单超过 1000 张：本页统计与每月账单仅基于最近 1000 张，更早的记录请到账单列表查询。'
  }
  if (d.truncated_payments) {
    return '该租户有效收款超过 1000 笔：交租记录仅展示最近 1000 笔，实收合计也仅基于这些收款。'
  }
  return ''
})
const stayMonths = computed(() => {
  const days = detail.value?.stats.stay_days || 0
  return (days / 30).toFixed(1)
})
const periodRangeText = computed(() => {
  const s = detail.value?.stats
  if (!s || !s.first_period) return '暂无账单'
  if (s.first_period === s.last_period) return s.first_period
  return `${s.first_period} ~ ${s.last_period}`
})

const utilityTiles = computed(() => {
  const s = detail.value?.stats
  if (!s) return []
  return [
    { key: 'water', label: '水', unit: '吨', usage: s.water_usage, fee: s.water_fee, usageKey: 'water_usage' as const, barClass: 'bg-sky-500/55' },
    { key: 'elec', label: '电', unit: '度', usage: s.elec_usage, fee: s.elec_fee, usageKey: 'elec_usage' as const, barClass: 'bg-amber-500/60' },
    { key: 'gas', label: '燃气', unit: '方', usage: s.gas_usage, fee: s.gas_fee, usageKey: 'gas_usage' as const, barClass: 'bg-emerald-500/55' },
  ] as const
})
const trendMonths = computed(() => [...monthly.value].slice(0, 12).reverse())
const trendMax = computed(() => {
  const pick = (key: 'water_usage' | 'elec_usage' | 'gas_usage') => Math.max(1, ...trendMonths.value.map((m) => Number(m[key] || 0)))
  return { water: pick('water_usage'), elec: pick('elec_usage'), gas: pick('gas_usage') }
})

function barHeight(value: number, max: number) {
  const v = Number(value || 0)
  if (!(v > 0)) return 3
  return Math.max(3, Math.round((v / max) * 36))
}

function fmtNum(v: number | undefined | null) {
  const n = Number(v || 0)
  if (!Number.isFinite(n)) return '0'
  return n.toLocaleString('zh-CN', { maximumFractionDigits: 2 })
}

function fmtDateTime(v?: string | null) {
  if (!v) return '—'
  const d = new Date(v)
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 1900) return '—'
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function statusLabel(status: string) {
  if (status === 'paid') return '已缴清'
  if (status === 'partial') return '部分已缴'
  if (status === 'unpaid') return '未缴纳'
  return status || '—'
}
function statusClass(status: string) {
  if (status === 'paid') return 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-300'
  if (status === 'partial') return 'bg-amber-500/10 text-amber-700 dark:text-amber-300'
  return 'bg-rose-500/10 text-rose-600 dark:text-rose-300'
}
function coverageText(m: TenantOverviewMonth) {
  if (!m.coverage_start && !m.coverage_end) return ''
  if (m.coverage_start && m.coverage_end) return `${m.coverage_start} ~ ${m.coverage_end}`
  return m.coverage_start || m.coverage_end
}
function billLink(period: string) {
  const roomNo = detail.value?.tenant.room_no || ''
  return {
    path: '/admin/bills',
    query: {
      period_from: period,
      period_to: period,
      ...(roomNo ? { keyword: roomNo } : {}),
    },
  }
}

async function load() {
  const id = Number(route.params.id)
  if (!Number.isInteger(id) || id <= 0) {
    errorMsg.value = '无效的租户编号'
    loading.value = false
    return
  }
  loading.value = true
  errorMsg.value = ''
  detail.value = null
  try {
    const res = await getTenantOverview(id)
    const body = res.data
    if (body?.code === 0 && body?.data) {
      detail.value = body.data as TenantOverviewData
      showAllMonthly.value = false
      showAllPayments.value = false
    } else {
      errorMsg.value = body?.message || '加载租户详情失败'
    }
  } catch (e: unknown) {
    const message = (e as { response?: { data?: { message?: string } } })?.response?.data?.message
    errorMsg.value = message || '加载租户详情失败，请重试'
  } finally {
    loading.value = false
  }
}

onMounted(() => { void load() })
// 同一路由组件内只改租户编号（如后续从详情跳到另一租户）时也要重新加载，
// 否则会停留在上一个租户的数据。
watch(() => route.params.id, (next, prev) => {
  if (String(next ?? '') !== String(prev ?? '')) void load()
})
</script>