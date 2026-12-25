// full_backup.go — 租房管理全盘备份：SQLite + attachments + contracts + uploads + exports + manifest。
//
// v2 将上传目录与导出存档也纳入全盘恢复；uploads/exports 在清单中是可选的，
// attachments/contracts 始终存在。v1 归档仍可按原来的两棵树恢复。
// rental.config.json 故意不打包：其中包含数据目录、上传目录等绝对路径，换机后
// 应重新生成配置，而不是把旧机器的路径原样恢复到新机器。
//
// 本能力放在 rental 实例层，避免修改受 smallgo 基线约束的 server/backup。
package rental

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"smallgo/server/apps"
	"smallgo/server/audit"
	"smallgo/server/backup"
	"smallgo/server/config"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/scheduler"
	"smallgo/server/sysconfig"
	"smallgo/server/user"
	"smallgo/server/version"
)

const (
	fullBackupDirName          = "full-backups"
	fullBackupFormat           = "rental-full-backup"
	fullBackupFormatVersion    = 2
	fullBackupManifestPath     = "manifest.json"
	fullBackupDatabasePath     = "database/rental.db"
	fullBackupAttachmentsPath  = "attachments"
	fullBackupContractsPath    = "contracts"
	fullBackupUploadsPath      = "uploads"
	fullBackupExportsPath      = "exports"
	maxFullBackupUploadBytes   = int64(2 << 30)
	maxFullBackupEntries       = 200000
	maxFullBackupExpandedBytes = int64(20 << 30)
	maxFullBackupManifestBytes = int64(64 << 20)
)

var fullBackupNamePattern = regexp.MustCompile(`^fullbackup_\d{8}_\d{6}(?:-\d+)?\.zip$`)

var fullBackupRunning int32

// fullBackupDB 供 fullBackupsDir 读取「备份存储目录」设置用（issue #17）。
// 测试可能不经过路由注册，所以为 nil 时回退默认目录。
var fullBackupDB *gorm.DB

var fullBackupVerificationCache sync.Map

// pauseFullBackupScheduler 由生产代码指向 scheduler.Pause/Resume；测试可注入屏障，
// 验证备份确实在调度冻结窗口内执行。
var pauseFullBackupScheduler = func() func() {
	scheduler.Pause()
	return scheduler.Resume
}

type fullBackupAppInfo struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	GitCommit string `json:"git_commit,omitempty"`
}

type fullBackupDatabaseInfo struct {
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	SHA256         string `json:"sha256"`
	IntegrityCheck string `json:"integrity_check"`
}

type fullBackupTreeInfo struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	FileCount  int    `json:"file_count"`
	TotalBytes int64  `json:"total_bytes"`
}

type fullBackupFileInfo struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type fullBackupMissingReference struct {
	Table string `json:"table"`
	ID    int64  `json:"id"`
	Tree  string `json:"tree"`
	Path  string `json:"path"`
}

type fullBackupManifest struct {
	Format        string                       `json:"format"`
	FormatVersion int                          `json:"format_version"`
	CreatedAt     time.Time                    `json:"created_at"`
	App           fullBackupAppInfo            `json:"app"`
	Reason        string                       `json:"reason,omitempty"`
	Database      fullBackupDatabaseInfo       `json:"database"`
	Trees         []fullBackupTreeInfo         `json:"trees"`
	Files         []fullBackupFileInfo         `json:"files"`
	MissingFiles  []fullBackupMissingReference `json:"missing_files,omitempty"`
}

type fullBackupItem struct {
	Name               string                       `json:"name"`
	Size               int64                        `json:"size"`
	CreatedAt          time.Time                    `json:"created_at"`
	FormatVersion      int                          `json:"format_version"`
	AppVersion         string                       `json:"app_version"`
	FileCount          int                          `json:"file_count"`
	Reason             string                       `json:"reason,omitempty"`
	ManifestValid      bool                         `json:"manifest_valid"`
	MissingFiles       int                          `json:"missing_files"`
	MissingFileDetails []fullBackupMissingReference `json:"missing_file_details,omitempty"`
	Valid              bool                         `json:"valid"`
	Recoverable        bool                         `json:"recoverable"`
	ValidationErr      string                       `json:"validation_error,omitempty"`
}

// fullBackupTableRequirement 描述核心表首次出现的版本。全盘备份本身从
// 0.9.1 才提供，但上传恢复仍要兼容更早版本导出的数据库，因此不能把新表
// 无条件当作所有旧备份的必需项。upgrade_records 也刻意不在其中：启动迁移
// 会补建它。
type fullBackupTableRequirement struct {
	name       string
	minVersion string
}

var fullBackupTableRequirements = []fullBackupTableRequirement{
	{name: "users", minVersion: "0.0.0"},
	{name: "system_configs", minVersion: "0.0.0"},
	{name: "orgs", minVersion: "0.5.1"},
	{name: "user_orgs", minVersion: "0.5.1"},
	{name: "rooms", minVersion: "0.0.0"},
	{name: "tenants", minVersion: "0.0.0"},
	{name: "tenant_members", minVersion: "0.7.0"},
	{name: "contracts", minVersion: "0.3.0"},
	{name: "tenant_attachments", minVersion: "0.6.0"},
	{name: "tenant_fee_items", minVersion: "0.9.13"},
	{name: "tenant_applications", minVersion: "0.6.0"},
	{name: "room_applications", minVersion: "0.7.0"},
	{name: "tenant_change_requests", minVersion: "0.6.10"},
	{name: "bills", minVersion: "0.0.0"},
	{name: "bill_items", minVersion: "0.3.0"},
	{name: "payments", minVersion: "0.3.0"},
	{name: "bill_payment_requests", minVersion: "0.9.31"},
	{name: "fee_items", minVersion: "0.3.0"},
	{name: "meter_records", minVersion: "0.0.0"},
	{name: "meter_photos", minVersion: "0.7.0"},
	{name: "room_photos", minVersion: "0.7.0"},
	{name: "room_items", minVersion: "0.7.0"},
	{name: "room_item_photos", minVersion: "0.7.0"},
	{name: "lease_renewals", minVersion: "0.8.0"},
	{name: "checkout_settlements", minVersion: "0.9.2"},
	{name: "checkout_settlement_items", minVersion: "0.9.2"},
	{name: "custom_order_sources", minVersion: "0.9.7"},
	{name: "custom_order_payment_requests", minVersion: "0.9.31"},
	{name: "file_cleanup_outbox", minVersion: "0.9.31"},
	{name: "rental_business_configs", minVersion: "0.9.32"},
	{name: "rental_custom_meters", minVersion: "0.8.1"},
	{name: "rental_custom_meter_readings", minVersion: "0.8.1"},
	{name: "rental_custom_meter_allocations", minVersion: "0.8.1"},
	{name: "rental_custom_meter_shares", minVersion: "0.8.1"},
}

