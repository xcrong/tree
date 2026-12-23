package tools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

const (
	findDefaultLimit = 1000
	findMaxBytes     = 50 * 1024
)

// runFind 复刻 pi 的 find：spawn `fd` 并流式解析 stdout。
// limit 为调用方解析后的值（缺席应传 findDefaultLimit=1000；<=0 按 pi 钳成 1，因
// fd 把 --max-results 0 当无限制）。pattern 是相对搜索根的 glob，p 为空按 "."。
// 平台差异：假定 fd >=10.5.1（Windows --full-path 已修 #2067），
// 本实现统一走 --full-path 分支，Windows 下按 globset 语义归一化分隔符与元字符；
// fd 二进制与 grep 共用 ensureToolBinary
// （自有目录 → PATH → 官方 release 自动下载缓存，见 toolsmanager.go）。
func runFind(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), pattern, p string, limit int) (Result, error) {
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted")
	}
	cand, err := resolveExisting(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	searchPath := cand.absolutePath

	fdPath, err := ensureToolBinary(ctx, "fd")
	if err != nil {
		return Result{IsErr: true}, err
	}
	// fd treats --max-results 0 as unlimited, so a limit below 1 means 1.
	effectiveLimit := limit
	if effectiveLimit < 1 {
		effectiveLimit = 1
	}
	maxResults := effectiveLimit + 1
	if effectiveLimit == math.MaxInt {
		maxResults = math.MaxInt
	}

	args := []string{"--color=never", "--hidden"}
	// fd normally ignores .gitignore outside git repos, so keep --no-require-git
	// there. Inside repos, use fd's default git-aware behavior so parent .gitignore
	// rules stop at nested repo boundaries.
	if !insideGitRepoFind(searchPath) {
		args = append(args, "--no-require-git")
	}

	spec := buildFindGlob(pattern, searchPath, runtime.GOOS == "windows")

	args = append(args, "--glob", "--max-results", strconv.Itoa(maxResults))
	if spec.fullPath {
		args = append(args, "--full-path")
	}
	if spec.ignoreCase {
		args = append(args, "--ignore-case")
	}
	args = append(args, "--", spec.pattern, searchPath)

	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted")
	}
	cmd := exec.CommandContext(ctx, fdPath, args...)
	configureCmd(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{IsErr: true}, fmt.Errorf("Failed to run fd: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return Result{IsErr: true}, fmt.Errorf("Failed to run fd: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return Result{IsErr: true}, fmt.Errorf("Failed to run fd: %w", err)
	}

	var stderrBuf bytes.Buffer
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(&stderrBuf, stderr)
	}()

	// Results within the limit, stored only up to the first one past the byte cap:
	// truncateHeadFind drops the rest anyway, so they are counted but not kept.
	var storedResults []string
	resultCount := 0
	// Byte size of all results within the limit, each counted with a trailing newline.
	outputBytes := 0
	resultLimitReached := false

	br := bufio.NewReader(stdout)
	for {
		rawLine, readErr := br.ReadString('\n')
		if line := strings.TrimSuffix(strings.TrimSuffix(rawLine, "\n"), "\r"); line != "" {
			result := relativizeFindResultPathFind(line, searchPath)
			if resultCount == effectiveLimit {
				resultLimitReached = true
			} else {
				resultCount++
				if outputBytes-1 <= findMaxBytes {
					storedResults = append(storedResults, result)
				}
				outputBytes += len(result) + 1
			}
		}
		if readErr != nil {
			break
		}
	}
	<-stderrDone
	runErr := cmd.Wait()
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted")
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return Result{IsErr: true}, fmt.Errorf("Failed to run fd: %w", runErr)
		}
	}
	if exitCode != 0 && resultCount == 0 {
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errMsg == "" {
			errMsg = fmt.Sprintf("fd exited with code %d", exitCode)
		}
		return Result{IsErr: true}, errors.New(errMsg)
	}
	if exitCode != 0 {
		slog.Warn("fd 非零退出但已有结果，按已有结果返回", "code", exitCode, "results", resultCount, "stderr", strings.TrimSpace(stderrBuf.String()))
	}
	if resultCount == 0 {
		return Result{Output: "No files found matching pattern"}, nil
	}

	tr := truncateHead(strings.Join(storedResults, "\n"), math.MaxInt, findMaxBytes)
	output := tr.content
	var notices []string
	if resultLimitReached {
		notices = append(notices, fmt.Sprintf("%d results limit reached. Use limit=%d for more, or refine pattern", effectiveLimit, clampedDoubleLimit(effectiveLimit)))
	}
	if tr.truncated {
		notices = append(notices, fmt.Sprintf("%s limit reached", formatSize(findMaxBytes)))
	}
	if len(notices) > 0 {
		output += "\n\n[" + strings.Join(notices, ". ") + "]"
	}
	return Result{Output: output}, nil
}

