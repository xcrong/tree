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

// Execute 分发执行 read/list/write/exec/edit/grep（主会话口径）。全放行无审批；唯一硬拦是写越界
// （写只限 Workspace 内或临时目录；纯读 read/list/grep 全放开，跨仓允许）。
// 参数类型严格校验：path/cmd/cwd/content/oldString/newString 到场必须为 string，replaceAll 到场必须为 bool，否则报错。
func Execute(ctx context.Context, t *session.Thread, toolName, argsJSON string) (Result, error) {
	if t == nil {
		return Result{}, fmt.Errorf("Thread 为空")
	}
	return dispatch(ctx, t.Workspaces, threadCWD(t), toolName, argsJSON)
}

// ExecuteSubThread 分发执行 read/list/write/exec/edit/grep（子会话口径，与 Execute 同口径）。
// DefaultCWD 已按 Thread/SubThread 各自实现，此处取并集语义一致：只读回退首个 Workspace，写校验不变。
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

// dispatch 为 Thread/子会话共用的分发核：纯读全放开，写越界（Workspace 外且非临时目录）是唯一硬拦。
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
		cmd, err := stringArg(args, "cmd", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		cwd, err := stringArg(args, "cwd", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runExecFor(ctx, ws, cwdFn, cmd, cwd)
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
		return false, fmt.Errorf("%s 需 bool，实际为 %T", key, v)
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
			return 0, fmt.Errorf("%s 需 number，实际为 %s", key, x.String())
		}
		n = int(parsed)
	default:
		return 0, fmt.Errorf("%s 需 number，实际为 %T", key, v)
	}
	if n < 0 {
		n = 0
	}
	return n, nil
}
func resolveThreadPath(t *session.Thread, p string, forWrite bool) (string, error) {
	return resolveFor(t.Workspaces, threadCWD(t), p, forWrite)
}

// resolveSubThreadPath 把相对路径锚到子会话 CWD，口径与主会话一致。
func resolveSubThreadPath(s *session.SubThread, p string, forWrite bool) (string, error) {
	return resolveFor(s.Workspaces, subThreadCWD(s), p, forWrite)
}

// resolveFor 为 Thread/子会话共用的路径锚定核：口径一致，取并集即遍历全部 Workspace。
// forWrite=false（纯读：read/list/grep）跳过 Scope containment，直接返回锚定后绝对路径，跨仓允许。
// forWrite=true（写：write/edit）只认写 Workspace（跳过只读 Workspace），命中后对 EvalSymlinks 结果做
// 二次 containment 检查，防 .. 与软链逃逸；Workspace 之外另放行 os.TempDir（含软链解引用，如 /tmp→/private/tmp）。
// 锚定用读锁放宽：无可写 Workspace（如全只读）时退到首个 Workspace 锚定相对路径。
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
	if !forWrite {
		return abs, nil
	}
	// 写口径：Workspace 内（含 Scope 与软链二次校验）或临时目录下，否则拒绝。
	// 只读优先：落入只读 Workspace 有效范围的写直接拒绝，不被临时目录放行吞掉
	// （测试 Workspace 常建在系统临时目录下，生产临时会话亦然）。
	readonlyHit := false
	for _, w := range ws {
		if w.Path == "" {
			continue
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
		if w.ReadOnly {
			readonlyHit = true
			continue
		}
		return abs, nil
	}
	if readonlyHit {
		return "", fmt.Errorf("路径 %s 只读：所在 Workspace 为只读", p)
	}
	if underTempDir(abs) {
		return abs, nil
	}
	return "", fmt.Errorf("路径 %s 越界：写只限 Workspace 内或临时目录", p)
}

// underTempDir 判 abs 是否落在 os.TempDir 内：两侧都经 derefAbs 解引用，
// 兼容 /tmp→/private/tmp 类软链；写新文件（目标不存在）时对最近已存在祖先解引用后拼接余下部分判定。
func underTempDir(abs string) bool {
	tmp := os.TempDir()
	if tmp == "" {
		return false
	}
	real := derefAbs(abs)
	for _, root := range []string{filepath.Clean(tmp), derefAbs(tmp)} {
		if root == "" {
			continue
		}
		if real == root || strings.HasPrefix(real, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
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
	abs, err := resolveFor(ws, cwdFn, p, false)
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
		return Result{Output: fmt.Sprintf("[截断，共%d行，已示%d-%d]", total, offset, offset)}, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	shown := lines[offset:end]
	out := strings.Join(shown, "\n")
	if end < total {
		out += fmt.Sprintf("\n[截断，共%d行，已示%d-%d]", total, offset, end)
	} else if offset == 0 {
		// 整文件一次示完：原样返回，保住尾换行，小文件行为不变。
		out = content
	}
	if len(out) > readByteLimit {
		out = out[:readByteLimit] + "\n...[输出截断，已超64KB]"
	}
	return Result{Output: out}, nil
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

func runEditFor(ws []session.Workspace, cwdFn func() (string, error), p, oldString, newString string, replaceAll bool) (Result, error) {
	if strings.TrimSpace(p) == "" {
		return Result{IsErr: true}, fmt.Errorf("path 为空")
	}
	if oldString == "" {
		return Result{IsErr: true}, fmt.Errorf("oldString 为空")
	}
	abs, err := resolveFor(ws, cwdFn, p, true)
	if err != nil {
		return Result{IsErr: true}, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{IsErr: true}, fmt.Errorf("文件 %s 不存在，请用 write 新建", abs)
		}
		return Result{IsErr: true}, err
	}
	orig := string(raw)
	hits := strings.Count(orig, oldString)
	if hits == 0 {
		return Result{IsErr: true}, fmt.Errorf("未找到 oldString")
	}
	if hits > 1 && !replaceAll {
		return Result{IsErr: true}, fmt.Errorf("匹配 %d 处，需加 replaceAll 或补更多上下文", hits)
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
	sb.WriteString(fmt.Sprintf("edit %s (%d处)\n", abs, k))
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
		sb.WriteString(fmt.Sprintf("@@ 第%d处 第%d行 @@\n", i+1, sLine+1))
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
		sb.WriteString(fmt.Sprintf("...还有 %d 处省略\n", hits-len(offsets)))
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
		return Result{IsErr: true}, fmt.Errorf("pattern 为空")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return Result{IsErr: true}, fmt.Errorf("pattern 非法正则: %w", err)
	}
	if limit <= 0 {
		limit = grepDefaultLimit
	}
	if limit > grepMaxLimit {
		limit = grepMaxLimit
	}
	base, err := resolveFor(ws, cwdFn, p, false)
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
			if _, err := resolveFor(ws, cwdFn, path, false); err != nil {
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
		return Result{Output: strings.Join(out, "\n") + fmt.Sprintf("\n...[截断，仅示前%d条]", limit)}, nil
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