// fullBackupRequiredTables 保留当前版本的完整核心表集合，供测试与审计核对。
var fullBackupRequiredTables = fullBackupTablesForVersion("dev")

func fullBackupTablesForVersion(appVersion string) []string {
	appVersion = strings.TrimSpace(appVersion)
	current := appVersion == "" || appVersion == "dev" || appVersion == "unknown"
	tables := make([]string, 0, len(fullBackupTableRequirements))
	for _, requirement := range fullBackupTableRequirements {
		if current || compareFullBackupVersions(appVersion, requirement.minVersion) >= 0 {
			tables = append(tables, requirement.name)
		}
	}
	return tables
}

func init() {
	apps.Register(apps.App{
		Name: "rental_full_backup",
		SetupAdmin: func(admin *gin.RouterGroup, db *gorm.DB) {
			setupFullBackupRoutes(admin, db)
		},
	})
}

func setupFullBackupRoutes(admin *gin.RouterGroup, db *gorm.DB) {
	fullBackupDB = db
	backupAdmin := admin.Group("")
	backupAdmin.Use(user.RequireAdminPerm(db, user.AdminPermBackup))
	backupAdmin.GET("/rental/backups/full", handleListFullBackups(db))
	backupAdmin.POST("/rental/backups/full", handleCreateFullBackup(db))
	backupAdmin.GET("/rental/backups/full/:name/download", handleDownloadFullBackup())
	backupAdmin.GET("/rental/backups/full/:name/missing-files", handleMissingFullBackupFiles())
	backupAdmin.DELETE("/rental/backups/full/:name", handleDeleteFullBackup(db))
	backupAdmin.POST("/rental/backups/full/batch-delete", handleBatchDeleteFullBackup(db))
	backupAdmin.POST("/rental/backups/full/upload", handleUploadFullBackup(db))
	backupAdmin.POST("/rental/backups/full/:name/restore", handleRestoreFullBackup(db))
	backupAdmin.GET("/rental/backups/full/settings", handleGetFullBackupSettings(db))
	backupAdmin.PUT("/rental/backups/full/settings", handleUpdateFullBackupSettings(db))
	backupAdmin.POST("/rental/backups/full/webdav/test", handleTestFullBackupWebdav(db))
	backupAdmin.POST("/rental/backups/full/:name/webdav", handleUploadFullBackupWebdav(db))
}

// defaultFullBackupsDir 未设置自定义存储目录时的默认全盘备份目录。
func defaultFullBackupsDir() string {
	return filepath.Join(config.C.DataDir, fullBackupDirName)
}

func fullBackupsDir() string {
	dir := defaultFullBackupsDir()
	if fullBackupDB != nil {
		if custom := fullBackupDirSetting(fullBackupDB); custom != "" {
			dir = custom
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		logger.Error("创建全盘备份目录失败 %s: %v", dir, err)
	}
	return dir
}

func fullBackupUploadsDir() string {
	if strings.TrimSpace(config.C.UploadDir) != "" {
		return config.C.UploadDir
	}
	root := config.C.DataDir
	if strings.TrimSpace(root) == "" {
		root = "./data"
	}
	return filepath.Join(root, "uploads")
}

func fullBackupExportsDir() string {
	if exportDirOverride != "" {
		return exportDirOverride
	}
	root := config.C.DataDir
	if strings.TrimSpace(root) == "" {
		root = "./data"
	}
	return filepath.Join(root, exportDirName)
}

type fullBackupTreeSpec struct {
	name string
	root string
}

func fullBackupTreeSpecs() []fullBackupTreeSpec {
	return []fullBackupTreeSpec{
		{name: fullBackupAttachmentsPath, root: attachmentsDir()},
		{name: fullBackupContractsPath, root: contractsDir()},
		{name: fullBackupUploadsPath, root: fullBackupUploadsDir()},
		{name: fullBackupExportsPath, root: fullBackupExportsDir()},
	}
}

func fullBackupKeepCount(db *gorm.DB) int {
	keep := 7
	if db == nil {
		return keep
	}
	if v, err := sysconfig.GetConfig(db, "backup_keep_count", 0); err == nil && strings.TrimSpace(v) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 1 {
			keep = n
		}
	}
	return keep
}

func tryStartFullBackup() bool {
	return atomic.CompareAndSwapInt32(&fullBackupRunning, 0, 1)
}

func finishFullBackup() {
	atomic.StoreInt32(&fullBackupRunning, 0)
}

// CreateFullBackup 创建并保留一份全盘备份。恢复前快照调用 createFullBackupArchive，
// 不触发保留清理，避免把正在恢复的源归档删掉。
func CreateFullBackup(db *gorm.DB, reason string) (string, error) {
	name, err := createFullBackupArchive(db, reason)
	if err != nil {
		return "", err
	}
	if _, err := pruneFullBackups(db); err != nil {
		logger.Error("全盘备份保留清理失败: %v", err)
	}
	return name, nil
}

func createFullBackupArchive(db *gorm.DB, reason string) (name string, err error) {
	if db == nil {
		return "", fmt.Errorf("数据库未就绪")
	}
	if !tryStartFullBackup() {
		return "", fmt.Errorf("上一次全盘备份尚未结束，请稍后再试")
	}
	defer finishFullBackup()
	fullBackupWriteGate.Lock()
	defer fullBackupWriteGate.Unlock()
	resumeScheduler := pauseFullBackupScheduler()
	defer resumeScheduler()
	return createFullBackupArchiveLocked(db, reason)
}

