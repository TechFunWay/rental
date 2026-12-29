<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="账单模板" description="自定义账单排版，插入房号、租户、费用明细、金额等字段，打开收费单据时可套用当前账单数据打印或导出 PDF；模板归属当前台账。">
      <template #actions>
        <button class="btn-ghost" @click="router.push({ name: 'RentalBills' })">返回抄表账单</button>
        <button v-if="canEdit" class="btn-brand" @click="openCreate">新建模板</button>
      </template>
    </PageHeader>

    <div v-if="loading" class="surface rounded-2xl py-12 text-center text-sm text-muted-foreground">加载中…</div>

    <div v-else-if="error" class="surface rounded-2xl px-4 py-10 text-center">
      <p class="text-sm text-destructive">{{ error }}</p>
      <button type="button" class="btn-ghost mt-3" @click="load">重试</button>
    </div>

    <div v-else-if="!templates.length" class="surface rounded-2xl px-5 py-12 text-center">
      <div class="mx-auto w-12 h-12 rounded-2xl bg-brand-500/10 text-brand-600 dark:text-brand-300 flex items-center justify-center mb-3">
        <svg class="w-6 h-6" fill="none" stroke="currentColor" viewBox="0 0 24 24">
          <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 12h6m-6 4h6m2 5H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z" />
        </svg>
      </div>
      <h3 class="text-base font-semibold text-foreground">还没有自定义账单模板</h3>
      <p class="text-sm text-muted-foreground mt-1.5 leading-relaxed max-w-xl mx-auto">
        新建模板时会预置一份完整版式，可在编辑器里改字体、对齐、增删内容，并从字段面板插入房号、租户、费用明细表、本期应缴、欠缴等账单数据。
      </p>
      <div class="mt-4 flex flex-wrap items-center justify-center gap-2">
        <button v-if="canEdit" type="button" class="btn-brand" @click="openCreate">新建第一个模板</button>
        <button type="button" class="btn-ghost" @click="router.push({ name: 'RentalBills' })">去抄表账单看看</button>
      </div>
      <p v-if="!canEdit" class="text-xs text-muted-foreground mt-3">当前账号在账单模块只有查看权限；如需维护模板，请让台账管理员授予「编辑」权限。</p>
    </div>

    <div v-else class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-3 sm:gap-4">
      <article
        v-for="tpl in templates"
        :key="tpl.id"
        class="surface rounded-2xl p-3.5 sm:p-4 flex flex-col gap-2.5 min-w-0"
      >
        <div class="flex items-start justify-between gap-2 min-w-0">
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <h3 class="font-semibold text-foreground truncate max-w-full">{{ tpl.name }}</h3>
              <span v-if="tpl.is_default" class="badge bg-brand-500/10 text-brand-600 dark:text-brand-300 shrink-0">默认模板</span>
            </div>
            <p class="text-xs text-muted-foreground mt-1 leading-relaxed line-clamp-2 min-h-[2.2em]">{{ tpl.description || '暂无说明' }}</p>
          </div>
        </div>

        <p class="text-[11px] text-muted-foreground tabular-nums">最近更新：{{ formatTime(tpl.updated_at) }}</p>

        <div class="flex flex-wrap items-center gap-2 pt-2 mt-auto border-t border-border/70">
          <button type="button" class="btn-ghost !px-2.5 !py-1.5 !text-xs" @click="openPreview(tpl)">预览</button>
          <button type="button" class="btn-ghost !px-2.5 !py-1.5 !text-xs" @click="openTemplate(tpl)">
            {{ canEdit ? '编辑' : '查看' }}
          </button>
          <button
            v-if="canEdit && !tpl.is_default"
            type="button"
            class="btn-ghost !px-2.5 !py-1.5 !text-xs"
            :disabled="busyId === tpl.id"
            @click="toggleDefault(tpl, true)"
          >设为默认</button>
          <button
            v-if="canEdit && tpl.is_default"
            type="button"
            class="btn-ghost !px-2.5 !py-1.5 !text-xs"
            :disabled="busyId === tpl.id"
            @click="toggleDefault(tpl, false)"
          >取消默认</button>
          <button
            v-if="canEdit"
            type="button"
            class="btn-ghost !px-2.5 !py-1.5 !text-xs"
            :disabled="busyId === tpl.id"
            @click="duplicate(tpl)"
          >{{ busyId === tpl.id ? '处理中…' : '复制' }}</button>
          <button
            v-if="canFull"
            type="button"
            class="btn-ghost !px-2.5 !py-1.5 !text-xs text-destructive ml-auto"
            :disabled="busyId === tpl.id"
            @click="askDelete(tpl)"
          >删除</button>
        </div>
      </article>
    </div>

    <p v-if="templates.length && canEdit" class="text-xs text-muted-foreground leading-relaxed">
      提示：把常用的模板设为「默认模板」后，打开收费单据、批量打印或生成账单 PDF 时会自动优先选中它；系统自带收费单据始终保留，可在单据弹窗里随时切回。
    </p>

    <Modal v-model="previewOpen" :title="previewTitle" wide>
      <div v-if="previewLoading" class="py-12 text-center text-sm text-muted-foreground">加载模板预览…</div>
      <div v-else-if="previewError" class="py-10 text-center">
        <p class="text-sm text-destructive">{{ previewError }}</p>
        <button type="button" class="btn-ghost mt-3" @click="reloadPreview">重试</button>
      </div>
      <template v-else-if="previewTemplate">
        <p class="text-[11px] text-muted-foreground leading-relaxed mb-3">
          当前为示例账单数据预览；在收费单据里套用本模板后，会替换为真实账单的房号、租户、费用与金额。
        </p>
        <div class="rounded-xl bg-muted/40 dark:bg-surface/30 border border-border/60 p-2.5 sm:p-4 overflow-x-auto">
          <div class="mx-auto" :style="{ maxWidth: previewPaperWidth + 'px' }">
            <BillTemplateReceipt
              v-if="!previewIsBlank"
              :content="previewTemplate.content"
              :bill="previewSample.bill"
              :property="previewSample.property"
              :items="previewSample.items"
              :paper="previewPaper"
              :print-stage="false"
            />
            <div v-else class="rounded-2xl bg-white text-sm text-gray-400 text-center py-12">模板正文为空，暂时没有可预览的内容</div>
          </div>
        </div>
      </template>
    </Modal>

    <ConfirmDialog
      v-model="confirmState.show"
      :title="confirmState.title"
      :message="confirmState.message"
      confirm-type="danger"
      @confirm="confirmState.action?.()"
    />
  </div>
