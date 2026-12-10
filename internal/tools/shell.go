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

// shell 执行：纯读判定 + 命令分段 + 超时/截断（从 exec.go 拆出，文件工具与 shell 执行分家）。
// isSafeReadCmd 判断 exec 命令是否为纯读（只读 Workspace 放行口径）。
// 保守默认：不在白名单即判写。含 `>` 文件重定向、`$(` /反引号命令替换一律判写。
// 多段命令（; && || | & 换行）按段拆分，每段首词都须为纯读二进制；
// find -delete/-exec 等、git 非 status|log|diff|show 等一律判写。
func isSafeReadCmd(cmd string) bool {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return false
	}
	if strings.Contains(s, "$(") || strings.Contains(s, "`") {
		return false
	}
	low := strings.ToLower(s)
	// 无害 fd 重定向先摘掉再判 `>`（如 2>&1），剩余 `>` 视为文件写。
	tmp := low
	for _, pat := range []string{"2>&1", "1>&2", "2>/dev/null", "1>/dev/null", ">/dev/null"} {
		tmp = strings.ReplaceAll(tmp, pat, "")
	}
	if strings.Contains(tmp, ">") {
		return false
	}
	for _, seg := range splitShellSegments(low) {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		// 跳过前置 VAR=val（如 FOO=1 ls）。
		idx := 0
		for idx < len(fields) && strings.Contains(fields[idx], "=") {
			idx++
			if idx >= len(fields) {
				break
			}
		}
		if idx >= len(fields) {
			continue // 纯赋值无执行，视作安全。
		}
		bin := fields[idx]
		if i := strings.LastIndex(bin, "/"); i >= 0 {
			bin = bin[i+1:]
		}
		switch bin {
		case "sudo", "su", "doas", "sh", "bash", "zsh", "fish", "dash":
			return false
		}
		switch bin {
		case "ls", "dir", "cat", "head", "tail", "wc", "grep", "egrep", "fgrep",
			"rg", "ag", "fd", "find", "pwd", "echo", "printf",
			"file", "stat", "diff", "tree", "less", "more", "nl",
			"od", "xxd", "hexdump", "strings", "basename", "dirname",
			"realpath", "readlink", "which", "whoami", "uname", "hostname",
			"date", "printenv", "true", "false", "cd", "test", "[",
			"sort", "uniq", "cut", "tr", "jq", "column", "tac":
			// 纯读白名单。
		default:
			return false
		}
		if bin == "find" {
			for _, f := range fields {
				if f == "-delete" || f == "-exec" || f == "-execdir" || f == "-ok" || f == "-okdir" || f == "-fls" || f == "-fprint" || f == "-fprintf" {
					return false
				}
			}
		}
		if bin == "git" {
			sub := ""
			for _, f := range fields[idx+1:] {
				if strings.HasPrefix(f, "-") {
					continue
				}
				if strings.Contains(f, "=") {
					continue // 跳过 -c k=v 配置。
				}
				if strings.Contains(f, "/") {
					continue // 跳过 -C <path> 路径参数。
				}
				sub = f
				break
			}
			switch sub {
			case "", "status", "log", "diff", "show", "ls-files", "rev-parse", "blame", "grep", "branch", "help", "version":
			default:
				return false
			}
			if sub == "branch" {
				for _, f := range fields {
					if f == "-d" || f == "-D" || f == "-m" || f == "-M" || f == "--delete" || f == "--move" {
						return false
					}
				}
			}
		}
	}
	return true
}

// splitShellSegments 按 ; | & 换行切分（引号内不切，\ 转义），供 isSafeReadCmd 逐段校验。
func splitShellSegments(s string) []string {
	var segs []string
	var cur strings.Builder
	var quote byte
	esc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if esc {
			cur.WriteByte(c)
			esc = false
			continue
		}
		if c == '\\' && quote != '\'' {
			esc = true
			cur.WriteByte(c)
			continue
		}
		if quote != 0 {
			cur.WriteByte(c)
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == ';' || c == '|' || c == '&' || c == '\n' {
			segs = append(segs, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	segs = append(segs, cur.String())
	return segs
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
	// 只读 Workspace 写穿透拦截：cwd 无可写覆盖（仅只读覆盖）且 cmd 非纯读则拒绝。
	// 可写覆盖复用 resolveFor(true) 试探：成功=有可写覆盖放行，失败=仅只读覆盖须纯读。
	if _, err := resolveFor(ws, cwdFn, cwd, true); err != nil {
		if !isSafeReadCmd(cmd) {
			return Result{IsErr: true}, fmt.Errorf("只读 Workspace 拒绝写命令 %q：%v", cmd, err)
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
