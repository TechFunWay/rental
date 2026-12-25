package security

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"smallgo/server/auth"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var ErrAnswerTooLong = errors.New("安全问题答案不能超过72字节")

// 安全问题的数量范围（2026-12-24 粉丝反馈）：原来固定 3 组，无法按需增减。
// 允许 1-6 组，默认建议 3 组；至少保留 1 组才可用于找回密码。
const (
	SecurityQuestionMin = 1
	SecurityQuestionMax = 6
)

// SecurityQAPair 是设置安全问题时的入参：明文问题 + 明文答案。
type SecurityQAPair struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// storedSecurityQA 是落库形态：答案只存哈希（bcrypt，兼容历史 MD5 校验）。
type storedSecurityQA struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

func normalizeSecurityPairs(pairs []SecurityQAPair) ([]SecurityQAPair, error) {
	if len(pairs) < SecurityQuestionMin {
		return nil, &securityValidationError{msg: fmt.Sprintf("至少需要 %d 个安全问题", SecurityQuestionMin)}
	}
	if len(pairs) > SecurityQuestionMax {
		return nil, &securityValidationError{msg: fmt.Sprintf("安全问题最多 %d 个", SecurityQuestionMax)}
	}
	out := make([]SecurityQAPair, 0, len(pairs))
	for i, p := range pairs {
		q := strings.TrimSpace(p.Question)
		if q == "" {
			return nil, &securityValidationError{msg: fmt.Sprintf("第 %d 个安全问题不能为空", i+1)}
		}
		if len([]rune(q)) > 100 {
			return nil, &securityValidationError{msg: fmt.Sprintf("第 %d 个安全问题不能超过 100 个字", i+1)}
		}
		if strings.TrimSpace(p.Answer) == "" {
			return nil, &securityValidationError{msg: fmt.Sprintf("第 %d 个安全问题的答案不能为空", i+1)}
		}
		if len(p.Answer) > 72 {
			return nil, ErrAnswerTooLong
		}
		out = append(out, SecurityQAPair{Question: q, Answer: p.Answer})
	}
	return out, nil
}

// SetSecurityQuestionsList 保存自定义数量的安全问题（1-6 组）。
// 前 3 组同步写入老列 Question1-3，老数据/旧流程仍可读取；完整列表写入 Items。
func SetSecurityQuestionsList(db *gorm.DB, userID uint, pairs []SecurityQAPair) error {
	normalized, err := normalizeSecurityPairs(pairs)
	if err != nil {
		return err
	}
	stored := make([]storedSecurityQA, 0, len(normalized))
	for _, p := range normalized {
		hashed, herr := auth.HashPassword(p.Answer)
		if herr != nil {
			return ErrAnswerTooLong
		}
		stored = append(stored, storedSecurityQA{Question: p.Question, Answer: hashed})
	}
	rawItems, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	q := [3]string{}
	a := [3]string{}
	for i := 0; i < 3; i++ {
		if i < len(stored) {
			q[i] = stored[i].Question
			a[i] = stored[i].Answer
		}
	}

	var sq database.SecurityQuestion
	result := db.Where("user_id = ?", userID).First(&sq)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		sq = database.SecurityQuestion{
			UserID: userID,
			Items:  string(rawItems),
		}
		sq.Question1, sq.Answer1 = q[0], a[0]
		sq.Question2, sq.Answer2 = q[1], a[1]
		sq.Question3, sq.Answer3 = q[2], a[2]
		return db.Create(&sq).Error
	}
	if result.Error != nil {
		return result.Error
	}
	sq.Question1, sq.Answer1 = q[0], a[0]
	sq.Question2, sq.Answer2 = q[1], a[1]
	sq.Question3, sq.Answer3 = q[2], a[2]
	sq.Items = string(rawItems)
	return db.Save(&sq).Error
}

