<template>
  <div class="page-container animate-fade-in">
    <!-- Profile hero -->
    <div class="relative overflow-hidden rounded-2xl bg-brand-gradient p-6 sm:p-8 shadow-glow">
      <div class="absolute -top-16 -right-10 w-64 h-64 rounded-full bg-white/10 blur-2xl"></div>
      <div class="absolute -bottom-20 -left-10 w-56 h-56 rounded-full bg-black/10 blur-2xl"></div>
      <div class="relative flex items-center gap-5">
        <div class="w-20 h-20 rounded-2xl bg-white/15 backdrop-blur ring-1 ring-white/25 flex items-center justify-center text-white font-display font-extrabold text-3xl shrink-0">
          {{ userInitial }}
        </div>
        <div class="min-w-0">
          <h1 class="text-2xl font-display font-extrabold text-white truncate">{{ authStore.user?.username }}</h1>
          <div class="flex items-center gap-2 mt-2">
            <span class="badge bg-white/20 text-white backdrop-blur">
              <svg class="w-3 h-3" fill="currentColor" viewBox="0 0 20 20"><path d="M10 1l2.39 4.84L18 6.66l-4 3.9.94 5.5L10 13.5l-4.94 2.56.94-5.5-4-3.9 5.61-.82L10 1z"/></svg>
              {{ authStore.isSuperAdmin ? '超级管理员' : (authStore.isAdmin ? '管理员' : '普通用户') }}
            </span>
            <span class="text-white/70 text-sm">@{{ authStore.user?.username }}</span>
          </div>
        </div>
      </div>
    </div>

    <div class="grid grid-cols-1 lg:grid-cols-2 gap-6">
      <!-- Change password -->
      <section class="surface rounded-2xl p-3.5 sm:p-7">
        <div class="flex items-center gap-3 mb-5">
          <div class="w-10 h-10 rounded-xl bg-brand-50 dark:bg-brand-500/15 text-brand-600 dark:text-brand-300 flex items-center justify-center">
            <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><rect x="5" y="11" width="14" height="9" rx="2" stroke-width="2"/><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 11V8a4 4 0 118 0v3"/></svg>
          </div>
          <h2 class="text-lg font-bold text-foreground">修改密码</h2>
        </div>
        <form @submit.prevent="handleChangePassword" class="space-y-4">
          <div>
            <label class="block text-sm font-medium text-foreground mb-1.5">当前密码</label>
            <input v-model="oldPassword" type="password" required class="input-field" autofocus />
          </div>
          <div>
            <label class="block text-sm font-medium text-foreground mb-1.5">新密码</label>
            <input v-model="newPassword" type="password" required class="input-field" />
          </div>
          <div>
            <label class="block text-sm font-medium text-foreground mb-1.5">确认新密码</label>
            <input v-model="confirmPassword" type="password" required class="input-field" />
          </div>
          <p v-if="pwdMsg" :class="pwdSuccess ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-600 dark:text-rose-400'" class="text-sm">{{ pwdMsg }}</p>
          <button type="submit" :disabled="pwdLoading" class="btn-brand">{{ pwdLoading ? '修改中...' : '修改密码' }}</button>
        </form>
      </section>

      <!-- 账号信息：手机号是注册时填的（只作联系/认人用途），此前收了却没有任何
           界面能看到自己的号码；这里做成只读展示（改号请让管理员在用户列表里核对）。 -->
      <section class="surface rounded-2xl p-3.5 sm:p-7">
        <div class="flex items-center gap-3 mb-5">
          <div class="w-10 h-10 rounded-xl bg-sky-50 dark:bg-sky-500/15 text-sky-600 dark:text-sky-300 flex items-center justify-center">
            <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><rect x="7" y="2.5" width="10" height="19" rx="2.5" stroke-width="2"/><path stroke-linecap="round" stroke-width="2" d="M11 18.5h2"/></svg>
          </div>
          <h2 class="text-lg font-bold text-foreground">账号信息</h2>
        </div>
        <div class="space-y-2.5 text-sm">
          <div class="flex items-center justify-between gap-3">
            <span class="text-muted-foreground">用户名</span>
            <span class="font-semibold text-foreground truncate">{{ authStore.user?.username || '—' }}</span>
          </div>
          <div class="flex items-center justify-between gap-3">
            <span class="text-muted-foreground">手机号</span>
            <span class="font-semibold text-foreground tabular-nums">{{ ownPhone || '未填写' }}</span>
          </div>
          <div class="flex items-center justify-between gap-3">
            <span class="text-muted-foreground">角色</span>
            <span class="font-semibold text-foreground">{{ authStore.isAdmin ? '管理员' : '普通用户' }}</span>
          </div>
        </div>
        <p class="text-[11px] text-muted-foreground mt-3 leading-5">手机号只用于联系与认人，不参与登录；需要修改请联系管理员。</p>
      </section>

      <!-- API Key -->
      <section class="surface rounded-2xl p-3.5 sm:p-7">
        <div class="flex items-center gap-3 mb-5">
          <div class="w-10 h-10 rounded-xl bg-amber-50 dark:bg-amber-500/15 text-amber-600 dark:text-amber-300 flex items-center justify-center">
            <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15 7a2 2 0 012 2m4 0a6 6 0 01-7.743 5.743L11 17H9v2H7v2H4a1 1 0 01-1-1v-2.586a1 1 0 01.293-.707l5.964-5.964A6 6 0 1121 9z"/></svg>
          </div>
          <h2 class="text-lg font-bold text-foreground">API Key</h2>
        </div>
        <div class="space-y-4">
          <p class="text-sm text-muted-foreground">用于以编程方式访问接口，请妥善保管，泄露后请立即重新生成。</p>
          <div v-if="apiKey" class="flex items-center gap-2">
            <code class="flex-1 px-3.5 py-2.5 rounded-xl bg-muted border border-border text-sm text-foreground font-mono break-all">{{ apiKey }}</code>
            <button @click="copyApiKey" class="btn-ghost !px-3 !py-2.5 shrink-0">复制</button>
          </div>
          <p v-if="apiKeyMsg" :class="apiKeySuccess ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-600 dark:text-rose-400'" class="text-sm">{{ apiKeyMsg }}</p>
          <button @click="handleRegenerateApiKey" :disabled="apiKeyLoading" class="btn-brand">{{ apiKeyLoading ? '生成中...' : '重新生成 API Key' }}</button>
        </div>
      </section>
    </div>

    <!-- Security questions -->
    <section class="surface rounded-2xl p-3.5 sm:p-7">
      <div class="flex items-center gap-3 mb-5">
        <div class="w-10 h-10 rounded-xl bg-emerald-50 dark:bg-emerald-500/15 text-emerald-600 dark:text-emerald-300 flex items-center justify-center">
          <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 12l2 2 4-4m5.618-4.016A11.955 11.955 0 0112 2.944a11.955 11.955 0 01-8.618 3.04A12.02 12.02 0 003 9c0 5.591 3.824 10.29 9 11.622 5.176-1.332 9-6.03 9-11.622 0-1.042-.133-2.052-.382-3.016z"/></svg>
        </div>
        <h2 class="text-lg font-bold text-foreground">安全问题</h2>
      </div>

      <div v-if="hasQuestions" class="flex items-center gap-2 text-sm text-emerald-600 dark:text-emerald-400 bg-emerald-50 dark:bg-emerald-500/10 border border-emerald-100 dark:border-emerald-500/20 rounded-xl px-4 py-3 mb-4">
        <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z"/></svg>
        安全问题已设置，可用于找回密码
      </div>

      <p class="text-sm text-muted-foreground mb-4">{{ hasQuestions ? '修改安全问题，忘记密码时用于身份验证。' : '设置安全问题，忘记密码时用于身份验证。' }}可设置 1–6 组，默认 3 组。</p>
      <div class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
        <div v-for="(item, idx) in qa" :key="idx" class="space-y-3">
          <div>
            <div class="mb-1.5 flex items-center justify-between">
              <label class="block text-sm font-medium text-foreground">问题 {{ idx + 1 }}</label>
              <button v-if="qa.length > 1" type="button" class="text-xs text-rose-600 hover:underline dark:text-rose-400" @click="removeQuestion(idx)">移除</button>
            </div>
            <input v-model="item.q" type="text" class="input-field" :placeholder="`安全问题 ${idx + 1}`" />
          </div>
          <div>
            <label class="block text-sm font-medium text-foreground mb-1.5">答案 {{ idx + 1 }}</label>
            <input v-model="item.a" type="text" class="input-field" :placeholder="`答案 ${idx + 1}`" />
          </div>
        </div>
      </div>
      <button v-if="qa.length < 6" type="button" class="btn-secondary mt-3 text-sm" @click="addQuestion">＋ 增加一组安全问题</button>
      <p v-if="secMsg" :class="secSuccess ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-600 dark:text-rose-400'" class="text-sm mt-4">{{ secMsg }}</p>
      <button @click="handleSetQuestions" :disabled="secLoading" class="btn-brand mt-4">{{ secLoading ? '保存中...' : (hasQuestions ? '修改安全问题' : '设置安全问题') }}</button>
    </section>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import { changePassword, getCurrentUser, regenerateAPIKey } from '../api/auth'
