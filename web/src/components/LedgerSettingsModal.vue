<template>
  <Modal v-model="visible" :title="`台账设置${ledger ? '：' + ledger.name : ''}`">
    <div class="space-y-4">
      <!-- 名称（仅管理者可改） -->
      <div>
        <label class="block text-sm font-medium text-foreground mb-1.5">台账名称</label>
        <div class="flex items-center gap-2">
          <input v-model="name" class="input-field flex-1" maxlength="50" :disabled="!isOwner" />
          <button v-if="isOwner" type="button" class="btn-ghost shrink-0" :disabled="savingName" @click="saveName">保存</button>
        </div>
      </div>

      <div v-if="loading" class="py-6 text-center text-sm text-muted-foreground">加载中…</div>

      <template v-else>
        <!-- 字段区独立滚动：手机端 11 个设置项一屏放不下，但不能把操作按钮顶出屏幕
             （2026-10-10 手机端实测：原来是整个面板滚动，保存按钮被顶到 1600px 处）。 -->
        <div class="space-y-3 overflow-y-auto -mr-1 pr-1 max-h-[46dvh] sm:max-h-[52dvh]">
        <div class="rounded-2xl bg-muted/60 px-4 py-3 text-xs leading-5 text-muted-foreground">
          水价、电价、气价、缴费周期这些计费口径<strong class="text-foreground">按台账各自一套</strong>：本台账没设置的项跟随系统级默认值。
          {{ isOwner ? '改完点「保存设置」即可。' : '只有台账管理者能修改，你可以看到当前生效值。' }}
        </div>

        <div v-for="group in SETTING_GROUPS" :key="group.title" class="space-y-3">
          <div class="text-xs font-bold text-muted-foreground uppercase tracking-widest">{{ group.title }}</div>
          <div v-for="item in group.items" :key="item.key" class="space-y-1">
            <div class="flex items-center gap-2">
              <label class="text-sm font-medium text-foreground">{{ item.label }}</label>
              <span
                class="badge !px-1.5 !py-0 text-[10px]"
                :class="overrides[item.key] !== undefined ? 'bg-brand-500/15 text-brand-600 dark:text-brand-300' : 'bg-muted text-muted-foreground'"
              >{{ overrides[item.key] !== undefined ? '本台账自定义' : '跟随系统' }}</span>
            </div>
            <select v-if="item.type === 'select'" v-model="form[item.key]" class="input-field" :disabled="!isOwner">
              <option v-for="opt in item.options" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
            </select>
            <input
              v-else
              v-model="form[item.key]"
              class="input-field"
              :type="item.type === 'int' ? 'number' : 'text'"
              :maxlength="item.maxlength"
              :placeholder="item.placeholder"
              :disabled="!isOwner"
            />
            <p class="text-[11px] text-muted-foreground">{{ item.hint }}</p>
          </div>
        </div>

        </div>

        <div v-if="isOwner" class="flex items-center gap-3 pt-3 border-t border-border">
          <button type="button" class="flex-1 px-4 py-2.5 rounded-xl text-sm font-semibold bg-brand-500 text-white hover:bg-brand-600 transition-colors disabled:opacity-60" :disabled="saving" @click="saveSettings">
            {{ saving ? '保存中…' : '保存设置' }}
          </button>
          <button type="button" class="px-4 py-2.5 rounded-xl text-sm font-semibold text-muted-foreground hover:bg-muted transition-colors" :disabled="saving" @click="resetSettings">
            恢复跟随系统
          </button>
        </div>

        <!-- 改回个人台账（2026-12-12 方案A）：给「转错了/不协作了」留一条退路 -->
        <div v-if="isOwner && ledger && ledger.kind === 'shared' && ledger.member_count <= 1" class="rounded-2xl bg-muted/60 px-4 py-3 space-y-2">
          <div class="text-xs text-muted-foreground leading-5">
            不需要多人一起管了？可以把它改回只有自己能用的个人台账：数据原地保留，邀请链接立即失效。
          </div>
          <button type="button" class="btn-ghost w-full !py-2 text-xs" :disabled="unsharing" @click="confirmUnshareOpen = true">
            {{ unsharing ? '处理中…' : '改回个人台账（仅自己使用）' }}
          </button>
        </div>

        <!-- 删除共同台账（个人台账不可删、有数据不可删，后端会拦） -->
        <button
          v-if="isOwner && ledger && ledger.kind === 'shared'"
          type="button"
          class="w-full px-4 py-2.5 rounded-xl text-sm font-semibold text-destructive hover:bg-destructive/10 transition-colors"
          @click="askDelete"
        >
          删除这个共同台账
        </button>
      </template>
    </div>
  </Modal>

  <!-- 删除共同台账（方案 A）：第一步展示将删数据统计 + 不可恢复警告，第二步勾选确认后才可删 -->
  <Modal v-model="confirmOpen" :title="deleteStep === 1 ? '删除共同台账？' : '再次确认：删除后无法恢复'">
    <div class="space-y-3">
      <div v-if="previewLoading" class="py-6 text-center text-sm text-muted-foreground">正在统计台账数据…</div>
      <template v-else-if="deleteStep === 1">
        <p class="text-sm text-muted-foreground">
          将删除「<strong class="text-foreground">{{ ledger?.name }}</strong>」及其中<strong class="text-foreground">全部数据</strong>，成员会立即失去访问权限。
        </p>
        <ul v-if="deleteStats.length" class="rounded-xl border border-border divide-y divide-border text-xs">
          <li v-for="st in deleteStats" :key="st.key" class="flex items-center justify-between px-3 py-1.5">
            <span class="text-muted-foreground">{{ st.label }}</span>
            <span class="tabular-nums font-semibold text-foreground">{{ st.count }}</span>
          </li>
        </ul>
        <p v-else class="text-xs text-muted-foreground">该台账里没有业务数据。</p>
        <p class="text-xs text-destructive leading-relaxed">⚠️ 删除后无法恢复：房源、租户、合同、账单、收款流水与凭证会被一并清除。</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="confirmOpen = false">取消</button>
          <button type="button" class="flex-1 px-4 py-2.5 rounded-lg text-white text-sm font-medium bg-destructive hover:brightness-110" @click="deleteStep = 2; deleteAck = false">
            继续删除
          </button>
        </div>
      </template>
      <template v-else>
        <p class="text-sm text-muted-foreground">
          再次确认：将<strong class="text-destructive">永久删除</strong>「{{ ledger?.name }}」的全部数据，<strong class="text-destructive">删除后无法恢复</strong>。
        </p>
        <label class="flex items-start gap-2 text-sm text-foreground cursor-pointer select-none">
          <input v-model="deleteAck" type="checkbox" class="mt-0.5 h-4 w-4 shrink-0 accent-destructive" />
          <span>我已知晓：该台账的全部数据会被删除，<strong>删除后无法恢复</strong></span>
        </label>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" :disabled="deleting" @click="deleteStep = 1">上一步</button>
          <button type="button" class="flex-1 px-4 py-2.5 rounded-lg text-white text-sm font-medium bg-destructive hover:brightness-110 disabled:opacity-40 disabled:cursor-not-allowed" :disabled="!deleteAck || deleting" @click="doDelete">
            {{ deleting ? '删除中…' : '永久删除' }}
          </button>
        </div>
      </template>
    </div>
  </Modal>

  <ConfirmDialog
    v-model="confirmUnshareOpen"
    title="改回个人台账？"
    message="改回后只有你自己能用，已生成的邀请链接立即失效；台账里的房源、租户、账单都原地保留。"
    confirm-text="改回个人台账"
    @confirm="doUnshare"
  />
