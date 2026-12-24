//go:build windows

package pccmd

import (
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	createNewProcessGroup = 0x00000200
	createSuspended       = 0x00000004
	createNoWindow        = 0x08000000
)

// processTree 用 Windows Job Object 收拢整棵进程树：taskkill /T 在父进程先退出时
// 会漏掉已被重新挂接的孙进程，Job 终止是原子的，也不依赖父子关系仍然存在。
type processTree struct {
	job      windows.Handle
	attached bool
}

func newProcessTree() *processTree {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return &processTree{}
	}
	return &processTree{job: job}
}

// prepare 让命令以挂起态启动；attach 会先把它放进 Job 再恢复执行，避免启动瞬间派生的子进程漏网。
// 用 CREATE_NO_WINDOW 而不是 HideWindow：两者都不弹控制台，但 SW_HIDE 启动 PowerShell
// 会被火绒的行为防护当成隐藏窗口可疑进程弹窗。
func (t *processTree) prepare(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNewProcessGroup | createSuspended | createNoWindow
}

func (t *processTree) attach(pid int) {
	if t.job != 0 {
		handle, err := windows.OpenProcess(windows.PROCESS_ALL_ACCESS, false, uint32(pid))
		if err == nil {
			assignErr := windows.AssignProcessToJobObject(t.job, handle)
			_ = windows.CloseHandle(handle)
			t.attached = assignErr == nil
		}
	}
	if !resumeProcess(uint32(pid)) {
		killPID(pid)
	}
}

func (t *processTree) kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if t.attached && t.job != 0 {
		if err := windows.TerminateJobObject(t.job, 1); err == nil {
			return
		}
	}
	killPID(cmd.Process.Pid)
	_ = cmd.Process.Kill()
}

func (t *processTree) close() {
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
}

func killPID(pid int) {
	if pid <= 0 {
		return
	}
	killer := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	_ = killer.Run()
}

var procNtResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

func resumeProcess(pid uint32) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_SUSPEND_RESUME, false, pid)
	if err != nil {
		handle, err = windows.OpenProcess(windows.PROCESS_ALL_ACCESS, false, pid)
	}
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	status, _, _ := procNtResumeProcess.Call(uintptr(handle))
	return status == 0
}