import { getSecurityQuestions, setSecurityQuestionsList } from '../api/security'
import { passwordValidationError } from '../utils/password'

const authStore = useAuthStore()
const router = useRouter()
const userInitial = computed(() => (authStore.user?.username || 'U').charAt(0).toUpperCase())

const oldPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const pwdLoading = ref(false)
const pwdMsg = ref('')
const pwdSuccess = ref(false)

const hasQuestions = ref(false)
const qa = ref<{ q: string; a: string }[]>([
  { q: '', a: '' },
  { q: '', a: '' },
  { q: '', a: '' },
])

function addQuestion() {
  if (qa.value.length < 6) qa.value.push({ q: '', a: '' })
}

function removeQuestion(idx: number) {
  if (qa.value.length > 1) qa.value.splice(idx, 1)
}
const secLoading = ref(false)
const secMsg = ref('')
const secSuccess = ref(false)

const apiKey = ref('')
const apiKeyLoading = ref(false)
const apiKeyMsg = ref('')
const apiKeySuccess = ref(false)

// 自己的手机号：/auth/check 的 user 里没有这个字段，个人资料页单独拉 /auth/me
// （后端已下发 phone）。只读展示。
const ownPhone = ref('')

onMounted(async () => {
  // 个人资料页与总览共用同一份安全问题状态。这里显式同步，避免页面显示
  // “已设置”但 auth store 仍是旧值，返回总览又弹出未设置引导。
  await authStore.refreshSecurityQuestions()
  try {
    const me = await getCurrentUser()
    if (me.data?.code === 0) ownPhone.value = me.data.data?.phone || ''
  } catch {}
  try {
    const res = await getSecurityQuestions()
    if (res.data?.code === 0 && res.data.data?.has_questions) {
      hasQuestions.value = true
      const list: string[] = Array.isArray(res.data.data.questions) ? res.data.data.questions : []
      if (list.length > 0) {
        qa.value = list.map((q) => ({ q, a: '' }))
      } else {
        qa.value = [
          { q: res.data.data.question1 || '', a: '' },
          { q: res.data.data.question2 || '', a: '' },
          { q: res.data.data.question3 || '', a: '' },
        ]
      }
    }
  } catch {}
})

