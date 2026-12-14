package user

// admin_perm_guard_test.go — 普通管理员不得操作超管（2026-12-03 用户需求）。
//
// 用户原话：「管理员不能设置超级管理员权限，不能编辑删除超级管理员」。
//
// 这里逐条钉死四条路径：编辑（改角色/状态）、启停、重置密码、删除。
// 任何一条漏挡，管理员都能借此接管超管账号。

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"smallgo/server/database"
)

// TestGuardSuperTarget 统一闸：普通管理员 → 超管 被挡，其余放行。
func TestGuardSuperTarget(t *testing.T) {
	env := setupPermEnv(t)
	super := env.makeUser("g-super", RoleAdmin, true, nil)
	admin := env.makeUser("g-admin", RoleAdmin, false, []string{AdminPermUsers})
	normal := env.makeUser("g-user", RoleUser, false, nil)

	// 普通管理员操作超管：必须被挡。
	if err := guardSuperTarget(env.db, admin, super.ID); err == nil {
		t.Error("普通管理员操作超管应被拒绝")
	}
	// 超管操作超管：放行（超管管超管是允许的）。
	if err := guardSuperTarget(env.db, super, super.ID); err != nil {
		t.Errorf("超管操作超管应放行，实得 %v", err)
	}
	// 普通管理员操作普通用户：放行。
	if err := guardSuperTarget(env.db, admin, normal.ID); err != nil {
		t.Errorf("管理员操作普通用户应放行，实得 %v", err)
	}
	// 目标不存在：放行（交给调用方按原有路径报 404）。
	if err := guardSuperTarget(env.db, admin, 99999); err != nil {
		t.Errorf("目标不存在应放行，实得 %v", err)
	}
}

// TestGuardBlocksAllFourPaths 四条管理路径都要被同一个闸挡住。
//
// 用真实路由 + 中间件跑一遍，确保 handler 里确实调了 guardSuperTarget，
// 而不是只测函数本身（漏改某个 handler 是这类需求最常见的错）。
func TestGuardBlocksAllFourPaths(t *testing.T) {
	env := setupPermEnv(t)
	super := env.makeUser("p-super", RoleAdmin, true, nil)
	admin := env.makeUser("p-admin", RoleAdmin, false, []string{AdminPermUsers})

	// 造一个「以 admin 身份访问」的路由，复用生产 handler。
	newRouter := func(actor *database.User) *gin.Engine {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("userID", actor.ID)
			c.Set("role", actor.Role)
			c.Next()
		})
		r.PUT("/users/:id", handleUpdateUser(env.db))
		r.DELETE("/users/:id", handleDeleteUser(env.db))
		r.PUT("/users/:id/status", handleToggleStatus(env.db))
		r.PUT("/users/:id/password", handleResetPassword(env.db))
		return r
	}

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"编辑角色", http.MethodPut, "/users/%d", `{"role":"user"}`},
		{"停用", http.MethodPut, "/users/%d/status", `{}`},
		{"重置密码", http.MethodPut, "/users/%d/password", `{"new_password":"Passw0rd!23"}`},
		{"删除", http.MethodDelete, "/users/%d", `{}`},
	}

	r := newRouter(admin)
	for _, c := range cases {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(c.method, fmt.Sprintf(c.path, super.ID), strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("管理员%s超管：期望 403，实得 %d（%s）", c.name, w.Code, w.Body.String())
		}
	}

	// 超管操作超管：不该被这道闸挡（可能因其他业务规则失败，但不是 403）。
	rs := newRouter(super)
	for _, c := range cases {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(c.method, fmt.Sprintf(c.path, super.ID), strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		rs.ServeHTTP(w, req)
		if w.Code == http.StatusForbidden {
			t.Errorf("超管%s超管不该 403，实得 %d（%s）", c.name, w.Code, w.Body.String())
		}
	}
}

// TestAdminCannotSetSuper 管理员调「设超管」接口被拒（RequireSuperAdmin 兜底）。
func TestAdminCannotSetSuper(t *testing.T) {
	env := setupPermEnv(t)
	admin := env.makeUser("a-admin", RoleAdmin, false, []string{AdminPermUsers})
	target := env.makeUser("a-target", RoleUser, false, nil)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userID", admin.ID)
		c.Set("role", admin.Role)
		c.Next()
	})
	super := r.Group("/admins")
	super.Use(RequireSuperAdmin(env.db))
	super.PUT("/:id/super", handleSetSuper(env.db))
	super.PUT("/:id/perms", handleSetAdminPerms(env.db))

	for _, path := range []string{
		fmt.Sprintf("/admins/%d/super", target.ID),
		fmt.Sprintf("/admins/%d/perms", target.ID),
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"super":true,"perms":["users"]}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s：管理员应被拒，实得 %d", path, w.Code)
		}
	}
}

// TestSetSuperRejectsInactiveTarget 停用账号不能接任唯一超管：原超管会被降级并清空权限，
// 若目标又登不进管理后台，系统就再也没有可用的超管了。
func TestSetSuperRejectsInactiveTarget(t *testing.T) {
	env := setupPermEnv(t)
	actor := env.makeUser("super-actor", RoleAdmin, true, nil)
	target := env.makeUser("inactive-target", RoleAdmin, false, nil)
	if err := env.db.Model(&database.User{}).Where("id = ?", target.ID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userID", actor.ID)
		c.Set("role", actor.Role)
		c.Next()
	})
	r.PUT("/admins/:id/super", handleSetSuper(env.db))

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/admins/%d/super", target.ID), strings.NewReader(`{"super":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("停用账号升超管应 400，实得 %d %s", w.Code, w.Body.String())
	}
	var actorAfter, targetAfter database.User
	env.db.First(&actorAfter, actor.ID)
	env.db.First(&targetAfter, target.ID)
	if !actorAfter.IsSuper || targetAfter.IsSuper {
		t.Fatalf("拒绝后超管归属不应变化: actor=%v target=%v", actorAfter.IsSuper, targetAfter.IsSuper)
	}
}

// TestCancelSuperClearsPerms 取消超管身份后同时清空旧权限，必须由超管重新授权。
func TestCancelSuperClearsPerms(t *testing.T) {
	env := setupPermEnv(t)
	actor := env.makeUser("cancel-actor", RoleAdmin, true, nil)
	target := env.makeUser("cancel-target", RoleAdmin, true, []string{AdminPermUsers, AdminPermBackup})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userID", actor.ID)
		c.Set("role", actor.Role)
		c.Next()
	})
	r.PUT("/admins/:id/super", handleSetSuper(env.db))

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/admins/%d/super", target.ID), strings.NewReader(`{"super":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("取消超管应成功: %d %s", w.Code, w.Body.String())
	}
	var got database.User
	env.db.First(&got, target.ID)
	if got.IsSuper || len(got.AdminPerms) != 0 {
		t.Fatalf("取消超管后应清空权限，实得 super=%v perms=%v", got.IsSuper, got.AdminPerms)
	}
}
