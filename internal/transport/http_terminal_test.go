//go:build unix

package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/creack/pty"
	"github.com/xcrong/tree/internal/domain"
)

type termFrame struct {
	typ  websocket.MessageType
	data []byte
}

type tapView struct {
	bin      string
	controls []map[string]any
}

func (v tapView) hasBin(sub string) bool { return strings.Contains(v.bin, sub) }

func (v tapView) hasType(typ string) bool {
	for _, c := range v.controls {
		if c["type"] == typ {
			return true
		}
	}
	return false
}

func (v tapView) writable(v2 bool) bool {
	for _, c := range v.controls {
		if c["type"] == "state" && c["writable"] == v2 {
			return true
		}
	}
	return false
}

func (v tapView) exitCode() (int, bool) {
	for _, c := range v.controls {
		if c["type"] == "exit" {
			code, _ := c["code"].(float64)
			return int(code), true
		}
	}
	return 0, false
}

// acks 按到达顺序返回所有 ack（序号 + refusal）。
func (v tapView) acks() []map[string]any {
	var out []map[string]any
	for _, c := range v.controls {
		if c["type"] == "ack" {
			out = append(out, c)
		}
	}
	return out
}

func (v tapView) refusals() map[uint64]string {
	out := map[uint64]string{}
	for _, c := range v.acks() {
		seq, _ := c["sequence"].(float64)
		r, _ := c["refusal"].(string)
		out[uint64(seq)] = r
	}
	return out
}

// wsTap 在后台收帧并累积：避免多 attach 场景里两个 conn 抢读造成阻塞。
type wsTap struct {
	conn    *websocket.Conn
	mu      sync.Mutex
	frames  []termFrame
	changed chan struct{}
	done    chan struct{}
}

func dialTap(ctx context.Context, t *testing.T, url string) *wsTap {
	t.Helper()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("连终端失败: %v", err)
	}
	p := &wsTap{conn: conn, changed: make(chan struct{}, 1), done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer conn.CloseNow()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			p.mu.Lock()
			p.frames = append(p.frames, termFrame{typ: typ, data: append([]byte(nil), data...)})
			p.mu.Unlock()
			select {
			case p.changed <- struct{}{}:
			default:
			}
		}
	}()
	return p
}

func (p *wsTap) sendText(v any) {
	b, _ := json.Marshal(v)
	if err := p.conn.Write(context.Background(), websocket.MessageText, b); err != nil {
		panic(err)
	}
}

func (p *wsTap) sendWrite(seq uint64, data string) {
	p.sendText(terminalMsg{Type: "write", Sequence: seq, Data: data})
}

func (p *wsTap) sendResize(seq uint64, cols, rows int) {
	p.sendText(terminalMsg{Type: "resize", Sequence: seq, Cols: cols, Rows: rows})
}

func (p *wsTap) close() { _ = p.conn.CloseNow() }

func (p *wsTap) view() tapView {
	p.mu.Lock()
	defer p.mu.Unlock()
	v := tapView{}
	for _, f := range p.frames {
		if f.typ == websocket.MessageBinary {
			v.bin += string(f.data)
			continue
		}
		var m map[string]any
		if json.Unmarshal(f.data, &m) == nil {
			v.controls = append(v.controls, m)
		}
	}
	return v
}

func (p *wsTap) until(cond func(tapView) bool, timeout time.Duration) tapView {
	dead := time.Now().Add(timeout)
	for {
		v := p.view()
		if cond(v) {
			return v
		}
		if time.Now().After(dead) {
			return v
		}
		select {
		case <-p.changed:
		case <-time.After(20 * time.Millisecond):
		case <-p.done:
			return p.view()
		}
	}
}

func terminalTestServer(t *testing.T) (*Server, *fakeStore, context.Context, string) {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	srv, fake, _ := newTestServer()
	th := fake.CreateThreadWithProviderEffort(context.Background(), "终端测试", []domain.Workspace{{Path: t.TempDir()}}, "", "", "")
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/threads/" + th.ID + "/terminal"
	return srv, fake, ctx, url
}

func terminalThreadID(url string) string {
	parts := strings.Split(url, "/")
	return parts[len(parts)-2]
}

func terminalInstanceFor(srv *Server, url string) *terminalInstance {
	id := terminalThreadID(url)
	srv.term.mu.Lock()
	defer srv.term.mu.Unlock()
	// 测试 URL 无 slot 参数，走主槽键 id+"#main"。
	return srv.term.instances[id+"#main"]
}

func terminalInstanceByKey(srv *Server, key string) *terminalInstance {
	srv.term.mu.Lock()
	defer srv.term.mu.Unlock()
	return srv.term.instances[key]
}

func terminalAttachCount(s *terminalInstance) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.attaches)
}

