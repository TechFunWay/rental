<template>
  <div>
    <div class="flex items-center justify-between gap-2 mb-1.5">
      <span class="text-xs font-semibold text-muted-foreground">收款凭证（转账截图，选填）</span>
      <button
        type="button"
        class="btn-ghost !py-1 !px-2 text-[11px] shrink-0"
        :disabled="!billId || busy || items.length >= max"
        @click="pick"
      >
        {{ busy ? "上传中…" : "选择图片" }}
      </button>
    </div>
    <input ref="inputEl" type="file" accept="image/*" multiple class="hidden" aria-label="收款凭证图片" @change="onFiles" />

    <div v-if="items.length" class="grid grid-cols-3 gap-1.5 sm:grid-cols-4">
      <div
        v-for="it in items"
        :key="it.id"
        class="relative group aspect-square overflow-hidden rounded-lg border border-border bg-muted/40"
      >
        <img v-if="it.url" :src="it.url" :alt="it.file_name" class="w-full h-full object-cover" loading="lazy" />
        <div v-else class="w-full h-full flex items-center justify-center text-[10px] text-muted-foreground px-1 text-center break-all">{{ it.file_name }}</div>
        <button
          type="button"
          class="absolute top-0.5 right-0.5 w-5 h-5 rounded-full bg-black/60 text-white text-[12px] leading-none flex items-center justify-center opacity-90 hover:bg-rose-600"
          :title="`移除 ${it.file_name}`"
          @click="remove(it.id)"
        >
          ×
        </button>
      </div>
    </div>
    <p v-else class="text-[11px] leading-relaxed text-muted-foreground">
      微信/支付宝转账记录、银行回单照片都可以，上传前会自动压缩，单张 ≤20MB，最多 {{ max }} 张；只在收款记录与账单详情里可见，不会打进收据。
    </p>
    <p v-if="error" class="mt-1 text-[11px] text-destructive">{{ error }}</p>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { deletePaymentVoucher, uploadPaymentVouchers, type PaymentVoucher } from '../api/rental'
import { serverErrorMessage } from '../utils/apiError'
import { compressImageFiles } from '../utils/imageCompress'

// 收款凭证选择器：选完立刻上传（此时还没有流水 id，先挂账单），
// 登记收款成功后由后端在同一事务里把这些 id 绑到流水上。
const props = withDefaults(defineProps<{
  billId?: number
  max?: number
  disabled?: boolean
}>(), {
  billId: 0,
  max: 6,
  disabled: false,
})
const emit = defineEmits<{ (e: 'update:ids', ids: number[]): void }>()

interface LocalVoucher extends PaymentVoucher { url: string }

const inputEl = ref<HTMLInputElement | null>(null)
const items = ref<LocalVoucher[]>([])
const busy = ref(false)
const error = ref('')

function pick() {
  inputEl.value?.click()
}

function clearPreviews() {
  for (const it of items.value) {
    if (it.url) URL.revokeObjectURL(it.url)
  }
  items.value = []
  error.value = ''
  emit('update:ids', [])
}

// 换账单（弹窗复用同一个组件实例）时丢掉上一单的凭证，避免串单。
watch(() => props.billId, () => clearPreviews())

async function onFiles(event: Event) {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files || [])
  input.value = ''
  if (!files.length) return
  if (!props.billId) {
    error.value = '账单还没准备好，请稍后再传'
    return
  }
  const room = props.max - items.value.length
  if (room <= 0) {
    error.value = `收款凭证最多 ${props.max} 张`
    return
  }
  busy.value = true
  try {
    // 先按当前配置压缩，再做 20MB 预校验：几 MB 的原图压完通常只有几百 KB，不能提前拦下。
    const use = await compressImageFiles(files.slice(0, room))
    if (use.length < files.length) error.value = `一次最多 ${props.max} 张，已忽略超出的 ${files.length - room} 张`
    else error.value = ''
    const oversized = use.find((f) => f.size > 20 * 1024 * 1024)
    if (oversized) {
      error.value = `${oversized.name} 超过 20MB，请裁剪或截图后重新选择`
      return
    }
    const res = await uploadPaymentVouchers(props.billId, use)
    const env = res.data as { code: number; message: string; data?: { items?: PaymentVoucher[] } }
    if (env.code !== 0) {
      error.value = env.message || '凭证上传失败'
      return
    }
    for (const v of env.data?.items || []) {
      items.value.push({ ...v, url: URL.createObjectURL(use.find((f) => f.name === v.file_name) || use[0]) })
    }
    emit('update:ids', items.value.map((i) => i.id))
  } catch (err) {
    error.value = serverErrorMessage(err, '凭证上传失败，请检查网络后重试')
  } finally {
    busy.value = false
  }
}

async function remove(id: number) {
  const target = items.value.find((i) => i.id === id)
  if (!target) return
  // 服务端文件要真删，否则未使用的截图会堆在磁盘上等每日清理。
  try {
    await deletePaymentVoucher(id)
  } catch (err) {
    error.value = serverErrorMessage(err, '移除凭证失败')
    return
  }
  if (target.url) URL.revokeObjectURL(target.url)
  items.value = items.value.filter((i) => i.id !== id)
  emit('update:ids', items.value.map((i) => i.id))
}

defineExpose({ clear: clearPreviews, count: () => items.value.length })

onBeforeUnmount(() => {
  for (const it of items.value) if (it.url) URL.revokeObjectURL(it.url)
})
</script>
