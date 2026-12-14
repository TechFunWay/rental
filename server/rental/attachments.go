// attachments.go — 租户资料附件：租房协议、车牌、租客本人照片、身份证照片等。
//
// 与「合同存档」（contracts.go）**刻意分开**：合同是签约凭证、有明确语义，
// 而这里是房东自用的杂项留档（协议照片、汽车车牌、租客照片、身份证正反面）。
// 两者分成独立表与独立入口，合同弹窗保持只管合同，附件入口独立命名，
// 避免把身份证、车牌都叫成「合同」造成语义混乱。
//
// 实现口径与 contracts.go 一致：
//   - 文件本体存 <data-dir>/attachments/ledger-<ledgerId>/年/月/日/<uuid><ext>
//   - 扩展名由服务端内容嗅探推导，绝不信任客户端文件名与扩展名
//   - 读取走带归属校验的专属接口，不用公开的 /uploads
//   - 支持图片与 PDF，多张上传，可预览、可删除
package rental

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"smallgo/server/config"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/scheduler"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// 上传限制：单文件 20MB（与合同一致），单请求最多 10 个，每租户最多 40 份
// （比合同宽松：身份证 + 车牌 + 照片 + 协议往往一次拍好多张）。
const (
	attachmentMaxFileSize = 20 << 20
	attachmentMaxFiles    = 40
	attachmentBatchLimit  = 10

	// attachmentLabelDeposit 押金单照片的用途标签。押金单是实物凭证，房东在
	// 「租户资料附件」里打上这个标签留档；租户列表/编辑表单据此单独入口展示
	//（2026-10-17 粉丝反馈：押金不能只录一个数字，得有实物照片）。
	attachmentLabelDeposit = "押金单"
)

// attachmentAllowedTypes 内容嗅探白名单 → 标准扩展名。与合同一致（图片 + PDF）。
var attachmentAllowedTypes = map[string]string{
	"image/jpeg":      ".jpg",
	"image/png":       ".png",
	"image/gif":       ".gif",
	"image/webp":      ".webp",
	"image/avif":      ".avif",
	"image/heic":      ".heic",
	"image/heif":      ".heif",
	"application/pdf": ".pdf",
}

// imageAllowedTypes 只收图片的子集：抄表照片（meter_photos.go）与房源照片
// （room_photos.go）共用。这两处是「现场拍照」，PDF 没有意义，所以不放开。
var imageAllowedTypes = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/gif":  ".gif",
	"image/webp": ".webp",
	"image/avif": ".avif",
	"image/heic": ".heic",
	"image/heif": ".heif",
}

// TenantAttachment 租户资料附件。FilePath 存相对 attachmentsDir 的路径
// （ledger-<ledgerId>/年/月/日/<uuid><ext>），FileName 保留原始文件名用于展示与下载。
type TenantAttachment struct {
	ID        uint      `gorm:"primarykey" json:"id"`
	UserID    uint      `gorm:"index" json:"-"`                                          // 上传人，仅溯源
	LedgerID  uint      `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"` // 归属台账
	TenantID  uint      `gorm:"index;not null" json:"tenant_id"`
	FileName  string    `gorm:"not null" json:"file_name"`
	FilePath  string    `json:"-"`
	FileSize  int64     `json:"file_size"`
	MimeType  string    `json:"mime_type"`
	Label     string    `json:"label"` // 用途备注，如「身份证正面」「车牌」，选填
	CreatedAt time.Time `json:"created_at"`
}

const (
	fileCleanupAttachment = "attachment"
	fileCleanupContract   = "contract"
	fileCleanupBatchSize  = 100
	// 台账整体删除（方案 A）用的目录树清理：RelativePath 必须正好是 ledger-<id>，
	// 消费时整目录递归删除。逐文件清理无法覆盖历史遗留的散落文件，目录级更稳。
	fileCleanupAttachmentTree = "attachment-tree"
	fileCleanupContractTree   = "contract-tree"
)

