// admin_perm_test.go — 超级管理员与管理员细分权限（2026-12-03 用户需求）。
//
// 用户原话：「第一次注册的用户为超级管理员，后面还可以添加管理员或者把普通用户
// 设置为管理员，可以给管理员授权不同的权限，对于现有的管理员，升级的时候要自动
// 升级为超级管理员」。
//
// 这里考六件事：
//  1. 第一个注册的用户自动是超管，后续注册的普通用户不是；
//  2. 超管能把普通用户提为管理员，管理员能进用户管理（有权限时）；
//  3. 没授权的管理员进不去对应接口（403）；
//  4. 普通管理员不能授管理员身份、不能动超管账号；
//  5. 不能取消最后一个超管、不能取消自己；
//  6. 升级迁移把老 admin 全部置为超管。
package user

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/database"
	"smallgo/server/sysconfig"
)

// permEnv 一套最小测试环境：内存库 + 几个账号。
type permEnv struct {
	t  *testing.T
	db *gorm.DB
}

func setupPermEnv(t *testing.T) *permEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := database.InitDB(dir + "/perm.db")
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	if err := database.AutoMigrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	return &permEnv{t: t, db: db}
}

// makeUser 直接建一个账号（不走注册流程，便于造各种角色）。
func (e *permEnv) makeUser(name, role string, isSuper bool, perms []string) *database.User {
	e.t.Helper()
	u := database.User{
		Username: name, Password: "x", Role: role, Status: 1,
		IsSuper: isSuper, AdminPerms: perms,
	}
	if err := e.db.Create(&u).Error; err != nil {
		e.t.Fatalf("create user %s: %v", name, err)
	}
	return &u
}

// TestFirstRegisteredUserIsSuper 第一个注册的用户是超管，后面注册的不是。
func TestFirstRegisteredUserIsSuper(t *testing.T) {
	env := setupPermEnv(t)

	first, err := RegisterWithRole(env.db, "first", "Passw0rd!23", "", "", "secret")
	if err != nil {
		t.Fatalf("注册首个用户: %v", err)
	}
	uid := anyToUint(first["user"].(map[string]interface{})["id"])
	var u1 database.User
	env.db.First(&u1, uid)
	if u1.Role != RoleAdmin || !u1.IsSuper {
		t.Errorf("首个用户应为超级管理员，实得 role=%s is_super=%v", u1.Role, u1.IsSuper)
	}

	// 允许注册后，第二个用户是普通 user，不是超管。
	if err := sysconfig.UpdateConfig(env.db, "allow_register", "true", 0); err != nil {
		t.Fatalf("开启注册: %v", err)
	}
	second, err := RegisterWithRole(env.db, "second", "Passw0rd!23", "13800000099", "", "secret")
	if err != nil {
		t.Fatalf("注册第二个用户: %v", err)
	}
	uid2 := anyToUint(second["user"].(map[string]interface{})["id"])
	var u2 database.User
	env.db.First(&u2, uid2)
	if u2.Role == RoleAdmin || u2.IsSuper {
		t.Errorf("第二个用户应为普通用户，实得 role=%s is_super=%v", u2.Role, u2.IsSuper)
	}
}

// TestFirstRegisteredTenantRejected 空实例的第一个账号不能注册成租户，
// 否则系统会没有任何超级管理员能完成初始化。
func TestFirstRegisteredTenantRejected(t *testing.T) {
	env := setupPermEnv(t)
	if _, err := RegisterWithRole(env.db, "tenant-first", "Passw0rd!23", "", RoleTenant, "secret"); !errors.Is(err, ErrFirstUserMustAdmin) {
		t.Fatalf("首个租户注册应返回 ErrFirstUserMustAdmin，实得 %v", err)
	}
	var count int64
	env.db.Model(&database.User{}).Count(&count)
	if count != 0 {
		t.Fatalf("被拒绝的注册不能留下账号，实得 %d 条", count)
	}
	// 随后用正常角色注册，仍然能得到超级管理员。
	if _, err := RegisterWithRole(env.db, "admin-first", "Passw0rd!23", "", "", "secret"); err != nil {
		t.Fatalf("正常首个注册应成功: %v", err)
	}
	var u database.User
	if err := env.db.Where("username = ?", "admin-first").First(&u).Error; err != nil {
		t.Fatal(err)
	}
	if u.Role != RoleAdmin || !u.IsSuper {
		t.Fatalf("首个正常账号应为超级管理员，实得 role=%s super=%v", u.Role, u.IsSuper)
	}
}

