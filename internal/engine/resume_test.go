package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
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

// 线上 bin 重启交接：进行中的 turn 经 PrepareRestart 标 interrupted 落盘，
// 新进程 LoadThreads 后 ResumeInterrupted 应续跑至 succeeded，而不是停在 pending 等人重发。
func TestRestartHandoverResumesInterruptedTurn(t *testing.T) {
	dir := t.TempDir()
	gate := &gateProvider{ch: make(chan struct{}), text: "不应到达"}
	e1 := New(gate, transport.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "活儿", []session.Workspace{{Path: dir}})
	if _, err := e1.Prompt(context.Background(), th.ID, "做活"); err != nil {
		t.Fatalf("Prompt 失败: %v", err)
	}
	waitThread(t, e1, th.ID, session.StatusRunning, 10*time.Second)

	if err := e1.PrepareRestart(); err != nil {
		t.Fatalf("PrepareRestart 失败: %v", err)
	}
	got, ok := e1.GetThread(th.ID)
	if !ok || got.Status != session.StatusInterrupted {
		t.Fatalf("重启前应标 interrupted，实际 ok=%v status=%s", ok, got.Status)
	}
	if err := e1.Sync(); err != nil {
		t.Fatalf("Sync 失败: %v", err)
	}

	e2 := New(&stubText{text: "续完"}, transport.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	if got, _ := e2.GetThread(th.ID); got.Status != session.StatusInterrupted {
		t.Fatalf("恢复后应保留 interrupted 标记待续跑，实际 %s", got.Status)
	}
	e2.ResumeInterrupted()
	done := waitThread(t, e2, th.ID, session.StatusSucceeded, 10*time.Second)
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
	e := New(stub, transport.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "t", []session.Workspace{{Path: dir}})

	e.mu.Lock()
	tt := e.threads[th.ID]
	tt.Messages = []session.Message{
		stampMsg(session.Message{Role: "user", Blocks: []session.Block{{Kind: "text", Text: "跑命令"}}}),
		stampMsg(session.Message{Role: "assistant", Blocks: []session.Block{
			{Kind: "text", Text: "我来跑"},
			{Kind: "toolcall", ToolID: "c1", Name: "read", Args: `{}`},
		}}),
	}
	tt.Status = session.StatusInterrupted
	e.saveThreadLocked(tt)
	e.mu.Unlock()

	e.ResumeInterrupted()
	done := waitThread(t, e, th.ID, session.StatusSucceeded, 10*time.Second)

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

// 子会话尾部已是纯文本答复但状态仍 interrupted（答完未收尾时重启）：
// 恢复应直接推定完成置 succeeded 并补唤醒父，而不是重跑一轮子回复。
func TestResumeCompletesTextTailSubAndWakesParent(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "父继续"}, transport.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	parent := e.CreateThread(context.Background(), "父", []session.Workspace{{Path: dir}})

	e.mu.Lock()
	subID := e.nextThreadID()
	sub := &session.SubThread{
		ID: subID, ParentThreadID: parent.ID, BranchID: parent.BranchID,
		Kind: session.KindWorker, Title: "子", Status: session.StatusInterrupted,
		Workspaces: parent.Workspaces,
		Messages: []session.Message{
			stampMsg(session.Message{Role: "user", Blocks: []session.Block{{Kind: "dispatch", Text: "子任务"}}}),
			stampMsg(session.Message{Role: "assistant", Blocks: []session.Block{{Kind: "text", Text: "子已完成正文"}}}),
		},
	}
	e.subThreads[subID] = sub
	e.threads[parent.ID].Children = append(e.threads[parent.ID].Children, subID)
	e.saveSubThreadLocked(sub)
	e.saveThreadLocked(e.threads[parent.ID])
	e.mu.Unlock()

	e.ResumeInterrupted()
	subDone := waitSub(t, e, subID, session.StatusSucceeded, 10*time.Second)
	if len(subDone.Messages) != 2 {
		t.Fatalf("文本尾推定完成不应追加新回复，子消息数=%d", len(subDone.Messages))
	}
	// 父被 done 唤醒跑新 turn 至 succeeded，历史含 done 块。
	done := waitThread(t, e, parent.ID, session.StatusSucceeded, 10*time.Second)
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
