//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// childGuard 用 kill-on-close 作业对象兜住服务端：壳被强杀或崩溃时，
// 句柄随进程关闭，Windows 内核连带终止服务进程，不留孤儿。
type childGuard struct {
	job windows.Handle
}

func newChildGuard() (*childGuard, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		h,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return &childGuard{job: h}, nil
}

func (g *childGuard) attach(pid int) error {
	if g == nil || g.job == 0 {
		return nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.AssignProcessToJobObject(g.job, h)
}

func (g *childGuard) close() {
	if g == nil || g.job == 0 {
		return
	}
	_ = windows.CloseHandle(g.job)
	g.job = 0
}
