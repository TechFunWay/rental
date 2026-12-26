<template>
  <div class="min-h-screen flex">
    <!-- Ambient theme-aware background -->
    <div class="app-bg" aria-hidden="true">
      <div class="glow glow-1"></div>
      <div class="glow glow-2"></div>
      <div class="glow glow-3"></div>
      <div class="app-grid"></div>
    </div>

    <!-- Sidebar -->
    <aside
      :class="[
        'fixed inset-y-0 left-0 z-40 w-72 p-3 pr-0 pb-[calc(0.75rem+env(safe-area-inset-bottom))] lg:pr-3 transform transition-transform duration-300 ease-out lg:translate-x-0',
        sidebarOpen ? 'translate-x-0' : '-translate-x-full'
      ]"
    >
      <!-- 边距由 aside 的 padding 承担：内层 h-full + 自身 margin 会超出视口，手机上底部被顶出屏幕 -->
      <div class="h-full rounded-2xl surface flex flex-col overflow-hidden">
        <!-- Brand -->
        <div class="flex items-center gap-3 h-20 px-6 border-b border-border">
          <div class="w-11 h-11 rounded-xl bg-brand-gradient flex items-center justify-center shadow-glow shrink-0">
            <span class="text-white font-display font-extrabold text-lg">{{ siteInitial }}</span>
          </div>
          <div class="min-w-0">
            <h1 class="text-base font-display font-bold text-foreground truncate">{{ authStore.siteTitle }}</h1>
            <p class="text-xs text-muted-foreground">管理控制台</p>
          </div>
        </div>

        <!-- Nav -->
        <nav class="flex-1 overflow-y-auto px-4 py-5 space-y-1">
          <!-- 当前台账一个模块都没勾（例如刚被邀请进来还没勾权限）：菜单会被
               下面的门禁全部隐藏，这里明说一句去哪儿切。 -->
          <div
            v-if="showNoPermHint"
            class="mb-2 rounded-xl border border-amber-400/40 bg-amber-400/10 px-3 py-2.5 text-xs leading-5 text-amber-700 dark:text-amber-200"
          >
            当前台账「{{ ledgerStore.current?.name || '未选择' }}」没有业务权限，菜单已隐藏。请切换到「我的台账」或联系台账管理者为你勾选权限。
          </div>
          <RouterLink
            v-for="item in visibleMainNav"
            :key="item.to"
            :to="item.to"
            class="nav-link group"
            :class="isActive(item.to) ? 'nav-link-active' : 'nav-link-idle'"
            @click="sidebarOpen = false"
          >
            <span
              class="nav-icon"
