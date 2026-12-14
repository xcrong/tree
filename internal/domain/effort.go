package domain

import "strings"

// EffortHint 是思考强度非法时的合法档位提示（文案真源，含二进制档 on）。
const EffortHint = "应为空或 on|off|none|minimal|low|medium|high|xhigh|max"

// NormalizeEffort 规范化思考强度：TrimSpace + 小写。
func NormalizeEffort(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// ValidEffort 判断规范化后是否属于已知档位（含空、off、none、on 二进制档）。
func ValidEffort(s string) bool {
	switch NormalizeEffort(s) {
	case "", "off", "none", "on", "minimal", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}
