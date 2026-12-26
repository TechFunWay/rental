<template>
  <Modal :model-value="modelValue" title="抄表开票" @update:model-value="emit('update:modelValue', $event)">
    <form class="space-y-4" novalidate @submit.prevent="saveReading">
      <!-- 独立表单：自选账期 + 全部在租房间，未建账的保存时自动生成 -->
      <div class="grid grid-cols-2 gap-3">
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">账期</label>
          <DateField v-model="readingPeriod" type="month" @change="onPeriodChange" />
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">房间（在租）</label>
          <select
            :value="currentCandidateValue"
            class="input-field"
            :disabled="readingLoading || readingCandidates.length === 0"
            @change="onReadingPick($event)"
          >
            <option v-if="readingCandidates.length === 0" :value="0" disabled>暂无在租房间</option>
            <!--
              value 必须带类型前缀（bill:5 / room:5）：原先是 `c.bill?.id ?? c.room.id`，
              把「账单 id」和「房间 id」塞进了同一个数值空间。两者是各自递增的两套 ID，
              必然重叠——比如账单 5 属于 12 号房，而 5 号房还没建账，两项 value 都是 5。
              用户选「5 号房」时 onReadingPick 会先按账单 id 命中 12 号房的账单，
              于是带出**别的房间**的租户与费用（粉丝报的正是这个现象）。
              加前缀后两种取值不可能相等，配对不再有歧义。
            -->
            <option v-for="c in readingCandidates" :key="c.bill?.id ?? c.room.id" :value="candidateValue(c)">
              {{ c.bill ? '✓ ' : '' }}{{ c.room.room_no }} · {{ c.bill?.tenant_name || c.room.current_tenants?.map((t) => t.name).join('、') || '—' }}
            </option>
          </select>
        </div>
        <div v-if="meterReadAtLoaded">
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">抄表时间</label>
          <DateField v-model="readingReadAt" type="date" :max="todayDate()" />
          <p class="mt-1 text-[11px] text-muted-foreground">默认今天，可改回实际抄表日期。</p>
        </div>
      </div>
      <div v-if="readingForm" class="grid grid-cols-1 sm:grid-cols-3 gap-2">
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">覆盖起始日</label>
          <input v-model="readingForm.coverage_start" :type="(readingForm.coverage_start || '').length === 10 ? 'date' : 'text'" class="input-field tabular-nums" placeholder="YYYY-MM-DD 或 YYYY-MM" :disabled="(readingForm.paid_amount || 0) > 0.005" @change="onBillingBasisChange" />
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">覆盖截止日</label>
          <input v-model="readingForm.coverage_end" :type="(readingForm.coverage_end || '').length === 10 ? 'date' : 'text'" class="input-field tabular-nums" placeholder="YYYY-MM-DD 或 YYYY-MM" :disabled="(readingForm.paid_amount || 0) > 0.005" @change="onBillingBasisChange" />
        </div>
        <div>
          <label class="text-xs font-semibold text-muted-foreground block mb-1.5">计费方式</label>
          <select v-model="readingForm.calculation_mode" class="input-field" @change="onBillingBasisChange">
            <option value="auto">自动（默认）</option>
            <option value="daily_actual">按实际天数</option>
            <option value="daily_30">按固定 30 天</option>
            <option value="manual">手工金额</option>
          </select>
        </div>
      </div>
      <p v-if="readingForm && (readingForm.paid_amount || 0) > 0.005" class="text-[11px] text-amber-600 dark:text-amber-300 bg-amber-500/10 rounded-lg px-2.5 py-2">
        已收款账单不能修改覆盖区间。
      </p>
      <div v-if="readingCandidates.length" class="text-xs text-muted-foreground">
        本轮已抄 <strong class="text-foreground tabular-nums">{{ sessionDone.size }}</strong> / {{ readingCandidates.length }} 间，保存后自动跳下一间本轮未抄的。
      </div>
      <p class="text-xs text-muted-foreground bg-muted/60 rounded-lg px-3 py-2">
        水/电/燃气每月抄；租金等固定费按缴费周期在到期月一次收。
        <template v-if="cycleSkippedCount">
          另有 {{ cycleSkippedCount }} 间房开了「整单按缴费周期出账」，本账期不是它们的缴费周期，已从名单里略过（到周期月再抄）。
        </template>
        <template v-else>所有在租房间都在名单里。</template>
      </p>

      <div v-if="readingLoading" class="py-8 text-center text-sm text-muted-foreground">加载中…</div>

      <!-- 候选为空有两种原因，文案必须分开说：真的没有在租房间，还是全都
           因为「整单按缴费周期出账」本月不该抄（2026-12-01 粉丝反馈）。
           混成一句「没有在租房间」会让人以为房间丢了。 -->
      <div v-else-if="readingCandidates.length === 0" class="py-6 text-center space-y-1">
        <template v-if="cycleSkippedCount > 0">
          <p class="text-sm text-muted-foreground">本账期没有要抄的房间。</p>
          <p class="text-[11px] text-muted-foreground">换到它们的周期月（如季付的 1/4/7/10 月）再抄，或到租户管理里关掉「整单按缴费周期出账」。</p>
        </template>
        <p v-else class="text-sm text-muted-foreground">没有在租房间。请先到「房源管理」添加房源并登记租户。</p>
      </div>

      <template v-else-if="readingForm">
        <div class="rounded-xl border border-border p-2.5 sm:p-3.5 space-y-2 sm:space-y-3">
          <p class="text-xs font-semibold text-muted-foreground">录入本月读数（上月读数自动带入）</p>
          <!-- 水费：包月房不抄表，只核对包月金额；台账关掉水表时整块不出现 -->
          <div v-if="readingForm && waterEnabled" class="rounded-lg bg-muted/60 px-2.5 py-2">
            <div class="flex items-center justify-between mb-1 gap-2">
              <span class="text-sm font-medium text-foreground flex items-center gap-2">
                水费
                <span class="text-[11px] px-1.5 py-0.5 rounded-md" :class="readingForm.water_mode === 'monthly' ? 'bg-brand-500/10 text-brand-600 dark:text-brand-300' : 'bg-muted text-muted-foreground'">
                  {{ readingForm.water_mode === 'monthly' ? '包月' : '按吨' }}
                </span>
              </span>
              <span class="text-[11px] tabular-nums text-muted-foreground">
                费用 <strong class="text-foreground">{{ fmtMoney(feeExcluded('water') ? 0 : waterPreview(readingForm)) }}</strong> 元
              </span>
            </div>
            <p v-if="feeExcluded('water')" class="text-[11px] text-muted-foreground mb-1">
              {{ feeDisabledByLedger('water') ? '「水费」已在收费项目里停用' : '本租户不参与水费收费' }}，出账费用为 0（读数仍会记录）。
            </p>
            <label v-if="readingForm.water_mode === 'monthly'" class="block">
              <span class="text-[11px] text-muted-foreground block sm:hidden">包月金额（元/月）</span>
              <span class="hidden text-[11px] text-muted-foreground">包月金额（元/月），不抄表</span>
              <input v-model.number="readingForm.water_price" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" @input="markEdited" />
            </label>
            <div v-else class="grid grid-cols-2 sm:grid-cols-3 gap-1.5 sm:gap-2 items-end">
              <div class="hidden sm:block">
                <span class="text-[11px] text-muted-foreground block">上月读数（吨）</span>
                <div class="input-field !px-2 !py-1.5 text-right bg-muted/80 text-muted-foreground tabular-nums">{{ formatMeterNumber(readingForm.water_last, 'water') }}</div>
              </div>
              <label class="block">
                <span class="text-[11px] text-muted-foreground block sm:hidden">本月（吨，上月 {{ formatMeterNumber(readingForm.water_last, 'water') }}）</span>
                <span class="hidden text-[11px] text-muted-foreground">本月读数（吨）*</span>
                <input v-model.number="readingForm.water_now" type="number" :step="meterInputStep('water')" class="input-field !px-2 !py-1.5 text-right" />
              </label>
              <label class="block">
                <span class="text-[11px] text-muted-foreground">单价（元/吨）</span>
                <input v-model.number="readingForm.water_price" type="number" :step="amountInputStep()" class="input-field !px-2 !py-1.5 text-right" @input="markEdited" />
              </label>
            </div>
            <!-- 表盘照片：按「房间 + 账期」归属，与读数分开存（照片是现场凭证，
                 开票前后都能补拍；包月水不抄表就不显示水表照片入口） -->
            <div v-if="readingForm.water_mode !== 'monthly'" class="mt-1.5">
              <MeterPhotoPicker
                :room-id="readingForm.room_id"
                :period="readingForm.period"
                meter="water"
                label="水表"
                :can-edit="canEditMeterPhotos"
              />
            </div>
          </div>
          <!-- 电费：普通房单一读数；峰谷分时房分峰/谷两路录入，各自计价 -->
          <div v-if="readingForm?.elec_tou" class="rounded-lg bg-muted/60 px-2.5 py-2">
            <div class="flex items-center justify-between mb-1 gap-2">
              <span class="text-sm font-medium text-foreground flex items-center gap-2">
                电费
                <span class="text-[11px] px-1.5 py-0.5 rounded-md bg-brand-500/10 text-brand-600 dark:text-brand-300">峰谷</span>
              </span>
              <span class="text-[11px] tabular-nums text-muted-foreground">
                费用 <strong class="text-foreground">{{ fmtMoney(feeExcluded('elec') ? 0 : elecPreview(readingForm)) }}</strong> 元
              </span>
            </div>
            <p v-if="feeExcluded('elec')" class="text-[11px] text-muted-foreground mb-1">
              {{ feeDisabledByLedger('elec') ? '「电费」已在收费项目里停用' : '本租户不参与电费收费' }}，出账费用为 0（读数仍会记录）。
            </p>
            <div class="space-y-1.5">
              <div class="grid grid-cols-2 sm:grid-cols-3 gap-1.5 sm:gap-2 items-end">
                <div class="hidden sm:block">
                  <span class="text-[11px] text-muted-foreground block">上月峰（度）</span>
                  <div class="input-field !px-2 !py-1.5 text-right bg-muted/80 text-muted-foreground tabular-nums">{{ formatMeterNumber(readingForm.elec_peak_last, 'elec') }}</div>
                </div>
                <label class="block">
                  <span class="text-[11px] text-muted-foreground block sm:hidden">本月峰（度，上月 {{ formatMeterNumber(readingForm.elec_peak_last, 'elec') }}）</span>
                  <span class="hidden text-[11px] text-muted-foreground">本月峰读数（度）*</span>
                  <input v-model.number="readingForm.elec_peak_now" type="number" :step="meterInputStep('elec')" class="input-field !px-2 !py-1.5 text-right" />
                </label>
                <label class="block">
                  <span class="text-[11px] text-muted-foreground">峰价（元/度）</span>
                  <input v-model.number="readingForm.elec_peak_price" type="number" :step="amountInputStep()" class="input-field !px-2 !py-1.5 text-right" @input="markEdited" />
                </label>
              </div>
              <div class="grid grid-cols-2 sm:grid-cols-3 gap-1.5 sm:gap-2 items-end">
                <div class="hidden sm:block">
                  <span class="text-[11px] text-muted-foreground block">上月谷（度）</span>
                  <div class="input-field !px-2 !py-1.5 text-right bg-muted/80 text-muted-foreground tabular-nums">{{ formatMeterNumber(readingForm.elec_valley_last, 'elec') }}</div>
                </div>
                <label class="block">
                  <span class="text-[11px] text-muted-foreground block sm:hidden">本月谷（度，上月 {{ formatMeterNumber(readingForm.elec_valley_last, 'elec') }}）</span>
                  <span class="hidden text-[11px] text-muted-foreground">本月谷读数（度）*</span>
                  <input v-model.number="readingForm.elec_valley_now" type="number" :step="meterInputStep('elec')" class="input-field !px-2 !py-1.5 text-right" />
                </label>
                <label class="block">
                  <span class="text-[11px] text-muted-foreground">谷价（元/度）</span>
                  <input v-model.number="readingForm.elec_valley_price" type="number" :step="amountInputStep()" class="input-field !px-2 !py-1.5 text-right" @input="markEdited" />
                </label>
              </div>
            </div>
            <div class="mt-1.5">
              <MeterPhotoPicker
                :room-id="readingForm.room_id"
                :period="readingForm.period"
                meter="elec"
                label="电表"
                :can-edit="canEditMeterPhotos"
              />
            </div>
          </div>
          <div v-for="m in meterBlocks" :key="m.lastKey" class="rounded-lg bg-muted/60 px-2.5 py-2">
            <div class="flex items-center justify-between mb-1">
              <span class="text-sm font-medium text-foreground">{{ m.label }}</span>
              <span class="text-[11px] tabular-nums text-muted-foreground">
                费用 <strong class="text-foreground">{{ fmtMoney(feeExcluded(m.feeKey) ? 0 : (m.feeKey === 'elec' ? elecPreview(readingForm) : gasPreview(readingForm))) }}</strong> 元
              </span>
            </div>
            <p v-if="feeExcluded(m.feeKey)" class="text-[11px] text-muted-foreground mb-1">
              {{ feeDisabledByLedger(m.feeKey) ? `「${m.label}」已在收费项目里停用` : `本租户不参与${m.label}收费` }}，出账费用为 0（读数仍会记录）。
            </p>
            <!-- 手机端两列（本月读数为主），桌面端三列 -->
            <div class="grid grid-cols-2 sm:grid-cols-3 gap-1.5 sm:gap-2 items-end">
              <div class="hidden sm:block">
                <span class="text-[11px] text-muted-foreground block">上月读数（{{ m.unit }}）</span>
                <div class="input-field !px-2 !py-1.5 text-right bg-muted/80 text-muted-foreground tabular-nums">{{ formatMeterNumber(readingForm[m.lastKey], m.meter) }}</div>
              </div>
              <label class="block">
                <span class="text-[11px] text-muted-foreground block sm:hidden">本月（{{ m.unit }}，上月 {{ formatMeterNumber(readingForm[m.lastKey], m.meter) }}）</span>
                <span class="hidden text-[11px] text-muted-foreground">本月读数（{{ m.unit }}）*</span>
                <input v-model.number="readingForm[m.nowKey]" type="number" :step="meterInputStep(m.meter)" class="input-field !px-2 !py-1.5 text-right" />
              </label>
              <label class="block">
                <span class="text-[11px] text-muted-foreground">单价（元/{{ m.unit }}）</span>
                <input v-model.number="readingForm[m.priceKey]" type="number" :step="amountInputStep()" class="input-field !px-2 !py-1.5 text-right" @input="markEdited" />
              </label>
            </div>
            <div class="mt-1.5">
              <MeterPhotoPicker
                :room-id="readingForm.room_id"
                :period="readingForm.period"
                :meter="m.meter"
                :label="m.meterLabel"
                :can-edit="canEditMeterPhotos"
              />
            </div>
          </div>
        </div>
        <!-- 按账单金额计费（issue #8）：官方出账时直接填金额，读数只作备注。
             留空或 0 仍按读数差 × 单价算。 -->
        <div class="rounded-xl border border-border p-2.5 sm:p-3.5 space-y-2">
          <div>
            <p class="text-xs font-semibold text-muted-foreground">按账单金额（选填）</p>
            <p class="text-[11px] text-muted-foreground mt-0.5">
              水电气由水务/电力/燃气公司出账时，直接填本期实际金额；上面读数只作备注、不参与计算。
              留空或填 0 表示仍按「读数差 × 单价」计费。
            </p>
          </div>
          <div class="grid grid-cols-3 gap-2">
            <label class="block">
              <span class="text-[11px] text-muted-foreground">水费金额（元）</span>
              <input v-model.number="readingForm.bill_water_amount" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" placeholder="留空按读数算" @input="markEdited" />
            </label>
            <label class="block">
              <span class="text-[11px] text-muted-foreground">电费金额（元）</span>
              <input v-model.number="readingForm.bill_elec_amount" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" placeholder="留空按读数算" @input="markEdited" />
            </label>
            <label class="block">
              <span class="text-[11px] text-muted-foreground">燃气费金额（元）</span>
              <input v-model.number="readingForm.bill_gas_amount" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" placeholder="留空按读数算" @input="markEdited" />
            </label>
          </div>
        </div>
        <!-- 租金与备注可改：租金对应"本次覆盖的租期"（多月周期一次收 N 个月），
             备注用来记下租期口径，抄表开票时就能核对，不必事后回编辑账单页改 -->
        <div class="rounded-xl border border-border p-2.5 sm:p-3.5 space-y-2">
          <div class="flex items-start justify-between gap-2">
            <label class="text-xs font-semibold text-muted-foreground" for="mr-rent">
              租金（元/{{ readingCycleMonths > 1 ? '期' : '月' }}）
            </label>
            <span v-if="readingCycleMonths > 1" class="text-[11px] text-muted-foreground shrink-0">
              本次覆盖 {{ readingCycleMonths }} 个月（{{ cycleLabel(readingForm?.pay_cycle) }}）
            </span>
          </div>
          <input
            id="mr-rent"
            v-model.number="readingForm.rent"
            type="number" :step="amountInputStep()" min="0"
            class="input-field !px-2 !py-1.5 text-right"
            :disabled="feeExcluded('rent')"
            @input="markEdited"
          />
          <p v-if="feeExcluded('rent')" class="text-[11px] text-muted-foreground">
            {{ feeDisabledByLedger('rent') ? '「租金」已在收费项目里停用' : '本租户不参与租金收费' }}，出账费用为 0。
          </p>
          <div class="grid grid-cols-3 gap-2">
            <label class="block">
              <span class="text-[11px] text-muted-foreground">卫生费（元）</span>
              <input v-model.number="readingForm.sanitation_fee" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" :disabled="feeExcluded('sanitation')" @input="markEdited" />
            </label>
            <label class="block">
              <span class="text-[11px] text-muted-foreground">管理费（元）</span>
              <input v-model.number="readingForm.management_fee" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" :disabled="feeExcluded('management')" @input="markEdited" />
            </label>
            <label class="block">
              <span class="text-[11px] text-muted-foreground">押金（元）</span>
              <input v-model.number="readingForm.deposit_fee" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" @input="markDepositEdited" />
            </label>
          </div>
          <label v-if="readingForm.calculation_mode === 'manual'" class="block">
            <span class="text-[11px] text-muted-foreground">最终金额（元，手工模式不重算）</span>
            <input v-model.number="readingForm.total_amount" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" placeholder="留空按当前费用项求和" @input="markEdited" />
          </label>
          <label class="block" for="mr-remark">
            <span class="text-[11px] text-muted-foreground">备注</span>
            <textarea
              id="mr-remark"
              v-model="readingForm.remark"
              class="input-field !px-2 !py-1.5 mt-1 min-h-[54px]"
              rows="2"
              placeholder="如：租金对应租期 2026-01 ~ 2026-06；可多行，会显示并打印在单据底部"
            />
          </label>
        </div>
        <div v-if="readingForm" class="rounded-xl border border-border p-2.5 sm:p-3.5 space-y-2">
          <div class="flex items-center justify-between gap-2">
            <div>
              <p class="text-xs font-semibold text-muted-foreground">本单自定义费用</p>
              <p class="text-[11px] text-muted-foreground mt-0.5">未添加时使用收费项目默认；添加后替换可编辑的自定义明细（自定义表等系统生成明细仍照常计入）。每项可选加或减，金额填正数，合计按加减自动计算。</p>
            </div>
            <button type="button" class="btn-ghost !py-1 !px-2 text-[11px] shrink-0" @click="addExtraItem">+ 添加</button>
          </div>
          <div v-for="(item, index) in readingForm.extra_items || []" :key="index" class="rounded-lg bg-muted/60 p-2 space-y-1.5">
            <div class="grid grid-cols-2 sm:grid-cols-5 gap-1.5">
              <input v-model="item.key" class="input-field !px-2 !py-1.5" placeholder="可选 key" @input="markEdited" />
              <input v-model="item.name" class="input-field !px-2 !py-1.5" placeholder="费用名称" @input="markEdited" />
              <select v-model="item.direction" class="input-field !px-1.5 !py-1.5" aria-label="加减方向" @change="markEdited">
                <option value="add">加（+）</option>
                <option value="subtract">减（−）</option>
              </select>
              <input v-model.number="item.amount" type="number" :step="amountInputStep()" min="0" class="input-field !px-2 !py-1.5 text-right" placeholder="金额（正数）" @input="markEdited" />
              <button type="button" class="btn-ghost !py-1 !px-2 text-[11px] text-destructive" @click="removeExtraItem(index)">删除</button>
            </div>
            <input v-model="item.detail" class="input-field !px-2 !py-1.5" placeholder="说明（选填）" @input="markEdited" />
          </div>
        </div>
        <!-- 自定义收费项目 / 押金 / 上期结转：开票时一并显示并计入合计。
             此前弹窗只算内置六项，保存后账单却含宽带费等自定义项目与押金，
             用户看到的「应付合计」比真实账单少（2026-10-17 粉丝反馈）。 -->
        <div
          v-if="readingForm.extra_items === undefined && (additionalRows.length || previewCarry || previewLoading || previewError)"
          class="rounded-xl border border-border p-2.5 sm:p-3 space-y-1.5"
        >
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs font-semibold text-muted-foreground">其他费用（并入本期账单）</span>
            <span v-if="previewLoading" class="text-[11px] text-muted-foreground">计算中…</span>
          </div>
          <div v-for="row in additionalRows" :key="row.key" class="flex items-start justify-between gap-3">
            <div class="min-w-0">
              <div class="text-xs text-foreground">{{ row.name }}</div>
              <div v-if="row.detail" class="text-[11px] text-muted-foreground">{{ row.detail }}</div>
            </div>
            <span class="text-xs text-foreground tabular-nums shrink-0">{{ fmtMoney(row.amount) }} 元</span>
          </div>
          <p v-if="previewError" class="text-[11px] text-amber-600 dark:text-amber-300">{{ previewError }}</p>
          <div v-if="previewCarry" class="flex items-center justify-between gap-3 border-t border-border/60 pt-1.5">
            <span class="text-xs text-muted-foreground">{{ previewCarry > 0 ? '加：上期少交结转' : '减：上期多交结转' }}</span>
            <span class="text-xs text-foreground tabular-nums">{{ previewCarry > 0 ? '+' : '-' }}{{ fmtMoney(Math.abs(previewCarry)) }} 元</span>
          </div>
        </div>
        <div class="rounded-xl bg-muted p-3 text-sm flex items-center justify-between">
          <span class="text-muted-foreground">{{ readingForm.calculation_mode === "manual" ? "最终金额（手工模式不重算）" : "本期应缴（含租金与其他费用）" }}</span>
          <strong class="text-foreground tabular-nums">{{ fmtMoney(readingTotal()) }} 元</strong>
        </div>
      </template>

      <p v-if="readingError" class="text-sm text-destructive">{{ readingError }}</p>
      <div class="flex gap-3 pt-1">
        <button type="button" class="btn-ghost flex-1" @click="close">取消</button>
        <button type="submit" class="btn-brand flex-1" :disabled="saving || !readingForm || previewLoading">{{ saving ? '保存中…' : (previewLoading ? '计算中…' : '保存读数') }}</button>
      </div>
    </form>
  </Modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import DateField from './DateField.vue'
