package domain

import (
	"strings"
	"testing"
)

// TestSuperPreambleReadsSummaryBeforeTreeRead 锁住 Super 的 done 块处理指引：
// done 块带的 threadSummary 通常够用，信息不够才 tree_read，不得再一上来就催 tree_read 复读。
func TestSuperPreambleReadsSummaryBeforeTreeRead(t *testing.T) {
	p := Capability(true, KindSuper).Preamble
	for _, want := range []string{"its threadSummary (the Thread's own summary) is usually enough to act on", "only tree_read when it is not enough"} {
		if !strings.Contains(p, want) {
			t.Fatalf("Super preamble 应含 %q", want)
		}
	}
	if strings.Contains(p, "when one arrives, read the thread (tree_read)") {
		t.Fatal("Super preamble 不应再要求 done block 到达即 tree_read 复读")
	}
}
