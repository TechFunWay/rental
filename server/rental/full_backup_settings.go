package rental

// full_backup_settings.go — GitHub issue #17：全盘备份的自动执行、可指定存储目录，
// 以及 WebDAV 异地备份。全盘 ZIP 本身跨平台通用（数据库 + 附件/合同 + 清单，
// 不含本机绝对路径），这里只解决「什么时候备、备到哪里、硬盘坏了还有兜底」。

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/audit"
	"smallgo/server/config"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/scheduler"
	"smallgo/server/sysconfig"
)

const (
	fullBackupAutoEnabledKey    = "rental_full_backup_auto_enabled"
	fullBackupIntervalHoursKey  = "rental_full_backup_interval_hours"
	fullBackupDirKey            = "rental_full_backup_dir"
	fullBackupWebdavEnabledKey  = "rental_full_backup_webdav_enabled"
	fullBackupWebdavURLKey      = "rental_full_backup_webdav_url"
	fullBackupWebdavUserKey     = "rental_full_backup_webdav_user"
	fullBackupWebdavPasswordKey = "rental_full_backup_webdav_password"

	fullBackupIntervalDefault = 24
	fullBackupIntervalMin     = 1
	fullBackupIntervalMax     = 720
)

func init() {
	// 这些配置都带敏感信息（WebDAV 密码）或需要备份权限才能改，
	// 不放进通用系统配置列表；只通过备份页的专用接口读写。
	sysconfig.RegisterConfig(sysconfig.ConfigDef{Key: fullBackupAutoEnabledKey, Scope: sysconfig.ScopeSystem,
		Type: sysconfig.TypeBool, Default: "false", Internal: true, Group: "backup", Label: "自动全盘备份"})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{Key: fullBackupIntervalHoursKey, Scope: sysconfig.ScopeSystem,
		Type: sysconfig.TypeInt, Default: "24", Internal: true, Group: "backup", Label: "全盘备份间隔（小时）"})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{Key: fullBackupDirKey, Scope: sysconfig.ScopeSystem,
		Type: sysconfig.TypeString, Default: "", Internal: true, Group: "backup", Label: "全盘备份存储目录"})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{Key: fullBackupWebdavEnabledKey, Scope: sysconfig.ScopeSystem,
		Type: sysconfig.TypeBool, Default: "false", Internal: true, Group: "backup", Label: "上传全盘备份到 WebDAV"})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{Key: fullBackupWebdavURLKey, Scope: sysconfig.ScopeSystem,
		Type: sysconfig.TypeString, Default: "", Internal: true, Group: "backup", Label: "WebDAV 地址"})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{Key: fullBackupWebdavUserKey, Scope: sysconfig.ScopeSystem,
		Type: sysconfig.TypeString, Default: "", Internal: true, Group: "backup", Label: "WebDAV 用户名"})
	sysconfig.RegisterConfig(sysconfig.ConfigDef{Key: fullBackupWebdavPasswordKey, Scope: sysconfig.ScopeSystem,
		Type: sysconfig.TypeString, Default: "", Internal: true, Group: "backup", Label: "WebDAV 密码"})

	scheduler.Register(scheduler.Job{
		Name:       "rental_full_backup_auto",
		Interval:   time.Hour,
		RunAtStart: true,
		Run:        runScheduledFullBackup,
	})
}

// fullBackupSettingsView 是备份管理页「自动全盘备份与异地存放」的唯一样式。
type fullBackupSettingsView struct {
	AutoEnabled       bool   `json:"auto_enabled"`
	IntervalHours     int    `json:"interval_hours"`
	KeepCount         int    `json:"keep_count"`
	Dir               string `json:"dir"`
	DefaultDir        string `json:"default_dir"`
	EffectiveDir      string `json:"effective_dir"`
	WebdavEnabled     bool   `json:"webdav_enabled"`
	WebdavURL         string `json:"webdav_url"`
	WebdavUser        string `json:"webdav_user"`
	WebdavPasswordSet bool   `json:"webdav_password_set"`
}