</template>

<script setup lang="ts">
import { formatDateTime } from '../utils/datetime'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import PageHeader from '../components/PageHeader.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import Modal from '../components/Modal.vue'
import BillTemplateReceipt from '../components/bill/BillTemplateReceipt.vue'
import {
  deleteBillTemplate,
  duplicateBillTemplate,
  getBillTemplate,
  getBillTemplates,
  setBillTemplateDefault,
  type BillTemplateDetail,
  type BillTemplateSummary,
} from '../api/rental'
import { useLedgerStore } from '../stores/ledger'
import { serverErrorMessage } from '../utils/apiError'
import { isBlankBillTemplateHTML, sampleBillTemplateContext } from '../utils/bill-template'
import { billTemplatePaperWidth, normalizeBillTemplatePaper } from '../utils/receiptPaper'
import { toast } from '../utils/toast'

const router = useRouter()
const ledgerStore = useLedgerStore()
const canEdit = computed(() => ledgerStore.canEdit('bills'))
const canFull = computed(() => ledgerStore.canFull('bills'))

const loading = ref(true)
const error = ref('')
const templates = ref<BillTemplateSummary[]>([])
const busyId = ref(0)

const previewOpen = ref(false)
const previewLoading = ref(false)
const previewError = ref('')
const previewTemplate = ref<BillTemplateDetail | null>(null)
const previewTitle = ref('模板预览')
const previewSample = sampleBillTemplateContext()
const previewPaper = computed(() => normalizeBillTemplatePaper(previewTemplate.value?.paper))
const previewPaperWidth = computed(() => billTemplatePaperWidth(previewPaper.value))
let previewId = 0
let previewName = ''
let previewToken = 0
const previewIsBlank = computed(() => isBlankBillTemplateHTML(previewTemplate.value?.content || ''))