</template>

<script setup lang="ts">
// 台账设置：改名 + 按台账的租房设置（11 个 rental_* 键）+ 删除共同台账。
// 读=该台账正式成员，写=该台账管理者（后端逐接口判定，这里只是界面门禁）。
import { computed, ref, watch } from 'vue'
import Modal from './Modal.vue'
import ConfirmDialog from './ConfirmDialog.vue'
import {
  deleteLedger, getLedgerDeletePreview, getLedgerSettings, resetLedgerSettings, unshareLedger, updateLedger, updateLedgerSettings,
  type LedgerSettingsPayload, type LedgerView,
} from '../api/ledger'
import { toast } from '../utils/toast'
import { cycleMonths, payCycleOptions } from '../utils/cycle'

interface SettingOption { value: string; label: string }
interface SettingDef {
  key: string
  label: string
  type: 'string' | 'int' | 'select'
  hint: string
  options?: SettingOption[]
  maxlength?: number
  placeholder?: string
}
interface SettingGroup { title: string; items: SettingDef[] }

/** 与后端 registerConfigs 登记的键、中文标签一一对应，按用途分组。 */
const SETTING_GROUPS: SettingGroup[] = [
  {
    // 表种开关放第一组：它决定下面「计费单价」里哪些项还有意义
    // （关掉电表后电价填了也用不上），先开关后单价符合使用顺序。
    // 2026-10-30 粉丝反馈「能不能把用不到的功能关掉（电表 燃气表）」。
    title: '表种',
    items: [
      {
        key: 'rental_water_enabled', label: '启用水表', type: 'select',
        hint: '关掉后抄表记录、抄表开票、账单列表与编辑、房源表单都不再出现水表，新生成的账单也不再收水费；已开出的账单是快照，金额与单据不变。远程水表需要锂电池与定期维护、个人物业成本较高时可按需关闭；水对初期消防有兜底作用，消防完善的小区可自行取舍。',
        options: [
          { value: 'true', label: '启用（抄水表、收水费）' },
          { value: 'false', label: '关闭（用不到水表）' },
        ],
      },
      {
        key: 'rental_elec_enabled', label: '启用电表', type: 'select',
        hint: '关掉后抄表记录、抄表开票、账单列表与编辑、房源表单都不再出现电表，新生成的账单也不再收电费；已开出的账单是快照，金额与单据不变。',
        options: [
          { value: 'true', label: '启用（抄电表、收电费）' },
          { value: 'false', label: '关闭（用不到电表）' },
        ],
      },
      {
        key: 'rental_gas_enabled', label: '启用燃气表', type: 'select',
        hint: '关掉后抄表记录、抄表开票、账单列表与编辑、房源表单都不再出现燃气表，新生成的账单也不再收燃气费；已开出的账单是快照，金额与单据不变。',
        options: [
          { value: 'true', label: '启用（抄燃气表、收燃气费）' },
          { value: 'false', label: '关闭（用不到燃气表）' },
        ],
      },
    ],
  },
  {
    title: '计费单价',
    items: [
      { key: 'rental_water_price', label: '水费单价（元/吨）', type: 'string', hint: '按吨计费时的默认水价。' },
      {
        key: 'rental_water_mode', label: '水费计费方式', type: 'select',
        hint: '按吨按用量计费，或包月固定金额。',
        options: [
          { value: 'meter', label: '按吨计价（元/吨）' },
          { value: 'monthly', label: '包月（元/月）' },
        ],
      },
      { key: 'rental_water_monthly_fee', label: '水费包月金额（元/月）', type: 'string', hint: '计费方式为包月时的默认金额。' },
      { key: 'rental_elec_price', label: '电费单价（元/度）', type: 'string', hint: '生成账单时的默认电价。' },
      { key: 'rental_elec_peak_price', label: '峰时电价（元/度）', type: 'string', hint: '启用峰谷分时电价的房源，默认峰段单价。' },
      { key: 'rental_elec_valley_price', label: '谷时电价（元/度）', type: 'string', hint: '启用峰谷分时电价的房源，默认谷段单价。' },
      { key: 'rental_gas_price', label: '燃气单价（元/方）', type: 'string', hint: '生成账单时的默认气价。' },
    ],
  },
  {
    title: '缴费与提醒',
    items: [
      {
        key: 'rental_pay_cycle', label: '缴费周期', type: 'select',
        hint: '月付每月一张账单；两月付/季付/半年付/年付每 2/3/6/12 个月收一次固定费，水电梯度仍按月抄。',
        // 选项从 utils/cycle.ts 的 payCycleOptions 派生（与后端 ConfigDef.Options、
        // cycleLabel 同一张词表），新增周期时只改那一处，系统配置与台账配置不会走偏。
        options: payCycleOptions.map((o) => ({ value: o.value, label: `${o.label}（每 ${cycleMonths(o.value)} 个月一张账单）` })),
      },
      { key: 'rental_pay_day', label: '缴费日（每月几号）', type: 'int', hint: '每期收租日期，1-31 号，0 = 不提醒；当月没有这一天按月末算。' },
      { key: 'rental_remind_days', label: '缴费提前提醒天数', type: 'int', hint: '缴费日前 N 天开始提醒，0 = 当天提醒。' },
      {
        // 用 select 而不是新增一个 bool 类型：本弹窗的渲染分支只有
        // select / int / text 三种，加 bool 要动它的类型与模板；
        // 而台账设置接口存的就是字符串，select 天然合适、也不引新分支。
        key: 'rental_carryover_enabled', label: '少交多交结转次月', type: 'select',
        // 默认关闭是刻意的（用户确认）：老用户账单金额一个子都不变，
        // 要用的房东自己在这里开；开启后只影响**开启之后新生成**的账单。
        hint: '开启后，上期少交的钱自动加进本期应缴、多交的自动抵扣本期应缴（例如 1 月欠 50，2 月应缴 = 费用 + 50）。默认关闭；开启只影响之后新生成的账单，历史账单不变。',
        options: [
          { value: 'false', label: '关闭（默认，账单金额不变）' },
          { value: 'true', label: '开启（上期差额自动带入本期）' },
        ],
      },
    ],
  },
  {
    title: '单据抬头',
    items: [
      { key: 'rental_property_name', label: '单据抬头（出租方名称）', type: 'string', hint: '打印收费单据时显示的出租方/物业名称。', maxlength: 100, placeholder: '例如：城东公寓管理处' },
      { key: 'rental_contact', label: '单据联系电话', type: 'string', hint: '打印收费单据时显示的联系电话。', maxlength: 50, placeholder: '例如：13800000000' },
      { key: 'rental_receipt_note', label: '单据底部备注', type: 'string', hint: '打印收费单据时显示在底部的提示文字。', maxlength: 200, placeholder: '例如：请于每月 5 日前缴纳' },
    ],
  },
]

