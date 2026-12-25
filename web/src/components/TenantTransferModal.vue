<template>
  <Modal v-model="show" title="换房（转房）" wide :closable="!submitting">
    <div v-if="loading && !preview" class="py-10 text-center text-sm text-muted-foreground">正在读取旧房结算线索与可选房源…</div>
    <div v-else-if="error && !preview" class="rounded-xl border border-rose-500/30 bg-rose-500/5 p-3 text-sm text-rose-600 dark:text-rose-300">
      {{ error }}
      <div class="mt-3 flex justify-end"><button type="button" class="btn-ghost !px-3 !py-2 text-[13px]" @click="loadPreview('retry')">重试</button></div>
    </div>

    <!-- 换房完成 -->
    <div v-else-if="result" class="space-y-3">
      <p class="rounded-lg bg-emerald-500/10 px-3 py-2 text-[12px] leading-5 text-emerald-700 dark:text-emerald-300">{{ result.message }}</p>
      <section class="rounded-xl border border-border p-2.5 sm:p-3 space-y-2 text-xs">
        <div class="flex items-center justify-between gap-2">
          <span class="text-muted-foreground">旧房结算单</span>
          <span class="font-semibold text-foreground tabular-nums">{{ result.settlement_no }}</span>
        </div>
        <div class="flex items-center justify-between gap-2">
          <span class="text-muted-foreground">旧房应补 / 应退</span>
          <span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(result.due_amount) }} / ￥{{ formatMoney(result.refund_amount) }}</span>
        </div>
        <div class="flex items-center justify-between gap-2">
          <span class="text-muted-foreground">押金随迁至新房</span>
          <span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(result.deposit_carried) }}</span>
        </div>
        <div v-if="result.new_bill_id" class="flex items-center justify-between gap-2">
          <span class="text-muted-foreground">新房首期账单（{{ result.new_bill_period }}）</span>
          <span class="font-semibold text-foreground tabular-nums">租金 ￥{{ formatMoney(result.new_bill_rent) }} · 应缴 ￥{{ formatMoney(result.new_bill_payable) }}</span>
        </div>
        <p v-else-if="result.new_bill_skipped_reason" class="rounded-lg bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-700 dark:text-amber-300">{{ result.new_bill_skipped_reason }}</p>
        <div class="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2 text-[11px] text-muted-foreground">
          <span>已随迁：成员 {{ result.copied_members }} · 附件 {{ result.copied_attachments }} · 合同 {{ result.copied_contracts }} · 常设费用 {{ result.copied_fee_items }}<template v-if="result.account_moved"> · 登录账号</template></span>
          <span>新房：{{ result.new_room_label }}</span>
        </div>
        <p v-if="result.skipped_files > 0" class="text-[11px] text-amber-600 dark:text-amber-300">有 {{ result.skipped_files }} 个附件/合同源文件缺失，未复制，请到原租户档案手动下载。</p>
      </section>
      <div class="sticky bottom-0 -mx-2.5 flex justify-end border-t border-border bg-surface/95 px-2.5 py-2 sm:-mx-3 sm:px-3">
        <button type="button" class="btn-brand !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" @click="close">完成</button>
      </div>
    </div>

    <form v-else-if="preview" class="space-y-3" novalidate @submit.prevent="confirmTransfer">
      <section class="rounded-xl border border-border bg-muted/30 p-2.5 sm:p-3 space-y-2">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="min-w-0">
            <p class="text-sm font-semibold text-foreground">{{ preview.tenant.name }} <span class="font-normal text-muted-foreground">· 原房源 {{ preview.old_room.room_label || preview.old_room.room_no }}</span></p>
            <p class="mt-0.5 text-[11px] text-muted-foreground">确认后同一事务里完成：旧房退租结算 → 资料/成员/附件/合同/押金单迁入新房 → 新房首期按天账单。</p>
          </div>
          <div class="shrink-0">
            <label class="mb-1 block text-[11px] font-medium text-muted-foreground">换房日期</label>
            <DateField v-model="form.switch_date" type="date" :disabled="loading || submitting" @change="onDateOrRoomChange" />
          </div>
        </div>
        <div>
          <label class="mb-1 block text-[11px] font-medium text-muted-foreground">换入新房源 *</label>
          <select v-model.number="form.new_room_id" class="input-field !py-2" :disabled="loading || submitting" @change="onDateOrRoomChange">
            <option :value="0">请选择空房</option>
            <option v-for="r in preview.available_rooms" :key="r.id" :value="r.id">{{ r.room_label || r.room_no }}（默认租金 ￥{{ formatMoney(r.default_rent) }}）</option>
          </select>
          <p v-if="preview.available_rooms.length === 0" class="mt-1 text-[11px] text-amber-600 dark:text-amber-300">当前台账没有可换入的空房（有在租租户或已归档的房源不可选）。</p>
          <p v-else-if="preview.new_room && !preview.new_room.available" class="mt-1 text-[11px] text-rose-600 dark:text-rose-300">所选房源不可用：{{ preview.new_room.unavailable_reason }}</p>
        </div>
      </section>

      <div v-if="preview.shared_room" class="rounded-xl border border-amber-500/40 bg-amber-500/10 p-2.5 text-[11px] leading-5 text-amber-800 dark:text-amber-200">
        同房有多名在租租户，暂不支持一键换房；请先用「退租结算」分别办理。
      </div>
      <div v-if="preview.has_settlement" class="rounded-xl border border-rose-500/40 bg-rose-500/10 p-2.5 text-[11px] leading-5 text-rose-700 dark:text-rose-300">
        该租户已有退租结算单，不能再办理换房。
      </div>

      <!-- 按天折算参考 -->
      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <h3 class="mb-1.5 text-[13px] font-semibold text-foreground sm:text-sm">按天折算参考（{{ form.switch_date }} 换房）</h3>
        <div class="grid gap-2 sm:grid-cols-2">
          <div class="rounded-lg border border-border/70 bg-surface/70 p-2.5">
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs font-semibold text-foreground">旧房 · 住 {{ preview.old_cycle.days }} 天</span>
              <span class="text-xs font-semibold text-brand-600 dark:text-brand-300 tabular-nums">￥{{ formatMoney(preview.old_cycle.rent_reference) }}</span>
            </div>
            <p class="mt-1 text-[10px] leading-4 text-muted-foreground">
              {{ preview.old_cycle.start }} ~ {{ preview.old_cycle.end }}（整期 {{ preview.old_cycle.full_days }} 天，整期租金 ￥{{ formatMoney(preview.old_cycle.rent_base) }}）
            </p>
            <p v-if="preview.old_cycle.has_bill" class="mt-1 text-[10px] leading-4 text-amber-600 dark:text-amber-300">
              旧房 {{ preview.old_cycle.period }} 账期已有账单（应缴 ￥{{ formatMoney(preview.old_cycle.bill_payable || 0) }} / 已收 ￥{{ formatMoney(preview.old_cycle.bill_paid || 0) }}），请核对下方按天租金是否与已收重复。
            </p>
          </div>
          <div class="rounded-lg border border-border/70 bg-surface/70 p-2.5">
            <template v-if="preview.new_cycle && preview.new_room?.available">
              <div class="flex items-center justify-between gap-2">
                <span class="text-xs font-semibold text-foreground">新房 · 住 {{ preview.new_cycle.days }} 天</span>
                <span class="text-xs font-semibold text-brand-600 dark:text-brand-300 tabular-nums">￥{{ formatMoney(preview.new_cycle.rent_reference) }}</span>
              </div>
              <p class="mt-1 text-[10px] leading-4 text-muted-foreground">
                {{ preview.new_cycle.start }} ~ {{ preview.new_cycle.end }}（整期 {{ preview.new_cycle.full_days }} 天，整期租金 ￥{{ formatMoney(preview.new_cycle.rent_base) }}）
              </p>
              <p v-if="preview.new_cycle.has_bill" class="mt-1 text-[10px] leading-4 text-amber-600 dark:text-amber-300">
                新房 {{ preview.new_cycle.period }} 账期已有账单，将不会自动重复生成首期账单。
              </p>
            </template>
            <p v-else class="text-[11px] leading-5 text-muted-foreground">选择新房源后显示新房剩余天数的按天折算参考。</p>
          </div>
        </div>
        <p class="mt-1.5 text-[10px] leading-4 text-muted-foreground">天数按计费周期含首尾计算，沿用原租户的出账锚点（{{ preview.old_cycle.anchor_day || 1 }} 号）续期，后续账单节奏不变。</p>
      </section>

      <!-- 旧房末表读数 -->
      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <div class="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <div class="min-w-0">
            <h3 class="text-[13px] font-semibold text-foreground sm:text-sm">旧房末表读数</h3>
            <p class="text-[10px] text-muted-foreground">{{ readingMeta }}</p>
          </div>
          <button type="button" class="btn-ghost !px-2.5 !py-1.5 text-[11px] sm:!px-3 sm:!py-2 sm:text-xs" :disabled="!preview || loading || submitting" @click="recalculateMeterFees()">
            按末表重算水电燃气
          </button>
        </div>
        <p class="mb-1.5 text-[10px] leading-4 text-muted-foreground">换房时顺手抄末表，只保存到本次结算快照，不覆盖历史抄表；末表不得低于上期读数。</p>
        <div class="space-y-1.5">
          <div v-for="meter in meterRows" :key="meter.key" class="rounded-lg border border-border/70 bg-surface/70 p-2">
            <div class="mb-1 flex items-center justify-between gap-2">
              <span class="text-xs font-semibold text-foreground">{{ meter.label }}</span>
              <span v-if="meter.tou" class="rounded-md bg-brand-500/10 px-1.5 py-0.5 text-[10px] text-brand-600 dark:text-brand-300">峰谷分时</span>
            </div>
            <div class="grid grid-cols-2 gap-1.5 sm:grid-cols-4">
              <div>
                <span class="mb-0.5 block text-[10px] text-muted-foreground">上期读数</span>
                <span class="block text-xs text-foreground tabular-nums">{{ formatMeterNumber(meter.last, meter.key === 'water' ? 'water' : meter.key === 'gas' ? 'gas' : 'elec') }}{{ meterUnitSuffix(meter.unit) }}</span>
              </div>
              <label v-if="!meter.readonly" class="block">
                <span class="mb-0.5 block text-[10px] text-muted-foreground">末表读数</span>
                <input :value="meter.now" type="number" min="0" :step="meterInputStep(meter.key === 'water' ? 'water' : meter.key === 'gas' ? 'gas' : 'elec')" class="input-field !px-2 !py-1.5 text-right tabular-nums" @input="updateFinalReading(meter.key, $event)" />
              </label>
              <div v-else>
                <span class="mb-0.5 block text-[10px] text-muted-foreground">末表读数（峰+谷）</span>
                <span class="block text-xs text-foreground tabular-nums">{{ formatMeterNumber(meter.now, 'elec') }}{{ meterUnitSuffix(meter.unit) }}</span>
              </div>
              <div>
                <span class="mb-0.5 block text-[10px] text-muted-foreground">用量</span>
                <span class="block text-xs text-foreground tabular-nums">{{ formatMeterNumber(meter.usage, meter.key === 'water' ? 'water' : meter.key === 'gas' ? 'gas' : 'elec') }}{{ meterUnitSuffix(meter.unit) }}</span>
              </div>
              <div>
                <span class="mb-0.5 block text-[10px] text-muted-foreground">单价</span>
                <span class="block text-xs text-foreground tabular-nums">{{ meter.price == null ? '—' : `${formatMoney(meter.price)} 元/${meter.priceUnit}` }}</span>
              </div>
            </div>
          </div>
        </div>
        <p v-if="readingError" class="mt-1.5 rounded-lg bg-rose-500/10 px-2.5 py-1.5 text-[11px] text-rose-600 dark:text-rose-300">{{ readingError }}</p>
        <p v-else-if="form.auto_calc_fees" class="mt-1.5 text-[10px] text-emerald-700 dark:text-emerald-300">已按末表重算，确认时服务端会按同一口径复核。</p>
      </section>

      <!-- 旧房结算金额 -->
      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <div class="mb-1.5 flex items-center justify-between gap-2">
          <h3 class="text-[13px] font-semibold text-foreground sm:text-sm">旧房结算金额（按天租金已预填）</h3>
          <span class="text-[11px] text-muted-foreground">未结账单欠缴 ￥{{ formatMoney(preview.outstanding_total) }}</span>
        </div>
        <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">租金（按天）</span><input v-model.number="form.rent_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">水费</span><input v-model.number="form.water_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" @input="form.auto_calc_fees = false" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">电费</span><input v-model.number="form.electricity_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" @input="form.auto_calc_fees = false" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">燃气费</span><input v-model.number="form.gas_fee" type="number" min="0" :step="amountInputStep()" class="input-field" :placeholder="formatMoney(0)" @input="form.auto_calc_fees = false" /></label>
        </div>
        <p v-if="preview.unsettled_bills.length" class="mt-1.5 text-[10px] leading-4 text-muted-foreground">
          未结账单：<span v-for="(b, index) in preview.unsettled_bills" :key="b.id"><span v-if="index">、</span>{{ b.period }} 欠 ￥{{ formatMoney(b.arrears) }}</span>（只作核对参考，不并入本次结算金额）
        </p>
        <label class="mt-2 block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">换房备注（选填）</span><input v-model="form.note" class="input-field" maxlength="200" placeholder="如：租客中途换房、已核对水电" /></label>
      </section>

      <!-- 新房与押金 -->
      <section class="rounded-xl border border-border p-2.5 sm:p-3">
        <h3 class="mb-1.5 text-[13px] font-semibold text-foreground sm:text-sm">新房入住与押金</h3>
        <p class="mb-2 rounded-lg bg-muted/60 px-2.5 py-1.5 text-[11px] leading-4 text-muted-foreground">
          押金 ￥{{ formatMoney(preview.deposit.declared) }}<template v-if="preview.deposit.items?.length">（{{ preview.deposit.items.map((i) => `${i.name || '押金'} ￥${formatMoney(i.amount)}`).join('、') }}）</template>随迁至新房：旧房结算不重复退押金，新房首期账单不重复收押金。
        </p>
        <div class="grid grid-cols-3 gap-2">
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">水表底数</span><input v-model.number="form.init_water" type="number" min="0" :step="meterInputStep('water')" class="input-field" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">电表底数</span><input v-model.number="form.init_elec" type="number" min="0" :step="meterInputStep('elec')" class="input-field" /></label>
          <label class="block"><span class="mb-1 block text-[11px] font-medium text-muted-foreground">燃气底数</span><input v-model.number="form.init_gas" type="number" min="0" :step="meterInputStep('gas')" class="input-field" /></label>
        </div>
        <p class="mt-1 text-[10px] leading-4 text-muted-foreground">底数默认取新房最近一次读数/底数（入住、退房时顺手抄表就不用再爬一趟）；首期账单从底数起算、本期用量 0。</p>
        <div class="mt-2 grid gap-2 sm:grid-cols-2">
          <div>
            <label class="mb-1 block text-[11px] font-medium text-muted-foreground">新房到期日（选填）</label>
            <DateField v-model="form.lease_end_date" type="date" placeholder="留空 = 沿用原到期日" :disabled="submitting" />
          </div>
          <div v-if="canCreateBill">
            <label class="mb-1 block text-[11px] font-medium text-muted-foreground">新房首期租金（{{ preview.new_cycle?.days }} 天）</label>
            <input v-model.number="form.new_rent" type="number" min="0" :step="amountInputStep()" class="input-field" :disabled="!form.create_new_bill || submitting" />
          </div>
        </div>
        <label v-if="preview.new_cycle && preview.new_room?.available && !preview.new_cycle.has_bill" class="mt-2 flex items-center gap-2 text-xs text-foreground">
          <input v-model="form.create_new_bill" type="checkbox" class="h-4 w-4 accent-brand-600" :disabled="submitting" />
          自动生成新房 {{ preview.new_cycle.period }} 首期账单（按天折算，押金不重复收）
        </label>
      </section>

      <section class="rounded-xl border border-border bg-muted/30 p-2.5 sm:p-3">
        <div class="grid grid-cols-2 gap-2 text-xs">
          <div class="flex justify-between gap-2"><span class="text-muted-foreground">旧房费用合计</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(totals.charges) }}</span></div>
          <div class="flex justify-between gap-2"><span class="text-muted-foreground">抵扣额</span><span class="font-semibold text-foreground tabular-nums">￥{{ formatMoney(totals.offset) }}</span></div>
          <div class="col-span-2 mt-1 grid grid-cols-3 gap-2 border-t border-border pt-2">
            <div class="rounded-lg bg-rose-500/10 px-2.5 py-2"><span class="block text-[10px] text-rose-700 dark:text-rose-300">旧房应补</span><span class="text-sm font-bold text-rose-700 dark:text-rose-300 tabular-nums">￥{{ formatMoney(totals.due) }}</span></div>
            <div class="rounded-lg bg-emerald-500/10 px-2.5 py-2"><span class="block text-[10px] text-emerald-700 dark:text-emerald-300">旧房应退</span><span class="text-sm font-bold text-emerald-700 dark:text-emerald-300 tabular-nums">￥{{ formatMoney(totals.refund) }}</span></div>
            <div class="rounded-lg bg-brand-500/10 px-2.5 py-2"><span class="block text-[10px] text-brand-700 dark:text-brand-300">新房首期应缴</span><span class="text-sm font-bold text-brand-700 dark:text-brand-300 tabular-nums">￥{{ formatMoney(totals.newBill) }}</span></div>
          </div>
        </div>
        <p class="mt-1.5 text-[10px] leading-4 text-muted-foreground">旧房押金随迁不参与本次退补；新房首期账单仅含按天租金，水电从底数起算（用量 0）。</p>
      </section>

      <p v-if="error" class="rounded-lg bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-300">{{ error }}</p>

      <div class="sticky bottom-0 -mx-2.5 mt-3 flex gap-2 border-t border-border bg-surface/95 px-2.5 py-2 sm:-mx-3 sm:px-3">
        <button type="button" class="btn-ghost flex-1 !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="submitting" @click="close">取消</button>
        <button type="submit" class="btn-brand flex-[1.4] !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="submitting || loading || !canConfirm">
          {{ submitting ? '换房中…' : '确认换房' }}
        </button>
      </div>
    </form>
  </Modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import request from '../api/request'
