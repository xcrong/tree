package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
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
	// Image/ImageMIME 是工具结果携带的图片本体：字节由工具层上抛，
	// 引擎负责经 domain.SaveAttachment 落盘并只在 jsonl 写附件引用（永不存 base64）。
	Image     []byte
	ImageMIME string
}

// Execute 分发执行 read/ls/write/exec/edit/grep/find（Thread口径）。全放行无审批，无路径禁区
// （对齐 pi：工具跑在启动用户 OS 权限上，相对路径锚 CWD + Clean，内外皆允许，以 OS 权限为准）。
// 参数类型严格校验：path/cmd/cwd/content 到场必须为 string；edit 的 edits 支持数组/JSON 字符串/单对象。
func Execute(ctx context.Context, t *domain.Thread, toolName, argsJSON string) (Result, error) {
	if t == nil {
		return Result{}, fmt.Errorf("Thread is empty")
	}
	return dispatch(ctx, t.Workspaces, threadCWD(t), toolName, argsJSON)
}

// ExecuteSubThread dispatches read/ls/write/exec/edit/grep/find (SubThread variant, same semantics).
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

// CallDescriptionMaxRunes 是 description 落库/展示的截断上限：schema 要求一句话，
// 模型偶尔写长时截断防统计行与文档流被小作文撑爆。
const CallDescriptionMaxRunes = 80

// CallDescription 从工具参数 JSON 里取 description 首字段（展示/日志/统计共用）：
// 缺失/非 string/解析失败一律回空串——历史调用与 MCP 调用没有它也照常走，不报错。
func CallDescription(argsJSON string) string {
	args, err := ParseArgsMap(argsJSON)
	if err != nil || args == nil {
		return ""
	}
	s, _ := args[CallDescriptionField].(string)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > CallDescriptionMaxRunes {
		s = string(r[:CallDescriptionMaxRunes])
	}
	return s
}

// ParseArgsMap 把工具参数 JSON 解成 map（空串=无参数回 nil）：dispatch/后台 exec/spawn/MCP
// 等 map 形态入口共用此解析，各自只包装错误通道；codemode 直接解自身 code 结构，不走本函数。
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
	NormalizeArgs(toolName, args)
	res, err := dispatchNormalized(ctx, ws, cwdFn, toolName, args)
	if err != nil && IsArgError(err) {
		err = fmt.Errorf("%w%s", err, ArgShapeTail(toolName))
	}
	return res, err
}

