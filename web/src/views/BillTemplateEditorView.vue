<template>
  <div class="page-container animate-fade-in">
    <PageHeader :title="isNew ? '新建账单模板' : '编辑账单模板'" description="参考合同管家的模板套数据方式：正文自由排版，用「账单字段」占位符接入当前账单数据；保存后可在收费单据里选择套用。">
      <template #actions>
        <button class="btn-ghost" @click="router.push({ name: 'BillTemplates' })">返回模板列表</button>
        <button v-if="canEdit && !loading && !loadError" type="button" class="btn-ghost" @click="resetStarter">载入示例版式</button>
        <button
          v-if="canEdit && !loading && !loadError"
          type="button"
          class="btn-brand"
          :disabled="saving"
          @click="save"
        >{{ saving ? '保存中…' : '保存模板' }}</button>
      </template>
    </PageHeader>

    <div v-if="!canEdit && !loading && !loadError" class="rounded-xl border border-amber-500/30 bg-amber-500/10 px-3.5 py-2.5 text-xs text-amber-700 dark:text-amber-300 leading-relaxed">
      当前账号在账单模块只有查看权限，本页为只读预览；如需修改模板，请让台账管理员授予「编辑」权限。
    </div>

    <div v-if="loading" class="surface rounded-2xl py-12 text-center text-sm text-muted-foreground">加载模板…</div>

    <div v-else-if="loadError" class="surface rounded-2xl px-4 py-10 text-center">
      <p class="text-sm text-destructive">{{ loadError }}</p>
      <div class="mt-3 flex flex-wrap items-center justify-center gap-2">
        <button type="button" class="btn-ghost" @click="loadTemplate">重试</button>
        <button type="button" class="btn-ghost" @click="router.push({ name: 'BillTemplates' })">返回模板列表</button>
      </div>
    </div>

    <template v-else>
      <!-- 模板基本信息 -->
      <div class="surface rounded-2xl p-3.5 sm:p-4 space-y-3">
        <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_210px] gap-3">
          <div class="min-w-0">
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5" for="bill-template-name">模板名称 *</label>
            <input
              id="bill-template-name"
              v-model="name"
              class="input-field"
              maxlength="80"
              placeholder="如：标准收据 / 房东专用版"
              :disabled="!canEdit"
              autocomplete="off"
            />
          </div>
          <div class="min-w-0">
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5" for="bill-template-desc">模板说明（选填）</label>
            <input
              id="bill-template-desc"
              v-model="description"
              class="input-field"
              maxlength="300"
              placeholder="如：给租户的正式收据，带大写金额与签字栏"
              :disabled="!canEdit"
              autocomplete="off"
            />
          </div>
          <div class="min-w-0">
            <label class="text-xs font-semibold text-muted-foreground block mb-1.5" for="bill-template-paper">纸张大小 *</label>
            <select
              id="bill-template-paper"
              v-model="paper"
              class="input-field"
              :disabled="!canEdit"
            >
              <option v-for="p in billTemplatePapers" :key="p.value" :value="p.value">{{ p.label }}</option>
            </select>
            <p class="mt-1 text-[11px] text-muted-foreground leading-relaxed">模板预览、单据弹窗与保存 PDF 都按这张纸输出，三处版式保持一致。</p>
          </div>
        </div>
        <label class="flex items-start gap-2 text-xs text-foreground cursor-pointer select-none">
          <input
            v-model="isDefault"
            type="checkbox"
            class="mt-0.5 w-4 h-4 accent-brand-600"
            :disabled="!canEdit"
          />
          <span>
            设为当前台账的默认模板
            <span class="block text-muted-foreground mt-0.5 leading-relaxed">打开收费单据、批量打印或生成账单 PDF 时自动优先选中它；系统自带收费单据仍保留，可随时切回。同一台账只保留一个默认模板。</span>
          </span>
        </label>
        <p v-if="formError" class="text-sm text-destructive">{{ formError }}</p>
      </div>

      <!-- 编辑器 + 字段面板 -->
      <div class="grid grid-cols-1 lg:grid-cols-[minmax(0,1fr)_300px] gap-3 sm:gap-4 items-start">
        <div class="surface rounded-2xl overflow-hidden min-w-0">
          <div class="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 border-b border-border/70">
            <div class="min-w-0">
              <h2 class="text-sm font-semibold text-foreground">模板正文</h2>
              <p class="text-[11px] text-muted-foreground mt-0.5 leading-relaxed">支持标题、字号、加粗、下划线、对齐与列表；粘贴内容保存时只保留安全排版。</p>
            </div>
            <span class="text-[11px] shrink-0 tabular-nums" :class="placeholderCount ? 'text-muted-foreground' : 'text-amber-600 dark:text-amber-300'">
              已插入 {{ placeholderCount }} 个账单字段
            </span>
          </div>
          <BillRichEditor
            :key="String(route.params.id)"
            ref="editorRef"
            v-model:content="content"
            :readonly="!canEdit"
            placeholder="在这里设计账单排版，点右侧账单字段即可插入到光标位置；也可以直接写固定文字和表格。"
          />
          <div v-if="canEdit && !placeholderCount" class="px-3.5 py-2 border-t border-border/70 text-[11px] text-amber-600 dark:text-amber-300 leading-relaxed">
            正文里还没有插入账单字段：这样打印出来不会带入房号、租户、金额等数据。点右侧字段即可插入。
          </div>
        </div>

        <aside class="surface rounded-2xl overflow-hidden lg:sticky lg:top-4">
          <div class="px-3.5 py-2.5 border-b border-border/70">
            <h2 class="text-sm font-semibold text-foreground">账单字段</h2>
            <p class="text-[11px] text-muted-foreground mt-0.5 leading-relaxed">
              可用字段清单（共 {{ BILL_TEMPLATE_FIELDS.length }} 个<template v-if="fieldQuery.trim()">，匹配 {{ matchedFieldCount }} 个</template>）
            </p>
            <label class="sr-only" for="bill-template-field-search">搜索账单字段</label>
            <input
              id="bill-template-field-search"
              v-model="fieldQuery"
              type="search"
              class="input-field text-base sm:text-sm mt-2"
              placeholder="搜索字段，如：租户 / 水表 / 欠缴"
              autocomplete="off"
            />
          </div>
          <div class="p-3 space-y-3 max-h-[300px] sm:max-h-[340px] lg:max-h-[calc(100vh-12rem)] overflow-y-auto">
            <p v-if="!groupedFields.length" class="text-xs text-muted-foreground py-6 text-center">没有匹配的账单字段，换个关键词试试</p>
            <div v-for="group in groupedFields" :key="group.group">
              <h3 class="text-[11px] font-semibold text-muted-foreground mb-1.5">{{ group.group }}</h3>
              <div class="flex flex-wrap gap-1.5">
                <button
                  v-for="field in group.fields"
                  :key="field.key"
                  type="button"
                  class="field-chip"
                  :class="(BILL_TEMPLATE_TABLE_FIELDS as readonly string[]).includes(field.key) ? 'field-chip-primary' : ''"
                  :title="field.hint"
                  :disabled="!canEdit"
                  @mousedown.prevent
                  @click="insertField(field)"
                >{{ field.label }}</button>
              </div>
            </div>
          </div>
        </aside>
      </div>

      <!-- 实时预览（示例账单） -->
      <div class="surface rounded-2xl p-3.5 sm:p-4">
        <div class="flex flex-wrap items-baseline justify-between gap-2 mb-3">
          <div>
            <h2 class="text-sm font-semibold text-foreground">实时预览</h2>
            <p class="text-[11px] text-muted-foreground mt-0.5 leading-relaxed">这里是示例账单数据；在收费单据里选择本模板后，会套用真实账单的房号、租户、费用与金额。</p>
          </div>
          <span class="text-[11px] text-muted-foreground">{{ billTemplatePaperLabel(paper) }} / 单据样式预览</span>
        </div>
        <div class="rounded-xl bg-muted/40 dark:bg-surface/30 border border-border/60 p-2.5 sm:p-4 overflow-x-auto">
          <div class="mx-auto" :style="{ maxWidth: billTemplatePaperWidth(paper) + 'px' }">
            <BillTemplateReceipt
              v-if="!contentIsBlank"
              :content="content"
              :bill="sample.bill"
              :property="sample.property"
              :items="sample.items"
              :paper="paper"
              :print-stage="false"
            />
            <div v-else class="rounded-2xl bg-white text-sm text-gray-400 text-center py-12">模板正文为空，左侧输入内容后这里会实时预览</div>
          </div>
        </div>
      </div>

      <div class="text-xs text-muted-foreground leading-relaxed space-y-1">
        <p>· 「费用明细表」按账单实际项目自动生成表格（包含自定义收费项目，设置了「单据不单列」的项目会合并为「其他费用」）；「费用明细表（含已收/欠缴）」额外按项目列出应收、已收、欠缴与合计。</p>
        <p>· 金额字段只输出数字（如 1500.00），需要 ￥ 可在正文里直接写；「应缴金额大写」输出如「壹仟伍佰元整」。</p>
        <p>· 模板只影响预览、打印与 PDF 的排版，不会改动任何账单数据；删除模板也不影响已生成的账单。</p>
        <p>· 「费用明细表（分列读数）」与系统默认收费单据的明细表同款：项目、上月读数、本月读数、用量、单价、金额分列；是否显示读数/单价列沿用该账单的单据字段设置。</p>
      </div>
    </template>

    <ConfirmDialog
      v-model="showResetConfirm"
      title="载入示例版式"
      message="当前正文会被替换为系统预置的示例版式，未保存的修改会丢失。确定继续？"
      confirm-type="danger"
      @confirm="doResetStarter"
    />
    <ConfirmDialog
      :model-value="showLeaveConfirm"
      title="离开编辑页？"
      message="当前模板有未保存的修改，离开后这些修改会丢失。"
      confirm-text="放弃修改并离开"
      confirm-type="danger"
      @confirm="resolveLeave(true)"
      @cancel="resolveLeave(false)"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import PageHeader from '../components/PageHeader.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import BillRichEditor from '../components/bill/BillRichEditor.vue'