// createFullBackupArchiveLocked 供已持有维护闸的恢复流程复用。恢复流程在
// beginFullBackupMaintenance 中已经锁住全部请求与业务写，不能再 Acquire 一次
// 写锁，否则会死锁。
func createFullBackupArchiveLocked(db *gorm.DB, reason string) (name string, err error) {
	if err := validateFullBackupTreeRoots(); err != nil {
		return "", err
	}

	dir := fullBackupsDir()
	stage, err := os.MkdirTemp(dir, ".fullbackup-tmp-*")
	if err != nil {
		return "", fmt.Errorf("创建全盘备份临时目录失败: %w", err)
	}
	defer os.RemoveAll(stage)

	dbSnapshotName, err := backup.Create(db, stage)
	if err != nil {
		return "", fmt.Errorf("创建数据库快照失败: %w", err)
	}
	dbSnapshot := filepath.Join(stage, "backups", dbSnapshotName)
	if err := verifyFullBackupDatabase(dbSnapshot, version.Version); err != nil {
		return "", fmt.Errorf("数据库快照校验失败: %w", err)
	}
	missingFiles, err := verifyFullBackupDatabaseReferences(dbSnapshot, func(tree, rel string) bool {
		for _, spec := range fullBackupTreeSpecs() {
			if spec.name == tree {
				root := spec.root
				info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
				return err == nil && info.Mode().IsRegular()
			}
		}
		return false
	})
	if err != nil {
		return "", fmt.Errorf("数据库与附件/合同引用校验失败: %w", err)
	}
	if len(missingFiles) > 0 {
		logger.Warn("全盘备份发现 %d 个历史附件/合同文件缺失，将记录到清单并继续备份", len(missingFiles))
	}

	archivePath := filepath.Join(stage, "archive.zip")
	out, err := os.OpenFile(archivePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("创建全盘备份文件失败: %w", err)
	}
	zw := zip.NewWriter(out)

	manifest := fullBackupManifest{
		Format:        fullBackupFormat,
		FormatVersion: fullBackupFormatVersion,
		CreatedAt:     time.Now(),
		App: fullBackupAppInfo{
			Name:      "rental",
			Version:   version.Version,
			GitCommit: version.GitCommit,
		},
		Reason: reason,
		Database: fullBackupDatabaseInfo{
			Path:           fullBackupDatabasePath,
			IntegrityCheck: "ok",
		},
		MissingFiles: missingFiles,
	}

	dbFile, err := addFullBackupZipFile(zw, fullBackupDatabasePath, dbSnapshot, zip.Deflate)
	if err != nil {
		_ = zw.Close()
		_ = out.Close()
		return "", fmt.Errorf("写入数据库快照失败: %w", err)
	}
	manifest.Database.Size = dbFile.Size
	manifest.Database.SHA256 = dbFile.SHA256
	manifest.Files = append(manifest.Files, dbFile)

	for _, tree := range fullBackupTreeSpecs() {
		info, files, err := addFullBackupZipTree(zw, tree.name, tree.root)
		if err != nil {
			_ = zw.Close()
			_ = out.Close()
			return "", err
		}
		manifest.Trees = append(manifest.Trees, info)
		manifest.Files = append(manifest.Files, files...)
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		_ = zw.Close()
		_ = out.Close()
		return "", fmt.Errorf("生成全盘备份清单失败: %w", err)
	}
	manifestHeader := &zip.FileHeader{Name: fullBackupManifestPath, Method: zip.Deflate}
	manifestHeader.SetMode(0o600)
	manifestWriter, err := zw.CreateHeader(manifestHeader)
	if err != nil {
		_ = zw.Close()
		_ = out.Close()
		return "", fmt.Errorf("写入全盘备份清单失败: %w", err)
	}
	if _, err := manifestWriter.Write(manifestBytes); err != nil {
		_ = zw.Close()
		_ = out.Close()
		return "", fmt.Errorf("写入全盘备份清单失败: %w", err)
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		return "", fmt.Errorf("关闭全盘备份文件失败: %w", err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return "", fmt.Errorf("同步全盘备份文件失败: %w", err)
	}
	if err := out.Close(); err != nil {
		return "", fmt.Errorf("关闭全盘备份文件失败: %w", err)
	}

	if _, err := verifyFullBackupArchive(archivePath); err != nil {
		return "", fmt.Errorf("全盘备份自校验失败: %w", err)
	}
	name, err = uniqueFullBackupName(dir)
	if err != nil {
		return "", err
	}
	if err := os.Rename(archivePath, filepath.Join(dir, name)); err != nil {
		return "", fmt.Errorf("全盘备份转正失败: %w", err)
	}
	return name, nil
}

func validateFullBackupTreeRoots() error {
	return validateFullBackupTreeRootsFor(fullBackupsDir())
}

// validateFullBackupTreeRootsFor 校验指定备份目录不能与附件/合同/上传/导出目录重叠，
// 也不能包含受保护文件（设置自定义备份目录前先拿候选路径做同一套校验）。
func validateFullBackupTreeRootsFor(backupDirArg string) error {
	specs := fullBackupTreeSpecs()
	roots := make([]string, 0, len(specs))
	backupDir, err := filepath.Abs(backupDirArg)
	if err != nil {
		return err
	}
	protected := []string{config.C.DBPath, filepath.Join(config.C.DataDir, "rental.config.json")}
	for _, spec := range specs {
		root, err := filepath.Abs(spec.root)
		if err != nil {
			return fmt.Errorf("解析备份目录 %s 失败: %w", spec.root, err)
		}
		for _, previous := range roots {
			if fullBackupPathWithin(root, previous) || fullBackupPathWithin(previous, root) {
				return fmt.Errorf("全盘备份目录树不能重叠: %s 与 %s", spec.name, previous)
			}
		}
		for _, target := range protected {
			absTarget, err := filepath.Abs(target)
			if err != nil {
				return err
			}
			if fullBackupPathWithin(root, absTarget) {
				return fmt.Errorf("全盘备份目录树 %s 不能包含受保护文件 %s", spec.name, target)
			}
		}
		if fullBackupPathWithin(backupDir, root) {
			return fmt.Errorf("全盘备份目录树 %s 不能位于备份目录内", spec.name)
		}
		if fullBackupPathWithin(root, backupDir) {
			return fmt.Errorf("全盘备份目录不能位于 %s 目录内", spec.name)
		}
		roots = append(roots, root)
	}
	return nil
}

func addFullBackupZipTree(zw *zip.Writer, treeName, root string) (fullBackupTreeInfo, []fullBackupFileInfo, error) {
	info := fullBackupTreeInfo{Name: treeName, Path: treeName}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return info, nil, nil
	} else if err != nil {
		return info, nil, fmt.Errorf("读取目录 %s 失败: %w", root, err)
	}

	files := make([]fullBackupFileInfo, 0)
	err := filepath.WalkDir(root, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("全盘备份拒绝符号链接: %s", filePath)
		}
		if entry.IsDir() {
			return nil
		}
		fileInfo, err := entry.Info()
		if err != nil {
			return err
		}
		if !fileInfo.Mode().IsRegular() {
			return fmt.Errorf("全盘备份拒绝特殊文件: %s", filePath)
		}
		rel, err := filepath.Rel(root, filePath)
		if err != nil {
			return err
		}
		archivePath := treeName + "/" + filepath.ToSlash(rel)
		if err := validateFullBackupArchivePath(archivePath); err != nil {
			return err
		}
		file, err := addFullBackupZipFile(zw, archivePath, filePath, zip.Store)
		if err != nil {
			return err
		}
		files = append(files, file)
		info.FileCount++
		info.TotalBytes += file.Size
		return nil
	})
	if err != nil {
		return info, nil, fmt.Errorf("打包目录 %s 失败: %w", root, err)
	}
	return info, files, nil
}

