package serve

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/mcp"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// shutdownGateProvider 首轮吐思考增量、短暂停在流中（模拟模型正在输出）后自然收尾并带 toolcall
// （边界落在工具开跑前）；后续调用直接放行（不干扰小结等旁调用）。
type shutdownGateProvider struct {
	started chan struct{}
	once    sync.Once
}

func (p *shutdownGateProvider) Kind() string      { return "stub" }
func (p *shutdownGateProvider) ModelName() string { return "stub" }
func (p *shutdownGateProvider) Stream(_ context.Context, _ providers.ChatReq, emit func(providers.StreamEvent)) (providers.Message, error) {
	block := false
	p.once.Do(func() {
		block = true
		close(p.started)
	})
	if block {
		emit(providers.StreamEvent{Type: "reasoning_delta", Text: "想清楚再停"})
		time.Sleep(120 * time.Millisecond)
		return providers.Message{Role: "assistant", Blocks: []providers.Block{
			{Kind: "reasoning", Text: "想清楚再停"},
			{Kind: "toolcall", ToolID: "call_shutdown", Name: "ls", Args: "{}"},
		}}, nil
	}
	return providers.Message{Role: "assistant"}, nil
}

type shutdownResumeProvider struct{}

func (shutdownResumeProvider) Kind() string      { return "stub" }
func (shutdownResumeProvider) ModelName() string { return "stub" }
func (shutdownResumeProvider) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, prompt.RecapPrefix) {
				return providers.Message{Role: "assistant"}, nil
			}
		}
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "续完"}}}, nil
}

// Shutdown 在 Sync 前对在跑 turn 请求 suspended，下次启动 ResumeInterrupted 自动续跑。
func TestShutdownSuspendsRunningThreadForResume(t *testing.T) {
	dir := t.TempDir()
	gate := &shutdownGateProvider{started: make(chan struct{})}
	eng := engine.New(gate, events.NewEventBus(), tools.NewRegistry())
	eng.SetStoreDir(dir)
	resolver := func(_, _ string) (providers.Provider, error) { return gate, nil }
	eng.SetProviderResolver(resolver)
	th := eng.CreateThreadWithProviderEffort(context.Background(), "优雅退出", []domain.Workspace{{Path: dir}}, "stub", "", "")
	if _, err := eng.PromptBlocks(context.Background(), th.ID, []transport.BlockInput{{Kind: "text", Text: "做活"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider 流未开始")
	}
	s := &Service{
		eng:       eng,
		threadDir: dir,
		mcpMgr:    mcp.NewManager(),
		srv:       transport.NewServer(eng, nil, ""),
		hs:        &http.Server{},
	}
	s.Shutdown()
	s.Shutdown() // 幂等
	got, ok := eng.GetThread(th.ID)
	if !ok || got.Status != domain.StatusSuspended {
		t.Fatalf("Shutdown 应落 suspended，实际 ok=%v status=%v", ok, got.Status)
	}
	// 协作式系统暂停：在途思考完整落盘，未开跑的工具批次补「系统暂停」合成结果后才落 suspended。
	thought, synth := "", ""
	for _, m := range got.Messages {
		for _, b := range m.Blocks {
			switch b.Kind {
			case "reasoning":
				thought = b.Text
			case "toolresult":
				synth = b.Text
			}
		}
	}
	if thought != "想清楚再停" {
		t.Fatalf("思考块应完整落盘（Shutdown 不掐在途流），实际 %q，messages=%+v", thought, got.Messages)
	}
	if !strings.Contains(synth, "系统暂停") {
		t.Fatalf("未开跑的工具批次应补「系统暂停」合成结果，实际 %q", synth)
	}
	if err := eng.Sync(); err != nil {
		t.Fatalf("Sync 失败: %v", err)
	}

	// 新进程：LoadThreads 保留 suspended，ResumeInterrupted 自动续跑至 succeeded。
	e2 := engine.New(shutdownResumeProvider{}, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	e2.SetProviderResolver(func(_, _ string) (providers.Provider, error) { return shutdownResumeProvider{}, nil })
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	if cur, _ := e2.GetThread(th.ID); cur.Status != domain.StatusSuspended {
		t.Fatalf("重启盘面应保留 suspended，实际 %s", cur.Status)
	}
	e2.ResumeInterrupted()
	dead := time.Now().Add(10 * time.Second)
	for time.Now().Before(dead) {
		if done, _ := e2.GetThread(th.ID); done.Status == domain.StatusSucceeded {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("suspended 线程未自动续跑，当前=%+v", got)
}
