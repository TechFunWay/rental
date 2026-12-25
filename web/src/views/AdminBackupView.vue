<template>
  <div class="page-container animate-fade-in">
    <!-- ============ 全盘备份 ============ -->
    <div class="surface rounded-2xl overflow-hidden">
      <div class="flex flex-wrap items-start justify-between gap-3 p-4 sm:p-6 border-b border-border">
        <div class="flex items-start gap-3 min-w-0">
          <div class="w-10 h-10 rounded-xl bg-brand-500/10 text-brand-500 dark:text-brand-300 flex items-center justify-center shrink-0">
            <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 7h16v13H4zM2 4h20v3H2zM9 12h6"/></svg>
          </div>
          <div class="min-w-0">
            <h2 class="text-base font-bold text-foreground">全盘备份（数据库 + 合同 + 附件）</h2>
            <p class="text-xs sm:text-sm text-muted-foreground mt-1 leading-relaxed">
              打包 SQLite 数据库、<code class="px-1 rounded bg-muted text-xs">attachments</code> 与
              <code class="px-1 rounded bg-muted text-xs">contracts</code>，并附逐文件校验清单。
              存放于 <code class="px-1 rounded bg-muted text-xs">{{ fullBackupDir || 'full-backups/' }}</code>，
              保留最近 {{ fullKeepCount }} 份。旧 .db 备份仍可在下方单独使用。
            </p>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-2 shrink-0">
          <button class="btn-brand !px-4 !py-2" :disabled="creatingFull" @click="handleFullCreate">
            {{ creatingFull ? '备份中…' : '立即全盘备份' }}
          </button>
          <button class="btn-ghost !px-4 !py-2" :disabled="uploadingFull" @click="fullFileInput?.click()">
            {{ uploadingFull ? '上传中…' : '上传全盘备份' }}
          </button>
          <input
            ref="fullFileInput"
            type="file"
            accept=".zip,application/zip"
            class="hidden"
            @change="handleFullUploadFile"
          />
        </div>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-3 p-4 sm:p-6 border-b border-border">
        <div class="min-w-0">
          <h3 class="text-sm font-bold text-foreground">全盘备份文件</h3>
          <p class="text-xs sm:text-sm text-muted-foreground mt-0.5">共 {{ fullItems.length }} 份 · 新的在前</p>
        </div>
        <div class="flex items-center gap-2">
          <button @click="loadFull" class="btn-ghost !px-4 !py-2">刷新</button>
        </div>
      </div>

      <div class="hidden md:flex min-h-9 flex-wrap items-center justify-between gap-2 border-b border-border bg-surface px-3 py-1.5">
        <div class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-muted-foreground">共 {{ fullItems.length }} 份</span>
          <template v-if="fullSelCount > 0">
            <span class="text-xs text-muted-foreground">· 已选 {{ fullSelCount }} 份</span>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px] text-destructive" :disabled="batchRunning" @click="batchDeleteFull">批量删除</button>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" @click="clearFullSelection">清空</button>
          </template>
        </div>
        <TableColumnSettings
          class="hidden md:inline-flex"
          :columns="fullBackupColumns"
          :visible="isFullBackupColumnVisible"
          :toggle="toggleFullBackupColumn"
          :reset="resetFullBackupColumns"
          :sticky-action="fullBackupStickyAction"
          :toggle-sticky-action="toggleFullBackupStickyAction"
          show-sticky-toggle
        />
      </div>

      <!-- 桌面：表格 -->
      <div class="hidden md:block overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-xs uppercase tracking-wider text-muted-foreground bg-muted/60">
              <th class="w-10 py-3.5 px-3 text-center">
                <SelectionCheckbox label="选择本页全部全盘备份" :checked="allFullSelected" :indeterminate="someFullSelected" @change="toggleAllFull" />
              </th>
              <th v-if="isFullBackupColumnVisible('name')" class="py-3.5 px-6 font-semibold">文件名</th>
              <th v-if="isFullBackupColumnVisible('size')" class="py-3.5 px-4 font-semibold">大小</th>
              <th v-if="isFullBackupColumnVisible('file_count')" class="py-3.5 px-4 font-semibold">文件数</th>
              <th v-if="isFullBackupColumnVisible('created_at')" class="py-3.5 px-4 font-semibold">创建时间</th>
              <th class="py-3.5 px-6 font-semibold text-right" :class="{ 'sticky-action-column': fullBackupStickyAction }">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="item in fullItems" :key="item.name" class="hover:bg-muted/50 transition-colors" :class="isFullSelected(item.name) ? 'bg-brand-500/[0.06]' : ''">
              <td class="py-3.5 px-3 text-center">
                <SelectionCheckbox :label="`选择全盘备份 ${item.name}`" :checked="isFullSelected(item.name)" @change="toggleFull(item.name)" />
              </td>
              <td v-if="isFullBackupColumnVisible('name')" class="py-3.5 px-6 font-medium text-foreground">
                <div class="flex items-center gap-2.5 min-w-0">
                  <code class="text-xs truncate">{{ item.name }}</code>
                  <span v-if="!item.manifest_valid" class="badge bg-rose-100 text-rose-700 dark:bg-rose-500/15 dark:text-rose-300 shrink-0">清单损坏</span>
                  <span v-else-if="!item.valid" class="badge bg-rose-100 text-rose-700 dark:bg-rose-500/15 dark:text-rose-300 shrink-0" :title="item.validation_error || '归档校验失败'">不可恢复</span>
                  <span v-else-if="item.reason === 'pre_restore'" class="badge bg-amber-100 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300 shrink-0">恢复前快照</span>
                  <span v-else-if="item.missing_files" class="badge bg-amber-100 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300 shrink-0" :title="'备份已完成，但这些历史附件/合同文件当时已缺失'">{{ item.missing_files }} 个文件缺失</span>
                </div>
              </td>
              <td v-if="isFullBackupColumnVisible('size')" class="py-3.5 px-4 text-muted-foreground whitespace-nowrap">{{ formatSize(item.size) }}</td>
              <td v-if="isFullBackupColumnVisible('file_count')" class="py-3.5 px-4 text-muted-foreground whitespace-nowrap">{{ item.file_count }}</td>
              <td v-if="isFullBackupColumnVisible('created_at')" class="py-3.5 px-4 text-muted-foreground whitespace-nowrap">{{ formatTime(item.created_at) }}</td>
              <td class="py-3.5 px-6 text-right whitespace-nowrap" :class="{ 'sticky-action-column': fullBackupStickyAction }">
                <button @click="handleFullDownload(item)" class="text-sm font-medium text-brand-600 dark:text-brand-300 hover:underline mr-4">下载</button>
                <button
                  @click="confirmFullRestore = { show: true, name: item.name }"
                  :disabled="!item.valid || restoringFull"
                  class="text-sm font-medium text-amber-600 dark:text-amber-300 hover:underline mr-4 disabled:opacity-40"
                >恢复</button>
                <button @click="confirmFullDelete = { show: true, name: item.name }" class="text-sm font-medium text-destructive hover:underline">删除</button>
              </td>
            </tr>
            <tr v-if="fullItems.length === 0">
              <td :colspan="visibleFullBackupColumns.length + 1" class="py-12 text-center text-sm text-muted-foreground">
                还没有全盘备份：点击「立即全盘备份」，或上传本机保存的 .zip 全盘备份。
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- 手机端批量操作条 -->
      <div v-if="fullSelCount > 0" class="md:hidden flex items-center gap-1.5 border-b border-border bg-surface px-3 py-1.5">
        <span class="text-[11px] text-muted-foreground">已选 {{ fullSelCount }} 份</span>
        <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px] text-destructive" :disabled="batchRunning" @click="batchDeleteFull">批量删除</button>
        <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" @click="clearFullSelection">清空</button>
      </div>

      <!-- 手机：卡片化，避免横向溢出 -->
      <div class="md:hidden p-2 space-y-1.5">
        <div v-for="item in fullItems" :key="item.name" class="rounded-xl border border-border bg-surface/80 px-3 py-2.5 space-y-1.5" :class="isFullSelected(item.name) ? 'ring-1 ring-brand-500/40' : ''">
          <div class="flex items-center gap-2 min-w-0">
            <SelectionCheckbox :label="`选择全盘备份 ${item.name}`" :checked="isFullSelected(item.name)" @change="toggleFull(item.name)" />
            <code class="text-xs text-foreground font-medium min-w-0 flex-1 truncate">{{ item.name }}</code>
            <span v-if="!item.manifest_valid" class="badge bg-rose-100 text-rose-700 dark:bg-rose-500/15 dark:text-rose-300 shrink-0">清单损坏</span>
            <span v-else-if="!item.valid" class="badge bg-rose-100 text-rose-700 dark:bg-rose-500/15 dark:text-rose-300 shrink-0" :title="item.validation_error || '归档校验失败'">不可恢复</span>
            <span v-else-if="item.reason === 'pre_restore'" class="badge bg-amber-100 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300 shrink-0">恢复前快照</span>
            <span v-else-if="item.missing_files" class="badge bg-amber-100 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300 shrink-0">{{ item.missing_files }} 个文件缺失</span>
          </div>
          <div class="text-[11px] text-muted-foreground truncate">
            {{ formatTime(item.created_at) }} · {{ formatSize(item.size) }} · {{ item.file_count }} 个文件
          </div>
          <div class="flex items-center justify-end gap-3">
            <button @click="handleFullDownload(item)" class="text-xs font-medium text-brand-600 dark:text-brand-300 min-h-10 px-1">下载</button>
            <button
              @click="confirmFullRestore = { show: true, name: item.name }"
              :disabled="!item.valid || restoringFull"
              class="text-xs font-medium text-amber-600 dark:text-amber-300 min-h-10 px-1 disabled:opacity-40"
            >恢复</button>
            <button @click="confirmFullDelete = { show: true, name: item.name }" class="text-xs font-medium text-destructive min-h-10 px-1">删除</button>
          </div>
        </div>
        <div v-if="fullItems.length === 0" class="py-10 text-center text-sm text-muted-foreground">
          还没有全盘备份，点上方「立即全盘备份」生成第一份。
        </div>
      </div>
    </div>

    <!-- 自动全盘备份与异地存放（GitHub issue #17） -->
    <div class="surface rounded-2xl p-4 sm:p-6 space-y-4">
      <div class="flex items-start gap-3">
        <div class="w-10 h-10 rounded-xl bg-brand-500/10 text-brand-500 dark:text-brand-300 flex items-center justify-center shrink-0">
          <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M7 18a4 4 0 01-.9-7.9A5 5 0 0115.7 8 4.5 4.5 0 0117 17H7zm6-1V9m0 0l-3 3m3-3l3 3"/></svg>
        </div>
        <div class="min-w-0 flex-1">
          <h3 class="text-sm font-bold text-foreground">自动全盘备份与异地存放</h3>
          <p class="text-xs sm:text-sm text-muted-foreground mt-1 leading-relaxed">
            全盘备份 ZIP 跨平台通用：Windows、macOS、Linux、飞牛、Docker 之间都可以上传后恢复。
            可设置自动执行间隔、备份存放目录，并通过 WebDAV 再传一份到网盘或另一台 NAS 兜底。
          </p>
        </div>
        <span class="badge shrink-0" :class="fullSettings.auto_enabled ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300' : 'bg-muted text-muted-foreground'">
          自动全盘备份{{ fullSettings.auto_enabled ? '已开启' : '未开启' }}
        </span>
      </div>

      <div class="grid gap-3 sm:grid-cols-2">
        <label class="flex items-center gap-2 text-sm text-foreground">
          <input v-model="fullSettings.auto_enabled" type="checkbox" class="rounded" />
          开启自动全盘备份
        </label>
        <label class="block">
          <span class="text-xs text-muted-foreground block mb-1">间隔（小时，1–720）</span>
          <input v-model.number="fullSettings.interval_hours" type="number" min="1" max="720" class="input-field" />
        </label>
      </div>
      <label class="block">
        <span class="text-xs text-muted-foreground block mb-1">备份存储目录（留空用默认目录）</span>
        <input v-model="fullSettings.dir" type="text" class="input-field" :placeholder="fullSettings.default_dir || ''" />
        <span class="text-[11px] text-muted-foreground block mt-1">可填外接硬盘或 NAS 存储空间的绝对路径。当前生效：{{ fullSettings.effective_dir || fullBackupDir || '—' }}</span>
      </label>

      <div class="rounded-xl border border-border p-3 space-y-2">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <label class="flex items-center gap-2 text-sm text-foreground">
            <input v-model="fullSettings.webdav_enabled" type="checkbox" class="rounded" />
            WebDAV 异地备份（新建全盘备份后自动上传）
          </label>
          <span v-if="fullSettings.webdav_password_set" class="text-[11px] text-muted-foreground">已保存密码</span>
        </div>
        <div class="grid gap-2 sm:grid-cols-2">
          <input v-model="fullSettings.webdav_url" type="url" class="input-field" placeholder="WebDAV 目录地址，如 https://dav.example.com/rental" />
          <div class="grid grid-cols-2 gap-2">
            <input v-model="fullSettings.webdav_user" type="text" class="input-field" placeholder="用户名（选填）" autocomplete="off" />
            <input v-model="fullSettings.webdav_password" type="password" class="input-field" placeholder="密码（留空保持不变）" autocomplete="new-password" />
          </div>
        </div>
        <p class="text-[11px] text-muted-foreground">
          只上传全盘备份 ZIP（数据库 + 合同 + 附件）；远端目录里的旧 fullbackup_*.zip 会按「备份保留份数」自动清理。
        </p>
      </div>

      <p v-if="fullSettingsError" class="text-xs text-rose-500">{{ fullSettingsError }}</p>
      <div class="flex flex-wrap items-center gap-2">
        <button class="btn-brand !px-4 !py-2" :disabled="savingFullSettings" @click="saveFullBackupSettings">{{ savingFullSettings ? '保存中…' : '保存备份设置' }}</button>
        <button class="btn-ghost !px-4 !py-2" :disabled="testingWebdav" @click="testWebdavConnection">{{ testingWebdav ? '测试中…' : '测试 WebDAV 连接' }}</button>
        <span v-if="fullSettingsMessage" class="text-xs text-muted-foreground">{{ fullSettingsMessage }}</span>
      </div>
    </div>

    <!-- 自动备份说明 -->
    <div class="surface rounded-2xl p-5 sm:p-6">
      <div class="flex flex-wrap items-start justify-between gap-4">
        <div class="flex items-start gap-3">
          <div class="w-10 h-10 rounded-xl bg-brand-500/10 text-brand-500 dark:text-brand-300 flex items-center justify-center shrink-0">
            <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 8h14M5 8a2 2 0 110-4h14a2 2 0 110 4M5 8v10a2 2 0 002 2h10a2 2 0 002-2V8m-9 4h4"/></svg>
          </div>
          <div>
            <h3 class="text-sm font-bold text-foreground">数据库备份</h3>
            <p class="text-sm text-muted-foreground mt-1 leading-relaxed">
              备份为 SQLite 一致性快照，存放于服务器数据目录
              <code class="px-1.5 py-0.5 rounded bg-muted text-xs">{{ backupDir || 'backups/' }}</code> 下。
              自动备份默认每天 03:00 执行，保留最近 {{ keepCount }} 份；
              可在 <RouterLink to="/admin/configs" class="text-brand-500 dark:text-brand-300 hover:underline">系统配置</RouterLink> 中调整开关与数量。
              .db 上传仅用于同版本数据库紧急恢复，不包含附件/合同，不用于换机；换机请使用上方「全盘备份」ZIP。
            </p>
          </div>
        </div>
        <div class="flex items-center gap-2">
          <span class="badge" :class="autoEnabled ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300' : 'bg-rose-100 text-rose-700 dark:bg-rose-500/15 dark:text-rose-300'">
            自动备份{{ autoEnabled ? '已开启' : '已关闭' }}
          </span>
          <button class="btn-brand !px-4 !py-2" :disabled="creating" @click="handleCreate">
            <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 4v16m8-8H4"/></svg>
            {{ creating ? '备份中…' : '立即备份' }}
          </button>
          <!-- 上传备份：仅同版本数据库紧急恢复，不用于换机。
               严格两步——上传只入库不恢复，恢复仍点列表行的「恢复」。 -->
          <button
            class="btn-ghost !px-4 !py-2"
            :disabled="uploading"
            @click="fileInput?.click()"
            title="从本机上传备份文件（.db），上传后在列表点击「恢复」"
          >
            <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 16v2a2 2 0 002 2h12a2 2 0 002-2v-2M12 4v12m0-12l-4 4m4-4l4 4"/></svg>
            {{ uploading ? '上传中…' : '上传备份' }}
          </button>
          <input
            ref="fileInput"
            type="file"
            accept=".db,application/octet-stream"
            class="hidden"
            @change="handleUploadFile"
          >
        </div>
      </div>
    </div>

    <!-- 备份列表 -->
    <div class="surface rounded-2xl overflow-hidden">
      <div class="flex flex-wrap items-center justify-between gap-3 p-5 sm:p-6 border-b border-border">
        <div>
          <h2 class="text-lg font-bold text-foreground">备份文件</h2>
          <p class="text-sm text-muted-foreground">共 {{ items.length }} 份 · 新的在前</p>
        </div>
        <div class="flex items-center gap-2">
          <button @click="load" class="btn-ghost !px-4 !py-2">
            <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"/></svg>
            刷新
          </button>
        </div>
      </div>

      <div class="flex min-h-9 flex-wrap items-center justify-between gap-2 border-b border-border bg-surface px-3 py-1.5">
        <div class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-muted-foreground">共 {{ items.length }} 份</span>
          <template v-if="backupSelCount > 0">
            <span class="text-xs text-muted-foreground">· 已选 {{ backupSelCount }} 份</span>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px] text-destructive" :disabled="batchRunning" @click="batchDeleteBackupsSelected">批量删除</button>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" @click="clearBackupSelection">清空</button>
          </template>
        </div>
        <TableColumnSettings
          class="hidden md:inline-flex"
          :columns="backupColumns"
          :visible="isBackupColumnVisible"
          :toggle="toggleBackupColumn"
          :reset="resetBackupColumns"
          :sticky-action="backupStickyAction"
          :toggle-sticky-action="toggleBackupStickyAction"
          show-sticky-toggle
        />
      </div>

      <div class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-xs uppercase tracking-wider text-muted-foreground bg-muted/60">
              <th class="w-10 py-3.5 px-3 text-center">
                <SelectionCheckbox label="选择本页全部数据库备份" :checked="allBackupSelected" :indeterminate="someBackupSelected" @change="toggleAllBackup" />
              </th>
              <th v-if="isBackupColumnVisible('name')" class="py-3.5 px-6 font-semibold">文件名</th>
              <th v-if="isBackupColumnVisible('size')" class="py-3.5 px-4 font-semibold">大小</th>
              <th v-if="isBackupColumnVisible('created_at')" class="py-3.5 px-4 font-semibold">创建时间</th>
              <th class="py-3.5 px-6 font-semibold text-right" :class="{ 'sticky-action-column': backupStickyAction }">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="item in items" :key="item.name" class="hover:bg-muted/50 transition-colors" :class="isBackupSelected(item.name) ? 'bg-brand-500/[0.06]' : ''">
              <td class="py-3.5 px-3 text-center">
                <SelectionCheckbox :label="`选择备份 ${item.name}`" :checked="isBackupSelected(item.name)" @change="toggleBackup(item.name)" />
              </td>
              <td v-if="isBackupColumnVisible('name')" class="py-3.5 px-6 font-medium text-foreground">
                <div class="flex items-center gap-2.5">
                  <svg class="w-4 h-4 text-brand-500 dark:text-brand-300 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 7v8a4 4 0 008 0V7m-12 0h16M5 3h14a2 2 0 012 2v14a2 2 0 01-2 2H5a2 2 0 01-2-2V5a2 2 0 012-2z"/></svg>
                  <code class="text-xs">{{ item.name }}</code>
                </div>
              </td>
              <td v-if="isBackupColumnVisible('size')" class="py-3.5 px-4 text-muted-foreground whitespace-nowrap">{{ formatSize(item.size) }}</td>
              <td v-if="isBackupColumnVisible('created_at')" class="py-3.5 px-4 text-muted-foreground whitespace-nowrap">{{ formatTime(item.created_at) }}</td>
              <td class="py-3.5 px-6 text-right whitespace-nowrap" :class="{ 'sticky-action-column': backupStickyAction }">
                <button @click="handleDownload(item)" class="text-sm font-medium text-brand-600 dark:text-brand-300 hover:underline mr-4">下载</button>
                <button
                  @click="handleEmailBackup(item)"
                  :disabled="emailing === item.name"
                  class="text-sm font-medium text-brand-600 dark:text-brand-300 hover:underline mr-4 disabled:opacity-50"
                >{{ emailing === item.name ? '发送中…' : '发到邮箱' }}</button>
                <button @click="confirmRestore = { show: true, name: item.name }" class="text-sm font-medium text-amber-600 dark:text-amber-300 hover:underline mr-4">恢复</button>
                <button @click="handleDelete(item)" class="text-sm font-medium text-destructive hover:underline">删除</button>
              </td>
            </tr>
            <tr v-if="items.length === 0">
              <td :colspan="visibleBackupColumns.length + 1" class="py-16 text-center">
                <div class="flex flex-col items-center gap-3 text-muted-foreground">
                  <svg class="w-12 h-12 opacity-40" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="1.5" d="M5 8h14M5 8a2 2 0 110-4h14a2 2 0 110 4M5 8v10a2 2 0 002 2h10a2 2 0 002-2V8m-9 4h4"/></svg>
                  <span class="text-sm">还没有备份：点击右上角「立即备份」创建一份，或用「上传备份」把本机已有的备份传上来</span>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- ============ 定时导出存档 ============
         与上面的「数据库备份」是两套完全独立的东西：
         备份是服务器内的快照（防误操作、可回滚，定时点在服务器配置里）；
         导出存档是**给用户下载到本机/网盘留存**的，定时点与保留数在这里配，
         存放在数据目录的 exports/ 下，两者目录与保留数互不影响。 -->
    <div class="surface rounded-2xl overflow-hidden">
      <div class="flex flex-wrap items-start justify-between gap-3 p-4 sm:p-6 border-b border-border">
        <div class="flex items-start gap-3 min-w-0">
          <div class="w-10 h-10 rounded-xl bg-brand-500/10 text-brand-500 dark:text-brand-300 flex items-center justify-center shrink-0">
            <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 10v6m0 0l-3-3m3 3l3-3m2 8H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z"/></svg>
          </div>
          <div class="min-w-0">
            <h2 class="text-base font-bold text-foreground">定时导出存档</h2>
            <p class="text-xs sm:text-sm text-muted-foreground mt-1 leading-relaxed">
              导出存档是给你<strong class="text-foreground">下载到本机/网盘留存</strong>的，升级或换机时可以上传回来恢复。
              它和上面的服务器备份各存各的目录、各按各的保留数清理，<strong class="text-foreground">备份的清理不会删掉这里的存档</strong>。
            </p>
          </div>
        </div>
        <div class="flex items-center gap-2 shrink-0">
          <span class="badge" :class="exportEnabled ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300' : 'bg-rose-100 text-rose-700 dark:bg-rose-500/15 dark:text-rose-300'">
            定时导出{{ exportEnabled ? '已开启' : '已关闭' }}
          </span>
          <button class="btn-brand !px-4 !py-2" :disabled="exporting" @click="handleExportNow">
            <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 4v16m8-8H4"/></svg>
            {{ exporting ? '导出中…' : '立即导出' }}
          </button>
        </div>
      </div>

      <!-- 配置区：开关 / 间隔 / 保留数。保存走系统配置接口，与系统配置页同一套
           语义（改的是 rental_export_* 三个系统级配置项）。 -->
      <div class="p-4 sm:p-6 border-b border-border space-y-3">
        <div class="flex flex-col sm:flex-row sm:items-center gap-2 sm:gap-3">
          <div class="flex-1 min-w-0">
            <div class="text-sm font-semibold text-foreground">定时导出开关</div>
            <div class="text-xs text-muted-foreground mt-0.5">关闭后不再自动导出，仍可手动「立即导出」</div>
          </div>
          <button
            type="button"
            role="switch"
            :aria-checked="exportEnabled"
            aria-label="定时导出开关"
            :disabled="savingConfig === 'rental_export_enabled'"
            @click="toggleExportEnabled"
            :class="[
              'relative w-11 h-6 rounded-full transition-colors shrink-0 focus:outline-none focus:ring-4 focus:ring-brand-500/20',
              exportEnabled ? 'bg-brand-500' : 'bg-muted',
              savingConfig === 'rental_export_enabled' ? 'opacity-60 cursor-not-allowed' : 'cursor-pointer',
            ]"
          >
            <!-- 旋钮 absolute 贴边：inline-block 会被按钮默认居中，关闭态左右各留 12px、
                 开启态右边缘溢出轨道 8px，改用 left-0.5 + translate-x-5 保证两态内边距 2px。 -->
            <span :class="[
              'absolute top-0.5 left-0.5 w-5 h-5 rounded-full bg-white shadow transition-transform',
              exportEnabled ? 'translate-x-5' : 'translate-x-0',
            ]"></span>
          </button>
        </div>

        <div class="flex flex-col sm:flex-row sm:items-center gap-2 sm:gap-3">
          <div class="flex-1 min-w-0">
            <div class="text-sm font-semibold text-foreground">导出间隔（小时）</div>
            <div class="text-xs text-muted-foreground mt-0.5">1–720，默认 24。系统每小时检查一次是否到点</div>
          </div>
          <div class="flex items-center gap-2 sm:w-64 shrink-0">
            <input
              v-model="exportIntervalInput"
              type="number"
              min="1"
              max="720"
              step="1"
              :disabled="savingConfig === 'rental_export_interval_hours'"
              class="input-field !py-2 flex-1 min-w-0"
              @keyup.enter="saveExportConfig('rental_export_interval_hours')"
            />
            <button
              class="btn-brand !px-4 !py-2 whitespace-nowrap"
              :disabled="savingConfig === 'rental_export_interval_hours' || !isIntervalDirty"
              @click="saveExportConfig('rental_export_interval_hours')"
            >
              {{ savingConfig === 'rental_export_interval_hours' ? '保存中…' : '保存' }}
            </button>
          </div>
        </div>

        <div class="flex flex-col sm:flex-row sm:items-center gap-2 sm:gap-3">
          <div class="flex-1 min-w-0">
            <div class="text-sm font-semibold text-foreground">存档保留数量（份）</div>
            <div class="text-xs text-muted-foreground mt-0.5">1–500，默认 30。超出后自动清理最旧的，不影响服务器内的备份</div>
          </div>
          <div class="flex items-center gap-2 sm:w-64 shrink-0">
            <input
              v-model="exportKeepInput"
              type="number"
              min="1"
              max="500"
              step="1"
              :disabled="savingConfig === 'rental_export_keep_count'"
              class="input-field !py-2 flex-1 min-w-0"
              @keyup.enter="saveExportConfig('rental_export_keep_count')"
            />
            <button
              class="btn-brand !px-4 !py-2 whitespace-nowrap"
              :disabled="savingConfig === 'rental_export_keep_count' || !isKeepDirty"
              @click="saveExportConfig('rental_export_keep_count')"
            >
              {{ savingConfig === 'rental_export_keep_count' ? '保存中…' : '保存' }}
            </button>
          </div>
        </div>
      </div>

      <!-- 存档列表 -->
      <div class="flex flex-wrap items-center justify-between gap-3 p-4 sm:p-6 border-b border-border">
        <div class="min-w-0">
          <h3 class="text-sm font-bold text-foreground">导出存档</h3>
          <p class="text-xs sm:text-sm text-muted-foreground mt-0.5">
            共 {{ exportItems.length }} 份 · 新的在前 · 应用只保留最近 {{ exportKeepCount }} 份
          </p>
        </div>
        <div class="flex items-center gap-2">
          <button @click="loadExports" class="btn-ghost !px-4 !py-2">
            <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"/></svg>
            刷新
          </button>
        </div>
      </div>

      <div class="hidden md:flex min-h-9 flex-wrap items-center justify-between gap-2 border-b border-border bg-surface px-3 py-1.5">
        <div class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-muted-foreground">共 {{ exportItems.length }} 份</span>
          <template v-if="exportSelCount > 0">
            <span class="text-xs text-muted-foreground">· 已选 {{ exportSelCount }} 份</span>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px] text-destructive" :disabled="batchRunning" @click="batchDeleteExportsSelected">批量删除</button>
            <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" @click="clearExportSelection">清空</button>
          </template>
        </div>
        <TableColumnSettings
          class="hidden md:inline-flex"
          :columns="exportArchiveColumns"
          :visible="isExportArchiveColumnVisible"
          :toggle="toggleExportArchiveColumn"
          :reset="resetExportArchiveColumns"
          :sticky-action="exportArchiveStickyAction"
          :toggle-sticky-action="toggleExportArchiveStickyAction"
          show-sticky-toggle
        />
      </div>

      <!-- 桌面：表格 -->
      <div class="hidden md:block overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-xs uppercase tracking-wider text-muted-foreground bg-muted/60">
              <th class="w-10 py-3.5 px-3 text-center">
                <SelectionCheckbox label="选择本页全部导出存档" :checked="allExportSelected" :indeterminate="someExportSelected" @change="toggleAllExport" />
              </th>
              <th v-if="isExportArchiveColumnVisible('name')" class="py-3.5 px-6 font-semibold">文件名</th>
              <th v-if="isExportArchiveColumnVisible('size')" class="py-3.5 px-4 font-semibold">大小</th>
              <th v-if="isExportArchiveColumnVisible('created_at')" class="py-3.5 px-4 font-semibold">导出时间</th>
              <th class="py-3.5 px-6 font-semibold text-right" :class="{ 'sticky-action-column': exportArchiveStickyAction }">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="item in exportItems" :key="item.name" class="hover:bg-muted/50 transition-colors" :class="isExportSelected(item.name) ? 'bg-brand-500/[0.06]' : ''">
              <td class="py-3.5 px-3 text-center">
                <SelectionCheckbox :label="`选择导出存档 ${item.name}`" :checked="isExportSelected(item.name)" @change="toggleExport(item.name)" />
              </td>
              <td v-if="isExportArchiveColumnVisible('name')" class="py-3.5 px-6 font-medium text-foreground">
                <div class="flex items-center gap-2.5">
                  <svg class="w-4 h-4 text-brand-500 dark:text-brand-300 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 7v8a4 4 0 008 0V7m-12 0h16M5 3h14a2 2 0 012 2v14a2 2 0 01-2 2H5a2 2 0 01-2-2V5a2 2 0 012-2z"/></svg>
                  <code class="text-xs">{{ item.name }}</code>
                </div>
              </td>
              <td v-if="isExportArchiveColumnVisible('size')" class="py-3.5 px-4 text-muted-foreground whitespace-nowrap">{{ formatSize(item.size) }}</td>
              <td v-if="isExportArchiveColumnVisible('created_at')" class="py-3.5 px-4 text-muted-foreground whitespace-nowrap">{{ formatTime(item.created_at) }}</td>
              <td class="py-3.5 px-6 text-right whitespace-nowrap" :class="{ 'sticky-action-column': exportArchiveStickyAction }">
                <button @click="handleExportDownload(item)" class="text-sm font-medium text-brand-600 dark:text-brand-300 hover:underline mr-4">下载</button>
                <button @click="confirmExportDelete = { show: true, name: item.name }" class="text-sm font-medium text-destructive hover:underline">删除</button>
              </td>
            </tr>
            <tr v-if="exportItems.length === 0">
              <td :colspan="visibleExportArchiveColumns.length + 1" class="py-12 text-center">
                <div class="flex flex-col items-center gap-3 text-muted-foreground">
                  <svg class="w-12 h-12 opacity-40" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="1.5" d="M12 10v6m0 0l-3-3m3 3l3-3m2 8H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z"/></svg>
                  <span class="text-sm">还没有导出存档，点右上角「立即导出」生成第一份</span>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- 手机端批量操作条 -->
      <div v-if="exportSelCount > 0" class="md:hidden flex items-center gap-1.5 border-b border-border bg-surface px-3 py-1.5">
        <span class="text-[11px] text-muted-foreground">已选 {{ exportSelCount }} 份</span>
        <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px] text-destructive" :disabled="batchRunning" @click="batchDeleteExportsSelected">批量删除</button>
        <button type="button" class="btn-ghost !py-1 !px-2 !text-[11px]" @click="clearExportSelection">清空</button>
      </div>

      <!-- 手机端：卡片化（条目独立成卡，容器 p-2 + space-y-1.5，操作内联可见） -->
      <div class="md:hidden p-2 space-y-1.5">
        <div
          v-for="item in exportItems"
          :key="item.name"
          class="rounded-xl border border-border bg-surface/80 px-3 py-2.5 space-y-1.5"
          :class="isExportSelected(item.name) ? 'ring-1 ring-brand-500/40' : ''"
        >
          <div class="flex items-center gap-2">
            <SelectionCheckbox :label="`选择导出存档 ${item.name}`" :checked="isExportSelected(item.name)" @change="toggleExport(item.name)" />
            <svg class="w-4 h-4 text-brand-500 dark:text-brand-300 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 7v8a4 4 0 008 0V7m-12 0h16M5 3h14a2 2 0 012 2v14a2 2 0 01-2 2H5a2 2 0 01-2-2V5a2 2 0 012-2z"/></svg>
            <code class="text-xs text-foreground font-medium min-w-0 flex-1 truncate">{{ item.name }}</code>
          </div>
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs text-muted-foreground whitespace-nowrap">
              {{ formatTime(item.created_at) }} · {{ formatSize(item.size) }}
            </span>
            <span class="flex items-center gap-3 shrink-0">
              <button @click="handleExportDownload(item)" class="text-xs font-medium text-brand-600 dark:text-brand-300 min-h-10 px-1">下载</button>
              <button @click="confirmExportDelete = { show: true, name: item.name }" class="text-xs font-medium text-destructive min-h-10 px-1">删除</button>
            </span>
          </div>
        </div>
        <div v-if="exportItems.length === 0" class="py-10 text-center">
          <div class="flex flex-col items-center gap-3 text-muted-foreground">
            <svg class="w-10 h-10 opacity-40" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="1.5" d="M12 10v6m0 0l-3-3m3 3l3-3m2 8H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z"/></svg>
            <span class="text-sm">还没有导出存档，点上方「立即导出」生成第一份</span>
          </div>
        </div>
      </div>

      <div class="px-4 sm:px-6 py-3 border-t border-border">
        <p class="text-xs text-muted-foreground leading-relaxed">
          下载后请自行保存到<strong class="text-foreground">本机或网盘</strong>——应用只保留最近 {{ exportKeepCount }} 份，超出后会自动清理最旧的。攒下的存档可在换机时用上方的「上传备份」传回来恢复。
        </p>
      </div>
    </div>

    <Toast :message="toastMsg" :type="toastType" />

    <ConfirmDialog
      v-model="confirmFullDelete.show"
      title="删除全盘备份"
      :message="`确定删除全盘备份 ${confirmFullDelete.name} 吗？此操作不可恢复。`"
      confirm-type="danger"
      @confirm="doFullDelete"
    />

    <ConfirmDialog
      v-model="confirmFullRestore.show"
      title="恢复全盘备份"
      :message="`用 ${confirmFullRestore.name} 覆盖当前数据库、attachments 与 contracts？恢复前会自动创建一份全盘快照；飞牛/Docker 会自动重启，桌面版需手动重启，期间请勿操作。`"
      confirm-type="danger"
      confirm-text="确认恢复"
      @confirm="doFullRestore"
    />

    <ConfirmDialog
      v-model="confirmExportDelete.show"
      title="删除导出存档"
      :message="`确定删除导出存档 ${confirmExportDelete.name} 吗？此操作不可恢复。`"
      confirm-type="danger"
      @confirm="doExportDelete"
    />

    <ConfirmDialog
      v-model="confirmDelete.show"
      title="删除备份"
      :message="`确定删除备份 ${confirmDelete.name} 吗？此操作不可恢复。`"
      confirm-type="danger"
      @confirm="doDelete"
    />

    <ConfirmDialog
      v-model="confirmRestore.show"
      title="恢复备份"
      :message="`用 ${confirmRestore.name} 覆盖当前全部数据？恢复前会自动做一次安全备份；恢复后应用将自动重启（约半分钟），期间请勿操作。`"
      confirm-type="danger"
      confirm-text="确认恢复"
      @confirm="doRestore"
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
  </div>