func addFullBackupZipFile(zw *zip.Writer, archivePath, sourcePath string, method uint16) (fullBackupFileInfo, error) {
	return addFullBackupZipFileWithCopy(zw, archivePath, sourcePath, method, io.Copy)
}

func addFullBackupZipFileWithCopy(zw *zip.Writer, archivePath, sourcePath string, method uint16, copyFn func(io.Writer, io.Reader) (int64, error)) (fullBackupFileInfo, error) {
	file, err := os.Open(sourcePath)
	if err != nil {
		return fullBackupFileInfo{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fullBackupFileInfo{}, err
	}
	if !info.Mode().IsRegular() {
		return fullBackupFileInfo{}, fmt.Errorf("不是普通文件: %s", sourcePath)
	}
	beforeHash, err := hashFullBackupOpenFile(file)
	if err != nil {
		return fullBackupFileInfo{}, fmt.Errorf("读取源文件哈希失败 %s: %w", sourcePath, err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fullBackupFileInfo{}, err
	}
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return fullBackupFileInfo{}, err
	}
	header.Name = archivePath
	header.Method = method
	header.SetMode(0o600)
	writer, err := zw.CreateHeader(header)
	if err != nil {
		return fullBackupFileInfo{}, err
	}
	hasher := sha256.New()
	if copyFn == nil {
		copyFn = io.Copy
	}
	written, err := copyFn(io.MultiWriter(writer, hasher), file)
	if err != nil {
		return fullBackupFileInfo{}, err
	}
	afterInfo, err := file.Stat()
	if err != nil {
		return fullBackupFileInfo{}, err
	}
	afterHash, err := hashFullBackupOpenFile(file)
	if err != nil {
		return fullBackupFileInfo{}, fmt.Errorf("复读源文件哈希失败 %s: %w", sourcePath, err)
	}
	copiedHash := hex.EncodeToString(hasher.Sum(nil))
	if written != info.Size() || written != afterInfo.Size() || !strings.EqualFold(beforeHash, copiedHash) || !strings.EqualFold(afterHash, copiedHash) {
		return fullBackupFileInfo{}, fmt.Errorf("文件在备份过程中发生变化: %s", sourcePath)
	}
	return fullBackupFileInfo{
		Path:   archivePath,
		Size:   written,
		SHA256: copiedHash,
	}, nil
}

func hashFullBackupOpenFile(file *os.File) (string, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func validateFullBackupArchivePath(name string) error {
	if name == "" || strings.Contains(name, "\\") || strings.ContainsRune(name, 0) || strings.Contains(name, ":") {
		return fmt.Errorf("非法归档路径: %q", name)
	}
	if path.IsAbs(name) || strings.HasPrefix(name, "/") {
		return fmt.Errorf("归档路径不能为绝对路径: %q", name)
	}
	clean := path.Clean(name)
	if clean != name || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("归档路径越界: %q", name)
	}
	if name == fullBackupManifestPath || name == fullBackupDatabasePath {
		return nil
	}
	if !strings.HasPrefix(name, fullBackupAttachmentsPath+"/") &&
		!strings.HasPrefix(name, fullBackupContractsPath+"/") &&
		!strings.HasPrefix(name, fullBackupUploadsPath+"/") &&
		!strings.HasPrefix(name, fullBackupExportsPath+"/") {
		return fmt.Errorf("归档包含未允许的路径: %q", name)
	}
	return nil
}

func fullBackupArchiveTree(name string) string {
	for _, tree := range []string{fullBackupAttachmentsPath, fullBackupContractsPath, fullBackupUploadsPath, fullBackupExportsPath} {
		if strings.HasPrefix(name, tree+"/") {
			return tree
		}
	}
	return ""
}

func verifyFullBackupArchive(archivePath string) (*fullBackupManifest, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("无法打开全盘备份: %w", err)
	}
	defer reader.Close()

	entries := make(map[string]*zip.File, len(reader.File))
	lowerNames := make(map[string]string, len(reader.File))
	var expandedBytes int64
	for _, file := range reader.File {
		if len(entries) >= maxFullBackupEntries {
			return nil, fmt.Errorf("全盘备份条目过多")
		}
		if err := validateFullBackupArchivePath(file.Name); err != nil {
			return nil, err
		}
		if file.Flags&1 != 0 {
			return nil, fmt.Errorf("全盘备份不支持加密条目: %s", file.Name)
		}
		if !file.Mode().IsRegular() {
			return nil, fmt.Errorf("全盘备份拒绝目录、符号链接或特殊条目: %s", file.Name)
		}
		lower := strings.ToLower(file.Name)
		if previous, ok := lowerNames[lower]; ok {
			return nil, fmt.Errorf("全盘备份包含重复条目: %s / %s", previous, file.Name)
		}
		lowerNames[lower] = file.Name
		if file.UncompressedSize64 > uint64(maxFullBackupExpandedBytes-expandedBytes) {
			return nil, fmt.Errorf("全盘备份解压后总量超出限制")
		}
		expandedBytes += int64(file.UncompressedSize64)
		entries[file.Name] = file
	}

	manifestEntry, ok := entries[fullBackupManifestPath]
	if !ok {
		return nil, fmt.Errorf("全盘备份缺少 manifest.json")
	}
	manifest, err := readFullBackupManifestEntry(manifestEntry)
	if err != nil {
		return nil, err
	}
	if err := validateFullBackupManifest(manifest); err != nil {
		return nil, err
	}

	expected := make(map[string]fullBackupFileInfo, len(manifest.Files))
	for _, file := range manifest.Files {
		if _, exists := expected[file.Path]; exists {
			return nil, fmt.Errorf("清单包含重复文件: %s", file.Path)
		}
		expected[file.Path] = file
	}
	if _, ok := expected[fullBackupDatabasePath]; !ok {
		return nil, fmt.Errorf("清单缺少数据库文件")
	}
	databaseFile := expected[fullBackupDatabasePath]
	if manifest.Database.Size != databaseFile.Size || !strings.EqualFold(manifest.Database.SHA256, databaseFile.SHA256) {
		return nil, fmt.Errorf("清单数据库大小或哈希与文件清单不一致")
	}
	for name := range entries {
		if name == fullBackupManifestPath {
			continue
		}
		if _, ok := expected[name]; !ok {
			return nil, fmt.Errorf("归档包含清单未声明的文件: %s", name)
		}
	}
	for name := range expected {
		if _, ok := entries[name]; !ok {
			return nil, fmt.Errorf("归档缺少清单声明的文件: %s", name)
		}
	}

	for name, file := range entries {
		if name == fullBackupManifestPath {
			continue
		}
		want := expected[name]
		if err := verifyFullBackupZipEntry(file, want); err != nil {
			return nil, err
		}
	}

	tmpDB, err := os.CreateTemp("", "rental-full-backup-db-*.db")
	if err != nil {
		return nil, err
	}
	tmpDBPath := tmpDB.Name()
	defer os.Remove(tmpDBPath)
	if err := copyFullBackupZipEntry(entries[fullBackupDatabasePath], tmpDB); err != nil {
		_ = tmpDB.Close()
		return nil, err
	}
	if err := tmpDB.Close(); err != nil {
		return nil, err
	}
	if err := verifyFullBackupDatabase(tmpDBPath, manifest.App.Version); err != nil {
		return nil, err
	}
	missingFiles, err := verifyFullBackupDatabaseReferences(tmpDBPath, func(tree, rel string) bool {
		_, ok := entries[tree+"/"+rel]
		return ok
	})
	if err != nil {
		return nil, fmt.Errorf("数据库与附件/合同引用校验失败: %w", err)
	}
	declaredMissing := make(map[string]bool, len(manifest.MissingFiles))
	for _, item := range manifest.MissingFiles {
		key := item.Tree + "/" + item.Path
		declaredMissing[key] = true
		if _, ok := entries[key]; ok {
			return nil, fmt.Errorf("清单标记文件缺失但归档中存在: %s", key)
		}
	}
	for _, item := range missingFiles {
		if !declaredMissing[item.Tree+"/"+item.Path] {
			return nil, fmt.Errorf("%s 第 %d 行引用的文件不在备份中: %s/%s", item.Table, item.ID, item.Tree, item.Path)
		}
	}
	return manifest, nil
}

