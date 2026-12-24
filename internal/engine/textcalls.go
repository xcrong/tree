package engine

import (
	cryptorand "crypto/rand"
	"encoding/hex"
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

// normalizeArgKey 把参数键归一到本仓参数名（exec: command→cmd、workdir→cwd），大小写不敏感；
// 无别名原样返回。atem 已知名/atem 推断/pipe 三条路径共用这一份口径，不让某条路径自己挑键时
// 把 background/timeout/workdir 静默丢掉。
func normalizeArgKey(defName, key string) string {
	if alias, ok := textCallParamAlias[defName][strings.ToLower(key)]; ok {
		return alias
	}
	return key
}

// blankExecCwd 判 exec.cwd 是否为空值（缺键/nil/空白串）：空 cwd 会误传空目录，两条路径共用删除口径。
func blankExecCwd(v any, ok bool) bool {
	if !ok || v == nil {
		return true
	}
	s, isStr := v.(string)
	return isStr && strings.TrimSpace(s) == ""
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