const confirmState = reactive<{ show: boolean; title: string; message: string; action?: () => void | Promise<void> }>({
  show: false, title: '', message: '',
})

function formatTime(value: string): string {
  return formatDateTime(value, value || '—')
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const res = await getBillTemplates()
    const env = res.data
    if (env?.code === 0) {
      templates.value = env.data?.items || []
    } else {
      error.value = env?.message || '加载账单模板失败'
    }
  } catch (e: unknown) {
    error.value = serverErrorMessage(e, '加载账单模板失败，请重试')
  } finally {
    loading.value = false
  }
}

function openCreate() {
  if (!canEdit.value) return
  router.push({ name: 'BillTemplateEditor', params: { id: 'new' } })
}

function openTemplate(tpl: BillTemplateSummary) {
  router.push({ name: 'BillTemplateEditor', params: { id: String(tpl.id) } })
}

async function loadPreview() {
  const token = ++previewToken
  previewLoading.value = true
  previewError.value = ''
  previewTemplate.value = null
  try {
    const res = await getBillTemplate(previewId)
    if (token !== previewToken) return
    if (res.data?.code !== 0 || !res.data.data) {
      previewError.value = res.data?.message || '加载模板预览失败'
      return
    }
    previewTemplate.value = res.data.data
    if (res.data.data.name) previewTitle.value = '模板预览 · ' + res.data.data.name
  } catch (e: unknown) {
    if (token !== previewToken) return
    previewError.value = serverErrorMessage(e, '加载模板预览失败，请重试')
  } finally {
    if (token === previewToken) previewLoading.value = false
  }
}

function openPreview(tpl: BillTemplateSummary) {
  previewId = tpl.id
  previewName = tpl.name
  previewTitle.value = '模板预览 · ' + tpl.name
  previewOpen.value = true
  void loadPreview()
}

function reloadPreview() {
  if (!previewId) return
  previewTitle.value = previewName ? '模板预览 · ' + previewName : '模板预览'
  void loadPreview()
}

watch(previewOpen, (open) => {
  if (!open) previewToken++
})

async function toggleDefault(tpl: BillTemplateSummary, next: boolean) {
  if (!canEdit.value || busyId.value) return
  busyId.value = tpl.id
  try {
    // 专用接口只改默认标记，不回传整篇正文，避免覆盖其他成员刚保存的模板内容。
    const res = await setBillTemplateDefault(tpl.id, next)
    if (res.data?.code !== 0) {
      toast(res.data?.message || '操作失败', 'error')
      return
    }
    toast(next ? '已设为默认模板' : '已取消默认模板')
    await load()
  } catch (e: unknown) {
    toast(serverErrorMessage(e, '操作失败，请重试'), 'error')
  } finally {
    busyId.value = 0
  }
}

async function duplicate(tpl: BillTemplateSummary) {
  if (!canEdit.value || busyId.value) return
  busyId.value = tpl.id
  try {
    const res = await duplicateBillTemplate(tpl.id)
    const env = res.data
    if (env?.code !== 0 || !env.data) {
      toast(env?.message || '复制失败', 'error')
      return
    }
    toast('已复制模板，可直接修改新模板')
    router.push({ name: 'BillTemplateEditor', params: { id: String(env.data.id) } })
  } catch (e: unknown) {
    toast(serverErrorMessage(e, '复制失败，请重试'), 'error')
  } finally {
    busyId.value = 0
  }
}

function askDelete(tpl: BillTemplateSummary) {
  if (!canFull.value) return
  confirmState.title = '删除账单模板'
  confirmState.message = `确定删除「${tpl.name}」？删除后不影响已生成的账单；之后使用该模板的单据会回退到系统默认收费单据样式。`
  confirmState.action = async () => {
    if (busyId.value) return
    busyId.value = tpl.id
    try {
      const res = await deleteBillTemplate(tpl.id)
      if (res.data?.code !== 0) {
        toast(res.data?.message || '删除失败', 'error')
        return
      }
      toast('已删除账单模板')
      await load()
    } catch (e: unknown) {
      toast(serverErrorMessage(e, '删除失败，请重试'), 'error')
    } finally {
      busyId.value = 0
    }
  }
  confirmState.show = true
}

onMounted(load)
</script>