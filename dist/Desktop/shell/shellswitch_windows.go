//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	user32                     = syscall.NewLazyDLL("user32.dll")
	procRegisterWindowMessageW = user32.NewProc("RegisterWindowMessageW")
	procPostMessageW           = user32.NewProc("PostMessageW")
)

// wakeOtherShell 通知同机的旧 C# 壳把主窗口从托盘/最小化唤出：
// C# 壳的 Program.cs 在重复启动时向 HWND_BROADCAST 发同名的窗口消息，Form1.WndProc 收到即 ShowFromTray。
func wakeOtherShell() bool {
	name, err := syscall.UTF16PtrFromString("MiniBrowserShell_ShowWindow")
	if err != nil {
		return false
	}
	msg, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(name)))
	if msg == 0 {
		return false
	}
	const hwndBroadcast = 0xFFFF
	procPostMessageW.Call(hwndBroadcast, msg, 0, 0)
	return true
}
