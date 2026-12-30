//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// hideChildConsole 让服务端子进程不弹控制台窗口：壳本身是 windowsgui 子系统（没有控制台），
// 控制台子进程默认会自己新建一个黑窗，所以要在启动前带上 CREATE_NO_WINDOW。
func hideChildConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
