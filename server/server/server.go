package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"smallgo/server/apps"
	"smallgo/server/audit"
	"smallgo/server/backup"
	"smallgo/server/config"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/maintenance"
	"smallgo/server/middleware"
	"smallgo/server/realtime"
	"smallgo/server/response"
	"smallgo/server/scheduler"
	"smallgo/server/security"
	"smallgo/server/startuphook"
	"smallgo/server/stats"
	"smallgo/server/sysconfig"
	"smallgo/server/update"
	"smallgo/server/upload"
	"smallgo/server/user"
	"smallgo/server/version"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// preUpgradeSnapshot 在结构迁移之前给数据库与业务文件留一份完整快照。
//
// 返回值：快照文件名（空串=本次不需要快照）、判定原因、错误。
// 调用点见 Start() 中 AutoMigrate 之前。
//
// 判定规则刻意不依赖 upgrade_records —— 那个表只记录**版本化升级**，
// 而 AutoMigrate 补列、apps.Migrate 等结构变化都不写它；开发版二进制
// （版本恒为 dev）更是永远不写，拿它当判据会导致每次重启都快照一份，
// 把用户的保留空间吃光。改用「本机记一个快照标记」：
//
//   - 全新安装（库里还没有 users 表）→ 没有数据可丢，不快照（但仍写下标记，
//     否则这个二进制之后每次重启都会被当成"版本变更"，白白吃用户的保留空间）；
//   - 本二进制已经快照过（标记里的指纹相同）→ 结构这次没变，不快照；
//   - 否则（换了新二进制 = 有升级）→ 先快照再迁移，并记下指纹。
//
// 指纹取版本 + 构建时间 + 提交号，正式发版三者随版本变；同一版本的反复
// 重启不会重复快照，但只要换版本就会重新兜底一次。
func preUpgradeSnapshot(db *gorm.DB, dataDir, appVersion string) (string, string, error) {
	meta, reason, err := preUpgradeSnapshotWithMetadata(db, dataDir, filepath.Join(dataDir, "db", "rental.db"), appVersion)
	if meta == nil {
		return "", reason, err
	}
	return meta.Snapshot, reason, err
}

// preUpgradeSnapshotWithMetadata 是 Start() 使用的完整升级快照入口。除了
// SQLite 数据库，还复制 attachments/contracts/uploads/exports，并记录核心表
// 行数；返回的元数据会在迁移后继续作为校验基线。
func preUpgradeSnapshotWithMetadata(db *gorm.DB, dataDir, dbPath, appVersion string) (*upgradeGuardMetadata, string, error) {
	fingerprint := binaryFingerprint()

	// 全新安装判定：连 users 表都没有，说明这是一次初始化，没有东西可丢。
	var userTables int64
	if err := db.Raw(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='users'",
	).Scan(&userTables).Error; err != nil {
		return nil, "", err
	}
	if userTables == 0 {
		writeSnapshotMarker(dataDir, fingerprint)
		return nil, "全新安装，无需快照", nil
	}

	marker := filepath.Join(dataDir, snapshotMarkerFile)
	if raw, err := os.ReadFile(marker); err == nil {
		if strings.TrimSpace(string(raw)) == fingerprint {
			return nil, "本版本已快照过，无需重复", nil
		}
	}

	snapshot, err := backup.CreateUpgradeSnapshot(db, dataDir, upgradeSnapshotRoots)
	if err != nil {
		return nil, "", err
	}
	counts, err := countUpgradeTablesFromSnapshot(snapshot.DatabasePath)
	if err != nil {
		cleanupPreUpgradeSnapshot(dataDir, snapshot.DatabasePath)
		return nil, "", fmt.Errorf("记录升级前核心表行数失败: %w", err)
	}
	meta := &upgradeGuardMetadata{
		Version:           2,
		SourceDB:          dbPath,
		Snapshot:          snapshot.DatabasePath,
		SnapshotSHA256:    snapshot.DatabaseSHA256,
		FilesManifest:     snapshot.FilesManifest,
		FilesSHA256:       snapshot.FilesSHA256,
		FilesSnapshot:     snapshot.FilesRoot,
		Roots:             snapshot.Roots,
		SourceDataVersion: snapshot.SourceDataVersion,
		Counts:            counts,
		CreatedAt:         time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := writeUpgradeGuardMetadata(dataDir, meta); err != nil {
		cleanupPreUpgradeSnapshot(dataDir, snapshot.DatabasePath)
		return nil, "", err
	}
	// 标记写失败不影响快照本身已生效，只影响下次可能多快照一份。
	writeSnapshotMarker(dataDir, fingerprint)
	return meta, "检测到版本变更，先留一份升级前完整快照", nil
}

func cleanupPreUpgradeSnapshot(dataDir, snapshotPath string) {
	if snapshotPath == "" {
		return
	}
	backupsAbs, err := filepath.Abs(filepath.Join(dataDir, "backups"))
	if err != nil {
		return
	}
	snapshotDirAbs, err := filepath.Abs(filepath.Dir(snapshotPath))
	if err != nil {
		return
	}
	rel, err := filepath.Rel(backupsAbs, snapshotDirAbs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return
	}
	_ = os.RemoveAll(snapshotDirAbs)
}

// writeSnapshotMarker 记下「这个二进制已经处理过了」。写失败只记日志：
// 标记没了的后果至多是下次多快照一份，不会造成数据问题。
func writeSnapshotMarker(dataDir, fingerprint string) {
	if err := os.WriteFile(filepath.Join(dataDir, snapshotMarkerFile), []byte(fingerprint), 0o644); err != nil {
		logger.Error("写入快照标记失败（下次启动会重复快照）: %v", err)
	}
}

func validateUpgradeGuardRoots(roots []string, requireFull bool) error {
	if len(roots) == 0 {
		return fmt.Errorf("升级保护记录缺少文件目录清单")
	}
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		if root == "" || root == "." || root == ".." || filepath.IsAbs(root) || strings.ContainsAny(root, "/\\") || isExcludedUpgradeRoot(root) {
			return fmt.Errorf("升级保护记录包含非法文件目录 %q", root)
		}
		if seen[root] {
			return fmt.Errorf("升级保护记录包含重复文件目录 %q", root)
		}
		seen[root] = true
	}
	if requireFull {
		for _, required := range upgradeSnapshotRoots {
			if !seen[required] {
				return fmt.Errorf("升级保护记录缺少关键文件目录 %s", required)
			}
		}
	}
	return nil
}

func isExcludedUpgradeRoot(root string) bool {
	switch strings.ToLower(root) {
	case "backups", "logs", "full-backups", "tmp", "temp", ".tmp", ".temp":
		return true
	default:
		return false
	}
}