// SetSecurityQuestions 保留固定 3 组的老入口，内部走列表实现。
func SetSecurityQuestions(db *gorm.DB, userID uint, q1, a1, q2, a2, q3, a3 string) error {
	return SetSecurityQuestionsList(db, userID, []SecurityQAPair{
		{Question: q1, Answer: a1},
		{Question: q2, Answer: a2},
		{Question: q3, Answer: a3},
	})
}

// securityQuestionList 返回该用户实际设置的题目与答案（已存哈希）。
// Items 为空时回退到老列 Question1-3；题目为空的槽位跳过，避免把未设置的题当成必答题。
func securityQuestionList(sq database.SecurityQuestion) []storedSecurityQA {
	if strings.TrimSpace(sq.Items) != "" {
		var items []storedSecurityQA
		if err := json.Unmarshal([]byte(sq.Items), &items); err == nil && len(items) > 0 {
			out := make([]storedSecurityQA, 0, len(items))
			for _, it := range items {
				if strings.TrimSpace(it.Question) == "" {
					continue
				}
				out = append(out, it)
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	legacy := []storedSecurityQA{
		{Question: sq.Question1, Answer: sq.Answer1},
		{Question: sq.Question2, Answer: sq.Answer2},
		{Question: sq.Question3, Answer: sq.Answer3},
	}
	out := make([]storedSecurityQA, 0, 3)
	for _, it := range legacy {
		if strings.TrimSpace(it.Question) != "" {
			out = append(out, it)
		}
	}
	return out
}

func questionTexts(items []storedSecurityQA) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Question)
	}
	return out
}

func GetSecurityQuestions(db *gorm.DB, userID uint) (map[string]interface{}, error) {
	var sq database.SecurityQuestion
	result := db.Where("user_id = ?", userID).First(&sq)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return map[string]interface{}{
			"question1":     "",
			"question2":     "",
			"question3":     "",
			"questions":     []string{},
			"count":         0,
			"has_questions": false,
		}, nil
	}
	if result.Error != nil {
		return nil, result.Error
	}
	items := securityQuestionList(sq)
	return map[string]interface{}{
		"question1":     sq.Question1,
		"question2":     sq.Question2,
		"question3":     sq.Question3,
		"questions":     questionTexts(items),
		"count":         len(items),
		"has_questions": len(items) > 0,
	}, nil
}

func GetSecurityQuestionsByUsername(db *gorm.DB, username string) (map[string]interface{}, error) {
	var user database.User
	if err := db.Where("username = ?", username).First(&user).Error; err != nil {
		return nil, err
	}

	questions, err := GetSecurityQuestions(db, user.ID)
	if err != nil {
		return nil, err
	}

	questions["user_id"] = user.ID
	return questions, nil
}

