package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/xcrong/tree/internal/session"
)

// Result 是工具执行结果。
type Result struct {
	Output string
	IsErr  bool
}

// Execute 分发执行 read/list/write/exec/edit/grep（主会话口径）。全放行无审批，无路径禁区
// （对齐 pi：工具跑在启动用户 OS 权限上，相对路径锚 CWD + Clean，内外皆允许，以 OS 权限为准）。
// 参数类型严格校验：path/cmd/cwd/content/oldString/newString 到场必须为 string，replaceAll 到场必须为 bool，否则报错。
func Execute(ctx context.Context, t *session.Thread, toolName, argsJSON string) (Result, error) {
	if t == nil {
		return Result{}, fmt.Errorf("Thread is empty")
	}
	return dispatch(ctx, t.Workspaces, threadCWD(t), toolName, argsJSON)
}

// ExecuteSubThread dispatches read/list/write/exec/edit/grep (sub-session variant, same semantics).
// DefaultCWD is implemented per Thread/SubThread; semantics unified: first Workspace fallback, no path bans.
func ExecuteSubThread(ctx context.Context, s *session.SubThread, toolName, argsJSON string) (Result, error) {
	if s == nil {
		return Result{}, fmt.Errorf("Sub-session is empty")
	}
	return dispatch(ctx, s.Workspaces, subThreadCWD(s), toolName, argsJSON)
}

func threadCWD(t *session.Thread) func() (string, error) {
	return func() (string, error) { return t.DefaultCWD() }
}

func subThreadCWD(s *session.SubThread) func() (string, error) {
	return func() (string, error) { return s.DefaultCWD() }
}