:class="isActive(item.to) ? 'bg-white/20 text-white' : 'bg-muted text-muted-foreground group-hover:text-brand-600 dark:group-hover:text-brand-300'"
              >
                <span v-html="item.icon" class="w-5 h-5 block"></span>
              </span>
              {{ item.label }}
              <span
                v-if="item.to === '/admin/bills' && unsettledBillCount"
                class="ml-auto inline-flex items-center justify-center min-w-[18px] h-[18px] px-1 rounded-full text-[11px] font-bold bg-rose-500 text-white tabular-nums"
                title="未结账单"
              >{{ unsettledBillCount > 99 ? '99+' : unsettledBillCount }}</span>
            </RouterLink>

          <!-- 租客门户（多角色，2026-11-25）：本账号同时被关联为某条租户档案时，
               从后台一键切到「自己作为租客」的视图看账单；绑定状态由 onMounted
               拉门户 status 判定，没绑定不显示。 -->
          <RouterLink
            v-if="tenantPortalBound"
            to="/portal"
            class="nav-link group nav-link-idle"
            @click="sidebarOpen = false"
          >
            <span class="nav-icon bg-muted text-muted-foreground group-hover:text-brand-600 dark:group-hover:text-brand-300">
              <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M16 7a4 4 0 11-8 0 4 4 0 018 0zM12 14a7 7 0 00-7 7h14a7 7 0 00-7-7z"/></svg>
            </span>
            租客门户
            <span class="ml-auto text-[10px] text-muted-foreground">我是租客</span>
          </RouterLink>

            <template v-if="authStore.isAdmin">
              <div class="px-3 pt-6 pb-2">
                <span class="text-[11px] font-bold text-muted-foreground uppercase tracking-widest">系统管理</span>
              </div>
              <RouterLink
                v-for="item in visibleAdminNav"
                :key="item.to"
                :to="item.to"
                class="nav-link group"
                :class="isActive(item.to) ? 'nav-link-active' : 'nav-link-idle'"
                @click="sidebarOpen = false"
              >
                <span
                  class="nav-icon"
                  :class="isActive(item.to) ? 'bg-white/20 text-white' : 'bg-muted text-muted-foreground group-hover:text-brand-600 dark:group-hover:text-brand-300'"
              >
                <span v-html="item.icon" class="w-5 h-5 block"></span>
              </span>
              {{ item.label }}
              </RouterLink>
              <p v-if="!visibleAdminNav.length" class="px-3 py-2 text-[11px] leading-5 text-muted-foreground">
                当前账号未分配后台管理权限，请联系超级管理员授权。
              </p>
            </template>
        </nav>

        <!-- 支持作者（仅超级管理员显示，已支持当前版本后隐藏至下次升级；退出登录/账号信息已收敛到右上角头像菜单） -->
        <div v-if="authStore.isSuperAdmin && !supportStore.donateSupported" class="px-4 pb-2">
          <button
            class="w-full flex items-center justify-center gap-2 px-3 py-2.5 rounded-xl text-sm font-semibold text-amber-600 dark:text-amber-300 bg-amber-400/10 hover:bg-amber-400/20 transition-colors"
            @click="openSupport"
          >
            <svg class="w-4 h-4" fill="currentColor" viewBox="0 0 24 24"><path d="M12 21.35l-1.45-1.32C5.4 15.36 2 12.28 2 8.5 2 5.42 4.42 3 7.5 3c1.74 0 3.41.81 4.5 2.09C13.09 3.81 14.76 3 16.5 3 19.58 3 22 5.42 22 8.5c0 3.78-3.4 6.86-8.55 11.54L12 21.35z"/></svg>
            支持作者
          </button>
        </div>

        <!-- GitHub 入口（issue #19）：随时可以跳转项目主页与问题反馈 -->
        <div v-if="authStore.isSuperAdmin" class="px-4 pb-3">
          <a
            href="https://github.com/TechFunWay/rental"
            target="_blank"
            rel="noopener noreferrer"
            class="w-full flex items-center justify-center gap-2 px-3 py-2 rounded-xl text-xs font-medium text-muted-foreground hover:text-foreground hover:bg-muted transition-colors"
            title="在 GitHub 查看租房管理项目主页、更新与问题反馈"
          >
            <svg class="w-4 h-4" fill="currentColor" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 .5C5.65.5.5 5.65.5 12c0 5.08 3.29 9.4 7.87 10.93.58.1.79-.25.79-.56 0-.28-.01-1.02-.02-2-3.2.7-3.88-1.54-3.88-1.54-.53-1.33-1.28-1.68-1.28-1.68-1.04-.71.08-.7.08-.7 1.15.08 1.76 1.19 1.76 1.19 1.02 1.75 2.68 1.24 3.33.95.1-.74.4-1.24.72-1.53-2.56-.29-5.24-1.28-5.24-5.7 0-1.26.45-2.29 1.19-3.1-.12-.29-.52-1.46.11-3.05 0 0 .97-.31 3.18 1.18a11.1 11.1 0 015.79 0c2.2-1.49 3.17-1.18 3.17-1.18.63 1.59.24 2.76.12 3.05.74.81 1.18 1.84 1.18 3.1 0 4.43-2.69 5.41-5.25 5.7.41.35.77 1.05.77 2.11 0 1.53-.01 2.76-.01 3.13 0 .31.21.67.8.55C20.71 21.4 24 17.08 24 12c0-6.35-5.15-11.5-11.5-11.5z"/></svg>
            GitHub 项目主页
          </a>
        </div>

        <!-- 版本号已移至顶栏左上角 -->
      </div>
    </aside>

    <!-- Mobile overlay -->
    <transition enter-active-class="transition-opacity duration-200" enter-from-class="opacity-0" leave-active-class="transition-opacity duration-200" leave-to-class="opacity-0">
      <div v-if="sidebarOpen" class="fixed inset-0 z-30 bg-foreground/40 backdrop-blur-sm lg:hidden" @click="sidebarOpen = false"></div>
    </transition>

    <!-- Main column -->
    <div class="flex-1 flex flex-col min-h-screen lg:pl-72 min-w-0">
      <header class="sticky top-0 z-20 px-3 pt-2 sm:px-4 sm:pt-3 lg:px-8">
        <!-- 手机端（窄屏）顶栏拆成两行：第一行品牌+版本号+操作，第二行台账切换器。
             单行时「台账切换器」与「版本号徽标」在 375 宽下必然重叠（实测 692px²），
             切换器是不透明胶囊、压在版本号上面，版本号被吃掉只剩半个字符。
             自适应口径：窄屏给切换器独立一行（整宽、可伸缩），版本号在第一行有完整位置；
             sm 起空间够用，回到一行布局。
             手机端整栏高度已压到约 96px（pt-2 + 第一行 48 + 第二行 40 + pb-1.5）：
             667 高的屏上顶栏每省 10px 就多看到小半张统计卡。 -->
        <div class="rounded-2xl surface px-3 sm:px-4 lg:px-6">
          <div class="min-h-12 sm:min-h-14 flex items-center justify-between gap-2">
            <div class="flex items-center gap-2 min-w-0 flex-1">
              <button class="lg:hidden p-1.5 -ml-1.5 rounded-lg text-foreground hover:bg-muted shrink-0" @click="sidebarOpen = !sidebarOpen" aria-label="打开菜单">
                <svg class="w-6 h-6" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 6h16M4 12h16M4 18h16" /></svg>
              </button>
              <div class="min-w-0 flex-1">
                <!-- 品牌 + 版本号（窄屏：品牌名 + 版本号并排，两者都有完整位置）；
                     当前页标题（面包屑第二段）sm 起再显示 -->
                <div class="flex items-center gap-1.5 text-sm">
                  <RouterLink to="/admin" class="font-semibold text-foreground hover:text-brand-600 dark:hover:text-brand-300 transition-colors truncate">{{ authStore.siteTitle }}</RouterLink>
                  <!-- 版本号就是「版本与更新」的常驻入口（管理员可点）：
                       不再只在检测到新版本时才出现升级条，平时也能点开看版本、手动检查。
                       有新版本时常驻入口高亮成品牌色并带一个小圆点提示。 -->
                  <button
                    v-if="versionInfo && authStore.isSuperAdmin"
                    type="button"
                    class="shrink-0 inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full text-[10px] font-medium tabular-nums border transition-colors"
                    :class="supportStore.updateInfo?.has_update
                      ? 'bg-brand-500/15 text-brand-600 dark:text-brand-300 border-brand-500/40 hover:bg-brand-500/25'
                      : 'bg-muted text-muted-foreground border-border/50 hover:text-foreground hover:bg-muted/70'"
                    title="版本与更新（仅超级管理员可检查新版本 / 一键更新）"
                    @click="supportStore.openUpdateDialog()"
                  >
                    <span v-if="supportStore.updateInfo?.has_update" class="w-1.5 h-1.5 rounded-full bg-brand-500"></span>
                    {{ versionInfo }}
                  </button>
                  <span v-else-if="versionInfo" class="shrink-0 inline-flex items-center px-1.5 py-0.5 rounded-full text-[10px] font-medium tabular-nums bg-muted text-muted-foreground border border-border/50">{{ versionInfo }}</span>
                  <svg class="hidden sm:block w-4 h-4 text-muted-foreground shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 5l7 7-7 7"/></svg>
                  <span class="hidden sm:inline text-foreground font-semibold truncate">{{ currentTitle }}</span>
                </div>
              </div>
            </div>
            <div class="flex items-center gap-1.5 sm:gap-3 shrink-0">
              <!-- 台账切换器：sm 起放右组；窄屏在下面第二行整宽显示 -->
              <div class="hidden sm:block">
                <LedgerSwitcher />
              </div>
              <UiThemeToggle />

              <!-- user dropdown -->
              <div class="relative" ref="menuRef">
                <button
                  @click="menuOpen = !menuOpen"
                  class="flex items-center gap-2.5 pl-1 pr-2 py-1 rounded-xl hover:bg-muted transition-colors"
                >
                  <div class="w-9 h-9 rounded-full bg-brand-gradient flex items-center justify-center text-white font-bold text-sm">{{ userInitial }}</div>
                  <span class="hidden sm:block text-sm font-medium text-foreground">{{ authStore.user?.username }}</span>
                  <svg class="hidden sm:block w-4 h-4 text-muted-foreground transition-transform" :class="menuOpen ? 'rotate-180' : ''" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7"/></svg>
                </button>
                <transition enter-active-class="transition duration-150 ease-out" enter-from-class="opacity-0 scale-95 -translate-y-1" leave-active-class="transition duration-100" leave-to-class="opacity-0 scale-95 -translate-y-1">
                  <div v-if="menuOpen" class="absolute right-0 mt-2 w-56 rounded-2xl surface shadow-card p-2 origin-top-right">
                    <div class="px-3 py-2.5 mb-1 border-b border-border">
                      <div class="text-sm font-semibold text-foreground truncate">{{ authStore.user?.username }}</div>
                      <div class="text-xs text-muted-foreground">{{ authStore.isAdmin ? '管理员' : `普通用户 · ${ledgerStore.levelLabel}` }}</div>
                    </div>
                    <RouterLink to="/admin/profile" @click="menuOpen = false" class="menu-item">
                      <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M16 7a4 4 0 11-8 0 4 4 0 018 0zM12 14a7 7 0 00-7 7h14a7 7 0 00-7-7z"/></svg>
                      个人资料
                    </RouterLink>
                    <button @click="handleLogout" class="menu-item w-full text-destructive hover:bg-destructive/10">
                      <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M17 16l4-4m0 0l-4-4m4 4H7m6 4v1a3 3 0 01-3 3H6a3 3 0 01-3-3V7a3 3 0 013-3h4a3 3 0 013 3v1"/></svg>
                      退出登录
                    </button>
                  </div>
                </transition>
              </div>
            </div>
          </div>

          <!-- 第二行（窄屏）：台账切换器整宽，当前台账名不会被挤没 -->
          <div class="sm:hidden pb-1.5 -mt-1">
            <LedgerSwitcher fluid />
          </div>
        </div>
      </header>

      <!-- 手机端密度：页边距 p-3（原 p-4），底部预留 pb-24 给底部导航；
           sm 起恢复 p-6 / pb-8。顶栏在窄屏是两行（约 106px），页边距收紧一点补回来。 -->
      <main
        class="flex-1 min-w-0 p-3 pb-24 sm:p-6 sm:pb-28 lg:pb-8 xl:p-8 overflow-visible"
        :style="route.name === 'Home' && supportStore.bannerVisible && authStore.isSuperAdmin ? { paddingTop: '5px' } : undefined"
      >
        <!-- 新版本提示条（管理员，每个最新版本一次）；一键更新 + 多下载入口 -->
        <div v-if="supportStore.updateBannerVisible && authStore.isSuperAdmin" class="mb-4 flex items-center justify-between gap-3 rounded-2xl border border-brand-500/30 bg-brand-500/10 px-4 py-3">
          <div class="text-sm text-foreground min-w-0">
            <span>
              🎉 发现新版本 <strong>{{ supportStore.updateInfo?.latest }}</strong>（当前 {{ supportStore.updateInfo?.current }}），建议升级以获得最新功能和修复。
            </span>
            <p v-if="supportStore.applyMessage" class="text-xs mt-0.5"
              :class="supportStore.applyStage === 'failed' && /已更新|重启完成/.test(supportStore.applyMessage) ? 'text-emerald-600 dark:text-emerald-400' : /失败|超时/.test(supportStore.applyMessage) ? 'text-destructive' : 'text-muted-foreground'">
              {{ supportStore.applyMessage }}
            </p>
            <span class="block sm:inline sm:ml-2 mt-1.5 sm:mt-0">
              <!-- 飞牛安装形态不渲染一键更新（自替换曾致更新后白屏），只留提示与下载入口 -->
              <button v-if="supportStore.updateInfo?.fpk_assets?.length && !supportStore.isFnosInstall" type="button"
                class="btn-brand !py-1 !px-2.5 !text-xs mr-2 align-middle"
                :disabled="supportStore.applying"
                @click="supportStore.applyNewVersion()">
                {{ supportStore.applyButtonText }}
              </button>
              <a v-for="fpk in supportStore.updateInfo?.fpk_assets ?? []" :key="fpk.url" :href="fpk.url" target="_blank" rel="noopener"
                class="mr-2 text-brand-600 dark:text-brand-300 hover:underline">
                {{ /arm|aarch/.test(fpk.name) ? 'ARM' : 'x86' }}包直链
              </a>
              <a :href="supportStore.updateInfo?.gitee_url" target="_blank" rel="noopener" class="mr-2 text-brand-600 dark:text-brand-300 hover:underline">Gitee 发行版</a>
              <a :href="supportStore.updateInfo?.github_url" target="_blank" rel="noopener" class="text-brand-600 dark:text-brand-300 hover:underline">GitHub</a>
            </span>
          </div>
          <button class="text-muted-foreground hover:text-foreground text-lg leading-none px-1" title="关闭" @click="supportStore.dismissUpdateBanner()">×</button>
        </div>

        <!-- 赞赏横幅仅总览显示：仅首次注册的超级管理员可见；已支持或关闭当前版本后隐藏，升级后重新出现。 -->
        <div v-if="supportStore.bannerVisible && route.name === 'Home' && authStore.isSuperAdmin" class="mb-2 flex items-center justify-between gap-2 rounded-xl border border-amber-400/40 bg-amber-400/10 px-3 py-1.5 text-xs">
          <span class="text-foreground">
            ❤ <button class="font-semibold text-brand-600 dark:text-brand-300 hover:underline" @click="supportStore.open()">支持作者</button>（不支持也不影响使用）。
          </span>
          <button class="text-muted-foreground hover:text-foreground text-base leading-none px-0.5" title="关闭" @click="supportStore.dismissBanner()">×</button>
        </div>

        <RouterView v-slot="{ Component }">
          <!-- 手机端体验：短淡入即可（out-in 长动画会有"停顿-再出现"的卡顿感） -->
          <!-- 不用 mode="out-in"：Vue 3.5 下 keyed 异步路由组件可能停在 leave 占位，
               表现为 URL 已变化但主内容空白且后续导航也不恢复。默认模式让新页立即渲染，
               旧页仅做 75ms 淡出，避免空白页。 -->
          <transition enter-active-class="transition-[opacity,transform] duration-150 ease-out" enter-from-class="opacity-0 translate-y-1.5" leave-active-class="transition-opacity duration-75" leave-to-class="opacity-0">
            <!-- key 带台账选择：切换台账后当前页面整体重挂载，各页 onMounted
                 里的 load() 会带上新的 ledger_id 重新取数（业务页都是挂载即拉）。
                 不加 key 的话页面不会自动刷新，用户会以为数据没隔离。 -->
            <component :is="Component" :key="`${route.path}::${ledgerStore.selection}`" />
          </transition>
        </RouterView>
      </main>
    </div>

    <!-- 手机底部导航（lg 以下显示）：高频业务页一键直达；无业务权限时不渲染 -->
    <nav
      v-if="visibleMobileNav.length"
      class="fixed bottom-0 inset-x-0 z-30 lg:hidden surface border-t border-border"
      style="padding-bottom: env(safe-area-inset-bottom)"
      aria-label="手机端主导航"
    >
      <div class="grid grid-cols-5">
        <RouterLink
          v-for="item in visibleMobileNav"
          :key="item.to"
          :to="item.to"
          class="flex flex-col items-center justify-center gap-0.5 py-2.5 text-[11px] font-medium transition-colors"
          :class="isActive(item.to) ? 'text-brand-600 dark:text-brand-300' : 'text-muted-foreground'"
        >
          <span class="relative">
            <span
              class="w-9 h-7 rounded-lg flex items-center justify-center"
              :class="isActive(item.to) ? 'bg-brand-gradient text-white shadow-glow' : ''"
            >
              <span v-html="item.icon" class="w-5 h-5 block"></span>
            </span>
            <span
              v-if="item.to === '/admin/bills' && unsettledBillCount"
              class="absolute -top-1 -right-2 min-w-[16px] h-4 px-1 rounded-full text-[10px] font-bold bg-rose-500 text-white flex items-center justify-center tabular-nums"
            >{{ unsettledBillCount > 99 ? '99+' : unsettledBillCount }}</span>
          </span>
          {{ item.label }}
        </RouterLink>
      </div>
    </nav>

    <!-- 赞赏支持弹窗（安全问题引导优先，让位不渲染） -->
    <!-- 未支持时始终保留手动入口：横幅隐藏（关闭或打开弹窗后）则显示支持按钮 -->
    <button
      v-if="authStore.isSuperAdmin && !supportStore.donateSupported && !(route.name === 'Home' && supportStore.bannerVisible)"
      type="button"
      class="fixed right-4 bottom-20 lg:bottom-6 z-40 inline-flex items-center gap-1.5 rounded-full border border-amber-400/40 bg-surface/95 px-3 py-1.5 text-xs font-semibold text-foreground shadow-lg backdrop-blur transition hover:bg-surface lg:hidden"
      title="支持作者"
      aria-label="支持作者"
      @click="supportStore.open()"
    >
      <span aria-hidden="true">❤</span>支持作者
    </button>

    <SupportModal v-if="!showSecurityModal && authStore.isSuperAdmin" />

    <!-- 版本与更新弹窗：顶栏版本号按钮与系统设置卡片共用 -->
    <UpdateDialog v-if="authStore.isSuperAdmin" />

    <!-- Security question prompt -->
    <Modal v-model="showSecurityModal" title="设置安全问题" :closable="false">
      <div class="flex flex-col items-center text-center gap-4 py-2">
        <div class="w-14 h-14 rounded-2xl bg-amber-400/15 text-amber-400 flex items-center justify-center">
          <svg class="w-7 h-7" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 9v2m0 4h.01m-6.938 4h13.856c1.54 0 2.502-1.667 1.732-2.5L13.732 4c-.77-.833-1.964-.833-2.732 0L4.082 16.5c-.77.833.192 2.5 1.732 2.5z"/></svg>
        </div>
        <p class="text-sm text-muted-foreground leading-relaxed">
          你尚未设置安全问题。设置后可在忘记密码时通过安全问题找回账号。
        </p>
        <div class="flex items-center gap-3 w-full pt-2">
          <button @click="dismissSecurityPrompt" class="flex-1 px-4 py-2.5 rounded-xl text-sm font-semibold text-muted-foreground hover:bg-muted transition-colors">
            稍后再说
          </button>
          <button @click="goToSecurityQuestions" class="flex-1 px-4 py-2.5 rounded-xl text-sm font-semibold bg-brand-500 text-white hover:bg-brand-600 transition-colors">
            去设置
          </button>
        </div>
      </div>
    </Modal>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import { useRouter, useRoute, RouterLink, RouterView } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import { useThemeStore } from '../stores/theme'
