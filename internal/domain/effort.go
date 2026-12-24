package domain

import (
	"fmt"
	"strings"
)

// EffortHint 是思考强度非法时的合法档位提示（文案真源，含二进制档 on）。
const EffortHint = "应为空或 on|off|none|minimal|low|medium|high|xhigh|max"

// validEfforts 是档位白名单的唯一真源（含空、off、none、on 二进制档），
// 校验与下发给前端都从这里取，避免两端各存一份表。
var validEfforts = []string{"", "off", "none", "on", "minimal", "low", "medium", "high", "xhigh", "max"}

// ValidEfforts 返回有效档位白名单副本，供 /api/config/defaults 下发。
func ValidEfforts() []string {
	return append([]string(nil), validEfforts...)
}

// NormalizeEffort 规范化思考强度：TrimSpace + 小写。
func NormalizeEffort(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// ValidEffort 判断规范化后是否属于已知档位（含空、off、none、on 二进制档）。
func ValidEffort(s string) bool {
	n := NormalizeEffort(s)
	for _, v := range validEfforts {
		if n == v {
			return true
		}
	}
	return false
}

// ValidateEffort 规范化并校验思考强度：合法回规范化值，非法回统一错误（附 EffortHint）。
// engine/transport/providers 三处入口的唯一「规范化+校验+文案」真源。
func ValidateEffort(s string) (string, error) {
	n := NormalizeEffort(s)
	if !ValidEffort(n) {
		return n, fmt.Errorf("思考强度非法 %q，%s", n, EffortHint)
	}
	return n, nil
}
