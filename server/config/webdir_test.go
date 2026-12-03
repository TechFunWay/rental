package config

import (
	"os"
	"path/filepath"
	"testing"
)

// writeWebDir 造一个「像发行包」的前端目录：index.html + assets/。
func writeWebDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
}

// TestResolveWebDirPrefersCurrentDir 源码构建 / make dev 的布局：前端就在当前目录，
// 探测必须保持原行为（不能因为多了 www/ 候选就跑到别处去）。
func TestResolveWebDirPrefersCurrentDir(t *testing.T) {
	chdirTemp(t)
	writeWebDir(t, ".")
	if got := resolveWebDir("./"); got != "./" {
		t.Errorf("resolveWebDir = %q, want ./", got)
	}
}

// TestResolveWebDirFallsBackToWWW 发行压缩包的布局（2026-12-02 Windows 反馈）：
// 可执行文件旁边只有 www/，没有 index.html。以前这里直接 404，现在必须自动认到 www。
func TestResolveWebDirFallsBackToWWW(t *testing.T) {
	chdirTemp(t)
	writeWebDir(t, "www")
	if got := resolveWebDir("./"); got != "./www" {
		t.Errorf("resolveWebDir = %q, want ./www", got)
	}
}

// TestResolveWebDirFallsBackToFnOSAndDocker 飞牛（ui/）与 Docker（static/dist/）的布局。
func TestResolveWebDirFallsBackToFnOSAndDocker(t *testing.T) {
	chdirTemp(t)
	writeWebDir(t, "ui")
	if got := resolveWebDir("./"); got != "./ui" {
		t.Errorf("resolveWebDir(ui) = %q, want ./ui", got)
	}

	chdirTemp(t)
	writeWebDir(t, "static/dist")
	if got := resolveWebDir("./"); got != "./static/dist" {
		t.Errorf("resolveWebDir(docker) = %q, want ./static/dist", got)
	}
}

// TestResolveWebDirKeepsPreferredWhenNothingFound 一个候选都没有时保持调用方给的值，
// 由 server 启动告警明确指出问题（不能悄悄换成一个不存在的目录）。
func TestResolveWebDirKeepsPreferredWhenNothingFound(t *testing.T) {
	chdirTemp(t)
	if got := resolveWebDir("./"); got != "./" {
		t.Errorf("resolveWebDir = %q, want ./ (unchanged)", got)
	}
}

// TestWebDirReady 判定口径：index.html 与 assets/ 缺一不可。
func TestWebDirReady(t *testing.T) {
	chdirTemp(t)
	if WebDirReady("./www") {
		t.Errorf("不存在的目录应判定为不可用")
	}
	if err := os.MkdirAll("only-html", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("only-html", "index.html"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if WebDirReady("only-html") {
		t.Errorf("缺 assets/ 应判定为不可用")
	}
	writeWebDir(t, "www")
	if !WebDirReady("www") {
		t.Errorf("完整目录应判定为可用")
	}
	if WebDirReady("") {
		t.Errorf("空目录名应判定为不可用")
	}
}

// chdirTemp 切到临时目录并在用例结束后切回，保证探测只看到本用例造的文件。
func chdirTemp(t *testing.T) {
	t.Helper()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := t.TempDir()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
}