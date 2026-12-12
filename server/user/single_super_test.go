// single_super_test.go — 超级管理员唯一（2026-12-12 用户要求「超级管理员只能一个」）。
package user

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"smallgo/server/database"
)

// setSuperProbe 起一个只挂 handleSetSuper 的测试路由，模拟超管点「设为超级管理员」。
func setSuperProbe(t *testing.T, env *permEnv, actor *database.User, targetID uint, super bool) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	path := "/users/:id/super"
	r.POST(path, func(c *gin.Context) {
		c.Set("userID", actor.ID)
		c.Set("role", actor.Role)
		c.Next()
	}, handleSetSuper(env.db))
	body, _ := json.Marshal(map[string]interface{}{"super": super})
	req := httptest.NewRequest(http.MethodPost, "/users/"+itoa(int(targetID))+"/super", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// TestPromoteSuperDemotesOthers 提升新超管时，原超管自动降为普通管理员并清空细分权限。
func TestPromoteSuperDemotesOthers(t *testing.T) {
	env := setupPermEnv(t)
	oldSuper := env.makeUser("only-super", RoleAdmin, true, nil)
	newSuper := env.makeUser("will-be-super", RoleAdmin, false, []string{AdminPermUsers})

	w := setSuperProbe(t, env, oldSuper, newSuper.ID, true)
	if w.Code != http.StatusOK {
		t.Fatalf("提升超管: %d %s", w.Code, w.Body.String())
	}

	var n int64
	env.db.Model(&database.User{}).Where("is_super = ?", true).Count(&n)
	if n != 1 {
		t.Fatalf("超管数量 = %d, want 1", n)
	}
	var old database.User
	env.db.First(&old, oldSuper.ID)
	if old.IsSuper {
		t.Errorf("原超管应被降级")
	}
	if len(old.AdminPerms) != 0 {
		t.Errorf("降级后应清空细分权限，实际 %q", old.AdminPerms)
	}
	var now database.User
	env.db.First(&now, newSuper.ID)
	if !now.IsSuper {
		t.Errorf("新超管未生效")
	}
}

// TestUpgradeCollapsesMultipleSupers 历史数据里的多个超管，升级后只剩最早的一个。
func TestUpgradeCollapsesMultipleSupers(t *testing.T) {
	env := setupPermEnv(t)
	first := env.makeUser("keep-super", RoleAdmin, true, nil)
	second := env.makeUser("drop-super", RoleAdmin, true, []string{AdminPermUsers})
	env.makeUser("drop-super-2", RoleAdmin, true, nil)

	var up *database.Upgrade
	for i := range database.Upgrades {
		if database.Upgrades[i].Version == "0.10.1" {
			up = &database.Upgrades[i]
			break
		}
	}
	if up == nil {
		t.Fatal("找不到 0.10.1 升级项")
	}
	if err := up.Upgrade(env.db); err != nil {
		t.Fatalf("执行升级: %v", err)
	}

	var n int64
	env.db.Model(&database.User{}).Where("is_super = ?", true).Count(&n)
	if n != 1 {
		t.Fatalf("升级后超管数量 = %d, want 1", n)
	}
	var keep database.User
	env.db.First(&keep, first.ID)
	if !keep.IsSuper {
		t.Errorf("应保留 id 最小的超管")
	}
	var dropped database.User
	env.db.First(&dropped, second.ID)
	if dropped.IsSuper || len(dropped.AdminPerms) != 0 {
		t.Errorf("其余超管应降级并清空权限: super=%v perms=%q", dropped.IsSuper, dropped.AdminPerms)
	}
}
