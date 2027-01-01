//go:build unix

package transport

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestTerminalSlotInstances 命名空间实例键隔离：tab 与 right 各是独立实例（输出不串）；
// 非法/缺省 slot 在升级前以 400 拒绝，不建实例、不回落并入任何已有实例。
func TestTerminalSlotInstances(t *testing.T) {
	srv, _, ctx, url := terminalTestServer(t)
	id := terminalThreadID(url)
	tabTap := dialTap(ctx, t, url)
	if v := tabTap.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("tab 实例没收到 snapshot: %+v", v.controls)
	}
	rightTap := dialTap(ctx, t, url+"?slot=right:2")
	if v := rightTap.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("right:2 没收到 snapshot: %+v", v.controls)
	}
	for _, bad := range []string{url + "?slot=99", url + "?slot=tab:bad", url} {
		conn, resp, err := websocket.Dial(ctx, bad, nil)
		if err == nil {
			conn.CloseNow()
			t.Fatalf("非法 slot 竟连上: %s", bad)
		}
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		if code != http.StatusBadRequest {
			t.Fatalf("非法 slot %s StatusCode=%d，期望 400（err=%v）", bad, code, err)
		}
	}

	tabInst := terminalInstanceFor(srv, url)
	rightInst := terminalInstanceByKey(srv, terminalInstanceKey(id, "right:2"))
	if tabInst == nil || rightInst == nil {
		t.Fatalf("实例缺失: tab=%v right=%v", tabInst, rightInst)
	}
	if tabInst == rightInst {
		t.Fatal("tab 与 right:2 竟是同一实例")
	}
	if got := terminalInstanceByKey(srv, terminalInstanceKey(id, "99")); got != nil {
		t.Fatal("非法 slot=99 竟建了实例，应在握手前拒绝")
	}
	if n := terminalAttachCount(tabInst); n != 1 {
		t.Fatalf("tab attach 数=%d，期望 1（非法连接不应并入）", n)
	}
	if n := terminalAttachCount(rightInst); n != 1 {
		t.Fatalf("right:2 attach 数=%d，期望 1", n)
	}

	rightTap.sendWrite(1, "echo SLOT2_ONLY_MARKER\n")
	if v := rightTap.until(func(v tapView) bool { return v.hasBin("SLOT2_ONLY_MARKER") }, 5*time.Second); !v.hasBin("SLOT2_ONLY_MARKER") {
		t.Fatalf("right:2 自己的输出都没跑出来: %q", v.bin)
	}
	time.Sleep(150 * time.Millisecond)
	if v := tabTap.view(); v.hasBin("SLOT2_ONLY_MARKER") {
		t.Fatalf("right:2 输出串到了 tab 实例: %q", v.bin)
	}
}

// TestValidTerminalSlot 只认命名空间键：tab 递增序号与 right 三窗格合法，其余（含缺省/裸数字）非法。
func TestValidTerminalSlot(t *testing.T) {
	for _, ok := range []string{"tab:terminal:1", "tab:terminal:42", "right:main", "right:2", "right:3"} {
		if !validTerminalSlot(ok) {
			t.Fatalf("合法 slot %q 被拒", ok)
		}
	}
	for _, bad := range []string{"", "main", "2", "99", "tab:terminal:", "tab:terminal:x", "tab:other:1", "right:4", "right:", "tab:terminal:1x", strings.Repeat("tab:terminal:1", 5)} {
		if validTerminalSlot(bad) {
			t.Fatalf("非法 slot %q 竟放行", bad)
		}
	}
}

// TestTerminalCloseReclaimsSlotInstances Close(threadId) 连带回收 tab 与 right:2/3 实例。
func TestTerminalCloseReclaimsSlotInstances(t *testing.T) {
	srv, _, ctx, url := terminalTestServer(t)
	id := terminalThreadID(url)
	taps := map[string]*wsTap{"tab": dialTap(ctx, t, url)}
	taps["2"] = dialTap(ctx, t, url+"?slot=right:2")
	taps["3"] = dialTap(ctx, t, url+"?slot=right:3")
	for name, p := range taps {
		if v := p.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
			t.Fatalf("槽 %s 没收到 snapshot: %+v", name, v.controls)
		}
	}
	for _, key := range []string{terminalInstanceKey(id, terminalTestSlot), terminalInstanceKey(id, "right:2"), terminalInstanceKey(id, "right:3")} {
		if terminalInstanceByKey(srv, key) == nil {
			t.Fatalf("Close 前实例 %s 未注册", key)
		}
	}

	srv.term.Close(id)

	for _, key := range []string{id, terminalInstanceKey(id, terminalTestSlot), terminalInstanceKey(id, "right:2"), terminalInstanceKey(id, "right:3")} {
		if got := terminalInstanceByKey(srv, key); got != nil {
			t.Fatalf("Close 后实例 %s 仍在表中", key)
		}
	}
	if v := taps["2"].until(func(v tapView) bool { _, ok := v.exitCode(); return ok }, 5*time.Second); !v.hasType("exit") {
		t.Fatalf("分屏槽 attach 没收到 exit 帧: %+v", v.controls)
	}
}
