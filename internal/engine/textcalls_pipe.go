package engine

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/xcrong/tree/internal/tools"
)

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
		if lowerKey(m, "cmd") != "" || lowerKey(m, "command") != "" {
			// 整块交给 coercePipeArgs：别名归一与 schema 强转与显式名/atem 路径同一口径，
			// cwd/timeout/background 等参数不再被静默丢掉。
			return "exec", clonePipeMap(m), true
		}
	}
	if _, ok := reg.Get("grep"); ok {
		if lowerKey(m, "pattern") != "" {
			// 整块交给 coercePipeArgs（与 exec 推断同一口径）：schema 的 pattern/path/limit/context
			// 全部透传，文本形态的 limit/context 同样按 schema 强转，不再手挑键把 context 丢掉。
			return "grep", clonePipeMap(m), true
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
		pk := lowerKey(m, "path")
		// edit 的 schema 是 {path, edits:[{oldText,newText}]}（pi 口径），
		// 文本回捞仍可能给扁平 oldString/newString，这里包成单元素 edits。
		okk := lowerKey(m, "oldtext")
		if okk == "" {
			okk = lowerKey(m, "oldstring")
		}
		if pk != "" && okk != "" {
			nk := lowerKey(m, "newtext")
			if nk == "" {
				nk = lowerKey(m, "newstring")
			}
			newText := any("")
			if nk != "" {
				newText = m[nk]
			}
			return "edit", map[string]any{
				"path":  m[pk],
				"edits": []any{map[string]any{"oldText": m[okk], "newText": newText}},
			}, true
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
// exec 的 command/workdir 别名在此归一（与 atem 路径共用 normalizeArgKey），cwd 空值删除防误传 null。
func coercePipeArgs(args map[string]any, def tools.ToolDef) (map[string]any, bool) {
	if args == nil {
		args = map[string]any{}
	}
	if def.Name == "exec" {
		for k, v := range args {
			nk := normalizeArgKey(def.Name, k)
			if nk == k {
				continue
			}
			delete(args, k)
			if args[nk] == nil {
				args[nk] = v
			}
		}
		if v, ok := args["cwd"]; blankExecCwd(v, ok) {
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
		case "number":
			switch n := v.(type) {
			case int:
			case float64:
			case string:
				fv, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
				if err != nil {
					return nil, false
				}
				args[k] = fv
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
