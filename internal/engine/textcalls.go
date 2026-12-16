package engine

import (
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// 文本工具调用回捞：部分模型经网关不产出结构化 toolcall，
// 而把调用以文本写在正文里，零结构化调用时按此解析成 toolcall 再走正常工具链，
// 避免“说了没做”静默成功。
//
// 本文件删不得：2026-12-11 曾因“日志统计零触发”被整删一次，
// 结果换模型/换网关立刻复发丢调用。文本回捞天然低频（正常走结构化时零触发是常态），
// 零触发≠无用，它是结构化缺口的最后一道网。以后即使连续零触发也不得删除，
// 最多只做标记收敛，解析器本身必须保留。
//
// 当前收敛两族文本格式，同属一层（loop_run 零结构化调用时先回捞再判成功）：
//  1. atem 系：harness 的 function_calls 文本（invoke/parameter 两层标签，名在标签里）；
//  2. pipe 系：<|close|>tool<|sep|>ID<|tool|><|sep|>JSON（ID 只是调用方内部 id，
//     与本仓工具名无关，正则里按“任意短串”兼容，工具名一律从 JSON 里取）。
//
// 安全口径（两族共用）：
//   - 仅解析注册表内工具，未知工具整块跳过；
//   - 参数按注册表 schema 强转（integer/boolean 转失败整块丢弃，不猜）；
//   - 单条消息最多回捞 maxTextCalls 个；路径问题仍由 tools.dispatch 按 OS 权限兜底。
//
// ID 口径：ToolID 必须全局唯一（消费侧是全 Thread 历史 + 网关 call_id 唯一校验）。
// 透传 hint（pipe 头 ID / atem invoke 名）只做可读前缀，一律追加随机后缀；
// 空/非法 hint 回退 textcall-<hex>。不再按单消息计数，避免跨轮复用 textcall-N。
const maxTextCalls = 8

// newTextCallID 生成全局唯一回捞 ToolID，无状态、不读历史。
func newTextCallID(hint string) string {
	var rnd [8]byte
	if _, err := cryptorand.Read(rnd[:]); err == nil {
		suffix := hex.EncodeToString(rnd[:])
		if h := cleanTextCallHint(hint); h != "" {
			return h + "-" + suffix
		}
		return "textcall-" + suffix
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 16)
	if h := cleanTextCallHint(hint); h != "" {
		return h + "-" + suffix
	}
	return "textcall-" + suffix
}

// cleanTextCallHint 清洗透传 hint 做前缀：仅留字母数字与 _.-，空/超长/非法回空。
func cleanTextCallHint(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 64 {
		return ""
	}
	for _, r := range id {
		if ok := r == '_' || r == '-' || r == '.' || ('0' <= r && r <= '9') || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z'); !ok {
			return ""
		}
	}
	return id
}

const (
	textCallsMarker  = "<atem:function_calls>"
	textInvokeMarker = "<atem:invoke"
)

// 注：闭合标签用拼接写法，避免字面量与外层调用格式冲突。
var (
	textCloseInvoke = "</atem:invoke" + ">"
	textCloseParam  = "</atem:parameter" + ">"
	textInvokeRe    = regexp.MustCompile(`(?s)<atem:invoke\s+name="([^"]+)"\s*>(.*?)` + textCloseInvoke)
	textParamRe     = regexp.MustCompile(`(?s)<atem:parameter\s+name="([^"]+)"\s*>(.*?)` + textCloseParam)
)

// textCallNameAlias 把 harness 侧名字映射到本仓工具名。
var textCallNameAlias = map[string]string{
	"shell": "exec",
}

// textCallParamAlias 把 harness 侧参数名映射到本仓参数名。
var textCallParamAlias = map[string]map[string]string{
	"exec": {"command": "cmd", "workdir": "cwd"},
}

// pipe 系头：<|close|>tool<|sep|>任意ID<|tool|><|sep|>，ID 段按任意短串兼容，
// 工具名不从这里取。ID 只做可读前缀（见 newTextCallID），空回退随机，换行/超长视为误匹配跳过。
var pipeHeadRe = regexp.MustCompile(`<\|close\|>\s*tool\s*<\|sep\|>\s*([\s\S]*?)\s*<\|tool\|>\s*<\|sep\|>`)

