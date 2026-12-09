package viva

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/transport"
)

// stubEngine 是 transport.Engine 的内存实现：只回显，不走真网关。
type stubEngine struct {
	mu       sync.Mutex
	branches map[string]session.Branch
	seq      int
	bus      *transport.EventBus
}

func newStubEngine() *stubEngine {
	return &stubEngine{branches: map[string]session.Branch{}, bus: transport.NewEventBus()}
}

func (s *stubEngine) CreateBranch(_ context.Context, goal string, ws []session.Workspace) session.Branch {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	b := session.Branch{
		ID: s.branchID(), Depth: 1, Kind: session.KindWorker,
		Goal: goal, Status: session.StatusPending, Workspaces: ws,
	}
	s.branches[b.ID] = b
	s.bus.Publish(transport.Event{Type: transport.EventBranchCreated, BranchID: b.ID, Payload: goal})
	return b
}

func (s *stubEngine) branchID() string { return fmt.Sprintf("br_%d", s.seq) }

func (s *stubEngine) Prompt(_ context.Context, branchID, text string) (string, error) {
	s.mu.Lock()
	b, ok := s.branches[branchID]
	if !ok {
		s.mu.Unlock()
		return "", fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Status == session.StatusArchived {
		s.mu.Unlock()
		return "", fmt.Errorf("分支 %s 已归档，取消归档后可发", branchID)
	}
	s.seq++
	task := fmt.Sprintf("task_%d", s.seq)
	s.mu.Unlock()
	reply := "stub 回复：" + text
	s.bus.Publish(transport.Event{Type: transport.EventTurnStarted, BranchID: branchID, TaskID: task})
	s.bus.Publish(transport.Event{Type: transport.EventTaskUpdated, BranchID: branchID, TaskID: task, Payload: reply})
	s.bus.Publish(transport.Event{Type: transport.EventBranchCompleted, BranchID: branchID, TaskID: task, Payload: reply})
	return task, nil
}

func (s *stubEngine) Approve(_ context.Context, _ string, _ bool) error { return nil }

func (s *stubEngine) Fork(_ context.Context, parentID, goal string, kind session.SessionKind) (session.Branch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.branches[parentID]
	if !ok {
		return session.Branch{}, fmt.Errorf("分支 %s 不存在", parentID)
	}
	if kind == "" {
		kind = session.KindWorker
	}
	s.seq++
	child := session.Branch{
		ID: s.branchID(), ParentID: parentID, Depth: p.Depth + 1, Kind: kind,
		Goal: goal, Status: session.StatusPending, Workspaces: p.Workspaces,
	}
	s.branches[child.ID] = child
	p.Children = append(p.Children, child.ID)
	s.branches[parentID] = p
	return child, nil
}

func (s *stubEngine) GetBranch(id string) (session.Branch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.branches[id]
	return b, ok
}

func (s *stubEngine) Interrupt(_ string) error { return nil }

// DeleteBranch 内存删：Depth0 根筐不可删，父 Children 摘除（子保留成孤儿）。
func (s *stubEngine) DeleteBranch(branchID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.branches[branchID]
	if !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Depth == 0 {
		return fmt.Errorf("Depth0 根筐不可删")
	}
	delete(s.branches, branchID)
	if b.ParentID != "" {
		if p, ok := s.branches[b.ParentID]; ok {
			kept := make([]string, 0, len(p.Children))
			for _, cid := range p.Children {
				if cid != branchID {
					kept = append(kept, cid)
				}
			}
			p.Children = kept
			s.branches[b.ParentID] = p
		}
	}
	s.bus.Publish(transport.Event{Type: transport.EventBranchDeleted, BranchID: branchID, ParentID: b.ParentID})
	return nil
}

// ArchiveBranch 内存标状态：Depth0 不可归档；true=archived，false=回 pending。
func (s *stubEngine) ArchiveBranch(branchID string, archived bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.branches[branchID]
	if !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Depth == 0 {
		return fmt.Errorf("Depth0 根筐不可归档")
	}
	if archived {
		b.Status = session.StatusArchived
	} else {
		b.Status = session.StatusPending
	}
	s.branches[branchID] = b
	s.bus.Publish(transport.Event{Type: transport.EventBranchArchived, BranchID: branchID, Payload: archived})
	return nil
}

func (s *stubEngine) Subscribe() <-chan transport.Event { return s.bus.Subscribe() }

func testProviders() []providers.CustomProvider {
	return []providers.CustomProvider{{
		ID: "magpie", Kind: providers.KindResponses,
		BaseURL: "http://127.0.0.1:3425", Model: "group/great", APIKeyEnv: "MAGPIE_KEY",
	}}
}

// TestInputAppears 断言输入→消息出现：headless 起页，发一句，
// 事件落回模型，重绘后快照里能看到输入与回显。不测 IME/真 GPU。
func TestInputAppears(t *testing.T) {
	ctx := context.Background()
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	chat := eng.CreateBranch(ctx, "main", ws)
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	m := NewModel(eng, root, chat, testProviders(), "magpie", eng.Subscribe())
	m.mu.Lock()
	m.centerTab = centerTabRecord
	m.mu.Unlock()

	light := gfx.LightTheme()
	page := ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light})
	inv := new(app.Invalidator)
	driver, err := app.NewDriver(ui.Configure(page, app.Config{
		Title: "tree-test", Width: 900, Height: 600, Invalidator: inv,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)

	if err := m.Send("hello"); err != nil {
		t.Fatal(err)
	}
	// 把 stub 同步发出的三条事件并入模型。
	for i := 0; i < 3; i++ {
		select {
		case ev := <-m.events:
			inv.Post(func() { m.ApplyEvent(ev) })
		default:
			t.Fatalf("第 %d 条事件缺失", i)
		}
	}
	inv.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	foundUser, foundReply := false, false
	for _, msg := range m.Messages() {
		if msg.Role == "user" && strings.Contains(msg.Text, "hello") {
			foundUser = true
		}
		if msg.Role == "assistant" && strings.Contains(msg.Text, "hello") {
			foundReply = true
		}
	}
	if !foundUser {
		t.Errorf("模型里没有用户输入，现有：%+v", m.Messages())
	}
	if !foundReply {
		t.Errorf("模型里没有回显，现有：%+v", m.Messages())
	}
	var texts []string
	for _, tx := range driver.Snapshot().Texts {
		texts = append(texts, tx.Value)
	}
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, "hello") {
		t.Errorf("快照里没有输入文本，前 20 段：%q", firstN(texts, 20))
	}
	if !strings.Contains(joined, "Branches") {
		t.Errorf("快照里没有侧栏，前 20 段：%q", firstN(texts, 20))
	}
}

