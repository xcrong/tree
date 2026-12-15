//go:build !unix

package tools

import (
	"os"
	"os/exec"
	"strconv"
	"time"
)

// execWaitDelay 是进程退出后等管道关闭的兜底：后台子进程拖住管道时
// CombinedOutput 仍能在该延迟后返回，不再永久卡死。
const execWaitDelay = 5 * time.Second

// killProcessTree 用 taskkill 整树杀（best-effort）：前台 Windows 由此与后台共用同一整树杀口径。
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// configureCmd 非 unix：无进程组，Cancel 指向与 cleanupGroup 同一整树杀。
func configureCmd(c *exec.Cmd) {
	c.WaitDelay = execWaitDelay
	c.Cancel = func() error {
		if c.Process != nil {
			killProcessTree(c.Process.Pid)
			return c.Process.Kill()
		}
		return nil
	}
}

// cleanupGroup 非 unix：taskkill 整树杀残留（前台 Windows 附带受益）。
func cleanupGroup(pid int) { killProcessTree(pid) }

// PidAlive 用 FindProcess best-effort 判存活：不存在的 pid 回 err 判死，
// 无权访问的受保护进程亦回 err 假阴性——宁可漏判走 lost 不误杀，故仅作尽力信号。
func PidAlive(pid int) bool { return pidAlive(pid) }

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil || p == nil {
		return false
	}
	_ = p.Release()
	return true
}

// SameBgProcess windows 无 pgid 概念：以 pid 存活为身份（PID 复用残留窗口靠 pidfile/sidecar 先行收敛，口径弱于 unix）。
func SameBgProcess(pid, pgid int) bool { return pidAlive(pid) }

// BgGroupAlive windows 无进程组：组存活即根进程存活（根已死时 taskkill 已无树可枚举）。
func BgGroupAlive(pgid int) bool { return pidAlive(pgid) }

// KillBgGroup windows 按 pid taskkill 整树（pgid 字段与 pid 同值，回退亦然）。
func KillBgGroup(pid, pgid int) { killProcessTree(pid) }
