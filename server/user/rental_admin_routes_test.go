package user_test

// rental_admin_routes_test.go — rental 挂在裸 adminGroup 上的管理路由也必须
// 经过管理员细分权限。测试通过 apps.SetupProtectedAll 走真实注册链路，避免
// 只测中间件却漏掉某个 SetupAdmin 忘记分组。

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/apps"
	"smallgo/server/config"
	"smallgo/server/database"
	_ "smallgo/server/rental"
	"smallgo/server/sysconfig"
	"smallgo/server/user"
)

func routeTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	oldDataDir := config.C.DataDir
	config.C.DataDir = t.TempDir()
	t.Cleanup(func() { config.C.DataDir = oldDataDir })
	db, err := database.InitDB(filepath.Join(t.TempDir(), "routes.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	if err := database.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.InitDefaultConfigs(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func routeTestUser(t *testing.T, db *gorm.DB, name string, perms []string) *database.User {
	t.Helper()
	u := database.User{Username: name, Password: "x", Role: user.RoleAdmin, Status: 1, AdminPerms: perms}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	return &u
}

func routeTestRouter(db *gorm.DB, actor *database.User) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api")
	admin := api.Group("")
	admin.Use(func(c *gin.Context) {
		c.Set("userID", actor.ID)
		c.Set("role", actor.Role)
		c.Next()
	})
	apps.SetupProtectedAll(api, admin, db)
	return r
}

func TestRentalBareAdminRoutesRequirePermissions(t *testing.T) {
	db := routeTestDB(t)
	zero := routeTestUser(t, db, "zero-admin", nil)
	usersAdmin := routeTestUser(t, db, "users-admin", []string{user.AdminPermUsers})
	backupAdmin := routeTestUser(t, db, "backup-admin", []string{user.AdminPermBackup})

	probe := func(r *gin.Engine, method, path string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		r.ServeHTTP(w, req)
		return w.Code
	}

	zeroRouter := routeTestRouter(db, zero)
	for _, path := range []string{
		"/api/rental/users/pending",
		"/api/rental/landlord-applications",
		"/api/rental/backups/upload",
		"/api/rental/backups/nope/email",
		"/api/rental/exports/bad",
	} {
		method := http.MethodGet
		if path == "/api/rental/backups/upload" || path == "/api/rental/backups/nope/email" {
			method = http.MethodPost
		}
		if path == "/api/rental/exports/bad" {
			method = http.MethodDelete
		}
		if got := probe(zeroRouter, method, path); got != http.StatusForbidden {
			t.Errorf("零权限管理员 %s %s = %d, want 403", method, path, got)
		}
	}

	usersRouter := routeTestRouter(db, usersAdmin)
	if got := probe(usersRouter, http.MethodGet, "/api/rental/users/pending"); got != http.StatusOK {
		t.Errorf("用户管理权限读待审用户 = %d, want 200", got)
	}
	if got := probe(usersRouter, http.MethodGet, "/api/rental/landlord-applications"); got != http.StatusOK {
		t.Errorf("用户管理权限读房东审核 = %d, want 200", got)
	}
	if got := probe(usersRouter, http.MethodPost, "/api/rental/backups/upload"); got != http.StatusForbidden {
		t.Errorf("只有用户管理权限不应能上传备份 = %d, want 403", got)
	}

	backupRouter := routeTestRouter(db, backupAdmin)
	if got := probe(backupRouter, http.MethodGet, "/api/rental/users/pending"); got != http.StatusForbidden {
		t.Errorf("只有备份权限不应能读待审用户 = %d, want 403", got)
	}
	// 这些请求会通过权限闸后进入业务校验，返回 400/404/500 都正常；
	// 关键是不能是 403，证明 backup 权限确实放行。
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/rental/backups/upload"},
		{http.MethodPost, "/api/rental/backups/nope/email"},
		{http.MethodDelete, "/api/rental/exports/bad"},
	} {
		if got := probe(backupRouter, tc.method, tc.path); got == http.StatusForbidden {
			t.Errorf("备份权限 %s %s 被错误拒绝", tc.method, tc.path)
		}
	}
}
