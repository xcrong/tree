package prompt

import (
	"strings"
	"testing"
)

// Rules 按实际下发工具裁剪：只读子线程不点名写工具，全量口径保持原样。
func TestRulesTrimmedByTools(t *testing.T) {
	ro := Rules([]string{"read", "ls", "grep", "find", "codemode"})
	for _, banned := range []string{"use edit", "use write", "use exec", "builtin editors", "really read or written"} {
		if strings.Contains(ro, banned) {
			t.Errorf("只读 Rules 不应含 %q:\n%s", banned, ro)
		}
	}
	if !strings.Contains(ro, "grep") {
		t.Errorf("只读 Rules 应保留 grep:\n%s", ro)
	}
	full := Rules(nil)
	for _, want := range []string{"use edit", "use write", "use exec", "builtin editors"} {
		if !strings.Contains(full, want) {
			t.Errorf("全量 Rules 应含 %q", want)
		}
	}
}
