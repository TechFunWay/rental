package rental

// full_backup_settings_test.go — issue #17：全盘备份自动调度、自定义目录与 WebDAV。

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"smallgo/server/config"
	"smallgo/server/sysconfig"
)

func TestFullBackupCustomDirectoryAndAutoDue(t *testing.T) {
	db, dir := setupFullBackupTestEnv(t)
	oldDB := fullBackupDB
	fullBackupDB = db
	t.Cleanup(func() { fullBackupDB = oldDB })
	seedFullBackupFixture(t, db)

	custom := filepath.Join(dir, "external-backup")
	if err := validateFullBackupDestination(custom); err != nil {
		t.Fatalf("合法目录不该被拒: %v", err)
	}
	if err := sysconfig.UpdateConfig(db, fullBackupDirKey, custom, 0); err != nil {
		t.Fatal(err)
	}
	if got := fullBackupsDir(); got != custom {
		t.Fatalf("自定义备份目录未生效: got %q want %q", got, custom)
	}
	name, err := CreateFullBackup(db, "manual")
	if err != nil {
		t.Fatalf("自定义目录下创建全盘备份失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(custom, name)); err != nil {
		t.Errorf("备份没写到自定义目录: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "full-backups", name)); err == nil {
		t.Errorf("备份不应再写到默认目录")
	}
	// 备份目录不能在会被打包的目录树里（避免自己把自己打进下一份备份）。
	if err := validateFullBackupDestination(filepath.Join(attachmentsDir(), "nested-backup")); err == nil {
		t.Errorf("位于附件目录内的备份目录应被拒绝")
	}
	// 自动调度到期判断：默认关闭，刚备份完不立即再备，间隔到了才备。
	if fullBackupAutoDue(db, time.Now()) {
		t.Errorf("默认关闭时不该到期")
	}
	if err := sysconfig.UpdateConfig(db, fullBackupAutoEnabledKey, "true", 0); err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.UpdateConfig(db, fullBackupIntervalHoursKey, "24", 0); err != nil {
		t.Fatal(err)
	}
	if fullBackupAutoDue(db, time.Now()) {
		t.Errorf("刚备份完不该立刻再备")
	}
	if !fullBackupAutoDue(db, time.Now().Add(25*time.Hour)) {
		t.Errorf("超过 24 小时后应判定到期")
	}
	settings := getFullBackupSettings(db)
	if !settings.AutoEnabled || settings.IntervalHours != 24 || settings.Dir != custom {
		t.Errorf("设置回显不一致: %#v", settings)
	}
}

// fakeWebdav 一个最小可用的 WebDAV：MKCOL / PUT / PROPFIND(Depth 1) / DELETE。
type fakeWebdav struct {
	mu       sync.Mutex
	files    map[string][]byte
	dir      string
	user     string
	pass     string
	dirCalls int
}

func (f *fakeWebdav) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.user != "" {
		u, p, ok := r.BasicAuth()
		if !ok || u != f.user || p != f.pass {
			w.Header().Set("WWW-Authenticate", `Basic realm="dav"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	if r.Method == http.MethodGet {
		http.NotFound(w, r)
		return
	}
	p := strings.TrimRight(r.URL.Path, "/")
	if r.Method == "MKCOL" {
		f.dirCalls++
		if p != strings.TrimRight(f.dir, "/") {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusCreated)
		return
	}
	prefix := strings.TrimRight(f.dir, "/") + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, prefix)
	switch r.Method {
	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.files[name] = body
		w.WriteHeader(http.StatusCreated)
	case http.MethodDelete:
		delete(f.files, name)
		w.WriteHeader(http.StatusNoContent)
	case "PROPFIND":
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(207)
		fmt.Fprint(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
		for n := range f.files {
			fmt.Fprintf(w, `<d:response><d:href>%s/%s</d:href></d:response>`, strings.TrimRight(f.dir, "/"), url.PathEscape(n))
		}
		fmt.Fprint(w, `</d:multistatus>`)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func TestFullBackupWebDavUploadAndPrune(t *testing.T) {
	db, dir := setupFullBackupTestEnv(t)
	oldDB := fullBackupDB
	fullBackupDB = db
	t.Cleanup(func() { fullBackupDB = oldDB })
	seedFullBackupFixture(t, db)

	fake := &fakeWebdav{files: map[string][]byte{}, dir: "/dav/backup", user: "davuser", pass: "davpass"}
	fake.files["fullbackup_20260101_000000.zip"] = []byte("old1")
	fake.files["fullbackup_20260102_000000.zip"] = []byte("old2")
	fake.files["fullbackup_20260103_000000.zip"] = []byte("old3")
	srv := httptest.NewServer(fake)
	defer srv.Close()

	if err := sysconfig.UpdateConfig(db, fullBackupWebdavEnabledKey, "true", 0); err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.UpdateConfig(db, fullBackupWebdavURLKey, srv.URL+"/dav/backup", 0); err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.UpdateConfig(db, fullBackupWebdavUserKey, "davuser", 0); err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.UpdateConfig(db, fullBackupWebdavPasswordKey, "davpass", 0); err != nil {
		t.Fatal(err)
	}
	if err := sysconfig.UpdateConfig(db, "backup_keep_count", "2", 0); err != nil {
		t.Fatal(err)
	}

	name, err := CreateFullBackup(db, "manual")
	if err != nil {
		t.Fatalf("创建全盘备份失败: %v", err)
	}
	if err := uploadFullBackupToWebdav(db, name); err != nil {
		t.Fatalf("上传 WebDAV 失败: %v", err)
	}
	localBytes, err := os.ReadFile(filepath.Join(dir, "full-backups", name))
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	got, ok := fake.files[name]
	if !ok || string(got) != string(localBytes) {
		t.Errorf("WebDAV 上的文件内容与本地不一致 (ok=%v, len=%d)", ok, len(got))
	}
	if len(fake.files) != 2 {
		t.Errorf("远端保留份数应为 2，实得 %d: %v", len(fake.files), keysOf(fake.files))
	}
	if _, ok := fake.files[name]; !ok {
		t.Errorf("最新上传的备份不应被清理")
	}
	if fake.dirCalls == 0 {
		t.Errorf("上传前应先尝试 MKCOL 目录")
	}
	if settings := getFullBackupSettings(db); !settings.WebdavPasswordSet || settings.WebdavPasswordSet == false {
		t.Errorf("应标记密码已设置")
	}
}

func keysOf[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

func TestFullBackupSettingsAPI(t *testing.T) {
	env := setupEnv(t)
	oldData := config.C.DataDir
	config.C.DataDir = t.TempDir()
	t.Cleanup(func() { config.C.DataDir = oldData })
	custom := filepath.Join(config.C.DataDir, "my-backups")
	w := env.do(http.MethodPut, "/api/rental/backups/full/settings", map[string]interface{}{
		"auto_enabled": false, "interval_hours": 12, "dir": custom,
		"webdav_enabled": true, "webdav_url": "https://dav.example.com/rental", "webdav_user": "u",
		"webdav_password": "secret-password",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("保存全盘备份设置 %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if data["dir"] != custom || num(data["interval_hours"]) != 12 || data["webdav_password_set"] != true {
		t.Errorf("设置回显不对: %v", data)
	}
	if strings.Contains(w.Body.String(), "secret-password") {
		t.Errorf("接口响应不能回显 WebDAV 密码")
	}
	w = env.do(http.MethodGet, "/api/rental/backups/full/settings", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), custom) {
		t.Errorf("读取设置失败 %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPut, "/api/rental/backups/full/settings", map[string]interface{}{
		"interval_hours": 0, "dir": custom,
	})
	if w.Code != http.StatusBadRequest {
		t.Errorf("非法间隔应 400，实得 %d", w.Code)
	}
	w = env.do(http.MethodPut, "/api/rental/backups/full/settings", map[string]interface{}{
		"interval_hours": 24, "dir": filepath.Join(config.C.DataDir, "attachments", "nested"),
	})
	if w.Code != http.StatusBadRequest {
		t.Errorf("备份目录嵌在附件目录里应 400，实得 %d %s", w.Code, w.Body.String())
	}
}