import type { Tenant } from '../api/rental'
import { useLedgerStore } from '../stores/ledger'
import { toast } from '../utils/toast'
import { amountInputStep, formatMeterNumber, formatMoney, meterInputStep, meterUnitSuffix, type MeterKind } from '../utils/meterDisplay'
import DateField from './DateField.vue'
import Modal from './Modal.vue'

interface FinalReading {
  water: number
  elec: number
  gas: number
  elec_peak?: number | null
  elec_valley?: number | null
  water_last?: number | null
  elec_last?: number | null
  gas_last?: number | null
  elec_peak_last?: number | null
  elec_valley_last?: number | null
  water_price?: number | null
  elec_price?: number | null
  gas_price?: number | null
  elec_peak_price?: number | null
  elec_valley_price?: number | null
  water_mode?: string
  elec_tou?: boolean
  source?: string
  period?: string
  read_at?: string
  missing?: boolean
}

type ReadingKey = 'water' | 'elec' | 'gas' | 'elec_peak' | 'elec_valley'

interface MeterRow {
  key: ReadingKey
  label: string
  unit: string
  priceUnit: string
  last: number
  now: number
  usage: number
  price: number | null
  readonly?: boolean
  tou?: boolean
}

interface CycleInfo {
  period: string
  start: string
  end: string
  full_days: number
  days: number
  anchor_day: number
  rent_base: number
  rent_reference: number
  has_bill: boolean
  bill_id?: number
  bill_payable?: number
  bill_paid?: number
}

