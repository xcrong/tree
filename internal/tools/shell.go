package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

// shell 执行：超时/截断（从 exec.go 拆出，文件工具与 shell 执行分家）。
// 对齐 pi：工具跑在启动用户 OS 权限上，不做路径沙箱，exec 全放行，以 OS 权限为准。
//
// cmd 支持 string | string[]：string 单条直跑（兼容旧调用）；string[] 在同一 cwd 下
// 挨个起独立 sh 串行跑，每条独立进程组 + 独立超时 + 可中断。数组元素是独立进程，
// cd 不在元素间继承（用 cwd 参数定目录）；正常非零退出继续往下跑并记 [exit N]，
// 超时/中断则熔断后面并返回已产出。exec 内不养 daemon：每条跑完顺手杀整组残留
// （&/nohup/serve 后台一律清理，长驻进程走终端）。熔断尾注带 skipped 计数，单条失败带 [exit N] 等尾注。
func runExecFor(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), cmd, cwd string, timeout time.Duration) (Result, error) {
	if strings.TrimSpace(cmd) == "" {
		return Result{IsErr: true}, fmt.Errorf("cmd is empty")
	}
	dir, err := resolveExecCwd(ws, cwdFn, cwd)
	if err != nil {
		return Result{IsErr: true}, err
	}
	budget := clampedExecTimeout(timeout)
	start := time.Now()
	cmdCtx, cancel := execCommandTimeout(ctx, timeout)
	defer cancel()
	c := exec.CommandContext(cmdCtx, "sh", "-c", cmd)
	c.Dir = dir
	configureCmd(c)
	// 流式收输出：内存只留尾部预览，超过 64KB 全文落 spill 文件，
	// 不再先 CombinedOutput 全量驻留再截断。
	w := newExecOutputWriter(ctx)
	c.Stdout = w
	c.Stderr = w
	err = c.Run()
	elapsed := time.Since(start)
	if c.Process != nil {
		cleanupGroup(c.Process.Pid)
	}
	// 尾注先于 finish 写入 writer：落盘全文与回模型的预览都包含退出/超时语义，
	// 顺序为「输出 → [exit N]/超时尾注 → full output 路径」。
	hasOutput := w.written() > 0
	var tail string
	isErr := false
	switch {
	case cmdCtx.Err() == context.DeadlineExceeded:
		tail = execAbortTail(true, budget, elapsed, hasOutput, 0, true)
		isErr = true
	case ctx.Err() == context.Canceled || cmdCtx.Err() == context.Canceled:
		tail = execAbortTail(false, budget, elapsed, hasOutput, 0, true)
		isErr = true
	case c.ProcessState != nil && c.ProcessState.Success():
		// WaitDelay 到期会回 "WaitDelay expired before I/O complete" 的 error，
		// 但前台进程本身 exit 0 即算成功（输出已收齐，后台残留已随整组清理），不加尾注。
	case err != nil:
		tail = execExitTail(err)
		isErr = true
	}
	if tail != "" {
		if hasOutput && !w.endsWithNewline() {
			_, _ = w.WriteString("\n")
		}
		_, _ = w.WriteString(tail)
	}
	out := w.finish()
	return Result{Output: out, IsErr: isErr, Spilled: w.spilled()}, nil
}

// runExecCmds 把 string[] 挨个串行跑在同一 dir 下：每条独立 sh + 独立进程组 +
// 独立超时。输出按 `$ <cmd>` 分段并附 [exit N]；正常失败继续，超时/中断熔断。
func runExecCmds(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), cmds []string, cwd string, timeout time.Duration) (Result, error) {
	dir, err := resolveExecCwd(ws, cwdFn, cwd)
	if err != nil {
		return Result{IsErr: true}, err
	}
	w := newExecOutputWriter(ctx)
	anyErr := false
	loopStart := time.Now()
	for i, cmd := range cmds {
		if ctx.Err() != nil {
			_, _ = w.WriteString(execAbortTail(false, 0, time.Since(loopStart), false, len(cmds)-i, false) + "\n")
			anyErr = true
			break
		}
		budget := clampedExecTimeout(timeout)
		start := time.Now()
		cmdCtx, cancel := execCommandTimeout(ctx, timeout)
		c := exec.CommandContext(cmdCtx, "sh", "-c", cmd)
		c.Dir = dir
		configureCmd(c)
		c.Stdout = w
		c.Stderr = w
		_, _ = w.WriteString("$ " + cmd + "\n")
		before := w.written()
		runErr := c.Run()
		elapsed := time.Since(start)
		pid := 0
		if c.Process != nil {
			pid = c.Process.Pid
		}
		// 先取错误状态再 cancel：cancel 后 cmdCtx.Err() 恒为 Canceled，
		// 后查会把正常成功误判为中断。
		cmdErr := cmdCtx.Err()
		parentErr := ctx.Err()
		cancel()
		if pid > 0 {
			cleanupGroup(pid)
		}
		hasOutput := w.written() > before
		if hasOutput && !w.endsWithNewline() {
			_, _ = w.WriteString("\n")
		}
		if cmdErr == context.DeadlineExceeded {
			_, _ = w.WriteString(execAbortTail(true, budget, elapsed, hasOutput, len(cmds)-i-1, true) + "\n")
			anyErr = true
			break
		}
		if parentErr == context.Canceled || cmdErr == context.Canceled {
			_, _ = w.WriteString(execAbortTail(false, budget, elapsed, hasOutput, len(cmds)-i-1, true) + "\n")
			anyErr = true
			break
		}
		// WaitDelay 到期 error 但 exit 0 即成功（输出已收齐，后台已清）。
		if c.ProcessState != nil && c.ProcessState.Success() {
			_, _ = w.WriteString("[exit 0]\n")
			continue
		}
		anyErr = true
		_, _ = w.WriteString(execExitTail(runErr) + "\n")
		continue
	}
	out := w.finish()
	return Result{Output: out, IsErr: anyErr, Spilled: w.spilled()}, nil
}

