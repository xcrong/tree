package engine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// pauseStreamStub 首轮吐半截流式增量后阻塞到 ctx 取消（模拟在途 provider 流），后续回固定文本。
type pauseStreamStub struct {
	mu      sync.Mutex
	calls   int
	started chan struct{}
	text    string
}

func (s *pauseStreamStub) Kind() string      { return "stub" }
func (s *pauseStreamStub) ModelName() string { return "stub" }
func (s *pauseStreamStub) Stream(ctx context.Context, req providers.ChatReq, emit func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	s.mu.Lock()
	n := s.calls
	s.calls++
	s.mu.Unlock()
	if n == 0 {
		emit(providers.StreamEvent{Type: "text_delta", Text: "半截未落盘"})
		close(s.started)
		<-ctx.Done()
		return providers.Message{}, ctx.Err()
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.text}}}, nil
}

func (s *pauseStreamStub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// 边界暂停：掐断在途 provider 流 → 半截丢弃不落盘，落 paused 且不起新 turn；
// ResumeThread 后重放该调用并收尾成功。
func TestPauseThreadAtBoundaryAndResume(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewEventBus()
	stub := &pauseStreamStub{started: make(chan struct{}), text: "续完"}
	e := New(stub, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "暂停边界", []domain.Workspace{{Path: dir}})
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "做活"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stub.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider 流未开始")
	}
	if err := e.PauseThread(th.ID); err != nil {
		t.Fatalf("PauseThread 失败: %v", err)
	}
	paused := waitThread(t, e, th.ID, domain.StatusPaused, 10*time.Second)
	waitThreadIdle(t, e, th.ID)
	if paused.Unread || !paused.DoneAt.IsZero() {
		t.Fatalf("暂停不得置未读/完成时间: %+v", paused)
	}
	if len(paused.Messages) != 1 || paused.Messages[0].Role != "user" {
		t.Fatalf("被掐断的流式半截不得落盘，实际消息=%+v", paused.Messages)
	}
	if got := e.taskSeq.Load(); got != 1 {
		t.Fatalf("暂停出口不得起新 turn，taskSeq=%d", got)
	}
	// 事件口径：只有 thread.interrupted/paused，没有 completed/failed。
	interrupted := 0
	for {
		select {
		case ev := <-sub:
			switch ev.Type {
			case events.EventThreadInterrupted:
				if ev.Payload != string(domain.StatusPaused) {
					t.Fatalf("暂停事件 payload 应为 paused，实际 %v", ev.Payload)
				}
				interrupted++
			case events.EventThreadCompleted, events.EventThreadFailed:
				t.Fatalf("暂停出口不得发终态事件: %s", ev.Type)
			}
		default:
			goto checkEvents
		}
	}
checkEvents:
	if interrupted != 1 {
		t.Fatalf("应有 1 条 thread.interrupted/paused，实际 %d", interrupted)
	}
	if err := e.PauseThread("th_404"); !errors.Is(err, apicontract.ErrNotFound) {
		t.Fatalf("不存在的 Thread 应 ErrNotFound，实际 %v", err)
	}
	if err := e.ResumeThread("th_404"); !errors.Is(err, apicontract.ErrNotFound) {
		t.Fatalf("不存在的 Thread 恢复应 ErrNotFound，实际 %v", err)
	}
	if err := e.ResumeThread(th.ID); err != nil {
		t.Fatalf("ResumeThread 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	last := done.Messages[len(done.Messages)-1]
	if last.Role != "assistant" || !strings.Contains(providerText(last), "续完") {
		t.Fatalf("恢复后应续跑并落最终回复，实际 %+v", last)
	}
	if stub.count() != 2 {
		t.Fatalf("被取消的首调用应重放，provider 调用次数应为 2，实际 %d", stub.count())
	}
	if err := e.PauseThread(th.ID); !errors.Is(err, apicontract.ErrConflict) {
		t.Fatalf("非 running 暂停应 ErrConflict，实际 %v", err)
	}
	if err := e.ResumeThread(th.ID); !errors.Is(err, apicontract.ErrConflict) {
		t.Fatalf("非暂停态恢复应 ErrConflict，实际 %v", err)
	}
}

func providerText(m domain.Message) string {
	var sb strings.Builder
	for _, b := range m.Blocks {
		if b.Kind == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// 前台工具批次中途暂停：取消 ctx 杀工具，剩余 calls 各补「用户暂停」合成结果闭合批次，
// 落 paused 且盘面无悬空 toolcall；恢复后继续跑至成功。
func TestPauseToolBatchFillsRemainingResults(t *testing.T) {
	dir := t.TempDir()
	started := make(chan struct{})
	stub := &scriptedCallsStub{
		first: []providers.Block{
			{Kind: "toolcall", ToolID: "call_block", Name: "blocktool", Args: "{}"},
			{Kind: "toolcall", ToolID: "call_after", Name: "ls", Args: "{}"},
		},
		text: "收尾",
	}
	e := New(stub, events.NewEventBus(), blockToolRegistry(started))
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "暂停批次", []domain.Workspace{{Path: dir}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("工具未开始执行")
	}
	if err := e.PauseThread(th.ID); err != nil {
		t.Fatalf("PauseThread 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusPaused, 10*time.Second)
	waitThreadIdle(t, e, th.ID)
	results := map[string]domain.Block{}
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "toolresult" {
				results[b.ToolID] = b
			}
		}
	}
	after, ok := results["call_after"]
	if !ok || !after.IsErr || !strings.Contains(after.Text, "用户暂停") {
		t.Fatalf("剩余调用应补「用户暂停」合成错误结果，实际 %+v", after)
	}
	if strings.Contains(after.Text, "用户中断") || strings.Contains(after.Text, "系统暂停") {
		t.Fatalf("暂停文案不得混写，实际 %q", after.Text)
	}
	assertNoDanglingReq(t, e.buildReq(th.ID))
	if err := e.ResumeThread(th.ID); err != nil {
		t.Fatalf("ResumeThread 失败: %v", err)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
}

// pauseOnCallsStub 在返回 toolcalls 的同一调用里请求暂停，锁定「assistant 已返回 calls
// 但工具还没开跑」分支：整批补合成结果，工具一次都不执行。
type pauseOnCallsStub struct {
	eng      *Engine
	threadID string
	calls    []providers.Block
	once     sync.Once
	pauseErr error
}

func (s *pauseOnCallsStub) Kind() string      { return "stub" }
func (s *pauseOnCallsStub) ModelName() string { return "stub" }
func (s *pauseOnCallsStub) Stream(_ context.Context, _ providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	s.once.Do(func() { s.pauseErr = s.eng.PauseThread(s.threadID) })
	return providers.Message{Role: "assistant", Blocks: append([]providers.Block(nil), s.calls...)}, nil
}

func TestPauseBeforeToolBatchExecutes(t *testing.T) {
	dir := t.TempDir()
	var executed atomic.Int32
	reg := tools.NewRegistry()
	reg.Register(tools.ToolDef{
		Name: "sideeffect", Description: "must not run", ReadOnly: true,
		Handler: func(context.Context, string) (tools.Result, error) {
			executed.Add(1)
			return tools.Result{Output: "ran"}, nil
		},
	})
	stub := &pauseOnCallsStub{
		calls: []providers.Block{
			{Kind: "toolcall", ToolID: "c1", Name: "sideeffect", Args: "{}"},
			{Kind: "toolcall", ToolID: "c2", Name: "sideeffect", Args: "{}"},
		},
	}
	e := New(stub, events.NewEventBus(), reg)
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "未执行批次", []domain.Workspace{{Path: dir}})
	stub.eng, stub.threadID = e, th.ID
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	done := waitThread(t, e, th.ID, domain.StatusPaused, 10*time.Second)
	waitThreadIdle(t, e, th.ID)
	if stub.pauseErr != nil {
		t.Fatalf("暂停请求应在 running 窗口受理: %v", stub.pauseErr)
	}
	if executed.Load() != 0 {
		t.Fatalf("暂停后不得执行工具批次，实际执行 %d 次", executed.Load())
	}
	for _, id := range []string{"c1", "c2"} {
		found := false
		for _, m := range done.Messages {
			for _, b := range m.Blocks {
				if b.Kind == "toolresult" && b.ToolID == id && b.IsErr && strings.Contains(b.Text, "用户暂停") {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("toolcall %s 缺「用户暂停」合成结果，历史=%+v", id, done.Messages)
		}
	}
	assertNoDanglingReq(t, e.buildReq(th.ID))
}

// pauseOnTextStub 在返回零工具答复的同一次调用里请求暂停：正常收尾优先，暂停请求作废。
type pauseOnTextStub struct {
	eng      *Engine
	threadID string
	text     string
	once     sync.Once
}

func (s *pauseOnTextStub) Kind() string      { return "stub" }
func (s *pauseOnTextStub) ModelName() string { return "stub" }
func (s *pauseOnTextStub) Stream(_ context.Context, _ providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	s.once.Do(func() { _ = s.eng.PauseThread(s.threadID) })
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.text}}}, nil
}

func TestPauseDiscardedWhenZeroToolTurnSucceeds(t *testing.T) {
	bus := events.NewEventBus()
	stub := &pauseOnTextStub{text: "答完"}
	e := New(stub, bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "收尾优先", []domain.Workspace{{Path: t.TempDir()}})
	stub.eng, stub.threadID = e, th.ID
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	waitThreadIdle(t, e, th.ID)
	if last := done.Messages[len(done.Messages)-1]; providerText(last) != "答完" {
		t.Fatalf("应正常收尾，实际 %+v", last)
	}
	e.mu.Lock()
	_, paused := e.pauseReq[th.ID]
	e.mu.Unlock()
	if paused {
		t.Fatal("收尾优先：pauseReq 不应残留在 finalize")
	}
	for {
		select {
		case ev := <-sub:
			if ev.Type == events.EventThreadInterrupted {
				t.Fatalf("收尾优先时不得发暂停事件: %v", ev.Payload)
			}
		default:
			return
		}
	}
}

// paused 线程不被 WakeQueue 唤醒（入队与启动尾扫都不顶起来）；恢复后才正常消费。
func TestPausedThreadNotWokenByWakeQueue(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "暂停父", []domain.Workspace{{Path: dir}})
	e.setStatus(th.ID, domain.StatusPaused)
	if !e.enqueueWake(th.ID, domain.Block{Kind: "done", Name: "th_sub", Text: "子完成"}) {
		t.Fatal("WakeQueue 入队失败")
	}
	e.ResumeInterrupted() // 尾扫也不得唤醒 paused
	got, _ := e.GetThread(th.ID)
	if got.Status != domain.StatusPaused {
		t.Fatalf("paused 线程不应被 WakeQueue 唤醒，实际 %s", got.Status)
	}
	if len(got.WakeQueue) != 1 || len(got.Messages) != 0 {
		t.Fatalf("WakeQueue 须原样保留且不起新 turn，queue=%d msgs=%d", len(got.WakeQueue), len(got.Messages))
	}
	if err := e.ResumeThread(th.ID); err != nil {
		t.Fatalf("ResumeThread 失败: %v", err)
	}
	dead := time.Now().Add(10 * time.Second)
	for time.Now().Before(dead) {
		if cur, _ := e.GetThread(th.ID); cur.Status == domain.StatusSucceeded && len(cur.WakeQueue) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("恢复后应消费 WakeQueue，当前=%+v", got)
}

// restartCountStub 只数调用次数：重启后「不该再跑」的断言靠它（零调用＝用户暂停意图被尊重）。
type restartCountStub struct {
	calls atomic.Int32
	text  string
}

func (s *restartCountStub) Kind() string      { return "stub" }
func (s *restartCountStub) ModelName() string { return "stub" }
func (s *restartCountStub) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	s.calls.Add(1)
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.text}}}, nil
}

