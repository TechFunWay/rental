<template>
  <div class="rounded-xl border border-border p-3.5 space-y-3" @keydown.enter.prevent>
    <div class="flex flex-wrap items-start justify-between gap-2">
      <div>
        <p class="text-xs font-semibold text-muted-foreground">本房源收据显示</p>
        <p class="text-[11px] text-muted-foreground mt-1 leading-relaxed">
          默认继承你的全局收据设置；也可只为本房源单独设置，不会改动全局。
          优先级：租户单独设置 &gt; 本房源设置 &gt; 全局。
        </p>
      </div>
      <span v-if="loading" class="text-[11px] text-muted-foreground">加载中…</span>
    </div>

    <div class="flex flex-wrap gap-1.5">
      <button type="button" class="px-2.5 py-1.5 rounded-lg text-xs border" :class="!custom ? 'border-brand-500/60 bg-brand-500/10 text-foreground' : 'border-border text-muted-foreground'" @click="chooseInherit">继承全局</button>
      <button type="button" class="px-2.5 py-1.5 rounded-lg text-xs border" :class="custom ? 'border-brand-500/60 bg-brand-500/10 text-foreground' : 'border-border text-muted-foreground'" @click="chooseCustom">单独设置</button>
    </div>

    <div v-if="custom" class="space-y-3">
      <div class="grid grid-cols-2 sm:grid-cols-3 gap-1.5">
        <label v-for="field in receiptFieldDefs" :key="field.key" class="flex items-center gap-1.5 rounded-lg border border-border px-2 py-1.5 text-[11px] cursor-pointer select-none">
          <input v-model="draft.fields[field.key]" type="checkbox" class="h-3.5 w-3.5 accent-brand-500" />
          {{ field.label }}
        </label>
      </div>

      <div class="space-y-1.5">
        <div v-for="(field, index) in draft.custom_fields" :key="field.key || index" class="grid grid-cols-2 sm:grid-cols-[1fr_1fr_auto] gap-1.5 items-center">
          <input v-model="field.label" type="text" maxlength="40" class="input-field !py-1.5 !px-2" placeholder="名称，如 网络费" />
          <input v-model="field.value" type="text" maxlength="200" class="input-field !py-1.5 !px-2" placeholder="内容" />
          <button type="button" class="text-[11px] text-destructive px-2 min-h-8" @click="draft.custom_fields.splice(index, 1)">删除</button>
        </div>
        <button type="button" class="btn-ghost !py-1 !px-2 text-[11px]" :disabled="draft.custom_fields.length >= 20" @click="addCustomField">＋ 添加自定义文本</button>
      </div>

      <div class="flex items-center justify-end gap-2">
        <button type="button" class="btn-ghost !py-1.5 !px-3 text-xs" :disabled="saving" @click="save">保存本房源设置</button>
      </div>
    </div>
    <div v-if="!custom" class="flex items-center justify-between gap-2">
      <span class="text-[11px] text-muted-foreground">当前与全局设置保持一致</span>
      <button type="button" class="btn-ghost !py-1.5 !px-3 text-xs" :disabled="saving || !roomId" @click="save">保存为继承全局</button>
    </div>
    <p class="text-[11px] leading-4 text-muted-foreground">
      新账单开票时会保存快照，历史重打不随设置改变；要改已有账单，请到「偏好设置 → 收据字段」点「应用到已有账单」。
    </p>
    <p v-if="message" class="text-[11px]" :class="messageType === 'error' ? 'text-destructive' : 'text-emerald-600'">{{ message }}</p>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { clearRoomReceiptSettings, getRoomReceiptSettings, saveRoomReceiptSettings } from '../api/rental'
import { cloneReceiptSettings, defaultReceiptSettings, normalizeReceiptSettings, receiptFieldDefs, type ReceiptSettings } from '../stores/receipt'

const props = defineProps<{ roomId: number | null }>()
const custom = ref(false)
const draft = ref<ReceiptSettings>(defaultReceiptSettings())
const loading = ref(false)
const saving = ref(false)
const message = ref('')
const messageType = ref<'ok' | 'error'>('ok')

async function load() {
  if (!props.roomId) return
  loading.value = true
  message.value = ''
  try {
    const res = await getRoomReceiptSettings(props.roomId)
    if (res.data?.code !== 0) throw new Error(res.data?.message || '加载失败')
    const settings = res.data.data?.settings ?? null
    custom.value = !!settings
    draft.value = cloneReceiptSettings(normalizeReceiptSettings(settings ?? res.data.data?.effective))
  } catch (e: any) {
    message.value = e?.response?.data?.message || e?.message || '加载失败'
    messageType.value = 'error'
  } finally {
    loading.value = false
  }
}

function chooseInherit() {
  custom.value = false
}
function chooseCustom() {
  custom.value = true
  draft.value = cloneReceiptSettings(draft.value || defaultReceiptSettings())
}
function addCustomField() {
  if (draft.value.custom_fields.length >= 20) return
  const index = draft.value.custom_fields.length + 1
  draft.value.custom_fields.push({ key: `room_custom_${Date.now().toString(36)}_${index}`, label: '', value: '', enabled: true, sort: index })
}
async function save() {
  if (!props.roomId || saving.value) return
  saving.value = true
  message.value = ''
  try {
    if (!custom.value) {
      const res = await clearRoomReceiptSettings(props.roomId)
      if (res.data?.code !== 0) throw new Error(res.data?.message || '保存失败')
      custom.value = false
      draft.value = cloneReceiptSettings(normalizeReceiptSettings(res.data.data?.effective))
      message.value = '已改为继承全局'
    } else {
      const normalized = normalizeReceiptSettings(draft.value)
      const res = await saveRoomReceiptSettings(props.roomId, normalized)
      if (res.data?.code !== 0) throw new Error(res.data?.message || '保存失败')
      draft.value = cloneReceiptSettings(normalized)
      message.value = '已保存本房源设置'
    }
    messageType.value = 'ok'
  } catch (e: any) {
    message.value = e?.response?.data?.message || e?.message || '保存失败'
    messageType.value = 'error'
  } finally {
    saving.value = false
  }
}

watch(() => props.roomId, load, { immediate: true })
</script>
