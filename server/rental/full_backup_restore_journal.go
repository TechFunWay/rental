package rental

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"smallgo/server/config"
	"smallgo/server/startuphook"
)

const (
	fullBackupRestoreJournalVersion = 2
	fullBackupRestoreJournalFile    = ".fullbackup_restore_journal.json"
	fullBackupRestoreBlockedFile    = ".fullbackup_restore_blocked"

	fullBackupRestorePhaseSwapping       = "swapping"
	fullBackupRestorePhaseRollingBack    = "rolling_back"
	fullBackupRestorePhaseInstalled      = "installed"
	fullBackupRestorePhaseRolledBack     = "rolled_back"
	fullBackupRestorePhaseRollbackFailed = "rollback_failed"
)

type fullBackupRestoreJournal struct {
	Version     int                    `json:"version"`
	Phase       string                 `json:"phase"`
	DataDir     string                 `json:"data_dir"`
	StagingRoot string                 `json:"staging_root"`
	Targets     []fullBackupSwapTarget `json:"targets"`
	CreatedAt   time.Time              `json:"created_at"`
	UpdatedAt   time.Time              `json:"updated_at"`
	LastError   string                 `json:"last_error,omitempty"`
	Problems    []string               `json:"problems,omitempty"`
}

func init() {
	startuphook.Register("rental_full_backup_restore", RecoverInterruptedFullBackupRestore)
}

func fullBackupRestoreJournalPath() string {
	return filepath.Join(config.C.DataDir, fullBackupRestoreJournalFile)
}

func fullBackupRestoreBlockedPath() string {
	return filepath.Join(config.C.DataDir, fullBackupRestoreBlockedFile)
}

