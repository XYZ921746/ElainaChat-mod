package pccmd

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDetectInteractiveBlocks(t *testing.T) {
	cases := []struct {
		command string
		want    string
	}{
		{"vim README.md", "编辑器"},
		{`sudo -u bob nano /etc/hosts`, "编辑器"},
		{"less big.log", "分页器"},
		{"python", "解释器"},
		{"python -i", "解释器"},
		{"node", "解释器"},
		{"ssh example.com", "ssh"},
		{"mysql -u root -p", "交互终端"},
		{"redis-cli", "交互终端"},
		{"sqlite3 app.db", "交互终端"},
		{"git commit", "git commit"},
		{"set /p name=Name?", "set /p"},
		{"pause", "pause"},
		{"read -p prompt", "标准输入"},
		{"cmd", "交互 shell"},
		{"powershell", "交互 shell"},
	}
	for _, tc := range cases {
		reason := DetectInteractive(tc.command)
		if reason == "" {
			t.Errorf("%q 应判定为交互命令，实际放行", tc.command)
			continue
		}
		if !strings.Contains(strings.ToLower(reason), strings.ToLower(tc.want)) {
			t.Errorf("%q 的原因应包含 %q，实际 %q", tc.command, tc.want, reason)
		}
	}
}

func TestDetectInteractiveAllowsNonInteractive(t *testing.T) {
	cases := []string{
		"echo vim",
		"npm run build",
		"git status",
		`git commit -m "msg"`,
		`git commit -am "msg"`,
		`python -c "print(1)"`,
		"python script.py",
		"node --version",
		"vim --version",
		`mysql -e "select 1"`,
		`psql -c "select 1"`,
		"ssh -o BatchMode=yes host uptime",
		"redis-cli get key",
		`sqlite3 app.db "select 1"`,
		"cmd /c dir",
		"powershell -Command dir",
		"set PATH=C:\\bin",
	}
	for _, command := range cases {
		if reason := DetectInteractive(command); reason != "" {
			t.Errorf("%q 不应判定为交互命令，实际：%s", command, reason)
		}
	}
	if reason := DetectInteractive("time -p vim file.txt"); reason == "" {
		t.Errorf("包装器后的 vim 仍应判定为交互命令")
	}
}

func TestRunBlocksInteractiveBeforeSpawn(t *testing.T) {
	result := Run("vim file.txt", "sh", "", time.Second)
	if !result.Blocked || result.OK {
		t.Fatalf("交互命令应在启动前被拦下：%+v", result)
	}
	if text := FormatResult(result); !strings.Contains(text, "交互") {
		t.Fatalf("格式化结果应说明需要交互输入：%s", text)
	}
}

func TestRunContextCanceled(t *testing.T) {
	shell, sleepCommand := "sh", "sleep 30"
	if runtime.GOOS == "windows" {
		shell, sleepCommand = "powershell", "Start-Sleep -Seconds 30"
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	result := RunContext(ctx, sleepCommand, shell, "", 30*time.Second)
	if !result.Canceled {
		t.Fatalf("应判定为取消：%+v", result)
	}
	if result.TimedOut {
		t.Fatalf("取消不应报成超时：%+v", result)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Fatalf("取消后应明显早于 30 秒超时返回，实际用了 %s", elapsed)
	}
	if text := FormatResult(result); !strings.Contains(text, "取消") {
		t.Fatalf("格式化结果应说明已取消：%s", text)
	}
}
