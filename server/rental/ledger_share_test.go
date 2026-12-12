// ledger_share_test.go — 个人台账可转为共同台账（2026-12-12 用户反馈）。
package rental

import (
	"net/http"
	"testing"

	"smallgo/server/auth"
	"smallgo/server/database"
	"smallgo/server/sysconfig"
)

// TestLedgerShareConvertsPersonal 个人台账转共同台账：类型变更、数据原地保留、可再邀请成员。
func TestLedgerShareConvertsPersonal(t *testing.T) {
	env := setupEnv(t)

	// 个人台账里先放一间房，确认转换后数据还在原台账。
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, Community: "青山村", RoomNo: "SH-1", DefaultRent: 800}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("造房源: %v", err)
	}

	w := env.do(http.MethodPost, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/share", map[string]interface{}{"name": "共同管理"})
	if w.Code != http.StatusOK {
		t.Fatalf("转共同台账: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if data["kind"] != "shared" || data["name"] != "共同管理" {
		t.Fatalf("返回 = %v", data)
	}

	var ledger Ledger
	if err := env.db.First(&ledger, env.personalLedger).Error; err != nil {
		t.Fatal(err)
	}
	if ledger.Kind != LedgerKindShared || ledger.Name != "共同管理" {
		t.Fatalf("台账未转换: kind=%s name=%s", ledger.Kind, ledger.Name)
	}
	var n int64
	env.db.Model(&Room{}).Where("org_id = ?", env.personalLedger).Count(&n)
	if n != 1 {
		t.Fatalf("转换后房源应仍在原台账，实得 %d", n)
	}

	// 转换后可以邀请成员（先建一个普通账号并把它设为可用）。
	member := database.User{Username: "share-member", Password: "x", Role: "user", Status: 1}
	if err := env.db.Create(&member).Error; err != nil {
		t.Fatalf("造成员账号: %v", err)
	}
	w = env.do(http.MethodPost, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/members", map[string]interface{}{"username": "share-member"})
	if w.Code != http.StatusOK {
		t.Fatalf("邀请成员: %d %s", w.Code, w.Body.String())
	}
}

// TestLedgerShareRejectsNonOwner 非管理者不能把别人的台账转成共同台账。
func TestLedgerShareRejectsNonOwner(t *testing.T) {
	env := setupEnv(t)
	outsider := database.User{Username: "not-owner", Password: "x", Role: "user", Status: 1}
	if err := env.db.Create(&outsider).Error; err != nil {
		t.Fatalf("造账号: %v", err)
	}
	secret, err := sysconfig.GetConfig(env.db, "jwt_secret", 0)
	if err != nil || secret == "" {
		t.Fatalf("读取 jwt 密钥: %v", err)
	}
	token, err := auth.GenerateToken(outsider.ID, outsider.Username, outsider.Role, outsider.AuthVersion, secret)
	if err != nil {
		t.Fatalf("签发 token: %v", err)
	}
	w := doJSON(env.r, http.MethodPost, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/share", token, map[string]interface{}{})
	if w.Code != http.StatusForbidden {
		t.Fatalf("非管理者转换应 403，实得 %d %s", w.Code, w.Body.String())
	}
}
