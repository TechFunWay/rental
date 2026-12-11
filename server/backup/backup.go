// Package backup 提供数据库备份管理：手动/自动创建 SQLite 快照、列表、
// 下载与删除，并按保留数量自动清理。
//
// 备份文件放在 <data-dir>/backups 下，命名为 backup_YYYYMMDD_HHMMSS.db，
// 由 SQLite 的 VACUUM INTO 生成一致性快照（WAL 模式下也安全）。
package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"smallgo/server/audit"
	"smallgo/server/config"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/scheduler"
	"smallgo/server/sysconfig"
	"smallgo/server/version"
)

const (
	dirName             = "backups"
	restoreAuditLogName = "backup-restore-audit.log"
)

// backup_YYYYMMDD_HHMMSS.db；同秒多次备份时追加 -N 序号（见 Create）。
var namePattern = regexp.MustCompile(`^backup_\d{8}_\d{6}(?:-\d+)?\.db$`)

var (
	dbRef   *gorm.DB
	dataRef string
)

// RestoreHooks 让实例层在旧 .db 文件级恢复期间接入自己的维护闸与业务 schema
// 校验。框架包不能反向导入业务包，因此在 rental 初始化时注册；未注册时
// Restore 仍至少执行 SQLite 完整性、users 表和版本降级检查。
type RestoreHooks struct {
	Before   func() (release func(), err error)
	Validate func(path string) error
}

var restoreHooks struct {
	sync.RWMutex
	value RestoreHooks
}

// RegisterRestoreHooks 注册旧 .db 恢复的维护闸和备份校验器。应在进程启动期
// 调用；运行时替换主要用于测试。
func RegisterRestoreHooks(hooks RestoreHooks) {
	restoreHooks.Lock()
	restoreHooks.value = hooks
	restoreHooks.Unlock()
}

func currentRestoreHooks() RestoreHooks {
	restoreHooks.RLock()
	hooks := restoreHooks.value
	restoreHooks.RUnlock()
	return hooks
}

// RestoreFailure 表示恢复失败。RestartRequired 为 true 时主库连接已经关闭，
// 当前进程必须退出重启，不能继续对外服务。
type RestoreFailure struct {
	Err             error
	RestartRequired bool
}

func (e *RestoreFailure) Error() string { return e.Err.Error() }
func (e *RestoreFailure) Unwrap() error { return e.Err }

// 下列函数变量是失败路径的测试接缝；生产环境使用默认实现。
var (
	restoreCopyFile   = copyFile
	restoreRename     = os.Rename
	restoreCheckpoint = func(db *gorm.DB) error {
		return db.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error
	}
	restoreReopen = func(path string) (*gorm.DB, error) {
		return database.InitDB(path)
	}
)

// Dir 返回备份目录路径并确保存在。
func Dir(dataDir string) string {
	dir := filepath.Join(dataDir, dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logger.Error("创建备份目录失败: %v", err)
	}
	return dir
}

// Create 生成一个一致性数据库快照，返回文件名。
// 时间戳精确到秒，同秒内再次备份时自动追加 -1/-2 序号避免覆盖。
func Create(db *gorm.DB, dataDir string) (string, error) {
	dir := Dir(dataDir)
	base := "backup_" + time.Now().Format("20060102_150405")
	target := filepath.Join(dir, base+".db")
	if _, err := os.Stat(target); err == nil {
		for i := 1; ; i++ {
			name := fmt.Sprintf("%s-%d.db", base, i)
			p := filepath.Join(dir, name)
			if _, err := os.Stat(p); os.IsNotExist(err) {
				target = p
				break
			}
			if i >= 99 {
				return "", fmt.Errorf("备份文件名冲突过多")
			}
		}
	}
	if err := db.Exec("VACUUM INTO ?", target).Error; err != nil {
		return "", fmt.Errorf("VACUUM INTO 失败: %w", err)
	}
	return filepath.Base(target), nil
}

// Item 是备份文件的列表视图。
type Item struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

// List 返回全部备份，新在前。
func List(dataDir string) ([]Item, error) {
	entries, err := os.ReadDir(Dir(dataDir))
	if err != nil {
		return nil, err
	}
	items := make([]Item, 0)
	for _, e := range entries {
		if e.IsDir() || !namePattern.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, Item{
			Name:      e.Name(),
			Size:      info.Size(),
			CreatedAt: info.ModTime(),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name > items[j].Name })
	return items, nil
}