import MeterPhotoPicker from './MeterPhotoPicker.vue'
import Modal from './Modal.vue'
import { toast } from '../utils/toast'
import { useLedgerStore } from '../stores/ledger'
import { defaultBilling, fetchBillingDefaults, meterUnit, type BillingDefaults, type MeterKind } from '../utils/billing'
import { lastMeterPeriod, rememberMeterPeriod } from '../utils/meter-period'
import { amountInputStep, formatMeterNumber, meterInputStep } from '../utils/meterDisplay'
import { cycleLabel, cycleMonths, monthsBetween, normalizeCycle } from '../utils/cycle'
import {
  billExtraSignedAmount, createBill, fmtMoney, getAllBills, getAllRooms, getMeterBatchContext, previewBill, updateBill,
  type Bill, type BillExtraItemInput, type BillItemDetail, type RoomView,
} from '../api/rental'

// 抄表开票弹窗（账单页与抄表记录页共用）：录本月读数，保存即建账/更新账单，
// 连续抄完一间自动跳下一间未抄的。纯读数台账（不建账）在抄表记录页「录入读数」。
const props = defineProps<{
  modelValue: boolean
  /** 打开时定位到已有账单（账单列表点「抄表」编辑读数）；空 = 从当月自由抄 */
  initialBill?: Bill | null
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  saved: []
}>()