// FileCleanupOutbox 是文件删除的持久化待办。业务行与待办必须在同一个立即事务里
// 提交；事务成功后再删盘。删盘失败只更新重试时间，不回滚已经提交的业务删除。
type FileCleanupOutbox struct {
	ID            uint      `gorm:"primarykey" json:"-"`
	Kind          string    `gorm:"index;not null;size:20" json:"-"`
	LedgerID      uint      `gorm:"index;not null;default:0" json:"-"`
	RelativePath  string    `gorm:"type:text;not null" json:"-"`
	Attempts      int       `gorm:"not null;default:0" json:"-"`
	NextAttemptAt time.Time `gorm:"index;not null" json:"-"`
	LastError     string    `gorm:"type:text" json:"-"`
	CreatedAt     time.Time `gorm:"index;not null" json:"-"`
	UpdatedAt     time.Time `json:"-"`
}

func (FileCleanupOutbox) TableName() string { return "file_cleanup_outbox" }

func init() {
	database.RegisterModels(&TenantAttachment{}, &FileCleanupOutbox{})

	// 进程重启后继续清理上次未完成的文件；每日兜底避免临时故障永久留盘。
	scheduler.Register(scheduler.Job{
		Name:       "rental-file-cleanup",
		Daily:      "03:15",
		RunAtStart: true,
		Run: func() {
			if appDB != nil {
				flushFileCleanupOutbox(appDB)
			}
		},
	})
}

// attachmentsDirOverride 供测试注入临时目录；为空时按部署配置解析。
var attachmentsDirOverride string

// attachmentsDir 附件存储根目录：<data-dir>/attachments。
func attachmentsDir() string {
	if attachmentsDirOverride != "" {
		return attachmentsDirOverride
	}
	base := config.C.DataDir
	if strings.TrimSpace(base) == "" {
		base = "./data"
	}
	return filepath.Join(base, "attachments")
}

// attachmentAbsPath 把相对路径解析成绝对路径。
func attachmentAbsPath(rel string) string {
	return filepath.Join(attachmentsDir(), filepath.FromSlash(rel))
}

// attachmentLedgerRel 生成带台账前缀的落盘相对路径，台账即目录。
func attachmentLedgerRel(ledgerID uint, now time.Time, name string) string {
	return filepath.ToSlash(filepath.Join(
		fmt.Sprintf("ledger-%d", ledgerID),
		fmt.Sprintf("%04d", now.Year()),
		fmt.Sprintf("%02d", now.Month()),
		fmt.Sprintf("%02d", now.Day()),
		name,
	))
}

// attachmentResolve 把数据库里的相对路径解析成本次请求可访问的绝对路径。
// 与 contractResolve 同口径：
//  1. 新版布局（自带本台账 ledger-<id>/ 前缀）→ 直接拼绝对路径；
//  2. 带**别的台账**前缀 → 一律拒绝，绝不借回退分支读别人的文件；
//  3. 无前缀的老布局 → 只有 0 号台账可回退。
func attachmentResolve(ledgerID uint, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	prefix := fmt.Sprintf("ledger-%d", ledgerID)

	// 1. 本台账前缀：直接拼（拼完仍校验落在根目录内，防目录穿越）。
	if strings.HasPrefix(rel, prefix+"/") {
		abs := attachmentAbsPath(rel)
		if !withinAttachmentsRoot(abs) {
			return "", false
		}
		if fileExists(abs) {
			return abs, true
		}
		// 带本台账前缀但文件不在：不猜别的布局，避免越权兜底。
		return "", false
	}

	// 2. 别的台账前缀：拒绝。
	if otherLedgerPrefix(rel) {
		return "", false
	}

	// 3. 无前缀老布局：只有 0 号台账可回退（老库升级后存量数据 LedgerID 恒为 0）。
	if ledgerID != LegacySharedLedgerID {
		return "", false
	}
	abs := attachmentAbsPath(rel)
	if !withinAttachmentsRoot(abs) {
		return "", false
	}
	if fileExists(abs) {
		return abs, true
	}
	return "", false
}

// withinAttachmentsRoot 防目录穿越：解析后的绝对路径必须落在附件根目录内。
func withinAttachmentsRoot(abs string) bool {
	root, err := filepath.Abs(attachmentsDir())
	if err != nil {
		return false
	}
	full, err := filepath.Abs(abs)
	if err != nil {
		return false
	}
	return full == root || strings.HasPrefix(full, root+string(os.PathSeparator))
}

