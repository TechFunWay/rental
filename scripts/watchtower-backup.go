// watchtower-backup 是 Watchtower pre-update lifecycle hook 使用的静态辅助程序。
// 备份优先调用应用自身的全盘备份接口：该接口持有业务写闸，并用 SQLite
// VACUUM INTO 生成一致快照。本程序随后独立校验归档清单、SHA256 与数据库
// integrity_check，全部通过后才发布到 backups/；任何失败都以非 0 退出，
// 让 Watchtower 中止本次升级。
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const (
	defaultDataDir         = "/app/data"
	defaultBackupTimeout   = 30 * time.Minute
	fullBackupDirName      = "full-backups"
	fullBackupManifestPath = "manifest.json"
	fullBackupDatabase     = "database/rental.db"

	maxArchiveEntries   = 200000
	maxExpandedBytes    = int64(20 << 30)
	maxManifestBytes    = int64(64 << 20)
	maxAPIResponseBytes = int64(64 << 20)
)

var fullBackupNamePattern = regexp.MustCompile(`^fullbackup_\d{8}_\d{6}(?:-\d+)?\.zip$`)

type backupConfig struct {
	dataDir   string
	backupDir string
	dbPath    string
	apiURL    string
	apiToken  string
	timeout   time.Duration
}

type fullBackupManifest struct {
	Format        string                 `json:"format"`
	FormatVersion int                    `json:"format_version"`
	CreatedAt     time.Time              `json:"created_at"`
	App           fullBackupAppInfo      `json:"app"`
	Reason        string                 `json:"reason,omitempty"`
	Database      fullBackupDatabaseInfo `json:"database"`
	Trees         []fullBackupTreeInfo   `json:"trees"`
	Files         []fullBackupFileInfo   `json:"files"`
	MissingFiles  []fullBackupMissingRef `json:"missing_files,omitempty"`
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

type fullBackupMissingRef struct {
	Table string `json:"table"`
	ID    int64  `json:"id"`
	Tree  string `json:"tree"`
	Path  string `json:"path"`
}

func main() {
	verifyPath := flag.String("verify-archive", "", "校验一份已有的 rental 全盘备份 ZIP 后退出")
	flag.Parse()

	if strings.TrimSpace(*verifyPath) != "" {
		if _, err := verifyFullBackupArchiveContext(context.Background(), *verifyPath); err != nil {
			fmt.Fprintln(os.Stderr, "Watchtower 备份校验失败：", err)
			os.Exit(1)
		}
		fmt.Println("Watchtower 备份校验通过：", *verifyPath)
		return
	}

	archive, err := run(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "Watchtower 升级前备份失败：", err)
		os.Exit(1)
	}
	fmt.Println("Watchtower 升级前备份完成：", archive)
}

func run(parent context.Context) (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	return createBackup(parent, cfg, time.Now().UTC())
}

func loadConfig() (backupConfig, error) {
	dataDir := envOrDefault("DATA_DIR", defaultDataDir)
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return backupConfig{}, fmt.Errorf("解析数据目录失败：%w", err)
	}
	info, err := os.Stat(absData)
	if err != nil {
		return backupConfig{}, fmt.Errorf("数据目录不可访问：%w", err)
	}
	if !info.IsDir() {
		return backupConfig{}, fmt.Errorf("数据目录不是目录：%s", absData)
	}

	backupDir := envOrDefault("BACKUP_DIR", filepath.Join(absData, "backups"))
	absBackup, err := filepath.Abs(backupDir)
	if err != nil {
		return backupConfig{}, fmt.Errorf("解析备份目录失败：%w", err)
	}
	dbPath := envOrDefault("DB_PATH", filepath.Join(absData, "db", "rental.db"))
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return backupConfig{}, fmt.Errorf("解析数据库路径失败：%w", err)
	}
	dbInfo, err := os.Stat(absDB)
	if err != nil {
		return backupConfig{}, fmt.Errorf("数据库不可访问：%w", err)
	}
	if !dbInfo.Mode().IsRegular() {
		return backupConfig{}, fmt.Errorf("数据库不是普通文件：%s", absDB)
	}

	port := envOrDefault("PORT", "8910")
	apiURL := envOrDefault("WATCHTOWER_BACKUP_API_URL", "http://127.0.0.1:"+port+"/api/rental/backups/full")
	parsedURL, err := url.Parse(apiURL)
	if err != nil || parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return backupConfig{}, fmt.Errorf("无效的应用备份接口地址：%q", apiURL)
	}

	timeout := defaultBackupTimeout
	if raw := strings.TrimSpace(os.Getenv("WATCHTOWER_BACKUP_TIMEOUT")); raw != "" {
		timeout, err = time.ParseDuration(raw)
		if err != nil || timeout <= 0 {
			return backupConfig{}, fmt.Errorf("WATCHTOWER_BACKUP_TIMEOUT 必须是正时长，例如 30m：%q", raw)
		}
	}

	return backupConfig{
		dataDir:   absData,
		backupDir: absBackup,
		dbPath:    absDB,
		apiURL:    apiURL,
		apiToken:  strings.TrimSpace(os.Getenv("WATCHTOWER_BACKUP_API_TOKEN")),
		timeout:   timeout,
	}, nil
}