</template>

<script setup lang="ts">
import { ref, computed, nextTick, onMounted } from 'vue'
import { RouterLink } from 'vue-router'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import BatchResultModal from '../components/BatchResultModal.vue'
import SelectionCheckbox from '../components/SelectionCheckbox.vue'
import { useNameSelection } from '../composables/useNameSelection'
import { batchResultOf, useBatchAction } from '../composables/useBatchAction'
import Toast from '../components/Toast.vue'
import TableColumnSettings from '../components/TableColumnSettings.vue'
import request from '../api/request'
import { batchDeleteBackups, listBackups, createBackup, deleteBackup, downloadBackup, restoreBackup, type BackupItem } from '../api/system'
import {
  batchDeleteFullBackups,
  listFullBackups,
  createFullBackup,
  deleteFullBackup,
  downloadFullBackup,
  uploadFullBackup,
  restoreFullBackup,
  getFullBackupSettings,
  updateFullBackupSettings,
  testFullBackupWebdav,
  type FullBackupItem,
  type FullBackupSettings,
} from '../api/fullBackup'
import { updateConfig } from '../api/config'
import { useResizableColumns } from '../composables/useResizableColumns'

const items = ref<BackupItem[]>([])
const backupDir = ref('')
const autoEnabled = ref(false)
const keepCount = ref(7)
const creating = ref(false)
const uploading = ref(false)
const fileInput = ref<HTMLInputElement | null>(null)

