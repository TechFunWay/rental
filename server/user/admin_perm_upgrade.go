package user

// admin_perm_upgrade.go — 老管理员升级为超级管理员的迁移（2026-12-03 用户需求）。
//
// 用户原话：「对于现有的管理员，升级的时候要自动升级为超级管理员」。
//
// 为什么必须做：改造前 Role=admin 就是最高权限，没有任何细分。引入两级模型后，
// 若不给老账号打 IsSuper 标记，它们会变成「零权限管理员」——连用户管理都进不去，
// 等于一升级就失去后台。
//
// 版本号取 0.8.3（本次改造所在版本）：升级阶梯按版本比较，低于该版本的库会执行；
// 已经跑过的不再重复（但函数本身幂等，重复执行也只是把 is_super 置 true）。

import (
	"gorm.io/gorm"

	"smallgo/server/database"
)

func init() {
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.8.3",
		Name:    "老管理员升级为超级管理员",
		Upgrade: func(db *gorm.DB) error {
			return upgradeAdminToSuper(db)
		},
	})
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.9.15",
		Name:    "现有管理员升级为超级管理员",
		Upgrade: func(db *gorm.DB) error {
			return upgradeAdminToSuper(db)
		},
	})
}
