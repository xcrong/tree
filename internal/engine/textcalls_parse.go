package engine

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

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

// textArgs 按注册表 schema 组装 atem 系参数（已知工具名路径）：直接复用 coerceAtemStringMap，
// 与 atem 推断路径同一份别名归一/schema 强转，不再各自维护一套转义与类型开关。
func textArgs(body string, def tools.ToolDef) (map[string]any, bool) {
	return coerceAtemStringMap(collectAtemParams(body), def)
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
		_, ook := has("oldtext")
		if !ook {
			_, ook = has("oldstring")
		}
		if pok && ook {
			return "edit", true
		}
	}
	return "", false
}

// coerceAtemStringMap 把 atem 原始字符串参数按注册表 schema 组装强转
// （exec 的 command/workdir 别名经 normalizeArgKey 归一，转失败整块丢弃）。
func coerceAtemStringMap(rawParams map[string]string, def tools.ToolDef) (map[string]any, bool) {
	var props map[string]any
	if def.Parameters != nil {
		props, _ = def.Parameters["properties"].(map[string]any)
	}
	args := map[string]any{}
	for k, v := range rawParams {
		key := normalizeArgKey(def.Name, k)
		if _, dup := args[key]; dup {
			continue
		}
		switch propType(props, key) {
		case "integer":
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, false
			}
			args[key] = n
		case "number":
			// schema 声明为 number（exec.timeout 等）：文本按 float64 强转，否则 dispatch 的 numberArg 会报 string。
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return nil, false
			}
			args[key] = f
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
		if v, ok := args["cwd"]; blankExecCwd(v, ok) {
			delete(args, "cwd")
		}
	}
	return args, true
}
