//go:build windows

package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 8.3 短名与 dataDir 字符串前缀不相干（ZSHORT~1 ≠ 长目录名），却指向同一个目录 ——
// 写入目标在创建前不存在、RealPath 打不开文件本身，边界必须靠「最深现存祖先」的解析兜住。
// 卷禁用 8.3 名生成时（GetShortPathNameW 拿不到短名）跳过，不判红。
func TestCheckMutableBlocksShortNameDataDir(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("8.3 短名只在 Windows 上存在")
	}
	appRoot := t.TempDir()
	dataDir := filepath.Join(appRoot, "long-directory-name-for-alias-data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dataDir, "config.json")
	if err := os.WriteFile(secret, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	short := shortPathName(t, dataDir)
	if short == "" || strings.EqualFold(short, dataDir) {
		t.Skip("该卷未启用 8.3 短名生成")
	}
	h := &Handler{appRoot: appRoot, dataDir: dataDir}
	// 已存在的受保护文件经短名读 / 写，都必须被拒。
	if err := h.CheckReadable(filepath.Join(short, "config.json")); err == nil {
		t.Error("经 8.3 短名读取 data/ 应被拒绝")
	}
	if err := h.CheckMutable(filepath.Join(short, "config.json")); err == nil {
		t.Error("经 8.3 短名覆盖 data/ 应被拒绝")
	}
	// 尚不存在的目标（写入发生在创建前）同样要被拒：这是当初字符串前缀比较漏掉的形态。
	if err := h.CheckMutable(filepath.Join(short, "config2.json")); err == nil {
		t.Error("经 8.3 短名向 data/ 新建文件应被拒绝")
	}
	if got, _ := os.ReadFile(secret); string(got) != "original" {
		t.Errorf("受保护文件被改写：%q", got)
	}
}

func shortPathName(t *testing.T, long string) string {
	t.Helper()
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	getShort := kernel32.NewProc("GetShortPathNameW")
	buf := make([]uint16, 1024)
	n, _, _ := getShort.Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(long))), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}
