package user

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/database"
)

func displayNameRouter(db *gorm.DB, actorID uint) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api")
	public := api.Group("")
	optional := api.Group("")
	auth := api.Group("", func(c *gin.Context) {
		c.Set("userID", actorID)
		c.Next()
	})
	admin := api.Group("", func(c *gin.Context) {
		c.Set("userID", actorID)
		c.Next()
	})
	RegisterRoutes(public, optional, auth, admin, db, false, "")
	return r
}

func TestDisplayNameFallbackAcrossAuthAndUserList(t *testing.T) {
	db := setupUserDB(t)
	account := createTestUser(t, db, "alice", "secret123")

	login, err := Login(db, "alice", "secret123", "", testJWTSecret)
	if err != nil {
		t.Fatal(err)
	}
	if got := login["user"].(map[string]interface{})["display_name"]; got != "alice" {
		t.Fatalf("旧账号登录应回退 display_name=alice，实得 %v", got)
	}

	if err := db.Model(&account).Update("display_name", "张三").Error; err != nil {
		t.Fatal(err)
	}
	login, err = Login(db, "alice", "secret123", "", testJWTSecret)
	if err != nil {
		t.Fatal(err)
	}
	if got := login["user"].(map[string]interface{})["display_name"]; got != "张三" {
		t.Fatalf("登录应返回自定义显示名，实得 %v", got)
	}

	checked := CheckAuth(db, account.ID, "true")["user"].(map[string]interface{})
	if got := checked["display_name"]; got != "张三" {
		t.Fatalf("/auth/check 应返回显示名，实得 %v", got)
	}
	me, err := GetCurrentUser(db, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := me["display_name"]; got != "张三" {
		t.Fatalf("/auth/me 应返回显示名，实得 %v", got)
	}

	users, total, err := GetAllUsers(db, 1, 10, "张三")
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(users) != 1 || users[0].DisplayName != "张三" {
		t.Fatalf("用户列表应支持按显示名搜索并返回显示名，实得 total=%d users=%+v", total, users)
	}

	fnosUID := uint(42)
	if err := db.Model(&account).Update("fn_os_user_id", fnosUID).Error; err != nil {
		t.Fatal(err)
	}
	fnosLogin, err := LoginWithFnOS(db, FnOSIdentity{UserID: fnosUID, Username: "nas-alice"}, testJWTSecret)
	if err != nil {
		t.Fatal(err)
	}
	if got := fnosLogin["user"].(map[string]interface{})["display_name"]; got != "张三" {
		t.Fatalf("飞牛登录应返回显示名，实得 %v", got)
	}
}

func TestNormalizeDisplayNameCountsRunesAndTrims(t *testing.T) {
	got, err := normalizeDisplayName("  张三  ")
	if err != nil || got != "张三" {
		t.Fatalf("显示名应去除首尾空白，实得 %q, %v", got, err)
	}
	if _, err := normalizeDisplayName(strings.Repeat("👤", maxDisplayNameLength)); err != nil {
		t.Fatalf("40 个 Unicode 字符应通过，实得 %v", err)
	}
	if _, err := normalizeDisplayName(strings.Repeat("👤", maxDisplayNameLength+1)); !errors.Is(err, ErrDisplayNameTooLong) {
		t.Fatalf("41 个 Unicode 字符应返回长度错误，实得 %v", err)
	}
}

func TestProfileRoutesTrimValidateAndReset(t *testing.T) {
	db := setupUserDB(t)
	account := createTestUser(t, db, "alice", "secret123")
	r := displayNameRouter(db, account.ID)

	w := perform(r, jsonRequest(http.MethodGet, "/api/user/profile", ""))
	mustCode(t, w)
	var getRes struct {
		Data ProfileResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &getRes); err != nil {
		t.Fatal(err)
	}
	if getRes.Data.DisplayName != "alice" {
		t.Fatalf("旧账号资料应回退用户名，实得 %+v", getRes.Data)
	}

	w = perform(r, jsonRequest(http.MethodPut, "/api/user/profile", `{"display_name":"  张三  "}`))
	mustCode(t, w)
	if got := userByUsername(t, db, "alice").DisplayName; got != "张三" {
		t.Fatalf("保存资料应 trim 后落库，实得 %q", got)
	}

	w = perform(r, jsonRequest(http.MethodPut, "/api/user/profile", `{"display_name":"`+strings.Repeat("名", 41)+`"}`))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), ErrDisplayNameTooLong.Error()) {
		t.Fatalf("超长显示名应返回 400，实得 status=%d body=%s", w.Code, w.Body.String())
	}
	if got := userByUsername(t, db, "alice").DisplayName; got != "张三" {
		t.Fatalf("校验失败不能改写原显示名，实得 %q", got)
	}

	w = perform(r, jsonRequest(http.MethodPut, "/api/user/profile", `{"display_name":""}`))
	mustCode(t, w)
	var resetRes struct {
		Data ProfileResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resetRes); err != nil {
		t.Fatal(err)
	}
	if resetRes.Data.DisplayName != "alice" || userByUsername(t, db, "alice").DisplayName != "" {
		t.Fatalf("清空显示名应回退用户名并保留空值，实得 response=%+v db=%q", resetRes.Data, userByUsername(t, db, "alice").DisplayName)
	}
}

func TestAdminRouteCanEditAnotherUsersDisplayName(t *testing.T) {
	db := setupUserDB(t)
	actor := database.User{Username: "root", Password: "x", Role: RoleAdmin, Status: 1, IsSuper: true, AuthVersion: 1}
	if err := db.Create(&actor).Error; err != nil {
		t.Fatal(err)
	}
	target := createTestUser(t, db, "bob", "secret123")
	if err := db.Model(&target).Updates(map[string]interface{}{"phone": "13800000000", "status": 1}).Error; err != nil {
		t.Fatal(err)
	}
	r := displayNameRouter(db, actor.ID)

	w := perform(r, jsonRequest(http.MethodPut, "/api/users/"+itoa(int(target.ID)), `{"display_name":"  李四  "}`))
	mustCode(t, w)
	got := userByUsername(t, db, "bob")
	if got.DisplayName != "李四" || got.Role != RoleUser || got.Status != 1 || got.Phone != "13800000000" {
		t.Fatalf("管理员改显示名不能影响角色、状态、手机号，实得 %+v", got)
	}

	w = perform(r, jsonRequest(http.MethodPut, "/api/users/"+itoa(int(target.ID)), `{"display_name":"`+strings.Repeat("名", 41)+`"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("管理员提交超长显示名应返回 400，实得 status=%d body=%s", w.Code, w.Body.String())
	}
}