// Prune 按保留数量清理最旧的备份，返回删除的文件数。
func Prune(dataDir string, keep int) (int, error) {
	if keep < 1 {
		keep = 1
	}
	items, err := List(dataDir)
	if err != nil {
		return 0, err
	}
	removed := 0
	for i := keep; i < len(items); i++ {
		if err := os.Remove(filepath.Join(Dir(dataDir), items[i].Name)); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// Restore 用指定备份覆盖当前 GORM 连接实际使用的 SQLite 主库，返回恢复前
// 自动创建的安全备份名。本入口是旧版「仅数据库」恢复：只替换主库文件，
// 不恢复附件、合同、上传文件或整机配置，不能用于换机迁移；换机必须使用
// 全盘备份恢复。恢复会在维护闸下校验备份、checkpoint 后关库、原子替换，
// 写入恢复结果审计并在重新打开后再次校验；关库后的失败返回错误并安排
// 进程重启。文件安装成功只表示「恢复已接受」，最终结果需等重启迁移完成。
func Restore(dataDir, backupName string) (preBackup string, err error) {
	return restoreWithContext(nil, dataDir, backupName)
}

// restoreWithContext 保留请求身份，使关库前的 intent 与关库后的 result 都能
// 追溯到操作人。c 为 nil 时用于非 HTTP 调用（例如运维脚本或测试）。
func restoreWithContext(c *gin.Context, dataDir, backupName string) (preBackup string, err error) {
	if dbRef == nil {
		return "", fmt.Errorf("数据库未就绪")
	}
	if !namePattern.MatchString(backupName) {
		return "", fmt.Errorf("无效的备份文件名")
	}
	src := filepath.Join(Dir(dataDir), backupName)
	if info, err := os.Stat(src); err != nil {
		return "", fmt.Errorf("备份不存在")
	} else if !info.Mode().IsRegular() {
		return "", fmt.Errorf("备份不是普通文件")
	}

	target, err := resolveRestoreTarget(dbRef)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(target); err != nil {
		return "", fmt.Errorf("找不到主数据库文件: %w", err)
	} else if !info.Mode().IsRegular() {
		return "", fmt.Errorf("主数据库不是普通文件")
	}

	hooks := currentRestoreHooks()
	var release func()
	if hooks.Before != nil {
		release, err = hooks.Before()
		if err != nil {
			return "", err
		}
		if release == nil {
			release = func() {}
		}
	}
	keepMaintenance := false
	defer func() {
		if !keepMaintenance && release != nil {
			release()
		}
	}()

	validate := hooks.Validate
	if validate == nil {
		validate = func(path string) error {
			return ValidateSQLiteDatabase(path, []string{"users"}, version.Version)
		}
	}
	intentRecorded := false
	defer func() {
		if !intentRecorded || err == nil {
			return
		}
		detail := fmt.Sprintf("status=failed; source=%s; pre_backup=%s; target=%s; restart_required=%t; error=%v", backupName, preBackup, target, isRestartRequired(err), err)
		if auditErr := recordRestoreResult(dbRef, c, dataDir, "backup_restore", detail); auditErr != nil {
			logger.Error("恢复失败结果审计写入失败: %v", auditErr)
		}
	}()

	intentDetail := fmt.Sprintf("status=intent; source=%s; target=%s; restart_required=true; migration=pending_restart", backupName, target)
	if auditErr := writeRestoreAudit(dbRef, c, "backup_restore_intent", intentDetail); auditErr != nil {
		if logErr := appendRestoreAuditLog(dataDir, c, "backup_restore_audit_failure", fmt.Sprintf("intended_action=backup_restore_intent; source=%s; target=%s; error=%v", backupName, target, auditErr)); logErr != nil {
			return "", fmt.Errorf("%w；持久审计日志写入失败: %v", auditErr, logErr)
		}
		return "", auditErr
	}
	intentRecorded = true

	if err := validate(src); err != nil {
		return "", fmt.Errorf("备份校验失败：%w", err)
	}

	preBackup, err = Create(dbRef, dataDir)
	if err != nil {
		return "", fmt.Errorf("创建恢复前安全备份失败: %w", err)
	}
	if err := restoreCheckpoint(dbRef); err != nil {
		return preBackup, fmt.Errorf("关库前检查点失败: %w", err)
	}

	sqlDB, err := dbRef.DB()
	if err != nil {
		return preBackup, fmt.Errorf("获取底层连接失败: %w", err)
	}
	keepMaintenance = true
	if err := sqlDB.Close(); err != nil {
		logger.Error("关闭数据库连接失败，恢复中止并等待重启: %v", err)
		go exitHook()
		return preBackup, &RestoreFailure{Err: fmt.Errorf("关闭数据库连接失败: %w", err), RestartRequired: true}
	}

	resultDetail := fmt.Sprintf("status=installed; source=%s; pre_backup=%s; target=%s; restart_required=true; migration=pending_restart", backupName, preBackup, target)
	if err := installRestoredDatabaseWithCallback(src, target, validate, func(probe *gorm.DB) error {
		return recordRestoreResult(probe, c, dataDir, "backup_restore", resultDetail)
	}); err != nil {
		logger.Error("数据库恢复失败，现场已保留并等待重启: %v", err)
		go exitHook()
		return preBackup, &RestoreFailure{Err: err, RestartRequired: true}
	}
	logger.Info("数据库恢复文件已从 %s 安装（恢复前快照 %s），进程即将退出等待重启；迁移结果需在重启后确认", backupName, preBackup)
	go exitHook()
	return preBackup, nil
}

// resolveRestoreTarget 以当前 GORM SQLite DSN 为权威目标；config.C.DBPath 非空时
// 必须解析到同一个文件，防止启动配置被临时改动后误替换另一份数据库。
func resolveRestoreTarget(db *gorm.DB) (string, error) {
	if db == nil {
		return "", fmt.Errorf("数据库未就绪")
	}
	dialector, ok := db.Dialector.(*sqlite.Dialector)
	if !ok || dialector == nil {
		return "", fmt.Errorf("活动数据库不是 SQLite，无法确定恢复目标")
	}
	activePath, err := sqliteDSNPath(dialector.DSN)
	if err != nil {
		return "", err
	}
	activePath, err = canonicalRestorePath(activePath)
	if err != nil {
		return "", fmt.Errorf("解析活动数据库路径失败: %w", err)
	}

	configured := strings.TrimSpace(config.C.DBPath)
	if configured == "" {
		return activePath, nil
	}
	configuredPath, err := canonicalRestorePath(configured)
	if err != nil {
		return "", fmt.Errorf("解析 config.C.DBPath 失败: %w", err)
	}
	if configuredPath != activePath {
		activeInfo, activeErr := os.Stat(activePath)
		configuredInfo, configuredErr := os.Stat(configuredPath)
		if activeErr == nil && configuredErr == nil && os.SameFile(activeInfo, configuredInfo) {
			return activePath, nil
		}
		return "", fmt.Errorf("恢复目标与活动数据库不一致（config.C.DBPath=%q，活动 DSN=%q）", configured, dialector.DSN)
	}
	return activePath, nil
}

func sqliteDSNPath(dsn string) (string, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return "", fmt.Errorf("活动数据库 DSN 为空")
	}
	if strings.HasPrefix(dsn, "file:") {
		u, err := url.Parse(dsn)
		if err != nil {
			return "", fmt.Errorf("活动数据库 DSN 无效: %w", err)
		}
		path := u.Path
		if path == "" {
			path = u.Opaque
		}
		if path == "" {
			return "", fmt.Errorf("无法从活动数据库 DSN 解析文件路径")
		}
		dsn = path
	} else if i := strings.IndexByte(dsn, '?'); i >= 0 {
		dsn = dsn[:i]
	}
	if dsn == ":memory:" || strings.HasPrefix(dsn, "file::memory:") {
		return "", fmt.Errorf("内存数据库不支持文件级恢复")
	}
	return filepath.FromSlash(dsn), nil
}

func canonicalRestorePath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("数据库路径为空")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return abs, nil
}

