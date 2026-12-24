package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	managedVersionTimeout = 3 * time.Second // 版本探测的独立预算，防止挂死的可执行文件卡住工具解析
	fdMinWindowsVersion   = "10.5.1"        // fd #2067：Windows 路径 glob 在 10.5.1 之前静默失效
	astGrepMinVersion     = "0.51.4"        // 官方 Agent/outline 能力的最小版本
)

var toolVersionRe = regexp.MustCompile(`\b(\d+)\.(\d+)\.(\d+)\b`)

// probeToolVersion 运行 <path> --version 并提取 semver；ctx 取消与探测超时分开报告，
// 使挂死或无效的可执行文件不会让工具解析静默通过或无限等待。
func probeToolVersion(ctx context.Context, path string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = managedVersionTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, path, "--version")
	// 复用进程组口径：超时/取消时杀掉 --version 脚本派生的整组子孙，
	// 避免持住 stdout 管道的后台进程拖到 WaitDelay 才返回。
	configureCmd(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	err := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", fmt.Errorf("Operation aborted: %w", ctxErr)
	}
	if errors.Is(pctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("%s --version timed out after %s: %w", path, timeout, pctx.Err())
	}
	if err != nil {
		return "", fmt.Errorf("%s --version failed: %w", path, err)
	}
	ver, ok := parseToolVersion(out.String())
	if !ok {
		snippet := strings.TrimSpace(out.String())
		if len(snippet) > 160 {
			snippet = snippet[:160]
		}
		return "", fmt.Errorf("cannot parse version from %s --version output %q (need semantic version)", path, snippet)
	}
	return ver, nil
}

func parseToolVersion(output string) (string, bool) {
	line, _, _ := strings.Cut(output, "\n")
	m := toolVersionRe.FindStringSubmatch(line)
	if m == nil {
		return "", false
	}
	return m[0], true
}

func versionAtLeast(got, min string) bool {
	parse := func(s string) ([3]int, bool) {
		var v [3]int
		parts := strings.Split(s, ".")
		if len(parts) != 3 {
			return v, false
		}
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil || n < 0 {
				return v, false
			}
			v[i] = n
		}
		return v, true
	}
	a, okA := parse(got)
	b, okB := parse(min)
	if !okA || !okB {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

// checkManagedToolVersion 对需要门禁的受管二进制执行最低版本检查，
// 覆盖自有缓存、系统 PATH 与新下载：不兼容、无法解析或探测失败均明确报错，绝不默默放行。
func checkManagedToolVersion(ctx context.Context, m *toolManager, spec managedToolSpec, path string) error {
	if !m.needsVersionGate(spec) {
		return nil
	}
	if spec.cmd == "fd" {
		return checkFDWindowsVersion(ctx, m, path)
	}
	return checkASTGrepVersion(ctx, m, path)
}

// checkFDWindowsVersion 对 Windows 上自有缓存与 PATH 中的 fd 做最低版本门禁；
// 不兼容、无法解析或探测失败时返回明确错误（含升级提示），绝不默默放行。
func checkFDWindowsVersion(ctx context.Context, m *toolManager, path string) error {
	raw, err := m.probe(ctx, path)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%s: fd --version timed out while verifying Windows compatibility (need >= %s due to fd #2067)", path, fdMinWindowsVersion)
		}
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("%s: Operation aborted: %w", path, err)
		}
		return fmt.Errorf("%s: %w; upgrade fd to >= %s", path, err, fdMinWindowsVersion)
	}
	ver, ok := parseToolVersion(raw)
	if !ok {
		return fmt.Errorf("%s: cannot verify fd version from %q on Windows (need >= %s due to fd #2067); upgrade fd to >= %s",
			path, strings.TrimSpace(raw), fdMinWindowsVersion, fdMinWindowsVersion)
	}
	if !versionAtLeast(ver, fdMinWindowsVersion) {
		return fmt.Errorf("%s: fd %s on Windows is incompatible (fd #2067 breaks path globs before %s); upgrade fd to >= %s",
			path, ver, fdMinWindowsVersion, fdMinWindowsVersion)
	}
	return nil
}

// checkASTGrepVersion 对全平台的 ast-grep 缓存、PATH 与新下载做最低版本门禁。
func checkASTGrepVersion(ctx context.Context, m *toolManager, path string) error {
	raw, err := m.probe(ctx, path)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("%s: Operation aborted: %w", path, err)
		}
		return fmt.Errorf("%s: %w; upgrade ast-grep to >= %s", path, err, astGrepMinVersion)
	}
	ver, ok := parseToolVersion(raw)
	if !ok {
		return fmt.Errorf("%s: cannot verify ast-grep version from %q; upgrade ast-grep to >= %s",
			path, strings.TrimSpace(raw), astGrepMinVersion)
	}
	if !versionAtLeast(ver, astGrepMinVersion) {
		return fmt.Errorf("%s: ast-grep %s is incompatible (need >= %s); upgrade ast-grep to >= %s",
			path, ver, astGrepMinVersion, astGrepMinVersion)
	}
	return nil
}