var errDeleteTargetChanged = errors.New("delete target changed")

// handleDeleteTransactionError 统一映射删除事务结果：对象已消失按 404，财务/凭证
// 保护按 400，其余数据库错误按 500。文件清理发生在提交后，不影响这里的判定。
func handleDeleteTransactionError(c *gin.Context, notFoundMessage, failureMessage string, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, errDeleteTargetChanged) {
		response.ErrorNotFound(c, notFoundMessage)
		return
	}
	var protected *tenantDeleteProtectionError
	if errors.As(err, &protected) && protected.message != "" {
		response.ErrorBadRequest(c, protected.message)
		return
	}
	logger.Error("rental: %s: %v", failureMessage, err)
	response.ErrorInternal(c, failureMessage)
}

// fileCleanupJobs 把同类文件路径转成待办；空路径表示本来就没有文件，直接跳过。
func fileCleanupJobs(kind string, ledgerID uint, paths []string) []FileCleanupOutbox {
	jobs := make([]FileCleanupOutbox, 0, len(paths))
	for _, rel := range paths {
		if strings.TrimSpace(rel) == "" {
			continue
		}
		jobs = append(jobs, FileCleanupOutbox{Kind: kind, LedgerID: ledgerID, RelativePath: rel})
	}
	return jobs
}

// enqueueFileCleanups 与业务删除共用同一事务。这里不做磁盘 IO，确保数据库回滚时
// 文件一定未被触碰；重复路径去重，避免级联清理产生无意义的重试行。
func enqueueFileCleanups(tx *gorm.DB, jobs []FileCleanupOutbox) error {
	if tx == nil {
		return errors.New("file cleanup transaction is nil")
	}
	if len(jobs) == 0 {
		return nil
	}
	now := time.Now()
	seen := make(map[string]struct{}, len(jobs))
	pending := make([]FileCleanupOutbox, 0, len(jobs))
	for _, job := range jobs {
		job.RelativePath = strings.TrimSpace(job.RelativePath)
		if job.RelativePath == "" {
			continue
		}
		switch job.Kind {
		case fileCleanupAttachment, fileCleanupContract, fileCleanupAttachmentTree, fileCleanupContractTree:
		default:
			return fmt.Errorf("不支持的文件清理类型 %q", job.Kind)
		}
		key := fmt.Sprintf("%s\x00%d\x00%s", job.Kind, job.LedgerID, job.RelativePath)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if job.CreatedAt.IsZero() {
			job.CreatedAt = now
		}
		if job.NextAttemptAt.IsZero() {
			job.NextAttemptAt = now
		}
		pending = append(pending, job)
	}
	if len(pending) == 0 {
		return nil
	}
	return tx.Create(&pending).Error
}

// flushFileCleanupOutbox 只在数据库提交后调用；失败保留待办并写日志，绝不让已提交的
// 业务删除变成 HTTP 失败。
func flushFileCleanupOutbox(db *gorm.DB) {
	if db == nil {
		return
	}
	if _, err := processFileCleanupOutbox(db, time.Now()); err != nil {
		logger.Error("rental: 处理文件清理待办失败: %v", err)
	}
}

