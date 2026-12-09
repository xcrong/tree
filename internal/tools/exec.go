package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/session"
)

// Result 是工具执行结果。
type Result struct {
	Output string
	IsErr  bool
}

// Execute 分发执行 read/list/write/exec（主会话口径）。全放行无审批；唯一硬拦是 Scope 越界。
// 参数类型严格校验：path/cmd/cwd/content 到场必须为 string，否则报错。
func Execute(ctx context.Context, t *session.Thread, toolName, argsJSON string) (Result, error) {
	if t == nil {
		return Result{}, fmt.Errorf("Thread 为空")
	}
	return dispatch(ctx, t.Workspaces, threadCWD(t), toolName, argsJSON)
}

// ExecuteSubThread 分发执行 read/list/write/exec（子会话口径，与 Execute 同口径）。
// DefaultCWD 已按 Thread/SubThread 各自实现，此处取并集语义一致：只读回退首个 Workspace，Scope 校验不变。
func ExecuteSubThread(ctx context.Context, s *session.SubThread, toolName, argsJSON string) (Result, error) {
	if s == nil {
		return Result{}, fmt.Errorf("子会话为空")
	}
	return dispatch(ctx, s.Workspaces, subThreadCWD(s), toolName, argsJSON)
}

func threadCWD(t *session.Thread) func() (string, error) {
	return func() (string, error) { return t.DefaultCWD() }
}

func subThreadCWD(s *session.SubThread) func() (string, error) {
	return func() (string, error) { return s.DefaultCWD() }
}