interface RoomOption {
  id: number
  room_no: string
  room_label: string
  default_rent: number
  available: boolean
  unavailable_reason?: string
}

interface Preview {
  confirmed: boolean
  tenant: { id: number; name: string; active: boolean }
  old_room: { id: number; room_no: string; room_label: string }
  switch_date: string
  shared_room: boolean
  has_settlement: boolean
  final_reading: FinalReading
  unsettled_bills: { id: number; period: string; tenant_name: string; payable: number; paid_amount: number; arrears: number; eligible_for_tenant: boolean }[]
  outstanding_total: number
  deposit: { declared: number; billed: number; paid_allocated: number; photo_count: number; items: { name: string; amount: number }[] }
  suggested: { deposit_received: number; rent: number; water: number; electricity: number; gas: number }
  old_cycle: CycleInfo
  new_room?: RoomOption
  new_cycle?: CycleInfo
  new_init_reading?: { water: number; elec: number; gas: number }
  available_rooms: RoomOption[]
  notice: string
}

interface TransferResult {
  message: string
  new_room_label: string
  settlement_no: string
  refund_amount: number
  due_amount: number
  deposit_carried: number
  new_bill_id?: number
  new_bill_period?: string
  new_bill_payable?: number
  new_bill_rent?: number
  new_bill_skipped_reason?: string
  copied_members: number
  copied_attachments: number
  copied_contracts: number
  copied_fee_items: number
  skipped_files: number
  account_moved: boolean
}