// TestTerminalAckSequence 逐条 ack：序号按上行顺序递增且无 refusal。
func TestTerminalAckSequence(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)
	p := dialTap(ctx, t, url)

	p.sendWrite(1, "echo ACK_PROBE\n")
	p.sendResize(2, 90, 30)
	p.sendWrite(3, "echo ACK_PROBE_2\n")
	v := p.until(func(v tapView) bool { return len(v.acks()) >= 3 }, 5*time.Second)
	acks := v.acks()
	if len(acks) < 3 {
		t.Fatalf("ack 不足 3 条: %+v", v.controls)
	}
	for i, a := range acks[:3] {
		if seq, _ := a["sequence"].(float64); seq != float64(i+1) {
			t.Fatalf("第 %d 条 ack 序号=%v，期望 %d", i, a["sequence"], i+1)
		}
		if r, _ := a["refusal"].(string); r != "" {
			t.Fatalf("第 %d 条 ack 意外拒绝: %q", i, r)
		}
	}
	if v := p.until(func(v tapView) bool { return v.hasBin("ACK_PROBE") }, 5*time.Second); !v.hasBin("ACK_PROBE") {
		t.Fatalf("正常 write 没执行: %q", v.bin)
	}
}

// TestTerminalReadyWindow 首帧必须是 ready，通告非零输入窗口；snapshot 紧随其后。
func TestTerminalReadyWindow(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)
	p := dialTap(ctx, t, url)
	v := p.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second)
	if len(v.controls) < 2 {
		t.Fatalf("首帧序列不完整: %+v", v.controls)
	}
	ready := v.controls[0]
	if ready["type"] != "ready" {
		t.Fatalf("首帧 type=%v，期望 ready", ready["type"])
	}
	if seq, _ := ready["sequence"].(float64); seq != 0 {
		t.Fatalf("ready sequence=%v，期望 0", ready["sequence"])
	}
	if w, _ := ready["inputWindow"].(float64); w <= 0 {
		t.Fatalf("ready inputWindow=%v，期望正数", ready["inputWindow"])
	}
	if v.controls[1]["type"] != "snapshot" {
		t.Fatalf("第二帧 type=%v，期望 snapshot", v.controls[1]["type"])
	}
}

// TestTerminalRefusals 覆盖 read-only / too-large 两种在线拒绝；not-running 单独锁定。
func TestTerminalRefusals(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)
	first := dialTap(ctx, t, url)
	second := dialTap(ctx, t, url)
	if v := second.until(func(v tapView) bool { return v.writable(true) }, 5*time.Second); !v.writable(true) {
		t.Fatalf("后 attach 没拿到写权: %+v", v.controls)
	}

	// 非写权端：write 与 resize 都回 read-only，且不产生输出。
	first.sendWrite(1, "echo READONLY_LEAK\n")
	first.sendResize(2, 70, 20)
	v := first.until(func(v tapView) bool { return len(v.acks()) >= 2 }, 5*time.Second)
	refs := v.refusals()
	if refs[1] != "read-only" || refs[2] != "read-only" {
		t.Fatalf("非写权 refusal=%+v，期望两条 read-only", refs)
	}
	time.Sleep(150 * time.Millisecond)
	if v := second.view(); v.hasBin("READONLY_LEAK") {
		t.Fatalf("非写权输入竟被执行: %q", v.bin)
	}

	// 写权端：单帧超过 16KB 回 too-large 且不写 PTY（用一个长 run 做探针）。
	huge := strings.Repeat("A", 20<<10)
	second.sendWrite(3, huge)
	v = second.until(func(v tapView) bool { return len(v.acks()) >= 1 }, 5*time.Second)
	if r := v.refusals()[3]; r != "too-large" {
		t.Fatalf("超长 write refusal=%q，期望 too-large", r)
	}
	second.sendWrite(4, "echo AFTER_TOO_LARGE\n")
	v = second.until(func(v tapView) bool { return v.hasBin("AFTER_TOO_LARGE") }, 5*time.Second)
	if strings.Contains(v.bin, strings.Repeat("A", 1024)) {
		t.Fatalf("too-large 的载荷被写进 PTY: %q", v.bin[:min(len(v.bin), 200)])
	}
}

// TestTerminalNotRunning 终端已退出后，上行帧回 not-running（直接置 exited，避免关闭握手竞态）。
func TestTerminalNotRunning(t *testing.T) {
	// 直接置 exited，保持连接开着专门检查准入拒绝（避免退出关闭握手的竞态）。
	srv, _, ctx, url := terminalTestServer(t)
	p := dialTap(ctx, t, url)
	if v := p.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("attach 没收到 snapshot: %+v", v.controls)
	}
	sess := terminalInstanceFor(srv, url)
	if sess == nil {
		t.Fatal("终端实例未注册")
	}
	sess.mu.Lock()
	sess.exited = true
	sess.mu.Unlock()
	p.sendWrite(1, "echo SHOULD_NOT_RUN\n")
	v := p.until(func(v tapView) bool { return len(v.acks()) >= 1 }, 5*time.Second)
	if r := v.refusals()[1]; r != "not-running" {
		t.Fatalf("退出后 refusal=%q，期望 not-running", r)
	}
}

