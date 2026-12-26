<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="收款记录" description="每笔收款的时间、项目明细与金额；账单是账单、缴费是缴费，欠缴看明细">
      <template #actions>
        <RouterLink to="/admin/bills" class="btn-ghost">去账单收款</RouterLink>
      </template>
    </PageHeader>

    <!-- 筛选：桌面平铺，手机收成一行摘要 -->
    <FilterPanel ref="filterRef" :summary="paymentsFilterSummary" :active-count="paymentsFilterCount">
      <div class="flex flex-wrap items-center gap-3">
        <DateField v-model="periodFrom" type="month" class="!py-2 !w-[140px]" @change="load(1)" />
        <span class="text-xs text-muted-foreground shrink-0">至</span>
        <DateField v-model="periodTo" type="month" class="!py-2 !w-[140px]" @change="load(1)" />
        <RoomCascadeFilters v-model="cascade" :rooms="allRooms" />
        <input v-model="keyword" class="input-field flex-1 min-w-[160px] !py-2" placeholder="搜索房号 / 租户 / 备注 / 收款人…" @keyup.enter="applyFilters" />
        <button class="btn-brand !py-2" @click="applyFilters">查询</button>
        <button type="button" class="btn-ghost !py-2" @click="resetFilters">重置</button>
        <div class="sm:ml-auto text-sm text-muted-foreground whitespace-nowrap w-full sm:w-auto">
          本页合计 <strong class="text-emerald-600 dark:text-emerald-400 tabular-nums">{{ formatMoney(pageSum) }}</strong> 元
          <span v-if="summaryTotal !== null" class="ml-2">全部 {{ basisLabel }}合计 <strong class="text-emerald-600 dark:text-emerald-400 tabular-nums">{{ formatMoney(summaryTotal) }}</strong> 元</span>
        </div>
      </div>
    </FilterPanel>

    <!-- 收款列表 -->
    <div class="surface rounded-2xl overflow-visible">
      <!-- 功能按钮行：表格卡片顶部 -->
      <ListActionBar>
        <button type="button" class="btn-ghost" @click="exportList()">导出记录{{ selectedCount ? `（已选 ${selectedCount}）` : '' }}</button>
        <ExportFieldsButton kind="payments" @export="(fields) => exportList(fields)" />
        <button
          v-if="canReverse && selectedCount > 0"
          type="button"
          class="btn-ghost text-destructive"
          :disabled="batchRunning"
          @click="openBatchReverse"
        >批量撤回（已选 {{ selectedCount }}）</button>
        <span v-if="selectedCount" class="inline-flex items-center gap-2 text-xs text-muted-foreground">
          已选 {{ selectedCount }} 条
          <button type="button" class="!p-0 !text-[11px] text-brand-600 hover:underline dark:text-brand-300" @click="clearSelection">清空</button>
        </span>
        <template #extra>
          <label class="hidden md:flex items-center gap-1.5 text-xs text-muted-foreground">
            统计口径
            <select v-model="basis" class="input-field !h-7 !py-0 !px-2 text-base sm:!text-xs w-[132px]" @change="load(1)">
              <option value="amount">按入账金额</option>
              <option value="actual">按实收金额</option>
            </select>
          </label>
          <TableColumnSettings
            class="hidden md:inline-flex"
            :columns="paymentColumns"
            :visible="isVisible"
            :toggle="toggleColumn"
            :reset="resetColumns"
            :reset-widths="resetWidths"
          />
        </template>
      </ListActionBar>
      <div v-if="loading && rows.length === 0" class="text-sm text-muted-foreground py-12 text-center">加载中…</div>
      <div v-else-if="rows.length === 0" class="text-sm text-muted-foreground py-12 text-center">
        还没有收款记录。到「抄表」模块抄表开票，或在账单里登记收款。
      </div>
      <template v-else>
        <!-- 桌面端：表格 -->
        <TableScroll class="hidden md:block" label="收款记录横向滚动区域">
          <table class="w-full text-sm table-fixed" :style="tableStyle(visiblePaymentColumnKeys, 44)">
            <colgroup>
              <col style="width: 44px" />
              <col v-for="column in visiblePaymentColumns" :key="column.key" :style="{ width: `${widths[column.key]}px` }" />
            </colgroup>
            <thead>
              <tr class="text-left text-muted-foreground border-b border-border bg-muted/40">
                <th class="w-11 px-3 py-3 text-center font-medium">
                  <SelectionCheckbox label="选择本页全部收款记录" :checked="allPageSelected" :indeterminate="somePageSelected" @change="toggleAllPage" />
                </th>
                <th v-if="isVisible('paid_at')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('paid_at')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('paid_at')">收款时间<span class="text-[10px]">{{ sortMark('paid_at') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整收款时间列宽" @pointerdown="startResize($event, 'paid_at')" @keydown="resizeKeydown($event, 'paid_at')" @dblclick.stop="resetColumn('paid_at')" @click.stop></span>
                </th>
                <th v-if="isVisible('room_no')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('room_no')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('room_no')">房号<span class="text-[10px]">{{ sortMark('room_no') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整房号列宽" @pointerdown="startResize($event, 'room_no')" @keydown="resizeKeydown($event, 'room_no')" @dblclick.stop="resetColumn('room_no')" @click.stop></span>
                </th>
                <th v-if="isVisible('tenant_name')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('tenant_name')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('tenant_name')">租户<span class="text-[10px]">{{ sortMark('tenant_name') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整租户列宽" @pointerdown="startResize($event, 'tenant_name')" @keydown="resizeKeydown($event, 'tenant_name')" @dblclick.stop="resetColumn('tenant_name')" @click.stop></span>
                </th>
                <th v-if="isVisible('period')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('period')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('period')">账期<span class="text-[10px]">{{ sortMark('period') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整账期列宽" @pointerdown="startResize($event, 'period')" @keydown="resizeKeydown($event, 'period')" @dblclick.stop="resetColumn('period')" @click.stop></span>
                </th>
                <th v-if="isVisible('items')" class="relative py-3 px-4 font-medium">
                  缴费明细
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整缴费明细列宽" @pointerdown="startResize($event, 'items')" @keydown="resizeKeydown($event, 'items')" @dblclick.stop="resetColumn('items')" @click.stop></span>
                </th>
                <th v-if="isVisible('amount')" class="relative py-3 px-4 font-medium text-right whitespace-nowrap" :aria-sort="sortAria('amount')">
                  <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('amount')">金额（元）<span class="text-[10px]">{{ sortMark('amount') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整金额列宽" @pointerdown="startResize($event, 'amount')" @keydown="resizeKeydown($event, 'amount')" @dblclick.stop="resetColumn('amount')" @click.stop></span>
                </th>
                <th v-if="isVisible('actual')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                  实收 / 方式 / 凭证
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整实收列宽" @pointerdown="startResize($event, 'actual')" @keydown="resizeKeydown($event, 'actual')" @dblclick.stop="resetColumn('actual')" @click.stop></span>
                </th>
                <th v-if="isVisible('payee')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                  收款人
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整收款人列宽" @pointerdown="startResize($event, 'payee')" @keydown="resizeKeydown($event, 'payee')" @dblclick.stop="resetColumn('payee')" @click.stop></span>
                </th>
                <th v-if="isVisible('note')" class="relative py-3 px-4 font-medium">
                  备注
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整备注列宽" @pointerdown="startResize($event, 'note')" @keydown="resizeKeydown($event, 'note')" @dblclick.stop="resetColumn('note')" @click.stop></span>
                </th>
                <th v-if="isVisible('created_at')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('created_at')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('created_at')">创建时间<span class="text-[10px]">{{ sortMark('created_at') }}</span></button><span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整创建时间列宽" @pointerdown="startResize($event, 'created_at')" @keydown="resizeKeydown($event, 'created_at')" @dblclick.stop="resetColumn('created_at')" @click.stop></span></th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <template v-for="p in rows" :key="p.id">
              <tr class="hover:bg-muted/30 transition-colors" :class="[isSelected(p.id) ? 'bg-brand-500/[0.06]' : '', p.reversed_at ? 'opacity-70' : '']">
                <td class="px-3 py-3 text-center">
                  <SelectionCheckbox :label="`选择 ${p.room_no} ${p.period} 收款记录`" :checked="isSelected(p.id)" @change="toggle(p.id)" />
                </td>
                <td v-if="isVisible('paid_at')" class="py-3 px-4 text-muted-foreground tabular-nums whitespace-nowrap">{{ fmtTime(p.paid_at) }}</td>
                <td v-if="isVisible('room_no')" class="py-3 px-4 font-semibold text-foreground whitespace-nowrap" :title="p.room_no || ''">{{ p.room_no || '—' }}</td>
                <td v-if="isVisible('tenant_name')" class="py-3 px-4 text-foreground whitespace-nowrap truncate" :title="p.tenant_name">{{ p.tenant_name || '—' }}</td>
                <td v-if="isVisible('period')" class="py-3 px-4 text-muted-foreground tabular-nums whitespace-nowrap">{{ p.period || '—' }}</td>
                <td v-if="isVisible('items')" class="py-3 px-4">
                  <div v-if="p.items.length" class="flex flex-wrap gap-1">
                    <span v-for="(it, i) in p.items" :key="i" class="badge !px-1.5 !py-0.5 text-[11px] bg-emerald-500/10 text-emerald-600 dark:text-emerald-300">
                      {{ it.name }} {{ formatMoney(it.amount) }} 元
                    </span>
                  </div>
                  <span v-else class="text-xs text-muted-foreground">未按项目分摊（历史收款）</span>
                </td>
                <td v-if="isVisible('amount')" class="py-3 px-4 text-right font-bold text-emerald-600 dark:text-emerald-400 tabular-nums whitespace-nowrap">
                  <span :class="p.reversed_at ? 'line-through decoration-2 text-muted-foreground font-normal' : ''">{{ formatMoney(p.amount) }}</span>
                  <span v-if="p.reversed_at" class="ml-1 badge !px-1.5 !py-0.5 text-[10px] bg-rose-500/10 text-rose-700 dark:text-rose-300">已撤回</span>
                </td>
                <td v-if="isVisible('actual')" class="py-3 px-4">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span class="text-sm tabular-nums" :class="p.actual_filled ? 'text-amber-600 dark:text-amber-400 font-semibold' : 'text-muted-foreground'">{{ formatMoney(p.actual_amount) }}</span>
                    <span v-if="p.actual_filled" class="badge !px-1.5 !py-0.5 text-[10px] bg-amber-500/10 text-amber-700 dark:text-amber-300" title="登记时单独填过实收，与入账金额的差额只在按实收统计时体现">抹零 {{ formatMoney(Number(p.amount) - Number(p.actual_amount)) }}</span>
                    <span class="text-[11px] text-muted-foreground whitespace-nowrap">{{ p.pay_method_label || '未记录' }}</span>
                    <button v-if="p.voucher_count" type="button" class="text-[11px] text-brand-600 hover:underline dark:text-brand-300 whitespace-nowrap" @click="openVouchers(p)">凭证 {{ p.voucher_count }}</button>
                    <span v-else class="text-[11px] text-muted-foreground/70 whitespace-nowrap">无凭证</span>
                  </div>
                </td>
                <td v-if="isVisible('payee')" class="py-3 px-4 text-muted-foreground text-xs whitespace-nowrap truncate" :title="p.payee">{{ p.payee || '—' }}</td>
                <td v-if="isVisible('note')" class="py-3 px-4 text-muted-foreground text-xs max-w-[160px] truncate" :title="p.note">{{ p.note || '—' }}</td>
                <td v-if="isVisible('created_at')" class="py-3 px-4 text-muted-foreground text-xs tabular-nums whitespace-nowrap">{{ formatAuditTime(p.created_at) }}</td>
                <td v-if="isVisible('reverse')" class="py-3 px-2 whitespace-nowrap">
                  <button v-if="!p.reversed_at && canReverse" type="button" class="text-[11px] text-destructive hover:underline" @click="openReverse(p)">撤回</button>
                  <span v-else class="text-[11px] text-muted-foreground">—</span>
                </td>
              </tr>
              <tr v-if="p.reversed_at" class="bg-rose-500/[0.04]">
                <td :colspan="visiblePaymentColumns.length + 1" class="px-4 py-1.5 text-[11px] leading-relaxed text-rose-700 dark:text-rose-300">
                  已撤回：{{ fmtTime(p.reversed_at || '') }} · 撤回人 {{ p.reversed_by_name || '—' }} · 理由：{{ p.reverse_reason || '—' }}
                </td>
              </tr>
              </template>
            </tbody>
          </table>
        </TableScroll>

        <!-- 手机端：卡片列表 -->
        <div class="md:hidden p-2 space-y-1.5">
          <div v-for="p in rows" :key="p.id" class="rounded-xl border border-border bg-surface/80 px-3 py-2.5 space-y-1.5" :class="isSelected(p.id) ? 'ring-1 ring-brand-500/40' : ''">
            <div class="flex items-start justify-between gap-2">
              <SelectionCheckbox class="mt-0.5" :label="`选择 ${p.room_no} ${p.period} 收款记录`" :checked="isSelected(p.id)" @change="toggle(p.id)" />
              <div class="min-w-0 flex-1 break-words">
                <span class="text-sm font-semibold text-foreground break-all" :title="p.room_no || ''">{{ p.room_no || '—' }}</span>
                <span class="text-[11px] text-muted-foreground ml-1.5 break-all">{{ p.tenant_name || '' }} · {{ p.period || '—' }}</span>
              </div>
              <div class="text-right shrink-0">
                <div class="text-sm font-bold text-emerald-600 dark:text-emerald-400 tabular-nums" :class="p.reversed_at ? 'line-through text-muted-foreground' : ''">+{{ formatMoney(p.amount) }}</div>
                <div class="text-[10px] text-muted-foreground tabular-nums">{{ fmtTime(p.paid_at) }}</div>
              </div>
            </div>
            <div v-if="p.items.length" class="flex flex-wrap gap-1">
              <span v-for="(it, i) in p.items" :key="i" class="badge !px-1.5 !py-0.5 text-[11px] bg-emerald-500/10 text-emerald-600 dark:text-emerald-300">
                {{ it.name }} {{ formatMoney(it.amount) }} 元
              </span>
            </div>
            <div class="flex flex-wrap items-center gap-1.5 text-[11px]">
              <span :class="p.actual_filled ? 'text-amber-600 dark:text-amber-400 font-semibold' : 'text-muted-foreground'">实收 {{ formatMoney(p.actual_amount) }}</span>
              <span class="text-muted-foreground">{{ p.pay_method_label || '未记录' }}</span>
              <span class="text-muted-foreground">收款人 {{ p.payee || '—' }}</span>
              <button v-if="p.voucher_count" type="button" class="text-brand-600 hover:underline dark:text-brand-300" @click="openVouchers(p)">凭证 {{ p.voucher_count }}</button>
            </div>
            <div v-if="p.note" class="text-[11px] text-muted-foreground truncate" :title="p.note">备注 {{ p.note }}</div>
            <div v-if="p.reversed_at" class="rounded-md bg-rose-500/10 px-2 py-1 text-[11px] leading-relaxed text-rose-700 dark:text-rose-300">
              已撤回 {{ fmtTime(p.reversed_at || '') }} · {{ p.reversed_by_name || '—' }}：{{ p.reverse_reason || '—' }}
            </div>
            <div v-if="!p.reversed_at && canReverse" class="text-right">
              <button type="button" class="text-[11px] text-destructive" @click="openReverse(p)">撤回收款</button>
            </div>
          </div>
        </div>
      </template>
      <Pagination v-if="total > pageSize" :total="total" :page="page" :page-size="pageSize" @change="load" />
    </div>

    <!-- 收款凭证：转账截图/回单照片，点开才取图（列表不预载，省流量） -->
    <Modal v-model="showVouchers" :title="`收款凭证${voucherPayment ? ' · ' + (voucherPayment.room_no || '') + ' ' + (voucherPayment.period || '') : ''}`">
      <div v-if="voucherLoading" class="py-8 text-center text-sm text-muted-foreground">加载中…</div>
      <div v-else-if="voucherList.length === 0" class="py-8 text-center text-sm text-muted-foreground">这条收款没有留凭证</div>
      <div v-else class="grid grid-cols-2 gap-2 sm:grid-cols-3">
        <a
          v-for="v in voucherList"
          :key="v.id"
          :href="v.url"
          target="_blank"
          rel="noopener"
          class="block rounded-xl border border-border overflow-hidden bg-muted/40 hover:ring-2 hover:ring-brand-500/40"
          :title="v.file_name + '（点击查看大图）'"
        >
          <img v-if="v.url" :src="v.url" :alt="v.file_name" class="w-full aspect-square object-cover" loading="lazy" />
          <div class="px-2 py-1 text-[10px] text-muted-foreground truncate">{{ v.file_name }}</div>
        </a>
      </div>
      <p class="mt-2 text-[11px] leading-relaxed text-muted-foreground">凭证只在收款记录与账单详情里可见，不会打进收据，也不会出现在租户端。</p>
    </Modal>
    <PaymentReverseModal v-model="showReverse" :payment="reverseTarget" @done="onReversed" />

    <!-- 批量撤回收款（2026-12-25 用户需求）：统一填一个撤回理由，逐笔按单条口径撤回 -->
    <Modal v-model="showBatchReverse" :title="`批量撤回收款（已选 ${selectedCount} 条）`">
      <div class="space-y-3">
        <div class="rounded-xl border border-amber-500/30 bg-amber-500/10 p-2.5 text-[11px] leading-relaxed text-amber-800 dark:text-amber-200">
          确认后会对选中的 {{ selectedCount }} 笔收款统一用下面的理由撤回：能撤回的账单会恢复为未收状态并重算后续结转；已撤回或无权撤回的记录会跳过，结果里会列出原因。原收款流水保留不删除。
        </div>
        <div>
          <label for="batch-payment-reverse-reason" class="text-xs font-semibold text-muted-foreground block mb-1.5">撤回理由 *</label>
          <textarea
            id="batch-payment-reverse-reason"
            v-model="batchReverseReason"
            class="input-field min-h-[72px] text-base sm:text-sm"
            rows="3"
            maxlength="200"
            placeholder="例如：点错账单 / 重复登记 / 金额录错"
            :disabled="batchRunning"
          />
          <div class="mt-1 flex flex-wrap items-center gap-1.5">
            <button v-for="hint in batchReverseHints" :key="hint" type="button" class="badge !px-2 !py-1 text-[11px] bg-muted text-muted-foreground hover:text-foreground" :disabled="batchRunning" @click="batchReverseReason = hint">{{ hint }}</button>
            <span class="ml-auto text-[10px] text-muted-foreground tabular-nums">{{ batchReverseReason.length }}/200</span>
          </div>
        </div>
        <p v-if="batchReverseError" class="text-sm text-destructive" role="alert">{{ batchReverseError }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showBatchReverse = false">取消</button>
          <button type="button" class="btn-brand flex-1" :disabled="batchRunning" @click="submitBatchReverse">{{ batchRunning ? '撤回中…' : '确定撤回' }}</button>
        </div>
      </div>
    </Modal>

    <BatchResultModal
      v-model="batchResult.show"
      :title="batchResult.title"
      :action="batchResult.action"
      :unit="batchResult.unit"
      :total="batchResult.total"
      :success-count="batchResult.success"
      :failed="batchResult.failed"
    />
  </div>
</template>

<script setup lang="ts">
import { formatDateTime } from '../utils/datetime'
import { computed, onMounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import DateField from '../components/DateField.vue'
import Modal from '../components/Modal.vue'
import PaymentReverseModal from '../components/PaymentReverseModal.vue'
import BatchResultModal from '../components/BatchResultModal.vue'
import FilterPanel from '../components/FilterPanel.vue'
import PageHeader from '../components/PageHeader.vue'
import ListActionBar from '../components/ListActionBar.vue'
import SelectionCheckbox from '../components/SelectionCheckbox.vue'
import { useTableSelection } from '../composables/useTableSelection'
import { batchResultOf, useBatchAction } from '../composables/useBatchAction'
import Pagination from '../components/Pagination.vue'
import RoomCascadeFilters from '../components/RoomCascadeFilters.vue'
import { emptyRoomCascade, roomCascadeFilterCount, roomCascadeParams, type RoomCascadeValue } from '../utils/roomCascade'
import TableScroll from '../components/TableScroll.vue'
import TableColumnSettings from '../components/TableColumnSettings.vue'
import ExportFieldsButton from '../components/ExportFieldsButton.vue'
import { useResizableColumns } from '../composables/useResizableColumns'
import { exportPayments } from '../api/rentalP1'
import {
  batchReversePayments,
  fetchPaymentVoucherBlob,
  getAllRooms,
  getPaymentVouchers,
  getPayments,
  type PaymentRecord,
  type PaymentStatBasis,
  type PaymentVoucher,
  type RoomView,
  type SortOrder,
} from '../api/rental'
import { formatMoney } from '../utils/meterDisplay'
import { useLedgerStore } from '../stores/ledger'

const filterRef = ref<InstanceType<typeof FilterPanel> | null>(null)
const ledgerStore = useLedgerStore()
function formatAuditTime(s?: string): string {
  return s ? formatDateTime(s, '—') : '—'
}

// 查询后手机端收起筛选面板，与其他列表页一致
function applyFilters() {
  clearSelection()
  load(1)
  filterRef.value?.collapse()
}

function resetFilters() {
  clearSelection()
  const cascadeChanged = roomCascadeFilterCount(cascade.value) > 0
  periodFrom.value = ''
  periodTo.value = ''
  keyword.value = ''
  cascade.value = emptyRoomCascade()
  if (!cascadeChanged) load(1)
  filterRef.value?.collapse()
}

const rows = ref<PaymentRecord[]>([])
// 列表勾选（2026-12-10 用户要求所有数据列表支持勾选）：导出记录时只导勾选的。
const { selectedIds, selectedCount, allPageSelected, somePageSelected, isSelected, toggle, toggleAllPage, clear: clearSelection } = useTableSelection(rows)
const total = ref(0)
const page = ref(1)
const pageSize = 20
const loading = ref(false)
const sortKey = ref('')
const sortOrder = ref<SortOrder>('asc')
const paymentColumns = [
  { key: 'paid_at', label: '收款时间', defaultWidth: 190, minWidth: 180 },
  { key: 'room_no', label: '房号', defaultWidth: 130, minWidth: 120 },
  { key: 'tenant_name', label: '租户', defaultWidth: 140, minWidth: 100 },
  { key: 'period', label: '账期', defaultWidth: 110, minWidth: 90 },
  { key: 'items', label: '缴费明细', defaultWidth: 280, minWidth: 180 },
  { key: 'amount', label: '金额（元）', defaultWidth: 130, minWidth: 110 },
  { key: 'actual', label: '实收 / 方式 / 凭证', defaultWidth: 210, minWidth: 170 },
  { key: 'payee', label: '收款人', defaultWidth: 110, minWidth: 80 },
  { key: 'note', label: '备注', defaultWidth: 180, minWidth: 120 },
  { key: 'created_at', label: '创建时间', defaultWidth: 170, minWidth: 150, defaultVisible: false },
  { key: 'reverse', label: '操作', defaultWidth: 70, minWidth: 56 },
]
const { widths, startResize, resizeKeydown, resetColumn, resetWidths, tableStyle, isVisible, toggleColumn, resetColumns } = useResizableColumns('payments', paymentColumns)
const visiblePaymentColumns = computed(() => paymentColumns.filter((column) => isVisible(column.key)))
const visiblePaymentColumnKeys = computed(() => visiblePaymentColumns.value.map((column) => column.key))
const periodFrom = ref('')
const periodTo = ref('')
const keyword = ref('')
const allRooms = ref<RoomView[]>([])
const cascade = ref<RoomCascadeValue>(emptyRoomCascade())
const community = computed(() => cascade.value.community)
const roomId = computed(() => cascade.value.roomId)
watch(cascade, () => load(1), { deep: true })

const paymentsFilterSummary = computed(() =>
  [
    periodFrom.value || '开始不限',
    periodTo.value ? `至 ${periodTo.value}` : null,
    community.value || null,
    cascade.value.building || null,
    cascade.value.unit || null,
    cascade.value.floor || null,
    roomId.value ? (allRooms.value.find((r) => r.id === roomId.value)?.room_no || '指定房源') : null,
    keyword.value ? `“${keyword.value}”` : null,
  ].filter(Boolean).join(' · ') || '全部收款',
)

const paymentsFilterCount = computed(() => (periodFrom.value || periodTo.value ? 1 : 0) + (keyword.value ? 1 : 0) + roomCascadeFilterCount(cascade.value))

// 统计口径：入账金额是账单核销口径（默认，历史数字不变）；
// 实收金额是房东实际到手的钱，抹零/少收只有在这个口径下才体现。
const basis = ref<PaymentStatBasis>((localStorage.getItem('rental.payment_stat_basis') as PaymentStatBasis) || 'amount')
const summaryPaid = ref(0)
const summaryActual = ref(0)
const basisLabel = computed(() => (basis.value === "actual" ? "按实收" : "按入账"))
const summaryTotal = computed(() => (basis.value === "actual" ? summaryActual.value : summaryPaid.value))
// 本页合计跟随口径：按实收时把未填实收的流水按入账计（与后端同一回落规则）。
const pageSum = computed(() =>
  rows.value.reduce((sum, p) => p.reversed_at ? sum : sum + (basis.value === "actual" ? Number(p.actual_amount) || Number(p.amount) : Number(p.amount)), 0),
)

// 收款撤回（2026-12-22 粉丝需求）：必须有理由，撤回后由后端按有效流水重算并整体刷新。
const canReverse = computed(() => ledgerStore.canEdit('bills'))
const showReverse = ref(false)
const reverseTarget = ref<PaymentRecord | null>(null)
function openReverse(p: PaymentRecord) {
  reverseTarget.value = p
  showReverse.value = true
}
function onReversed() {
  void load(page.value)
}

// ---------- 批量撤回收款（2026-12-25 用户需求） ----------
// 页内先填统一理由，再直接调批量接口（不再叠一层确认）；结果弹窗列出成功笔数与
// 每笔未撤回的原因（如已撤回、跨台账异常）。
const { result: batchResult, running: batchRunning, runNow: runBatchNow } = useBatchAction()
const showBatchReverse = ref(false)
const batchReverseReason = ref('')
const batchReverseError = ref('')
const batchReverseHints = ['点错账单', '重复登记', '金额录错']

function openBatchReverse() {
  if (!selectedCount.value || batchRunning.value) return
  batchReverseReason.value = ''
  batchReverseError.value = ''
  showBatchReverse.value = true
}

async function submitBatchReverse() {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  const reason = batchReverseReason.value.trim()
  if (!reason) {
    batchReverseError.value = '请填写撤回理由'
    return
  }
  if ([...reason].length > 200) {
    batchReverseError.value = '撤回理由不能超过 200 个字'
    return
  }
  batchReverseError.value = ''
  showBatchReverse.value = false
  const requestId = `batch-reverse-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
  await runBatchNow({
    title: '批量撤回收款结果',
    action: '撤回',
    unit: '笔',
    confirmMessage: '',
    run: async () => batchResultOf(await batchReversePayments(ids, reason, requestId)),
    onDone: async () => {
      clearSelection()
      await load(page.value)
    },
  })
}

const showVouchers = ref(false)
const voucherLoading = ref(false)
const voucherPayment = ref<PaymentRecord | null>(null)
const voucherList = ref<(PaymentVoucher & { url: string })[]>([])

async function openVouchers(p: PaymentRecord) {
  voucherPayment.value = p
  showVouchers.value = true
  voucherLoading.value = true
  for (const v of voucherList.value) if (v.url) URL.revokeObjectURL(v.url)
  voucherList.value = []
  try {
    const res = await getPaymentVouchers({ payment_id: p.id })
    const files = ((res.data?.data as unknown as PaymentVoucher[]) || [])
    const withUrls = [] as (PaymentVoucher & { url: string })[]
    for (const file of files) {
      try {
        withUrls.push({ ...file, url: await fetchPaymentVoucherBlob(file.id) })
      } catch {
        withUrls.push({ ...file, url: "" })
      }
    }
    voucherList.value = withUrls
  } finally {
    voucherLoading.value = false
  }
}

watch(showVouchers, (open) => {
  if (open) return
  for (const v of voucherList.value) if (v.url) URL.revokeObjectURL(v.url)
  voucherList.value = []
  voucherPayment.value = null
})
watch(basis, (v) => localStorage.setItem("rental.payment_stat_basis", v))

function fmtTime(s: string): string {
  return formatDateTime(s, '')
}

function toggleSort(key: string) {
  if (sortKey.value === key) sortOrder.value = sortOrder.value === 'asc' ? 'desc' : 'asc'
  else {
    sortKey.value = key
    // 创建时间首次点击默认最新在前，避免刚录入的记录排在最后一页。
    sortOrder.value = key === 'created_at' ? 'desc' : 'asc'
  }
  void load(1)
}

function sortAria(key: string) {
  if (sortKey.value !== key) return 'none'
  return sortOrder.value === 'asc' ? 'ascending' : 'descending'
}

function sortMark(key: string) {
  if (sortKey.value !== key) return '↕'
  return sortOrder.value === 'asc' ? '↑' : '↓'
}

// 导出全部匹配记录（不受分页限制），筛选参数与列表逐项一致。
// 导出收款记录：勾选了行就只导勾选的，未勾选按筛选导全部。
function exportList(fields?: string[]) {
  exportPayments({
    period_from: periodFrom.value || undefined,
    period_to: periodTo.value || undefined,
    keyword: keyword.value,
    ...roomCascadeParams(cascade.value),
    ids: selectedIds.value.length ? selectedIds.value.join(',') : undefined,
    fields: fields?.length ? fields : undefined,
  })
}

async function load(p = page.value) {
  loading.value = true
  try {
    const res = await getPayments({
      page: p, pageSize,
      period_from: periodFrom.value || undefined,
      period_to: periodTo.value || undefined,
      keyword: keyword.value,
      ...roomCascadeParams(cascade.value),
      sort: sortKey.value || undefined,
      order: sortKey.value ? sortOrder.value : undefined,
      basis: basis.value,
    })
    if (res.data?.code === 0) {
      rows.value = res.data.data.items || []
      total.value = res.data.data.total || 0
      page.value = p
      summaryPaid.value = Number(res.data.data.summary?.paid || 0)
      summaryActual.value = Number(res.data.data.summary?.actual || 0)
    }
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  // 房源下拉数据：跨页拉全（服务端 pageSize 上限 100，写死会漏房）。
  getAllRooms().then((rooms) => { allRooms.value = rooms })
  load(1)
})
</script>
