package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/xcrong/tree/internal/textutil"
)

// errPickUnsupported 系统选择框不可用：平台不支持或缺桌面工具。
// 调用方按 501 处理，前端隐藏按钮回落目录树。
var errPickUnsupported = errors.New("系统选择框不可用")

// fsPickRunner 原生选择执行口：默认 pickNativeDirectory，单测可桩。
var fsPickRunner = pickNativeDirectory

// fsPickResult POST /api/fs/pick 回包：选定为绝对路径，取消为 {path:null,cancelled:true}。
type fsPickResult struct {
	Path      *string `json:"path"`
	Cancelled bool    `json:"cancelled"`
}

// fsPick 后端弹原生框选目录：POST /api/fs/pick（无请求体）。
// 成功 200 {path, cancelled:false}；用户取消 200 {path:null, cancelled:true}；
// 平台不支持/缺工具 501；弹框失败 500。取消不是错，前端静默收场。
func (s *Server) fsPick(w http.ResponseWriter, r *http.Request) {
	path, cancelled, err := fsPickRunner(r.Context())
	if err != nil {
		if errors.Is(err, errPickUnsupported) {
			writeErr(w, r, http.StatusNotImplemented, err)
			return
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			writeErr(w, r, http.StatusRequestTimeout, fmt.Errorf("系统选择框已取消"))
			return
		}
		writeErr(w, r, http.StatusInternalServerError, err)
		return
	}
	if cancelled {
		writeJSON(w, http.StatusOK, fsPickResult{Path: nil, Cancelled: true})
		return
	}
	p := path
	writeJSON(w, http.StatusOK, fsPickResult{Path: &p, Cancelled: false})
}

// pickNativeDirectory 按 GOOS 分发到平台 chooser 子进程（无 shell，直调二进制）。
// 返回绝对目录 path，或 cancelled=true（用户取消），或 err（含 unsupported）。
// 子进程随 ctx 取消而被杀，不阻塞宿主进程。
func pickNativeDirectory(ctx context.Context) (string, bool, error) {
	switch runtime.GOOS {
	case "darwin":
		return darwinPick(ctx)
	case "linux":
		return linuxPick(ctx)
	case "windows":
		return windowsPick(ctx)
	default:
		return "", false, fmt.Errorf("%w：当前平台 %s", errPickUnsupported, runtime.GOOS)
	}
}

// validatePickedDir chooser 回来的路径再守一道：非空、绝对、存在且是目录。
func validatePickedDir(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("系统选择框返回空路径")
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("系统选择框返回非绝对路径：%q", p)
	}
	fi, err := os.Stat(p)
	if err != nil {
		return "", fmt.Errorf("所选目录不可读：%q: %v", p, err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("所选不是目录：%q", p)
	}
	return p, nil
}

// darwinPick macOS：osascript 取 POSIX 路径。取消特征为 User canceled/-128。
// MVP 用 AppleScript 版（JXA+Edit 菜单版按需再升级，见 deepseek-harness native 包）。
func darwinPick(ctx context.Context) (string, bool, error) {
	if _, err := exec.LookPath("osascript"); err != nil {
		return "", false, fmt.Errorf("%w：缺 osascript", errPickUnsupported)
	}
	cmd := exec.CommandContext(ctx, "osascript", "-e", "POSIX path of (choose folder)")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		msg := stderr.String()
		if isDarwinCancel(msg) {
			return "", true, nil
		}
		if msg = strings.TrimSpace(msg); msg != "" {
			return "", false, fmt.Errorf("系统选择框失败：%s", firstLine(msg))
		}
		return "", false, fmt.Errorf("系统选择框失败：%v", err)
	}
	trimmed := strings.TrimSpace(stdout.String())
	// 空输出按取消处理（点了取消但无 stderr 的兜底）。
	if trimmed == "" {
		return "", true, nil
	}
	p, err := validatePickedDir(trimmed)
	if err != nil {
		return "", false, err
	}
	return p, false, nil
}

// isDarwinCancel osascript 取消指纹：User canceled 系列或 -128。
func isDarwinCancel(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "user canceled") ||
		strings.Contains(lower, "user cancelled") ||
		strings.Contains(stderr, "-128")
}

// linuxPick Zenity 优先，缺了 fallback KDialog；都没装报 unsupported。
func linuxPick(ctx context.Context) (string, bool, error) {
	if bin, err := exec.LookPath("zenity"); err == nil {
		return runLister(ctx, bin, []string{"--file-selection", "--directory", "--title=选择目录"})
	}
	if bin, err := exec.LookPath("kdialog"); err == nil {
		return runLister(ctx, bin, []string{"--getexistingdirectory"})
	}
	return "", false, fmt.Errorf("%w：需 zenity 或 kdialog", errPickUnsupported)
}

// runLister zenity/kdialog 通用跑法：exit 1 或空输出按取消计。
func runLister(ctx context.Context, bin string, args []string) (string, bool, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		trimmed := strings.TrimSpace(stdout.String())
		if trimmed != "" {
			if p, verr := validatePickedDir(trimmed); verr == nil {
				return p, false, nil
			}
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", true, nil
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", false, fmt.Errorf("系统选择框失败：%s", firstLine(msg))
		}
		return "", true, nil
	}
	trimmed := strings.TrimSpace(stdout.String())
	if trimmed == "" {
		return "", true, nil
	}
	p, err := validatePickedDir(trimmed)
	if err != nil {
		return "", false, err
	}
	return p, false, nil
}

// windowsPick PowerShell FolderBrowserDialog：空输出按取消计。
func windowsPick(ctx context.Context) (string, bool, error) {
	bin, err := exec.LookPath("powershell")
	if err != nil {
		if bin, err = exec.LookPath("pwsh"); err != nil {
			return "", false, fmt.Errorf("%w：缺 powershell/pwsh", errPickUnsupported)
		}
	}
	script := `Add-Type -AssemblyName System.Windows.Forms; ` +
		`$d = New-Object System.Windows.Forms.FolderBrowserDialog; ` +
		`$d.Description = '选择目录'; ` +
		`$d.ShowDialog() | Out-Null; $d.SelectedPath`
	cmd := exec.CommandContext(ctx, bin, "-NoProfile", "-NonInteractive", "-Command", script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		trimmed := strings.TrimSpace(stdout.String())
		if trimmed != "" {
			if p, verr := validatePickedDir(trimmed); verr == nil {
				return p, false, nil
			}
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", false, fmt.Errorf("系统选择框失败：%s", firstLine(msg))
		}
		return "", false, fmt.Errorf("系统选择框失败：%v", err)
	}
	trimmed := strings.TrimSpace(stdout.String())
	if trimmed == "" {
		return "", true, nil
	}
	p, err := validatePickedDir(trimmed)
	if err != nil {
		return "", false, err
	}
	return p, false, nil
}

// firstLine 取首行做错误展示，避免多行 AppleScript 堆栈刷屏。
// 截断走 textutil.TruncRunes（按 rune 防切碎 UTF-8 中文，超长才带 …）。
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return textutil.TruncRunes(s, 200)
}
