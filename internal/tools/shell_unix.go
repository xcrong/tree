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

// SameBgProcess 校验 pid 仍是登记时的进程组组长（防 PID 复用误杀无关进程组）：
func SameBgProcess(pid, pgid int) bool {
	if pid <= 0 || pgid <= 0 || !pidAlive(pid) {
		return false
	}
	g, err := syscall.Getpgid(pid)
	return err == nil && g == pgid
}

// BgGroupAlive 判进程组是否仍有存活成员（组长已死、子孙存活时亦为真）：
func BgGroupAlive(pgid int) bool {
	if pgid <= 0 {
		return false
	}
	return syscall.Kill(-pgid, 0) == nil
}

// KillBgGroup 按登记 pgid 整组杀（pgid 缺省回退 pid；unix 下 pgid 即组长 pid）：
func KillBgGroup(pid, pgid int) {
	target := pgid
	if target <= 0 {
		target = pid
	}
	if target > 0 {
		_ = syscall.Kill(-target, syscall.SIGKILL)
	}
}

// PidAlive 判 pid 是否存活（kill(pid,0)：ESRCH 为死，EPERM 视为活——别组进程无权探）。
func PidAlive(pid int) bool { return pidAlive(pid) }

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
