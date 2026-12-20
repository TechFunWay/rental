<template>
  <div class="rounded-xl border border-border p-3.5 space-y-3">
    <div class="flex flex-wrap items-start justify-between gap-2">
      <div>
        <p class="text-xs font-semibold text-muted-foreground">本租户收据显示</p>
        <p class="text-[11px] text-muted-foreground mt-1">默认继承房源收据设置，房源没有单独设置时继承你的全局设置；特殊租户可单独覆盖。优先级：租户设置 &gt; 房源设置 &gt; 全局。新账单会保存快照，历史重打不随设置改变。</p>
      </div>
      <span v-if="loading" class="text-[11px] text-muted-foreground">加载中…</span>
    </div>

    <div class="flex flex-wrap gap-1.5">
      <button type="button" class="px-2.5 py-1.5 rounded-lg text-xs border" :class="!custom ? 'border-brand-500/60 bg-brand-500/10 text-foreground' : 'border-border text-muted-foreground'" @click="chooseInherit">继承默认</button>
      <button type="button" class="px-2.5 py-1.5 rounded-lg text-xs border" :class="custom ? 'border-brand-500/60 bg-brand-500/10 text-foreground' : 'border-border text-muted-foreground'" @click="chooseCustom">自定义</button>
    </div>

    <div v-if="custom" class="space-y-3">
      <div class="grid grid-cols-2 sm:grid-cols-3 gap-1.5">
        <label v-for="field in receiptFieldDefs" :key="field.key" class="flex items-center gap-1.5 rounded-lg border border-border px-2 py-1.5 text-[11px] cursor-pointer select-none">
          <input v-model="draft.fields[field.key]" type="checkbox" class="h-3.5 w-3.5 accent-brand-500" />
          {{ field.label }}
        </label>
      </div>

      <div class="space-y-1.5">
        <div v-for="(field, index) in draft.custom_fields" :key="field.key || index" class="grid grid-cols-[1fr_1fr_auto] gap-1.5 items-center">
          <input v-model="field.label" class="input-field !py-1.5 !px-2" placeholder="名称，如 网络费" />
          <input v-model="field.value" class="input-field !py-1.5 !px-2" placeholder="内容" />
          <button type="button" class="text-[11px] text-destructive px-2 min-h-8" @click="draft.custom_fields.splice(index, 1)">删除</button>
        </div>
        <button type="button" class="btn-ghost !py-1 !px-2 text-[11px]" @click="addCustomField">＋ 添加自定义文本</button>
      </div>

      <div class="flex items-center justify-end gap-2">
        <button type="button" class="btn-ghost !py-1.5 !px-3 text-xs" :disabled="saving" @click="save">保存本租户设置</button>
      </div>
    </div>
    <div v-if="!custom" class="flex justify-end">
      <button type="button" class="btn-ghost !py-1.5 !px-3 text-xs" :disabled="saving || !tenantId" @click="save">保存为继承默认</button>
    </div>
    <p v-if="message" class="text-[11px]" :class="messageType === 'error' ? 'text-destructive' : 'text-emerald-600'">{{ message }}</p>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { clearTenantReceiptSettings, getTenantReceiptSettings, saveTenantReceiptSettings } from '../api/rental'
import { cloneReceiptSettings, defaultReceiptSettings, normalizeReceiptSettings, receiptFieldDefs, type ReceiptSettings } from '../stores/receipt'

const props = defineProps<{ tenantId: number | null }>()
const custom = ref(false)
const draft = ref<ReceiptSettings>(defaultReceiptSettings())
const loading = ref(false)
const saving = ref(false)
const message = ref('')
const messageType = ref<'ok' | 'error'>('ok')

async function load() {
  if (!props.tenantId) return
  loading.value = true
  message.value = ''
  try {
    const res = await getTenantReceiptSettings(props.tenantId)
    if (res.data?.code !== 0) throw new Error(res.data?.message || '加载失败')
    const settings = res.data.data?.settings ?? null
    custom.value = !!settings
    draft.value = settings ? normalizeReceiptSettings(settings) : normalizeReceiptSettings(res.data.data?.effective)
  } catch (e: any) {
    message.value = e?.response?.data?.message || e?.message || '加载失败'
    messageType.value = 'error'
  } finally {
    loading.value = false
  }
}

function chooseInherit() {
  custom.value = false
  draft.value = defaultReceiptSettings()
}
function chooseCustom() {
  custom.value = true
  if (!draft.value.custom_fields.length && Object.values(draft.value.fields).every(Boolean)) draft.value = defaultReceiptSettings()
}
function addCustomField() {
  if (draft.value.custom_fields.length >= 20) return
  const index = draft.value.custom_fields.length + 1
  draft.value.custom_fields.push({ key: `tenant_custom_${index}`, label: '', value: '', enabled: true, sort: index })
}
async function save() {
  if (!props.tenantId || saving.value) return
  saving.value = true
  message.value = ''
  try {
    if (!custom.value) {
      const res = await clearTenantReceiptSettings(props.tenantId)
      if (res.data?.code !== 0) throw new Error(res.data?.message || '保存失败')
    } else {
      const normalized = normalizeReceiptSettings(draft.value)
      const res = await saveTenantReceiptSettings(props.tenantId, normalized)
      if (res.data?.code !== 0) throw new Error(res.data?.message || '保存失败')
      draft.value = normalized
    }
    message.value = '已保存'
    messageType.value = 'ok'
  } catch (e: any) {
    message.value = e?.response?.data?.message || e?.message || '保存失败'
    messageType.value = 'error'
  } finally {
    saving.value = false
  }
}

watch(() => props.tenantId, load, { immediate: true })
</script>