// VerifyAnswerList 校验自定义数量的答案。len(answers) 必须等于题目数量，
// md5s（可选）与答案一一对应，仅用于兼容前端旧摘要。
func VerifyAnswerList(db *gorm.DB, username string, answers, md5s []string) error {
	var user database.User
	if err := db.Where("username = ?", username).First(&user).Error; err != nil {
		return fmt.Errorf("用户不存在")
	}

	var sq database.SecurityQuestion
	if err := db.Where("user_id = ?", user.ID).First(&sq).Error; err != nil {
		return fmt.Errorf("未设置安全问题")
	}
	items := securityQuestionList(sq)
	if len(items) == 0 {
		return fmt.Errorf("未设置安全问题")
	}
	if len(answers) != len(items) {
		return fmt.Errorf("请回答全部 %d 个安全问题", len(items))
	}
	for len(md5s) < len(answers) {
		md5s = append(md5s, "")
	}

	results := make([]answerResult, len(items))
	for i := range items {
		results[i] = verifyAnswer(items[i].Answer, answers[i], md5s[i])
		if !results[i].OK {
			return fmt.Errorf("安全问题验证失败")
		}
	}
	changed := false
	for i, r := range results {
		if !r.Upgrade {
			continue
		}
		hashed, err := auth.HashPassword(r.Raw)
		if err != nil {
			logger.Warn("安全问题答案过长，本次不升级为 bcrypt 存储：第 %d 题超过 72 字节", i+1)
			continue
		}
		items[i].Answer = hashed
		changed = true
	}
	if changed {
		raw, err := json.Marshal(items)
		if err != nil {
			return err
		}
		updates := map[string]interface{}{"items": string(raw)}
		for i := 0; i < 3 && i < len(items); i++ {
			updates[fmt.Sprintf("question%d", i+1)] = items[i].Question
			updates[fmt.Sprintf("answer%d", i+1)] = items[i].Answer
		}
		if err := db.Model(&sq).Updates(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

// VerifyAnswers 兼容固定 3 题的老入口。
func VerifyAnswers(db *gorm.DB, username string, a1, a2, a3 string, a1md5, a2md5, a3md5 string) error {
	return VerifyAnswerList(db, username, []string{a1, a2, a3}, []string{a1md5, a2md5, a3md5})
}

// answerResult 是一次答案校验的结果。
//
// 只有 Upgrade 为真时才允许回写存储，而回写的值一定是 Raw（用户这次真正输入的原文）——
// 兼容协议送来的哈希候选（sha256(原文) 或前端预处理的 MD5）本身**不回写**：
// 那既会把已经更强的 bcrypt(sha256(原文)) 降级成 bcrypt(原文)，也会在原文留空时
// 写成 bcrypt("")，等于把正确答案永久作废、同时给空串开门（2026-12-11 修复的缺陷）。
type answerResult struct {
	OK      bool
	Raw     string
	Upgrade bool
}

// verifyAnswer 按「原文 → sha256(原文) → 前端 MD5」的顺序匹配存储值。
// 三个输入全空一律判不通过：存储里万一存在历史脏数据（如 bcrypt("")），
// 也不能让「什么都不填」通过找回校验。
func verifyAnswer(stored, raw, legacyMD5 string) answerResult {
	if raw == "" && legacyMD5 == "" {
		return answerResult{}
	}
	// 只有存储仍是历史 MD5 格式才需要升级；已是 bcrypt 的一律原样保留。
	upgrade := raw != "" && auth.IsLegacyHash(stored)
	candidates := []string{raw}
	if raw != "" {
		sum := sha256.Sum256([]byte(raw))
		candidates = append(candidates, hex.EncodeToString(sum[:]))
	}
	candidates = append(candidates, legacyMD5)
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if auth.VerifyPassword(stored, candidate) {
			return answerResult{OK: true, Raw: raw, Upgrade: upgrade}
		}
	}
	return answerResult{}
}

func VerifyAndResetPasswordList(db *gorm.DB, username string, answers, md5s []string, newPassword string) error {
	if utf8.RuneCountInString(newPassword) < 6 {
		return fmt.Errorf("密码长度不能少于6位")
	}
	if len(newPassword) > 72 {
		return fmt.Errorf("密码长度不能超过72字节")
	}
	if err := VerifyAnswerList(db, username, answers, md5s); err != nil {
		return err
	}

	var user database.User
	if err := db.Where("username = ?", username).First(&user).Error; err != nil {
		return err
	}

	hashedPassword, err := auth.HashPassword(newPassword)
	if err != nil {
		return err
	}
	return db.Model(&user).Updates(map[string]interface{}{
		"password":     hashedPassword,
		"auth_version": gorm.Expr("auth_version + 1"),
	}).Error
}

func VerifyAndResetPassword(db *gorm.DB, username string, a1, a2, a3 string, a1md5, a2md5, a3md5 string, newPassword string) error {
	return VerifyAndResetPasswordList(db, username, []string{a1, a2, a3}, []string{a1md5, a2md5, a3md5}, newPassword)
}

func handleGetQuestions(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := c.GetUint("userID")

		questions, err := GetSecurityQuestions(db, userID)
		if err != nil {
			response.ErrorInternal(c, "获取安全问题失败")
			return
		}

		response.Success(c, questions)
	}
}

type securitySetRequest struct {
	Questions []SecurityQAPair `json:"questions"`
	Question1 string           `json:"question1"`
	Answer1   string           `json:"answer1"`
	Question2 string           `json:"question2"`
	Answer2   string           `json:"answer2"`
	Question3 string           `json:"question3"`
	Answer3   string           `json:"answer3"`
}

func (r securitySetRequest) pairs() []SecurityQAPair {
	if len(r.Questions) > 0 {
		return r.Questions
	}
	return []SecurityQAPair{
		{Question: r.Question1, Answer: r.Answer1},
		{Question: r.Question2, Answer: r.Answer2},
		{Question: r.Question3, Answer: r.Answer3},
	}
}

func handleSetQuestions(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := c.GetUint("userID")

		var req securitySetRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请填写所有安全问题和答案")
			return
		}

		if err := SetSecurityQuestionsList(db, userID, req.pairs()); err != nil {
			if errors.Is(err, ErrAnswerTooLong) {
				response.ErrorBadRequest(c, err.Error())
			} else {
				var ve *securityValidationError
				if errors.As(err, &ve) {
					response.ErrorBadRequest(c, err.Error())
				} else {
					response.ErrorInternal(c, "设置安全问题失败")
				}
			}
			return
		}

		response.Success(c, nil)
	}
}