// RecoverInterruptedFullBackupRestore 在打开 SQLite 之前处理上次未完成的全盘恢复。
// 已提交的恢复只做清理；未提交的恢复优先自动回滚；无法确认安全时持久化阻断并拒绝启动。
func RecoverInterruptedFullBackupRestore() error {
	journalPath := fullBackupRestoreJournalPath()
	blockedPath := fullBackupRestoreBlockedPath()

	if _, err := os.Lstat(blockedPath); err == nil {
		return fmt.Errorf("检测到全盘恢复回滚失败阻断标记 %s；已阻止启动以避免打开不完整数据库，请先核对恢复现场", blockedPath)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("检查全盘恢复阻断标记失败 %s: %w", blockedPath, err)
	}

	raw, err := os.ReadFile(journalPath)
	if os.IsNotExist(err) {
		if legacy := findLegacyFullBackupRestoreOldPaths(); len(legacy) > 0 {
			return fmt.Errorf("发现历史全盘恢复现场但没有恢复日志：%s；已阻止启动，请人工核对后恢复或清理", strings.Join(legacy, ", "))
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取全盘恢复日志失败 %s: %w", journalPath, err)
	}

	var journal fullBackupRestoreJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		_ = writeFullBackupAtomicFile(blockedPath, []byte("full backup restore journal is corrupt: "+err.Error()+"\n"))
		return fmt.Errorf("全盘恢复日志损坏 %s: %w；已阻止启动", journalPath, err)
	}
	if err := validateFullBackupRestoreJournal(&journal); err != nil {
		_ = writeFullBackupAtomicFile(blockedPath, []byte("full backup restore journal is invalid: "+err.Error()+"\n"))
		return fmt.Errorf("全盘恢复日志无效 %s: %v；已阻止启动", journalPath, err)
	}

	switch journal.Phase {
	case fullBackupRestorePhaseInstalled:
		if err := validateInstalledFullBackupTargets(journal.Targets); err != nil {
			return fmt.Errorf("全盘恢复日志显示已提交，但恢复目标不完整：%w；已阻止启动", err)
		}
		if err := cleanupCommittedFullBackupRestore(&journal); err != nil {
			return fmt.Errorf("全盘恢复已提交，但旧数据现场清理失败：%w；保留恢复日志并阻止启动", err)
		}
		if err := os.Remove(journalPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清理已完成的全盘恢复日志失败 %s: %w", journalPath, err)
		}
		fmt.Fprintln(os.Stderr, "[全盘恢复] 检测到已提交恢复，已完成现场清理")
		return nil

	case fullBackupRestorePhaseRolledBack:
		if err := validateRolledBackFullBackupTargets(journal.Targets); err != nil {
			return fmt.Errorf("全盘恢复日志显示已回滚，但恢复前数据不完整：%w；已阻止启动", err)
		}
		_ = os.RemoveAll(journal.StagingRoot)
		_ = os.Remove(blockedPath)
		if err := os.Remove(journalPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清理已回滚的全盘恢复日志失败 %s: %w", journalPath, err)
		}
		return nil

	case fullBackupRestorePhaseRollbackFailed:
		if err := writeFullBackupRestoreBlockMarker(&journal); err != nil {
			return fmt.Errorf("全盘恢复此前回滚失败，且阻断标记写入失败：%w；已阻止启动", err)
		}
		return fmt.Errorf("全盘恢复此前回滚失败，恢复日志 %s 与现场已保留；已阻止启动", journalPath)

	case fullBackupRestorePhaseSwapping, fullBackupRestorePhaseRollingBack:
		if err := rollbackFullBackupSwap(journal.Targets); err != nil {
			journal.Phase = fullBackupRestorePhaseRollbackFailed
			journal.UpdatedAt = time.Now()
			journal.LastError = err.Error()
			var rollbackErr *fullBackupRollbackError
			if errors.As(err, &rollbackErr) {
				journal.Problems = rollbackErr.Problems
			}
			journalErr := writeFullBackupRestoreJournal(&journal)
			blockErr := writeFullBackupRestoreBlockMarker(&journal)
			return fmt.Errorf("启动前自动回滚全盘恢复失败，已阻止打开数据库：%w", errors.Join(err, journalErr, blockErr))
		}
		if err := validateRolledBackFullBackupTargets(journal.Targets); err != nil {
			journal.Phase = fullBackupRestorePhaseRollbackFailed
			journal.UpdatedAt = time.Now()
			journal.LastError = err.Error()
			journal.Problems = []string{err.Error()}
			journalErr := writeFullBackupRestoreJournal(&journal)
			blockErr := writeFullBackupRestoreBlockMarker(&journal)
			return fmt.Errorf("启动前回滚后数据校验失败，已阻止打开数据库：%w", errors.Join(err, journalErr, blockErr))
		}

		journal.Phase = fullBackupRestorePhaseRolledBack
		journal.UpdatedAt = time.Now()
		journal.LastError = ""
		journal.Problems = nil
		if err := writeFullBackupRestoreJournal(&journal); err != nil {
			return fmt.Errorf("恢复前数据已回滚，但更新全盘恢复日志失败：%w；已阻止启动", err)
		}
		_ = os.RemoveAll(journal.StagingRoot)
		_ = os.Remove(blockedPath)
		if err := os.Remove(journalPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清理已回滚的全盘恢复日志失败 %s: %w", journalPath, err)
		}
		fmt.Fprintln(os.Stderr, "[全盘恢复] 检测到未完成恢复，已自动回滚到恢复前数据")
		return nil

	default:
		_ = writeFullBackupAtomicFile(blockedPath, []byte("unknown full backup restore phase: "+journal.Phase+"\n"))
		return fmt.Errorf("全盘恢复日志阶段无法识别 %q；已阻止启动", journal.Phase)
	}
}