async function handleChangePassword() {
  const validationError = passwordValidationError(newPassword.value)
  if (validationError) {
    pwdMsg.value = validationError
    pwdSuccess.value = false
    return
  }
  if (newPassword.value !== confirmPassword.value) {
    pwdMsg.value = '两次密码不一致'
    pwdSuccess.value = false
    return
  }
  pwdLoading.value = true
  pwdMsg.value = ''
  try {
    const res = await changePassword(oldPassword.value, newPassword.value)
    if (res.data?.code === 0) {
      pwdMsg.value = '密码修改成功，请重新登录'
      pwdSuccess.value = true
      oldPassword.value = ''
      newPassword.value = ''
      confirmPassword.value = ''
      setTimeout(() => {
        void authStore.endSession()
        router.push('/login')
      }, 800)
    } else {
      pwdMsg.value = res.data?.message || '修改失败'
      pwdSuccess.value = false
    }
  } catch (err: any) {
    pwdMsg.value = err.response?.data?.message || '网络错误'
    pwdSuccess.value = false
  } finally {
    pwdLoading.value = false
  }
}

async function handleSetQuestions() {
  secLoading.value = true
  secMsg.value = ''
  try {
    const res = await setSecurityQuestionsList(qa.value.map((item) => ({ question: item.q, answer: item.a })))
    if (res.data?.code === 0) {
      secMsg.value = hasQuestions.value ? '安全问题修改成功' : '安全问题设置成功'
      secSuccess.value = true
      hasQuestions.value = true
      authStore.refreshSecurityQuestions()
    } else {
      secMsg.value = res.data?.message || '设置失败'
      secSuccess.value = false
    }
  } catch (err: any) {
    secMsg.value = err.response?.data?.message || '网络错误'
    secSuccess.value = false
  } finally {
    secLoading.value = false
  }
}

async function handleRegenerateApiKey() {
  apiKeyLoading.value = true
  apiKeyMsg.value = ''
  try {
    const res = await regenerateAPIKey()
    if (res.data?.code === 0) {
      apiKey.value = res.data.data?.api_key || res.data.data?.apiKey || ''
      apiKeyMsg.value = 'API Key 已重新生成'
      apiKeySuccess.value = true
    } else {
      apiKeyMsg.value = res.data?.message || '生成失败'
      apiKeySuccess.value = false
    }
  } catch (err: any) {
    apiKeyMsg.value = err.response?.data?.message || '网络错误'
    apiKeySuccess.value = false
  } finally {
    apiKeyLoading.value = false
  }
}

function copyApiKey() {
  navigator.clipboard.writeText(apiKey.value)
  apiKeyMsg.value = '已复制到剪贴板'
  apiKeySuccess.value = true
  setTimeout(() => { apiKeyMsg.value = '' }, 2000)
}
</script>
