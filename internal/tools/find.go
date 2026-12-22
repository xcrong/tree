package tools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
// 平台差异：Windows 下 pi 用 minimatch 兜底 fd <10.5.1 的 --full-path bug，
// 本实现统一走 --full-path 分支；pi 的自动下载 fd 以 PATH 查找 + 安装提示替代。
func runFind(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), pattern, p string, limit int) (Result, error) {
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted")
	}
	cand, err := resolveExisting(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	searchPath := cand.absolutePath

	fdPath, err := findBinaryFind()
	if err != nil {
		return Result{IsErr: true}, err
	}
	// fd treats --max-results 0 as unlimited, so a limit below 1 means 1.
	effectiveLimit := limit
	if effectiveLimit < 1 {
		effectiveLimit = 1
	}

	args := []string{"--color=never", "--hidden"}
	// fd normally ignores .gitignore outside git repos, so keep --no-require-git
	// there. Inside repos, use fd's default git-aware behavior so parent .gitignore
	// rules stop at nested repo boundaries.
	if !insideGitRepoFind(searchPath) {
		args = append(args, "--no-require-git")
	}

	// On Windows `\` is a path separator, on POSIX it stays a glob escape character.
	effectivePattern := pattern
	if runtime.GOOS == "windows" {
		effectivePattern = strings.ReplaceAll(effectivePattern, "\\", "/")
	}
	// fd's full paths never contain "/./", so "./src/*.ts" would find nothing.
	for strings.HasPrefix(effectivePattern, "./") {
		effectivePattern = effectivePattern[2:]
	}
	isPathPattern := strings.Contains(effectivePattern, "/")
	// fd's smart case: an all-lowercase pattern matches case-insensitively.
	ignoreCase := effectivePattern == strings.ToLower(effectivePattern)
	isRelativePathPattern := isPathPattern && !path.IsAbs(effectivePattern)

	args = append(args, "--glob", "--max-results", strconv.Itoa(effectiveLimit+1))
	if isPathPattern {
		args = append(args, "--full-path")
	}
	if isRelativePathPattern {
		escapedRoot := escapeFindGlob(strings.TrimRight(searchPath, "/"))
		effectivePattern = escapedRoot + "/" + effectivePattern
		if ignoreCase {
			args = append(args, "--ignore-case")
		}
	}
	args = append(args, "--", effectivePattern, searchPath)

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
		if line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r")); line != "" {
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
	if resultCount == 0 {
		return Result{Output: "No files found matching pattern"}, nil
	}

	tr := truncateHead(strings.Join(storedResults, "\n"), math.MaxInt, findMaxBytes)
	output := tr.content
	var notices []string
	if resultLimitReached {
		notices = append(notices, fmt.Sprintf("%d results limit reached. Use limit=%d for more, or refine pattern", effectiveLimit, effectiveLimit*2))
	}
	if tr.truncated {
		notices = append(notices, fmt.Sprintf("%s limit reached", formatSize(findMaxBytes)))
	}
	if len(notices) > 0 {
		output += "\n\n[" + strings.Join(notices, ". ") + "]"
	}
	return Result{Output: output}, nil
}

// findBinaryFind 按 pi 的 systemBinaryNames 在 PATH 上找 fd；不自动下载。
func findBinaryFind() (string, error) {
	for _, name := range []string{"fd", "fdfind"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("fd is not available: install fd (sharkdp/fd) or fdfind and add it to PATH")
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

// escapeFindGlob 转义 fd --glob 元字符，与 pi 的 /[\\*?[\]{}]/g → "\\$&" 一致。
func escapeFindGlob(s string) string {
	var b strings.Builder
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