// createIdleSubThread 在父 Thread 下登记一个不跑 loop 的 SubThread（模拟崩溃前已落盘的子单）。
func createIdleSubThread(t *testing.T, e *Engine, parent domain.Thread, title string) domain.SubThread {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	sub := &domain.SubThread{
		ID: e.nextThreadID(), ParentThreadID: parent.ID, BranchID: parent.BranchID,
		Kind: domain.KindWorker, Title: title, Status: domain.StatusPending,
		Workspaces: domain.CloneWorkspaces(parent.Workspaces),
		ProviderID: parent.ProviderID, Model: parent.Model,
	}
	e.subThreads[sub.ID] = sub
	e.registerNewConvLocked(sub.ID)
	if p, ok := e.threads[parent.ID]; ok {
		p.Children = append(p.Children, sub.ID)
		e.saveThreadLocked(p)
	}
	e.saveSubThreadLocked(sub)
	return *sub
}

// markCrashedRunning 把会话伪装成「turn 正在跑」：盘上/内存都是 running、e.running 在册，
// 但不真起 loop——正是「点了暂停 → 边界还没落盘就崩溃/强杀」前的那一瞬间。
// 返回后 PauseThread 的受理条件（running 且 status==running）成立。
func markCrashedRunning(t *testing.T, e *Engine, id string) {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if th, ok := e.threads[id]; ok {
		th.Status = domain.StatusRunning
		th.Messages = []domain.Message{stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "做活"}}})}
		e.running[id] = true
		e.saveThreadLocked(th)
		return
	}
	s, ok := e.subThreads[id]
	if !ok {
		t.Fatalf("会话 %s 不存在", id)
	}
	s.Status = domain.StatusRunning
	if len(s.Messages) == 0 {
		s.Messages = []domain.Message{stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "dispatch", Text: "干活"}}})}
	}
	e.running[id] = true
	e.saveSubThreadLocked(s)
}