func checkUpgradeGuardBlocked(dataDir string) error {
	if dataDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, upgradeGuardBlockedFile))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取升级隔离记录失败: %w", err)
	}
	message := strings.TrimSpace(string(raw))
	if message == "" {
		message = "上次升级失败，数据目录处于隔离保护状态"
	}
	return fmt.Errorf("%s", message)
}

func writeUpgradeGuardMetadata(dataDir string, meta *upgradeGuardMetadata) error {
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化升级保护记录失败: %w", err)
	}
	raw = append(raw, '\n')
	if err := writeUpgradeFileAtomic(filepath.Join(dataDir, upgradeGuardMetadataFile), raw, 0o600); err != nil {
		return fmt.Errorf("写入升级保护记录失败: %w", err)
	}
	return nil
}

func writeUpgradeFileAtomic(path string, data []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".upgrade-guard-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func archiveUpgradeGuardMetadata(dataDir string) error {
	target := filepath.Join(dataDir, upgradeGuardVerifiedFile)
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("清理旧升级校验归档失败: %w", err)
	}
	if err := os.Rename(filepath.Join(dataDir, upgradeGuardMetadataFile), target); err != nil {
		return fmt.Errorf("归档已完成的升级保护记录失败: %w", err)
	}
	return nil
}

// verifyUpgradeGuardAfterMigration 在监听端口前验证迁移没有造成核心表
// 行数下降或业务文件缺失/变化。失败时调用方必须写入隔离记录并退出。
func verifyUpgradeGuardAfterMigration(db *gorm.DB, dataDir string, meta *upgradeGuardMetadata) error {
	if meta == nil {
		return nil
	}
	if meta.Version >= 2 {
		// v2 是非飞牛完整快照；v1 飞牛脚本继续按既有 count/status 守卫处理，
		// 避免给旧升级链路增加新的文件后置失败点。
		if err := validateUpgradeGuardFiles(dataDir, meta); err != nil {
			return fmt.Errorf("升级后文件校验失败: %w", err)
		}
	}
	counts, err := countUpgradeTables(db, true)
	if err != nil {
		return err
	}
	return verifyUpgradeGuardCounts(counts, meta.Counts)
}

func writeUpgradeGuardBlocked(dataDir, reason string, meta *upgradeGuardMetadata) error {
	var message strings.Builder
	message.WriteString("[升级保护] 升级失败或升级后校验失败，服务已阻止启动，数据现场保留。\n")
	message.WriteString("原因：")
	message.WriteString(reason)
	message.WriteByte('\n')
	if meta != nil {
		if meta.Snapshot != "" {
			fmt.Fprintf(&message, "升级前数据库快照：%s\n", meta.Snapshot)
		}
		if meta.FilesSnapshot != "" {
			fmt.Fprintf(&message, "升级前文件快照：%s\n", meta.FilesSnapshot)
		}
		if meta.FilesManifest != "" {
			fmt.Fprintf(&message, "升级前文件清单：%s\n", meta.FilesManifest)
		}
	}
	roots := upgradeSnapshotRoots
	if meta != nil && len(meta.Roots) > 0 {
		roots = meta.Roots
	}
	fmt.Fprintf(&message, "恢复步骤：停止应用，用升级前数据库快照替换 db/rental.db，并用文件快照恢复 %s；确认数据完整后删除 .upgrade_guard_blocked、.upgrade_guard.json 与 .last_preupgrade_snapshot 再重试。\n", strings.Join(roots, "/"))
	return writeUpgradeFileAtomic(filepath.Join(dataDir, upgradeGuardBlockedFile), []byte(message.String()), 0o600)
}

func abortUpgrade(dataDir string, meta *upgradeGuardMetadata, err error) {
	if meta == nil {
		return
	}
	if blockErr := writeUpgradeGuardBlocked(dataDir, err.Error(), meta); blockErr != nil {
		logger.Error("写入升级隔离记录失败: %v", blockErr)
	}
	printUpgradeGuardFailure(err.Error(), meta)
}

// snapshotMarkerFile 记录「哪个二进制已经快照过」的标记文件名。
const snapshotMarkerFile = ".last_preupgrade_snapshot"

const upgradeGuardMetadataFile = ".upgrade_guard.json"
const upgradeGuardVerifiedFile = ".upgrade_guard.verified.json"
const upgradeGuardBlockedFile = ".upgrade_guard_blocked"
const upgradeGuardFilesFile = ".upgrade_guard_files"

var upgradeSnapshotRoots = []string{"attachments", "contracts", "uploads", "exports"}

var upgradeGuardTables = []string{
	"users",
	"system_configs",
	"orgs",
	"user_orgs",
	"rooms",
	"tenants",
	"tenant_members",
	"contracts",
	"tenant_attachments",
	"tenant_fee_items",
	"tenant_applications",
	"room_applications",
	"tenant_change_requests",
	"bills",
	"bill_payment_requests",
	"bill_items",
	"payments",
	"fee_items",
	"meter_records",
	"meter_photos",
	"room_photos",
	"room_items",
	"room_item_photos",
	"lease_renewals",
	"checkout_settlements",
	"checkout_settlement_items",
	"custom_order_sources",
	"custom_order_payment_requests",
	"rental_custom_meters",
	"rental_business_configs",
	"rental_custom_meter_readings",
	"rental_custom_meter_allocations",
	"rental_custom_meter_shares",
	"file_cleanup_outbox",
}

// upgradeGuardV1OptionalTables 是 v1 飞牛 upgrade_init 尚未记录的新表。
// 读取旧记录时按“无基线”处理，避免旧脚本生成的元数据被新二进制误拒。
var upgradeGuardV1OptionalTables = map[string]bool{
	"bill_payment_requests":         true,
	"custom_order_payment_requests": true,
	"file_cleanup_outbox":           true,
	"rental_business_configs":       true,
}

type upgradeGuardMetadata struct {
	Version           int              `json:"version"`
	SourceDB          string           `json:"source_db"`
	Snapshot          string           `json:"snapshot"`
	SnapshotSHA256    string           `json:"snapshot_sha256"`
	FilesManifest     string           `json:"files_manifest"`
	FilesSHA256       string           `json:"files_sha256"`
	FilesSnapshot     string           `json:"files_snapshot,omitempty"`
	Roots             []string         `json:"roots,omitempty"`
	SourceDataVersion int64            `json:"source_data_version,omitempty"`
	Counts            map[string]int64 `json:"counts"`
	CreatedAt         string           `json:"created_at"`
}