import { useLedgerStore } from '../stores/ledger'
import type { ModuleKey } from '../api/rental'
import { getVersion } from '../api/config'
import { getUnsettledBillCount } from '../api/rental'
import { getPortalStatus } from '../api/tenant'
import { getMyAdminPerms, type MyAdminPerms } from '../api/user'
import { permScore } from '../utils/perm'
import { landingRouteName } from '../router'
import { useSupportStore } from '../stores/support'
import { useBusinessConfigStore } from '../stores/businessConfig'
import UiThemeToggle from '../components/ui/ThemeToggle.vue'
import Modal from '../components/Modal.vue'
import SupportModal from '../components/SupportModal.vue'
import UpdateDialog from '../components/UpdateDialog.vue'
import LedgerSwitcher from '../components/LedgerSwitcher.vue'

const router = useRouter()
const route = useRoute()
const authStore = useAuthStore()
const themeStore = useThemeStore()
const supportStore = useSupportStore()
const businessConfigStore = useBusinessConfigStore()
// 业务权限的唯一口径是**当前台账**（ledgerStore）：侧栏菜单、底部导航、角标与
// 页面内按钮、路由守卫全部读它，菜单亮着就一定点得动。
// （历史上菜单/按钮读的是跨台账并集，与按台账判定的守卫不同源，普通用户
//  会「登录落到个人资料页、点菜单没反应」。）
const ledgerStore = useLedgerStore()
const sidebarOpen = ref(false)
const menuOpen = ref(false)
const menuRef = ref<HTMLElement | null>(null)
const versionInfo = ref('')
// 管理端菜单与后端 AdminPerm 使用同一份权限自述：超管恒显示全部，
// 普通管理员只显示已授权页面；零权限管理员不渲染"系统管理"分组。
const myPerms = ref<MyAdminPerms>({ is_super: false, is_admin: false, perms: [], all: [] })
async function loadMyPerms() {
  if (!authStore.isAdmin) return
  try {
    const res = await getMyAdminPerms()
    if (res.data?.code === 0 && res.data.data) {
      const data = res.data.data as MyAdminPerms
      myPerms.value = { ...data, perms: Array.isArray(data.perms) ? data.perms : [] }
    }
  } catch {
    // 读取失败按零权限处理，避免侧栏显示点不进去的管理入口。
  }
}

