package engine

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// sessionProbe 记录每次 Stream 的两个标识（ThreadID 原样 th_ ID / SessionID 派生会话标识），回固定正文。
type sessionProbe struct {
	mu   sync.Mutex
	reqs []providers.ChatReq
}

func (p *sessionProbe) Kind() string      { return "stub" }
func (p *sessionProbe) ModelName() string { return "stub" }
func (p *sessionProbe) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "DONE"}}}, nil
}

func (p *sessionProbe) recorded() []providers.ChatReq {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]providers.ChatReq(nil), p.reqs...)
}

// TestAuxCallsCarryThreadSessionID 判官/强度判官/起名这些旁路调用也是本 Thread 的请求：
// 两个标识（ThreadID → x-thread-id，SessionID → 会话头/协议会话键）必须与本 Thread 一致，
// 否则网关的渠道亲和与 prompt 缓存每轮换会话。主请求由 buildReq 带 ThreadID（见 spawn_tool_test），
// 压缩与小结各由 compact_chain_test / recap_test 锁；这里锁剩下三条没有主链路覆盖的旁路。
func TestAuxCallsCarryThreadSessionID(t *testing.T) {
	probe := &sessionProbe{}
	e := New(probe, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(t.TempDir())
	th := e.CreateThread(context.Background(), "会话标识", []domain.Workspace{{Path: t.TempDir()}})
	wantSession := e.sessionID(th.ID)

	e.judgeUnfinished(context.Background(), probe, "m", th.ID, "说完了")
	if _, _, err := judgeEffort(context.Background(), th.ID, wantSession, probe, "m", "看下日志", []string{"high"}); err != nil {
		t.Fatalf("judgeEffort 失败: %v", err)
	}
	if got := e.llmTitle(context.Background(), th.ID, "帮我查一下目录结构", probe, "m"); got == "" {
		t.Fatal("llmTitle 应回非空标题")
	}

	reqs := probe.recorded()
	if len(reqs) != 3 {
		t.Fatalf("应记录 3 次旁路请求，实际 %d 次", len(reqs))
	}
	for i, r := range reqs {
		if r.ThreadID != th.ID {
			t.Fatalf("第 %d 次旁路请求应带 ThreadID=%q，实际 %q", i+1, th.ID, r.ThreadID)
		}
		if r.SessionID != wantSession {
			t.Fatalf("第 %d 次旁路请求应带 SessionID=%q，实际 %q", i+1, wantSession, r.SessionID)
		}
	}
}

// TestSessionIDForDerivedObjectID 会话标识由实例盐 + th_ ID 派生：24 位小写十六进制
// （与 BSON ObjectId 同形），同盐同 Thread 恒定、换盐或换 Thread 都换值，且不外发 th_ ID。
func TestSessionIDForDerivedObjectID(t *testing.T) {
	const salt = "s1"
	a := sessionIDFor(salt, "th_42")
	if len(a) != 24 {
		t.Fatalf("派生会话标识应为 24 位十六进制，实际 %q", a)
	}
	if strings.Trim(a, "0123456789abcdef") != "" {
		t.Fatalf("派生会话标识只应含小写十六进制字符，实际 %q", a)
	}
	if a != sessionIDFor(salt, "th_42") || a != sessionIDFor(salt, " th_42 ") {
		t.Fatalf("同盐同 th_ ID 的派生会话标识应恒定，实际 %q / %q", a, sessionIDFor(salt, " th_42 "))
	}
	if a == sessionIDFor(salt, "th_43") {
		t.Fatalf("不同 th_ ID 不应派生出同一会话标识：%q", a)
	}
	if a == sessionIDFor("s2", "th_42") {
		t.Fatalf("不同实例盐不应派生出同一会话标识（跨机器不撞）：%q", a)
	}
}

// TestInstanceSaltPersistsAcrossRestart 实例盐落盘在状态库 meta 桶里：同目录重开（模拟重启）
// 派生值不变；换目录（换库）派生值换新。这是「同 Thread 的会话 id 跨重启一致」的前提。
func TestInstanceSaltPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	first := e1.sessionID("th_1")

	e2 := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if again := e2.sessionID("th_1"); again != first {
		t.Fatalf("同状态库重开应沿用同一实例盐（会话标识恒定），实际 %q != %q", again, first)
	}

	e3 := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(t.TempDir())
	if other := e3.sessionID("th_1"); other == first {
		t.Fatalf("换状态库应换实例盐（不同实例不撞会话标识），实际仍 %q", other)
	}
}
