package user

import (
	"testing"

	"smallgo/server/database"
)

// TestUpgradeLadderPromotesLegacyAdmins 走真实 RunUpgrades，而不是直接调迁移函数：
// 模拟老库已应用到 0.8.2，升级到 0.8.6 后原有 admin 必须自动成为超管，
// 普通 user/tenant 不变；重复启动不能重复执行或改变结果。
func TestUpgradeLadderPromotesLegacyAdmins(t *testing.T) {
	env := setupPermEnv(t)
	oldAdmin := env.makeUser("legacy-admin", RoleAdmin, false, nil)
	disabledAdmin := env.makeUser("legacy-disabled-admin", RoleAdmin, false, nil)
	normal := env.makeUser("legacy-user", RoleUser, false, nil)
	tenant := env.makeUser("legacy-tenant", RoleTenant, false, nil)
	if err := env.db.Model(&database.User{}).Where("id = ?", disabledAdmin.ID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&database.UpgradeRecord{Version: "0.8.2", Name: "老库基线"}).Error; err != nil {
		t.Fatal(err)
	}

	if err := database.RunUpgrades(env.db, "0.8.6", database.Upgrades); err != nil {
		t.Fatalf("升级阶梯执行失败: %v", err)
	}
	check := func(id uint, wantSuper bool) {
		t.Helper()
		var u database.User
		if err := env.db.First(&u, id).Error; err != nil {
			t.Fatal(err)
		}
		if u.IsSuper != wantSuper {
			t.Errorf("用户 %s is_super=%v, want %v", u.Username, u.IsSuper, wantSuper)
		}
	}
	check(oldAdmin.ID, true)
	check(disabledAdmin.ID, true)
	check(normal.ID, false)
	check(tenant.ID, false)

	var before int64
	env.db.Model(&database.UpgradeRecord{}).Where("version = ?", "0.8.3").Count(&before)
	if before != 1 {
		t.Fatalf("0.8.3 迁移应记录一次，实得 %d", before)
	}
	if err := database.RunUpgrades(env.db, "0.8.6", database.Upgrades); err != nil {
		t.Fatalf("重复启动失败: %v", err)
	}
	var after int64
	env.db.Model(&database.UpgradeRecord{}).Where("version = ?", "0.8.3").Count(&after)
	if after != before {
		t.Errorf("重复启动后迁移记录应从 %d 保持 %d，实得 %d", before, before, after)
	}
}

// TestUpgradeLadderPromotesExistingAdmins0915 覆盖已用过新版、但账号仍是普通管理员
// 的存量安装：升级到 0.9.15 时一次性提升，之后新建的普通管理员不受影响。
func TestUpgradeLadderPromotesExistingAdmins0915(t *testing.T) {
	env := setupPermEnv(t)
	existingAdmin := env.makeUser("existing-admin", RoleAdmin, false, []string{AdminPermBackup})
	normal := env.makeUser("existing-user", RoleUser, false, nil)
	if err := env.db.Create(&database.UpgradeRecord{Version: "0.9.14", Name: "旧版基线"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.RunUpgrades(env.db, "0.9.15", database.Upgrades); err != nil {
		t.Fatalf("升级阶梯执行失败: %v", err)
	}
	var admin database.User
	if err := env.db.First(&admin, existingAdmin.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !admin.IsSuper {
		t.Fatal("已有管理员应自动升级为超级管理员")
	}
	var user database.User
	if err := env.db.First(&user, normal.ID).Error; err != nil {
		t.Fatal(err)
	}
	if user.IsSuper || user.Role != RoleUser {
		t.Fatalf("普通用户不应被提升: %#v", user)
	}
	var records int64
	env.db.Model(&database.UpgradeRecord{}).Where("version = ? AND name = ?", "0.9.15", "现有管理员升级为超级管理员").Count(&records)
	if records != 1 {
		t.Fatalf("0.9.15 迁移应记录一次，实得 %d", records)
	}
	if err := database.RunUpgrades(env.db, "0.9.15", database.Upgrades); err != nil {
		t.Fatalf("重复启动失败: %v", err)
	}
	env.db.Model(&database.UpgradeRecord{}).Where("version = ? AND name = ?", "0.9.15", "现有管理员升级为超级管理员").Count(&records)
	if records != 1 {
		t.Fatalf("重复启动后迁移记录应保持一次，实得 %d", records)
	}
}

// TestFirstUserCannotRegisterAsTenant 空实例首个账号必须是超管，不能注册成租户。
func TestFirstUserCannotRegisterAsTenant(t *testing.T) {
	env := setupPermEnv(t)
	_, err := RegisterWithRole(env.db, "first-tenant", "Passw0rd!23", "", RoleTenant, "secret")
	if err == nil {
		t.Fatal("空实例首个租户注册应被拒绝")
	}
	var n int64
	env.db.Model(&database.User{}).Count(&n)
	if n != 0 {
		t.Errorf("拒绝后不应留下用户，实得 %d", n)
	}
}