const saving = ref(false)

// 抄表照片归「抄表」模块：能录读数（meters 操作档）才显示拍照/删除入口，
// 只有查看档时照片照常可见（组件内部按 canEdit 区分）。
const ledgerStore = useLedgerStore()
const canEditMeterPhotos = computed(() => ledgerStore.canEdit('meters'))

// 全局默认（偏好设置 → 租房设置）：抄表预览里电/燃气单价的兜底值
const billingDefaults = ref<BillingDefaults>({ ...defaultBilling })
fetchBillingDefaults().then((d) => { billingDefaults.value = d })

// 默认账期 = 最近一次抄表用的月份（不是系统当前月）：水电表不在一处时，
// 抄完水退出再进来抄电，月份还在原地，不用每间房重挑一次（粉丝反馈）。
const readingPeriod = ref(lastMeterPeriod())
// 本轮弹窗会话里已保存过的房间 id：保存后按它找下一间未抄的（见 saveReading）。
// 弹窗每次打开、账期每次变更都清零——不同账期各抄各的，互不顶名。
const sessionDone = ref(new Set<number>())
const readingBills = ref<Bill[]>([])
const readingPrevBills = ref<Bill[]>([])
const readingRooms = ref<RoomView[]>([])
const readingLoading = ref(false)
const readingBillId = ref(0) // >0：已有账单的 id
const readingRoomId = ref(0) // 无账单时选中的房间 id
const readingForm = ref<Bill | null>(null)
const readingIsNew = ref(false) // true = 该房间该月还没有账单，保存走建账
const readingError = ref('')
// 抄表时间（2026-12-22 粉丝建议）：默认今天，可改回实际抄表日期；按房间取当期台账已有值。
const readingReadAt = ref('')
const meterReadAtByRoom = ref<Record<number, string>>({})
// 取不到抄表台账（例如只有账单权限、没有抄表查看权限）时不显示该字段，也不回写，
// 避免拿「今天」覆盖掉别人已经记好的抄表时间。
const meterReadAtLoaded = ref(false)