func validateFullBackupRestoreJournal(journal *fullBackupRestoreJournal) error {
	if journal == nil {
		return fmt.Errorf("日志为空")
	}
	if journal.Version != 1 && journal.Version != fullBackupRestoreJournalVersion {
		return fmt.Errorf("不支持的日志版本 %d", journal.Version)
	}
	switch journal.Phase {
	case fullBackupRestorePhaseSwapping, fullBackupRestorePhaseRollingBack,
		fullBackupRestorePhaseInstalled, fullBackupRestorePhaseRolledBack,
		fullBackupRestorePhaseRollbackFailed:
	default:
		return fmt.Errorf("未知日志阶段 %q", journal.Phase)
	}
	dataDir, err := filepath.Abs(config.C.DataDir)
	if err != nil {
		return err
	}
	journalDataDir, err := filepath.Abs(journal.DataDir)
	if err != nil {
		return err
	}
	if journalDataDir != dataDir {
		return fmt.Errorf("日志数据目录 %s 与当前数据目录 %s 不一致", journal.DataDir, config.C.DataDir)
	}
	stagingRoot, err := filepath.Abs(journal.StagingRoot)
	if err != nil {
		return err
	}
	if !fullBackupPathWithin(dataDir, stagingRoot) || stagingRoot == dataDir {
		return fmt.Errorf("恢复暂存目录必须位于当前数据目录内: %s", journal.StagingRoot)
	}
	expectedTargetCount := 3
	if journal.Version == fullBackupRestoreJournalVersion {
		expectedTargetCount = 5
	}
	if len(journal.Targets) != expectedTargetCount {
		return fmt.Errorf("恢复目标数量应为 %d，实际为 %d", expectedTargetCount, len(journal.Targets))
	}

	targetSpecs := fullBackupTargetsForStaging(stagingRoot)
	expectedTargets := make([]string, expectedTargetCount)
	expectedStaged := make([]string, expectedTargetCount)
	for i := 0; i < expectedTargetCount; i++ {
		expectedTargets[i] = targetSpecs[i].Target
		expectedStaged[i] = targetSpecs[i].Staged
	}
	for i := range journal.Targets {
		target := &journal.Targets[i]
		wantTarget, err := filepath.Abs(expectedTargets[i])
		if err != nil {
			return err
		}
		gotTarget, err := filepath.Abs(target.Target)
		if err != nil {
			return err
		}
		if gotTarget != wantTarget {
			return fmt.Errorf("恢复目标 %d 路径不匹配: %s", i, target.Target)
		}
		gotStaged, err := filepath.Abs(target.Staged)
		if err != nil {
			return err
		}
		if gotStaged != expectedStaged[i] {
			return fmt.Errorf("恢复暂存目标 %d 路径不匹配: %s", i, target.Staged)
		}
		if target.Existed {
			if target.Old == "" {
				return fmt.Errorf("恢复目标 %d 缺少旧数据路径", i)
			}
			gotOld, err := filepath.Abs(target.Old)
			if err != nil {
				return err
			}
			if filepath.Dir(gotOld) != filepath.Dir(gotTarget) ||
				!strings.HasPrefix(filepath.Base(gotOld), filepath.Base(gotTarget)+".restore-old-") {
				return fmt.Errorf("恢复目标 %d 的旧数据路径无效: %s", i, target.Old)
			}
		} else if target.Old != "" {
			return fmt.Errorf("恢复目标 %d 原本不存在但记录了旧数据路径", i)
		}
	}
	if err := validateFullBackupRestoreTargetPaths(stagingRoot, journal.Targets); err != nil {
		return err
	}
	return nil
}

func writeFullBackupRestoreJournal(journal *fullBackupRestoreJournal) error {
	if journal == nil {
		return fmt.Errorf("全盘恢复日志为空")
	}
	journal.UpdatedAt = time.Now()
	raw, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFullBackupAtomicFile(fullBackupRestoreJournalPath(), raw)
}

func writeFullBackupRestoreBlockMarker(journal *fullBackupRestoreJournal) error {
	raw, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFullBackupAtomicFile(fullBackupRestoreBlockedPath(), raw)
}

// writeFullBackupAtomicFile 先写同目录临时文件再 rename。文件与目录 fsync 尽力而为，
// 避免部分 NAS/Windows 文件系统仅因不支持 fsync 而无法恢复。
func writeFullBackupAtomicFile(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tempPath)
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		fmt.Fprintf(os.Stderr, "[全盘恢复] 同步文件失败（继续）%s: %v\n", tempPath, err)
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	committed = true
	bestEffortFullBackupSyncDir(dir)
	return nil
}