func writeRestoreAudit(db *gorm.DB, c *gin.Context, action, detail string) error {
	if db == nil {
		return fmt.Errorf("写入审计 %s 失败: 数据库连接为空", action)
	}
	entry := database.AuditLog{
		Action:     action,
		TargetType: "backup",
		Detail:     detail,
		CreatedAt:  time.Now(),
	}
	if c != nil {
		entry.UserID = c.GetUint("userID")
		entry.Username = c.GetString("username")
		entry.IP = c.ClientIP()
	}
	if err := db.Create(&entry).Error; err != nil {
		return fmt.Errorf("写入审计 %s 失败: %w", action, err)
	}
	if c != nil {
		c.Set("audit_logged", true)
	}
	logger.Audit("user=%d(%s) action=%s target=backup/0 ip=%s detail=%s", entry.UserID, entry.Username, action, entry.IP, detail)
	return nil
}

// recordRestoreResult 优先写入恢复后的数据库；旧备份缺少 audit_logs 或数据库
// 已关闭时退回持久文件日志。两条路都失败才返回错误，调用方不能静默成功。
func recordRestoreResult(db *gorm.DB, c *gin.Context, dataDir, action, detail string) error {
	var dbErr error
	if db == nil {
		dbErr = fmt.Errorf("数据库连接为空")
	} else {
		dbErr = writeRestoreAudit(db, c, action, detail)
	}
	if dbErr == nil {
		return nil
	}
	if fileErr := appendRestoreAuditLog(dataDir, c, action, detail); fileErr != nil {
		return errors.Join(dbErr, fileErr)
	}
	logger.Error("恢复结果审计数据库写入失败，已写入持久文件日志 %s: %v", filepath.Join(dataDir, "logs", restoreAuditLogName), dbErr)
	return nil
}

type restoreAuditFileEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	IP        string    `json:"ip"`
}

func appendRestoreAuditLog(dataDir string, c *gin.Context, action, detail string) error {
	if strings.TrimSpace(dataDir) == "" {
		return fmt.Errorf("数据目录为空，无法写入恢复审计文件")
	}
	logDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return fmt.Errorf("创建恢复审计日志目录失败: %w", err)
	}
	entry := restoreAuditFileEntry{Timestamp: time.Now(), Action: action, Detail: detail}
	if c != nil {
		entry.UserID = c.GetUint("userID")
		entry.Username = c.GetString("username")
		entry.IP = c.ClientIP()
	}
	f, err := os.OpenFile(filepath.Join(logDir, restoreAuditLogName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("打开恢复审计日志失败: %w", err)
	}
	if err := json.NewEncoder(f).Encode(entry); err != nil {
		_ = f.Close()
		return fmt.Errorf("写入恢复审计日志失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("同步恢复审计日志失败: %w", err)
	}
	return f.Close()
}

func isRestartRequired(err error) bool {
	var failure *RestoreFailure
	return errors.As(err, &failure) && failure.RestartRequired
}

// installRestoredDatabase 完成关库后的文件替换与重开校验。旧主库和 WAL/SHM
// 会先移到 .restore-old-* 现场，任何一步失败都尝试回滚；回滚失败时旧现场
// 保留在原路径，错误中会明确带出路径，便于人工恢复。
func installRestoredDatabase(src, target string, validate func(string) error) error {
	return installRestoredDatabaseWithCallback(src, target, validate, nil)
}

// installRestoredDatabaseWithCallback 在重开校验通过后、连接关闭前执行结果审计。
// 审计失败会进入与校验失败相同的回滚路径，避免主库已替换却没有任何结果记录。
func installRestoredDatabaseWithCallback(src, target string, validate func(string) error, afterInstall func(*gorm.DB) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(target), ".rental-restore-*.tmp")
	if err != nil {
		return fmt.Errorf("创建恢复临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭恢复临时文件失败: %w", err)
	}
	if err := restoreCopyFile(src, tmpPath); err != nil {
		return fmt.Errorf("复制备份文件失败: %w（临时现场 %s）", err, tmpPath)
	}

	oldPath := target + ".restore-old-" + time.Now().Format("20060102_150405.000000000")
	movedSidecars := make([]string, 0, 2)
	targetMoved := false
	installed := false
	rollback := func() error {
		return rollbackRestoredDatabase(target, oldPath, installed, movedSidecars)
	}

	for _, suffix := range []string{"-wal", "-shm"} {
		sidecar := target + suffix
		if _, err := os.Lstat(sidecar); err == nil {
			if err := restoreRename(sidecar, oldPath+suffix); err != nil {
				if rbErr := rollback(); rbErr != nil {
					return fmt.Errorf("移走 WAL/SHM 失败: %w；回滚失败: %v", err, rbErr)
				}
				return fmt.Errorf("移走 WAL/SHM 失败: %w", err)
			}
			movedSidecars = append(movedSidecars, suffix)
		} else if !os.IsNotExist(err) {
			if rbErr := rollback(); rbErr != nil {
				return fmt.Errorf("检查 WAL/SHM 失败: %w；回滚失败: %v", err, rbErr)
			}
			return fmt.Errorf("检查 WAL/SHM 失败: %w", err)
		}
	}

	if err := restoreRename(target, oldPath); err != nil {
		if rbErr := rollback(); rbErr != nil {
			return fmt.Errorf("移走当前主库失败: %w；回滚失败: %v", err, rbErr)
		}
		return fmt.Errorf("移走当前主库失败: %w", err)
	}
	targetMoved = true
	if err := restoreRename(tmpPath, target); err != nil {
		if rbErr := rollback(); rbErr != nil {
			return fmt.Errorf("安装恢复主库失败: %w；回滚失败: %v（旧现场 %s）", err, rbErr, oldPath)
		}
		return fmt.Errorf("安装恢复主库失败: %w", err)
	}
	installed = true

	probe, err := restoreReopen(target)
	stage := "恢复后重开校验失败"
	if err == nil {
		err = validate(target)
		if err == nil && afterInstall != nil {
			stage = "恢复后审计失败"
			err = afterInstall(probe)
		}
		if sqlDB, dbErr := probe.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	}
	if err != nil {
		if rbErr := rollback(); rbErr != nil {
			return fmt.Errorf("%s: %w；回滚失败: %v（旧现场 %s）", stage, err, rbErr, oldPath)
		}
		return fmt.Errorf("%s: %w", stage, err)
	}

	// 只有重开校验全部通过才清理旧现场。清理失败只记录，不把已经成功且
	// 可用的恢复误报为失败；旧文件保留下来反而便于人工核对。
	if targetMoved {
		if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
			logger.Error("清理恢复前主库现场失败 %s: %v", oldPath, err)
		}
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(oldPath + suffix); err != nil && !os.IsNotExist(err) {
			logger.Error("清理恢复前 WAL/SHM 现场失败 %s: %v", oldPath+suffix, err)
		}
	}
	return nil
}