// securityValidationError 包装参数校验类错误，HTTP 层映射为 400。
type securityValidationError struct{ msg string }

func (e *securityValidationError) Error() string { return e.msg }

func handleGetQuestionsByUsername(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Username string `json:"username" binding:"required"`
		}

		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请输入用户名")
			return
		}

		questions, err := GetSecurityQuestionsByUsername(db, req.Username)
		if err != nil {
			response.Error(c, http.StatusNotFound, response.CodeNotFound, "用户不存在")
			return
		}

		response.Success(c, questions)
	}
}

type securityAnswerRequest struct {
	Answers    []string `json:"answers"`
	AnswerMd5s []string `json:"answer_md5s"`
	Answer1    string   `json:"answer1"`
	Answer2    string   `json:"answer2"`
	Answer3    string   `json:"answer3"`
	Answer1Md5 string   `json:"answer1_md5"`
	Answer2Md5 string   `json:"answer2_md5"`
	Answer3Md5 string   `json:"answer3_md5"`
}

func (r securityAnswerRequest) lists() ([]string, []string) {
	if len(r.Answers) > 0 {
		return r.Answers, r.AnswerMd5s
	}
	return []string{r.Answer1, r.Answer2, r.Answer3}, []string{r.Answer1Md5, r.Answer2Md5, r.Answer3Md5}
}

func handleVerifyAnswers(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Username string `json:"username" binding:"required"`
			securityAnswerRequest
		}

		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请填写所有安全问题答案")
			return
		}
		answers, md5s := req.lists()
		if err := VerifyAnswerList(db, req.Username, answers, md5s); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}

		response.Success(c, nil)
	}
}

func handleVerifyAndReset(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Username    string `json:"username" binding:"required"`
			NewPassword string `json:"new_password" binding:"required"`
			securityAnswerRequest
		}

		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请填写所有字段")
			return
		}
		answers, md5s := req.lists()
		if err := VerifyAndResetPasswordList(db, req.Username, answers, md5s, req.NewPassword); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}

		response.Success(c, nil)
	}
}

// RegisterRoutes wires security-question endpoints. Managing one's own
// questions requires auth; the forgot-password flow is public but rate limited
// to slow down brute-forcing of answers.
func RegisterRoutes(public *gin.RouterGroup, auth *gin.RouterGroup, db *gorm.DB) {
	auth.GET("/security/questions", handleGetQuestions(db))
	auth.POST("/security/questions", handleSetQuestions(db))
	public.POST("/security/forgot/username", handleGetQuestionsByUsername(db))
	public.POST("/security/forgot/verify", handleVerifyAnswers(db))
	public.POST("/security/forgot/reset", handleVerifyAndReset(db))
}