func bestEffortFullBackupSyncDir(dir string) {
	file, err := os.Open(dir)
	if err != nil {
		return
	}
	defer file.Close()
	_ = file.Sync()
}

func cleanupCommittedFullBackupRestore(journal *fullBackupRestoreJournal) error {
	errs := make([]error, 0)
	for _, target := range journal.Targets {
		if target.Existed && target.Old != "" {
			if err := os.RemoveAll(target.Old); err != nil {
				errs = append(errs, fmt.Errorf("清理旧数据失败 %s: %w", target.Old, err))
			}
		}
	}
	if journal.StagingRoot != "" {
		_ = os.RemoveAll(journal.StagingRoot)
	}
	_ = os.Remove(fullBackupRestoreBlockedPath())
	return errors.Join(errs...)
}

func validateInstalledFullBackupTargets(targets []fullBackupSwapTarget) error {
	if !validFullBackupRestoreTargetCount(len(targets)) {
		return fmt.Errorf("恢复目标数量不完整")
	}
	for i, target := range targets {
		info, err := os.Lstat(target.Target)
		if err != nil {
			return fmt.Errorf("已提交恢复目标不可用 %s: %w", target.Target, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("已提交恢复目标不能是符号链接: %s", target.Target)
		}
		if i == 0 {
			if !info.Mode().IsRegular() || info.Size() == 0 {
				return fmt.Errorf("已提交数据库为空或不是普通文件: %s", target.Target)
			}
			if err := validateFullBackupSQLiteHeader(target.Target); err != nil {
				return err
			}
		} else if !info.IsDir() {
			return fmt.Errorf("已提交目录目标不是目录: %s", target.Target)
		}
	}
	return nil
}

func validateRolledBackFullBackupTargets(targets []fullBackupSwapTarget) error {
	if !validFullBackupRestoreTargetCount(len(targets)) {
		return fmt.Errorf("恢复目标数量不完整")
	}
	for i, target := range targets {
		info, err := os.Lstat(target.Target)
		if !target.Existed {
			if err == nil {
				return fmt.Errorf("回滚后目标仍存在: %s", target.Target)
			}
			if !os.IsNotExist(err) {
				return fmt.Errorf("检查回滚目标失败 %s: %w", target.Target, err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("恢复前目标不可用 %s: %w", target.Target, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("恢复前目标不能是符号链接: %s", target.Target)
		}
		if i == 0 {
			if !info.Mode().IsRegular() || info.Size() == 0 {
				return fmt.Errorf("恢复前数据库为空或不是普通文件: %s", target.Target)
			}
			if err := validateFullBackupSQLiteHeader(target.Target); err != nil {
				return err
			}
		} else if !info.IsDir() {
			return fmt.Errorf("恢复前目录目标不是目录: %s", target.Target)
		}
	}
	return nil
}

func validFullBackupRestoreTargetCount(count int) bool {
	// v1 日志只有数据库、附件、合同三项目标；v2 起还覆盖上传与导出树。
	return count == 3 || count == 5
}

func validateFullBackupSQLiteHeader(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	header := make([]byte, 16)
	if _, err := io.ReadFull(file, header); err != nil {
		return fmt.Errorf("读取数据库文件头失败 %s: %w", path, err)
	}
	if string(header) != "SQLite format 3\x00" {
		return fmt.Errorf("数据库文件头无效: %s", path)
	}
	return nil
}

func fullBackupPathWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func findLegacyFullBackupRestoreOldPaths() []string {
	found := make([]string, 0)
	for _, target := range []string{config.C.DBPath, attachmentsDir(), contractsDir(), fullBackupUploadsDir(), fullBackupExportsDir()} {
		dir := filepath.Dir(target)
		prefix := filepath.Base(target) + ".restore-old-"
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), prefix) {
				found = append(found, filepath.Join(dir, entry.Name()))
			}
		}
	}
	return found
}
