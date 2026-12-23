package tools

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xcrong/tree/internal/domain"
)

// grep 按 pi 口径直接 spawn ripgrep 并消费 --json 事件流。
// 参数全集（供 registry 接线）：pattern, path?, glob?, ignoreCase?, literal?, context?, limit?（default 100）。
const (
	grepRgDefaultLimit = 100
	grepRgMaxBytes     = 50 * 1024
	grepRgMaxLineUnits = 500
)

func clampedDoubleLimit(n int) int {
	if n > math.MaxInt/2 {
		return math.MaxInt
	}
	return n * 2
}

// runGrep 以 ripgrep 的 --json 流实现 pi 语义的 grep。
// p 经现有 resolveFor 锚定后判目录/单文件；ctx 取消立即杀子进程并返回 abort 错误。
func runGrep(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), pattern, p, glob string, ignoreCase, literal bool, context, limit int) (Result, error) {
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	cand, err := resolveExisting(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	searchPath := cand.absolutePath
	fi, err := os.Stat(searchPath)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{IsErr: true}, fmt.Errorf("Path not found: %s", searchPath)
		}
		return Result{IsErr: true}, fmt.Errorf("Could not check %s: %v", searchPath, err)
	}
	isDirectory := fi.IsDir()

	// 先确认目标路径存在再解析/下载 rg，避免无效路径触发不必要的下载。
	rgPath, err := ensureToolBinary(ctx, "rg")
	if err != nil {
		return Result{IsErr: true}, err
	}

	contextValue := 0
	if context > 0 {
		contextValue = context
	}
	effectiveLimit := limit
	if effectiveLimit < 1 {
		effectiveLimit = 1
	}

	// --no-config 隔离 ambient RIPGREP_CONFIG_PATH；rg 的 --glob 以自身 cwd 为根，
	// 故目录搜索时 cwd=searchPath 且目标为 "."，单文件搜索时直接传绝对路径。
	args := []string{"--no-config", "--json", "--line-number", "--color=never", "--hidden"}
	// 与 find 同口径：非 git 工作区补 --no-require-git，否则 rg 16 默认只在检测到 .git 时
	// 才尊重 .gitignore；git 仓内保持默认，让父级 .gitignore 止步于嵌套仓边界。
	if !insideGitRepoFind(searchPath) {
		args = append(args, "--no-require-git")
	}
	if ignoreCase {
		args = append(args, "--ignore-case")
	}
	if literal {
		args = append(args, "--fixed-strings")
	}
	if glob != "" {
		args = append(args, "--glob", stripRgGrepDotSlash(glob))
	}
	if contextValue > 0 {
		args = append(args, "--context", strconv.Itoa(contextValue))
	}
	target := "."
	if !isDirectory {
		target = searchPath
	}
	args = append(args, "--", pattern, target)

	cmd := exec.CommandContext(ctx, rgPath, args...)
	configureCmd(cmd)
	if isDirectory {
		cmd.Dir = searchPath
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{IsErr: true}, fmt.Errorf("Failed to run ripgrep: %v", err)
	}
	if err := cmd.Start(); err != nil {
		return Result{IsErr: true}, fmt.Errorf("Failed to run ripgrep: %v", err)
	}

	var (
		outputLines        []string
		outputBytes        int
		matchCount         int
		matchLimitReached  bool
		linesTruncated     bool
		killedDueToLimit   bool
		lastFile           string
		limitHit           bool
		trailingContextEnd int
		done               bool
	)

	stopChild := func(dueToLimit bool) {
		if cmd.Process != nil && cmd.ProcessState == nil {
			if dueToLimit {
				killedDueToLimit = true
			}
			if cmd.Cancel != nil {
				_ = cmd.Cancel()
			} else {
				_ = cmd.Process.Kill()
			}
		}
	}
	finish := func() {
		done = true
		stopChild(true)
	}
	pushLine := func(filePath string, lineNumber int, lineText string, isMatch bool) {
		lastFile = filePath
		relativePath := formatRgGrepPath(searchPath, filePath, isDirectory)
		// 只剥行尾 \r?\n：行内孤 CR 是内容。
		sanitized := strings.TrimSuffix(strings.TrimSuffix(lineText, "\n"), "\r")
		truncatedText, wasTruncated := truncateLineGrep(sanitized)
		if wasTruncated {
			linesTruncated = true
		}
		sep := byte('-')
		if isMatch {
			sep = ':'
		}
		line := relativePath + string(sep) + strconv.Itoa(lineNumber) + string(sep) + " " + truncatedText
		// 超 50KB 后只计数不存储，等 truncateHead 统一裁断。
		if outputBytes-1 <= grepRgMaxBytes {
			outputLines = append(outputLines, line)
		}
		outputBytes += len(line) + 1
	}

	br := bufio.NewReaderSize(stdout, 64*1024)
	for {
		raw, rerr := br.ReadBytes('\n')
		if len(raw) > 0 && !done {
			line := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
			if strings.TrimSpace(line) != "" {
				var ev rgGrepEvent
				if err := json.Unmarshal([]byte(line), &ev); err != nil {
					slog.Warn("rg --json 行解析失败，跳过", "err", err, "line", fmt.Sprintf("%.200q", line))
				} else {
					isMatch := ev.Type == "match"
					if isMatch || ev.Type == "context" {
						filePath := decodeRgGrepText(ev.Data.Path)
						lineNumber := ev.Data.LineNumber
						if filePath != "" && lineNumber != nil {
							lineText := decodeRgGrepText(ev.Data.Lines)
							if !limitHit {
								pushLine(filePath, *lineNumber, lineText, isMatch)
								if isMatch {
									matchCount++
									if matchCount >= effectiveLimit {
										limitHit = true
										trailingContextEnd = *lineNumber + contextValue
									}
								}
							} else {
								inWindow := filePath == lastFile && *lineNumber <= trailingContextEnd
								// 最后一条匹配的 trailing context 里也可能出现 match：按 context 行展示。
								if inWindow {
									pushLine(filePath, *lineNumber, lineText, false)
								}
								// 只有再出现一条 match 才证明 limit 真的截断了结果。
								if isMatch {
									matchLimitReached = true
								}
								if matchLimitReached && !(inWindow && *lineNumber < trailingContextEnd) {
									finish()
								}
							}
						}
					}
				}
			}
		}
		if rerr != nil {
			if rerr != io.EOF && ctx.Err() == nil {
				stopChild(false)
				_ = cmd.Wait()
				return Result{IsErr: true}, fmt.Errorf("Failed to run ripgrep: %v", rerr)
			}
			break
		}
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return Result{IsErr: true}, fmt.Errorf("Operation aborted: %w", ctx.Err())
	}
	if !killedDueToLimit {
		var code int
		if waitErr != nil {
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				code = ee.ExitCode()
			} else {
				msg := strings.TrimSpace(stderr.String())
				if msg == "" {
					msg = fmt.Sprintf("ripgrep exited with code %v", waitErr)
				}
				return Result{IsErr: true}, errors.New(msg)
			}
		}
		if code != 0 && code != 1 {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = fmt.Sprintf("ripgrep exited with code %d", code)
			}
			return Result{IsErr: true}, errors.New(msg)
		}
	}
	if matchCount == 0 {
		return Result{Output: "No matches found"}, nil
	}

	rawOutput := strings.Join(outputLines, "\n")
	truncation := truncateHead(rawOutput, math.MaxInt, grepRgMaxBytes)
	output := truncation.content
	var notices []string
	if matchLimitReached {
		notices = append(notices, fmt.Sprintf("%d matches limit reached. Use limit=%d for more, or refine pattern", effectiveLimit, clampedDoubleLimit(effectiveLimit)))
	}
	if truncation.truncated {
		notices = append(notices, formatSize(grepRgMaxBytes)+" limit reached")
	}
	if linesTruncated {
		notices = append(notices, fmt.Sprintf("Some lines truncated to %d chars. Use read tool to see full lines", grepRgMaxLineUnits))
	}
	if len(notices) > 0 {
		output += "\n\n[" + strings.Join(notices, ". ") + "]"
	}
	return Result{Output: output}, nil
}

