package config

import (
	"os"
	"path/filepath"
	"testing"
)

// 服务模式没有 web/index.html：不能走桌面那套「向上找静态根」，否则 APK 里直接启动失败。
func TestLoadServiceMode(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ELAINA_SERVICE_MODE", "1")
	t.Setenv("ELAINA_APP_ROOT", dir)
	t.Setenv("DATA_DIR", filepath.Join(dir, "elaina-data"))
	t.Setenv("ELAINA_PORT_FILE", filepath.Join(dir, "port"))
	t.Setenv("ELAINA_PLUGIN_STATE_FILE", filepath.Join(dir, "store.json"))
	t.Setenv("PORT", "")

	cfg, err := Load(nil)
	if err != nil {
		t.Fatalf("服务模式启动失败：%v", err)
	}
	if !cfg.ServiceMode || cfg.Host != "127.0.0.1" || cfg.Port != 0 {
		t.Errorf("服务模式默认值不对：%+v", cfg)
	}
	if cfg.Edition != "android" {
		t.Errorf("服务模式发行形态应为 android：%q", cfg.Edition)
	}
	if cfg.PortFile == "" || cfg.PluginStateFile == "" {
		t.Errorf("端口文件 / 插件状态文件没有从环境变量读入")
	}
}

// 版本来源顺序：APP_VERSION → 编进二进制的 BuildVersion → package.json → dev。
// 容器 / 单文件分发里没有 package.json，没有注入就无法报出自己的版本。
func TestResolveVersionSources(t *testing.T) {
	dir := t.TempDir()

	// 1) 什么都没有：回 dev。回 0.0.0 会被版本比较当成「比任何发布都旧」，每次检查都提示更新。
	orig := BuildVersion
	BuildVersion = ""
	t.Setenv("APP_VERSION", "")
	if got := resolveVersion(dir); got != "dev" {
		t.Fatalf("无任何版本来源时应回 dev，实际 %q", got)
	}

	// 2) 编进二进制的版本优先于 package.json。
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"version":"1.2.3"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	BuildVersion = "9.9.9"
	if got := resolveVersion(dir); got != "9.9.9" {
		t.Fatalf("应优先用注入的 BuildVersion，实际 %q", got)
	}

	// 3) APP_VERSION 优先于注入值（桌面壳用它覆盖）。
	t.Setenv("APP_VERSION", "7.7.7")
	if got := resolveVersion(dir); got != "7.7.7" {
		t.Fatalf("APP_VERSION 应最优先，实际 %q", got)
	}

	// 4) 没注入时读 package.json（源码直跑）。
	t.Setenv("APP_VERSION", "")
	BuildVersion = ""
	if got := resolveVersion(dir); got != "1.2.3" {
		t.Fatalf("应读 package.json 的 version，实际 %q", got)
	}

	BuildVersion = orig
}