const props = defineProps<{
  modelValue: boolean
  ledger: LedgerView | null
}>()
const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  changed: []
}>()

const visible = ref(props.modelValue)
watch(() => props.modelValue, (v) => { visible.value = v })
watch(visible, (v) => emit('update:modelValue', v))

const isOwner = computed(() => props.ledger?.role === 'owner')
const name = ref('')
const form = ref<Record<string, string>>({})
const overrides = ref<Record<string, string>>({})
const loading = ref(false)
const saving = ref(false)
const savingName = ref(false)
const confirmOpen = ref(false)
const deleteStep = ref<1 | 2>(1)
const deleteStats = ref<{ key: string; label: string; count: number }[]>([])
const deleteAck = ref(false)
const previewLoading = ref(false)
const deleting = ref(false)
const confirmUnshareOpen = ref(false)
const unsharing = ref(false)

async function doUnshare() {
  if (!props.ledger || unsharing.value) return
  unsharing.value = true
  try {
    const res = await unshareLedger(props.ledger.id)
    if (res.data?.code === 0) {
      toast('已改回个人台账', 'success')
      confirmUnshareOpen.value = false
      emit('changed')
      visible.value = false
    } else {
      toast(res.data?.message || '操作失败', 'error')
    }
  } catch (err: any) {
    toast(err?.response?.data?.message || '操作失败', 'error')
  } finally {
    unsharing.value = false
  }
}