function todayDate(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

// ---------- 开票预览（自定义收费项目 / 押金 / 上期结转） ----------
// 服务端按真实建账口径算（不写库），前端只把「非内置项目」抽出来展示；
// 内置的水电等仍按弹窗里的输入实时算，所以改读数时合计立刻跟着变。
const BUILTIN_FEE_KEYS = new Set(['rent', 'water', 'elec', 'gas', 'sanitation', 'management'])
// 自定义表费用等系统生成的明细不跟随 extra_items 编辑，但服务端会一直保留。
function isSystemExtraKey(key: string): boolean {
  return key.startsWith('custom_meter_') || key.startsWith('custom-order-source:') || key.startsWith('__')
}
const previewItems = ref<BillItemDetail[]>([])
const systemPreviewExtra = computed(() => Math.round(previewItems.value
  .filter((it) => isSystemExtraKey(it.key))
  .reduce((sum, it) => sum + Number(it.amount || 0), 0) * 100) / 100)
const previewCarryIn = ref(0)
const previewLoaded = ref(false)
const previewLoading = ref(false)
const previewError = ref('')
let previewToken = 0
// 用户是否手动改过租金/单价：预览返回前就改过的字段不能被服务端预填值覆盖。
const manualEdit = ref(false)
// 押金单独跟踪：修改租金/水电/自定义费时不能把预览里的陈旧押金一并回传。
const depositDirty = ref(false)

function markEdited() {
  manualEdit.value = true
}

function markDepositEdited() {
  manualEdit.value = true
  depositDirty.value = true
}

interface AdditionalRow { key: string; name: string; detail: string; amount: number }

const additionalRows = computed<AdditionalRow[]>(() => {
  if (readingForm.value?.extra_items !== undefined) return []
  const rows = previewItems.value
    .filter((it) => !BUILTIN_FEE_KEYS.has(it.key) && !it.key.startsWith("deposit"))
    .map((it) => ({ key: it.key, name: it.name, detail: it.detail, amount: it.amount }))
  if (rows.length > 0) return rows
  // 预览失败或老账单明细缺失时的兜底：用账单自己的自定义合计，
  // 金额仍然准确（只是不再逐项列出自定义项目名称）。押金始终单独计入合计。
  const f = readingForm.value
  if (!f || readingIsNew.value) return rows
  if (Math.abs(f.extra_amount || 0) > 0.005) {
    rows.push({ key: 'custom', name: '其他费用（自定义收费项目）', detail: '自定义收费项目合计', amount: f.extra_amount })
  }
  return rows
})

// 上期结转：预览成功后以服务端为准；预览失败时用已有账单快照兜底。
const previewCarry = computed(() => {
  if (previewLoaded.value) return previewCarryIn.value
  return readingForm.value?.carry_in || 0
})

// applyServerPrefill 用服务端预览账单的固定费/单价覆盖本地预填值。
// 只动金额与周期，不动用户已经录入的读数；手动改过金额时不覆盖。
function applyServerPrefill(bill: Bill, roomId: number, period: string) {
  const f = readingForm.value
  if (!f) return
  if (f.room_id !== roomId || f.period !== period) return
  f.coverage_start = bill.coverage_start
  f.coverage_end = bill.coverage_end
  f.calculation_mode = bill.calculation_mode || "auto"
  f.billing_anchor_day = bill.billing_anchor_day
  f.rent = bill.rent
  f.water_price = bill.water_price
  f.elec_price = bill.elec_price
  f.elec_tou = bill.elec_tou
  f.elec_peak_price = bill.elec_peak_price
  f.elec_valley_price = bill.elec_valley_price
  f.gas_price = bill.gas_price
  // 继承抄表记录里已填写的账单金额；用户手动改过时 manualEdit 会阻止覆盖。
  f.bill_water_amount = bill.bill_water_amount || 0
  f.bill_elec_amount = bill.bill_elec_amount || 0
  f.bill_gas_amount = bill.bill_gas_amount || 0
  f.sanitation_fee = bill.sanitation_fee
  f.management_fee = bill.management_fee
  f.deposit_fee = bill.deposit_fee
  f.extra_amount = bill.extra_amount
  f.total_amount = bill.total_amount
  f.water_mode = bill.water_mode || f.water_mode
  f.pay_cycle = bill.pay_cycle || f.pay_cycle
  // 读数同样以服务端预填为准（Gitee issue #14 第 2/4 条）：
  //  - 本期已用「录入读数/集中抄表」录过 → 本月读数自动代入；
  //  - 租户入住时录了表底数 → 上月读数用入住底数，不再是空的/0。
  // 用户手动改过读数（manualEdit）时不覆盖，避免把已录的数冲掉。
  if (readingIsNew.value && !manualEdit.value) {
    f.water_last = bill.water_last
    f.water_now = bill.water_now ?? bill.water_last
    f.gas_last = bill.gas_last
    f.gas_now = bill.gas_now ?? bill.gas_last
    if (!f.elec_tou) {
      f.elec_last = bill.elec_last
      f.elec_now = bill.elec_now ?? bill.elec_last
    } else {
      f.elec_peak_last = bill.elec_peak_last
      f.elec_peak_now = bill.elec_peak_now ?? bill.elec_peak_last
      f.elec_valley_last = bill.elec_valley_last
      f.elec_valley_now = bill.elec_valley_now ?? bill.elec_valley_last
    }
  }
}

async function loadPreview(roomId: number, period: string, options?: Parameters<typeof previewBill>[2]) {
  const token = ++previewToken
  previewItems.value = []
  previewCarryIn.value = 0
  previewLoaded.value = false
  previewError.value = ''
  if (!roomId || !period) return
  previewLoading.value = true
  try {
    const res = await previewBill(roomId, period, options)
    if (token !== previewToken) return
    if (res.data?.code === 0) {
      const data = res.data.data as { exists: boolean; bill: Bill; items: BillItemDetail[] }
      previewItems.value = data.items ?? []
      previewCarryIn.value = Number(data.bill?.carry_in || 0)
      previewLoaded.value = true
      // 待生成账单：用服务端按周期锚点算好的固定费（租金/卫生/管理）与单价
      // 覆盖弹窗本地预填值。否则非锚点月会被本地预填成整期租金，预览与落库
      // 金额对不上（服务端 newBillFromRoom 在非锚点月固定费为 0）。
      if (!manualEdit.value) applyServerPrefill(data.bill, roomId, period)
    } else {
      previewError.value = res.data?.message || '费用预览加载失败'
    }
  } catch {
    if (token !== previewToken) return
    previewError.value = '费用预览加载失败，保存后以账单为准'
  } finally {
    if (token === previewToken) previewLoading.value = false
  }
}

function billingBasisOptions(): Parameters<typeof previewBill>[2] {
  const f = readingForm.value
  const options: NonNullable<Parameters<typeof previewBill>[2]> = {}
  if (!f) return options
  if (f.coverage_start) options.coverage_start = f.coverage_start
  if (f.coverage_end) options.coverage_end = f.coverage_end
  if (f.calculation_mode) options.calculation_mode = f.calculation_mode
  return options
}

function onBillingBasisChange() {
  const f = readingForm.value
  if (!f) return
  manualEdit.value = false
  depositDirty.value = false
  void loadPreview(f.room_id, f.period, billingBasisOptions())
}

function addExtraItem() {
  const f = readingForm.value
  if (!f) return
  if (!f.extra_items) f.extra_items = []
  const item: BillExtraItemInput = { name: "", amount: 0, direction: "add" }
  f.extra_items.push(item)
  markEdited()
}

function removeExtraItem(index: number) {
  const f = readingForm.value
  if (!f?.extra_items) return
  f.extra_items.splice(index, 1)
  markEdited()
}

// 表种启停（2026-10-30）：来自计费默认接口，跟着台账走。
const waterEnabled = computed(() => billingDefaults.value.waterEnabled)
const elecEnabled = computed(() => billingDefaults.value.elecEnabled)
const gasEnabled = computed(() => billingDefaults.value.gasEnabled)

// meterBlocks 电/燃气抄表块（水费单独成块，因为可按吨/包月切换）。
// 峰谷分时房的电费已在上方单独成块，这里剔除电费，避免双路电表块重复出现。
// feeKey 用于租户收费项目排除判断（被排除项目费用按 0 预估，读数照常录入）
// meter / meterLabel 是抄表照片的表种键与文案（表种白名单与后端一致）
//
// 2026-10-30 粉丝反馈「用不到的功能能不能关掉（电表 燃气表）」：关掉的表种
// 不渲染这个块——房东只用得上水表时，电表/燃气表那两块就是必须跳过的噪音。
// 两条规则合在一起判断：先按表种开关剔除，再按峰谷分时剔除电费块。
const meterBlocks = computed((): {
  label: string; meterLabel: string; meter: MeterKind; feeKey: string; unit: string
  lastKey: 'elec_last' | 'gas_last'; nowKey: 'elec_now' | 'gas_now'; priceKey: 'elec_price' | 'gas_price'
}[] => {
  const blocks = [
    { label: '电费', meterLabel: '电表', meter: 'elec' as MeterKind, feeKey: 'elec', unit: meterUnit('elec'), lastKey: 'elec_last' as const, nowKey: 'elec_now' as const, priceKey: 'elec_price' as const },
    { label: '燃气费', meterLabel: '燃气表', meter: 'gas' as MeterKind, feeKey: 'gas', unit: meterUnit('gas'), lastKey: 'gas_last' as const, nowKey: 'gas_now' as const, priceKey: 'gas_price' as const },
  ]
  return blocks.filter((m) => {
    // 表种开关：关掉电表/燃气表后不出现对应的块
    if (m.meter === 'water' && !waterEnabled.value) return false
    if (m.meter === 'elec' && !elecEnabled.value) return false
    if (m.meter === 'gas' && !gasEnabled.value) return false
    // 峰谷分时：电费在上方单独成块，这里不再重复
    if (m.meter === 'elec' && readingForm.value?.elec_tou) return false
    return true
  })
})

function previewFee(last: number, now: number, price: number): number {
  const usage = now > last ? now - last : 0
  return Math.round(usage * price * 100) / 100
}

// touPreviewFee 峰谷分时电费预估：峰用量×峰价 + 谷用量×谷价（与服务端 elecFee 同口径）。
function touPreviewFee(f: Pick<Bill, 'elec_peak_last' | 'elec_peak_now' | 'elec_valley_last' | 'elec_valley_now' | 'elec_peak_price' | 'elec_valley_price'> | null): number {
  if (!f) return 0
  const peak = previewFee(f.elec_peak_last, f.elec_peak_now, f.elec_peak_price)
  const valley = previewFee(f.elec_valley_last, f.elec_valley_now, f.elec_valley_price)
  return Math.round((peak + valley) * 100) / 100
}

// 本租户不参与计费的项目（已有账单取账单快照，新账单取房间生效设置，
// 两处都在表单的 excluded_fees 上）
//
// 2026-10-19 起还要并上台账**停用**的项目（disabled_fees）：停用是整台账级别的
// 计费开关，服务端 recalc 会把它清零。这里若不合并，弹窗的「本期应缴」仍会把
// 停用的燃气费算进去，保存后账单却少一截（粉丝反馈的正是这种"设置没生效"的观感）。
function feeDisabledByLedger(key: string): boolean {
  return (readingForm.value?.disabled_fees ?? []).includes(key)
}

function feeExcluded(key: string): boolean {
  return (readingForm.value?.excluded_fees ?? []).includes(key) || feeDisabledByLedger(key)
}

// waterPreview 水费预估：包月取每月固定金额（water_price 存的就是元/月）。
//   - 默认月账单：**不乘缴费周期月数**——服务端 waterFee 对包月也只收单月金额
//     （见 bills.go 的 waterFee 注释），此前这里无条件 ×N 会让季付/半年付/
//     年付房的预览比落库账单大。
//   - 整单按周期出账（cycle_billing，2026-12-01 粉丝反馈）：这张单覆盖一整个
//     周期，包月水费本来就该按 N 个月收，服务端也这样算。
// 按吨按用量 × 单价（与服务端同一口径，读数本身就是周期累计用量，不额外乘）。
function waterPreview(f: Pick<Bill, 'water_mode' | 'water_last' | 'water_now' | 'water_price' | 'pay_cycle' | 'bill_water_amount'> & { cycle_billing?: boolean } | null): number {
  if (!f) return 0
  if ((f.bill_water_amount || 0) > 0) return Math.round((f.bill_water_amount || 0) * 100) / 100
  if (f.water_mode === 'monthly') {
    const months = f.cycle_billing ? cycleMonths(f.pay_cycle) : 1
    return Math.round((f.water_price || 0) * Math.max(1, months) * 100) / 100
  }
  return previewFee(f.water_last, f.water_now, f.water_price)
}

// 电/燃气费预估：账单金额优先，否则按读数差 × 单价（电费分峰谷）。
function elecPreview(f: Bill | null): number {
  if (!f) return 0
  if ((f.bill_elec_amount || 0) > 0) return Math.round((f.bill_elec_amount || 0) * 100) / 100
  return f.elec_tou ? touPreviewFee(f) : previewFee(f.elec_last, f.elec_now, f.elec_price)
}

function gasPreview(f: Bill | null): number {
  if (!f) return 0
  if ((f.bill_gas_amount || 0) > 0) return Math.round((f.bill_gas_amount || 0) * 100) / 100
  return previewFee(f.gas_last, f.gas_now, f.gas_price)
}

// 当前表单的缴费周期覆盖月数（月付 1 / 两月付 2 / 季付 3 / 半年付 6 / 年付 12）：
// 租金输入框用它标注"本期覆盖 N 个月"，文案不再写死季付 ×3。
const readingCycleMonths = computed(() => cycleMonths(readingForm.value?.pay_cycle))

// 抄表读数文案（带单位）：包月水费不看表读数，直接标"包月"；按吨显示 上月→本月 吨

// 上月账期：YYYY-MM → 上个月
function prevPeriod(period: string): string {
  const [y, m] = period.split('-').map(Number)
  if (!y || !m) return period
  const d = new Date(y, m - 2, 1)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

// 抄表候选：**全部在租房间**，不再按缴费周期过滤。
//
// 为什么：账单口径改为「固定费只在到期月按 N 个月一次收、水电燃气恒按月收」
// 后，账单每个月都会产生，水电也要月月抄——季付/半年付/年付房在非到期月
// 同样需要抄表。此前的 onBillSchedule 过滤（utils/cycle.ts 现已恒 true）会把
// 这些房间整月剔除，导致「年付房没法抄水电」。已有本月账单的房间照旧出现，
// 便于继续编辑；其余房间标注该账期是否已有账单及对应账单 id。
interface ReadingCandidate {
  room: RoomView
  bill: Bill | null
}

// cycleRoomDue 该房在本账期是否该抄表/出账。
//
// 默认（未开整单按周期）恒 true：水电每月都要抄。开启「整单按缴费周期出账」
// 后（2026-12-01 粉丝反馈），这间房每个缴费周期才抄一次表、出一张单，因此
// 周期内月份从候选名单里剔除；已在本账期开过单的房间仍保留（便于继续编辑）。
function cycleRoomDue(room: RoomView, bill: Bill | null, period: string): boolean {
  if (bill) return true // 本账期已有账单：照常列出以便核对/修改
  const b = room.billing
  if (!b?.cycle_billing) return true
  const months = cycleMonths(b.pay_cycle)
  if (months <= 1) return true
  const last = room.last_bill_period
  if (!last) return true // 首账月：直接抄
  return monthsBetween(last, period) >= months
}

const readingCandidates = computed<ReadingCandidate[]>(() => {
  const byRoom = new Map<number, Bill>()
  for (const b of readingBills.value) byRoom.set(b.room_id, b)
  const out: ReadingCandidate[] = []
  for (const room of readingRooms.value) {
    const bill = byRoom.get(room.id) ?? null
    if (!cycleRoomDue(room, bill, readingPeriod.value)) continue
    out.push({ room, bill })
  }
  return out
})

// cycleSkippedCount 因「整单按缴费周期出账」而被略过的房间数（本账期不是
// 它们的缴费周期）。只在提示文案里用，让房东知道房间不是丢了。
//
// **必须是独立 computed，不能写在 readingCandidates 里赋值**：在 computed 的
// 求值过程中改响应式状态会触发重新求值，轻则警告、重则死循环把页面卡死
// （本仓库实测过整页白屏）。
const cycleSkippedCount = computed(() => {
  const byRoom = new Map<number, Bill>()
  for (const b of readingBills.value) byRoom.set(b.room_id, b)
  let skipped = 0
  for (const room of readingRooms.value) {
    if (!cycleRoomDue(room, byRoom.get(room.id) ?? null, readingPeriod.value)) skipped++
  }
  return skipped
})

// 该账期"已有账单的房间数"。此前用于「本月已抄 x/y」计数，2026-10-31 起
// 连续抄表的下一间改按本轮会话的已抄集合（sessionDone）统计，这里保留给
// 台账口径参考（哪些房间已出账）。
const readingBillCount = computed(() => readingBills.value.length)

async function loadReadingData() {
  readingLoading.value = true
  readingError.value = ''
  try {
    // 同时取本账期与上一账期的账单：后者用于未建账房间预览"上月读数"（与后端 prefillReadings 同口径）。
    // 用 getAllBills / getAllRooms 跨页拉全：服务端 pageSize 上限是 100，
    // 直接写 pageSize: 200 会被静默截断，房间多时列表缺房、配对串房。
    // 抄表台账上下文需要「抄表查看」权限；账单-only 用户拿不到，不能让 403 把
    // 整个抄表开票弹窗带崩（这两个入口本来就共用同一个弹窗）。
    const meterCtxPromise = ledgerStore.canView('meters')
      ? getMeterBatchContext(readingPeriod.value).catch(() => null)
      : Promise.resolve(null)
    const [bills, prevBills, rooms, meterCtx] = await Promise.all([
      getAllBills({ period: readingPeriod.value }),
      getAllBills({ period: prevPeriod(readingPeriod.value) }),
      getAllRooms({ status: 'occupied' }),
      meterCtxPromise,
    ])
    readingBills.value = bills
    readingPrevBills.value = prevBills
    readingRooms.value = rooms
    const readAtMap: Record<number, string> = {}
    for (const rec of meterCtx?.data?.data?.current || []) {
      if (rec.read_at) readAtMap[rec.room_id] = rec.read_at
    }
    meterReadAtByRoom.value = readAtMap
    meterReadAtLoaded.value = meterCtx !== null
  } catch {
    readingBills.value = []
    readingPrevBills.value = []
    readingRooms.value = []
    meterReadAtByRoom.value = {}
    meterReadAtLoaded.value = false
    readingError.value = '加载失败，请重试'
  } finally {
    readingLoading.value = false
  }
}

// 选中某间房间：有账单带出账单；无账单构造预览行（本月读数留空待填，
// 上月读数取上一期账单的本月读数，无历史则房间底数——与后端 prefillReadings 同口径）
function selectReadingCandidate(c: ReadingCandidate | null) {
  manualEdit.value = false
  depositDirty.value = false
  if (!c) {
    readingForm.value = null
    readingIsNew.value = false
    readingReadAt.value = ''
    previewItems.value = []
    previewCarryIn.value = 0
    previewLoaded.value = false
    return
  }
  const prevReadAt = meterReadAtByRoom.value[c.room.id]
  // 历史数据可能带未来日期（如旧演示数据）；今天之后的日期不回填，按今天处理
  readingReadAt.value = prevReadAt && prevReadAt <= todayDate() ? prevReadAt : todayDate()
  if (c.bill) {
    readingBillId.value = c.bill.id
    readingRoomId.value = 0
    readingForm.value = { ...c.bill, water_mode: c.bill.water_mode || 'meter', calculation_mode: c.bill.calculation_mode || 'auto' }
    readingIsNew.value = false
  } else {
    const room = c.room
    const prev = readingPrevBills.value.find((b) => b.room_id === room.id)
    const waterLast = prev?.water_now ?? room.initial_water ?? 0
    const elecLast = prev?.elec_now ?? room.initial_elec ?? 0
    // 峰谷分时房：峰/谷上月读数优先取上期 TOU 账单，否则房间底数；
    // 从单一电价切过来时把上期总读数并入峰段（与服务端 elecTOULastFor 同口径）。
    const elecTou = !!room.elec_tou
    let peakLast = prev?.elec_tou ? (prev.elec_peak_now ?? 0) : (room.initial_elec_peak || 0)
    let valleyLast = prev?.elec_tou ? (prev.elec_valley_now ?? 0) : (room.initial_elec_valley || 0)
    if (elecTou && !prev?.elec_tou && !(room.initial_elec_peak || room.initial_elec_valley) && elecLast > 0) {
      peakLast = elecLast
      valleyLast = 0
    }
    const gasLast = prev?.gas_now ?? room.initial_gas ?? 0
    // 水费计费方式与金额、缴费周期取房间生效设置（在租租户 → 全局默认，
    // 后端 room.billing 已解析好），与服务端 newBillFromRoom 同口径
    const billing = room.billing
    const waterMode = billing?.water_mode === 'monthly' ? 'monthly' : 'meter'
    const waterAmount = billing?.water_amount ?? 0
    // 缴费周期直接取房间生效设置并用 normalizeCycle 归一：原先写成
    // `=== 'quarterly' ? 'quarterly' : 'monthly'`，半年付/年付会被静默吞成
    // 月付，预填租金与包月水费都只按 1 个月算（少收）。normalizeCycle 认全
    // 四个合法周期，与后端 normalizePayCycle、utils/cycle.ts 同一张词表。
    const payCycle = normalizeCycle(billing?.pay_cycle)
    // 一个账单周期覆盖 N 个月（月付 1 / 季付 3 / 半年付 6 / 年付 12）：
    // 租金/卫生/管理与包月水费按月数预填（与服务端同一口径）
    const months = cycleMonths(payCycle)
    readingBillId.value = 0
    readingRoomId.value = room.id
    readingForm.value = {
      id: 0, room_id: room.id, period: readingPeriod.value, room_no: room.room_no,
      coverage_start: "", coverage_end: "", calculation_mode: "auto",
      tenant_name: room.current_tenants?.map((t) => t.name).join('、') || '—',
      rent: Math.round((room.default_rent || 0) * months * 100) / 100,
      water_last: waterLast, water_now: waterLast,
      elec_last: elecLast, elec_now: elecLast, gas_last: gasLast, gas_now: gasLast,
      elec_tou: elecTou,
      elec_peak_last: peakLast, elec_peak_now: peakLast,
      elec_valley_last: valleyLast, elec_valley_now: valleyLast,
      pay_cycle: payCycle,
      bill_water_amount: 0, bill_elec_amount: 0, bill_gas_amount: 0,
      water_mode: waterMode, water_price: waterAmount,
      elec_price: (room.elec_price || 0) > 0 ? room.elec_price : billingDefaults.value.elecPrice,
      elec_peak_price: (room.elec_peak_price || 0) > 0 ? room.elec_peak_price : billingDefaults.value.elecPeakPrice,
      elec_valley_price: (room.elec_valley_price || 0) > 0 ? room.elec_valley_price : billingDefaults.value.elecValleyPrice,
      gas_price: (room.gas_price || 0) > 0 ? room.gas_price : billingDefaults.value.gasPrice,
      sanitation_fee: Math.round((room.default_sanitation_fee || 0) * months * 100) / 100,
      management_fee: Math.round((room.default_management_fee || 0) * months * 100) / 100,
      deposit_fee: 0, extra_amount: 0, total_amount: 0,
      // 该房生效的"不参与计费项目"（租户勾选），预估费用按 0 计；服务端建账时同口径
      excluded_fees: billing?.excluded_fees ?? [],
    } as Bill
    readingIsNew.value = true
  }
  // 自定义收费项目、押金与上期结转由服务端按真实建账口径预览（不写库），
  // 与弹窗里按输入实时算的内置项目合并成「本期应缴」。
  void loadPreview(c.room.id, readingPeriod.value)
}

// 打开时初始化：传入 initialBill 定位到该账单，否则从最近一次抄表的账期开始
watch(() => props.modelValue, (open) => {
  if (!open) return
  readingError.value = ''
  sessionDone.value = new Set()
  const target = props.initialBill
  if (target) {
    readingPeriod.value = target.period
    loadReadingData().then(() => {
      const c = readingCandidates.value.find((x) => x.room.id === target.room_id) ?? null
      selectReadingCandidate(c)
    })
  } else {
    readingPeriod.value = lastMeterPeriod()
    loadReadingData().then(() => {
      // 默认选第一间：优先已有账单的房间
      const first = readingCandidates.value.find((x) => x.bill) ?? readingCandidates.value[0] ?? null
      selectReadingCandidate(first)
    })
  }
})

// 账期变更：刷新数据后按当前表单的房间重新定位——否则表单停留在旧账期
// （update 态），保存会把读数打到旧账单上。同时记住这次选的月份，
// 下次打开弹窗直接停在这里。
async function onPeriodChange() {
  rememberMeterPeriod(readingPeriod.value)
  // 换账期 = 新一轮抄表，本轮已抄集合清零
  sessionDone.value = new Set()
  const roomId = readingForm.value?.room_id
  await loadReadingData()
  if (roomId) {
    const c = readingCandidates.value.find((x) => x.room.id === roomId) ?? null
    selectReadingCandidate(c)
    return
  }
  const first = readingCandidates.value.find((x) => x.bill) ?? readingCandidates.value[0] ?? null
  selectReadingCandidate(first)
}

// candidateValue 生成下拉选项的取值：带类型前缀，避免「账单 id」与「房间 id」
// 数值空间重叠导致串房（详见模板里的注释）。
function candidateValue(c: ReadingCandidate): string {
  return c.bill ? `bill:${c.bill.id}` : `room:${c.room.id}`
}

// 下拉当前选中项的 value，口径与 option 的 :value 必须完全一致——
// 原先这里也是 `readingBillId || readingRoomId`，与选项同一个坑：
// 选「未建账的 5 号房」时，若恰好存在账单 5，下拉会高亮成 12 号房。
const currentCandidateValue = computed(() => {
  if (readingBillId.value > 0) return `bill:${readingBillId.value}`
  if (readingRoomId.value > 0) return `room:${readingRoomId.value}`
  return ''
})

// 下拉按前缀精确分发：bill: → 账单 id，room: → 房间 id。
// 兼容解析纯数字（老值/外部调用），此时先按账单 id 找、再按房间 id 找。
function onReadingPick(e: Event) {
  const raw = (e.target as HTMLSelectElement).value
  let c: ReadingCandidate | undefined
  if (raw.startsWith('bill:')) {
    const id = Number(raw.slice(5))
    c = readingCandidates.value.find((x) => x.bill?.id === id)
  } else if (raw.startsWith('room:')) {
    const id = Number(raw.slice(5))
    c = readingCandidates.value.find((x) => !x.bill && x.room.id === id)
  } else {
    const id = Number(raw)
    c = readingCandidates.value.find((x) => (x.bill ? x.bill.id === id : x.room.id === id))
  }
  selectReadingCandidate(c ?? null)
  readingError.value = ''
}

function readingTotal(): number {
  const f = readingForm.value
  if (!f) return 0
  if (f.calculation_mode === "manual") return Number(f.total_amount || 0)
  // 与服务端 recalc 同口径：被排除的项目按 0 计。
  const builtin =
    (feeExcluded('rent') ? 0 : (f.rent || 0)) +
    (feeExcluded('water') ? 0 : waterPreview(f)) +
    (feeExcluded('elec') ? 0 : elecPreview(f)) +
    (feeExcluded('gas') ? 0 : gasPreview(f)) +
    (feeExcluded('sanitation') ? 0 : (f.sanitation_fee || 0)) +
    (feeExcluded('management') ? 0 : (f.management_fee || 0))
  // 自定义收费项目（显式本单费用或默认预览）+ 押金 + 上期结转。
  const extra = f.extra_items !== undefined
    ? f.extra_items.reduce((sum, item) => sum + billExtraSignedAmount(item), 0) + systemPreviewExtra.value
    : additionalRows.value.reduce((sum, row) => sum + (row.amount || 0), 0)
  const t = builtin + extra + (f.deposit_fee || 0) + previewCarry.value
  return Math.round(t * 100) / 100
}

async function saveReading() {
  const f = readingForm.value
  if (!f) return
  // v-model.number 在输入框被清空时留下的是空串（不是数字）。直接提交会让后端
  // 的 *float64 绑定失败、只回一句「参数错误」；这里先按各自的语义归一：
  // 数字类字段清空按 0 处理，描述类字段清空按空串处理。
  const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0)
  const text = (v: unknown): string => (typeof v === 'string' ? v : '')
  f.rent = num(f.rent)
  f.water_price = num(f.water_price)
  f.elec_price = num(f.elec_price)
  f.elec_peak_price = num(f.elec_peak_price)
  f.elec_valley_price = num(f.elec_valley_price)
  f.gas_price = num(f.gas_price)
  f.bill_water_amount = num(f.bill_water_amount)
  f.bill_elec_amount = num(f.bill_elec_amount)
  f.bill_gas_amount = num(f.bill_gas_amount)
  f.water_now = num(f.water_now)
  f.water_last = num(f.water_last)
  f.elec_now = num(f.elec_now)
  f.elec_last = num(f.elec_last)
  f.elec_peak_now = num(f.elec_peak_now)
  f.elec_peak_last = num(f.elec_peak_last)
  f.elec_valley_now = num(f.elec_valley_now)
  f.elec_valley_last = num(f.elec_valley_last)
  f.gas_now = num(f.gas_now)
  f.gas_last = num(f.gas_last)
  f.sanitation_fee = num(f.sanitation_fee)
  f.management_fee = num(f.management_fee)
  f.deposit_fee = num(f.deposit_fee)
  f.total_amount = num(f.total_amount)
  if (f.extra_items) {
    for (const item of f.extra_items) item.amount = num(item.amount)
  }
  f.remark = text(f.remark)
  // 包月水费不看抄表，读数倒挂不拦；峰谷电表按分路校验；
  // 关掉的表种也不拦（界面上本来就不显示，残留的历史读数不该拦住本期开票）。
  if ((f.bill_water_amount || 0) <= 0 && f.water_mode !== 'monthly' && (f.water_now ?? 0) < (f.water_last ?? 0)) {
    readingError.value = '本月读数不能小于上月读数，请核对后再保存'
    return
  }
  if (elecEnabled.value && (f.bill_elec_amount || 0) <= 0) {
    const elecBackwards = f.elec_tou
      ? ((f.elec_peak_now ?? 0) < (f.elec_peak_last ?? 0) || (f.elec_valley_now ?? 0) < (f.elec_valley_last ?? 0))
      : (f.elec_now ?? 0) < (f.elec_last ?? 0)
    if (elecBackwards) {
      readingError.value = '本月电表读数不能小于上月读数，请核对后再保存'
      return
    }
  }
  if (gasEnabled.value && (f.bill_gas_amount || 0) <= 0 && (f.gas_now ?? 0) < (f.gas_last ?? 0)) {
    readingError.value = '本月读数不能小于上月读数，请核对后再保存'
    return
  }
  if (readingReadAt.value && readingReadAt.value > todayDate()) {
    readingError.value = '抄表时间不能晚于今天'
    return
  }
  saving.value = true
  readingError.value = ''
  try {
    // 未手动改费用时只提交读数与计费口径，让服务端按租户/房间默认值与天数模式算；
    // 手动改过费用时才把显式金额一并提交，保证“显式输入 > 默认值”。
    const base = {
      water_now: f.water_now, elec_now: f.elec_now, gas_now: f.gas_now,
      elec_peak_now: f.elec_tou ? f.elec_peak_now : undefined,
      elec_valley_now: f.elec_tou ? f.elec_valley_now : undefined,
      ...(meterReadAtLoaded.value ? { read_at: readingReadAt.value || undefined } : {}),
      coverage_start: f.coverage_start || undefined,
      coverage_end: f.coverage_end || undefined,
      calculation_mode: f.calculation_mode || "auto",
      remark: f.remark,
    }
    const explicit = (manualEdit.value || f.extra_items !== undefined) ? {
      elec_peak_price: f.elec_tou ? f.elec_peak_price : undefined,
      elec_valley_price: f.elec_tou ? f.elec_valley_price : undefined,
      water_mode: f.water_mode === "monthly" ? "monthly" as const : "meter" as const,
      water_price: f.water_price, elec_price: f.elec_price, gas_price: f.gas_price,
      bill_water_amount: f.bill_water_amount,
      bill_elec_amount: f.bill_elec_amount,
      bill_gas_amount: f.bill_gas_amount,
      rent: f.rent, sanitation_fee: f.sanitation_fee, management_fee: f.management_fee,
      deposit_fee: depositDirty.value ? f.deposit_fee : undefined, extra_items: f.extra_items, total_amount: f.total_amount,
    } : {}
    const res = readingIsNew.value
      ? await createBill(f.room_id, f.period, { ...base, ...explicit })
      : await updateBill(f.id, { room_id: f.room_id, period: f.period, ...base, ...explicit })
    if (res.data?.code === 0) {
      toast(`已保存 ${f.room_no} ${f.period} 抄表读数${readingIsNew.value ? '（已生成账单）' : ''}`)
      rememberMeterPeriod(f.period)
      emit('saved')
      // 弹窗内连续抄表：记入本轮已抄集合，自动跳下一间本轮还没抄的；全部抄完才收弹窗。
      //
      // 为什么不再按「该账期没有账单」找下一间（2026-10-31 粉丝反馈）：水电表
      // 常不在一处，房东先抄一遍水（每间都建了账），再进来抄电。此时所有房间
      // 都已有账单，旧逻辑找不到「无账单」的房间，保存第一间后直接关弹窗，
      // 剩下每间都得重开一遍弹窗、重挑一次月份。按本轮会话的已抄集合找下一间，
      // 抄电这一轮同样能连续抄完。换账期或重开弹窗时集合清零。
      sessionDone.value.add(f.room_id)
      await loadReadingData()
      const next = readingCandidates.value.find((x) => !sessionDone.value.has(x.room.id))
      if (next) {
        selectReadingCandidate(next)
      } else {
        close()
        toast(`${readingPeriod.value} 全部房间已抄完`)
      }
    } else {
      readingError.value = res.data?.message || '保存失败'
    }
  } catch {
    readingError.value = '保存失败，请重试'
  } finally {
    saving.value = false
  }
}

function close() {
  emit('update:modelValue', false)
}
</script>