// 清洗用正则：atem 整包与纯元数据行。闭合标签一律拼接写法，防与外层调用格式冲突。
var (
	atemCallsRe    = regexp.MustCompile(`(?s)<atem:function_calls>.*?` + "</atem:function_calls" + ">")
	atemMetaLineRe = regexp.MustCompile(`(?m)^\s*(assistant\s+)?to=\S+\s*(⚙️\s*)?(atem:function_calls)?\s*$`)
	blankLinesRe   = regexp.MustCompile(`\n{3,}`)
)

// ParseTextToolCalls 从正文里回捞两族文本格式的工具调用，转成 toolcall 块。
// 无标记直接回 nil；未知工具/类型强转失败的块整块丢弃；超量截断。
func ParseTextToolCalls(text string, reg *tools.Registry) []providers.Block {
	if reg == nil || text == "" {
		return nil
	}
	var out []providers.Block
	out = parseAtemTextCalls(text, reg, out)
	out = parsePipeTextCalls(text, reg, out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseAtemTextCalls 解析 atem 系（invoke/parameter 标签），追加到 out 并受 maxTextCalls 封顶。
// invoke 名未知时（如网关透传的 fn_... 内部 id）按独占参数推断工具，
// 推断成功则保留该 id 做 ToolID，失败整块丢弃。
func parseAtemTextCalls(text string, reg *tools.Registry, out []providers.Block) []providers.Block {
	if !strings.Contains(text, textCallsMarker) && !strings.Contains(text, textInvokeMarker) {
		return out
	}
	for _, m := range textInvokeRe.FindAllStringSubmatch(text, -1) {
		if len(out) >= maxTextCalls {
			break
		}
		rawName := strings.TrimSpace(m[1])
		name := strings.TrimPrefix(rawName, "default.")
		if alias, ok := textCallNameAlias[name]; ok {
			name = alias
		}
		if def, ok := reg.Get(name); ok {
			args, ok := textArgs(m[2], def)
			if !ok {
				continue
			}
			raw, err := json.Marshal(args)
			if err != nil {
				continue
			}
			out = append(out, providers.Block{
				Kind:   "toolcall",
				ToolID: newTextCallID(""),
				Name:   name,
				Args:   string(raw),
			})
			continue
		}
		// 未知 invoke 名：多为 fn_... 内部 id，按参数键独占推断工具名。
		rawParams := collectAtemParams(m[2])
		inferred, ok := inferToolFromParamKeys(rawParams, reg)
		if !ok {
			continue
		}
		def, ok := reg.Get(inferred)
		if !ok {
			continue
		}
		args, ok := coerceAtemStringMap(rawParams, def)
		if !ok {
			continue
		}
		raw, err := json.Marshal(args)
		if err != nil {
			continue
		}
		toolID := newTextCallID(rawName)
		for _, b := range out {
			if b.ToolID == toolID {
				toolID = newTextCallID(rawName)
				break
			}
		}
		out = append(out, providers.Block{
			Kind:   "toolcall",
			ToolID: toolID,
			Name:   inferred,
			Args:   string(raw),
		})
	}
	return out
}

// parsePipeTextCalls 解析 pipe 系（<|close|>tool<|sep|>ID<|tool|><|sep|>JSON），追加到 out。
// ID 只做可读前缀，不做工具名；工具名与参数一律从 JSON 里取（见 resolvePipeToolMap）。
func parsePipeTextCalls(text string, reg *tools.Registry, out []providers.Block) []providers.Block {
	if !strings.Contains(text, "<|close|>") || !strings.Contains(text, "<|tool|>") || !strings.Contains(text, "<|sep|>") {
		return out
	}
	seen := map[string]bool{}
	for _, b := range out {
		seen[b.ToolID] = true
	}
	locs := pipeHeadRe.FindAllStringSubmatchIndex(text, -1)
	for _, loc := range locs {
		if len(out) >= maxTextCalls {
			break
		}
		if len(loc) < 4 {
			continue
		}
		id := strings.TrimSpace(text[loc[2]:loc[3]])
		// ID 只是透传的内部 id：换行/超长视为误匹配跳过，空则回退生成。
		if strings.Contains(id, "\n") || len(id) > 200 {
			continue
		}
		headEnd := loc[1]
		jsonStr, ok := extractJSONFrom(text, headEnd)
		if !ok {
			continue
		}
		var obj any
		if err := json.Unmarshal([]byte(jsonStr), &obj); err != nil {
			continue
		}
		// JSON 数组视为一批调用逐个解析；单个对象走单调用。
		var items []any
		if arr, ok := obj.([]any); ok {
			items = arr
		} else if m, ok := obj.(map[string]any); ok {
			items = []any{m}
		} else {
			continue
		}
		for _, it := range items {
			if len(out) >= maxTextCalls {
				break
			}
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			name, args, ok := resolvePipeToolMap(m, reg)
			if !ok {
				continue
			}
			def, ok := reg.Get(name)
			if !ok {
				continue
			}
			coerced, ok := coercePipeArgs(args, def)
			if !ok {
				continue
			}
			raw, err := json.Marshal(coerced)
			if err != nil {
				continue
			}
			toolID := newTextCallID(id)
			for seen[toolID] {
				toolID = newTextCallID(id)
			}
			seen[toolID] = true
			out = append(out, providers.Block{
				Kind:   "toolcall",
				ToolID: toolID,
				Name:   name,
				Args:   string(raw),
			})
			// 同一 header 只消费一次 JSON：数组已整体展开，后续 item 不再复用该 header。
			// 单 header 多 JSON（如连写两个对象）由下一个 header 匹配处理，不在此贪吃。
			_ = headEnd
		}
	}
	return out
}

// resolvePipeToolMap 从 pipe 系 JSON 对象里取工具名与参数。
// 优先显式名（name/tool/function 等）+ arguments/args 二层；无显式名时按独占参数推断
// （code→codemode、cmd→exec、pattern→grep、task→spawn），path 单独出现因 read/list
// 歧义不推断，宁可丢弃也不猜错工具。
func resolvePipeToolMap(m map[string]any, reg *tools.Registry) (string, map[string]any, bool) {
	lower := map[string]string{}
	for k := range m {
		lower[strings.ToLower(k)] = k
	}
	nameKeys := []string{"name", "tool", "function", "tool_name", "fn", "call", "toolname"}
	var name string
	var nameKey string
	for _, nk := range nameKeys {
		if orig, ok := lower[nk]; ok {
			if s, ok := m[orig].(string); ok {
				cand := strings.TrimSpace(s)
				cand = strings.TrimPrefix(cand, "default.")
				if alias, ok := textCallNameAlias[cand]; ok {
					cand = alias
				}
				if _, ok := reg.Get(cand); ok {
					name = cand
					nameKey = orig
					break
				}
			}
		}
	}
	if name != "" {
		argKeys := []string{"arguments", "args", "input", "params", "parameters", "args_json", "argument", "kwargs"}
		for _, ak := range argKeys {
			if orig, ok := lower[ak]; ok {
				switch v := m[orig].(type) {
				case map[string]any:
					return name, clonePipeMap(v), true
				case string:
					s := strings.TrimSpace(v)
					if s == "" {
						return name, map[string]any{}, true
					}
					var inner any
					if err := json.Unmarshal([]byte(s), &inner); err == nil {
						if im, ok := inner.(map[string]any); ok {
							return name, clonePipeMap(im), true
						}
					}
					// 字符串非 JSON 时只对单参工具做最小包装，其余丢弃不猜。
					if name == "codemode" {
						return name, map[string]any{"code": v}, true
					}
					if name == "exec" {
						return name, map[string]any{"cmd": v}, true
					}
					return "", nil, false
				}
			}
		}
		// 无二层参数：除名字键外的其余键即直参（如 {"name":"codemode","code":"..."}）。
		args := map[string]any{}
		for k, v := range m {
			if k == nameKey {
				continue
			}
			skip := false
			for _, ak := range argKeys {
				if orig, ok := lower[ak]; ok && k == orig {
					skip = true
					break
				}
			}
			if !skip {
				args[k] = v
			}
		}
		return name, args, true
	}
	// 无显式名：按独占参数推断，歧义一律丢弃。
	if _, ok := reg.Get("codemode"); ok {
		if v, ok := m[lowerKey(m, "code")]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return "codemode", map[string]any{"code": v}, true
			}
		}
	}
	if _, ok := reg.Get("exec"); ok {
		if k := lowerKey(m, "cmd"); k != "" {
			return "exec", map[string]any{"cmd": m[k], "cwd": m[lowerKey(m, "cwd")]}, true
		}
		if k := lowerKey(m, "command"); k != "" {
			args := map[string]any{"cmd": m[k]}
			if w := lowerKey(m, "workdir"); w != "" {
				args["cwd"] = m[w]
			} else if w := lowerKey(m, "cwd"); w != "" {
				args["cwd"] = m[w]
			}
			return "exec", args, true
		}
	}
	if _, ok := reg.Get("grep"); ok {
		if k := lowerKey(m, "pattern"); k != "" {
			args := map[string]any{"pattern": m[k]}
			if p := lowerKey(m, "path"); p != "" {
				args["path"] = m[p]
			}
			if l := lowerKey(m, "limit"); l != "" {
				args["limit"] = m[l]
			}
			return "grep", args, true
		}
	}
	if _, ok := reg.Get("spawn"); ok {
		if k := lowerKey(m, "task"); k != "" {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				args := map[string]any{"task": m[k]}
				if t := lowerKey(m, "title"); t != "" {
					args["title"] = m[t]
				}
				if kd := lowerKey(m, "kind"); kd != "" {
					args["kind"] = m[kd]
				}
				return "spawn", args, true
			}
		}
	}
	if _, ok := reg.Get("write"); ok {
		pk, ck := lowerKey(m, "path"), lowerKey(m, "content")
		if pk != "" && ck != "" {
			return "write", map[string]any{"path": m[pk], "content": m[ck]}, true
		}
	}
	if _, ok := reg.Get("edit"); ok {
		pk, okk := lowerKey(m, "path"), lowerKey(m, "oldstring")
		if pk != "" && okk != "" {
			args := map[string]any{"path": m[pk], "oldString": m[okk]}
			if nk := lowerKey(m, "newstring"); nk != "" {
				args["newString"] = m[nk]
			}
			if rk := lowerKey(m, "replaceall"); rk != "" {
				args["replaceAll"] = m[rk]
			}
			return "edit", args, true
		}
	}
	return "", nil, false
}

