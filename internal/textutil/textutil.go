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