func loadUpgradeGuardMetadata(dataDir string) (*upgradeGuardMetadata, error) {
	if dataDir == "" {
		return nil, nil
	}
	if err := checkUpgradeGuardBlocked(dataDir); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, upgradeGuardMetadataFile))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取升级保护记录失败: %w", err)
	}
	var meta upgradeGuardMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("升级保护记录损坏: %w", err)
	}
	if (meta.Version != 1 && meta.Version != 2) || meta.Snapshot == "" || len(meta.SnapshotSHA256) != sha256.Size*2 ||
		meta.FilesManifest == "" || len(meta.FilesSHA256) != sha256.Size*2 || len(meta.Counts) == 0 {
		return nil, fmt.Errorf("升级保护记录不完整")
	}
	if meta.Version == 1 && len(meta.Roots) == 0 {
		// 飞牛 upgrade_init 生成的 v1 记录只覆盖附件与合同；保持旧行为。
		meta.Roots = []string{"attachments", "contracts"}
	}
	if err := validateUpgradeGuardRoots(meta.Roots, meta.Version >= 2); err != nil {
		return nil, err
	}
	if meta.Version >= 2 && meta.FilesSnapshot == "" {
		return nil, fmt.Errorf("升级保护记录缺少文件快照路径")
	}
	for name, checksum := range map[string]string{"快照": meta.SnapshotSHA256, "文件清单": meta.FilesSHA256} {
		if _, err := hex.DecodeString(checksum); err != nil {
			return nil, fmt.Errorf("升级前%s校验和无效: %w", name, err)
		}
	}
	if meta.Counts["users"] <= 0 {
		return nil, fmt.Errorf("升级保护记录缺少有效账号数")
	}
	for _, table := range upgradeGuardTables {
		if _, ok := meta.Counts[table]; !ok {
			if meta.Version == 1 && upgradeGuardV1OptionalTables[table] {
				meta.Counts[table] = 0
				continue
			}
			return nil, fmt.Errorf("升级保护记录缺少关键数据表基线 %s", table)
		}
	}
	for table := range meta.Counts {
		if !isUpgradeGuardTable(table) {
			return nil, fmt.Errorf("升级保护记录包含未知数据表 %q", table)
		}
	}
	return &meta, nil
}

func validateUpgradeGuardSnapshot(dataDir string, meta *upgradeGuardMetadata) error {
	if meta == nil {
		return nil
	}
	info, err := os.Lstat(meta.Snapshot)
	if err != nil {
		return fmt.Errorf("升级前快照不可用: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("升级前快照为空或不是普通文件")
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	snapshotAbs, err := filepath.Abs(meta.Snapshot)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(dataAbs, snapshotAbs)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("升级前快照必须位于数据目录内")
	}
	if err := verifyUpgradeGuardSnapshotFile(snapshotAbs, meta.SnapshotSHA256); err != nil {
		return err
	}
	if err := validateUpgradeGuardFiles(dataDir, meta); err != nil {
		return err
	}
	if meta.FilesSnapshot != "" {
		filesAbs, err := filepath.Abs(meta.FilesSnapshot)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dataAbs, filesAbs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("升级前文件快照必须位于数据目录内")
		}
		info, err := os.Lstat(filesAbs)
		if err != nil {
			return fmt.Errorf("读取升级前文件快照失败: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("升级前文件快照不是目录")
		}
		if err := validateUpgradeGuardFilesAtRoot(filesAbs, dataDir, meta, true); err != nil {
			return err
		}
	}
	return nil
}

// verifyUpgradeGuardSnapshotFile 在 AutoMigrate 前重新核对快照字节与 SQLite
// 完整性。只有启动脚本刚生成、且至今未被替换/截断的快照才能作为升级回退点。
func verifyUpgradeGuardSnapshotFile(snapshotPath, wantSHA256 string) error {
	got, err := fileSHA256(snapshotPath)
	if err != nil {
		return fmt.Errorf("计算升级前快照校验和失败: %w", err)
	}
	if !strings.EqualFold(got, strings.TrimSpace(wantSHA256)) {
		return fmt.Errorf("升级前快照校验和不匹配")
	}

	// 相对数据目录（默认 ./data）下 url.URL{Path: "data/x.db"} 会生成
	// file:data/x.db，被 SQLite 当成 host=authority → invalid uri authority。
	// 两个快照只读连接都必须先转成绝对路径再拼 file URL。
	absSnapshot, absErr := filepath.Abs(snapshotPath)
	if absErr != nil {
		return fmt.Errorf("解析升级前快照路径失败: %w", absErr)
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absSnapshot)}).String() + "?mode=ro"
	probe, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return fmt.Errorf("打开升级前快照失败: %w", err)
	}
	defer probe.Close()
	rows, err := probe.Query("PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("升级前快照完整性检查失败: %w", err)
	}
	defer rows.Close()
	results := make([]string, 0, 1)
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return fmt.Errorf("读取升级前快照完整性结果失败: %w", err)
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("升级前快照完整性检查失败: %w", err)
	}
	if len(results) != 1 || results[0] != "ok" {
		return fmt.Errorf("升级前快照完整性检查未通过: %s", strings.Join(results, "; "))
	}
	return nil
}