// 未结账单角标：当前台账内所有未结清账单数量，挂在「抄表账单」导航项上。
// 不能用 payment_due（缴费提醒）代替：提醒会受在租状态、缴费日和提醒窗口过滤，
// 真实存在的未结账单会被漏掉。轮询 + 路由切换时刷新，失败静默。
const unsettledBillCount = ref(0)
let badgeTimer: number | undefined

async function refreshUnsettledBadge() {
  // 角标属于账单模块，只要求账单查看权，不额外要求统计分析权。
  if (!ledgerStore.canView('bills')) {
    unsettledBillCount.value = 0
    return
  }
  try {
    const res = await getUnsettledBillCount()
    if (res.data?.code === 0) {
      unsettledBillCount.value = Number(res.data.data?.count ?? 0)
    }
  } catch { /* 静默 */ }
}

// 多角色（2026-11-25）：普通账号若被房东关联为租户档案，侧栏给出「租客门户」
// 入口。403/失败都按「未绑定」处理——门户接口对 admin 不放行、对 user 未绑定时
// 返回 bound:false，两者都不显示入口。
const tenantPortalBound = ref(false)

onMounted(async () => {
  try {
    const res = await getVersion()
    if (res.data?.code === 0) {
      const d = res.data.data
      versionInfo.value = `v${d.version}`
    }
  } catch {}
  // 赞赏提示与新版本检查：仅超级管理员可见（普通管理员与普通用户都不显示）
  await authStore.init()
  // 登录/注册是 setToken + setUser 直接进入本布局的，init 可能已在未登录态
  // 执行过；这里补拉一次，确保新登录用户的安全问题状态也是权威值。
  if (authStore.isAuthenticated) await authStore.refreshSecurityQuestions()
  await Promise.all([ledgerStore.ensureLoaded(), loadMyPerms(), businessConfigStore.load()])
  if (authStore.isAuthenticated && authStore.user?.role === 'user') {
    try {
      const res = await getPortalStatus()
      tenantPortalBound.value = !!res.data?.data?.bound
    } catch { /* 未绑定或不可用：不显示入口 */ }
  }
  supportStore.init(authStore.isSuperAdmin)
  // 未结账单角标：立即拉一次，之后每 5 分钟刷新
  refreshUnsettledBadge()
  badgeTimer = window.setInterval(refreshUnsettledBadge, 5 * 60 * 1000)
})