func createBackup(ctx context.Context, cfg backupConfig, now time.Time) (string, error) {
	if cfg.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.timeout)
		defer cancel()
	}
	if err := os.MkdirAll(cfg.backupDir, 0o755); err != nil {
		return "", fmt.Errorf("创建备份目录失败：%w", err)
	}

	token := cfg.apiToken
	if token == "" {
		var err error
		token, err = discoverBackupAPIToken(ctx, cfg.dbPath)
		if err != nil {
			return "", err
		}
	}

	name, missingFiles, err := requestFullBackup(ctx, cfg.apiURL, token)
	if err != nil {
		return "", err
	}
	source := filepath.Join(cfg.dataDir, fullBackupDirName, name)
	if missingFiles > 0 {
		fmt.Fprintf(os.Stderr, "Watchtower 备份应用记录了 %d 条历史缺失文件；发布前仍会完整校验归档\n", missingFiles)
	}

	archive, err := publishVerifiedArchive(ctx, source, cfg.backupDir, now)
	if err != nil {
		return "", err
	}
	return archive, nil
}

func requestFullBackup(ctx context.Context, apiURL, token string) (string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, strings.NewReader("{}"))
	if err != nil {
		return "", 0, fmt.Errorf("创建应用备份请求失败：%w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", token)

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("调用应用一致备份接口失败：%w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return "", 0, fmt.Errorf("读取应用备份接口响应失败：%w", err)
	}
	if int64(len(body)) > maxAPIResponseBytes {
		return "", 0, fmt.Errorf("应用备份接口响应过大")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", 0, fmt.Errorf("应用备份接口返回 HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Name         string `json:"name"`
			MissingFiles int    `json:"missing_files"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return "", 0, fmt.Errorf("解析应用备份接口响应失败：%w", err)
	}
	if envelope.Code != 0 {
		return "", 0, fmt.Errorf("应用一致备份接口失败（code=%d）：%s", envelope.Code, envelope.Message)
	}
	if !fullBackupNamePattern.MatchString(envelope.Data.Name) {
		return "", 0, fmt.Errorf("应用返回了无效的备份文件名：%q", envelope.Data.Name)
	}
	return envelope.Data.Name, envelope.Data.MissingFiles, nil
}

func discoverBackupAPIToken(ctx context.Context, dbPath string) (string, error) {
	db, err := openSQLiteReadOnly(ctx, dbPath)
	if err != nil {
		return "", fmt.Errorf("打开数据库读取本地备份凭证失败：%w", err)
	}
	defer db.Close()

	rows, queryErr := db.QueryContext(ctx, `SELECT api_key, COALESCE(is_super, 0), COALESCE(admin_perms, '') FROM users WHERE role = ? AND status = ? AND length(api_key) > 0 ORDER BY is_super DESC, id ASC`, "admin", 1)
	if queryErr != nil {
		// 兼容权限字段引入前的旧库：当时所有 admin 都拥有备份权限。
		rows, queryErr = db.QueryContext(ctx, `SELECT api_key, 1, ? FROM users WHERE role = ? AND status = ? AND length(api_key) > 0 ORDER BY id ASC`, `["backup"]`, "admin", 1)
		if queryErr != nil {
			return "", fmt.Errorf("查询本地备份凭证失败：%w", queryErr)
		}
	}
	defer rows.Close()

	for rows.Next() {
		var token string
		var isSuper bool
		var rawPerms string
		if err := rows.Scan(&token, &isSuper, &rawPerms); err != nil {
			return "", fmt.Errorf("读取本地备份凭证失败：%w", err)
		}
		token = strings.TrimSpace(token)
		if token != "" && (isSuper || hasBackupPermission(rawPerms)) {
			return token, nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("读取本地备份凭证失败：%w", err)
	}
	return "", fmt.Errorf("数据库中没有可用的管理员备份 API Key，已阻止升级")
}

func hasBackupPermission(raw string) bool {
	var perms []string
	if err := json.Unmarshal([]byte(raw), &perms); err != nil {
		return false
	}
	for _, perm := range perms {
		if perm == "backup" {
			return true
		}
	}
	return false
}

func openSQLiteReadOnly(ctx context.Context, dbPath string) (*sql.DB, error) {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	u := &url.URL{Scheme: "file", Path: abs}
	query := u.Query()
	query.Set("mode", "ro")
	query.Set("_busy_timeout", "5000")
	query.Set("_temp_store", "MEMORY")
	u.RawQuery = query.Encode()

	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func verifyFullBackupArchiveContext(ctx context.Context, archivePath string) (*fullBackupManifest, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("无法打开全盘备份 ZIP：%w", err)
	}
	defer reader.Close()

	entries := make(map[string]*zip.File, len(reader.File))
	lowerNames := make(map[string]string, len(reader.File))
	var expandedBytes int64
	for _, file := range reader.File {
		if len(entries) >= maxArchiveEntries {
			return nil, fmt.Errorf("全盘备份条目过多")
		}
		if err := validateArchivePath(file.Name); err != nil {
			return nil, err
		}
		if file.Flags&1 != 0 {
			return nil, fmt.Errorf("全盘备份不支持加密条目：%s", file.Name)
		}
		if !file.Mode().IsRegular() {
			return nil, fmt.Errorf("全盘备份拒绝目录、符号链接或特殊条目：%s", file.Name)
		}
		lower := strings.ToLower(file.Name)
		if previous, ok := lowerNames[lower]; ok {
			return nil, fmt.Errorf("全盘备份包含重复条目：%s / %s", previous, file.Name)
		}
		lowerNames[lower] = file.Name
		if expandedBytes > maxExpandedBytes || file.UncompressedSize64 > uint64(maxExpandedBytes-expandedBytes) {
			return nil, fmt.Errorf("全盘备份解压后总量超出限制")
		}
		expandedBytes += int64(file.UncompressedSize64)
		entries[file.Name] = file
	}

	manifestEntry, ok := entries[fullBackupManifestPath]
	if !ok {
		return nil, fmt.Errorf("全盘备份缺少 %s", fullBackupManifestPath)
	}
	manifest, err := readManifestEntry(manifestEntry)
	if err != nil {
		return nil, err
	}
	if err := validateManifest(manifest); err != nil {
		return nil, err
	}

	expected := make(map[string]fullBackupFileInfo, len(manifest.Files))
	for _, file := range manifest.Files {
		if _, exists := expected[file.Path]; exists {
			return nil, fmt.Errorf("清单包含重复文件：%s", file.Path)
		}
		expected[file.Path] = file
	}
	databaseFile, ok := expected[fullBackupDatabase]
	if !ok {
		return nil, fmt.Errorf("清单缺少数据库文件")
	}
	if manifest.Database.Size != databaseFile.Size || !strings.EqualFold(manifest.Database.SHA256, databaseFile.SHA256) {
		return nil, fmt.Errorf("清单数据库大小或哈希与文件清单不一致")
	}

	for name := range entries {
		if name == fullBackupManifestPath {
			continue
		}
		if _, ok := expected[name]; !ok {
			return nil, fmt.Errorf("归档包含清单未声明的文件：%s", name)
		}
	}
	for name := range expected {
		if _, ok := entries[name]; !ok {
			return nil, fmt.Errorf("归档缺少清单声明的文件：%s", name)
		}
	}

	for name, file := range entries {
		if name == fullBackupManifestPath {
			continue
		}
		if err := verifyZipEntry(file, expected[name]); err != nil {
			return nil, err
		}
	}

	tmpDB, err := extractZipEntry(entries[fullBackupDatabase], filepath.Dir(archivePath))
	if err != nil {
		return nil, fmt.Errorf("提取备份数据库失败：%w", err)
	}
	defer os.Remove(tmpDB)
	if err := checkSQLiteIntegrity(ctx, tmpDB); err != nil {
		return nil, fmt.Errorf("备份数据库 integrity_check 失败：%w", err)
	}
	return manifest, nil
}

func readManifestEntry(file *zip.File) (*fullBackupManifest, error) {
	if file.UncompressedSize64 > uint64(maxManifestBytes) {
		return nil, fmt.Errorf("全盘备份清单过大")
	}
	rc, err := file.Open()
	if err != nil {
		return nil, fmt.Errorf("读取全盘备份清单失败：%w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
	closeErr := rc.Close()
	if readErr != nil {
		return nil, fmt.Errorf("读取全盘备份清单失败：%w", readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("关闭全盘备份清单失败：%w", closeErr)
	}
	if int64(len(data)) > maxManifestBytes {
		return nil, fmt.Errorf("全盘备份清单过大")
	}

	var manifest fullBackupManifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("解析全盘备份清单失败：%w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("全盘备份清单包含多余 JSON 内容")
	}
	return &manifest, nil
}

func validateManifest(manifest *fullBackupManifest) error {
	if manifest == nil {
		return fmt.Errorf("全盘备份清单为空")
	}
	if manifest.Format != "rental-full-backup" {
		return fmt.Errorf("全盘备份格式不受支持：%q", manifest.Format)
	}
	if manifest.FormatVersion != 1 && manifest.FormatVersion != 2 {
		return fmt.Errorf("全盘备份版本不受支持：%d", manifest.FormatVersion)
	}
	if manifest.App.Name != "rental" {
		return fmt.Errorf("全盘备份应用身份不匹配：%q", manifest.App.Name)
	}
	if manifest.Database.Path != fullBackupDatabase {
		return fmt.Errorf("全盘备份数据库路径不匹配：%q", manifest.Database.Path)
	}
	if manifest.Database.IntegrityCheck != "ok" {
		return fmt.Errorf("全盘备份未声明数据库完整性通过")
	}
	if len(manifest.Files) == 0 {
		return fmt.Errorf("全盘备份文件清单为空")
	}
	for _, file := range manifest.Files {
		if err := validateArchivePath(file.Path); err != nil {
			return err
		}
		if file.Size < 0 || !isSHA256(file.SHA256) {
			return fmt.Errorf("清单文件大小或 SHA256 非法：%s", file.Path)
		}
	}
	return nil
}

func validateArchivePath(name string) error {
	if name == "" || strings.Contains(name, "\x5c") || strings.ContainsRune(name, 0) || strings.Contains(name, ":") {
		return fmt.Errorf("非法归档路径：%q", name)
	}
	if path.IsAbs(name) || strings.HasPrefix(name, "/") {
		return fmt.Errorf("归档路径不能为绝对路径：%q", name)
	}
	clean := path.Clean(name)
	if clean != name || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("归档路径越界：%q", name)
	}
	if name == fullBackupManifestPath || name == fullBackupDatabase {
		return nil
	}
	for _, prefix := range []string{"attachments/", "contracts/", "uploads/", "exports/"} {
		if strings.HasPrefix(name, prefix) {
			return nil
		}
	}
	return fmt.Errorf("归档包含未允许的路径：%q", name)
}

func verifyZipEntry(file *zip.File, want fullBackupFileInfo) error {
	if file.UncompressedSize64 != uint64(want.Size) {
		return fmt.Errorf("归档文件大小与清单不一致：%s", file.Name)
	}
	rc, err := file.Open()
	if err != nil {
		return fmt.Errorf("读取归档文件失败 %s：%w", file.Name, err)
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(hasher, rc)
	closeErr := rc.Close()
	if copyErr != nil {
		return fmt.Errorf("读取归档文件失败 %s：%w", file.Name, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭归档文件失败 %s：%w", file.Name, closeErr)
	}
	if written != want.Size {
		return fmt.Errorf("归档文件大小与清单不一致：%s", file.Name)
	}
	got := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(got, want.SHA256) {
		return fmt.Errorf("归档文件 SHA256 与清单不一致：%s", file.Name)
	}
	return nil
}

func extractZipEntry(file *zip.File, tempDir string) (string, error) {
	tmp, err := os.CreateTemp(tempDir, ".watchtower-verify-*.db")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		_ = tmp.Close()
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()

	rc, err := file.Open()
	if err != nil {
		return "", err
	}
	_, copyErr := io.Copy(tmp, rc)
	readerCloseErr := rc.Close()
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if readerCloseErr != nil {
		return "", readerCloseErr
	}
	if syncErr != nil {
		return "", syncErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	keep = true
	return tmpPath, nil
}

func checkSQLiteIntegrity(ctx context.Context, dbPath string) error {
	db, err := openSQLiteReadOnly(ctx, dbPath)
	if err != nil {
		return err
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, "PRAGMA temp_store=MEMORY"); err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return err
		}
		if result != "ok" {
			return fmt.Errorf("%s", result)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("未返回完整性检查结果")
	}
	return nil
}

func publishVerifiedArchive(ctx context.Context, source, backupDir string, now time.Time) (string, error) {
	base := "watchtower-" + now.UTC().Format("20060102T150405Z")
	for attempt := 0; attempt < 100; attempt++ {
		suffix := ""
		if attempt > 0 {
			suffix = fmt.Sprintf("-%d", attempt)
		}
		final := filepath.Join(backupDir, base+suffix+".zip")
		sidecar := final + ".sha256"
		if pathExists(final) || pathExists(sidecar) {
			continue
		}

		tmp, err := os.CreateTemp(backupDir, ".watchtower-*.zip")
		if err != nil {
			return "", fmt.Errorf("创建备份临时文件失败：%w", err)
		}
		tmpName := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(tmpName)

		if err := linkOrCopy(source, tmpName); err != nil {
			_ = os.Remove(tmpName)
			return "", fmt.Errorf("发布备份文件失败：%w", err)
		}
		if _, err := verifyFullBackupArchiveContext(ctx, tmpName); err != nil {
			_ = os.Remove(tmpName)
			return "", fmt.Errorf("发布前备份复核失败：%w", err)
		}
		if err := os.Chmod(tmpName, 0o600); err != nil {
			_ = os.Remove(tmpName)
			return "", fmt.Errorf("设置备份文件权限失败：%w", err)
		}
		if err := os.Link(tmpName, final); err != nil {
			if errors.Is(err, os.ErrExist) {
				_ = os.Remove(tmpName)
				continue
			}
			if renameErr := os.Rename(tmpName, final); renameErr != nil {
				_ = os.Remove(tmpName)
				return "", fmt.Errorf("备份转正失败：%w", renameErr)
			}
		}
		_ = os.Remove(tmpName)

		hash, err := sha256File(final)
		if err != nil {
			_ = os.Remove(final)
			return "", fmt.Errorf("计算备份 SHA256 失败：%w", err)
		}
		if err := writeSidecar(sidecar, hash, filepath.Base(final)); err != nil {
			_ = os.Remove(final)
			return "", fmt.Errorf("写入备份 SHA256 清单失败：%w", err)
		}
		return final, nil
	}
	return "", fmt.Errorf("备份文件名冲突过多")
}

func linkOrCopy(source, destination string) error {
	if err := os.Link(source, destination); err == nil {
		return nil
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(destination)
		return copyErr
	}
	if syncErr != nil {
		_ = os.Remove(destination)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(destination)
		return closeErr
	}
	return nil
}

func writeSidecar(destination, hash, archiveName string) error {
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := fmt.Fprintf(file, "%s  %s\n", hash, archiveName)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil {
		_ = os.Remove(destination)
		return writeErr
	}
	if syncErr != nil {
		_ = os.Remove(destination)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(destination)
		return closeErr
	}
	return nil
}

func sha256File(filePath string) (string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func isSHA256(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func pathExists(filePath string) bool {
	_, err := os.Lstat(filePath)
	return err == nil
}

func envOrDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
