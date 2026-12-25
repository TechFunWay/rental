// backup_batch_delete.go — 框架「数据库备份」列表的批量删除（2026-12-25 用户需求）。
//
// 为什么放在实例层而不是 server/backup/backup.go：框架包必须与 smallgo 基线
// 保持一致（scripts/check-sync.sh 会 diff 报漂移），所以批量接口按
// backup_upload.go 的做法，经 App.SetupAdmin 挂到同一个 adminGroup，
// 并套用相同的「备份管理」权限中间件；单条删除的校验（文件名白名单、存在性、
// 逐文件审计日志）在这里原样复刻，口径不变。
package rental

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/apps"
	"smallgo/server/audit"
	"smallgo/server/backup"
	"smallgo/server/config"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/user"
)

// legacyBackupNamePattern 与 server/backup 的 namePattern 一致（该常量未导出）。
var legacyBackupNamePattern = regexp.MustCompile(`^backup_\d{8}_\d{6}(?:-\d+)?\.db$`)

func init() {
	apps.Register(apps.App{
		Name:       "rental_backup_batch_delete",
		SetupAdmin: setupBackupBatchDeleteRoutes,
	})
}

func setupBackupBatchDeleteRoutes(admin *gin.RouterGroup, db *gorm.DB) {
	group := admin.Group("")
	group.Use(user.RequireAdminPerm(db, user.AdminPermBackup))
	group.POST("/backups/batch-delete", handleBatchDeleteLegacyBackup(db))
}

// handleBatchDeleteLegacyBackup 批量删除框架备份列表里的备份文件：
// 文件名必须通过白名单校验，不存在的写进失败明细而不影响其余文件。
func handleBatchDeleteLegacyBackup(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		names, ok := bindBatchNames(c, "请选择要删除的备份")
		if !ok {
			return
		}
		res := newBatchResult(len(names))
		dir := backup.Dir(config.C.DataDir)
		for _, name := range names {
			if !legacyBackupNamePattern.MatchString(name) {
				res.addFailure(0, name, "文件名无效，已跳过")
				continue
			}
			path := filepath.Join(dir, name)
			if _, err := os.Stat(path); err != nil {
				if os.IsNotExist(err) {
					res.addFailure(0, name, "备份不存在或已被删除")
				} else {
					logger.Error("删除备份时读取文件失败 %s: %v", name, err)
					res.addFailure(0, name, "删除失败，请稍后重试")
				}
				continue
			}
			if err := os.Remove(path); err != nil {
				logger.Error("删除备份失败 %s: %v", name, err)
				res.addFailure(0, name, "删除失败："+err.Error())
				continue
			}
			res.Success++
			audit.Log(db, c, "backup_delete", "backup", 0, name)
		}
		audit.Log(db, c, "backup_batch_delete", "backup", 0,
			fmt.Sprintf("批量删除备份：共 %d 个，成功 %d 个，未删除 %d 个", res.Total, res.Success, len(res.Failed)))
		response.Success(c, res)
	}
}