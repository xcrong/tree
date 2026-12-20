package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

// Result 是工具执行结果。
type Result struct {
	Output string
	IsErr  bool
	// Spilled 表示 Output 已是落盘全文的预览（含 full output 路径）；
	// 引擎据此跳过二次截断，不再靠正文 Contains 判断。
	Spilled bool
}

// Execute 分发执行 read/list/write/exec/edit/grep（Thread口径）。全放行无审批，无路径禁区
// （对齐 pi：工具跑在启动用户 OS 权限上，相对路径锚 CWD + Clean，内外皆允许，以 OS 权限为准）。
// 参数类型严格校验：path/cmd/cwd/content/oldString/newString 到场必须为 string，replaceAll 到场必须为 bool，否则报错。
func Execute(ctx context.Context, t *domain.Thread, toolName, argsJSON string) (Result, error) {
	if t == nil {
		return Result{}, fmt.Errorf("Thread is empty")
	}
	return dispatch(ctx, t.Workspaces, threadCWD(t), toolName, argsJSON)
}

// ExecuteSubThread dispatches read/list/write/exec/edit/grep (SubThread variant, same semantics).
// DefaultCWD is implemented per Thread/SubThread; semantics unified: first Workspace fallback, no path bans.
func ExecuteSubThread(ctx context.Context, s *domain.SubThread, toolName, argsJSON string) (Result, error) {
	if s == nil {
		return Result{}, fmt.Errorf("SubThread is empty")
	}
	return dispatch(ctx, s.Workspaces, subThreadCWD(s), toolName, argsJSON)
}

func threadCWD(t *domain.Thread) func() (string, error) {
	return func() (string, error) { return t.DefaultCWD() }
}

func subThreadCWD(s *domain.SubThread) func() (string, error) {
	return func() (string, error) { return s.DefaultCWD() }
}

// ParseArgsMap 把工具参数 JSON 解成 map（空串=无参数回 nil）：所有工具入口（dispatch/spawn/MCP）
// 共用的唯一解析骨架，各自只包装错误通道。
func ParseArgsMap(argsJSON string) (map[string]any, error) {
	if argsJSON == "" {
		return nil, nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return nil, err
	}
	return args, nil
}