func firstN(ss []string, n int) []string {
	if len(ss) > n {
		return ss[:n]
	}
	return ss
}

// TestHydrateFeedFromBranch 重启回填：Engine 历史进 feed，tool 只留名字行。
func TestHydrateFeedFromBranch(t *testing.T) {
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	chat := eng.CreateBranch(context.Background(), "main", ws)
	m := NewModel(eng, root, chat, testProviders(), "magpie", eng.Subscribe())
	b := session.Branch{
		ID: "br_1", Depth: 1, Kind: session.KindWorker, Goal: "main",
		Messages: []session.Message{
			{Role: "user", Blocks: []session.Block{{Kind: "text", Text: "hi"}}},
			{Role: "assistant", Blocks: []session.Block{
				{Kind: "toolcall", Name: "list"},
				{Kind: "text", Text: "done"},
			}},
			{Role: "tool", Blocks: []session.Block{{Kind: "toolresult", Text: "big-output-should-not-show"}}},
		},
	}
	m.HydrateFeedFromBranch(b)
	got := m.Messages()
	if len(got) != 3 {
		t.Fatalf("feed len = %d, want 3 (user/tool/assistant), got %+v", len(got), got)
	}
	if got[0].Role != "user" || got[0].Text != "hi" {
		t.Fatalf("row0 = %+v, want user/hi", got[0])
	}
	if got[1].Role != "tool" || got[1].Text != "list" || !got[1].ToolDone {
		t.Fatalf("row1 = %+v, want tool/list done", got[1])
	}
	if got[2].Role != "assistant" || got[2].Text != "done" {
		t.Fatalf("row2 = %+v, want assistant/done", got[2])
	}
}