onBeforeUnmount(() => {
  if (badgeTimer) window.clearInterval(badgeTimer)
})

// 路由切换时刷新角标（在账单页收款后回到其它页面时数字能及时更新）。
watch(() => route.path, () => refreshUnsettledBadge())

// 切换台账后：角标按新台账重算，并把当前页面整体重挂载（下方 :key），
// 让正在显示的业务列表立刻按新 ledger_id 重新拉数据——否则用户会看到
// 「称谓变了、数据还是上一个台账的」，是数据隔离里最危险的一种错觉。
//
// 同时按新台账重新判一次当前页面的模块门禁（口径与路由守卫一致）：切到
// 「没有这个模块权限」的台账时，页面不能继续停在那儿——否则菜单已经不亮了、
// 页面却还在，请求还会 403。没有可进页面就回落个人资料页。
//
// **登出时必须直接返回**：退出登录的 ledgerStore.reset() 同样会改 selection，
// 那次 replace 会取消紧随其后的「回登录页」导航（vue-router 里后发起的导航
// 让先发起的作废），把人留在业务页里——用户看到的就是「点了退出没退出去，
// 用户名没了、页面和菜单还在」。登出后页面去哪儿交给路由守卫，这里不插手
// （2026-10-14 定位，详见 stores/auth.endSession 的注释）。
watch(() => ledgerStore.selection, () => {
  if (!authStore.isAuthenticated) return
  refreshUnsettledBadge()
  const mod = route.meta.module as ModuleKey | undefined
  if (route.meta.requiresAccess && mod && !ledgerStore.canView(mod)) {
    router.replace({ name: landingRouteName(ledgerStore) ?? 'Profile' })
  }
})

