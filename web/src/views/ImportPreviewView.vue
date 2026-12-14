<template>
  <div class="page-container">
    <PageHeader :title="meta.title" :description="'上传 → 预览核对（可直接改数据、逐行选新增/更新）→ 确定后逐条导入'">
      <template #actions>
        <button class="btn-ghost" @click="backToList">← 返回列表</button>
      </template>
    </PageHeader>

    <!-- 无操作权限：导入是 full 档能力，与列表页入口按钮同口径。 -->
    <div v-if="!allowed" class="surface rounded-2xl p-6 text-sm text-muted-foreground">
      你在当前台账没有「{{ moduleName }}」的完全操作权限，无法使用批量导入。
      <button class="btn-ghost ml-2" @click="backToList">返回列表</button>
    </div>

    <!-- 列多、行多时弹窗装不下（2026-12-14 用户反馈）：导入全流程放独立页面。 -->
    <div v-else class="surface rounded-2xl p-3 sm:p-4">
      <ImportPreviewPanel
        :key="kind"
        :kind="kind"
        :tips="meta.tips"
        @download-template="downloadTemplate"
        @imported="onImported"
        @done="backToList"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import PageHeader from '../components/PageHeader.vue'
import ImportPreviewPanel from '../components/ImportPreviewPanel.vue'
import { useLedgerStore } from '../stores/ledger'
import { toast } from '../utils/toast'
import {
  downloadTemplate as downloadBillTemplate,
  downloadRoomTemplate,
  downloadTenantTemplate,
  type ImportKind,
} from '../api/rental'

const route = useRoute()
const router = useRouter()
const ledgerStore = useLedgerStore()

// kind 由路由名推导（三条子路由共用本视图），权限门禁也在路由 meta 上按模块判定，
// 与列表页「菜单亮着就点得动」同一套口径。
const kind = computed<ImportKind>(() => {
  const k = String(route.meta.importKind || '')
  return k === 'rooms' || k === 'bills' || k === 'tenants' ? (k as ImportKind) : 'tenants'
})

const MODULE_NAME: Record<ImportKind, string> = { tenants: '租户管理', rooms: '房源管理', bills: '抄表账单' }
const moduleName = computed(() => MODULE_NAME[kind.value])
const allowed = computed(() => ledgerStore.canFull(kind.value))

const META: Record<ImportKind, { title: string; tips: string }> = {
  tenants: {
    title: '导入租客（Excel / CSV 模板）',
    tips: '上传 .xlsx 或 .csv（≤2MB），按表头名自动识别列、列顺序随意，系统导出的表可以直接导回。房源需先在「房源管理」建档；同一间房里同名在租租户按“非空覆盖、空值保留”更新，不会重复登记。身份证或手机号相同的其它档案会列为候选，由你确认是新增还是更新。',
  },
  rooms: {
    title: '导入房源（Excel / CSV 模板）',
    tips: '上传 .xlsx 或 .csv（≤2MB），按表头名自动识别列、列顺序随意，导出的房源表可以直接导回。同小区同房号已存在时按“非空覆盖、空值保留”更新，不会重复建档；匹配到多间会提示补楼栋/单元。',
  },
  bills: {
    title: '导入账单（CSV / XLSX 模板）',
    tips: '请使用系统模板填写后上传（.csv 或 .xlsx，≤2MB）。XLSX 模板的月份单元格固定为 YYYY-MM 文本；CSV 仍支持 YYYY-MM、YYYY/MM、YYYY-M、YYYY-MM-DD、YYYY/M/D 或 Excel 日期序列号，留空默认当前月。房号不存在将自动建房；同房同月已有账单将覆盖更新。',
  },
}
const meta = computed(() => META[kind.value])

function downloadTemplate() {
  if (kind.value === 'rooms') downloadRoomTemplate()
  else if (kind.value === 'bills') downloadBillTemplate()
  else downloadTenantTemplate()
}

function onImported(payload: { created: number; updated: number; skipped: number; failed: number }) {
  // 列表页刷新交给返回时自然重载；这里只提示本批结果。
  const parts = [`新增 ${payload.created}`, `更新 ${payload.updated}`, `跳过 ${payload.skipped}`]
  if (payload.failed) parts.push(`失败 ${payload.failed}`)
  toast(`导入完成：${parts.join(' · ')}`)
}

function backToList() {
  router.push({ name: kind.value === 'rooms' ? 'RentalRooms' : kind.value === 'bills' ? 'RentalBills' : 'RentalTenants' })
}
</script>