func lowerKey(m map[string]any, want string) string {
	for k := range m {
		if strings.ToLower(k) == want {
			return k
		}
	}
	return ""
}

func clonePipeMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// coercePipeArgs 按注册表 schema 强转 pipe 系参数：
// JSON 里数字已是 float64、bool 已是 bool，原样保留；
// 文本形态的数字/布尔字符串才转（limit:"20"→20），转失败整块丢弃。
// exec 的 command/workdir 别名在此归一，cwd 空值删除防误传 null。
func coercePipeArgs(args map[string]any, def tools.ToolDef) (map[string]any, bool) {
	if args == nil {
		args = map[string]any{}
	}
	if def.Name == "exec" {
		if v, ok := args["command"]; ok && args["cmd"] == nil {
			args["cmd"] = v
		}
		delete(args, "command")
		if v, ok := args["workdir"]; ok && args["cwd"] == nil {
			args["cwd"] = v
		}
		delete(args, "workdir")
		if v, ok := args["cwd"]; !ok || v == nil || (func() bool { s, ok := v.(string); return ok && strings.TrimSpace(s) == "" })() {
			_ = ok
			delete(args, "cwd")
		}
	}
	var props map[string]any
	if def.Parameters != nil {
		props, _ = def.Parameters["properties"].(map[string]any)
	}
	for k, v := range args {
		switch propType(props, k) {
		case "integer":
			switch n := v.(type) {
			case int:
			case float64:
				if n != float64(int(n)) {
					return nil, false
				}
				args[k] = int(n)
			case string:
				iv, err := strconv.Atoi(strings.TrimSpace(n))
				if err != nil {
					return nil, false
				}
				args[k] = iv
			default:
				return nil, false
			}
		case "boolean":
			switch b := v.(type) {
			case bool:
			case string:
				bv, err := strconv.ParseBool(strings.TrimSpace(b))
				if err != nil {
					return nil, false
				}
				args[k] = bv
			default:
				return nil, false
			}
		}
	}
	// exec.cmd 允许 string 或 []string，其余原样透传，required 缺失交给 dispatch 报错。
	return args, true
}

