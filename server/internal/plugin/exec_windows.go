//go:build windows

package plugin

import (
	"os/exec"
	"syscall"
)

// hideWindow 让插件命令不弹控制台窗口：宿主可能以无窗口方式启动，
// 插件每执行一条命令闪一次黑框既干扰也暴露"后台在跑什么"。
// 用 CREATE_NO_WINDOW 而不是 HideWindow：SW_HIDE 启动进程会被火绒的行为防护当成可疑行为。
func hideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x08000000
}