// dispatch 为 Thread/SubThread共用的分发核：全放行无审批，无路径禁区，以 OS 权限为准。
func dispatch(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), toolName, argsJSON string) (Result, error) {
	args, err := ParseArgsMap(argsJSON)
	if err != nil {
		return Result{}, fmt.Errorf("Tool args are not JSON: %w", err)
	}
	switch toolName {
	case "read":
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		offset, err := intArg(args, "offset", 1)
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
		// content 必填：键缺席静默当空串会把已有文件清空（schema 也标 required），
		// 显式 content:"" 仍合法（写空文件是调用方本意）。
		content, err := stringArg(args, "content", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runWriteFor(ws, cwdFn, p, content)
	case "exec":
		// background 只由引擎受理（runTools 顶层特判与 codDispatch 嵌套拦截共用 runBackgroundExec，SubThread 在引擎层拒）：
		// 凡直达 dispatch 的 bg 一律拒（MCP/直调/未被拦截的嵌套），
		// 且 boolArg 严格校验在 dispatch 与 ParseBackgroundExec 两处都做，非 bool 不静默当 false。
		bg, err := boolArg(args, "background")
		if err != nil {
			return Result{IsErr: true}, err
		}
		if bg {
			return Result{IsErr: true, Output: "background exec is only available via a top-level Thread exec call (direct or codemode-nested)"}, fmt.Errorf("background exec is only available via a top-level Thread exec call (direct or codemode-nested)")
		}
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
		context, err := intArg(args, "context", 0)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runGrepFor(ctx, ws, cwdFn, pattern, p, limit, context)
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

// StringArg 取 string 参数（导出别名，engine/mcp 等外部工具入口共用同一类型口径）：
// 键缺席按缺省返回，值为 nil 视同缺席；到场但非 string 必须报错，避免静默转空串。
func StringArg(args map[string]any, key string, required bool) (string, error) {
	return stringArg(args, key, required)
}

// numberArg 取 number 参数：返回（值, 是否到场, error）；float/int/uint/json.Number 类型开关的单一真源。
func numberArg(args map[string]any, key string) (float64, bool, error) {
	if args == nil {
		return 0, false, nil
	}
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	switch x := v.(type) {
	case float64:
		return x, true, nil
	case float32:
		return float64(x), true, nil
	case int:
		return float64(x), true, nil
	case int8:
		return float64(x), true, nil
	case int16:
		return float64(x), true, nil
	case int32:
		return float64(x), true, nil
	case int64:
		return float64(x), true, nil
	case uint:
		return float64(x), true, nil
	case uint8:
		return float64(x), true, nil
	case uint16:
		return float64(x), true, nil
	case uint32:
		return float64(x), true, nil
	case uint64:
		return float64(x), true, nil
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return 0, true, fmt.Errorf("%s needs a number, got %s", key, x.String())
		}
		return f, true, nil
	default:
		return 0, true, fmt.Errorf("%s needs a number, got %T", key, v)
	}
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
// 到场必须为 number（开关在 numberArg），否则报错；负数钳 0。
func intArg(args map[string]any, key string, def int) (int, error) {
	f, ok, err := numberArg(args, key)
	if err != nil {
		return 0, err
	}
	if !ok {
		return def, nil
	}
	n := int(f)
	if n < 0 {
		n = 0
	}
	return n, nil
}

// resolveFor 为 Thread/SubThread共用的路径锚定核：口径一致，相对路径锚 CWD + Clean。
// 对齐 pi：工具跑在启动用户 OS 权限上，不做 Scope/containment/软链二次校验，不设路径禁区，
// 读写同口径，内外皆允许，越界与否以 OS 权限为准。forWrite 历史参数已删，统一即放行。
func resolveFor(ws []domain.Workspace, cwdFn func() (string, error), p string) (string, error) {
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
// 上限与 output.ToolOutputMaxLines 对齐：再大也会在回主上下文时被二次截断，
// 对模型承诺超过它的行数就是假契约。
const (
	readDefaultLimit = 2000
	readMaxLimit     = 2000
)

// readByteLimit 是 read 二进制/超大单行兜底：分页后仍超 64KB 再截一次。
const readByteLimit = 64 << 10

// runReadFor 流式读取：offset 为 1-based 行号（编辑器口径），不把整文件读入内存。
func runReadFor(ws []domain.Workspace, cwdFn func() (string, error), p string, offset, limit int) (Result, error) {
	if offset < 1 {
		offset = 1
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
	f, err := os.Open(abs)
	if err != nil {
		return Result{IsErr: true}, err
	}
	defer f.Close()
	// 留 1KB 给尾注，避免尾注本身把结果顶过 64KB。
	st, err := readFileLinesStream(f, offset, limit, readByteLimit-1024)
	if err != nil {
		return Result{IsErr: true}, err
	}
	if st.total == 0 {
		return Result{Output: ""}, nil
	}
	if offset > st.total {
		return Result{Output: fmt.Sprintf("[Truncated: %d lines total, showing %d-%d]\n[Use offset=1 to continue; full output: %s]", st.total, offset, offset, abs)}, nil
	}
	if st.byteTruncated {
		if len(st.lines) == 0 && st.partial != "" {
			// 第一行就超 64KB：给前缀 + 分块读提示，不假装能按 offset 续读。
			out := st.partial + fmt.Sprintf("\n...[Output truncated, over 64KB on one line; full output: %s; use exec with sed/head to read it in chunks]", abs)
			return Result{Output: out}, nil
		}
		out := strings.Join(st.lines, "\n")
		shownEnd := offset
		next := offset + len(st.lines)
		if len(st.lines) > 0 {
			shownEnd = offset + len(st.lines) - 1
		}
		if st.partialLine > 0 {
			next = st.partialLine
		}
		if len(st.lines) == 0 {
			out = fmt.Sprintf("...[Output truncated, over 64KB; showing lines %d-%d of %d; use offset=%d to continue; full output: %s]", offset, offset, st.total, next, abs)
		} else {
			out += fmt.Sprintf("\n...[Output truncated, over 64KB; showing lines %d-%d of %d; use offset=%d to continue; full output: %s]", offset, shownEnd, st.total, next, abs)
		}
		return Result{Output: out}, nil
	}
	out := strings.Join(st.lines, "\n")
	if len(st.lines) == 0 {
		return Result{Output: fmt.Sprintf("[Truncated: %d lines total, showing %d-%d]\n[Use offset=%d to continue; full output: %s]", st.total, offset, offset, offset, abs)}, nil
	}
	end := offset + len(st.lines) - 1
	if end < st.total {
		out += fmt.Sprintf("\n[Truncated: %d lines total, showing %d-%d]\n[Use offset=%d to continue; full output: %s]", st.total, offset, end, end+1, abs)
	} else if offset == 1 && st.trailingNewline {
		// Whole file shown at once: preserve the trailing newline byte-for-byte.
		out += "\n"
	}
	return Result{Output: out}, nil
}

// readStreamResult 是流式按行读取的结果：只保留选中行，其余行仅计数。
type readStreamResult struct {
	lines           []string
	partial         string
	partialLine     int
	total           int
	trailingNewline bool
	byteTruncated   bool
}

// readFileLinesStream 逐行扫描文件，只把 [offset, offset+limit) 行保留在内存里；
// offset 为 1-based。超 byteBudget 时停止收集并记录截断行号，但继续计数总行数。
func readFileLinesStream(f *os.File, offset, limit, byteBudget int) (readStreamResult, error) {
	var res readStreamResult
	if offset < 1 {
		offset = 1
	}
	if limit < 0 {
		limit = 0
	}
	if byteBudget < 0 {
		byteBudget = 0
	}
	captureUntil := 0
	if limit > 0 {
		captureUntil = offset + limit - 1
	}
	br := bufio.NewReaderSize(f, 64*1024)
	used := 0
	capturing := true
	lineNo := 0
	var lastByte byte
	haveData := false
	for {
		frag, rerr := br.ReadSlice('\n')
		if len(frag) == 0 {
			if rerr == io.EOF || rerr == nil {
				break
			}
			if rerr == bufio.ErrBufferFull {
				continue
			}
			return res, rerr
		}
		lineNo++
		selected := capturing && lineNo >= offset && limit > 0 && lineNo <= captureUntil && !res.byteTruncated
		var lineBuf []byte
		lineTruncated := false
		sep := 0
		if len(res.lines) > 0 {
			sep = 1
		}
		for {
			if len(frag) > 0 {
				haveData = true
				lastByte = frag[len(frag)-1]
				ended := frag[len(frag)-1] == '\n'
				content := frag
				if ended {
					content = frag[:len(frag)-1]
				}
				if selected && !lineTruncated {
					avail := byteBudget - used - sep - len(lineBuf)
					if avail < 0 || (avail == 0 && len(content) > 0) {
						lineTruncated = true
					} else if len(content) > 0 {
						if len(content) <= avail {
							lineBuf = append(lineBuf, content...)
						} else {
							lineBuf = append(lineBuf, content[:avail]...)
							lineTruncated = true
						}
					}
				}
			}
			if rerr == nil || rerr == io.EOF {
				break
			}
			if rerr != bufio.ErrBufferFull {
				return res, rerr
			}
			frag, rerr = br.ReadSlice('\n')
		}
		if selected {
			if lineTruncated {
				res.byteTruncated = true
				res.partialLine = lineNo
				if len(res.lines) == 0 {
					res.partial = string(lineBuf)
				}
				capturing = false
			} else {
				used += len(lineBuf) + sep
				res.lines = append(res.lines, string(lineBuf))
			}
		}
		if limit > 0 && lineNo >= captureUntil {
			capturing = false
		}
		if rerr == io.EOF {
			break
		}
	}
	res.total = lineNo
	res.trailingNewline = haveData && lastByte == '\n'
	return res, nil
}

func runWriteFor(ws []domain.Workspace, cwdFn func() (string, error), p, content string) (Result, error) {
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

func runEditFor(ws []domain.Workspace, cwdFn func() (string, error), p, oldString, newString string, replaceAll bool) (Result, error) {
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
	return Result{Output: renderEditDiff(abs, orig, oldString, newString, hits, replaceAll)}, nil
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

func runListFor(ws []domain.Workspace, cwdFn func() (string, error), p string) (Result, error) {
	abs, err := resolveFor(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return Result{IsErr: true}, err
	}
	total := len(entries)
	if len(entries) > listMaxEntries {
		entries = entries[:listMaxEntries]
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
	if total > len(entries) {
		fmt.Fprintf(&sb, "...[Truncated, showing first %d of %d entries; use exec ls/find for the rest]\n", len(entries), total)
	}
	return Result{Output: sb.String()}, nil
}

// listMaxEntries 是 list 展示条数上限（对齐 Pi ls 的 500 条口径）。
const listMaxEntries = 500

// grepDefaultLimit 是 grep 缺省条数；grepMaxLimit 为上限钳制；grepMaxLineChars 是
// 单条命中行的展示上限（对齐 Pi：超长行截到 500 字符并提示用 read 看全文）。
const (
	grepDefaultLimit = 50
	grepMaxLimit     = 200
	// grepMaxContext 是 context（命中前后各展示几行）的上限钳制。
	grepMaxContext   = 50
	grepMaxLineChars = 500
)

// errGrepTruncated 是 WalkDir 提前停走的哨兵（已凑够 limit 条）。
var errGrepTruncated = errors.New("grep truncated")

// runGrepFor 扫文件：ctx 取消即停走（复用 errGrepTruncated 哨兵提前结束 WalkDir），
// 已产出命中原样返回并附中断尾注。
func runGrepFor(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), pattern, p string, limit, context int) (Result, error) {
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
	if context > grepMaxContext {
		context = grepMaxContext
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
	lineClipped := false
	canceled := false
	if !fi.IsDir() {
		grepOneFile(ctx, re, base, &out, limit, context, &truncated, &lineClipped, &canceled)
	} else {
		err = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				canceled = true
				return errGrepTruncated
			}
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
			grepOneFile(ctx, re, path, &out, limit, context, &truncated, &lineClipped, &canceled)
			if truncated || canceled {
				return errGrepTruncated
			}
			return nil
		})
		if err != nil && !errors.Is(err, errGrepTruncated) {
			return Result{IsErr: true}, err
		}
	}
	notice := ""
	if truncated {
		notice = fmt.Sprintf("\n...[Truncated, showing first %d; use limit=%d for more, or refine pattern]", limit, limit*2)
	}
	if canceled {
		notice += "\n...[Interrupted, results above are partial]"
	}
	if lineClipped {
		notice += fmt.Sprintf("\n...[Some lines truncated to %d chars; use read to see full lines]", grepMaxLineChars)
	}
	return Result{Output: strings.Join(out, "\n") + notice}, nil
}

// grepMaxLineBytes 是 grep 单行读入上限：超长行只留前 1MB 参与匹配/展示，其余读掉不驻留，
// 防无换行的巨大文本文件（minified bundle / 长 base64）被整行读进内存。
const grepMaxLineBytes = 1 << 20

// readLineCapped 按行读且单行最多留 max 字节：over=true 表示该行超限已截断（余下分片只读不存）。
func readLineCapped(br *bufio.Reader, max int) (line string, over bool, err error) {
	var buf []byte
	for {
		frag, rerr := br.ReadSlice('\n')
		if len(frag) > 0 && !over {
			if room := max - len(buf); len(frag) > room {
				if room > 0 {
					buf = append(buf, frag[:room]...)
				}
				over = true
			} else {
				buf = append(buf, frag...)
			}
		}
		if rerr == bufio.ErrBufferFull {
			continue
		}
		return string(buf), over, rerr
	}
}

// grepOneFile 扫单个文件：按行匹配 re，命中记 `abs:行:文本`；含 NUL 整文件丢弃；
// context>0 时每个命中前后各带 context 行（相邻命中的重叠上下文不重复，同一行只产一次）；
// 产出行数（含上下文行）超 limit 置 truncated 并截到 limit；超长行按 grepMaxLineChars 截断并置 lineClipped。
// ctx 取消停扫并置 canceled；单行超 grepMaxLineBytes 置 lineClipped。
// 用 Reader 逐行读而非 Scanner，避免超长行触发 token 上限后静默放弃整个文件。
func grepOneFile(ctx context.Context, re *regexp.Regexp, abs string, out *[]string, limit, context int, truncated, lineClipped, canceled *bool) {
	f, err := os.Open(abs)
	if err != nil {
		return
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	var local []string
	lineNum := 0
	emitted := 0 // 已产出到的行号：before 窗口与 after 行重叠时靠它去重
	afterLeft := 0
	type ctxLine struct {
		num  int
		text string
	}
	before := make([]ctxLine, 0, context)
	// push 产出一行（超长截断）；超 limit 置 truncated 并回 false 叫停。
	push := func(num int, text string) bool {
		shown := text
		if r := []rune(shown); len(r) > grepMaxLineChars {
			shown = string(r[:grepMaxLineChars]) + " ... [truncated]"
			*lineClipped = true
		}
		local = append(local, fmt.Sprintf("%s:%d:%s", abs, num, shown))
		emitted = num
		if len(*out)+len(local) > limit {
			*truncated = true
			if keep := limit - len(*out); keep > 0 {
				local = local[:keep]
			} else {
				local = nil
			}
			return false
		}
		return true
	}
	stop := false
	for !stop {
		if ctx.Err() != nil {
			*canceled = true
			break
		}
		raw, over, rerr := readLineCapped(br, grepMaxLineBytes)
		if over {
			*lineClipped = true
		}
		if len(raw) > 0 {
			lineNum++
			line := strings.TrimSuffix(raw, "\n")
			line = strings.TrimSuffix(line, "\r")
			// 含 NUL 视为二进制整文件丢弃（超 1MB 的行只看前 1MB，NUL 在更后面时可能漏判）。
			if strings.Contains(line, "\x00") {
				return
			}
			matched := re.MatchString(line)
			switch {
			case matched:
				// 先补命中前的空白上下文行，再产出命中行；产过的行由 emitted 跳过。
				for _, b := range before {
					if b.num > emitted && !push(b.num, b.text) {
						stop = true
						break
					}
				}
				if !stop {
					afterLeft = context
					stop = !push(lineNum, line)
				}
			case afterLeft > 0:
				afterLeft--
				stop = !push(lineNum, line)
			}
			// 命中后窗口清空、其余行进滑动窗口：下一个命中能看到紧邻的 context 行。
			if context > 0 {
				if matched {
					before = before[:0]
				} else {
					if len(before) == context {
						before = before[1:]
					}
					before = append(before, ctxLine{num: lineNum, text: line})
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	if len(local) == 0 {
		return
	}
	*out = append(*out, local...)
}