func readFullBackupManifestEntry(entry *zip.File) (*fullBackupManifest, error) {
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	limited := io.LimitReader(reader, maxFullBackupManifestBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxFullBackupManifestBytes {
		return nil, fmt.Errorf("全盘备份清单过大")
	}
	var manifest fullBackupManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("全盘备份清单无效: %w", err)
	}
	return &manifest, nil
}

func validateFullBackupManifest(manifest *fullBackupManifest) error {
	if manifest == nil || manifest.Format != fullBackupFormat {
		return fmt.Errorf("不是租房管理全盘备份")
	}
	if manifest.FormatVersion != 1 && manifest.FormatVersion != fullBackupFormatVersion {
		return fmt.Errorf("不支持的全盘备份格式版本: %d", manifest.FormatVersion)
	}
	if manifest.CreatedAt.IsZero() {
		return fmt.Errorf("全盘备份清单缺少创建时间")
	}
	if manifest.Database.Path != fullBackupDatabasePath || manifest.Database.IntegrityCheck != "ok" {
		return fmt.Errorf("全盘备份数据库信息无效")
	}
	allowedTrees := map[string]bool{
		fullBackupAttachmentsPath: true,
		fullBackupContractsPath:   true,
	}
	if manifest.FormatVersion == fullBackupFormatVersion {
		allowedTrees[fullBackupUploadsPath] = true
		allowedTrees[fullBackupExportsPath] = true
	}
	if len(manifest.Trees) < 2 || len(manifest.Trees) > len(allowedTrees) {
		return fmt.Errorf("全盘备份目录清单数量无效")
	}
	treeSeen := make(map[string]bool, len(allowedTrees))
	for _, tree := range manifest.Trees {
		if !allowedTrees[tree.Name] || tree.Path != tree.Name || treeSeen[tree.Name] {
			return fmt.Errorf("全盘备份目录清单无效")
		}
		treeSeen[tree.Name] = true
	}
	if !treeSeen[fullBackupAttachmentsPath] || !treeSeen[fullBackupContractsPath] {
		return fmt.Errorf("全盘备份目录清单不完整")
	}

	stats := make(map[string]fullBackupTreeInfo, len(manifest.Trees))
	fileSet := make(map[string]bool, len(manifest.Files))
	for _, tree := range manifest.Trees {
		stats[tree.Name] = fullBackupTreeInfo{Name: tree.Name, Path: tree.Path}
	}
	for _, file := range manifest.Files {
		if err := validateFullBackupArchivePath(file.Path); err != nil {
			return err
		}
		if file.Path == fullBackupManifestPath || file.Size < 0 || len(file.SHA256) != sha256.Size*2 {
			return fmt.Errorf("全盘备份文件清单无效: %s", file.Path)
		}
		if file.Path != fullBackupDatabasePath {
			treeName := fullBackupArchiveTree(file.Path)
			if treeName == "" || !treeSeen[treeName] {
				return fmt.Errorf("全盘备份文件未归属已声明目录: %s", file.Path)
			}
		}
		if _, err := hex.DecodeString(file.SHA256); err != nil {
			return fmt.Errorf("全盘备份文件哈希无效: %s", file.Path)
		}
		fileSet[file.Path] = true
		for treeName := range stats {
			if strings.HasPrefix(file.Path, treeName+"/") {
				tree := stats[treeName]
				tree.FileCount++
				tree.TotalBytes += file.Size
				stats[treeName] = tree
				break
			}
		}
	}
	missingSeen := make(map[string]bool, len(manifest.MissingFiles))
	for _, item := range manifest.MissingFiles {
		if item.Table == "" || item.ID <= 0 || !allowedTrees[item.Tree] || !treeSeen[item.Tree] || strings.TrimSpace(item.Path) == "" {
			return fmt.Errorf("全盘备份缺失文件清单无效")
		}
		key := item.Tree + "/" + item.Path
		if err := validateFullBackupArchivePath(key); err != nil {
			return err
		}
		if missingSeen[key] || fileSet[key] {
			return fmt.Errorf("全盘备份缺失文件清单重复或与文件清单冲突: %s", key)
		}
		missingSeen[key] = true
	}
	for _, tree := range manifest.Trees {
		got := stats[tree.Name]
		if got.FileCount != tree.FileCount || got.TotalBytes != tree.TotalBytes {
			return fmt.Errorf("全盘备份目录统计不一致: %s", tree.Name)
		}
	}
	return nil
}