func dispatchNormalized(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), toolName string, args map[string]any) (Result, error) {
	switch toolName {
	case "read":
		p, err := stringArg(args, "path", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		offset, offsetPresent, err := numberArg(args, "offset")
		if err != nil {
			return Result{IsErr: true}, err
		}
		limit, limitPresent, err := numberArg(args, "limit")
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runReadFor(ws, cwdFn, p, offset, limit, offsetPresent, limitPresent)
	case "ls":
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		limit, err := intArg(args, "limit", lsDefaultLimit)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runLs(ws, cwdFn, p, limit)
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
		return runWrite(ctx, ws, cwdFn, p, content)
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
		p, edits, err := parseEditArgs(args)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runEdit(ctx, ws, cwdFn, p, edits)
	case "grep":
		pattern, err := stringArg(args, "pattern", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		glob, err := stringArg(args, "glob", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		ignoreCase, err := boolArg(args, "ignoreCase")
		if err != nil {
			return Result{IsErr: true}, err
		}
		literal, err := boolArg(args, "literal")
		if err != nil {
			return Result{IsErr: true}, err
		}
		limit, err := intArg(args, "limit", grepRgDefaultLimit)
		if err != nil {
			return Result{IsErr: true}, err
		}
		context, err := intArg(args, "context", 0)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runGrep(ctx, ws, cwdFn, pattern, p, glob, ignoreCase, literal, context, limit)
	case "find":
		pattern, err := stringArg(args, "pattern", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		limit, err := intArg(args, "limit", findDefaultLimit)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runFind(ctx, ws, cwdFn, pattern, p, limit)
	case "ast_grep":
		pattern, err := stringArg(args, "pattern", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		rule, err := stringArg(args, "rule", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		lang, err := stringArg(args, "lang", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		glob, err := stringArg(args, "glob", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		limit, err := intArg(args, "limit", astGrepDefaultLimit)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runAstGrep(ctx, ws, cwdFn, pattern, rule, lang, p, glob, limit)
	case "ast_grep_test":
		rule, err := stringArg(args, "rule", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		code, err := stringArg(args, "code", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runAstGrepTest(ctx, rule, code)
	case "ast_grep_debug":
		code, err := stringArg(args, "code", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		lang, err := stringArg(args, "lang", true)
		if err != nil {
			return Result{IsErr: true}, err
		}
		format, err := enumArg(args, "format", "cst", "cst", "ast", "pattern", "sexp")
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runAstGrepDebug(ctx, code, lang, format)
	case "ast_outline":
		p, err := stringArg(args, "path", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		items, err := enumArg(args, "items", "auto", "auto", "structure", "exports", "imports", "all")
		if err != nil {
			return Result{IsErr: true}, err
		}
		view, err := enumArg(args, "view", "auto", "auto", "names", "signatures", "digest", "expanded")
		if err != nil {
			return Result{IsErr: true}, err
		}
		typ, err := stringArg(args, "type", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		match, err := stringArg(args, "match", false)
		if err != nil {
			return Result{IsErr: true}, err
		}
		return runAstOutline(ctx, ws, cwdFn, p, items, view, typ, match)
	}
	// Unknown tools are treated as writes (conservative deny): unregistered means a potential
	// write op, not allowlisted; must be explicitly registered before use.
	return Result{}, fmt.Errorf("Unknown tool %s", toolName)
}

func enumArg(args map[string]any, key, def string, allowed ...string) (string, error) {
	v, err := stringArg(args, key, false)
	if err != nil {
		return "", err
	}
	if v == "" {
		return def, nil
	}
	for _, a := range allowed {
		if v == a {
			return v, nil
		}
	}
	return "", argErrf("%s must be one of %s, got %q", key, strings.Join(allowed, "|"), v)
}

// argKeyList 回显本次调用实际带的参数键（排序、逗号分隔）：模型最常见的错是键名猜错
// （实测 exec 传 command/code 而非 cmd，占 exec 调用 0.9%），只报 "missing" 无法自纠。
func argKeyList(args map[string]any) string {
	if len(args) == 0 {
		return "(none)"
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

// stringArg 取 string 参数：键缺席按缺省返回，值为 nil 视同缺席；
// 到场但非 string（如 number/object）必须报错，避免静默转空串。
func stringArg(args map[string]any, key string, required bool) (string, error) {
	if args == nil {
		if required {
			return "", argErrf("%s needs a string, missing (got keys: %s)", key, argKeyList(args))
		}
		return "", nil
	}
	v, ok := args[key]
	if !ok || v == nil {
		if required {
			return "", argErrf("%s needs a string, missing (got keys: %s)", key, argKeyList(args))
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", argErrf("%s needs a string, got %T", key, v)
	}
	if required && strings.TrimSpace(s) == "" && (key == "path" || key == "cmd" || key == "pattern") {
		return "", argErrf("%s is empty", key)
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
			return 0, true, argErrf("%s needs a number, got %s", key, x.String())
		}
		return f, true, nil
	default:
		return 0, true, argErrf("%s needs a number, got %T", key, v)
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
		return false, argErrf("%s needs a bool, got %T", key, v)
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

// resolveFor 为 Thread/SubThread共用的路径锚定核：与 read/ls/grep/find 共用 normalizeReadPath
// 的 ~ 与 file:// 归一化语义，相对路径锚 CWD + Clean（不做候选拼写变体探测）。
// 对齐 pi：工具跑在启动用户 OS 权限上，不做 Scope/containment/软链二次校验，不设路径禁区，
// 内外皆允许，越界与否以 OS 权限为准。forWrite 历史参数已删，统一即放行。
func resolveFor(ws []domain.Workspace, cwdFn func() (string, error), p string) (string, error) {
	baseDir, err := baseCWDFor(ws, cwdFn)
	if err != nil {
		return "", err
	}
	if p == "" {
		p = "."
	}
	return resolveReadPath(p, baseDir)
}