import BillTemplateReceipt from '../components/bill/BillTemplateReceipt.vue'
import { createBillTemplate, getBillTemplate, updateBillTemplate } from '../api/rental'
import { useLedgerStore } from '../stores/ledger'
import {
  billTemplatePaperLabel,
  billTemplatePaperWidth,
  billTemplatePapers,
  normalizeBillTemplatePaper,
  type BillTemplatePaper,
} from '../utils/receiptPaper'
import { serverErrorCode, serverErrorMessage } from '../utils/apiError'
import { toast } from '../utils/toast'
import {
  BILL_TEMPLATE_FIELDS,
  BILL_TEMPLATE_FIELD_GROUPS,
  BILL_TEMPLATE_TABLE_FIELDS,
  STARTER_BILL_TEMPLATE_CONTENT,
  billFieldPlaceholderHTML,
  countBillTemplatePlaceholders,
  isBlankBillTemplateHTML,
  sampleBillTemplateContext,
  type BillTemplateFieldDef,
} from '../utils/bill-template'

const route = useRoute()
const router = useRouter()
const ledgerStore = useLedgerStore()
const canEdit = computed(() => ledgerStore.canEdit('bills'))

const isNew = computed(() => String(route.params.id) === 'new')
const templateId = computed(() => {
  const id = Number(route.params.id)
  return Number.isInteger(id) && id > 0 ? id : 0
})

