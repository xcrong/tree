package engine

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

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
const maxTextCalls = 8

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
// 工具名不从这里取。ID 允许空（空则回退 textcall-N），超长视为误匹配跳过。
var pipeHeadRe = regexp.MustCompile(`<\|close\|>\s*tool\s*<\|sep\|>\s*([\s\S]*?)\s*<\|tool\|>\s*<\|sep\|>`)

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
func parseAtemTextCalls(text string, reg *tools.Registry, out []providers.Block) []providers.Block {
	if !strings.Contains(text, textCallsMarker) && !strings.Contains(text, textInvokeMarker) {
		return out
	}
	for _, m := range textInvokeRe.FindAllStringSubmatch(text, -1) {
		if len(out) >= maxTextCalls {
			break
		}
		name := strings.TrimSpace(m[1])
		name = strings.TrimPrefix(name, "default.")
		if alias, ok := textCallNameAlias[name]; ok {
			name = alias
		}
		def, ok := reg.Get(name)
		if !ok {
			continue
		}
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
			ToolID: fmt.Sprintf("textcall-%d", len(out)+1),
			Name:   name,
			Args:   string(raw),
		})
	}
	return out
}

// parsePipeTextCalls 解析 pipe 系（<|close|>tool<|sep|>ID<|tool|><|sep|>JSON），追加到 out。
// ID 只做 ToolID，不做工具名；工具名与参数一律从 JSON 里取（见 resolvePipeToolMap）。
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
			toolID := sanitizePipeID(id, len(out)+1)
			for seen[toolID] {
				toolID = fmt.Sprintf("textcall-%d", len(out)+1)
				// 兜底计数递增防死循环：seen 恒为真时最多绕一圈即跳出。
				break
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

// sanitizePipeID 清洗 pipe 系内部 id 做 ToolID：允许字母数字与 _.-，
// 空/非法回退 textcall-N。调用方另做 seen 去重。
func sanitizePipeID(id string, n int) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Sprintf("textcall-%d", n)
	}
	if len(id) > 128 {
		return fmt.Sprintf("textcall-%d", n)
	}
	for _, r := range id {
		ok := r == '_' || r == '-' || r == '.' || ('0' <= r && r <= '9') || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z')
		if !ok {
			return fmt.Sprintf("textcall-%d", n)
		}
	}
	return id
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
