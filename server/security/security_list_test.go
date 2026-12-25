package security

// 自定义数量安全问题回归（2026-12-24 GitHub issue #21）：
//   - 可设置 1-6 组，超过 6 组或空题/空答案被拒绝；
//   - 列表内容与数量能正确读回；
//   - 找回校验按实际题目数量逐题验证；
//   - 老数据（只有 Question1-3、Items 为空）仍可正常读回与校验。

import (
	"testing"

	"smallgo/server/database"
)

func TestSecurityQuestionListCustomCount(t *testing.T) {
	db := openDB(t)
	u := seedUser(t, db, "alice")

	pairs := []SecurityQAPair{
		{Question: "第一所小学", Answer: "实验小学"},
		{Question: "最喜欢的城市", Answer: "贵阳"},
		{Question: "母亲姓名", Answer: "张女士"},
		{Question: "出生地", Answer: "贵州"},
		{Question: "宠物名字", Answer: "旺财"},
	}
	if err := SetSecurityQuestionsList(db, u.ID, pairs); err != nil {
		t.Fatalf("设置 5 组安全问题失败: %v", err)
	}
	got, err := GetSecurityQuestions(db, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got["has_questions"] != true || got["count"] != 5 {
		t.Fatalf("has_questions=%v count=%v, want true/5", got["has_questions"], got["count"])
	}
	qs, _ := got["questions"].([]string)
	if len(qs) != 5 || qs[4] != "宠物名字" {
		t.Fatalf("questions = %#v", got["questions"])
	}

	if err := VerifyAnswerList(db, "alice", []string{"实验小学", "贵阳", "张女士", "贵州", "旺财"}, nil); err != nil {
		t.Fatalf("5 题全对应通过: %v", err)
	}
	if err := VerifyAnswerList(db, "alice", []string{"实验小学", "贵阳", "张女士"}, nil); err == nil {
		t.Fatalf("只答 3 题不应通过 5 题账号")
	}
	if err := VerifyAnswerList(db, "alice", []string{"实验小学", "贵阳", "张女士", "贵州", "错"}, nil); err == nil {
		t.Fatalf("答错一题不应通过")
	}

	// 1 组也允许
	if err := SetSecurityQuestionsList(db, u.ID, []SecurityQAPair{{Question: "唯一问题", Answer: "答案"}}); err != nil {
		t.Fatalf("1 组应允许: %v", err)
	}
	if err := VerifyAnswerList(db, "alice", []string{"答案"}, nil); err != nil {
		t.Fatalf("1 题校验失败: %v", err)
	}
	// 7 组拒绝，空题空答案拒绝
	many := make([]SecurityQAPair, 7)
	for i := range many {
		many[i] = SecurityQAPair{Question: "题", Answer: "答"}
	}
	if err := SetSecurityQuestionsList(db, u.ID, many); err == nil {
		t.Fatalf("超过 6 组应拒绝")
	}
	if err := SetSecurityQuestionsList(db, u.ID, []SecurityQAPair{{Question: " ", Answer: "答"}}); err == nil {
		t.Fatalf("空题应拒绝")
	}
}

func TestSecurityQuestionLegacyFallback(t *testing.T) {
	db := openDB(t)
	u := seedUser(t, db, "bob")
	seedQuestions(t, db, u.ID, [3]string{legacyHash(rawAnswers[0]), legacyHash(rawAnswers[1]), legacyHash(rawAnswers[2])})
	got, err := GetSecurityQuestions(db, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got["count"] != 3 {
		t.Fatalf("老数据 count=%v, want 3", got["count"])
	}
	if err := VerifyAnswers(db, "bob", rawAnswers[0], rawAnswers[1], rawAnswers[2], "", "", ""); err != nil {
		t.Fatalf("老 3 题校验失败: %v", err)
	}
	if err := SetSecurityQuestionsList(db, u.ID, []SecurityQAPair{{Question: "q", Answer: "a"}}); err != nil {
		t.Fatal(err)
	}
	var row database.SecurityQuestion
	if err := db.Where("user_id = ?", u.ID).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Question2 != "" || row.Answer2 != "" {
		t.Fatalf("改少题数后老列应清空，got q2=%q", row.Question2)
	}
}