func fullBackupConfigString(db *gorm.DB, key string) string {
	if db == nil {
		return ""
	}
	v, err := sysconfig.GetConfig(db, key, 0)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func fullBackupAutoEnabled(db *gorm.DB) bool {
	return fullBackupConfigString(db, fullBackupAutoEnabledKey) == "true"
}

func fullBackupIntervalHours(db *gorm.DB) int {
	n := intConfig(db, fullBackupIntervalHoursKey, fullBackupIntervalDefault)
	if n < fullBackupIntervalMin {
		n = fullBackupIntervalMin
	}
	if n > fullBackupIntervalMax {
		n = fullBackupIntervalMax
	}
	return n
}

// fullBackupDirSetting 返回自定义备份目录的绝对路径；空串表示用默认目录。
func fullBackupDirSetting(db *gorm.DB) string {
	raw := fullBackupConfigString(db, fullBackupDirKey)
	if raw == "" {
		return ""
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(config.C.DataDir, raw)
	}
	return filepath.Clean(raw)
}

func fullBackupWebdavEnabled(db *gorm.DB) bool {
	return fullBackupConfigString(db, fullBackupWebdavEnabledKey) == "true"
}

func fullBackupWebdavReady(db *gorm.DB) bool {
	return fullBackupWebdavEnabled(db) && fullBackupConfigString(db, fullBackupWebdavURLKey) != ""
}

func getFullBackupSettings(db *gorm.DB) fullBackupSettingsView {
	return fullBackupSettingsView{
		AutoEnabled:       fullBackupAutoEnabled(db),
		IntervalHours:     fullBackupIntervalHours(db),
		KeepCount:         fullBackupKeepCount(db),
		Dir:               fullBackupDirSetting(db),
		DefaultDir:        defaultFullBackupsDir(),
		EffectiveDir:      fullBackupsDir(),
		WebdavEnabled:     fullBackupWebdavEnabled(db),
		WebdavURL:         fullBackupConfigString(db, fullBackupWebdavURLKey),
		WebdavUser:        fullBackupConfigString(db, fullBackupWebdavUserKey),
		WebdavPasswordSet: fullBackupConfigString(db, fullBackupWebdavPasswordKey) != "",
	}
}

func handleGetFullBackupSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		response.Success(c, getFullBackupSettings(db))
	}
}

