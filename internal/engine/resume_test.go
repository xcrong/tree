package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// recordingStub 记录每次 Stream 的请求消息，供断言恢复时合成的 toolresult 已喂给模型。
type recordingStub struct {
	mu    sync.Mutex
	calls [][]providers.Message
	text  string
}

func (s *recordingStub) Kind() string      { return "stub" }
func (s *recordingStub) ModelName() string { return "stub" }
func (s *recordingStub) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	s.mu.Lock()
	s.calls = append(s.calls, append([]providers.Message(nil), req.Messages...))
	s.mu.Unlock()
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.text}}}, nil
}

func (s *recordingStub) sawToolResult(callID string) (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, call := range s.calls {
		for _, m := range call {
			for _, b := range m.Blocks {
				if b.Kind == "toolresult" && b.ToolID == callID {
					return true, b.IsErr
				}
			}
		}
	}
	return false, false
}

// 线上 bin 重启交接：进行中的 turn 经 PrepareRestart 标 suspended 落盘，
// 新进程 LoadThreads 后 ResumeInterrupted 应续跑至 succeeded，而不是停在 pending 等人重发。
// 系统暂停也是协作式的：不掐在途流，这一轮思考完整落盘后在工具开跑前的边界落 suspended。
func TestRestartHandoverResumesInterruptedTurn(t *testing.T) {
	dir := t.TempDir()
	stub := &pauseStreamStub{started: make(chan struct{}), release: make(chan struct{}), text: "不应到达"}
	e1 := New(stub, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "活儿", []domain.Workspace{{Path: dir}})
	if _, err := e1.Prompt(context.Background(), th.ID, "做活"); err != nil {
		t.Fatalf("Prompt 失败: %v", err)
	}
	select {
	case <-stub.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider 流未开始")
	}
	// PrepareRestart 等着到边界；这期间让这一轮自然输出完（带 toolcall，边界落在工具开跑前）。
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(stub.release)
	}()

	if err := e1.PrepareRestart(); err != nil {
		t.Fatalf("PrepareRestart 失败: %v", err)
	}
	got, ok := e1.GetThread(th.ID)
	if !ok || got.Status != domain.StatusSuspended {
		t.Fatalf("重启前应标 suspended，实际 ok=%v status=%s", ok, got.Status)
	}
	// 在途思考不得被掐断丢弃：完整落盘，未开跑的工具批次补「系统暂停」合成结果后落 suspended。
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
	if thought != "先想清楚再动手" {
		t.Fatalf("思考块应完整落盘（系统暂停不掐在途流），实际 %q，messages=%+v", thought, got.Messages)
	}
	if !strings.Contains(synth, "系统暂停") {
		t.Fatalf("未开跑的工具批次应补「系统暂停」合成结果，实际 %q", synth)
	}
	assertNoDanglingReq(t, e1.buildReq(th.ID))
	if err := e1.Sync(); err != nil {
		t.Fatalf("Sync 失败: %v", err)
	}

	e2 := New(&stubText{text: "续完"}, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	e2.ensureTestSnapshotBinding() // 落盘的显式绑定 ID 需 resolver 才能解析（见 export_test.go）
	if got, _ := e2.GetThread(th.ID); got.Status != domain.StatusSuspended {
		t.Fatalf("恢复后应保留 suspended 标记待续跑，实际 %s", got.Status)
	}
	e2.ResumeInterrupted()
	done := waitThread(t, e2, th.ID, domain.StatusSucceeded, 10*time.Second)
	last := done.Messages[len(done.Messages)-1]
	if last.Role != "assistant" {
		t.Fatalf("续跑后尾部应为 assistant，实际 %s", last.Role)
	}
	found := false
	for _, b := range last.Blocks {
		if b.Kind == "text" && b.Text == "续完" {
			found = true
		}
	}
	if !found {
		t.Fatalf("续跑回复未落历史: %+v", last.Blocks)
	}
}

// 工具执行中被重启打断：assistant 已落 toolcall、无配对 toolresult。
// 恢复不得重放该工具（副作用未知），须补合成错误 toolresult 让模型自行核实。
func TestResumeRepairsDanglingToolCall(t *testing.T) {
	dir := t.TempDir()
	stub := &recordingStub{text: "已核实，任务完成"}
	e := New(stub, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "t", []domain.Workspace{{Path: dir}})

	e.mu.Lock()
	tt := e.threads[th.ID]
	tt.Messages = []domain.Message{
		stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "跑命令"}}}),
		stampMsg(domain.Message{Role: "assistant", Blocks: []domain.Block{
			{Kind: "text", Text: "我来跑"},
			{Kind: "toolcall", ToolID: "c1", Name: "read", Args: `{}`},
		}}),
	}
	tt.Status = domain.StatusInterrupted
	e.saveThreadLocked(tt)
	e.mu.Unlock()

	e.ResumeInterrupted()
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)

	repaired := false
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "toolresult" && b.ToolID == "c1" && b.IsErr && strings.Contains(b.Text, "重启中断") {
				repaired = true
			}
		}
	}
	if !repaired {
		t.Fatalf("悬空 toolcall 应补合成错误 toolresult，历史=%+v", done.Messages)
	}
	if found, isErr := stub.sawToolResult("c1"); !found || !isErr {
		t.Fatalf("模型请求应带上合成错误 toolresult，found=%v isErr=%v", found, isErr)
	}
}

// SubThread尾部已是纯文本答复但状态仍 interrupted（答完未收尾时重启）：
// 恢复应直接推定完成置 succeeded 并补唤醒父，而不是重跑一轮子回复。
func TestResumeCompletesTextTailSubAndWakesParent(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "父继续"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})

	e.mu.Lock()
	subID := e.nextThreadID()
	sub := &domain.SubThread{
		ID: subID, ParentThreadID: parent.ID, BranchID: parent.BranchID,
		Kind: domain.KindWorker, Title: "子", Status: domain.StatusInterrupted,
		Workspaces: parent.Workspaces,
		Messages: []domain.Message{
			stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "dispatch", Text: "子任务"}}}),
			stampMsg(domain.Message{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "子已完成正文"}}}),
		},
	}
	e.subThreads[subID] = sub
	e.threads[parent.ID].Children = append(e.threads[parent.ID].Children, subID)
	e.saveSubThreadLocked(sub)
	e.saveThreadLocked(e.threads[parent.ID])
	e.mu.Unlock()

	e.ResumeInterrupted()
	subDone := waitSub(t, e, subID, domain.StatusSucceeded, 10*time.Second)
	if len(subDone.Messages) != 2 {
		t.Fatalf("文本尾推定完成不应追加新回复，子消息数=%d", len(subDone.Messages))
	}
	// 父被 done 唤醒跑新 turn 至 succeeded，历史含 done 块。
	done := waitThread(t, e, parent.ID, domain.StatusSucceeded, 10*time.Second)
	woke := false
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "done" && b.Name == subID {
				woke = true
			}
		}
	}
	if !woke {
		t.Fatalf("父历史应含子 done 唤醒块，实际 %+v", done.Messages)
	}
}