// TestHasAdminPerm 权限判定：超管恒有，管理员看列表，非管理员恒无。
func TestHasAdminPerm(t *testing.T) {
	super := &database.User{Role: RoleAdmin, IsSuper: true}
	if !HasAdminPerm(super, AdminPermUsers) {
		t.Error("超管应拥有全部权限")
	}
	admin := &database.User{Role: RoleAdmin, AdminPerms: []string{AdminPermBackup}}
	if !HasAdminPerm(admin, AdminPermBackup) {
		t.Error("有 backup 权限的管理员应通过")
	}
	if HasAdminPerm(admin, AdminPermUsers) {
		t.Error("没勾 users 权限的管理员不该通过")
	}
	normal := &database.User{Role: RoleUser}
	if HasAdminPerm(normal, AdminPermUsers) {
		t.Error("普通用户不该有任何管理权限")
	}
}

// TestNormalizeAdminPerms 权限清洗：去重、丢弃未知项、按定义顺序排列。
func TestNormalizeAdminPerms(t *testing.T) {
	got := normalizeAdminPerms([]string{"backup", "users", "backup", "unknown", "  ", "audit"})
	want := []string{AdminPermUsers, AdminPermBackup, AdminPermAudit}
	if len(got) != len(want) {
		t.Fatalf("清洗后应为 %v，实得 %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 项应为 %s，实得 %s（顺序须按定义）", i, want[i], got[i])
		}
	}
}

// TestUpgradeAdminToSuper 升级迁移：老 admin（is_super=false）全部变超管。
func TestUpgradeAdminToSuper(t *testing.T) {
	env := setupPermEnv(t)
	// 模拟老库：两个 admin 都没有 is_super 标记。
	env.makeUser("old-admin-1", RoleAdmin, false, nil)
	env.makeUser("old-admin-2", RoleAdmin, false, nil)
	env.makeUser("normal", RoleUser, false, nil)

	if err := upgradeAdminToSuper(env.db); err != nil {
		t.Fatalf("升级迁移: %v", err)
	}

	var supers int64
	env.db.Model(&database.User{}).Where("is_super = ?", true).Count(&supers)
	if supers != 2 {
		t.Errorf("两个老 admin 都应升为超管，实得 %d", supers)
	}
	// 普通用户不受影响。
	var n database.User
	env.db.Where("username = ?", "normal").First(&n)
	if n.IsSuper {
		t.Error("普通用户不该被升为超管")
	}
	// 幂等：再跑一次结果不变。
	if err := upgradeAdminToSuper(env.db); err != nil {
		t.Fatalf("重复执行: %v", err)
	}
	env.db.Model(&database.User{}).Where("is_super = ?", true).Count(&supers)
	if supers != 2 {
		t.Errorf("重复执行后仍应是 2 个超管，实得 %d", supers)
	}
}

// TestCountSuperAdmins 超管计数（最后一个超管保护依赖它）。
func TestCountSuperAdmins(t *testing.T) {
	env := setupPermEnv(t)
	env.makeUser("s1", RoleAdmin, true, nil)
	env.makeUser("s2", RoleAdmin, true, nil)
	env.makeUser("a1", RoleAdmin, false, []string{AdminPermUsers})

	n, err := countSuperAdmins(env.db)
	if err != nil {
		t.Fatalf("计数: %v", err)
	}
	if n != 2 {
		t.Errorf("超管数应为 2，实得 %d", n)
	}
}