func fileSHA256(filePath string) (string, error) {
	file, err := os.Open(filePath)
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

// validateUpgradeGuardFiles 核对现场业务文件的完整清单与逐文件哈希，
// 同时拒绝新增、缺失或符号链接，避免数据库行数没变但文件被换掉。
func validateUpgradeGuardFiles(dataDir string, meta *upgradeGuardMetadata) error {
	if meta == nil {
		return nil
	}
	return validateUpgradeGuardFilesAtRoot(dataDir, dataDir, meta, false)
}

func validateUpgradeGuardFilesAtRoot(root, dataDir string, meta *upgradeGuardMetadata, requireRoots bool) error {
	manifestPath := meta.FilesManifest
	if !filepath.IsAbs(manifestPath) {
		// 相对路径是相对进程工作目录保存的（CreateUpgradeSnapshot 直接用
		// dataDir 拼路径，dataDir 可能是默认的 ./data）。再 Join(dataDir)
		// 会变成 data/data/...，升级校验直接找不到清单。按 cwd 转绝对路径。
		manifestAbs, err := filepath.Abs(manifestPath)
		if err != nil {
			return err
		}
		manifestPath = manifestAbs
	}
	manifestAbs, err := filepath.Abs(manifestPath)
	if err != nil {
		return err
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(dataAbs, manifestAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("升级前文件清单必须位于数据目录内")
	}
	if meta.Version == 1 && manifestAbs != filepath.Join(dataAbs, upgradeGuardFilesFile) {
		return fmt.Errorf("升级前附件清单路径无效")
	}
	manifestInfo, err := os.Lstat(manifestAbs)
	if err != nil {
		return fmt.Errorf("读取升级前文件清单失败: %w", err)
	}
	if manifestInfo.Mode()&os.ModeSymlink != 0 || !manifestInfo.Mode().IsRegular() {
		return fmt.Errorf("升级前文件清单不是普通文件")
	}
	raw, err := os.ReadFile(manifestAbs)
	if err != nil {
		return fmt.Errorf("读取升级前文件清单失败: %w", err)
	}
	manifestHash := sha256.Sum256(raw)
	if !strings.EqualFold(hex.EncodeToString(manifestHash[:]), strings.TrimSpace(meta.FilesSHA256)) {
		return fmt.Errorf("升级前文件清单校验和不匹配")
	}
	return backup.ValidateUpgradeFiles(root, manifestAbs, meta.Roots, requireRoots)
}

func isUpgradeGuardTable(table string) bool {
	for _, candidate := range upgradeGuardTables {
		if table == candidate {
			return true
		}
	}
	return false
}

// countUpgradeTables 只统计升级保护关心的核心账号/业务表。迁移前允许老库缺少
// 新表（按 0 计）；迁移后必须全部存在，避免“健康检查通过但业务表被丢”的假成功。
func countUpgradeTables(db *gorm.DB, strict bool) (map[string]int64, error) {
	counts := make(map[string]int64, len(upgradeGuardTables))
	for _, table := range upgradeGuardTables {
		var tableCount int64
		if err := db.Raw(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table,
		).Scan(&tableCount).Error; err != nil {
			return nil, fmt.Errorf("检查数据表 %s 失败: %w", table, err)
		}
		if tableCount == 0 {
			if strict {
				return nil, fmt.Errorf("缺少关键数据表 %s", table)
			}
			counts[table] = 0
			continue
		}
		var rowCount int64
		if err := db.Raw("SELECT COUNT(*) FROM " + table).Scan(&rowCount).Error; err != nil {
			return nil, fmt.Errorf("统计数据表 %s 失败: %w", table, err)
		}
		counts[table] = rowCount
	}
	return counts, nil
}

// countUpgradeTablesFromSnapshot 从只读快照库取基线，避免外部连接在快照后
// 写入主库时把未进入快照的行数误记为可恢复点。
func countUpgradeTablesFromSnapshot(snapshotPath string) (map[string]int64, error) {
	absSnapshot, err := filepath.Abs(snapshotPath)
	if err != nil {
		return nil, fmt.Errorf("解析升级前快照路径失败: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absSnapshot)}).String() + "?mode=ro&_pragma=query_only(ON)"
	probe, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开升级数据库快照失败: %w", err)
	}
	defer probe.Close()
	counts := make(map[string]int64, len(upgradeGuardTables))
	for _, table := range upgradeGuardTables {
		var exists int64
		if err := probe.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&exists); err != nil {
			return nil, fmt.Errorf("检查快照数据表 %s 失败: %w", table, err)
		}
		if exists == 0 {
			counts[table] = 0
			continue
		}
		var rowCount int64
		if err := probe.QueryRow("SELECT COUNT(*) FROM \"" + table + "\"").Scan(&rowCount); err != nil {
			return nil, fmt.Errorf("统计快照数据表 %s 失败: %w", table, err)
		}
		counts[table] = rowCount
	}
	return counts, nil
}

// verifyUpgradeGuardSchema 是 readiness 的轻量探针：只查 sqlite_master 中的
// 表名，再从 users 读一行验证核心表可访问。不能每次健康检查都对所有业务表
// 执行 COUNT(*)，大库上会把探针本身变成负载。
func verifyUpgradeGuardSchema(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("数据库未就绪")
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(upgradeGuardTables)), ",")
	args := make([]interface{}, 0, len(upgradeGuardTables))
	for _, table := range upgradeGuardTables {
		args = append(args, table)
	}
	var names []string
	if err := db.Raw(
		"SELECT name FROM sqlite_master WHERE type='table' AND name IN ("+placeholders+")", args...,
	).Scan(&names).Error; err != nil {
		return fmt.Errorf("检查数据表结构失败: %w", err)
	}
	present := make(map[string]bool, len(names))
	for _, name := range names {
		present[name] = true
	}
	for _, table := range upgradeGuardTables {
		if !present[table] {
			return fmt.Errorf("缺少关键数据表 %s", table)
		}
	}
	var row int
	if err := db.Raw("SELECT 1 FROM users LIMIT 1").Scan(&row).Error; err != nil {
		return fmt.Errorf("读取核心账号表失败: %w", err)
	}
	return nil
}

func verifyUpgradeGuardCounts(counts map[string]int64, baseline map[string]int64) error {
	for _, table := range upgradeGuardTables {
		before, ok := baseline[table]
		if !ok {
			continue
		}
		if counts[table] < before {
			return fmt.Errorf("数据表 %s 行数下降：升级前 %d，当前 %d", table, before, counts[table])
		}
	}
	return nil
}

func verifyUpgradeGuardBaseline(db *gorm.DB, meta *upgradeGuardMetadata) error {
	if meta == nil {
		return nil
	}
	if meta.SourceDataVersion > 0 {
		var current int64
		if err := db.Raw("PRAGMA data_version").Scan(&current).Error; err != nil {
			return fmt.Errorf("复核 SQLite 数据版本失败: %w", err)
		}
		if current != meta.SourceDataVersion {
			return fmt.Errorf("SQLite 数据在升级快照后被外部连接修改，已阻止迁移")
		}
	}
	counts, err := countUpgradeTables(db, false)
	if err != nil {
		return err
	}
	return verifyUpgradeGuardCounts(counts, meta.Counts)
}

// preflightDatabaseDowngrade 只读检查数据库已记录的版本，必须在 AutoMigrate
// 之前调用。RunUpgrades 的降级门禁在迁移之后才执行，旧二进制若先跑
// AutoMigrate，可能已经给新 schema 补列/建表，届时再拒绝就太迟了。
func preflightDatabaseDowngrade(db *gorm.DB, currentVersion string) error {
	if db == nil {
		return fmt.Errorf("数据库未就绪")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	if err := sqlDB.Ping(); err != nil {
		return err
	}
	var tables int64
	if err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='upgrade_records'").Scan(&tables).Error; err != nil {
		return fmt.Errorf("检查升级记录表失败: %w", err)
	}
	if tables == 0 {
		return nil
	}
	rows, err := db.Raw("SELECT version FROM upgrade_records").Rows()
	if err != nil {
		return fmt.Errorf("读取升级记录失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var applied string
		if err := rows.Scan(&applied); err != nil {
			return err
		}
		if compareStartupVersions(applied, currentVersion) > 0 {
			return fmt.Errorf("数据库版本 %s 高于当前程序 %s，拒绝在迁移前继续启动", applied, currentVersion)
		}
	}
	return rows.Err()
}

func compareStartupVersions(a, b string) int {
	a = strings.TrimPrefix(strings.TrimPrefix(a, "v"), "V")
	b = strings.TrimPrefix(strings.TrimPrefix(b, "v"), "V")
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	parse := func(parts []string, index int) int {
		if index >= len(parts) {
			return 0
		}
		n := 0
		for _, r := range parts[index] {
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

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func upgradeGuardStatusHandler(db *gorm.DB, meta *upgradeGuardMetadata, loadErr error) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 该接口只给本机启动脚本使用；网关代理与局域网请求看不到聚合计数。
		if !isLoopbackRequest(c.Request) {
			c.Status(http.StatusNotFound)
			return
		}
		if loadErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "error", "state": "failed", "retryable": false, "progress": 0, "message": loadErr.Error()})
			return
		}
		counts, err := countUpgradeTables(db, true)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "error", "state": "failed", "retryable": false, "progress": 0, "message": err.Error()})
			return
		}
		if err := verifyUpgradeGuardCounts(counts, metaCounts(meta)); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "error", "state": "failed", "retryable": false, "progress": 0, "message": err.Error(), "counts": counts})
			return
		}
		response.Success(c, gin.H{"status": "ok", "state": "ready", "progress": 100, "counts": counts})
	}
}

