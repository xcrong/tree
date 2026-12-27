package updater

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
)

// startProbeTimeout 限制交接前 --version 自检的等待：卡死也算自检失败，保活当前进程。
const startProbeTimeout = 8 * time.Second

// RestartHandover 是 CLI 裸二进制交接重启的宿主上下文（桌面壳走 Strategy.Restart）：
// Env 追加到新实例（后台带 TA_DAEMON=1、交接哨兵）；Stdio 非 nil 时新实例
// stdout/stderr 指向它（后台追加 ta.log，0600），nil 表示继承当前终端；
// Detach 只决定 Windows 是否脱离控制台，unix 恒自成 session；
// Preflight 是宿主注入的无副作用配置/环境自检（不打开状态库，旧进程持锁）。
type RestartHandover struct {
	Env       []string
	Stdio     io.Writer
	Detach    bool
	Preflight func() error
}

// probeTargetBinary 对新二进制做无副作用轻量自检：跑 --version 验可执行、动态库完整、
// 版本命令可正常返回；不加载状态库也不碰端口，不会与仍持锁的旧进程冲突。
func probeTargetBinary(exe string) error {
	ctx, cancel := context.WithTimeout(context.Background(), startProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "--version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("新二进制 %s --version 自检失败: %w（输出：%s）", exe, err,
			logging.Trunc(strings.TrimSpace(string(out)), 200))
	}
	if strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]) == "" {
		return fmt.Errorf("新二进制 %s --version 无版本输出", exe)
	}
	return nil
}

// doRestart 三端统一的交接重启：spawn 脱离子进程跑新二进制，成功才由宿主退出回调
// 释放端口并清 pidfile；失败返回 false，由调用方 abortPrepare 让当前进程存活续跑。
// 为什么不用 syscall.Exec：Windows 没有原地换镜像，统一 spawn 才能让三端行为一致。
func (u *Updater) doRestart(exe string) bool {
	h := RestartHandover{}
	if u.handover != nil {
		h = u.handover()
	}
	// 交接前自检：新实例起不来时旧进程绝不能先退出，否则服务停摆且失败原因丢失。
	if err := probeTargetBinary(exe); err != nil {
		slog.Error("交接重启自检失败，保持当前进程存活", "exe", exe, "err", err)
		u.reportStartFailure(err.Error())
		return false
	}
	if h.Preflight != nil {
		if err := h.Preflight(); err != nil {
			reason := fmt.Sprintf("交接重启配置自检失败: %v", err)
			slog.Error("交接重启自检失败，保持当前进程存活", "check", "config", "err", err)
			u.reportStartFailure(reason)
			return false
		}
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
		reason := fmt.Sprintf("交接重启拉起新实例失败: %v", err)
		slog.Error("交接重启拉起新实例失败，保持当前进程存活", "exe", exe, "err", err)
		u.reportStartFailure(reason)
		return false
	}
	_ = cmd.Process.Release()
	// 成功才释放端口并退出：finish 里先 svc.Shutdown 关监听，再按 pid+token 归属删 pidfile。
	u.quitApp()
	return true
}
