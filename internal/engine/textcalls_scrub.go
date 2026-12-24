package engine

import (
	"strings"

	"github.com/xcrong/tree/internal/providers"
)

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