const fullBackupColumns = [
  { key: 'name', label: '文件名', defaultWidth: 320, minWidth: 240 },
  { key: 'size', label: '大小', defaultWidth: 110, minWidth: 90 },
  { key: 'file_count', label: '文件数', defaultWidth: 100, minWidth: 80 },
  { key: 'created_at', label: '创建时间', defaultWidth: 190, minWidth: 160 },
  { key: 'operation', label: '操作', defaultWidth: 220, minWidth: 180, hideable: false },
]
const {
  isVisible: isFullBackupColumnVisible,
  toggleColumn: toggleFullBackupColumn,
  resetColumns: resetFullBackupColumns,
  stickyAction: fullBackupStickyAction,
  toggleStickyAction: toggleFullBackupStickyAction,
} = useResizableColumns('admin-full-backups', fullBackupColumns)
const visibleFullBackupColumns = computed(() => fullBackupColumns.filter((column) => column.key === 'operation' || isFullBackupColumnVisible(column.key)))

const backupColumns = [
  { key: 'name', label: '文件名', defaultWidth: 320, minWidth: 240 },
  { key: 'size', label: '大小', defaultWidth: 110, minWidth: 90 },
  { key: 'created_at', label: '创建时间', defaultWidth: 190, minWidth: 160 },
  { key: 'operation', label: '操作', defaultWidth: 280, minWidth: 240, hideable: false },
]
const {
  isVisible: isBackupColumnVisible,
  toggleColumn: toggleBackupColumn,
  resetColumns: resetBackupColumns,
  stickyAction: backupStickyAction,
  toggleStickyAction: toggleBackupStickyAction,
} = useResizableColumns('admin-backups', backupColumns)
const visibleBackupColumns = computed(() => backupColumns.filter((column) => column.key === 'operation' || isBackupColumnVisible(column.key)))