func metaCounts(meta *upgradeGuardMetadata) map[string]int64 {
	if meta == nil {
		return nil
	}
	return meta.Counts
}

func printUpgradeGuardFailure(message string, meta *upgradeGuardMetadata) {
	fmt.Fprintf(os.Stderr, "[升级保护] %s\n", message)
	if meta != nil && meta.Snapshot != "" {
		fmt.Fprintf(os.Stderr, "[升级保护] 升级前快照：%s\n", meta.Snapshot)
	}
	if meta != nil && meta.FilesSnapshot != "" {
		fmt.Fprintf(os.Stderr, "[升级保护] 升级前文件快照：%s\n", meta.FilesSnapshot)
	}
	fmt.Fprintln(os.Stderr, "[升级保护] 已阻止继续启动。请先核对数据目录；如需恢复，请停用应用后用升级前数据库快照替换 db/rental.db，并用文件快照恢复业务目录，再删除 .upgrade_guard_blocked、.upgrade_guard.json 与 .last_preupgrade_snapshot 后重试。")
}

// binaryFingerprint 当前二进制的身份指纹：版本 + 构建时间 + 提交号。
func binaryFingerprint() string {
	return strings.Join([]string{version.Version, version.BuildTime, version.GitCommit}, "|")
}

func Start() {
	cfg := config.C

	if cfg.ShowHelp {
		config.PrintHelp()
		os.Exit(0)
	}

	if cfg.ShowVersion {
		version.PrintVersion()
		os.Exit(0)
	}

	// 必须早于所有 database.InitDB：SQLite 会在主文件缺失时静默新建空库，
	// 而全盘恢复的 rename 交换正是一个可能留下“主文件暂时缺失”的崩溃窗口。
	if err := startuphook.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "[启动保护] %v\n", err)
		os.Exit(1)
	}
	// 隔离标记必须先于 database.InitDB 检查：SQLite 会在主文件缺失时静默
	// 新建空库，不能在上次升级失败后继续触碰现场。
	if err := checkUpgradeGuardBlocked(cfg.DataDir); err != nil {
		fmt.Fprintf(os.Stderr, "[升级保护] %v\n", err)
		os.Exit(1)
	}

	if cfg.ResetAdminPassword {
		db, err := database.InitDB(cfg.DBPath)
		if err != nil {
			fmt.Printf("Failed to connect database: %v\n", err)
			os.Exit(1)
		}
		defer database.CloseDB(db)

		if err := user.ResetAdminPassword(db); err != nil {
			fmt.Printf("Failed to reset admin password: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	if cfg.LogMode == "release" {
		gin.SetMode(gin.ReleaseMode)
	}

	if err := logger.Init(cfg.LogDir, cfg.LogRetentionDays, cfg.LogConsole); err != nil {
		fmt.Printf("Failed to init logger: %v\n", err)
		os.Exit(1)
	}
	defer logger.Close()

	db, err := database.InitDB(cfg.DBPath)
	if err != nil {
		fmt.Printf("Failed to connect database: %v\n", err)
		os.Exit(1)
	}
	defer database.CloseDB(db)

	// 必须先于 AutoMigrate 做只读降级预检。RunUpgrades 的门禁在迁移后，
	// 不能用来阻止旧二进制先修改新 schema。
	if err := preflightDatabaseDowngrade(db, version.Version); err != nil {
		fmt.Fprintf(os.Stderr, "[升级保护] 启动前只读降级预检失败，已阻止 AutoMigrate：%v\n", err)
		logger.Error("启动前只读降级预检失败（已阻止启动）: %v", err)
		os.Exit(1)
	}

	upgradeGuard, guardErr := loadUpgradeGuardMetadata(cfg.DataDir)
	if guardErr != nil {
		printUpgradeGuardFailure(guardErr.Error(), nil)
		logger.Error("升级保护记录校验失败: %v", guardErr)
		os.Exit(1)
	}
	if upgradeGuard != nil {
		if err := validateUpgradeGuardSnapshot(cfg.DataDir, upgradeGuard); err != nil {
			printUpgradeGuardFailure(err.Error(), upgradeGuard)
			logger.Error("升级前快照校验失败: %v", err)
			os.Exit(1)
		}
		// 升级脚本已经做过一致快照；这里在迁移前再核对一次关键行数，
		// 防止换卷/空库/错目录把“新安装”伪装成一次升级。
		if err := verifyUpgradeGuardBaseline(db, upgradeGuard); err != nil {
			printUpgradeGuardFailure(err.Error(), upgradeGuard)
			logger.Error("升级前数据核对失败: %v", err)
			os.Exit(1)
		}
		writeSnapshotMarker(cfg.DataDir, binaryFingerprint())
	} else {
		// 升级前自动快照（数据安全底线，2026-10-12 加；失败时阻止启动）。
		//
		// 为什么必须放在 AutoMigrate/RunUpgrades **之前**：这两步会改表结构与数据，
		// 一旦某次升级写错了，房东辛苦录入的房源、租户、账单就没有任何回退点——
		// 每日 03:00 的自动备份最多也只能兜住 24 小时内的数据，而且它在
		// backup_auto_enabled 被关掉时根本不跑。
		//
		// 判定「要不要快照」很关键，否则会在每次正常启动都塞一份没用的备份、
		// 把用户的保留空间吃光：
		//   - 全新安装（库里一张表都没有）→ 不快照，没有东西可丢；
		//   - 库版本已等于当前二进制 → 结构不会变，不快照；
		//   - 库版本低于当前二进制（有升级待执行）→ 先快照再迁移。
		//
		// 非飞牛升级没有 upgrade_init 脚本兜底，必须由服务自身完成数据库与
		// 业务文件的完整快照；失败时在 AutoMigrate 前明确阻止启动。
		if snapshot, reason, err := preUpgradeSnapshotWithMetadata(db, cfg.DataDir, cfg.DBPath, version.Version); err != nil {
			// 快照失败不能静默降级：没有可回退点时继续迁移，正是飞牛空库事故的
			// 放大路径。这里明确阻止启动，并给出可操作的恢复方向。
			fmt.Fprintf(os.Stderr, "[升级保护] 升级前自动快照失败，已阻止启动：%v\n", err)
			fmt.Fprintln(os.Stderr, "[升级保护] 请检查数据目录权限、剩余磁盘空间与 SQLite 外部连接，确认无其他进程写入后重试。")
			logger.Error("升级前自动快照失败（已阻止启动）: %v", err)
			os.Exit(1)
		} else {
			upgradeGuard = snapshot
			if snapshot != nil {
				logger.Info("升级前自动快照 %s（%s）", snapshot.Snapshot, reason)
			}
		}
	}

	if err := database.AutoMigrate(db); err != nil {
		abortUpgrade(cfg.DataDir, upgradeGuard, fmt.Errorf("数据库结构迁移失败: %w", err))
		fmt.Printf("Failed to migrate database: %v\n", err)
		os.Exit(1)
	}

	if err := database.RunUpgrades(db, version.Version, database.Upgrades); err != nil {
		abortUpgrade(cfg.DataDir, upgradeGuard, fmt.Errorf("数据库版本迁移失败: %w", err))
		fmt.Printf("Failed to run upgrades: %v\n", err)
		os.Exit(1)
	}

	if err := apps.MigrateAll(db); err != nil {
		abortUpgrade(cfg.DataDir, upgradeGuard, fmt.Errorf("应用数据迁移失败: %w", err))
		fmt.Printf("Failed to run app migrations: %v\n", err)
		os.Exit(1)
	}

	if err := sysconfig.InitDefaultConfigs(db); err != nil {
		abortUpgrade(cfg.DataDir, upgradeGuard, fmt.Errorf("迁移后配置初始化失败: %w", err))
		fmt.Printf("Failed to init default configs: %v\n", err)
		os.Exit(1)
	}

	if upgradeGuard != nil {
		if err := verifyUpgradeGuardAfterMigration(db, cfg.DataDir, upgradeGuard); err != nil {
			abortUpgrade(cfg.DataDir, upgradeGuard, err)
			logger.Error("升级后数据校验失败（已阻止启动）: %v", err)
			os.Exit(1)
		}
		if upgradeGuard.Version >= 2 {
			// 非飞牛升级没有脚本负责归档；成功后必须移走活动记录，否则下次
			// 版本变更会误以为仍有旧升级待校验，从而跳过新快照。
			if err := archiveUpgradeGuardMetadata(cfg.DataDir); err != nil {
				printUpgradeGuardFailure(err.Error(), upgradeGuard)
				logger.Error("归档升级保护记录失败: %v", err)
				os.Exit(1)
			}
		}
	}

	logger.SetRetentionFunc(func() int {
		val, err := sysconfig.GetConfig(db, "log_retention_days", 0)
		if err != nil || val == "" {
			return cfg.LogRetentionDays
		}
		if days, err := strconv.Atoi(val); err == nil {
			return days
		}
		return cfg.LogRetentionDays
	})
	// Keep database-backed operation history aligned with the administrator's
	// log retention policy. The job is registered before scheduler.Start.
	audit.RegisterCleanup(db)

	jwtSecret, err := sysconfig.GetConfig(db, "jwt_secret", 0)
	if err != nil || jwtSecret == "" {
		fmt.Println("Failed to get JWT secret")
		os.Exit(1)
	}

	// 直连与飞牛网关使用独立路由/前端，避免 API 路径与鉴权边界重叠。
	directCfg := cfg
	directCfg.FnOSApp = false
	directCfg.GatewaySocket = ""
	directCfg.GatewayPrefix = ""
	directCfg.GatewayWebDir = ""
	directRouter := NewRouter(directCfg, db, jwtSecret)
	var gatewayRouter *gin.Engine
	if cfg.FnOSApp {
		gatewayCfg := cfg
		if gatewayCfg.GatewayWebDir == "" {
			gatewayCfg.GatewayWebDir = gatewayCfg.WebDir
		}
		gatewayCfg.WebDir = gatewayCfg.GatewayWebDir
		gatewayRouter = NewRouter(gatewayCfg, db, jwtSecret)
	}

	// 匿名使用统计心跳：默认开启、应用内不提供关闭入口（2026-10-11 用户定调），
	// 只有部署层面的 -disable-stats / DISABLE_STATS=1 能整体退出。
	if !cfg.DisableStats {
		stats.Start(version.AppName, version.Version, cfg.DeviceType, cfg.DataDir)
		defer stats.Stop()
	}

	// Start background jobs registered by the framework or apps.
	sched := scheduler.Start()
	defer sched.Stop()

	logger.Info("========================================")
	logger.Info("  %s %s", version.AppName, version.Version)
	logger.Info("========================================")
	logger.Info("  Data Dir:    %s", cfg.DataDir)
	logger.Info("  Database:    %s", cfg.DBPath)
	logger.Info("  Web Dir:     %s", cfg.WebDir)
	// 前端目录不可用时**必须喊出来**：用户看到的是浏览器里一句
	// "404 page not found"，完全联想不到是静态目录没找对
	// （2026-12-02 Windows 用户实测反馈）。日志与终端各说一遍。
	if !config.WebDirReady(cfg.WebDir) {
		msg := fmt.Sprintf("前端静态目录不可用：%s 下没有 index.html / assets。"+
			"浏览器访问只会得到 404。请把发行包里的 www 目录（或 -web-dir 指向的目录）"+
			"放在本程序同一级后重启。", cfg.WebDir)
		logger.Warn("%s", msg)
		fmt.Fprintln(os.Stderr, "[警告] "+msg)
	}
	logger.Info("  Upload Dir:  %s", cfg.UploadDir)
	if cfg.FnOSApp {
		logger.Info("  Gateway:     %s", cfg.GatewayPrefix)
		logger.Info("  Socket:      %s", cfg.GatewaySocket)
		logger.Info("  Access URL:  http://localhost:%d", cfg.Port)
	} else {
		logger.Info("  Access URL:  http://localhost:%d", cfg.Port)
	}
	if cfg.RateLimit > 0 {
		logger.Info("  Rate Limit:  %d req/min per IP", cfg.RateLimit)
	}
	logger.Info("========================================")

	listeners, err := listen(cfg)
	if err != nil {
		logger.Error("Failed to listen: %v", err)
		os.Exit(1)
	}
	for _, listener := range listeners {
		defer listener.Listener.Close()
	}
	if cfg.FnOSApp {
		defer os.Remove(cfg.GatewaySocket)
	}

	servers := make([]*http.Server, 0, len(listeners))
	for _, listener := range listeners {
		var handler http.Handler = directRouter
		if !listener.IsFnOSGateway {
			handler = newDirectHandler(directRouter, cfg)
		} else {
			handler = newGatewayHandler(gatewayRouter, cfg)
		}
		srv := newHTTPServer(handler, listener.IsFnOSGateway)
		servers = append(servers, srv)
		go func(srv *http.Server, listener net.Listener) {
			if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
				logger.Error("Server error: %v", err)
				os.Exit(1)
			}
		}(srv, listener.Listener)
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	logger.Info("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for _, srv := range servers {
		if err := srv.Shutdown(ctx); err != nil {
			logger.Error("Server forced to shutdown: %v", err)
		}
	}

	apps.ShutdownAll()

	logger.Info("Server exited")
}

// newDirectHandler 只负责剥离飞牛身份头；直连前端与 API 由独立 directRouter 提供。
func newDirectHandler(handler http.Handler, cfg config.Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stripFnOSIdentityHeaders(r)
		handler.ServeHTTP(w, r)
	})
}

