import request from './request'

export interface FullBackupItem {
  name: string
  size: number
  created_at: string
  format_version: number
  app_version: string
  file_count: number
  missing_files?: number
  reason?: string
  manifest_valid: boolean
  recoverable?: boolean
  validation_error?: string
  valid: boolean
}

export interface FullBackupList {
  items: FullBackupItem[]
  dir: string
  keep_count: number
}

/** 全盘备份设置（issue #17：自动计划 / 存储目录 / WebDAV 异地备份） */
export interface FullBackupSettings {
  auto_enabled: boolean
  interval_hours: number
  keep_count: number
  dir: string
  default_dir: string
  effective_dir: string
  webdav_enabled: boolean
  webdav_url: string
  webdav_user: string
  webdav_password_set: boolean
}

export interface FullBackupSettingsPayload {
  auto_enabled: boolean
  interval_hours: number
  dir: string
  webdav_enabled: boolean
  webdav_url: string
  webdav_user: string
  webdav_password?: string
  clear_webdav_password?: boolean
}

const largeFileTimeout = 30 * 60 * 1000

export function listFullBackups() {
  return request.get<{ code: number; message: string; data: FullBackupList }>(
    '/api/rental/backups/full',
    { timeout: largeFileTimeout },
  )
}

export function createFullBackup() {
  return request.post<{ code: number; message: string; data: { name: string; missing_files?: number; webdav_uploaded?: boolean; webdav_error?: string } }>(
    '/api/rental/backups/full',
    undefined,
    { timeout: largeFileTimeout },
  )
}

export function getFullBackupSettings() {
  return request.get<{ code: number; message: string; data: FullBackupSettings }>(
    '/api/rental/backups/full/settings',
  )
}

export function updateFullBackupSettings(payload: FullBackupSettingsPayload) {
  return request.put<{ code: number; message: string; data: FullBackupSettings }>(
    '/api/rental/backups/full/settings',
    payload,
  )
}

export function testFullBackupWebdav(payload: { webdav_url?: string; webdav_user?: string; webdav_password?: string }) {
  return request.post<{ code: number; message: string; data: { ok: boolean; message: string } }>(
    '/api/rental/backups/full/webdav/test',
    payload,
    { timeout: 60000 },
  )
}

export function deleteFullBackup(name: string) {
  return request.delete<{ code: number; message: string; data: { ok: boolean } }>(
    `/api/rental/backups/full/${encodeURIComponent(name)}`,
  )
}

/** 批量删除全盘备份（2026-12-25）：逐个删除并返回失败明细。 */
export function batchDeleteFullBackups(names: string[]) {
  return request.post<{
    code: number
    message: string
    data: { total: number; success: number; failed: { id: number; name: string; reason: string }[] }
  }>('/api/rental/backups/full/batch-delete', { names })
}

export function downloadFullBackup(name: string) {
  return request.get<Blob>(
    `/api/rental/backups/full/${encodeURIComponent(name)}/download`,
    { responseType: 'blob', timeout: largeFileTimeout },
  )
}

export function uploadFullBackup(file: File) {
  const form = new FormData()
  form.append('file', file)
  return request.post<{ code: number; message: string; data: { name: string } }>(
    '/api/rental/backups/full/upload',
    form,
    { headers: { 'Content-Type': 'multipart/form-data' }, timeout: largeFileTimeout },
  )
}

export function restoreFullBackup(name: string) {
  return request.post<{
    code: number
    message: string
    data: { ok: boolean; pre_backup: string; restarting?: boolean }
  }>(
    `/api/rental/backups/full/${encodeURIComponent(name)}/restore`,
    undefined,
    { timeout: largeFileTimeout },
  )
}
