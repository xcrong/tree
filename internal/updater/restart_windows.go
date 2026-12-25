//go:build windows

package updater

import (
	"log/slog"
	"os"
)

// doRestart 重启桩（windows）：exec 替换不可移植，直接退出靠手动拉起。
func doRestart(exe string) {
	slog.Info("在线更新完成，退出靠手动拉起（windows 无原地 exec）", "exe", exe)
	os.Exit(0)
}
