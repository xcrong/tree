package updater

import (
	"io"
	"log/slog"
	"os"
	"os/exec"
)

// RestartHandover 是 CLI 裸二进制交接重启的宿主上下文（桌面壳走 Strategy.Restart）：
// Env 追加到新实例（后台带 TA_DAEMON=1、交接哨兵）；Stdio 非 nil 时新实例
// stdout/stderr 指向它（后台追加 ta.log，0600），nil 表示继承当前终端；
// Detach 只决定 Windows 是否脱离控制台，unix 恒自成 session。
type RestartHandover struct {
	Env    []string
	Stdio  io.Writer
	Detach bool
}

// doRestart 三端统一的交接重启：spawn 脱离子进程跑新二进制，成功才由宿主退出回调
// 释放端口并清 pidfile；失败返回 false，由调用方 abortPrepare 让当前进程存活续跑。
// 为什么不用 syscall.Exec：Windows 没有原地换镜像，统一 spawn 才能让三端行为一致。
func (u *Updater) doRestart(exe string) bool {
	h := RestartHandover{}
	if u.handover != nil {
		h = u.handover()
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = append(os.Environ(), h.Env...)
	cmd.SysProcAttr = restartSysProcAttr(h.Detach)
	if h.Stdio != nil {
		cmd.Stdin = nil
		cmd.Stdout = h.Stdio
		cmd.Stderr = h.Stdio
	} else {
		// 前台交接：显式继承当前终端；exec.Cmd 的 Stdout/Stderr 留 nil 会接 /dev/null，
		// 更新后前台日志就静默丢了。
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
	}
	slog.Info("在线更新完成，交接重启", "exe", exe, "detach", h.Detach)
	if err := cmd.Start(); err != nil {
		slog.Error("交接重启拉起新实例失败，保持当前进程存活", "exe", exe, "err", err)
		return false
	}
	_ = cmd.Process.Release()
	// 成功才释放端口并退出：finish 里先 svc.Shutdown 关监听，再按 pid+token 归属删 pidfile。
	u.quitApp()
	return true
}
