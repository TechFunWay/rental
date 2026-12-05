package user

// admin_perm_guard.go — 普通管理员不得操作超级管理员（2026-12-03 用户需求）。
//
// 用户原话：「管理员不能设置超级管理员权限，不能编辑删除超级管理员」。
//
// 权限模型里超管是「管人的那个」，管理员是被管的对象。如果管理员能反过来编辑、
// 停用、删除、重置密码超管，整套分级就形同虚设——管理员可以先把超管停用，
// 再自己上位。所以凡是「以某个用户为操作对象」的管理动作，都要先过这道闸。
//
// 统一在这里判定，避免每个 handler 各写一遍漏掉某个入口（删除、启停、重置密码、
// 改角色四条路径都要挡）。

import (
	"gorm.io/gorm"

	"smallgo/server/database"
)

// guardSuperTarget 非超管操作超管账号时返回错误说明，可以放行时返回 nil。
//
// 只挡「普通管理员 → 超管」这一个方向；超管操作超管（含自己）不受限，
// 「超管不能删除/停用自己」由各自的既有规则另行约束。
func guardSuperTarget(db *gorm.DB, actor *database.User, targetID uint) error {
	if actor == nil || IsSuperAdmin(actor) {
		return nil // 超管不受此闸限制
	}
	var target database.User
	if err := db.Select("id", "role", "is_super").First(&target, targetID).Error; err != nil {
		return nil // 目标不存在交给调用方按原有路径报 404
	}
	if target.Role == RoleAdmin && target.IsSuper {
		return ErrCannotTouchSuper
	}
	return nil
}