const exportArchiveColumns = [
  { key: 'name', label: '文件名', defaultWidth: 320, minWidth: 240 },
  { key: 'size', label: '大小', defaultWidth: 110, minWidth: 90 },
  { key: 'created_at', label: '导出时间', defaultWidth: 190, minWidth: 160 },
  { key: 'operation', label: '操作', defaultWidth: 160, minWidth: 130, hideable: false },
]
const {
  isVisible: isExportArchiveColumnVisible,
  toggleColumn: toggleExportArchiveColumn,
  resetColumns: resetExportArchiveColumns,
  stickyAction: exportArchiveStickyAction,
  toggleStickyAction: toggleExportArchiveStickyAction,
} = useResizableColumns('admin-export-archives', exportArchiveColumns)
const visibleExportArchiveColumns = computed(() => exportArchiveColumns.filter((column) => column.key === 'operation' || isExportArchiveColumnVisible(column.key)))

// ---------- 全盘备份 ----------

const fullItems = ref<FullBackupItem[]>([])
const fullBackupDir = ref('')
const fullKeepCount = ref(7)
const creatingFull = ref(false)
const uploadingFull = ref(false)
const restoringFull = ref(false)
const fullFileInput = ref<HTMLInputElement | null>(null)
const confirmFullDelete = ref({ show: false, name: '' })
const confirmFullRestore = ref({ show: false, name: '' })

