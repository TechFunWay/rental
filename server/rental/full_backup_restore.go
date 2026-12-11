package rental

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/audit"
	"smallgo/server/config"
	"smallgo/server/logger"
	"smallgo/server/maintenance"
	"smallgo/server/response"
	"smallgo/server/scheduler"
)

var (
	fullBackupGate              sync.RWMutex
	fullBackupWriteGate         sync.RWMutex
	fullBackupRestoring         atomic.Bool
	fullBackupMaintenanceLocked atomic.Bool
	fullBackupRestoreRunning    int32
	fullBackupRename            = os.Rename
	fullBackupExitHook          = defaultFullBackupExit
)

func init() {
	maintenance.Register(FullBackupMaintenanceMiddleware())
}

func defaultFullBackupExit() {
	time.Sleep(300 * time.Millisecond)
	logger.Info("全盘备份恢复完成，进程退出等待重启")
	os.Exit(0)
}

// FullBackupMaintenanceMiddleware 在全盘备份恢复换库期间阻止新请求，并等待在途请求结束。
func FullBackupMaintenanceMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestPath := c.Request.URL.Path
		if strings.HasSuffix(requestPath, "/api/health") || (c.Request.Method == http.MethodPost && isFullBackupRestorePath(requestPath)) {
			c.Next()
			return
		}
		if fullBackupRestoring.Load() {
			response.Error(c, http.StatusServiceUnavailable, http.StatusServiceUnavailable, "系统正在恢复全盘备份，请稍后重试")
			return
		}
		fullBackupGate.RLock()
		defer fullBackupGate.RUnlock()
		// 创建全盘备份的 handler 自己会取写锁；这里若再持读锁就会死锁。
		if c.Request.Method == http.MethodPost && isFullBackupCreatePath(requestPath) {
			c.Next()
			return
		}
		if isFullBackupWriteMethod(c.Request.Method) {
			fullBackupWriteGate.RLock()
			defer fullBackupWriteGate.RUnlock()
		}
		c.Next()
	}
}

func isFullBackupRestorePath(requestPath string) bool {
	return strings.Contains(requestPath, "/api/rental/backups/full/") && strings.HasSuffix(requestPath, "/restore")
}

func isFullBackupCreatePath(requestPath string) bool {
	return strings.HasSuffix(requestPath, "/api/rental/backups/full")
}

func isFullBackupWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func beginFullBackupMaintenance() func() {
	fullBackupRestoring.Store(true)
	fullBackupGate.Lock()
	fullBackupWriteGate.Lock()
	fullBackupMaintenanceLocked.Store(true)
	var once sync.Once
	return func() {
		once.Do(func() {
			fullBackupRestoring.Store(false)
			fullBackupWriteGate.Unlock()
			fullBackupGate.Unlock()
			fullBackupMaintenanceLocked.Store(false)
		})
	}
}

func resetFullBackupMaintenanceForTest() {
	fullBackupRestoring.Store(false)
	if fullBackupMaintenanceLocked.Swap(false) {
		fullBackupWriteGate.Unlock()
		fullBackupGate.Unlock()
	}
	scheduler.Resume()
}

func handleRestoreFullBackup(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !atomic.CompareAndSwapInt32(&fullBackupRestoreRunning, 0, 1) {
			response.Error(c, http.StatusConflict, http.StatusConflict, "上一次全盘备份恢复尚未结束，请稍后再试")
			return
		}
		defer atomic.StoreInt32(&fullBackupRestoreRunning, 0)
		name := c.Param("name")
		if !fullBackupNamePattern.MatchString(name) {
			response.ErrorBadRequest(c, "无效的全盘备份文件名")
			return
		}
		source := filepath.Join(fullBackupsDir(), name)
		if _, err := os.Stat(source); err != nil {
			response.ErrorNotFound(c, "全盘备份不存在")
			return
		}
		logFullBackupRestoreEvent("restore_started", c, source, "", nil)
		staging, err := prepareFullBackupRestore(source)
		if err != nil {
			logFullBackupRestoreEvent("restore_failed", c, source, "", err)
			response.ErrorBadRequest(c, "全盘备份校验失败："+err.Error())
			return
		}
		preserveStaging := false
		defer func() {
			if !preserveStaging {
				_ = os.RemoveAll(staging)
			}
		}()

		preBackup, err := executeFullBackupRestore(c, db, staging, source)
		if err != nil {
			logFullBackupRestoreEvent("restore_failed", c, source, preBackup, err)
			var rollbackErr *fullBackupRollbackError
			if errors.As(err, &rollbackErr) {
				// 回滚失败时保留暂存目录与 .restore-old-* 现场，维护闸继续保持
				// 锁定；此时不能自动退出后让守护进程重新开放写入。
				preserveStaging = true
				logger.Error("全盘备份恢复未完整回滚，维护闸保持锁定；暂存目录=%s；错误=%v", staging, err)
				response.ErrorInternal(c, fmt.Sprintf("恢复失败且未完整回滚，维护闸保持锁定；现场暂存目录：%s；%v", staging, err))
				return
			}
			if fullBackupMaintenanceLocked.Load() {
				// 关库后的失败必须重启，避免继续使用已关闭的连接。
				go fullBackupExitHook()
				response.ErrorInternal(c, "恢复失败，已回滚到恢复前数据，服务将重启："+err.Error())
				return
			}
			response.ErrorInternal(c, "恢复失败，数据未变更："+err.Error())
			return
		}
		logFullBackupRestoreEvent("restore_succeeded", c, source, preBackup, nil)
		go fullBackupExitHook()
		restarting := config.C.DeviceType == "fnos" || config.C.DeviceType == "docker"
		response.Success(c, gin.H{"ok": true, "pre_backup": preBackup, "restarting": restarting})
	}
}

