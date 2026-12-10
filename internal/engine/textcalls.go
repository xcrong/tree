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

// 文本工具调用回捞：部分模型（Muse/Claude 系经网关常见）不产出结构化 tool_use，
// 而把调用以文本写在正文里（harness 的 atem function_calls 格式）。
// 零结构化调用时按此格式解析成 toolcall 块再走正常工具链，避免“说了没做”静默结束。
//
// 安全口径：
//   - 仅解析注册表内工具（harness 私有 question/skill/subagent 等一律跳过）；
//   - 参数按注册表 schema 强转（文本里全是 string，integer/boolean 转失败整块丢弃，不猜）；
//   - 单条消息最多回捞 maxTextCalls 个；Scope 越界仍由 tools.dispatch 硬拦。
const (
	textCallsMarker  = "<atem:function_calls>"
	textInvokeMarker = "<atem:invoke"
	maxTextCalls     = 8
)

// 注：闭合标签用拼接写法，避免字面量与外层调用格式冲突。
var (
	textCloseInvoke = "</atem:invoke" + ">"
	textCloseParam  = "</atem:parameter" + ">"
	textInvokeRe    = regexp.MustCompile(`(?s)<atem:invoke\s+name="([^"]+)"\s*>(.*?)` + textCloseInvoke)
	textParamRe     = regexp.MustCompile(`(?s)<atem:parameter\s+name="([^"]+)"\s*>(.*?)` + textCloseParam)
)

// textCallNameAlias 把 harness 侧名字映射到本仓工具名（v1 仅 shell 一项）。
var textCallNameAlias = map[string]string{
	"shell": "exec",
}

// textCallParamAlias 把 harness 侧参数名映射到本仓参数名。
var textCallParamAlias = map[string]map[string]string{
	"exec": {"command": "cmd", "workdir": "cwd"},
}

// ParseTextToolCalls 从正文里回捞 harness 文本格式的工具调用，转成 toolcall 块。
// 无标记直接回 nil；未知工具/类型强转失败的块整块丢弃；超量截断。
func ParseTextToolCalls(text string, reg *tools.Registry) []providers.Block {
	if reg == nil || (!strings.Contains(text, textCallsMarker) && !strings.Contains(text, textInvokeMarker)) {
		return nil
	}
	var out []providers.Block
	for _, m := range textInvokeRe.FindAllStringSubmatch(text, -1) {
		if len(out) >= maxTextCalls {
			break
		}
		name := strings.TrimSpace(m[1])
		if strings.HasPrefix(name, "default.") {
			name = strings.TrimPrefix(name, "default.")
		}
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

// textArgs 按注册表 schema 组装参数：integer/boolean 做强转（文本里全是 string），
// 转失败整块丢弃；未知键原样透传（dispatch 只取已知键）；required 缺失交给 dispatch 报错。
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

// xmlUnescape 还原文本参数里最常见的五种转义。
func xmlUnescape(s string) string {
	return strings.NewReplacer(
		"&lt;", "<",
		"&gt;", ">",
		"&quot;", `"`,
		"&apos;", "'",
		"&amp;", "&",
	).Replace(s)
}