interface ApiEnvelope<T> { code: number; message: string; data: T }

const props = defineProps<{ modelValue: boolean; tenant: Tenant | null }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean]; confirmed: [] }>()
const ledgerStore = useLedgerStore()
const show = computed({ get: () => props.modelValue, set: (value: boolean) => emit('update:modelValue', value) })

const loading = ref(false)
const submitting = ref(false)
const error = ref('')
const readingError = ref('')
const preview = ref<Preview | null>(null)
const result = ref<TransferResult | null>(null)
let previewRequestId = 0

const form = ref({
  switch_date: '',
  new_room_id: 0,
  final_reading: { water: 0, elec: 0, gas: 0, elec_peak: null as number | null, elec_valley: null as number | null },
  auto_calc_fees: false,
  water_fee: 0,
  electricity_fee: 0,
  gas_fee: 0,
  rent_fee: 0,
  offset_amount: 0,
  init_water: 0,
  init_elec: 0,
  init_gas: 0,
  lease_end_date: '',
  new_rent: 0,
  create_new_bill: true,
  note: '',
})

function today(): string {
  const now = new Date()
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`
}

function round2(value: number): number {
  return Math.round((Number(value) + Number.EPSILON) * 100) / 100
}

function numberValue(value: number | null | undefined): number {
  return Number(value || 0)
}

const amountOf = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0)

function meterKind(key: ReadingKey): MeterKind {
  return key === 'water' ? 'water' : key === 'gas' ? 'gas' : 'elec'
}

function readingUsage(last: number, now: number): number {
  return round2(Math.max(0, numberValue(now) - numberValue(last)))
}

function ledgerParams(): { ledger_id?: number } {
  const id = ledgerStore.currentLedgerId
  return id ? { ledger_id: id } : {}
}

function applyFinalReading(data: Preview) {
  const reading = data.final_reading
  const water = reading.missing ? numberValue(reading.water_last) : numberValue(reading.water)
  const elec = reading.missing ? numberValue(reading.elec_last) : numberValue(reading.elec)
  const gas = reading.missing ? numberValue(reading.gas_last) : numberValue(reading.gas)
  form.value.final_reading = {
    water,
    elec,
    gas,
    elec_peak: reading.elec_peak != null ? numberValue(reading.elec_peak) : null,
    elec_valley: reading.elec_valley != null ? numberValue(reading.elec_valley) : null,
  }
  form.value.auto_calc_fees = false
  readingError.value = ''
}

function applyPreviewData(data: Preview, mode: 'open' | 'change' | 'retry') {
  preview.value = data
  if (mode === 'open') {
    form.value.new_room_id = 0
  }
  applyFinalReading(data)
  form.value.water_fee = data.suggested?.water || 0
  form.value.electricity_fee = data.suggested?.electricity || 0
  form.value.gas_fee = data.suggested?.gas || 0
  if (form.value.auto_calc_fees) recalculateMeterFees(false)
  form.value.rent_fee = data.old_cycle?.rent_reference || 0
  if (data.new_cycle && data.new_room?.available) {
    form.value.new_rent = data.new_cycle.rent_reference || 0
    const init = data.new_init_reading
    if (init && (mode === 'open' || mode === 'change')) {
      form.value.init_water = round2(numberValue(init.water))
      form.value.init_elec = round2(numberValue(init.elec))
      form.value.init_gas = round2(numberValue(init.gas))
    }
  }
  if (mode === 'open') {
    form.value.lease_end_date = ''
    form.value.offset_amount = 0
    form.value.note = ''
    form.value.create_new_bill = true
  }
}

async function loadPreview(mode: 'open' | 'change' | 'retry') {
  const tenant = props.tenant
  if (!tenant) return
  const requestId = ++previewRequestId
  if (mode === 'open' && !form.value.switch_date) form.value.switch_date = today()
  loading.value = true
  error.value = ''
  try {
    const params: Record<string, string | number> = { ...ledgerParams(), switch_date: form.value.switch_date || today() }
    if (form.value.new_room_id > 0) params.new_room_id = form.value.new_room_id
    const response = await request.get<ApiEnvelope<Preview>>(`/api/rental/tenants/${tenant.id}/transfer/preview`, { params })
    if (requestId !== previewRequestId) return
    if (response.data.code !== 0 || !response.data.data) {
      error.value = response.data.message || '读取换房预览失败'
      return
    }
    applyPreviewData(response.data.data, mode)
  } catch (err: any) {
    if (requestId !== previewRequestId) return
    error.value = err.response?.data?.message || '读取换房预览失败，请重试'
  } finally {
    if (requestId === previewRequestId) loading.value = false
  }
}

function onDateOrRoomChange() {
  if (!preview.value || submitting.value) return
  void loadPreview('change')
}

watch(() => [props.modelValue, props.tenant?.id] as const, ([open, id]) => {
  previewRequestId += 1
  if (open && id) {
    preview.value = null
    result.value = null
    error.value = ''
    form.value.switch_date = today()
    form.value.new_room_id = 0
    form.value.rent_fee = 0
    form.value.auto_calc_fees = false
    void loadPreview('open')
  } else {
    loading.value = false
  }
}, { immediate: true })

const readingMeta = computed(() => {
  const reading = preview.value?.final_reading
  if (!reading || reading.missing) return '暂无末表记录'
  const source = reading.source === 'meter_record' ? '抄表台账' : reading.source === 'bill' ? '账单快照' : '手工记录'
  return [source, reading.period, reading.read_at].filter(Boolean).join(' · ')
})

const hasTOU = computed(() => {
  const reading = preview.value?.final_reading
  return !!reading && (!!reading.elec_tou || reading.elec_peak != null || reading.elec_valley != null)
})

const elecTotal = computed(() => {
  if (!hasTOU.value) return numberValue(form.value.final_reading.elec)
  return round2(numberValue(form.value.final_reading.elec_peak) + numberValue(form.value.final_reading.elec_valley))
})

const meterRows = computed<MeterRow[]>(() => {
  const reading = preview.value?.final_reading
  if (!reading) return []
  const rows: MeterRow[] = [
    {
      key: 'water', label: '水表', unit: '吨', priceUnit: reading.water_mode === 'monthly' ? '月' : '吨',
      last: numberValue(reading.water_last), now: numberValue(form.value.final_reading.water),
      usage: readingUsage(numberValue(reading.water_last), numberValue(form.value.final_reading.water)),
      price: reading.water_price == null ? null : numberValue(reading.water_price),
    },
    {
      key: 'elec', label: '电表', unit: '度', priceUnit: '度',
      last: numberValue(reading.elec_last), now: elecTotal.value,
      usage: readingUsage(numberValue(reading.elec_last), elecTotal.value),
      price: hasTOU.value ? null : (reading.elec_price == null ? null : numberValue(reading.elec_price)),
      readonly: hasTOU.value, tou: hasTOU.value,
    },
    {
      key: 'gas', label: '燃气表', unit: '方', priceUnit: '方',
      last: numberValue(reading.gas_last), now: numberValue(form.value.final_reading.gas),
      usage: readingUsage(numberValue(reading.gas_last), numberValue(form.value.final_reading.gas)),
      price: reading.gas_price == null ? null : numberValue(reading.gas_price),
    },
  ]
  if (hasTOU.value) {
    rows.push(
      {
        key: 'elec_peak', label: '电表（峰）', unit: '度', priceUnit: '度',
        last: numberValue(reading.elec_peak_last), now: numberValue(form.value.final_reading.elec_peak),
        usage: readingUsage(numberValue(reading.elec_peak_last), numberValue(form.value.final_reading.elec_peak)),
        price: reading.elec_peak_price == null ? null : numberValue(reading.elec_peak_price),
      },
      {
        key: 'elec_valley', label: '电表（谷）', unit: '度', priceUnit: '度',
        last: numberValue(reading.elec_valley_last), now: numberValue(form.value.final_reading.elec_valley),
        usage: readingUsage(numberValue(reading.elec_valley_last), numberValue(form.value.final_reading.elec_valley)),
        price: reading.elec_valley_price == null ? null : numberValue(reading.elec_valley_price),
      },
    )
  }
  return rows
})

function updateFinalReading(key: ReadingKey, event: Event) {
  const value = Number((event.target as HTMLInputElement).value)
  form.value.final_reading[key] = Number.isFinite(value) ? value : 0
  if (form.value.auto_calc_fees) recalculateMeterFees(false)
  else readingError.value = ''
}

function validateReadings(): string {
  const reading = preview.value?.final_reading
  if (!reading) return '请先读取换房预览'
  const values: { name: string; value: number; last: number }[] = [
    { name: '水表末表', value: numberValue(form.value.final_reading.water), last: numberValue(reading.water_last) },
    { name: '电表末表', value: elecTotal.value, last: numberValue(reading.elec_last) },
    { name: '燃气末表', value: numberValue(form.value.final_reading.gas), last: numberValue(reading.gas_last) },
  ]
  if (hasTOU.value) {
    values.push(
      { name: '峰时末表', value: numberValue(form.value.final_reading.elec_peak), last: numberValue(reading.elec_peak_last) },
      { name: '谷时末表', value: numberValue(form.value.final_reading.elec_valley), last: numberValue(reading.elec_valley_last) },
    )
  }
  for (const item of values) {
    if (!Number.isFinite(item.value) || item.value < 0) return `${item.name}不能为负数或无效数字`
    if (item.value < item.last) return `${item.name}不能低于上期读数`
  }
  return ''
}

function recalculateMeterFees(notify = true) {
  const reading = preview.value?.final_reading
  if (!reading) return
  const message = validateReadings()
  if (message) {
    readingError.value = message
    return
  }
  const waterUsage = readingUsage(numberValue(reading.water_last), numberValue(form.value.final_reading.water))
  const elecUsage = readingUsage(numberValue(reading.elec_last), elecTotal.value)
  const gasUsage = readingUsage(numberValue(reading.gas_last), numberValue(form.value.final_reading.gas))
  form.value.water_fee = reading.water_mode === 'monthly'
    ? round2(numberValue(reading.water_price))
    : round2(waterUsage * numberValue(reading.water_price))
  if (hasTOU.value) {
    const peakUsage = readingUsage(numberValue(reading.elec_peak_last), numberValue(form.value.final_reading.elec_peak))
    const valleyUsage = readingUsage(numberValue(reading.elec_valley_last), numberValue(form.value.final_reading.elec_valley))
    form.value.electricity_fee = round2(peakUsage * numberValue(reading.elec_peak_price) + valleyUsage * numberValue(reading.elec_valley_price))
  } else {
    form.value.electricity_fee = round2(elecUsage * numberValue(reading.elec_price))
  }
  form.value.gas_fee = round2(gasUsage * numberValue(reading.gas_price))
  form.value.auto_calc_fees = true
  readingError.value = ''
  if (notify) toast('已按末表重算水电燃气')
}

const canCreateBill = computed(() => !!preview.value?.new_cycle && !!preview.value?.new_room?.available && !preview.value?.new_cycle?.has_bill)

const totals = computed(() => {
  const f = form.value
  const charges = round2(amountOf(f.water_fee) + amountOf(f.electricity_fee) + amountOf(f.gas_fee) + amountOf(f.rent_fee))
  const offset = round2(amountOf(f.offset_amount))
  const newBill = f.create_new_bill && canCreateBill.value ? round2(amountOf(f.new_rent)) : 0
  return {
    charges, offset, newBill,
    refund: round2(Math.max(0, offset - charges)),
    due: round2(Math.max(0, charges - offset)),
  }
})

const canConfirm = computed(() => {
  const p = preview.value
  return !!p && !loading.value && !submitting.value && p.tenant.active && !p.shared_room && !p.has_settlement &&
    !!p.new_room && p.new_room.available && p.switch_date === form.value.switch_date
})

async function confirmTransfer() {
  const tenant = props.tenant
  if (!tenant || submitting.value || loading.value || !canConfirm.value) return
  submitting.value = true
  error.value = ''
  readingError.value = ''
  try {
    const readingMessage = validateReadings()
    if (readingMessage) {
      readingError.value = readingMessage
      return
    }
    const response = await request.post<ApiEnvelope<TransferResult>>(`/api/rental/tenants/${tenant.id}/transfer`, {
      new_room_id: form.value.new_room_id,
      switch_date: form.value.switch_date,
      final_reading: {
        water: numberValue(form.value.final_reading.water),
        elec: elecTotal.value,
        gas: numberValue(form.value.final_reading.gas),
        elec_peak: hasTOU.value ? numberValue(form.value.final_reading.elec_peak) : null,
        elec_valley: hasTOU.value ? numberValue(form.value.final_reading.elec_valley) : null,
      },
      auto_calc_fees: form.value.auto_calc_fees,
      water_fee: amountOf(form.value.water_fee),
      electricity_fee: amountOf(form.value.electricity_fee),
      gas_fee: amountOf(form.value.gas_fee),
      rent_fee: amountOf(form.value.rent_fee),
      offset_amount: amountOf(form.value.offset_amount),
      init_water: amountOf(form.value.init_water),
      init_elec: amountOf(form.value.init_elec),
      init_gas: amountOf(form.value.init_gas),
      lease_end_date: form.value.lease_end_date || '',
      create_new_bill: form.value.create_new_bill && canCreateBill.value,
      new_rent: canCreateBill.value ? amountOf(form.value.new_rent) : null,
      note: form.value.note,
    }, { params: ledgerParams() })
    if (response.data.code !== 0 || !response.data.data) {
      error.value = response.data.message || '换房失败'
      return
    }
    result.value = response.data.data
    toast('换房完成')
    emit('confirmed')
  } catch (err: any) {
    error.value = err.response?.data?.message || '换房失败，请重试'
  } finally {
    submitting.value = false
  }
}

function close() {
  if (!submitting.value) show.value = false
}
</script>