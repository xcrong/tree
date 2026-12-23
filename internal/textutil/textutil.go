// Package textutil 是跨层共用的文本原语（rune/字节截断）：prompt/logging/engine/mcp/transport
// 共用同一实现与口径（含 n<=0 守卫，避免负数切片 panic），不各自重写切片逻辑。
package textutil

import "strings"

// HeadRunes 取前 n 个 rune（无后缀）；n<=0 回空串。
func HeadRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// TailRunes 取末尾 n 个 rune（无前缀）；n<=0 回空串。
func TailRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// TruncRunes 按 rune 上限截断：超长回前 n 个 rune + …，否则原样；n<=0 回空串。
func TruncRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// EstimateTokens 保守估算：ASCII 4 字 1 token，CJK/emoji 等非 ASCII 1 字 2 token。
// 中文场景宁可高估早压，也不高估晚压穿 context；压缩切分、转录预算与归档视图共用同一口径。
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	ascii, nonASCII := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			nonASCII++
		}
	}
	return (ascii+3)/4 + nonASCII*2
}

// TruncRunesWithSuffix 按 rune 上限截断并附后缀；capRunes<=0 或未超限时原样返回。
// 压缩转录与归档序列化共用此守卫，避免 capRunes<=0 时只剩截断后缀。
func TruncRunesWithSuffix(s string, capRunes int, suffix string) string {
	if capRunes <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= capRunes {
		return s
	}
	return string(r[:capRunes]) + suffix
}

// HeadRunesByTokens / TailRunesByTokens 按 token 预算取最长前/后缀（rune 二分）；
// budget<=0 回空切片，未超预算原样返回。供归档文本视图与压缩转录共用。
func HeadRunesByTokens(rs []rune, budget int) []rune {
	if budget <= 0 {
		return rs[:0]
	}
	if EstimateTokens(string(rs)) <= budget {
		return rs
	}
	return rs[:maxRunesByTokens(len(rs), budget, func(n int) string { return string(rs[:n]) })]
}

func TailRunesByTokens(rs []rune, budget int) []rune {
	if budget <= 0 {
		return rs[:0]
	}
	if EstimateTokens(string(rs)) <= budget {
		return rs
	}
	return rs[len(rs)-maxRunesByTokens(len(rs), budget, func(n int) string { return string(rs[len(rs)-n:]) }):]
}

// TruncHeadByTokens 按 token 预算取字符串最长前缀；未超预算原样返回。
func TruncHeadByTokens(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if EstimateTokens(s) <= budget {
		return s
	}
	rs := []rune(s)
	return string(rs[:maxRunesByTokens(len(rs), budget, func(n int) string { return string(rs[:n]) })])
}

// maxRunesByTokens 二分找满足 EstimateTokens(slice(n)) <= budget 的最大 n。
func maxRunesByTokens(total, budget int, slice func(n int) string) int {
	lo, hi := 0, total
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if EstimateTokens(slice(mid)) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// TruncBytesPlain 按字节上限纯截断（无标记），尽量不在 rune 中间切断。
func TruncBytesPlain(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	return strings.TrimSpace(s[:n])
}
