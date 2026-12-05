<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="抄表记录" description="每月水/电/燃气表读数台账，独立于账单：空置房、非到期月的中间月份也能记；已开票的行会带出本期账单金额">
      <template #actions>
        <!-- 录入读数按「抄表」模块的操作档开放；抄表开票生成账单，要账单操作档 -->
        <template v-if="ledgerStore.canEdit('meters')">
          <button class="btn-ghost" @click="openForm()">录入读数</button>
          <button v-if="ledgerStore.canEdit('bills')" class="btn-brand" @click="showMetering = true">⚡ 抄表开票</button>
        </template>
      </template>
    </PageHeader>

    <!-- 筛选：桌面平铺，手机收成一行摘要 -->
    <FilterPanel ref="filterRef" :summary="metersFilterSummary" :active-count="metersFilterCount">
      <div class="flex flex-wrap items-center gap-3">
        <DateField v-model="periodFrom" type="month" class="!py-2 !w-[140px]" placeholder="账期开始" @change="load(1)" />
        <span class="text-xs text-muted-foreground shrink-0">至</span>
        <DateField v-model="periodTo" type="month" class="!py-2 !w-[140px]" placeholder="账期结束" @change="load(1)" />
        <select v-model="community" class="input-field !py-2 !w-auto max-w-[150px]" @change="onCommunityChange">
          <option value="">全部小区</option>
          <option v-for="c in communityOptions" :key="c" :value="c">{{ c }}</option>
        </select>
        <select v-model="roomId" class="input-field !py-2 !w-auto max-w-[150px]" @change="load(1)">
          <option :value="0">全部房源</option>
          <option v-for="r in roomOptions" :key="r.id" :value="r.id">{{ r.room_no }}</option>
        </select>
        <button class="btn-brand !py-2" @click="applyFilters">查询</button>
        <span class="ml-auto text-xs text-muted-foreground hidden sm:block">开票时会自动沉淀当期读数；读数倒挂（换表）按 0 计用量</span>
      </div>
    </FilterPanel>

    <div class="surface rounded-2xl overflow-hidden">
      <div v-if="loading" class="text-sm text-muted-foreground py-12 text-center">加载中…</div>
      <div v-else-if="records.length === 0" class="text-sm text-muted-foreground py-12 text-center">
        还没有抄表记录。点击右上角「录入读数」开始，抄表开票时也会自动记入这里。
      </div>
      <template v-else>
        <!-- 桌面端：表格 -->
        <div class="hidden md:block overflow-x-auto">
          <table class="w-full text-sm">
            <thead>
              <tr class="text-left text-muted-foreground border-b border-border bg-muted/40">
                <th class="py-3 px-4 font-medium">账期</th>
                <th class="py-3 px-4 font-medium">房号</th>
                <!-- 抄表时间（2026-10-30 粉丝反馈「水表能不能添加上抄时间」）：
                     账期回答「哪个月的表」，这一列回答「几号上门抄的」。 -->
                <th class="py-3 px-4 font-medium">抄表时间</th>
                <th class="py-3 px-4 font-medium">水表（读数 · 用量，吨）</th>
                <!-- 关掉电表/燃气表后，这两列不再出现（房东只用得上水表时是纯噪音） -->
                <th v-if="elecEnabled" class="py-3 px-4 font-medium">电表（读数 · 用量，度）</th>
                <th v-if="gasEnabled" class="py-3 px-4 font-medium">燃气表（读数 · 用量，方）</th>
                <th class="py-3 px-4 font-medium">本期账单</th>
                <th class="py-3 px-4 font-medium">表盘照片</th>
                <th class="py-3 px-4 font-medium">备注</th>
                <th class="py-3 px-4 font-medium text-right">操作</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="r in records" :key="r.id" class="hover:bg-muted/30 transition-colors">
                <td class="py-2.5 px-4 text-muted-foreground tabular-nums whitespace-nowrap">{{ r.period }}</td>
                <td class="py-2.5 px-4 font-semibold text-foreground whitespace-nowrap">{{ r.room_no }}</td>
                <td class="py-2.5 px-4 text-muted-foreground tabular-nums whitespace-nowrap">
                  <span v-if="r.read_at">{{ r.read_at }}</span>
                  <span v-else class="text-xs">未记</span>
                </td>
                <td class="py-2.5 px-4 tabular-nums whitespace-nowrap">
                  {{ fmtRead(r.water) }} 吨 <span class="text-xs" :class="usageClass(r, r.water, r.prev_water)">· 用 {{ fmtRead(r.usage_water) }} 吨</span>
                </td>
                <td v-if="elecEnabled" class="py-2.5 px-4 tabular-nums whitespace-nowrap">
                  {{ fmtRead(r.elec) }} 度 <span class="text-xs" :class="usageClass(r, r.elec, r.prev_elec)">· 用 {{ fmtRead(r.usage_elec) }} 度</span>
                </td>
                <td v-if="gasEnabled" class="py-2.5 px-4 tabular-nums whitespace-nowrap">
                  {{ fmtRead(r.gas) }} 方 <span class="text-xs" :class="usageClass(r, r.gas, r.prev_gas)">· 用 {{ fmtRead(r.usage_gas) }} 方</span>
                </td>
                <!-- 本期账单：开票后带出应收金额，自定义收费项目单列小字，
                     让新增的自定义项目在抄表记录里也看得见（2026-10-17 粉丝反馈） -->
                <td class="py-2.5 px-4 tabular-nums whitespace-nowrap">
                  <template v-if="r.bill_id">
                    <div class="text-foreground">￥{{ fmtRead(r.bill_total) }}</div>
                    <div v-if="r.bill_extra > 0" class="text-[11px] text-brand-600 dark:text-brand-300">含其他 ￥{{ fmtRead(r.bill_extra) }}</div>
                  </template>
                  <span v-else class="text-xs text-muted-foreground">未开票</span>
                </td>
                <td class="py-2.5 px-4 whitespace-nowrap">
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
                <td class="py-2.5 px-4 text-muted-foreground max-w-[200px] truncate" :title="r.note">{{ r.note || '—' }}</td>
                <td class="py-2.5 px-4 text-right whitespace-nowrap">
                  <button v-if="ledgerStore.canEdit('meters')" class="text-brand-600 dark:text-brand-300 hover:underline mr-3" @click="openForm(r)">修改</button>
                  <button v-if="ledgerStore.canFull('meters')" class="text-destructive hover:underline" @click="remove(r)">删除</button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <!-- 手机端：卡片列表 -->
        <div class="md:hidden p-2 space-y-1.5">
          <div v-for="r in records" :key="r.id" class="rounded-xl border border-border bg-surface/80 px-3 py-2.5 space-y-1.5">
            <div class="flex items-center justify-between gap-2">
              <div class="min-w-0">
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
              <div>水 {{ fmtRead(r.water) }} 吨 <span :class="usageClass(r, r.water, r.prev_water)">· 用 {{ fmtRead(r.usage_water) }} 吨</span></div>
              <div v-if="elecEnabled">电 {{ fmtRead(r.elec) }} 度 <span :class="usageClass(r, r.elec, r.prev_elec)">· 用 {{ fmtRead(r.usage_elec) }} 度</span></div>
              <div v-if="gasEnabled">燃气 {{ fmtRead(r.gas) }} 方 <span :class="usageClass(r, r.gas, r.prev_gas)">· 用 {{ fmtRead(r.usage_gas) }} 方</span></div>
              <div v-if="r.read_at" class="text-muted-foreground">抄表时间 {{ r.read_at }}</div>
              <div v-if="r.bill_id" class="text-brand-600 dark:text-brand-300">
                账单 ￥{{ fmtRead(r.bill_total) }}<span v-if="r.bill_extra > 0"> · 含其他 ￥{{ fmtRead(r.bill_extra) }}</span>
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
            <DateField v-model="form.period" type="month" />
          </div>
          <div>
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5">房间 *</label>
            <select v-model.number="form.room_id" class="input-field" required>
              <option v-for="r in allRooms" :key="r.id" :value="r.id">{{ roomLabelOf(r) }}</option>
            </select>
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
            <input v-model.number="form[m.key]" type="number" step="1" min="0" class="input-field" :placeholder="String(prevOf(m.key))" />
            <p class="text-[11px] text-muted-foreground mt-1 tabular-nums">上期 {{ fmtRead(prevOf(m.key)) }} {{ m.unit }}</p>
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
              <input v-model.number="form[m.amountKey]" type="number" step="0.01" min="0" class="input-field" placeholder="留空按读数算" />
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
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import CustomMetersCard from '../components/CustomMetersCard.vue'
import DateField from '../components/DateField.vue'
import FilterPanel from '../components/FilterPanel.vue'
import MeterPhotoPicker from '../components/MeterPhotoPicker.vue'
import MeterReadingModal from '../components/MeterReadingModal.vue'
import Modal from '../components/Modal.vue'
import PageHeader from '../components/PageHeader.vue'
import Pagination from '../components/Pagination.vue'
import { useLedgerStore } from '../stores/ledger'
import { toast } from '../utils/toast'
import { defaultBilling, fetchBillingDefaults, type BillingDefaults } from '../utils/billing'
import { lastMeterPeriod, rememberMeterPeriod } from '../utils/meter-period'
import {
  deleteMeterRecord, getAllRooms, getMeterRecords, upsertMeterRecord,
  type MeterRecord, type RoomView,
} from '../api/rental'

