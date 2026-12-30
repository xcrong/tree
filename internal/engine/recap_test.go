package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// recapProbe 回固定正文，并按 RecapPrefix 捕获轮末小结请求正文；其余请求回普通回答。
type recapProbe struct {
	mu             sync.Mutex
	recapReq       string
	recapThreadID  string
	recapSessionID string
}

func (p *recapProbe) Kind() string      { return "stub" }
func (p *recapProbe) ModelName() string { return "stub" }
func (p *recapProbe) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, prompt.RecapPrefix) {
				p.mu.Lock()
				p.recapReq = b.Text
				p.recapThreadID = req.ThreadID
				p.recapSessionID = req.SessionID
				p.mu.Unlock()
				return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "已把计数器初值改为 10"}}}, nil
			}
		}
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "改好了"}}}, nil
}

func (p *recapProbe) request() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.recapReq
}

func (p *recapProbe) threadID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.recapThreadID
}

func (p *recapProbe) sessionID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.recapSessionID
}

// TestRecapRequestIncludesUserRequest 锁 bug：startRecap 快照区间起于 turnBaseMsgs，
// 而 setup() 取该值时 user 消息已由 prepareTurnLocked 追加——区间漏掉本轮用户请求，
// 小结 LLM 看不到用户在问什么。要求小结请求正文必须带上本轮 user 文本。
func TestRecapRequestIncludesUserRequest(t *testing.T) {
	dir := t.TempDir()
	probe := &recapProbe{}
	e := New(probe, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "任务标题", []domain.Workspace{{Path: dir}})
	if _, err := e.Prompt(context.Background(), th.ID, "把计数器改成从 10 开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	dead := time.Now().Add(5 * time.Second)
	for time.Now().Before(dead) && probe.request() == "" {
		time.Sleep(20 * time.Millisecond)
	}
	req := probe.request()
	if req == "" {
		t.Fatal("未等到轮末小结请求")
	}
	if !strings.Contains(req, "把计数器改成从 10 开始") {
		t.Fatalf("小结请求漏掉本轮用户请求：\n%s", req)
	}
	// 小结是同 Thread 的旁路调用：两个标识必须与本 Thread 一致，否则网关把它算到另一个会话。
	if got := probe.threadID(); got != th.ID {
		t.Fatalf("小结请求应带本 Thread 的 ThreadID %q，实际 %q", th.ID, got)
	}
	if got, want := probe.sessionID(), e.sessionID(th.ID); got != want {
		t.Fatalf("小结请求应带本 Thread 的会话标识 %q，实际 %q", want, got)
	}
}

// TestBuildRecapTranscriptIncludesDoneBlock 锁 bug：WakeQueue 回调触发的 turn，
// 用户消息是 done 块（子回报/后台命令），先前只收 text/dispatch，摘要看不到触发源。
func TestBuildRecapTranscriptIncludesDoneBlock(t *testing.T) {
	msgs := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "done", Name: "th_2", Text: "SubThread th_2 (查日志) completed\n\n子任务回报正文"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "已核实并汇总"}}},
	}
	got := buildRecapTranscript(msgs)
	if !strings.Contains(got, "SubThread th_2 (查日志) completed") {
		t.Fatalf("小结 transcript 漏掉 done 触发源：\n%s", got)
	}
	if !strings.Contains(got, "已核实并汇总") {
		t.Fatalf("小结 transcript 漏掉最终回答：\n%s", got)
	}
}