// extractJSONFrom 从 pos 起跳过空白找第一个 { 或 [，再按括号配平截出完整 JSON。
// 字符串内括号与转义不计数；截断（配平前结束）回 false，调用方整块丢弃。
func extractJSONFrom(s string, pos int) (string, bool) {
	i := pos
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		// markdown 围栏 ```json 兜底：跳过围栏与语言标记，直达括号。
		if strings.HasPrefix(s[i:], "```") {
			nl := strings.Index(s[i:], "\n")
			if nl < 0 {
				return "", false
			}
			i += nl + 1
			continue
		}
		break
	}
	if i >= len(s) || (s[i] != '{' && s[i] != '[') {
		return "", false
	}
	start := i
	depthBrace, depthBracket := 0, 0
	inStr := false
	esc := false
	for ; i < len(s); i++ {
		c := s[i]
		if inStr {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depthBrace++
		case '}':
			depthBrace--
			if depthBrace < 0 {
				return "", false
			}
			if depthBrace == 0 && depthBracket == 0 {
				return s[start : i+1], true
			}
		case '[':
			depthBracket++
		case ']':
			depthBracket--
			if depthBracket < 0 {
				return "", false
			}
			if depthBrace == 0 && depthBracket == 0 {
				return s[start : i+1], true
			}
		}
	}
	return "", false
}

