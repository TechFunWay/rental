<template>
  <button type="button" class="btn-ghost" :disabled="disabled || sharing" @click="share">
    {{ sharing ? '分享中…' : label }}
  </button>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Bill, PropertyMeta } from '../api/rental'
import { billToText, safeTextFilename, type ReceiptItems } from '../utils/receipt-text'
import { shareReceiptText } from '../utils/receipt-share'
import { defaultReceiptSettings, normalizeReceiptSettings, type ReceiptBillSnapshot, type ReceiptSettings } from '../stores/receipt'
import { toast } from '../utils/toast'

const props = withDefaults(defineProps<{
  bill: Bill & ReceiptBillSnapshot
  items?: ReceiptItems
  property?: PropertyMeta | null
  settings?: ReceiptSettings
  /** 自定义账单模板渲染后的纯文本；不传时沿用系统默认单据文本 */
  text?: string
  filename?: string
  label?: string
  disabled?: boolean
}>(), {
  label: '分享',
  disabled: false,
})

const sharing = ref(false)
const settings = computed(() => props.settings || (props.bill.receipt_settings ? normalizeReceiptSettings(props.bill.receipt_settings) : defaultReceiptSettings()))
const filename = computed(() => props.filename || safeTextFilename('收费单据', props.bill.period, props.bill.room_label || props.bill.room_no))

async function share() {
  if (sharing.value) return
  sharing.value = true
  try {
    const text = props.text ?? billToText(props.bill, props.items, props.property, settings.value)
    const result = await shareReceiptText({ title: props.property?.name || '收费单据', text, filename: filename.value })
    if (result === 'downloaded') toast('当前环境不支持系统分享，已下载 TXT 单据')
    else if (result === 'failed') toast('分享失败，请使用导出 TXT', 'error')
    else if (result === 'shared-file' || result === 'shared-text') toast('已打开系统分享')
  } finally {
    sharing.value = false
  }
}
</script>