func newGatewayHandler(handler http.Handler, cfg config.Config) http.HandlerFunc {
	prefix := strings.TrimSuffix(cfg.GatewayPrefix, "/")
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
			http.NotFound(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	}
}

func stripFnOSIdentityHeaders(r *http.Request) {
	for name := range r.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-trim-") {
			r.Header.Del(name)
		}
	}
}

type listenerBinding struct {
	Listener      net.Listener
	IsFnOSGateway bool
}

func newHTTPServer(handler http.Handler, fnOSGateway bool) *http.Server {
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Minute,
		WriteTimeout:      30 * time.Minute,
		IdleTimeout:       60 * time.Second,
	}
	if fnOSGateway {
		srv.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
			return user.MarkFnOSGateway(ctx)
		}
	}
	return srv
}

func listen(cfg config.Config) ([]listenerBinding, error) {
	listeners := make([]listenerBinding, 0, 3)
	closeListeners := func() {
		for _, l := range listeners {
			l.Listener.Close()
		}
	}
	port := strconv.Itoa(cfg.Port)
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		// 默认：只绑本机回环 + 局域网 IPv4，不监听 IPv6 全地址。
		for _, h := range defaultTCPListenHosts() {
			addr := net.JoinHostPort(h, port)
			l, err := net.Listen("tcp4", addr)
			if err != nil {
				closeListeners()
				return nil, fmt.Errorf("listen on %s: %w", addr, err)
			}
			listeners = append(listeners, listenerBinding{Listener: l})
		}
	} else {
		// 显式监听地址按原样处理：填 0.0.0.0 时 Go 在 Linux 上仍会建 IPv6 双栈监听
		// （[::]:端口，IPv4 也能连），这就是用户要的「公网 IPv6 可达」开关；
		// 不要用 :: 来表达全部地址。
		l, err := net.Listen("tcp", net.JoinHostPort(host, port))
		if err != nil {
			return nil, err
		}
		listeners = append(listeners, listenerBinding{Listener: l})
	}
	if !cfg.FnOSApp {
		return listeners, nil
	}
	if cfg.GatewaySocket == "" {
		closeListeners()
		return nil, fmt.Errorf("-fnos-app requires -gateway-socket")
	}
	if !strings.HasPrefix(cfg.GatewayPrefix, "/app/") {
		closeListeners()
		return nil, fmt.Errorf("-gateway-prefix must begin with /app/")
	}
	if err := os.MkdirAll(filepath.Dir(cfg.GatewaySocket), 0755); err != nil {
		closeListeners()
		return nil, fmt.Errorf("create gateway socket directory: %w", err)
	}
	if err := os.Remove(cfg.GatewaySocket); err != nil && !os.IsNotExist(err) {
		closeListeners()
		return nil, fmt.Errorf("remove stale gateway socket: %w", err)
	}
	listener, err := net.Listen("unix", cfg.GatewaySocket)
	if err != nil {
		closeListeners()
		return nil, fmt.Errorf("listen on gateway socket: %w", err)
	}
	return append(listeners, listenerBinding{Listener: listener, IsFnOSGateway: true}), nil
}

