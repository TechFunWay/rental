// batch_ops.go — 列表批量操作（批量删除 / 批量归档 / 批量撤回）的统一协议。
//
// 2026-12-25 用户需求：列表里能删的都要支持勾选后批量删除，但必须守住单条删除
// 的全部条件——能删的删掉，不能删的跳过并写明原因，最后统一汇总「共选几个、
// 成功几个、哪几个没删及原因」。其它适合批量的操作（房源归档/恢复、收款撤回）
// 同样按这一套协议返回，前端复用同一个结果弹窗。
//
// 约定：
//   - 批量接口一律复用单条接口的校验与事务逻辑（抽出来的 xxxInTx 函数），
//     不在批量路径里另写一套放宽条件的判断；
//   - 单条的业务保护错误（*tenantDeleteProtectionError / *billWriteError /
//     *customOrderError / 记录不存在）记为「该项失败」并继续处理下一项；
//   - 数据库等非预期错误立即中止整个事务并返回 500，已做的删除全部回滚，
//     不留下删一半的状态。
package rental

import (
	"errors"
	"fmt"
	"strings"

	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	// batchMaxRawIDs 一次请求体里最多接受多少个 ID（防超大请求）。
	batchMaxRawIDs = 5000
	// batchMaxIDs 去重后单次最多实际处理多少条。
	batchMaxIDs = 500
)

// BatchItemFailure 批量操作中某一条未能处理的明细。
type BatchItemFailure struct {
	ID     uint   `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// BatchResult 批量操作的统一返回体：总数、成功数、成功 ID 列表与失败明细。
type BatchResult struct {
	Total      int                `json:"total"`
	Success    int                `json:"success"`
	SuccessIDs []uint             `json:"success_ids"`
	Failed     []BatchItemFailure `json:"failed"`
}

func newBatchResult(total int) *BatchResult {
	return &BatchResult{
		Total:      total,
		SuccessIDs: make([]uint, 0, total),
		Failed:     make([]BatchItemFailure, 0),
	}
}

func (r *BatchResult) addSuccess(id uint) {
	r.Success++
	r.SuccessIDs = append(r.SuccessIDs, id)
}

func (r *BatchResult) addFailure(id uint, name, reason string) {
	r.Failed = append(r.Failed, BatchItemFailure{ID: id, Name: name, Reason: reason})
}

// bindBatchNames 解析按文件名操作的批量请求（备份、导出存档等）里的 names 并去重。
func bindBatchNames(c *gin.Context, emptyMessage string) ([]string, bool) {
	var req struct {
		Names []string `json:"names"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorBadRequest(c, emptyMessage)
		return nil, false
	}
	seen := make(map[string]struct{}, len(req.Names))
	names := make([]string, 0, len(req.Names))
	for _, raw := range req.Names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	if len(names) == 0 {
		response.ErrorBadRequest(c, emptyMessage)
		return nil, false
	}
	if len(names) > batchMaxIDs {
		response.ErrorBadRequest(c, fmt.Sprintf("单次最多处理 %d 条记录", batchMaxIDs))
		return nil, false
	}
	return names, true
}

// bindBatchIDs 解析批量请求体里的 ids 并去重；返回 false 时已写出 400。
func bindBatchIDs(c *gin.Context, emptyMessage string) ([]uint, bool) {
	var req struct {
		IDs []uint `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorBadRequest(c, emptyMessage)
		return nil, false
	}
	return normalizeBatchIDs(c, req.IDs, emptyMessage)
}

// normalizeBatchIDs 校验并去重批量 ID；批量请求还带其它字段（如撤回理由）时，
// 由调用方自行绑定请求体后再调这里。
func normalizeBatchIDs(c *gin.Context, raw []uint, emptyMessage string) ([]uint, bool) {
	if len(raw) > batchMaxRawIDs {
		response.ErrorBadRequest(c, "单次选择的记录数量过多")
		return nil, false
	}
	ids := uniqueMeterIDs(raw)
	if len(ids) == 0 {
		response.ErrorBadRequest(c, emptyMessage)
		return nil, false
	}
	if len(ids) > batchMaxIDs {
		response.ErrorBadRequest(c, fmt.Sprintf("单次最多处理 %d 条记录", batchMaxIDs))
		return nil, false
	}
	return ids, true
}

// batchLedgerPermReason 按「对象所属台账」复核模块档位（与 requireLedgerWrite 同一口径），
// 通过返回空串，否则返回可直接展示给用户的原因。不可见台账统一按「不存在或无权操作」
// 处理，不泄漏其它台账里记录是否存在。
func batchLedgerPermReason(db *gorm.DB, c *gin.Context, ledgerID uint, module, tier string) string {
	userID := c.GetUint("userID")
	if !containsLedger(activeLedgerIDsOrNil(db, userID), ledgerID) {
		return "记录不存在或无权操作"
	}
	if permRank[ledgerPerms(db, userID, ledgerID)[module]] < permRank[tier] {
		return "没有该台账「" + moduleNames[module] + "」模块的" + batchTierLabel(tier) + "权限"
	}
	return ""
}

func batchTierLabel(tier string) string {
	switch tier {
	case PermFull:
		return "管理"
	case PermEdit:
		return "操作"
	default:
		return "查看"
	}
}

// batchBusinessReason 把单条删除的业务保护错误转成展示文案。
// 返回 handled=false 表示这是非预期错误（数据库失败等），调用方应中止事务并返回 500。
func batchBusinessReason(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var protected *tenantDeleteProtectionError
	if errors.As(err, &protected) && protected.message != "" {
		return protected.message, true
	}
	var writeErr *billWriteError
	if errors.As(err, &writeErr) && writeErr.message != "" {
		return writeErr.message, true
	}
	var orderErr *customOrderError
	if errors.As(err, &orderErr) && orderErr.message != "" {
		return orderErr.message, true
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, errDeleteTargetChanged) {
		return "记录不存在或已被删除", true
	}
	return "", false
}

// batchDisplayName 拼接批量失败明细里的对象名称：优先用可读标签，缺省时退回 #ID。
func batchDisplayName(name string, id uint) string {
	if name != "" {
		return name
	}
	return fmt.Sprintf("#%d", id)
}