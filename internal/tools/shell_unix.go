//go:build unix

package tools

import (
	"os/exec"
	"syscall"
	"time"
)

// execWaitDelay 是进程退出后等管道关闭的兜底：后台子孙拖住管道时
// CombinedOutput 仍能在该延迟后返回，不再永久卡死。
const execWaitDelay = 5 * time.Second

// configureCmd 把子进程放进新进程组，取消/超时时杀整组，防 `&` 后台
// 子孙拖住管道致 CombinedOutput 永久阻塞（本次卡死的根因）。
func configureCmd(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.WaitDelay = execWaitDelay
	c.Cancel = func() error {
		if c.Process != nil {
			return syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
}

// cleanupGroup 跑完顺手清理同组残留后台（exec 内不养 daemon，长驻走终端）。
func cleanupGroup(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}
