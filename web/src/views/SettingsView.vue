<template>
  <div class="page-container animate-fade-in">
    <PageHeader title="偏好设置" description="管理你的个人功能配置" />

    <div v-if="errorMsg" class="surface rounded-2xl px-5 py-3 text-sm text-destructive">
      {{ errorMsg }}
    </div>

    <div v-if="loading" class="space-y-3">
      <div v-for="i in 4" :key="i" class="h-20 rounded-xl bg-muted animate-pulse"></div>
    </div>

    <template v-else>
      <section class="surface rounded-2xl p-3.5 sm:p-6">
        <div class="flex flex-wrap items-start justify-between gap-2">
          <div>
            <h2 class="text-sm sm:text-base font-bold text-foreground">个人资料</h2>
            <p class="text-[11px] sm:text-sm text-muted-foreground mt-1">
              显示名用于收据开单人等展示场景；留空时使用用户名。
            </p>
          </div>
          <span class="text-[11px] text-muted-foreground">用户名 {{ profile?.username || authStore.user?.username || '—' }}</span>
        </div>

        <form class="mt-3 flex flex-col sm:flex-row sm:items-end gap-2" @submit.prevent="saveProfile">
          <label class="flex-1 min-w-0">
            <span class="block text-xs font-medium text-muted-foreground mb-1">显示名</span>
            <input
              v-model="displayName"
              type="text"
              class="input-field"
              placeholder="请输入显示名，最多40个字符"
              :disabled="profileSaving"
            />
          </label>
          <button type="submit" class="btn-brand !px-3 !py-2 text-[13px] sm:!px-4 sm:!py-2.5 sm:text-sm" :disabled="profileSaving">
            {{ profileSaving ? '保存中…' : '保存显示名' }}
          </button>
        </form>
        <div class="mt-1.5 flex items-center justify-between gap-3 text-[11px] text-muted-foreground">
          <span>支持中文、英文和 emoji，保存时会自动去除首尾空白。</span>
          <span class="tabular-nums shrink-0">{{ displayNameLength }}/40</span>
        </div>
        <p v-if="profileError" class="mt-2 text-xs text-destructive">{{ profileError }}</p>
      </section>

      <ConfigGroupList
        class="mt-4"
        ref="listRef"
        :items="items"
        @save="handleSave"
      />
      <ReceiptFieldsCard v-if="authStore.isLandlord" class="mt-4" />
    </template>

    <!-- 收费项目（共享业务数据）：无业务权限的用户不展示；
         租房设置（水价电价等）已升级为系统级，管理员到「系统配置」页维护 -->
    <FeeItemsCard v-if="ledgerStore.canView('bills')" class="mt-4" />

    <!-- 缴费提醒通知：钉钉 / 邮箱 / 短信 / QQ 机器人渠道绑定与测试 -->
    <NotifyChannelsCard v-if="ledgerStore.canRead" class="mt-4" />

    <!-- 帮助与反馈：项目地址只对超级管理员显示（2026-12-22 用户要求） -->
    <section v-if="authStore.isSuperAdmin" class="surface rounded-2xl p-3.5 sm:p-6 mt-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="min-w-0">
          <h3 class="text-sm font-bold text-foreground">帮助与反馈</h3>
          <p class="text-[11px] sm:text-sm text-muted-foreground mt-0.5">
            使用中遇到问题或有新点子，欢迎到 GitHub 提 issue，也欢迎查看项目主页与更新。
          </p>
        </div>
        <div class="flex items-center gap-2 shrink-0">
          <a
            href="https://github.com/TechFunWay/rental"
            target="_blank"
            rel="noopener noreferrer"
            class="btn-ghost !px-3 !py-2 text-xs"
          >GitHub 项目主页</a>
          <a
            href="https://github.com/TechFunWay/rental/issues"
            target="_blank"
            rel="noopener noreferrer"
            class="btn-ghost !px-3 !py-2 text-xs"
          >问题反馈</a>
        </div>
      </div>
    </section>

    <!-- 支持开发者（仅超级管理员可见，赞赏完全自愿） -->
    <div v-if="authStore.isSuperAdmin" class="surface rounded-2xl p-3.5 sm:p-6">
      <div class="flex flex-wrap items-center justify-between gap-4">
        <div class="flex items-start gap-3">
          <div class="w-10 h-10 rounded-xl bg-amber-400/15 text-amber-500 flex items-center justify-center shrink-0">
            <svg class="w-5 h-5" fill="currentColor" viewBox="0 0 24 24"><path d="M12 21.35l-1.45-1.32C5.4 15.36 2 12.28 2 8.5 2 5.42 4.42 3 7.5 3c1.74 0 3.41.81 4.5 2.09C13.09 3.81 14.76 3 16.5 3 19.58 3 22 5.42 22 8.5c0 3.78-3.4 6.86-8.55 11.54L12 21.35z"/></svg>
          </div>
          <div>
            <h3 class="text-sm font-bold text-foreground">支持开发者</h3>
            <p class="text-sm text-muted-foreground mt-1 leading-relaxed">
              这个应用免费、无广告，数据完全保存在你自己的设备上。
              它对你有多大价值，就按你认可的价格自愿支持；
              <strong class="text-foreground">也可以不给，不影响使用</strong>。
            </p>
            <p v-if="supportStore.donateSupported" class="text-xs text-emerald-500 mt-2">❤ 感谢你的支持，这也太暖了</p>
          </div>
        </div>
        <button class="btn-brand !px-4 !py-2" @click="supportStore.open()">
          {{ supportStore.donateSupported ? '再次赞赏' : '去赞赏' }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import PageHeader from '../components/PageHeader.vue'
import ConfigGroupList from '../components/ConfigGroupList.vue'
import FeeItemsCard from '../components/FeeItemsCard.vue'
import NotifyChannelsCard from '../components/NotifyChannelsCard.vue'
import ReceiptFieldsCard from '../components/ReceiptFieldsCard.vue'
import { getUserConfigMeta, updateConfig } from '../api/config'
import type { ConfigMeta } from '../api/config'
import { useThemeStore } from '../stores/theme'
import { useAuthStore } from '../stores/auth'
import { useLedgerStore } from '../stores/ledger'
import { useSupportStore } from '../stores/support'
import { getProfile, updateProfile, type UserProfile } from '../api/user'
import { toast } from '../utils/toast'

const authStore = useAuthStore()
const ledgerStore = useLedgerStore()
const supportStore = useSupportStore()
const items = ref<ConfigMeta[]>([])
const loading = ref(false)
const errorMsg = ref('')
const listRef = ref<InstanceType<typeof ConfigGroupList> | null>(null)
const profile = ref<UserProfile | null>(null)
const displayName = ref('')
const profileSaving = ref(false)
const profileError = ref('')
const displayNameLength = computed(() => Array.from(displayName.value).length)

onMounted(loadPage)

async function loadPage() {
  loading.value = true
  errorMsg.value = ''
  profileError.value = ''
  try {
    const [metaResult, profileResult] = await Promise.allSettled([getUserConfigMeta(), getProfile()])
    if (metaResult.status === 'fulfilled') {
      const res = metaResult.value
      if (res.data?.code === 0) {
        items.value = Array.isArray(res.data.data)
          ? res.data.data.filter((item: ConfigMeta) => !['rental_receipt_settings', 'rental_bill_statement'].includes(item.key))
          : []
      } else {
        errorMsg.value = res.data?.message || '加载配置失败'
      }
    } else {
      errorMsg.value = '加载配置失败'
    }
    if (profileResult.status === 'fulfilled') {
      const res = profileResult.value
      if (res.data?.code === 0 && res.data.data) {
        profile.value = res.data.data as UserProfile
        displayName.value = profile.value.display_name || profile.value.username
      } else {
        profileError.value = res.data?.message || '加载个人资料失败'
      }
    } else {
      profileError.value = '加载个人资料失败'
    }
  } finally {
    loading.value = false
  }
}

async function saveProfile() {
  profileError.value = ''
  const normalized = displayName.value.trim()
  if (Array.from(normalized).length > 40) {
    profileError.value = '显示名不能超过40个字符'
    return
  }
  profileSaving.value = true
  try {
    const res = await updateProfile(normalized)
    if (res.data?.code === 0 && res.data.data) {
      profile.value = res.data.data as UserProfile
      displayName.value = normalized
      authStore.setDisplayName(profile.value.display_name)
      toast('显示名已保存')
    } else {
      profileError.value = res.data?.message || '保存显示名失败'
    }
  } catch (err: any) {
    profileError.value = err.response?.data?.message || '网络错误'
  } finally {
    profileSaving.value = false
  }
}

async function handleSave(key: string, value: string) {
  errorMsg.value = ''
  try {
    const res = await updateConfig(key, value)
    if (res.data?.code === 0) {
      const idx = items.value.findIndex((it) => it.key === key)
      if (idx >= 0) {
        items.value[idx] = { ...items.value[idx], value }
      }
      listRef.value?.markSaved(key)
      if (key === 'theme_mode') {
        const themeStore = useThemeStore()
        if (themeStore.mode !== value) {
          themeStore.setMode(value as 'light' | 'dark' | 'system')
        }
      }
    } else {
      errorMsg.value = res.data?.message || '保存失败'
      listRef.value?.markFailed(key)
    }
  } catch (err: any) {
    errorMsg.value = err.response?.data?.message || '网络错误'
    listRef.value?.markFailed(key)
  }
}
</script>