// 自动全盘备份与 WebDAV 异地备份（issue #17）。密码框始终留空表示保持原密码。
const fullSettings = ref<FullBackupSettings & { webdav_password?: string }>({
  auto_enabled: false,
  interval_hours: 24,
  keep_count: 7,
  dir: '',
  default_dir: '',
  effective_dir: '',
  webdav_enabled: false,
  webdav_url: '',
  webdav_user: '',
  webdav_password_set: false,
  webdav_password: '',
})
const savingFullSettings = ref(false)
const testingWebdav = ref(false)
const fullSettingsError = ref('')
const fullSettingsMessage = ref('')

// ---------- 定时导出存档 ----------

const exportItems = ref<ExportArchiveItem[]>([])
const exportEnabled = ref(true)
const exportIntervalHours = ref(24)
const exportKeepCount = ref(30)
const exporting = ref(false)
// 配置输入框的本地草稿：数字输入框允许用户先敲再保存，未保存时按钮保持禁用。
const exportIntervalInput = ref('24')
const exportKeepInput = ref('30')
// 正在保存的配置项 key（空串=无）。用它禁用对应的输入与按钮，并显示「保存中…」。
const savingConfig = ref('')

// 正在发送邮件的备份文件名（空串=空闲）。用它禁用对应行的按钮，
// 避免连点发出多封同样的备份。
const emailing = ref('')