// TestTerminalResizeClamp resize 钳制到 1..1000：stty size 可见结果。
func TestTerminalResizeClamp(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)
	p := dialTap(ctx, t, url)
	p.sendResize(1, 5000, 9999)
	if v := p.until(func(v tapView) bool { return len(v.acks()) >= 1 }, 5*time.Second); len(v.acks()) < 1 {
		t.Fatalf("resize 没有 ack: %+v", v.controls)
	}
	// stty size 输出 "<rows> <cols>"，上界钳制后应为 "1000 1000"。
	p.sendWrite(2, "stty size\n")
	v := p.until(func(v tapView) bool { return v.hasBin("1000 1000") }, 5*time.Second)
	if !v.hasBin("1000 1000") {
		t.Fatalf("resize 上界钳制未生效: %q", v.bin)
	}
	p.sendResize(3, 0, 0)
	p.sendWrite(4, "stty size\n")
	v = p.until(func(v tapView) bool {
		return strings.Contains(v.bin, strings.Repeat("1 1", 1))
	}, 5*time.Second)
	if !strings.Contains(v.bin, "1 1") {
		t.Fatalf("resize 下界钳制未生效: %q", v.bin)
	}
}

// TestTerminalOutputSequence 实时输出带连续 output 序号，snapshot 回放裸二进制不带头。
func TestTerminalOutputSequence(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)
	p := dialTap(ctx, t, url)
	p.sendWrite(1, "echo SEQ_MARK_1; echo SEQ_MARK_2\n")
	v := p.until(func(v tapView) bool { return v.hasBin("SEQ_MARK_2") }, 5*time.Second)
	if !v.hasType("output") {
		t.Fatalf("实时输出没有 output 头: %+v", v.controls)
	}
	var seqs []float64
	for _, c := range v.controls {
		if c["type"] == "output" {
			if n, ok := c["sequence"].(float64); ok {
				seqs = append(seqs, n)
			}
			if _, ok := c["bytes"].(float64); !ok {
				t.Fatalf("output 头缺 bytes: %+v", c)
			}
		}
	}
	for i, n := range seqs {
		if n != float64(i+1) {
			t.Fatalf("output 序号不连续: %v", seqs)
		}
	}
}

