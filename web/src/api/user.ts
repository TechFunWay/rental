import request from './request'

export interface UserProfile {
  id: number
  username: string
  display_name: string
}

export function getProfile() {
  return request.get('/api/user/profile')
}

export function updateProfile(displayName: string) {
  return request.put('/api/user/profile', { display_name: displayName })
}

export function getUsers(page: number, pageSize: number, search?: string) {
  return request.get('/api/users', { params: { page, pageSize, search } })
}

export function updateUser(id: number, data: Record<string, any>) {
  return request.put(`/api/users/${id}`, data)
}

export function deleteUser(id: number) {
  return request.delete(`/api/users/${id}`)
}

export function toggleUserStatus(id: number) {
  return request.put(`/api/users/${id}/status`)
}

export function resetUserPassword(id: number, newPassword: string) {
  return request.put(`/api/users/${id}/password`, { new_password: newPassword })
}

/** 管理员权限项定义（后端 AdminPermList 下发） */
export interface AdminPermDef {
  key: string
  label: string
  desc: string
}

/** 当前账号的管理权限自述 */
export interface MyAdminPerms {
  is_super: boolean
  is_admin: boolean
  perms: string[]
  all: AdminPermDef[]
}

/** 读当前账号的管理权限（前端据此决定后台菜单显隐） */
export function getMyAdminPerms() {
  return request.get("/api/auth/admin-perms")
}

/** 设置/取消超级管理员（仅超管可调） */
export function setUserSuper(id: number, superAdmin: boolean) {
  return request.put(`/api/admins/${id}/super`, { super: superAdmin })
}

/** 给管理员分配细分权限（仅超管可调） */
export function setUserAdminPerms(id: number, perms: string[]) {
  return request.put(`/api/admins/${id}/perms`, { perms })
}
