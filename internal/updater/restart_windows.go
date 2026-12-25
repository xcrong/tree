//go:build windows

package updater

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// restartSysProcAttr 仅后台交接脱离控制台并另建进程组；前台交接继承控制台。
func restartSysProcAttr(detach bool) *syscall.SysProcAttr {
	if !detach {
		return nil
	}
	return &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
}