func insideGitRepoFind(start string) bool {
	cur := start
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

type findGlobSpec struct {
	pattern    string
	fullPath   bool
	ignoreCase bool
}

// buildFindGlob 构造传给 fd 的 --glob 参数及配套开关；isWindows 显式传入以便跨平台单测。
// fd >=10.5.1（#2067）在 Windows 下由 globset::Candidate 将候选路径的 \ 归一为 / 后匹配，
// 且 globset 在 Windows 默认关闭 backslash_escape：\ 一律是路径分隔符而非转义符。
func buildFindGlob(pattern, searchPath string, isWindows bool) findGlobSpec {
	effectivePattern := pattern
	root := searchPath
	if isWindows {
		effectivePattern = strings.ReplaceAll(effectivePattern, `\`, "/")
		root = strings.ReplaceAll(root, `\`, "/")
	}
	// fd's full paths never contain "/./", so "./src/*.ts" would find nothing.
	for strings.HasPrefix(effectivePattern, "./") {
		effectivePattern = effectivePattern[2:]
	}
	isPathPattern := strings.Contains(effectivePattern, "/")
	// fd's smart case: an all-lowercase pattern matches case-insensitively.
	ignoreCase := effectivePattern == strings.ToLower(effectivePattern)
	isRelativePathPattern := isPathPattern && !isAbsFindGlob(effectivePattern, isWindows)

	spec := findGlobSpec{pattern: effectivePattern, fullPath: isPathPattern}
	if isRelativePathPattern {
		if isWindows {
			// 单个前导 \（归一为 /）不是盘符绝对，按搜索根相对处理，避免拼出 "//"。
			effectivePattern = strings.TrimLeft(effectivePattern, "/")
		}
		// 相对路径锚定在搜索根：将转义后的绝对路径作为前缀，
		// 大小写不敏感只由用户 pattern 决定，不受搜索根大小写影响。
		escapedRoot := escapeFindGlob(strings.TrimRight(root, "/"), isWindows)
		spec.pattern = escapedRoot + "/" + effectivePattern
		spec.ignoreCase = ignoreCase
	}
	return spec
}

// isAbsFindGlob 判定 glob 是否为绝对路径；假定 Windows 输入已把 \ 归一为 /。
// path.IsAbs 仅认 POSIX 的 /，会把 C:/... 与 //server/share/... 误判为相对路径。
func isAbsFindGlob(pattern string, isWindows bool) bool {
	if !isWindows {
		return path.IsAbs(pattern)
	}
	if len(pattern) >= 3 && isASCIIAlpha(pattern[0]) && pattern[1] == ':' && pattern[2] == '/' {
		return true
	}
	return strings.HasPrefix(pattern, "//")
}

func isASCIIAlpha(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// escapeFindGlob 转义字面搜索根中的 globset 元字符。
// POSIX 沿用 \ 转义；Windows 下 \ 是路径分隔符且 globset 关闭 backslash_escape，
// 只能用字符类 [...] 表达字面元字符，并把原生 \ 分隔符归一为 /。
func escapeFindGlob(s string, isWindows bool) string {
	var b strings.Builder
	if isWindows {
		s = strings.ReplaceAll(s, `\`, "/")
		for i := 0; i < len(s); i++ {
			switch c := s[i]; c {
			case '*', '?', '[', ']', '{', '}':
				b.WriteByte('[')
				b.WriteByte(c)
				b.WriteByte(']')
			default:
				b.WriteByte(c)
			}
		}
		return b.String()
	}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\', '*', '?', '[', ']', '{', '}':
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// relativizeFindResultPathFind 相对搜索根归一化结果路径，保留目录尾部 "/" 语义。
func relativizeFindResultPathFind(resultPath, searchPath string) string {
	hadTrailingSeparator := strings.HasSuffix(resultPath, string(filepath.Separator))
	if runtime.GOOS == "windows" && strings.HasSuffix(resultPath, "/") {
		hadTrailingSeparator = true
	}
	relativePath := resultPath
	if filepath.IsAbs(resultPath) {
		if rel, err := filepath.Rel(searchPath, resultPath); err == nil {
			relativePath = rel
		}
	}
	if runtime.GOOS == "windows" {
		relativePath = strings.ReplaceAll(relativePath, "\\", "/")
	}
	if hadTrailingSeparator && !strings.HasSuffix(relativePath, "/") {
		relativePath += "/"
	}
	return relativePath
}