// resolveExecCwd 定 exec 的工作目录：cwd 为空用Thread CWD（失败退首个 Workspace），
// 非空仅锚定 CWD + Clean，不做 Scope/禁区校验，以 OS 权限为准。
func resolveExecCwd(ws []domain.Workspace, cwdFn func() (string, error), cwd string) (string, error) {
	if cwd == "" {
		var err error
		cwd, err = cwdFn()
		if err != nil {
			// 无 Workspace 才报错，否则退到首个 Workspace。
			if len(ws) > 0 && ws[0].Path != "" {
				cwd = filepath.Clean(ws[0].Path)
			} else {
				return "", err
			}
		}
		return cwd, nil
	}
	return resolveFor(ws, cwdFn, cwd)
}

// parseExecCmd 取 exec 的 cmd 参数：string 即单条，[]string 即多条串行。
// 缺失/类型非法/空串/空数组/超限一律报错（由 dispatch 转 toolresult）。
// 兜底：string 以 [ 开头时试按 JSON 数组解（模型常把 string[] 包成字符串下发），
// 解出非空全字符串数组即按多条串行；解失败则按原单条直跑（`[` 开头的合法 shell 如 `[ -f x ]` 不受影响）。
func parseExecCmd(args map[string]any) ([]string, error) {
	if args == nil {
		return nil, fmt.Errorf("cmd needs a string, missing")
	}
	v, ok := args["cmd"]
	if !ok || v == nil {
		return nil, fmt.Errorf("cmd needs a string, missing")
	}
	switch t := v.(type) {
	case string:
		trimmed := strings.TrimSpace(t)
		if trimmed == "" {
			return nil, fmt.Errorf("cmd is empty")
		}
		if strings.HasPrefix(trimmed, "[") {
			var arr []string
			if err := json.Unmarshal([]byte(trimmed), &arr); err == nil && len(arr) > 0 {
				if len(arr) > execMaxCmds {
					return nil, fmt.Errorf("cmd array too long (%d), max %d", len(arr), execMaxCmds)
				}
				valid := true
				for _, s := range arr {
					if strings.TrimSpace(s) == "" {
						valid = false
						break
					}
				}
				if valid {
					return arr, nil
				}
			}
		}
		return []string{t}, nil
	case []any:
		if len(t) == 0 {
			return nil, fmt.Errorf("cmd is empty")
		}
		if len(t) > execMaxCmds {
			return nil, fmt.Errorf("cmd array too long (%d), max %d", len(t), execMaxCmds)
		}
		out := make([]string, 0, len(t))
		for i, e := range t {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("cmd[%d] needs a string, got %T", i, e)
			}
			if strings.TrimSpace(s) == "" {
				return nil, fmt.Errorf("cmd[%d] is empty", i)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("cmd needs a string, got %T", v)
	}
}

// parseExecTimeout 取 exec 的 timeout 参数（秒）：缺席回默认，须为正数，上限钳制。
func parseExecTimeout(args map[string]any) (time.Duration, error) {
	if args == nil {
		return defaultExecTimeout(), nil
	}
	v, ok := args["timeout"]
	if !ok || v == nil {
		return defaultExecTimeout(), nil
	}
	var secs float64
	switch t := v.(type) {
	case float64:
		secs = t
	case float32:
		secs = float64(t)
	case int:
		secs = float64(t)
	case int8:
		secs = float64(t)
	case int16:
		secs = float64(t)
	case int32:
		secs = float64(t)
	case int64:
		secs = float64(t)
	case uint:
		secs = float64(t)
	case uint8:
		secs = float64(t)
	case uint16:
		secs = float64(t)
	case uint32:
		secs = float64(t)
	case uint64:
		secs = float64(t)
	default:
		return 0, fmt.Errorf("timeout needs a number, got %T", v)
	}
	if secs <= 0 {
		return 0, fmt.Errorf("timeout needs a positive number of seconds")
	}
	d := time.Duration(secs * float64(time.Second))
	if d > execMaxTimeout {
		d = execMaxTimeout
	}
	return d, nil
}

// execDefaultTimeout 是 runExec 缺省的单条超时（TREE_EXEC_TIMEOUT 可配，如 "90s"/"2m"，上限钳制）。
const execDefaultTimeout = 60 * time.Second

// execMaxTimeout 是单条 exec 的硬上限（含 timeout 参数与环境变量，一律钳制）。
const execMaxTimeout = 300 * time.Second

// execMaxCmds 是 cmd 数组最多元素数，防一次派几十条把写锁占满。
const execMaxCmds = 32

// defaultExecTimeout 取缺省单条超时：环境变量合法则用（钳上限），否则 60s。
func defaultExecTimeout() time.Duration {
	if s := strings.TrimSpace(os.Getenv("TREE_EXEC_TIMEOUT")); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			if d > execMaxTimeout {
				return execMaxTimeout
			}
			return d
		}
	}
	return execDefaultTimeout
}

