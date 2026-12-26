<template>
  <div class="page-container animate-fade-in">
    <!-- Stat cards -->
    <div class="grid grid-cols-2 lg:grid-cols-4 gap-4">
      <div class="surface rounded-2xl p-5">
        <div class="text-sm text-muted-foreground">用户总数</div>
        <div class="text-2xl font-extrabold text-foreground mt-1">{{ total }}</div>
      </div>
      <div class="surface rounded-2xl p-5">
        <div class="text-sm text-muted-foreground">系统管理员</div>
        <div class="text-2xl font-extrabold text-foreground mt-1">{{ adminCount }}</div>
      </div>
      <div class="surface rounded-2xl p-5">
        <div class="text-sm text-muted-foreground">已启用</div>
        <div class="text-2xl font-extrabold text-foreground mt-1">{{ activeCount }}</div>
      </div>
      <div class="surface rounded-2xl p-5">
        <div class="text-sm text-muted-foreground">待审核</div>
        <div class="text-2xl font-extrabold text-amber-600 dark:text-amber-300 mt-1">{{ pendingUsers.length }}</div>
      </div>
    </div>

    <!-- 房东入驻申请（平台化）：申请资料比账号本身更有用——姓名、电话、规模、地区。
         通过 = 账号可用 + 个人台账就绪；驳回 = 账号停用（可逆，保留申请行）。 -->
    <div v-if="landlordApps.length" class="surface rounded-2xl overflow-hidden border-brand-500/30">
      <div class="p-4 sm:p-6 border-b border-border">
        <h2 class="text-lg font-bold text-foreground flex items-center gap-2">
          <span class="w-2 h-2 rounded-full bg-brand-500"></span>
          房东入驻申请（{{ landlordApps.length }}）
        </h2>
        <p class="text-sm text-muted-foreground mt-1">
          房东在注册页填的入驻资料。通过后他能管理自己的房源与租户（数据在自己的个人台账里，
          与他人默认隔离）；驳回会把账号停用，之后想放行可在用户列表里重新启用。
        </p>
      </div>
      <ul class="divide-y divide-border">
        <li v-for="a in landlordApps" :key="a.id" class="px-4 sm:px-6 py-3.5 space-y-2">
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div class="min-w-0">
              <div class="font-semibold text-foreground">
                {{ a.name }}
                <span class="text-xs font-normal text-muted-foreground ml-1.5">@{{ a.username }}</span>
              </div>
              <div class="text-xs text-muted-foreground tabular-nums mt-0.5">
                电话 {{ a.phone }}<template v-if="a.wechat"> · 微信 {{ a.wechat }}</template>
                <template v-if="a.region"> · {{ a.region }}</template>
                <template v-if="a.room_scale"> · 规模 {{ a.room_scale }}</template>
              </div>
              <div v-if="a.intro" class="text-xs text-muted-foreground mt-0.5">说明：{{ a.intro }}</div>
              <div class="text-[11px] text-muted-foreground mt-0.5">提交时间：{{ formatDate(a.created_at, '') }}</div>
            </div>
            <div class="flex items-center gap-2 shrink-0">
              <button class="btn-brand !py-1.5 !px-3 text-xs" @click="approveLandlord(a)">通过</button>
              <button class="btn-ghost !py-1.5 !px-3 text-xs text-destructive" @click="askRejectLandlord(a)">驳回</button>
            </div>
          </div>
        </li>
      </ul>
    </div>

    <!-- 待审核注册申请（status === 2） -->
    <div v-if="pendingUsers.length" class="surface rounded-2xl overflow-hidden border-amber-500/30">
      <div class="p-4 sm:p-6 border-b border-border">
        <h2 class="text-lg font-bold text-foreground flex items-center gap-2">
          <span class="w-2 h-2 rounded-full bg-amber-500"></span>
          待审核注册申请（{{ pendingUsers.length }}）
        </h2>
        <p class="text-sm text-muted-foreground mt-1">
          待审核账号可以登录，但看不到任何业务数据；通过后即可在自己的个人台账里开始使用，
          要参与别人的共同台账，由那个台账的管理者邀请。
        </p>
      </div>
      <ul class="divide-y divide-border">
        <li v-for="u in pendingUsers" :key="u.id" class="flex flex-wrap items-center justify-between gap-3 px-4 sm:px-6 py-3.5">
          <div class="min-w-0">
            <div class="font-semibold text-foreground truncate">{{ u.username }}</div>
            <div class="text-xs text-muted-foreground">
              注册时间：{{ formatDate(u.created_at, '') }}
              <template v-if="u.phone"> · 手机号 {{ u.phone }}</template>
            </div>
          </div>
          <div class="flex items-center gap-2">
            <button class="btn-brand !py-1.5 !px-3 text-xs" @click="openApprove(u)">通过</button>
            <button class="btn-ghost !py-1.5 !px-3 text-xs text-destructive" @click="askReject(u)">驳回</button>
          </div>
        </li>
      </ul>
    </div>

    <!-- 用户列表 -->
    <div class="surface rounded-2xl overflow-hidden">
      <div class="flex flex-wrap items-center justify-between gap-3 p-5 sm:p-6 border-b border-border">
        <div>
          <h2 class="text-lg font-bold text-foreground">用户列表</h2>
          <p class="text-sm text-muted-foreground">管理账号（启用/禁用、重置密码、删除）；业务权限按台账在各台账的「成员与权限」里维护</p>
        </div>
        <div class="flex items-center gap-2 w-full sm:w-auto">
          <div class="relative flex-1 sm:flex-none">
            <svg class="absolute left-3.5 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground pointer-events-none" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M21 21l-6-6m2-5a7 7 0 11-14 0 7 7 0 0114 0z"/></svg>
            <input v-model="search" type="text" placeholder="搜索昵称/用户名..." class="input-field !pl-10 sm:w-64" @keyup.enter="reload" />
          </div>
          <button @click="reload" class="btn-brand whitespace-nowrap">搜索</button>
          <button type="button" @click="resetFilters" class="btn-ghost whitespace-nowrap">重置</button>
        </div>
      </div>

      <div class="hidden md:flex min-h-9 flex-wrap items-center justify-between gap-2 border-b border-border bg-surface px-3 py-1.5">
        <div class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-muted-foreground">共 {{ total }} 个账号</span>
          <template v-if="selectedCount > 0">
            <span class="text-xs text-muted-foreground">· 已选 {{ selectedCount }} 人</span>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" :disabled="batchRunning" @click="batchSetStatus(1)">批量启用</button>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" :disabled="batchRunning" @click="batchSetStatus(0)">批量禁用</button>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px] text-destructive" :disabled="batchRunning" @click="batchDeleteSelected">批量删除</button>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" @click="clearSelection">清空</button>
          </template>
        </div>
        <TableColumnSettings
          class="hidden md:inline-flex"
          :columns="userColumns"
          :visible="isVisible"
          :toggle="toggleColumn"
          :reset="resetColumns"
          :sticky-action="stickyAction"
          :toggle-sticky-action="toggleStickyAction"
          show-sticky-toggle
        />
      </div>

      <!-- 手机端批量操作条：勾选后出现，与桌面端同一套逻辑 -->
      <div v-if="selectedCount > 0" class="md:hidden flex flex-wrap items-center gap-1.5 border-b border-border bg-surface px-3 py-1.5">
        <span class="text-[11px] text-muted-foreground">已选 {{ selectedCount }} 人</span>
        <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" :disabled="batchRunning" @click="batchSetStatus(1)">批量启用</button>
        <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" :disabled="batchRunning" @click="batchSetStatus(0)">批量禁用</button>
        <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px] text-destructive" :disabled="batchRunning" @click="batchDeleteSelected">批量删除</button>
        <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" @click="clearSelection">清空</button>
      </div>

      <!-- 手机端改卡片，桌面才渲染表格（避免 375 宽出现横向滚动条） -->
      <div class="hidden overflow-x-auto md:block">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-xs uppercase tracking-wider text-muted-foreground bg-muted/60">
              <th class="w-10 py-3.5 px-3 text-center">
                <SelectionCheckbox label="选择本页全部用户" :checked="allPageSelected" :indeterminate="somePageSelected" @change="toggleAllPage" />
              </th>
              <th v-if="isVisible('user')" class="py-3.5 px-4 font-semibold">用户</th>
              <th v-if="isVisible('role')" class="py-3.5 px-4 font-semibold">角色</th>
              <th v-if="isVisible('status')" class="py-3.5 px-4 font-semibold">状态</th>
              <th v-if="isVisible('created_at')" class="py-3.5 px-4 font-semibold">创建时间</th>
              <th class="py-3.5 px-6 font-semibold text-right" :class="{ 'sticky-action-column': stickyAction }">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="user in users" :key="user.id" class="hover:bg-muted/50 transition-colors" :class="isSelected(user.id) ? 'bg-brand-500/[0.06]' : ''">
              <td class="py-3.5 px-3 text-center">
                <SelectionCheckbox :label="`选择用户 ${user.username}`" :checked="isSelected(user.id)" @change="toggle(user.id)" />
              </td>
              <td v-if="isVisible('user')" class="py-3.5 px-6">
                <div class="flex items-center gap-3">
                  <div class="w-9 h-9 rounded-full flex items-center justify-center text-white font-bold text-xs shrink-0" :class="avatarClass(user.display_name || user.username)">
                    {{ (user.display_name || user.username).charAt(0).toUpperCase() }}
                  </div>
                  <div>
                    <div class="font-semibold text-foreground truncate">{{ user.display_name || user.username }}</div>
                    <div class="text-xs text-muted-foreground">
                      <template v-if="(user.display_name || user.username) !== user.username">@{{ user.username }} · </template>ID #{{ user.id }}<template v-if="user.phone"> · {{ user.phone }}</template>
                    </div>
                  </div>
                </div>
              </td>
              <td v-if="isVisible('role')" class="py-3.5 px-4">
                <span class="badge" :class="roleBadgeClass(user.role)">
                  {{ user.is_super ? '超级管理员' : roleLabel(user.role) }}
                </span>
                <!-- 普通管理员显示已授权的权限数量，一眼看出他能干什么 -->
                <div v-if="user.role === 'admin' && !user.is_super" class="text-[11px] text-muted-foreground mt-1">
                  {{ (user.admin_perms || []).length ? `已授权 ${user.admin_perms.length} 项` : '未授权任何权限' }}
                </div>
              </td>
              <td v-if="isVisible('status')" class="py-3.5 px-4">
                <span v-if="user.status === 2" class="badge bg-amber-100 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300">
                  <span class="w-1.5 h-1.5 rounded-full bg-amber-500"></span>待审核
                </span>
                <span v-else-if="user.status === 1" class="badge bg-emerald-100 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300">
                  <span class="w-1.5 h-1.5 rounded-full bg-emerald-500"></span>启用
                </span>
                <span v-else class="badge bg-rose-100 text-rose-700 dark:bg-rose-500/15 dark:text-rose-300">
                  <span class="w-1.5 h-1.5 rounded-full bg-rose-500"></span>禁用
                </span>
              </td>
              <td v-if="isVisible('created_at')" class="py-3.5 px-4 text-muted-foreground whitespace-nowrap">{{ user.created_at }}</td>
              <td class="py-3.5 px-6" :class="{ 'sticky-action-column': stickyAction }">
                <div class="flex items-center justify-end gap-1">
                  <button v-if="canTouch(user)" @click="openNamePanel(user)" title="编辑显示名" class="icon-btn hover:text-sky-600 hover:bg-sky-50 dark:hover:bg-sky-500/10">
                    <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M11 5H6a2 2 0 00-2 2v11a2 2 0 002 2h11a2 2 0 002-2v-5m-1.414-9.414a2 2 0 112.828 2.828L11.828 15H9v-2.828l8.586-8.586z"/></svg>
                  </button>
                  <button v-if="canTouch(user)" @click="handleToggleStatus(user)" :title="user.status === 1 ? '禁用' : '启用'" class="icon-btn hover:text-amber-600 hover:bg-amber-50 dark:hover:bg-amber-500/10">
                    <svg v-if="user.status === 1" class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M18.364 18.364A9 9 0 005.636 5.636m12.728 12.728L5.636 5.636"/></svg>
                    <svg v-else class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7"/></svg>
                  </button>
                  <button v-if="canTouch(user)" @click="handleResetPassword(user)" title="重置密码" class="icon-btn hover:text-brand-600 hover:bg-brand-50 dark:hover:bg-brand-500/10">
                    <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15 7a2 2 0 012 2m4 0a6 6 0 01-7.743 5.743L11 17H9v2H7v2H4a1 1 0 01-1-1v-2.586a1 1 0 01.293-.707l5.964-5.964A6 6 0 1121 9z"/></svg>
                  </button>
                  <!-- 权限管理（2026-12-03）：只有超管能改角色与授权 -->
                  <button
                    v-if="myPerms.is_super && user.id !== myId"
                    @click="openPermPanel(user)"
                    :title="user.role === 'admin' ? '管理权限' : '设为管理员'"
                    class="icon-btn hover:text-violet-600 hover:bg-violet-50 dark:hover:bg-violet-500/10"
                  >
                    <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 12l2 2 4-4m5.618-4.016A11.955 11.955 0 0112 2.944a11.955 11.955 0 01-8.618 3.04A12.02 12.02 0 003 9c0 5.591 3.824 10.29 9 11.622 5.176-1.332 9-6.03 9-11.622 0-1.042-.133-2.052-.382-3.016z"/></svg>
                  </button>
                  <button v-if="canTouch(user)" @click="handleDelete(user)" title="删除" class="icon-btn hover:text-rose-600 hover:bg-rose-50 dark:hover:bg-rose-500/10">
                    <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16"/></svg>
                  </button>
                </div>
              </td>
            </tr>
            <tr v-if="users.length === 0">
              <td :colspan="visibleUserColumns.length + 1" class="py-16 text-center text-sm text-muted-foreground">暂无用户数据</td>
            </tr>
          </tbody>
        </table>
      </div>

      <div class="md:hidden">
        <div v-if="users.length === 0" class="py-12 text-center text-sm text-muted-foreground">暂无用户数据</div>
        <ul v-else class="divide-y divide-border">
          <li v-for="user in users" :key="user.id" class="space-y-2 p-3" :class="isSelected(user.id) ? 'bg-brand-500/[0.06]' : ''">
            <div class="flex items-start gap-2.5">
              <SelectionCheckbox class="mt-2" :label="`选择用户 ${user.username}`" :checked="isSelected(user.id)" @change="toggle(user.id)" />
              <div class="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-full text-xs font-bold text-white" :class="avatarClass(user.display_name || user.username)">
                {{ (user.display_name || user.username).charAt(0).toUpperCase() }}
              </div>
              <div class="min-w-0 flex-1 space-y-1">
                <div class="flex flex-wrap items-center gap-1.5">
                  <span class="break-all text-sm font-semibold text-foreground">{{ user.display_name || user.username }}</span>
                  <span class="badge !px-1.5 !py-0.5 !text-[10px]" :class="roleBadgeClass(user.role)">{{ user.is_super ? '超级管理员' : roleLabel(user.role) }}</span>
                  <span v-if="user.status === 2" class="badge !px-1.5 !py-0.5 !text-[10px] bg-amber-100 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300">待审核</span>
                  <span v-else-if="user.status === 1" class="badge !px-1.5 !py-0.5 !text-[10px] bg-emerald-100 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300">启用</span>
                  <span v-else class="badge !px-1.5 !py-0.5 !text-[10px] bg-rose-100 text-rose-700 dark:bg-rose-500/15 dark:text-rose-300">禁用</span>
                </div>
                <div class="break-all text-[11px] text-muted-foreground">
                  @{{ user.username }} · ID #{{ user.id }}<template v-if="user.phone"> · {{ user.phone }}</template>
                </div>
                <div class="text-[11px] text-muted-foreground">创建 {{ user.created_at }}</div>
                <div v-if="user.role === 'admin' && !user.is_super" class="text-[10px] text-muted-foreground">
                  {{ (user.admin_perms || []).length ? `已授权 ${user.admin_perms.length} 项` : '未授权任何权限' }}
                </div>
              </div>
            </div>
            <div class="flex flex-wrap items-center justify-end gap-1 border-t border-border/60 pt-1.5">
              <button v-if="canTouch(user)" type="button" class="btn-ghost !px-2 !py-1 !text-[11px]" @click="openNamePanel(user)">显示名</button>
              <button v-if="canTouch(user)" type="button" class="btn-ghost !px-2 !py-1 !text-[11px]" @click="handleToggleStatus(user)">{{ user.status === 1 ? '禁用' : '启用' }}</button>
              <button v-if="canTouch(user)" type="button" class="btn-ghost !px-2 !py-1 !text-[11px]" @click="handleResetPassword(user)">重置密码</button>
              <button v-if="myPerms.is_super && user.id !== myId" type="button" class="btn-ghost !px-2 !py-1 !text-[11px]" @click="openPermPanel(user)">权限</button>
              <button v-if="canTouch(user)" type="button" class="btn-ghost !px-2 !py-1 !text-[11px] text-destructive" @click="handleDelete(user)">删除</button>
            </div>
          </li>
        </ul>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-3 p-5 sm:px-6 border-t border-border">
        <div class="text-sm text-muted-foreground">
          共 <span class="font-semibold text-foreground">{{ total }}</span> 条 · 第 {{ page }} / {{ totalPages }} 页
        </div>
        <div class="flex items-center gap-2">
          <button @click="prevPage" :disabled="page <= 1" class="btn-ghost !px-3 !py-2">上一页</button>
          <button @click="nextPage" :disabled="page >= totalPages" class="btn-ghost !px-3 !py-2">下一页</button>
        </div>
      </div>
    </div>

    <!-- 重置密码 -->
    <Modal v-model="resetModalVisible" title="重置密码">
      <div class="space-y-4">
        <p class="text-sm text-muted-foreground">用户：{{ resetTarget?.username }}</p>
        <div>
          <label class="block text-sm font-medium text-foreground mb-1.5">新密码</label>
          <input v-model="resetNewPassword" type="password" placeholder="请输入新密码" class="input-field" @keyup.enter="confirmResetPassword" />
        </div>
        <div v-if="resetMsg" class="text-sm text-destructive bg-destructive/10 px-3 py-2 rounded-lg">{{ resetMsg }}</div>
        <div class="flex gap-3 pt-1">
          <button @click="resetModalVisible = false" class="btn-ghost flex-1">取消</button>
          <button @click="confirmResetPassword" :disabled="resetLoading" class="btn-brand flex-1">{{ resetLoading ? '重置中…' : '确认重置' }}</button>
        </div>
      </div>
    </Modal>

    <!-- 通过注册申请 -->
    <Modal v-model="approveOpen" title="通过注册申请">
      <div v-if="approveTarget" class="space-y-4">
        <div class="rounded-xl border border-border bg-muted/50 px-3.5 py-3 space-y-1.5">
          <div class="flex items-center justify-between gap-3 text-sm">
            <span class="text-muted-foreground shrink-0">账号</span>
            <span class="font-semibold text-foreground truncate">{{ approveTarget.username }}</span>
          </div>
          <div class="flex items-center justify-between gap-3 text-sm">
            <span class="text-muted-foreground shrink-0">注册时间</span>
            <span class="text-foreground tabular-nums">{{ formatDate(approveTarget.created_at, '') }}</span>
          </div>
        </div>
        <p class="text-xs leading-5 text-muted-foreground">
          通过后他会立刻拿到自己的「个人台账」（只有他自己能看），可以开始录房源与账单。
          要让他参与某个共同台账，请到那个台账的「成员与权限」里邀请（对方接受后生效）。
        </p>
        <div v-if="approveError" class="text-sm text-destructive bg-destructive/10 px-3 py-2 rounded-lg">{{ approveError }}</div>
        <div class="flex gap-3 pt-1">
          <button class="btn-ghost flex-1" @click="approveOpen = false">取消</button>
          <button class="btn-brand flex-1" :disabled="approving" @click="confirmApprove">{{ approving ? '处理中…' : '通过' }}</button>
        </div>
      </div>
    </Modal>

    <ConfirmDialog
      :model-value="!!deleteTarget"
      title="删除用户"
      :message="`确定删除用户 ${deleteTarget?.username}？他必须没有台账数据、也不是共同台账的管理者，否则会被拒绝。`"
      confirm-type="danger"
      @update:model-value="deleteTarget = null"
      @confirm="doDeleteUser"
    />
    <ConfirmDialog
      v-model="batchConfirm.show"
      :title="batchConfirm.title"
      :message="batchConfirm.message"
      :confirm-text="batchConfirm.confirmText"
      :confirm-type="batchConfirm.danger ? 'danger' : 'primary'"
      @confirm="confirmBatch"
    />
    <BatchResultModal
      v-model="batchResult.show"
      :title="batchResult.title"
      :action="batchResult.action"
      :unit="batchResult.unit"
      :total="batchResult.total"
      :success-count="batchResult.success"
      :failed="batchResult.failed"
    />
    <ConfirmDialog
      :model-value="!!rejectTarget"
      title="驳回注册申请"
      :message="`确定驳回 ${rejectTarget?.username} 的注册申请？账号会被禁用并保留，之后可在本页重新启用。`"
      confirm-type="danger"
      confirm-text="驳回"
      @update:model-value="rejectTarget = null"
      @confirm="doReject"
    />
    <!-- 驳回房东入驻申请：账号停用但保留，平台之后可在用户列表里重新启用 -->
    <ConfirmDialog
      :model-value="!!rejectLandlordTarget"
      title="驳回入驻申请"
      :message="`确定驳回「${rejectLandlordTarget?.name || ''}（@${rejectLandlordTarget?.username || ''}）」的入驻申请？账号会被停用并保留，之后可在用户列表里重新启用。`"
      confirm-type="danger"
      confirm-text="驳回"
      @update:model-value="rejectLandlordTarget = null"
      @confirm="doRejectLandlord"
    />
  </div>

    <!-- 编辑显示名：只改展示字段，不影响账号、角色、权限与手机号。 -->
    <Modal v-model="showNamePanel" title="编辑显示名">
      <div v-if="nameTarget" class="space-y-3">
        <div class="rounded-xl border border-border bg-muted/50 px-3.5 py-3 text-xs text-muted-foreground">
          账号 <span class="font-semibold text-foreground">@{{ nameTarget.username }}</span>
        </div>
        <label class="block">
          <span class="block text-xs font-medium text-muted-foreground mb-1">显示名</span>
          <input v-model="nameValue" type="text" class="input-field" placeholder="留空则使用用户名" :disabled="nameSaving" @keyup.enter="saveNamePanel" />
        </label>
        <div class="flex items-center justify-between gap-3 text-[11px] text-muted-foreground">
          <span>最多40个字符，保存时会自动去除首尾空白。</span>
          <span class="tabular-nums shrink-0">{{ Array.from(nameValue).length }}/40</span>
        </div>
        <p v-if="nameError" class="text-sm text-destructive">{{ nameError }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showNamePanel = false">取消</button>
          <button type="button" class="btn-brand flex-1" :disabled="nameSaving" @click="saveNamePanel">
            {{ nameSaving ? '保存中…' : '保存' }}
          </button>
        </div>
      </div>
    </Modal>

    <!-- 权限管理弹窗（2026-12-03）：超管把用户设为管理员，或给管理员勾选权限 -->
    <Modal v-model="showPermPanel" :title="permTarget ? '权限管理 · ' + permTarget.username : '权限管理'">
      <div v-if="permTarget" class="space-y-3">
        <div class="rounded-xl border border-border p-3 space-y-2">
          <div class="flex items-center justify-between gap-2">
            <div>
              <p class="text-xs font-semibold text-foreground">管理员身份</p>
              <p class="text-[11px] text-muted-foreground mt-0.5">
                普通用户没有后台权限；设为管理员后可勾选具体能做什么。
              </p>
            </div>
            <label class="flex items-center gap-1.5 text-xs shrink-0">
              <input v-model="permIsAdmin" type="checkbox" class="rounded" />
              <span>是管理员</span>
            </label>
          </div>
          <div v-if="permIsAdmin" class="pt-1 border-t border-border space-y-1">
            <label class="flex items-center gap-1.5 text-xs">
              <input v-model="permIsSuper" type="checkbox" class="rounded" />
              <span>设为超级管理员（拥有全部权限，且能管理其他管理员）</span>
            </label>
            <!-- 2026-12-12 用户明确：超级管理员只能有一个，设为他人后原超管自动降为管理员 -->
            <p class="text-[11px] text-muted-foreground pl-5">
              系统只保留一个超级管理员：勾选后原超级管理员会自动降为管理员并清空其细分权限。
            </p>
          </div>
        </div>

        <div v-if="permIsAdmin && !permIsSuper" class="rounded-xl border border-border p-3 space-y-2">
          <p class="text-xs font-semibold text-foreground">可执行的管理操作</p>
          <label v-for="d in permDefs" :key="d.key" class="flex items-start gap-2 cursor-pointer">
            <input type="checkbox" class="mt-0.5 rounded" :value="d.key" v-model="permChecked" />
            <span class="min-w-0">
              <span class="text-xs font-medium text-foreground">{{ d.label }}</span>
              <span class="block text-[11px] text-muted-foreground">{{ d.desc }}</span>
            </span>
          </label>
        </div>

        <p v-if="permError" class="text-sm text-destructive">{{ permError }}</p>
        <div class="flex gap-3 pt-1">
          <button type="button" class="btn-ghost flex-1" @click="showPermPanel = false">取消</button>
          <button type="button" class="btn-brand flex-1" :disabled="permSaving" @click="savePermPanel">
            {{ permSaving ? '保存中…' : '保存' }}
          </button>
        </div>
      </div>
    </Modal>

</template>

<script setup lang="ts">
import { formatDate } from '../utils/datetime'
// 用户管理：账号维度的操作（启用/禁用、重置密码、删除）+ 注册审核。
//
// 0.5.2 起业务权限不再是「按人一套全局权限」，而是「按台账一套成员权限」，
// 所以这一页不再有权限矩阵：在哪里能做什么，由各台账的管理者在
// 「成员与权限」里勾选（入口在顶栏的台账切换器里）。
import { ref, computed, onMounted } from 'vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import BatchResultModal from '../components/BatchResultModal.vue'
import SelectionCheckbox from '../components/SelectionCheckbox.vue'
import { useTableSelection } from '../composables/useTableSelection'
import { batchResultOf, useBatchAction } from '../composables/useBatchAction'
import {
  batchDeleteUsers, batchSetUserStatus,
  getUsers, updateUser, toggleUserStatus, deleteUser, resetUserPassword,
  getMyAdminPerms, setUserSuper, setUserAdminPerms, type AdminPermDef, type MyAdminPerms,
} from '../api/user'
import Modal from '../components/Modal.vue'
import TableColumnSettings from '../components/TableColumnSettings.vue'
import { approveUser, getPendingUsers, rejectUser, type PendingUser } from '../api/ledger'
import {
  approveLandlordApplication, getLandlordApplications, rejectLandlordApplication,
  type LandlordApplication,
} from '../api/rental'
import { roleBadgeClass, roleLabel } from '../utils/role'
import { passwordValidationError } from '../utils/password'
import { toast } from '../utils/toast'
import request from '../api/request'
import { useAuthStore } from '../stores/auth'
import { useResizableColumns } from '../composables/useResizableColumns'

const users = ref<any[]>([])
// 列表勾选（2026-12-25 用户需求）：支持勾选后批量删除 / 批量启用 / 批量禁用。
const { selectedIds, selectedCount, allPageSelected, somePageSelected, isSelected, toggle, toggleAllPage, clear: clearSelection } = useTableSelection(users)
// 当前账号的管理权限（决定「权限管理」按钮是否显示）
// 房东入驻申请（平台化）
const landlordApps = ref<LandlordApplication[]>([])
const rejectLandlordTarget = ref<LandlordApplication | null>(null)
const search = ref('')
const page = ref(1)
const pageSize = ref(10)
const total = ref(0)
const totalPages = computed(() => Math.ceil(total.value / pageSize.value) || 1)

const userColumns = [
  { key: 'user', label: '用户', defaultWidth: 280, minWidth: 220 },
  { key: 'role', label: '角色', defaultWidth: 150, minWidth: 110 },
  { key: 'status', label: '状态', defaultWidth: 110, minWidth: 90 },
  { key: 'created_at', label: '创建时间', defaultWidth: 180, minWidth: 150 },
  { key: 'operation', label: '操作', defaultWidth: 220, minWidth: 180, hideable: false },
]
const { isVisible, toggleColumn, resetColumns, stickyAction, toggleStickyAction } = useResizableColumns('admin-users', userColumns)
const visibleUserColumns = computed(() => userColumns.filter((column) => column.key === 'operation' || isVisible(column.key)))

const pendingUsers = ref<PendingUser[]>([])

// ---- 超级管理员与权限授权（2026-12-03）----
// 只有超管能看到「权限管理」按钮；普通管理员只能看自己的权限（决定菜单显隐）。
const myPerms = ref<MyAdminPerms>({ is_super: false, is_admin: false, perms: [], all: [] })
const myId = ref(0)

const showPermPanel = ref(false)
const permTarget = ref<any>(null)
const permIsAdmin = ref(false)
const permIsSuper = ref(false)
const permChecked = ref<string[]>([])
const permSaving = ref(false)
const permError = ref('')

const showNamePanel = ref(false)
const nameTarget = ref<any>(null)
const nameValue = ref('')
const nameSaving = ref(false)
const nameError = ref('')
const authStore = useAuthStore()

const permDefs = computed<AdminPermDef[]>(() => myPerms.value.all || [])

async function loadMyPerms() {
  try {
    const res = await getMyAdminPerms()
    if (res.data?.code === 0 && res.data.data) {
      myPerms.value = res.data.data as MyAdminPerms
    }
  } catch {
    // 读不到就按「无权限」处理：宁可少显示入口，也不要让管理员点了才发现 403
  }
  // 自己的 id：从 /auth/me 拿不到时退化为「超管不能改自己」这条规则由后端兜底
  try {
    const me = await request.get('/api/auth/me')
    const j = me.data
    if (j?.data?.id) myId.value = Number(j.data.id)
  } catch {
    // 忽略
  }
}

// canTouch 普通管理员不能操作超级管理员（2026-12-03 用户需求）：
// 启停、重置密码、删除三个按钮对超管账号一律隐藏，避免点了才报 403。
// 超管自己不受限（可以管其他超管）。
function canTouch(user: any): boolean {
  if (myPerms.value.is_super) return true
  return !(user.role === 'admin' && user.is_super)
}

function openNamePanel(user: any) {
  nameError.value = ''
  nameTarget.value = user
  nameValue.value = user.display_name || user.username
  showNamePanel.value = true
}

async function saveNamePanel() {
  if (!nameTarget.value) return
  nameError.value = ''
  const normalized = nameValue.value.trim()
  if (Array.from(normalized).length > 40) {
    nameError.value = '显示名不能超过40个字符'
    return
  }
  nameSaving.value = true
  try {
    const res = await updateUser(nameTarget.value.id, { display_name: normalized })
    if (res.data?.code === 0) {
      if (Number(nameTarget.value.id) === Number(authStore.user?.id)) {
        authStore.setDisplayName(normalized || nameTarget.value.username)
      }
      showNamePanel.value = false
      toast('显示名已保存')
      await loadUsers()
    } else {
      nameError.value = res.data?.message || '保存显示名失败'
    }
  } catch (err: any) {
    nameError.value = err.response?.data?.message || '保存显示名失败'
  } finally {
    nameSaving.value = false
  }
}

function openPermPanel(user: any) {
  permError.value = ''
  permTarget.value = user
  permIsAdmin.value = user.role === 'admin'
  permIsSuper.value = !!user.is_super
  permChecked.value = [...(user.admin_perms || [])]
  showPermPanel.value = true
}

async function savePermPanel() {
  if (!permTarget.value) return
  permSaving.value = true
  permError.value = ''
  try {
    const id = permTarget.value.id
    // 第一步：角色（普通用户 ↔ 管理员）
    const wantAdmin = permIsAdmin.value
    const isAdmin = permTarget.value.role === 'admin'
    if (wantAdmin !== isAdmin) {
      const res = await updateUser(id, { role: wantAdmin ? 'admin' : 'user' })
      if (res.data?.code !== 0) {
        permError.value = res.data?.message || '修改角色失败'
        return
      }
    }
    // 第二步：超管身份（只在已是管理员时有效）
    if (wantAdmin) {
      const wasSuper = !!permTarget.value.is_super
      if (permIsSuper.value !== wasSuper) {
        const res = await setUserSuper(id, permIsSuper.value)
        if (res.data?.code !== 0) {
          permError.value = res.data?.message || '设置超级管理员失败'
          return
        }
      }
      // 第三步：细分权限（超管忽略，不必调）
      if (!permIsSuper.value) {
        const res = await setUserAdminPerms(id, permChecked.value)
        if (res.data?.code !== 0) {
          permError.value = res.data?.message || '保存权限失败'
          return
        }
      }
    }
    showPermPanel.value = false
    toast('已保存权限设置')
    await loadUsers()
  } catch {
    permError.value = '保存失败，请重试'
  } finally {
    permSaving.value = false
  }
}

const adminCount = computed(() => users.value.filter((u) => u.role === 'admin').length)
const activeCount = computed(() => users.value.filter((u) => u.status === 1).length)

function avatarClass(name: string): string {
  const palette = [
    'bg-rose-500', 'bg-amber-500', 'bg-emerald-500', 'bg-sky-500',
    'bg-violet-500', 'bg-fuchsia-500', 'bg-teal-500', 'bg-indigo-500',
  ]
  let sum = 0
  for (const ch of name) sum += ch.codePointAt(0) || 0
  return palette[sum % palette.length]
}

// ---- 列表 ----

async function loadLandlordApps() {
  try {
    const res = await getLandlordApplications('pending')
    landlordApps.value = res.data?.code === 0 ? (res.data.data ?? []) : []
  } catch {
    landlordApps.value = []
  }
}

async function approveLandlord(a: LandlordApplication) {
  const res = await approveLandlordApplication(a.id)
  if (res.data?.code !== 0) {
    toast(res.data?.message || '通过失败', 'error')
    return
  }
  toast(`已通过「${a.name}」的入驻申请，他现在可以管理自己的房源与租户`)
  await Promise.all([loadLandlordApps(), loadPending(), loadUsers()])
}

// 驳回入驻申请：复用本页既有的「驳回并写明原因」流程（rejectTarget + doReject），
// 只是目标换成申请行——房东拒了之后仍可被平台重新启用，所以保留账号行。
function askRejectLandlord(a: LandlordApplication) {
  rejectLandlordTarget.value = a
}

async function doRejectLandlord() {
  const a = rejectLandlordTarget.value
  if (!a) return
  rejectLandlordTarget.value = null
  try {
    const res = await rejectLandlordApplication(a.id, '')
    if (res.data?.code !== 0) {
      toast(res.data?.message || '驳回失败', 'error')
      return
    }
    toast('已驳回，账号已停用')
    await Promise.all([loadLandlordApps(), loadPending(), loadUsers()])
  } catch (e: any) {
    toast(e?.response?.data?.message || '驳回失败', 'error')
  }
}

async function loadUsers() {
  try {
    const res = await getUsers(page.value, pageSize.value, search.value || undefined)
    if (res.data?.code === 0) {
      users.value = res.data.data?.list || res.data.data?.items || []
      total.value = res.data.data?.total || 0
    }
  } catch { /* 静默 */ }
}

function reload() {
  page.value = 1
  loadUsers()
}

function resetFilters() {
  search.value = ''
  reload()
}

function prevPage() {
  if (page.value > 1) {
    page.value -= 1
    loadUsers()
  }
}

function nextPage() {
  if (page.value < totalPages.value) {
    page.value += 1
    loadUsers()
  }
}

async function handleToggleStatus(user: any) {
  try {
    const res = await toggleUserStatus(user.id)
    if (res.data?.code === 0) {
      toast(`已${user.status === 1 ? '禁用' : '启用'} ${user.username}`)
      await loadUsers()
    } else {
      toast(res.data?.message || '操作失败', 'error')
    }
  } catch (e: any) {
    toast(e?.response?.data?.message || '操作失败', 'error')
  }
}

const deleteTarget = ref<any>(null)
function handleDelete(user: any) {
  deleteTarget.value = user
}
async function doDeleteUser() {
  const u = deleteTarget.value
  if (!u) return
  try {
    const res = await deleteUser(u.id)
    if (res.data?.code === 0) {
      toast(`已删除 ${u.username}`)
      await loadUsers()
    } else {
      toast(res.data?.message || '删除失败', 'error')
    }
  } catch (e: any) {
    toast(e?.response?.data?.message || '删除失败', 'error')
  }
}

// ---------- 批量操作用户（2026-12-25 用户需求） ----------
// 删除 / 启用 / 禁用都逐条走后端单条操作的保护逻辑：自己、超管（非超管操作时）、
// 最后一个管理员、已有业务数据的账号会被拦下并在结果弹窗里写明原因。
const { confirm: batchConfirm, result: batchResult, running: batchRunning, execute: runBatch, confirmRun: confirmBatch } = useBatchAction()

async function reloadAfterUserBatch() {
  clearSelection()
  await Promise.all([loadUsers(), loadPending(), loadLandlordApps()])
}

function batchDeleteSelected() {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  runBatch({
    title: '批量删除用户结果',
    action: '删除',
    unit: '人',
    confirmMessage: `确定删除选中的 ${ids.length} 个账号？不能删除自己、超级管理员（非超管操作时）、最后一个管理员以及已有业务数据的账号，这些会跳过并在结果里说明原因。`,
    danger: true,
    run: async () => batchResultOf(await batchDeleteUsers(ids)),
    onDone: reloadAfterUserBatch,
  })
}

function batchSetStatus(status: 0 | 1) {
  const ids = [...new Set(selectedIds.value)]
  if (!ids.length || batchRunning.value) return
  const label = status === 1 ? '启用' : '禁用'
  runBatch({
    title: `批量${label}用户结果`,
    action: label,
    unit: '人',
    confirmTitle: `批量${label}用户`,
    confirmText: `确定${label}`,
    confirmMessage: status === 1
      ? `确定启用选中的 ${ids.length} 个账号？超级管理员（非超管操作时）与已不存在的账号会跳过并说明原因。`
      : `确定禁用选中的 ${ids.length} 个账号？当前登录账号、超级管理员（非超管操作时）、最后一个管理员与已不存在的账号会跳过并说明原因。`,
    danger: status === 0,
    run: async () => batchResultOf(await batchSetUserStatus(ids, status)),
    onDone: reloadAfterUserBatch,
  })
}

// ---- 重置密码 ----

const resetModalVisible = ref(false)
const resetTarget = ref<any>(null)
const resetNewPassword = ref('')
const resetMsg = ref('')
const resetLoading = ref(false)

function handleResetPassword(user: any) {
  resetTarget.value = user
  resetNewPassword.value = ''
  resetMsg.value = ''
  resetModalVisible.value = true
}

async function confirmResetPassword() {
  const err = passwordValidationError(resetNewPassword.value)
  if (err) {
    resetMsg.value = err
    return
  }
  resetLoading.value = true
  resetMsg.value = ''
  try {
    const res = await resetUserPassword(resetTarget.value.id, resetNewPassword.value)
    if (res.data?.code === 0) {
      toast('密码已重置')
      resetModalVisible.value = false
    } else {
      resetMsg.value = res.data?.message || '重置失败'
    }
  } catch (e: any) {
    resetMsg.value = e?.response?.data?.message || '重置失败'
  } finally {
    resetLoading.value = false
  }
}

// ---- 注册审核 ----

const approveOpen = ref(false)
const approveTarget = ref<PendingUser | null>(null)
const approveError = ref('')
const approving = ref(false)
const rejectTarget = ref<PendingUser | null>(null)

function openApprove(u: PendingUser) {
  approveTarget.value = u
  approveError.value = ''
  approveOpen.value = true
}

async function confirmApprove() {
  const u = approveTarget.value
  if (!u) return
  approving.value = true
  approveError.value = ''
  try {
    const res = await approveUser(u.id)
    if (res.data?.code === 0) {
      toast(`已通过 ${u.username} 的注册申请`)
      approveOpen.value = false
      await Promise.all([loadPending(), loadUsers()])
    } else {
      approveError.value = res.data?.message || '审批失败'
    }
  } catch (e: any) {
    approveError.value = e?.response?.data?.message || '审批失败'
  } finally {
    approving.value = false
  }
}

function askReject(u: PendingUser) {
  rejectTarget.value = u
}

async function doReject() {
  const u = rejectTarget.value
  if (!u) return
  try {
    const res = await rejectUser(u.id)
    if (res.data?.code === 0) {
      toast(res.data.data?.message || '已驳回该注册申请')
      await Promise.all([loadPending(), loadUsers()])
    } else {
      toast(res.data?.message || '驳回失败', 'error')
    }
  } catch (e: any) {
    toast(e?.response?.data?.message || '驳回失败', 'error')
  }
}

async function loadPending() {
  try {
    const res = await getPendingUsers()
    if (res.data?.code === 0) pendingUsers.value = res.data.data || []
  } catch { /* 读取失败不阻塞用户列表 */ }
}

onMounted(() => {
  void loadMyPerms()
  void loadUsers()
  void loadPending()
  void loadLandlordApps()
})
</script>