// 用户暂停意图必须跨重启存活（核心 bug 锁定）：点了暂停并返回 200，但边界还没落盘就崩溃/强杀，
// 重启不得被 ResumeInterrupted 当成普通 interrupted 自动续跑——应落 paused、清请求、零新调用，
// 且之后 ResumeThread 仍能正常恢复续跑。SubThread 同口径。
func TestUserPauseRequestSurvivesCrash(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "旧引擎不该被用"}, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "崩溃暂停", []domain.Workspace{{Path: dir}})
	sub := createIdleSubThread(t, e1, th, "子任务")
	markCrashedRunning(t, e1, th.ID)
	markCrashedRunning(t, e1, sub.ID)

	// 真实写入点：PauseThread 受理即已把暂停请求落盘（不跑 loop，模拟边界落态前崩溃）。
	if err := e1.PauseThread(th.ID); err != nil {
		t.Fatalf("PauseThread(Thread) 失败: %v", err)
	}
	if err := e1.PauseThread(sub.ID); err != nil {
		t.Fatalf("PauseThread(SubThread) 失败: %v", err)
	}

	stub := &restartCountStub{text: "不该跑"}
	e2 := New(stub, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	e2.ensureTestSnapshotBinding()
	if got, _ := e2.GetThread(th.ID); got.Status != domain.StatusInterrupted {
		t.Fatalf("LoadThreads 应把盘上 running 标 interrupted，实际 %s", got.Status)
	}
	if got, _ := e2.GetSubThread(sub.ID); got.Status != domain.StatusInterrupted {
		t.Fatalf("SubThread 同口径应标 interrupted，实际 %s", got.Status)
	}

	e2.ResumeInterrupted()
	paused, _ := e2.GetThread(th.ID)
	if paused.Status != domain.StatusPaused {
		t.Fatalf("用户暂停意图应落 paused 而非自动续跑，实际 %s", paused.Status)
	}
	if paused.PauseRequested != "" {
		t.Fatalf("落 paused 后不得遗留 PauseRequested，实际 %q", paused.PauseRequested)
	}
	subPaused, _ := e2.GetSubThread(sub.ID)
	if subPaused.Status != domain.StatusPaused || subPaused.PauseRequested != "" {
		t.Fatalf("SubThread 应同样落 paused 且清请求，实际 %s/%q", subPaused.Status, subPaused.PauseRequested)
	}
	if stub.calls.Load() != 0 {
		t.Fatalf("重启后不得有任何 provider 调用，实际 %d", stub.calls.Load())
	}
	// 盘面核对：再开一次库确认清掉的字段真落了盘（不是只留内存）。
	e3 := New(&stubText{text: "x"}, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads(3) 失败: %v", err)
	}
	if got, _ := e3.GetThread(th.ID); got.Status != domain.StatusPaused || got.PauseRequested != "" {
		t.Fatalf("盘面应为 paused 且无残留请求，实际 %s/%q", got.Status, got.PauseRequested)
	}
	if gs, _ := e3.GetSubThread(sub.ID); gs.PauseRequested != "" {
		t.Fatalf("盘面 SubThread 不得残留请求，实际 %q", gs.PauseRequested)
	}
	// 落 paused 后 ResumeThread 照常恢复。
	if err := e2.ResumeThread(th.ID); err != nil {
		t.Fatalf("ResumeThread 失败: %v", err)
	}
	waitThread(t, e2, th.ID, domain.StatusSucceeded, 10*time.Second)
	if stub.calls.Load() == 0 {
		t.Fatal("ResumeThread 后应续跑并调用 provider")
	}
}

