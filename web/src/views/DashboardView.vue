<template>
  <div class="page-container animate-fade-in">
    <!-- 欢迎横幅：手机端收紧（p-3、按钮与间距都收一档），
         介绍长文案只在桌面端显示 -->
    <div class="relative overflow-hidden rounded-2xl bg-brand-gradient p-3 sm:p-9 shadow-glow">
      <div class="absolute -top-16 -right-16 w-64 h-64 rounded-full bg-white/10 blur-2xl"></div>
      <div class="absolute -bottom-20 -left-10 w-56 h-56 rounded-full bg-black/10 blur-2xl"></div>
      <div class="relative">
        <p class="text-white/80 text-xs sm:text-sm font-medium">{{ greeting }}，{{ authStore.user?.username || '房东' }} 👋</p>
        <h1 class="text-lg sm:text-3xl font-extrabold text-white mt-0.5 sm:mt-2">租房管理</h1>
        <p class="hidden sm:block text-white/80 mt-3 max-w-xl">房源、租户与月度抄表账单一站式管理，费用自动计算，欠缴一目了然。</p>
        <div class="flex flex-wrap gap-2 sm:gap-3 mt-2.5 sm:mt-6">
          <RouterLink to="/admin/bills" class="inline-flex items-center gap-2 px-3.5 py-2 sm:px-4 sm:py-2.5 rounded-xl bg-white text-brand-700 text-sm font-semibold hover:bg-white/90 active:scale-[0.98] transition-all">
            去抄表记账
          </RouterLink>
          <RouterLink to="/admin/rooms" class="inline-flex items-center gap-2 px-3.5 py-2 sm:px-4 sm:py-2.5 rounded-xl bg-white/15 text-white text-sm font-semibold backdrop-blur hover:bg-white/25 active:scale-[0.98] transition-all">
            管理房源
          </RouterLink>
        </div>
      </div>
    </div>

    <!-- 只有个人台账时的引导（2026-12-12 方案A）：避免数据录完才发现不能多人用。
         关掉后不再出现（localStorage 记住）。 -->
    <div v-if="shareHintVisible" class="rounded-2xl border border-brand-500/30 bg-brand-500/[0.06] px-3 py-2.5 sm:px-4 sm:py-3">
      <div class="flex items-start gap-2">
        <div class="min-w-0 flex-1">
          <div class="text-sm font-semibold text-foreground">家人或同事要一起管这套房？</div>
          <div class="text-[11px] sm:text-xs text-muted-foreground mt-0.5 leading-5">
            现在只有你自己能用这个台账。开启共同管理后，房源、租户、账单原地保留，你可以邀请人一起录抄表、收租，并给他们分别设置权限。
          </div>
        </div>
        <button type="button" class="btn-ghost !px-2 !py-1 text-xs shrink-0" @click="dismissShareHint">以后再说</button>
      </div>
      <button type="button" class="btn-brand mt-2 !py-1.5 !px-3 text-xs" :disabled="sharing" @click="enableShare">
        {{ sharing ? '开启中…' : '开启共同管理' }}
      </button>
    </div>

    <!-- 统计卡：手机端两列两行（两位小数金额要完整显示，四列放不下），
         内边距 p-3 → p-2.5、数字 text-xl → text-lg，把小屏行高收紧 -->
    <!-- 统计卡：手机端两列两行（两位小数金额要完整显示，四列放不下——
         实测 81px 宽时「当前在住人数」「在租 1 · 空闲 0」会被截断，违反内容不截断底线）。
         手机端把「标签 + 数字」压到同一行（原来三行：标签/数字/说明），
         每张卡从 89px 降到约 62px，两行共省 54px；桌面保持原来的三行大卡。 -->
    <div class="grid grid-cols-2 lg:grid-cols-4 gap-2 lg:gap-4">
      <RouterLink
        v-for="card in statCards"
        :key="card.label"
        :to="card.to"
        class="surface rounded-2xl px-2.5 py-2 lg:p-5 hover:-translate-y-0.5 transition-transform min-w-0 block cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
        :title="card.title"
      >
        <div class="lg:hidden flex items-baseline justify-between gap-1.5">
          <span class="text-xs text-muted-foreground shrink-0">{{ card.label }}</span>
          <span class="text-base font-extrabold text-foreground tabular-nums truncate">{{ card.value }}</span>
        </div>
        <div class="hidden lg:flex items-center justify-between gap-1">
          <span class="text-sm text-muted-foreground">{{ card.label }}</span>
          <span class="w-9 h-9 rounded-lg items-center justify-center flex" :class="card.bg">
            <span v-html="card.icon" class="w-5 h-5 block"></span>
          </span>
        </div>
        <div class="hidden lg:block mt-3 text-2xl font-extrabold text-foreground tabular-nums truncate">{{ card.value }}</div>
        <div class="mt-0.5 text-[11px] lg:text-xs text-muted-foreground truncate">{{ card.sub }}</div>
      </RouterLink>
    </div>

    <div class="grid grid-cols-1 xl:grid-cols-5 gap-2.5 sm:gap-4">
      <!-- 本月收缴进度 -->
      <div class="surface rounded-2xl p-3 sm:p-6 xl:col-span-3">
        <div class="flex items-center justify-between mb-2.5 sm:mb-5">
          <h3 class="text-sm sm:text-base font-bold text-foreground">
            <RouterLink :to="billsPeriodLink()" class="hover:text-brand-600 dark:hover:text-brand-300" title="查看本月全部账单">
              {{ periodLabel }} 收缴情况
            </RouterLink>
          </h3>
          <RouterLink :to="billsPeriodLink()" class="badge bg-brand-500/10 text-brand-600 dark:text-brand-300 hover:underline" title="查看本月全部账单">
            应收 {{ fmtMoney(stats?.month.total) }} 元
          </RouterLink>
        </div>
        <div class="space-y-2.5 sm:space-y-4">
          <RouterLink :to="billsPeriodLink({ status: 'paid' })" class="block rounded-lg -mx-2 px-2 py-1 hover:bg-muted/60 transition-colors" title="查看本月已缴账单">
            <div class="flex justify-between text-sm mb-1">
              <span class="text-muted-foreground">已收</span>
              <span class="font-semibold text-emerald-500 tabular-nums">{{ fmtMoney(stats?.month.paid) }} 元</span>
            </div>
            <div class="h-2 sm:h-2.5 rounded-full bg-muted overflow-hidden">
              <div class="h-full rounded-full bg-emerald-500 transition-all duration-500" :style="{ width: paidPct + '%' }"></div>
            </div>
          </RouterLink>
          <RouterLink :to="billsPeriodLink({ status: 'arrears' })" class="block rounded-lg -mx-2 px-2 py-1 hover:bg-muted/60 transition-colors" title="查看本月欠缴账单">
            <div class="flex justify-between text-sm mb-1">
              <span class="text-muted-foreground">欠缴（{{ stats?.month.arrears_count ?? 0 }} 户）</span>
              <span class="font-semibold text-rose-500 tabular-nums">{{ fmtMoney(stats?.month.outstanding) }} 元</span>
            </div>
            <div class="h-2 sm:h-2.5 rounded-full bg-muted overflow-hidden">
              <div class="h-full rounded-full bg-rose-500 transition-all duration-500" :style="{ width: arrearsPct + '%' }"></div>
            </div>
          </RouterLink>
        </div>
        <RouterLink
          :to="{ path: '/admin/bills', query: { status: 'arrears' } }"
          class="mt-2.5 sm:mt-5 pt-2.5 sm:pt-4 border-t border-border flex items-center justify-between text-sm rounded-lg hover:text-brand-600 dark:hover:text-brand-300 transition-colors"
          title="查看全部欠缴账单"
        >
          <span class="text-muted-foreground">历史累计欠缴</span>
          <span class="font-bold text-rose-500 tabular-nums">
            {{ fmtMoney(stats?.overall.outstanding) }} 元（{{ stats?.overall.arrears_count ?? 0 }} 张账单）
          </span>
        </RouterLink>
      </div>

      <!-- 房源概况：手机端行高收紧（p-3.5 → px-3 py-2.5，数字 text-lg → text-base） -->
      <div class="surface rounded-2xl p-3 sm:p-6 xl:col-span-2">
        <h3 class="text-sm sm:text-base font-bold text-foreground mb-2.5 sm:mb-5">房源概况</h3>
        <div class="space-y-1.5 sm:space-y-4">
          <RouterLink to="/admin/rooms" class="flex items-center justify-between px-3 py-2 sm:p-3.5 rounded-xl bg-muted hover:ring-1 hover:ring-brand-400/60 transition" title="查看全部房源">
            <span class="text-sm text-muted-foreground">房源总数</span>
            <span class="text-base sm:text-lg font-bold text-foreground tabular-nums">{{ stats?.rooms_total ?? 0 }}</span>
          </RouterLink>
          <RouterLink :to="{ path: '/admin/rooms', query: { status: 'occupied' } }" class="flex items-center justify-between px-3 py-2 sm:p-3.5 rounded-xl bg-emerald-500/10 hover:ring-1 hover:ring-emerald-400/60 transition" title="查看在租房源">
            <span class="text-sm text-muted-foreground">在租</span>
            <span class="text-base sm:text-lg font-bold text-emerald-500 tabular-nums">{{ stats?.rooms_occupied ?? 0 }}</span>
          </RouterLink>
          <RouterLink :to="{ path: '/admin/rooms', query: { status: 'vacant' } }" class="flex items-center justify-between px-3 py-2 sm:p-3.5 rounded-xl bg-muted hover:ring-1 hover:ring-brand-400/60 transition" title="查看空闲房源">
            <span class="text-sm text-muted-foreground">空闲</span>
            <span class="text-base sm:text-lg font-bold text-foreground tabular-nums">{{ stats?.rooms_vacant ?? 0 }}</span>
          </RouterLink>
          <RouterLink :to="{ path: '/admin/tenants', query: { active: '1' } }" class="flex items-center justify-between px-3 py-2 sm:p-3.5 rounded-xl bg-muted hover:ring-1 hover:ring-brand-400/60 transition" title="查看在租租户">
            <span class="text-sm text-muted-foreground">在租租户</span>
            <span class="text-base sm:text-lg font-bold text-foreground tabular-nums">{{ stats?.tenants_active ?? 0 }}</span>
          </RouterLink>
          <!-- 住户成员：只登记身份、不参与计费（docs/08）。单独一行，避免和「租户」混成一个数 -->
          <RouterLink :to="{ path: '/admin/tenants', query: { active: '1' } }" class="flex items-center justify-between px-3 py-2 sm:p-3.5 rounded-xl bg-muted hover:ring-1 hover:ring-brand-400/60 transition" title="查看在租租户及其住户成员">
            <span class="text-sm text-muted-foreground">住户成员</span>
            <span class="text-base sm:text-lg font-bold text-foreground tabular-nums">{{ stats?.members_active ?? 0 }}</span>
          </RouterLink>
        </div>
      </div>
    </div>

    <!-- 到期提醒 + 缴费提醒 + 欠缴名单：不用翻列表就知道该办什么 -->
    <div class="grid grid-cols-1 xl:grid-cols-3 gap-2.5 sm:gap-4">
      <!-- 缴费提醒（按房间设置的缴费日，窗口内或已逾期）。
           面板自带 p-3.5，列表容器用 -mx-2 抵消、不重复加 p-2（见 mobile-ui 规范），
           每条数据是独立卡片（圆角+边框+底色），条目间距 6px。 -->
      <div class="surface rounded-2xl p-3 sm:p-6">
        <div class="flex items-center justify-between mb-2.5 sm:mb-4">
          <h3 class="text-sm sm:text-base font-bold text-foreground">
            <RouterLink :to="{ path: '/admin/bills', query: { status: 'arrears' } }" class="hover:text-brand-600 dark:hover:text-brand-300" title="查看欠缴账单">缴费提醒</RouterLink>
          </h3>
          <RouterLink to="/admin/bills?status=arrears" class="badge shrink-0 hover:underline" :class="paymentDue.length ? 'bg-amber-500/10 text-amber-600 dark:text-amber-300' : 'bg-muted text-muted-foreground'" title="查看欠缴账单">
            {{ paymentDue.length ? `${paymentDue.length} 笔` : '暂无' }}
          </RouterLink>
        </div>
        <div v-if="!paymentDue.length" class="text-sm text-muted-foreground py-4 text-center">
          暂无临期或逾期的缴费。到
          <RouterLink :to="{ path: '/admin/tenants', query: { active: '1' } }" class="text-brand-600 dark:text-brand-300 hover:underline">租户管理</RouterLink>
          给租户设置缴费日即可开启提醒。
        </div>
        <div v-else class="-mx-2 space-y-1.5">
          <RouterLink
            v-for="p in paymentDue"
            :key="p.room_id"
            :to="{ path: '/admin/bills', query: { keyword: p.room_no } }"
            class="flex items-center justify-between rounded-xl border border-border bg-surface/80 px-3 py-2 group hover:border-brand-400/60 hover:bg-brand-500/[0.04] transition-colors"
            :title="`${p.due_date} · 查看 ${p.room_no} 的账单`"
          >
            <div class="min-w-0">
              <div class="flex items-baseline gap-2">
                <span class="text-sm font-semibold text-foreground">{{ p.room_no }}</span>
                <span class="text-xs text-muted-foreground truncate">{{ p.tenant_name || '—' }}</span>
              </div>
              <div class="text-[11px] text-muted-foreground mt-0.5 tabular-nums truncate">
                {{ cycleLabel(p.pay_cycle) }} · {{ coveredPeriodText(p.period, p.pay_cycle) }} · {{ billingIntervalText(p.pay_cycle, p.cycle_billing) }} {{ p.due_date }} 收 · 预计 {{ fmtMoney(p.expected_amount) }} 元
              </div>
            </div>
            <span class="text-xs font-medium tabular-nums shrink-0 ml-2" :class="p.days_left < 0 ? 'text-rose-500' : 'text-amber-500'">
              {{ payDueText(p) }}
            </span>
          </RouterLink>
        </div>
      </div>

      <!-- 租约到期（60 天内含已过期） -->
      <div class="surface rounded-2xl p-3 sm:p-6">
        <div class="flex items-center justify-between mb-2.5 sm:mb-4">
          <h3 class="text-sm sm:text-base font-bold text-foreground">
            <RouterLink :to="{ path: '/admin/tenants', query: { active: '1' } }" class="hover:text-brand-600 dark:hover:text-brand-300" title="查看在租租户">租约到期提醒</RouterLink>
          </h3>
          <RouterLink :to="{ path: '/admin/tenants', query: { active: '1' } }" class="badge shrink-0 hover:underline" :class="leaseDue.length ? 'bg-amber-500/10 text-amber-600 dark:text-amber-300' : 'bg-muted text-muted-foreground'" title="查看在租租户">
            {{ leaseDue.length ? `${leaseDue.length} 户` : '暂无' }}
          </RouterLink>
        </div>
        <RouterLink v-if="!leaseDue.length" :to="{ path: '/admin/tenants', query: { active: '1' } }" class="block text-sm text-muted-foreground py-4 text-center hover:text-brand-600 dark:hover:text-brand-300 transition-colors" title="查看在租租户">
          60 天内没有到期的租约。
        </RouterLink>
        <div v-else class="-mx-2 space-y-1.5">
          <RouterLink
            v-for="t in leaseDue"
            :key="t.id"
            :to="{ path: '/admin/tenants', query: { active: '1', keyword: t.name } }"
            class="flex items-center justify-between rounded-xl border border-border bg-surface/80 px-3 py-2 group hover:border-brand-400/60 hover:bg-brand-500/[0.04] transition-colors"
            :title="`查看租户 ${t.name}`"
          >
            <div class="min-w-0">
              <span class="text-sm font-semibold text-foreground">{{ t.name }}</span>
              <span class="text-xs text-muted-foreground ml-2">{{ t.room_no }}</span>
            </div>
            <span class="text-xs font-medium tabular-nums shrink-0" :class="t.days_left < 0 ? 'text-rose-500' : 'text-amber-500'">
              {{ t.days_left < 0 ? `已过期 ${-t.days_left} 天` : `${t.days_left} 天后到期` }}
            </span>
          </RouterLink>
        </div>
      </div>

      <!-- 本月欠缴户 -->
      <div class="surface rounded-2xl p-3 sm:p-6">
        <div class="flex items-center justify-between mb-2.5 sm:mb-4">
          <h3 class="text-sm sm:text-base font-bold text-foreground">
            <RouterLink :to="billsPeriodLink({ status: 'arrears' })" class="hover:text-brand-600 dark:hover:text-brand-300" title="查看本月欠缴账单">本月欠缴（{{ periodLabel }}）</RouterLink>
          </h3>
          <RouterLink :to="billsPeriodLink({ status: 'arrears' })" class="badge shrink-0 hover:underline" :class="arrearsList.length ? 'bg-rose-500/10 text-rose-500' : 'bg-muted text-muted-foreground'" title="查看本月欠缴账单">
            {{ arrearsList.length ? `${arrearsList.length} 户` : '已收齐' }}
          </RouterLink>
        </div>
        <RouterLink v-if="!arrearsList.length" :to="billsPeriodLink({ status: 'paid' })" class="block text-sm text-muted-foreground py-4 text-center hover:text-brand-600 dark:hover:text-brand-300 transition-colors" title="查看本月已缴账单">
          本月账单已全部收齐，查看已缴账单。
        </RouterLink>
        <div v-else class="-mx-2 space-y-1.5">
          <RouterLink
            v-for="a in arrearsList"
            :key="a.id"
            :to="billsPeriodLink({ status: 'arrears', keyword: a.room_no })"
            class="flex items-center justify-between rounded-xl border border-border bg-surface/80 px-3 py-2 group hover:border-brand-400/60 hover:bg-brand-500/[0.04] transition-colors"
            :title="`查看 ${a.room_no} 本月欠缴账单`"
          >
            <div class="min-w-0">
              <span class="text-sm font-semibold text-foreground">{{ a.room_no }}</span>
              <span class="text-xs text-muted-foreground ml-2 truncate">{{ a.tenant_name || '—' }}</span>
            </div>
            <span class="text-sm font-bold text-rose-500 tabular-nums shrink-0">{{ fmtMoney(a.arrears) }} 元</span>
          </RouterLink>
        </div>
      </div>
    </div>

    <!-- 最近账单 -->
    <div class="surface rounded-2xl p-3 sm:p-6">
      <div class="flex items-center justify-between mb-2.5 sm:mb-4">
        <h3 class="text-sm sm:text-base font-bold text-foreground">最近账单</h3>
        <RouterLink to="/admin/bills" class="text-sm text-brand-600 dark:text-brand-300 hover:underline">查看全部</RouterLink>
      </div>
      <RouterLink v-if="!stats?.recent_bills.length" to="/admin/bills" class="block text-sm text-muted-foreground py-8 text-center hover:text-brand-600 dark:hover:text-brand-300 transition-colors" title="去抄表账单">
        还没有账单，去「抄表账单」抄表建账吧。
      </RouterLink>
      <template v-else>
      <!-- 桌面端：表格 -->
      <div class="hidden sm:block overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-muted-foreground border-b border-border">
              <th class="py-2.5 pr-4 font-medium">月份</th>
              <th class="py-2.5 pr-4 font-medium">房号</th>
              <th class="py-2.5 pr-4 font-medium">租户</th>
              <th class="py-2.5 pr-4 font-medium text-right">应付</th>
              <th class="py-2.5 pr-4 font-medium text-right">已收</th>
              <th class="py-2.5 pr-4 font-medium">状态</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr
              v-for="b in stats!.recent_bills"
              :key="b.id"
              tabindex="0"
              class="cursor-pointer hover:bg-muted/50 transition-colors focus-visible:outline-none focus-visible:bg-muted/60"
              :title="`查看 ${b.room_no} ${b.period} 账单`"
              @click="goRecentBill(b)"
              @keydown.enter="goRecentBill(b)"
            >
              <td class="py-2.5 pr-4 text-muted-foreground tabular-nums">{{ b.period }}</td>
              <td class="py-2.5 pr-4 font-semibold text-foreground">{{ b.room_no }}</td>
              <td class="py-2.5 pr-4 text-foreground">{{ b.tenant_name || '—' }}</td>
              <td class="py-2.5 pr-4 text-right tabular-nums">{{ fmtMoney(b.total_amount) }}</td>
              <td class="py-2.5 pr-4 text-right tabular-nums">{{ fmtMoney(b.paid_amount) }}</td>
              <td class="py-2.5 pr-4">
                <span class="badge" :class="statusClass(b)">{{ statusText(b) }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <!-- 手机端：紧凑卡片列表 -->
      <div class="sm:hidden -mx-2 space-y-1.5">
        <RouterLink
          v-for="b in stats!.recent_bills"
          :key="b.id"
          :to="recentBillLink(b)"
          class="rounded-xl border border-border bg-surface/80 px-3 py-2 flex items-center justify-between gap-3 hover:border-brand-400/60 hover:bg-brand-500/[0.04] transition-colors"
          :title="`查看 ${b.room_no} ${b.period} 账单`"
        >
          <div class="min-w-0">
            <div class="text-sm font-semibold text-foreground truncate">{{ b.room_no }} <span class="text-xs text-muted-foreground font-normal">{{ b.tenant_name || '—' }}</span></div>
            <div class="text-[11px] text-muted-foreground tabular-nums mt-0.5">{{ b.period }} · 应付 {{ fmtMoney(b.total_amount) }} 元 · 已收 {{ fmtMoney(b.paid_amount) }} 元</div>
          </div>
          <span class="badge shrink-0 !px-1.5 !py-0.5 text-[11px]" :class="statusClass(b)">{{ statusText(b) }}</span>
        </RouterLink>
      </div>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import { useLedgerStore } from '../stores/ledger'
import { shareLedger } from '../api/ledger'
import { toast } from '../utils/toast'
import { currentPeriod, fmtMoney, getStats, isArrears, type PaymentDueItem, type RentalStats } from '../api/rental'
import { billingIntervalText, coveredPeriodText, cycleLabel } from '../utils/cycle'

const router = useRouter()
const authStore = useAuthStore()
const ledgerStore = useLedgerStore()

// 只有个人台账（没参与/没建过共同台账）时提示「可以多人一起管」（2026-12-12 方案A）。
const SHARE_HINT_KEY = 'rental.ledger_share_hint_dismissed'
const shareHintDismissed = ref(false)
const sharing = ref(false)
const personalLedger = computed(() => ledgerStore.activeLedgers.find((l) => l.kind === 'personal') || null)
const shareHintVisible = computed(() =>
  !!personalLedger.value
  && !shareHintDismissed.value
  && !ledgerStore.activeLedgers.some((l) => l.kind === 'shared'),
)

try { shareHintDismissed.value = localStorage.getItem(SHARE_HINT_KEY) === '1' } catch { /* 忽略隐私模式 */ }

function dismissShareHint() {
  shareHintDismissed.value = true
  try { localStorage.setItem(SHARE_HINT_KEY, '1') } catch { /* 忽略 */ }
}

async function enableShare() {
  const ledger = personalLedger.value
  if (!ledger || sharing.value) return
  sharing.value = true
  try {
    const res = await shareLedger(ledger.id)
    if (res.data?.code === 0) {
      await ledgerStore.load(true)
      toast('已开启共同管理，去右上角台账切换器里邀请成员', 'success')
    } else {
      toast(res.data?.message || '开启失败', 'error')
    }
  } catch (err: any) {
    toast(err?.response?.data?.message || '开启失败，请稍后重试', 'error')
  } finally {
    sharing.value = false
  }
}
const stats = ref<RentalStats | null>(null)
// 总览展示的统计账期（默认本月；与 stats 接口请求的 period 一致）
const periodLabel = computed(() => stats.value?.month.period ?? currentPeriod())

function billsPeriodLink(extra: Record<string, string> = {}) {
  return {
    path: '/admin/bills',
    query: { period_from: periodLabel.value, period_to: periodLabel.value, ...extra },
  }
}

function recentBillLink(b: { period: string; room_no: string }) {
  return {
    path: '/admin/bills',
    query: { period_from: b.period, period_to: b.period, keyword: b.room_no },
  }
}

function goRecentBill(b: { period: string; room_no: string }) {
  void router.push(recentBillLink(b))
}

const greeting = computed(() => {
  const h = new Date().getHours()
  if (h < 6) return '凌晨好'
  if (h < 12) return '早上好'
  if (h < 14) return '中午好'
  if (h < 18) return '下午好'
  return '晚上好'
})

// 统计卡金额统一走 fmtMoney，小数位由业务配置 amount_decimals 控制。
const statCards = computed(() => [
  {
    label: '房源总数',
    value: String(stats.value?.rooms_total ?? 0),
    sub: `在租 ${stats.value?.rooms_occupied ?? 0} · 空闲 ${stats.value?.rooms_vacant ?? 0}`,
    bg: 'bg-brand-500/10 text-brand-600 dark:text-brand-300',
    icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M3 12l2-2m0 0l7-7 7 7M5 10v10a1 1 0 001 1h3m10-11l2 2m-2-2v10a1 1 0 01-1 1h-3m-6 0a1 1 0 001-1v-4a1 1 0 011-1h2a1 1 0 011 1v4a1 1 0 001 1m-6 0h6"/></svg>',
    to: { path: '/admin/rooms' },
    title: '查看全部房源',
  },
  {
    // 在住人数 = 在租租户 + 在住住户成员：一间房可能住好几个人，只数租户会少算；
    // 费用口径不受影响，账单只按租户出（docs/08-租户与住户成员设计.md）
    label: '在住人数',
    value: String(stats.value?.residents_active ?? 0),
    sub: `租户 ${stats.value?.tenants_active ?? 0} · 住户成员 ${stats.value?.members_active ?? 0}`,
    bg: 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-300',
    icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M17 21v-2a4 4 0 00-4-4H5a4 4 0 00-4 4v2M9 7a4 4 0 104 0zm7 14v-2a4 4 0 00-3-3.87M16 3.13a4 4 0 010 7.75"/></svg>',
    to: { path: '/admin/tenants', query: { active: '1' } },
    title: '查看在租租户与住户成员',
  },
  {
    label: '本月实收',
    value: fmtMoney(stats.value?.month.paid),
    sub: `${stats.value?.month.bill_count ?? 0} 张账单`,
    bg: 'bg-sky-500/10 text-sky-600 dark:text-sky-300',
    icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z"/></svg>',
    to: billsPeriodLink({ status: 'paid' }),
    title: '查看本月已缴账单',
  },
  {
    label: '本月欠缴',
    value: fmtMoney(stats.value?.month.outstanding),
    sub: `${stats.value?.month.arrears_count ?? 0} 户未缴清`,
    bg: 'bg-rose-500/10 text-rose-600 dark:text-rose-300',
    icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 8v4m0 4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"/></svg>',
    to: billsPeriodLink({ status: 'arrears' }),
    title: '查看本月欠缴账单',
  },
])

const paidPct = computed(() => {
  const total = stats.value?.month.total ?? 0
  if (total <= 0) return 0
  return Math.min(100, Math.round(((stats.value?.month.paid ?? 0) / total) * 100))
})
const arrearsPct = computed(() => (stats.value?.month.total ?? 0) > 0 ? 100 - paidPct.value : 0)

// 租约到期名单（60 天内含已过期）、缴费提醒与本月欠缴户名单，由 stats 接口返回
const leaseDue = computed(() => stats.value?.lease_due ?? [])
const paymentDue = computed<PaymentDueItem[]>(() => stats.value?.payment_due ?? [])
const arrearsList = computed(() => stats.value?.arrears_list ?? [])

// 缴费提醒的到期文案：负数 = 已逾期，0 = 今天，正数 = 剩余天数
function payDueText(p: PaymentDueItem): string {
  if (p.days_left < 0) return `已逾期 ${-p.days_left} 天`
  if (p.days_left === 0) return '今天到期'
  return `${p.days_left} 天后缴费`
}

function statusText(b: { status: string }) {
  if (b.status === 'paid') return '已缴清'
  if (b.status === 'partial') return '部分已缴'
  return '未缴纳'
}
function statusClass(b: { status: string }) {
  if (b.status === 'paid') return 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-300'
  if (b.status === 'partial') return 'bg-amber-500/10 text-amber-600 dark:text-amber-300'
  return 'bg-rose-500/10 text-rose-600 dark:text-rose-300'
}

onMounted(async () => {
  try {
    const res = await getStats(currentPeriod())
    if (res.data?.code === 0) stats.value = res.data.data
  } catch {
    /* 统计加载失败不阻塞页面 */
  }
})
</script>
