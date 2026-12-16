//go:build unix

package transport

// 握手尺寸仲裁/槽位隔离两条测试从 http_terminal_test.go 按主题拆出（单文件 <1000 行）。

import (
	"testing"
	"time"
)

func TestTerminalHandshakeSizeArbitration(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)

	first := dialTap(ctx, t, url+"?cols=100&rows=30")
	if v := first.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("首 attach 没收到 snapshot: %+v", v.controls)
	}
	second := dialTap(ctx, t, url+"?cols=120&rows=40")
	if v := second.until(func(v tapView) bool { return v.writable(true) }, 5*time.Second); !v.writable(true) {
		t.Fatalf("后 attach 没拿到写权: %+v", v.controls)
	}
	if v := first.until(func(v tapView) bool { return v.writable(false) }, 5*time.Second); !v.writable(false) {
		t.Fatalf("先 attach 没收到 writable:false: %+v", v.controls)
	}

	// 后连者握手尺寸已定 PTY 大小。
	second.sendWrite(1, "stty size\n")
	if v := second.until(func(v tapView) bool { return v.hasBin("40 120") }, 5*time.Second); !v.hasBin("40 120") {
		t.Fatalf("后 attach 握手尺寸未生效（非 40 120）: %q", v.bin)
	}
	// 先者已非属主：其 resize 被 read-only 拒，不改尺寸。
	first.sendResize(1, 100, 30)
	v := first.until(func(v tapView) bool { return len(v.acks()) >= 1 }, 5*time.Second)
	if r := v.refusals()[1]; r != "read-only" {
		t.Fatalf("非属主 attach resize refusal=%q，期望 read-only", r)
	}

	// 先者 claim 夺回写权并 resize：尺寸转回其尺寸。
	first.sendText(terminalMsg{Type: "claim"})
	if v := second.until(func(v tapView) bool { return v.writable(false) }, 5*time.Second); !v.writable(false) {
		t.Fatalf("claim 后后 attach 没收到 writable:false: %+v", v.controls)
	}
	first.sendResize(2, 100, 30)
	first.sendWrite(3, "stty size\n")
	v = first.until(func(v tapView) bool { return v.hasBin("30 100") }, 5*time.Second)
	if !v.hasBin("30 100") {
		t.Fatalf("claim+resize 后尺寸没转回 30 100: %q", v.bin)
	}
}

// TestTerminalHandshakeSizeSlotIsolation 槽位隔离：tab 实例与 right:2 各带不同握手尺寸，互不影响、输出不串槽。
func TestTerminalHandshakeSizeSlotIsolation(t *testing.T) {
	srv, _, ctx, url := terminalTestServer(t)
	id := terminalThreadID(url)

	mainTap := dialTap(ctx, t, url+"?cols=100&rows=30")
	if v := mainTap.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("主槽没收到 snapshot: %+v", v.controls)
	}
	slot2 := dialTap(ctx, t, url+"?slot=right:2&cols=120&rows=40")
	if v := slot2.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("right:2 没收到 snapshot: %+v", v.controls)
	}

	mainInst := terminalInstanceFor(srv, url)
	slot2Inst := terminalInstanceByKey(srv, terminalInstanceKey(id, "right:2"))
	if mainInst == nil || slot2Inst == nil || mainInst == slot2Inst {
		t.Fatalf("tab/right 实例异常: tab=%v right=%v 同实例=%v", mainInst, slot2Inst, mainInst == slot2Inst)
	}

	slot2.sendWrite(1, "stty size\n")
	if v := slot2.until(func(v tapView) bool { return v.hasBin("40 120") }, 5*time.Second); !v.hasBin("40 120") {
		t.Fatalf("right:2 握手尺寸未生效（非 40 120）: %q", v.bin)
	}
	mainTap.sendWrite(1, "stty size\n")
	v := mainTap.until(func(v tapView) bool { return v.hasBin("30 100") }, 5*time.Second)
	if !v.hasBin("30 100") {
		t.Fatalf("tab 实例握手尺寸被 right 槽改动（非 30 100）: %q", v.bin)
	}
	if v := mainTap.view(); v.hasBin("40 120") {
		t.Fatalf("right 槽输出串到了 tab 实例: %q", v.bin)
	}
}
