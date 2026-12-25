<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="抄表记录" description="每月水/电/燃气表读数台账，独立于账单：空置房、非到期月的中间月份也能记；已开票的行会带出本期账单金额">
      <template #actions>
        <button class="btn-ghost" @click="$router.push('/admin/meters/custom')">自定义表</button>
      </template>
    </PageHeader>

    <!-- 筛选：桌面平铺，手机收成一行摘要 -->
    <FilterPanel ref="filterRef" :summary="metersFilterSummary" :active-count="metersFilterCount">
      <div class="flex flex-wrap items-center gap-3">
        <DateField v-model="periodFrom" type="month" class="!py-2 !w-[140px]" placeholder="账期开始" @change="load(1)" />
        <span class="text-xs text-muted-foreground shrink-0">至</span>
        <DateField v-model="periodTo" type="month" class="!py-2 !w-[140px]" placeholder="账期结束" @change="load(1)" />
        <RoomCascadeFilters v-model="cascade" :rooms="allRooms" />
        <select v-model="billStatus" class="input-field !py-2 !w-[132px]" aria-label="开票状态" @change="load(1)">
          <option value="">开票状态</option>
          <option value="billed">已开票</option>
          <option value="unbilled">未开票</option>
        </select>
        <button class="btn-brand !py-2" @click="applyFilters">查询</button>
        <button type="button" class="btn-ghost !py-2" @click="resetFilters">重置</button>
        <span class="ml-auto text-xs text-muted-foreground hidden sm:block">开票时会自动沉淀当期读数；读数倒挂（换表）按 0 计用量</span>
      </div>
    </FilterPanel>

    <!-- 待抄房间（issue #16）：开启「抄表记录到期优先」且筛选单一账期时置顶展示。 -->
    <div v-if="meterDueFirst && pendingPeriod && pendingRooms.length" class="surface rounded-2xl p-3 space-y-2">
      <div class="flex items-center justify-between gap-2">
        <p class="text-sm font-semibold text-foreground">待抄房间（{{ pendingRooms.length }}）· {{ pendingPeriod }}</p>
        <span class="text-[11px] text-muted-foreground">按本月到期日排序，空置房不催抄</span>
      </div>
      <div class="flex flex-wrap gap-2">
        <div v-for="p in pendingRooms" :key="p.room_id" class="flex items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-2.5 py-1.5">
          <span class="text-[13px] font-medium text-foreground">{{ p.room_no }}</span>
          <!-- issue #18：多小区同房号容易误以为推错房间，卡片带出小区/楼栋/单元 -->
          <span v-if="p.community || p.building || p.unit" class="text-[10px] text-muted-foreground whitespace-nowrap">{{ [p.community, p.building, p.unit].filter(Boolean).join(' · ') }}</span>
          <span class="text-[11px] text-muted-foreground">{{ p.month_due_date ? '月到期 ' + p.month_due_date : '—' }}</span>
          <button v-if="ledgerStore.canEdit('meters')" class="text-[11px] text-brand-600 hover:underline dark:text-brand-300" @click="openPendingForm(p.room_id)">录入</button>
        </div>
      </div>
    </div>

    <div class="surface rounded-2xl overflow-visible">
      <!-- 功能按钮行：表格卡片顶部 -->
      <ListActionBar>
        <!-- 录入读数按「抄表」模块的操作档开放；抄表开票生成账单，要账单操作档 -->
        <template v-if="ledgerStore.canEdit('meters')">
          <button class="btn-ghost" @click="openForm()">录入读数</button>
          <button class="btn-ghost" @click="openBatchMeter()">集中抄表</button>
        </template>
        <button class="btn-ghost" @click="doExport()">{{ selectedCount ? `导出（已选 ${selectedCount}）` : '导出' }}</button>
        <ExportFieldsButton kind="meters" @export="(fields) => doExport(fields)" />
        <!-- 集中抄表后「全选核对 → 一次开票」（2026-12-10 粉丝需求） -->
        <button
          v-if="ledgerStore.canEdit('bills') && selectedCount > 0"
          class="btn-brand"
          @click="showBatchBill = true"
        >批量开票（已选 {{ selectedCount }}）</button>
        <button
          v-if="canDeleteMeters && selectedCount > 0"
          class="btn-ghost text-destructive"
          :disabled="batchRunning"
          @click="removeSelected"
        >批量删除（已选 {{ selectedCount }}）</button>
        <button v-if="ledgerStore.canEdit('meters') && ledgerStore.canEdit('bills')" class="btn-ghost" @click="openMeterImport">下月抄表导入</button>
        <button v-if="ledgerStore.canEdit('meters') && ledgerStore.canEdit('bills')" class="btn-brand" @click="showMetering = true">⚡ 抄表开票</button>
        <template #extra>
          <TableColumnSettings
            class="hidden md:inline-flex"
            :columns="meterSettingsColumns"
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
      <div v-if="loading" class="text-sm text-muted-foreground py-12 text-center">加载中…</div>
      <div v-else-if="records.length === 0" class="text-sm text-muted-foreground py-12 text-center">
        还没有抄表记录。点击右上角「录入读数」开始，抄表开票时也会自动记入这里。
      </div>
      <template v-else>
        <!-- 桌面端：表格 -->
        <TableScroll class="hidden md:block" label="抄表记录横向滚动区域">
          <table ref="tableRef" class="text-sm table-fixed" :class="{ 'sticky-table': stickyAction }" :style="tableStyle(visibleMeterColumnKeys)">
            <colgroup>
              <col v-for="column in visibleMeterColumns" :key="column.key" :style="{ width: `${widths[column.key]}px` }" />
            </colgroup>
            <thead>
              <tr class="text-left text-muted-foreground border-b border-border bg-muted/40">
                <th v-if="canDeleteMeters && isVisible('select')" class="py-2.5 px-2 font-medium text-center">
                  <SelectionCheckbox label="全选本页抄表记录" :checked="allSelected" :indeterminate="someSelected" @change="toggleAll" />
                </th>
                <th v-if="isVisible('period')" class="relative py-2.5 px-3 font-medium" :aria-sort="sortAria('period')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('period')">账期<span class="text-[10px]">{{ sortMark('period') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整账期列宽" @pointerdown="startResize($event, 'period')" @keydown="resizeKeydown($event, 'period')" @dblclick.stop="resetColumn('period')" @click.stop></span>
                </th>
                <th v-if="isVisible('room_no')" class="relative py-2.5 px-3 font-medium" :aria-sort="sortAria('room_no')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('room_no')">房号<span class="text-[10px]">{{ sortMark('room_no') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整房号列宽" @pointerdown="startResize($event, 'room_no')" @keydown="resizeKeydown($event, 'room_no')" @dblclick.stop="resetColumn('room_no')" @click.stop></span>
                </th>
                <th v-if="meterDueFirst && isVisible('lease_end_date')" class="relative py-2.5 px-3 font-medium whitespace-nowrap">租约到期</th>
                <!-- 抄表时间（2026-10-30 粉丝反馈「水表能不能添加上抄时间」）：
                     账期回答「哪个月的表」，这一列回答「几号上门抄的」。 -->
                <th v-if="isVisible('read_at')" class="relative py-2.5 px-3 font-medium" :aria-sort="sortAria('read_at')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('read_at')">抄表时间<span class="text-[10px]">{{ sortMark('read_at') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整抄表时间列宽" @pointerdown="startResize($event, 'read_at')" @keydown="resizeKeydown($event, 'read_at')" @dblclick.stop="resetColumn('read_at')" @click.stop></span>
                </th>
                <th v-if="waterEnabled && isVisible('water')" class="relative py-2.5 px-3 font-medium" :aria-sort="sortAria('water')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('water')">水表（读数 · 用量，吨）<span class="text-[10px]">{{ sortMark('water') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整水表列宽" @pointerdown="startResize($event, 'water')" @keydown="resizeKeydown($event, 'water')" @dblclick.stop="resetColumn('water')" @click.stop></span>
                </th>
                <!-- 关掉电表/燃气表后，这两列不再出现（房东只用得上水表时是纯噪音） -->
                <th v-if="elecEnabled && isVisible('elec')" class="relative py-2.5 px-3 font-medium" :aria-sort="sortAria('elec')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('elec')">电表（读数 · 用量，度）<span class="text-[10px]">{{ sortMark('elec') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整电表列宽" @pointerdown="startResize($event, 'elec')" @keydown="resizeKeydown($event, 'elec')" @dblclick.stop="resetColumn('elec')" @click.stop></span>
                </th>
                <th v-if="gasEnabled && isVisible('gas')" class="relative py-2.5 px-3 font-medium" :aria-sort="sortAria('gas')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('gas')">燃气表（读数 · 用量，方）<span class="text-[10px]">{{ sortMark('gas') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整燃气表列宽" @pointerdown="startResize($event, 'gas')" @keydown="resizeKeydown($event, 'gas')" @dblclick.stop="resetColumn('gas')" @click.stop></span>
                </th>
                <th v-if="isVisible('bill_total')" class="relative py-2.5 px-3 font-medium" :aria-sort="sortAria('bill_total')">
                  <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('bill_total')">本期账单<span class="text-[10px]">{{ sortMark('bill_total') }}</span></button>
                  <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整本期账单列宽" @pointerdown="startResize($event, 'bill_total')" @keydown="resizeKeydown($event, 'bill_total')" @dblclick.stop="resetColumn('bill_total')" @click.stop></span>
                </th>
                <th v-if="isVisible('photos')" class="relative py-2.5 px-3 font-medium">表盘照片<span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整表盘照片列宽" @pointerdown="startResize($event, 'photos')" @keydown="resizeKeydown($event, 'photos')" @dblclick.stop="resetColumn('photos')" @click.stop></span></th>
                <th v-if="isVisible('note')" class="relative py-2.5 px-3 font-medium">备注<span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整备注列宽" @pointerdown="startResize($event, 'note')" @keydown="resizeKeydown($event, 'note')" @dblclick.stop="resetColumn('note')" @click.stop></span></th>
                <TableActionColumn tag="th" label="操作" padding="py-2.5 px-3" :sticky="stickyAction" resizable @resize="startResize($event, 'operation')" @resize-keydown="resizeKeydown($event, 'operation')" @reset-width="resetColumn('operation')" />
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="r in records" :key="r.id" class="hover:bg-muted/30 transition-colors" :class="selectedIds.includes(r.id) ? 'bg-brand-500/[0.06]' : ''">
                <td v-if="canDeleteMeters && isVisible('select')" class="py-2.5 px-2 text-center">
                  <SelectionCheckbox :label="`选择 ${r.room_no} ${r.period}`" :checked="isSelected(r.id)" @change="toggleRecord(r.id)" />
                </td>
                <td v-if="isVisible('period')" class="py-2.5 px-3 text-muted-foreground tabular-nums whitespace-nowrap">{{ r.period }}</td>
                <td v-if="isVisible('room_no')" class="py-2.5 px-3 font-semibold text-foreground whitespace-nowrap">{{ r.room_no }}</td>
                <td v-if="meterDueFirst && isVisible('lease_end_date')" class="py-2.5 px-3 tabular-nums whitespace-nowrap">{{ r.lease_end_date || '—' }}</td>
                <td v-if="isVisible('read_at')" class="py-2.5 px-3 text-muted-foreground tabular-nums whitespace-nowrap">
                  <span v-if="r.read_at">{{ r.read_at }}</span>
                  <span v-else class="text-xs">未记</span>
                </td>
                <td v-if="waterEnabled && isVisible('water')" class="py-2.5 px-3 tabular-nums whitespace-nowrap">
                  {{ fmtReading(r.water, 'water') }}{{ meterUnitSuffix('吨') }} <span class="text-xs" :class="usageClass(r, r.water, r.prev_water)">· 用 {{ fmtReading(r.usage_water, 'water') }}{{ meterUnitSuffix('吨') }}</span>
                </td>
                <td v-if="elecEnabled && isVisible('elec')" class="py-2.5 px-3 tabular-nums whitespace-nowrap">
                  {{ fmtReading(r.elec, 'elec') }}{{ meterUnitSuffix('度') }} <span class="text-xs" :class="usageClass(r, r.elec, r.prev_elec)">· 用 {{ fmtReading(r.usage_elec, 'elec') }}{{ meterUnitSuffix('度') }}</span>
                </td>
                <td v-if="gasEnabled && isVisible('gas')" class="py-2.5 px-3 tabular-nums whitespace-nowrap">
                  {{ fmtReading(r.gas, 'gas') }}{{ meterUnitSuffix('方') }} <span class="text-xs" :class="usageClass(r, r.gas, r.prev_gas)">· 用 {{ fmtReading(r.usage_gas, 'gas') }}{{ meterUnitSuffix('方') }}</span>
                </td>
                <!-- 本期账单：开票后带出应收金额，自定义收费项目单列小字，
                     让新增的自定义项目在抄表记录里也看得见（2026-10-17 粉丝反馈） -->
                <td v-if="isVisible('bill_total')" class="py-2.5 px-3 tabular-nums whitespace-nowrap">
                  <template v-if="r.bill_id">
                    <div class="text-foreground">￥{{ formatMoney(r.bill_total) }}</div>
                    <div v-if="Math.abs(r.bill_extra) > 0.005" class="text-[11px] text-brand-600 dark:text-brand-300">含其他 {{ r.bill_extra < 0 ? '-' : '' }}￥{{ formatMoney(Math.abs(r.bill_extra)) }}</div>
                  </template>
                  <span v-else class="text-xs text-muted-foreground">未开票</span>
                </td>
                <td v-if="isVisible('photos')" class="py-2.5 px-3 whitespace-nowrap">
                  <button
                    v-if="r.photo_count"
                    class="text-brand-600 dark:text-brand-300 hover:underline"
                    @click="openPhotos(r)"
                  >📷 {{ r.photo_count }}</button>
                  <button
                    v-else-if="canEditMeters"
                    class="text-muted-foreground hover:text-foreground hover:underline"
                    @click="openPhotos(r)"
                  >+ 照片</button>
                  <span v-else class="text-muted-foreground">—</span>
                </td>
                <td v-if="isVisible('note')" class="py-2.5 px-3 text-muted-foreground truncate" :title="r.note">{{ r.note || '—' }}</td>
                <TableActionColumn tag="td" padding="py-2.5 px-3" :sticky="stickyAction">
                  <button v-if="ledgerStore.canEdit('meters')" class="text-brand-600 dark:text-brand-300 hover:underline mr-3" @click="openForm(r)">修改</button>
                  <button v-if="ledgerStore.canFull('meters')" class="text-destructive hover:underline" @click="remove(r)">删除</button>
                </TableActionColumn>
              </tr>
            </tbody>
          </table>
        </TableScroll>

        <!-- 手机端：卡片列表 -->
        <div v-if="canDeleteMeters" class="md:hidden flex items-center justify-between gap-2 px-2 py-1.5 border-b border-border">
          <span class="text-[11px] text-muted-foreground">已选 {{ selectedIds.length }} 条</span>
          <button v-if="selectedIds.length" type="button" class="btn-ghost !py-1 !px-2 text-[11px] text-destructive" :disabled="batchRunning" @click="removeSelected">
            {{ batchRunning ? '删除中…' : '批量删除' }}
          </button>
        </div>
        <div class="md:hidden p-2 space-y-1.5">
          <div v-for="r in records" :key="r.id" class="rounded-xl border border-border bg-surface/80 px-3 py-2.5 space-y-1.5" :class="selectedIds.includes(r.id) ? 'ring-1 ring-brand-500/40' : ''">
            <div class="flex items-center justify-between gap-2">
              <div class="min-w-0 flex items-center gap-2">
                <SelectionCheckbox v-if="canDeleteMeters" :label="`选择 ${r.room_no} ${r.period}`" :checked="isSelected(r.id)" @change="toggleRecord(r.id)" />
                <span class="text-sm font-semibold text-foreground">{{ r.room_no }}</span>
                <span class="text-[11px] text-muted-foreground ml-1.5 tabular-nums">{{ r.period }}</span>
                <!-- 抄表时间：与账期并列，回答「几号抄的」 -->
                <span v-if="r.read_at" class="text-[11px] text-muted-foreground ml-1.5 tabular-nums">{{ r.read_at }}</span>
              </div>
              <div class="flex items-center gap-3 text-xs shrink-0">
                <button v-if="ledgerStore.canEdit('meters')" class="text-brand-600 dark:text-brand-300" @click="openForm(r)">修改</button>
                <button v-if="ledgerStore.canFull('meters')" class="text-destructive" @click="remove(r)">删除</button>
              </div>
            </div>
            <div class="text-[11px] leading-5 text-muted-foreground rounded-md bg-muted/50 px-2 py-1.5 tabular-nums">
              <div v-if="waterEnabled">水 {{ fmtReading(r.water, 'water') }}{{ meterUnitSuffix('吨') }} <span :class="usageClass(r, r.water, r.prev_water)">· 用 {{ fmtReading(r.usage_water, 'water') }}{{ meterUnitSuffix('吨') }}</span></div>
              <div v-if="elecEnabled">电 {{ fmtReading(r.elec, 'elec') }}{{ meterUnitSuffix('度') }} <span :class="usageClass(r, r.elec, r.prev_elec)">· 用 {{ fmtReading(r.usage_elec, 'elec') }}{{ meterUnitSuffix('度') }}</span></div>
              <div v-if="gasEnabled">燃气 {{ fmtReading(r.gas, 'gas') }}{{ meterUnitSuffix('方') }} <span :class="usageClass(r, r.gas, r.prev_gas)">· 用 {{ fmtReading(r.usage_gas, 'gas') }}{{ meterUnitSuffix('方') }}</span></div>
              <div v-if="r.read_at" class="text-muted-foreground">抄表时间 {{ r.read_at }}</div>
              <div v-if="r.bill_id" class="text-brand-600 dark:text-brand-300">
                账单 ￥{{ formatMoney(r.bill_total) }}<span v-if="Math.abs(r.bill_extra) > 0.005"> · 含其他 {{ r.bill_extra < 0 ? '-' : '' }}￥{{ formatMoney(Math.abs(r.bill_extra)) }}</span>
              </div>
              <div v-else class="text-muted-foreground">未开票</div>
              <div v-if="r.note" class="truncate" :title="r.note">备注 {{ r.note }}</div>
            </div>
            <button
              v-if="r.photo_count"
              class="text-[11px] text-brand-600 dark:text-brand-300"
              @click="openPhotos(r)"
            >📷 表盘照片 {{ r.photo_count }} 张</button>
            <button
              v-else-if="canEditMeters"
              class="text-[11px] text-muted-foreground"
              @click="openPhotos(r)"
            >＋ 添加表盘照片</button>
          </div>
        </div>
      </template>
      <Pagination v-if="total > pageSize" :total="total" :page="page" :page-size="pageSize" @change="load" />
    </div>

    <!-- 录入/修改弹窗 -->
    <Modal v-model="showForm" :title="form.id ? '修改读数' : '录入读数'">
      <form class="space-y-4" @submit.prevent="save">
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">账期 *</label>
            <DateField v-model="form.period" type="month" @change="onFormRoomOrPeriodChange" />
          </div>
          <div>
            <div class="flex items-center justify-between gap-2 mb-1.5">
              <label class="text-xs font-semibold text-muted-foreground">房间 *</label>
              <button type="button" class="rounded-md border px-2 py-0.5 text-[11px] shrink-0" :class="formOnlyRented ? 'border-brand-500 bg-brand-500/10 text-brand-700 dark:text-brand-300' : 'border-border text-muted-foreground hover:text-foreground'" :aria-pressed="formOnlyRented" title="只显示当前有在租租户的房间" @click="toggleFormOnlyRented">只看租出房间</button>
            </div>
            <RoomSelect v-model.number="form.room_id" :rooms="formRoomOptions" placeholder="请选择房间" required @update:model-value="onFormRoomOrPeriodChange" />
            <p v-if="formOnlyRented && formRoomOptions.length === 0" class="text-[11px] text-amber-600 dark:text-amber-300 mt-1">暂无租出房间，请取消「只看租出房间」查看全部。</p>
          </div>
        </div>
        <!-- 抄表时间（2026-10-30 粉丝反馈「水表能不能添加上抄时间」）：
             账期只说明哪个月，这里记几号上门抄的，对账与处理读数争议时用得上。
             选填：老数据没有时间，不想记的人留空即可。 -->
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">抄表时间（选填）</label>
          <DateField v-model="form.read_at" type="date" placeholder="没记就留空" />
          <p class="text-[11px] text-muted-foreground mt-1">记下几号上门抄的表，和租客核对读数时用得上；不参与计费。</p>
        </div>
        <div class="grid grid-cols-2 sm:grid-cols-3 gap-3" @input="formTouched = true">
          <div v-for="m in meterFields" :key="m.key">
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">{{ m.label }}（{{ m.unit }}）</label>
            <input v-model.number="form[m.key]" type="number" :step="meterInputStep(m.key)" min="0" class="input-field" :placeholder="String(prevOf(m.key))" />
            <p class="text-[11px] text-muted-foreground mt-1 tabular-nums">上期 {{ fmtReading(prevOf(m.key), m.key) }}{{ meterUnitSuffix(m.unit) }}</p>
          </div>
        </div>
        <p v-if="readingBackwards" class="text-xs text-amber-600 dark:text-amber-300">
          有读数小于上期，如为换表请忽略；用量将按 0 计。
        </p>
        <!-- 按账单金额计费（issue #8）：水电气由官方出账时，直接照抄金额，
             读数只作备注不参与计算。填 0 或留空 = 仍按读数 × 单价算。 -->
        <div class="space-y-2 rounded-xl border border-border p-2.5 sm:p-3">
          <div>
            <span class="text-xs font-semibold text-muted-foreground">按账单金额（选填）</span>
            <p class="text-[11px] text-muted-foreground mt-0.5">
              水电气由水务/电力/燃气公司出账时，直接填本期实际金额即可，上面读数只作备注、不参与计算。
              留空或填 0 表示仍按「读数差 × 单价」计费。
            </p>
          </div>
          <div class="grid grid-cols-2 sm:grid-cols-3 gap-3">
            <div v-for="m in meterFields" :key="`amt-${m.key}`">
              <label class="text-xs font-semibold text-muted-foreground block mb-1.5">{{ m.label }}金额（元）</label>
              <input v-model.number="form[m.amountKey]" type="number" :step="amountInputStep()" min="0" class="input-field" placeholder="留空按读数算" />
            </div>
          </div>
        </div>
        <!-- 表盘照片（选填）：现场拍照留档，日后和读数互相印证 -->
        <div class="space-y-2 rounded-xl border border-border p-2.5 sm:p-3">
          <div>
            <span class="text-xs font-semibold text-muted-foreground">表盘照片（选填）</span>
            <p class="text-[11px] text-muted-foreground mt-0.5">拍下表盘读数留档，核对时有据可依；单张 ≤20MB，每张表最多 6 张。</p>
          </div>
          <MeterPhotoPicker
            v-for="m in photoMeters"
            :key="`${form.room_id}-${form.period}-${m.meter}`"
            :room-id="form.room_id"
            :period="form.period"
            :meter="m.meter"
            :label="m.label"
            :can-edit="canEditMeters"
          />
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">备注</label>
          <input v-model="form.note" class="input-field" placeholder="选填，如换表/上门抄表" />
        </div>
        <p class="text-[11px] text-muted-foreground">同一房间同一月份重复保存即覆盖原记录。</p>
        <p v-if="formError" class="text-sm text-destructive">{{ formError }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showForm = false">取消</button>
          <button type="submit" class="btn-brand flex-1" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
        </div>
      </form>
    </Modal>

    <!-- 抄表开票：录本月读数并建账/开票（与账单列表共用弹窗）；「录入读数」只记台账不建账 -->
    <MeterReadingModal v-model="showMetering" @saved="load(page)" />

    <!-- 集中抄表：按账期一次列出多房间，复用单房保存接口逐条写入 -->
    <BatchMeterModal
      v-model="showBatchMeter"
      :rooms="allRooms"
      :water-enabled="waterEnabled"
      :elec-enabled="elecEnabled"
      :gas-enabled="gasEnabled"
      :initial-period="batchMeterPeriod"
      :can-edit-photos="canEditMeters"
      @photos="openBatchPhotos"
      @saved="load(page)"
    />

    <!-- 批量开票（核对）：把选中的抄表读数核对一遍后一次建账 -->
    <BatchBillModal v-model="showBatchBill" :records="selectedRecords" @done="onBatchBillDone" />

    <!-- 下月抄表 CSV 导入：先预览，再整批生成账单 -->
    <MeterImportModal v-model="showMeterImport" :initial-period="meterImportPeriod" @done="onMeterImportDone" />

    <!-- 表盘照片：按房 + 账期查看/补拍，列表里的「照片 n」入口打开它 -->
    <Modal v-model="showPhotos" :title="photoTitle">
      <div class="space-y-3">
        <p class="text-xs text-muted-foreground">
          表盘现场照片按「房间 + 账期」留档，与账单是否已开无关；点缩略图可看大图。
        </p>
        <MeterPhotoPicker
          v-for="m in photoMeters"
          :key="`${photoRoom.room_id}-${photoRoom.period}-${m.meter}`"
          :room-id="photoRoom.room_id"
          :period="photoRoom.period"
          :meter="m.meter"
          :label="m.label"
          :can-edit="canEditMeters"
          @changed="load(page)"
        />
        <div class="flex pt-1">
          <button class="btn-ghost flex-1" @click="showPhotos = false">关闭</button>
        </div>
      </div>
    </Modal>

    <!-- 自定义表（issue #10）：额外的表（如热水器电表）与跨房共用表 -->
    <CustomMetersCard :rooms="allRooms" :can-edit="canEditMeters" class="mt-3" @changed="load(page)" />

    <ConfirmDialog
      v-model="confirmState.show"
      title="删除抄表记录"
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
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import BatchMeterModal from '../components/BatchMeterModal.vue'
import BatchBillModal from '../components/BatchBillModal.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import BatchResultModal from '../components/BatchResultModal.vue'
import CustomMetersCard from '../components/CustomMetersCard.vue'
import DateField from '../components/DateField.vue'
import RoomSelect from '../components/RoomSelect.vue'
import FilterPanel from '../components/FilterPanel.vue'
import MeterImportModal from '../components/MeterImportModal.vue'
import MeterPhotoPicker from '../components/MeterPhotoPicker.vue'
import MeterReadingModal from '../components/MeterReadingModal.vue'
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
import TableColumnSettings from '../components/TableColumnSettings.vue'
import ExportFieldsButton from '../components/ExportFieldsButton.vue'
import { useResizableColumns } from '../composables/useResizableColumns'
import { useLedgerStore } from '../stores/ledger'
import { useBusinessConfigStore } from '../stores/businessConfig'
import { toast } from '../utils/toast'
import { amountInputStep, formatMeterNumber, formatMoney, meterInputStep, meterUnitSuffix } from '../utils/meterDisplay'
import { defaultBilling, fetchBillingDefaults, type BillingDefaults } from '../utils/billing'
import { lastMeterPeriod, rememberMeterPeriod } from '../utils/meter-period'
import {
  deleteMeterRecord, getAllRooms, getMeterRecords, upsertMeterRecord,
  type MeterImportCommitResult,
  type MeterPendingRoom, type MeterRecord, type RoomView, type SortOrder,
  getPendingMeterRooms,
} from '../api/rental'
import { batchDeleteMeterRecords, exportMeterRecords } from '../api/rentalP1'

const ledgerStore = useLedgerStore()
const businessConfigStore = useBusinessConfigStore()
const meterDueFirst = computed(() => businessConfigStore.value<boolean>('meter_due_first', false) === true)
// 待抄房间（issue #16）：开启到期优先后，若筛选到单一账期，把该账期还没录读数的在租房间置顶。
const pendingRooms = ref<MeterPendingRoom[]>([])
const pendingPeriod = computed(() => {
  // 单一账期优先；没设账期时按「上个月」给出待抄，方便房东一进来就看到该抄哪几间。
  if (periodFrom.value && periodFrom.value === periodTo.value) return periodFrom.value
  if (!periodFrom.value && !periodTo.value) return previousMonth()
  return ''
})
async function loadPending() {
  if (!meterDueFirst.value || !pendingPeriod.value) { pendingRooms.value = []; return }
  try {
    const res = await getPendingMeterRooms(pendingPeriod.value)
    pendingRooms.value = res.data?.code === 0 ? ((res.data.data || []) as MeterPendingRoom[]) : []
  } catch { pendingRooms.value = [] }
}
// 放到 onMounted 再注册：pendingPeriod 依赖后面才声明的账期 ref，setup 阶段取会触发 TDZ。
onMounted(() => { watch([meterDueFirst, pendingPeriod], () => { void loadPending() }) })

// 表种启停（2026-10-30 粉丝反馈「用不到的功能能不能关掉（电表 燃气表）」）：
// 关掉的表在列表、录入表单、照片入口里一律不出现——房东只用得上水表时，
// 电表/燃气表那两列纯属噪音。开关来自计费默认接口（跟着台账走）。
const billingDefaults = ref<BillingDefaults>({ ...defaultBilling })
const waterEnabled = computed(() => billingDefaults.value.waterEnabled)
const elecEnabled = computed(() => billingDefaults.value.elecEnabled)
const gasEnabled = computed(() => billingDefaults.value.gasEnabled)

// 抄表照片归「抄表」模块：操作档能拍能删，查看档只能看（组件内部区分）。
const canEditMeters = computed(() => ledgerStore.canEdit('meters'))
const canDeleteMeters = computed(() => ledgerStore.canFull('meters'))

// 照片按表种分别留档，三张表各有入口；label 用于文案（「水表照片」）。
// 关掉的表种不再给照片入口（没这块表就没必要拍表盘）。
const photoMeters = computed(() =>
  [
    { meter: 'water' as const, label: '水表' },
    { meter: 'elec' as const, label: '电表' },
    { meter: 'gas' as const, label: '燃气表' },
  ].filter((m) => (m.meter === 'water' ? waterEnabled.value : m.meter === 'elec' ? elecEnabled.value : m.meter === 'gas' ? gasEnabled.value : true)),
)

// 列表里的「照片 n」入口：记住当前查看的房间与账期，交给弹窗里的选择器加载
const showPhotos = ref(false)
const photoRoom = reactive({ room_id: 0, room_no: '', period: '' })
const photoTitle = computed(() => `表盘照片 · ${photoRoom.room_no} ${photoRoom.period}`)

function openPhotosFor(roomId: number, roomNo: string, period: string) {
  photoRoom.room_id = roomId
  photoRoom.room_no = roomNo
  photoRoom.period = period
  showPhotos.value = true
}

function openPhotos(r: MeterRecord) {
  openPhotosFor(r.room_id, r.room_no, r.period)
}

function openBatchPhotos(roomId: number, period: string) {
  const room = allRooms.value.find((item) => item.id === roomId)
  openPhotosFor(roomId, room ? roomLabelOf(room) : `房间 ${roomId}`, period)
}

const records = ref<MeterRecord[]>([])
const allRooms = ref<RoomView[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 20
const loading = ref(false)

const sortKey = ref('')
const sortOrder = ref<SortOrder>('asc')
// 勾选统一走 useTableSelection（2026-12-10）；抄表页原有 allSelected/someSelected 命名保留为别名。
const { selectedIds, selectedCount, allPageSelected: allSelected, somePageSelected: someSelected, isSelected, toggle: toggleRecord, toggleAllPage: toggleAll, clear: clearSelection } = useTableSelection(records)

const meterColumns = [
  { key: 'select', label: '选择', defaultWidth: 44, minWidth: 44, maxWidth: 44, hideable: false },
  { key: 'period', label: '账期', defaultWidth: 110, minWidth: 90 },
  { key: 'room_no', label: '房号', defaultWidth: 90, minWidth: 70 },
  { key: 'lease_end_date', label: '租约到期', defaultWidth: 110, minWidth: 90 },
  { key: 'read_at', label: '抄表时间', defaultWidth: 120, minWidth: 100 },
  { key: 'water', label: '水表', defaultWidth: 190, minWidth: 160 },
  { key: 'elec', label: '电表', defaultWidth: 190, minWidth: 160 },
  { key: 'gas', label: '燃气表', defaultWidth: 190, minWidth: 160 },
  { key: 'bill_total', label: '本期账单', defaultWidth: 120, minWidth: 100 },
  { key: 'photos', label: '表盘照片', defaultWidth: 90, minWidth: 70 },
  { key: 'note', label: '备注', defaultWidth: 180, minWidth: 120 },
  { key: 'operation', label: '操作', defaultWidth: 150, minWidth: 120, hideable: false },
]
const { widths, startResize, resizeKeydown, resetColumn, resetWidths, tableStyle, isVisible, toggleColumn, resetColumns, stickyAction, toggleStickyAction, tableRef } = useResizableColumns('meter-records', meterColumns, { actionColumnKey: 'operation' })
const meterSettingsColumns = computed(() => meterColumns.filter((column) => {
  if (column.key === 'select') return canDeleteMeters.value
  if (column.key === 'water') return waterEnabled.value
  if (column.key === 'elec') return elecEnabled.value
  if (column.key === 'gas') return gasEnabled.value
  if (column.key === 'lease_end_date') return meterDueFirst.value
  return true
}))
const visibleMeterColumns = computed(() => meterSettingsColumns.value.filter((column) => isVisible(column.key)))
const visibleMeterColumnKeys = computed(() => visibleMeterColumns.value.map((column) => column.key))

// 账期区间（YYYY-MM 闭区间，两端可留空）+ 小区/楼栋/单元/楼层/房源级联
const periodFrom = ref('')
const periodTo = ref('')
const billStatus = ref<'' | 'billed' | 'unbilled'>('')
const cascade = ref<RoomCascadeValue>(emptyRoomCascade())
const community = computed(() => cascade.value.community)
const roomId = computed(() => cascade.value.roomId)
watch(cascade, () => load(1), { deep: true })

// 手机端筛选摘要行与非默认条件数（徽标，账期区间常驻不计入）
const metersFilterSummary = computed(() =>
  [
    periodFrom.value && periodTo.value ? `${periodFrom.value} ~ ${periodTo.value}` : periodFrom.value || periodTo.value || '全部月份',
    community.value || '全部区域',
    cascade.value.building || '全部楼栋',
    cascade.value.unit || '全部单元',
    cascade.value.floor || '全部楼层',
    roomId.value ? (allRooms.value.find((r) => r.id === roomId.value)?.room_no || '指定房源') : '全部房源',
    billStatus.value === 'unbilled' ? '未开票' : billStatus.value === 'billed' ? '已开票' : '全部开票状态',
  ].join(' · '),
)
// 徽标统计非默认条件：账期区间此前漏算（只填区间时徽标为 0）。
const metersFilterCount = computed(() =>
  (periodFrom.value || periodTo.value ? 1 : 0) + roomCascadeFilterCount(cascade.value) + (billStatus.value ? 1 : 0))

const filterRef = ref<InstanceType<typeof FilterPanel> | null>(null)

function applyFilters() {
  load(1)
  filterRef.value?.collapse()
}

function resetFilters() {
  const cascadeChanged = roomCascadeFilterCount(cascade.value) > 0
  periodFrom.value = ''
  periodTo.value = ''
  billStatus.value = ''
  cascade.value = emptyRoomCascade()
  if (!cascadeChanged) load(1)
  filterRef.value?.collapse()
}

function toggleSort(key: string) {
  if (sortKey.value === key) sortOrder.value = sortOrder.value === 'asc' ? 'desc' : 'asc'
  else {
    sortKey.value = key
    sortOrder.value = 'asc'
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

const showForm = ref(false)
const formOnlyRented = ref(false)
const formRoomOptions = computed(() => formOnlyRented.value
  ? allRooms.value.filter((room) => (room.current_tenants || []).length > 0)
  : allRooms.value)
function toggleFormOnlyRented() {
  formOnlyRented.value = !formOnlyRented.value
  if (formOnlyRented.value && !formRoomOptions.value.some((room) => room.id === form.room_id)) {
    form.room_id = formRoomOptions.value[0]?.id ?? 0
    if (form.room_id) guessPrev(form.room_id, form.period)
  }
}
const showMetering = ref(false)
const showBatchMeter = ref(false)
// 批量开票（核对）：只对选中的抄表记录开票
const showBatchBill = ref(false)
const selectedRecords = computed(() => records.value.filter((r) => selectedIds.value.includes(r.id)))
function onBatchBillDone() {
  // 开票成功后刷新列表（状态列会变成已开票），并清空勾选
  clearSelection()
  void load(page.value)
}
const batchMeterPeriod = ref('')
const showMeterImport = ref(false)
const meterImportPeriod = ref('')
const saving = ref(false)
const formError = ref('')
const form = reactive({
  id: 0, room_id: 0, period: '', read_at: '', water: 0, elec: 0, gas: 0, note: '',
  // 按账单金额计费（issue #8）：>0 时本期该表种按金额收，读数只作备注。
  bill_water_amount: 0, bill_elec_amount: 0, bill_gas_amount: 0,
})
// 用户改过读数后才显示倒挂提醒，避免刚打开弹窗就见警告。
const formTouched = ref(false)
// 表单参照：同房间最近一期已加载的记录（仅作提示，保存口径以服务端为准）
const formPrev = ref<{ water: number; elec: number; gas: number } | null>(null)

// 录入表单里的表种字段：关掉的表不渲染输入框（也就不会被误填）。
const meterFields = computed(() =>
  [
    { key: 'water' as const, label: '水表读数', unit: '吨', amountKey: 'bill_water_amount' as const },
    { key: 'elec' as const, label: '电表读数', unit: '度', amountKey: 'bill_elec_amount' as const },
    { key: 'gas' as const, label: '燃气表读数', unit: '方', amountKey: 'bill_gas_amount' as const },
  ].filter((m) => (m.key === 'elec' ? elecEnabled.value : m.key === 'gas' ? gasEnabled.value : true)),
)

function parseReading(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : null
}

const readingBackwards = computed(() => {
  if (!formTouched.value) return false
  // 只看启用中的表：关掉的表可能是历史遗留的非零读数，不该弹出提醒。
  const keys = meterFields.value.map((m) => m.key)
  const prevMap = { water: formPrev.value?.water, elec: formPrev.value?.elec, gas: formPrev.value?.gas }
  return keys.some((k) => {
    const p = prevMap[k]
    const now = parseReading(form[k])
    return p !== undefined && now !== null && now < p
  })
})

function prevOf(key: 'water' | 'elec' | 'gas'): number {
  return formPrev.value?.[key] ?? 0
}

function roomLabelOf(r: RoomView): string {
  const parts = [r.community, r.building, r.unit, r.floor ? r.floor + '层' : '', r.room_no]
  return parts.filter(Boolean).join(' ')
}

function fmtReading(v: number, meter: 'water' | 'elec' | 'gas'): string {
  return formatMeterNumber(v, meter)
}

// 用量小字：倒挂（读数小于上期而按 0 计）时给警示色，正常灰色。
function usageClass(r: MeterRecord, now: number, prev: number): string {
  if (now < prev) return 'text-amber-600 dark:text-amber-300'
  return 'text-muted-foreground'
}

function openForm(r?: MeterRecord) {
  formError.value = ''
  formOnlyRented.value = false
  formPrev.value = null
  formTouched.value = false
  if (r) {
    form.id = r.id
    form.room_id = r.room_id
    form.period = r.period
    form.read_at = r.read_at || ''
    form.water = r.water
    form.elec = r.elec
    form.gas = r.gas
    form.note = r.note
    form.bill_water_amount = r.bill_water_amount ?? 0
    form.bill_elec_amount = r.bill_elec_amount ?? 0
    form.bill_gas_amount = r.bill_gas_amount ?? 0
    guessPrev(r.room_id, r.period)
  } else {
    form.id = 0
    form.room_id = allRooms.value[0]?.id ?? 0
    // 账期默认上一个自然月（Gitee issue #14：录入读数默认应选上个月，
    // 大多数房东是月底抄上月读数）；以前取「最近一次抄表月份」，跨月后容易落在本月。
    form.period = previousMonth()
    // 新记录默认今天抄的（房东录当天读数是最常见场景），要改就点日期框改。
    form.read_at = today()
    form.water = 0
    form.elec = 0
    form.gas = 0
    form.note = ''
    form.bill_water_amount = 0
    form.bill_elec_amount = 0
    form.bill_gas_amount = 0
    if (form.room_id) guessPrev(form.room_id, form.period)
  }
  showForm.value = true
}

function openPendingForm(roomId: number) {
  openForm()
  form.room_id = roomId
  if (pendingPeriod.value) form.period = pendingPeriod.value
  guessPrev(form.room_id, form.period)
}

function openBatchMeter() {
  batchMeterPeriod.value = periodFrom.value || periodTo.value || lastMeterPeriod()
  showBatchMeter.value = true
}

function openMeterImport() {
  meterImportPeriod.value = periodFrom.value || periodTo.value || meterImportPeriod.value
  showMeterImport.value = true
}

async function onMeterImportDone(result: MeterImportCommitResult, period: string) {
  meterImportPeriod.value = period
  toast(`抄表导入完成：生成 ${result.created} 张账单`)
  // 抄表记录带出本期账单金额，房源带出最近账期；两条一起刷新避免导入后仍旧值。
  await Promise.all([load(page.value), loadRooms()])
}

function today(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

// 从当前已加载记录里找同房间、账期早于表单月份的最近一条作参照；
// 找不到则回退房间抄表底数。仅用于表单提示。
// 切换账期或房间后重新取「上期读数」并回填表单（Gitee issue #14 第 1 条：
// 以前只在打开弹窗时算一次，改账期/房间后读数不跟着变，容易抄错）。
function onFormRoomOrPeriodChange() {
  formTouched.value = true
  guessPrev(form.room_id, form.period)
}

// 上一个自然月（YYYY-MM）
function previousMonth(): string {
  const now = new Date()
  const d = new Date(now.getFullYear(), now.getMonth() - 1, 1)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

function guessPrev(roomIdNum: number, period: string) {
  const candidates = records.value.filter((x) => x.room_id === roomIdNum && x.period < period)
  const nearest = candidates.sort((a, b) => (a.period < b.period ? 1 : -1))[0]
  if (nearest) {
    formPrev.value = { water: nearest.water, elec: nearest.elec, gas: nearest.gas }
    return
  }
  const room = allRooms.value.find((r) => r.id === roomIdNum)
  if (room) {
    formPrev.value = { water: room.initial_water || 0, elec: room.initial_elec || 0, gas: room.initial_gas || 0 }
  }
}

async function loadRooms() {
  // 跨页拉全：服务端 pageSize 上限是 100，写 pageSize: 200 会被静默截断，
  // 房间超过 100 间时下拉会缺房。
  allRooms.value = await getAllRooms()
}

async function load(p = page.value) {
  loading.value = true
  try {
    const res = await getMeterRecords({
      page: p, pageSize,
      period_from: periodFrom.value || undefined,
      period_to: periodTo.value || undefined,
      bill_status: billStatus.value || undefined,
      ...roomCascadeParams(cascade.value),
      sort: sortKey.value || undefined,
      order: sortKey.value ? sortOrder.value : undefined,
    })
    if (res.data?.code === 0) {
      records.value = res.data.data.items || []
      total.value = res.data.data.total || 0
      page.value = p
      selectedIds.value = []
      await loadPending()
    }
  } finally {
    loading.value = false
  }
}

// 导出抄表记录：始终带上查询表单的条件；勾选了行时再叠加 ids（与其它列表口径一致，
// 不再出现「勾选后导出丢掉筛选条件」的不一致），2026-12-10 用户要求所有页面按查询条件导出。
function doExport(fields?: string[]) {
  exportMeterRecords({
    period_from: periodFrom.value || undefined,
    period_to: periodTo.value || undefined,
    bill_status: billStatus.value || undefined,
    ...roomCascadeParams(cascade.value),
    ids: selectedIds.value.length ? [...selectedIds.value] : undefined,
    fields: fields?.length ? fields : undefined,
  })
}

async function save() {
  if (!form.room_id || !form.period) {
    formError.value = '请选择房间与账期'
    return
  }
  saving.value = true
  formError.value = ''
  try {
    const payload: Parameters<typeof upsertMeterRecord>[0] = {
      room_id: form.room_id, period: form.period,
      read_at: form.read_at,
      note: form.note,
      bill_water_amount: Number(form.bill_water_amount) || 0,
      bill_elec_amount: Number(form.bill_elec_amount) || 0,
      bill_gas_amount: Number(form.bill_gas_amount) || 0,
    }
    for (const meter of meterFields.value) {
      const raw: unknown = form[meter.key]
      const reading = parseReading(raw)
      if (reading !== null) {
        payload[meter.key] = reading
        continue
      }
      const blank = raw === '' || raw === null || raw === undefined
      const amount = Number(form[meter.amountKey])
      // 官方金额模式允许读数留空；否则空输入不能被 Number('') || 0 静默变成 0。
      if (!blank || !Number.isFinite(amount) || amount <= 0) {
        formError.value = '请填写有效的' + meter.label + '（可为 0，不能为负数），或填写对应的账单金额'
        return
      }
    }
    const res = await upsertMeterRecord(payload)
    if (res.data?.code === 0) {
      showForm.value = false
      toast('已保存抄表记录')
      // 记住这次抄的账期：下次打开「录入读数」直接停在这个月份
      rememberMeterPeriod(form.period)
      await load(page.value)
    } else {
      formError.value = res.data?.message || '保存失败'
    }
  } catch {
    formError.value = '保存失败，请重试'
  } finally {
    saving.value = false
  }
}

const confirmState = ref({ show: false, message: '', action: null as null | (() => Promise<void>) })

function remove(r: MeterRecord) {
  confirmState.value = {
    show: true,
    message: `确定删除 ${r.room_no} ${r.period} 的抄表记录？`,
    action: async () => {
      const res = await deleteMeterRecord(r.id)
      if (res.data?.code !== 0) {
        toast(res.data?.message || '删除失败', 'error')
        return
      }
      toast('已删除')
      await load(page.value)
    },
  }
}

// ---------- 批量删除抄表记录（2026-12-25 改为统一结果弹窗） ----------
// 已不存在、无权删除等逐条由后端写进 failed 明细，弹窗汇总「共选几个、删了几个、
// 哪几个没删及原因」，不再只弹一句「有 N 条未删除」。
const { confirm: batchConfirm, result: batchResult, running: batchRunning, execute: runBatch, confirmRun: confirmBatch } = useBatchAction()

function removeSelected() {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  runBatch({
    title: '批量删除抄表记录结果',
    action: '删除',
    unit: '条',
    confirmMessage: `确定删除选中的 ${ids.length} 条抄表记录？只删除抄表记录本身，不删除已生成的账单和表盘照片；已不存在或无权删除的记录会跳过并说明原因。`,
    danger: true,
    run: async () => batchResultOf(await batchDeleteMeterRecords(ids)),
    onDone: async () => {
      clearSelection()
      await load(page.value)
    },
  })
}

onMounted(async () => {
  // 表种开关与房间并行拉取：开关只影响渲染，不阻塞列表。
  const [defaults] = await Promise.all([fetchBillingDefaults(), loadRooms(), businessConfigStore.load()])
  billingDefaults.value = defaults
  await load(1)
})
</script>