func rollbackRestoredDatabase(target, oldPath string, installed bool, movedSidecars []string) error {
	errs := make([]error, 0, 3)
	if installed {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err := os.Remove(target + suffix); err != nil && !os.IsNotExist(err) {
				errs = append(errs, fmt.Errorf("移除新主库现场 %s: %w", target+suffix, err))
			}
		}
	}
	if _, err := os.Lstat(oldPath); err == nil {
		if err := restoreRename(oldPath, target); err != nil {
			errs = append(errs, fmt.Errorf("恢复旧主库 %s -> %s: %w", oldPath, target, err))
		}
	} else if !os.IsNotExist(err) {
		errs = append(errs, fmt.Errorf("检查旧主库现场 %s: %w", oldPath, err))
	}
	for _, suffix := range movedSidecars {
		oldSidecar := oldPath + suffix
		if err := restoreRename(oldSidecar, target+suffix); err != nil {
			errs = append(errs, fmt.Errorf("恢复旧 WAL/SHM %s -> %s: %w", oldSidecar, target+suffix, err))
		}
	}
	return errors.Join(errs...)
}

// exitHook 恢复成功后的退出动作，测试里替换以拦截 os.Exit。
var exitHook = fatalExit

func fatalExit() {
	time.Sleep(300 * time.Millisecond)
	logger.Info("恢复文件已安装，进程退出等待重启；数据库迁移结果需在重启后确认")
	os.Exit(0)
}