// execCommandTimeout 给单条命令套超时：总是 wrap（父 deadline 更早则父先赢），
// 非正用缺省，上限硬钳 5 分钟。修复旧口径“父有 deadline 就直接透传致超时旁路”。
func execCommandTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, clampedExecTimeout(timeout))
}

// clampedExecTimeout 钳制单条预算：非正用缺省，上限硬钳 5 分钟。
func clampedExecTimeout(timeout time.Duration) time.Duration {
	d := timeout
	if d <= 0 {
		d = defaultExecTimeout()
	}
	if d > execMaxTimeout {
		d = execMaxTimeout
	}
	return d
}

// formatExecSeconds 把时长渲染为秒：10ms 取整、整数去尾零。
func formatExecSeconds(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	ms := int64(d.Round(10*time.Millisecond) / time.Millisecond)
	sec := ms / 1000
	rem := ms % 1000
	if rem == 0 {
		return fmt.Sprintf("%ds", sec)
	}
	frac := strings.TrimRight(fmt.Sprintf("%03d", rem), "0")
	return fmt.Sprintf("%d.%ss", sec, frac)
}

// execAbortTail 拼超时/中断尾注：skipped 为 0 时省略该分句；
// includeOutput 为 false 时不带输出分句（命令间中断）。
func execAbortTail(timedOut bool, budget, elapsed time.Duration, hasOutput bool, skipped int, includeOutput bool) string {
	var sb strings.Builder
	if timedOut {
		sb.WriteString("...[Execution timed out: timeout=")
		sb.WriteString(formatExecSeconds(budget))
		sb.WriteString(" elapsed=")
	} else {
		sb.WriteString("...[Interrupted: elapsed=")
	}
	sb.WriteString(formatExecSeconds(elapsed))
	if includeOutput {
		if hasOutput {
			sb.WriteString(", output above is partial")
		} else {
			sb.WriteString(", no output")
		}
	}
	if skipped > 0 {
		sb.WriteString(fmt.Sprintf(", skipped %d command(s) not run", skipped))
	}
	sb.WriteString("]")
	return sb.String()
}

// execExitTail 拼失败退出尾注：ExitError 非零/信号与其它错误共用。
func execExitTail(err error) string {
	if err == nil {
		return ""
	}
	if ee, ok := err.(*exec.ExitError); ok {
		if ee.ExitCode() >= 0 {
			return fmt.Sprintf("[exit %d]", ee.ExitCode())
		}
		s := ee.Error()
		if idx := strings.Index(s, "signal: "); idx >= 0 {
			name := s[idx+len("signal: "):]
			if fields := strings.Fields(name); len(fields) > 0 {
				return "[killed by signal: " + fields[0] + "]"
			}
		}
		return "[killed by signal]"
	}
	reason := strings.Join(strings.Fields(err.Error()), " ")
	if r := []rune(reason); len(r) > 160 {
		reason = string(r[:160])
	}
	return "[error: " + reason + "]"
}