// TestTerminalSlowConsumer 慢消费者被 1013 断开，shell 与其它 attach 不受影响，重连拿 snapshot 可证。
func TestTerminalSlowConsumer(t *testing.T) {
	srv, _, ctx, url := terminalTestServer(t)

	// 慢消费者本身的首连会触发终端实例注册。
	slowConn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("慢消费者连接失败: %v", err)
	}
	sess := terminalInstanceFor(srv, url)
	if sess == nil {
		t.Fatal("终端实例未注册")
	}
	var fast atomic.Bool
	readErr := make(chan error, 1)
	go func() {
		defer close(readErr)
		for {
			_, _, err := slowConn.Read(ctx)
			if err != nil {
				readErr <- err
				return
			}
			if !fast.Load() {
				time.Sleep(20 * time.Millisecond)
			}
		}
	}()
	defer slowConn.CloseNow()

	good := dialTap(ctx, t, url)
	if v := good.until(func(v tapView) bool { return v.writable(true) }, 5*time.Second); !v.writable(true) {
		t.Fatalf("正常 attach 没拿到写权: %+v", v.controls)
	}
	// 白盒把慢消费者的待发字节顶到上限（模拟它长期排不出帧）：下一次实时输出即触发背压。
	// 用真实 PTY 输出自然压满会受 tty 行缓冲影响，这里直接锁定边界让用例稳定。
	sess.mu.Lock()
	if len(sess.attaches) != 2 {
		sess.mu.Unlock()
		t.Fatalf("期望 2 条 attach，实际 %d", len(sess.attaches))
	}
	slowAttach := sess.attaches[0]
	slowAttach.qMu.Lock()
	slowAttach.queuedBytes = terminalMaxQueueBytes
	slowAttach.qMu.Unlock()
	sess.mu.Unlock()

	good.sendWrite(1, "echo TRIGGER_OUTPUT; echo SLOW_DONE\n")
	dead := time.Now().Add(10 * time.Second)
	for {
		sess.mu.Lock()
		n := len(sess.attaches)
		sess.mu.Unlock()
		if n == 1 {
			break
		}
		if n == 0 {
			t.Fatal("正常 attach 也被判为慢消费者")
		}
		if time.Now().After(dead) {
			t.Fatalf("慢消费者未被摘除（attach 数=%d）", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
	fast.Store(true)

	// shell 还活着：正常 attach 仍可执行新命令。
	good.sendWrite(2, "echo SHELL_ALIVE_AFTER_SLOW\n")
	if v := good.until(func(v tapView) bool { return v.hasBin("SHELL_ALIVE_AFTER_SLOW") }, 5*time.Second); !v.hasBin("SHELL_ALIVE_AFTER_SLOW") {
		t.Fatalf("慢消费者断开后 shell 不活了: %q", v.bin[:min(len(v.bin), 200)])
	}

	// 重连拿 snapshot：断开前的输出应在回放里。
	rejoin := dialTap(ctx, t, url)
	v := rejoin.until(func(v tapView) bool { return v.hasBin("TRIGGER_OUTPUT") && v.hasType("snapshot") }, 8*time.Second)
	if !v.hasType("snapshot") || !v.hasBin("TRIGGER_OUTPUT") {
		t.Fatalf("重连 snapshot 没恢复历史: controls=%v bin长=%d", len(v.controls), len(v.bin))
	}

	select {
	case err := <-readErr:
		if code := websocket.CloseStatus(err); code != websocket.StatusTryAgainLater {
			t.Fatalf("慢消费者关闭码=%v，期望 1013；err=%v", code, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("慢消费者连接没读到关闭帧")
	}
}

// TestTerminalExitedInstanceRemoved shell 退出后终端实例从管理器注册表摘除。
func TestTerminalExitedInstanceRemoved(t *testing.T) {
	srv, _, ctx, url := terminalTestServer(t)
	p := dialTap(ctx, t, url)
	if terminalInstanceFor(srv, url) == nil {
		t.Fatal("终端实例未注册")
	}
	p.sendWrite(1, "exit 0\n")
	v := p.until(func(v tapView) bool { _, ok := v.exitCode(); return ok }, 5*time.Second)
	if code, ok := v.exitCode(); !ok || code != 0 {
		t.Fatalf("退出帧 code=%d ok=%v: %+v", code, ok, v.controls)
	}
	dead := time.Now().Add(5 * time.Second)
	for {
		if terminalInstanceFor(srv, url) == nil {
			return
		}
		if time.Now().After(dead) {
			t.Fatal("已退出的终端实例仍留在注册表")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestTerminalDetachKeepsShell 断开 WS 只 detach：进程组还活着，重连后 export 的变量仍在。
func TestTerminalDetachKeepsShell(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)

	first := dialTap(ctx, t, url)
	first.sendWrite(1, "export TREE_PROBE=kept\n")
	if v := first.until(func(v tapView) bool { return v.hasBin("export TREE_PROBE=kept") }, 5*time.Second); !v.hasBin("export TREE_PROBE=kept") {
		t.Fatalf("首连没看到输入回显: %q", v.bin)
	}
	time.Sleep(150 * time.Millisecond) // 等 shell 执行完 export
	first.close()

	// detach 后进程必须还在：重连直接 echo 该变量。
	second := dialTap(ctx, t, url)
	if v := second.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("重连没收到 snapshot 帧: %+v", v.controls)
	}
	second.sendWrite(1, "echo PROBE=$TREE_PROBE\n")
	v := second.until(func(v tapView) bool { return v.hasBin("PROBE=kept") }, 5*time.Second)
	if !v.hasBin("PROBE=kept") {
		t.Fatalf("重连读不到 export 的变量（进程被重建了？）: %q", v.bin)
	}
}

// TestTerminalSnapshotReplay 重连首帧序列是 ready/snapshot + 紧随的二进制回放，断开前的输出要能看到。
func TestTerminalSnapshotReplay(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)

	first := dialTap(ctx, t, url)
	first.sendWrite(1, "echo BEFORE_DISCONNECT_MARKER\n")
	v := first.until(func(v tapView) bool { return v.hasBin("BEFORE_DISCONNECT_MARKER") }, 5*time.Second)
	if !v.hasBin("BEFORE_DISCONNECT_MARKER") {
		t.Fatalf("断开前输出没出现: %q", v.bin)
	}
	first.close()

	second := dialTap(ctx, t, url)
	v = second.until(func(v tapView) bool { return v.hasBin("BEFORE_DISCONNECT_MARKER") && v.hasType("snapshot") }, 5*time.Second)
	if !v.hasType("snapshot") || !v.hasBin("BEFORE_DISCONNECT_MARKER") {
		t.Fatalf("重连快照没恢复历史: controls=%+v bin=%q", v.controls, v.bin)
	}
}

// TestTerminalMultiAttachWriteOwner 两个 attach 都收输出，只有后 attach 有写权；后者断开后写权回退。
func TestTerminalMultiAttachWriteOwner(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)

	first := dialTap(ctx, t, url)
	if v := first.until(func(v tapView) bool { return v.writable(true) }, 5*time.Second); !v.writable(true) {
		t.Fatalf("首个 attach 没拿到写权: %+v", v.controls)
	}

	second := dialTap(ctx, t, url)
	if v := second.until(func(v tapView) bool { return v.writable(true) }, 5*time.Second); !v.writable(true) {
		t.Fatalf("后 attach 没拿到写权: %+v", v.controls)
	}
	if v := first.until(func(v tapView) bool { return v.writable(false) }, 5*time.Second); !v.writable(false) {
		t.Fatalf("先 attach 没收到 writable:false: %+v", v.controls)
	}

	second.sendWrite(1, "echo WRITE_FROM_SECOND\n")
	if v := first.until(func(v tapView) bool { return v.hasBin("WRITE_FROM_SECOND") }, 5*time.Second); !v.hasBin("WRITE_FROM_SECOND") {
		t.Fatalf("先 attach 没收到后 attach 的输出: %q", v.bin)
	}

	first.sendWrite(1, "echo WRITE_FROM_FIRST_IGNORED\n")
	time.Sleep(250 * time.Millisecond)
	if v := first.view(); v.hasBin("WRITE_FROM_FIRST_IGNORED") {
		t.Fatalf("非写权 attach 的输入竟被执行: %q", v.bin)
	}
	if v := first.view(); v.refusals()[1] != "read-only" {
		t.Fatalf("非写权 attach 没收到 read-only ack: %+v", v.controls)
	}

	// 写权者断开：剩余最新 attach 收到 writable:true，输入重新生效。
	second.close()
	if v := first.until(func(v tapView) bool { return v.writable(true) }, 5*time.Second); !v.writable(true) {
		t.Fatalf("写权没回退给剩余 attach: %+v", v.controls)
	}
	first.sendWrite(2, "echo WRITE_AFTER_FALLBACK\n")
	if v := first.until(func(v tapView) bool { return v.hasBin("WRITE_AFTER_FALLBACK") }, 5*time.Second); !v.hasBin("WRITE_AFTER_FALLBACK") {
		t.Fatalf("写权回退后输入没生效: %q", v.bin)
	}
}

// TestTerminalClaimTransfersWriteOwnership 非属主发 claim 后夺权：原属主收 writable:false，
// 夺权方随后的 write 生效（同一 WS 顺序保证 claim 先于 write 被处理）。
func TestTerminalClaimTransfersWriteOwnership(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)
	first := dialTap(ctx, t, url)
	second := dialTap(ctx, t, url)
	if v := second.until(func(v tapView) bool { return v.writable(true) }, 5*time.Second); !v.writable(true) {
		t.Fatalf("后 attach 没拿到写权: %+v", v.controls)
	}
	first.sendText(terminalMsg{Type: "claim"})
	if v := second.until(func(v tapView) bool { return v.writable(false) }, 5*time.Second); !v.writable(false) {
		t.Fatalf("原属主没收到 writable:false: %+v", v.controls)
	}
	first.sendWrite(1, "echo CLAIMED_MARKER\n")
	if v := first.until(func(v tapView) bool { return v.hasBin("CLAIMED_MARKER") }, 5*time.Second); !v.hasBin("CLAIMED_MARKER") {
		t.Fatalf("claim 后夺权方输入没生效: %q", v.bin)
	}
	second.sendWrite(1, "echo CLAIM_LOST_MARKER\n")
	v := second.until(func(v tapView) bool { return len(v.acks()) >= 1 }, 5*time.Second)
	if r := v.refusals()[1]; r != "read-only" {
		t.Fatalf("失去写权方 refusal=%q，期望 read-only", r)
	}
	time.Sleep(150 * time.Millisecond)
	if v := first.view(); v.hasBin("CLAIM_LOST_MARKER") {
		t.Fatalf("失去写权方的输入竟被执行: %q", v.bin)
	}
}

// TestTerminalSlotInstances ?slot=2 是独立实例（输出不串主槽）；非法 slot（如 99）回落主槽。
func TestTerminalSlotInstances(t *testing.T) {
	srv, _, ctx, url := terminalTestServer(t)
	id := terminalThreadID(url)
	mainTap := dialTap(ctx, t, url)
	if v := mainTap.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("主槽没收到 snapshot: %+v", v.controls)
	}
	slot2 := dialTap(ctx, t, url+"?slot=2")
	if v := slot2.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("slot=2 没收到 snapshot: %+v", v.controls)
	}
	slot99 := dialTap(ctx, t, url+"?slot=99")
	if v := slot99.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("slot=99 没收到 snapshot: %+v", v.controls)
	}

	mainInst := terminalInstanceFor(srv, url)
	slot2Inst := terminalInstanceByKey(srv, id+"#2")
	if mainInst == nil || slot2Inst == nil {
		t.Fatalf("实例缺失: main=%v slot2=%v", mainInst, slot2Inst)
	}
	if mainInst == slot2Inst {
		t.Fatal("?slot=2 与主槽竟是同一实例")
	}
	if got := terminalInstanceByKey(srv, id+"#99"); got != nil {
		t.Fatal("非法 slot=99 竟另建实例，应回落主槽")
	}
	// slot=99 回落主槽：主槽现有 main+99 两条 attach，分屏槽只有一条。
	if n := terminalAttachCount(mainInst); n != 2 {
		t.Fatalf("主槽 attach 数=%d，期望 2（本端+slot=99 回落）", n)
	}
	if n := terminalAttachCount(slot2Inst); n != 1 {
		t.Fatalf("slot=2 attach 数=%d，期望 1", n)
	}

	slot2.sendWrite(1, "echo SLOT2_ONLY_MARKER\n")
	if v := slot2.until(func(v tapView) bool { return v.hasBin("SLOT2_ONLY_MARKER") }, 5*time.Second); !v.hasBin("SLOT2_ONLY_MARKER") {
		t.Fatalf("slot=2 自己的输出都没跑出来: %q", v.bin)
	}
	time.Sleep(150 * time.Millisecond)
	if v := mainTap.view(); v.hasBin("SLOT2_ONLY_MARKER") {
		t.Fatalf("分屏槽输出串到了主槽: %q", v.bin)
	}
}

