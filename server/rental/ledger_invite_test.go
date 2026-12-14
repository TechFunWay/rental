// ledger_invite_test.go — 邀请链接加入台账与退回个人台账（2026-12-12 方案A）。
package rental

import (
	"net/http"
	"testing"

	"smallgo/server/auth"
	"smallgo/server/database"
	"smallgo/server/sysconfig"
)

// TestLedgerInviteLinkJoin 管理者生成邀请链接，另一个账号通过链接加入（默认各模块只读）。
func TestLedgerInviteLinkJoin(t *testing.T) {
	env := setupEnv(t)
	// 先把个人台账转成共同台账
	if w := env.do(http.MethodPost, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/share", map[string]interface{}{"name": "共同"}); w.Code != http.StatusOK {
		t.Fatalf("转共同: %d %s", w.Code, w.Body.String())
	}
	w := env.do(http.MethodGet, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/invite-link", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("生成邀请链接: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	token, _ := data["token"].(string)
	if token == "" {
		t.Fatalf("token 为空: %v", data)
	}

	// 公开信息接口不需要登录
	info := doJSON(env.r, http.MethodGet, "/api/rental/ledger-invite/"+token, "", nil)
	if info.Code != http.StatusOK {
		t.Fatalf("邀请信息: %d %s", info.Code, info.Body.String())
	}

	// 造一个普通账号并通过链接加入
	member := database.User{Username: "link-member", Password: "x", Role: "user", Status: 1}
	if err := env.db.Create(&member).Error; err != nil {
		t.Fatal(err)
	}
	secret, err := sysconfig.GetConfig(env.db, "jwt_secret", 0)
	if err != nil || secret == "" {
		t.Fatalf("读取 jwt 密钥: %v", err)
	}
	tok, err := auth.GenerateToken(member.ID, member.Username, member.Role, member.AuthVersion, secret)
	if err != nil {
		t.Fatal(err)
	}
	join := doJSON(env.r, http.MethodPost, "/api/rental/ledger-invite/"+token+"/accept", tok, nil)
	if join.Code != http.StatusOK {
		t.Fatalf("加入台账: %d %s", join.Code, join.Body.String())
	}
	var row LedgerMember
	if err := env.db.Where("org_id = ? AND user_id = ?", env.personalLedger, member.ID).First(&row).Error; err != nil {
		t.Fatalf("成员行未写入: %v", err)
	}
	if row.Status != MemberStatusActive || row.Role != MemberRoleMember {
		t.Fatalf("成员状态 = %s/%s", row.Role, row.Status)
	}
	// 默认只读：各模块 view
	perms := parsePerms(row.Perms)
	if perms[ModuleBills] != PermView {
		t.Errorf("默认权限应为只读，实得 %v", perms)
	}

	// 再次点链接：幂等，不报错
	again := doJSON(env.r, http.MethodPost, "/api/rental/ledger-invite/"+token+"/accept", tok, nil)
	if again.Code != http.StatusOK {
		t.Fatalf("重复加入应幂等: %d %s", again.Code, again.Body.String())
	}

	// 管理者移除成员后，旧邀请链接必须立即失效：否则被移除的人靠手里的链接
	// 重新走 FirstOrCreate 就能加回来，移除等于没做。
	if w := env.do(http.MethodDelete, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/members/"+itoa(member.ID), nil); w.Code != http.StatusOK {
		t.Fatalf("移除成员: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodGet, "/api/rental/ledger-invite/"+token, "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("移除后旧链接应 404，实得 %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodPost, "/api/rental/ledger-invite/"+token+"/accept", tok, nil); w.Code != http.StatusNotFound {
		t.Fatalf("移除后不得用旧链接重新加入，实得 %d %s", w.Code, w.Body.String())
	}
	var afterRemove LedgerMember
	if err := env.db.Where("org_id = ? AND user_id = ?", env.personalLedger, member.ID).First(&afterRemove).Error; err == nil {
		t.Fatalf("被移除的成员行不应存在: %+v", afterRemove)
	}
}

// TestLedgerInviteLinkInvalidToken 失效 token 返回 404。
func TestLedgerInviteLinkInvalidToken(t *testing.T) {
	env := setupEnv(t)
	w := doJSON(env.r, http.MethodGet, "/api/rental/ledger-invite/deadbeef", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("失效链接应 404，实得 %d", w.Code)
	}
}

// TestLedgerUnshare 没有其他成员时可以退回个人台账；有成员时拒绝。
func TestLedgerUnshare(t *testing.T) {
	env := setupEnv(t)
	if w := env.do(http.MethodPost, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/share", map[string]interface{}{}); w.Code != http.StatusOK {
		t.Fatalf("转共同: %d", w.Code)
	}
	// 有第二个成员时不能退回
	other := database.User{Username: "unshare-blocker", Password: "x", Role: "user", Status: 1}
	if err := env.db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	env.db.Create(&LedgerMember{LedgerID: env.personalLedger, UserID: other.ID, Role: MemberRoleMember, Status: MemberStatusActive, Perms: "{}"})
	if w := env.do(http.MethodPost, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/unshare", map[string]interface{}{}); w.Code != http.StatusBadRequest {
		t.Fatalf("有成员时应拒绝，实得 %d %s", w.Code, w.Body.String())
	}
	// 移除后可以退回
	env.db.Where("org_id = ? AND user_id = ?", env.personalLedger, other.ID).Delete(&LedgerMember{})
	if w := env.do(http.MethodPost, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/unshare", map[string]interface{}{}); w.Code != http.StatusOK {
		t.Fatalf("退回个人台账: %d %s", w.Code, w.Body.String())
	}
	var ledger Ledger
	env.db.First(&ledger, env.personalLedger)
	if ledger.Kind != LedgerKindPersonal {
		t.Fatalf("kind = %s, want personal", ledger.Kind)
	}
}
