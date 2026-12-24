package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

// ast-grep 官方 Agent 只读面：结构搜索（pattern / inline YAML rule）、规则开发辅助
// （dump AST、对 snippet 测规则）与 outline 结构地图；绝不透传 -r/-U/-i/--custom-languages/--config。
const (
	astGrepDefaultLimit = 100
	astGrepMaxBytes     = 50 * 1024
)

type astGrepPos struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

type astGrepMatch struct {
	Text     string `json:"text"`
	File     string `json:"file"`
	Lines    string `json:"lines"`
	Language string `json:"language"`
	RuleID   string `json:"ruleId"`
	Range    struct {
		Start astGrepPos `json:"start"`
		End   astGrepPos `json:"end"`
	} `json:"range"`
}

// astGrepTarget 与 grep 同口径解析路径：目录搜索 cwd=searchPath 且目标 "."，
// 单文件直接传绝对路径；先确认目标存在再解析工具，避免无效路径触发下载。
func astGrepTarget(ws []domain.Workspace, cwdFn func() (string, error), p string) (string, string, bool, error) {
	cand, err := resolveExisting(ws, cwdFn, p)
	if err != nil {
		return "", "", false, err
	}
	searchPath := cand.absolutePath
	fi, err := os.Stat(searchPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", false, fmt.Errorf("Path not found: %s", searchPath)
		}
		return "", "", false, fmt.Errorf("Could not check %s: %v", searchPath, err)
	}
	isDirectory := fi.IsDir()
	target := "."
	if !isDirectory {
		target = searchPath
	}
	return searchPath, target, isDirectory, nil
}

type astGrepStreamOpts struct {
	bin       string
	args      []string
	stdin     string
	dir       string
	searchDir string
	isDir     bool
	limit     int
}

