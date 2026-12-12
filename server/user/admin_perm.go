package user

// admin_perm.go — 超级管理员与管理员细分权限（2026-12-03 用户需求）。
//
// 用户原话：「第一次注册的用户为超级管理员，后面还可以添加管理员或者把普通用户
// 设置为管理员，可以给管理员授权不同的权限，对于现有的管理员，升级的时候要自动
// 升级为超级管理员」。
//
// 两级模型：
//   - 超级管理员（IsSuper=true）：拥有全部管理权限，且是唯一能「授予/收回管理员」
//     的角色。第一个注册用户自动成为超管；升级时老 admin 全部自动变超管。
//   - 管理员（Role=admin, IsSuper=false）：能做哪些管理操作由 AdminPerms 决定。
//
// 权限项刻意按「管理后台的页面」切分，而不是按接口切分：房东理解的是「能不能进
// 用户管理/系统配置/备份」，不是「能不能调某个 REST 接口」。

import (
	"sort"
	"strings"

	"gorm.io/gorm"

	"smallgo/server/database"
)

// 管理员权限项 key（存进 User.AdminPerms）。
const (
	// AdminPermUsers 用户管理：查看用户列表、启用停用、重置密码、删除账号。
	AdminPermUsers = "users"
	// AdminPermConfigs 系统配置：站点设置、访问控制、备份策略等系统级配置。
	AdminPermConfigs = "configs"
	// AdminPermBackup 备份管理：创建/下载/删除备份，以及从备份恢复。
	AdminPermBackup = "backup"
	// AdminPermAudit 操作日志：浏览与导出操作日志。
	AdminPermAudit = "audit"
	// AdminPermUpdate 系统更新：检查更新与一键自更新。
	AdminPermUpdate = "update"
	// AdminPermUpgrade 升级历史：查看已执行的数据迁移记录。
	AdminPermUpgrade = "upgrade"
)

// adminPermDefs 全部可授权的管理权限（顺序即前端展示顺序）。
// Label/Desc 直接给前端用，避免前后端各写一份中文。
type adminPermDef struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Desc  string `json:"desc"`
}

var adminPermDefs = []adminPermDef{
	{AdminPermUsers, "用户管理", "查看用户列表、启用停用账号、重置密码、删除账号"},
	{AdminPermConfigs, "系统配置", "修改站点设置、访问控制、备份策略等系统级配置"},
	{AdminPermBackup, "备份管理", "创建、下载、删除备份，以及从备份恢复数据"},
	{AdminPermAudit, "操作日志", "浏览与导出系统操作日志"},
	{AdminPermUpdate, "系统更新", "检查新版本与一键自更新"},
	{AdminPermUpgrade, "升级历史", "查看已执行的数据迁移记录"},
}

// AdminPermList 返回全部可授权权限项（前端渲染勾选框用）。
func AdminPermList() []adminPermDef {
	out := make([]adminPermDef, len(adminPermDefs))
	copy(out, adminPermDefs)
	return out
}

// validAdminPerm 该 key 是否为已知权限项。
func validAdminPerm(key string) bool {
	for _, d := range adminPermDefs {
		if d.Key == key {
			return true
		}
	}
	return false
}

// normalizeAdminPerms 清洗权限列表：去空、去重、丢弃未知项、按定义顺序排序。
// 排序是为了让存储值稳定（同一组权限永远得到同一个 JSON），便于比对与审计。
func normalizeAdminPerms(perms []string) []string {
	seen := map[string]bool{}
	for _, p := range perms {
		p = strings.TrimSpace(p)
		if p == "" || !validAdminPerm(p) || seen[p] {
			continue
		}
		seen[p] = true
	}
	out := make([]string, 0, len(seen))
	for _, d := range adminPermDefs {
		if seen[d.Key] {
			out = append(out, d.Key)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return false }) // 保持定义顺序
	return out
}

// IsSuperAdmin 该用户是否超级管理员。
func IsSuperAdmin(u *database.User) bool {
	return u != nil && u.Role == RoleAdmin && u.IsSuper
}

// HasAdminPerm 用户是否拥有某项管理权限。超管恒 true；非管理员恒 false。
func HasAdminPerm(u *database.User, perm string) bool {
	if u == nil || u.Role != RoleAdmin {
		return false
	}
	if u.IsSuper {
		return true
	}
	for _, p := range u.AdminPerms {
		if p == perm {
			return true
		}
	}
	return false
}

// upgradeAdminToSuper 升级迁移：把老库里所有 Role=admin 的账号置为超管。
//
// 为什么必须做（2026-12-03 用户明确）：「对于现有的管理员，升级的时候要自动
// 升级为超级管理员」。改造前 admin 就是最高权限，升级后若不给 IsSuper，这些
// 老账号会突然变成「零权限管理员」，连用户管理都进不去——等于升级即失去后台。
//
// 幂等：只更新 role=admin AND is_super=0 的行，重复执行无副作用。
func upgradeAdminToSuper(db *gorm.DB) error {
	return db.Model(&database.User{}).
		Where("role = ? AND (is_super = ? OR is_super IS NULL)", RoleAdmin, false).
		Update("is_super", true).Error
}

// countSuperAdmins 当前超管数量（用于「最后一个超管不许降级」的保护）。
func countSuperAdmins(db *gorm.DB) (int64, error) {
	var n int64
	err := db.Model(&database.User{}).Where("role = ? AND is_super = ?", RoleAdmin, true).Count(&n).Error
	return n, err
}

// countActiveSuperAdmins 当前仍启用的超级管理员数量。最后一个超管保护、
// 取消超管身份都以这个口径为准：已停用的超管不能继续承担授权职责。
func countActiveSuperAdmins(db *gorm.DB) (int64, error) {
	var n int64
	err := db.Model(&database.User{}).
		Where("role = ? AND is_super = ? AND status = ?", RoleAdmin, true, 1).
		Count(&n).Error
	return n, err
}

// 0.10.1：超级管理员唯一（2026-12-12 用户要求「超级管理员只能一个」）。
// 历史数据里可能已存在多个超管（早期允许同时提升），这里收敛为「保留最早的那个
// 启用超管，其余降为普通管理员并清空细分权限」，幂等且只跑一次。
func init() {
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.10.1",
		Name:    "user_single_super_admin",
		Upgrade: func(db *gorm.DB) error {
			var supers []database.User
			if err := db.Where("is_super = ?", true).Order("id ASC").Find(&supers).Error; err != nil {
				return err
			}
			if len(supers) <= 1 {
				return nil
			}
			// 保留 id 最小的那个（通常是首位管理员/所有者），其余降级。
			keep := supers[0].ID
			return db.Model(&database.User{}).
				Where("id <> ? AND is_super = ?", keep, true).
				Updates(map[string]interface{}{"is_super": false, "admin_perms": "[]"}).Error
		},
	})
}
