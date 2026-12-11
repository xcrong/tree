//go:build !unix

package tools

import (
	"os/exec"
	"time"
)

// execWaitDelay 是进程退出后等管道关闭的兜底：后台子进程拖住管道时
// CombinedOutput 仍能在该延迟后返回，不再永久卡死。
const execWaitDelay = 5 * time.Second

// configureCmd 非 unix 回退：只设 WaitDelay 兜底管道，无进程组杀。
func configureCmd(c *exec.Cmd) {
	c.WaitDelay = execWaitDelay
}

// cleanupGroup 非 unix 回退：无进程组清理。
func cleanupGroup(_ int) {}