const name = ref('')
const description = ref('')
const paper = ref<BillTemplatePaper>('a4')
const isDefault = ref(false)
const content = ref(STARTER_BILL_TEMPLATE_CONTENT)
const loading = ref(!isNew.value)
const loadError = ref('')
const saving = ref(false)
const formError = ref('')
const showResetConfirm = ref(false)
const showLeaveConfirm = ref(false)
const editorRef = ref<InstanceType<typeof BillRichEditor> | null>(null)
let leaveResolver: ((allow: boolean) => void) | null = null
const baselineSignature = ref('')

function formSignature(): string {
  return JSON.stringify([name.value, description.value, paper.value, isDefault.value, content.value])
}

function markBaseline() {
  baselineSignature.value = formSignature()
}

const sample = sampleBillTemplateContext()
const placeholderCount = computed(() => countBillTemplatePlaceholders(content.value))
const contentIsBlank = computed(() => isBlankBillTemplateHTML(content.value))
const fieldQuery = ref('')
const groupedFields = computed(() => {
  const q = fieldQuery.value.trim().toLowerCase()
  return BILL_TEMPLATE_FIELD_GROUPS.map((group) => ({
    group,
    fields: BILL_TEMPLATE_FIELDS.filter((field) => {
      if (field.group !== group) return false
      if (!q) return true
      return [field.label, field.hint, field.key, field.group].some((text) => text.toLowerCase().includes(q))
    }),
  })).filter((group) => group.fields.length > 0)
})
const matchedFieldCount = computed(() => groupedFields.value.reduce((sum, group) => sum + group.fields.length, 0))
const isDirty = computed(() => canEdit.value && !loading.value && !loadError.value && !saving.value
  && formSignature() !== baselineSignature.value)


function resetFormState() {
  name.value = ''
  description.value = ''
  paper.value = 'a4'
  isDefault.value = false
  content.value = STARTER_BILL_TEMPLATE_CONTENT
  formError.value = ''
  loadError.value = ''
  showResetConfirm.value = false
  markBaseline()
}