// textArgs 按注册表 schema 组装 atem 系参数：integer/boolean 做强转，转失败整块丢弃；
// 未知键原样透传；required 缺失交给 dispatch 报错。
func textArgs(body string, def tools.ToolDef) (map[string]any, bool) {
	var props map[string]any
	if def.Parameters != nil {
		props, _ = def.Parameters["properties"].(map[string]any)
	}
	args := map[string]any{}
	for _, m := range textParamRe.FindAllStringSubmatch(body, -1) {
		key := strings.TrimSpace(m[1])
		if key == "" {
			continue
		}
		if alias, ok := textCallParamAlias[def.Name][key]; ok {
			key = alias
		}
		if _, dup := args[key]; dup {
			continue
		}
		val := xmlUnescape(strings.TrimSpace(m[2]))
		switch propType(props, key) {
		case "integer":
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return nil, false
			}
			args[key] = n
		case "boolean":
			b, err := strconv.ParseBool(strings.TrimSpace(val))
			if err != nil {
				return nil, false
			}
			args[key] = b
		default:
			args[key] = val
		}
	}
	return args, true
}

// collectAtemParams 收集 atem 系原始参数（键保留原大小写、值已去转义裁边，重复键首胜）。
func collectAtemParams(body string) map[string]string {
	raw := map[string]string{}
	lowerSeen := map[string]bool{}
	for _, m := range textParamRe.FindAllStringSubmatch(body, -1) {
		key := strings.TrimSpace(m[1])
		if key == "" {
			continue
		}
		lk := strings.ToLower(key)
		if lowerSeen[lk] {
			continue
		}
		lowerSeen[lk] = true
		raw[key] = xmlUnescape(strings.TrimSpace(m[2]))
	}
	return raw
}

// inferToolFromParamKeys 按独占参数键推断工具（atem 未知 invoke 名与 pipe 无显式名共用口径）：
// code→codemode、cmd/command→exec、pattern→grep、task→spawn、path+content→write、
// path+oldString→edit；path 单独出现因 read/list 歧义不推断，宁丢不错。
func inferToolFromParamKeys(rawParams map[string]string, reg *tools.Registry) (string, bool) {
	lower := map[string]string{}
	for k, v := range rawParams {
		lower[strings.ToLower(k)] = v
	}
	has := func(k string) (string, bool) {
		v, ok := lower[k]
		return v, ok && strings.TrimSpace(v) != ""
	}
	if _, ok := reg.Get("codemode"); ok {
		if v, ok := has("code"); ok && v != "" {
			return "codemode", true
		}
	}
	if _, ok := reg.Get("exec"); ok {
		if _, ok := has("cmd"); ok {
			return "exec", true
		}
		if _, ok := has("command"); ok {
			return "exec", true
		}
	}
	if _, ok := reg.Get("grep"); ok {
		if _, ok := has("pattern"); ok {
			return "grep", true
		}
	}
	if _, ok := reg.Get("spawn"); ok {
		if _, ok := has("task"); ok {
			return "spawn", true
		}
	}
	if _, ok := reg.Get("write"); ok {
		_, pok := has("path")
		_, cok := has("content")
		if pok && cok {
			return "write", true
		}
	}
	if _, ok := reg.Get("edit"); ok {
		_, pok := has("path")
		_, ook := has("oldstring")
		if pok && ook {
			return "edit", true
		}
	}
	return "", false
}

