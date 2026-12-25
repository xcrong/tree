//go:build !windows

package updater

import "syscall"

// restartSysProcAttr 只让后台交接自成 session（父进程退出不送 SIGHUP）；
// 前台交接不脱离当前会话/终端，否则更新后新进程变孤儿、终端 Ctrl-C 收不到。
func restartSysProcAttr(detach bool) *syscall.SysProcAttr {
	if !detach {
		return nil
	}
	return &syscall.SysProcAttr{Setsid: true}
}