// TestTerminalCloseReclaimsSlotInstances Close(threadId) 连带回收主槽与 #2/#3 分屏实例。
func TestTerminalCloseReclaimsSlotInstances(t *testing.T) {
	srv, _, ctx, url := terminalTestServer(t)
	id := terminalThreadID(url)
	taps := map[string]*wsTap{"main": dialTap(ctx, t, url)}
	taps["2"] = dialTap(ctx, t, url+"?slot=2")
	taps["3"] = dialTap(ctx, t, url+"?slot=3")
	for name, p := range taps {
		if v := p.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
			t.Fatalf("槽 %s 没收到 snapshot: %+v", name, v.controls)
		}
	}
	for _, key := range []string{id + "#main", id + "#2", id + "#3"} {
		if terminalInstanceByKey(srv, key) == nil {
			t.Fatalf("Close 前实例 %s 未注册", key)
		}
	}

	srv.term.Close(id)

	for _, key := range []string{id, id + "#main", id + "#2", id + "#3"} {
		if got := terminalInstanceByKey(srv, key); got != nil {
			t.Fatalf("Close 后实例 %s 仍在表中", key)
		}
	}
	if v := taps["2"].until(func(v tapView) bool { _, ok := v.exitCode(); return ok }, 5*time.Second); !v.hasType("exit") {
		t.Fatalf("分屏槽 attach 没收到 exit 帧: %+v", v.controls)
	}
}

