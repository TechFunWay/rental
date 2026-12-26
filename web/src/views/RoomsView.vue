<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="房源管理" description="房号、默认租金与费用、单价覆盖及抄表底数">
      <template #actions>
        <!-- 免登录的房源登记（村委/中介场景）：一个台账一个链接 -->
        <button v-if="ledgerStore.canEdit('rooms')" class="btn-ghost" @click="showRoomApplyLink = true">房源登记链接</button>
        <button v-if="ledgerStore.canView('rooms')" class="btn-ghost" @click="showRoomApplications = true">
          待审房源<span
            v-if="roomApplyPending"
            class="ml-1 px-1.5 rounded-full text-[11px] bg-amber-500/15 text-amber-600 dark:text-amber-300 tabular-nums"
          >{{ roomApplyPending }}</span>
        </button>
      </template>
    </PageHeader>

    <!-- 筛选：桌面平铺，手机收成一行摘要 -->
    <FilterPanel ref="filterRef" :summary="roomsFilterSummary" :active-count="roomsFilterCount">
      <div class="flex flex-wrap items-center gap-3">
        <input v-model="keyword" class="input-field flex-1 min-w-[200px] !py-2" placeholder="搜索房号 / 区域 / 标签 / 租户…" @keyup.enter="applyFilters" />
        <RoomCascadeFilters v-model="cascade" :rooms="allRooms" />
        <select v-model="filterHouseType" class="input-field !py-2 !w-auto max-w-[150px]" @change="load(1)">
          <option value="">全部类型</option>
          <option value="estate">小区住宅</option>
          <option value="rural">自建房 / 民房</option>
        </select>
        <select v-model="filterTag" class="input-field !py-2 !w-auto max-w-[130px]" @change="load(1)">
          <option value="">全部标签</option>
          <option v-for="t in tagFilterOptions" :key="t" :value="t">{{ t }}</option>
        </select>
        <select v-model="status" class="input-field !py-2 !w-auto" @change="load(1)">
          <option value="">全部状态</option>
          <option value="occupied">在租</option>
          <option value="vacant">空闲</option>
          <option value="archived">已归档</option>
        </select>
        <button class="btn-brand !py-2" @click="applyFilters">搜索</button>
        <button type="button" class="btn-ghost !py-2" @click="resetFilters">重置</button>
      </div>
    </FilterPanel>

    <!-- 房源列表 -->
    <div class="surface rounded-2xl overflow-visible">
      <!-- 功能按钮行：表格卡片顶部（与用户参照的中后台布局一致），手机端同一行同样可见 -->
      <ListActionBar>
        <button v-if="ledgerStore.canEdit('rooms')" class="btn-brand" @click="openCreate">＋ 新增房源</button>
        <button class="btn-ghost" @click="exportRooms()">导出房源{{ selectedCount ? `（已选 ${selectedCount}）` : '' }}</button>
        <ExportFieldsButton kind="rooms" @export="(fields) => exportRooms(fields)" />
        <button v-if="ledgerStore.canFull('rooms')" class="btn-ghost" @click="router.push({ name: 'ImportRooms' })">导入</button>
        <template v-if="ledgerStore.canFull('rooms') && selectedCount > 0">
          <button class="btn-ghost text-destructive" :disabled="batchRunning" @click="batchDeleteSelected">批量删除（{{ selectedCount }}）</button>
          <button class="btn-ghost" :disabled="batchRunning" @click="batchArchiveSelected">批量归档（{{ selectedCount }}）</button>
          <button class="btn-ghost" :disabled="batchRunning" @click="batchRestoreSelected">批量恢复（{{ selectedCount }}）</button>
        </template>
        <span v-if="selectedCount" class="inline-flex items-center gap-2 text-xs text-muted-foreground">
          已选 {{ selectedCount }} 套
          <button type="button" class="!p-0 !text-[11px] text-brand-600 hover:underline dark:text-brand-300" @click="clearSelection">清空</button>
        </span>
        <template #extra>
          <TableColumnSettings
            class="hidden md:inline-flex"
            :columns="roomColumns"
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
      <div v-if="loading && rooms.length === 0" class="text-sm text-muted-foreground py-12 text-center">加载中…</div>
      <div v-else-if="rooms.length === 0" class="text-sm text-muted-foreground py-12 text-center">
        暂无房源，点击右上角「新增房源」或「导入」批量建档。
      </div>
      <template v-else>
      <!-- 桌面端：表格 -->
      <TableScroll class="hidden md:block" label="房源列表横向滚动区域">
        <table ref="tableRef" class="w-full text-sm min-w-[1500px] table-fixed" :class="{ 'sticky-table': stickyAction }" :style="tableStyle(visibleRoomColumnKeys, 44)">
          <colgroup>
            <col style="width: 44px" />
            <col v-for="column in visibleRoomColumns" :key="column.key" :style="{ width: `${widths[column.key]}px` }" />
          </colgroup>
          <thead>
            <tr class="text-left text-muted-foreground border-b border-border bg-muted/40 whitespace-nowrap">
              <th class="w-11 px-3 py-3 text-center font-medium">
                <SelectionCheckbox label="选择本页全部房源" :checked="allPageSelected" :indeterminate="somePageSelected" @change="toggleAllPage" />
              </th>
              <th v-if="isVisible('location')" class="relative py-3 px-4 font-medium" :aria-sort="sortAria('room_no')">
                <button type="button" class="inline-flex items-center gap-1 hover:text-foreground" @click="toggleSort('room_no')">位置<span class="text-[10px]">{{ sortMark('room_no') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整位置列宽" @pointerdown="startResize($event, 'location')" @keydown="resizeKeydown($event, 'location')" @dblclick.stop="resetColumn('location')" @click.stop></span>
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
              <th v-if="isVisible('rent')" class="relative py-3 px-4 font-medium text-right" :aria-sort="sortAria('default_rent')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('default_rent')">月租金（元）<span class="text-[10px]">{{ sortMark('default_rent') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整月租金列宽" @pointerdown="startResize($event, 'rent')" @keydown="resizeKeydown($event, 'rent')" @dblclick.stop="resetColumn('rent')" @click.stop></span>
              </th>
              <th v-if="isVisible('sanitation')" class="relative py-3 px-4 font-medium text-right" :aria-sort="sortAria('default_sanitation_fee')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('default_sanitation_fee')">卫生费（元/月）<span class="text-[10px]">{{ sortMark('default_sanitation_fee') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整卫生费列宽" @pointerdown="startResize($event, 'sanitation')" @keydown="resizeKeydown($event, 'sanitation')" @dblclick.stop="resetColumn('sanitation')" @click.stop></span>
              </th>
              <!-- 房东口语里把这项叫「物业费」，与账单收费项目「管理费」是同一项 -->
              <th v-if="isVisible('management')" class="relative py-3 px-4 font-medium text-right whitespace-nowrap" :aria-sort="sortAria('default_management_fee')">
                <button type="button" class="inline-flex items-center gap-1 w-full justify-end hover:text-foreground" @click="toggleSort('default_management_fee')">管理费／物业费（元/月）<span class="text-[10px]">{{ sortMark('default_management_fee') }}</span></button>
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整管理费列宽" @pointerdown="startResize($event, 'management')" @keydown="resizeKeydown($event, 'management')" @dblclick.stop="resetColumn('management')" @click.stop></span>
              </th>
              <th v-if="isVisible('price')" class="relative py-3 px-4 font-medium">
                电/燃气单价
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整电燃气单价列宽" @pointerdown="startResize($event, 'price')" @keydown="resizeKeydown($event, 'price')" @dblclick.stop="resetColumn('price')" @click.stop></span>
              </th>
              <th v-if="isVisible('meters')" class="relative py-3 px-4 font-medium whitespace-nowrap">
                抄表底数
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整抄表底数列宽" @pointerdown="startResize($event, 'meters')" @keydown="resizeKeydown($event, 'meters')" @dblclick.stop="resetColumn('meters')" @click.stop></span>
              </th>
              <th v-if="isVisible('billing')" class="relative py-3 px-4 font-medium">
                计费与缴费（随租户）
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整计费与缴费列宽" @pointerdown="startResize($event, 'billing')" @keydown="resizeKeydown($event, 'billing')" @dblclick.stop="resetColumn('billing')" @click.stop></span>
              </th>
              <th v-if="isVisible('tenants')" class="relative py-3 px-4 font-medium">
                在租租户
                <span class="absolute inset-y-0 right-0 z-10 w-2 cursor-col-resize touch-none select-none hover:bg-brand-500/30 focus:bg-brand-500/40" role="separator" aria-orientation="vertical" tabindex="0" aria-label="调整在租租户列宽" @pointerdown="startResize($event, 'tenants')" @keydown="resizeKeydown($event, 'tenants')" @dblclick.stop="resetColumn('tenants')" @click.stop></span>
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
            <tr v-for="r in rooms" :key="r.id" class="hover:bg-muted/30 transition-colors" :class="isSelected(r.id) ? 'bg-brand-500/[0.06]' : ''">
              <td class="px-3 py-3 text-center">
                <SelectionCheckbox :label="`选择 ${r.room_no} 房源`" :checked="isSelected(r.id)" @change="toggle(r.id)" />
              </td>
              <td v-if="isVisible('location')" class="py-3 px-4">
                <div class="font-semibold text-foreground break-words" :title="r.room_no">
                  {{ r.room_no }}
                  <span v-if="r.photo_count" class="text-[11px] font-normal text-muted-foreground">📷 {{ r.photo_count }}</span>
                  <span class="badge ml-1.5 !px-1.5 !py-0.5 text-[11px] font-normal bg-muted text-muted-foreground">{{ houseTypeLabel(houseTypeOf(r)) }}</span>
                  <span v-if="r.archived" class="badge ml-1.5 !px-1.5 !py-0.5 text-[11px] bg-amber-500/15 text-amber-600 dark:text-amber-300">已归档</span>
                </div>
                <div class="text-xs text-muted-foreground break-words" :title="locationText(r)">{{ locationText(r) }}</div>
                <div v-if="r.tags?.length || roomReferralText(r) || r.landlord_name" class="flex flex-wrap gap-1 mt-1">
                  <span v-for="t in r.tags" :key="t" class="badge !px-1.5 !py-0.5 text-[11px] bg-brand-500/10 text-brand-600 dark:text-brand-300">{{ t }}</span>
                  <span v-if="roomReferralText(r)" class="badge !px-1.5 !py-0.5 text-[11px] bg-amber-500/10 text-amber-600 dark:text-amber-300">{{ roomReferralText(r) }}</span>
                <span v-if="r.landlord_name" class="badge !px-1.5 !py-0.5 text-[11px] bg-muted text-muted-foreground">房东 {{ r.landlord_name }}</span>
                </div>
              </td>
              <td v-if="isVisible('building')" class="py-3 px-4 text-muted-foreground whitespace-nowrap" :title="r.building || ''">{{ r.building || '—' }}</td>
              <td v-if="isVisible('unit')" class="py-3 px-4 text-muted-foreground whitespace-nowrap" :title="r.unit || ''">{{ r.unit || '—' }}</td>
              <td v-if="isVisible('floor')" class="py-3 px-4 text-muted-foreground whitespace-nowrap" :title="r.floor || ''">{{ r.floor || '—' }}</td>
              <td v-if="isVisible('rent')" class="py-3 px-4 text-right tabular-nums">{{ fmtMoney(r.default_rent) }}</td>
              <td v-if="isVisible('sanitation')" class="py-3 px-4 text-right tabular-nums">{{ fmtMoney(r.default_sanitation_fee) }}</td>
              <td v-if="isVisible('management')" class="py-3 px-4 text-right tabular-nums">{{ fmtMoney(r.default_management_fee) }}</td>
              <td v-if="isVisible('price')" class="py-3 px-4 text-muted-foreground text-xs whitespace-nowrap" :title="priceText(r)">{{ priceText(r) }}</td>
              <td v-if="isVisible('meters')" class="py-3 px-4 text-muted-foreground text-xs whitespace-nowrap" :title="meterBaseText(r)">{{ meterBaseText(r) }}</td>
              <td v-if="isVisible('billing')" class="py-3 px-4 text-muted-foreground text-xs">{{ roomBillingSummary(r.billing) }}</td>
              <td v-if="isVisible('tenants')" class="py-3 px-4">
                <template v-if="r.current_tenants.length">
                  <span class="badge bg-emerald-500/10 text-emerald-600 dark:text-emerald-300 mr-1 max-w-full break-words whitespace-normal" :title="r.current_tenants.map((t) => t.name).join('、')">
                    {{ r.current_tenants.map((t) => t.name).join('、') }}
                  </span>
                </template>
                <span v-else class="badge bg-muted text-muted-foreground">空闲</span>
              </td>
              <td v-if="isVisible('created_at')" class="py-3 px-4 text-muted-foreground text-xs tabular-nums whitespace-nowrap">{{ formatAuditTime(r.created_at) }}</td>
              <td v-if="isVisible('updated_at')" class="py-3 px-4 text-muted-foreground text-xs tabular-nums whitespace-nowrap">{{ formatAuditTime(r.updated_at) }}</td>
              <TableActionColumn v-if="isVisible('operation')" tag="td" :sticky="stickyAction">
                <button class="text-brand-600 dark:text-brand-300 hover:underline mr-3" @click="openDetail(r)">详情</button>
                <button v-if="ledgerStore.canEdit('rooms')" class="text-brand-600 dark:text-brand-300 hover:underline mr-3" @click="openApplyLink(r)">登记链接</button>
                <button v-if="ledgerStore.canEdit('rooms')" class="text-brand-600 dark:text-brand-300 hover:underline mr-3" @click="openEdit(r)">编辑</button>
                <button v-if="ledgerStore.canFull('rooms')" class="text-brand-600 dark:text-brand-300 hover:underline mr-3" @click="openMove(r)">移动</button>
                <button v-if="ledgerStore.canFull('rooms') && r.has_bills && !r.archived" class="text-brand-600 dark:text-brand-300 hover:underline mr-3" @click="archive(r)">归档</button>
                <button v-if="ledgerStore.canFull('rooms') && !r.has_bills && !r.archived" class="text-destructive hover:underline mr-3" @click="remove(r)">删除</button>
                <button v-if="ledgerStore.canFull('rooms') && r.archived" class="text-brand-600 dark:text-brand-300 hover:underline" @click="restore(r)">恢复</button>
              </TableActionColumn>
            </tr>
          </tbody>
        </table>
      </TableScroll>

      <!-- 手机端：卡片列表 -->
      <div class="md:hidden p-2 space-y-1.5">
        <div v-for="r in rooms" :key="r.id" class="rounded-xl border border-border bg-surface/80 px-3 py-2.5 space-y-1.5" :class="isSelected(r.id) ? 'ring-1 ring-brand-500/40' : ''">
          <div class="flex items-start gap-2">
            <SelectionCheckbox class="mt-0.5" :label="`选择 ${r.room_no} 房源`" :checked="isSelected(r.id)" @change="toggle(r.id)" />
            <div class="min-w-0 flex-1">
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <span class="text-sm font-semibold text-foreground break-all" :title="r.room_no">{{ r.room_no }}</span>
              <span v-if="r.photo_count" class="text-[11px] text-muted-foreground ml-1.5">📷 {{ r.photo_count }}</span>
              <span class="badge ml-1.5 !px-1.5 !py-0.5 text-[11px] bg-muted text-muted-foreground">{{ houseTypeLabel(houseTypeOf(r)) }}</span>
              <span v-if="r.archived" class="badge ml-1.5 !px-1.5 !py-0.5 text-[11px] bg-amber-500/15 text-amber-600 dark:text-amber-300">已归档</span>
              <span class="text-[11px] text-muted-foreground ml-1.5 break-words">{{ locationText(r) }}</span>
              <div v-if="r.building || r.unit || r.floor" class="text-[11px] text-muted-foreground">
                楼栋 {{ r.building || '—' }} · 单元 {{ r.unit || '—' }} · 楼层 {{ r.floor || '—' }}
              </div>
              <div v-if="r.tags?.length || roomReferralText(r) || r.landlord_name" class="flex flex-wrap gap-1 mt-1">
                <span v-for="t in r.tags" :key="t" class="badge !px-1.5 !py-0.5 text-[11px] bg-brand-500/10 text-brand-600 dark:text-brand-300">{{ t }}</span>
                <span v-if="roomReferralText(r)" class="badge !px-1.5 !py-0.5 text-[11px] bg-amber-500/10 text-amber-600 dark:text-amber-300">{{ roomReferralText(r) }}</span>
                <span v-if="r.landlord_name" class="badge !px-1.5 !py-0.5 text-[11px] bg-muted text-muted-foreground">房东 {{ r.landlord_name }}</span>
              </div>
            </div>
            <span v-if="r.current_tenants.length" class="badge shrink-0 max-w-[110px] !px-1.5 !py-0.5 text-[11px] bg-emerald-500/10 text-emerald-600 dark:text-emerald-300 break-words whitespace-normal text-right" :title="r.current_tenants.map((t) => t.name).join('、')">
              {{ r.current_tenants.map((t) => t.name).join('、') }}
            </span>
            <span v-else class="badge shrink-0 !px-1.5 !py-0.5 text-[11px] bg-muted text-muted-foreground">空闲</span>
          </div>

          <div class="text-[11px] text-muted-foreground tabular-nums rounded-md bg-muted/50 px-2 py-1">
            租金 {{ fmtMoney(r.default_rent) }} 元 · 卫生 {{ fmtMoney(r.default_sanitation_fee) }} 元/月 · 管理 {{ fmtMoney(r.default_management_fee) }} 元/月
            <div class="mt-0.5">单价 {{ priceText(r) }}</div>
            <div class="mt-0.5">计费 {{ roomBillingSummary(r.billing) }}</div>
            <div class="mt-0.5">抄表底数 {{ meterBaseText(r) }}</div>
          </div>

          <div class="flex items-center gap-3 pt-0.5 border-t border-border/60 text-xs">
            <button class="text-brand-600 dark:text-brand-300" @click="openDetail(r)">详情</button>
            <button v-if="ledgerStore.canEdit('rooms')" class="text-brand-600 dark:text-brand-300" @click="openApplyLink(r)">登记链接</button>
            <button v-if="ledgerStore.canEdit('rooms')" class="text-brand-600 dark:text-brand-300" @click="openEdit(r)">编辑</button>
            <button v-if="ledgerStore.canFull('rooms')" class="text-brand-600 dark:text-brand-300" @click="openMove(r)">移动</button>
            <button v-if="ledgerStore.canFull('rooms') && r.has_bills && !r.archived" class="text-brand-600 dark:text-brand-300 ml-auto" @click="archive(r)">归档</button>
            <button v-if="ledgerStore.canFull('rooms') && !r.has_bills && !r.archived" class="text-destructive ml-auto" @click="remove(r)">删除</button>
            <button v-if="ledgerStore.canFull('rooms') && r.archived" class="text-brand-600 dark:text-brand-300 ml-auto" @click="restore(r)">恢复</button>
          </div>
            </div>
          </div>
        </div>
      </div>
      </template>
      <Pagination v-if="total > pageSize" :total="total" :page="page" :page-size="pageSize" @change="load" />
    </div>

    <!-- 新增/编辑弹窗 -->
    <Modal v-model="showModal" :title="editing ? '编辑房源' : '新增房源'">
      <form class="space-y-4" novalidate @submit.prevent="save">
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">房源类型</label>
          <div class="flex items-center gap-1.5">
            <button type="button" class="px-3 py-1.5 rounded-full text-xs font-medium border transition-colors"
              :class="houseType === 'estate' ? 'bg-brand-500/10 border-brand-500/40 text-brand-600 dark:text-brand-300' : 'border-border text-muted-foreground hover:text-foreground'"
              @click="setHouseType('estate')">小区住宅</button>
            <button type="button" class="px-3 py-1.5 rounded-full text-xs font-medium border transition-colors"
              :class="houseType === 'rural' ? 'bg-brand-500/10 border-brand-500/40 text-brand-600 dark:text-brand-300' : 'border-border text-muted-foreground hover:text-foreground'"
              @click="setHouseType('rural')">自建房 / 民房</button>
          </div>
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">所在区域</label>
          <input v-model="form.community" class="input-field" list="community-options" :placeholder="houseType === 'rural' ? '如 双联村 / XX路XX号，可留空' : '如 阳光小区，可留空'" />
          <p class="text-[11px] text-muted-foreground mt-1">按房源类型填写小区名或村组/地址。</p>
          <datalist id="community-options">
            <option v-for="c in communityOptions" :key="c" :value="c" />
          </datalist>
        </div>
        <div class="grid gap-3 sm:grid-cols-2">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">楼栋（选填）</label>
            <input v-model="form.building" class="input-field" list="building-options" placeholder="如 1栋" />
            <datalist id="building-options">
              <option v-for="b in buildingOptions" :key="b" :value="b" />
            </datalist>
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">单元（选填）</label>
            <input v-model="form.unit" class="input-field" list="unit-options" placeholder="如 1单元" />
            <datalist id="unit-options">
              <option v-for="u in unitOptions" :key="u" :value="u" />
            </datalist>
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">楼层（选填）</label>
            <input v-model="form.floor" class="input-field" list="floor-options" placeholder="如 3" />
            <datalist id="floor-options">
              <option v-for="f in floorOptions" :key="f" :value="f" />
            </datalist>
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">房号 *</label>
            <input v-model="form.room_no" class="input-field" placeholder="如 101 / 主屋 / 1号院" required />
            <p class="text-[11px] text-muted-foreground mt-1">同一所在区域内不能重复</p>
          </div>
        </div>
        <!-- 定位地址与面积（2026-10-20 粉丝需求）：地图搜不到的老房/民房靠一段文字
             位置描述找人；面积是签合同、算物业费时的常用数字。两者都选填。 -->
        <div class="rounded-xl border border-border p-3.5 space-y-2.5">
          <div class="flex items-center justify-between gap-2">
            <p class="text-xs font-semibold text-muted-foreground">位置与面积（选填）</p>
            <span class="text-[11px] text-muted-foreground">签合同、带看、算物业费都用得上</span>
          </div>
          <label class="block">
            <span class="text-[11px] text-muted-foreground">定位地址</span>
            <input
              v-model="form.address" class="input-field !py-2 mt-1" maxlength="200"
              :placeholder="houseType === 'rural' ? '如 双联村村委东侧第二排第三间' : '如 幸福路 88 号 3 栋东单元（导航到小区门口，进门左转）'"
            />
            <p class="text-[11px] text-muted-foreground mt-1">楼栋/房号之外的位置补充，方便租客找、也方便打印在合同上。</p>
          </label>
          <label class="block">
            <span class="text-[11px] text-muted-foreground">建筑面积（㎡）</span>
            <input
              v-model.number="form.area_size" type="number" step="0.01" min="0" max="100000"
              class="input-field !py-2 mt-1" placeholder="如 68.5，留空表示未填"
            />
          </label>
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">标签</label>
          <TagInput v-model="formTags" :suggestions="tagSuggestions" placeholder="如 物业代管 / 临街 / 精装，回车添加" />
          <p class="text-[11px] text-muted-foreground mt-1">自由打标，方便按标签分组和筛选房源（如物业按区域分组管理）。</p>
        </div>
        <!-- 房东信息（选填）：房东本人的姓名与电话，方便中介/村委核实与带看。
             免登录房源登记通过审核时，登记人的姓名电话会自动写到这里。 -->
        <div class="rounded-xl border border-border p-3.5 space-y-2.5">
          <div class="flex items-center justify-between gap-2">
            <p class="text-xs font-semibold text-muted-foreground">房东信息（选填）</p>
            <span class="text-[11px] text-muted-foreground">方便核实与带看</span>
          </div>
          <div class="grid grid-cols-2 gap-3">
            <label class="block">
              <span class="text-[11px] text-muted-foreground">房东姓名</span>
              <input v-model="form.landlord_name" class="input-field !py-2 mt-1" placeholder="如 陈房东" />
            </label>
            <label class="block">
              <span class="text-[11px] text-muted-foreground">联系电话</span>
              <input v-model="form.landlord_phone" class="input-field !py-2 mt-1" inputmode="tel" placeholder="手机或座机" />
            </label>
          </div>
        </div>
        <!-- 介绍费（可选功能，按平台策略显示）：房东对这套房源愿意出的推荐赏金，
             中介/村委推荐成交后线下结算，平台不经手钱。 -->
        <div v-if="referral.policy !== 'off'" class="rounded-xl border border-border p-3.5 space-y-2.5">
          <div class="flex items-center justify-between gap-2">
            <p class="text-xs font-semibold text-muted-foreground">介绍费（选填）</p>
            <span class="text-[11px] text-muted-foreground">{{ referralRuleText }}</span>
          </div>
          <div class="flex flex-wrap gap-1.5">
            <button
              v-for="opt in REFERRAL_MODES"
              :key="opt.value"
              type="button"
              class="px-2.5 py-1 rounded-lg text-xs font-medium border transition-colors"
              :class="(form.referral_mode || '') === opt.value
                ? 'bg-brand-500/15 border-brand-500/40 text-brand-600 dark:text-brand-300'
                : 'bg-surface/70 border-border text-muted-foreground hover:bg-muted'"
              @click="setReferralMode(opt.value)"
            >{{ opt.label }}</button>
          </div>
          <div v-if="(form.referral_mode || '') !== ''" class="grid grid-cols-2 gap-3 items-end">
            <label class="block">
              <span class="text-[11px] text-muted-foreground">
                {{ form.referral_mode === 'percent' ? '月租金的百分比（%）' : '金额（元）' }}
              </span>
              <input
                v-model.number="form.referral_value" type="number" :step="form.referral_mode === 'percent' ? '0.1' : amountInputStep()" min="0"
                class="input-field !py-2 mt-1"
                :placeholder="form.referral_mode === 'percent' ? '如 50' : '如 300'"
              />
            </label>
            <p class="text-[11px] text-muted-foreground">
              <template v-if="form.referral_mode === 'percent'">
                按当前月租金折算约 <span class="text-foreground font-medium tabular-nums">{{ formReferralAmount }}</span> 元
              </template>
              <template v-else>
                成交后由你付给介绍人；平台只做标注、不经手钱
              </template>
            </p>
          </div>
          <p v-if="referral.policy === 'min'" class="text-[11px] text-amber-600 dark:text-amber-300">
            平台规定最低介绍费 {{ referral.min }} 元，填低了保存会被拒绝。
          </p>
        </div>
        <div class="grid grid-cols-2 sm:grid-cols-3 gap-3">
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">月租金（元）</label>
            <input v-model.number="form.default_rent" type="number" :step="amountInputStep()" min="0" class="input-field" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">卫生费（元/月）</label>
            <input v-model.number="form.default_sanitation_fee" type="number" :step="amountInputStep()" min="0" class="input-field" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">管理费／物业费（元/月）</label>
            <input v-model.number="form.default_management_fee" type="number" :step="amountInputStep()" min="0" class="input-field" />
          </div>
        </div>
        <div class="rounded-xl border border-border p-3.5 space-y-3">
          <p class="text-xs font-semibold text-muted-foreground">单价覆盖（留空或 0 表示使用偏好设置中的全局默认价）</p>
          <!-- 关掉的表种不出现（2026-10-30 粉丝反馈「用不到的功能能不能关掉」） -->
          <div class="grid grid-cols-2 gap-3">
            <div v-if="elecEnabled">
              <label class="text-xs text-muted-foreground block mb-1.5">电（元/度）</label>
              <input v-model.number="form.elec_price" type="number" :step="amountInputStep()" min="0" class="input-field !py-2" :disabled="form.elec_tou" />
            </div>
            <div v-if="gasEnabled">
              <label class="text-xs text-muted-foreground block mb-1.5">燃气（元/方）</label>
              <input v-model.number="form.gas_price" type="number" :step="amountInputStep()" min="0" class="input-field !py-2" />
            </div>
          </div>
          <!-- 峰谷分时：只在电表启用时才有意义（关掉电表就没有电费可算） -->
          <template v-if="elecEnabled">
            <label class="flex items-center gap-2 cursor-pointer">
              <input v-model="form.elec_tou" type="checkbox" class="rounded border-border" />
              <span class="text-sm text-foreground">峰谷分时电价（双读数分表）</span>
            </label>
            <p v-if="form.elec_tou" class="text-[11px] text-muted-foreground">
              开启后抄表按峰、谷两路读数录入，电费 = 峰用量×峰价 + 谷用量×谷价。
            </p>
            <div v-if="form.elec_tou" class="grid grid-cols-2 gap-3">
              <div>
                <label class="text-xs text-muted-foreground block mb-1.5">峰价（元/度，0=默认）</label>
                <input v-model.number="form.elec_peak_price" type="number" :step="amountInputStep()" min="0" class="input-field !py-2" />
              </div>
              <div>
                <label class="text-xs text-muted-foreground block mb-1.5">谷价（元/度，0=默认）</label>
                <input v-model.number="form.elec_valley_price" type="number" :step="amountInputStep()" min="0" class="input-field !py-2" />
              </div>
            </div>
          </template>
          <p v-if="elecEnabled || gasEnabled" class="text-[11px] text-muted-foreground">
            当前全局默认：<template v-if="elecEnabled">电 {{ numText(billingDefaults.elecPrice) }} 元/度</template><template v-if="elecEnabled && form.elec_tou">（峰 {{ numText(billingDefaults.elecPeakPrice) }} / 谷 {{ numText(billingDefaults.elecValleyPrice) }}）</template><template v-if="elecEnabled && gasEnabled"> · </template><template v-if="gasEnabled">燃气 {{ numText(billingDefaults.gasPrice) }} 元/方</template>
          </p>
          <p class="text-[11px] text-muted-foreground bg-muted/60 rounded-lg px-2.5 py-2 leading-relaxed">
            水费按吨/包月、水费金额与缴费周期（月付/两月付/季付/半年付/年付）、缴费日、提前提醒天数都按<strong class="text-foreground">租户</strong>设置：
            到「租户管理」登记或编辑租户时填写，留空则跟随全局默认。季付及以上的租客可勾「整单按缴费周期出账」，让水电也按季/半年/年一次收。
            当前全局默认：{{ globalBillingText(billingDefaults) }}
          </p>
        </div>
        <div class="rounded-xl border border-border p-3.5 space-y-3">
          <p class="text-xs font-semibold text-muted-foreground">抄表底数（首次开账前的表读数）</p>
          <div class="grid grid-cols-2 sm:grid-cols-3 gap-3">
            <div v-if="waterEnabled">
              <label class="text-xs text-muted-foreground block mb-1.5">水表（吨）</label>
              <input v-model.number="form.initial_water" type="number" :step="meterInputStep('water')" min="0" class="input-field !py-2" />
            </div>
            <div v-if="elecEnabled">
              <label class="text-xs text-muted-foreground block mb-1.5">电表（度）</label>
              <input v-model.number="form.initial_elec" type="number" :step="meterInputStep('elec')" min="0" class="input-field !py-2" :disabled="form.elec_tou" />
            </div>
            <div v-if="gasEnabled">
              <label class="text-xs text-muted-foreground block mb-1.5">燃气表（方）</label>
              <input v-model.number="form.initial_gas" type="number" :step="meterInputStep('gas')" min="0" class="input-field !py-2" />
            </div>
          </div>
          <!-- 峰谷底数：只在电表启用且开启峰谷时才有意义 -->
          <div v-if="elecEnabled && form.elec_tou" class="grid grid-cols-2 gap-3">
            <div>
              <label class="text-xs text-muted-foreground block mb-1.5">峰表底数（度）</label>
              <input v-model.number="form.initial_elec_peak" type="number" :step="meterInputStep('elec')" min="0" class="input-field !py-2" />
            </div>
            <div>
              <label class="text-xs text-muted-foreground block mb-1.5">谷表底数（度）</label>
              <input v-model.number="form.initial_elec_valley" type="number" :step="meterInputStep('elec')" min="0" class="input-field !py-2" />
            </div>
          </div>
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">备注</label>
          <input v-model="form.notes" class="input-field" placeholder="选填" />
        </div>
        <RoomReceiptSettingsCard v-if="editing" :key="editing.id" :room-id="editing.id" />
        <p v-else class="text-[11px] text-muted-foreground">保存房源后，可继续配置本房源收据显示偏好。</p>
        <p v-if="formError" class="text-sm text-destructive">{{ formError }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showModal = false">取消</button>
          <button type="submit" class="btn-brand flex-1" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
        </div>
      </form>
    </Modal>

    <!-- 登记链接弹窗：复制发给租客，租客手机提交入住信息，申请进租户管理审核 -->
    <Modal v-model="showApplyLink" title="租客登记链接">
      <div class="space-y-4" v-if="applyRoom">
        <p class="text-sm text-muted-foreground leading-relaxed">
          把链接发给这间房的租客（微信/短信均可）。租客手机打开后拍照身份证<template v-if="applyLinkAiOcr">（AI 自动识别）</template>、
          填个手机号即可提交；申请会出现在「租户管理 → 入住申请」，确认后一键转入租户。
        </p>
        <div class="rounded-xl bg-muted/60 px-3 py-2.5 text-sm">
          <span class="text-muted-foreground">房源：</span>
          <span class="text-foreground font-medium">{{ applyRoom.community }} · {{ applyRoom.room_no }}</span>
        </div>
        <!-- 链接提示：按可用范围分四种（误填网关地址 / 内网地址 / 公网基址 / 自动推导） -->
        <div v-if="applyLinkScope === 'gateway'" class="rounded-xl border border-red-500/30 bg-red-500/10 px-3 py-2.5 text-xs leading-5 text-red-600 dark:text-red-400">
          「租客登记链接基址」填的像是你正在使用的<span class="font-medium">飞牛网关地址</span>：
          网关会先校验 NAS 登录态（fn Connect 的应用域名也一样），租客没有 NAS 账号，点开只会看到
          <span class="font-mono">invalid token</span>。请改成你自己的公网通道地址——内网穿透、
          端口映射或域名+DDNS 得到的那个域名。
        </div>
        <div v-else-if="applyLinkScope === 'lan'" class="rounded-xl border border-amber-500/30 bg-amber-500/10 px-3 py-2.5 text-xs leading-5 text-amber-700 dark:text-amber-300">
          <template v-if="applyLinkViaGateway">
            飞牛统一网关会先校验 NAS 登录态（fn Connect 分享出来的应用域名也一样要登录），
            租客没有 NAS 账号——用网关地址打开只会看到 <span class="font-mono">invalid token</span>。
            所以这条链接用的是<span class="font-medium">应用直连地址</span>：
          </template>
          <template v-else>这条链接用的是<span class="font-medium">应用直连地址</span>：</template>
          <div class="font-mono break-all mt-1">{{ applyLinkBase }}</div>
          <span class="font-medium">这是内网地址，只有和 NAS 同一网络的人打得开。</span>
          要给外网租客用，开一条公网通道（内网穿透 / 路由器端口映射 / 域名+DDNS）后，
          到「系统配置 → 租客登记与单据 → 租客登记链接基址」填那个公网地址；
          或者直接用域名访问飞牛桌面，链接会自动改用该域名。
        </div>
        <div v-else-if="applyLinkScope === 'custom'" class="rounded-xl border border-emerald-500/30 bg-emerald-500/10 px-3 py-2.5 text-xs leading-5 text-emerald-700 dark:text-emerald-300">
          已使用你配置的公网基址，链接可以直接发给租客：
          <div class="font-mono break-all mt-1">{{ applyLinkBase }}</div>
          发出前建议用<span class="font-medium">手机流量</span>（别连 NAS 所在 Wi-Fi）打开一次，
          确认真能从外网访问。
        </div>
        <div v-else class="rounded-xl bg-muted/60 px-3 py-2.5 text-xs leading-5 text-muted-foreground">
          链接按当前访问地址生成：<span class="font-mono break-all">{{ applyLinkBase }}</span>。
          <template v-if="applyLinkViaGateway">
            你正用域名访问飞牛桌面，链接已自动改用该域名（端口换成应用端口）；
            发出前建议用<span class="font-medium">手机流量</span>打开一次，确认真能从外网访问。
          </template>
          <template v-else>若租客打不开，请到「系统配置 → 租客登记与单据 → 租客登记链接基址」填写租客能访问的公网地址。</template>
        </div>
        <!-- 登记二维码（issue #5 需求 2）：打印贴房门/公告栏，租客扫码即填。
             内容与上面的链接完全一致（同一 token、同一基址），扫出来的就是这条链接。 -->
        <div class="rounded-xl border border-border p-3">
          <div class="flex items-start justify-between gap-3">
            <div class="min-w-0">
              <div class="text-xs font-semibold text-foreground">登记二维码</div>
              <p class="text-[11px] text-muted-foreground leading-4 mt-1">
                打印出来贴到房门或公告栏，租客用手机一扫就能打开登记页。
                <span class="text-amber-600 dark:text-amber-300">与上面的链接内容一致，链接失效则二维码同时失效。</span>
              </p>
            </div>
            <img
              v-if="applyQrUrl"
              :src="applyQrUrl"
              alt="租客登记二维码"
              class="w-28 h-28 sm:w-32 sm:h-32 shrink-0 rounded-lg border border-border bg-white p-1"
            />
            <div v-else class="w-28 h-28 sm:w-32 sm:h-32 shrink-0 rounded-lg border border-dashed border-border flex items-center justify-center text-[11px] text-muted-foreground">
              {{ applyQrLoading ? '生成中…' : '暂无二维码' }}
            </div>
          </div>
          <div class="flex flex-wrap items-center gap-2 mt-2.5">
            <a
              v-if="applyQrUrl"
              :href="applyQrDownloadUrl"
              class="btn-ghost !py-1.5 !px-3 text-xs"
              download
            >⬇ 下载二维码图</a>
            <button
              class="btn-ghost !py-1.5 !px-3 text-xs"
              :disabled="applyQrLoading"
              @click="refreshApplyQr"
            >{{ applyQrLoading ? '生成中…' : '刷新二维码' }}</button>
            <span v-if="applyQrError" class="text-[11px] text-destructive">{{ applyQrError }}</span>
          </div>
        </div>

        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">登记链接</label>
          <div class="flex gap-2">
            <input :value="applyLink" readonly class="input-field !py-2 text-xs flex-1 min-w-0" @focus="($event.target as HTMLInputElement).select()" />
            <button class="btn-brand !py-2 shrink-0" @click="copyApplyLink">{{ copied ? '已复制 ✓' : '复制' }}</button>
          </div>
        </div>
        <p v-if="applyLinkError" class="text-sm text-destructive">{{ applyLinkError }}</p>
        <div class="flex items-center justify-between gap-3">
          <button class="text-xs text-muted-foreground hover:text-foreground underline" @click="regenerateApplyLink">重新生成（旧链接失效）</button>
          <button class="btn-ghost !py-2 !px-4 text-sm" @click="showApplyLink = false">关闭</button>
        </div>
      </div>
    </Modal>

    <!-- 批量导入弹窗 -->
    <!-- 批量导入：上传 → 预览核对（可改数据、逐行选新增/更新）→ 确定后逐条导入，弹窗不关 -->
    <!-- 房源详情：房间信息 + 房间照片 + 入住人身份资料（2026-10-13 粉丝反馈） -->
    <RoomDetailModal v-model="showDetail" :room="detailRoom" @photos-changed="load(page)" />

    <!-- 移动到共同台账：整簇数据 + 附件文件一起迁移 -->
    <RoomMoveModal v-model="showMove" :room="moveTarget" @moved="load(page)" />

    <!-- 房源登记链接（免登录，村委/中介场景）与待审房源队列 -->
    <RoomApplyLinkModal v-model="showRoomApplyLink" @update:modelValue="onRoomApplyLinkClosed" />
    <RoomApplicationsModal v-model="showRoomApplications" @changed="onRoomApplicationsChanged" />

    <ConfirmDialog
      v-model="confirmState.show"
      :title="confirmState.title || '删除房源'"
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
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import BatchResultModal from '../components/BatchResultModal.vue'
import FilterPanel from '../components/FilterPanel.vue'
import TagInput from '../components/TagInput.vue'
import Modal from '../components/Modal.vue'
import PageHeader from '../components/PageHeader.vue'
import ListActionBar from '../components/ListActionBar.vue'
import SelectionCheckbox from '../components/SelectionCheckbox.vue'
import TableActionColumn from '../components/TableActionColumn.vue'
import { useTableSelection } from '../composables/useTableSelection'
import { batchResultOf, useBatchAction } from '../composables/useBatchAction'
import Pagination from '../components/Pagination.vue'
import TableScroll from '../components/TableScroll.vue'
import TableColumnSettings from '../components/TableColumnSettings.vue'
import ExportFieldsButton from '../components/ExportFieldsButton.vue'
import RoomDetailModal from '../components/RoomDetailModal.vue'
import RoomCascadeFilters from '../components/RoomCascadeFilters.vue'
import { emptyRoomCascade, roomCascadeFilterCount, roomCascadeParams, type RoomCascadeValue } from '../utils/roomCascade'
import { amountInputStep, meterInputStep } from '../utils/meterDisplay'
import RoomApplyLinkModal from '../components/RoomApplyLinkModal.vue'
import RoomApplicationsModal from '../components/RoomApplicationsModal.vue'
import RoomMoveModal from '../components/RoomMoveModal.vue'
import RoomReceiptSettingsCard from '../components/RoomReceiptSettingsCard.vue'
import { useLedgerStore } from '../stores/ledger'
import { toast } from '../utils/toast'
import { formatDateTime } from '../utils/datetime'
import { useResizableColumns } from '../composables/useResizableColumns'
import { resolveApplyLinkScope } from '../utils/net'
import { getPublicConfigs } from '../api/config'
import { parseReferralSettings, referralAmount, roomReferralText, type ReferralMode, type ReferralSettings } from '../utils/referral'
import {
  defaultBilling, fetchBillingDefaults, globalBillingText, numText, roomBillingSummary,
  type BillingDefaults,
} from '../utils/billing'
import {
  archiveRoom, batchArchiveRooms, batchDeleteRooms, batchRestoreRooms, createRoom, deleteRoom, exportRooms as exportRoomsApi, fetchRoomApplyQRCodeBlob, fmtMoney, restoreRoom,
  getAllRooms, getRoomApplyLink, roomApplyQRCodeDownloadUrl,
  getRoomApplications, getRooms, updateRoom,
  type HouseType, type Room, type RoomApplyLink, type RoomView, type SortOrder,
} from '../api/rental'

const route = useRoute()
const router = useRouter()
const ledgerStore = useLedgerStore()
function formatAuditTime(s?: string): string {
  return s ? formatDateTime(s, '—') : '—'
}
const rooms = ref<RoomView[]>([])
// 列表勾选（2026-12-10 用户要求所有数据列表都支持勾选）：跨页保留，导出/批量操作按勾选取。
const { selectedIds, selectedCount, allPageSelected, somePageSelected, isSelected, toggle, toggleAllPage, clear: clearSelection } = useTableSelection(rooms)
const allRooms = ref<RoomView[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 20
const loading = ref(false)
const sortKey = ref('')
const sortOrder = ref<SortOrder>('asc')
const roomColumns = [
  { key: 'location', label: '位置', defaultWidth: 220, minWidth: 150 },
  { key: 'building', label: '楼栋', defaultWidth: 100, minWidth: 80 },
  { key: 'unit', label: '单元', defaultWidth: 100, minWidth: 80 },
  { key: 'floor', label: '楼层', defaultWidth: 90, minWidth: 70 },
  { key: 'rent', label: '月租金', defaultWidth: 120, minWidth: 95 },
  { key: 'sanitation', label: '卫生费', defaultWidth: 120, minWidth: 100 },
  { key: 'management', label: '管理/物业费', defaultWidth: 160, minWidth: 130 },
  { key: 'price', label: '电/燃气单价', defaultWidth: 220, minWidth: 160 },
  { key: 'meters', label: '抄表底数', defaultWidth: 200, minWidth: 150 },
  { key: 'billing', label: '计费与缴费', defaultWidth: 220, minWidth: 160 },
  { key: 'tenants', label: '在租租户', defaultWidth: 160, minWidth: 120 },
  { key: 'created_at', label: '创建时间', defaultWidth: 170, minWidth: 150, defaultVisible: false },
  { key: 'updated_at', label: '更新时间', defaultWidth: 170, minWidth: 150, defaultVisible: false },
  { key: 'operation', label: '操作', defaultWidth: 300, minWidth: 240, hideable: false },
]
const { widths, startResize, resizeKeydown, resetColumn, resetWidths, tableStyle, isVisible, toggleColumn, resetColumns, stickyAction, toggleStickyAction, tableRef } = useResizableColumns('rooms', roomColumns, { actionColumnKey: 'operation' })
const visibleRoomColumns = computed(() => roomColumns.filter((column) => isVisible(column.key)))
const visibleRoomColumnKeys = computed(() => visibleRoomColumns.value.map((column) => column.key))
const keyword = ref('')
const status = ref('')
const cascade = ref<RoomCascadeValue>(emptyRoomCascade())
const filterCommunity = computed(() => cascade.value.community)
const filterBuilding = computed(() => cascade.value.building)
const filterRoomId = computed(() => cascade.value.roomId)
const filterTag = ref('')
const filterHouseType = ref<'' | HouseType>('')
watch(cascade, () => load(1), { deep: true })
// 标签筛选候选与表单建议（同源：全部房源的已用标签）
const tagFilterOptions = computed(() => [...new Set(allRooms.value.flatMap((r) => r.tags ?? []))].sort())
  const tagSuggestions = tagFilterOptions

  function houseTypeOf(r: Pick<RoomView, 'house_type' | 'building' | 'unit' | 'floor'>): HouseType {
    if (r.house_type === 'estate' || r.house_type === 'rural') return r.house_type
    return !r.building && !r.unit && !r.floor ? 'rural' : 'estate'
  }

  function houseTypeLabel(style: HouseType): string {
    return style === 'rural' ? '自建房 / 民房' : '小区住宅'
  }

// 手机端筛选摘要行与非默认条件数（徽标）
const roomsFilterSummary = computed(() =>
  [
    keyword.value ? `“${keyword.value}”` : '未搜索',
    filterHouseType.value ? houseTypeLabel(filterHouseType.value) : '全部类型',
    filterCommunity.value || '全部区域',
    filterBuilding.value || '全部楼栋',
    cascade.value.unit || '全部单元',
    cascade.value.floor || '全部楼层',
    filterRoomId.value ? (allRooms.value.find((room) => room.id === filterRoomId.value)?.room_no || '指定房源') : '全部房源',
    filterTag.value ? `#${filterTag.value}` : '全部标签',
    status.value === 'occupied' ? '在租' : status.value === 'vacant' ? '空闲' : status.value === 'archived' ? '已归档' : '全部状态',
  ].join(' · '),
)
const roomsFilterCount = computed(() => (keyword.value ? 1 : 0) + (filterHouseType.value ? 1 : 0) + roomCascadeFilterCount(cascade.value) + (filterTag.value ? 1 : 0) + (status.value ? 1 : 0))

const filterRef = ref<InstanceType<typeof FilterPanel> | null>(null)

function applyFilters() {
  clearSelection()
  load(1)
  filterRef.value?.collapse()
}

function resetFilters() {
  clearSelection()
  const cascadeChanged = roomCascadeFilterCount(cascade.value) > 0
  keyword.value = ''
  filterHouseType.value = ''
  filterTag.value = ''
  status.value = ''
  cascade.value = emptyRoomCascade()
  if (Object.keys(route.query).length > 0) {
    void router.replace({ query: {} })
  } else if (!cascadeChanged) {
    load(1)
  }
  filterRef.value?.collapse()
}

// 支持从首页总览带筛选进入（如「在租 / 空闲」卡片、房源总数卡片）
function applyRouteQuery() {
  const q = route.query
  const s = typeof q.status === 'string' ? q.status : ''
  status.value = ['occupied', 'vacant', 'archived'].includes(s) ? s : ''
  keyword.value = typeof q.keyword === 'string' ? q.keyword : ''
}

// 同一页面内通过菜单回到 /admin/rooms（无 query）时清掉上一条首页带来的筛选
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

const showModal = ref(false)
const editing = ref<RoomView | null>(null)
const saving = ref(false)
const formError = ref('')
const form = ref<Partial<Room>>({})

// 房源类型：小区住宅 / 自建房·民房。位置字段始终显示且选填，房号必填。
// 新数据以 house_type 为准；旧数据没有该字段时按楼栋/单元/楼层是否全空推断。
const houseType = ref<'estate' | 'rural'>('estate')

function setHouseType(s: 'estate' | 'rural') {
  houseType.value = s
  if (form.value) form.value.house_type = s
}

// 全局默认（偏好设置 → 租房设置）：单价与"随租户"计费设置的提示文案
const billingDefaults = ref<BillingDefaults>({ ...defaultBilling })

// 表种启停（2026-10-30 粉丝反馈「用不到的功能能不能关掉（电表 燃气表）」）：
// 关掉的表在房源表单与列表单价列里都不出现。
const waterEnabled = computed(() => billingDefaults.value.waterEnabled)
const elecEnabled = computed(() => billingDefaults.value.elecEnabled)
const gasEnabled = computed(() => billingDefaults.value.gasEnabled)

// 单价列文案：电/燃气取房源覆盖价，未覆盖时用全局默认价，都带单位。
// 峰谷分时房按「峰/谷」两个价展示；关掉的表种不列（只用电表或只用燃气表的
// 房东不该看到另一项）。
// 抄表底数（首次开账前的表读数）：水/电/燃气三表 + 峰谷分时房的峰谷底数。
// 表单里填了这些值，列表此前看不到（2026-12-10 用户反馈「水的信息列表没有」）。
function meterBaseText(r: RoomView): string {
  const parts: string[] = []
  if (waterEnabled.value) parts.push(`水 ${numText(r.initial_water || 0)}`)
  parts.push(`电 ${numText(r.initial_elec || 0)}`, `燃气 ${numText(r.initial_gas || 0)}`)
  if (r.elec_tou) {
    parts.push(`峰 ${numText(r.initial_elec_peak || 0)}/谷 ${numText(r.initial_elec_valley || 0)}`)
  }
  return parts.join(' · ')
}

function priceText(r: RoomView): string {
  const parts: string[] = []
  if (elecEnabled.value) {
    if (r.elec_tou) {
      const peak = (r.elec_peak_price || 0) > 0 ? r.elec_peak_price : billingDefaults.value.elecPeakPrice
      const valley = (r.elec_valley_price || 0) > 0 ? r.elec_valley_price : billingDefaults.value.elecValleyPrice
      parts.push(`电峰谷 ${numText(peak)}/${numText(valley)} 元/度`)
    } else {
      const elec = (r.elec_price || 0) > 0 ? r.elec_price : billingDefaults.value.elecPrice
      parts.push(`电 ${numText(elec)} 元/度`)
    }
  }
  if (gasEnabled.value) {
    const gas = (r.gas_price || 0) > 0 ? r.gas_price : billingDefaults.value.gasPrice
    parts.push(`燃气 ${numText(gas)} 元/方`)
  }
  return parts.length ? parts.join(' / ') : '—'
}

function openCreate() {
  editing.value = null
  houseType.value = 'estate'
  form.value = {
    house_type: 'estate',
    community: '', room_no: '', building: '', unit: '', floor: '',
    default_rent: 0, default_sanitation_fee: 0, default_management_fee: 0,
    elec_price: 0, gas_price: 0,
    elec_tou: false, elec_peak_price: 0, elec_valley_price: 0,
    initial_elec_peak: 0, initial_elec_valley: 0,
    initial_water: 0, initial_elec: 0, initial_gas: 0,
    address: '', area_size: 0,
    tags: [],
    notes: '',
  }
  formError.value = ''
  showModal.value = true
}

// 表单标签的 v-model 桥：form.tags 在 Partial<Room> 里可缺省，TagInput 需要确定的数组
const formTags = computed<string[]>({
  get: () => form.value.tags ?? [],
  set: (v) => { form.value.tags = v },
})

// 登记链接：每间房一个 token，链接发给租客自助提交入住信息。
//
// 链接由服务端拼（含基址）：飞牛统一网关路径会先校验 NAS 登录态，租客没有 NAS
// 账号，打开只会看到纯文本 "invalid token"，所以网关域上的链接必须换成应用直连
// 地址。前端只负责展示与复制，不再自己拼 origin（2026-10-12 粉丝反馈）。
const showApplyLink = ref(false)
const applyRoom = ref<RoomView | null>(null)
const applyToken = ref('')
const applyLinkValue = ref('')
const applyLinkBase = ref('')
const applyLinkViaGateway = ref(false)
const applyLinkConfigured = ref(false)
// 房东有没有开 AI 识别（后台开关 + 已配 Key）：没开时弹窗说明不提「AI 自动识别」
const applyLinkAiOcr = ref(false)
// 这条登记链接的可用范围，决定弹窗给什么提示（2026-10-13 房东反馈后收敛）：
// 误填网关地址 / 内网地址 / 公网基址 / 自动推导，四种分别提示（判定见 utils/net.ts）。
const applyLinkScope = computed(() =>
  resolveApplyLinkScope(applyLinkBase.value, {
    configured: applyLinkConfigured.value,
    viaGateway: applyLinkViaGateway.value,
    currentUrl: location.href,
  }),
)
// 登记二维码（issue #5 需求 2）：后端生成 PNG，这里只负责取 blob 显示与下载。
// 用 blob URL 而不是直接 <img src="/api/...">：接口要带 Authorization 头，
// <img> 直接请求带不上 token，只会拿到 401。
const applyQrUrl = ref('')
const applyQrLoading = ref(false)
const applyQrError = ref('')
// 下载地址必须带 ledger_id（与其它下载类接口同口径），且要走带 download=1 的形态。
const applyQrDownloadUrl = computed(() =>
  applyRoom.value ? roomApplyQRCodeDownloadUrl(applyRoom.value.id) : '#',
)

/** 换掉当前 blob URL 时先释放，避免连续刷新/关弹窗后内存里的旧图一直挂着。 */
function revokeApplyQr() {
  if (applyQrUrl.value) {
    URL.revokeObjectURL(applyQrUrl.value)
    applyQrUrl.value = ''
  }
}

// regenerate=true 时让服务端换新 token（二维码与链接一起失效，与「重新生成」一致）。
async function loadApplyQr(regenerate = false) {
  if (!applyRoom.value) return
  applyQrLoading.value = true
  applyQrError.value = ''
  try {
    const blob = await fetchRoomApplyQRCodeBlob(applyRoom.value.id, regenerate)
    revokeApplyQr()
    applyQrUrl.value = URL.createObjectURL(blob)
  } catch {
    revokeApplyQr()
    applyQrError.value = '二维码生成失败，请重试'
  } finally {
    applyQrLoading.value = false
  }
}

/** 「刷新二维码」按钮：不动 token，只重新取图（图本身不会变，用于生成失败后重试）。 */
async function refreshApplyQr() {
  await loadApplyQr(false)
}

const applyLinkError = ref('')
const copied = ref(false)
// 服务端没给 link（老后端）时兜底：origin + 应用基址。
const applyLink = computed(() =>
  applyLinkValue.value ||
  new URL(`${import.meta.env.BASE_URL}apply/${applyToken.value}`, location.origin).toString(),
)

function setApplyLink(data?: RoomApplyLink) {
  applyToken.value = data?.token ?? ''
  applyLinkValue.value = data?.link ?? ''
  applyLinkBase.value = data?.base ?? ''
  applyLinkViaGateway.value = data?.via_gateway ?? false
  applyLinkConfigured.value = data?.configured ?? false
  applyLinkAiOcr.value = data?.ai_ocr === true
}

async function openApplyLink(r: RoomView) {
  applyRoom.value = r
  applyLinkError.value = ''
  copied.value = false
  showApplyLink.value = true
  try {
    const res = await getRoomApplyLink(r.id)
    if (res.data?.code === 0) setApplyLink(res.data.data)
    else applyLinkError.value = res.data?.message || '生成登记链接失败'
  } catch {
    applyLinkError.value = '生成登记链接失败，请重试'
  }
  // 链接拿到后再取二维码：两者必须同 token，顺序反了会先印出旧码。
  await loadApplyQr(false)
}

async function regenerateApplyLink() {
  if (!applyRoom.value) return
  applyLinkError.value = ''
  copied.value = false
  try {
    const res = await getRoomApplyLink(applyRoom.value.id, true)
    if (res.data?.code === 0) {
      setApplyLink(res.data.data)
      toast('已重新生成，旧链接与旧二维码均已失效')
      await loadApplyQr(true)
    } else {
      applyLinkError.value = res.data?.message || '重新生成失败'
    }
  } catch {
    applyLinkError.value = '重新生成失败，请重试'
  }
}

// 弹窗关闭即释放 blob（否则每开一次就泄漏一张图的 URL）。
watch(showApplyLink, (open) => {
  if (!open) revokeApplyQr()
})

async function copyApplyLink() {
  try {
    await navigator.clipboard.writeText(applyLink.value)
    copied.value = true
    setTimeout(() => { copied.value = false }, 2000)
  } catch {
    // 剪贴板权限被拒（HTTP 部署下常见）：退化为选中文本让用户手动复制
    applyLinkError.value = '复制失败，请长按/选中文本手动复制'
  }
}

// 位置描述：区域 楼栋 单元 N层（空值跳过）
function locationText(r: RoomView): string {
  const parts = [r.community, r.building, r.unit, r.floor ? r.floor + '层' : '']
  const text = parts.filter(Boolean).join(' ')
  return text || '—'
}

// datalist 候选：从全部房源中提取已用过的位置值
const communityOptions = computed(() => [...new Set(allRooms.value.map((r) => r.community).filter(Boolean))])
const buildingOptions = computed(() => [...new Set(allRooms.value.map((r) => r.building).filter(Boolean))])
const unitOptions = computed(() => [...new Set(allRooms.value.map((r) => r.unit).filter(Boolean))])
const floorOptions = computed(() => [...new Set(allRooms.value.map((r) => r.floor).filter(Boolean))])

async function loadAllRooms() {
  // 跨页拉全：服务端 pageSize 硬上限 100，写死 100 会让第 101 间房以后的区域
  // 从筛选下拉里消失（2026-10-11 审计）。
  allRooms.value = await getAllRooms()
}

// 房源详情弹窗：吃列表行数据（含 billing/current_tenants），照片与入住人资料
// 由弹窗内部按各自模块权限去拉。
const showDetail = ref(false)
const detailRoom = ref<RoomView | null>(null)

function openDetail(r: RoomView) {
  detailRoom.value = r
  showDetail.value = true
}

// ---------- 介绍费（可选功能，按平台策略） ----------
// 平台策略走公开配置（服务端已标 Public）：off 不显示该区块；min 必须填且不低于最低值；
// free 选填。折算金额只做即时提示，落库判定以服务端为准。
const referral = ref<ReferralSettings>({ policy: 'free', min: 200 })
const REFERRAL_MODES: { value: '' | 'fixed' | 'percent'; label: string }[] = [
  { value: '', label: '不提供' },
  { value: 'fixed', label: '固定金额' },
  { value: 'percent', label: '月租金百分比' },
]

const referralRuleText = computed(() => {
  if (referral.value.policy === 'min') return `平台规定最低 ${referral.value.min} 元`
  return '自愿填写，多少都行'
})

const formReferralAmount = computed(() =>
  referralAmount((form.value.referral_mode || '') as ReferralMode, Number(form.value.referral_value) || 0, Number(form.value.default_rent) || 0),
)

function setReferralMode(mode: '' | 'fixed' | 'percent') {
  form.value.referral_mode = mode
  if (mode === '') form.value.referral_value = 0
}

async function loadReferralSettings() {
  try {
    const res = await getPublicConfigs()
    if (res.data?.code === 0) referral.value = parseReferralSettings(res.data.data)
  } catch {
    // 读不到配置时按默认（free）显示，保存仍由服务端判定
  }
}

// 房源登记链接与待审队列（村委/中介场景）
const showRoomApplyLink = ref(false)
const showRoomApplications = ref(false)
const roomApplyPending = ref(0)

async function loadRoomApplyPending() {
  if (!ledgerStore.canView('rooms')) return
  try {
    const res = await getRoomApplications({ status: 'pending' })
    roomApplyPending.value = res.data?.code === 0 ? (res.data.data?.length ?? 0) : 0
  } catch {
    roomApplyPending.value = 0
  }
}

function onRoomApplyLinkClosed() {
  // 关掉链接弹窗后刷新角标：期间可能有人正好提交了
  void loadRoomApplyPending()
}

function onRoomApplicationsChanged() {
  void loadRoomApplyPending()
  void load(page.value)
}

// 移动到别的共同台账：入口只在源台账有房源完全档时显示（后端同口径）
const showMove = ref(false)
const moveTarget = ref<RoomView | null>(null)

function openMove(r: RoomView) {
  moveTarget.value = r
  showMove.value = true
}

function openEdit(r: RoomView) {
  editing.value = r
  form.value = { ...r }
  // 新数据按 house_type 回显；旧数据没有字段时沿用楼栋/单元/楼层推断规则。
  houseType.value = houseTypeOf(r)
  form.value.house_type = houseType.value
  formError.value = ''
  showModal.value = true
}

async function load(p = page.value) {
  loading.value = true
  try {
    const res = await getRooms({
      page: p, pageSize, keyword: keyword.value, status: status.value,
      house_type: filterHouseType.value || undefined,
      ...roomCascadeParams(cascade.value),
      tag: filterTag.value || undefined,
      sort: sortKey.value || undefined,
      order: sortKey.value ? sortOrder.value : undefined,
    })
    if (res.data?.code === 0) {
      rooms.value = res.data.data.items || []
      total.value = res.data.data.total || 0
      page.value = p
    }
  } finally {
    loading.value = false
  }
}

// 导出房源：勾选了行就只导勾选的（与租户页同一口径），未勾选按筛选导全部。
function exportRooms(fields?: string[]) {
  exportRoomsApi({
    keyword: keyword.value || undefined,
    status: status.value || undefined,
    house_type: filterHouseType.value || undefined,
    tag: filterTag.value || undefined,
    ...roomCascadeParams(cascade.value),
    ids: selectedIds.value.length ? selectedIds.value.join(',') : undefined,
    fields: fields?.length ? fields : undefined,
  })
}

async function save() {
  if (!form.value.room_no?.trim()) {
    formError.value = '房号不能为空'
    return
  }
  saving.value = true
  formError.value = ''
  try {
    // 水费与缴费设置在租户上，房源只提交位置、默认费用、电/燃气单价与抄表底数。
    const payload: Partial<Room> = {
      house_type: houseType.value,
      community: form.value.community,
      room_no: form.value.room_no,
      building: form.value.building,
      unit: form.value.unit,
      floor: form.value.floor,
      default_rent: Number(form.value.default_rent) || 0,
      default_sanitation_fee: Number(form.value.default_sanitation_fee) || 0,
      default_management_fee: Number(form.value.default_management_fee) || 0,
      elec_price: Number(form.value.elec_price) || 0,
      gas_price: Number(form.value.gas_price) || 0,
      elec_tou: !!form.value.elec_tou,
      elec_peak_price: Number(form.value.elec_peak_price) || 0,
      elec_valley_price: Number(form.value.elec_valley_price) || 0,
      initial_water: Number(form.value.initial_water) || 0,
      initial_elec: Number(form.value.initial_elec) || 0,
      initial_gas: Number(form.value.initial_gas) || 0,
      initial_elec_peak: Number(form.value.initial_elec_peak) || 0,
      initial_elec_valley: Number(form.value.initial_elec_valley) || 0,
      // 定位地址与面积（2026-10-20）：地址截到 200 字（与后端上限一致），
      // 面积 0 = 未填，负数按 0 处理（后端同样会拒，前端先兜一层）
      address: (form.value.address || '').trim().slice(0, 200),
      area_size: Math.max(0, Number(form.value.area_size) || 0),
      tags: form.value.tags ?? [],
      notes: form.value.notes,
      landlord_name: (form.value.landlord_name || '').trim(),
      landlord_phone: (form.value.landlord_phone || '').trim(),
      // 介绍费：方式 + 取值（平台策略由服务端判定，off 时会被忽略）
      referral_mode: (form.value.referral_mode || '') as '' | 'fixed' | 'percent',
      referral_value: Number(form.value.referral_value) || 0,
    }
    const res = editing.value
      ? await updateRoom(editing.value.id, payload)
      : await createRoom(payload)
    if (res.data?.code === 0) {
      showModal.value = false
      await loadAllRooms()
      await load(editing.value ? page.value : 1)
    } else {
      formError.value = res.data?.message || '保存失败'
    }
  } catch (err: any) {
    formError.value = err.response?.data?.message || '保存失败，请重试'
  } finally {
    saving.value = false
  }
}

const confirmState = ref({ show: false, title: '', message: '', action: null as null | (() => Promise<void>) })

// 批量导入：选文件 → 上传 → 展示新建/更新/失败与错误行明细
// 批量导入改由 /admin/import/* 独立页面承载（2026-12-14 用户反馈弹窗显示不全），
// 返回列表时页面重挂载、自动刷新。


function remove(r: RoomView) {
  if (r.has_bills) {
    // 有账单的房源不能硬删（历史收款是资金事实），改走归档
    archive(r)
    return
  }
  confirmState.value = {
    show: true,
    title: '删除房源',
    message: `确定删除房源 ${r.room_no}？`,
    action: async () => {
      const res = await deleteRoom(r.id)
      if (res.data?.code !== 0) {
        toast(res.data?.message || '删除失败', 'error')
        return
      }
      toast('已删除')
      await load(page.value)
      await loadAllRooms()
    },
  }
}

// 2026-12-15 粉丝反馈：开过单的房源删不掉，越积越多。有历史账单的不能硬删
// （收款流水/账单是资金证据），改为归档——默认列表、下拉里都隐藏，数据原样
// 保留，状态筛选「已归档」里随时能找回来点恢复。
function archive(r: RoomView) {
  confirmState.value = {
    show: true,
    title: '归档房源',
    message: `确定归档房源 ${r.room_no}？归档后默认列表和下拉都看不到它，历史账单、收款与抄表记录全部保留；在状态筛选里选「已归档」可随时恢复。`,
    action: async () => {
      const res = await archiveRoom(r.id)
      if (res.data?.code !== 0) {
        toast(res.data?.message || '归档失败', 'error')
        return
      }
      toast('已归档，历史账单与收款记录已保留')
      await load(page.value)
      await loadAllRooms()
    },
  }
}

function restore(r: RoomView) {
  confirmState.value = {
    show: true,
    title: '恢复房源',
    message: `恢复房源 ${r.room_no} 到正常列表？`,
    action: async () => {
      const res = await restoreRoom(r.id)
      if (res.data?.code !== 0) {
        toast(res.data?.message || '恢复失败', 'error')
        return
      }
      toast('已恢复')
      await load(page.value)
      await loadAllRooms()
    },
  }
}

// ---------- 批量操作（2026-12-25 用户需求）：勾选多套一次删除 / 归档 / 恢复 ----------
// 每一步都走后端逐间校验：能处理的处理，不能处理的由结果弹窗列出名称与原因。
const { confirm: batchConfirm, result: batchResult, running: batchRunning, execute: runBatch, confirmRun: confirmBatch } = useBatchAction()

async function reloadAfterRoomBatch() {
  clearSelection()
  await load(page.value)
  await loadAllRooms()
}

function batchDeleteSelected() {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  runBatch({
    title: '批量删除房源结果',
    action: '删除',
    unit: '套',
    confirmMessage: `确定删除选中的 ${ids.length} 套房源？仍有在租租户、存在账单记录或历史押金/结算记录的房源不会删除，将跳过并在结果里说明原因。`,
    danger: true,
    run: async () => batchResultOf(await batchDeleteRooms(ids)),
    onDone: reloadAfterRoomBatch,
  })
}

function batchArchiveSelected() {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  runBatch({
    title: '批量归档房源结果',
    action: '归档',
    unit: '套',
    confirmTitle: '批量归档房源',
    confirmText: '确定归档',
    confirmMessage: `确定归档选中的 ${ids.length} 套房源？归档后默认列表和下拉都不显示，历史账单、收款与抄表记录全部保留；仍有在租租户的房源会跳过并说明原因。`,
    danger: false,
    run: async () => batchResultOf(await batchArchiveRooms(ids)),
    onDone: reloadAfterRoomBatch,
  })
}

function batchRestoreSelected() {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  runBatch({
    title: '批量恢复房源结果',
    action: '恢复',
    unit: '套',
    confirmTitle: '批量恢复房源',
    confirmText: '确定恢复',
    confirmMessage: `确定恢复选中的 ${ids.length} 套房源到正常列表？同小区、同楼栋、同单元同房号已有其他房源的会跳过并说明原因。`,
    danger: false,
    run: async () => batchResultOf(await batchRestoreRooms(ids)),
    onDone: reloadAfterRoomBatch,
  })
}

onMounted(async () => {
  applyRouteQuery()
  billingDefaults.value = await fetchBillingDefaults()
  loadAllRooms()
  load(1)
  // 待审房源角标：村民随时可能通过免登录链接提交，进页面就查一次
  void loadRoomApplyPending()
  void loadReferralSettings()
})
</script>
