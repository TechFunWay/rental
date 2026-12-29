<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="抄表账单" description="月度抄表、费用自动计算、收款与欠缴跟踪、收费单据">
      <template #actions>
      </template>
    </PageHeader>

    <!-- 筛选：桌面平铺，手机收成一行摘要 -->
    <FilterPanel ref="filterRef" :summary="billsFilterSummary" :active-count="billsFilterCount">
      <div class="flex flex-wrap items-center gap-3">
        <DateField v-model="periodFrom" type="month" class="!py-2 !w-[140px]" placeholder="账期开始" @change="load(1)" />
        <span class="text-xs text-muted-foreground shrink-0">至</span>
        <DateField v-model="periodTo" type="month" class="!py-2 !w-[140px]" placeholder="账期结束" @change="load(1)" />
        <select v-model="billType" class="input-field !py-2 !w-auto" @change="load(1)">
          <option value="">全部类型</option>
          <!-- 账单类型 = 开票时快照的缴费周期（后端 bill_type 筛选接受四个周期值）；
               选项与文案都从 utils/cycle.ts 取，避免再写死「月账单/季度账单」两项 -->
          <option v-for="o in payCycleOptions" :key="o.value" :value="o.value">{{ billTypeLabel(o.value) }}</option>
        </select>
        <select v-model="status" class="input-field !py-2 !w-auto" @change="load(1)">
          <option value="">全部状态</option>
          <option value="arrears">欠缴（含部分）</option>
          <option value="unpaid">未缴纳</option>
          <option value="partial">部分已缴</option>
          <option value="paid">已缴清</option>
        </select>
        <RoomCascadeFilters v-model="cascade" :rooms="allRooms" />
        <input v-model="keyword" class="input-field flex-1 min-w-[160px] !py-2" placeholder="搜索房号或租户…" @keyup.enter="applyFilters" />
        <button class="btn-brand !py-2" @click="applyFilters">查询</button>
        <button type="button" class="btn-ghost !py-2" @click="resetFilters">重置</button>
        <div class="sm:ml-auto text-sm text-muted-foreground whitespace-nowrap w-full sm:w-auto">
          本页合计：应收 <strong class="text-foreground tabular-nums">{{ fmtMoney(pageSum.total) }}</strong> 元 ·
          欠缴 <strong class="text-rose-500 tabular-nums">{{ fmtMoney(pageSum.arrears) }}</strong> 元
        </div>
      </div>
    </FilterPanel>

    <!-- 账单表 -->
    <div class="surface rounded-2xl overflow-visible">
      <!-- 功能按钮行：表格卡片顶部 -->
      <ListActionBar>
        <button v-if="ledgerStore.canEdit('bills')" class="btn-brand" @click="openGenerate">生成账单</button>
        <button class="btn-ghost" @click="downloadTemplate">下载模板</button>
        <button class="btn-ghost" @click="doExport()">导出{{ selectedCount ? `（已选 ${selectedCount}）` : '' }}</button>
        <ExportFieldsButton kind="bills" @export="(fields) => doExport(fields)" />
        <button class="btn-ghost" @click="openBillPdf">生成 PDF{{ selectedIds.length ? `（${selectedIds.length}）` : '' }}</button>
        <button class="btn-ghost" @click="openBatchPrint">打印单据</button>
        <button class="btn-ghost" @click="router.push({ name: 'BillTemplates' })">账单模板</button>
        <button v-if="ledgerStore.canFull('bills')" class="btn-ghost" @click="router.push({ name: 'ImportBills' })">导入</button>
        <button
          v-if="ledgerStore.canFull('bills') && selectedIds.length"
          class="btn-ghost text-destructive"
          :disabled="batchRunning"
          @click="batchDeleteSelected"
        >批量删除（{{ selectedIds.length }}）</button>
        <span v-if="selectedIds.length" class="inline-flex items-center gap-2 text-xs text-muted-foreground">
          已选 {{ selectedIds.length }} 张
          <button type="button" class="!p-0 !text-[11px] text-brand-600 hover:underline dark:text-brand-300" @click="selectedIds = []">清空</button>
        </span>
        <template #extra>
          <TableColumnSettings
            class="hidden md:inline-flex"
            :columns="billSettingsColumns"
            :visible="isVisible"
            :toggle="toggleColumn"
            :reset="resetColumns"
            :reset-widths="resetWidths"
            :sticky-action="stickyAction"
            :toggle-sticky-action="toggleStickyAction"
            show-sticky-toggle
          />
        </template>
      </ListActionBar>
      <div v-if="loading && bills.length === 0" class="text-sm text-muted-foreground py-12 text-center">加载中…</div>
      <div v-else-if="bills.length === 0" class="text-sm text-muted-foreground py-12 text-center">
        暂无账单。到「抄表」模块抄表开票（读数保存后账单自动生成），或点右上角「导入」批量建账。
        <div class="mt-3"><RouterLink to="/admin/meters" class="btn-ghost !py-1.5 inline-flex items-center">⚡ 去抄表开票</RouterLink></div>
      </div>
      <template v-else>
      <!-- 桌面端：全字段表格 -->
      <TableScroll class="hidden md:block" label="账单列表横向滚动区域">
        <table ref="tableRef" class="w-full text-sm min-w-[1200px] table-fixed" :class="{ 'sticky-table': stickyAction }" :style="tableStyle(visibleBillColumnKeys, 44)">
          <colgroup>
            <col style="width: 44px" />
            <col v-for="column in visibleBillColumns" :key="column.key" :style="{ width: `${widths[column.key]}px` }" />
          </colgroup>
          <thead>
            <tr class="text-left text-muted-foreground border-b border-border bg-muted/40">
              <th rowspan="2" class="w-11 px-3 py-2 text-center font-medium">
                <SelectionCheckbox label="选择本页全部账单" :checked="allPageSelected" :indeterminate="somePageSelected" @change="toggleAllPage" />
              </th>
              <th v-if="isVisible('period')" rowspan="2" class="relative py-2.5 px-3 font-medium align-bottom" :aria-sort="sortAria('period')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('period')">月份<span class="text-[10px]">{{ sortMark('period') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整月份列宽" @pointerdown="startResize($event, 'period')" @keydown="resizeKeydown($event, 'period')" @dblclick.stop="resetColumn('period')" @click.stop></span>
              </th>
              <th v-if="isVisible('room')" rowspan="2" class="relative py-2.5 px-3 font-medium align-bottom" :aria-sort="sortAria('room_no')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('room_no')">房号<span class="text-[10px]">{{ sortMark('room_no') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整房号列宽" @pointerdown="startResize($event, 'room')" @keydown="resizeKeydown($event, 'room')" @dblclick.stop="resetColumn('room')" @click.stop></span>
              </th>
              <th v-if="billDueFirst && isVisible('lease_end_date')" rowspan="2" class="relative py-2.5 px-3 font-medium align-bottom whitespace-nowrap">到期时间</th>
              <th v-if="isVisible('tenant')" rowspan="2" class="relative py-2.5 px-3 font-medium align-bottom" :aria-sort="sortAria('tenant_name')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('tenant_name')">租户<span class="text-[10px]">{{ sortMark('tenant_name') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整租户列宽" @pointerdown="startResize($event, 'tenant')" @keydown="resizeKeydown($event, 'tenant')" @dblclick.stop="resetColumn('tenant')" @click.stop></span>
              </th>
              <!-- 分组表头的 colspan 必须与下面真实列数一致：水表恒有，
                    电表/燃气表按表种开关增减（2026-10-30 粉丝反馈）。
                    原先是写死的 colspan="6" / "3"，但只有 3 个抄数子列，
                    导致整组表头右移 3 列、与数据错位——顺手一并修正。 -->
              <th v-if="readingColCount > 0" :colspan="readingColCount" class="py-2 px-3 font-medium text-center border-b border-border/60">抄数（上月 → 本月）</th>
              <th v-if="readingFeeColCount > 0" :colspan="readingFeeColCount" class="py-2 px-3 font-medium text-center border-b border-border/60">抄表费用</th>
              <th v-if="isVisible('sanitation')" rowspan="2" class="relative py-2.5 px-3 font-medium text-right align-bottom" :aria-sort="sortAria('sanitation_fee')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('sanitation_fee')">卫生费（元）<span class="text-[10px]">{{ sortMark('sanitation_fee') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整卫生费列宽" @pointerdown="startResize($event, 'sanitation')" @keydown="resizeKeydown($event, 'sanitation')" @dblclick.stop="resetColumn('sanitation')" @click.stop></span>
              </th>
              <!-- 房东口语叫「物业费」，与收费项目「管理费」是同一项，表头带说明避免对不上 -->
              <th v-if="isVisible('management')" rowspan="2" class="relative py-2.5 px-3 font-medium text-right align-bottom" title="即房东常说的物业费，按房源设置的默认金额计入账单" :aria-sort="sortAria('management_fee')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('management_fee')">管理费／物业费（元）<span class="text-[10px]">{{ sortMark('management_fee') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整管理费列宽" @pointerdown="startResize($event, 'management')" @keydown="resizeKeydown($event, 'management')" @dblclick.stop="resetColumn('management')" @click.stop></span>
              </th>
              <th v-if="isVisible('deposit')" rowspan="2" class="relative py-2.5 px-3 font-medium text-right align-bottom" title="入住押金：只在租户首张账单上收一次" :aria-sort="sortAria('deposit_fee')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('deposit_fee')">押金（元）<span class="text-[10px]">{{ sortMark('deposit_fee') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整押金列宽" @pointerdown="startResize($event, 'deposit')" @keydown="resizeKeydown($event, 'deposit')" @dblclick.stop="resetColumn('deposit')" @click.stop></span>
              </th>
              <th v-if="isVisible('payable')" rowspan="2" class="relative py-2.5 px-3 font-medium text-right align-bottom" :aria-sort="sortAria('payable')">
				<button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" title="应缴 = 本期租金、水电气与其他费用 + 上期结转；自定义订单为合并欠账金额" @click="toggleSort('payable')">本月应缴（元）<span class="text-[10px]">{{ sortMark('payable') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整本月应缴列宽" @pointerdown="startResize($event, 'payable')" @keydown="resizeKeydown($event, 'payable')" @dblclick.stop="resetColumn('payable')" @click.stop></span>
              </th>
              <th v-if="isVisible('paid')" rowspan="2" class="relative py-2.5 px-3 font-medium text-right align-bottom" :aria-sort="sortAria('paid_amount')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('paid_amount')">已收（元）<span class="text-[10px]">{{ sortMark('paid_amount') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整已收列宽" @pointerdown="startResize($event, 'paid')" @keydown="resizeKeydown($event, 'paid')" @dblclick.stop="resetColumn('paid')" @click.stop></span>
              </th>
              <th v-if="isVisible('arrears')" rowspan="2" class="relative py-2.5 px-3 font-medium text-right align-bottom" :aria-sort="sortAria('arrears')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('arrears')">欠缴额（元）<span class="text-[10px]">{{ sortMark('arrears') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整欠缴额列宽" @pointerdown="startResize($event, 'arrears')" @keydown="resizeKeydown($event, 'arrears')" @dblclick.stop="resetColumn('arrears')" @click.stop></span>
              </th>
              <th v-if="isVisible('status')" rowspan="2" class="relative py-2.5 px-3 font-medium align-bottom" :aria-sort="sortAria('status')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('status')">状态<span class="text-[10px]">{{ sortMark('status') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整状态列宽" @pointerdown="startResize($event, 'status')" @keydown="resizeKeydown($event, 'status')" @dblclick.stop="resetColumn('status')" @click.stop></span>
              </th>
              <th v-if="isVisible('created_at')" rowspan="2" class="relative py-2.5 px-3 font-medium align-bottom whitespace-nowrap" :aria-sort="sortAria('created_at')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('created_at')">创建时间<span class="text-[10px]">{{ sortMark('created_at') }}</span></button><span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整创建时间列宽" @pointerdown="startResize($event, 'created_at')" @keydown="resizeKeydown($event, 'created_at')" @dblclick.stop="resetColumn('created_at')" @click.stop></span></th>
              <th v-if="isVisible('updated_at')" rowspan="2" class="relative py-2.5 px-3 font-medium align-bottom whitespace-nowrap" :aria-sort="sortAria('updated_at')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('updated_at')">更新时间<span class="text-[10px]">{{ sortMark('updated_at') }}</span></button><span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整更新时间列宽" @pointerdown="startResize($event, 'updated_at')" @keydown="resizeKeydown($event, 'updated_at')" @dblclick.stop="resetColumn('updated_at')" @click.stop></span></th>
              <TableActionColumn tag="th" label="操作" padding="py-2.5 px-3" rowspan="2" class="align-bottom" :sticky="stickyAction" resizable @resize="startResize($event, 'operation')" @resize-keydown="resizeKeydown($event, 'operation')" @reset-width="resetColumn('operation')" />
            </tr>
            <tr class="text-left text-muted-foreground/80 text-xs border-b border-border">
              <th v-if="waterEnabled && isVisible('water_reading')" class="relative py-1.5 px-3 font-medium text-right">
                水表（吨）
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整水表读数列宽" @pointerdown="startResize($event, 'water_reading')" @keydown="resizeKeydown($event, 'water_reading')" @dblclick.stop="resetColumn('water_reading')" @click.stop></span>
              </th>
              <th v-if="elecEnabled && isVisible('elec_reading')" class="relative py-1.5 px-3 font-medium text-right">
                电表（度）
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整电表读数列宽" @pointerdown="startResize($event, 'elec_reading')" @keydown="resizeKeydown($event, 'elec_reading')" @dblclick.stop="resetColumn('elec_reading')" @click.stop></span>
              </th>
              <th v-if="gasEnabled && isVisible('gas_reading')" class="relative py-1.5 px-3 font-medium text-right">
                燃气表（方）
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整燃气表读数列宽" @pointerdown="startResize($event, 'gas_reading')" @keydown="resizeKeydown($event, 'gas_reading')" @dblclick.stop="resetColumn('gas_reading')" @click.stop></span>
              </th>
              <th v-if="waterEnabled && isVisible('water_fee')" class="relative py-1.5 px-3 font-medium text-right" :aria-sort="sortAria('water_fee')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('water_fee')">水费（元）<span class="text-[10px]">{{ sortMark('water_fee') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整水费列宽" @pointerdown="startResize($event, 'water_fee')" @keydown="resizeKeydown($event, 'water_fee')" @dblclick.stop="resetColumn('water_fee')" @click.stop></span>
              </th>
              <th v-if="elecEnabled && isVisible('elec_fee')" class="relative py-1.5 px-3 font-medium text-right" :aria-sort="sortAria('elec_fee')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('elec_fee')">电费（元）<span class="text-[10px]">{{ sortMark('elec_fee') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整电费列宽" @pointerdown="startResize($event, 'elec_fee')" @keydown="resizeKeydown($event, 'elec_fee')" @dblclick.stop="resetColumn('elec_fee')" @click.stop></span>
              </th>
              <th v-if="gasEnabled && isVisible('gas_fee')" class="relative py-1.5 px-3 font-medium text-right" :aria-sort="sortAria('gas_fee')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('gas_fee')">燃气费（元）<span class="text-[10px]">{{ sortMark('gas_fee') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整燃气费列宽" @pointerdown="startResize($event, 'gas_fee')" @keydown="resizeKeydown($event, 'gas_fee')" @dblclick.stop="resetColumn('gas_fee')" @click.stop></span>
              </th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="b in bills" :key="b.id" class="hover:bg-muted/30 transition-colors" :class="isArrears(b) ? 'bg-rose-500/[0.03]' : ''">
              <td class="px-3 py-2.5 text-center">
                <SelectionCheckbox :label="`选择 ${b.room_no} ${b.period} 账单`" :checked="isSelected(b.id)" @change="toggleSelected(b.id)" />
              </td>
              <td v-if="isVisible('period')" class="py-2.5 px-3 text-muted-foreground tabular-nums whitespace-nowrap">
                <span :title="coveredPeriodText(b.period, b.pay_cycle, b.coverage_end, b.coverage_start)">{{ b.period }}</span>
                <!-- GitHub issue #18（粉丝建议）：账期只有「年-月」，看不出实际起止日；
                     补一行年-月-日计租区间，与单据/手机卡片的「计租区间」同一算法。 -->
                <div class="text-[10px] leading-4 text-muted-foreground/80" :title="coveredDateRange(b.period, b.pay_cycle, b.coverage_end, b.coverage_start)">{{ coveredDateRange(b.period, b.pay_cycle, b.coverage_end, b.coverage_start) }}</div>
                <span v-if="coveredMonths(b.period, b.pay_cycle, b.coverage_end, b.coverage_start) > 1" class="badge shrink-0 ml-1 !px-1.5 !py-0.5 text-[11px] bg-indigo-500/10 text-indigo-600 dark:text-indigo-300" :title="cycleBadgeTitle(b.pay_cycle, b.period, b.coverage_end, b.cycle_billing, b.coverage_start)">{{ cycleLabel(b.pay_cycle) }}</span>
              </td>
              <td v-if="isVisible('room')" class="py-2.5 px-3 font-semibold text-foreground whitespace-nowrap" :title="b.room_no">{{ b.room_no }}</td>
              <td v-if="billDueFirst && isVisible('lease_end_date')" class="py-2.5 px-3 tabular-nums whitespace-nowrap">{{ b.lease_end_date || '—' }}</td>
              <td v-if="isVisible('tenant')" class="py-2.5 px-3 text-foreground whitespace-nowrap max-w-[120px] truncate" :title="b.tenant_name">{{ b.tenant_name || '—' }}</td>
              <td v-if="waterEnabled && isVisible('water_reading')" class="py-2.5 px-4 text-right align-middle tabular-nums text-muted-foreground whitespace-nowrap overflow-hidden" :title="waterReadingText(b)">{{ waterReadingText(b) }}</td>
              <td v-if="elecEnabled && isVisible('elec_reading')" class="py-2.5 px-4 text-right align-middle tabular-nums text-muted-foreground whitespace-nowrap overflow-hidden" :title="meterReadingText(b, 'elec')">{{ meterReadingText(b, 'elec') }}</td>
              <td v-if="gasEnabled && isVisible('gas_reading')" class="py-2.5 px-4 text-right align-middle tabular-nums text-muted-foreground whitespace-nowrap overflow-hidden" :title="meterReadingText(b, 'gas')">{{ meterReadingText(b, 'gas') }}</td>
              <td v-if="waterEnabled && isVisible('water_fee')" class="py-2.5 px-3 text-right tabular-nums">{{ fmtMoney(b.water_fee) }}</td>
              <td v-if="elecEnabled && isVisible('elec_fee')" class="py-2.5 px-3 text-right tabular-nums">{{ fmtMoney(b.elec_fee) }}</td>
              <td v-if="gasEnabled && isVisible('gas_fee')" class="py-2.5 px-3 text-right tabular-nums">{{ fmtMoney(b.gas_fee) }}</td>
              <td v-if="isVisible('sanitation')" class="py-2.5 px-3 text-right tabular-nums">{{ fmtMoney(b.sanitation_fee) }}</td>
              <td v-if="isVisible('management')" class="py-2.5 px-3 text-right tabular-nums">{{ fmtMoney(b.management_fee) }}</td>
              <!-- 押金：只在首张账单有值，其余账期显示 —（避免一列全是 0.00 看着乱） -->
              <td v-if="isVisible('deposit')" class="py-2.5 px-3 text-right tabular-nums">
                <span v-if="b.deposit_fee" class="text-amber-600 dark:text-amber-300 font-semibold">{{ fmtMoney(b.deposit_fee) }}</span>
                <span v-else class="text-muted-foreground">—</span>
              </td>
              <!-- 应缴 = 本期费用 + 上期结转。开了结转的台账里房东关心的是
                   「这户该交多少」，所以这一列显示 payable；有结转时把差额标出来，
                   否则用户会觉得「本期各项加起来怎么对不上这个数」。 -->
              <td v-if="isVisible('payable')" class="py-2.5 px-3 text-right tabular-nums font-bold text-foreground">
                {{ fmtMoney(payableOf(b)) }}
                <div v-if="carryInOf(b)" class="text-[10px] font-normal text-amber-600 dark:text-amber-300 whitespace-nowrap">
                  含上期结转 {{ carryInOf(b) > 0 ? '+' : '' }}{{ fmtMoney(carryInOf(b)) }}
                </div>
              </td>
              <td v-if="isVisible('paid')" class="py-2.5 px-3 text-right tabular-nums text-emerald-600 dark:text-emerald-400">{{ fmtMoney(b.paid_amount) }}</td>
              <td v-if="isVisible('arrears')" class="py-2.5 px-3 text-right tabular-nums" :class="isArrears(b) ? 'text-rose-500 font-semibold' : ''">{{ fmtMoney(arrearsOf(b)) }}</td>
              <td v-if="isVisible('status')" class="py-2.5 px-3">
                <div class="flex flex-col items-start gap-1">
                  <span class="badge" :class="statusClass(b)">{{ statusText(b) }}</span>
                  <span v-if="isCustomOrder(b)" class="badge !px-1.5 !py-0.5 text-[11px] bg-brand-500/10 text-brand-600 dark:text-brand-300">自定义单</span>
                  <span v-if="isTransferredSource(b)" class="badge !px-1.5 !py-0.5 text-[11px] bg-amber-500/10 text-amber-600 dark:text-amber-300" :title="transferredSourceMessage(b)">已转移·止收</span>
                </div>
              </td>
              <td v-if="isVisible('created_at')" class="py-2.5 px-3 text-muted-foreground text-xs tabular-nums whitespace-nowrap">{{ formatAuditTime(b.created_at) }}</td>
              <td v-if="isVisible('updated_at')" class="py-2.5 px-3 text-muted-foreground text-xs tabular-nums whitespace-nowrap">{{ formatAuditTime(b.updated_at) }}</td>
              <TableActionColumn tag="td" padding="py-2.5 px-3" :sticky="stickyAction">
                <button class="text-brand-600 dark:text-brand-300 hover:underline mr-2.5" @click="openDetail(b)">详情</button>
                <button v-if="ledgerStore.canEdit('bills') && !isTransferredSource(b) && !isCustomOrder(b)" class="text-brand-600 dark:text-brand-300 hover:underline mr-2.5" @click="openReading(b)">抄表</button>
                <button class="text-brand-600 dark:text-brand-300 hover:underline mr-2.5" @click="openReceipt(b)">单据</button>
                <button v-if="ledgerStore.canEdit('bills')" class="text-foreground hover:underline mr-2.5" :class="{ 'opacity-40 cursor-not-allowed': isTransferredSource(b) }" :aria-disabled="isTransferredSource(b)" :title="isTransferredSource(b) ? transferredSourceMessage(b) : undefined" @click="openEdit(b)">编辑</button>
                <button v-if="ledgerStore.canEdit('bills') && isArrears(b)" class="text-emerald-600 dark:text-emerald-400 hover:underline mr-2.5" :class="{ 'opacity-40 cursor-not-allowed': isTransferredSource(b) }" :aria-disabled="isTransferredSource(b)" :title="isTransferredSource(b) ? transferredSourceMessage(b) : undefined" @click="openPay(b)">{{ b.status === 'partial' ? '补缴' : '收款' }}</button>
                <button v-if="ledgerStore.canFull('bills')" class="text-destructive hover:underline" :class="{ 'opacity-40 cursor-not-allowed': isTransferredSource(b) }" :aria-disabled="isTransferredSource(b)" :title="isTransferredSource(b) ? transferredSourceMessage(b) : undefined" @click="remove(b)">删除</button>
              </TableActionColumn>
            </tr>
          </tbody>
        </table>
      </TableScroll>

      <!-- 手机端：卡片列表（紧凑版） -->
      <div class="md:hidden p-2 space-y-1.5">
        <div v-for="b in bills" :key="b.id" class="rounded-xl border border-border bg-surface/80 px-3 py-2.5 space-y-1.5" :class="isArrears(b) ? 'bg-rose-500/[0.04]' : ''">
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-1.5 min-w-0">
                  <SelectionCheckbox :label="`选择 ${b.room_no} ${b.period} 账单`" :checked="isSelected(b.id)" @change="toggleSelected(b.id)" />
                  <span class="text-sm font-semibold text-foreground break-all" :title="b.room_no">{{ b.room_no }}</span>
                <span class="text-[11px] text-muted-foreground tabular-nums whitespace-nowrap">{{ coveredPeriodText(b.period, b.pay_cycle, b.coverage_end, b.coverage_start) }}</span>
                <span v-if="coveredMonths(b.period, b.pay_cycle, b.coverage_end, b.coverage_start) > 1" class="badge shrink-0 !px-1.5 !py-0.5 text-[11px] bg-indigo-500/10 text-indigo-600 dark:text-indigo-300" :title="cycleBadgeTitle(b.pay_cycle, b.period, b.coverage_end, b.cycle_billing, b.coverage_start)">{{ cycleLabel(b.pay_cycle) }}</span>
                <span class="text-[11px] text-muted-foreground truncate max-w-[140px]" :title="b.tenant_name">{{ b.tenant_name || '—' }}</span>
              </div>
            </div>
            <span class="badge shrink-0 !px-1.5 !py-0.5 text-[11px]" :class="statusClass(b)">{{ statusText(b) }}</span>
          </div>

          <!-- 到期优先（催缴视图）：手机端也显示租约到期日 -->
          <div v-if="billDueFirst && b.lease_end_date" class="text-[11px] text-muted-foreground">租约到期 {{ b.lease_end_date }}</div>

          <div v-if="isCustomOrder(b) || isTransferredSource(b)" class="flex flex-wrap items-center gap-1">
            <span v-if="isCustomOrder(b)" class="badge !px-1.5 !py-0.5 text-[11px] bg-brand-500/10 text-brand-600 dark:text-brand-300">自定义单</span>
            <span v-if="isTransferredSource(b)" class="badge !px-1.5 !py-0.5 text-[11px] bg-amber-500/10 text-amber-600 dark:text-amber-300" :title="transferredSourceMessage(b)">已转移·止收</span>
          </div>

          <div class="text-[11px] text-muted-foreground tabular-nums rounded-md bg-muted/50 px-2 py-1.5">
            <div>
              <template v-if="waterEnabled">水 {{ waterReadingText(b, '→') }}</template>
              <template v-if="elecEnabled"> 电 {{ meterReadingText(b, 'elec') }}</template>
              <template v-if="gasEnabled"> 气 {{ meterReadingText(b, 'gas') }}</template>
            </div>
            <div class="mt-0.5">
              <template v-if="waterEnabled">水费 {{ fmtMoney(b.water_fee) }} 元</template>
              <template v-if="elecEnabled"> · 电费 {{ fmtMoney(b.elec_fee) }} 元</template>
              <template v-if="gasEnabled"> · 燃气 {{ fmtMoney(b.gas_fee) }} 元</template>
              · 卫生 {{ fmtMoney(b.sanitation_fee) }} 元 · 管理 {{ fmtMoney(b.management_fee) }} 元
            </div>
            <!-- 押金只在首张账单出现；手机端单独一行并标黄，避免和普通费用混在一起 -->
            <div v-if="b.deposit_fee" class="mt-0.5 text-amber-600 dark:text-amber-300 font-medium">押金 {{ fmtMoney(b.deposit_fee) }} 元（入住押金，退租时结算退还）</div>
          </div>

          <div class="flex items-end justify-between gap-2">
            <div class="text-[11px] text-muted-foreground">
              应付合计 <span class="text-sm font-bold text-foreground tabular-nums">{{ fmtMoney(payableOf(b)) }}</span> 元
              <div v-if="carryInOf(b)" class="text-[10px] text-amber-600 dark:text-amber-300 tabular-nums">
                含上期结转 {{ carryInOf(b) > 0 ? '+' : '' }}{{ fmtMoney(carryInOf(b)) }} 元
              </div>
            </div>
            <div class="text-[11px] text-right space-y-0">
              <div class="text-emerald-600 dark:text-emerald-400 tabular-nums">已收 {{ fmtMoney(b.paid_amount) }} 元</div>
              <div class="tabular-nums" :class="isArrears(b) ? 'text-rose-500 font-semibold' : 'text-muted-foreground'">欠缴 {{ fmtMoney(arrearsOf(b)) }} 元</div>
            </div>
          </div>

          <div class="flex items-center gap-4 pt-1.5 border-t border-border/60 text-xs">
            <button class="text-brand-600 dark:text-brand-300" @click="openDetail(b)">详情</button>
            <button v-if="ledgerStore.canEdit('bills') && !isTransferredSource(b) && !isCustomOrder(b)" class="text-brand-600 dark:text-brand-300" @click="openReading(b)">抄表</button>
            <button class="text-brand-600 dark:text-brand-300" @click="openReceipt(b)">单据</button>
            <button v-if="ledgerStore.canEdit('bills')" class="text-foreground" :class="{ 'opacity-40 cursor-not-allowed': isTransferredSource(b) }" :aria-disabled="isTransferredSource(b)" :title="isTransferredSource(b) ? transferredSourceMessage(b) : undefined" @click="openEdit(b)">编辑</button>
            <button v-if="ledgerStore.canEdit('bills') && isArrears(b)" class="text-emerald-600 dark:text-emerald-400" :class="{ 'opacity-40 cursor-not-allowed': isTransferredSource(b) }" :aria-disabled="isTransferredSource(b)" :title="isTransferredSource(b) ? transferredSourceMessage(b) : undefined" @click="openPay(b)">{{ b.status === 'partial' ? '补缴' : '收款' }}</button>
            <button v-if="ledgerStore.canFull('bills')" class="text-destructive ml-auto" :class="{ 'opacity-40 cursor-not-allowed': isTransferredSource(b) }" :aria-disabled="isTransferredSource(b)" :title="isTransferredSource(b) ? transferredSourceMessage(b) : undefined" @click="remove(b)">删除</button>
          </div>
        </div>
      </div>
      </template>
      <Pagination v-if="total > pageSize" :total="total" :page="page" :page-size="pageSize" @change="load" />
    </div>

    <!-- 编辑账单 -->
    <Modal v-model="showEdit" title="编辑账单" >
      <form v-if="editForm" class="space-y-4" novalidate @submit.prevent="saveEdit">
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">账期</label>
            <div class="flex items-center gap-2">
              <input v-model="editForm.period" class="input-field tabular-nums flex-1 min-w-0" placeholder="2026-09" />
              <span
                v-if="cycleMonths(editForm.pay_cycle) > 1"
                class="badge shrink-0 bg-indigo-500/10 text-indigo-600 dark:text-indigo-300"
                :title="editForm.cycle_billing
                  ? `${cycleLabel(editForm.pay_cycle)}整单：房租、包月水费与水电读数都按 ${cycleMonths(editForm.pay_cycle)} 个月一次`
                  : `${cycleLabel(editForm.pay_cycle)}账单覆盖 ${cycleMonths(editForm.pay_cycle)} 个月，租金与包月费用按 ${cycleMonths(editForm.pay_cycle)} 个月计（水电仍按月）`"
              >
                {{ cycleLabel(editForm.pay_cycle) }}<template v-if="editForm.cycle_billing">整单</template> · {{ coveredPeriodText(editForm.period, editForm.pay_cycle, editForm.coverage_end, editForm.coverage_start) }}
              </span>
            </div>
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">租户名</label>
            <input v-model="editForm.tenant_name" class="input-field" />
          </div>
        </div>
        <div class="grid grid-cols-1 sm:grid-cols-3 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">覆盖起始日</label>
            <DateField
              v-model="editForm.coverage_start"
              type="date"
              class="w-full tabular-nums"
              placeholder="选择覆盖起始日"
              :disabled="(editForm.paid_amount || 0) > 0.005"
              @change="onEditBillingBasisChange"
            />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">覆盖截止日</label>
            <DateField
              v-model="editForm.coverage_end"
              type="date"
              class="w-full tabular-nums"
              placeholder="选择覆盖截止日"
              :disabled="(editForm.paid_amount || 0) > 0.005"
              @change="onEditBillingBasisChange"
            />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">计费方式</label>
            <select v-model="editForm.calculation_mode" class="input-field" @change="onEditBillingBasisChange">
              <option value="auto">自动（默认）</option>
              <option value="daily_actual">按实际天数</option>
              <option value="daily_30">按固定 30 天</option>
              <option value="manual">手工金额</option>
            </select>
          </div>
        </div>
        <p v-if="(editForm.paid_amount || 0) > 0.005" class="text-[11px] text-amber-600 dark:text-amber-300 bg-amber-500/10 rounded-lg px-2.5 py-2">
          已收款账单不能修改覆盖区间；仍可核对读数、费用与自定义项目。修改并保存前会再次确认。
        </p>
        <div v-if="editForm.calculation_mode === 'manual'">
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">最终金额（元）</label>
          <input v-model.number="editForm.total_amount" type="number" :step="amountInputStep()" min="0" class="input-field" placeholder="留空按当前费用项求和" />
        </div>
        <p v-if="editExcludedNames" class="text-[11px] text-muted-foreground bg-muted/60 rounded-lg px-2.5 py-2">
          本租户不参与：{{ editExcludedNames }}。这些项目按 0 结算，相关输入已停用；如需调整请到「租户管理」修改收费项目勾选（历史账单不受影响）。
          <template v-if="editDisabledNames">
            <br />台账已停用：{{ editDisabledNames }}（在「账单 → 收费项目」里可重新启用）。
          </template>
        </p>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">租金（元）</label>
          <input v-model.number="editForm.rent" type="number" :step="amountInputStep()" min="0" class="input-field" :disabled="feeExcluded('rent')" />
        </div>
        <div class="rounded-xl border border-border p-3.5 space-y-3">
          <p class="text-xs font-semibold text-muted-foreground">抄表（上月 / 本月读数与单价）</p>
          <!-- 水费单独成块：可切换按吨（抄表）/ 包月（固定金额），包月不看读数 -->
          <div v-if="editForm && waterEnabled" class="rounded-lg bg-muted/60 p-2.5">
            <div class="flex items-center justify-between mb-1.5 gap-2">
              <span class="text-sm font-medium text-foreground flex items-center gap-2">
                水费
                <select v-if="!feeExcluded('water')" v-model="editForm.water_mode" class="input-field !py-1 !px-2 !w-auto text-base sm:text-sm" @change="onEditWaterModeChange">
                  <option value="meter">按吨计价</option>
                  <option value="monthly">包月</option>
                </select>
              </span>
              <span class="text-xs tabular-nums text-muted-foreground">
                费用预估 <strong class="text-foreground">{{ fmtMoney(feeExcluded('water') ? 0 : waterPreview(editForm)) }}</strong> 元
              </span>
            </div>
            <p v-if="feeExcluded('water')" class="text-[11px] text-muted-foreground">
              {{ feeDisabledByLedger('water') ? '「水费」已在收费项目里停用' : '本租户不参与水费收费' }}，出账费用为 0（读数仍会记录）。
            </p>
            <template v-else>
            <p v-if="editRoomBilling" class="text-[11px] text-muted-foreground mb-1.5">
              该房按租户设置：{{ editRoomBilling }}（切换计费方式会按对应口径的配置金额填入，仍可手改）
            </p>
            <label v-if="editForm.water_mode === 'monthly'" class="block">
              <span class="text-[11px] text-muted-foreground">包月金额（元/月）</span>
              <input v-model.number="editForm.water_price" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" />
            </label>
            <div v-else class="grid grid-cols-2 sm:grid-cols-3 gap-2">
              <label class="block">
                <span class="text-[11px] text-muted-foreground">上月读数（吨）</span>
                <input v-model.number="editForm.water_last" type="number" :step="meterInputStep('water')" class="input-field !px-2 !py-1.5 text-right" />
              </label>
              <label class="block">
                <span class="text-[11px] text-muted-foreground">本月读数（吨）</span>
                <input v-model.number="editForm.water_now" type="number" :step="meterInputStep('water')" class="input-field !px-2 !py-1.5 text-right" />
              </label>
              <label class="block">
                <span class="text-[11px] text-muted-foreground">单价（元/吨）</span>
                <input v-model.number="editForm.water_price" type="number" :step="amountInputStep()" class="input-field !px-2 !py-1.5 text-right" />
              </label>
            </div>
            </template>
          </div>
          <!-- 峰谷分时电费：分峰/谷两路读数与单价，电费 = 峰用量×峰价 + 谷用量×谷价 -->
          <div v-if="editForm?.elec_tou" class="rounded-lg bg-muted/60 p-2.5">
            <div class="flex items-center justify-between mb-1.5">
              <span class="text-sm font-medium text-foreground flex items-center gap-2">
                电费
                <span class="text-[11px] px-1.5 py-0.5 rounded-md bg-brand-500/10 text-brand-600 dark:text-brand-300">峰谷</span>
              </span>
              <span class="text-xs tabular-nums text-muted-foreground">
                费用预估 <strong class="text-foreground">{{ fmtMoney(feeExcluded('elec') ? 0 : touPreviewFee(editForm)) }}</strong> 元
              </span>
            </div>
            <p v-if="feeExcluded('elec')" class="text-[11px] text-muted-foreground">
              {{ feeDisabledByLedger('elec') ? '「电费」已在收费项目里停用' : '本租户不参与电费收费' }}，出账费用为 0（读数仍会记录）。
            </p>
            <div v-else class="space-y-2">
              <div class="grid grid-cols-2 sm:grid-cols-3 gap-2">
                <label class="block">
                  <span class="text-[11px] text-muted-foreground">上月峰（度）</span>
                  <input v-model.number="editForm.elec_peak_last" type="number" :step="meterInputStep('elec')" class="input-field !px-2 !py-1.5 text-right" />
                </label>
                <label class="block">
                  <span class="text-[11px] text-muted-foreground">本月峰（度）</span>
                  <input v-model.number="editForm.elec_peak_now" type="number" :step="meterInputStep('elec')" class="input-field !px-2 !py-1.5 text-right" />
                </label>
                <label class="block">
                  <span class="text-[11px] text-muted-foreground">峰价（元/度）</span>
                  <input v-model.number="editForm.elec_peak_price" type="number" :step="amountInputStep()" class="input-field !px-2 !py-1.5 text-right" />
                </label>
              </div>
              <div class="grid grid-cols-2 sm:grid-cols-3 gap-2">
                <label class="block">
                  <span class="text-[11px] text-muted-foreground">上月谷（度）</span>
                  <input v-model.number="editForm.elec_valley_last" type="number" :step="meterInputStep('elec')" class="input-field !px-2 !py-1.5 text-right" />
                </label>
                <label class="block">
                  <span class="text-[11px] text-muted-foreground">本月谷（度）</span>
                  <input v-model.number="editForm.elec_valley_now" type="number" :step="meterInputStep('elec')" class="input-field !px-2 !py-1.5 text-right" />
                </label>
                <label class="block">
                  <span class="text-[11px] text-muted-foreground">谷价（元/度）</span>
                  <input v-model.number="editForm.elec_valley_price" type="number" :step="amountInputStep()" class="input-field !px-2 !py-1.5 text-right" />
                </label>
              </div>
            </div>
          </div>
          <div v-for="m in meterBlocks" :key="m.lastKey" class="rounded-lg bg-muted/60 p-2.5">
            <div class="flex items-center justify-between mb-1.5">
              <span class="text-sm font-medium text-foreground">{{ m.label }}</span>
              <span class="text-xs tabular-nums text-muted-foreground">
                费用预估 <strong class="text-foreground">{{ fmtMoney(feeExcluded(m.feeKey) ? 0 : previewFee(editForm[m.lastKey], editForm[m.nowKey], editForm[m.priceKey])) }}</strong> 元
              </span>
            </div>
            <p v-if="feeExcluded(m.feeKey)" class="text-[11px] text-muted-foreground">
              {{ feeDisabledByLedger(m.feeKey) ? `「${m.label}」已在收费项目里停用` : `本租户不参与${m.label}收费` }}，出账费用为 0（读数仍会记录）。
            </p>
            <div v-else class="grid grid-cols-2 sm:grid-cols-3 gap-2">
              <label class="block">
                <span class="text-[11px] text-muted-foreground">上月读数（{{ m.unit }}）</span>
                <input v-model.number="editForm[m.lastKey]" type="number" :step="meterInputStep(m.kind)" class="input-field !px-2 !py-1.5 text-right" />
              </label>
              <label class="block">
                <span class="text-[11px] text-muted-foreground">本月读数（{{ m.unit }}）</span>
                <input v-model.number="editForm[m.nowKey]" type="number" :step="meterInputStep(m.kind)" class="input-field !px-2 !py-1.5 text-right" />
              </label>
              <label class="block">
                <span class="text-[11px] text-muted-foreground">单价（元/{{ m.unit }}）</span>
                <input v-model.number="editForm[m.priceKey]" type="number" :step="amountInputStep()" class="input-field !px-2 !py-1.5 text-right" />
              </label>
            </div>
          </div>
        </div>
        <div class="grid grid-cols-2 sm:grid-cols-3 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">卫生费（元）</label>
            <input v-model.number="editForm.sanitation_fee" type="number" :step="amountInputStep()" min="0" class="input-field" :disabled="feeExcluded('sanitation')" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">管理费／物业费（元）</label>
            <input v-model.number="editForm.management_fee" type="number" :step="amountInputStep()" min="0" class="input-field" :disabled="feeExcluded('management')" />
          </div>
          <!-- 押金：只在首张账单上出现。不参与「排除项」（服务端也不受它影响），
               这里始终可编辑，方便手动把押金改掉或清零。 -->
          <!-- 输入框必须始终渲染：此前写成 v-if="editForm.deposit_fee"，一旦押金改成
               0（或账单本来就没押金）输入框整个消失，再也补不回去，与上面「始终可编辑」
               的注释自相矛盾（2026-10-11 审计）。 -->
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">
              押金（元）
              <span class="font-normal text-[11px]">· 入住押金，只收一次，0 表示不收</span>
            </label>
            <input v-model.number="editForm.deposit_fee" type="number" :step="amountInputStep()" min="0" class="input-field" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">已收金额（元）</label>
            <input v-model.number="editForm.paid_amount" type="number" :step="amountInputStep()" min="0" class="input-field" />
          </div>
        </div>
        <BillExtraItemsEditor
          ref="extraItemsEditorRef"
          :model-value="editForm.extra_items"
          :excluded-keys="editExcludedFeeKeys"
          @update:model-value="onExtraItemsChange"
        />
        <p v-if="editSystemExtraAmount > 0.005" class="text-[11px] text-muted-foreground">
          另有系统按抄表生成的明细 {{ fmtMoney(editSystemExtraAmount) }} 元（如自定义表），已计入应付合计，不在此处编辑。
        </p>
        <div class="rounded-xl bg-muted p-3 text-sm flex items-center justify-between">
          <span class="text-muted-foreground">{{ editForm.calculation_mode === "manual" ? "最终金额（手工模式不重算）" : "应付合计（服务端按同口径重算）" }}</span>
          <strong class="text-foreground tabular-nums">{{ fmtMoney(previewTotal()) }} 元</strong>
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">备注</label>
          <!-- 备注是给房东留的活口径（水电另计、押金补多少、几号到几号的租期……），
               单行 input 装不下（2026-11-18 粉丝反馈「单据底部备注请留大一些编辑地方」）；
               换行会原样存进账单，单据/文本导出按行显示。 -->
          <textarea v-model="editForm.remark" class="input-field min-h-[72px]" rows="3" placeholder="选填，可多行，会显示并打印在单据底部" />
        </div>
        <p v-if="editError" class="text-sm text-destructive">{{ editError }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showEdit = false">取消</button>
          <button type="submit" class="btn-brand flex-1" :disabled="saving || editPreviewLoading">{{ saving ? '保存中…' : (editPreviewLoading ? '计算中…' : '保存') }}</button>
        </div>
      </form>
    </Modal>

    <!-- 自定义订单仅允许修改标题与备注，金额、来源、账期与收款记录保持不可变 -->
    <Modal v-model="showCustomOrderEdit" title="编辑自定义订单">
      <form v-if="customOrderEditForm" class="space-y-3" novalidate @submit.prevent="saveCustomOrderEdit">
        <p class="text-[11px] leading-relaxed text-muted-foreground">自定义订单仅可修改标题与备注；金额、来源、账期和收款记录不可更改。</p>
        <label class="block min-w-0">
          <span class="mb-1 block text-[11px] font-medium text-muted-foreground">订单标题 *</span>
          <input v-model="customOrderEditForm.title" class="input-field text-base sm:text-sm" maxlength="120" required :disabled="saving" />
        </label>
        <label class="block min-w-0">
          <span class="mb-1 block text-[11px] font-medium text-muted-foreground">备注</span>
          <input v-model="customOrderEditForm.note" class="input-field text-base sm:text-sm" maxlength="500" placeholder="选填，如欠账构成或结算说明" :disabled="saving" />
        </label>
        <p v-if="customOrderEditError" class="text-[11px] text-destructive">{{ customOrderEditError }}</p>
        <div class="flex gap-2 pt-1">
          <button type="button" class="btn-ghost flex-1 !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="saving" @click="showCustomOrderEdit = false">取消</button>
          <button type="submit" class="btn-brand flex-1 !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
        </div>
      </form>
    </Modal>

    <!-- 抄表开票弹窗：与抄表记录页共用（入口已迁至「抄表」模块，这里保留单间读数编辑） -->
    <MeterReadingModal v-model="showReading" :initial-bill="readingTarget" @saved="load(page)" />

    <!-- 收款：按项目缴（本期收哪些项目、各缴多少），生成收款流水 -->
    <Modal v-model="showPay" title="登记收款">
      <form v-if="payBillRow" class="space-y-4" novalidate @submit.prevent="savePay">
        <div class="rounded-xl bg-muted p-4 text-sm space-y-1.5">
          <div class="flex justify-between"><span class="text-muted-foreground">房号 / 租户</span><span class="font-semibold text-foreground">{{ payBillRow.room_no }} · {{ payBillRow.tenant_name || '—' }}</span></div>
          <div class="flex justify-between"><span class="text-muted-foreground">应付合计</span><span class="tabular-nums">{{ fmtMoney(payBillRow.total_amount) }} 元</span></div>
          <div class="flex justify-between"><span class="text-muted-foreground">已收</span><span class="tabular-nums">{{ fmtMoney(payBillRow.paid_amount) }} 元</span></div>
          <div class="flex justify-between"><span class="text-muted-foreground">欠缴额</span><strong class="text-rose-500 tabular-nums">{{ fmtMoney(arrearsOf(payBillRow)) }} 元</strong></div>
        </div>

        <div>
          <div class="flex items-center justify-between mb-1.5">
            <span class="text-xs font-semibold text-muted-foreground">按项目收款（勾选本期收的项目，金额可改）</span>
            <button type="button" class="text-xs text-brand-600 dark:text-brand-300" @click="fillAllArrears">补齐全部欠缴</button>
          </div>
          <div v-if="payItems.length" class="rounded-xl border border-border divide-y divide-border/60">
            <label v-for="it in payItems" :key="it.key" class="flex items-center gap-2.5 px-3 py-2 cursor-pointer">
              <input v-model="it.checked" type="checkbox" class="w-4 h-4 accent-indigo-500 shrink-0" @change="onPayItemCheck(it)" />
              <div class="min-w-0 flex-1">
                <div class="text-sm font-medium text-foreground truncate">{{ it.name }}</div>
                <div class="text-[11px] text-muted-foreground tabular-nums">
                  应付 {{ fmtMoney(it.amount) }}<template v-if="it.paid > 0"> · 已收 {{ fmtMoney(it.paid) }}</template><template v-if="it.detail"> · {{ it.detail }}</template>
                </div>
              </div>
              <input
                v-if="it.checked"
                :value="it.payAmount" type="number" :step="amountInputStep()" :min="it.arrears < -0.005 ? undefined : amountInputStep()"
                class="input-field !py-1.5 !px-2 text-right w-[104px] shrink-0"
                @input="onPayItemAmountInput(it, $event)"
              />
              <span v-else class="text-[11px] tabular-nums shrink-0" :class="it.arrears > 0.005 ? 'text-rose-500' : (it.arrears < -0.005 ? 'text-amber-600 dark:text-amber-300' : 'text-emerald-600 dark:text-emerald-400')">
                {{ it.arrears > 0.005 ? `欠 ${fmtMoney(it.arrears)}` : (it.arrears < -0.005 ? `减 ${fmtMoney(Math.abs(it.arrears))}` : '已清') }}
              </span>
            </label>
          </div>
          <p v-else class="text-xs text-muted-foreground bg-muted/60 rounded-lg px-3 py-2">
            该账单还没有费用明细（历史账单）。可直接填总额收款。
          </p>
        </div>

        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">本次收款合计（元）*</label>
          <input v-model.number="payAmount" aria-label="本次收款合计" type="number" :step="amountInputStep()" :min="amountInputStep()" class="input-field" required />
          <p v-if="payItems.length" class="text-[11px] text-muted-foreground mt-1">勾选项目的金额合计应等于本次收款合计；收款会记入收款记录。</p>
          <p v-if="billingDefaults.carryoverEnabled" class="mt-1 text-[11px] leading-relaxed text-muted-foreground">
            收不齐可先收一部分：把「本次收款合计」和勾选项目金额改成实际收到的金额，差额留在欠缴，之后点账单的「补缴」继续收。已开启「少交多交结转次月」，下期账单会自动并入未收欠款。
          </p>
          <p v-else class="mt-1 text-[11px] leading-relaxed text-muted-foreground">
            收不齐可先收一部分：把「本次收款合计」和勾选项目金额改成实际收到的金额，差额留在欠缴，之后点账单的「补缴」继续收。当前未开启「少交多交结转次月」，未收欠款不会自动并入下期；需要的话到台账设置里开启。
          </p>
          <div v-if="payRoundingHint" class="mt-2 rounded-lg border border-brand-500/20 bg-brand-500/10 px-3 py-2 text-xs leading-5 text-brand-700 dark:text-brand-200">
            {{ payRoundingHint }}
          </div>
        </div>
        <!-- 2026-12-13 粉丝需求：微信转账抹掉小数点（应收 508.34 实转 508），
             收款时要能记实收金额；入账金额仍决定账单核销，实收只进统计口径。 -->
        <div>
          <div class="flex items-center justify-between mb-1.5">
            <label class="text-xs font-semibold text-muted-foreground block">实际收款（元）</label>
            <span class="text-[11px] text-muted-foreground">不填即等于左上的本次收款合计</span>
          </div>
          <div class="flex items-center gap-2">
            <input
              v-model.number="payActual"
              aria-label="实际收款金额"
              type="number"
              :step="amountInputStep()"
              min="0"
              class="input-field flex-1"
              :placeholder="String(payAmount)"
              @input="payActualEdited = true"
            />
            <select v-model="payMethod" class="input-field w-[128px] shrink-0" aria-label="收款方式" :disabled="saving">
              <option v-for="opt in PAY_METHOD_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
            </select>
          </div>
          <p v-if="payActualOver > 0.004" class="mt-1 text-[11px] leading-relaxed text-amber-600 dark:text-amber-400">
            实收比本次收款合计多 {{ fmtMoney(payActualOver) }} 元：确认后按实收 {{ fmtMoney(payActual) }} 元入账，多出的部分计入已收并结转到下期。
          </p>
          <p v-else-if="payActualGap > 0.004" class="mt-1 text-[11px] leading-relaxed text-amber-600 dark:text-amber-400">
            比入账少 {{ fmtMoney(payActualGap) }} 元：账单仍按 {{ fmtMoney(payAmount) }} 元结清，差额只在「按实收」统计里体现。
          </p>
        </div>

        <!-- 收款时间 / 收款人（2026-12-22 粉丝建议）：默认当前时间与当前登记用户，可改回实际转账时间/经办人 -->
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">收款时间</label>
            <input v-model="payPaidAt" aria-label="收款时间" type="datetime-local" class="input-field" :disabled="saving" />
            <p class="mt-1 text-[11px] text-muted-foreground">默认现在，可改回租户实际转账时间。</p>
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">收款人</label>
            <input v-model="payPayee" aria-label="收款人" class="input-field" maxlength="60" placeholder="默认当前登记用户" :disabled="saving" />
            <p class="mt-1 text-[11px] text-muted-foreground">默认当前登记用户，可改为实际经办人。</p>
          </div>
        </div>

        <VoucherPicker
          ref="voucherPickerRef"
          v-model:ids="payVoucherIds"
          :bill-id="payBillRow?.id || 0"
          :disabled="saving"
        />

        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">备注</label>
          <input v-model="payNote" class="input-field" placeholder="选填，如现金/转账" />
        </div>
        <p v-if="payError" class="text-sm text-destructive">{{ payError }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showPay = false">取消</button>
          <button type="submit" class="btn-brand flex-1" :disabled="saving">{{ saving ? '登记中…' : '确认收款' }}</button>
        </div>
      </form>
    </Modal>

    <!-- 批量导入（v1.0.0 引入，重构中模板块丢失导致按钮点开无弹窗，现恢复） -->
    <!-- 批量导入：上传 → 预览核对（可改数据、逐行选新增/更新）→ 确定后逐条导入，弹窗不关 -->
    <!-- 单据：wide —— 单据是六列明细表，默认 512px 的弹窗会把最右侧的
         「金额 / 缴费状态」裁掉（issue #3 现象①），这里放宽到 4xl。 -->
    <Modal v-model="showReceipt" title="收费单据" wide>
      <div v-if="receiptBill">
        <div v-if="billTemplates.length || ledgerStore.canEdit('bills')" class="mb-3 flex flex-wrap items-center gap-2 print:hidden">
          <label for="receipt-template-select" class="text-xs text-muted-foreground shrink-0">单据样式</label>
          <select
            id="receipt-template-select"
            v-model.number="receiptTemplateId"
            class="input-field !w-auto !py-1.5 min-w-[160px] max-w-[240px]"
            aria-label="单据模板"
            :disabled="receiptTemplateLoading"
            @change="onReceiptTemplatePick"
          >
            <option :value="0">系统默认收费单据</option>
            <option v-for="t in billTemplates" :key="t.id" :value="t.id">{{ t.name }}{{ t.is_default ? '（默认）' : '' }}</option>
          </select>
          <span v-if="receiptTemplateLoading" class="text-xs text-muted-foreground">模板加载中…</span>
          <RouterLink :to="{ name: 'BillTemplates' }" class="text-xs text-brand-600 dark:text-brand-300 hover:underline" @click="showReceipt = false">管理模板</RouterLink>
        </div>
        <div v-if="receiptTemplateLoading" class="py-12 text-center text-sm text-muted-foreground">正在加载模板…</div>
        <BillTemplateReceipt
          v-else-if="activeReceiptTemplate"
          :content="activeReceiptTemplate.content"
          :paper="normalizeBillTemplatePaper(activeReceiptTemplate.paper)"
          :bill="receiptBill"
          :property="receiptProperty"
          :items="receiptItems"
        />
        <RentalReceipt v-else :bill="receiptBill" :property="receiptProperty" :items="receiptItems" :settings="receiptSettings" />
        <div class="flex flex-wrap items-center justify-end gap-3 mt-4 print:hidden">
          <div class="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
            <template v-if="activeReceiptTemplate">
              <span>模板纸张</span>
              <span class="text-foreground">{{ billTemplatePaperLabel(activeReceiptTemplate.paper) }}</span>
              <RouterLink :to="{ name: 'BillTemplates' }" class="text-brand-600 dark:text-brand-300 hover:underline" @click="showReceipt = false">在模板设置中修改</RouterLink>
            </template>
            <template v-else>
              <span>单据纸张</span>
              <ReceiptPaperPicker v-model:paper="receiptPaper" v-model:custom="customPaper" @update:paper="onPaperChange" @update:custom="onPaperChange" />
            </template>
          </div>
          <button class="btn-ghost" @click="showReceipt = false">关闭</button>
          <button class="btn-ghost" :disabled="receiptTemplateLoading" @click="copyReceiptText">📋 复制文本</button>
          <button class="btn-ghost" :disabled="receiptTemplateLoading" @click="downloadReceiptText">⬇ 导出 TXT</button>
          <ReceiptShareButton
            :bill="receiptBill"
            :items="receiptItems"
            :property="receiptProperty"
            :settings="receiptSettings"
            :text="activeReceiptTemplate ? receiptPlainText : undefined"
            :disabled="receiptTemplateLoading"
          />
          <button class="btn-ghost" :disabled="savingReceiptPdf || receiptTemplateLoading" @click="downloadReceiptPdf">{{ savingReceiptPdf ? '生成中…' : '⬇ 保存 PDF' }}</button>
          <button class="btn-brand" :disabled="receiptTemplateLoading" @click="printReceipt">🖨 打印</button>
        </div>
      </div>
    </Modal>

    <!-- 一键生成账单（2026-11-18 粉丝需求：租期到了不抄表就不出单，容易漏收）：
         后端与手动开票同一条建账链，同房同期已有账单自动跳过，可放心重复点。 -->
    <Modal v-model="showGenerate" title="一键生成账单">
      <p class="text-sm text-muted-foreground mb-3 leading-relaxed">
        给当前台账<span class="text-foreground">所有在租房间</span>生成所选账期的账单：
        租金按缴费周期到期的才计，押金只在该房首张账单收一次，自定义收费项目照常并入；
        水电燃气读数<strong class="text-foreground">留空待抄</strong>，生成后到「抄表」页录入读数会直接写进这张单。
        已有账单的房间自动跳过，重复执行不会多开。
      </p>
      <div class="w-48">
        <label class="text-xs font-semibold text-muted-foreground block mb-1.5">账期</label>
        <DateField v-model="genPeriod" type="month" />
      </div>
      <p v-if="genError" class="text-sm text-destructive mt-2">{{ genError }}</p>
      <div class="flex gap-3 pt-4">
        <button type="button" class="btn-ghost flex-1" @click="showGenerate = false">取消</button>
        <button type="button" class="btn-brand flex-1" :disabled="generating" @click="doGenerate">
          {{ generating ? '生成中…' : '立即生成' }}
        </button>
      </div>
    </Modal>

    <!-- 批量打印单据：选账期区间 → 预览数量 → 逐张分页打印 -->
    <Modal v-model="showBatchPrint" title="批量打印收费单据">
      <div class="space-y-4">
        <p class="text-sm text-muted-foreground leading-relaxed">
          按账期区间批量打印收费单据（每张一页，区间两端可留空表示不限）。导出数据用右上角「导出」。
        </p>
        <div class="flex flex-wrap items-center gap-2">
          <DateField v-model="batchFrom" type="month" class="!py-2 !w-[140px]" placeholder="起始账期" />
          <span class="text-xs text-muted-foreground shrink-0">至</span>
          <DateField v-model="batchTo" type="month" class="!py-2 !w-[140px]" placeholder="截止账期" />
          <button class="btn-brand !py-2" :disabled="batchLoading" @click="previewReceipts">{{ batchLoading ? '查询中…' : '查询预览' }}</button>
        </div>
        <p v-if="batchError" class="text-sm text-destructive">{{ batchError }}</p>
        <div v-if="batchQueried" class="rounded-xl bg-muted/60 px-3 py-2.5 text-sm text-foreground">
          共 <strong class="tabular-nums">{{ batchBills.length }}</strong> 张单据
          <span v-if="batchBills.length >= 500" class="text-amber-600 dark:text-amber-300 text-xs ml-1">已达单批上限 500 张，请缩小区间分批打印</span>
          <span v-else-if="batchBills.length === 0" class="text-muted-foreground text-xs ml-1">区间内没有账单</span>
        </div>
        <div class="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
          <template v-if="activeBatchTemplate">
            <span>模板纸张</span>
            <span class="text-foreground">{{ billTemplatePaperLabel(activeBatchTemplate.paper) }}</span>
            <span class="text-[11px]">（随所选模板统一，在模板设置中修改）</span>
          </template>
          <template v-else>
            <span>单据纸张</span>
            <ReceiptPaperPicker v-model:paper="receiptPaper" v-model:custom="customPaper" @update:paper="onPaperChange" @update:custom="onPaperChange" />
            <span class="text-[11px]">（设置保存在本机）</span>
          </template>
        </div>
        <div v-if="billTemplates.length || ledgerStore.canEdit('bills')" class="flex flex-wrap items-center gap-2">
          <label for="batch-template-select" class="text-xs text-muted-foreground shrink-0">单据样式</label>
          <select
            id="batch-template-select"
            v-model.number="batchTemplateId"
            class="input-field !w-auto !py-2 min-w-[170px] max-w-[260px]"
            aria-label="批量打印单据模板"
            :disabled="batchTemplateLoading"
            @change="onBatchTemplatePick"
          >
            <option :value="0">系统默认收费单据</option>
            <option v-for="t in billTemplates" :key="t.id" :value="t.id">{{ t.name }}{{ t.is_default ? '（默认）' : '' }}</option>
          </select>
          <span v-if="batchTemplateLoading" class="text-xs text-muted-foreground">模板加载中…</span>
          <RouterLink :to="{ name: 'BillTemplates' }" class="text-xs text-brand-600 dark:text-brand-300 hover:underline" @click="showBatchPrint = false">管理模板</RouterLink>
        </div>
        <div class="flex gap-3">
          <button class="btn-ghost flex-1" @click="showBatchPrint = false">关闭</button>
          <button class="btn-brand flex-1" :disabled="batchLoading || batchBills.length === 0" @click="startBatchPrint">开始打印</button>
        </div>
      </div>
    </Modal>

    <!-- 账单详情：全部费用项目逐项列出，附收款流水 -->
    <Modal v-model="showDetail" title="账单详情" wide>
      <div v-if="detailBill">
        <BillDetail :bill="detailBill" :items="detailItems" :payments="detailPayments" :fee-items="feeItems" :can-reverse="ledgerStore.canEdit('bills')" @reverse="openReverseFromDetail" />
        <div class="flex justify-end mt-4">
          <button class="btn-ghost" @click="showDetail = false">关闭</button>
        </div>
      </div>
    </Modal>

    <!-- 批量打印层：预览全部单据，打印时每张一页（工具栏不参与打印） -->
    <div v-if="batchPrinting" class="batch-print fixed inset-0 z-50 overflow-auto bg-white">
      <div class="sticky top-0 z-10 flex items-center justify-end gap-2 px-4 py-2.5 bg-white border-b border-border shadow-sm">
        <span class="text-xs text-muted-foreground mr-auto">共 {{ batchBills.length }} 张单据 · 纸张 {{ activeBatchTemplate ? billTemplatePaperLabel(activeBatchTemplate.paper) : paperSummary(receiptPaper, customPaper) }}</span>
        <div v-if="!activeBatchTemplate" class="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
          <span>纸张</span>
          <ReceiptPaperPicker v-model:paper="receiptPaper" v-model:custom="customPaper" @update:paper="onPaperChange" @update:custom="onPaperChange" />
        </div>
        <div v-if="billTemplates.length" class="flex items-center gap-1.5 text-xs text-muted-foreground">
          <span>样式</span>
          <select
            v-model.number="batchTemplateId"
            class="input-field !w-auto !py-1 !px-2 min-w-[140px] max-w-[200px]"
            aria-label="批量打印模板"
            :disabled="batchTemplateLoading"
            @change="onBatchTemplatePick"
          >
            <option :value="0">系统默认收费单据</option>
            <option v-for="t in billTemplates" :key="t.id" :value="t.id">{{ t.name }}{{ t.is_default ? '（默认）' : '' }}</option>
          </select>
          <span v-if="batchTemplateLoading">加载中…</span>
        </div>
        <button class="btn-brand !py-1.5 !px-3 text-xs" :disabled="batchTemplateLoading" @click="printBatch">🖨 打印</button>
        <button class="btn-ghost !py-1.5 !px-3 text-xs" :disabled="batchTemplateLoading" @click="exportBatchText">⬇ 导出全部文本</button>
        <button class="btn-ghost !py-1.5 !px-3 text-xs" @click="batchPrinting = false">关闭</button>
      </div>
      <div class="max-w-[794px] mx-auto py-5 space-y-6">
        <div v-if="batchTemplateLoading" class="py-10 text-center text-sm text-muted-foreground">正在加载模板…</div>
        <template v-else>
          <div v-for="(r, i) in batchBills" :key="i" class="receipt-page">
            <BillTemplateReceipt
              v-if="activeBatchTemplate"
              :content="activeBatchTemplate.content"
              :paper="normalizeBillTemplatePaper(activeBatchTemplate.paper)"
              :bill="r.bill"
              :property="batchProperty"
              :items="r.items"
            />
            <RentalReceipt v-else :bill="r.bill" :property="batchProperty" :items="r.items" :settings="receiptSettingsForBill(r.bill)" />
          </div>
        </template>
      </div>
    </div>

    <ConfirmDialog
      v-model="confirmState.show"
      :title="confirmState.title"
      :message="confirmState.message"
      confirm-type="danger"
      @confirm="confirmState.action?.()"
    />
    <ConfirmDialog
      v-model="batchConfirm.show"
      :title="batchConfirm.title"
      :message="batchConfirm.message"
      :confirm-text="batchConfirm.confirmText"
      :confirm-type="batchConfirm.danger ? 'danger' : 'primary'"
      @confirm="confirmBatch"
    />
    <BatchResultModal
      v-model="batchResult.show"
      :title="batchResult.title"
      :action="batchResult.action"
      :unit="batchResult.unit"
      :total="batchResult.total"
      :success-count="batchResult.success"
      :failed="batchResult.failed"
    />
    <BillPdfModal v-model="showBillPdf" :bill-ids="selectedIds" :default-template-id="preferredTemplateId" />
    <PaymentReverseModal v-model="showReverse" :payment="reverseTarget" @done="onPaymentReversed" />

    <!-- 单张「保存 PDF」的隐藏渲染台：与批量 PDF 共用同一个 BillPdfDocument / RentalReceipt 模板 -->
    <div v-if="showReceipt && receiptBill" ref="receiptPdfStage" class="bill-pdf-stage" aria-hidden="true">
      <BillPdfDocument :bill="receiptBill" :property="receiptProperty" :items="receiptItems" :template="activeReceiptTemplate" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter, RouterLink } from 'vue-router'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import BatchResultModal from '../components/BatchResultModal.vue'
import DateField from '../components/DateField.vue'
import FilterPanel from '../components/FilterPanel.vue'
import MeterReadingModal from '../components/MeterReadingModal.vue'
import BillDetail from '../components/BillDetail.vue'
import BillPdfModal from '../components/BillPdfModal.vue'
import BillPdfDocument from '../components/BillPdfDocument.vue'
import BillExtraItemsEditor from '../components/BillExtraItemsEditor.vue'
import PaymentReverseModal from '../components/PaymentReverseModal.vue'
import Modal from '../components/Modal.vue'
import PageHeader from '../components/PageHeader.vue'
import ListActionBar from '../components/ListActionBar.vue'
import SelectionCheckbox from '../components/SelectionCheckbox.vue'
import TableActionColumn from '../components/TableActionColumn.vue'
import { useTableSelection } from '../composables/useTableSelection'
import { batchResultOf, useBatchAction } from '../composables/useBatchAction'
import Pagination from '../components/Pagination.vue'
import RoomCascadeFilters from '../components/RoomCascadeFilters.vue'
import { emptyRoomCascade, roomCascadeFilterCount, roomCascadeParams, type RoomCascadeValue } from '../utils/roomCascade'
import TableScroll from '../components/TableScroll.vue'
import VoucherPicker from '../components/VoucherPicker.vue'
import TableColumnSettings from '../components/TableColumnSettings.vue'
import ExportFieldsButton from '../components/ExportFieldsButton.vue'
import { useLedgerStore } from '../stores/ledger'
import { useBusinessConfigStore } from '../stores/businessConfig'
import { normalizeReceiptSettings, useReceiptStore } from '../stores/receipt'
import { useAuthStore } from '../stores/auth'
import RentalReceipt from '../components/RentalReceipt.vue'
import BillTemplateReceipt from '../components/bill/BillTemplateReceipt.vue'
import ReceiptPaperPicker from '../components/ReceiptPaperPicker.vue'
import ReceiptShareButton from '../components/ReceiptShareButton.vue'
import { toast } from '../utils/toast'
import { formatDateTime } from '../utils/datetime'
import { billPdfFilename, downloadBlob, elementToPdfBlob } from '../utils/billPdf'
import { useResizableColumns } from '../composables/useResizableColumns'
import { billToText, downloadTextFile, safeTextFilename } from '../utils/receipt-text'
import { billTemplateHTMLToText, renderBillTemplate } from '../utils/bill-template'
import { useBillTemplatePicker } from '../composables/useBillTemplatePicker'
import { amountInputStep, formatMeterNumber, meterInputStep, meterUnitSuffix } from '../utils/meterDisplay'
import { copyPlainText } from '../utils/clipboard'
import { paymentRoundingLabel, roundPaymentAmount } from '../utils/payment'
import {
  applyReceiptPaper, billTemplatePaperLabel, loadCustomPaper, loadReceiptPaper, normalizeBillTemplatePaper, paperSummary, saveReceiptPaper,
  type CustomPaper, type ReceiptPaper,
} from '../utils/receiptPaper'
import {
  defaultBilling, fetchBillingDefaults, meterUnit, roomBillingSummary, type BillingDefaults,
} from '../utils/billing'
import { billTypeLabel, coveredDateRange, coveredMonths, coveredPeriodText, cycleLabel, cycleMonths, payCycleOptions, type PayCycle } from '../utils/cycle'
import {
  arrearsOf, batchDeleteBills, billExtraSignedAmount, carryInOf, createBill, currentPeriod, deleteBill, deleteCustomOrder, downloadTemplate, exportBills, fmtMoney,
  generateBills, getAllRooms, getBillDetail, getBillReceipts, getBills, getFeeItems, getRooms, isArrears,
  payableOf, payBill, payCustomOrder,
  PAY_METHOD_OPTIONS, type PayMethod, type PayExtras, previewBill, updateBill, updateCustomOrder,
  type Bill, type BillExtraItemInput, type BillItemDetail, type FeeItem, type PropertyMeta, type ReceiptEntry, type RoomView, type SortOrder,
} from '../api/rental'

const route = useRoute()
const router = useRouter()
const ledgerStore = useLedgerStore()
function formatAuditTime(s?: string): string {
  return s ? formatDateTime(s, '—') : '—'
}
const businessConfigStore = useBusinessConfigStore()
const receiptStore = useReceiptStore()
const authStore = useAuthStore()

const bills = ref<Bill[]>([])
const showBillPdf = ref(false)
// 勾选统一走 useTableSelection（2026-12-10）：跨页保留、本页全选、半选态一致。
const { selectedIds, selectedCount, allPageSelected, somePageSelected, isSelected, toggle: toggleSelected, toggleAllPage, clear: clearSelection } = useTableSelection(bills)

function openBillPdf() {
  if (!selectedIds.value.length) {
    toast('请先勾选要生成 PDF 的账单')
    return
  }
  showBillPdf.value = true
}
const allRooms = ref<RoomView[]>([])
// 收费项目定义：账单编辑里把排除的 key 翻译成名称
const feeItems = ref<FeeItem[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 20
const loading = ref(false)
const sortKey = ref('')
const sortOrder = ref<SortOrder>('asc')
const periodFrom = ref('')
const periodTo = ref('')
const billType = ref<'' | PayCycle>('')
const status = ref('')
const cascade = ref<RoomCascadeValue>(emptyRoomCascade())
const filterCommunity = computed(() => cascade.value.community)
const filterRoomId = computed(() => cascade.value.roomId)
watch(cascade, () => load(1), { deep: true })
const keyword = ref('')
const saving = ref(false)

// 全局默认（偏好设置 → 租房设置）：抄表预览里电/燃气单价的兜底值
const billingDefaults = ref<BillingDefaults>({ ...defaultBilling })

// 表种启停（2026-10-30 粉丝反馈「用不到的功能能不能关掉（电表 燃气表）」）：
// 关掉的表在账单列表的抄数/抄表费用列、编辑弹窗的输入块、手机卡片里都不再出现。
// 历史账单金额是快照，照旧显示（这里只管「这一列还显不显示」）。
const waterEnabled = computed(() => billingDefaults.value.waterEnabled)
const elecEnabled = computed(() => billingDefaults.value.elecEnabled)
const gasEnabled = computed(() => billingDefaults.value.gasEnabled)
// 抄数/抄表费用两组表头的合并列数，必须跟着真实列数走（见模板里的说明）。
const readingColCount = computed(() => {
  let count = waterEnabled.value && isVisible('water_reading') ? 1 : 0
  if (elecEnabled.value && isVisible('elec_reading')) count++
  if (gasEnabled.value && isVisible('gas_reading')) count++
  return count
})
const readingFeeColCount = computed(() => {
  let count = waterEnabled.value && isVisible('water_fee') ? 1 : 0
  if (elecEnabled.value && isVisible('elec_fee')) count++
  if (gasEnabled.value && isVisible('gas_fee')) count++
  return count
})
const billColumns = [
  { key: 'period', label: '月份', defaultWidth: 150, minWidth: 120 },
  { key: 'room', label: '房号', defaultWidth: 130, minWidth: 120 },
  { key: 'lease_end_date', label: '到期时间', defaultWidth: 110, minWidth: 90 },
  { key: 'tenant', label: '租户', defaultWidth: 130, minWidth: 90 },
  { key: 'water_reading', label: '水表抄数', defaultWidth: 210, minWidth: 190 },
  { key: 'elec_reading', label: '电表抄数', defaultWidth: 210, minWidth: 190 },
  { key: 'gas_reading', label: '燃气抄数', defaultWidth: 210, minWidth: 190 },
  { key: 'water_fee', label: '水费', defaultWidth: 100, minWidth: 80 },
  { key: 'elec_fee', label: '电费', defaultWidth: 100, minWidth: 80 },
  { key: 'gas_fee', label: '燃气费', defaultWidth: 100, minWidth: 80 },
  { key: 'sanitation', label: '卫生费', defaultWidth: 100, minWidth: 85 },
  { key: 'management', label: '管理/物业费', defaultWidth: 140, minWidth: 120 },
  { key: 'deposit', label: '押金', defaultWidth: 100, minWidth: 85 },
  { key: 'payable', label: '本月应缴', defaultWidth: 130, minWidth: 110 },
  { key: 'paid', label: '已收', defaultWidth: 110, minWidth: 90 },
  { key: 'arrears', label: '欠缴', defaultWidth: 110, minWidth: 90 },
  { key: 'status', label: '状态', defaultWidth: 100, minWidth: 80 },
  { key: 'created_at', label: '创建时间', defaultWidth: 170, minWidth: 150, defaultVisible: false },
  { key: 'updated_at', label: '更新时间', defaultWidth: 170, minWidth: 150, defaultVisible: false },
  { key: 'operation', label: '操作', defaultWidth: 300, minWidth: 240, hideable: false },
]
const { widths, startResize, resizeKeydown, resetColumn, resetWidths, tableStyle, isVisible, toggleColumn, resetColumns, stickyAction, toggleStickyAction, tableRef } = useResizableColumns('bills', billColumns, { actionColumnKey: 'operation' })
const billDueFirst = computed(() => businessConfigStore.value<boolean>('bill_due_first', false) === true)
const billSettingsColumns = computed(() => billColumns.filter((column) => {
  if (column.key === 'lease_end_date') return billDueFirst.value
  if (column.key === 'water_reading' || column.key === 'water_fee') return waterEnabled.value
  if (column.key === 'elec_reading' || column.key === 'elec_fee') return elecEnabled.value
  if (column.key === 'gas_reading' || column.key === 'gas_fee') return gasEnabled.value
  return true
}))
const visibleBillColumns = computed(() => billColumns.filter((column) => {
  if (column.key === 'water_reading' || column.key === 'water_fee') return waterEnabled.value && isVisible(column.key)
  if (column.key === 'elec_reading' || column.key === 'elec_fee') return elecEnabled.value
  if (column.key === 'gas_reading' || column.key === 'gas_fee') return gasEnabled.value
  return isVisible(column.key)
}))
const visibleBillColumnKeys = computed(() => visibleBillColumns.value.map((column) => column.key))

const showEdit = ref(false)
const editForm = ref<Bill | null>(null)
const editError = ref('')
const showCustomOrderEdit = ref(false)
const customOrderEditForm = ref<{ id: number; title: string; note: string } | null>(null)
const customOrderEditError = ref('')
const editPreviewLoading = ref(false)
const extraItemsEditorRef = ref<InstanceType<typeof BillExtraItemsEditor> | null>(null)
const editOriginalSnapshot = ref('')
const editOriginallyPaid = ref(false)
const builtinBillFeeKeys = new Set(['rent', 'water', 'elec', 'gas', 'sanitation', 'management', 'deposit'])
const editExcludedFeeKeys = computed(() => [...new Set([
  ...(editForm.value?.excluded_fees ?? []),
  ...(editForm.value?.disabled_fees ?? []),
])])

// 系统按抄表/合并欠账自动生成的明细（custom_meter_* / custom-order-source:* /
// __ 开头的内部行）不是「本单自定义费用」，编辑时不能回传 extra_items：
// 服务端的保留 key 校验会拒绝整张账单（custom_meter_1 报错）。这些金额由
// 服务端从原明细原样保留，这里只记下合计用于本地预览。
const systemExtraFeePrefixes = ['custom_meter_', 'custom-order-source:', '__']
const editSystemExtraAmount = ref(0)
function isSystemExtraKey(key: string): boolean {
  return systemExtraFeePrefixes.some((prefix) => key.startsWith(prefix))
}
function systemExtraTotalFromDetail(items: BillItemDetail[] | undefined): number {
  return Math.round((items ?? [])
    .filter((item) => isSystemExtraKey(item.key))
    .reduce((sum, item) => sum + Number(item.amount || 0), 0) * 100) / 100
}

function customItemsFromDetail(items: BillItemDetail[] | undefined): BillExtraItemInput[] {
  return (items ?? [])
    .filter((item) => !builtinBillFeeKeys.has(item.key) && !item.key.startsWith('deposit:') && !isSystemExtraKey(item.key))
    .map((item) => ({
      key: item.key,
      name: item.name,
      amount: Math.abs(item.amount),
      direction: item.amount < 0 ? ('subtract' as const) : ('add' as const),
      detail: item.detail,
      cycle: item.cycle,
    }))
}

function extraItemsTotal(items: BillExtraItemInput[] | undefined): number {
  if (!items) return 0
  const excluded = new Set(editExcludedFeeKeys.value)
  const total = items.reduce((sum, item, index) => {
    const key = item.key?.trim() || `extra_${index + 1}`
    if (excluded.has(key)) return sum
    return sum + billExtraSignedAmount(item)
  }, 0)
  return Math.round(total * 100) / 100
}

function onExtraItemsChange(items: BillExtraItemInput[] | undefined) {
  if (!editForm.value) return
  const previousExtra = Number(editForm.value.extra_amount || 0)
  // extra_amount 的口径包含系统生成的明细（自定义表等）：它们不由编辑器回传，
  // 但合计里必须有，否则预览合计会比服务端实际重算少一截。
  const nextExtra = Math.round((extraItemsTotal(items) + editSystemExtraAmount.value) * 100) / 100
  let nextError = ''
  editForm.value.extra_items = items
  editForm.value.extra_amount = nextExtra
  // 手工金额模式仍以 total_amount 为最终应收。自定义项目变化时按差额同步，
  // 既保留房东原先的手工调整，又避免明细变了、最终合计没变。
  if (editForm.value.calculation_mode === 'manual') {
    const nextTotal = Math.round((Number(editForm.value.total_amount || 0) + nextExtra - previousExtra) * 100) / 100
    editForm.value.total_amount = nextTotal
    if (nextTotal < 0) nextError = '自定义项目调整后最终金额为负，请手动调整最终金额'
  }
  editError.value = nextError
}

const showPay = ref(false)
const payBillRow = ref<Bill | null>(null)
const payAmount = ref(0)
const payNote = ref('')
const payError = ref('')
// 实收口径（2026-12-13 粉丝需求）：入账金额照旧核销账单，实收只用于统计。
const payActual = ref(0)
const payActualEdited = ref(false)
// 收款时间 / 收款人（2026-12-22 粉丝建议）：默认现在、当前登记用户。
const payPaidAt = ref('')
const payPayee = ref('')
const payMethod = ref<PayMethod>((localStorage.getItem('rental.pay_method_last') || '') as PayMethod)
const payVoucherIds = ref<number[]>([])
const voucherPickerRef = ref<InstanceType<typeof VoucherPicker> | null>(null)
// 差多少：正数=少收（抹零/打白条），负数=多收（按实收入账、多出部分结转下期）。
const payActualGap = computed(() => {
  const actual = payActual.value > 0 ? payActual.value : payAmount.value
  return Math.round((payAmount.value - actual) * 100) / 100
})
// 实收大于本次收款合计的部分：按实收入账、多出的计入已收并结转到下期。
const payActualOver = computed(() => Math.max(0, -payActualGap.value))

// datetime-local 输入框要的本地墙钟字符串 YYYY-MM-DDTHH:mm（不转 UTC）。
function localDateTimeInput(d = new Date()): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}
// 收款合计变了（勾选项目/补齐欠缴）且用户没手动改过实收时，实收跟着走。
watch(payAmount, (v) => {
  if (!payActualEdited.value) payActual.value = v
})
const roundedPayAmount = computed(() => roundPaymentAmount(payAmount.value, billingDefaults.value.paymentRounding))
const payRoundingHint = computed(() => {
  const mode = billingDefaults.value.paymentRounding
  if (mode === 'off') return ''
  const delta = Math.round((roundedPayAmount.value - payAmount.value) * 100) / 100
  if (Math.abs(delta) < 0.005) return `已开启${paymentRoundingLabel(mode)}，当前金额无需调整`
  const sign = delta > 0 ? '+' : ''
  return `已开启${paymentRoundingLabel(mode)}：原始 ¥${fmtMoney(payAmount.value)}，实际记账 ¥${fmtMoney(roundedPayAmount.value)}（${sign}${fmtMoney(delta)}）。项目分摊保持原始金额，差额单独记为抹零调整。`
})

const showReceipt = ref(false)
const receiptBill = ref<Bill | null>(null)
const receiptItems = ref<BillItemDetail[]>([])
const receiptProperty = ref<PropertyMeta>({ name: '', contact: '', note: '' })
const receiptSettings = computed(() => receiptSettingsForBill(receiptBill.value))

/** 单据、分享、文本与打印共用同一份生效设置：账单快照优先，旧单才继承用户设置。 */
function receiptSettingsForBill(bill: Bill | null | undefined) {
  return normalizeReceiptSettings(bill?.receipt_settings ?? receiptStore.settings)
}

// ---------- 账单模板（2026-12-26 粉丝需求：自定义排版套账单数据） ----------
// 与账单数据分离：模板只影响单据预览/打印/PDF/文本排版，不保存账单快照、不改账单金额。
// 模板列表、详情缓存、并发去重与两套选择状态统一放在 useBillTemplatePicker。
const {
  billTemplates,
  templateDetails,
  preferredTemplateId,
  receiptTemplateId,
  batchTemplateId,
  templatesLoaded,
  activeReceiptTemplate,
  activeBatchTemplate,
  receiptTemplateLoading,
  batchTemplateLoading,
  loadBillTemplates,
  ensureTemplateLoaded,
  loadSelectedReceiptTemplate,
  onReceiptTemplatePick,
  loadSelectedBatchTemplate,
  onBatchTemplatePick,
} = useBillTemplatePicker()

const receiptPlainText = computed(() => {
  if (!receiptBill.value || !activeReceiptTemplate.value) return ''
  return billTemplateHTMLToText(renderBillTemplate(activeReceiptTemplate.value.content, {
    bill: receiptBill.value,
    property: receiptProperty.value,
    items: receiptItems.value,
  }))
})

function batchEntryText(entry: ReceiptEntry): string {
  if (activeBatchTemplate.value) {
    return billTemplateHTMLToText(renderBillTemplate(activeBatchTemplate.value.content, {
      bill: entry.bill,
      property: batchProperty.value,
      items: entry.items,
    }))
  }
  return billToText(entry.bill, entry.items, batchProperty.value, receiptSettingsForBill(entry.bill))
}

// 账单详情：逐项列出费用项目（含自定义）的金额/已收/欠缴与收款流水
const showDetail = ref(false)
const detailBill = ref<Bill | null>(null)
const detailItems = ref<BillItemDetail[]>([])
interface DetailPayment {
  id: number; paid_at: string; amount: number; note: string
  items: { key: string; name: string; amount: number }[]
  payee?: string; actual_amount?: number; pay_method_label?: string
  reversed_at?: string | null; reverse_reason?: string; reversed_by_name?: string
}
const detailPayments = ref<DetailPayment[]>([])
const showReverse = ref(false)
const reverseTarget = ref<{ id: number; amount: number; paid_at: string; payee?: string; room_no?: string; tenant_name?: string; period?: string } | null>(null)

function openReverseFromDetail(paymentId: number) {
  const p = detailPayments.value.find((x) => x.id === paymentId)
  if (!p || !detailBill.value) return
  reverseTarget.value = {
    id: p.id, amount: Number(p.amount), paid_at: p.paid_at, payee: p.payee,
    room_no: detailBill.value.room_no, tenant_name: detailBill.value.tenant_name, period: detailBill.value.period,
  }
  showDetail.value = false
  showReverse.value = true
}

function onPaymentReversed() {
  void load(page.value)
}

// 批量导入改由 /admin/import/* 独立页面承载（2026-12-14 用户反馈弹窗显示不全），
// 返回列表时页面重挂载、自动刷新。

const pageSum = computed(() => {
  let t = 0
  let a = 0
  for (const b of bills.value) {
    // 已转移来源单只保留历史，欠缴由自定义订单承接；合计不能再算一次。
    if (isTransferredSource(b)) continue
    // 净口径（GitHub issue #18 粉丝反馈）：开启结转后，上期欠缴会作为 carry_in
    // 并入本期应缴——若逐行累加 payable/arrearsOf，上期那笔会被算两遍
    // （10月欠 1000 + 11月应缴 2000 = 显示 3000，实际净欠 2000）。
    // 每行只贡献「本期费用 − 已收」，结转不参与求和；多交为负会自然冲减欠缴，
    // 与统计分析「Σ账单合计 − Σ已收」同一口径。未开启结转时 carry_in 恒为 0，
    // 新旧算法结果逐字相同，老用户看到的数字不变。
    const total = Number(b.total_amount || 0)
    const paid = Number(b.paid_amount || 0)
    t += total
    a += total - paid
  }
  return { total: Math.round(t * 100) / 100, arrears: Math.max(Math.round(a * 100) / 100, 0) }
})

// 手机端筛选摘要行：当前月份 · 状态 · 关键词，以及非默认条件数（徽标）
const billsStatusText: Record<string, string> = { arrears: '欠缴（含部分）', unpaid: '未缴纳', partial: '部分已缴', paid: '已缴清' }
// 筛选摘要里的账单类型名：直接复用 cycle.ts 的 billTypeLabel（月/季/半年/年账单），
// 与筛选下拉、后端 bill_type 取值同源，新增周期时不会再出现摘要与下拉对不上。
const billsTypeText = computed<Record<string, string>>(() =>
  Object.fromEntries(payCycleOptions.map((o) => [o.value, billTypeLabel(o.value)])),
)
const billsFilterSummary = computed(() =>
  [
    periodFrom.value && periodTo.value ? `${periodFrom.value} ~ ${periodTo.value}` : periodFrom.value || periodTo.value || '全部月份',
    billsTypeText.value[billType.value] || null,
    billsStatusText[status.value] || '全部状态',
    filterCommunity.value || null,
    cascade.value.building || null,
    cascade.value.unit || null,
    cascade.value.floor || null,
    filterRoomId.value ? (allRooms.value.find((r) => r.id === filterRoomId.value)?.room_no || '指定房源') : null,
    keyword.value ? `“${keyword.value}”` : null,
  ].filter(Boolean).join(' · '),
)
// 徽标统计「非默认条件」：账期区间此前漏算，只填区间时列表已被过滤、徽标却是 0
// （2026-10-11 审计）。
const billsFilterCount = computed(() =>
  (periodFrom.value || periodTo.value ? 1 : 0) +
  (billType.value ? 1 : 0) + (status.value ? 1 : 0) + (keyword.value ? 1 : 0) +
  roomCascadeFilterCount(cascade.value))

const filterRef = ref<InstanceType<typeof FilterPanel> | null>(null)

// 周期角标的 title：显示文字只放周期名（季付/半年付/年付），所以 title 必须补上
// 「周期只管固定费、本单水电仍按月」这层说明——否则年付房在非到期月出的水电
// 账单带着「年付」角标，容易被误读成"这月收了 12 个月租金"。
// cycleBadgeTitle 周期角标的 title。默认口径是「固定费每 N 个月收一次、水电按月」；
// 整单按周期出账的账单（2026-12-01 粉丝反馈）里水电也是整周期的量，必须换文案。
function cycleBadgeTitle(cycle: string | undefined | null, period: string, coverageEnd?: string, cycleBilling?: boolean, coverageStart?: string): string {
  const months = coveredMonths(period, cycle, coverageEnd, coverageStart)
  const covered = coveredPeriodText(period, cycle, coverageEnd, coverageStart)
  if (cycleBilling) {
    return `${cycleLabel(cycle)}整单：房租与水电都按 ${months} 个月一次收 · 覆盖 ${covered}`
  }
  return `${cycleLabel(cycle)}：固定费每 ${months} 个月收一次，本单水电按月 · 覆盖 ${covered}`
}

function applyFilters() {
  load(1)
  filterRef.value?.collapse()
}

function resetFilters() {
  const cascadeChanged = roomCascadeFilterCount(cascade.value) > 0
  periodFrom.value = ''
  periodTo.value = ''
  billType.value = ''
  status.value = ''
  keyword.value = ''
  cascade.value = emptyRoomCascade()
  if (Object.keys(route.query).length > 0) {
    void router.replace({ query: {} })
  } else if (!cascadeChanged) {
    load(1)
  }
  filterRef.value?.collapse()
}

// 支持从首页总览带筛选进入（本月应收/已收/欠缴、历史欠缴、提醒与最近账单）
function applyRouteQuery() {
  const q = route.query
  const text = (v: unknown) => (typeof v === 'string' ? v.trim() : '')
  const month = (v: unknown) => {
    const m = text(v)
    return /^\d{4}-\d{2}$/.test(m) ? m : ''
  }
  periodFrom.value = month(q.period_from)
  periodTo.value = month(q.period_to)
  const st = text(q.status)
  status.value = ['arrears', 'unpaid', 'partial', 'paid'].includes(st) ? st : ''
  const bt = text(q.bill_type)
  const cycle = payCycleOptions.find((o) => o.value === bt)
  billType.value = cycle ? cycle.value : ''
  keyword.value = text(q.keyword)
}

watch(() => route.query, () => {
  applyRouteQuery()
  clearSelection()
  load(1)
})

function toggleSort(key: string) {
  if (sortKey.value === key) sortOrder.value = sortOrder.value === 'asc' ? 'desc' : 'asc'
  else {
    sortKey.value = key
    // 创建/更新时间首次点击默认最新在前，避免刚录入的记录排在最后一页。
    sortOrder.value = key === 'created_at' || key === 'updated_at' ? 'desc' : 'asc'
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

// meterBlocks 电/燃气抄表块（水费单独成块，因为可按吨/包月切换）。
// 峰谷分时账单的电费单独成块，这里剔除电费避免重复。
// feeKey 用于租户收费项目排除判断（被排除项目禁用输入并按 0 预估）
// 2026-10-30：关掉的表种不进这个列表，编辑账单时不再出现那两块输入。
// 与峰谷分时一起判断：先按表种开关剔除，再按峰谷剔除电费块。
const meterBlocks = computed(() => {
  const blocks = [
    { label: '电费', feeKey: 'elec', unit: meterUnit('elec'), lastKey: 'elec_last' as const, nowKey: 'elec_now' as const, priceKey: 'elec_price' as const, kind: 'elec' as const },
    { label: '燃气费', feeKey: 'gas', unit: meterUnit('gas'), lastKey: 'gas_last' as const, nowKey: 'gas_now' as const, priceKey: 'gas_price' as const, kind: 'gas' as const },
  ]
  return blocks.filter((m) => {
    if (m.kind === 'elec' && !elecEnabled.value) return false
    if (m.kind === 'gas' && !gasEnabled.value) return false
    if (m.kind === 'elec' && editForm.value?.elec_tou) return false
    return true
  })
})

function previewFee(last: number, now: number, price: number): number {
  const usage = now > last ? now - last : 0
  return Math.round(usage * price * 100) / 100
}

// touPreviewFee 峰谷分时电费预估（与服务端 elecFee 同口径）
function touPreviewFee(f: Bill | null): number {
  if (!f) return 0
  const peak = previewFee(f.elec_peak_last, f.elec_peak_now, f.elec_peak_price)
  const valley = previewFee(f.elec_valley_last, f.elec_valley_now, f.elec_valley_price)
  return Math.round((peak + valley) * 100) / 100
}

// ---------- 租户收费项目排除（账单快照 excluded_fees） ----------

// 台账停用的项目（disabled_fees 快照）：与租户排除项同口径——本期不计费。
// 停用只影响新账单；老账单快照里没有这一项，自然照旧计费。
function feeDisabledByLedger(key: string): boolean {
  return (editForm.value?.disabled_fees ?? []).includes(key)
}

function feeExcluded(key: string): boolean {
  return (editForm.value?.excluded_fees ?? []).includes(key) || feeDisabledByLedger(key)
}

// 排除项目的名称列表（编辑表单顶部提示用）
const editExcludedNames = computed(() => {
  const keys = editForm.value?.excluded_fees ?? []
  return keys.map((k) => feeItems.value.find((f) => f.key === k)?.name ?? k).join('、')
})

// 台账停用项目的名称列表（与上面的租户排除项分开提示：一个是「这户不收」，
// 一个是「整个台账不收」，房东看到的处理方式不同）
const editDisabledNames = computed(() => {
  const keys = editForm.value?.disabled_fees ?? []
  return keys.map((k) => feeItems.value.find((f) => f.key === k)?.name ?? k).join('、')
})

// waterPreview 水费预估：包月取每月固定金额（water_price 存的就是元/月）。
// 只有「整单按缴费周期出账」的账单才按覆盖月数放大（季付 ×3 / 半年付 ×6 /
// 年付 ×12）；默认的月账单仍是单月金额。按吨按用量 × 单价，不额外乘周期。
// ——与服务端 Bill.waterFee 同一口径（2026-12-01 粉丝反馈）。
function waterPreview(f: Pick<Bill, 'water_mode' | 'water_last' | 'water_now' | 'water_price' | 'pay_cycle'> & { cycle_billing?: boolean; period?: string; coverage_start?: string; coverage_end?: string } | null): number {
  if (!f) return 0
  if (f.water_mode === 'monthly') {
    const months = f.cycle_billing
      ? coveredMonths(f.period ?? '', f.pay_cycle, f.coverage_end, f.coverage_start)
      : 1
    return Math.round((f.water_price || 0) * Math.max(1, months) * 100) / 100
  }
  return previewFee(f.water_last, f.water_now, f.water_price)
}

function previewTotal(): number {
  const f = editForm.value
  if (!f) return 0
  if (f.calculation_mode === "manual") return Number(f.total_amount || 0)
  // 与服务端 recalc 同口径：被排除的项目按 0 计；押金不计入「排除项」——
  // 它是入住押金，服务端也不受 ExcludedFees 影响，必须原样加上，
  // 否则编辑账单时预览合计会比实际少一个押金。
  const t =
    (feeExcluded('rent') ? 0 : (f.rent || 0)) +
    (feeExcluded('water') ? 0 : waterPreview(f)) +
    (feeExcluded('elec') ? 0 : (f.elec_tou ? touPreviewFee(f) : previewFee(f.elec_last, f.elec_now, f.elec_price))) +
    (feeExcluded('gas') ? 0 : previewFee(f.gas_last, f.gas_now, f.gas_price)) +
    (feeExcluded('sanitation') ? 0 : (f.sanitation_fee || 0)) +
    (feeExcluded('management') ? 0 : (f.management_fee || 0)) +
    (f.deposit_fee || 0) + (f.extra_items !== undefined ? extraItemsTotal(f.extra_items) + editSystemExtraAmount.value : (f.extra_amount || 0))
  return Math.round(t * 100) / 100
}

// 该房当前按租户生效的计费与缴费设置（房源出参 billing），用于账单编辑时提示与预填
const editRoomBilling = computed(() => {
  const room = allRooms.value.find((r) => r.id === editForm.value?.room_id)
  return room ? roomBillingSummary(room.billing) : ''
})

// 指定计费方式下该房配置的金额（与后端 waterAmountForMode 同口径：
// 租户显式设置 → 全局默认），账单里切换方式时按它预填。
function configuredWaterAmount(mode: 'meter' | 'monthly'): number {
  const room = allRooms.value.find((r) => r.id === editForm.value?.room_id)
  if (room?.billing) {
    return mode === 'monthly' ? room.billing.water_monthly_fee : room.billing.water_meter_price
  }
  return mode === 'monthly' ? billingDefaults.value.waterMonthlyFee : billingDefaults.value.waterMeterPrice
}

// 切换水费计费方式：金额按新方式的配置金额填入（元/吨 ↔ 元/月 不能混用）
function onEditWaterModeChange() {
  const f = editForm.value
  if (!f) return
  f.water_price = configuredWaterAmount(f.water_mode === 'monthly' ? 'monthly' : 'meter')
}

function fmtRead(v: number, meter: 'water' | 'elec' | 'gas' = 'water'): string {
  return formatMeterNumber(v, meter)
}

// 抄表读数文案（带单位）：包月水费不看表读数，直接标"包月"；按吨显示 上月→本月 吨
function waterReadingText(b: Bill, sep = ' → '): string {
  if (b.water_mode === 'monthly') return '包月'
  return `${fmtRead(b.water_last, 'water')}${sep}${fmtRead(b.water_now, 'water')}${meterUnitSuffix(meterUnit('water'))}`
}

// 电/燃气读数文案（带单位）：上月 → 本月
function meterReadingText(b: Bill, which: 'elec' | 'gas'): string {
  const last = which === 'elec' ? b.elec_last : b.gas_last
  const now = which === 'elec' ? b.elec_now : b.gas_now
  return `${fmtRead(last, which)} → ${fmtRead(now, which)}${meterUnitSuffix(meterUnit(which))}`
}

function statusText(b: Bill) {
  if (b.status === 'paid') return '已缴清'
  if (b.status === 'partial') return '部分已缴'
  return '未缴纳'
}
function statusClass(b: Bill) {
  if (b.status === 'paid') return 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-300'
  if (b.status === 'partial') return 'bg-amber-500/10 text-amber-600 dark:text-amber-300'
  return 'bg-rose-500/10 text-rose-600 dark:text-rose-300'
}

function isCustomOrder(b: Bill): boolean {
  return Boolean(b.is_custom_order) || Boolean(b.remark?.startsWith('【自定义订单】'))
}

function isTransferredSource(b: Bill): boolean {
  return Boolean(b.copied_to_custom_order || b.custom_order_bill_id)
}

function transferredSourceMessage(b: Bill): string {
  return `来源账单已转移至自定义订单 #${b.custom_order_bill_id || '—'}，仅保留历史并停止收款，不能编辑、收款或删除`
}

async function load(p = page.value) {
  loading.value = true
  try {
    const res = await getBills({
      page: p, pageSize,
      period_from: periodFrom.value || undefined,
      period_to: periodTo.value || undefined,
      bill_type: billType.value || undefined,
      status: status.value, keyword: keyword.value,
      ...roomCascadeParams(cascade.value),
      sort: sortKey.value || undefined,
      order: sortKey.value ? sortOrder.value : undefined,
    })
    if (res.data?.code === 0) {
      bills.value = res.data.data.items || []
      total.value = res.data.data.total || 0
      page.value = p
    }
  } finally {
    loading.value = false
  }
}

async function loadRooms() {
  // 跨页拉全：服务端 pageSize 硬上限是 100，写死 100 在房源超过 100 间时
  // 会让小区/房源下拉缺项（2026-10-11 审计）。
  allRooms.value = await getAllRooms()
}

function doExport(fields?: string[]) {
  // 导出与列表使用同一套筛选条件；分页参数不参与，导出全部匹配账单。
  exportBills(undefined, periodFrom.value || undefined, periodTo.value || undefined, {
    bill_type: billType.value || undefined,
    status: status.value || undefined,
    keyword: keyword.value || undefined,
    ...roomCascadeParams(cascade.value),
    ids: selectedIds.value.length ? selectedIds.value.join(',') : undefined,
    fields: fields?.length ? fields : undefined,
  })
}

const confirmState = ref({ show: false, title: '', message: '', action: null as null | (() => Promise<void>) })

// 抄表开票弹窗入口已迁至「抄表」模块（MeterReadingModal 共享组件）；
// 账单列表点「抄表」仍可打开同一弹窗编辑该账单读数。
const showReading = ref(false)
const readingTarget = ref<Bill | null>(null)

function openReading(b?: Bill) {
  if (b && isTransferredSource(b)) {
    toast(transferredSourceMessage(b), 'error')
    return
  }
  if (b && isCustomOrder(b)) {
    toast('自定义订单没有抄表读数，不能使用抄表入口', 'error')
    return
  }
  readingTarget.value = b ?? null
  showReading.value = true
}

function parseCustomOrderRemark(remark: string): { title: string; note: string } {
  const body = remark.replace(/^【自定义订单】/, '')
  const separator = body.indexOf('｜')
  if (separator < 0) return { title: body, note: '' }
  return { title: body.slice(0, separator), note: body.slice(separator + 1) }
}

function openCustomOrderEdit(b: Bill) {
  const { title, note } = parseCustomOrderRemark(b.remark || '')
  customOrderEditForm.value = { id: b.id, title, note }
  customOrderEditError.value = ''
  showCustomOrderEdit.value = true
}

async function saveCustomOrderEdit() {
  const form = customOrderEditForm.value
  if (!form || saving.value) return
  if (!form.title.trim()) {
    customOrderEditError.value = '请填写订单标题'
    return
  }
  saving.value = true
  customOrderEditError.value = ''
  try {
    const res = await updateCustomOrder(form.id, { title: form.title.trim(), note: form.note.trim() })
    if (res.data?.code === 0) {
      showCustomOrderEdit.value = false
      await load(page.value)
    } else {
      customOrderEditError.value = res.data?.message || '保存失败'
    }
  } catch {
    customOrderEditError.value = '保存失败，请重试'
  } finally {
    saving.value = false
  }
}

function normalizeCoverageStartForEdit(value?: string | null): string {
  const raw = (value || '').trim()
  return /^\d{4}-\d{2}$/.test(raw) ? `${raw}-01` : raw
}

function normalizeCoverageEndForEdit(value?: string | null): string {
  const raw = (value || '').trim()
  const match = /^(\d{4})-(\d{2})$/.exec(raw)
  if (!match) return raw
  const year = Number(match[1])
  const month = Number(match[2])
  if (month < 1 || month > 12) return raw
  const day = new Date(Date.UTC(year, month, 0)).getUTCDate()
  return `${raw}-${String(day).padStart(2, '0')}`
}

async function openEdit(b: Bill) {
  if (isTransferredSource(b)) {
    toast(transferredSourceMessage(b), 'error')
    return
  }
  if (isCustomOrder(b)) {
    openCustomOrderEdit(b)
    return
  }
  editPreviewLoading.value = true
  editError.value = ''
  try {
    const res = await getBillDetail(b.id)
    if (res.data?.code !== 0 || !res.data.data?.bill) {
      toast(res.data?.message || '账单明细加载失败，请重试', 'error')
      return
    }
    const bill = res.data.data.bill as Bill
    const extraItems = customItemsFromDetail(res.data.data.items)
    editSystemExtraAmount.value = systemExtraTotalFromDetail(res.data.data.items)
    editForm.value = {
      ...b,
      ...bill,
      water_mode: bill.water_mode === 'monthly' ? 'monthly' : 'meter',
      calculation_mode: bill.calculation_mode || 'auto',
      extra_items: extraItems,
    }
    editForm.value.coverage_start = normalizeCoverageStartForEdit(editForm.value.coverage_start)
    editForm.value.coverage_end = normalizeCoverageEndForEdit(editForm.value.coverage_end)
    editForm.value.extra_amount = Math.round((extraItemsTotal(extraItems) + editSystemExtraAmount.value) * 100) / 100
    // 兼容历史账单只有 extra_amount、没有 bill_items 的情况：补一条可见的
    // 占位自定义项，避免打开编辑后空数组把原金额直接清零。有自定义表等
    // 系统明细时，extra_amount 里属于它们的那部分要扣掉，不能误当成历史占位。
    const legacyExtra = Math.round((Number(bill.extra_amount || 0) - editForm.value.extra_amount) * 100) / 100
    if (extraItems.length === 0 && Math.abs(legacyExtra) > 0.005) {
      // 赋值一个新的数组，确保 Vue 能感知到占位项出现（直接 push 原数组不触发更新）。
      editForm.value.extra_items = [...extraItems, {
        key: 'legacy_extra',
        name: '历史自定义费用',
        amount: Math.abs(legacyExtra),
        direction: legacyExtra < 0 ? 'subtract' : 'add',
        detail: '历史账单未留存费用明细，按原金额保留',
        cycle: 'monthly',
      }]
      editForm.value.extra_amount = Math.round((extraItemsTotal(editForm.value.extra_items) + editSystemExtraAmount.value) * 100) / 100
    }
    editOriginalSnapshot.value = JSON.stringify(editForm.value)
    editOriginallyPaid.value = (bill.paid_amount || 0) > 0.005
    showEdit.value = true
  } catch {
    toast('账单明细加载失败，请重试', 'error')
  } finally {
    editPreviewLoading.value = false
  }
}

async function onEditBillingBasisChange() {
  const f = editForm.value
  if (!f) return
  const options: Parameters<typeof previewBill>[2] = {}
  if (f.coverage_start) options.coverage_start = f.coverage_start
  if (f.coverage_end) options.coverage_end = f.coverage_end
  if (f.calculation_mode) options.calculation_mode = f.calculation_mode
  if (f.extra_items !== undefined) options.extra_items = f.extra_items
  editPreviewLoading.value = true
  editError.value = ''
  try {
    const res = await previewBill(f.room_id, f.period, options)
    if (res.data?.code === 0 && res.data.data?.bill) {
      const bill = res.data.data.bill
      f.coverage_start = bill.coverage_start
      f.coverage_end = bill.coverage_end
      f.calculation_mode = bill.calculation_mode || 'auto'
      f.rent = bill.rent
      f.sanitation_fee = bill.sanitation_fee
      f.management_fee = bill.management_fee
      f.deposit_fee = bill.deposit_fee
      f.water_price = bill.water_price
      f.extra_amount = bill.extra_amount
      f.total_amount = bill.total_amount
    } else {
      editError.value = res.data?.message || '费用预览失败'
    }
  } catch {
    editError.value = '费用预览失败，请重试'
  } finally {
    editPreviewLoading.value = false
  }
}

async function saveEdit() {
  const f = editForm.value
  if (!f || saving.value) return
  if (!/^\d{4}-\d{2}$/.test(f.period)) {
    editError.value = '账期格式应为 YYYY-MM'
    return
  }
  const extraError = extraItemsEditorRef.value?.validate()
  if (extraError) {
    editError.value = extraError
    return
  }
  if (editOriginallyPaid.value && JSON.stringify(f) !== editOriginalSnapshot.value) {
    confirmState.value = {
      show: true,
      title: '修改已收款账单',
      message: '该账单已收款。修改本单自定义费用或其他费用会重算应付金额，并可能影响按项目收款记录；请确认已核对收款流水后再保存。',
      action: persistEdit,
    }
    return
  }
  await persistEdit()
}

async function persistEdit() {
  const f = editForm.value
  if (!f || saving.value) return
  saving.value = true
  editError.value = ''
  try {
    // 账单编辑弹窗不维护抄表日期；响应里带回的 read_at 是展示用派生值，
    // 不能随整张表单回传成更新指令，避免误改抄表台账。
    const { read_at: _readAt, ...payload } = f
    const res = await updateBill(f.id, payload)
    if (res.data?.code === 0) {
      showEdit.value = false
      await load(page.value)
    } else {
      editError.value = res.data?.message || '保存失败'
    }
	} catch (err: any) {
		editError.value = err.response?.data?.message || '保存失败，请重试'
	} finally {
    saving.value = false
  }
}

// 收款弹窗状态：bill_items 明细行（含每项应付/已收/欠缴）+ 勾选收款
const CARRY_IN_PAY_KEY = '__carry_in__'
const payItems = ref<{ key: string; name: string; kind: string; amount: number; paid: number; arrears: number; detail: string; checked: boolean; payAmount: number }[]>([])

async function openPay(b: Bill) {
  if (isTransferredSource(b)) {
    toast(transferredSourceMessage(b), 'error')
    return
  }
  payBillRow.value = { ...b }
  payAmount.value = 0
  payNote.value = ''
  payError.value = ''
  payItems.value = []
  payActual.value = 0
  payActualEdited.value = false
  payPaidAt.value = localDateTimeInput()
  payPayee.value = String(authStore.user?.display_name || authStore.user?.username || '')
  payVoucherIds.value = []
  voucherPickerRef.value?.clear()
  showPay.value = true
  // 拉取费用明细（服务端算好每项应付/已收/欠缴），勾选金额默认填欠缴额。
  const res = await getBillDetail(b.id)
  if (res.data?.code === 0) {
    const rows = (res.data.data.items || []) as BillItemDetail[]
    payItems.value = rows.map((it) => ({
      key: it.key, name: it.name, kind: it.kind,
      amount: it.amount, paid: it.paid, arrears: it.arrears, detail: it.detail,
      // 正项与减项（负数，如协议减免）都要默认勾上：它们在同一个合计口径里，
      // 少勾减项会让「本次收款合计」比欠缴额多一截。
      checked: Math.abs(it.arrears) > 0.005,
      payAmount: Math.round(it.arrears * 100) / 100,
    }))
    // 上期结转没有 bill_items 行，但「欠缴额」= 本期费用 + 结转 − 已收 已含它。
    // 按项目收款要补一条虚拟结转行，否则勾选项目合计只等于 total−paid，
    // 与服务端按 payable−paid 校验的「剩余欠款」差一截（截图：应付 7,640.50、
    // 欠缴 7,620.50 差 20 → 「收款金额不能超过自定义订单剩余欠款」）。
    const carryIn = Number(b.carry_in || 0)
    if (Math.abs(carryIn) > 0.005) {
      const detailPayments = (res.data.data.payments || []) as { items?: { key: string; amount: number }[] }[]
      const carryAllocated = Math.round(detailPayments.reduce((sum, p) => sum + (p.items || [])
        .filter((x) => x.key === CARRY_IN_PAY_KEY)
        .reduce((acc, x) => acc + Number(x.amount || 0), 0), 0) * 100) / 100
      const carryArrears = Math.round((carryIn - carryAllocated) * 100) / 100
      if (Math.abs(carryArrears) > 0.005) {
        payItems.value.push({
          key: CARRY_IN_PAY_KEY,
          name: carryArrears > 0 ? '上期少交结转' : '上期多交结转',
          kind: 'carry',
          amount: carryIn,
          paid: carryAllocated,
          arrears: carryArrears,
          detail: carryIn > 0 ? '上期欠缴并入本期应缴' : '上期多交抵扣本期应缴',
          checked: true,
          payAmount: carryArrears,
        })
      }
    }
    payAmount.value = Math.round(payItems.value.reduce((s, it) => it.checked ? s + it.payAmount : s, 0) * 100) / 100
    if (!payActualEdited.value) payActual.value = payAmount.value
  }
}

function onPayItemCheck(it: { checked: boolean; payAmount: number; arrears: number }) {
  if (it.checked && Math.abs(it.payAmount || 0) <= 0.005) it.payAmount = Math.round(it.arrears * 100) / 100
  payAmount.value = Math.round(payItems.value.reduce((s, x) => x.checked ? s + (x.payAmount || 0) : s, 0) * 100) / 100
}

// 按项目收款里手动改了某一项的金额（如把减免从 −20 改成 −30）：
// 「本次收款合计」必须跟着重算，否则点确认会错误提示「勾选项目的金额合计应等于本次收款合计」。
// 直接读事件值赋值，不依赖 v-model 的更新时序。
function onPayItemAmountInput(it: { payAmount: number }, event: Event) {
  const raw = (event.target as HTMLInputElement | null)?.value ?? ''
  const value = raw === '' ? 0 : Number(raw)
  it.payAmount = Number.isFinite(value) ? value : 0
  payAmount.value = Math.round(payItems.value.reduce((s, x) => x.checked ? s + (Number(x.payAmount) || 0) : s, 0) * 100) / 100
}

// 勾选全部欠缴项目：金额填各项欠缴额，合计联动
function fillAllArrears() {
  for (const it of payItems.value) {
    if (Math.abs(it.arrears) > 0.005) {
      it.checked = true
      it.payAmount = Math.round(it.arrears * 100) / 100
    }
  }
  payAmount.value = Math.round(payItems.value.reduce((s, x) => x.checked ? s + (x.payAmount || 0) : s, 0) * 100) / 100
}

async function savePay() {
  const row = payBillRow.value
  if (row && isTransferredSource(row)) {
    payError.value = transferredSourceMessage(row)
    return
  }
  if (!row || payAmount.value <= 0) {
    payError.value = '收款金额必须大于 0'
    return
  }
  // 实收大于本次收款合计时（2026-12-22 粉丝反馈：租户多转了一点不能报错）：
  // 按实收金额入账，多出的部分计入已收并结转到下期；用户不必先改「本次收款合计」。
  const effectiveAmount = payActual.value > payAmount.value + 0.004
    ? Math.round(payActual.value * 100) / 100
    : payAmount.value
  saving.value = true
  payError.value = ''
  try {
    const items = payItems.value
      // 减项的分摊金额是负数：不能再用 payAmount > 0 把它过滤掉，
      // 否则勾选后合计 2541.5 与界面 2521.5 不等，永远提示「勾选项目的金额合计须等于本次收款合计」。
      .filter((it) => it.checked && Math.abs(it.payAmount || 0) > 0.005)
      .map((it) => ({ key: it.key, name: it.name, amount: Math.round(it.payAmount * 100) / 100 }))
    // 有明细的账单必须按项目分摊（合计=收款额）；历史账单（无明细）直接整额收。
    if (payItems.value.length > 0 && items.length === 0) {
      payError.value = '请先勾选本期收款的项目'
      return
    }
    if (items.length > 0) {
      const sum = Math.round(items.reduce((s, x) => s + x.amount, 0) * 100) / 100
      if (sum > effectiveAmount + 0.005) {
        payError.value = '勾选项目的金额合计不能大于本次收款合计'
        return
      }
      if (effectiveAmount <= payAmount.value + 0.004 && Math.abs(sum - payAmount.value) > 0.005) {
        payError.value = '勾选项目的金额合计应等于本次收款合计'
        return
      }
    }
    const extras: PayExtras = {}
    // 实收一律带上（等于入账时后端自己归 0）；不再依赖 @input 标记位，
    // 避免 v-model 与 @input 同挂一个节点时标记不生效。
    if (payActual.value > 0) {
      extras.actual_amount = Math.round(payActual.value * 100) / 100
    }
    if (payMethod.value) extras.pay_method = payMethod.value
    if (payVoucherIds.value.length) extras.voucher_ids = [...payVoucherIds.value]
    if (payPaidAt.value) extras.paid_at = payPaidAt.value
    if (payPayee.value.trim()) extras.payee = payPayee.value.trim()
    const res = isCustomOrder(row)
      ? await payCustomOrder(row.id, effectiveAmount, payNote.value, items.length ? items : undefined, extras)
      : await payBill(row.id, effectiveAmount, payNote.value, items.length ? items : undefined, extras)
    if (res.data?.code === 0) {
      if (payMethod.value) localStorage.setItem('rental.pay_method_last', payMethod.value)
      showPay.value = false
      await load(page.value)
    } else if (!isCustomOrder(row) && String(res.data?.message || '').includes('合并欠账专用收款入口')) {
      // 兜底：列表没带 is_custom_order 标记时普通接口会提示走专用入口，这里自动改走专用接口。
      const retry = await payCustomOrder(row.id, effectiveAmount, payNote.value, items.length ? items : undefined, extras)
      if (retry.data?.code === 0) {
        showPay.value = false
        await load(page.value)
      } else {
        payError.value = retry.data?.message || '登记失败'
      }
    } else {
      payError.value = res.data?.message || '登记失败'
    }
  } catch (error) {
    // 把服务端的真实原因显示出来（如「本次收款超过该项目欠缴金额」），
    // 不再统一吞成「登记失败，请重试」让人无从下手。
    const message = (error as { response?: { data?: { message?: string } } })?.response?.data?.message
    payError.value = message || '登记失败，请重试'
  } finally {
    saving.value = false
  }
}

async function openReceipt(b: Bill) {
  const res = await getBillDetail(b.id)
  if (res.data?.code === 0) {
    receiptBill.value = res.data.data.bill
    receiptItems.value = res.data.data.items || []
    receiptProperty.value = res.data.data.property
    if (!templatesLoaded.value) await loadBillTemplates()
    receiptTemplateId.value = preferredTemplateId.value
    if (receiptTemplateId.value) void loadSelectedReceiptTemplate(receiptTemplateId.value)
    showReceipt.value = true
    // 打开弹窗就落一次 @page，这样用浏览器菜单「打印 / 另存 PDF」（Ctrl+P）
    // 走的是同一张纸；此前只在点应用按钮时写入，直接 Ctrl+P 会退回兜底的 A5。
    applyReceiptPaper(receiptPaper.value, customPaper.value)
  }
}

// 打开账单详情：全部费用项目与收款流水
async function openDetail(b: Bill) {
  const res = await getBillDetail(b.id)
  if (res.data?.code === 0) {
    detailBill.value = res.data.data.bill
    detailItems.value = res.data.data.items || []
    detailPayments.value = res.data.data.payments || []
    showDetail.value = true
  }
}

function printReceipt() {
  if (receiptTemplateLoading.value) {
    toast('模板仍在加载，请稍候', 'error')
    return
  }
  applyReceiptPaper(receiptPaper.value, customPaper.value)
  window.print()
}

// 2026-12-15 粉丝反馈：原来的「打印 / 另存 PDF」只能唤起系统打印框，Windows 还得
// 自己选 Microsoft Print to PDF。这里补一个真正下载 PDF 的入口（和批量 PDF
// 共用同一张 BillPdfDocument / RentalReceipt 模板，设置、读数、版式完全一致）。
const receiptPdfStage = ref<HTMLElement | null>(null)
const savingReceiptPdf = ref(false)
async function downloadReceiptPdf() {
  if (!receiptBill.value || savingReceiptPdf.value) return
  savingReceiptPdf.value = true
  try {
    // 选了自定义模板但详情还在加载时，先等模板就绪再截图，避免导出成系统默认样式。
    if (receiptTemplateId.value > 0 && !activeReceiptTemplate.value) {
      const detail = await ensureTemplateLoaded(receiptTemplateId.value)
      if (!detail) {
        toast('模板加载失败，请切换回系统默认收费单据后重试', 'error')
        return
      }
    }
    await nextTick()
    const element = receiptPdfStage.value?.querySelector<HTMLElement>('.bill-pdf-document')
    if (!element) throw new Error('单据渲染失败')
    const paper = activeReceiptTemplate.value ? normalizeBillTemplatePaper(activeReceiptTemplate.value.paper) : 'a4'
    const blob = await elementToPdfBlob(element, paper)
    downloadBlob(blob, billPdfFilename({ bill: receiptBill.value, items: receiptItems.value } as unknown as ReceiptEntry))
    toast('已保存 PDF')
  } catch (e: any) {
    toast(e?.message || '生成 PDF 失败，请重试', 'error')
  } finally {
    savingReceiptPdf.value = false
  }
}

// ---------- 一键生成账单（2026-11-18 粉丝需求） ----------
// 接口早已存在（POST /rental/bills/generate）但没有界面入口——这次接上。
// 后端复用手动开票同一条建账链（newBillFromRoom → 自定义项目 → recalc），
// 幂等靠「同房同月唯一」：已有账单的房间计入 skipped，绝不重复开。
const showGenerate = ref(false)
const genPeriod = ref(currentPeriod())
const generating = ref(false)
const genError = ref('')
function openGenerate() {
  genPeriod.value = currentPeriod()
  genError.value = ''
  showGenerate.value = true
}
async function doGenerate() {
  if (!genPeriod.value) {
    genError.value = '请选择账期'
    return
  }
  generating.value = true
  genError.value = ''
  try {
    const res = await generateBills(genPeriod.value)
    if (res.data?.code === 0) {
      const d = (res.data.data || {}) as { created?: number; skipped?: number }
      toast(`已生成 ${d.created || 0} 张账单${d.skipped ? `，跳过 ${d.skipped} 间（已有账单或本期不出账）` : ''}`)
      showGenerate.value = false
      await load(1)
    } else {
      genError.value = res.data?.message || '生成失败'
    }
  } catch {
    genError.value = '生成失败，请重试'
  } finally {
    generating.value = false
  }
}

// ---------- 文本单据（2026-11-18 粉丝需求：图片发微信不打开就失效） ----------
// 与打印/PDF 同源：明细直接用 bills/:id 的 items 出参，前端不重算金额。
async function copyReceiptText() {
  if (!receiptBill.value || receiptTemplateLoading.value) return
  const text = activeReceiptTemplate.value
    ? receiptPlainText.value
    : billToText(receiptBill.value, receiptItems.value, receiptProperty.value, receiptSettings.value)
  const ok = await copyPlainText(text)
  if (ok) toast('已复制单据文本，去聊天窗口粘贴即可')
  else toast('浏览器不允许直接复制，请用「导出 TXT」下载', 'error')
}
function downloadReceiptText() {
  if (!receiptBill.value || receiptTemplateLoading.value) return
  downloadTextFile(
    safeTextFilename('收费单据', receiptBill.value.period, receiptBill.value.room_no),
    activeReceiptTemplate.value
      ? receiptPlainText.value
      : billToText(receiptBill.value, receiptItems.value, receiptProperty.value, receiptSettings.value),
  )
  toast('已导出文本单据')
}
function exportBatchText() {
  if (!batchBills.value.length) return
  if (batchTemplateLoading.value) {
    toast('模板仍在加载，请稍候', 'error')
    return
  }
  const range = `${batchFrom.value || '全部'}~${batchTo.value || '全部'}`
  const text = batchBills.value
    .map((entry) => batchEntryText(entry))
    .join('\n\n' + '─'.repeat(24) + '\n\n')
  downloadTextFile(`收费单据-${range}.txt`, text)
  toast(`已导出 ${batchBills.value.length} 张文本单据`)
}

// ---------- 批量打印收费单据 ----------

// 单据纸张：打印设备属性，保存在本机（localStorage），单张与批量共用
const receiptPaper = ref<ReceiptPaper>(loadReceiptPaper())
// 自定义纸张尺寸（针式打印纸/发货单）：与预设共存，选中「自定义尺寸…」时生效。
const customPaper = ref<CustomPaper>(loadCustomPaper())
function onPaperChange() {
  saveReceiptPaper(receiptPaper.value)
  // 立即重写 @page，让预览层的工具栏改动当场生效
  applyReceiptPaper(receiptPaper.value, customPaper.value)
}

// 自定义模板自带纸张大小（A4/A5）：模板加载或切换后同步本机 @page，
// 让单据弹窗预览、下载 PDF 与浏览器打印都按模板纸张走，三处不再各用一套。
function applyTemplatePaper(tpl: { paper?: string } | null | undefined) {
  if (!tpl) return
  const next = normalizeBillTemplatePaper(tpl.paper)
  if (receiptPaper.value !== next) {
    receiptPaper.value = next
    saveReceiptPaper(next)
  }
  applyReceiptPaper(next, customPaper.value)
}
watch(() => activeReceiptTemplate.value?.id, () => applyTemplatePaper(activeReceiptTemplate.value))
watch(() => activeBatchTemplate.value?.id, () => {
  if (showBatchPrint.value || batchPrinting.value) applyTemplatePaper(activeBatchTemplate.value)
})

const showBatchPrint = ref(false)
const batchLoading = ref(false)
const batchError = ref('')
const batchFrom = ref('')
const batchTo = ref('')
const batchQueried = ref(false)
const batchBills = ref<ReceiptEntry[]>([])
const batchProperty = ref<PropertyMeta>({ name: '', contact: '', note: '' })
const batchPrinting = ref(false)

async function openBatchPrint() {
  if (!templatesLoaded.value) await loadBillTemplates()
  batchFrom.value = currentPeriod()
  batchTo.value = currentPeriod()
  batchQueried.value = false
  batchBills.value = []
  batchError.value = ''
  batchTemplateId.value = preferredTemplateId.value
  if (batchTemplateId.value) void loadSelectedBatchTemplate(batchTemplateId.value)
  showBatchPrint.value = true
}

async function previewReceipts() {
  batchLoading.value = true
  batchError.value = ''
  try {
    const res = await getBillReceipts(batchFrom.value, batchTo.value)
    const env = res.data
    if (env?.code === 0 && env.data) {
      batchBills.value = env.data.bills || []
      batchProperty.value = env.data.property || { name: '', contact: '', note: '' }
      batchQueried.value = true
    } else {
      batchError.value = env?.message || '查询失败'
    }
  } catch {
    batchError.value = '查询失败，请重试'
  } finally {
    batchLoading.value = false
  }
}

// 进入全屏预览层并直接拉起打印；纸张在打印时写入 @page。
// 必须先关掉配置弹窗：Modal 是 teleport 到 body 的 z-50，DOM 顺序在全屏
// 预览层（#app 内）之后，不关会叠在预览层上面挡住单据（粉丝反馈"打印要
// 取消 2 次才出"的界面来源之一）。
async function startBatchPrint() {
  if (!batchBills.value.length) return
  if (batchTemplateId.value > 0 && !activeBatchTemplate.value) {
    const detail = await ensureTemplateLoaded(batchTemplateId.value)
    if (!detail) {
      batchTemplateId.value = 0
      toast('模板加载失败，已切换回系统默认收费单据，请确认后重新打印', 'error')
      return
    }
  }
  showBatchPrint.value = false
  batchPrinting.value = true
  await nextTick()
  printBatch()
}

function printBatch() {
  if (batchTemplateLoading.value) {
    toast('模板仍在加载，请稍候', 'error')
    return
  }
  applyReceiptPaper(receiptPaper.value, customPaper.value)
  window.print()
}


function remove(b: Bill) {
  if (isTransferredSource(b)) {
    toast(transferredSourceMessage(b), 'error')
    return
  }
  if (isCustomOrder(b)) {
    if (Number(b.paid_amount || 0) > 0.005) {
      toast('已有收款记录的自定义订单不能删除', 'error')
      return
    }
    confirmState.value = {
      show: true,
      title: '删除自定义订单',
      message: `确定删除 ${b.period} ${b.room_no} 的自定义订单？删除后来源账单将恢复为可编辑、可收款状态；已有收款记录时不能删除。`,
      action: async () => {
        const res = await deleteCustomOrder(b.id)
        if (res.data?.code !== 0) {
          toast(res.data?.message || '删除失败', 'error')
          return
        }
        toast('自定义订单已删除')
        await load(page.value)
      },
    }
    return
  }
  confirmState.value = {
    show: true,
    title: '删除账单',
    message: `确定删除 ${b.period} ${b.room_no} 的账单？该操作不可恢复。`,
    action: async () => {
      const res = await deleteBill(b.id)
      if (res.data?.code !== 0) {
        toast(res.data?.message || '删除失败', 'error')
        return
      }
      toast('已删除')
      await load(page.value)
    },
  }
}

// ---------- 批量删除账单（2026-12-25 用户需求） ----------
// 已有收款记录或已收金额、来源账单已转移、已有收款的自定义订单都会跳过并说明原因；
// 其余账单（含无收款的自定义订单）正常删除。
const { confirm: batchConfirm, result: batchResult, running: batchRunning, execute: runBatch, confirmRun: confirmBatch } = useBatchAction()

function batchDeleteSelected() {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  runBatch({
    title: '批量删除账单结果',
    action: '删除',
    unit: '张',
    confirmMessage: `确定删除选中的 ${ids.length} 张账单？已有收款记录或已收金额、来源账单已转移、已有收款的自定义订单不能删除，将跳过并在结果里说明原因。`,
    danger: true,
    run: async () => batchResultOf(await batchDeleteBills(ids)),
    onDone: async () => {
      clearSelection()
      await load(page.value)
    },
  })
}

onMounted(async () => {
  applyRouteQuery()
  billingDefaults.value = await fetchBillingDefaults()
  try {
    const res = await getFeeItems()
    if (res.data?.code === 0) feeItems.value = res.data.data ?? []
  } catch {
    feeItems.value = [] // 加载失败时排除项名称直接显示 key
  }
  await Promise.all([businessConfigStore.load(), receiptStore.load(), loadRooms(), load(1), loadBillTemplates()])
})
</script>

<style scoped>
/* 单张 PDF 的离屏渲染台：屏幕看不到，但 html2canvas 能按 794px A4 宽抓到它 */
.bill-pdf-stage {
  position: fixed;
  left: -10000px;
  top: 0;
  width: 794px;
  background: #fff;
  pointer-events: none;
}
</style>