// TestTerminalInstanceDeletedClosesAttach Thread 删除要立刻关掉常驻 shell，attach 收到 exit 帧。
func TestTerminalInstanceDeletedClosesAttach(t *testing.T) {
	srv, fake, ctx, url := terminalTestServer(t)
	threads := fake.ListThreads(false)
	if len(threads) == 0 {
		t.Fatal("没有测试 Thread")
	}

	p := dialTap(ctx, t, url)
	if v := p.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("attach 没收到 snapshot: %+v", v.controls)
	}
	if err := fake.DeleteThread(threads[0].ID); err != nil {
		t.Fatalf("删 Thread 失败: %v", err)
	}
	if v := p.until(func(v tapView) bool { _, ok := v.exitCode(); return ok }, 5*time.Second); !v.hasType("exit") {
		t.Fatalf("删 Thread 后没收到 exit 帧: %+v", v.controls)
	}
	_ = srv
}

// TestTerminalExitFrame 锁定终端收尾协议：shell 退出后客户端必须先收到 exit 文本帧（带退出码），
// 再收到正常关闭握手。早期实现用 cancel 打断 Read 会连带关掉整条连接，exit 帧直接丢。
func TestTerminalExitFrame(t *testing.T) {
	dir := t.TempDir()
	srv, fake, _ := newTestServer()
	th := fake.CreateThreadWithProviderEffort(context.Background(), "终端测试", []domain.Workspace{{Path: dir}}, "", "", "")

	t.Setenv("SHELL", "/bin/sh")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/threads/" + th.ID + "/terminal"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("连终端失败: %v", err)
	}
	defer conn.CloseNow()

	if err := conn.Write(ctx, websocket.MessageText, mustJSON(terminalMsg{Type: "write", Sequence: 1, Data: "exit 0\n"})); err != nil {
		t.Fatalf("写按键失败: %v", err)
	}

	var exit terminalExitMsg
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("等 exit 帧时连接断了: %v", err)
		}
		if typ != websocket.MessageText {
			continue
		}
		if err := json.Unmarshal(data, &exit); err != nil {
			t.Fatalf("exit 帧非 JSON: %q: %v", string(data), err)
		}
		if exit.Type == "exit" {
			break
		}
	}
	if exit.Code != 0 {
		t.Fatalf("退出码=%d，期望 0", exit.Code)
	}

	// 收尾还须是正常关闭握手（1000），不是被直接掐断（客户端会看到 1006）。
	if _, _, err := conn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("关闭码=%v，期望正常关闭；err=%v", websocket.CloseStatus(err), err)
	}
}

// TestTerminalTrustCheck 围栏三项各自拒绝：跨站头、异 Origin、非 loopback；同源/无 Origin/本机/unix socket 放行。
func TestTerminalTrustCheck(t *testing.T) {
	const base = "http://127.0.0.1:3417/api/threads/th_test/terminal"
	cases := []struct {
		name       string
		url        string
		origin     string
		secFetch   string
		remoteAddr string
		wantErr    bool
	}{
		{name: "同源放行", origin: "http://127.0.0.1:3417", remoteAddr: "127.0.0.1:52000"},
		{name: "无 Origin 放行", remoteAddr: "127.0.0.1:52001"},
		{name: "大小写不敏感", url: "http://localhost:3417/api/threads/th_test/terminal", origin: "HTTP://LOCALHOST:3417", remoteAddr: "127.0.0.1:52002"},
		{name: "IPv6 loopback 放行", url: "http://[::1]:3417/api/threads/th_test/terminal", origin: "http://[::1]:3417", remoteAddr: "[::1]:52003"},
		{name: "unix socket 放行", origin: "http://127.0.0.1:3417", remoteAddr: "/tmp/tree.sock"},
		{name: "cross-site 被拒", origin: "http://127.0.0.1:3417", secFetch: "cross-site", remoteAddr: "127.0.0.1:52004", wantErr: true},
		{name: "跨 Origin 被拒", origin: "http://evil.example:3417", remoteAddr: "127.0.0.1:52005", wantErr: true},
		{name: "异 scheme 被拒", origin: "https://127.0.0.1:3417", remoteAddr: "127.0.0.1:52006", wantErr: true},
		{name: "非 loopback 被拒", origin: "http://127.0.0.1:3417", remoteAddr: "192.0.2.1:52007", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			target := c.url
			if target == "" {
				target = base
			}
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.RemoteAddr = c.remoteAddr
			if c.origin != "" {
				req.Header.Set("Origin", c.origin)
			}
			if c.secFetch != "" {
				req.Header.Set("Sec-Fetch-Site", c.secFetch)
			}
			err := terminalTrustCheck(req)
			if (err != nil) != c.wantErr {
				t.Fatalf("terminalTrustCheck(%s) err=%v，wantErr=%v", c.name, err, c.wantErr)
			}
		})
	}
}

