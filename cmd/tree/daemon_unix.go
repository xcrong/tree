//go:build !windows

package main

import (
	"errors"
	"syscall"
)

// daemonSysProcAttr 让后台进程自成 session，脱离父终端（父进程退出不送 SIGHUP）。
func daemonSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	return true
}
