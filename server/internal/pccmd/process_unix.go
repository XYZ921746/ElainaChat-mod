//go:build !windows

package pccmd

import (
	"os/exec"
	"syscall"
)

// processTree 用进程组收拢整棵进程树：取消时向整个组发信号，shell 派生的子进程一起结束。
type processTree struct{}

func newProcessTree() *processTree { return &processTree{} }

func (t *processTree) prepare(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func (t *processTree) attach(pid int) {}

func (t *processTree) kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

func (t *processTree) close() {}