// processFileCleanupOutbox 处理到期的待办。删盘是幂等的：文件已不存在视为成功；
// 失败以 1 分钟起步、最高 1 小时的退避保留待办，下次删除或每日调度继续重试。
func processFileCleanupOutbox(db *gorm.DB, now time.Time) (int, error) {
	if db == nil {
		return 0, errors.New("database is nil")
	}
	if !tableExists(db, "file_cleanup_outbox") {
		return 0, nil
	}
	cleaned := 0
	for {
		var jobs []FileCleanupOutbox
		if err := db.Where("next_attempt_at <= ?", now).
			Order("id ASC").Limit(fileCleanupBatchSize).Find(&jobs).Error; err != nil {
			return cleaned, err
		}
		if len(jobs) == 0 {
			return cleaned, nil
		}
		progressed := false
		for _, job := range jobs {
			if err := removeCleanupFile(job); err != nil {
				attempts := job.Attempts + 1
				delay := time.Duration(attempts) * time.Minute
				if delay > time.Hour {
					delay = time.Hour
				}
				if err := db.Model(&FileCleanupOutbox{}).
					Where("id = ? AND attempts = ?", job.ID, job.Attempts).
					Updates(map[string]interface{}{
						"attempts":        attempts,
						"next_attempt_at": now.Add(delay),
						"last_error":      err.Error(),
					}).Error; err != nil {
					return cleaned, err
				}
				logger.Warn("rental: 文件清理失败，已保留重试待办 id=%d kind=%s path=%s attempt=%d: %v",
					job.ID, job.Kind, job.RelativePath, attempts, err)
				continue
			}
			if err := db.Delete(&FileCleanupOutbox{}, job.ID).Error; err != nil {
				return cleaned, err
			}
			cleaned++
			progressed = true
		}
		if !progressed {
			return cleaned, nil
		}
	}
}

func removeCleanupFile(job FileCleanupOutbox) error {
	abs, err := cleanupFilePath(job.Kind, job.LedgerID, job.RelativePath)
	if err != nil {
		return err
	}
	if abs == "" {
		return nil
	}
	if isLedgerTreeKind(job.Kind) {
		// 目录级：RemoveAll 幂等，目录不存在视为成功。
		if err := os.RemoveAll(abs); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// isLedgerTreeKind 判断是否为「整台账目录」清理种类。
func isLedgerTreeKind(kind string) bool {
	return kind == fileCleanupAttachmentTree || kind == fileCleanupContractTree
}

// cleanupFilePath 在删盘前重新校验台账前缀、目录穿越与符号链接。待办可能来自旧库
// 或损坏数据，不能因为数据库里曾经存过某条路径就无条件的 os.Remove。
func cleanupFilePath(kind string, ledgerID uint, rel string) (string, error) {
	var root string
	switch kind {
	case fileCleanupAttachment:
		root = attachmentsDir()
	case fileCleanupContract:
		root = contractsDir()
	case fileCleanupAttachmentTree:
		root = attachmentsDir()
	case fileCleanupContractTree:
		root = contractsDir()
	default:
		return "", fmt.Errorf("不支持的文件清理类型 %q", kind)
	}
	// 目录树种类：路径必须恰好是本台账目录，公共台账（0 号，文件平铺在根）不允许整目录删。
	if isLedgerTreeKind(kind) {
		want := fmt.Sprintf("ledger-%d", ledgerID)
		if ledgerID == LegacySharedLedgerID || strings.TrimSpace(rel) != want {
			return "", fmt.Errorf("台账目录清理路径非法：%q", rel)
		}
	}
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", nil
	}
	rel = filepath.ToSlash(rel)
	if strings.Contains(rel, "\\") || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("文件清理路径必须是相对路径")
	}
	parts := strings.Split(rel, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("文件清理路径包含非法片段")
		}
	}
	prefix := fmt.Sprintf("ledger-%d", ledgerID)
	switch {
	case isLedgerTreeKind(kind) && rel == prefix:
		// 目录树：路径就是台账目录本身（无尾斜杠）。
	case strings.HasPrefix(rel, prefix+"/"):
		// 本台账的新布局。
	case otherLedgerPrefix(rel):
		return "", fmt.Errorf("文件清理路径属于其他台账")
	case ledgerID == LegacySharedLedgerID:
		// 0 号公共台账兼容无台账前缀的老布局。
	default:
		return "", fmt.Errorf("文件清理路径缺少本台账前缀")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(rootAbs, filepath.FromSlash(rel))
	within, err := filepath.Rel(rootAbs, abs)
	if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(os.PathSeparator)) || filepath.IsAbs(within) {
		return "", fmt.Errorf("文件清理路径越出存储根目录")
	}
	current := rootAbs
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return abs, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("文件清理路径包含符号链接")
		}
		if i == len(parts)-1 && !isLedgerTreeKind(kind) && !info.Mode().IsRegular() {
			return "", fmt.Errorf("文件清理目标不是普通文件")
		}
	}
	return abs, nil
}

