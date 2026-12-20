<template>
  <section class="surface rounded-2xl p-3 sm:p-4">
    <div class="flex items-start justify-between gap-3">
      <div class="min-w-0">
        <h2 class="text-sm font-bold text-foreground">收据字段（全局默认）</h2>
        <p class="mt-0.5 text-[11px] leading-4 text-muted-foreground">
          新账单默认使用；房源或租户单独设置会覆盖它。保存只影响之后新开的账单，已有账单要点下方「应用到已有账单」。开单人需账单已有快照才显示。
        </p>
      </div>
      <span v-if="store.loading" class="text-[11px] text-muted-foreground shrink-0">加载中…</span>
    </div>

    <p v-if="store.error" class="mt-2 rounded-lg bg-destructive/10 px-3 py-2 text-xs text-destructive">{{ store.error }}</p>

    <div v-if="!store.loading" class="mt-3 space-y-3">
      <div class="grid grid-cols-2 gap-x-3 gap-y-2 sm:grid-cols-3">
        <label v-for="field in receiptFieldDefs" :key="field.key" class="flex min-h-9 cursor-pointer items-center gap-2 text-xs text-foreground">
          <input v-model="draft.fields[field.key]" type="checkbox" class="rounded" />
          <span class="min-w-0 truncate">{{ field.label }}</span>
        </label>
      </div>

      <div class="border-t border-border pt-3">
        <div class="flex items-center justify-between gap-2">
          <div>
            <h3 class="text-xs font-semibold text-foreground">自定义字段</h3>
            <p class="text-[11px] text-muted-foreground">追加在单据基本信息区，最多 20 个。</p>
          </div>
          <button type="button" class="btn-ghost !px-2.5 !py-1.5 text-xs min-h-9" :disabled="draft.custom_fields.length >= 20" @click="addField">＋ 添加</button>
        </div>

        <div v-if="!draft.custom_fields.length" class="mt-2 rounded-xl bg-muted/40 px-3 py-2 text-[11px] text-muted-foreground">暂无自定义字段</div>
        <div v-else class="mt-2 space-y-2">
          <div v-for="(field, index) in draft.custom_fields" :key="field.key" class="rounded-xl border border-border p-2.5">
            <div class="grid grid-cols-2 gap-2">
              <label class="col-span-2 text-[11px] text-muted-foreground">
                名称
                <input v-model="field.label" type="text" maxlength="40" class="input-field mt-1 !py-1.5 text-[16px]" placeholder="如：收款方式" />
              </label>
              <label class="col-span-2 text-[11px] text-muted-foreground">
                内容
                <input v-model="field.value" type="text" maxlength="200" class="input-field mt-1 !py-1.5 text-[16px]" placeholder="如：现金" />
              </label>
            </div>
            <div class="mt-2 flex items-center justify-between gap-2">
              <label class="flex min-h-9 cursor-pointer items-center gap-2 text-[11px] text-muted-foreground">
                <input v-model="field.enabled" type="checkbox" class="rounded" />
                显示
              </label>
              <div class="flex items-center gap-2">
                <label class="flex items-center gap-1 text-[11px] text-muted-foreground">
                  排序
                  <input v-model.number="field.sort" type="number" min="0" max="999" class="input-field !w-16 !py-1.5 text-[16px]" />
                </label>
                <button type="button" class="btn-ghost !px-2.5 !py-1.5 text-xs min-h-9 text-destructive" @click="removeField(index)">删除</button>
              </div>
            </div>
          </div>
        </div>
      </div>

      <div class="border-t border-border pt-3">
        <div class="flex items-start justify-between gap-2">
          <div>
            <h3 class="text-xs font-semibold text-foreground">账单书面声明</h3>
            <p class="text-[11px] text-muted-foreground">用户级独立默认，仅作为之后新账单的声明快照；已开账单保留原值。</p>
          </div>
          <span class="text-[11px] text-muted-foreground shrink-0">{{ statementLength() }}/500</span>
        </div>
        <textarea
          v-model="statementDraft"
          rows="3"
          maxlength="500"
          class="input-field mt-2 w-full text-base sm:text-sm"
          placeholder="如：本账单所列费用已按双方确认的读数与标准核算，缴费后作为本期收款凭证。"
        ></textarea>
        <p v-if="statementError" class="mt-1 text-[11px] text-destructive">{{ statementError }}</p>
        <div class="mt-2 flex items-center justify-between gap-2">
          <span class="text-[11px] text-muted-foreground">打印、TXT 分享与租户门户使用同一份账单快照。</span>
          <button type="button" class="btn-ghost !px-2.5 !py-1.5 text-xs min-h-9" :disabled="statementSaving || statementLoading" @click="saveStatement">
            {{ statementSaving ? '保存中…' : '保存声明' }}
          </button>
        </div>
      </div>

      <div class="flex items-center gap-2 border-t border-border pt-3">
        <button type="button" class="btn-brand flex-1 !py-2 text-xs" :disabled="store.saving" @click="save">{{ store.saving ? '保存中…' : '保存设置' }}</button>
        <button type="button" class="btn-ghost !py-2 text-xs" :disabled="store.saving" @click="reset">恢复旧版默认</button>
      </div>
      <div class="border-t border-border pt-3 space-y-2">
        <p class="text-[11px] leading-4 text-muted-foreground">
          已有账单保留开票时的快照。点下方按钮会按当前优先级（租户单独设置 &gt; 房源设置 &gt; 你的全局设置）重写这些快照，影响这些账单的预览、打印、PDF、TXT、分享和租户端显示（不改金额）。
        </p>
        <button type="button" class="btn-ghost w-full !py-2 text-xs" :disabled="applying || store.saving" @click="askApply">
          {{ applying ? '应用中…' : '应用到已有账单' }}
        </button>
      </div>
    </div>
    <ConfirmDialog
      v-model="applyConfirmOpen"
      title="应用到已有账单"
      message="会按当前优先级（租户单独设置 > 房源设置 > 全局设置）重写你有账单编辑权限的台账里全部已有账单的收据快照，并改变它们之后的打印、PDF、TXT、分享和租户端显示。此操作不可撤销，且不改账单金额。确定继续？"
      confirm-text="确认应用"
      @confirm="doApply"
    />
  </section>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { cloneReceiptSettings, defaultReceiptSettings, receiptFieldDefs, useReceiptStore } from '../stores/receipt'