// NewRouter builds the full API router (all middleware, routes and registered
// apps) without starting an HTTP listener. Start uses it in production; tests
// use it to exercise the API against an in-memory database.
func NewRouter(cfg config.Config, db *gorm.DB, jwtSecret string) *gin.Engine {
	r := gin.New()
	upgradeGuard, upgradeGuardErr := loadUpgradeGuardMetadata(cfg.DataDir)
	r.Use(middleware.Logger())
	r.Use(gin.Recovery())
	r.Use(middleware.CORS(cfg.CORSOrigin))
	r.Use(middleware.LimitJSONBody(1 << 20))

	gatewayPrefix := ""
	appGroup := r.Group("")
	if cfg.FnOSApp {
		gatewayPrefix = strings.TrimSuffix(cfg.GatewayPrefix, "/")
		appGroup = r.Group(gatewayPrefix)
	}
	api := appGroup.Group("/api")
	for _, handler := range maintenance.Middlewares() {
		api.Use(handler)
	}

	api.GET("/version", func(c *gin.Context) {
		response.Success(c, version.GetVersion())
	})

	// Liveness/readiness probe for Docker, NAS health checks, uptime monitors.
	api.GET("/health", func(c *gin.Context) {
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
			dbErr = sqlDB.PingContext(ctx)
			cancel()
		}
		if dbErr != nil {
			logger.Error("健康检查数据库连接失败: %v", dbErr)
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"code": http.StatusServiceUnavailable, "message": "数据库连接未就绪",
				"data": gin.H{"status": "error", "database": "error", "schema": "unknown", "version": version.Version, "time": time.Now().Format(time.RFC3339)},
			})
			return
		}
		if schemaErr := verifyUpgradeGuardSchema(db); schemaErr != nil {
			logger.Error("健康检查数据库结构未就绪: %v", schemaErr)
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"code": http.StatusServiceUnavailable, "message": "数据库结构未就绪",
				"data": gin.H{"status": "error", "database": "ok", "schema": "not_ready", "version": version.Version, "time": time.Now().Format(time.RFC3339)},
			})
			return
		}
		response.Success(c, gin.H{
			"status":   "ok",
			"database": "ok",
			"schema":   "ready",
			"version":  version.Version,
			"time":     time.Now().Format(time.RFC3339),
		})
	})

	// 飞牛升级启动脚本只通过本机直连端口轮询该接口。响应 200 表示迁移后的
	// 账号/业务行数没有低于升级前快照；503 会触发脚本隔离新库并阻止自动重启。
	api.GET("/upgrade-guard/status", upgradeGuardStatusHandler(db, upgradeGuard, upgradeGuardErr))

	// Rate limiter for public endpoints
	var publicLimiter gin.HandlerFunc
	if cfg.RateLimit > 0 {
		rl := middleware.NewRateLimiter(cfg.RateLimit, 1*time.Minute)
		publicLimiter = middleware.LimitRequests(rl)
	} else {
		publicLimiter = middleware.LimitRequests(nil)
	}

	// Auth route groups shared by all features.
	publicGroup := api.Group("", publicLimiter)
	optionalAuthGroup := api.Group("")
	optionalAuthGroup.Use(middleware.OptionalAuth(jwtSecret, db))
	authGroup := api.Group("")
	authGroup.Use(middleware.RequireAuth(jwtSecret, db))
	authGroup.Use(audit.MutationLogger(db))
	adminGroup := api.Group("")
	adminGroup.Use(middleware.RequireAuth(jwtSecret, db))
	adminGroup.Use(middleware.RequireAdmin())
	adminGroup.Use(audit.MutationLogger(db))

	// Config: public read is rate-limited; user config read & write require
	// auth; system config read & metadata require admin **且要有系统配置权限**
	// （2026-12-03 管理员细分权限：超管恒通过）。
	configAdminGroup := adminGroup.Group("")
	configAdminGroup.Use(user.RequireAdminPerm(db, user.AdminPermConfigs))
	sysconfig.RegisterRoutes(publicGroup, authGroup, configAdminGroup, db)

	// Security questions: forgot-password flow is public (rate limited); managing
	// one's own questions requires auth.
	security.RegisterRoutes(publicGroup, authGroup, db)

	// File upload requires authentication; uploaded content is still readable by
	// URL so it can be embedded in public pages.
	authGroup.POST("/upload", upload.HandleUpload(cfg.UploadDir))
	appGroup.GET("/uploads/*filepath", upload.ServeUpload(cfg.UploadDir))

	user.RegisterRoutes(publicGroup, optionalAuthGroup, authGroup, adminGroup, db, cfg.FnOSApp, gatewayPrefix)

	// Server-Sent Events stream for the default realtime broker. Apps push
	// live updates via realtime.Publish; browsers subscribe at /api/realtime.
	authGroup.GET("/realtime", realtime.Handler())

	// 版本检查（升级提示条）：需要登录，检查失败优雅降级。
	update.RegisterRoutes(authGroup)
	// 一键自更新（下载发行包 → 替换自身 → 原地重启）需要「系统更新」权限。
	updateAdminGroup := adminGroup.Group("")
	updateAdminGroup.Use(user.RequireAdminPerm(db, user.AdminPermUpdate))
	update.RegisterApplyRoutes(updateAdminGroup)

	// 赞赏支持计数：需要登录（前端入口仅对管理员显示）。
	stats.RegisterRoutes(authGroup, db)

	// 数据库备份管理：需要「备份管理」权限。
	backupAdminGroup := adminGroup.Group("")
	backupAdminGroup.Use(user.RequireAdminPerm(db, user.AdminPermBackup))
	backup.RegisterRoutes(backupAdminGroup, db, cfg.DataDir)

	// Admin operation log (browse + CSV export)：需要「操作日志」权限。
	auditAdminGroup := adminGroup.Group("")
	auditAdminGroup.Use(user.RequireAdminPerm(db, user.AdminPermAudit))
	audit.RegisterRoutes(auditAdminGroup, db)

	// Admin upgrade history: every applied one-off data migration, newest first.
	// 需要「升级历史」权限。
	adminGroup.GET("/upgrade-history", user.RequireAdminPerm(db, user.AdminPermUpgrade), func(c *gin.Context) {
		records, err := database.ListUpgradeRecords(db)
		if err != nil {
			response.ErrorInternal(c, "读取升级历史失败")
			return
		}
		response.Success(c, records)
	})

	// Register apps from the registry (includes the qrcode example app).
	apps.SetupAll(publicGroup, db)
	apps.SetupProtectedAll(authGroup, adminGroup, db)

	if cfg.WebDir != "" {
		appGroup.Static("/assets", cfg.WebDir+"/assets")
		appGroup.StaticFile("/favicon.ico", cfg.WebDir+"/favicon.ico")
		appGroup.StaticFile("/favicon.svg", cfg.WebDir+"/favicon.svg")
		appGroup.StaticFile("/favicon-16.png", cfg.WebDir+"/favicon-16.png")
		appGroup.StaticFile("/favicon-32.png", cfg.WebDir+"/favicon-32.png")
		appGroup.StaticFile("/favicon-192.png", cfg.WebDir+"/favicon-192.png")
		appGroup.StaticFile("/favicon-512.png", cfg.WebDir+"/favicon-512.png")
		appGroup.StaticFile("/apple-touch-icon.png", cfg.WebDir+"/apple-touch-icon.png")
		appGroup.GET("/manifest.webmanifest", func(c *gin.Context) {
			c.Header("Content-Type", "application/manifest+json")
			c.File(cfg.WebDir + "/manifest.webmanifest")
		})
		r.NoRoute(func(c *gin.Context) {
			requestPath := c.Request.URL.Path
			if !cfg.FnOSApp && (requestPath == "/app" || strings.HasPrefix(requestPath, "/app/") || requestPath == "/fnos-entry.html") {
				c.Status(http.StatusNotFound)
				return
			}
			apiPrefix := "/api"
			if cfg.FnOSApp {
				apiPrefix = strings.TrimSuffix(cfg.GatewayPrefix, "/") + "/api"
			}
			if requestPath == apiPrefix || strings.HasPrefix(requestPath, apiPrefix+"/") {
				c.Status(http.StatusNotFound)
				return
			}
			if !cfg.FnOSApp || requestPath == strings.TrimSuffix(cfg.GatewayPrefix, "/") || strings.HasPrefix(requestPath, strings.TrimSuffix(cfg.GatewayPrefix, "/")+"/") {
				serveSPA(c, cfg)
				return
			}
			c.Status(http.StatusNotFound)
		})
	}

	return r
}

