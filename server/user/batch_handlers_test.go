package user

// batch_handlers_test.go — 用户管理批量删除 / 批量启用禁用回归（2026-12-25）：
//   - 不能删自己、不能动超管（普通管理员操作时）、不存在的 ID 写明原因；
//   - 其余账号正常删除/改状态，返回 total/success/success_ids/failed 汇总。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"smallgo/server/database"
)

type userBatchResp struct {
	Total   int
	Success int
	Failed  []struct {
		ID     uint   `json:"id"`
		Name   string `json:"name"`
		Reason string `json:"reason"`
	}
}

func callUserBatch(t *testing.T, env *permEnv, actor *database.User, method, path, body string) (int, []byte, userBatchResp) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userID", actor.ID)
		c.Set("role", actor.Role)
		c.Next()
	})
	r.POST("/users/batch-delete", handleBatchDeleteUsers(env.db))
	r.POST("/users/batch-status", handleBatchSetUserStatus(env.db))

	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	var out userBatchResp
	if w.Code == http.StatusOK {
		var envBody struct {
			Code int `json:"code"`
			Data struct {
				Total   int `json:"total"`
				Success int `json:"success"`
				Failed  []struct {
					ID     uint   `json:"id"`
					Name   string `json:"name"`
					Reason string `json:"reason"`
				} `json:"failed"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envBody); err != nil {
			t.Fatalf("decode %s: %v body=%s", path, err, w.Body.String())
		}
		out.Total = envBody.Data.Total
		out.Success = envBody.Data.Success
		out.Failed = envBody.Data.Failed
	}
	return w.Code, w.Body.Bytes(), out
}

func TestBatchDeleteUsersSelfAndMissing(t *testing.T) {
	env := setupPermEnv(t)
	super := env.makeUser("bd-super", RoleAdmin, true, []string{AdminPermUsers})
	u1 := env.makeUser("bd-u1", RoleUser, false, nil)
	u2 := env.makeUser("bd-u2", RoleUser, false, nil)

	body := fmt.Sprintf(`{"ids":[%d,%d,%d,999999]}`, super.ID, u1.ID, u2.ID)
	code, raw, res := callUserBatch(t, env, super, http.MethodPost, "/users/batch-delete", body)
	if code != http.StatusOK {
		t.Fatalf("batch delete = %d %s", code, raw)
	}
	if res.Total != 4 || res.Success != 2 {
		t.Fatalf("total=%d success=%d, want 4/2; body=%s", res.Total, res.Success, raw)
	}
	if len(res.Failed) != 2 {
		t.Fatalf("failed=%v, want 2", res.Failed)
	}
	reasons := map[uint]string{}
	for _, f := range res.Failed {
		reasons[f.ID] = f.Reason
	}
	if !strings.Contains(reasons[super.ID], "自己") {
		t.Errorf("self delete reason = %q", reasons[super.ID])
	}
	if !strings.Contains(reasons[999999], "不存在") {
		t.Errorf("missing user reason = %q", reasons[999999])
	}
	var count int64
	env.db.Model(&database.User{}).Where("id IN ?", []uint{u1.ID, u2.ID}).Count(&count)
	if count != 0 {
		t.Fatalf("u1/u2 should be deleted, remaining=%d", count)
	}
}

func TestBatchUsersNonSuperCannotTouchSuper(t *testing.T) {
	env := setupPermEnv(t)
	super := env.makeUser("bd2-super", RoleAdmin, true, []string{AdminPermUsers})
	admin := env.makeUser("bd2-admin", RoleAdmin, false, []string{AdminPermUsers})
	u1 := env.makeUser("bd2-u1", RoleUser, false, nil)

	body := fmt.Sprintf(`{"ids":[%d,%d]}`, super.ID, u1.ID)
	code, raw, res := callUserBatch(t, env, admin, http.MethodPost, "/users/batch-delete", body)
	if code != http.StatusOK {
		t.Fatalf("batch delete = %d %s", code, raw)
	}
	if res.Total != 2 || res.Success != 1 || len(res.Failed) != 1 || res.Failed[0].ID != super.ID {
		t.Fatalf("admin deleting super should skip super: body=%s", raw)
	}
	var still database.User
	if err := env.db.First(&still, super.ID).Error; err != nil {
		t.Fatalf("super should remain: %v", err)
	}
}

func TestBatchSetUserStatus(t *testing.T) {
	env := setupPermEnv(t)
	super := env.makeUser("bs-super", RoleAdmin, true, []string{AdminPermUsers})
	u1 := env.makeUser("bs-u1", RoleUser, false, nil)

	// 超管禁用 [自己, u1, 不存在]
	body := fmt.Sprintf(`{"ids":[%d,%d,999999],"status":0}`, super.ID, u1.ID)
	code, raw, res := callUserBatch(t, env, super, http.MethodPost, "/users/batch-status", body)
	if code != http.StatusOK {
		t.Fatalf("batch disable = %d %s", code, raw)
	}
	if res.Total != 3 || res.Success != 1 || len(res.Failed) != 2 {
		t.Fatalf("disable result unexpected: %s", raw)
	}
	var u database.User
	if err := env.db.First(&u, u1.ID).Error; err != nil || u.Status != 0 {
		t.Fatalf("u1 status = %d, want 0 (err=%v)", u.Status, err)
	}

	// 再启用 u1 → 成功
	code, raw, res = callUserBatch(t, env, super, http.MethodPost, "/users/batch-status", fmt.Sprintf(`{"ids":[%d],"status":1}`, u1.ID))
	if code != http.StatusOK || res.Total != 1 || res.Success != 1 {
		t.Fatalf("batch enable = %d %s", code, raw)
	}
	if err := env.db.First(&u, u1.ID).Error; err != nil || u.Status != 1 {
		t.Fatalf("u1 status = %d, want 1 (err=%v)", u.Status, err)
	}

	// 非法 status → 400
	code, _, _ = callUserBatch(t, env, super, http.MethodPost, "/users/batch-status", fmt.Sprintf(`{"ids":[%d],"status":2}`, u1.ID))
	if code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d, want 400", code)
	}
}