const mainNavIcons = {
  overview: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M3 12l2-2m0 0l7-7 7 7M5 10v10a1 1 0 001 1h3m10-11l2 2m-2-2v10a1 1 0 01-1 1h-3m-6 0a1 1 0 001-1v-4a1 1 0 011-1h2a1 1 0 011 1v4a1 1 0 001 1m-6 0h6"/></svg>',
  rooms: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M3 12l2-2m0 0l7-7 7 7M5 10v10a1 1 0 001 1h3m10-11l2 2m-2-2v10a1 1 0 01-1 1h-3m-6 0a1 1 0 001-1v-4a1 1 0 011-1h2a1 1 0 011 1v4a1 1 0 001 1m-6 0h6"/></svg>',
  tenants: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M17 21v-2a4 4 0 00-4-4H5a4 4 0 00-4 4v2M9 11a4 4 0 100-8 4 4 0 000 8zm7 2a4 4 0 014 4v2h-4m-4-9.5a2.5 2.5 0 11-3 4.1"/></svg>',
  bills: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2m-3 7h3m-3 4h3"/></svg>',
  meters: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M13 10V3L4 14h7v7l9-11h-7z"/></svg>',
}

const mobileNav = [
  { to: '/admin', label: '总览', module: 'analytics', icon: mainNavIcons.overview },
  { to: '/admin/rooms', label: '房源', module: 'rooms', icon: mainNavIcons.rooms },
  { to: '/admin/tenants', label: '租户', module: 'tenants', icon: mainNavIcons.tenants },
  { to: '/admin/meters', label: '抄表', module: 'meters', icon: mainNavIcons.meters },
  { to: '/admin/bills', label: '账单', module: 'bills', icon: mainNavIcons.bills },
]

// 菜单即岗位：业务导航项挂模块键，按**当前台账**的模块勾选显隐（多人分工时
// 抄表员只见抄表、会计只见账单收款）；个人入口不挂模块，恒可见。
// 没有任何模块勾选的用户就只剩个人入口，路由守卫兜底防直敲 URL。
// 注意口径必须与守卫一致（都用 ledgerStore）：用跨台账并集会让菜单亮着而页面
// 进不去，点击像「没反应」。
const visibleMainNav = computed(() =>
  mainNav.filter((i) => !i.module || ledgerStore.canView(i.module as ModuleKey)))
const visibleMobileNav = computed(() =>
  mobileNav.filter((i) => ledgerStore.canView(i.module as ModuleKey)))

// 当前台账一个业务模块都没勾：侧栏只剩个人入口，明说一句去哪儿切，
// 别让用户以为应用坏了（典型场景：刚被邀请进共同台账、权限还没勾）。
const showNoPermHint = computed(() =>
  ledgerStore.canRead && permScore(ledgerStore.currentPerms) === 0)