func setupAttachmentRoutes(api *gin.RouterGroup, db *gorm.DB) {
	// 附件挂在租户名下，走「租户与合同」模块的勾选。
	view := requireModule(db, ModuleTenants, PermView)
	edit := requireLedgerModule(db, ModuleTenants, PermEdit)
	full := requireLedgerModule(db, ModuleTenants, PermFull)
	api.GET("/rental/tenants/:id/attachments", view, handleAttachmentList(db))
	api.POST("/rental/tenants/:id/attachments", edit, handleAttachmentUpload(db))
	api.GET("/rental/attachments/:id/file", view, handleAttachmentFile(db))
	api.DELETE("/rental/attachments/:id", full, handleAttachmentDelete(db))
}

func handleAttachmentList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		items := make([]TenantAttachment, 0)
		q, _ := scopeLedger(db.Where("tenant_id = ?", tenant.ID), c)
		// 按用途标签过滤（选填）：押金单照片入口只取 label=押金单 的那几张，
		// 不必把身份证、车牌等其它附件也拉回来再在前端筛。
		if label := strings.TrimSpace(c.Query("label")); label != "" {
			q = q.Where("label = ?", label)
		}
		if err := q.Order("created_at ASC, id ASC").Find(&items).Error; err != nil {
			response.ErrorInternal(c, "查询附件失败")
			return
		}
		response.Success(c, items)
	}
}

// handleAttachmentUpload 上传租户资料附件（multipart，字段名 files 或 file，可多个）。
func handleAttachmentUpload(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := findUserTenant(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, tenant.LedgerID, ModuleTenants, PermEdit) {
			return
		}
		form, err := c.MultipartForm()
		if err != nil {
			response.ErrorBadRequest(c, "请选择要上传的图片或 PDF")
			return
		}
		files := append(form.File["files"], form.File["file"]...)
		if len(files) == 0 {
			response.ErrorBadRequest(c, "请选择要上传的图片或 PDF")
			return
		}
		if len(files) > attachmentBatchLimit {
			response.ErrorBadRequest(c, fmt.Sprintf("单次最多上传 %d 个文件", attachmentBatchLimit))
			return
		}
		// 用途备注（选填）：整批用同一个标签，如「身份证」「车牌」。
		label := ""
		if v := form.Value["label"]; len(v) > 0 {
			label = strings.TrimSpace(v[0])
		}
		if len([]rune(label)) > 20 {
			response.ErrorBadRequest(c, "用途备注不能超过 20 字")
			return
		}

		var existing int64
		cq, _ := scopeLedger(db.Where("tenant_id = ?", tenant.ID), c)
		cq.Model(&TenantAttachment{}).Count(&existing)
		if int(existing)+len(files) > attachmentMaxFiles {
			response.ErrorBadRequest(c, fmt.Sprintf("每个租户最多存 %d 个附件", attachmentMaxFiles))
			return
		}

		created := make([]TenantAttachment, 0, len(files))
		for _, fh := range files {
			if fh.Size <= 0 || fh.Size > attachmentMaxFileSize {
				response.ErrorBadRequest(c, fmt.Sprintf("%s：文件为空或超过 20MB", fh.Filename))
				return
			}
			src, err := fh.Open()
			if err != nil {
				response.ErrorInternal(c, "读取上传文件失败")
				return
			}
			header := make([]byte, 512)
			n, readErr := src.Read(header)
			src.Close()
			if readErr != nil && n == 0 {
				response.ErrorBadRequest(c, fmt.Sprintf("%s：读取文件内容失败", fh.Filename))
				return
			}
			mimeType := http.DetectContentType(header[:n])
			ext, allowed := attachmentAllowedTypes[mimeType]
			if !allowed {
				response.ErrorBadRequest(c, fmt.Sprintf("%s：仅支持图片（拍照/截图）或 PDF 文件", fh.Filename))
				return
			}

			now := time.Now()
			rel := attachmentLedgerRel(tenant.LedgerID, now, uuid.New().String()+ext)
			abs := attachmentAbsPath(rel)
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				response.ErrorInternal(c, "创建存储目录失败")
				return
			}
			if err := c.SaveUploadedFile(fh, abs); err != nil {
				response.ErrorInternal(c, "保存附件失败")
				return
			}

			row := TenantAttachment{
				UserID:   currentUserID(c),
				LedgerID: tenant.LedgerID,
				TenantID: tenant.ID,
				FileName: strings.TrimSpace(fh.Filename),
				FilePath: rel,
				FileSize: fh.Size,
				MimeType: mimeType,
				Label:    label,
			}
			if row.FileName == "" {
				row.FileName = "附件" + ext
			}
			if err := db.Create(&row).Error; err != nil {
				_ = os.Remove(abs)
				response.ErrorInternal(c, "保存附件记录失败")
				return
			}
			created = append(created, row)
		}
		response.Success(c, gin.H{"uploaded": len(created), "items": created})
	}
}