type rgGrepEvent struct {
	Type string     `json:"type"`
	Data rgGrepData `json:"data"`
}

type rgGrepData struct {
	Path       rgGrepText `json:"path"`
	Lines      rgGrepText `json:"lines"`
	LineNumber *int       `json:"line_number"`
}

type rgGrepText struct {
	Text  *string `json:"text"`
	Bytes *string `json:"bytes"`
}

func decodeRgGrepText(t rgGrepText) string {
	if t.Text != nil {
		return *t.Text
	}
	if t.Bytes != nil {
		b, err := base64.StdEncoding.DecodeString(*t.Bytes)
		if err != nil {
			slog.Warn("rg --json base64 字段解码失败", "err", err, "textLen", len(*t.Bytes))
			return ""
		}
		return decodeRgGrepUTF8(b)
	}
	slog.Warn("rg --json 文本字段缺失")
	return ""
}

// decodeRgGrepUTF8 按 Node Buffer.toString("utf-8")（WHATWG UTF-8 decoder）替换非法字节：
// 每个非法字节/最大子序列产出一个 U+FFFD，而非把连续非法字节合成一个。
func decodeRgGrepUTF8(b []byte) string {
	var sb strings.Builder
	codepoint, needed, seen := uint32(0), 0, 0
	lower, upper := byte(0x80), byte(0xBF)
	for i := 0; i < len(b); {
		c := b[i]
		if needed == 0 {
			i++
			switch {
			case c <= 0x7F:
				sb.WriteByte(c)
			case c >= 0xC2 && c <= 0xDF:
				needed, codepoint = 1, uint32(c&0x1F)
			case c >= 0xE0 && c <= 0xEF:
				if c == 0xE0 {
					lower = 0xA0
				} else if c == 0xED {
					upper = 0x9F
				}
				needed, codepoint = 2, uint32(c&0x0F)
			case c >= 0xF0 && c <= 0xF4:
				if c == 0xF0 {
					lower = 0x90
				} else if c == 0xF4 {
					upper = 0x8F
				}
				needed, codepoint = 3, uint32(c&0x07)
			default:
				sb.WriteRune('\uFFFD')
			}
			continue
		}
		if c < lower || c > upper {
			sb.WriteRune('\uFFFD')
			needed, seen, codepoint = 0, 0, 0
			lower, upper = 0x80, 0xBF
			continue // 重新按 lead byte 解释当前字节
		}
		codepoint = (codepoint << 6) | uint32(c&0x3F)
		seen++
		i++
		lower, upper = 0x80, 0xBF
		if seen == needed {
			sb.WriteRune(rune(codepoint))
			needed, seen, codepoint = 0, 0, 0
		}
	}
	if needed != 0 {
		sb.WriteRune('\uFFFD')
	}
	return sb.String()
}

var rgGrepDotSlashRe = regexp.MustCompile(`^(!?)(?:\./)+`)

func stripRgGrepDotSlash(glob string) string {
	return rgGrepDotSlashRe.ReplaceAllString(glob, "$1")
}

func formatRgGrepPath(searchPath, filePath string, isDirectory bool) string {
	if isDirectory {
		resolved := filePath
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(searchPath, resolved)
		}
		relative, err := filepath.Rel(searchPath, filepath.Clean(resolved))
		if err == nil && relative != "" && !strings.HasPrefix(relative, "..") {
			return strings.ReplaceAll(relative, "\\", "/")
		}
	}
	return filepath.Base(filePath)
}

// truncateLineGrep 按 pi 口径截到 500 个 UTF-16 单元并附后缀，
// sliceHead 遇到代理对边界时宁可少截一个单元，不切坏字符。
func truncateLineGrep(line string) (string, bool) {
	units := 0
	cutByte := 0
	for i := 0; i < len(line); {
		r, size := utf8.DecodeRuneInString(line[i:])
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > grepRgMaxLineUnits {
			break
		}
		units += w
		cutByte = i + size
		i += size
	}
	if cutByte == len(line) {
		return line, false
	}
	return line[:cutByte] + "... [truncated]", true
}