// dispatch 为 Thread/子会话共用的分发核：Workspace 范围校验口径一致。
func dispatch(ctx context.Context, ws []session.Workspace, cwdFn func() (string, error), toolName, argsJSON string) (Result, error) {
	var args map[string]any
	if argsJSON != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return Result{}, fmt.Errorf("工具参数非 JSON: %w", err)
		}
	}
	switch toolName {
	case "read":
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runReadFor(ws, cwdFn, p)
	case "list":
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runListFor(ws, cwdFn, p)
	case "write":
		p, err := stringArg(args, "path", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		content, err := stringArg(args, "content", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runWriteFor(ws, cwdFn, p, content)
	case "exec":
		cmd, err := stringArg(args, "cmd", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		cwd, err := stringArg(args, "cwd", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runExecFor(ctx, ws, cwdFn, cmd, cwd)
	}
	// 未知工具按写处理（保守拒绝）：未注册即视为潜在写操作，不放行，
	// 须显式注册后才可用，避免默认放行导致越权执行。
	return Result{}, fmt.Errorf("未知工具 %s", toolName)
}

// stringArg 取 string 参数：键缺席按缺省返回，值为 nil 视同缺席；
// 到场但非 string（如 number/object）必须报错，避免静默转空串绕过 Scope。
func stringArg(args map[string]any, key string, required bool) (string, error) {
	if args == nil {
		if required {
			return "", fmt.Errorf("%s 需 string，缺失", key)
		}
		return "", nil
	}
	v, ok := args[key]
	if !ok || v == nil {
		if required {
			return "", fmt.Errorf("%s 需 string，缺失", key)
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s 需 string，实际为 %T", key, v)
	}
	if required && strings.TrimSpace(s) == "" && (key == "path" || key == "cmd") {
		return "", fmt.Errorf("%s 为空", key)
	}
	return s, nil
}

// resolveThreadPath 把相对路径锚到主会话 CWD，并强制不出 Scope（读/写统一强制）。
func resolveThreadPath(t *session.Thread, p string, forWrite bool) (string, error) {
	return resolveFor(t.Workspaces, threadCWD(t), p, forWrite)
}

// resolveSubThreadPath 把相对路径锚到子会话 CWD，口径与主会话一致。
func resolveSubThreadPath(s *session.SubThread, p string, forWrite bool) (string, error) {
	return resolveFor(s.Workspaces, subThreadCWD(s), p, forWrite)
}

// resolveFor 为 Thread/子会话共用的 Scope 校验核：口径一致，取并集即遍历全部 Workspace。
// forWrite 为真时只认可写 Workspace（只读 Workspace 不可写）。
// 锚定用读锁放宽：无可写 Workspace（如全只读）时退到首个
// Workspace 锚定相对路径，Scope 越界仍是唯一硬拦（写操作随后因无可写 Workspace 拒绝）。
// 命中后对 EvalSymlinks 结果做二次 containment 检查，防 .. 与软链逃逸。
func resolveFor(ws []session.Workspace, cwdFn func() (string, error), p string, forWrite bool) (string, error) {
	cwd, err := cwdFn()
	if err != nil {
		if len(ws) > 0 && ws[0].Path != "" {
			cwd = ws[0].Path
		} else {
			return "", err
		}
	}
	if p == "" {
		p = "."
	}
	abs := p
	if !filepath.IsAbs(p) {
		abs = filepath.Join(cwd, p)
	}
	abs = filepath.Clean(abs)
	// Scope 校验（读/写统一强制）：必须落在任一 Workspace Path+Scope 内。
	// 写操作跳过只读 Workspace；读操作全量校验，不再设无 Scope 的第二循环。
	for _, w := range ws {
		if w.Path == "" {
			continue
		}
		if w.ReadOnly && forWrite {
			continue // 写操作跳过只读 Workspace
		}
		base := filepath.Clean(w.Path)
		if abs != base && !strings.HasPrefix(abs, base+string(filepath.Separator)) {
			continue
		}
		if len(w.Scope) > 0 {
			hit := false
			for _, s := range w.Scope {
				sb := filepath.Join(base, s)
				if abs == sb || strings.HasPrefix(abs, sb+string(filepath.Separator)) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		if err := checkSymlinkContainment(abs, base, w.Scope); err != nil {
			continue // 软链逃逸：试下一个 Workspace
		}
		return abs, nil
	}
	if forWrite {
		return "", fmt.Errorf("路径 %s 越界或无可写 Workspace", p)
	}
	return "", fmt.Errorf("路径 %s 越界，跨仓必须显式指路径", p)
}

// checkSymlinkContainment 对解引用后的真实路径做二次 containment 检查。
func checkSymlinkContainment(abs, base string, scope []string) error {
	real := derefAbs(abs)
	realBase := base
	if rb, err := filepath.EvalSymlinks(base); err == nil {
		realBase = filepath.Clean(rb)
	}
	within := func(root, p string) bool {
		return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
	}
	if !within(base, real) && !within(realBase, real) {
		return fmt.Errorf("软链逃逸")
	}
	if len(scope) == 0 {
		return nil
	}
	for _, s := range scope {
		if within(filepath.Join(base, s), real) || within(filepath.Join(realBase, s), real) {
			return nil
		}
	}
	return fmt.Errorf("软链逃逸出 Scope")
}

// derefAbs 解引用路径；目标不存在（写新文件）时对最近已存在祖先解引用后拼接余下部分。
func derefAbs(abs string) string {
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(real)
	}
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		if _, err := os.Lstat(parent); err == nil {
			realParent, err := filepath.EvalSymlinks(parent)
			if err != nil {
				return abs
			}
			rel, err := filepath.Rel(parent, abs)
			if err != nil {
				return abs
			}
			return filepath.Clean(filepath.Join(realParent, rel))
		}
		cur = parent
	}
}

func runReadFor(ws []session.Workspace, cwdFn func() (string, error), p string) (Result, error) {
	abs, err := resolveFor(ws, cwdFn, p, false)
	if err != nil {
		return Result{IsErr: true}, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return Result{IsErr: true}, err
	}
	return Result{Output: string(data)}, nil
}

func runWriteFor(ws []session.Workspace, cwdFn func() (string, error), p, content string) (Result, error) {
	if strings.TrimSpace(p) == "" {
		return Result{IsErr: true}, fmt.Errorf("path 为空")
	}
	abs, err := resolveFor(ws, cwdFn, p, true)
	if err != nil {
		return Result{IsErr: true}, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return Result{IsErr: true}, err
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		return Result{IsErr: true}, err
	}
	return Result{Output: abs}, nil
}

func runListFor(ws []session.Workspace, cwdFn func() (string, error), p string) (Result, error) {
	abs, err := resolveFor(ws, cwdFn, p, false)
	if err != nil {
		return Result{IsErr: true}, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return Result{IsErr: true}, err
	}
	var sb strings.Builder
	for _, e := range entries {
		sb.WriteString(e.Name())
		sb.WriteString("\n")
	}
	return Result{Output: sb.String()}, nil
}

func runExecFor(ctx context.Context, ws []session.Workspace, cwdFn func() (string, error), cmd, cwd string) (Result, error) {
	if strings.TrimSpace(cmd) == "" {
		return Result{IsErr: true}, fmt.Errorf("cmd 为空")
	}
	if cwd == "" {
		var err error
		cwd, err = cwdFn()
		if err != nil {
			// 读锁放宽：全只读会话无可写 CWD 时退到首个 Workspace，纯读命令别拦。
			if len(ws) > 0 && ws[0].Path != "" {
				cwd = filepath.Clean(ws[0].Path)
			} else {
				return Result{IsErr: true}, err
			}
		}
	} else {
		var err error
		// cwd 校验放宽到读锁：exec 自身仍走写互斥，目录只须在 Scope 内，
		// 可写性由 worker 定夺（纯读命令别拦）。
		cwd, err = resolveFor(ws, cwdFn, cwd, false)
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
			output += "\n...[执行超时]"
		} else {
			output = "...[执行超时]"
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
	return string(buf) + "\n...[输出截断，已超1MB]"
}