func logFullBackupRestoreEvent(stage string, c *gin.Context, source, preBackup string, err error) {
	result := "success"
	if err != nil {
		result = "failed: " + err.Error()
	}
	if preBackup == "" {
		preBackup = "none"
	}
	logger.Audit("event=%s operator=%d(%s) source_archive=%s pre_snapshot=%s result=%s",
		stage, currentUserID(c), c.GetString("username"), source, preBackup, result)
}

func prepareFullBackupRestore(source string) (string, error) {
	if _, err := verifyFullBackupArchive(source); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(config.C.DataDir, ".fullbackup-restore-*")
	if err != nil {
		return "", fmt.Errorf("创建恢复临时目录失败: %w", err)
	}
	if err := extractFullBackupArchive(source, staging); err != nil {
		_ = os.RemoveAll(staging)
		return "", err
	}
	return staging, nil
}

func extractFullBackupArchive(source, staging string) error {
	reader, err := zip.OpenReader(source)
	if err != nil {
		return err
	}
	defer reader.Close()
	for _, entry := range reader.File {
		if entry.Name == fullBackupManifestPath {
			continue
		}
		if err := validateFullBackupArchivePath(entry.Name); err != nil {
			return err
		}
		if entry.Flags&1 != 0 || !entry.Mode().IsRegular() {
			return fmt.Errorf("全盘备份拒绝加密或特殊条目: %s", entry.Name)
		}
		target, err := secureFullBackupJoin(staging, entry.Name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		entryReader, err := entry.Open()
		if err != nil {
			_ = out.Close()
			return err
		}
		_, copyErr := io.Copy(out, entryReader)
		readerCloseErr := entryReader.Close()
		syncErr := out.Sync()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if readerCloseErr != nil {
			return readerCloseErr
		}
		if syncErr != nil {
			return syncErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	for _, dir := range []string{
		filepath.Join(staging, fullBackupAttachmentsPath),
		filepath.Join(staging, fullBackupContractsPath),
		filepath.Join(staging, fullBackupUploadsPath),
		filepath.Join(staging, fullBackupExportsPath),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func secureFullBackupJoin(root, rel string) (string, error) {
	full := filepath.Join(root, filepath.FromSlash(rel))
	check, err := filepath.Rel(root, full)
	if err != nil {
		return "", err
	}
	if check == ".." || strings.HasPrefix(check, ".."+string(os.PathSeparator)) || filepath.IsAbs(check) {
		return "", fmt.Errorf("归档路径越界: %s", rel)
	}
	return full, nil
}

func executeFullBackupRestore(c *gin.Context, db *gorm.DB, staging, sourceName string) (preBackup string, err error) {
	if db == nil {
		return "", fmt.Errorf("数据库未就绪")
	}
	release := beginFullBackupMaintenance()
	keepMaintenance := false
	resumeScheduler := pauseFullBackupScheduler()
	defer func() {
		if !keepMaintenance {
			release()
			resumeScheduler()
		}
	}()

	preBackup, err = createFullBackupArchiveLocked(db, "pre_restore")
	if err != nil {
		return "", fmt.Errorf("创建恢复前全盘快照失败: %w", err)
	}
	audit.Log(db, c, "full_backup_restore", "backup", 0,
		fmt.Sprintf("%s（恢复前快照 %s）", sourceName, preBackup))

	if err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error; err != nil {
		return preBackup, fmt.Errorf("关库前检查点失败: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return preBackup, fmt.Errorf("获取数据库连接失败: %w", err)
	}
	keepMaintenance = true
	if err := sqlDB.Close(); err != nil {
		return preBackup, fmt.Errorf("关闭数据库连接失败: %w", err)
	}
	if err := swapFullBackupTargets(staging); err != nil {
		return preBackup, err
	}
	logger.Info("全盘备份 %s 恢复完成，操作人 %d，恢复前快照 %s", sourceName, currentUserID(c), preBackup)
	return preBackup, nil
}

type fullBackupSwapTarget struct {
	Target    string `json:"target"`
	Staged    string `json:"staged"`
	Old       string `json:"old,omitempty"`
	Existed   bool   `json:"existed"`
	OldMoved  bool   `json:"old_moved"`
	Installed bool   `json:"installed"`
}

type fullBackupRollbackError struct {
	Err      error
	Problems []string
}

func (e *fullBackupRollbackError) Error() string {
	return "恢复失败且未完整回滚；" + strings.Join(e.Problems, "；")
}

func (e *fullBackupRollbackError) Unwrap() error { return e.Err }

func fullBackupSwapFailure(action string, cause error, journal *fullBackupRestoreJournal) error {
	journal.Phase = fullBackupRestorePhaseRollingBack
	journal.LastError = cause.Error()
	if err := writeFullBackupRestoreJournal(journal); err != nil {
		logger.Error("更新全盘恢复回滚日志失败 %s: %v", fullBackupRestoreJournalPath(), err)
	}
	rollbackErr := rollbackFullBackupSwap(journal.Targets)
	if rollbackErr != nil {
		journal.Phase = fullBackupRestorePhaseRollbackFailed
		journal.LastError = errors.Join(cause, rollbackErr).Error()
		var typedRollbackErr *fullBackupRollbackError
		if errors.As(rollbackErr, &typedRollbackErr) {
			journal.Problems = typedRollbackErr.Problems
		}
		journalErr := writeFullBackupRestoreJournal(journal)
		blockErr := writeFullBackupRestoreBlockMarker(journal)
		if journalErr != nil {
			logger.Error("持久化全盘恢复回滚失败日志失败 %s: %v", fullBackupRestoreJournalPath(), journalErr)
		}
		if blockErr != nil {
			logger.Error("持久化全盘恢复阻断标记失败 %s: %v", fullBackupRestoreBlockedPath(), blockErr)
		}
		return fmt.Errorf("%s: %w", action, errors.Join(cause, rollbackErr, journalErr, blockErr))
	}
	journal.Phase = fullBackupRestorePhaseRolledBack
	journal.LastError = ""
	journal.Problems = nil
	if err := writeFullBackupRestoreJournal(journal); err != nil {
		logger.Error("更新全盘恢复已回滚日志失败 %s: %v", fullBackupRestoreJournalPath(), err)
	}
	_ = os.RemoveAll(journal.StagingRoot)
	_ = os.Remove(fullBackupRestoreBlockedPath())
	if err := os.Remove(fullBackupRestoreJournalPath()); err != nil && !os.IsNotExist(err) {
		logger.Error("清理全盘恢复日志失败 %s: %v", fullBackupRestoreJournalPath(), err)
	}
	return fmt.Errorf("%s: %w", action, cause)
}

func swapFullBackupTargets(staging string) error {
	stagingAbs, err := filepath.Abs(staging)
	if err != nil {
		return fmt.Errorf("解析恢复暂存目录失败: %w", err)
	}
	dataDirAbs, err := filepath.Abs(config.C.DataDir)
	if err != nil {
		return fmt.Errorf("解析数据目录失败: %w", err)
	}
	if !fullBackupPathWithin(dataDirAbs, stagingAbs) || stagingAbs == dataDirAbs {
		return fmt.Errorf("恢复暂存目录必须位于数据目录内: %s", staging)
	}

	targets := fullBackupTargetsForStaging(stagingAbs)
	if err := validateFullBackupRestoreTargetPaths(stagingAbs, targets); err != nil {
		return err
	}
	suffix := time.Now().Format("20060102_150405.000000000")
	for i := range targets {
		if err := os.MkdirAll(filepath.Dir(targets[i].Target), 0o700); err != nil {
			return err
		}
		stagedInfo, err := os.Lstat(targets[i].Staged)
		if err != nil {
			return fmt.Errorf("恢复暂存文件不存在: %s", targets[i].Staged)
		}
		if stagedInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("恢复暂存目标不能是符号链接: %s", targets[i].Staged)
		}
		if i == 0 && !stagedInfo.Mode().IsRegular() {
			return fmt.Errorf("恢复暂存数据库不是普通文件: %s", targets[i].Staged)
		}
		if i > 0 && !stagedInfo.IsDir() {
			return fmt.Errorf("恢复暂存目录不是目录: %s", targets[i].Staged)
		}
		if info, err := os.Lstat(targets[i].Target); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("恢复目标不能是符号链接: %s", targets[i].Target)
			}
			targets[i].Old = targets[i].Target + ".restore-old-" + suffix
			targets[i].Existed = true
			if _, err := os.Lstat(targets[i].Old); err == nil {
				return fmt.Errorf("旧数据备份路径已存在: %s", targets[i].Old)
			} else if !os.IsNotExist(err) {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}

	now := time.Now()
	journal := &fullBackupRestoreJournal{
		Version:     fullBackupRestoreJournalVersion,
		Phase:       fullBackupRestorePhaseSwapping,
		DataDir:     dataDirAbs,
		StagingRoot: stagingAbs,
		Targets:     targets,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := writeFullBackupRestoreJournal(journal); err != nil {
		return fmt.Errorf("写入全盘恢复日志失败: %w", err)
	}

	for i := range targets {
		if !targets[i].Existed {
			continue
		}
		if err := fullBackupRename(targets[i].Target, targets[i].Old); err != nil {
			return fullBackupSwapFailure("移走当前数据失败", err, journal)
		}
		bestEffortFullBackupSyncDir(filepath.Dir(targets[i].Target))
		targets[i].OldMoved = true
		if err := writeFullBackupRestoreJournal(journal); err != nil {
			return fullBackupSwapFailure("更新全盘恢复日志失败", err, journal)
		}
	}

	for i := range targets {
		if err := fullBackupRename(targets[i].Staged, targets[i].Target); err != nil {
			return fullBackupSwapFailure("安装恢复数据失败", err, journal)
		}
		bestEffortFullBackupSyncDir(filepath.Dir(targets[i].Staged))
		bestEffortFullBackupSyncDir(filepath.Dir(targets[i].Target))
		targets[i].Installed = true
		if err := writeFullBackupRestoreJournal(journal); err != nil {
			return fullBackupSwapFailure("更新全盘恢复日志失败", err, journal)
		}
	}

	if err := validateInstalledFullBackupTargets(targets); err != nil {
		return fullBackupSwapFailure("验证恢复数据失败", err, journal)
	}
	journal.Phase = fullBackupRestorePhaseInstalled
	if err := writeFullBackupRestoreJournal(journal); err != nil {
		return fullBackupSwapFailure("提交全盘恢复日志失败", err, journal)
	}
	if err := cleanupCommittedFullBackupRestore(journal); err != nil {
		// 新数据已提交，旧数据现场清理失败时保留 installed 日志，交给下次启动重试。
		logger.Error("全盘恢复已提交但旧数据现场清理失败，保留恢复日志 %s: %v", fullBackupRestoreJournalPath(), err)
		return nil
	}
	if err := os.Remove(fullBackupRestoreJournalPath()); err != nil && !os.IsNotExist(err) {
		logger.Error("清理已完成的全盘恢复日志失败 %s: %v", fullBackupRestoreJournalPath(), err)
	}
	return nil
}

func fullBackupTargetsForStaging(staging string) []fullBackupSwapTarget {
	return []fullBackupSwapTarget{
		{Target: config.C.DBPath, Staged: filepath.Join(staging, "database", "rental.db")},
		{Target: attachmentsDir(), Staged: filepath.Join(staging, fullBackupAttachmentsPath)},
		{Target: contractsDir(), Staged: filepath.Join(staging, fullBackupContractsPath)},
		{Target: fullBackupUploadsDir(), Staged: filepath.Join(staging, fullBackupUploadsPath)},
		{Target: fullBackupExportsDir(), Staged: filepath.Join(staging, fullBackupExportsPath)},
	}
}

func validateFullBackupRestoreTargetPaths(staging string, targets []fullBackupSwapTarget) error {
	stagingAbs, err := filepath.Abs(staging)
	if err != nil {
		return err
	}
	paths := make([]string, 0, len(targets))
	for _, target := range targets {
		targetAbs, err := filepath.Abs(target.Target)
		if err != nil {
			return err
		}
		if fullBackupPathWithin(stagingAbs, targetAbs) || fullBackupPathWithin(targetAbs, stagingAbs) {
			return fmt.Errorf("恢复目标不能与暂存目录重叠: %s", target.Target)
		}
		for _, previous := range paths {
			if strings.EqualFold(targetAbs, previous) || fullBackupPathWithin(targetAbs, previous) || fullBackupPathWithin(previous, targetAbs) {
				return fmt.Errorf("恢复目标路径不能重叠: %s 与 %s", previous, target.Target)
			}
		}
		paths = append(paths, targetAbs)
	}
	return nil
}

func rollbackFullBackupSwap(targets []fullBackupSwapTarget) error {
	problems := make([]string, 0)
	errs := make([]error, 0)
	for i := len(targets) - 1; i >= 0; i-- {
		target := &targets[i]
		if target.Existed {
			if target.Old == "" {
				problems = append(problems, fmt.Sprintf("恢复目标缺少旧数据路径 %s", target.Target))
				errs = append(errs, fmt.Errorf("恢复目标缺少旧数据路径 %s", target.Target))
				continue
			}
			oldInfo, oldErr := os.Lstat(target.Old)
			if oldErr == nil {
				if oldInfo.Mode()&os.ModeSymlink != 0 {
					problems = append(problems, fmt.Sprintf("旧数据路径是符号链接，拒绝回滚 %s", target.Old))
					errs = append(errs, fmt.Errorf("旧数据路径是符号链接，拒绝回滚 %s", target.Old))
					continue
				}
				if _, err := os.Lstat(target.Target); err == nil {
					if err := os.RemoveAll(target.Target); err != nil {
						problems = append(problems, fmt.Sprintf("移除新数据失败 %s: %v", target.Target, err))
						errs = append(errs, fmt.Errorf("移除新数据失败 %s: %w", target.Target, err))
						logger.Error("回滚移除新数据失败 %s: %v", target.Target, err)
						continue
					}
				} else if !os.IsNotExist(err) {
					problems = append(problems, fmt.Sprintf("检查新数据失败 %s: %v", target.Target, err))
					errs = append(errs, fmt.Errorf("检查新数据失败 %s: %w", target.Target, err))
					continue
				}
				if err := fullBackupRename(target.Old, target.Target); err != nil {
					problems = append(problems, fmt.Sprintf("恢复旧数据失败，现场保留在 %s（目标 %s）: %v", target.Old, target.Target, err))
					errs = append(errs, fmt.Errorf("恢复旧数据失败 %s -> %s: %w", target.Old, target.Target, err))
					logger.Error("回滚恢复旧数据失败 %s -> %s: %v", target.Old, target.Target, err)
					continue
				}
				bestEffortFullBackupSyncDir(filepath.Dir(target.Target))
				target.OldMoved = false
				target.Installed = false
				continue
			}
			if !os.IsNotExist(oldErr) {
				problems = append(problems, fmt.Sprintf("检查旧数据失败 %s: %v", target.Old, oldErr))
				errs = append(errs, fmt.Errorf("检查旧数据失败 %s: %w", target.Old, oldErr))
				continue
			}
			if target.OldMoved {
				problems = append(problems, fmt.Sprintf("旧数据备份缺失，无法确认回滚 %s（原路径 %s）", target.Old, target.Target))
				errs = append(errs, fmt.Errorf("旧数据备份缺失，无法确认回滚 %s（原路径 %s）", target.Old, target.Target))
				continue
			}
			if _, err := os.Lstat(target.Target); err != nil {
				if os.IsNotExist(err) {
					problems = append(problems, fmt.Sprintf("恢复前数据与旧数据备份均不存在 %s", target.Target))
					errs = append(errs, fmt.Errorf("恢复前数据与旧数据备份均不存在 %s", target.Target))
				} else {
					problems = append(problems, fmt.Sprintf("检查恢复前数据失败 %s: %v", target.Target, err))
					errs = append(errs, fmt.Errorf("检查恢复前数据失败 %s: %w", target.Target, err))
				}
			}
			continue
		}

		if err := os.RemoveAll(target.Target); err != nil {
			problems = append(problems, fmt.Sprintf("移除新数据失败 %s: %v", target.Target, err))
			errs = append(errs, fmt.Errorf("移除新数据失败 %s: %w", target.Target, err))
			logger.Error("回滚移除新数据失败 %s: %v", target.Target, err)
		}
		target.Installed = false
	}
	if len(errs) > 0 {
		return &fullBackupRollbackError{Err: errors.Join(errs...), Problems: problems}
	}
	if err := validateRolledBackFullBackupTargets(targets); err != nil {
		return &fullBackupRollbackError{Err: err, Problems: []string{err.Error()}}
	}
	return nil
}