func verifyFullBackupZipEntry(entry *zip.File, want fullBackupFileInfo) error {
	reader, err := entry.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	hasher := sha256.New()
	written, err := io.Copy(hasher, io.LimitReader(reader, want.Size+1))
	if err != nil {
		return err
	}
	if written != want.Size {
		return fmt.Errorf("全盘备份文件大小不符: %s", entry.Name)
	}
	if hex.EncodeToString(hasher.Sum(nil)) != strings.ToLower(want.SHA256) {
		return fmt.Errorf("全盘备份文件哈希不符: %s", entry.Name)
	}
	return nil
}

func copyFullBackupZipEntry(entry *zip.File, dst io.Writer) error {
	reader, err := entry.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	_, err = io.Copy(dst, reader)
	return err
}

func verifyFullBackupDatabase(dbPath, appVersion string) error {
	if err := verifyUploadedBackup(dbPath); err != nil {
		return err
	}
	probe, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		return err
	}
	defer func() {
		if sqlDB, e := probe.DB(); e == nil {
			_ = sqlDB.Close()
		}
	}()
	if err := validateFullBackupDatabaseSchema(probe, appVersion); err != nil {
		return err
	}
	current := strings.TrimPrefix(strings.TrimPrefix(version.Version, "v"), "V")
	if current == "" || current == "dev" || current == "unknown" {
		return nil
	}
	// 先明确判断表是否存在，只有“确实没有 upgrade_records”这一种情况
	// 可以降级放行。缺列、损坏、权限等查询错误必须原样返回，不能伪装成
	// 老备份而继续恢复。
	var upgradeTables int64
	if err := probe.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='upgrade_records'").Scan(&upgradeTables).Error; err != nil {
		return fmt.Errorf("检查升级记录表失败: %w", err)
	}
	if upgradeTables == 0 {
		return nil
	}
	rows, err := probe.Raw("SELECT version FROM upgrade_records").Rows()
	if err != nil {
		return fmt.Errorf("读取备份升级记录失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var applied string
		if err := rows.Scan(&applied); err != nil {
			return err
		}
		if compareFullBackupVersions(applied, current) > 0 {
			return fmt.Errorf("备份数据库版本 %s 高于当前程序 %s，拒绝降级恢复", applied, current)
		}
	}
	return rows.Err()
}

func validateFullBackupDatabaseSchema(db *gorm.DB, appVersion string) error {
	if db == nil {
		return fmt.Errorf("数据库未就绪")
	}
	for _, table := range fullBackupTablesForVersion(appVersion) {
		var count int64
		if err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&count).Error; err != nil {
			return fmt.Errorf("检查核心数据表 %s 失败: %w", table, err)
		}
		if count == 0 {
			return fmt.Errorf("缺少核心数据表 %s", table)
		}
	}
	var users int64
	if err := db.Table("users").Count(&users).Error; err != nil {
		return fmt.Errorf("检查备份账号失败: %w", err)
	}
	if users == 0 {
		return fmt.Errorf("备份中没有任何账号，拒绝作为可恢复备份")
	}
	return nil
}

// verifyFullBackupDatabaseReferences 逐一核对数据库里登记的文件路径确实
// 存在于附件/合同树。exists 在创建时查磁盘，在归档校验时查 zip 条目，
// 两者复用同一套规则，避免“库能恢复但照片/合同全丢”。
func verifyFullBackupDatabaseReferences(dbPath string, exists func(tree, rel string) bool) ([]fullBackupMissingReference, error) {
	if exists == nil {
		return nil, fmt.Errorf("未提供附件/合同存在性校验器")
	}
	probe, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		return nil, err
	}
	defer func() {
		if sqlDB, e := probe.DB(); e == nil {
			_ = sqlDB.Close()
		}
	}()

	missing := make([]fullBackupMissingReference, 0)
	for _, spec := range []struct {
		table      string
		column     string
		tree       string
		allowEmpty bool
	}{
		{table: "contracts", column: "file_path", tree: fullBackupContractsPath},
		{table: "tenant_attachments", column: "file_path", tree: fullBackupAttachmentsPath},
		{table: "room_photos", column: "file_path", tree: fullBackupAttachmentsPath},
		{table: "room_item_photos", column: "file_path", tree: fullBackupAttachmentsPath},
		{table: "meter_photos", column: "file_path", tree: fullBackupAttachmentsPath},
		{table: "tenant_applications", column: "id_photo", tree: fullBackupAttachmentsPath, allowEmpty: true},
	} {
		if !tableExists(probe, spec.table) {
			continue
		}
		rows, err := probe.Raw("SELECT id, " + spec.column + " FROM " + spec.table).Rows()
		if err != nil {
			return nil, fmt.Errorf("读取 %s 文件引用失败: %w", spec.table, err)
		}
		for rows.Next() {
			var id int64
			var rel string
			if err := rows.Scan(&id, &rel); err != nil {
				rows.Close()
				return nil, fmt.Errorf("读取 %s 文件引用失败: %w", spec.table, err)
			}
			if spec.allowEmpty && strings.TrimSpace(rel) == "" {
				continue
			}
			clean, err := normalizeFullBackupReference(spec.tree, rel)
			if err != nil {
				rows.Close()
				return nil, fmt.Errorf("%s 第 %d 行文件引用无效: %w", spec.table, id, err)
			}
			if !exists(spec.tree, clean) {
				missing = append(missing, fullBackupMissingReference{Table: spec.table, ID: id, Tree: spec.tree, Path: clean})
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("读取 %s 文件引用失败: %w", spec.table, err)
		}
		_ = rows.Close()
	}

	for _, spec := range []struct {
		table  string
		column string
	}{
		{table: "tenant_change_requests", column: "new_photos"},
		{table: "room_applications", column: "photos"},
	} {
		if !tableExists(probe, spec.table) {
			continue
		}
		rows, err := probe.Raw("SELECT id, " + spec.column + " FROM " + spec.table).Rows()
		if err != nil {
			return nil, fmt.Errorf("读取 %s 文件引用失败: %w", spec.table, err)
		}
		for rows.Next() {
			var id int64
			var raw string
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return nil, fmt.Errorf("读取 %s 文件引用失败: %w", spec.table, err)
			}
			if strings.TrimSpace(raw) == "" {
				continue
			}
			var refs []string
			if err := json.Unmarshal([]byte(raw), &refs); err != nil {
				rows.Close()
				return nil, fmt.Errorf("%s 第 %d 行文件引用不是有效 JSON: %w", spec.table, id, err)
			}
			for _, ref := range refs {
				clean, err := normalizeFullBackupReference(fullBackupAttachmentsPath, ref)
				if err != nil {
					rows.Close()
					return nil, fmt.Errorf("%s 第 %d 行文件引用无效: %w", spec.table, id, err)
				}
				if !exists(fullBackupAttachmentsPath, clean) {
					missing = append(missing, fullBackupMissingReference{Table: spec.table, ID: id, Tree: fullBackupAttachmentsPath, Path: clean})
				}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("读取 %s 文件引用失败: %w", spec.table, err)
		}
		_ = rows.Close()
	}
	if len(missing) > 1 {
		seen := make(map[string]bool, len(missing))
		unique := missing[:0]
		for _, item := range missing {
			key := item.Tree + "/" + item.Path
			if seen[key] {
				continue
			}
			seen[key] = true
			unique = append(unique, item)
		}
		missing = unique
	}
	return missing, nil
}

