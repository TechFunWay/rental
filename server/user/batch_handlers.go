// batch_handlers.go — 用户管理的批量删除与批量启用/禁用（2026-12-25 用户需求）。
//
// 返回体与 rental 包的 BatchResult 同形（total/success/success_ids/failed），
// 前端复用同一个批量结果弹窗；每一条的校验都与单条接口一致：
//   - 不能删除/禁用自己；
//   - 普通管理员不能动超级管理员（guardSuperTarget）；
//   - 最后一个管理员/超级管理员、已有业务数据的用户由 DeleteUser /
//     ensureAdminRemains 拦下并给出原因，批量路径照原样把原因带回。
package user

import (
	"errors"
	"fmt"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/audit"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"
)

const batchUserMaxIDs = 500

type batchItemFailure struct {
	ID     uint   `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type batchResult struct {
	Total      int                `json:"total"`
	Success    int                `json:"success"`
	SuccessIDs []uint             `json:"success_ids"`
	Failed     []batchItemFailure `json:"failed"`
}

func newUserBatchResult(total int) *batchResult {
	return &batchResult{
		Total:      total,
		SuccessIDs: make([]uint, 0, total),
		Failed:     make([]batchItemFailure, 0),
	}
}

func (r *batchResult) addSuccess(id uint) {
	r.Success++
	r.SuccessIDs = append(r.SuccessIDs, id)
}

func (r *batchResult) addFailure(id uint, name, reason string) {
	if name == "" {
		name = fmt.Sprintf("#%d", id)
	}
	r.Failed = append(r.Failed, batchItemFailure{ID: id, Name: name, Reason: reason})
}

// userDisplayLabel 展示名优先昵称，没有昵称回退登录名。
func userDisplayLabel(u database.User) string {
	if u.DisplayName != "" {
		return fmt.Sprintf("%s（%s）", u.DisplayName, u.Username)
	}
	return u.Username
}

// normalizeUserBatchIDs 校验并去重批量用户 ID；返回 false 时已写出 400。
func normalizeUserBatchIDs(c *gin.Context, raw []uint, emptyMessage string) ([]uint, bool) {
	if len(raw) > 5000 {
		response.ErrorBadRequest(c, "单次选择的用户数量过多")
		return nil, false
	}
	seen := make(map[uint]struct{}, len(raw))
	ids := make([]uint, 0, len(raw))
	for _, id := range raw {
		if id == 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		response.ErrorBadRequest(c, emptyMessage)
		return nil, false
	}
	if len(ids) > batchUserMaxIDs {
		response.ErrorBadRequest(c, fmt.Sprintf("单次最多处理 %d 条记录", batchUserMaxIDs))
		return nil, false
	}
	return ids, true
}

// userBatchDeleteReason 把单条删除用户可能返回的业务错误转成展示文案。
// handled=false 表示数据库等非预期错误。
func userBatchDeleteReason(err error) (string, bool) {
	switch {
	case errors.Is(err, ErrUserNotFound):
		return "用户不存在或已被删除", true
	case errors.Is(err, ErrLastAdmin), errors.Is(err, ErrLastSuper), errors.Is(err, ErrUserDeleteBlocked):
		return err.Error(), true
	}
	return "", false
}

// handleBatchDeleteUsers 批量删除用户：逐个用户走与单条删除相同的保护判断，
// 不能删的写进 failed 明细，其余继续删除。
func handleBatchDeleteUsers(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			IDs []uint `json:"ids"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请选择要删除的用户")
			return
		}
		ids, ok := normalizeUserBatchIDs(c, req.IDs, "请选择要删除的用户")
		if !ok {
			return
		}
		actor, _ := currentUser(db, c)
		actorID := c.GetUint("userID")
		res := newUserBatchResult(len(ids))
		for _, id := range ids {
			var target database.User
			if err := db.First(&target, id).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					res.addFailure(id, "", "用户不存在或已被删除")
				} else {
					logger.Error("批量删除用户时读取用户失败 id=%d: %v", id, err)
					res.addFailure(id, "", "读取用户失败，请稍后重试")
				}
				continue
			}
			name := userDisplayLabel(target)
			if id == actorID {
				res.addFailure(id, name, "不能删除自己的账号")
				continue
			}
			if err := guardSuperTarget(db, actor, id); err != nil {
				res.addFailure(id, name, err.Error())
				continue
			}
			if err := DeleteUser(db, id); err != nil {
				if reason, handled := userBatchDeleteReason(err); handled {
					res.addFailure(id, name, reason)
					continue
				}
				logger.Error("批量删除用户失败 id=%d: %v", id, err)
				res.addFailure(id, name, "删除失败，请稍后重试")
				continue
			}
			res.addSuccess(id)
			audit.Log(db, c, "user_delete", "user", id, "管理员批量删除用户")
		}
		response.Success(c, res)
	}
}

// handleBatchSetUserStatus 批量启用/禁用用户：逐条走与单条相同的管理员保护，
// 不能处理的写明原因，其余按统一状态设置（已是目标状态视为成功）。
func handleBatchSetUserStatus(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			IDs    []uint `json:"ids"`
			Status *int   `json:"status"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Status == nil || (*req.Status != 0 && *req.Status != 1) {
			response.ErrorBadRequest(c, "请选择用户和要设置的状态")
			return
		}
		status := *req.Status
		ids, ok := normalizeUserBatchIDs(c, req.IDs, "请选择要设置状态的用户")
		if !ok {
			return
		}
		actionLabel := "禁用"
		if status == 1 {
			actionLabel = "启用"
		}
		actor, _ := currentUser(db, c)
		actorID := c.GetUint("userID")
		res := newUserBatchResult(len(ids))
		for _, id := range ids {
			var target database.User
			if err := db.First(&target, id).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					res.addFailure(id, "", "用户不存在或已被删除")
				} else {
					logger.Error("批量%s用户时读取用户失败 id=%d: %v", actionLabel, id, err)
					res.addFailure(id, "", "读取用户失败，请稍后重试")
				}
				continue
			}
			name := userDisplayLabel(target)
			if status == 0 && id == actorID {
				res.addFailure(id, name, "不能禁用当前登录的账号")
				continue
			}
			if err := guardSuperTarget(db, actor, id); err != nil {
				res.addFailure(id, name, err.Error())
				continue
			}
			if err := SetUserStatus(db, id, status); err != nil {
				switch {
				case errors.Is(err, ErrUserNotFound):
					res.addFailure(id, name, "用户不存在或已被删除")
				case errors.Is(err, ErrLastAdmin), errors.Is(err, ErrLastSuper):
					res.addFailure(id, name, err.Error())
				default:
					logger.Error("批量%s用户失败 id=%d: %v", actionLabel, id, err)
					res.addFailure(id, name, "操作失败，请稍后重试")
				}
				continue
			}
			res.addSuccess(id)
			audit.Log(db, c, "user_status", "user", id, "管理员批量"+actionLabel+"用户")
		}
		response.Success(c, res)
	}
}