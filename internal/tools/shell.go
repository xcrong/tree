package tools

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/session"
)

// shell 执行：超时/截断（从 exec.go 拆出，文件工具与 shell 执行分家）。
// 对齐 pi：工具跑在启动用户 OS 权限上，不做路径沙箱，exec 全放行，以 OS 权限为准。
func runExecFor(ctx context.Context, ws []session.Workspace, cwdFn func() (string, error), cmd, cwd string) (Result, error) {
	if strings.TrimSpace(cmd) == "" {
		return Result{IsErr: true}, fmt.Errorf("cmd is empty")
	}
	if cwd == "" {
		var err error
		cwd, err = cwdFn()
		if err != nil {
			// 无 Workspace 才报错，否则退到首个 Workspace。
			if len(ws) > 0 && ws[0].Path != "" {
				cwd = filepath.Clean(ws[0].Path)
			} else {
				return Result{IsErr: true}, err
			}
		}
	} else {
		var err error
		// 仅锚定 CWD + Clean，不做 Scope/禁区校验，以 OS 权限为准。
		cwd, err = resolveFor(ws, cwdFn, cwd)
		if err != nil {
			return Result{IsErr: true}, err
		}
	}
	execCtx, cancel := execTimeout(ctx)
	defer cancel()
	c := exec.CommandContext(execCtx, "sh", "-c", cmd)
	c.Dir = cwd
	out, err := c.CombinedOutput()
	output := truncateOutput(out)
	if ctx.Err() == context.DeadlineExceeded || execCtx.Err() == context.DeadlineExceeded {
		if output != "" {
			output += "\n...[Execution timed out]"
		} else {
			output = "...[Execution timed out]"
		}
		return Result{Output: output, IsErr: true}, nil
	}
	if err != nil {
		return Result{Output: output, IsErr: true}, nil
	}
	return Result{Output: output}, nil
}

// execDefaultTimeout 是 runExec 无 deadline 时的默认超时（TREE_EXEC_TIMEOUT 可配，如 "90s"/"2m"）。
const execDefaultTimeout = 60 * time.Second

// execOutputLimit 是 exec 输出上限 1MB，超限截断并打标记。
const execOutputLimit = 1 << 20

// execTimeout 无 deadline 时套默认 60s（TREE_EXEC_TIMEOUT 可配），调用方传 deadline 优先。
func execTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	timeout := execDefaultTimeout
	if s := strings.TrimSpace(os.Getenv("TREE_EXEC_TIMEOUT")); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			timeout = d
		}
	}
	return context.WithTimeout(ctx, timeout)
}

// truncateOutput 以 LimitReader 口径截断到 1MB 并打标记，防超大输出撑内存/日志。
func truncateOutput(out []byte) string {
	if len(out) <= execOutputLimit {
		return string(out)
	}
	r := io.LimitReader(bytes.NewReader(out), execOutputLimit)
	buf, _ := io.ReadAll(r)
	return string(buf) + "\n...[Output truncated, over 1MB]"
}