func normalizeFullBackupReference(tree, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || strings.Contains(rel, "\\") || strings.ContainsRune(rel, 0) {
		return "", fmt.Errorf("空路径或非法路径 %q", rel)
	}
	if err := validateFullBackupArchivePath(tree + "/" + rel); err != nil {
		return "", err
	}
	return rel, nil
}

func compareFullBackupVersions(a, b string) int {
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

func listFullBackups() ([]fullBackupItem, error) {
	entries, err := os.ReadDir(fullBackupsDir())
	if err != nil {
		return nil, err
	}
	items := make([]fullBackupItem, 0)
	for _, entry := range entries {
		if entry.IsDir() || !fullBackupNamePattern.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		archivePath := filepath.Join(fullBackupsDir(), entry.Name())
		item := fullBackupItem{Name: entry.Name(), Size: info.Size(), CreatedAt: info.ModTime()}
		if manifest, manifestErr := readFullBackupManifestFile(archivePath); manifestErr == nil {
			if err := validateFullBackupManifest(manifest); err != nil {
				item.ValidationErr = err.Error()
			} else {
				item.ManifestValid = true
				item.FormatVersion = manifest.FormatVersion
				item.AppVersion = manifest.App.Version
				item.FileCount = len(manifest.Files)
				item.Reason = manifest.Reason
				item.MissingFiles = len(manifest.MissingFiles)
				item.MissingFileDetails = append([]fullBackupMissingReference(nil), manifest.MissingFiles...)
			}
		} else {
			item.ValidationErr = manifestErr.Error()
		}
		if item.ManifestValid {
			if err := verifyFullBackupArchiveCached(archivePath, info); err != nil {
				item.ValidationErr = err.Error()
			} else {
				item.Valid = true
				item.Recoverable = true
			}
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name > items[j].Name })
	return items, nil
}

func verifyFullBackupArchiveCached(archivePath string, info os.FileInfo) error {
	key := fmt.Sprintf("%s|%d|%d", archivePath, info.Size(), info.ModTime().UnixNano())
	if cached, ok := fullBackupVerificationCache.Load(key); ok {
		if message, ok := cached.(string); ok && message != "" {
			return errors.New(message)
		}
		return nil
	}
	_, err := verifyFullBackupArchive(archivePath)
	if err != nil {
		fullBackupVerificationCache.Store(key, err.Error())
		return err
	}
	fullBackupVerificationCache.Store(key, "")
	return nil
}

func readFullBackupManifestFile(archivePath string) (*fullBackupManifest, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	for _, file := range reader.File {
		if file.Name == fullBackupManifestPath {
			return readFullBackupManifestEntry(file)
		}
	}
	return nil, fmt.Errorf("缺少 manifest.json")
}

func pruneFullBackups(db *gorm.DB) (int, error) {
	items, err := listFullBackups()
	if err != nil {
		return 0, err
	}
	keep := fullBackupKeepCount(db)
	protected := ""
	for _, item := range items {
		if item.Reason == "pre_restore" {
			protected = item.Name
			break
		}
	}
	removed := 0
	validKept := 0
	for _, item := range items {
		// 损坏或暂不可恢复的归档既不占保留份数，也不由自动清理删除，
		// 避免一次误删把用户仅剩的现场证据毁掉。
		if !item.Recoverable {
			continue
		}
		if item.Name == protected {
			continue
		}
		validKept++
		if validKept <= keep {
			continue
		}
		if err := os.Remove(filepath.Join(fullBackupsDir(), item.Name)); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

func uniqueFullBackupName(dir string) (string, error) {
	base := "fullbackup_" + time.Now().Format("20060102_150405")
	name := base + ".zip"
	for i := 1; i <= 99; i++ {
		if _, err := os.Stat(filepath.Join(dir, name)); os.IsNotExist(err) {
			return name, nil
		}
		name = fmt.Sprintf("%s-%d.zip", base, i)
	}
	return "", fmt.Errorf("全盘备份文件名冲突过多，请稍后重试")
}

func handleListFullBackups(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		items, err := listFullBackups()
		if err != nil {
			logger.Error("读取全盘备份列表失败: %v", err)
			response.ErrorInternal(c, "读取全盘备份列表失败")
			return
		}
		response.Success(c, gin.H{
			"items":      items,
			"dir":        fullBackupsDir(),
			"keep_count": fullBackupKeepCount(db),
		})
	}
}

func handleCreateFullBackup(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		name, err := CreateFullBackup(db, "manual")
		if err != nil {
			logger.Error("手动全盘备份失败: %v", err)
			response.ErrorInternal(c, "全盘备份失败："+err.Error())
			return
		}
		audit.Log(db, c, "full_backup_create", "backup", 0, name)
		missingFiles := 0
		missingFileDetails := make([]fullBackupMissingReference, 0)
		if manifest, manifestErr := readFullBackupManifestFile(filepath.Join(fullBackupsDir(), name)); manifestErr == nil {
			missingFiles = len(manifest.MissingFiles)
			missingFileDetails = append(missingFileDetails, manifest.MissingFiles...)
		}
		webdavUploaded, webdavErr := false, ""
		if fullBackupWebdavReady(db) {
			if err := uploadFullBackupToWebdav(db, name); err != nil {
				webdavErr = err.Error()
				logger.Error("全盘备份上传 WebDAV 失败 %s: %v", name, err)
			} else {
				webdavUploaded = true
			}
		}
		response.Success(c, gin.H{
			"name": name, "missing_files": missingFiles, "missing_file_details": missingFileDetails,
			"webdav_uploaded": webdavUploaded, "webdav_error": webdavErr,
		})
	}
}

func handleMissingFullBackupFiles() gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		if !fullBackupNamePattern.MatchString(name) {
			response.ErrorBadRequest(c, "无效的全盘备份文件名")
			return
		}
		manifest, err := readFullBackupManifestFile(filepath.Join(fullBackupsDir(), name))
		if err != nil {
			response.ErrorNotFound(c, "全盘备份不存在或清单无效")
			return
		}
		if err := validateFullBackupManifest(manifest); err != nil {
			response.ErrorBadRequest(c, "全盘备份清单无效："+err.Error())
			return
		}
		details := manifest.MissingFiles
		if details == nil {
			details = make([]fullBackupMissingReference, 0)
		}
		response.Success(c, gin.H{"name": name, "missing_files": details})
	}
}