async function load() {
  if (!props.ledger) return
  name.value = props.ledger.name
  loading.value = true
  try {
    const res = await getLedgerSettings(props.ledger.id)
    if (res.data?.code === 0) {
      const data = res.data.data
      overrides.value = data?.overrides || {}
      const next: Record<string, string> = { ...(data?.effective || {}) }
      // 覆盖过的键用覆盖值（与 effective 相同，这里只是保证一致）
      for (const [k, v] of Object.entries(overrides.value)) next[k] = v
      form.value = next
    } else {
      toast(res.data?.message || '加载设置失败', 'error')
    }
  } catch (err: any) {
    toast(err?.response?.data?.message || '加载设置失败', 'error')
  } finally {
    loading.value = false
  }
}

watch(() => [props.modelValue, props.ledger?.id], () => {
  if (props.modelValue) void load()
}, { immediate: true })

async function saveName() {
  if (!props.ledger) return
  const trimmed = name.value.trim()
  if (!trimmed) {
    toast('请填写台账名称', 'error')
    return
  }
  savingName.value = true
  try {
    const res = await updateLedger(props.ledger.id, trimmed)
    if (res.data?.code === 0) {
      toast('台账名称已保存')
      emit('changed')
    } else {
      toast(res.data?.message || '保存失败', 'error')
    }
  } catch (err: any) {
    toast(err?.response?.data?.message || '保存失败', 'error')
  } finally {
    savingName.value = false
  }
}

