//go:build !windows

package main

// childGuard 在非 Windows 平台上是空实现：服务端在壳正常退出时由 stop 显式结束。
type childGuard struct{}

func newChildGuard() (*childGuard, error) { return &childGuard{}, nil }

func (g *childGuard) attach(pid int) error { return nil }

func (g *childGuard) close() {}