const ledgerStore = useLedgerStore()

// 表种启停（2026-10-30 粉丝反馈「用不到的功能能不能关掉（电表 燃气表）」）：
// 关掉的表在列表、录入表单、照片入口里一律不出现——房东只用得上水表时，
// 电表/燃气表那两列纯属噪音。开关来自计费默认接口（跟着台账走）。
const billingDefaults = ref<BillingDefaults>({ ...defaultBilling })
const elecEnabled = computed(() => billingDefaults.value.elecEnabled)
const gasEnabled = computed(() => billingDefaults.value.gasEnabled)

// 抄表照片归「抄表」模块：操作档能拍能删，查看档只能看（组件内部区分）。
const canEditMeters = computed(() => ledgerStore.canEdit('meters'))

// 照片按表种分别留档，三张表各有入口；label 用于文案（「水表照片」）。
// 关掉的表种不再给照片入口（没这块表就没必要拍表盘）。
const photoMeters = computed(() =>
  [
    { meter: 'water' as const, label: '水表' },
    { meter: 'elec' as const, label: '电表' },
    { meter: 'gas' as const, label: '燃气表' },
  ].filter((m) => (m.meter === 'elec' ? elecEnabled.value : m.meter === 'gas' ? gasEnabled.value : true)),
)

// 列表里的「照片 n」入口：记住当前查看的房间与账期，交给弹窗里的选择器加载
const showPhotos = ref(false)
const photoRoom = reactive({ room_id: 0, room_no: '', period: '' })
const photoTitle = computed(() => `表盘照片 · ${photoRoom.room_no} ${photoRoom.period}`)