// handleAttachmentFile 流式返回附件：默认 inline（浏览器直接预览图片/PDF），
// download=1 时以原始文件名作为下载名。
func handleAttachmentFile(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		item, ok := findUserAttachment(db, c)
		if !ok {
			return
		}
		abs, ok := attachmentResolve(item.LedgerID, item.FilePath)
		if !ok || !fileExists(abs) {
			response.ErrorNotFound(c, "附件文件不存在")
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		// PDF 内联预览时禁掉脚本执行面，只当作静态文档渲染。
		c.Header("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; object-src 'self'; sandbox")
		attachment := c.Query("download") == "1"
		c.Header("Content-Disposition", contractDisposition(c, item.FileName, attachment))
		if item.MimeType != "" {
			c.Header("Content-Type", item.MimeType)
		}
		c.File(abs)
	}
}

func handleAttachmentDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		item, ok := findUserAttachment(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, item.LedgerID, ModuleTenants, PermFull) {
			return
		}
		if err := withImmediateTx(db, func(tx *gorm.DB) error {
			var current TenantAttachment
			if err := tx.First(&current, item.ID).Error; err != nil {
				return err
			}
			if current.LedgerID != item.LedgerID {
				return errDeleteTargetChanged
			}
			if err := enqueueFileCleanups(tx, fileCleanupJobs(fileCleanupAttachment, current.LedgerID, []string{current.FilePath})); err != nil {
				return err
			}
			return tx.Delete(&TenantAttachment{}, current.ID).Error
		}); err != nil {
			handleDeleteTransactionError(c, "附件不存在", "删除附件失败", err)
			return
		}
		flushFileCleanupOutbox(db)
		response.Success(c, gin.H{"deleted": item.ID})
	}
}

// findUserAttachment 取路径上的附件并校验访问权限。
// 与 findUserContract 同口径：附件（身份证、车牌、租客照片）是敏感件，
// 越权一律回 404「不存在」而不是 403，避免用 ID 探测出别的台账有什么。
func findUserAttachment(db *gorm.DB, c *gin.Context) (*TenantAttachment, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.ErrorBadRequest(c, "无效的附件 ID")
		return nil, false
	}
	var item TenantAttachment
	if err := db.First(&item, id).Error; err != nil {
		response.ErrorNotFound(c, "附件不存在")
		return nil, false
	}
	if !inLedgerScope(c, item.LedgerID) {
		response.ErrorNotFound(c, "附件不存在")
		return nil, false
	}
	return &item, true
}

// deleteTenantAttachments 删租户时一并清理其附件（与合同同口径）。文件只入待办，
// 由外层事务提交后统一删盘。
func deleteTenantAttachments(db *gorm.DB, tenantID uint, ledgerID uint) error {
	var items []TenantAttachment
	if err := db.Where("tenant_id = ? AND org_id = ?", tenantID, ledgerID).Find(&items).Error; err != nil {
		return err
	}
	paths := make([]string, 0, len(items))
	for _, it := range items {
		paths = append(paths, it.FilePath)
	}
	if err := enqueueFileCleanups(db, fileCleanupJobs(fileCleanupAttachment, ledgerID, paths)); err != nil {
		return err
	}
	return db.Where("tenant_id = ? AND org_id = ?", tenantID, ledgerID).Delete(&TenantAttachment{}).Error
}