const mainNav = [
  { to: '/admin', label: '总览', module: 'analytics', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M3 12l2-2m0 0l7-7 7 7M5 10v10a1 1 0 001 1h3m10-11l2 2m-2-2v10a1 1 0 01-1 1h-3m-6 0a1 1 0 001-1v-4a1 1 0 011-1h2a1 1 0 011 1v4a1 1 0 001 1m-6 0h6"/></svg>' },
  { to: '/admin/rooms', label: '房源管理', module: 'rooms', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M3 12l2-2m0 0l7-7 7 7M5 10v10a1 1 0 001 1h3m10-11l2 2m-2-2v10a1 1 0 01-1 1h-3m-6 0a1 1 0 001-1v-4a1 1 0 011-1h2a1 1 0 011 1v4a1 1 0 001 1m-6 0h6"/></svg>' },
  { to: '/admin/tenants', label: '租户管理', module: 'tenants', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M17 21v-2a4 4 0 00-4-4H5a4 4 0 00-4 4v2M9 11a4 4 0 100-8 4 4 0 000 8zm7 2a4 4 0 014 4v2h-4m-4-9.5a2.5 2.5 0 11-3 4.1"/></svg>' },
  { to: '/admin/meters', module: 'meters', label: '抄表记录', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M13 10V3L4 14h7v7l9-11h-7z"/></svg>' },
  { to: '/admin/bills', module: 'bills', label: '抄表账单', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2m-3 7h3m-3 4h3"/></svg>' },
  { to: '/admin/bill-templates', module: 'bills', label: '账单模板', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 5a2 2 0 012-2h9l5 5v11a2 2 0 01-2 2H6a2 2 0 01-2-2V5z"/><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15 3v5h5M8 12h8M8 16h5"/></svg>' },
  { to: '/admin/payments', module: 'payments', label: '收款记录', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M17 9V7a2 2 0 00-2-2H5a2 2 0 00-2 2v6a2 2 0 002 2h2m2 4h10a2 2 0 002-2v-6a2 2 0 00-2-2H9a2 2 0 00-2 2v6a2 2 0 002 2zm7-5a2 2 0 11-4 0 2 2 0 014 0z"/></svg>' },
  { to: '/admin/analytics', module: 'analytics', label: '统计分析', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 19v-6a2 2 0 00-2-2H5a2 2 0 00-2 2v6a2 2 0 002 2h2a2 2 0 002-2zm0 0V9a2 2 0 012-2h2a2 2 0 012 2v10m-6 0a2 2 0 002 2h2a2 2 0 002-2m0 0V5a2 2 0 012-2h2a2 2 0 012 2v14a2 2 0 01-2 2h-2a2 2 0 01-2-2z"/></svg>' },
  { to: '/admin/reports', module: 'analytics', label: '统计报表', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 17v-4M13 17V7M17 17v-6M4 5h16v15H4z"/></svg>' },
  { to: '/admin/profile', label: '个人资料', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M16 7a4 4 0 11-8 0 4 4 0 018 0zM12 14a7 7 0 00-7 7h14a7 7 0 00-7-7z"/></svg>' },
  { to: '/admin/settings', label: '偏好设置', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M10.5 6h9.75M10.5 6a1.5 1.5 0 11-3 0m3 0a1.5 1.5 0 10-3 0M3.75 6H7.5m3 12h9.75m-9.75 0a1.5 1.5 0 01-3 0m3 0a1.5 1.5 0 00-3 0m-3.75 0H7.5m9-6h3.75m-3.75 0a1.5 1.5 0 01-3 0m3 0a1.5 1.5 0 00-3 0m-9.75 0h9.75"/></svg>' },
]

const adminNav = [
  { to: '/admin/users', label: '用户管理', perm: 'users', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 4.354a4 4 0 110 5.292M15 21H3v-1a6 6 0 0112 0v1zm0 0h6v-1a6 6 0 00-9-5.197M13 7a4 4 0 11-8 0 4 4 0 018 0z"/></svg>' },
  { to: '/admin/configs', label: '系统配置', perm: 'configs', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M10.325 4.317c.426-1.756 2.924-1.756 3.35 0a1.724 1.724 0 002.573 1.066c1.543-.94 3.31.826 2.37 2.37a1.724 1.724 0 001.066 2.573c1.756.426 1.756 2.924 0 3.35a1.724 1.724 0 00-1.066 2.573c.94 1.543-.826 3.31-2.37 2.37a1.724 1.724 0 00-2.573 1.066c-.426 1.756-2.924 1.756-3.35 0a1.724 1.724 0 00-2.573-1.066c-1.543.94-3.31-.826-2.37-2.37a1.724 1.724 0 00-1.066-2.573c-1.756-.426-1.756-2.924 0-3.35a1.724 1.724 0 001.066-2.573c-.94-1.543.826-3.31 2.37-2.37.996.608 2.296.07 2.572-1.065z"/><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15 12a3 3 0 11-6 0 3 3 0 016 0z"/></svg>' },
  { to: '/admin/business-configs', label: '业务配置', perm: 'configs', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 7h16M4 12h16M4 17h16M8 4v6m8 0v6M10 14v6"/></svg>' },
  { to: '/admin/backups', label: '备份管理', perm: 'backup', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 8h14M5 8a2 2 0 110-4h14a2 2 0 110 4M5 8v10a2 2 0 002 2h10a2 2 0 002-2V8m-9 4h4"/></svg>' },
  { to: '/admin/audit', label: '操作日志', perm: 'audit', icon: '<svg fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2m-3 7h3m-3 4h3m-6-4h.01M9 16h.01"/></svg>' },
]

const visibleAdminNav = computed(() =>
  adminNav.filter((item) => myPerms.value.is_super || myPerms.value.perms.includes(item.perm)))

const titleMap: Record<string, string> = {
  '/admin': '总览',
  '/admin/rooms': '房源管理',
  '/admin/tenants': '租户管理',
  '/admin/bills': '抄表账单',
  '/admin/bill-templates': '账单模板',
  '/admin/meters': '抄表记录',
  '/admin/payments': '收款记录',
  '/admin/analytics': '统计分析',
  '/admin/reports': '统计报表',
  '/admin/profile': '个人资料',
  '/admin/settings': '偏好设置',
  '/admin/users': '用户管理',
  '/admin/configs': '系统配置',
  '/admin/business-configs': '业务配置',
  '/admin/backups': '备份管理',
  '/admin/audit': '操作日志',
}

const currentTitle = computed(() => {
  if (/^\/admin\/tenants\/\d+$/.test(route.path)) return '租户详情'
  if (/^\/admin\/bill-templates(\/|$)/.test(route.path)) return '账单模板'
  return titleMap[route.path] || authStore.siteTitle
})
const siteInitial = computed(() => (authStore.siteTitle || 'S').charAt(0).toUpperCase())
const userInitial = computed(() => (authStore.user?.username || 'U').charAt(0).toUpperCase())

function isActive(to: string) {
  return to === '/admin' ? route.path === '/admin' : route.path.startsWith(to)
}

function handleLogout() {
  menuOpen.value = false
  // endSession 先**同步**清本地登录态（清完即视为已登出），再补服务端那条
  // 「别再自动认人」的抑制标记（网关域上只清本地会被网关注入身份认回来）。
  // 清本地是同步的，所以下面的跳转发起时守卫一定按未登录判定；台账 reset
  // 触发的 selection watcher 也会因为已登出而跳过回落 replace（见上方注释）。
  void authStore.endSession()
  // 台账选择也要清：不清的话下一个账号会继承上一个账号的台账选择
  // （虽然守卫会按新账号的台账列表纠正，但不该让上一任的 id 留在本地）。
  ledgerStore.reset()
  businessConfigStore.reset()
  router.push('/login')
}

// "支持作者"入口只对超级管理员渲染，普通管理员与普通用户都看不到。
function openSupport() {
  supportStore.open()
}

const showSecurityModal = ref(false)

watch(
  () => authStore.isAuthenticated && !authStore.hasSecurityQuestions && !authStore.securityPromptDismissed,
  (shouldShow) => {
    // 状态纠正为“已设置”时也要主动关弹窗；否则个人资料页刷新到已设置后，
    // 返回总览仍会被上一次打开的模态框盖住。
    showSecurityModal.value = shouldShow
  },
  { immediate: true }
)

function goToSecurityQuestions() {
  showSecurityModal.value = false
  authStore.dismissSecurityPrompt()
  router.push('/admin/profile')
}

function dismissSecurityPrompt() {
  showSecurityModal.value = false
  authStore.dismissSecurityPrompt()
}

function onClickOutside(e: MouseEvent) {
  if (menuRef.value && !menuRef.value.contains(e.target as Node)) menuOpen.value = false
}
onMounted(() => document.addEventListener('click', onClickOutside))
onBeforeUnmount(() => document.removeEventListener('click', onClickOutside))
</script>

<style scoped>
.nav-link {
  @apply flex items-center gap-3 px-3 py-2.5 rounded-xl text-sm font-semibold transition-all duration-200;
}
.nav-link-active {
  @apply bg-brand-gradient text-white shadow-glow;
}
.nav-link-idle {
  @apply text-foreground hover:bg-muted;
}
.nav-icon {
  @apply w-9 h-9 rounded-lg flex items-center justify-center transition-colors shrink-0;
}
.menu-item {
  @apply flex items-center gap-2.5 px-3 py-2.5 rounded-xl text-sm font-medium text-foreground hover:bg-muted transition-colors;
}

/* Ambient background */
.app-bg {
  position: fixed;
  inset: 0;
  z-index: -10;
  overflow: hidden;
  pointer-events: none;
}
.glow {
  position: absolute;
  border-radius: 9999px;
  /* 用径向渐变画柔光，不用 filter: blur —— 大面积高斯模糊在手机 WebView 上渲染贵、重绘更贵 */
}
.glow-1 {
  width: 44rem;
  height: 44rem;
  top: -16rem;
  left: -12rem;
  background: radial-gradient(circle, rgba(99, 102, 241, 0.18) 0%, rgba(99, 102, 241, 0) 65%);
}
.glow-2 {
  width: 40rem;
  height: 40rem;
  top: -10rem;
  right: -14rem;
  background: radial-gradient(circle, rgba(168, 85, 247, 0.14) 0%, rgba(168, 85, 247, 0) 65%);
}
.glow-3 {
  width: 38rem;
  height: 38rem;
  bottom: -18rem;
  left: 28%;
  background: radial-gradient(circle, rgba(34, 211, 238, 0.1) 0%, rgba(34, 211, 238, 0) 65%);
}
.app-grid {
  position: absolute;
  inset: 0;
  background-image:
    linear-gradient(rgba(99, 102, 241, 0.04) 1px, transparent 1px),
    linear-gradient(90deg, rgba(99, 102, 241, 0.04) 1px, transparent 1px);
  background-size: 60px 60px;
  -webkit-mask: radial-gradient(circle at 50% 0%, #000 0%, transparent 70%);
  mask: radial-gradient(circle at 50% 0%, #000 0%, transparent 70%);
}
.dark .glow-1 { background: radial-gradient(circle, rgba(99, 102, 241, 0.3) 0%, rgba(99, 102, 241, 0) 65%); }
.dark .glow-2 { background: radial-gradient(circle, rgba(168, 85, 247, 0.24) 0%, rgba(168, 85, 247, 0) 65%); }
.dark .glow-3 { background: radial-gradient(circle, rgba(34, 211, 238, 0.16) 0%, rgba(34, 211, 238, 0) 65%); }
</style>