// serveSPA 返回 SPA 入口 HTML，并把 __FNOS_GATEWAY_FLAG__ 替换成「这次文档
// 请求是不是从飞牛网关 socket 进来的」：只有服务端知道答案（两条监听器分别
// 是网关 socket 与直连端口），而前端必须知道——网关域上不能带应用自己的
// Authorization，会被接入层当成无效会话 token 直接拒掉（200 "invalid token"，
// 请求到不了应用），见 web/src/utils/gateway.ts。占位符只出现在字符串字面量里
// （window.__FNOS_GATEWAY__ = "__FNOS_GATEWAY_FLAG__" === "true"），
// 这样开发服务器不替换时它就是 false，也不会误伤属性名。
func serveSPA(c *gin.Context, cfg config.Config) {
	data, err := os.ReadFile(filepath.Join(cfg.WebDir, "index.html"))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	page := strings.ReplaceAll(string(data), "__FNOS_GATEWAY_FLAG__", strconv.FormatBool(middleware.OnFnOSGateway(c.Request.Context())))
	// 入口 HTML 禁止强缓存：升级后浏览器必须拿到新的 index.html（从而引用新的
	// hash 资源），否则用户看到旧前端还以为升级没生效。no-cache 是协商缓存，
	// 文件没变时 304，性能无影响。
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(page))
}
