package backup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

// UpgradeSnapshot 是一次升级前的完整回退点。数据库与业务文件分开保存，
// 但 CreateUpgradeSnapshot 会在 SQLite 写锁保护下复核文件，确保两者来自
// 同一个可恢复时点。
type UpgradeSnapshot struct {
	DatabasePath      string
	DatabaseSHA256    string
	FilesRoot         string
	FilesManifest     string
	FilesSHA256       string
	Roots             []string
	SourceDataVersion int64
}

// 下列函数变量是失败路径测试接缝；生产环境使用默认实现。
var (
	upgradeSnapshotCopyFile   = copyFile
	upgradeSnapshotBeforeLock func() error
)

// CreateUpgradeSnapshot 创建 SQLite 一致快照，并在同一写锁保护下复制业务
// 文件、生成 SHA256 清单。roots 只接受数据目录下的安全一级目录名；调用方
// 必须显式排除 backups/logs/full-backups 等非业务目录。
func CreateUpgradeSnapshot(db *gorm.DB, dataDir string, roots []string) (*UpgradeSnapshot, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未就绪")
	}
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("数据目录为空")
	}
	normalizedRoots, err := normalizeUpgradeRoots(roots)
	if err != nil {
		return nil, err
	}

	backupsDir := filepath.Join(dataDir, dirName)
	if err := os.MkdirAll(backupsDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建升级快照目录失败: %w", err)
	}
	snapshotDir, err := os.MkdirTemp(backupsDir, "upgrade_"+time.Now().Format("20060102_150405")+"-")
	if err != nil {
		return nil, fmt.Errorf("创建升级快照临时目录失败: %w", err)
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(snapshotDir)
		}
	}()

	filesRoot := filepath.Join(snapshotDir, "files")
	for _, root := range normalizedRoots {
		if err := os.MkdirAll(filepath.Join(filesRoot, filepath.FromSlash(root)), 0o700); err != nil {
			return nil, fmt.Errorf("创建升级文件快照目录失败: %w", err)
		}
	}

	databasePath := filepath.Join(snapshotDir, "rental.db")
	manifestPath := filepath.Join(snapshotDir, "files.sha256")

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("获取 SQLite 连接失败: %w", err)
	}
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		return nil, fmt.Errorf("获取 SQLite 快照连接失败: %w", err)
	}
	defer conn.Close()

	var dataVersionBefore int64
	if err := conn.QueryRowContext(context.Background(), "PRAGMA data_version").Scan(&dataVersionBefore); err != nil {
		return nil, fmt.Errorf("读取 SQLite 数据版本失败: %w", err)
	}
	if _, err := conn.ExecContext(context.Background(), "VACUUM INTO ?", databasePath); err != nil {
		return nil, fmt.Errorf("创建 SQLite 一致快照失败: %w", err)
	}
	if err := validateUpgradeSQLite(databasePath); err != nil {
		return nil, err
	}
	databaseHash, err := upgradeFileSHA256(databasePath)
	if err != nil {
		return nil, fmt.Errorf("计算升级数据库快照校验和失败: %w", err)
	}

	if upgradeSnapshotBeforeLock != nil {
		if err := upgradeSnapshotBeforeLock(); err != nil {
			return nil, fmt.Errorf("升级快照前置检查失败: %w", err)
		}
	}

	// BEGIN IMMEDIATE 在 WAL 模式下同样取得写锁，可阻止其他连接在文件
	// 复制期间提交。若外部连接正持有写锁，这里会明确失败而不是复制出
	// 一个介于两个时点之间的混合快照。
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		return nil, fmt.Errorf("无法锁定 SQLite 创建一致快照（可能有外部连接正在写入）: %w", err)
	}
	locked := true
	defer func() {
		if locked {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	var dataVersionLocked int64
	if err := conn.QueryRowContext(context.Background(), "PRAGMA data_version").Scan(&dataVersionLocked); err != nil {
		return nil, fmt.Errorf("复核 SQLite 数据版本失败: %w", err)
	}
	if dataVersionLocked != dataVersionBefore {
		return nil, fmt.Errorf("SQLite 数据在快照期间被外部连接修改，无法获得一致快照")
	}

	sourceFiles, err := scanUpgradeFiles(dataDir, normalizedRoots)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(sourceFiles))
	for relPath := range sourceFiles {
		paths = append(paths, relPath)
	}
	sort.Strings(paths)
	for _, relPath := range paths {
		sourcePath := filepath.Join(dataDir, filepath.FromSlash(relPath))
		targetPath := filepath.Join(filesRoot, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
			return nil, fmt.Errorf("创建升级文件快照子目录失败: %w", err)
		}
		if err := upgradeSnapshotCopyFile(sourcePath, targetPath); err != nil {
			return nil, fmt.Errorf("复制升级前文件失败 %s: %w", relPath, err)
		}
		if err := os.Chmod(targetPath, 0o600); err != nil {
			return nil, fmt.Errorf("设置升级文件快照权限失败 %s: %w", relPath, err)
		}
		copiedHash, err := upgradeFileSHA256(targetPath)
		if err != nil {
			return nil, fmt.Errorf("计算升级文件快照校验和失败 %s: %w", relPath, err)
		}
		if copiedHash != sourceFiles[relPath] {
			return nil, fmt.Errorf("升级前文件复制后哈希不一致: %s", relPath)
		}
	}

	var manifest strings.Builder
	for _, relPath := range paths {
		manifest.WriteString(sourceFiles[relPath])
		manifest.WriteString("  ")
		manifest.WriteString(relPath)
		manifest.WriteByte('\n')
	}
	if err := writeUpgradeManifest(manifestPath, manifest.String()); err != nil {
		return nil, err
	}

	// 复制期间源目录仍可能被不遵守 SQLite 锁的其他进程修改；再扫一遍并
	// 比对完整清单，新增、删除或内容变化都会阻止升级。
	sourceAfter, err := scanUpgradeFiles(dataDir, normalizedRoots)
	if err != nil {
		return nil, err
	}
	if err := compareUpgradeFileMaps(sourceFiles, sourceAfter); err != nil {
		return nil, err
	}

	if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		return nil, fmt.Errorf("释放 SQLite 升级快照锁失败: %w", err)
	}
	locked = false

	manifestHash, err := upgradeFileSHA256(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("计算升级文件清单校验和失败: %w", err)
	}
	success = true
	return &UpgradeSnapshot{
		DatabasePath:      databasePath,
		DatabaseSHA256:    databaseHash,
		FilesRoot:         filesRoot,
		FilesManifest:     manifestPath,
		FilesSHA256:       manifestHash,
		Roots:             normalizedRoots,
		SourceDataVersion: dataVersionLocked,
	}, nil
}