// TestTerminalTrustHTTPReject 拒绝发生在握手前：不存在的 Thread + 跨站头仍拿到 403 与中文错误体。
func TestTerminalTrustHTTPReject(t *testing.T) {
	srv, _, _ := newTestServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/threads/th_none/terminal", nil)
	if err != nil {
		t.Fatalf("造请求失败: %v", err)
	}
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("状态码=%d，期望 403", resp.StatusCode)
	}
	var body map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body["error"] == "" {
		t.Fatalf("错误体=%v err=%v，期望非空 error", body, err)
	}
}

// TestTerminalHandshakeSizeBirth 首连带尺寸、不发任何 resize，stty size 直接见出生尺寸，帧序仍 ready→snapshot。
func TestTerminalHandshakeSizeBirth(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)
	p := dialTap(ctx, t, url+"?cols=100&rows=30")
	v := p.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second)
	if len(v.controls) < 2 || v.controls[0]["type"] != "ready" || v.controls[1]["type"] != "snapshot" {
		t.Fatalf("带尺寸首连帧序不是 ready→snapshot: %+v", v.controls)
	}
	p.sendWrite(1, "stty size\n")
	v = p.until(func(v tapView) bool { return v.hasBin("30 100") }, 5*time.Second)
	if !v.hasBin("30 100") {
		t.Fatalf("握手出生尺寸未生效（未发 resize 却非 30 100）: %q", v.bin)
	}
}

// TestTerminalHandshakeSizeKeepsSequence 握手尺寸不占上行 sequence：带尺寸 attach 后首个 write ack 仍是 sequence=1 且无 refusal。
func TestTerminalHandshakeSizeKeepsSequence(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)
	p := dialTap(ctx, t, url+"?cols=100&rows=30")
	p.sendWrite(1, "echo HANDSHAKE_SEQ_MARK\n")
	v := p.until(func(v tapView) bool {
		return len(v.acks()) >= 1 && v.hasBin("HANDSHAKE_SEQ_MARK")
	}, 5*time.Second)
	if len(v.acks()) < 1 {
		t.Fatalf("带尺寸 attach 没拿到 ack: %+v", v.controls)
	}
	if r := v.refusals()[1]; r != "" {
		t.Fatalf("首个 write(seq=1) 意外 refusal=%q，期望无拒绝", r)
	}
}

// TestTerminalHandshakeSizeReconnect 已存实例断开后带新尺寸重连：snapshot 含旧标记，且新尺寸在出生后（attach 时）即生效。
func TestTerminalHandshakeSizeReconnect(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)

	first := dialTap(ctx, t, url)
	first.sendWrite(1, "echo BEFORE_RECONNECT_SIZE_MARK\n")
	if v := first.until(func(v tapView) bool { return v.hasBin("BEFORE_RECONNECT_SIZE_MARK") }, 5*time.Second); !v.hasBin("BEFORE_RECONNECT_SIZE_MARK") {
		t.Fatalf("断开前输出没出现: %q", v.bin)
	}
	first.close()

	second := dialTap(ctx, t, url+"?cols=110&rows=35")
	v := second.until(func(v tapView) bool {
		return v.hasType("snapshot") && v.hasBin("BEFORE_RECONNECT_SIZE_MARK")
	}, 5*time.Second)
	if !v.hasBin("BEFORE_RECONNECT_SIZE_MARK") {
		t.Fatalf("带新尺寸重连 snapshot 没含旧标记: %q", v.bin)
	}
	if len(v.controls) < 2 || v.controls[0]["type"] != "ready" || v.controls[1]["type"] != "snapshot" {
		t.Fatalf("重连帧序不是 ready→snapshot: %+v", v.controls)
	}
	// 不发 resize：attach 时的 setSize 应已把 PTY 定到新尺寸。
	second.sendWrite(1, "stty size\n")
	v = second.until(func(v tapView) bool { return v.hasBin("35 110") }, 5*time.Second)
	if !v.hasBin("35 110") {
		t.Fatalf("重连 attach 的握手尺寸未生效: %q", v.bin)
	}
}