function openPhotos(r: MeterRecord) {
  photoRoom.room_id = r.room_id
  photoRoom.room_no = r.room_no
  photoRoom.period = r.period
  showPhotos.value = true
}

const records = ref<MeterRecord[]>([])
const allRooms = ref<RoomView[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 20
const loading = ref(false)
// 账期区间（YYYY-MM 闭区间，两端可留空）+ 小区/村组 + 房源（随小区收窄）
const periodFrom = ref('')
const periodTo = ref('')
const community = ref('')
const roomId = ref(0)
const communityOptions = computed(() => [...new Set(allRooms.value.map((r) => r.community).filter(Boolean))])
const roomOptions = computed(() =>
  community.value ? allRooms.value.filter((r) => r.community === community.value) : allRooms.value,
)

function onCommunityChange() {
  if (roomId.value && !roomOptions.value.some((r) => r.id === roomId.value)) roomId.value = 0
  load(1)
}

// 手机端筛选摘要行与非默认条件数（徽标，账期区间常驻不计入）
const metersFilterSummary = computed(() =>
  [
    periodFrom.value && periodTo.value ? `${periodFrom.value} ~ ${periodTo.value}` : periodFrom.value || periodTo.value || '全部月份',
    community.value || '全部小区',
    roomId.value ? (allRooms.value.find((r) => r.id === roomId.value)?.room_no || '指定房源') : '全部房源',
  ].join(' · '),
)
// 徽标统计非默认条件：账期区间此前漏算（只填区间时徽标为 0）。
const metersFilterCount = computed(() =>
  (periodFrom.value || periodTo.value ? 1 : 0) + (community.value ? 1 : 0) + (roomId.value ? 1 : 0))

const filterRef = ref<InstanceType<typeof FilterPanel> | null>(null)

function applyFilters() {
  load(1)
  filterRef.value?.collapse()
}

const showForm = ref(false)
const showMetering = ref(false)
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

const readingBackwards = computed(() => {
  if (!formTouched.value) return false
  // 只看启用中的表：关掉的表可能是历史遗留的非零读数，不该弹出提醒。
  const keys = meterFields.value.map((m) => m.key)
  const prevMap = { water: formPrev.value?.water, elec: formPrev.value?.elec, gas: formPrev.value?.gas }
  return keys.some((k) => {
    const p = prevMap[k]
    const now = Number(form[k]) || 0
    return p !== undefined && now < p
  })
})

function prevOf(key: 'water' | 'elec' | 'gas'): number {
  return formPrev.value?.[key] ?? 0
}

function roomLabelOf(r: RoomView): string {
  const parts = [r.community, r.building, r.unit, r.floor ? r.floor + '层' : '', r.room_no]
  return parts.filter(Boolean).join(' ')
}

function fmtRead(v: number): string {
  return Number(v || 0).toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
}

// 用量小字：倒挂（读数小于上期而按 0 计）时给警示色，正常灰色。
function usageClass(r: MeterRecord, now: number, prev: number): string {
  if (now < prev) return 'text-amber-600 dark:text-amber-300'
  return 'text-muted-foreground'
}

function openForm(r?: MeterRecord) {
  formError.value = ''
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
    // 账期默认落在最近一次抄表的月份（水电表不在一处、分两遍抄时不用重挑）。
    form.period = lastMeterPeriod()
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

function today(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

// 从当前已加载记录里找同房间、账期早于表单月份的最近一条作参照；
// 找不到则回退房间抄表底数。仅用于表单提示。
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
      room_id: roomId.value || undefined,
      community: community.value || undefined,
    })
    if (res.data?.code === 0) {
      records.value = res.data.data.items || []
      total.value = res.data.data.total || 0
      page.value = p
    }
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!form.room_id || !form.period) {
    formError.value = '请选择房间与账期'
    return
  }
  saving.value = true
  formError.value = ''
  try {
    const res = await upsertMeterRecord({
      room_id: form.room_id, period: form.period,
      read_at: form.read_at,
      water: Number(form.water) || 0, elec: Number(form.elec) || 0, gas: Number(form.gas) || 0,
      note: form.note,
      bill_water_amount: Number(form.bill_water_amount) || 0,
      bill_elec_amount: Number(form.bill_elec_amount) || 0,
      bill_gas_amount: Number(form.bill_gas_amount) || 0,
    })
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

onMounted(async () => {
  // 表种开关与房间并行拉取：开关只影响渲染，不阻塞列表。
  const [defaults] = await Promise.all([fetchBillingDefaults(), loadRooms()])
  billingDefaults.value = defaults
  await load(1)
})
</script>