// ValidateUpgradeFiles 用升级前清单核对指定根目录。root 为数据目录时校验
// 现场；为文件快照目录时校验回退点。requireRoots 为 true 时每个业务根目录
// 都必须存在。
func ValidateUpgradeFiles(root, manifestPath string, roots []string, requireRoots bool) error {
	normalizedRoots, err := normalizeUpgradeRoots(roots)
	if err != nil {
		return err
	}
	info, err := os.Lstat(manifestPath)
	if err != nil {
		return fmt.Errorf("读取升级前文件清单失败: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("升级前文件清单不是普通文件")
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("读取升级前文件清单失败: %w", err)
	}

	allowed := make(map[string]bool, len(normalizedRoots))
	for _, rootName := range normalizedRoots {
		allowed[rootName] = true
	}
	expected := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		checksum, relPath, ok := strings.Cut(line, "  ")
		if !ok || len(checksum) != sha256.Size*2 {
			return fmt.Errorf("升级前文件清单格式无效")
		}
		if _, err := hex.DecodeString(checksum); err != nil {
			return fmt.Errorf("升级前文件清单哈希无效: %w", err)
		}
		clean := filepath.ToSlash(filepath.Clean(relPath))
		if clean != relPath || relPath == "" || filepath.IsAbs(relPath) || strings.ContainsAny(relPath, "\\\x00\r\n") {
			return fmt.Errorf("升级前文件清单包含非法路径 %q", relPath)
		}
		rootName := strings.SplitN(clean, "/", 2)[0]
		if !allowed[rootName] {
			return fmt.Errorf("升级前文件清单包含未授权目录 %q", relPath)
		}
		if _, exists := expected[clean]; exists {
			return fmt.Errorf("升级前文件清单包含重复路径 %s", clean)
		}
		expected[clean] = strings.ToLower(checksum)
	}

	for _, rootName := range normalizedRoots {
		rootPath := filepath.Join(root, filepath.FromSlash(rootName))
		rootInfo, err := os.Lstat(rootPath)
		if os.IsNotExist(err) {
			if requireRoots {
				return fmt.Errorf("升级前文件快照缺少目录: %s", rootName)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("读取升级前目录 %s 失败: %w", rootName, err)
		}
		if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
			return fmt.Errorf("升级前目录包含符号链接或不是目录: %s", rootName)
		}
		err = filepath.WalkDir(rootPath, func(filePath string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if filePath != rootPath && entry.IsDir() && isUpgradeTempDir(entry.Name()) {
				return filepath.SkipDir
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("升级前目录包含符号链接: %s", filePath)
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("升级前目录包含特殊文件: %s", filePath)
			}
			if isUpgradeTempFile(entry.Name()) {
				return nil
			}
			relPath, err := filepath.Rel(root, filePath)
			if err != nil {
				return err
			}
			relPath = filepath.ToSlash(relPath)
			want, ok := expected[relPath]
			if !ok {
				return fmt.Errorf("升级前文件清单未声明文件: %s", relPath)
			}
			got, err := upgradeFileSHA256(filePath)
			if err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("升级前文件哈希不匹配: %s", relPath)
			}
			delete(expected, relPath)
			return nil
		})
		if err != nil {
			return fmt.Errorf("升级前目录校验失败: %w", err)
		}
	}
	if len(expected) > 0 {
		missing := make([]string, 0, len(expected))
		for relPath := range expected {
			missing = append(missing, relPath)
		}
		sort.Strings(missing)
		return fmt.Errorf("升级前文件清单声明但文件缺失: %s", missing[0])
	}
	return nil
}