// TestTerminalHandshakeSizeInvalidPairIgnored cols/rows 缺一或非数字时整对忽略：出生回落默认 80x24，重连也不改尺寸。
func TestTerminalHandshakeSizeInvalidPairIgnored(t *testing.T) {
	_, _, ctx, url := terminalTestServer(t)

	// 只带 cols（缺 rows）：出生应回落默认，stty size 为 "24 80"。
	first := dialTap(ctx, t, url+"?cols=100")
	first.sendWrite(1, "stty size\n")
	v := first.until(func(v tapView) bool { return v.hasBin("24 80") }, 5*time.Second)
	if !v.hasBin("24 80") {
		t.Fatalf("缺 rows 的握手尺寸竟被采用（非默认 24 80）: %q", v.bin)
	}
	first.close()

	// 非数字 cols：整对忽略，已存实例尺寸不变；stty 再执行一次应出现第二个 "24 80"（首个来自 snapshot 回放）。
	second := dialTap(ctx, t, url+"?cols=abc&rows=30")
	if v := second.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("重连没收到 snapshot: %+v", v.controls)
	}
	second.sendWrite(1, "stty size\n")
	v = second.until(func(v tapView) bool { return strings.Count(v.bin, "24 80") >= 2 }, 5*time.Second)
	if strings.Count(v.bin, "24 80") < 2 {
		t.Fatalf("非数字握手尺寸改变了已存实例尺寸: %q", v.bin)
	}
	if strings.Contains(v.bin, "30 100") {
		t.Fatalf("非数字配对尺寸被部分采用: %q", v.bin)
	}
}

// TestTerminalResizeSameSizeNoop 同尺寸连发两次 resize 均 ack 无 refusal，stty size 不变；白盒镜像与 PTY Getsize 一致。
func TestTerminalResizeSameSizeNoop(t *testing.T) {
	srv, _, ctx, url := terminalTestServer(t)
	p := dialTap(ctx, t, url)
	if v := p.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("attach 没收到 snapshot: %+v", v.controls)
	}
	sess := terminalInstanceFor(srv, url)
	if sess == nil {
		t.Fatal("终端实例未注册")
	}

	p.sendResize(1, 90, 25)
	p.sendResize(2, 90, 25)
	v := p.until(func(v tapView) bool { return len(v.acks()) >= 2 }, 5*time.Second)
	refs := v.refusals()
	if refs[1] != "" || refs[2] != "" {
		t.Fatalf("同尺寸重复 resize refusal=%+v，期望两条均无拒绝", refs)
	}
	p.sendWrite(3, "stty size\n")
	v = p.until(func(v tapView) bool { return v.hasBin("25 90") }, 5*time.Second)
	if !v.hasBin("25 90") {
		t.Fatalf("重复 resize 后 stty size 不是 25 90: %q", v.bin)
	}

	sess.ptyMu.Lock()
	mirrorCols, mirrorRows := sess.cols, sess.rows
	sess.ptyMu.Unlock()
	ptyRows, ptyCols, err := pty.Getsize(sess.ptmx)
	if err != nil {
		t.Fatalf("pty.Getsize 失败: %v", err)
	}
	if mirrorCols != 90 || mirrorRows != 25 || ptyCols != 90 || ptyRows != 25 {
		t.Fatalf("镜像/PTY 尺寸不一致: 镜像=%dx%d PTY=%dx%d", mirrorCols, mirrorRows, ptyCols, ptyRows)
	}
}

// TestTerminalHandshakeSizeArbitration 双 attach：后连者夺权并由其握手尺寸定大小，先者 resize 被 read-only 拒；先者 claim 夺回后尺寸转回。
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

// TestTerminalHandshakeSizeSlotIsolation 槽位隔离：主槽与 slot=2 各带不同握手尺寸，互不影响、输出不串槽。
func TestTerminalHandshakeSizeSlotIsolation(t *testing.T) {
	srv, _, ctx, url := terminalTestServer(t)
	id := terminalThreadID(url)

	mainTap := dialTap(ctx, t, url+"?cols=100&rows=30")
	if v := mainTap.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("主槽没收到 snapshot: %+v", v.controls)
	}
	slot2 := dialTap(ctx, t, url+"?slot=2&cols=120&rows=40")
	if v := slot2.until(func(v tapView) bool { return v.hasType("snapshot") }, 5*time.Second); !v.hasType("snapshot") {
		t.Fatalf("slot=2 没收到 snapshot: %+v", v.controls)
	}

	mainInst := terminalInstanceFor(srv, url)
	slot2Inst := terminalInstanceByKey(srv, id+"#2")
	if mainInst == nil || slot2Inst == nil || mainInst == slot2Inst {
		t.Fatalf("主槽/分屏槽实例异常: main=%v slot2=%v 同实例=%v", mainInst, slot2Inst, mainInst == slot2Inst)
	}

	slot2.sendWrite(1, "stty size\n")
	if v := slot2.until(func(v tapView) bool { return v.hasBin("40 120") }, 5*time.Second); !v.hasBin("40 120") {
		t.Fatalf("slot=2 握手尺寸未生效（非 40 120）: %q", v.bin)
	}
	mainTap.sendWrite(1, "stty size\n")
	v := mainTap.until(func(v tapView) bool { return v.hasBin("30 100") }, 5*time.Second)
	if !v.hasBin("30 100") {
		t.Fatalf("主槽握手尺寸被分屏槽改动（非 30 100）: %q", v.bin)
	}
	if v := mainTap.view(); v.hasBin("40 120") {
		t.Fatalf("分屏槽输出串到了主槽: %q", v.bin)
	}
}