// runAstGrepStream 逐行消费 --json=stream，达到 limit 即杀掉子进程，
// 避免大库全量扫描；ctx 取消统一回 Operation aborted。
func runAstGrepStream(ctx context.Context, o astGrepStreamOpts) ([]astGrepMatch, bool, error) {
	if ctx.Err() != nil {
		return nil, false, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	cmd := exec.CommandContext(ctx, o.bin, o.args...)
	configureCmd(cmd)
	if o.dir != "" {
		cmd.Dir = o.dir
	}
	if o.stdin != "" {
		cmd.Stdin = strings.NewReader(o.stdin)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, fmt.Errorf("Failed to run ast-grep: %v", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("Failed to run ast-grep: %v", err)
	}

	var (
		matches  []astGrepMatch
		limitHit bool
		killed   bool
	)
	stopChild := func(dueToLimit bool) {
		if cmd.Process != nil && cmd.ProcessState == nil {
			if dueToLimit {
				killed = true
			}
			if cmd.Cancel != nil {
				_ = cmd.Cancel()
			} else {
				_ = cmd.Process.Kill()
			}
		}
	}
	br := bufio.NewReaderSize(stdout, 64*1024)
	for {
		raw, rerr := br.ReadBytes('\n')
		line := strings.TrimSpace(string(raw))
		if line != "" {
			var m astGrepMatch
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				slog.Warn("ast-grep --json=stream 行解析失败，跳过", "err", err, "line", fmt.Sprintf("%.200q", line))
			} else {
				if o.limit > 0 && len(matches) >= o.limit {
					// 只有真的读到第 limit+1 条才证明结果被截断；恰好等于 limit 时不误报。
					limitHit = true
					stopChild(true)
					break
				}
				m.File = formatRgGrepPath(o.searchDir, m.File, o.isDir)
				matches = append(matches, m)
			}
		}
		if rerr != nil {
			if rerr != io.EOF && ctx.Err() == nil {
				stopChild(false)
				_ = cmd.Wait()
				return nil, false, fmt.Errorf("Failed to run ast-grep: %v", rerr)
			}
			break
		}
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, false, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	if !killed && waitErr != nil {
		var ee *exec.ExitError
		msg := strings.TrimSpace(stderr.String())
		// ast-grep run 零匹配时以退出码 1 且无 stderr 结束；这属于“没搜到”而非执行失败。
		if msg == "" && len(matches) == 0 && errors.As(waitErr, &ee) && ee.ExitCode() == 1 {
			return matches, false, nil
		}
		return nil, false, astGrepExitError(waitErr, stderr.String(), "ast-grep")
	}
	return matches, limitHit, nil
}

func runAstGrepCapture(ctx context.Context, bin string, args []string, dir, stdin string) (string, string, error) {
	if ctx.Err() != nil {
		return "", "", fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	configureCmd(cmd)
	if dir != "" {
		cmd.Dir = dir
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return "", "", fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	return stdout.String(), stderr.String(), runErr
}

func astGrepExitError(runErr error, stderr, name string) error {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = fmt.Sprintf("%s exited with %v", name, runErr)
	}
	return errors.New(msg)
}

func astGrepLocation(m astGrepMatch) string {
	start := m.Range.Start.Line + 1
	end := m.Range.End.Line + 1
	loc := m.File + ":" + strconv.Itoa(start)
	if end > start {
		loc += "-" + strconv.Itoa(end)
	}
	return loc
}

func astGrepMatchText(m astGrepMatch) string {
	text := m.Text
	if text == "" {
		text = m.Lines
	}
	return strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
}

func formatAstGrepMatches(matches []astGrepMatch) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %d matches:", len(matches))
	for _, m := range matches {
		sb.WriteString("\n\n")
		sb.WriteString(astGrepLocation(m))
		sb.WriteString("\n")
		sb.WriteString(astGrepMatchText(m))
	}
	return sb.String()
}

func astGrepLimitNotice(limitHit bool, limit int) string {
	if !limitHit {
		return ""
	}
	return fmt.Sprintf("%d matches limit reached. Use limit=%d for more, or refine pattern", limit, clampedDoubleLimit(limit))
}

func finalizeAstGrepOutput(out string, limitHit bool, limit int) string {
	trunc := truncateHead(out, math.MaxInt, astGrepMaxBytes)
	result := trunc.content
	var notices []string
	if notice := astGrepLimitNotice(limitHit, limit); notice != "" {
		notices = append(notices, notice)
	}
	if trunc.truncated {
		notices = append(notices, formatSize(astGrepMaxBytes)+" limit reached")
	}
	if len(notices) > 0 {
		result += "\n\n[" + strings.Join(notices, ". ") + "]"
	}
	return result
}

func runAstGrep(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), pattern, rule, lang, p, glob string, limit int) (Result, error) {
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	if (pattern == "") == (rule == "") {
		return Result{IsErr: true}, fmt.Errorf("ast_grep requires exactly one of pattern or rule")
	}
	searchPath, target, isDir, err := astGrepTarget(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	bin, err := ensureToolBinary(ctx, "ast-grep")
	if err != nil {
		return Result{IsErr: true}, err
	}
	var args []string
	if rule != "" {
		args = []string{"scan", "--inline-rules", rule}
	} else {
		args = []string{"run", "--pattern", pattern}
		if lang != "" {
			args = append(args, "--lang", lang)
		}
	}
	if glob != "" {
		args = append(args, "--globs", stripRgGrepDotSlash(glob))
	}
	args = append(args, "--json=stream", "--color=never", target)

	effectiveLimit := limit
	if effectiveLimit < 1 {
		effectiveLimit = 1
	}
	opts := astGrepStreamOpts{
		bin: bin, args: args, searchDir: searchPath, isDir: isDir, limit: effectiveLimit,
	}
	if isDir {
		opts.dir = searchPath
	}
	matches, limitHit, err := runAstGrepStream(ctx, opts)
	if err != nil {
		return Result{IsErr: true}, err
	}
	if len(matches) == 0 {
		return Result{Output: "No matches found. Zero matches can also mean the pattern/rule AST shape is wrong; verify with ast_grep_test or ast_grep_debug before concluding (exit code alone is not proof of a correct pattern)."}, nil
	}
	return Result{Output: finalizeAstGrepOutput(formatAstGrepMatches(matches), limitHit, effectiveLimit)}, nil
}

func runAstGrepTest(ctx context.Context, rule, code string) (Result, error) {
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	if strings.TrimSpace(rule) == "" {
		return Result{IsErr: true}, fmt.Errorf("rule is required")
	}
	if strings.TrimSpace(code) == "" {
		return Result{IsErr: true}, fmt.Errorf("code is required")
	}
	bin, err := ensureToolBinary(ctx, "ast-grep")
	if err != nil {
		return Result{IsErr: true}, err
	}
	args := []string{"scan", "--inline-rules", rule, "--json=stream", "--color=never", "--stdin"}
	matches, _, err := runAstGrepStream(ctx, astGrepStreamOpts{bin: bin, args: args, stdin: code})
	if err != nil {
		return Result{IsErr: true}, err
	}
	if len(matches) == 0 {
		const msg = "No matches found for the given code and rule. Try adding stopBy: end to your inside/has rule."
		return Result{IsErr: true, Output: msg}, errors.New(msg)
	}
	return Result{Output: finalizeAstGrepOutput(formatAstGrepMatches(matches), false, 0)}, nil
}

func runAstGrepDebug(ctx context.Context, code, lang, format string) (Result, error) {
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	if strings.TrimSpace(code) == "" {
		return Result{IsErr: true}, fmt.Errorf("code is required")
	}
	if strings.TrimSpace(lang) == "" {
		return Result{IsErr: true}, fmt.Errorf("lang is required")
	}
	bin, err := ensureToolBinary(ctx, "ast-grep")
	if err != nil {
		return Result{IsErr: true}, err
	}
	args := []string{"run", "--pattern", code, "--lang", lang, "--debug-query=" + format, "--color=never"}
	_, stderr, runErr := runAstGrepCapture(ctx, bin, args, "", "")
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	// --debug-query 打印完树后故意以非零码退出，故以是否真的产出 Debug 树判定成功。
	text := strings.TrimSpace(stderr)
	if !strings.HasPrefix(text, "Debug ") {
		return Result{IsErr: true}, astGrepExitError(runErr, stderr, "ast-grep")
	}
	trunc := truncateHead(text, math.MaxInt, astGrepMaxBytes)
	out := trunc.content
	if trunc.truncated {
		out += "\n\n[" + formatSize(astGrepMaxBytes) + " limit reached]"
	}
	return Result{Output: out}, nil
}

func runAstOutline(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), p, items, view, typ, match string) (Result, error) {
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	searchPath, target, isDir, err := astGrepTarget(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	bin, err := ensureToolBinary(ctx, "ast-grep")
	if err != nil {
		return Result{IsErr: true}, err
	}
	args := []string{"outline"}
	if items != "" {
		args = append(args, "--items", items)
	}
	if view != "" {
		args = append(args, "--view", view)
	}
	if typ != "" {
		args = append(args, "--type", typ)
	}
	if match != "" {
		args = append(args, "--match", match)
	}
	args = append(args, "--color=never", target)
	dir := ""
	if isDir {
		dir = searchPath
	}
	stdout, stderr, runErr := runAstGrepCapture(ctx, bin, args, dir, "")
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	if runErr != nil {
		return Result{IsErr: true}, astGrepExitError(runErr, stderr, "ast-grep")
	}
	text := strings.TrimSpace(stdout)
	if text == "" || strings.EqualFold(text, "nothing found") {
		return Result{Output: "No outline items found"}, nil
	}
	trunc := truncateHead(text, math.MaxInt, astGrepMaxBytes)
	out := trunc.content
	if trunc.truncated {
		out += "\n\n[" + formatSize(astGrepMaxBytes) + " limit reached]"
	}
	return Result{Output: out}, nil
}
