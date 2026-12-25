//go:build !windows

package updater

import (
	"log/slog"
	"os"
	"syscall"
)

// doRestart 原地重启（unix）：syscall.Exec 换掉当前进程，监听端口不闪断感知最小。
func doRestart(exe string) {
	slog.Info("在线更新完成，原地重启", "exe", exe)
	if err := syscall.Exec(exe, os.Args, os.Environ()); err != nil {
		slog.Error("原地重启失败，请手动拉起", "exe", exe, "err", err)
	}
}