// TestLastActiveSuperProtected 最后一个仍启用的超级管理员不能被降级、停用或删除，
// 即使系统里还存在普通管理员也不行——普通管理员没有授权能力。
func TestLastActiveSuperProtected(t *testing.T) {
	env := setupPermEnv(t)
	super := env.makeUser("only-super", RoleAdmin, true, nil)
	env.makeUser("ordinary-admin", RoleAdmin, false, []string{AdminPermUsers})

	userRole := RoleUser
	if err := UpdateUser(env.db, super.ID, &userRole, nil); !errors.Is(err, ErrLastSuper) {
		t.Errorf("降级最后一个超管应返回 ErrLastSuper，实得 %v", err)
	}
	if err := ToggleUserStatus(env.db, super.ID); !errors.Is(err, ErrLastSuper) {
		t.Errorf("停用最后一个超管应返回 ErrLastSuper，实得 %v", err)
	}
	if err := DeleteUser(env.db, super.ID); !errors.Is(err, ErrLastSuper) {
		t.Errorf("删除最后一个超管应返回 ErrLastSuper，实得 %v", err)
	}
	var got database.User
	env.db.First(&got, super.ID)
	if got.Role != RoleAdmin || !got.IsSuper || got.Status != 1 {
		t.Fatalf("最后一个超管应保持原状，实得 %+v", got)
	}
}

// TestRoleDowngradeClearsAdminState 角色降级必须同步清理超管标识与权限，
// 避免留下 role=user 但 is_super=true 的脏账号。
func TestRoleDowngradeClearsAdminState(t *testing.T) {
	env := setupPermEnv(t)
	target := env.makeUser("demote-me", RoleAdmin, true, []string{AdminPermUsers, AdminPermBackup})
	env.makeUser("other-super", RoleAdmin, true, nil) // 允许降级 target

	userRole := RoleUser
	if err := UpdateUser(env.db, target.ID, &userRole, nil); err != nil {
		t.Fatalf("降级: %v", err)
	}
	var got database.User
	env.db.First(&got, target.ID)
	if got.Role != RoleUser || got.IsSuper || len(got.AdminPerms) != 0 {
		t.Fatalf("降级后应清空超管与权限，实得 role=%s super=%v perms=%v", got.Role, got.IsSuper, got.AdminPerms)
	}
}

// TestCountActiveSuperAdmins 只统计仍启用的超管；已停用超管不能承担授权职责。
func TestCountActiveSuperAdmins(t *testing.T) {
	env := setupPermEnv(t)
	env.makeUser("active-super", RoleAdmin, true, nil)
	disabled := env.makeUser("disabled-super", RoleAdmin, true, nil)
	env.db.Model(&database.User{}).Where("id = ?", disabled.ID).Update("status", 0)

	n, err := countActiveSuperAdmins(env.db)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("active super 应为 1，实得 %d", n)
	}
}

// TestAdminPermListShape 权限清单必须齐全且带中文标签（前端直接渲染）。
func TestAdminPermListShape(t *testing.T) {
	list := AdminPermList()
	if len(list) != 6 {
		t.Fatalf("应有 6 个可授权权限项，实得 %d", len(list))
	}
	for _, d := range list {
		if d.Key == "" || d.Label == "" || d.Desc == "" {
			t.Errorf("权限项字段不完整: %#v", d)
		}
		if !validAdminPerm(d.Key) {
			t.Errorf("清单里的 %s 应被 validAdminPerm 认可", d.Key)
		}
	}
}