// coerceAtemStringMap 把 atem 原始字符串参数按注册表 schema 组装强转
// （exec 的 command/workdir 别名在此归一，转失败整块丢弃）。
func coerceAtemStringMap(rawParams map[string]string, def tools.ToolDef) (map[string]any, bool) {
	args := map[string]any{}
	for k, v := range rawParams {
		key := k
		if alias, ok := textCallParamAlias[def.Name][k]; ok {
			key = alias
		} else if def.Name == "exec" {
			lk := strings.ToLower(k)
			if lk == "command" {
				key = "cmd"
			} else if lk == "workdir" {
				key = "cwd"
			}
		}
		if _, dup := args[key]; dup {
			continue
		}
		var props map[string]any
		if def.Parameters != nil {
			props, _ = def.Parameters["properties"].(map[string]any)
		}
		switch propType(props, key) {
		case "integer":
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, false
			}
			args[key] = n
		case "boolean":
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return nil, false
			}
			args[key] = b
		default:
			args[key] = v
		}
	}
	if def.Name == "exec" {
		if v, ok := args["cwd"]; !ok || v == nil || (func() bool { s, ok := v.(string); return ok && strings.TrimSpace(s) == "" })() {
			delete(args, "cwd")
		}
	}
	return args, true
}

// ScrubTextToolCalls 把正文里的两族调用标记清除，只留自然语言。
// 回捞命中或原生调用并存时调用：标记已落成 toolcall 块，原文标记再留就是重复展示，
// 还会随历史反复回带浪费 token。无调用时不得调用（保留失败尝试现场供诊断）。
func ScrubTextToolCalls(s string) string {
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "<atem:") && !strings.Contains(s, "<|close|>") && !strings.Contains(s, "to=") {
		return s
	}
	out := s
	// atem 整包先清（含内外层），残留的单个 invoke 兜底再清。
	out = atemCallsRe.ReplaceAllString(out, "")
	out = textInvokeRe.ReplaceAllString(out, "")
	// pipe 按 span 从后往前删（header+JSON 一并），删前向行内回吞 to= 元数据。
	out = scrubPipeSpans(out)
	// 仅剩元数据的行整行删（to= 目标行、assistant to= 行）。
	out = atemMetaLineRe.ReplaceAllString(out, "")
	// 连续空行压到最多一个空行，首尾裁边。
	out = blankLinesRe.ReplaceAllString(out, "\n\n")
	return strings.TrimSpace(out)
}

// ScrubAssistantBlocks 清 assistant 块序列里的调用标记文本，空文本块直接丢弃，
// 非文本块原样保留。调用方保证有 toolcall 时才调（见 loop_run）。
func ScrubAssistantBlocks(blocks []providers.Block) []providers.Block {
	out := make([]providers.Block, 0, len(blocks))
	for _, b := range blocks {
		if b.Kind != "text" {
			out = append(out, b)
			continue
		}
		cleaned := ScrubTextToolCalls(b.Text)
		if strings.TrimSpace(cleaned) == "" {
			continue
		}
		b.Text = cleaned
		out = append(out, b)
	}
	return out
}

