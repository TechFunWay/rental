<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="租户管理" description="入住登记与退租管理，宿舍场景支持一房多名租户">
      <template #actions>
        <button class="btn-ghost relative" @click="openApplications">
          入住申请
          <span v-if="pendingCount" class="absolute -top-1.5 -right-1.5 min-w-[18px] h-[18px] px-1 rounded-full bg-rose-500 text-white text-[10px] font-bold flex items-center justify-center tabular-nums">{{ pendingCount > 9 ? '9+' : pendingCount }}</span>
        </button>
        <!-- 租户提交的资料变更申请（v0.6.10）：待审时带红点，点开逐项对照后通过/驳回 -->
        <button class="btn-ghost relative" @click="showChangeReview = true">
          资料变更申请
          <span v-if="changePendingCount" class="absolute -top-1.5 -right-1.5 min-w-[18px] h-[18px] px-1 rounded-full bg-rose-500 text-white text-[10px] font-bold flex items-center justify-center tabular-nums">{{ changePendingCount > 9 ? '9+' : changePendingCount }}</span>
        </button>
      </template>
    </PageHeader>

    <!-- 筛选：桌面平铺，手机收成一行摘要 -->
    <FilterPanel ref="filterRef" :summary="tenantsFilterSummary" :active-count="tenantsFilterCount">
      <div class="flex flex-wrap items-center gap-3">
        <input v-model="keyword" class="input-field flex-1 min-w-[200px] !py-2" placeholder="搜索姓名 / 电话 / 标签…" @keyup.enter="applyFilters" />
        <select v-model="active" class="input-field !py-2 !w-auto" @change="load(1)">
          <option value="">全部</option>
          <option value="1">在租</option>
          <option value="0">已退租</option>
        </select>
        <RoomCascadeFilters v-model="cascade" :rooms="allRooms" />
        <select v-model="filterTag" class="input-field !py-2 !w-auto max-w-[130px]" @change="load(1)">
          <option value="">全部标签</option>
          <option v-for="t in tagOptions" :key="t" :value="t">{{ t }}</option>
        </select>
        <button class="btn-brand !py-2" @click="applyFilters">搜索</button>
        <button type="button" class="btn-ghost !py-2" @click="resetFilters">重置</button>
      </div>
    </FilterPanel>

    <div class="surface rounded-2xl overflow-visible">
      <!-- 功能按钮行：表格卡片顶部（与用户参照的中后台布局一致） -->
      <ListActionBar>
        <button v-if="ledgerStore.canEdit('tenants')" class="btn-brand" @click="openCreate">＋ 登记租户</button>
        <!-- 导出：派出所场景按当前筛选条件导出租户（只读操作，查看档即可见）；
             列表勾选了行时优先按勾选导出（2026-12-10 用户要求支持勾选条件）。 -->
        <button v-if="ledgerStore.canView('tenants')" class="btn-ghost" @click="exportList()">导出{{ selectedIds.length ? `（已选 ${selectedIds.length}）` : '' }}</button>
        <ExportFieldsButton v-if="ledgerStore.canView('tenants')" kind="tenants" @export="(fields) => exportList(fields)" />
        <button v-if="ledgerStore.canFull('tenants')" class="btn-ghost" @click="router.push({ name: 'ImportTenants' })">导入</button>
        <!-- 粘贴识别：外网不通、登记链接打不开时，租客把资料微信发过来，在这里粘贴识别入库 -->
        <button v-if="ledgerStore.canFull('tenants')" class="btn-ghost" @click="showPaste = true">粘贴识别</button>
        <button v-if="ledgerStore.canEdit('bills')" class="btn-ghost" @click="openCustomOrder">合并欠账</button>
        <button
          v-if="ledgerStore.canFull('tenants') && selectedIds.length"
          class="btn-ghost text-destructive"
          :disabled="batchRunning"
          @click="batchDeleteSelected"
        >批量删除（{{ selectedIds.length }}）</button>
        <span v-if="selectedIds.length" class="inline-flex items-center gap-2 text-xs text-muted-foreground">
          已选 {{ selectedIds.length }} 人
          <button type="button" class="!p-0 !text-[11px] text-brand-600 hover:underline dark:text-brand-300" @click="selectedIds = []">清空</button>
        </span>
        <template #extra>
          <TableColumnSettings
            class="hidden md:inline-flex"
            :columns="tenantColumns"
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
      <div v-if="loading && tenants.length === 0" class="text-sm text-muted-foreground py-12 text-center">加载中…</div>
      <div v-else-if="tenants.length === 0" class="text-sm text-muted-foreground py-12 text-center">
        暂无租户，点击右上角「登记租户」或「导入」批量登记。
      </div>
      <template v-else>
      <!-- 桌面端：表格（列多，最小宽度防挤压竖排，窄桌面走容器横向滚动） -->
      <TableScroll class="hidden md:block" label="租户列表横向滚动区域">
        <table ref="tableRef" class="w-full text-sm min-w-[1080px] table-fixed" :class="{ 'sticky-table': stickyAction }" :style="tableStyle(visibleTenantColumnKeys, 44)">
          <colgroup>
            <col style="width: 44px" />
            <col v-for="column in visibleTenantColumns" :key="column.key" :style="{ width: `${widths[column.key]}px` }" />
          </colgroup>
          <thead>
            <tr class="text-left text-muted-foreground border-b border-border bg-muted/40">
              <th class="w-11 px-3 py-3 text-center font-medium">
                <SelectionCheckbox label="选择本页全部租户" :checked="allPageSelected" :indeterminate="somePageSelected" @change="toggleAllPage" />
              </th>
              <th v-if="isVisible('name')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('name')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('name')">姓名<span class="text-[10px]">{{ sortMark('name') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整姓名列宽" @pointerdown="startResize($event, 'name')" @keydown="resizeKeydown($event, 'name')" @dblclick.stop="resetColumn('name')" @click.stop></span>
              </th>
              <th v-if="isVisible('active')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('active')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('active')">在租状态<span class="text-[10px]">{{ sortMark('active') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整在租状态列宽" @pointerdown="startResize($event, 'active')" @keydown="resizeKeydown($event, 'active')" @dblclick.stop="resetColumn('active')" @click.stop></span>
              </th>
              <th v-if="isVisible('phone')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('phone')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('phone')">电话<span class="text-[10px]">{{ sortMark('phone') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整电话列宽" @pointerdown="startResize($event, 'phone')" @keydown="resizeKeydown($event, 'phone')" @dblclick.stop="resetColumn('phone')" @click.stop></span>
              </th>
              <th v-if="isVisible('id_card')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                身份证号
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整身份证号列宽" @pointerdown="startResize($event, 'id_card')" @keydown="resizeKeydown($event, 'id_card')" @dblclick.stop="resetColumn('id_card')" @click.stop></span>
              </th>
              <th v-if="isVisible('address')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                身份证住址
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整身份证住址列宽" @pointerdown="startResize($event, 'address')" @keydown="resizeKeydown($event, 'address')" @dblclick.stop="resetColumn('address')" @click.stop></span>
              </th>
              <th v-if="isVisible('emergency_contact')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                紧急联系人
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整紧急联系人列宽" @pointerdown="startResize($event, 'emergency_contact')" @keydown="resizeKeydown($event, 'emergency_contact')" @dblclick.stop="resetColumn('emergency_contact')" @click.stop></span>
              </th>
              <th v-if="isVisible('emergency_phone')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                紧急联系电话
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整紧急联系电话列宽" @pointerdown="startResize($event, 'emergency_phone')" @keydown="resizeKeydown($event, 'emergency_phone')" @dblclick.stop="resetColumn('emergency_phone')" @click.stop></span>
              </th>
              <th v-if="isVisible('birthday')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                出生日期
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整出生日期列宽" @pointerdown="startResize($event, 'birthday')" @keydown="resizeKeydown($event, 'birthday')" @dblclick.stop="resetColumn('birthday')" @click.stop></span>
              </th>
              <th v-if="isVisible('gender')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                性别
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整性别列宽" @pointerdown="startResize($event, 'gender')" @keydown="resizeKeydown($event, 'gender')" @dblclick.stop="resetColumn('gender')" @click.stop></span>
              </th>
              <th v-if="isVisible('age')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                年龄
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整年龄列宽" @pointerdown="startResize($event, 'age')" @keydown="resizeKeydown($event, 'age')" @dblclick.stop="resetColumn('age')" @click.stop></span>
              </th>
              <th v-if="isVisible('tags')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                标签
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整标签列宽" @pointerdown="startResize($event, 'tags')" @keydown="resizeKeydown($event, 'tags')" @dblclick.stop="resetColumn('tags')" @click.stop></span>
              </th>
              <th v-if="isVisible('community')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                小区
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整小区列宽" @pointerdown="startResize($event, 'community')" @keydown="resizeKeydown($event, 'community')" @dblclick.stop="resetColumn('community')" @click.stop></span>
              </th>
              <th v-if="isVisible('building')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                楼栋
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整楼栋列宽" @pointerdown="startResize($event, 'building')" @keydown="resizeKeydown($event, 'building')" @dblclick.stop="resetColumn('building')" @click.stop></span>
              </th>
              <th v-if="isVisible('unit')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                单元
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整单元列宽" @pointerdown="startResize($event, 'unit')" @keydown="resizeKeydown($event, 'unit')" @dblclick.stop="resetColumn('unit')" @click.stop></span>
              </th>
              <th v-if="isVisible('floor')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                楼层
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整楼层列宽" @pointerdown="startResize($event, 'floor')" @keydown="resizeKeydown($event, 'floor')" @dblclick.stop="resetColumn('floor')" @click.stop></span>
              </th>
              <th v-if="isVisible('room')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('room_no')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('room_no')">房号<span class="text-[10px]">{{ sortMark('room_no') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整房号列宽" @pointerdown="startResize($event, 'room')" @keydown="resizeKeydown($event, 'room')" @dblclick.stop="resetColumn('room')" @click.stop></span>
              </th>
              <th v-if="isVisible('move_in_date')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('move_in_date')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('move_in_date')">入住日期<span class="text-[10px]">{{ sortMark('move_in_date') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整入住日期列宽" @pointerdown="startResize($event, 'move_in_date')" @keydown="resizeKeydown($event, 'move_in_date')" @dblclick.stop="resetColumn('move_in_date')" @click.stop></span>
              </th>
              <th v-if="isVisible('lease_end_date')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('lease_end_date')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('lease_end_date')">租约到期日<span class="text-[10px]">{{ sortMark('lease_end_date') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整租约到期日列宽" @pointerdown="startResize($event, 'lease_end_date')" @keydown="resizeKeydown($event, 'lease_end_date')" @dblclick.stop="resetColumn('lease_end_date')" @click.stop></span>
              </th>
              <th v-if="isVisible('move_out_date')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('move_out_date')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('move_out_date')">退租日期<span class="text-[10px]">{{ sortMark('move_out_date') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整退租日期列宽" @pointerdown="startResize($event, 'move_out_date')" @keydown="resizeKeydown($event, 'move_out_date')" @dblclick.stop="resetColumn('move_out_date')" @click.stop></span>
              </th>
              <th v-if="isVisible('deposit')" class="relative py-3 px-4 font-medium text-right whitespace-nowrap" :aria-sort="sortAria('deposit')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('deposit')">押金<span class="text-[10px]">{{ sortMark('deposit') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整押金列宽" @pointerdown="startResize($event, 'deposit')" @keydown="resizeKeydown($event, 'deposit')" @dblclick.stop="resetColumn('deposit')" @click.stop></span>
              </th>
              <th v-if="isVisible('deposit_items')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                押金明细
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整押金明细列宽" @pointerdown="startResize($event, 'deposit_items')" @keydown="resizeKeydown($event, 'deposit_items')" @dblclick.stop="resetColumn('deposit_items')" @click.stop></span>
              </th>
              <th v-if="isVisible('water_mode')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                水费模式
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整水费模式列宽" @pointerdown="startResize($event, 'water_mode')" @keydown="resizeKeydown($event, 'water_mode')" @dblclick.stop="resetColumn('water_mode')" @click.stop></span>
              </th>
              <th v-if="isVisible('water_price')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                水费单价
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整水费单价列宽" @pointerdown="startResize($event, 'water_price')" @keydown="resizeKeydown($event, 'water_price')" @dblclick.stop="resetColumn('water_price')" @click.stop></span>
              </th>
              <th v-if="isVisible('water_monthly_fee')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                水费包月金额
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整水费包月金额列宽" @pointerdown="startResize($event, 'water_monthly_fee')" @keydown="resizeKeydown($event, 'water_monthly_fee')" @dblclick.stop="resetColumn('water_monthly_fee')" @click.stop></span>
              </th>
              <th v-if="isVisible('pay_cycle')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                缴费周期
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整缴费周期列宽" @pointerdown="startResize($event, 'pay_cycle')" @keydown="resizeKeydown($event, 'pay_cycle')" @dblclick.stop="resetColumn('pay_cycle')" @click.stop></span>
              </th>
              <th v-if="isVisible('pay_day')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                缴费日
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整缴费日列宽" @pointerdown="startResize($event, 'pay_day')" @keydown="resizeKeydown($event, 'pay_day')" @dblclick.stop="resetColumn('pay_day')" @click.stop></span>
              </th>
              <th v-if="isVisible('remind_days')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                提前提醒天数
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整提前提醒天数列宽" @pointerdown="startResize($event, 'remind_days')" @keydown="resizeKeydown($event, 'remind_days')" @dblclick.stop="resetColumn('remind_days')" @click.stop></span>
              </th>
              <th v-if="isVisible('billing_anchor_day')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                出账日锚点
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整出账日锚点列宽" @pointerdown="startResize($event, 'billing_anchor_day')" @keydown="resizeKeydown($event, 'billing_anchor_day')" @dblclick.stop="resetColumn('billing_anchor_day')" @click.stop></span>
              </th>
              <th v-if="isVisible('cycle_billing')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                整单按周期出账
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整整单按周期出账列宽" @pointerdown="startResize($event, 'cycle_billing')" @keydown="resizeKeydown($event, 'cycle_billing')" @dblclick.stop="resetColumn('cycle_billing')" @click.stop></span>
              </th>
              <th v-if="isVisible('excluded_fees')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                不参与计费项目
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整不参与计费项目列宽" @pointerdown="startResize($event, 'excluded_fees')" @keydown="resizeKeydown($event, 'excluded_fees')" @dblclick.stop="resetColumn('excluded_fees')" @click.stop></span>
              </th>
              <th v-if="isVisible('billing')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                计费与缴费
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整计费与缴费列宽" @pointerdown="startResize($event, 'billing')" @keydown="resizeKeydown($event, 'billing')" @dblclick.stop="resetColumn('billing')" @click.stop></span>
              </th>
              <th v-if="isVisible('init_water')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                入住水表
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整入住水表列宽" @pointerdown="startResize($event, 'init_water')" @keydown="resizeKeydown($event, 'init_water')" @dblclick.stop="resetColumn('init_water')" @click.stop></span>
              </th>
              <th v-if="isVisible('init_elec')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                入住电表
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整入住电表列宽" @pointerdown="startResize($event, 'init_elec')" @keydown="resizeKeydown($event, 'init_elec')" @dblclick.stop="resetColumn('init_elec')" @click.stop></span>
              </th>
              <th v-if="isVisible('init_gas')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                入住燃气表
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整入住燃气表列宽" @pointerdown="startResize($event, 'init_gas')" @keydown="resizeKeydown($event, 'init_gas')" @dblclick.stop="resetColumn('init_gas')" @click.stop></span>
              </th>
              <th v-if="isVisible('notes')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('notes')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('notes')">备注<span class="text-[10px]">{{ sortMark('notes') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整备注列宽" @pointerdown="startResize($event, 'notes')" @keydown="resizeKeydown($event, 'notes')" @dblclick.stop="resetColumn('notes')" @click.stop></span>
              </th>
              <th v-if="isVisible('created_at')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('created_at')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('created_at')">创建时间<span class="text-[10px]">{{ sortMark('created_at') }}</span></button><span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整创建时间列宽" @pointerdown="startResize($event, 'created_at')" @keydown="resizeKeydown($event, 'created_at')" @dblclick.stop="resetColumn('created_at')" @click.stop></span></th>
              <th v-if="isVisible('updated_at')" class="relative py-3 px-4 font-medium whitespace-nowrap" :aria-sort="sortAria('updated_at')"><button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('updated_at')">更新时间<span class="text-[10px]">{{ sortMark('updated_at') }}</span></button><span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整更新时间列宽" @pointerdown="startResize($event, 'updated_at')" @keydown="resizeKeydown($event, 'updated_at')" @dblclick.stop="resetColumn('updated_at')" @click.stop></span></th>
              <TableActionColumn
                v-if="isVisible('operation')"
                tag="th"
                label="操作"
                :sticky="stickyAction"
                resizable
                @resize="startResize($event, 'operation')"
                @resize-keydown="resizeKeydown($event, 'operation')"
                @reset-width="resetColumn('operation')"
              />
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="t in tenants" :key="t.id" class="hover:bg-muted/30 transition-colors">
              <td class="px-3 py-3 text-center">
                <SelectionCheckbox :label="`选择 ${t.name} 租户`" :checked="isSelected(t.id)" @change="toggleSelected(t.id)" />
              </td>
              <td v-if="isVisible('name')" class="py-3 px-4">
                <RouterLink
                  v-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills')"
                  :to="{ name: 'RentalTenantDetail', params: { id: t.id } }"
                  class="block font-semibold text-brand-600 dark:text-brand-300 hover:underline break-words"
                  :title="`${t.name}（查看详情与统计）`"
                >{{ t.name }}</RouterLink>
                <div v-else class="font-semibold text-foreground break-words" :title="t.name">{{ t.name }}</div>
              </td>
              <td v-if="isVisible('active')" class="py-3 px-4">
                <span v-if="t.active" class="badge bg-emerald-500/10 text-emerald-600 dark:text-emerald-300">在租</span>
                <span v-else class="badge bg-muted text-muted-foreground">已退租</span>
              </td>
              <td v-if="isVisible('phone')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums break-all" :title="t.phone || ''">{{ t.phone || '—' }}</span>
              </td>
              <td v-if="isVisible('id_card')" class="py-3 px-4 text-xs">
                <span class="tabular-nums break-all" :title="t.id_card || ''">{{ t.id_card || '—' }}</span>
              </td>
              <td v-if="isVisible('address')" class="py-3 px-4">
                <div class="max-w-[200px] truncate text-xs text-muted-foreground" :title="t.address">{{ t.address || '—' }}</div>
              </td>
              <td v-if="isVisible('emergency_contact')" class="py-3 px-4">
                <span class="text-muted-foreground break-words" :title="t.emergency_contact || ''">{{ t.emergency_contact || '—' }}</span>
              </td>
              <td v-if="isVisible('emergency_phone')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums break-all" :title="t.emergency_phone || ''">{{ t.emergency_phone || '—' }}</span>
              </td>
              <td v-if="isVisible('birthday')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ tenantBirthday(t) || '—' }}</span>
              </td>
              <td v-if="isVisible('gender')" class="py-3 px-4">
                <span class="text-muted-foreground">{{ t.gender ? genderLabel(t.gender) : '—' }}</span>
              </td>
              <td v-if="isVisible('age')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ tenantAge(t) || '—' }}</span>
              </td>
              <td v-if="isVisible('tags')" class="py-3 px-4">
                <div v-if="t.tags?.length" class="flex flex-wrap gap-1">
                  <span v-for="tag in t.tags" :key="tag" class="badge !px-1.5 !py-0.5 text-[11px] bg-brand-500/10 text-brand-600 dark:text-brand-300">{{ tag }}</span>
                </div>
                <span v-else class="text-muted-foreground">—</span>
              </td>
              <td v-if="isVisible('community')" class="py-3 px-4">
                <span class="text-muted-foreground break-words" :title="t.room_community || ''">{{ t.room_community || '—' }}</span>
              </td>
              <td v-if="isVisible('building')" class="py-3 px-4">
                <span class="text-muted-foreground whitespace-nowrap" :title="t.room_building || ''">{{ t.room_building || '—' }}</span>
              </td>
              <td v-if="isVisible('unit')" class="py-3 px-4">
                <span class="text-muted-foreground whitespace-nowrap" :title="t.room_unit || ''">{{ t.room_unit || '—' }}</span>
              </td>
              <td v-if="isVisible('floor')" class="py-3 px-4">
                <span class="text-muted-foreground whitespace-nowrap" :title="t.room_floor ? t.room_floor + '层' : ''">{{ t.room_floor ? t.room_floor + '层' : '—' }}</span>
              </td>
              <td v-if="isVisible('room')" class="py-3 px-4">
                <span class="text-foreground break-all" :title="t.room_label || t.room_no || ''">{{ t.room_no || '—' }}</span>
              </td>
              <td v-if="isVisible('move_in_date')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ t.move_in_date || '—' }}</span>
              </td>
              <td v-if="isVisible('lease_end_date')" class="py-3 px-4 tabular-nums">
                <template v-if="t.lease_end_date">
                  <div class="text-muted-foreground tabular-nums">{{ t.lease_end_date }}</div>
                  <div v-if="leaseStatus(t)" class="text-xs font-medium" :class="leaseStatus(t)!.cls">{{ leaseStatus(t)!.text }}</div>
                </template>
                <span v-else class="text-muted-foreground">—</span>
              </td>
              <td v-if="isVisible('move_out_date')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ t.move_out_date || '—' }}</span>
              </td>
              <td v-if="isVisible('deposit')" class="py-3 px-4 text-right tabular-nums">
                <div class="text-right tabular-nums" :class="t.deposit ? 'text-foreground' : 'text-muted-foreground'">{{ t.deposit ? formatMoney(t.deposit) : '—' }}</div>
                <button
                  v-if="t.deposit || t.deposit_photos_count"
                  class="mt-0.5 text-[11px] font-normal text-brand-600 dark:text-brand-300 hover:underline"
                  @click="openDepositPhotos(t)"
                >押金单{{ t.deposit_photos_count ? ` ${t.deposit_photos_count}` : ' +' }}</button>
              </td>
              <td v-if="isVisible('deposit_items')" class="py-3 px-4">
                <div v-if="t.deposit_items?.length" class="max-w-[220px] truncate text-xs text-muted-foreground" :title="tenantDepositItemsText(t)">{{ tenantDepositItemsText(t) }}</div>
                <span v-else class="text-muted-foreground">—</span>
              </td>
              <td v-if="isVisible('water_mode')" class="py-3 px-4">
                <span class="text-muted-foreground">{{ waterModeLabel(tenantResolvedBilling(t).waterMode) }}</span>
              </td>
              <td v-if="isVisible('water_price')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ tenantWaterPriceText(t) || '—' }}</span>
              </td>
              <td v-if="isVisible('water_monthly_fee')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ tenantWaterMonthlyText(t) || '—' }}</span>
              </td>
              <td v-if="isVisible('pay_cycle')" class="py-3 px-4">
                <span class="text-muted-foreground">{{ cycleLabel(tenantResolvedBilling(t).payCycle) }}</span>
              </td>
              <td v-if="isVisible('pay_day')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ tenantPayDayText(t) || '—' }}</span>
              </td>
              <td v-if="isVisible('remind_days')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ tenantResolvedBilling(t).remindDays }}</span>
              </td>
              <td v-if="isVisible('billing_anchor_day')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ t.billing_anchor_day || 1 }}</span>
              </td>
              <td v-if="isVisible('cycle_billing')" class="py-3 px-4">
                <span class="text-muted-foreground">{{ t.cycle_billing ? '是' : '否' }}</span>
              </td>
              <td v-if="isVisible('excluded_fees')" class="py-3 px-4">
                <span class="text-muted-foreground text-xs break-words" :title="tenantExcludedNamesText(t) || ''">{{ tenantExcludedNamesText(t) || '—' }}</span>
              </td>
              <td v-if="isVisible('billing')" class="py-3 px-4">
                <span class="text-muted-foreground text-xs break-words" :title="tenantBillingSummary(t, billingDefaults) + tenantExcludedText(t)">{{ tenantBillingSummary(t, billingDefaults) }}<span v-if="tenantExcludedText(t)">{{ tenantExcludedText(t) }}</span></span>
              </td>
              <td v-if="isVisible('init_water')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ t.init_water ? t.init_water : '—' }}</span>
              </td>
              <td v-if="isVisible('init_elec')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ t.init_elec ? t.init_elec : '—' }}</span>
              </td>
              <td v-if="isVisible('init_gas')" class="py-3 px-4">
                <span class="text-muted-foreground tabular-nums">{{ t.init_gas ? t.init_gas : '—' }}</span>
              </td>
              <td v-if="isVisible('notes')" class="py-3 px-4">
                <div class="max-w-[180px] truncate text-muted-foreground" :title="t.notes">{{ t.notes || '—' }}</div>
              </td>
              <td v-if="isVisible('created_at')" class="py-3 px-4 text-muted-foreground text-xs tabular-nums whitespace-nowrap">{{ formatAuditTime(t.created_at) }}</td>
              <td v-if="isVisible('updated_at')" class="py-3 px-4 text-muted-foreground text-xs tabular-nums whitespace-nowrap">{{ formatAuditTime(t.updated_at) }}</td>
              <TableActionColumn v-if="isVisible('operation')" tag="td" :sticky="stickyAction" padding="py-3 px-4">
                <!-- 操作按钮太多（最多 11 个），只留高频的合同/附件/编辑/删除，其余收进「更多」。
                     2026-12-10 用户要求：不用 hover 展开（手机没有悬停），改为点击展开。 -->
                <RowActionMenu>
                  <button class="text-brand-600 dark:text-brand-300 hover:underline" @click="openContracts(t)">
                    合同<span v-if="t.contracts_count" class="ml-0.5 tabular-nums">{{ t.contracts_count }}</span>
                  </button>
                  <button class="text-brand-600 dark:text-brand-300 hover:underline" @click="openAttachments(t)">
                    附件<span v-if="t.attachments_count" class="ml-0.5 tabular-nums">{{ t.attachments_count }}</span>
                  </button>
                  <button v-if="ledgerStore.canEdit('tenants')" class="text-brand-600 dark:text-brand-300 hover:underline" @click="openEdit(t)">编辑</button>
                  <button v-if="ledgerStore.canFull('tenants')" class="text-destructive hover:underline" @click="remove(t)">删除</button>
                  <template #more>
                    <RouterLink
                      v-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills')"
                      :to="{ name: 'RentalTenantDetail', params: { id: t.id } }"
                      class="text-brand-600 dark:text-brand-300"
                    >详情与统计</RouterLink>
                    <button v-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills')" class="text-brand-600 dark:text-brand-300" @click="openCheckinReceipts(t)">入住单据</button>
                    <button v-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills')" class="text-brand-600 dark:text-brand-300" @click="openFirstBill(t)">首期账单</button>
                    <!-- 住户成员：只登记身份、不参与计费；0 人时也留入口（随时补录） -->
                    <button class="text-brand-600 dark:text-brand-300" @click="openMembers(t)">
                      {{ t.members_count ? `成员 ${t.members_count}` : '＋成员' }}
                    </button>
                    <!-- 续租：老租户续半年/一年是最常见的动作 -->
                    <button v-if="ledgerStore.canEdit('tenants') && t.active" class="text-brand-600 dark:text-brand-300" @click="openRenew(t)">续租</button>
                    <button v-if="ledgerStore.canEdit('tenants') && ledgerStore.canEdit('bills') && t.active" class="text-brand-600 dark:text-brand-300" @click="openTransfer(t)">换房</button>
                    <button v-if="ledgerStore.canEdit('tenants') && t.active" class="text-amber-600 dark:text-amber-300" @click="checkoutOnly(t)">退租</button>
                    <button v-if="ledgerStore.canEdit('tenants') && ledgerStore.canEdit('bills') && t.active" class="text-amber-600 dark:text-amber-300" @click="checkout(t)">退租结算</button>
                    <button v-else-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills') && t.checkout_settlement_id" class="text-brand-600 dark:text-brand-300" @click="checkout(t)">结算单</button>
                    <button v-else-if="ledgerStore.canEdit('tenants') && ledgerStore.canEdit('bills')" class="text-brand-600 dark:text-brand-300" @click="checkout(t)">补结算</button>
                    <button v-if="ledgerStore.canEdit('tenants')" class="text-brand-600 dark:text-brand-300" @click="openAccount(t)">
                      账号<span v-if="t.account_user_id" class="ml-0.5 text-emerald-600 dark:text-emerald-400" title="已关联登录账号">✓</span>
                    </button>
                  </template>
                </RowActionMenu>
              </TableActionColumn>
            </tr>
          </tbody>
        </table>
      </TableScroll>

      <!-- 手机端：卡片列表（紧凑版） -->
      <div class="md:hidden p-2 space-y-1.5">
        <div v-for="t in tenants" :key="t.id" class="rounded-xl border border-border bg-surface/80 px-3 py-2.5 space-y-1.5">
          <div class="flex items-start justify-between gap-2">
            <SelectionCheckbox class="mt-0.5" :label="`选择 ${t.name} 租户`" :checked="isSelected(t.id)" @change="toggleSelected(t.id)" />
            <div class="min-w-0 flex-1 break-words">
              <RouterLink
                v-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills')"
                :to="{ name: 'RentalTenantDetail', params: { id: t.id } }"
                class="text-sm font-semibold text-brand-600 dark:text-brand-300 underline decoration-dotted underline-offset-2"
                :title="`查看 ${t.name} 的详情与统计`"
              >{{ t.name }}</RouterLink>
              <span v-else class="text-sm font-semibold text-foreground break-words">{{ t.name }}</span>
              <span class="text-[11px] text-muted-foreground ml-1.5 tabular-nums break-all">{{ t.phone || '' }}</span>
              <div v-if="t.tags?.length" class="flex flex-wrap gap-1 mt-1">
                <span v-for="tag in t.tags" :key="tag" class="badge !px-1.5 !py-0.5 text-[11px] bg-brand-500/10 text-brand-600 dark:text-brand-300">{{ tag }}</span>
              </div>
            </div>
            <span v-if="t.active" class="badge shrink-0 !px-1.5 !py-0.5 text-[11px] bg-emerald-500/10 text-emerald-600 dark:text-emerald-300">在租</span>
            <span v-else class="badge shrink-0 !px-1.5 !py-0.5 text-[11px] bg-muted text-muted-foreground">已退租</span>
          </div>

          <div class="text-[11px] leading-5 text-muted-foreground break-words">
            <div>
              房源 <span class="text-foreground break-all">{{ t.room_label || t.room_no || '—' }}</span><template v-if="t.deposit"> · 押金 <span class="text-foreground tabular-nums">{{ formatMoney(t.deposit) }} 元</span></template>
              <button
                v-if="t.deposit || t.deposit_photos_count"
                class="ml-1 text-brand-600 dark:text-brand-300"
                @click="openDepositPhotos(t)"
              >押金单{{ t.deposit_photos_count ? ` ${t.deposit_photos_count}` : ' +' }}</button>
            </div>
            <div>计费 {{ tenantBillingSummary(t, billingDefaults) }}<span v-if="tenantExcludedText(t)">{{ tenantExcludedText(t) }}</span></div>
            <div class="tabular-nums">入住 {{ t.move_in_date || '—' }} · 到期 {{ t.lease_end_date || '—' }}<template v-if="t.move_out_date"> · 退租 {{ t.move_out_date }}</template>
              <span v-if="leaseStatus(t)" class="ml-1 font-medium" :class="leaseStatus(t)!.cls">{{ leaseStatus(t)!.text }}</span>
            </div>
            <div class="tabular-nums">身份证 {{ t.id_card || '—' }} · 紧急联系人 {{ t.emergency_contact || '—' }} {{ t.emergency_phone || '' }}</div>
            <div v-if="t.notes" class="truncate" :title="t.notes">{{ t.notes }}</div>
            <details class="rounded-md bg-muted/50 px-2 py-1.5 text-[11px] leading-5 text-muted-foreground">
              <summary class="cursor-pointer select-none text-brand-600 dark:text-brand-300">全部资料</summary>
              <div class="mt-1 space-y-0.5 break-words">
                <div>身份证号 <span class="text-foreground tabular-nums">{{ t.id_card || '—' }}</span></div>
                <div>身份证住址 <span class="text-foreground">{{ t.address || '—' }}</span></div>
                <div>紧急联系人 <span class="text-foreground">{{ t.emergency_contact || '—' }}</span> · {{ t.emergency_phone || '—' }}</div>
                <div>出生日期 {{ tenantBirthday(t) || '—' }} · 性别 {{ t.gender ? genderLabel(t.gender) : '—' }}<template v-if="tenantAge(t)"> · 年龄 {{ tenantAge(t) }}</template></div>
                <div v-if="t.deposit_items?.length">押金明细 {{ tenantDepositItemsText(t) }}</div>
                <div>水费 {{ waterModeLabel(tenantResolvedBilling(t).waterMode) }} · 单价 {{ tenantWaterPriceText(t) || '—' }} · 包月 {{ tenantWaterMonthlyText(t) || '—' }}</div>
                <div>缴费周期 {{ cycleLabel(tenantResolvedBilling(t).payCycle) }} · 缴费日 {{ tenantPayDayText(t) || '—' }} · 提前 {{ tenantResolvedBilling(t).remindDays }} 天提醒</div>
                <div>出账日锚点 {{ t.billing_anchor_day || 1 }} · 整单按周期出账 {{ t.cycle_billing ? '是' : '否' }}</div>
                <div v-if="tenantExcludedNamesText(t)">不参与计费项目 {{ tenantExcludedNamesText(t) }}</div>
                <div>入住表底 水 {{ t.init_water || '—' }} · 电 {{ t.init_elec || '—' }} · 燃气 {{ t.init_gas || '—' }}</div>
                <div v-if="t.tags?.length">标签 {{ t.tags.join('、') }}</div>
              </div>
            </details>
          </div>

          <div class="flex items-center gap-3 pt-0.5 border-t border-border/60 text-xs">
            <!-- 手机端同样收起：只留高频操作，其余进「更多」，避免按钮换行占掉卡片高度 -->
            <RowActionMenu>
              <button class="text-brand-600 dark:text-brand-300" @click="openContracts(t)">
                合同<span v-if="t.contracts_count" class="ml-0.5 tabular-nums">{{ t.contracts_count }}</span>
              </button>
              <button class="text-brand-600 dark:text-brand-300" @click="openAttachments(t)">
                附件<span v-if="t.attachments_count" class="ml-0.5 tabular-nums">{{ t.attachments_count }}</span>
              </button>
              <button v-if="ledgerStore.canEdit('tenants')" class="text-brand-600 dark:text-brand-300" @click="openEdit(t)">编辑</button>
              <button v-if="ledgerStore.canFull('tenants')" class="text-destructive" @click="remove(t)">删除</button>
              <template #more>
                <RouterLink
                  v-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills')"
                  :to="{ name: 'RentalTenantDetail', params: { id: t.id } }"
                  class="text-brand-600 dark:text-brand-300"
                >详情与统计</RouterLink>
                <button v-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills')" class="text-brand-600 dark:text-brand-300" @click="openCheckinReceipts(t)">入住单据</button>
                <button v-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills')" class="text-brand-600 dark:text-brand-300" @click="openFirstBill(t)">首期账单</button>
                <button class="text-brand-600 dark:text-brand-300" @click="openMembers(t)">
                  {{ t.members_count ? `成员 ${t.members_count}` : '成员' }}
                </button>
                <button v-if="ledgerStore.canEdit('tenants') && t.active" class="text-brand-600 dark:text-brand-300" @click="openRenew(t)">续租</button>
                <button v-if="ledgerStore.canEdit('tenants') && ledgerStore.canEdit('bills') && t.active" class="text-brand-600 dark:text-brand-300" @click="openTransfer(t)">换房</button>
                <button v-if="ledgerStore.canEdit('tenants') && t.active" class="text-amber-600 dark:text-amber-300" @click="checkoutOnly(t)">退租</button>
                <button v-if="ledgerStore.canEdit('tenants') && ledgerStore.canEdit('bills') && t.active" class="text-amber-600 dark:text-amber-300" @click="checkout(t)">退租结算</button>
                <button v-else-if="ledgerStore.canView('tenants') && ledgerStore.canView('bills') && t.checkout_settlement_id" class="text-brand-600 dark:text-brand-300" @click="checkout(t)">结算单</button>
                <button v-else-if="ledgerStore.canEdit('tenants') && ledgerStore.canEdit('bills')" class="text-brand-600 dark:text-brand-300" @click="checkout(t)">补结算</button>
                <button v-if="ledgerStore.canEdit('tenants')" class="text-brand-600 dark:text-brand-300" @click="openAccount(t)">
                  账号<span v-if="t.account_user_id" class="ml-0.5 text-emerald-600 dark:text-emerald-400">✓</span>
                </button>
              </template>
            </RowActionMenu>
          </div>
        </div>
      </div>
      </template>
      <Pagination v-if="total > pageSize" :total="total" :page="page" :page-size="pageSize" @change="load" />
    </div>

    <!-- 新增/编辑弹窗 -->
    <Modal v-model="showModal" :title="editing ? '编辑租户' : '登记租户'">
      <form class="space-y-4" novalidate @submit.prevent="save">
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">姓名 *</label>
            <input v-model="form.name" class="input-field" placeholder="租户姓名" required />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">电话</label>
            <input v-model="form.phone" class="input-field" placeholder="选填" />
          </div>
        </div>
        <!-- 身份证号独占一行，选填 -->
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">身份证号</label>
          <input v-model="form.id_card" class="input-field" placeholder="选填" />
        </div>
        <!-- 身份证住址：v0.6.10 起落到租户档案上（此前只在登记申请里，转入登记后就丢了），
             租客也能在门户里提交申请修改、由房东在这里审阅后生效。 -->
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">身份证住址</label>
          <input v-model="form.address" class="input-field" placeholder="选填" />
        </div>
        <!-- 紧急联系人：租客可在门户申请修改 -->
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">紧急联系人</label>
            <input v-model="form.emergency_contact" class="input-field" placeholder="选填" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">紧急联系电话</label>
            <input v-model="form.emergency_phone" class="input-field" placeholder="选填" />
          </div>
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">标签</label>
          <TagInput v-model="formTags" :suggestions="tagOptions" placeholder="如 优质 / 中介介绍 / 长租，回车添加" />
          <p class="text-[11px] text-muted-foreground mt-1">自由打标，方便按标签分组和筛选租户。</p>
        </div>
        <div>
          <div class="mb-1.5 flex items-center justify-between gap-2">
            <label class="text-xs font-semibold text-muted-foreground">所属房源 *</label>
            <label class="flex shrink-0 items-center gap-1.5 text-[11px] text-muted-foreground cursor-pointer">
              <input v-model="showOccupiedRooms" type="checkbox" class="h-3.5 w-3.5 accent-brand-500" />
              显示已租房间
            </label>
          </div>
          <RoomSelect v-model.number="form.room_id" :rooms="tenantRoomOptions" placeholder="请选择房源" required />
          <p v-if="allRooms.length === 0" class="text-xs text-destructive mt-1">请先在「房源管理」中添加房源</p>
          <p v-else-if="tenantRoomOptions.length === 0" class="text-xs text-destructive mt-1">暂无空闲房源，可勾选「显示已租房间」后选择。</p>
        </div>
        <!-- 计费与缴费：每个租户可以不一样，未设置时跟随偏好设置里的全局默认 -->
        <div class="rounded-xl border border-border p-3.5 space-y-3">
          <div>
            <p class="text-xs font-semibold text-muted-foreground">计费与缴费（按租户设置，留空跟随全局默认）</p>
            <p class="text-[11px] text-muted-foreground mt-1">当前全局默认：{{ globalBillingText(billingDefaults) }}</p>
          </div>
          <!-- 收费项目勾选：勾选 = 参与该租户的账单结算，未勾选项目出账费用为 0 -->
          <div>
            <p class="text-xs text-muted-foreground block mb-1.5">收费项目（勾选 = 参与本租户的账单结算）</p>
            <div class="flex flex-wrap gap-1.5">
              <label
                v-for="fi in billableFeeItems" :key="fi.key"
                class="flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-xs cursor-pointer select-none transition-colors"
                :class="feeChecked(fi.key) ? 'border-brand-500/60 bg-brand-500/10 text-foreground' : 'border-border text-muted-foreground'"
              >
                <input type="checkbox" class="w-3.5 h-3.5 accent-indigo-500 shrink-0" :checked="feeChecked(fi.key)" @change="toggleFee(fi.key)" />
                {{ fi.name }}
              </label>
            </div>
            <p v-if="excludedFeeNames" class="text-[11px] text-muted-foreground mt-1.5">
              不参与：{{ excludedFeeNames }}，出账时这些项目费用为 0；之后新增的收费项目默认参与，需排除再回来取消勾选。
            </p>
          </div>
          <div class="grid grid-cols-2 gap-3">
            <div>
              <label class="text-xs text-muted-foreground block mb-1.5">水费计费方式</label>
              <select v-model="form.water_mode" class="input-field !py-2" @change="onWaterModeChange">
                <option value="">跟随全局</option>
                <option value="meter">按吨计价</option>
                <option value="monthly">包月</option>
              </select>
            </div>
            <div>
              <label class="text-xs text-muted-foreground block mb-1.5">
                水费{{ formWaterMode === 'monthly' ? '包月金额（元/月）' : '单价（元/吨）' }}
              </label>
              <!-- 跟随全局时只展示全局默认值（灰色只读）；显式选择后可改，清空或 0 = 跟随全局 -->
              <input
                v-if="formWaterFollows"
                :value="formatMoney(formWaterGlobalAmount)"
                type="number" class="input-field !py-2 bg-muted/60 text-muted-foreground" disabled
              />
              <input
                v-else-if="formWaterMode === 'monthly'"
                v-model.number="form.water_monthly_fee" type="number" :step="amountInputStep()" min="0"
                class="input-field !py-2" placeholder="如 40，0 = 跟随全局"
              />
              <input
                v-else
                v-model.number="form.water_price" type="number" :step="amountInputStep()" min="0"
                class="input-field !py-2" placeholder="如 5，0 = 跟随全局"
              />
            </div>
          </div>
          <!-- 手机端两列换行排布（第三项落到下一行），桌面端保持一行三列 -->
          <div class="grid grid-cols-2 sm:grid-cols-3 gap-3">
            <div>
              <label class="text-xs text-muted-foreground block mb-1.5">缴费周期</label>
              <select v-model="form.pay_cycle" class="input-field !py-2">
                <option value="">跟随全局</option>
                <!-- 周期选项集中在 utils/cycle.ts（月付/季付/半年付/年付），
                     新增周期只改那一处，页面不再写字面量 -->
                <option v-for="o in payCycleOptions" :key="o.value" :value="o.value">{{ o.label }}</option>
              </select>
            </div>
            <div>
              <label class="text-xs text-muted-foreground block mb-1.5">出账日（几号起算）</label>
              <input
                v-model.number="form.billing_anchor_day" type="number" min="0" max="28" class="input-field !py-2"
                placeholder="自动取入住日"
              />
              <p class="text-[11px] text-muted-foreground mt-1">
                留空或 0 = 自动取入住日：16 号入住就按「16 号到次月 15 号」出。填 1 = 固定按自然月。
              </p>
            </div>
            <div>
              <label class="text-xs text-muted-foreground block mb-1.5">缴费日（几号）</label>
              <input
                v-model="payDayInput" type="number" min="0" max="31" class="input-field !py-2"
                placeholder="跟随全局"
              />
              <p class="text-[11px] text-muted-foreground mt-1">填了出账日后，出账日优先。</p>
            </div>
            <div>
              <label class="text-xs text-muted-foreground block mb-1.5">提前提醒天数</label>
              <input
                v-model="remindDaysInput" type="number" min="0" max="30" class="input-field !py-2"
                placeholder="跟随全局"
              />
            </div>
          </div>
          <!-- 整单按缴费周期出账（2026-12-01 粉丝反馈）：
               季付租客的水电费与抄表通常也是一个季度一次，默认口径「每月一张
               账单、水电按月收」会让他每月都被提醒一次。勾上这个开关后，该房
               每个缴费周期只出一张单，房租与包月水费按周期月数计、水电读数按
               整季累计，提醒也只在周期到期前出现。默认不勾，行为不变。 -->
          <div class="rounded-xl border border-border bg-muted/40 px-2.5 py-2 sm:px-3 sm:py-2.5">
            <label class="flex items-start gap-2 cursor-pointer">
              <input
                v-model="form.cycle_billing" type="checkbox"
                class="mt-0.5 h-4 w-4 shrink-0 rounded border-border accent-brand-500"
                :disabled="!cycleBillingApplicable"
              />
              <span class="min-w-0">
                <span class="text-xs font-medium text-foreground">
                  整单按缴费周期出账（{{ cycleBillingApplicable ? cycleLabel(formCycleResolved) : '需先选季付及以上周期' }}）
                </span>
                <span class="block text-[11px] text-muted-foreground mt-0.5 leading-relaxed">
                  {{ cycleBillingApplicable
                    ? `勾选后这间房${billingIntervalText(formCycleResolved, true)}只出一张账单：房租与包月水费按 ${cycleMonths(formCycleResolved)} 个月计，水电抄表也${billingIntervalText(formCycleResolved, true)}一次，缴费提醒只在周期到期前出现。不勾选则每月一张账单、水电按月收。`
                    : '缴费周期为月付时，整单按周期与每月一张等价；先把缴费周期选成两月付 / 季付 / 半年付 / 年付（或让全局默认是多月周期）才用得上。' }}
                </span>
              </span>
            </label>
          </div>
          <p class="text-[11px] text-muted-foreground">
            当前全局：{{ waterModeLabel(billingDefaults.waterMode) }} {{ formatMoney(formWaterGlobalAmount) }} 元 · {{ cycleLabel(billingDefaults.payCycle) }} · {{ payDayText(billingDefaults.payDay) }} · 提前 {{ billingDefaults.remindDays }} 天提醒。
            {{ formWaterFollows
              ? ''
              : (formWaterMode === 'monthly'
                ? '水费按每月固定金额计，不抄表；金额留空或 0 = 跟随全局默认'
                : '水费按用量 × 单价计；单价留空或 0 = 跟随全局默认') }}
            缴费周期决定固定费（租金/卫生费/管理费）多久收一次；默认水/电/燃气仍按月抄表出账，勾上下面「整单按缴费周期出账」后水电也按周期一次收。缴费日留空或 0 表示不提醒，1-31 号按日提醒（当月没有这一天按月末算）。
          </p>
        </div>
        <TenantBillingOverridesCard v-model="form" :room="formRoom" :billing-defaults="billingDefaults" />
        <TenantFeeItemsEditor v-if="editing" :tenant-id="editing.id" :can-edit="ledgerStore.canEdit('tenants')" />
        <TenantReceiptSettingsCard v-if="editing" :tenant-id="editing.id" />
        <p v-else class="text-[11px] text-muted-foreground">保存租户后，可继续配置本租户特殊费用和收据显示偏好。</p>
        <!-- 手机端两列换行排布，桌面端一行三列 -->
        <div class="grid grid-cols-2 sm:grid-cols-3 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">入住日期</label>
            <DateField v-model="form.move_in_date" type="date" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">到期时间</label>
            <DateField v-model="form.lease_end_date" type="date" />
            <!-- 租期快捷 chip：半年 / 一年最常用，按入住日期一键算到期日（2026-10-20 粉丝需求） -->
            <LeaseTermChips
              class="mt-1.5"
              :model-value="formLeaseTerm"
              :base-date="form.move_in_date || ''"
              base-label="入住日期"
              @update:model-value="onTenantFormTerm"
            />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">押金合计（元）</label>
            <input
              v-model.number="form.deposit" type="number" :step="amountInputStep()" min="0" class="input-field" placeholder="0"
              :disabled="depositItemsList.length > 0"
            />
            <p v-if="depositItemsList.length" class="text-[11px] text-muted-foreground mt-1">
              已按下分明细自动合计；要手填总额请先清空明细。
            </p>
          </div>
        </div>
        <!-- 押金细分（issue #9）：「押金还有细分 钥匙押金 租房押金」——逐笔登记，
             退租时按笔核对退还；不填则只用上面的合计，行为与以前一致。 -->
        <div class="rounded-xl border border-border p-2.5 sm:p-3 space-y-2">
          <div class="flex items-center justify-between gap-2">
            <div>
              <p class="text-xs font-semibold text-muted-foreground">押金明细（选填）</p>
              <p class="text-[11px] text-muted-foreground mt-0.5">如「租房押金 / 钥匙押金 / 水电押金」分开记，退租时逐笔核对。</p>
            </div>
            <button type="button" class="btn-ghost !py-1 !px-2 text-xs shrink-0" @click="addDepositItem">+ 加一笔</button>
          </div>
          <div v-if="!depositItemsList.length" class="text-[11px] text-muted-foreground">还没有明细，押金按上面的合计收。</div>
          <div v-for="(it, i) in depositItemsList" :key="`dep-${i}`" class="flex items-center gap-2">
            <input v-model="it.name" class="input-field !py-1.5 flex-1" placeholder="名称，如 钥匙押金" maxlength="20" />
            <input v-model.number="it.amount" type="number" :step="amountInputStep()" min="0" class="input-field !py-1.5 w-28" placeholder="金额" />
            <button type="button" class="btn-ghost !py-1.5 !px-2 text-xs shrink-0" @click="removeDepositItem(i)">删</button>
          </div>
          <p v-if="depositItemsList.length" class="text-[11px] text-muted-foreground tabular-nums">
            明细合计 {{ formatMoney(depositItemsSum) }} 元
          </p>
        </div>
        <!-- 入住表底数（Gitee issue IKW41H 需求 7）：「入住登记的时候，顺便记录水电
             煤气各类项目的起始读数」。填了就在该租户的首期账单里当作「上月读数」，
             换租客时不必再从上一任的最后读数硬接；留 0 = 没抄，按房源底数或上期账单走。 -->
        <div class="rounded-xl border border-border p-3">
          <p class="text-xs font-semibold text-muted-foreground">入住表底数（选填）</p>
          <div class="grid grid-cols-3 gap-2 mt-2">
            <div>
              <label class="text-[11px] text-muted-foreground block mb-1">水表</label>
              <input v-model.number="form.init_water" type="number" :step="meterInputStep('water')" min="0" class="input-field !py-2" placeholder="0" />
            </div>
            <div>
              <label class="text-[11px] text-muted-foreground block mb-1">电表</label>
              <input v-model.number="form.init_elec" type="number" :step="meterInputStep('elec')" min="0" class="input-field !py-2" placeholder="0" />
            </div>
            <div>
              <label class="text-[11px] text-muted-foreground block mb-1">燃气表</label>
              <input v-model.number="form.init_gas" type="number" :step="meterInputStep('gas')" min="0" class="input-field !py-2" placeholder="0" />
            </div>
          </div>
          <p class="text-[11px] text-muted-foreground mt-1.5">只在首期账单生效；留 0 表示没抄，按房源底数或上一张账单衔接。</p>
        </div>
        <!-- 押金单照片（选填）：押金不能只录一个数字，实物单子拍照留档，
             换房东/退租结算/对账时都能拿出来对。新租户保存后自动上传。 -->
        <div class="rounded-xl border border-border p-3">
          <TenantDepositPhotos
            :tenant-id="editing?.id ?? 0"
            :can-edit="ledgerStore.canEdit('tenants')"
            v-model:pending="depositFiles"
          />
        </div>
        <!-- 首期账单（2026-11-18 粉丝需求）：勾上后登记成功即有一张「房租+押金」待缴单，
             账期取入住日期所在月（没填按当月），同房同期已有账单会自动跳过不会重复收。
             账单是账单模块的写操作：没有账单权限的成员看不到这个勾选（服务端同样把关）。 -->
        <label v-if="!editing && ledgerStore.canEdit('bills')" class="flex items-start gap-2.5 rounded-xl border border-border p-3 cursor-pointer">
          <input v-model="createFirstBill" type="checkbox" class="mt-0.5 w-4 h-4 accent-indigo-500 shrink-0" />
          <span class="min-w-0">
            <span class="text-sm font-medium text-foreground block">同时生成首期账单（房租＋押金）</span>
            <span class="text-[11px] text-muted-foreground mt-0.5 block">账期取入住日期所在月；押金每房只随首张账单收一次，已有账单的房间自动跳过不重复。</span>
          </span>
        </label>
        <!-- 入住成员：登记租户时就一起录，与租户同一事务保存。
             只登记身份、不参与计费（费用仍只按租户算）；「＋」加一行、行内可改可删，
             保存时以这份列表为准（删掉的行保存后即从档案里移除）。 -->
        <div class="rounded-xl border border-border p-3 space-y-2">
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <span class="text-xs font-semibold text-muted-foreground">入住成员（选填）</span>
              <p class="text-[11px] text-muted-foreground mt-0.5">
                同住的家属或合住人在这里登记，<span class="text-foreground">费用仍只按租户算</span>。
              </p>
            </div>
            <button type="button" class="btn-brand !py-1.5 !px-3 text-xs shrink-0" @click="addMemberRow">＋ 添加成员</button>
          </div>

          <p v-if="formMembers.length === 0" class="text-[11px] text-muted-foreground py-0.5">
            只住租户本人时不填即可；有同住人时点右上角「＋ 添加成员」。
          </p>

          <div v-for="(m, i) in formMembers" :key="m.uid" class="rounded-lg bg-muted/60 p-2.5 space-y-2">
            <div class="flex items-center justify-between gap-2">
              <span class="text-[11px] font-medium text-muted-foreground">成员 {{ i + 1 }}</span>
              <div class="flex items-center gap-2">
                <button
                  type="button"
                  class="text-[11px] px-2 py-0.5 rounded-md border transition-colors"
                  :class="m.active !== false
                    ? 'bg-emerald-500/15 border-emerald-500/40 text-emerald-600 dark:text-emerald-300'
                    : 'bg-muted border-border text-muted-foreground'"
                  @click="m.active = m.active === false"
                >{{ m.active !== false ? '在住' : '已搬离' }}</button>
                <button type="button" class="text-[11px] text-destructive" @click="removeMemberRow(i)">删除</button>
              </div>
            </div>
            <div class="grid grid-cols-2 gap-2">
              <input v-model="m.name" class="input-field !py-2" placeholder="姓名 *" />
              <input v-model="m.relation" class="input-field !py-2" list="member-relations" placeholder="与租户关系" />
              <input v-model="m.phone" class="input-field !py-2" inputmode="tel" placeholder="手机号（选填）" />
              <input v-model="m.id_card" class="input-field !py-2 tabular-nums" placeholder="身份证号（选填）" />
            </div>
            <p v-if="idCardHint(m.id_card || '')" class="text-[11px] text-muted-foreground">{{ idCardHint(m.id_card || '') }}</p>
          </div>
          <datalist id="member-relations">
            <option v-for="r in MEMBER_RELATIONS" :key="r" :value="r" />
          </datalist>
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">备注</label>
          <input v-model="form.notes" class="input-field" placeholder="选填" />
        </div>
        <p v-if="formError" class="text-sm text-destructive">{{ formError }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showModal = false">取消</button>
          <button type="submit" class="btn-brand flex-1" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
        </div>
      </form>
    </Modal>

    <!-- 入住申请审核：租客通过登记链接提交（公开页），确认后转入租户 -->
    <Modal v-model="showApplications" title="入住申请">
      <div class="space-y-3">
        <p class="text-xs text-muted-foreground leading-relaxed">
          登记链接在「房源管理 → 登记链接」生成，发给租客后其提交的资料出现在这里。
          「转入登记」会带出姓名/电话/证件并预选房源，补齐计费设置后保存即入库，身份证照片自动存入租户附件。
        </p>
        <div v-if="applicationsLoading" class="py-8 text-center text-sm text-muted-foreground">加载中…</div>
        <div v-else-if="applications.length === 0" class="py-8 text-center text-sm text-muted-foreground">
          暂无申请。把登记链接发给租客，等 TA 提交后这里就会出现。
        </div>
        <div v-else class="space-y-2.5 max-h-[60vh] overflow-auto pr-0.5">
          <div v-for="a in applications" :key="a.id" class="rounded-xl border border-border p-3">
            <div class="flex items-start justify-between gap-2">
              <div class="min-w-0">
                <div class="text-sm font-semibold text-foreground">
                  {{ a.name }}
                  <span class="text-muted-foreground font-normal text-xs tabular-nums ml-1">{{ a.phone }}</span>
                </div>
                <div class="text-[11px] text-muted-foreground mt-0.5">房源 {{ a.room_label || '—' }} · {{ fmtAppTime(a.created_at) }}</div>
                <div v-if="a.id_card" class="text-[11px] text-muted-foreground mt-0.5 tabular-nums">证件 {{ a.id_card }}</div>
                <div v-if="a.address" class="text-[11px] text-muted-foreground mt-0.5">住址 {{ a.address }}</div>
                <div v-if="a.remark" class="text-[11px] text-muted-foreground mt-0.5">留言：{{ a.remark }}</div>
              </div>
              <span class="badge shrink-0 !px-1.5 !py-0.5 text-[11px]"
                :class="a.status === 'pending' ? 'bg-amber-500/10 text-amber-600 dark:text-amber-300' : a.status === 'approved' ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-300' : 'bg-muted text-muted-foreground'">
                {{ a.status === 'pending' ? '待审核' : a.status === 'approved' ? '已入库' : '已拒绝' }}
              </span>
            </div>
            <div v-if="a.photo_url" class="mt-2">
              <img v-if="photoUrls[a.id]" :src="photoUrls[a.id]" class="max-h-52 rounded-lg border border-border" alt="身份证照片" />
              <button v-else class="text-xs text-brand-600 dark:text-brand-300" @click="loadApplicationPhoto(a)">📷 查看身份证照片</button>
            </div>
            <div v-if="a.status === 'pending'" class="flex items-center gap-4 pt-2 mt-2 border-t border-border/60 text-xs">
              <button v-if="ledgerStore.canEdit('tenants')" class="text-brand-600 dark:text-brand-300 font-medium" @click="convertToTenant(a)">转入登记</button>
              <button v-if="ledgerStore.canEdit('tenants')" class="text-destructive" @click="rejectApplication(a)">拒绝</button>
            </div>
            <div v-else-if="a.status === 'approved'" class="pt-2 mt-2 border-t border-border/60 text-[11px] text-emerald-600 dark:text-emerald-400">已转入租户</div>
            <div v-else class="pt-2 mt-2 border-t border-border/60 text-[11px] text-muted-foreground">已拒绝{{ a.review_note ? `：${a.review_note}` : '' }}</div>
          </div>
        </div>
        <div class="flex justify-end">
          <button class="btn-ghost !py-2 !px-4 text-sm" @click="showApplications = false">关闭</button>
        </div>
      </div>
    </Modal>

    <!-- 租户资料附件弹窗：租房协议、汽车车牌、租客本人照片、身份证等 -->
    <Modal v-model="showAttachments" title="租户资料附件">
      <div class="space-y-4">
        <div class="rounded-xl bg-muted/60 px-3 py-2.5 text-xs text-muted-foreground leading-relaxed">
          <span class="font-semibold text-foreground">{{ attachmentTenantLabel }}</span> ·
          存放租房协议、汽车车牌、租客本人照片、身份证、押金单等留档材料，支持拍照、图片与 PDF。
          图片上传前自动压缩，单个 ≤20MB，每租户最多 40 个；删租户时一并清理。
        </div>

        <div v-if="ledgerStore.canEdit('tenants')" class="space-y-2">
          <!-- 用途备注：整批打一个标签，方便以后在一堆图里认出哪张是什么。
               用按钮组而不是输入框——常见用途就这几类，点一下比打字快。 -->
          <div>
            <span class="text-xs font-semibold text-muted-foreground block mb-1.5">用途备注（选填）</span>
            <div class="flex flex-wrap gap-1.5">
              <button
                v-for="opt in ATTACHMENT_LABELS"
                :key="opt"
                type="button"
                class="px-2.5 py-1 rounded-lg text-xs font-medium border transition-colors"
                :class="attachmentLabel === opt
                  ? 'bg-brand-500/15 border-brand-500/40 text-brand-600 dark:text-brand-300'
                  : 'bg-surface/70 border-border text-muted-foreground hover:bg-muted'"
                @click="attachmentLabel = attachmentLabel === opt ? '' : opt"
              >{{ opt }}</button>
            </div>
          </div>
          <FilePick
            accept="image/*,.pdf"
            multiple
            :disabled="attachmentUploading"
            :label="attachmentUploading ? '上传中…' : '点击选择图片或 PDF'"
            hint="支持拍照、相册图片或 PDF，可多选；图片上传前自动压缩，单个 ≤20MB，每租户最多 40 个"
            @change="uploadAttachmentFiles"
          />
        </div>

        <div v-if="attachmentLoading" class="py-6 text-center text-sm text-muted-foreground">加载中…</div>
        <div v-else-if="attachments.length === 0" class="py-6 text-center text-sm text-muted-foreground">
          还没有上传资料。用手机拍下协议、车牌、租客照片或身份证即可留档。
        </div>
        <ul v-else class="space-y-1.5">
          <li v-for="at in attachments" :key="at.id" class="flex items-center gap-2 rounded-lg bg-muted/60 px-2.5 py-2">
            <span
              class="badge shrink-0 !px-1.5 !py-0.5 text-[11px]"
              :class="at.mime_type === 'application/pdf' ? 'bg-rose-500/10 text-rose-600 dark:text-rose-300' : 'bg-sky-500/10 text-sky-600 dark:text-sky-300'"
            >{{ at.mime_type === 'application/pdf' ? 'PDF' : '图片' }}</span>
            <div class="min-w-0 flex-1">
              <div class="text-xs font-medium text-foreground truncate" :title="at.file_name">{{ at.file_name }}</div>
              <div class="text-[11px] text-muted-foreground tabular-nums">
                <span v-if="at.label" class="text-brand-600 dark:text-brand-300">{{ at.label }} · </span>{{ fmtSize(at.file_size) }} · {{ fmtDate(at.created_at) }}
              </div>
            </div>
            <button class="text-brand-600 dark:text-brand-300 text-xs shrink-0" @click="previewAttachment(at)">预览</button>
            <button class="text-brand-600 dark:text-brand-300 text-xs shrink-0" @click="downloadAttachmentFile(at)">下载</button>
            <button v-if="ledgerStore.canFull('tenants')" class="text-destructive text-xs shrink-0" @click="removeAttachment(at)">删除</button>
          </li>
        </ul>

        <p v-if="attachmentError" class="text-sm text-destructive">{{ attachmentError }}</p>

        <!-- 应用内预览：图片直接渲染，PDF 内嵌 -->
        <div v-if="attachmentPreviewing && attachmentPreviewUrl" class="space-y-2">
          <div class="flex items-center justify-between">
            <span class="text-xs font-semibold text-foreground truncate">预览：{{ attachmentPreviewing.file_name }}</span>
            <button class="text-muted-foreground hover:text-foreground text-xs" @click="closeAttachmentPreview">收起预览</button>
          </div>
          <iframe
            v-if="attachmentPreviewing.mime_type === 'application/pdf'"
            :src="attachmentPreviewUrl"
            class="w-full h-[420px] rounded-xl border border-border bg-white"
            title="附件预览"
          ></iframe>
          <img v-else :src="attachmentPreviewUrl" class="w-full max-h-[420px] object-contain rounded-xl border border-border bg-muted/40" alt="附件预览" />
        </div>

        <div class="flex gap-3 pt-1">
          <button class="btn-ghost flex-1" @click="closeAttachments">关闭</button>
        </div>
      </div>
    </Modal>

    <!-- 押金单照片弹窗：押金不能只录一个数字，实物单子单独留档入口 -->
    <Modal v-model="showDepositPhotos" title="押金单照片">
      <div v-if="depositTenant" class="space-y-3">
        <div class="rounded-xl bg-muted/60 px-3 py-2.5 text-xs text-muted-foreground leading-relaxed">
          <span class="font-semibold text-foreground">{{ depositTenant.name }}</span>
          · {{ depositTenant.room_label || depositTenant.room_no || '—' }}
          · 押金 <span class="font-semibold text-foreground tabular-nums">{{ formatMoney(depositTenant.deposit) }} 元</span>
          <p class="mt-1">拍下押金单实物留档，退租结算、换房东、对账时都有据可查；照片按租户保存，换租客不会丢。</p>
        </div>
        <TenantDepositPhotos
          :tenant-id="depositTenant.id"
          :can-edit="ledgerStore.canEdit('tenants')"
          @changed="onDepositPhotosChanged"
        />
        <div class="flex gap-3 pt-1">
          <button class="btn-ghost flex-1" @click="showDepositPhotos = false">关闭</button>
        </div>
      </div>
    </Modal>

    <!-- 合同存档弹窗 -->
    <Modal v-model="showContracts" title="租赁合同">
      <div class="space-y-4">
        <div class="rounded-xl bg-muted/60 px-3 py-2.5 text-xs text-muted-foreground leading-relaxed flex items-start justify-between gap-3">
          <span>
            <span class="font-semibold text-foreground">{{ contractTenantLabel }}</span> ·
            上传合同拍照、扫描件或 PDF（图片上传前自动压缩，单个 ≤20MB，每租户最多 20 份），退租后记录保留。
          </span>
          <!-- 合同打印（2026-10-20 粉丝需求）：模板合同就地生成，已上传件按原文件打印 -->
          <button
            type="button"
            class="text-brand-600 dark:text-brand-300 hover:underline shrink-0 whitespace-nowrap"
            @click="openContractPrint"
          >打印合同</button>
        </div>
        <div v-if="ledgerStore.canEdit('tenants')">
          <span class="text-xs font-semibold text-muted-foreground block mb-1.5">上传合同文件</span>
          <FilePick
            accept="image/*,.pdf"
            multiple
            :disabled="contractUploading"
            :label="contractUploading ? '上传中…' : '点击选择合同文件'"
            hint="支持拍照、图片或 PDF，可多选；图片上传前自动压缩，单个 ≤20MB，每租户最多 20 份"
            @change="uploadContractFiles"
          />
        </div>

        <div v-if="contractLoading" class="py-6 text-center text-sm text-muted-foreground">加载中…</div>
        <div v-else-if="contracts.length === 0" class="py-6 text-center text-sm text-muted-foreground">
          还没有上传合同。用手机拍下签好的合同页，或上传扫描件 / PDF。
        </div>
        <ul v-else class="space-y-1.5">
          <li v-for="ct in contracts" :key="ct.id" class="flex items-center gap-2 rounded-lg bg-muted/60 px-2.5 py-2">
            <span
              class="badge shrink-0 !px-1.5 !py-0.5 text-[11px]"
              :class="ct.mime_type === 'application/pdf' ? 'bg-rose-500/10 text-rose-600 dark:text-rose-300' : 'bg-sky-500/10 text-sky-600 dark:text-sky-300'"
            >{{ ct.mime_type === 'application/pdf' ? 'PDF' : '图片' }}</span>
            <div class="min-w-0 flex-1">
              <div class="text-xs font-medium text-foreground truncate" :title="ct.file_name">{{ ct.file_name }}</div>
              <div class="text-[11px] text-muted-foreground tabular-nums">{{ fmtSize(ct.file_size) }} · {{ fmtDate(ct.created_at) }}</div>
            </div>
            <button class="text-brand-600 dark:text-brand-300 text-xs shrink-0" @click="previewContract(ct)">预览</button>
            <button class="text-brand-600 dark:text-brand-300 text-xs shrink-0" @click="download(ct)">下载</button>
            <button v-if="ledgerStore.canFull('tenants')" class="text-destructive text-xs shrink-0" @click="removeContract(ct)">删除</button>
          </li>
        </ul>

        <p v-if="contractError" class="text-sm text-destructive">{{ contractError }}</p>

        <!-- 应用内预览：图片直接渲染，PDF 内嵌 -->
        <div v-if="previewing && previewUrl" class="space-y-2">
          <div class="flex items-center justify-between">
            <span class="text-xs font-semibold text-foreground truncate">预览：{{ previewing.file_name }}</span>
            <button class="text-muted-foreground hover:text-foreground text-xs" @click="closePreview">收起预览</button>
          </div>
          <iframe
            v-if="previewing.mime_type === 'application/pdf'"
            :src="previewUrl"
            class="w-full h-[420px] rounded-xl border border-border bg-white"
            title="合同预览"
          ></iframe>
          <img v-else :src="previewUrl" class="w-full max-h-[420px] object-contain rounded-xl border border-border bg-muted/40" alt="合同预览" />
        </div>

        <div class="flex gap-3 pt-1">
          <button class="btn-ghost flex-1" @click="closeContracts">关闭</button>
        </div>
      </div>
    </Modal>

    <!-- 批量导入弹窗 -->
    <!-- 批量导入：上传 → 预览核对（可直接改数据、逐行选新增/更新）→ 确定后逐条导入，弹窗不关 -->
    <!-- 租户资料粘贴识别：租客微信发资料 → 粘贴解析成草稿 → 核对后批量入库 -->
    <TenantPasteModal v-model="showPaste" :communities="communityOptions" @imported="load(1)" />

    <!-- 关联登录账号：租客自己注册后，房东在这里把它绑到该租户档案上 -->
    <TenantAccountModal
      ref="accountModalRef"
      v-model="showAccount"
      :tenant="accountTenant"
      @changed="onAccountChanged"
      @request-unbind="askAccountUnbind"
    />

    <!-- 租户提交的资料变更申请：逐项对照后通过（覆盖正式资料）或驳回 -->
    <TenantChangeReviewModal v-model="showChangeReview" @changed="onChangeReviewed" />

    <!-- 住户成员：挂在租户名下的同住人，只登记身份、不参与计费（docs/08） -->
    <TenantMembersModal v-model="showMembers" :tenant="membersTenant" @changed="load(page)" />

    <!-- 续租：带历史留痕（续了几次/每次多长/租金怎么变），不走编辑表单覆盖日期 -->
    <RenewModal
      v-model="showRenew"
      :tenant="renewTenantRow"
      :room-label="renewTenantRow?.room_label || renewTenantRow?.room_no || ''"
      :current-rent="renewRoomRent"
      @renewed="onRenewed"
    />

    <!-- 自定义订单：复制多张历史未结单生成一张合并欠账订单 -->
    <CustomOrderModal v-model="showCustomOrder" :rooms="allRooms" @created="onCustomOrderCreated" />

    <!-- 退租结算：预览末表/未结账单/押金线索，确认后一次办理退租 -->
    <CheckoutSettlementModal
      v-model="showCheckoutSettlement"
      :tenant="checkoutSettlementTenant"
      @confirmed="onCheckoutSettlementConfirmed"
    />

    <!-- 换房（转房）：旧房按天结算 + 资料迁移到新房 + 新房首期按天账单 -->
    <TenantTransferModal
      v-model="showTransfer"
      :tenant="transferTenant"
      @confirmed="onTransferConfirmed"
    />

    <!-- 入住押金单 / 入住收据：保存租户后自动打开，也可从列表补打 -->
    <CheckinReceiptsModal
      v-model="showCheckinReceipts"
      :tenant="checkinReceiptTenant"
    />

    <!-- 首期账单：已存在可查看；缺失/冲突可按周期或自定义时间段补生成 -->
    <FirstBillGenerateModal
      v-model="showFirstBillGenerate"
      :tenant="firstBillTenant"
      :can-generate="ledgerStore.canEdit('bills')"
      @generated="onFirstBillGenerated"
    />

    <!-- 合同打印：模板合同（租赁合同/续租协议）+ 已上传件按原文件打印 -->
    <ContractPrintModal
      v-model="showContractPrint"
      :tenant="contractPrintTenant"
      :room="contractPrintRoom"
    />

    <ConfirmDialog
      v-model="confirmState.show"
      :title="confirmState.title"
      :message="confirmState.message"
      confirm-type="danger"
      @confirm="onConfirm"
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
import { formatDate, formatDateTime } from '../utils/datetime'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useLedgerStore } from '../stores/ledger'
import { ID_CARD_PATTERN, deriveFromIdCard, genderLabel, idCardHint } from '../utils/id-card'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import BatchResultModal from '../components/BatchResultModal.vue'
import DateField from '../components/DateField.vue'
import FilePick from '../components/FilePick.vue'
import FilterPanel from '../components/FilterPanel.vue'
import Modal from '../components/Modal.vue'
import PageHeader from '../components/PageHeader.vue'
import ListActionBar from '../components/ListActionBar.vue'
import SelectionCheckbox from '../components/SelectionCheckbox.vue'
import TableActionColumn from '../components/TableActionColumn.vue'
import RowActionMenu from '../components/RowActionMenu.vue'
import { useTableSelection } from '../composables/useTableSelection'
import { batchResultOf, useBatchAction } from '../composables/useBatchAction'
import Pagination from '../components/Pagination.vue'
import RoomCascadeFilters from '../components/RoomCascadeFilters.vue'
import RoomSelect from '../components/RoomSelect.vue'
import { emptyRoomCascade, roomCascadeFilterCount, roomCascadeParams, type RoomCascadeValue } from '../utils/roomCascade'
import { amountInputStep, formatMoney, meterInputStep } from '../utils/meterDisplay'
import TableScroll from '../components/TableScroll.vue'
import TableColumnSettings from '../components/TableColumnSettings.vue'
import TagInput from '../components/TagInput.vue'
import CustomOrderModal from '../components/CustomOrderModal.vue'
import TenantAccountModal from '../components/TenantAccountModal.vue'
import TenantBillingOverridesCard from '../components/TenantBillingOverridesCard.vue'
import TenantFeeItemsEditor from '../components/TenantFeeItemsEditor.vue'
import TenantReceiptSettingsCard from '../components/TenantReceiptSettingsCard.vue'
import TenantChangeReviewModal from '../components/TenantChangeReviewModal.vue'
import TenantDepositPhotos from '../components/TenantDepositPhotos.vue'
import TenantMembersModal from '../components/TenantMembersModal.vue'
import TenantPasteModal from '../components/TenantPasteModal.vue'
import LeaseTermChips from '../components/LeaseTermChips.vue'
import ExportFieldsButton from '../components/ExportFieldsButton.vue'
import ContractPrintModal from '../components/ContractPrintModal.vue'
import RenewModal from '../components/RenewModal.vue'
import CheckoutSettlementModal from '../components/CheckoutSettlementModal.vue'
import TenantTransferModal from '../components/TenantTransferModal.vue'
import CheckinReceiptsModal from '../components/CheckinReceiptsModal.vue'
import FirstBillGenerateModal from '../components/FirstBillGenerateModal.vue'
import { getChangeRequestPendingCount } from '../api/tenant'
import { toast } from '../utils/toast'
import { useResizableColumns } from '../composables/useResizableColumns'
import {
  batchDeleteTenants, createTenant, deleteAttachment, deleteContract, deleteTenant, downloadAttachment,
  downloadContract, exportTenants, fetchAttachmentBlob, fetchContractBlob, getAttachments,
  getContracts, getFeeItems, getAllRooms, getAllTenants, getTenants, getTenantApplications, getTenantMembers, fetchApplicationPhoto,
  getFirstBillStatus,
  rejectTenantApplication, updateTenant, uploadAttachments, uploadContracts,
  type Contract, type FeeItem, type RoomView, type Tenant, type TenantApplication,
  type TenantAttachment, type TenantMember, type TenantMemberPayload, type SortOrder,
  type FirstBillStatus,
} from '../api/rental'
import {
  defaultBilling, fetchBillingDefaults, globalBillingText, payDayText, resolveTenantBilling,
  tenantBillingSummary, waterModeLabel, type BillingDefaults, type WaterMode,
} from '../utils/billing'
import { billingIntervalText, cycleLabel, cycleMonths, normalizeCycle, payCycleOptions, type PayCycle } from '../utils/cycle'
import { leaseEndDateStr } from '../utils/lease'

const route = useRoute()
const router = useRouter()
const ledgerStore = useLedgerStore()
function formatAuditTime(s?: string): string {
  return s ? formatDateTime(s, '—') : '—'
}

type TenantRow = Tenant & { checkout_settlement_id?: number }
const tenants = ref<TenantRow[]>([])
// 列表行勾选（跨页保留）：勾选后导出只导勾选的租户。统一走 useTableSelection（2026-12-10）。
const { selectedIds, selectedCount, allPageSelected, somePageSelected, isSelected, toggle: toggleSelected, toggleAllPage, clear: clearSelection } = useTableSelection(tenants)
const allRooms = ref<RoomView[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 20
const loading = ref(false)
const sortKey = ref('')
const sortOrder = ref<SortOrder>('asc')
const tenantColumns = [
  { key: 'name', label: '姓名', defaultWidth: 110, minWidth: 90 },
  { key: 'active', label: '在租状态', defaultWidth: 90, minWidth: 70 },
  { key: 'phone', label: '电话', defaultWidth: 125, minWidth: 100 },
  { key: 'id_card', label: '身份证号', defaultWidth: 180, minWidth: 150 },
  { key: 'address', label: '身份证住址', defaultWidth: 200, minWidth: 140 },
  { key: 'emergency_contact', label: '紧急联系人', defaultWidth: 100, minWidth: 80 },
  { key: 'emergency_phone', label: '紧急联系电话', defaultWidth: 120, minWidth: 100 },
  { key: 'birthday', label: '出生日期', defaultWidth: 110, minWidth: 95 },
  { key: 'gender', label: '性别', defaultWidth: 70, minWidth: 56 },
  { key: 'age', label: '年龄', defaultWidth: 70, minWidth: 56 },
  { key: 'tags', label: '标签', defaultWidth: 140, minWidth: 90 },
  { key: 'community', label: '小区', defaultWidth: 110, minWidth: 80 },
  { key: 'building', label: '楼栋', defaultWidth: 82, minWidth: 64 },
  { key: 'unit', label: '单元', defaultWidth: 82, minWidth: 64 },
  { key: 'floor', label: '楼层', defaultWidth: 70, minWidth: 60 },
  { key: 'room', label: '房号', defaultWidth: 110, minWidth: 90 },
  { key: 'move_in_date', label: '入住日期', defaultWidth: 110, minWidth: 95 },
  { key: 'lease_end_date', label: '租约到期日', defaultWidth: 120, minWidth: 100 },
  { key: 'move_out_date', label: '退租日期', defaultWidth: 110, minWidth: 95 },
  { key: 'deposit', label: '押金', defaultWidth: 100, minWidth: 80 },
  { key: 'deposit_items', label: '押金明细', defaultWidth: 170, minWidth: 110 },
  { key: 'water_mode', label: '水费模式', defaultWidth: 90, minWidth: 75 },
  { key: 'water_price', label: '水费单价', defaultWidth: 90, minWidth: 75 },
  { key: 'water_monthly_fee', label: '水费包月金额', defaultWidth: 110, minWidth: 85 },
  { key: 'pay_cycle', label: '缴费周期', defaultWidth: 90, minWidth: 75 },
  { key: 'pay_day', label: '缴费日', defaultWidth: 80, minWidth: 65 },
  { key: 'remind_days', label: '提前提醒天数', defaultWidth: 110, minWidth: 90 },
  { key: 'billing_anchor_day', label: '出账日锚点', defaultWidth: 100, minWidth: 85 },
  { key: 'cycle_billing', label: '整单按周期出账', defaultWidth: 115, minWidth: 95 },
  { key: 'excluded_fees', label: '不参与计费项目', defaultWidth: 140, minWidth: 100 },
  { key: 'billing', label: '计费与缴费', defaultWidth: 220, minWidth: 150, defaultVisible: false },
  { key: 'init_water', label: '入住水表', defaultWidth: 90, minWidth: 75 },
  { key: 'init_elec', label: '入住电表', defaultWidth: 90, minWidth: 75 },
  { key: 'init_gas', label: '入住燃气表', defaultWidth: 95, minWidth: 75 },
  { key: 'notes', label: '备注', defaultWidth: 160, minWidth: 110 },
  { key: 'created_at', label: '创建时间', defaultWidth: 170, minWidth: 150, defaultVisible: false },
  { key: 'updated_at', label: '更新时间', defaultWidth: 170, minWidth: 150, defaultVisible: false },
  { key: 'operation', label: '操作', defaultWidth: 260, minWidth: 180, hideable: false },
]
const { widths, startResize, resizeKeydown, resetColumn, resetWidths, tableStyle, isVisible, toggleColumn, resetColumns, stickyAction, toggleStickyAction, tableRef } = useResizableColumns('tenants', tenantColumns, { defaultStickyAction: true, actionColumnKey: 'operation' })
const visibleTenantColumns = computed(() => tenantColumns.filter((column) => isVisible(column.key)))
const visibleTenantColumnKeys = computed(() => visibleTenantColumns.value.map((column) => column.key))
const keyword = ref('')
const active = ref('')
const cascade = ref<RoomCascadeValue>(emptyRoomCascade())
const roomId = computed(() => cascade.value.roomId)
const community = computed(() => cascade.value.community)
const filterTag = ref('')
watch(cascade, () => load(1), { deep: true })

// 手机端筛选摘要行与非默认条件数（徽标）
const tenantsFilterSummary = computed(() =>
  [
    keyword.value ? `“${keyword.value}”` : '未搜索',
    active.value === '1' ? '在租' : active.value === '0' ? '已退租' : '全部状态',
    community.value || '全部区域',
    cascade.value.building || '全部楼栋',
    cascade.value.unit || '全部单元',
    cascade.value.floor || '全部楼层',
    roomId.value ? (allRooms.value.find((r) => r.id === roomId.value)?.room_no || '指定房源') : '全部房源',
    filterTag.value ? `#${filterTag.value}` : '全部标签',
  ].join(' · '),
)
const tenantsFilterCount = computed(() => (keyword.value ? 1 : 0) + (active.value ? 1 : 0) + roomCascadeFilterCount(cascade.value) + (filterTag.value ? 1 : 0))

const filterRef = ref<InstanceType<typeof FilterPanel> | null>(null)

function applyFilters() {
  selectedIds.value = []
  load(1)
  filterRef.value?.collapse()
}

function resetFilters() {
  selectedIds.value = []
  const cascadeChanged = roomCascadeFilterCount(cascade.value) > 0
  keyword.value = ''
  active.value = ''
  filterTag.value = ''
  cascade.value = emptyRoomCascade()
  if (Object.keys(route.query).length > 0) {
    void router.replace({ query: {} })
  } else if (!cascadeChanged) {
    load(1)
  }
  filterRef.value?.collapse()
}

// 支持从首页总览带筛选进入（如「在租租户 / 住户成员 / 在住人数」→ 在租；到期提醒行 → 姓名搜索）
function applyRouteQuery() {
  const q = route.query
  const a = typeof q.active === 'string' ? q.active : ''
  active.value = a === '1' || a === '0' ? a : ''
  keyword.value = typeof q.keyword === 'string' ? q.keyword : ''
}

watch(() => route.query, () => {
  applyRouteQuery()
  selectedIds.value = []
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

// 导出租户（派出所场景）：筛选参数与 load() 用的**逐个相同**，做到
// 「列表看到什么，导出就是什么」；导出的是全部匹配行（不受分页限制）。
// 2026-12-10 用户要求：导出列跟随列表勾选的显示列（含楼栋/单元/楼层），
// 输出 xlsx 便于打印归档；操作列不导出。
function exportList(fields?: string[]) {
  // 导出走「全量租住信息」：表头与导入模板逐字一致，导出的文件可直接修改再导回。
  // 不再只导列表当前勾选的列（那样会丢掉身份证号、紧急联系人等字段）。
  exportTenants({
    keyword: keyword.value,
    active: active.value,
    ...roomCascadeParams(cascade.value),
    tag: filterTag.value || undefined,
    ids: selectedIds.value.length ? selectedIds.value.join(',') : undefined,
    fields: fields?.length ? fields : undefined,
    format: 'xlsx',
  })
}

// 全局计费与缴费默认（偏好设置 → 租房设置）：租户表单的预填值与"跟随全局"提示
const billingDefaults = ref<BillingDefaults>({ ...defaultBilling })

const showModal = ref(false)
const editing = ref<Tenant | null>(null)
const saving = ref(false)
const showOccupiedRooms = ref(false)
// 首期账单勾选（2026-11-18 粉丝需求「登记入住之后没有生成待缴费订单」）：
// 只在新登记时出现；勾上后服务端把「租户 + 首期账单」放进同一事务，
// 押金沿用该房首张账单口径。每次开弹窗都回落到默认勾上（房东的主诉求就是别漏单）。
const createFirstBill = ref(true)
const formError = ref('')
const form = ref<Partial<Tenant>>({})
const formRoom = computed(() => allRooms.value.find((room) => room.id === form.value.room_id) ?? null)
// 新租户表单里暂存的押金单照片：保存成功拿到租户 ID 后再上传（编辑态组件自己即时上传）
const depositFiles = ref<File[]>([])

// 租期快捷 chip 的选中态：0 = 手填到期日（不选中任何时长）。打开表单或手改日期时
// 都按「入住日期 + 到期日」反推一次，保证 chip 高亮与真实日期一致，不会出现
// 「看起来选了半年、日期却是手填的三个月」这种自相矛盾。
const formLeaseTerm = ref(0)

/** 由入住日期与到期日反推最接近的整月租期；对不上任何一个预置项就返回 0。 */
function inferLeaseTerm(moveIn?: string, leaseEnd?: string): number {
  if (!moveIn || !leaseEnd) return 0
  for (const opt of [1, 3, 6, 12]) {
    if (leaseEndDateStr(moveIn, opt) === leaseEnd) return opt
  }
  // 12 个月以上的整数年也认（两年涨租合同）。
  for (let y = 2; y <= 5; y++) {
    if (leaseEndDateStr(moveIn, y * 12) === leaseEnd) return y * 12
  }
  return 0
}

/** chip 被点击：0 表示清除（恢复手填），否则把算好的到期日写进表单。 */
function onTenantFormTerm(months: number) {
  formLeaseTerm.value = months
  if (months > 0) form.value.lease_end_date = leaseEndDateStr(form.value.move_in_date || '', months)
}

// 入住日期或到期日一变（含用户点日历手改），重新反推 chip 高亮。
watch(
  () => [form.value.move_in_date, form.value.lease_end_date],
  ([mi, le]) => { formLeaseTerm.value = inferLeaseTerm(mi as string, le as string) },
)

// ---------- 批量导入 ----------

// 批量导入改由 /admin/import/* 独立页面承载（2026-12-14 用户反馈弹窗显示不全），
// 返回列表时页面重挂载、自动刷新。
// ---------- 粘贴识别（租客微信发资料 → 解析草稿 → 核对后入库） ----------

const showPaste = ref(false)



// ---------- 收费项目勾选 ----------

// 收费项目定义（内置六项 + 用户自定义），表单勾选与"不含 X"摘要共用
const feeItems = ref<FeeItem[]>([])
// 表单里未勾选（不参与计费）的项目 key，与接口的 excluded_fees 同口径
const excludedInput = ref<string[]>([])

// 参与勾选的项目：启用的内置 + 自定义（停用项目本就不出账，不展示）
const billableFeeItems = computed(() => feeItems.value.filter((f) => f.enabled))

function feeChecked(key: string): boolean {
  return !excludedInput.value.includes(key)
}

function toggleFee(key: string) {
  const set = new Set(excludedInput.value)
  if (set.has(key)) set.delete(key)
  else set.add(key)
  excludedInput.value = [...set]
}

function feeName(key: string): string {
  return feeItems.value.find((f) => f.key === key)?.name ?? key
}

// "不参与：X、Y"摘要文案（只列当前可勾选的项目，停用/已删项目不出账无需提示）
const excludedFeeNames = computed(() =>
  excludedInput.value.filter((k) => billableFeeItems.value.some((f) => f.key === k)).map(feeName).join('、'),
)

// 租户列表摘要后缀：不参与计费的项目名（空=全项参与不打标）

function tenantExcludedText(t: Tenant): string {
  const names = (t.excluded_fees || [])
    .filter((k) => billableFeeItems.value.some((f) => f.key === k))
    .map(feeName)
    .join('、')
  return names ? `（不含${names}）` : ''
}


// —— 租户列表「全部租住信息」列用的小工具：与服务端导出同一口径 ——
function tenantBirthday(t: Tenant): string {
  if (t.birthday) return t.birthday
  return deriveFromIdCard(t.id_card || '')?.birthday || ''
}
function tenantGender(t: Tenant): string {
  if (t.gender === 'male' || t.gender === 'female') return t.gender
  return deriveFromIdCard(t.id_card || '')?.gender || ''
}
function tenantAge(t: Tenant): string {
  const b = tenantBirthday(t)
  if (!b) return ''
  const d = new Date(`${b}T00:00:00`)
  if (Number.isNaN(d.getTime())) return ''
  const now = new Date()
  let age = now.getFullYear() - d.getFullYear()
  const m = now.getMonth() - d.getMonth()
  if (m < 0 || (m === 0 && now.getDate() < d.getDate())) age--
  return age < 0 || age > 150 ? '' : String(age)
}
function tenantDepositItemsText(t: Tenant): string {
  return (t.deposit_items || []).map((it) => `${it.name} ${formatMoney(it.amount)}`).join('；')
}
function tenantResolvedBilling(t: Tenant) {
  return resolveTenantBilling(t, billingDefaults.value)
}
function tenantWaterPriceText(t: Tenant): string {
  const r = tenantResolvedBilling(t)
  return r.waterMode === 'monthly' ? '' : formatMoney(r.waterAmount)
}
function tenantWaterMonthlyText(t: Tenant): string {
  const r = tenantResolvedBilling(t)
  return r.waterMode === 'monthly' ? formatMoney(r.waterAmount) : ''
}
function tenantPayDayText(t: Tenant): string {
  const r = tenantResolvedBilling(t)
  return r.payDay > 0 ? String(r.payDay) : ''
}
function tenantExcludedNamesText(t: Tenant): string {
  return (t.excluded_fees || [])
    .filter((k) => billableFeeItems.value.some((f) => f.key === k))
    .map(feeName)
    .join('、')
}

// 表单当前生效的水费计费方式：租户显式选择则用它，'' 表示跟随全局默认
const formWaterMode = computed<WaterMode>(() => {
  const m = form.value.water_mode
  if (m === 'monthly' || m === 'meter') return m
  return billingDefaults.value.waterMode
})

// 是否跟随全局默认：未显式选择计费方式（金额输入框只读展示全局值）
const formWaterFollows = computed(() => {
  const m = form.value.water_mode
  return m !== 'monthly' && m !== 'meter'
})

// 跟随全局时展示的全局金额（按当前生效计费方式）
const formWaterGlobalAmount = computed(() => formWaterMode.value === 'monthly'
  ? billingDefaults.value.waterMonthlyFee
  : billingDefaults.value.waterMeterPrice)

// 表单当前生效的缴费周期：租户显式选择则用它，'' 表示跟随全局默认。
// 「整单按缴费周期出账」只在多月周期（两月付/季付/半年付/年付）下有意义——月付时
// 它与「每月一张账单」完全等价，所以开关按这个生效值禁用/启用。
const formCycleResolved = computed<PayCycle>(() =>
  form.value.pay_cycle ? normalizeCycle(form.value.pay_cycle) : normalizeCycle(billingDefaults.value.payCycle))

const cycleBillingApplicable = computed(() => cycleMonths(formCycleResolved.value) > 1)

// 缴费日 / 提前提醒天数：-1 表示跟随全局默认，输入框留空展示
const payDayInput = computed<string | number>({
  get: () => {
    const v = Number(form.value.pay_day)
    return Number.isFinite(v) && v >= 0 ? v : ''
  },
  set: (v) => { form.value.pay_day = v === '' || v === null || v === undefined ? -1 : Number(v) },
})

const remindDaysInput = computed<string | number>({
  get: () => {
    const v = Number(form.value.remind_days)
    return Number.isFinite(v) && v >= 0 ? v : ''
  },
  set: (v) => { form.value.remind_days = v === '' || v === null || v === undefined ? -1 : Number(v) },
})

// 切到显式计费方式时，金额留空则按全局默认预填（用户可改，改回 0 仍跟随全局）
function onWaterModeChange() {
  const m = form.value.water_mode
  if (m === 'monthly' && !(Number(form.value.water_monthly_fee) > 0)) {
    form.value.water_monthly_fee = billingDefaults.value.waterMonthlyFee
  }
  if (m === 'meter' && !(Number(form.value.water_price) > 0)) {
    form.value.water_price = billingDefaults.value.waterMeterPrice
  }
}

function openCreate() {
  editing.value = null
  convertingId.value = 0
  depositFiles.value = []
  createFirstBill.value = true
  showOccupiedRooms.value = false
  form.value = {
    name: '', phone: '', id_card: '', room_id: allRooms.value.find((room) => !isRoomOccupied(room))?.id,
    address: '', emergency_contact: '', emergency_phone: '',
    move_in_date: '', lease_end_date: '', deposit: 0,
    // 押金明细（issue #9）：填了就按明细合计，deposit 由 computed 同步
    deposit_items: [] as Array<{ name: string; amount: number }>,
    // 入住表底数（Gitee issue IKW41H 需求 7）：0 = 没填，首期账单回落到房间底数/上期读数
    init_water: 0, init_elec: 0, init_gas: 0,
    // 空串/-1 = 跟随全局默认；金额按全局默认预填，切到显式方式时直接可用
    water_mode: '', water_price: billingDefaults.value.waterMeterPrice,
    water_monthly_fee: billingDefaults.value.waterMonthlyFee,
    pay_cycle: '', cycle_billing: false, pay_day: -1, remind_days: -1, billing_anchor_day: undefined,
    rent_override: null, sanitation_fee_override: null, management_fee_override: null,
    elec_price_override: null, gas_price_override: null, elec_peak_price_override: null, elec_valley_price_override: null,
    receipt_settings: null,
    tags: [],
    notes: '',
  }
  formLeaseTerm.value = 0
  // 新租户默认全部收费项目参与
  excludedInput.value = []
  formMembers.value = []
  formError.value = ''
  showModal.value = true
}

// ---------- 表单里的「入住成员」 ----------
// 与租户一起保存：带 id 的改、不带 id 的新增、删掉的行保存后即移除。
// uid 只用于 v-for 的 key（新行还没有 id），提交前会剥掉。
type MemberRow = TenantMemberPayload & { uid: number }
const MEMBER_RELATIONS = ['配偶', '子女', '父母', '兄弟姐妹', '亲属', '同事', '朋友', '其他']
const formMembers = ref<MemberRow[]>([])
let memberUID = 0

function addMemberRow() {
  formMembers.value.push({
    uid: ++memberUID,
    name: '', relation: '', phone: '', id_card: '',
    move_in_date: '', move_out_date: '', active: true, notes: '',
  })
}

function removeMemberRow(index: number) {
  formMembers.value.splice(index, 1)
}

// 加载已有成员（编辑态）：把库里的行映射成表单行，保留 id 以便原地更新
async function loadFormMembers(tenantId: number) {
  formMembers.value = []
  try {
    const res = await getTenantMembers({ tenant_id: tenantId })
    if (res.data?.code !== 0) return
    formMembers.value = (res.data.data ?? []).map((m: TenantMember) => ({
      uid: ++memberUID,
      id: m.id,
      name: m.name, relation: m.relation, phone: m.phone, id_card: m.id_card,
      move_in_date: m.move_in_date, move_out_date: m.move_out_date,
      active: m.active, notes: m.notes,
    }))
  } catch {
    // 拉不到就按「本次不动成员」处理（保存时 members 字段仍会带上空数组，
    // 但下面 save 会带上已加载的部分；失败时提示用户重开弹窗）
    formError.value = '入住成员加载失败，请关闭弹窗重试'
  }
}

// 表单标签的 v-model 桥：form.tags 在 Partial<Tenant> 里可缺省，TagInput 需要确定的数组
const formTags = computed<string[]>({
  get: () => form.value.tags ?? [],
  set: (v) => { form.value.tags = v },
})

// 房源完整位置：小区 楼栋 单元 N层 房号
function roomLabelOf(r: RoomView): string {
  const parts = [r.community, r.building, r.unit, r.floor ? r.floor + '层' : '', r.room_no]
  return parts.filter(Boolean).join(' ')
}

function isRoomOccupied(room: RoomView): boolean {
  return (room.current_tenants?.length ?? 0) > 0
}

function roomOptionLabel(room: RoomView): string {
  return `${roomLabelOf(room)}${isRoomOccupied(room) ? '（已租）' : ''}`
}

// 登记租户默认只看空闲房源；编辑/转入登记时保留当前已选房源，避免下拉空白。
const tenantRoomOptions = computed(() => {
  const rooms = showOccupiedRooms.value ? allRooms.value : allRooms.value.filter((room) => !isRoomOccupied(room))
  const selectedId = Number(form.value.room_id || 0)
  if (selectedId && !rooms.some((room) => room.id === selectedId)) {
    const selected = allRooms.value.find((room) => room.id === selectedId)
    if (selected) return [selected, ...rooms]
  }
  return rooms
})

// ------- 入住申请审核（租客自助登记） -------

const showApplications = ref(false)
const applications = ref<TenantApplication[]>([])
const applicationsLoading = ref(false)
const photoUrls = ref<Record<number, string>>({})
// 待审核申请数：既要支撑弹窗里的徽标，也要在**页面加载时**就显示红点。
// 此前只由 applications 派生，而 applications 只在点开弹窗时才拉，页面首屏
// 永远没有角标（2026-10-11 审计）。这里改成独立计数：挂载时轻量拉一次
// （status=pending），打开弹窗/处理完申请后再刷新。
const pendingCount = ref(0)
async function loadPendingCount() {
  try {
    const res = await getTenantApplications('pending')
    const rows = res.data?.data?.items || res.data?.data || []
    pendingCount.value = Array.isArray(rows) ? rows.length : 0
  } catch {
    /* 角标失败不影响页面 */
  }
}

// ---------- 租户登录账号关联（v0.6.10） ----------

const showAccount = ref(false)
const accountTenant = ref<Tenant | null>(null)
const accountModalRef = ref<InstanceType<typeof TenantAccountModal> | null>(null)

function openAccount(t: Tenant) {
  accountTenant.value = t
  showAccount.value = true
}

function onAccountChanged() {
  // 关联状态会显示在租户列表的「账号✓」上，刷新列表即可。
  void load(page.value)
}

// 解绑确认交给页面的 ConfirmDialog（子组件不内嵌确认，避免叠两层弹窗）。
function askAccountUnbind() {
  const t = accountTenant.value
  if (!t) return
  showAccount.value = false
  askConfirm(
    '解除账号关联',
    `确定解除「${t.name}」的登录账号关联？该账号会回到「等待房东关联」状态（账号不删除），可再关联到别的租户。`,
    async () => {
      await accountModalRef.value?.doUnbind()
      showAccount.value = true
    },
  )
}

// ---------- 资料变更申请（v0.6.10） ----------

const showChangeReview = ref(false)
const changePendingCount = ref(0)

async function loadChangePendingCount() {
  try {
    const res = await getChangeRequestPendingCount()
    if (res.data?.code === 0) {
      changePendingCount.value = Number(res.data.data?.count || 0)
    }
  } catch {
    /* 角标失败不影响页面 */
  }
}

function onChangeReviewed() {
  void loadChangePendingCount()
}
// 正在转入登记的申请 id：保存租户时带给服务端（标记已入库 + 照片转附件）
const convertingId = ref(0)

function openApplications() {
  showApplications.value = true
  loadApplications()
}

async function loadApplications() {
  applicationsLoading.value = true
  try {
    const res = await getTenantApplications()
    if (res.data?.code === 0) {
      applications.value = res.data.data ?? []
      pendingCount.value = applications.value.filter((a) => a.status === 'pending').length
      // 已不在列表里的照片 objectURL 顺手释放
      for (const id of Object.keys(photoUrls.value)) {
        if (!applications.value.some((a) => a.id === Number(id))) {
          URL.revokeObjectURL(photoUrls.value[Number(id)])
          delete photoUrls.value[Number(id)]
        }
      }
    }
  } finally {
    applicationsLoading.value = false
  }
}

async function loadApplicationPhoto(a: TenantApplication) {
  try {
    photoUrls.value[a.id] = await fetchApplicationPhoto(a.id)
  } catch {
    toast('照片加载失败', 'error')
  }
}

function fmtAppTime(s: string): string {
  return formatDateTime(s, '')
}

// 转入登记：带出申请资料，预选房源，走现有登记租户弹窗（计费设置照常配置）
function convertToTenant(a: TenantApplication) {
  showApplications.value = false
  editing.value = null
  convertingId.value = a.id
  form.value = {
    name: a.name, phone: a.phone, id_card: a.id_card,
    // 身份证住址原先只存在申请里、转入登记后就丢了（v0.6.10 补上正式档案字段）。
    address: a.address || '', emergency_contact: '', emergency_phone: '',
    room_id: a.room_id || allRooms.value.find((room) => !isRoomOccupied(room))?.id,
    move_in_date: '', lease_end_date: '', deposit: 0,
    deposit_items: [] as Array<{ name: string; amount: number }>,
    water_mode: '', water_price: billingDefaults.value.waterMeterPrice,
    water_monthly_fee: billingDefaults.value.waterMonthlyFee,
    pay_cycle: '', cycle_billing: false, pay_day: -1, remind_days: -1, billing_anchor_day: undefined,
    rent_override: null, sanitation_fee_override: null, management_fee_override: null,
    elec_price_override: null, gas_price_override: null, elec_peak_price_override: null, elec_valley_price_override: null,
    receipt_settings: null,
    tags: [], notes: '',
  }
  formLeaseTerm.value = 0
  excludedInput.value = []
  formError.value = ''
  showModal.value = true
}

function rejectApplication(a: TenantApplication) {
  askConfirm('拒绝申请', `拒绝 ${a.name}（${a.phone}）的入住申请？其身份证照片会一并删除。`, async () => {
    const res = await rejectTenantApplication(a.id, '')
    if (res.data?.code === 0) {
      toast('已拒绝')
      await loadApplications()
    } else {
      toast(res.data?.message || '操作失败', 'error')
    }
  })
}

// 押金明细（issue #9）：逐笔登记，合计自动同步到 deposit（后端也按明细合计兜底）。
const depositItemsList = computed(() => form.value.deposit_items || [])
const depositItemsSum = computed(() =>
  (form.value.deposit_items || []).reduce((s, it) => s + (Number(it.amount) || 0), 0),
)
function addDepositItem() {
  if (!form.value.deposit_items) form.value.deposit_items = []
  form.value.deposit_items.push({ name: '', amount: 0 })
}
function removeDepositItem(i: number) {
  form.value.deposit_items?.splice(i, 1)
  syncDepositTotal()
}
// 明细变动后同步合计：有明细时 deposit = 明细之和，清空明细后恢复可手填。
watch(depositItemsSum, (v) => {
  if ((form.value.deposit_items || []).length > 0) form.value.deposit = Math.round(v * 100) / 100
})
function syncDepositTotal() {
  if ((form.value.deposit_items || []).length === 0) return
  form.value.deposit = Math.round(depositItemsSum.value * 100) / 100
}

// 租约到期状态：已过期红 / 30 天内到期橙；未约定或非在租不提示
function leaseStatus(t: Tenant): { text: string; cls: string } | null {
  if (!t.active || !t.lease_end_date) return null
  const days = Math.ceil((new Date(t.lease_end_date + 'T00:00:00').getTime() - Date.now()) / 86400000)
  if (days < 0) return { text: `已过期 ${-days} 天`, cls: 'text-rose-500' }
  if (days <= 30) return { text: `${days} 天后到期`, cls: 'text-amber-500' }
  return null
}

function openEdit(t: Tenant) {
  editing.value = t
  depositFiles.value = []
  form.value = { ...t }
  formLeaseTerm.value = inferLeaseTerm(t.move_in_date, t.lease_end_date)
  excludedInput.value = [...(t.excluded_fees || [])]
  formMembers.value = []
  formError.value = ''
  showModal.value = true
  void loadFormMembers(t.id)
}

async function loadRooms() {
  // 跨页拉全（服务端 pageSize 上限 100，写死会让多房源的小区从下拉里消失）。
  allRooms.value = await getAllRooms()
}

// 小区/村组下拉候选（租户粘贴导入也复用）。
const communityOptions = computed(() => [...new Set(allRooms.value.map((r) => r.community).filter(Boolean))])

// 标签筛选候选 + 表单打标建议：跨页拉全所有租户的已用标签（此前只取前 100 个，
// 租户多了以后新标签在筛选下拉里看不到）。
const tagOptions = ref<string[]>([])
async function loadTagOptions() {
  const rows = await getAllTenants()
  tagOptions.value = [...new Set<string>(rows.flatMap((t: Tenant) => t.tags ?? []))].sort()
}

async function load(p = page.value) {
  loading.value = true
  try {
    const res = await getTenants({
      page: p, pageSize, keyword: keyword.value,
      active: active.value,
      ...roomCascadeParams(cascade.value),
      tag: filterTag.value || undefined,
      sort: sortKey.value || undefined,
      order: sortKey.value ? sortOrder.value : undefined,
    })
    if (res.data?.code === 0) {
      tenants.value = res.data.data.items || []
      total.value = res.data.data.total || 0
      page.value = p
    }
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!form.value.name?.trim() || !form.value.room_id) {
    formError.value = '请填写姓名并选择房源'
    return
  }
  // 入住成员的行内校验：逐行报第几位，避免只丢一句「参数错误」
  for (let i = 0; i < formMembers.value.length; i++) {
    const m = formMembers.value[i]
    if (!m.name?.trim()) {
      formError.value = `入住成员第 ${i + 1} 位还没填姓名`
      return
    }
    const idCard = (m.id_card || '').trim().toUpperCase()
    if (idCard && !ID_CARD_PATTERN.test(idCard)) {
      formError.value = `入住成员第 ${i + 1} 位的身份证号应为 18 位（末位可为 X）或 15 位`
      return
    }
  }
  saving.value = true
  formError.value = ''
  try {
    // 只有与所选计费方式匹配的金额才落库；跟随全局默认（方式为空）时两个金额都存 0，
    // 这样以后改偏好设置里的全局默认，租户会跟着变。
    const mode = form.value.water_mode
    // 未勾选的收费项目（排除项）落库；存量排除里已停用/已删除的项目一并清掉。
    const excluded = billableFeeItems.value.filter((f) => !feeChecked(f.key)).map((f) => f.key)
    const payload: Partial<Tenant> & { application_id?: number; members?: TenantMemberPayload[]; create_first_bill?: boolean } = {
      ...form.value,
      water_price: mode === 'meter' ? Number(form.value.water_price) || 0 : 0,
      water_monthly_fee: mode === 'monthly' ? Number(form.value.water_monthly_fee) || 0 : 0,
      pay_day: Number(form.value.pay_day ?? -1),
      billing_anchor_day: Number(form.value.billing_anchor_day ?? 0) || 0,
      remind_days: Number(form.value.remind_days ?? -1),
      // 整单按缴费周期出账：月付时与「每月一张」等价，一律按不勾存，
      // 免得库里留下一个「开了但毫无效果」的开关让人误会。
      cycle_billing: cycleBillingApplicable.value && !!form.value.cycle_billing,
      excluded_fees: excluded,
      // 租客自助登记转入：带上申请 id，服务端标记已入库并把身份证照片转进附件
      application_id: editing.value ? undefined : convertingId.value || undefined,
      // 首期账单：仅新建时随勾选传入（编辑态出现该字段服务端也忽略）
      create_first_bill: !editing.value && createFirstBill.value,
      // 入住成员与租户一起保存：uid 只是界面 key，提交给服务端前剥掉；
      // 各行的搬离日期填了就按已搬离存，免得出现「已搬离却还在住」的矛盾记录。
      members: formMembers.value.map(({ uid: _uid, ...row }) => ({
        ...row,
        name: (row.name || '').trim(),
        relation: (row.relation || '').trim(),
        phone: (row.phone || '').trim(),
        id_card: (row.id_card || '').trim().toUpperCase(),
        active: row.move_out_date ? false : row.active !== false,
      })),
    }
    const res = editing.value
      ? await updateTenant(editing.value.id, payload)
      : await createTenant(payload)
    if (res.data?.code === 0) {
      // 新租户表单里暂存的押金单照片：拿到新建租户 ID 后补传（编辑态组件已即时上传）。
      const createdId = Number((res.data as { data?: { id?: number } })?.data?.id || 0)
      const pendingDeposit = depositFiles.value
      depositFiles.value = []
      showModal.value = false
      await load(1)
      // 登记/换房会立即改变房间占用状态，刷新候选避免连续登记时选到刚占用的房。
      await loadRooms()
      // 标签候选取自租户列表，打完新标签要重取，筛选下拉才能立刻选到
      loadTagOptions()
      if (!editing.value && createdId > 0 && pendingDeposit.length > 0) {
        try {
          const up = await uploadAttachments(createdId, pendingDeposit, '押金单')
          if (up.data?.code === 0) {
            toast(`已上传 ${pendingDeposit.length} 张押金单照片`)
            await load(1)
          } else {
            toast(up.data?.message || '押金单照片上传失败，可在租户列表点「押金单」补传', 'error')
          }
        } catch {
          toast('租户已登记，但押金单照片上传失败，可在租户列表点「押金单」补传', 'error')
        }
      }
      // 保存成功后先查首期账单：missing/conflict 优先引导补生成，generated 不打扰，
      // 继续保留原来的自动打开入住单据行为。两个弹窗不要同时出现。
      const saved = (res.data as { data?: Partial<Tenant> })?.data
      const savedRoomId = Number(saved?.room_id || form.value.room_id || 0)
      const room = allRooms.value.find((item) => item.id === savedRoomId)
      const savedTenant = saved?.id ? {
        ...(editing.value || form.value),
        ...saved,
        id: saved.id,
        room_id: savedRoomId,
        room_no: saved.room_no || room?.room_no || '',
        room_label: saved.room_label || (room ? roomLabelOf(room) : ''),
      } as Tenant : null
      let firstBillOpened = false
      if (savedTenant && ledgerStore.canView('tenants') && ledgerStore.canView('bills')) {
        try {
          const statusRes = await getFirstBillStatus(savedTenant.id)
          const statusEnvelope = statusRes.data as { code: number; message: string; data?: FirstBillStatus }
          const state = statusEnvelope.data
          if (statusEnvelope.code === 0 && state) {
            if (state.status === 'missing' || state.status === 'conflict') {
              if (state.status === 'missing') {
                toast('租户已保存，但首期账单尚未生成。已打开生成弹窗，请预览后生成。', 'error')
              } else {
                toast(`租户已保存，但首期账单冲突：${state.message || '同房同月已有账单'}。可改账期或自定义区间后重试。`, 'error')
              }
              firstBillTenant.value = savedTenant
              showFirstBillGenerate.value = true
              firstBillOpened = true
            }
          } else {
            toast('租户已保存，但首期账单状态检查失败，可在列表点「首期账单」重试', 'error')
          }
        } catch {
          toast('租户已保存，但首期账单状态检查失败，可在列表点「首期账单」重试', 'error')
        }
      }
      // generated（或状态检查失败）不打开首期账单弹窗；入住单据仍按原行为自动打开。
      if (!firstBillOpened && savedTenant && ledgerStore.canView('tenants') && ledgerStore.canView('bills')) {
        checkinReceiptTenant.value = savedTenant
        showCheckinReceipts.value = true
      }
      // 转入登记完成：刷新申请队列（徽标数同步减少）
      if (convertingId.value) {
        convertingId.value = 0
        loadApplications()
      }
    } else {
      formError.value = res.data?.message || '保存失败'
    }
  } catch {
    formError.value = '保存失败，请重试'
  } finally {
    saving.value = false
  }
}

const confirmState = ref({ show: false, title: '', message: '', action: null as null | (() => Promise<void>) })

function askConfirm(title: string, message: string, action: () => Promise<void>) {
  confirmState.value = { show: true, title, message, action }
}

async function onConfirm() {
  await confirmState.value.action?.()
}

function checkout(t: Tenant) {
  checkoutSettlementTenant.value = t
  showCheckoutSettlement.value = true
}

// 退租（2026-12-24 粉丝反馈）：以前点「退租」会先直接调退租接口把房间标成
// 已退租，再打开结算预览；用户在结算弹窗里点取消/关掉，租户却已经是已退租。
// 现在统一只打开退租结算弹窗，确认「确认并办理退租」时才在同一个事务里
// 生成结算单并标记退租；没确认就退出，租户状态保持不变。
function checkoutOnly(t: Tenant) {
  checkout(t)
}

const showCheckoutSettlement = ref(false)
const checkoutSettlementTenant = ref<Tenant | null>(null)

function openCheckinReceipts(t: Tenant) {
  checkinReceiptTenant.value = t
  showCheckinReceipts.value = true
}

const showCheckinReceipts = ref(false)
const checkinReceiptTenant = ref<Tenant | null>(null)

const showFirstBillGenerate = ref(false)
const firstBillTenant = ref<Tenant | null>(null)

function openFirstBill(t: Tenant) {
  firstBillTenant.value = t
  showFirstBillGenerate.value = true
}

async function onFirstBillGenerated() {
  await load(page.value)
}

async function onCheckoutSettlementConfirmed() {
  await load(page.value)
  await loadRooms()
}

const showTransfer = ref(false)
const transferTenant = ref<Tenant | null>(null)

function openTransfer(t: Tenant) {
  transferTenant.value = t
  showTransfer.value = true
}

async function onTransferConfirmed() {
  await load(page.value)
  await loadRooms()
}

const showCustomOrder = ref(false)

function openCustomOrder() {
  showCustomOrder.value = true
}

async function onCustomOrderCreated() {
  await load(page.value)
}

function remove(t: Tenant) {
  askConfirm('删除租户', `确定删除租户「${t.name}」的登记信息？`, async () => {
    const res = await deleteTenant(t.id)
    if (res.data?.code !== 0) {
      toast(res.data?.message || '删除失败', 'error')
      return
    }
    toast('已删除')
    await load(page.value)
    await loadRooms()
  })
}

// ---------- 批量删除租户（2026-12-25 用户需求） ----------
// 有退租结算单、已收款账单/流水、押金单凭证的租户由后端逐条拦下并说明原因，
// 其余正常删除；结果弹窗汇总「共选几个、删了几个、哪几个没删及原因」。
const { confirm: batchConfirm, result: batchResult, running: batchRunning, execute: runBatch, confirmRun: confirmBatch } = useBatchAction()

function batchDeleteSelected() {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  runBatch({
    title: '批量删除租户结果',
    action: '删除',
    unit: '人',
    confirmMessage: `确定删除选中的 ${ids.length} 位租户？有退租结算单、已收款账单或收款流水、押金单凭证的租户不能删除，将跳过并在结果里说明原因。`,
    danger: true,
    run: async () => batchResultOf(await batchDeleteTenants(ids)),
    onDone: async () => {
      clearSelection()
      await load(page.value)
      await loadRooms()
    },
  })
}

// ---------- 合同存档 ----------

const showContracts = ref(false)
const contractTenant = ref<Tenant | null>(null)
const contracts = ref<Contract[]>([])
const contractLoading = ref(false)
const contractUploading = ref(false)
const contractError = ref('')
const previewing = ref<Contract | null>(null)
const previewUrl = ref('')

const contractTenantLabel = computed(() => {
  const t = contractTenant.value
  if (!t) return ''
  return `${t.name} · ${t.room_label || t.room_no || ''}`
})

function openContracts(t: Tenant) {
  contractTenant.value = t
  contracts.value = []
  contractError.value = ''
  showContracts.value = true
  loadContracts(t.id)
}

async function loadContracts(tenantId: number) {
  contractLoading.value = true
  try {
    const res = await getContracts(tenantId)
    if (res.data?.code === 0) contracts.value = res.data.data ?? []
  } catch {
    contractError.value = '加载合同失败'
  } finally {
    contractLoading.value = false
  }
}

// ---------- 合同打印 ----------
// 打印入口挂在合同弹窗里（用户看合同的地方），但打印是独立弹窗：模板合同要预览
// A4 纸张、已上传件要按原文件打印，混在存档弹窗里会让两个弹窗互相遮挡。
const showContractPrint = ref(false)
const contractPrintTenant = ref<Tenant | null>(null)
const contractPrintRoom = computed(() => {
  const rid = contractPrintTenant.value?.room_id
  return rid ? allRooms.value.find((r) => r.id === rid) ?? null : null
})

function openContractPrint() {
  contractPrintTenant.value = contractTenant.value
  showContractPrint.value = true
}

async function uploadContractFiles(files: File[]) {
  const t = contractTenant.value
  if (!t || files.length === 0) return
  contractUploading.value = true
  contractError.value = ''
  try {
    const res = await uploadContracts(t.id, files)
    if (res.data?.code === 0) {
      toast('合同已上传')
      await loadContracts(t.id)
      await load(page.value)
    } else {
      contractError.value = res.data?.message || '上传失败'
    }
  } catch (err: any) {
    contractError.value = err.response?.data?.message || '上传失败，请重试'
  } finally {
    contractUploading.value = false
  }
}

function previewContract(ct: Contract) {
  contractError.value = ''
  fetchContractBlob(ct.id)
    .then((blob) => {
      releasePreviewUrl()
      previewing.value = ct
      previewUrl.value = URL.createObjectURL(blob)
    })
    .catch(() => toast('预览失败，请重试', 'error'))
}

function closePreview() {
  releasePreviewUrl()
  previewing.value = null
}

function releasePreviewUrl() {
  if (previewUrl.value) {
    URL.revokeObjectURL(previewUrl.value)
    previewUrl.value = ''
  }
}

function closeContracts() {
  closePreview()
  showContracts.value = false
}

async function download(ct: Contract) {
  try {
    await downloadContract(ct.id, ct.file_name)
  } catch {
    toast('下载失败，请重试', 'error')
  }
}

function removeContract(ct: Contract) {
  askConfirm('删除合同', `确定删除「${ct.file_name}」？删除后不可恢复。`, async () => {
    const res = await deleteContract(ct.id)
    if (res.data?.code !== 0) {
      toast(res.data?.message || '删除失败', 'error')
      return
    }
    toast('已删除')
    if (contractTenant.value) await loadContracts(contractTenant.value.id)
    await load(page.value)
  })
}

// ---------- 住户成员 ----------
// 与费用无关的同住人：只登记身份信息（见 docs/08-租户与住户成员设计.md）。
const showMembers = ref(false)
const membersTenant = ref<Tenant | null>(null)

// ---------- 续租（2026-10-20 粉丝需求） ----------
// 续租调租金只写本租户覆盖，不再修改房源默认，避免影响同房其他租户和空置估算。
const showRenew = ref(false)
const renewTenantRow = ref<Tenant | null>(null)
const renewRoomRent = computed(() => {
  const tenant = renewTenantRow.value
  if (tenant?.rent_override !== null && tenant?.rent_override !== undefined) return Number(tenant.rent_override)
  const rid = tenant?.room_id
  return allRooms.value.find((r) => r.id === rid)?.default_rent ?? 0
})

function openRenew(t: Tenant) {
  renewTenantRow.value = t
  showRenew.value = true
}

/** 续租成功：重拉列表（到期日/续租次数/租金都可能变）。 */
async function onRenewed() {
  await load(page.value)
  // 续租只改租户覆盖；仍刷新房源缓存，保持编辑弹窗的默认值显示一致。
  await loadRooms()
}

function openMembers(t: Tenant) {
  membersTenant.value = t
  showMembers.value = true
}

// ---------- 押金单照片 ----------
// 押金不能只录一个数字：实物押金单拍照留档（复用附件能力，标签=押金单），
// 列表的押金列与编辑表单里都有入口。
const showDepositPhotos = ref(false)
const depositTenant = ref<Tenant | null>(null)

function openDepositPhotos(t: Tenant) {
  depositTenant.value = t
  showDepositPhotos.value = true
}

function onDepositPhotosChanged() {
  // 张数变了，刷新列表上的「押金单 n」
  void load(page.value)
}

// ---------- 租户资料附件 ----------
// 与合同存档分开的另一套留档：租房协议、汽车车牌、租客本人照片、身份证等。
const showAttachments = ref(false)
const attachmentTenant = ref<Tenant | null>(null)
const attachments = ref<TenantAttachment[]>([])
const attachmentLoading = ref(false)
const attachmentUploading = ref(false)
const attachmentError = ref('')
const attachmentLabel = ref('')
const attachmentPreviewing = ref<TenantAttachment | null>(null)
const attachmentPreviewUrl = ref('')

// 常见用途，点选比手打快；也允许不选（留空）。
// 「押金单」同时是押金单照片专用入口的过滤标签（见 TenantDepositPhotos）。
const ATTACHMENT_LABELS = ['身份证', '汽车车牌', '租房协议', '租客照片', '押金单', '其他']

const attachmentTenantLabel = computed(() => {
  const t = attachmentTenant.value
  if (!t) return ''
  return `${t.name} · ${t.room_label || t.room_no || ''}`
})

function openAttachments(t: Tenant) {
  attachmentTenant.value = t
  attachments.value = []
  attachmentError.value = ''
  attachmentLabel.value = ''
  showAttachments.value = true
  loadAttachments(t.id)
}

async function loadAttachments(tenantId: number) {
  attachmentLoading.value = true
  try {
    const res = await getAttachments(tenantId)
    if (res.data?.code === 0) attachments.value = res.data.data ?? []
  } catch {
    attachmentError.value = '加载附件失败'
  } finally {
    attachmentLoading.value = false
  }
}

async function uploadAttachmentFiles(files: File[]) {
  const t = attachmentTenant.value
  if (!t || files.length === 0) return
  attachmentUploading.value = true
  attachmentError.value = ''
  try {
    const res = await uploadAttachments(t.id, files, attachmentLabel.value)
    if (res.data?.code === 0) {
      const n = res.data.data?.uploaded ?? files.length
      toast(`已上传 ${n} 个附件`)
      await loadAttachments(t.id)
    } else {
      attachmentError.value = res.data?.message || '上传失败'
    }
  } catch (err: any) {
    attachmentError.value = err.response?.data?.message || '上传失败，请重试'
  } finally {
    attachmentUploading.value = false
  }
}

function previewAttachment(at: TenantAttachment) {
  attachmentError.value = ''
  fetchAttachmentBlob(at.id)
    .then((blob) => {
      releaseAttachmentPreviewUrl()
      attachmentPreviewing.value = at
      attachmentPreviewUrl.value = URL.createObjectURL(blob)
    })
    .catch(() => toast('预览失败，请重试', 'error'))
}

function closeAttachmentPreview() {
  releaseAttachmentPreviewUrl()
  attachmentPreviewing.value = null
}

function releaseAttachmentPreviewUrl() {
  if (attachmentPreviewUrl.value) {
    URL.revokeObjectURL(attachmentPreviewUrl.value)
    attachmentPreviewUrl.value = ''
  }
}

function closeAttachments() {
  closeAttachmentPreview()
  showAttachments.value = false
}

async function downloadAttachmentFile(at: TenantAttachment) {
  try {
    await downloadAttachment(at.id, at.file_name)
  } catch {
    toast('下载失败，请重试', 'error')
  }
}

function removeAttachment(at: TenantAttachment) {
  askConfirm('删除附件', `确定删除「${at.file_name}」？删除后不可恢复。`, async () => {
    const res = await deleteAttachment(at.id)
    if (res.data?.code !== 0) {
      toast(res.data?.message || '删除失败', 'error')
      return
    }
    toast('已删除')
    if (attachmentTenant.value) await loadAttachments(attachmentTenant.value.id)
  })
}

function fmtSize(v: number): string {
  if (v >= 1 << 20) return `${(v / (1 << 20)).toFixed(1)} MB`
  if (v >= 1 << 10) return `${(v / (1 << 10)).toFixed(0)} KB`
  return `${v} B`
}
function fmtDate(v: string): string {
  return formatDate(v, '')
}

async function loadFeeItems() {
  try {
    const res = await getFeeItems()
    if (res.data?.code === 0) feeItems.value = res.data.data ?? []
  } catch {
    feeItems.value = [] // 加载失败时表单按"全项参与"处理
  }
}

onMounted(async () => {
  applyRouteQuery()
  billingDefaults.value = await fetchBillingDefaults()
  await Promise.all([loadRooms(), loadFeeItems()])
  loadTagOptions()
  void loadPendingCount()
  void loadChangePendingCount()
  await load(1)
})
</script>