// dispatch 为 Thread/子会话共用的分发核：全放行无审批，无路径禁区，以 OS 权限为准。
func dispatch(ctx context.Context, ws []session.Workspace, cwdFn func() (string, error), toolName, argsJSON string) (Result, error) {
	var args map[string]any
	if argsJSON != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return Result{}, fmt.Errorf("Tool args are not JSON: %w", err)
		}
	}
	switch toolName {
	case "read":
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		offset, err := intArg(args, "offset", 0)
		if err != nil {
			return Result{IsErr: true}, err
		}
		limit, err := intArg(args, "limit", readDefaultLimit)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runReadFor(ws, cwdFn, p, offset, limit)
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
		cmds, err := parseExecCmd(args)
		if err != nil {
			return Result{IsErr: true}, err
		}
		cwd, err := stringArg(args, "cwd", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		timeout, err := parseExecTimeout(args)
		if err != nil {
			return Result{IsErr: true}, err
		}
		if len(cmds) == 1 {
			return runExecFor(ctx, ws, cwdFn, cmds[0], cwd, timeout)
		}
		return runExecCmds(ctx, ws, cwdFn, cmds, cwd, timeout)
	case "edit":
		p, err := stringArg(args, "path", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		oldString, err := stringArg(args, "oldString", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		newString, err := stringArg(args, "newString", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		replaceAll, err := boolArg(args, "replaceAll")
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runEditFor(ws, cwdFn, p, oldString, newString, replaceAll)
	case "grep":
		pattern, err := stringArg(args, "pattern", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		limit, err := intArg(args, "limit", grepDefaultLimit)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runGrepFor(ws, cwdFn, pattern, p, limit)
	}
	// Unknown tools are treated as writes (conservative deny): unregistered means a potential
	// write op, not allowlisted; must be explicitly registered before use.
	return Result{}, fmt.Errorf("Unknown tool %s", toolName)
}

// stringArg 取 string 参数：键缺席按缺省返回，值为 nil 视同缺席；
// 到场但非 string（如 number/object）必须报错，避免静默转空串。
func stringArg(args map[string]any, key string, required bool) (string, error) {
	if args == nil {
		if required {
			return "", fmt.Errorf("%s needs a string, missing", key)
		}
		return "", nil
	}
	v, ok := args[key]
	if !ok || v == nil {
		if required {
			return "", fmt.Errorf("%s needs a string, missing", key)
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s needs a string, got %T", key, v)
	}
	if required && strings.TrimSpace(s) == "" && (key == "path" || key == "cmd") {
		return "", fmt.Errorf("%s is empty", key)
	}
	return s, nil
}

// boolArg 取 bool 参数：键缺席/值为 nil 视同缺省 false；
// 到场但非 bool（如 string/number）必须报错，避免静默误读。
func boolArg(args map[string]any, key string) (bool, error) {
	if args == nil {
		return false, nil
	}
	v, ok := args[key]
	if !ok || v == nil {
		return false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s needs a bool, got %T", key, v)
	}
	return b, nil
}

// intArg 取 int 参数：键缺席/值为 nil 视同缺省 def；
// 到场必须为 number（JSON 解为 float64，兼顾 int 系），否则报错；负数钳 0。
func intArg(args map[string]any, key string, def int) (int, error) {
	if args == nil {
		return def, nil
	}
	v, ok := args[key]
	if !ok || v == nil {
		return def, nil
	}
	var n int
	switch x := v.(type) {
	case float64:
		n = int(x)
	case float32:
		n = int(x)
	case int:
		n = x
	case int8:
		n = int(x)
	case int16:
		n = int(x)
	case int32:
		n = int(x)
	case int64:
		n = int(x)
	case uint:
		n = int(x)
	case uint8:
		n = int(x)
	case uint16:
		n = int(x)
	case uint32:
		n = int(x)
	case uint64:
		n = int(x)
	case json.Number:
		parsed, err := x.Int64()
		if err != nil {
			return 0, fmt.Errorf("%s needs a number, got %s", key, x.String())
		}
		n = int(parsed)
	default:
		return 0, fmt.Errorf("%s needs a number, got %T", key, v)
	}
	if n < 0 {
		n = 0
	}
	return n, nil
}
func resolveThreadPath(t *session.Thread, p string) (string, error) {
	return resolveFor(t.Workspaces, threadCWD(t), p)
}

// resolveSubThreadPath 把相对路径锚到子会话 CWD，口径与主会话一致。
func resolveSubThreadPath(s *session.SubThread, p string) (string, error) {
	return resolveFor(s.Workspaces, subThreadCWD(s), p)
}

// resolveFor 为 Thread/子会话共用的路径锚定核：口径一致，相对路径锚 CWD + Clean。
// 对齐 pi：工具跑在启动用户 OS 权限上，不做 Scope/containment/软链二次校验，不设路径禁区，
// 读写同口径，内外皆允许，越界与否以 OS 权限为准。forWrite 历史参数已删，统一即放行。
func resolveFor(ws []session.Workspace, cwdFn func() (string, error), p string) (string, error) {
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
	return filepath.Clean(abs), nil
}

// readDefaultLimit 是 read 缺省按行取的行数；readMaxLimit 为上限钳制。
const (
	readDefaultLimit = 2000
	readMaxLimit     = 5000
)

// readByteLimit 是 read 二进制/超大单行兜底：分页后仍超 64KB 再截一次。
const readByteLimit = 64 << 10

func runReadFor(ws []session.Workspace, cwdFn func() (string, error), p string, offset, limit int) (Result, error) {
	if offset < 0 {
		offset = 0
	}
	if limit < 0 {
		limit = 0
	}
	if limit > readMaxLimit {
		limit = readMaxLimit
	}
	abs, err := resolveFor(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return Result{IsErr: true}, err
	}
	if len(data) == 0 {
		return Result{Output: ""}, nil
	}
	content := string(data)
	// 按行分页：尾换行不另计一行，空文件已提前返回。
	trimmed := strings.TrimSuffix(content, "\n")
	lines := strings.Split(trimmed, "\n")
	total := len(lines)
	if offset >= total {
		return Result{Output: fmt.Sprintf("[Truncated: %d lines total, showing %d-%d]", total, offset, offset)}, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	shown := lines[offset:end]
	out := strings.Join(shown, "\n")
	if end < total {
		out += fmt.Sprintf("\n[Truncated: %d lines total, showing %d-%d]", total, offset, end)
	} else if offset == 0 {
		// Whole file shown at once: return as-is, preserving the trailing newline.
		out = content
	}
	if len(out) > readByteLimit {
		out = out[:readByteLimit] + "\n...[Output truncated, over 64KB]"
	}
	return Result{Output: out}, nil
}

func runWriteFor(ws []session.Workspace, cwdFn func() (string, error), p, content string) (Result, error) {
	if strings.TrimSpace(p) == "" {
		return Result{IsErr: true}, fmt.Errorf("path is empty")
	}
	abs, err := resolveFor(ws, cwdFn, p)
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

func runEditFor(ws []session.Workspace, cwdFn func() (string, error), p, oldString, newString string, replaceAll bool) (Result, error) {
	if strings.TrimSpace(p) == "" {
		return Result{IsErr: true}, fmt.Errorf("path is empty")
	}
	if oldString == "" {
		return Result{IsErr: true}, fmt.Errorf("oldString is empty")
	}
	abs, err := resolveFor(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{IsErr: true}, fmt.Errorf("File %s does not exist, create it with write first", abs)
		}
		return Result{IsErr: true}, err
	}
	orig := string(raw)
	hits := strings.Count(orig, oldString)
	if hits == 0 {
		return Result{IsErr: true}, fmt.Errorf("oldString not found")
	}
	if hits > 1 && !replaceAll {
		return Result{IsErr: true}, fmt.Errorf("Matched %d spots, add replaceAll or more context", hits)
	}
	n := 1
	if replaceAll {
		n = -1
	}
	updated := strings.Replace(orig, oldString, newString, n)
	if err := os.WriteFile(abs, []byte(updated), 0o644); err != nil {
		return Result{IsErr: true}, err
	}
	return Result{Output: truncateOutput([]byte(renderEditDiff(abs, orig, oldString, newString, hits, replaceAll)))}, nil
}

// editDiffMaxHunks 是 edit 输出最多渲染的替换处数量，超出只记数不展开，防超大输出。
const editDiffMaxHunks = 20

// editDiffContext 是 diff 每处替换前后各取的上下文行数。
const editDiffContext = 3

// renderEditDiff 渲染利前端内联的 unified 风格小 diff：
// 首行 `edit {abs} ({k}处)`，随后每处替换各取前后 3 行上下文，
// 上下文 `  `、删 `- `、增 `+ ` 前缀。不返回全文件。
func renderEditDiff(abs, orig, oldString, newString string, hits int, replaceAll bool) string {
	k := 1
	if replaceAll {
		k = hits
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("edit %s (%d spot(s))\n", abs, k))
	offsets := editOffsets(orig, oldString)
	if replaceAll && len(offsets) > editDiffMaxHunks {
		offsets = offsets[:editDiffMaxHunks]
	}
	lines := strings.Split(orig, "\n")
	starts := lineStarts(orig)
	oldLines := strings.Split(oldString, "\n")
	newLines := strings.Split(newString, "\n")
	for i, off := range offsets {
		sLine := offsetToLine(starts, off)
		eLine := sLine
		if len(oldString) > 0 {
			eLine = offsetToLine(starts, off+len(oldString)-1)
		}
		sb.WriteString(fmt.Sprintf("@@ spot %d, line %d @@\n", i+1, sLine+1))
		preFrom := sLine - editDiffContext
		if preFrom < 0 {
			preFrom = 0
		}
		for _, l := range lines[preFrom:sLine] {
			sb.WriteString("  " + l + "\n")
		}
		if sLine == eLine {
			// 同行内替换：整行对照展示，LLM 与前端一眼看出改了哪里。
			sb.WriteString("- " + lines[sLine] + "\n")
			sb.WriteString("+ " + editLineAfter(lines[sLine], off-starts[sLine], oldString, newString) + "\n")
		} else {
			for _, l := range oldLines {
				sb.WriteString("- " + l + "\n")
			}
			if newString != "" {
				for _, l := range newLines {
					sb.WriteString("+ " + l + "\n")
				}
			}
		}
		postTo := eLine + 1 + editDiffContext
		if postTo > len(lines) {
			postTo = len(lines)
		}
		for _, l := range lines[eLine+1 : postTo] {
			sb.WriteString("  " + l + "\n")
		}
	}
	if replaceAll && hits > len(offsets) {
		sb.WriteString(fmt.Sprintf("...%d more spot(s) omitted\n", hits-len(offsets)))
	}
	return sb.String()
}

// editOffsets 返回 oldString 在 orig 中的全部非重叠匹配字节偏移。
func editOffsets(orig, oldString string) []int {
	var out []int
	base := 0
	for {
		i := strings.Index(orig[base:], oldString)
		if i < 0 {
			return out
		}
		out = append(out, base+i)
		base += i + len(oldString)
	}
}

// lineStarts 返回 s 每行行首字节偏移（含首行 0）。
func lineStarts(s string) []int {
	starts := []int{0}
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// offsetToLine 把字节偏移映射到行号（0-based），越界钳到首尾行。
func offsetToLine(starts []int, off int) int {
	if off <= 0 {
		return 0
	}
	lo, hi := 0, len(starts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if starts[mid] <= off {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// editLineAfter 算同行内替换后的整行：行内 [col,col+len(old)) 换成 new。
func editLineAfter(line string, col int, oldString, newString string) string {
	if col < 0 {
		col = 0
	}
	if col > len(line) {
		col = len(line)
	}
	end := col + len(oldString)
	if end > len(line) {
		end = len(line)
	}
	return line[:col] + newString + line[end:]
}

func runListFor(ws []session.Workspace, cwdFn func() (string, error), p string) (Result, error) {
	abs, err := resolveFor(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return Result{IsErr: true}, err
	}
	var sb strings.Builder
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		sb.WriteString(name)
		sb.WriteString("\n")
	}
	return Result{Output: sb.String()}, nil
}

// grepDefaultLimit 是 grep 缺省条数；grepMaxLimit 为上限钳制。
const (
	grepDefaultLimit = 50
	grepMaxLimit     = 200
)

// errGrepTruncated 是 WalkDir 提前停走的哨兵（已凑够 limit 条）。
var errGrepTruncated = errors.New("grep truncated")

func runGrepFor(ws []session.Workspace, cwdFn func() (string, error), pattern, p string, limit int) (Result, error) {
	if strings.TrimSpace(pattern) == "" {
		return Result{IsErr: true}, fmt.Errorf("pattern is empty")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return Result{IsErr: true}, fmt.Errorf("pattern is not a valid regex: %w", err)
	}
	if limit <= 0 {
		limit = grepDefaultLimit
	}
	if limit > grepMaxLimit {
		limit = grepMaxLimit
	}
	base, err := resolveFor(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	if li, err := os.Lstat(base); err == nil && li.Mode()&os.ModeSymlink != 0 {
		if real, err := filepath.EvalSymlinks(base); err == nil {
			base = real
		}
	}
	fi, err := os.Stat(base)
	if err != nil {
		return Result{IsErr: true}, err
	}
	var out []string
	truncated := false
	if !fi.IsDir() {
		grepOneFile(re, base, &out, limit, &truncated)
	} else {
		err = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == ".git" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() && d.Type()&fs.ModeSymlink == 0 {
				return nil
			}
			grepOneFile(re, path, &out, limit, &truncated)
			if truncated {
				return errGrepTruncated
			}
			return nil
		})
		if err != nil && !errors.Is(err, errGrepTruncated) {
			return Result{IsErr: true}, err
		}
	}
	if truncated {
		return Result{Output: strings.Join(out, "\n") + fmt.Sprintf("\n...[Truncated, showing first %d]", limit)}, nil
	}
	return Result{Output: strings.Join(out, "\n")}, nil
}

// grepOneFile 扫单个文件：按行匹配 re，命中记 `abs:行:文本`；含 NUL 整文件丢弃；超 limit 置 truncated 并截到 limit。
func grepOneFile(re *regexp.Regexp, abs string, out *[]string, limit int, truncated *bool) {
	f, err := os.Open(abs)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 256*1024)
	var local []string
	lineNum := 0
	for sc.Scan() {
		lineNum++
		line := sc.Text()
		if strings.Contains(line, "\x00") {
			return
		}
		if re.MatchString(line) {
			local = append(local, fmt.Sprintf("%s:%d:%s", abs, lineNum, line))
			if len(*out)+len(local) > limit {
				*truncated = true
				local = local[:limit-len(*out)]
				break
			}
		}
	}
	if len(local) == 0 {
		return
	}
	*out = append(*out, local...)
}
