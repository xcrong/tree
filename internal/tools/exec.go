package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/xcrong/tree/internal/session"
)

// Result 是工具执行结果。
type Result struct {
	Output string
	IsErr  bool
}

// Execute 分发执行 read/list/write/exec。全放行无审批；唯一硬拦是 Scope 越界。
func Execute(ctx context.Context, b *session.Branch, toolName, argsJSON string) (Result, error) {
	var args map[string]any
	if argsJSON != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return Result{}, fmt.Errorf("工具参数非 JSON: %w", err)
		}
	}
	switch toolName {
	case "read":
		p, _ := args["path"].(string)
		return runRead(b, p)
	case "list":
		p, _ := args["path"].(string)
		return runList(b, p)
	case "write":
		p, _ := args["path"].(string)
		content, _ := args["content"].(string)
		return runWrite(b, p, content)
	case "exec":
		cmd, _ := args["cmd"].(string)
		cwd, _ := args["cwd"].(string)
		return runExec(ctx, b, cmd, cwd)
	}
	return Result{}, fmt.Errorf("未知工具 %s", toolName)
}

// resolvePath 把相对路径锚到 CWD，并强制不出 Scope。
// forWrite 为真时只认可写 Workspace（只读 Workspace 不可写）。
// 锚定用读锁放宽：无可写 Workspace（如 scout/reviewer 全只读）时退到首个
// Workspace 锚定相对路径，Scope 越界仍是唯一硬拦（写操作随后因无可写 Workspace 拒绝）。
func resolvePath(b *session.Branch, p string, forWrite bool) (string, error) {
	cwd, err := b.DefaultCWD()
	if err != nil {
		if len(b.Workspaces) > 0 && b.Workspaces[0].Path != "" {
			cwd = b.Workspaces[0].Path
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
	// Scope 校验：必须落在任一 Workspace Path+Scope 内
	for _, w := range b.Workspaces {
		if w.Path == "" {
			continue
		}
		if w.ReadOnly && forWrite {
			continue // 写操作跳过只读 Workspace
		}
		base := filepath.Clean(w.Path)
		if !strings.HasPrefix(abs, base+string(filepath.Separator)) && abs != base {
			continue
		}
		if len(w.Scope) == 0 {
			return abs, nil
		}
		for _, s := range w.Scope {
			sb := filepath.Join(base, s)
			if abs == sb || strings.HasPrefix(abs, sb+string(filepath.Separator)) {
				return abs, nil
			}
		}
	}
	if forWrite {
		return "", fmt.Errorf("路径 %s 越界或无可写 Workspace", p)
	}
	// 只读工具允许读任一 Workspace（含只读）
	for _, w := range b.Workspaces {
		if w.Path == "" {
			continue
		}
		base := filepath.Clean(w.Path)
		if abs == base || strings.HasPrefix(abs, base+string(filepath.Separator)) {
			return abs, nil
		}
	}
	return "", fmt.Errorf("路径 %s 越界，跨仓必须显式指路径", p)
}

func runRead(b *session.Branch, p string) (Result, error) {
	abs, err := resolvePath(b, p, false)
	if err != nil {
		return Result{IsErr: true}, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return Result{IsErr: true}, err
	}
	return Result{Output: string(data)}, nil
}

func runWrite(b *session.Branch, p, content string) (Result, error) {
	if strings.TrimSpace(p) == "" {
		return Result{IsErr: true}, fmt.Errorf("path 为空")
	}
	abs, err := resolvePath(b, p, true)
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

func runList(b *session.Branch, p string) (Result, error) {
	abs, err := resolvePath(b, p, false)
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

func runExec(ctx context.Context, b *session.Branch, cmd, cwd string) (Result, error) {
	if strings.TrimSpace(cmd) == "" {
		return Result{IsErr: true}, fmt.Errorf("cmd 为空")
	}
	if cwd == "" {
		var err error
		cwd, err = b.DefaultCWD()
		if err != nil {
			// 读锁放宽：全只读分支无可写 CWD 时退到首个 Workspace，纯读命令别拦。
			if len(b.Workspaces) > 0 && b.Workspaces[0].Path != "" {
				cwd = filepath.Clean(b.Workspaces[0].Path)
			} else {
				return Result{IsErr: true}, err
			}
		}
	} else {
		var err error
		// cwd 校验放宽到读锁：exec 自身仍走写互斥，目录只须在 Scope 内，
		// 可写性由 worker 定夺（纯读命令别拦）。
		cwd, err = resolvePath(b, cwd, false)
		if err != nil {
			return Result{IsErr: true}, err
		}
	}
	c := exec.CommandContext(ctx, "sh", "-c", cmd)
	c.Dir = cwd
	out, err := c.CombinedOutput()
	if err != nil {
		return Result{Output: string(out), IsErr: true}, nil
	}
	return Result{Output: string(out)}, nil
}
