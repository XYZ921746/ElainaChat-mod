package pccmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 子进程模式：测试二进制被当作命令的子进程启动时，等 2 秒后写标记文件。
// 用自身可执行文件而不是 powershell -EncodedCommand / Start-Process -WindowStyle Hidden：
// 后两者是恶意软件的典型特征，火绒会对每次 go test 弹行为告警。
func TestMain(m *testing.M) {
	if marker := os.Getenv("PCCMD_TEST_CHILD_MARKER"); marker != "" {
		time.Sleep(2 * time.Second)
		_ = os.WriteFile(marker, []byte("x"), 0o600)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestPccmdChild(t *testing.T) {}

// 取消必须连带子进程：只杀 shell 时，子进程会继续跑并在 2 秒后写出标记文件。
// 取消时刻故意放在子进程已经启动之后（1.2 秒），这样杀不到时用例必红。
func TestRunContextCancelKillsChildren(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker.txt")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("取不到测试可执行文件：%v", err)
	}
	t.Setenv("PCCMD_TEST_CHILD_MARKER", marker)
	ctx, cancel := context.WithCancel(context.Background())
	var shell, command string
	if runtime.GOOS == "windows" {
		shell = "powershell"
		command = fmt.Sprintf("& '%s' -test.run=TestPccmdChild", strings.ReplaceAll(exe, "'", "''"))
	} else {
		shell = "sh"
		command = fmt.Sprintf("%q -test.run=TestPccmdChild", exe)
	}
	go func() {
		time.Sleep(1200 * time.Millisecond)
		cancel()
	}()
	result := RunContext(ctx, command, shell, dir, 30*time.Second)
	if !result.Canceled {
		t.Fatalf("应判定为取消：%+v", result)
	}
	time.Sleep(3500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("取消后子进程仍然写出了标记文件：%s", marker)
	}
}