// scrubPipeSpans 删除 pipe 头与其后 JSON（配平截断则只删头），
// 同行紧贴的 to= 元数据前缀一并回吞，保留其前的自然语言。
func scrubPipeSpans(s string) string {
	type span struct{ st, en int }
	var spans []span
	for _, loc := range pipeHeadRe.FindAllStringSubmatchIndex(s, -1) {
		if len(loc) < 2 {
			continue
		}
		st, headEnd := loc[0], loc[1]
		en := headEnd
		if jsEnd, ok := pipeJSONEnd(s, headEnd); ok {
			en = jsEnd
		}
		spans = append(spans, span{st, en})
	}
	// 从后往前删，删前把同行 to= 前缀回吞。
	for i := len(spans) - 1; i >= 0; i-- {
		st, en := spans[i].st, spans[i].en
		if st < 0 || en > len(s) || st >= en {
			continue
		}
		if ls := strings.LastIndex(s[:st], "\n") + 1; ls <= st {
			if ext, ok := extendSpanToMetadata(s, ls, st); ok {
				st = ext
			}
		}
		s = s[:st] + s[en:]
	}
	return s
}

// pipeJSONEnd 从 headEnd 起找 JSON 起点并配平到结尾，回结尾下标（不含）。
// 找不到起点或配平前截断回 false，调用方只删头。
func pipeJSONEnd(s string, headEnd int) (int, bool) {
	i := headEnd
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		if strings.HasPrefix(s[i:], "```") {
			nl := strings.Index(s[i:], "\n")
			if nl < 0 {
				return 0, false
			}
			i += nl + 1
			continue
		}
		break
	}
	if i >= len(s) || (s[i] != '{' && s[i] != '[') {
		return 0, false
	}
	depthBrace, depthBracket := 0, 0
	inStr, esc := false, false
	for j := i; j < len(s); j++ {
		c := s[j]
		if inStr {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depthBrace++
		case '}':
			depthBrace--
			if depthBrace < 0 {
				return 0, false
			}
			if depthBrace == 0 && depthBracket == 0 {
				return j + 1, true
			}
		case '[':
			depthBracket++
		case ']':
			depthBracket--
			if depthBracket < 0 {
				return 0, false
			}
			if depthBrace == 0 && depthBracket == 0 {
				return j + 1, true
			}
		}
	}
	return 0, false
}

// extendSpanToMetadata 若行内 span 起点前只有 to= 元数据（to=ID、齿轮、
// atem:function_calls 裸标签与空白），把起点回吞到 to= 处，保留其前的自然语言。
func extendSpanToMetadata(s string, lineStart, spanStart int) (int, bool) {
	if lineStart < 0 || lineStart >= spanStart || spanStart > len(s) {
		return 0, false
	}
	prefix := s[lineStart:spanStart]
	idx := strings.LastIndex(prefix, "to=")
	if idx < 0 {
		return 0, false
	}
	between := prefix[idx:]
	clean := between
	clean = strings.ReplaceAll(clean, "to=", " ")
	// ID 本体：字母数字与 _.-+# 视为元数据字符。
	for _, r := range []rune(clean) {
		_ = r
	}
	// 逐 token 检查：允许的只有 to=、ID、齿轮、裸标签与标点空白。
	tmp := clean
	tmp = strings.ReplaceAll(tmp, "atem:function_calls", " ")
	tmp = strings.ReplaceAll(tmp, "atem:invoke", " ")
	tmp = strings.ReplaceAll(tmp, "⚙️", " ")
	tmp = strings.ReplaceAll(tmp, "⚙", " ")
	// 去掉 ID 字符与常见标点，剩下的必须全空白。
	var rest strings.Builder
	for _, r := range tmp {
		if r == ' ' || r == '\t' || r == '=' || r == ',' || r == ':' || r == '"' || r == '\'' {
			continue
		}
		if r == '_' || r == '-' || r == '.' || r == '+' || r == '#' || ('0' <= r && r <= '9') || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') {
			continue
		}
		rest.WriteRune(r)
	}
	if strings.TrimSpace(rest.String()) != "" {
		return 0, false
	}
	return lineStart + idx, true
}

// propType 取 schema 里某参数的 type，无定义回空（按 string 透传）。
func propType(props map[string]any, key string) string {
	p, ok := props[key].(map[string]any)
	if !ok {
		return ""
	}
	t, _ := p["type"].(string)
	return t
}

// xmlUnescape 还原 atem 文本参数里最常见的五种转义。
func xmlUnescape(s string) string {
	return strings.NewReplacer(
		"&lt;", "<",
		"&gt;", ">",
		"&quot;", `"`,
		"&apos;", "'",
		"&amp;", "&",
	).Replace(s)
}