// 正常边界暂停跑完后盘面不得残留请求字段：状态已 paused 而 PauseRequested 还挂着，
// 下次重启会被误判成待暂停/干扰恢复；重启的 ResumeInterrupted 也不得把它续跑起来。
func TestPauseRequestClearedAfterBoundaryPause(t *testing.T) {
	dir := t.TempDir()
	stub := &pauseStreamStub{started: make(chan struct{}), text: "续完"}
	e := New(stub, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "边界暂停", []domain.Workspace{{Path: dir}})
	if _, err := e.Prompt(context.Background(), th.ID, "做活"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stub.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider 流未开始")
	}
	if err := e.PauseThread(th.ID); err != nil {
		t.Fatalf("PauseThread 失败: %v", err)
	}
	waitThread(t, e, th.ID, domain.StatusPaused, 10*time.Second)
	waitThreadIdle(t, e, th.ID)

	re := New(&stubText{text: "x"}, events.NewEventBus(), tools.NewRegistry())
	re.SetStoreDir(dir)
	if err := re.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	got, _ := re.GetThread(th.ID)
	if got.Status != domain.StatusPaused {
		t.Fatalf("盘面应为 paused，实际 %s", got.Status)
	}
	if got.PauseRequested != "" {
		t.Fatalf("落态后盘面不得残留 PauseRequested，实际 %q", got.PauseRequested)
	}
	// 尾部扫描（WakeQueue/PendingSteer 两个入口）都不许把落成 paused 的线程捡起来。
	if !re.enqueueWake(th.ID, domain.Block{Kind: "done", Name: "th_sub", Text: "子完成"}) {
		t.Fatal("WakeQueue 入队失败")
	}
	re.ResumeInterrupted()
	if again, _ := re.GetThread(th.ID); again.Status != domain.StatusPaused ||
		len(again.WakeQueue) != 1 || len(again.Messages) != 1 {
		t.Fatalf("paused 线程不得被续跑/尾部扫描唤醒，status=%s queue=%d msgs=%d",
			again.Status, len(again.WakeQueue), len(again.Messages))
	}
}