// validateFullBackupDestination 保存目录前的校验：不能与要打包的目录树重叠，
// 并且真的能创建与写入（外接盘没挂载、权限不对都会在这里拦下来）。
func validateFullBackupDestination(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("解析备份目录失败：%v", err)
	}
	if err := validateFullBackupTreeRootsFor(abs); err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return fmt.Errorf("无法创建备份目录：%v", err)
	}
	f, err := os.CreateTemp(abs, ".write-check-*")
	if err != nil {
		return fmt.Errorf("备份目录不可写：%v", err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

func handleUpdateFullBackupSettings(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			AutoEnabled         bool   `json:"auto_enabled"`
			IntervalHours       int    `json:"interval_hours"`
			Dir                 string `json:"dir"`
			WebdavEnabled       bool   `json:"webdav_enabled"`
			WebdavURL           string `json:"webdav_url"`
			WebdavUser          string `json:"webdav_user"`
			WebdavPassword      string `json:"webdav_password"`
			ClearWebdavPassword bool   `json:"clear_webdav_password"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "参数格式错误")
			return
		}
		if req.IntervalHours < fullBackupIntervalMin || req.IntervalHours > fullBackupIntervalMax {
			response.ErrorBadRequest(c, fmt.Sprintf("备份间隔需在 %d–%d 小时之间", fullBackupIntervalMin, fullBackupIntervalMax))
			return
		}
		dirValue := strings.TrimSpace(req.Dir)
		if dirValue != "" {
			if !filepath.IsAbs(dirValue) {
				dirValue = filepath.Join(config.C.DataDir, dirValue)
			}
			dirValue = filepath.Clean(dirValue)
			if err := validateFullBackupDestination(dirValue); err != nil {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			if abs, err := filepath.Abs(dirValue); err == nil {
				dirValue = abs
			}
		}
		wdURL := strings.TrimSpace(req.WebdavURL)
		if wdURL != "" {
			u, err := url.Parse(wdURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				response.ErrorBadRequest(c, "WebDAV 地址需是 http:// 或 https:// 开头的完整地址")
				return
			}
		}
		if req.WebdavEnabled && wdURL == "" {
			response.ErrorBadRequest(c, "启用 WebDAV 上传前请先填写 WebDAV 地址")
			return
		}
		wdUser := strings.TrimSpace(req.WebdavUser)
		setPassword := req.ClearWebdavPassword || req.WebdavPassword != ""
		passValue := req.WebdavPassword
		if req.ClearWebdavPassword {
			passValue = ""
		}
		updates := map[string]string{
			fullBackupAutoEnabledKey:   fmt.Sprintf("%t", req.AutoEnabled),
			fullBackupIntervalHoursKey: fmt.Sprintf("%d", req.IntervalHours),
			fullBackupDirKey:           dirValue,
			fullBackupWebdavEnabledKey: fmt.Sprintf("%t", req.WebdavEnabled),
			fullBackupWebdavURLKey:     wdURL,
			fullBackupWebdavUserKey:    wdUser,
		}
		if setPassword {
			updates[fullBackupWebdavPasswordKey] = passValue
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			for key, value := range updates {
				if err := sysconfig.UpdateConfig(tx, key, value, 0); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			logger.Error("保存全盘备份设置失败: %v", err)
			response.ErrorInternal(c, "保存全盘备份设置失败")
			return
		}
		audit.Log(db, c, "full_backup_settings_update", "backup", 0, fmt.Sprintf("自动=%v 间隔=%d小时 目录=%s WebDAV=%v", req.AutoEnabled, req.IntervalHours, dirValue, req.WebdavEnabled))
		response.Success(c, getFullBackupSettings(db))
		// 保存后立刻检查一次是否已到点（不用等下一个整点）。
		if req.AutoEnabled {
			triggerAutoFullBackupIfDue(db)
		}
	}
}

// ---------- 自动全盘备份调度 ----------

var fullBackupAutoRun int32

func latestFullBackupTime() (time.Time, bool) {
	entries, err := os.ReadDir(fullBackupsDir())
	if err != nil {
		return time.Time{}, false
	}
	var latest time.Time
	found := false
	for _, e := range entries {
		if e.IsDir() || !fullBackupNamePattern.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if !found || info.ModTime().After(latest) {
			latest = info.ModTime()
			found = true
		}
	}
	return latest, found
}

func fullBackupAutoDue(db *gorm.DB, now time.Time) bool {
	if !fullBackupAutoEnabled(db) {
		return false
	}
	last, ok := latestFullBackupTime()
	if !ok {
		return true
	}
	return now.Sub(last) >= time.Duration(fullBackupIntervalHours(db))*time.Hour
}

// runScheduledFullBackup 每小时调度的入口：只做轻量判断并起 goroutine。
// 不能在本调度任务里直接调 CreateFullBackup —— 它会 scheduler.Pause() 等所有
// 调度任务结束，而当前任务还没返回，会自己等自己死锁。
func runScheduledFullBackup() {
	db := fullBackupDB
	if db == nil {
		return
	}
	triggerAutoFullBackupIfDue(db)
}

func triggerAutoFullBackupIfDue(db *gorm.DB) {
	if db == nil || !fullBackupAutoEnabled(db) {
		return
	}
	if !atomic.CompareAndSwapInt32(&fullBackupAutoRun, 0, 1) {
		return
	}
	go func() {
		defer atomic.StoreInt32(&fullBackupAutoRun, 0)
		defer func() {
			if r := recover(); r != nil {
				logger.Error("定时全盘备份 panic: %v", r)
			}
		}()
		if !fullBackupAutoDue(db, time.Now()) {
			return
		}
		name, err := CreateFullBackup(db, "auto")
		if err != nil {
			logger.Error("定时全盘备份失败: %v", err)
			return
		}
		logger.Info("定时全盘备份完成: %s", name)
		if fullBackupWebdavReady(db) {
			if err := uploadFullBackupToWebdav(db, name); err != nil {
				logger.Error("定时全盘备份上传 WebDAV 失败 %s: %v", name, err)
			}
		}
	}()
}

// ---------- WebDAV ----------

type fullBackupWebdavConfig struct {
	URL      string
	Username string
	Password string
}

func loadFullBackupWebdavConfig(db *gorm.DB) fullBackupWebdavConfig {
	return fullBackupWebdavConfig{
		URL:      fullBackupConfigString(db, fullBackupWebdavURLKey),
		Username: fullBackupConfigString(db, fullBackupWebdavUserKey),
		Password: fullBackupConfigString(db, fullBackupWebdavPasswordKey),
	}
}

func newFullBackupWebdavClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Minute}
}

func newFullBackupWebdavRequest(method, target string, body io.Reader, cfg fullBackupWebdavConfig) (*http.Request, error) {
	req, err := http.NewRequestWithContext(context.Background(), method, target, body)
	if err != nil {
		return nil, err
	}
	if cfg.Username != "" || cfg.Password != "" {
		req.SetBasicAuth(cfg.Username, cfg.Password)
	}
	req.Header.Set("User-Agent", "techfunway-rental-fullbackup/1")
	return req, nil
}

func webdavBase(cfg fullBackupWebdavConfig) string {
	return strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
}

func webdavFileNameFromHref(href string) string {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return ""
	}
	p := strings.TrimRight(u.Path, "/")
	name := path.Base(p)
	if decoded, err := url.PathUnescape(name); err == nil {
		name = decoded
	}
	return name
}

// webdavEnsureDir 尝试创建远端目录；很多 WebDAV 对已存在目录返回 405，这里放行。
func webdavEnsureDir(client *http.Client, cfg fullBackupWebdavConfig) error {
	req, err := newFullBackupWebdavRequest("MKCOL", webdavBase(cfg), nil, cfg)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("连接 WebDAV 失败：%v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case 200, 201, 204, 405:
		return nil
	case 401, 403:
		return fmt.Errorf("WebDAV 认证失败（HTTP %d），请检查用户名或密码", resp.StatusCode)
	default:
		return fmt.Errorf("创建 WebDAV 目录失败（HTTP %d），请确认地址指向一个可写的目录", resp.StatusCode)
	}
}

const webdavPropfindBody = `<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getcontentlength/></d:prop></d:propfind>`

type webdavMultistatus struct {
	Responses []struct {
		Href string `xml:"href"`
	} `xml:"response"`
}

func webdavListFullBackups(client *http.Client, cfg fullBackupWebdavConfig) ([]string, error) {
	req, err := newFullBackupWebdavRequest("PROPFIND", webdavBase(cfg)+"/", strings.NewReader(webdavPropfindBody), cfg)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Depth", "1")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 WebDAV 失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 207 && resp.StatusCode != 200 {
		return nil, fmt.Errorf("读取 WebDAV 目录失败（HTTP %d）", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var ms webdavMultistatus
	if err := xml.Unmarshal(body, &ms); err != nil {
		return nil, fmt.Errorf("解析 WebDAV 目录列表失败：%v", err)
	}
	names := make([]string, 0)
	seen := map[string]bool{}
	for _, r := range ms.Responses {
		name := webdavFileNameFromHref(r.Href)
		if fullBackupNamePattern.MatchString(name) && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return names, nil
}

func webdavDeleteFile(client *http.Client, cfg fullBackupWebdavConfig, name string) error {
	req, err := newFullBackupWebdavRequest("DELETE", webdavBase(cfg)+"/"+url.PathEscape(name), nil, cfg)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == 200 || resp.StatusCode == 204 || resp.StatusCode == 404 {
		return nil
	}
	return fmt.Errorf("删除远端旧备份 %s 失败（HTTP %d）", name, resp.StatusCode)
}

// pruneRemoteFullBackups 远端只保留最近 keep 份全盘备份（按文件名时间倒序）。
func pruneRemoteFullBackups(client *http.Client, cfg fullBackupWebdavConfig, keep int) error {
	if keep <= 0 {
		return nil
	}
	names, err := webdavListFullBackups(client, cfg)
	if err != nil {
		return err
	}
	if len(names) <= keep {
		return nil
	}
	var firstErr error
	for _, name := range names[keep:] {
		if err := webdavDeleteFile(client, cfg, name); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// uploadFullBackupToWebdav 把本地某份全盘备份 PUT 到 WebDAV，并按保留份数清理远端旧档。
func uploadFullBackupToWebdav(db *gorm.DB, name string) error {
	if !fullBackupNamePattern.MatchString(name) {
		return fmt.Errorf("无效的全盘备份文件名")
	}
	cfg := loadFullBackupWebdavConfig(db)
	if strings.TrimSpace(cfg.URL) == "" {
		return fmt.Errorf("未配置 WebDAV 地址")
	}
	local := filepath.Join(fullBackupsDir(), name)
	f, err := os.Open(local)
	if err != nil {
		return fmt.Errorf("打开本地全盘备份失败：%v", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	client := newFullBackupWebdavClient()
	if err := webdavEnsureDir(client, cfg); err != nil {
		return err
	}
	target := webdavBase(cfg) + "/" + url.PathEscape(name)
	req, err := newFullBackupWebdavRequest("PUT", target, f, cfg)
	if err != nil {
		return err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", "application/zip")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("上传 WebDAV 失败：%v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != 200 && resp.StatusCode != 201 && resp.StatusCode != 204 {
		return fmt.Errorf("上传 WebDAV 失败（HTTP %d）", resp.StatusCode)
	}
	if err := pruneRemoteFullBackups(client, cfg, fullBackupKeepCount(db)); err != nil {
		logger.Warn("清理 WebDAV 旧全盘备份失败: %v", err)
	}
	logger.Info("全盘备份已上传 WebDAV: %s", name)
	return nil
}

func handleUploadFullBackupWebdav(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		if !fullBackupNamePattern.MatchString(name) {
			response.ErrorBadRequest(c, "无效的全盘备份文件名")
			return
		}
		if _, err := os.Stat(filepath.Join(fullBackupsDir(), name)); err != nil {
			response.ErrorNotFound(c, "全盘备份不存在")
			return
		}
		if !fullBackupWebdavReady(db) {
			response.ErrorBadRequest(c, "尚未启用 WebDAV 上传，请先在备份设置里配置")
			return
		}
		if err := uploadFullBackupToWebdav(db, name); err != nil {
			logger.Error("手动上传全盘备份到 WebDAV 失败 %s: %v", name, err)
			response.ErrorInternal(c, "上传 WebDAV 失败："+err.Error())
			return
		}
		audit.Log(db, c, "full_backup_webdav_upload", "backup", 0, name)
		response.Success(c, gin.H{"ok": true})
	}
}

func handleTestFullBackupWebdav(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			WebdavURL      string `json:"webdav_url"`
			WebdavUser     string `json:"webdav_user"`
			WebdavPassword string `json:"webdav_password"`
		}
		_ = c.ShouldBindJSON(&req)
		saved := loadFullBackupWebdavConfig(db)
		cfg := fullBackupWebdavConfig{URL: strings.TrimSpace(req.WebdavURL), Username: strings.TrimSpace(req.WebdavUser), Password: req.WebdavPassword}
		if cfg.URL == "" {
			cfg.URL = saved.URL
		}
		if cfg.Username == "" {
			cfg.Username = saved.Username
		}
		if cfg.Password == "" {
			cfg.Password = saved.Password
		}
		if cfg.URL == "" {
			response.ErrorBadRequest(c, "请先填写 WebDAV 地址")
			return
		}
		u, err := url.Parse(cfg.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			response.ErrorBadRequest(c, "WebDAV 地址需是 http:// 或 https:// 开头的完整地址")
			return
		}
		client := newFullBackupWebdavClient()
		if err := webdavEnsureDir(client, cfg); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		if _, err := webdavListFullBackups(client, cfg); err != nil {
			response.ErrorBadRequest(c, err.Error())
			return
		}
		response.Success(c, gin.H{"ok": true, "message": "WebDAV 连接成功，目录可读可写"})
	}
}