async function saveSettings() {
  if (!props.ledger) return
  saving.value = true
  try {
    const payload: LedgerSettingsPayload = {}
    for (const group of SETTING_GROUPS) {
      for (const item of group.items) {
        const v = form.value[item.key]
        if (v !== undefined) (payload as Record<string, string>)[item.key] = String(v)
      }
    }
    const res = await updateLedgerSettings(props.ledger.id, payload)
    if (res.data?.code === 0) {
      toast('设置已保存')
      overrides.value = res.data.data?.overrides || {}
      emit('changed')
    } else {
      toast(res.data?.message || '保存失败', 'error')
    }
  } catch (err: any) {
    toast(err?.response?.data?.message || '保存失败', 'error')
  } finally {
    saving.value = false
  }
}

async function resetSettings() {
  if (!props.ledger) return
  saving.value = true
  try {
    const res = await resetLedgerSettings(props.ledger.id)
    if (res.data?.code === 0) {
      toast('已恢复跟随系统')
      await load()
      emit('changed')
    } else {
      toast(res.data?.message || '重置失败', 'error')
    }
  } catch (err: any) {
    toast(err?.response?.data?.message || '重置失败', 'error')
  } finally {
    saving.value = false
  }
}

async function askDelete() {
  if (!props.ledger) return
  deleteStep.value = 1
  deleteAck.value = false
  deleteStats.value = []
  previewLoading.value = true
  confirmOpen.value = true
  try {
    const res = await getLedgerDeletePreview(props.ledger.id)
    if (res.data?.code === 0) {
      deleteStats.value = res.data.data?.stats || []
    } else {
      toast(res.data?.message || '统计台账数据失败', 'error')
      confirmOpen.value = false
    }
  } catch (err: any) {
    toast(err?.response?.data?.message || '统计台账数据失败', 'error')
    confirmOpen.value = false
  } finally {
    previewLoading.value = false
  }
}

async function doDelete() {
  if (!props.ledger || deleting.value) return
  deleting.value = true
  try {
    const res = await deleteLedger(props.ledger.id, true)
    if (res.data?.code === 0) {
      toast('共同台账已删除')
      confirmOpen.value = false
      visible.value = false
      emit('changed')
    } else {
      toast(res.data?.message || '删除失败', 'error')
    }
  } catch (err: any) {
    toast(err?.response?.data?.message || '删除失败', 'error')
  } finally {
    deleting.value = false
  }
}
</script>