let loadSequence = 0

async function loadTemplate() {
  const seq = ++loadSequence
  resetFormState()
  if (isNew.value) {
    loading.value = false
    return
  }
  if (!templateId.value) {
    loading.value = false
    loadError.value = '无效的模板编号'
    return
  }
  loading.value = true
  try {
    const res = await getBillTemplate(templateId.value)
    if (seq !== loadSequence) return
    const env = res.data
    if (env?.code !== 0 || !env.data) {
      loadError.value = env?.message || '读取模板失败'
      return
    }
    name.value = env.data.name || ''
    description.value = env.data.description || ''
    paper.value = normalizeBillTemplatePaper(env.data.paper)
    content.value = env.data.content || STARTER_BILL_TEMPLATE_CONTENT
    isDefault.value = !!env.data.is_default
    markBaseline()
  } catch (e: unknown) {
    if (seq !== loadSequence) return
    loadError.value = serverErrorCode(e) === 404 ? '模板不存在或已被删除' : serverErrorMessage(e, '读取模板失败，请重试')
  } finally {
    if (seq === loadSequence) loading.value = false
  }
}

function insertField(field: BillTemplateFieldDef) {
  if (!canEdit.value) return
  editorRef.value?.insertHTML(billFieldPlaceholderHTML(field.key))
}

function resetStarter() {
  if (!canEdit.value) return
  if (content.value === STARTER_BILL_TEMPLATE_CONTENT) {
    toast('当前已是示例版式')
    return
  }
  if (contentIsBlank.value) {
    content.value = STARTER_BILL_TEMPLATE_CONTENT
    formError.value = ''
    toast('已载入示例版式')
    return
  }
  showResetConfirm.value = true
}

function doResetStarter() {
  content.value = STARTER_BILL_TEMPLATE_CONTENT
  formError.value = ''
  toast('已载入示例版式，保存后生效')
}

async function save() {
  if (!canEdit.value || saving.value) return
  const trimmedName = name.value.trim()
  if (!trimmedName) {
    formError.value = '请填写模板名称'
    return
  }
  if (contentIsBlank.value) {
    formError.value = '模板正文不能为空，请先设计账单排版'
    return
  }
  saving.value = true
  formError.value = ''
  try {
    const payload = {
      name: trimmedName,
      description: description.value.trim(),
      paper: paper.value,
      content: content.value,
      is_default: isDefault.value,
    }
    const res = isNew.value
      ? await createBillTemplate(payload)
      : await updateBillTemplate(templateId.value, payload)
    const env = res.data
    if (env?.code !== 0) {
      formError.value = env?.message || '保存失败'
      return
    }
    markBaseline()
    toast('账单模板已保存')
    router.push({ name: 'BillTemplates' })
  } catch (e: unknown) {
    formError.value = serverErrorMessage(e, '保存失败，请重试')
  } finally {
    saving.value = false
  }
}

function requestLeaveConfirm(): Promise<boolean> {
  leaveResolver?.(false)
  return new Promise<boolean>((resolve) => {
    leaveResolver = resolve
    showLeaveConfirm.value = true
  })
}

function resolveLeave(allow: boolean) {
  showLeaveConfirm.value = false
  const resolve = leaveResolver
  leaveResolver = null
  resolve?.(allow)
}

onBeforeRouteLeave(() => {
  if (!isDirty.value) return true
  return requestLeaveConfirm()
})
onBeforeRouteUpdate((to, from) => {
  if (to.params.id === from.params.id) return true
  if (!isDirty.value) return true
  return requestLeaveConfirm()
})
onBeforeUnmount(() => {
  leaveResolver?.(false)
  leaveResolver = null
})

onMounted(loadTemplate)
// 同一路由组件在「不同模板 ID」间复用（地址栏切换、历史前进后退）时必须重新加载，不能沿用上一个模板状态。
watch(() => route.params.id, () => { if (!saving.value) void loadTemplate() })
</script>

<style scoped>
.field-chip {
  @apply inline-flex items-center rounded-lg border border-border bg-surface px-2.5 py-2 sm:py-1.5 text-xs text-foreground hover:border-brand-500/50 hover:bg-brand-500/10 hover:text-brand-600 dark:hover:text-brand-300 active:scale-[0.98] transition-colors disabled:opacity-50 disabled:pointer-events-none;
}
.field-chip-primary {
  @apply border-brand-500/40 bg-brand-500/10 text-brand-600 dark:text-brand-300 font-medium;
}
</style>