// ValidateSQLiteDatabase 对候选 .db 做只读校验：SQLite 文件头、完整性、
// users/核心表，以及 upgrade_records 中不得出现高于当前程序的版本。
// upgrade_records 不存在视为老备份（启动迁移会补建）；当前版本为 dev/unknown
// 时跳过版本比较，与启动升级阶梯保持一致。
func ValidateSQLiteDatabase(path string, requiredTables []string, currentVersion string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("读取数据库备份失败：%v", err)
	}
	head := make([]byte, len("SQLite format 3\x00"))
	_, readErr := io.ReadFull(f, head)
	_ = f.Close()
	if readErr != nil {
		return fmt.Errorf("文件不是有效的数据库备份（文件过小，可能上传中断）")
	}
	if string(head) != "SQLite format 3\x00" {
		return fmt.Errorf("文件不是有效的数据库备份（不是 SQLite 数据库文件）")
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("读取数据库备份失败：%v", err)
	}
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	dsn := u.String() + "?mode=ro&_pragma=query_only(ON)"
	probe, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		return fmt.Errorf("打开数据库备份失败，可能不是有效的数据库备份：%v", err)
	}
	sqlDB, err := probe.DB()
	if err != nil {
		return fmt.Errorf("读取数据库备份失败：%v", err)
	}
	defer sqlDB.Close()

	rows, err := sqlDB.Query("PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("数据库备份校验失败：%v", err)
	}
	problems := make([]string, 0, 1)
	for rows.Next() {
		var problem string
		if err := rows.Scan(&problem); err != nil {
			_ = rows.Close()
			return fmt.Errorf("数据库备份校验失败：%v", err)
		}
		problems = append(problems, problem)
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return fmt.Errorf("数据库备份校验失败：%v", rowsErr)
	}
	if len(problems) != 1 || problems[0] != "ok" {
		return fmt.Errorf("备份文件已损坏，完整性检查未通过：%s", strings.Join(problems, "; "))
	}

	tables := make(map[string]bool)
	tableRows, err := sqlDB.Query("SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		return fmt.Errorf("检查备份表结构失败：%v", err)
	}
	for tableRows.Next() {
		var name string
		if err := tableRows.Scan(&name); err != nil {
			_ = tableRows.Close()
			return fmt.Errorf("检查备份表结构失败：%v", err)
		}
		tables[name] = true
	}
	tablesErr := tableRows.Err()
	_ = tableRows.Close()
	if tablesErr != nil {
		return fmt.Errorf("检查备份表结构失败：%v", tablesErr)
	}
	if !tables["users"] {
		return fmt.Errorf("备份中缺少 users 表，可能不是本应用导出的备份")
	}
	for _, table := range requiredTables {
		if table != "" && !tables[table] {
			return fmt.Errorf("备份中缺少核心数据表 %s", table)
		}
	}

	current := strings.TrimSpace(currentVersion)
	current = strings.TrimPrefix(strings.TrimPrefix(current, "v"), "V")
	if current == "" || current == "dev" || current == "unknown" || !tables["upgrade_records"] {
		return nil
	}
	versionRows, err := sqlDB.Query("SELECT version FROM upgrade_records")
	if err != nil {
		return fmt.Errorf("读取备份升级记录失败：%v", err)
	}
	defer versionRows.Close()
	for versionRows.Next() {
		var applied string
		if err := versionRows.Scan(&applied); err != nil {
			return fmt.Errorf("读取备份升级记录失败：%v", err)
		}
		if compareBackupVersions(applied, current) > 0 {
			return fmt.Errorf("备份数据库版本 %s 高于当前程序 %s，拒绝降级恢复", applied, current)
		}
	}
	if err := versionRows.Err(); err != nil {
		return fmt.Errorf("读取备份升级记录失败：%v", err)
	}
	return nil
}