const toastMsg = ref('')
const toastType = ref<'success' | 'error'>('success')
async function toast(message: string, type: 'success' | 'error' = 'success') {
  toastType.value = type
  toastMsg.value = ''
  await nextTick()
  toastMsg.value = message
}

onMounted(() => {
  load()
  loadFull()
  loadFullSettings()
  loadExports()
})

async function loadFullSettings() {
  try {
    const res = await getFullBackupSettings()
    if (res.data?.code === 0 && res.data.data) {
      fullSettings.value = { ...res.data.data, webdav_password: '' }
    }
  } catch (e: any) {
    fullSettingsError.value = e?.response?.data?.message || '读取全盘备份设置失败'
  }
}

async function saveFullBackupSettings() {
  fullSettingsError.value = ''
  fullSettingsMessage.value = ''
  const s = fullSettings.value
  const hours = Number(s.interval_hours)
  if (!Number.isInteger(hours) || hours < 1 || hours > 720) {
    fullSettingsError.value = '备份间隔需在 1–720 小时之间'
    return
  }
  savingFullSettings.value = true
  try {
    const res = await updateFullBackupSettings({
      auto_enabled: !!s.auto_enabled,
      interval_hours: hours,
      dir: s.dir || '',
      webdav_enabled: !!s.webdav_enabled,
      webdav_url: s.webdav_url || '',
      webdav_user: s.webdav_user || '',
      webdav_password: s.webdav_password || '',
    })
    if (res.data?.code === 0 && res.data.data) {
      fullSettings.value = { ...res.data.data, webdav_password: '' }
      fullSettingsMessage.value = s.auto_enabled ? '已保存，到期会自动在后台备份' : '已保存'
      await loadFull()
    } else {
      fullSettingsError.value = res.data?.message || '保存备份设置失败'
    }
  } catch (e: any) {
    fullSettingsError.value = e?.response?.data?.message || '保存备份设置失败'
  } finally {
    savingFullSettings.value = false
  }
}

async function testWebdavConnection() {
  fullSettingsError.value = ''
  fullSettingsMessage.value = ''
  testingWebdav.value = true
  try {
    const s = fullSettings.value
    const res = await testFullBackupWebdav({
      webdav_url: s.webdav_url || '',
      webdav_user: s.webdav_user || '',
      webdav_password: s.webdav_password || '',
    })
    if (res.data?.code === 0) {
      fullSettingsMessage.value = res.data.data?.message || 'WebDAV 连接成功'
    } else {
      fullSettingsError.value = res.data?.message || 'WebDAV 连接失败'
    }
  } catch (e: any) {
    fullSettingsError.value = e?.response?.data?.message || 'WebDAV 连接失败'
  } finally {
    testingWebdav.value = false
  }
}

async function loadFull() {
  try {
    const res = await listFullBackups()
    if (res.data?.code === 0 && res.data.data) {
      fullItems.value = res.data.data.items || []
      fullBackupDir.value = res.data.data.dir || ''
      fullKeepCount.value = res.data.data.keep_count || 7
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '读取全盘备份失败', 'error')
  }
}