func normalizeUpgradeRoots(roots []string) ([]string, error) {
	if len(roots) == 0 {
		return nil, fmt.Errorf("升级快照目录列表为空")
	}
	seen := make(map[string]bool, len(roots))
	normalized := make([]string, 0, len(roots))
	for _, root := range roots {
		if root == "" || root == "." || root == ".." || filepath.IsAbs(root) || strings.ContainsAny(root, "/\\") || isUpgradeTempDir(root) {
			return nil, fmt.Errorf("升级快照包含非法目录 %q", root)
		}
		if seen[root] {
			return nil, fmt.Errorf("升级快照包含重复目录 %q", root)
		}
		seen[root] = true
		normalized = append(normalized, root)
	}
	sort.Strings(normalized)
	return normalized, nil
}

func scanUpgradeFiles(dataDir string, roots []string) (map[string]string, error) {
	files := make(map[string]string)
	for _, root := range roots {
		rootPath := filepath.Join(dataDir, filepath.FromSlash(root))
		info, err := os.Lstat(rootPath)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("读取升级前目录 %s 失败: %w", root, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, fmt.Errorf("升级前目录包含符号链接或不是目录: %s", root)
		}
		err = filepath.WalkDir(rootPath, func(filePath string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if filePath != rootPath && entry.IsDir() && isUpgradeTempDir(entry.Name()) {
				return filepath.SkipDir
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("升级前目录包含符号链接: %s", filePath)
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("升级前目录包含特殊文件: %s", filePath)
			}
			if isUpgradeTempFile(entry.Name()) {
				return nil
			}
			relPath, err := filepath.Rel(dataDir, filePath)
			if err != nil {
				return err
			}
			relPath = filepath.ToSlash(relPath)
			if strings.ContainsAny(relPath, "\x00\r\n") {
				return fmt.Errorf("升级前文件路径包含换行或空字符: %q", relPath)
			}
			hash, err := upgradeFileSHA256(filePath)
			if err != nil {
				return fmt.Errorf("计算升级前文件校验和失败 %s: %w", relPath, err)
			}
			files[relPath] = hash
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("扫描升级前目录 %s 失败: %w", root, err)
		}
	}
	return files, nil
}

func compareUpgradeFileMaps(before, after map[string]string) error {
	if len(before) != len(after) {
		return fmt.Errorf("升级前文件在快照期间发生新增或删除，无法获得一致快照")
	}
	for relPath, hash := range before {
		if after[relPath] != hash {
			return fmt.Errorf("升级前文件在快照期间发生变化: %s", relPath)
		}
	}
	return nil
}

func writeUpgradeManifest(path, content string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("创建升级前文件清单失败: %w", err)
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		return fmt.Errorf("写入升级前文件清单失败: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("同步升级前文件清单失败: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("关闭升级前文件清单失败: %w", err)
	}
	return nil
}

func validateUpgradeSQLite(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	probe, err := sql.Open("sqlite3", u.String()+"?mode=ro&_pragma=query_only(ON)")
	if err != nil {
		return fmt.Errorf("打开升级数据库快照失败: %w", err)
	}
	defer probe.Close()
	rows, err := probe.Query("PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("升级数据库快照完整性检查失败: %w", err)
	}
	defer rows.Close()
	results := make([]string, 0, 1)
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return fmt.Errorf("读取升级数据库快照完整性结果失败: %w", err)
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("升级数据库快照完整性检查失败: %w", err)
	}
	if len(results) != 1 || results[0] != "ok" {
		return fmt.Errorf("升级数据库快照完整性检查未通过: %s", strings.Join(results, "; "))
	}
	return nil
}

func upgradeFileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	_, copyErr := io.Copy(hasher, file)
	closeErr := file.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}
func isUpgradeTempDir(name string) bool {
	switch strings.ToLower(name) {
	case "backups", "logs", "full-backups", "tmp", "temp", ".tmp", ".temp", "room-apply-tmp":
		return true
	}
	return strings.HasPrefix(name, ".upgrade-") || strings.HasPrefix(name, ".rental-restore-")
}

func isUpgradeTempFile(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, ".upload-") || strings.HasSuffix(lower, ".tmp") || strings.HasSuffix(lower, ".temp")
}
