<!--
  加入共同台账（2026-12-12 方案A）：家人在微信里点邀请链接就能进来。
  - 免登录读台账名与管理者（公开接口）；
  - 未登录先记住 token 再去登录，登录成功自动回到本页；
  - 已登录点一下就加入（默认各模块只读），之后由管理者按角色调权限。
-->
<template>
  <div class="min-h-screen bg-background text-foreground">
    <div class="max-w-md mx-auto px-3 py-6 sm:py-10 space-y-3">
      <div class="rounded-2xl bg-gradient-to-br from-brand-500 to-brand-600 text-white px-4 py-4">
        <div class="text-lg font-bold">加入共同台账</div>
        <div class="text-[12px] text-white/85 mt-0.5">
          {{ info?.ledger_name || '正在读取邀请…' }}
        </div>
      </div>

      <div v-if="loadError" class="surface rounded-2xl p-4 text-sm text-destructive">{{ loadError }}</div>
      <div v-else-if="!info" class="surface rounded-2xl p-6 text-center text-sm text-muted-foreground">加载中…</div>

      <template v-else>
        <div class="surface rounded-2xl p-4 space-y-2">
          <div class="text-sm">
            <span class="font-semibold">{{ info.owner_name || '管理者' }}</span>
            邀请你一起管理
            <span class="font-semibold">「{{ info.ledger_name }}」</span>
          </div>
          <div class="text-[12px] text-muted-foreground leading-5">
            加入后默认只有查看权限，台账管理者可以按角色给你开抄表、账单、收款等操作权限。
            当前共 {{ info.member_count }} 人在这个台账里。
          </div>
        </div>

        <div v-if="!authed" class="surface rounded-2xl p-4 space-y-3">
          <div class="text-sm text-muted-foreground">先登录（没有账号就注册一个），登录后会自动回到这一页。</div>
          <button type="button" class="btn-brand w-full" @click="goLogin">去登录 / 注册</button>
        </div>

        <div v-else class="surface rounded-2xl p-4 space-y-3">
          <button type="button" class="btn-brand w-full" :disabled="joining" @click="join">
            {{ joining ? '加入中…' : (joined ? '已加入，进入台账' : '加入这个台账') }}
          </button>
          <button type="button" class="btn-ghost w-full" @click="router.push('/')">先去我的首页</button>
        </div>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { acceptLedgerInvite, getLedgerInviteInfo } from '../api/ledger'
import { useAuthStore } from '../stores/auth'
import { useLedgerStore } from '../stores/ledger'
import { toast } from '../utils/toast'

const PENDING_KEY = 'rental.pending_join_token'

const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const ledgerStore = useLedgerStore()

const token = computed(() => String(route.params.token || ''))
const authed = computed(() => !!authStore.user)
const info = ref<{ ledger_name: string; owner_name: string; member_count: number } | null>(null)
const loadError = ref('')
const joining = ref(false)
const joined = ref(false)

onMounted(async () => {
  if (!token.value) {
    loadError.value = '邀请链接不完整，请让管理者重新生成'
    return
  }
  // 记住 token：未登录去登录，回来后还能继续加入
  try { localStorage.setItem(PENDING_KEY, token.value) } catch { /* 忽略隐私模式 */ }
  try {
    const res = await getLedgerInviteInfo(token.value)
    if (res.data?.code === 0) {
      info.value = res.data.data || null
    } else {
      loadError.value = res.data?.message || '邀请链接已失效'
    }
  } catch (err: any) {
    loadError.value = err?.response?.data?.message || '邀请链接已失效，请联系台账管理者'
  }
})

function goLogin() {
  router.push({ path: '/login' })
}

async function join() {
  if (joining.value) return
  joining.value = true
  try {
    const res = await acceptLedgerInvite(token.value)
    if (res.data?.code === 0) {
      const data = res.data.data
      joined.value = true
      try { localStorage.removeItem(PENDING_KEY) } catch { /* 忽略 */ }
      await ledgerStore.load(true)
      if (data?.ledger_id) ledgerStore.switchLedger(data.ledger_id)
      toast(data?.joined ? '已加入台账' : '你已经在这个台账里', 'success')
      router.push('/')
    } else {
      toast(res.data?.message || '加入失败', 'error')
    }
  } catch (err: any) {
    toast(err?.response?.data?.message || '加入失败，请稍后重试', 'error')
  } finally {
    joining.value = false
  }
}
</script>