import request from '../api/request'
import { toast } from '../utils/toast'
import { serverErrorMessage } from '../utils/apiError'
import ConfirmDialog from './ConfirmDialog.vue'
import { applyReceiptSettingsToBills } from '../api/rental'

const store = useReceiptStore()
const draft = ref(cloneReceiptSettings(defaultReceiptSettings()))
const applyConfirmOpen = ref(false)
const applying = ref(false)
const statementDraft = ref('')
const statementLoading = ref(false)
const statementSaving = ref(false)
const statementError = ref('')
const statementLength = () => Array.from(statementDraft.value).length

onMounted(async () => {
  await Promise.all([store.load(), loadStatement()])
  draft.value = cloneReceiptSettings(store.settings)
})

async function loadStatement() {
  statementLoading.value = true
  statementError.value = ''
  try {
    const res = await request.get('/api/rental/bill-statement')
    if (res.data?.code === 0) {
      statementDraft.value = String(res.data.data?.statement || '')
    } else {
      statementError.value = res.data?.message || '加载书面声明失败'
    }
  } catch (error) {
    statementError.value = serverErrorMessage(error, '加载书面声明失败')
  } finally {
    statementLoading.value = false
  }
}

async function saveStatement() {
  if (statementSaving.value) return
  if (statementLength() > 500) {
    statementError.value = '书面声明不能超过 500 字'
    return
  }
  statementSaving.value = true
  statementError.value = ''
  try {
    const res = await request.put('/api/rental/bill-statement', { statement: statementDraft.value })
    if (res.data?.code === 0) {
      statementDraft.value = String(res.data.data?.statement || '')
      toast('账单书面声明已保存')
    } else {
      statementError.value = res.data?.message || '保存书面声明失败'
    }
  } catch (error) {
    statementError.value = serverErrorMessage(error, '保存书面声明失败')
  } finally {
    statementSaving.value = false
  }
}

function addField() {
  if (draft.value.custom_fields.length >= 20) return
  const n = draft.value.custom_fields.length + 1
  draft.value.custom_fields.push({ key: `custom_${Date.now().toString(36)}_${n}`, label: '', value: '', enabled: true, sort: n })
}

function removeField(index: number) {
  draft.value.custom_fields.splice(index, 1)
}

async function save() {
  if (await store.save(draft.value)) {
    draft.value = cloneReceiptSettings(store.settings)
    toast('收据字段设置已保存')
  }
}

async function reset() {
  if (await store.reset()) {
    draft.value = cloneReceiptSettings(defaultReceiptSettings())
    toast('已恢复旧版收据默认')
  }
}

// 先把未保存的勾选落进全局默认，再确认是否重写已有账单快照。
async function askApply() {
  if (applying.value || store.saving) return
  if (JSON.stringify(draft.value) !== JSON.stringify(store.settings)) {
    if (!(await store.save(draft.value))) return
    draft.value = cloneReceiptSettings(store.settings)
  }
  applyConfirmOpen.value = true
}

async function doApply() {
  if (applying.value) return
  applying.value = true
  try {
    const res = await applyReceiptSettingsToBills()
    if (res.data?.code === 0) {
      const updated = Number(res.data.data?.updated || 0)
      toast(updated > 0 ? `已更新 ${updated} 张已有账单` : '没有可更新的已有账单（需要有账单编辑权限）')
    } else {
      toast(res.data?.message || '应用失败，请重试', 'error')
    }
  } catch (error) {
    toast(serverErrorMessage(error, '应用失败，请重试'), 'error')
  } finally {
    applying.value = false
  }
}
</script>