// Interrupt 必须把暂停请求（内存 + 落盘字段）一起清掉并落盘：点了暂停又立刻中断，
// 崩在这中间时重启要按中断语义（interrupted → 续跑），不能被陈旧请求落成 paused。
func TestInterruptClearsPauseRequestAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "x"}, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "暂停后中断", []domain.Workspace{{Path: dir}})
	markCrashedRunning(t, e1, th.ID)
	if err := e1.PauseThread(th.ID); err != nil {
		t.Fatalf("PauseThread 失败: %v", err)
	}
	if err := e1.Interrupt(th.ID); err != nil {
		t.Fatalf("Interrupt 失败: %v", err)
	}

	stub := &restartCountStub{text: "续跑"}
	e2 := New(stub, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	e2.ensureTestSnapshotBinding()
	if got, _ := e2.GetThread(th.ID); got.PauseRequested != "" {
		t.Fatalf("Interrupt 后盘面不得残留暂停请求，实际 %q", got.PauseRequested)
	}
	e2.ResumeInterrupted()
	waitThread(t, e2, th.ID, domain.StatusSucceeded, 10*time.Second)
	if stub.calls.Load() == 0 {
		t.Fatal("按中断语义应自动续跑（未被陈旧暂停请求落成 paused）")
	}
}

// 系统暂停请求（PauseRequested=suspended，SuspendAll 的落盘形态）重启后仍要自动续跑并清字段：
// 加了「尊重用户 paused」的语义，不能顺手把系统续跑也拦掉。
func TestSuspendRequestStillAutoResumesAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "x"}, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "系统暂停", []domain.Workspace{{Path: dir}})
	markCrashedRunning(t, e1, th.ID)
	e1.mu.Lock()
	e1.requestPauseLocked(th.ID, domain.StatusSuspended)
	e1.mu.Unlock()

	stub := &restartCountStub{text: "系统续跑"}
	e2 := New(stub, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	e2.ensureTestSnapshotBinding()
	e2.ResumeInterrupted()
	done := waitThread(t, e2, th.ID, domain.StatusSucceeded, 10*time.Second)
	if done.PauseRequested != "" {
		t.Fatalf("续跑后不得残留 PauseRequested，实际 %q", done.PauseRequested)
	}
	if stub.calls.Load() == 0 {
		t.Fatal("系统暂停请求应自动续跑")
	}
	e3 := New(&stubText{text: "x"}, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads(3) 失败: %v", err)
	}
	if got, _ := e3.GetThread(th.ID); got.PauseRequested != "" {
		t.Fatalf("盘面不得残留 PauseRequested，实际 %q", got.PauseRequested)
	}
}