async function handleFullCreate() {
  creatingFull.value = true
  try {
    const res = await createFullBackup()
    if (res.data?.code === 0) {
      const missing = res.data.data?.missing_files || 0
      const wdErr = res.data.data?.webdav_error || ''
      const wdOK = res.data.data?.webdav_uploaded
      if (wdErr) {
        await toast(`全盘备份已创建到本地，但上传 WebDAV 失败：${wdErr}`, 'error')
      } else if (wdOK) {
        await toast(missing ? `全盘备份创建成功并已上传 WebDAV，但 ${missing} 个历史附件/合同文件缺失` : '全盘备份创建成功，已上传 WebDAV', missing ? 'error' : 'success')
      } else {
        await toast(missing ? `全盘备份创建成功，但 ${missing} 个历史附件/合同文件缺失，未包含在备份中` : '全盘备份创建成功', missing ? 'error' : 'success')
      }
      await loadFull()
    } else {
      await toast(res.data?.message || '全盘备份失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '全盘备份失败，请稍后重试', 'error')
  } finally {
    creatingFull.value = false
  }
}

async function handleFullUploadFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (!file.name.toLowerCase().endsWith('.zip')) {
    await toast('只支持 .zip 全盘备份文件，请重新选择', 'error')
    return
  }
  if (file.size === 0) {
    await toast('文件是空的，请重新选择', 'error')
    return
  }
  uploadingFull.value = true
  try {
    const res = await uploadFullBackup(file)
    if (res.data?.code === 0) {
      await toast('全盘备份上传成功，点击该行的「恢复」完成恢复', 'success')
      await loadFull()
    } else {
      await toast(res.data?.message || '上传失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '上传失败，请稍后重试', 'error')
  } finally {
    uploadingFull.value = false
  }
}

async function handleFullDownload(item: FullBackupItem) {
  try {
    const res = await downloadFullBackup(item.name)
    const url = window.URL.createObjectURL(res.data)
    const a = document.createElement('a')
    a.href = url
    a.download = item.name
    document.body.appendChild(a)
    a.click()
    a.remove()
    window.setTimeout(() => window.URL.revokeObjectURL(url), 1000)
  } catch {
    await toast('下载失败，请重试', 'error')
  }
}

async function doFullRestore() {
  const name = confirmFullRestore.value.name
  restoringFull.value = true
  try {
    const res = await restoreFullBackup(name)
    if (res.data?.code === 0) {
      const restarting = res.data.data?.restarting
      await toast(restarting
        ? '全盘备份恢复已完成，应用正在重启，请约半分钟后刷新页面'
        : '全盘备份恢复已完成，请手动重启应用后刷新页面', 'success')
    } else {
      await toast(res.data?.message || '恢复失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '恢复失败', 'error')
  } finally {
    restoringFull.value = false
  }
}

async function doFullDelete() {
  const name = confirmFullDelete.value.name
  try {
    const res = await deleteFullBackup(name)
    if (res.data?.code === 0) {
      await toast('全盘备份已删除', 'success')
      await loadFull()
    } else {
      await toast(res.data?.message || '删除失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '删除失败', 'error')
  }
}

// ---------------------------------------------------------------------------
// 定时导出存档
//
// 接口挂在 adminGroup（/api/rental/exports），与框架备份 /api/backups 同一层
// 鉴权。因为 api/rental.ts 由他人统一维护，这里就地用共用的 axios 实例调用，
// 待 api/rental.ts 补上 listExports / createExport / deleteExport /
// downloadExport 后可直接替换（签名见交付说明）。
// ---------------------------------------------------------------------------

interface ExportArchiveItem {
  name: string
  size: number
  created_at: string
}

interface ExportListPayload {
  items: ExportArchiveItem[]
  dir: string
  enabled: boolean
  interval_hours: number
  keep_count: number
}

// 导出配置的实际取值由 /api/rental/exports 一并回带（见 loadExports），
// 写入统一走系统配置接口 PUT /api/configs，与系统配置页同一套语义。

async function loadExports() {
  try {
    const res = await request.get<{ code: number; message: string; data: ExportListPayload }>(
      '/api/rental/exports',
    )
    if (res.data?.code === 0 && res.data.data) {
      const d = res.data.data
      exportItems.value = d.items || []
      exportEnabled.value = !!d.enabled
      exportIntervalHours.value = d.interval_hours
      exportKeepCount.value = d.keep_count
      exportIntervalInput.value = String(d.interval_hours)
      exportKeepInput.value = String(d.keep_count)
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '读取导出存档失败', 'error')
  }
}

const isIntervalDirty = computed(
  () => exportIntervalInput.value !== String(exportIntervalHours.value),
)
const isKeepDirty = computed(() => exportKeepInput.value !== String(exportKeepCount.value))

// 保存导出配置。数字输入框的值先按 min/max 夹一次再提交——后端也会夹，
// 这里先夹是为了让用户立刻看到自己填的生效值，而不是提交完又变回去。
async function saveExportConfig(key: 'rental_export_interval_hours' | 'rental_export_keep_count') {
  const isInterval = key === 'rental_export_interval_hours'
  const max = isInterval ? 720 : 500
  const parsed = Number(isInterval ? exportIntervalInput.value : exportKeepInput.value)
  if (!Number.isFinite(parsed)) {
    await toast('请填写一个整数', 'error')
    return
  }
  const n = Math.min(Math.max(Math.trunc(parsed), 1), max)
  savingConfig.value = key
  try {
    const res = await updateConfig(key, String(n))
    if (res.data?.code === 0) {
      if (isInterval) {
        exportIntervalHours.value = n
        exportIntervalInput.value = String(n)
      } else {
        exportKeepCount.value = n
        exportKeepInput.value = String(n)
      }
      await toast('导出设置已保存', 'success')
    } else {
      await toast(res.data?.message || '保存失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '保存失败，请稍后重试', 'error')
  } finally {
    savingConfig.value = ''
  }
}

// 开关是即时生效的（点了就存），不需要额外的保存按钮。
async function toggleExportEnabled() {
  const next = !exportEnabled.value
  savingConfig.value = 'rental_export_enabled'
  try {
    const res = await updateConfig('rental_export_enabled', String(next))
    if (res.data?.code === 0) {
      exportEnabled.value = next
      await toast(next ? '已开启定时导出' : '已关闭定时导出', 'success')
    } else {
      await toast(res.data?.message || '保存失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '保存失败，请稍后重试', 'error')
  } finally {
    savingConfig.value = ''
  }
}

async function handleExportNow() {
  exporting.value = true
  try {
    const res = await request.post<{ code: number; message: string; data: { name: string; removed: number } }>(
      '/api/rental/exports',
    )
    if (res.data?.code === 0) {
      await toast(`已导出 ${res.data.data.name}，记得下载保存到本机或网盘`, 'success')
      await loadExports()
    } else {
      await toast(res.data?.message || '导出失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '导出失败，请稍后重试', 'error')
  } finally {
    exporting.value = false
  }
}

// 下载存档：取回 blob 后用 object URL 触发浏览器保存（同备份下载的既有做法，
// 导出存档需要 Authorization 头，不能直接开新窗口）。
async function handleExportDownload(item: ExportArchiveItem) {
  try {
    const res = await request.get<Blob>(
      `/api/rental/exports/${encodeURIComponent(item.name)}/download`,
      { responseType: 'blob' },
    )
    const url = window.URL.createObjectURL(new Blob([res.data]))
    const a = document.createElement('a')
    a.href = url
    // 服务端在 Content-Disposition 里给出的名字是 rental_<存档名>；
    // 这里用存档名本身落盘，方便用户日后按名字找回来。
    a.download = item.name
    a.click()
    window.URL.revokeObjectURL(url)
    await toast('已下载，请保存到本机或网盘；应用只保留最近 ' + exportKeepCount.value + ' 份', 'success')
  } catch {
    await toast('下载失败，请重试', 'error')
  }
}

const confirmExportDelete = ref({ show: false, name: '' })

async function doExportDelete() {
  const name = confirmExportDelete.value.name
  try {
    const res = await request.delete<{ code: number; message: string; data: { ok: boolean } }>(
      `/api/rental/exports/${encodeURIComponent(name)}`,
    )
    if (res.data?.code === 0) {
      await toast('导出存档已删除', 'success')
      await loadExports()
    } else {
      await toast(res.data?.message || '删除失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '删除失败', 'error')
  }
}

async function load() {
  try {
    const res = await listBackups()
    if (res.data?.code === 0 && res.data.data) {
      items.value = res.data.data.items || []
      backupDir.value = res.data.data.dir || ''
      autoEnabled.value = !!res.data.data.auto_enabled
      keepCount.value = res.data.data.keep_count || 7
    }
  } catch {}
}

async function handleCreate() {
  creating.value = true
  try {
    const res = await createBackup()
    if (res.data?.code === 0) {
      await toast('备份创建成功', 'success')
      await load()
    } else {
      await toast(res.data?.message || '备份失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '备份失败', 'error')
  } finally {
    creating.value = false
  }
}

// 上传备份走本应用自己的接口（/api/rental/backups/upload，挂在 adminGroup
// 上，见 server/rental/backup_upload.go），因此不复用 api/system.ts 里框架
// backup 包的那组接口，就地用共用的 axios 实例发一次 multipart。
function uploadBackupFile(file: File) {
  const form = new FormData()
  form.append('file', file)
  return request.post<{ code: number; message: string; data: { name: string } }>(
    '/api/rental/backups/upload',
    form,
    { headers: { 'Content-Type': 'multipart/form-data' }, timeout: 120000 },
  )
}

// 上传本机备份文件：服务端校验（.db 后缀 → SQLite 文件头 → 完整性检查 →
// 必须含 users 表）通过后存为一份备份。
//
// 严格两步：上传不碰当前数据，也不自动恢复；真正恢复仍走列表行的「恢复」
// （带确认弹窗与恢复前快照），让管理员上传后还能核对文件。
// 这里的后缀预检只为省一次无谓的往返，**服务端校验才是权威**——文件名完全
// 由客户端控制，绕过前端很容易。
async function handleUploadFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = '' // 允许连续选同一个文件
  if (!file) return
  if (!file.name.toLowerCase().endsWith('.db')) {
    await toast('只支持 .db 备份文件，请重新选择', 'error')
    return
  }
  if (file.size === 0) {
    await toast('文件是空的，请重新选择', 'error')
    return
  }
  uploading.value = true
  try {
    const res = await uploadBackupFile(file)
    if (res.data?.code === 0) {
      await toast('上传成功，点击该行的「恢复」完成恢复', 'success')
      await load()
    } else {
      await toast(res.data?.message || '上传失败', 'error')
    }
  } catch (e: any) {
    // 服务端的 400 提示已经把原因说清（不是数据库备份 / 缺少 users 表 /
    // 文件损坏），原样透出比前端另编一句更有用。
    await toast(e?.response?.data?.message || '上传失败，请稍后重试', 'error')
  } finally {
    uploading.value = false
  }
}

async function handleDownload(item: BackupItem) {
  try {
    const res = await downloadBackup(item.name)
    const url = window.URL.createObjectURL(new Blob([res.data]))
    const a = document.createElement('a')
    a.href = url
    a.download = item.name
    a.click()
    window.URL.revokeObjectURL(url)
  } catch {
    await toast('下载失败，请重试', 'error')
  }
}

// 把这份备份当附件发到当前管理员已绑定的邮箱（Gitee issue IKW41H 需求 8）。
// 接口挂在 adminGroup（/api/rental/backups/:name/email），与框架备份同一层鉴权；
// SMTP 与收件邮箱复用「通知设置」里已配好的那一份，这里不再让用户重复填。
async function handleEmailBackup(item: BackupItem) {
  emailing.value = item.name
  try {
    const res = await request.post<{ code: number; message: string }>(
      `/api/rental/backups/${encodeURIComponent(item.name)}/email`,
    )
    if (res.data?.code === 0) {
      await toast('已发送到你绑定的邮箱，请查收', 'success')
    } else {
      await toast(res.data?.message || '发送失败', 'error')
    }
  } catch (e: any) {
    // 后端把「没配 SMTP / 没绑邮箱 / 附件超限」的中文说明直接放在 message 里。
    await toast(e?.response?.data?.message || '发送失败，请检查邮件服务配置', 'error')
  } finally {
    emailing.value = ''
  }
}

const confirmDelete = ref({ show: false, name: '' })

const confirmRestore = ref({ show: false, name: '' })
const restoring = ref(false)

async function doRestore() {
  const name = confirmRestore.value.name
  restoring.value = true
  try {
    const res = await restoreBackup(name)
    if (res.data?.code === 0) {
      // 服务端完成换库后进程会退出等待自动重启；这里给出明确指引后页面随即失联
      await toast(`已开始恢复，应用正在重启，请约半分钟后刷新页面`, 'success')
    } else {
      await toast(res.data?.message || '恢复失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '恢复失败', 'error')
  } finally {
    restoring.value = false
  }
}

function handleDelete(item: BackupItem) {
  confirmDelete.value = { show: true, name: item.name }
}

async function doDelete() {
  const name = confirmDelete.value.name
  try {
    const res = await deleteBackup(name)
    if (res.data?.code === 0) {
      await toast('备份已删除', 'success')
      await load()
    } else {
      await toast(res.data?.message || '删除失败', 'error')
    }
  } catch (e: any) {
    await toast(e?.response?.data?.message || '删除失败', 'error')
  }
}

// ---------- 批量删除三个备份列表（2026-12-25 用户需求） ----------
// 三个列表的每条记录以文件名唯一标识，勾选状态各自独立；删除走各自的批量接口，
// 逐条返回成功/失败原因（文件不存在、文件名非法、无权限等），弹窗汇总。
const {
  count: fullSelCount,
  allSelected: allFullSelected,
  someSelected: someFullSelected,
  isSelected: isFullSelected,
  toggle: toggleFull,
  toggleAll: toggleAllFull,
  clear: clearFullSelection,
  selectedNames: fullSelectedNames,
} = useNameSelection(computed(() => fullItems.value.map((item) => item.name)))

const {
  count: backupSelCount,
  allSelected: allBackupSelected,
  someSelected: someBackupSelected,
  isSelected: isBackupSelected,
  toggle: toggleBackup,
  toggleAll: toggleAllBackup,
  clear: clearBackupSelection,
  selectedNames: backupSelectedNames,
} = useNameSelection(computed(() => items.value.map((item) => item.name)))

const {
  count: exportSelCount,
  allSelected: allExportSelected,
  someSelected: someExportSelected,
  isSelected: isExportSelected,
  toggle: toggleExport,
  toggleAll: toggleAllExport,
  clear: clearExportSelection,
  selectedNames: exportSelectedNames,
} = useNameSelection(computed(() => exportItems.value.map((item) => item.name)))

const {
  confirm: batchConfirm,
  result: batchResult,
  running: batchRunning,
  execute: runBatch,
  confirmRun: confirmBatch,
} = useBatchAction()

function batchDeleteFull() {
  const names = [...fullSelectedNames.value]
  if (!names.length || batchRunning.value) return
  runBatch({
    title: '批量删除全盘备份结果',
    action: '删除',
    unit: '份',
    confirmTitle: '批量删除全盘备份',
    confirmMessage: `确定删除选中的 ${names.length} 份全盘备份？此操作不可恢复；已不存在或文件名无效的会跳过并在结果里说明原因。`,
    danger: true,
    run: async () => batchResultOf(await batchDeleteFullBackups(names)),
    onDone: async () => {
      clearFullSelection()
      await loadFull()
    },
  })
}

function batchDeleteBackupsSelected() {
  const names = [...backupSelectedNames.value]
  if (!names.length || batchRunning.value) return
  runBatch({
    title: '批量删除数据库备份结果',
    action: '删除',
    unit: '份',
    confirmTitle: '批量删除数据库备份',
    confirmMessage: `确定删除选中的 ${names.length} 份数据库备份？此操作不可恢复；已不存在或文件名无效的会跳过并在结果里说明原因。`,
    danger: true,
    run: async () => batchResultOf(await batchDeleteBackups(names)),
    onDone: async () => {
      clearBackupSelection()
      await load()
    },
  })
}

function batchDeleteExportsSelected() {
  const names = [...exportSelectedNames.value]
  if (!names.length || batchRunning.value) return
  runBatch({
    title: '批量删除导出存档结果',
    action: '删除',
    unit: '份',
    confirmTitle: '批量删除导出存档',
    confirmMessage: `确定删除选中的 ${names.length} 份导出存档？此操作不可恢复；已不存在或文件名无效的会跳过并在结果里说明原因。`,
    danger: true,
    run: async () => batchResultOf(await request.post('/api/rental/exports/batch-delete', { names })),
    onDone: async () => {
      clearExportSelection()
      await loadExports()
    },
  })
}

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(2)} MB`
}

function formatTime(value: string): string {
  const d = new Date(value)
  return isNaN(d.getTime()) ? value : d.toLocaleString('zh-CN', { hour12: false })
}
</script>