func compareBackupVersions(a, b string) int {
	a = strings.TrimPrefix(strings.TrimPrefix(a, "v"), "V")
	b = strings.TrimPrefix(strings.TrimPrefix(b, "v"), "V")
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	parse := func(parts []string, idx int) int {
		if idx >= len(parts) {
			return 0
		}
		n := 0
		for _, r := range parts[idx] {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		return n
	}
	for i := 0; i < n; i++ {
		av, bv := parse(as, i), parse(bs, i)
		if av > bv {
			return 1
		}
		if av < bv {
			return -1
		}
	}
	return 0
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := out.ReadFrom(in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// keepCount 读取保留数量配置，非法值回退默认 7。
func keepCount(db *gorm.DB) int {
	keep := 7
	if db == nil {
		return keep
	}
	if v, err := sysconfig.GetConfig(db, "backup_keep_count", 0); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			keep = n
		}
	}
	return keep
}

// autoEnabled 读取自动备份开关（默认开启）。
func autoEnabled(db *gorm.DB) bool {
	if db == nil {
		return false
	}
	v, err := sysconfig.GetConfig(db, "backup_auto_enabled", 0)
	if err != nil || v == "" {
		return true
	}
	return v != "false"
}

func runAutoBackup() {
	db, dataDir := dbRef, dataRef
	if db == nil || dataDir == "" {
		return
	}
	if !autoEnabled(db) {
		return
	}
	name, err := Create(db, dataDir)
	if err != nil {
		logger.Error("自动备份失败: %v", err)
		return
	}
	if n, err := Prune(dataDir, keepCount(db)); err != nil {
		logger.Error("备份清理失败: %v", err)
	} else if n > 0 {
		logger.Info("自动备份 %s 完成，清理了 %d 个过期备份", name, n)
	}
}

// RegisterRoutes 挂载管理员备份接口，并记住运行时依赖供自动备份任务使用。
func RegisterRoutes(admin *gin.RouterGroup, db *gorm.DB, dataDir string) {
	dbRef, dataRef = db, dataDir

	admin.GET("/backups", func(c *gin.Context) {
		items, err := List(dataDir)
		if err != nil {
			response.ErrorInternal(c, "读取备份列表失败")
			return
		}
		response.Success(c, gin.H{
			"items":        items,
			"dir":          Dir(dataDir),
			"auto_enabled": autoEnabled(db),
			"keep_count":   keepCount(db),
		})
	})

	admin.POST("/backups", func(c *gin.Context) {
		name, err := Create(db, dataDir)
		if err != nil {
			logger.Error("手动备份失败: %v", err)
			response.ErrorInternal(c, "备份失败："+err.Error())
			return
		}
		if n, err := Prune(dataDir, keepCount(db)); err == nil && n > 0 {
			logger.Info("备份 %s 完成，清理了 %d 个过期备份", name, n)
		}
		audit.Log(db, c, "backup_create", "backup", 0, name)
		response.Success(c, gin.H{"name": name})
	})

	admin.GET("/backups/:name/download", func(c *gin.Context) {
		name := c.Param("name")
		if !namePattern.MatchString(name) {
			response.ErrorBadRequest(c, "无效的备份文件名")
			return
		}
		path := filepath.Join(Dir(dataDir), name)
		if _, err := os.Stat(path); err != nil {
			response.ErrorNotFound(c, "备份不存在")
			return
		}
		c.FileAttachment(path, name)
	})

	admin.POST("/backups/:name/restore", func(c *gin.Context) {
		name := c.Param("name")
		pre, err := restoreWithContext(c, dataDir, name)
		if err != nil {
			if isRestartRequired(err) {
				response.ErrorInternal(c, "恢复失败，服务将重启："+err.Error())
			} else {
				response.ErrorBadRequest(c, err.Error())
			}
			return
		}
		c.JSON(http.StatusAccepted, response.Response{
			Code:    response.CodeSuccess,
			Message: "恢复已接受，等待重启迁移",
			Data: gin.H{
				"ok":                  true,
				"accepted":            true,
				"completed":           false,
				"status":              "accepted",
				"pre_backup":          pre,
				"restarting":          true,
				"restart_required":    true,
				"migration":           "pending_restart",
				"migration_completed": false,
				"scope":               "database_only",
				"notice":              "恢复文件已安装，服务正在重启；需等待重启后的数据库迁移完成才能确认最终恢复结果。旧入口仅恢复数据库，不恢复附件、合同或整机配置；换机请使用全盘备份恢复",
			},
		})
	})

	admin.DELETE("/backups/:name", func(c *gin.Context) {
		name := c.Param("name")
		if !namePattern.MatchString(name) {
			response.ErrorBadRequest(c, "无效的备份文件名")
			return
		}
		path := filepath.Join(Dir(dataDir), name)
		if _, err := os.Stat(path); err != nil {
			response.ErrorNotFound(c, "备份不存在")
			return
		}
		if err := os.Remove(path); err != nil {
			response.ErrorInternal(c, "删除备份失败")
			return
		}
		audit.Log(db, c, "backup_delete", "backup", 0, name)
		response.Success(c, gin.H{"ok": true})
	})
}

func init() {
	scheduler.Register(scheduler.Job{
		Name: "auto_backup",
		// 每天低峰期执行一次；是否真正备份由 backup_auto_enabled 决定
		Daily: "03:00",
		Run:   runAutoBackup,
	})

	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key:         "backup_auto_enabled",
		Scope:       sysconfig.ScopeSystem,
		Type:        sysconfig.TypeBool,
		Default:     "true",
		Group:       "backup",
		Label:       "自动备份",
		Description: "每天 03:00 自动创建一次数据库快照，存放于数据目录 backups/ 下",
	})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{
		Key:         "backup_keep_count",
		Scope:       sysconfig.ScopeSystem,
		Type:        sysconfig.TypeInt,
		Default:     "7",
		Group:       "backup",
		Label:       "备份保留数量",
		Description: "自动/手动备份超出该数量时自动清理最旧的备份",
	})
}