func handleDownloadFullBackup() gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		if !fullBackupNamePattern.MatchString(name) {
			response.ErrorBadRequest(c, "无效的全盘备份文件名")
			return
		}
		filePath := filepath.Join(fullBackupsDir(), name)
		if info, err := os.Stat(filePath); err != nil || info.IsDir() {
			response.ErrorNotFound(c, "全盘备份不存在")
			return
		}
		c.FileAttachment(filePath, name)
	}
}

func handleDeleteFullBackup(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		if !fullBackupNamePattern.MatchString(name) {
			response.ErrorBadRequest(c, "无效的全盘备份文件名")
			return
		}
		if err := os.Remove(filepath.Join(fullBackupsDir(), name)); err != nil {
			response.ErrorNotFound(c, "全盘备份不存在")
			return
		}
		audit.Log(db, c, "full_backup_delete", "backup", 0, name)
		response.Success(c, gin.H{"ok": true})
	}
}

// handleBatchDeleteFullBackup 批量删除全盘备份（2026-12-25）：逐个删除并汇总，
// 不存在的写进失败明细，不影响其余备份删除。
func handleBatchDeleteFullBackup(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		names, ok := bindBatchNames(c, "请选择要删除的全盘备份")
		if !ok {
			return
		}
		res := newBatchResult(len(names))
		dir := fullBackupsDir()
		for _, name := range names {
			if !fullBackupNamePattern.MatchString(name) {
				res.addFailure(0, name, "文件名无效，已跳过")
				continue
			}
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				if os.IsNotExist(err) {
					res.addFailure(0, name, "全盘备份不存在或已被删除")
				} else {
					logger.Error("删除全盘备份失败 %s: %v", name, err)
					res.addFailure(0, name, "删除失败，请稍后重试")
				}
				continue
			}
			res.Success++
			audit.Log(db, c, "full_backup_delete", "backup", 0, name)
		}
		response.Success(c, res)
	}
}

func handleUploadFullBackup(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxFullBackupUploadBytes)
		tmpPath, originalName, err := receiveFullBackupUpload(c)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				response.ErrorBadRequest(c, "全盘备份文件过大，上限 2GB")
				return
			}
			response.ErrorBadRequest(c, err.Error())
			return
		}
		defer os.Remove(tmpPath)

		if _, err := verifyFullBackupArchive(tmpPath); err != nil {
			response.ErrorBadRequest(c, "全盘备份校验失败："+err.Error())
			return
		}
		name, err := uniqueFullBackupName(fullBackupsDir())
		if err != nil {
			response.ErrorInternal(c, err.Error())
			return
		}
		if err := os.Rename(tmpPath, filepath.Join(fullBackupsDir(), name)); err != nil {
			response.ErrorInternal(c, "保存全盘备份失败")
			return
		}
		audit.Log(db, c, "full_backup_upload", "backup", 0,
			fmt.Sprintf("%s（原文件 %s）", name, originalName))
		response.Success(c, gin.H{"name": name})
	}
}

func receiveFullBackupUpload(c *gin.Context) (string, string, error) {
	reader, err := c.Request.MultipartReader()
	if err != nil {
		return "", "", fmt.Errorf("请选择要上传的全盘备份文件（.zip）")
	}
	var tmpPath, originalName string
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", "", err
		}
		if part.FormName() != "file" {
			_ = part.Close()
			continue
		}
		if tmpPath != "" {
			_ = part.Close()
			os.Remove(tmpPath)
			return "", "", fmt.Errorf("一次只能上传一个全盘备份文件")
		}
		originalName = part.FileName()
		if !strings.HasSuffix(strings.ToLower(originalName), ".zip") {
			_ = part.Close()
			return "", "", fmt.Errorf("只支持 .zip 全盘备份文件")
		}
		tmp, err := os.CreateTemp(fullBackupsDir(), ".upload-full-*.tmp")
		if err != nil {
			_ = part.Close()
			return "", "", err
		}
		tmpPath = tmp.Name()
		_, copyErr := io.Copy(tmp, part)
		closeErr := tmp.Close()
		_ = part.Close()
		if copyErr != nil {
			os.Remove(tmpPath)
			return "", "", copyErr
		}
		if closeErr != nil {
			os.Remove(tmpPath)
			return "", "", closeErr
		}
	}
	if tmpPath == "" {
		return "", "", fmt.Errorf("请选择要上传的全盘备份文件（.zip）")
	}
	return tmpPath, originalName, nil
}
