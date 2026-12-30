// Package main 是 MyGo 桌面壳的配置与路径解析。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type shellConfig struct {
	AppName   string `json:"appName"`
	Entry     string `json:"entry"`
	Port      int    `json:"port"`
	PortSpan  int    `json:"portSpan"`
	ProbePath string `json:"probePath"`
	Icon      string `json:"icon"`
}

type shellPaths struct {
	baseDir string
	appDir  string
	config  shellConfig
}

// loadPaths 读 exe 同目录的 shell.json（macOS app bundle 里再找 ../Resources）；
// 找不到时返回可读错误，由 main 在终端说明，不拉起任何服务。
func loadPaths() (shellPaths, error) {
	exe, err := os.Executable()
	if err != nil {
		return shellPaths{}, fmt.Errorf("无法定位可执行文件：%w", err)
	}
	exeDir := filepath.Dir(exe)
	candidates := []string{exeDir}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, filepath.Join(exeDir, "..", "Resources"))
	}
	for _, dir := range candidates {
		cfgFile := filepath.Join(dir, "shell.json")
		raw, err := os.ReadFile(cfgFile)
		if err != nil {
			continue
		}
		var cfg shellConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return shellPaths{}, fmt.Errorf("shell.json 格式错误：%w", err)
		}
		cfg = withDefaults(cfg)
		abs, _ := filepath.Abs(dir)
		return shellPaths{
			baseDir: abs,
			appDir:  filepath.Join(abs, "app"),
			config:  cfg,
		}, nil
	}
	return shellPaths{}, fmt.Errorf("找不到 shell.json（应放在可执行文件同目录）")
}

func withDefaults(cfg shellConfig) shellConfig {
	if strings.TrimSpace(cfg.AppName) == "" {
		cfg.AppName = "ElainaChat"
	}
	if strings.TrimSpace(cfg.Entry) == "" {
		cfg.Entry = "server/elaina-server"
		if runtime.GOOS == "windows" {
			cfg.Entry += ".exe"
		}
	}
	if cfg.Port <= 0 {
		cfg.Port = 3999
	}
	if strings.TrimSpace(cfg.ProbePath) == "" {
		cfg.ProbePath = "/api/server-info"
	}
	if !strings.HasPrefix(cfg.ProbePath, "/") {
		cfg.ProbePath = "/" + cfg.ProbePath
	}
	if strings.TrimSpace(cfg.Icon) == "" {
		cfg.Icon = "app.ico"
	}
	return cfg
}