// TestMyAdminPermsReturnsEmptyArray 零权限管理员的 perms 必须返回 [] 而不是 null，
// 否则前端 includes 判定会直接抛异常。
func TestMyAdminPermsReturnsEmptyArray(t *testing.T) {
	env := setupPermEnv(t)
	admin := env.makeUser("empty-perms", RoleAdmin, false, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/perms", func(c *gin.Context) {
		c.Set("userID", admin.ID)
		c.Set("role", admin.Role)
		c.Next()
	}, handleMyAdminPerms(env.db))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/perms", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("权限自述 = %d, want 200", w.Code)
	}
	var body struct {
		Data struct {
			Perms []string `json:"perms"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.Perms == nil {
		t.Fatalf("perms 应为空数组 []，实得 null: %s", w.Body.String())
	}
}

// 下面用 httptest 验证中间件的实际放行行为。

// newPermRouter 起一个只挂权限中间件的测试路由。
func newPermRouter(db *gorm.DB, u *database.User, perm string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/probe", func(c *gin.Context) {
		c.Set("userID", u.ID)
		c.Set("role", u.Role)
		c.Next()
	}, RequireAdminPerm(db, perm), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	return r
}

// TestRequireAdminPermMiddleware 中间件：超管恒过、有权限的管理员过、其余 403。
func TestRequireAdminPermMiddleware(t *testing.T) {
	env := setupPermEnv(t)
	super := env.makeUser("m-super", RoleAdmin, true, nil)
	adminYes := env.makeUser("m-yes", RoleAdmin, false, []string{AdminPermUsers})
	adminNo := env.makeUser("m-no", RoleAdmin, false, []string{AdminPermBackup})
	normal := env.makeUser("m-user", RoleUser, false, nil)

	cases := []struct {
		name string
		u    *database.User
		want int
	}{
		{"超管", super, http.StatusOK},
		{"有权限管理员", adminYes, http.StatusOK},
		{"无该权限管理员", adminNo, http.StatusForbidden},
		{"普通用户", normal, http.StatusForbidden},
	}
	for _, c := range cases {
		r := newPermRouter(env.db, c.u, AdminPermUsers)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/probe", nil)
		r.ServeHTTP(w, req)
		if w.Code != c.want {
			t.Errorf("%s: 期望 %d，实得 %d（%s）", c.name, c.want, w.Code, w.Body.String())
		}
	}
}

// TestRequireSuperAdminMiddleware 超管中间件：只有超管能过。
func TestRequireSuperAdminMiddleware(t *testing.T) {
	env := setupPermEnv(t)
	super := env.makeUser("s-super", RoleAdmin, true, nil)
	admin := env.makeUser("s-admin", RoleAdmin, false, []string{AdminPermUsers})

	for _, c := range []struct {
		name string
		u    *database.User
		want int
	}{
		{"超管", super, http.StatusOK},
		{"普通管理员", admin, http.StatusForbidden},
	} {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		uu := c.u
		r.GET("/probe", func(ctx *gin.Context) {
			ctx.Set("userID", uu.ID)
			ctx.Set("role", uu.Role)
			ctx.Next()
		}, RequireSuperAdmin(env.db), func(ctx *gin.Context) {
			ctx.JSON(http.StatusOK, gin.H{"ok": true})
		})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/probe", nil)
		r.ServeHTTP(w, req)
		if w.Code != c.want {
			t.Errorf("%s: 期望 %d，实得 %d", c.name, c.want, w.Code)
		}
	}
}

// anyToUint 服务层直接返回的 id 是 uint，走 JSON 回来才是 float64，两种都认。
func anyToUint(v interface{}) uint {
	switch n := v.(type) {
	case uint:
		return n
	case uint64:
		return uint(n)
	case int:
		return uint(n)
	case float64:
		return uint(n)
	default:
		return 0
	}
}

func TestAuthPayloadsIncludeSuperFlag(t *testing.T) {
	env := setupPermEnv(t)
	superAdmin := env.makeUser("payload-super", RoleAdmin, true, nil)
	ordinaryAdmin := env.makeUser("payload-admin", RoleAdmin, false, []string{AdminPermBackup})
	for _, tc := range []struct {
		id   uint
		want bool
	}{{superAdmin.ID, true}, {ordinaryAdmin.ID, false}} {
		checked := CheckAuth(env.db, tc.id, "true")
		user, ok := checked["user"].(map[string]interface{})
		if !ok || user["is_super"] != tc.want {
			t.Fatalf("CheckAuth user=%#v, want is_super=%v", user, tc.want)
		}
		current, err := GetCurrentUser(env.db, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if current["is_super"] != tc.want {
			t.Fatalf("GetCurrentUser user=%#v, want is_super=%v", current, tc.want)
		}
	}
}
