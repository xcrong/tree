package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// superDoneBlocks 收集 Super 消息流与待消费 WakeQueue 里 Name==name、Args==args 的 done 块
// （入队后可能还未出队成消息；两处都扫，离线/跑中都不漏）。
func superDoneBlocks(e *Engine, superID, name, args string) []domain.Block {
	th, ok := e.GetThread(superID)
	if !ok {
		return nil
	}
	pick := func(blocks []domain.Block) []domain.Block {
		var out []domain.Block
		for _, b := range blocks {
			if b.Kind == "done" && b.Args == args && b.Name == name {
				out = append(out, b)
			}
		}
		return out
	}
	var out []domain.Block
	for _, m := range th.Messages {
		out = append(out, pick(m.Blocks)...)
	}
	e.mu.Lock()
	if t, ok := e.threads[superID]; ok {
		out = append(out, pick(t.WakeQueue)...)
	}
	e.mu.Unlock()
	return out
}

// TestSuperNotifiedOnDispatchedThreadSucceeded 是回归测试：此前 tree_create_thread 派发出的
// Thread 成功收尾时 Super 收不到任何通知（击穿总管闭环：派完就断线）。修复后一次完成恰投一条
// compact done 块并唤醒 Super；追派后的第二次完成再投一条（每完成一次投一次，不重不漏）。
func TestSuperNotifiedOnDispatchedThreadSucceeded(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "任务完成"})
	super := mustEnsureSuper(t, e)
	ctx := context.Background()
	br, err := e.CreateBranch(ctx, "派发项目", []domain.Workspace{{Path: t.TempDir()}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	res := e.runSuperTool(ctx, super.ID, "tree_create_thread",
		`{"description":"派发任务","branchId":"`+br.ID+`","title":"做事","task":"目标:演示。范围:当前目录。验收:回复完成。"}`)
	if res.IsErr {
		t.Fatalf("tree_create_thread 失败: %s", res.Output)
	}
	var created struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal([]byte(res.Output), &created); err != nil || created.ThreadID == "" {
		t.Fatalf("tree_create_thread 回包不符: %s err=%v", res.Output, err)
	}
	done := waitThread(t, e, created.ThreadID, domain.StatusSucceeded, 10*time.Second)
	if done.DispatchedBySuper != super.ID {
		t.Fatalf("派发关联应记 Super ID %s，实际 %q", super.ID, done.DispatchedBySuper)
	}
	// Super 被唤醒并消费 done 块：成功通知出现在消息流，且 Super 新起的 turn 跑到 succeeded。
	waitFor(t, "派发 Thread 成功通知唤醒 Super", 10*time.Second, func() bool {
		if len(superDoneBlocks(e, super.ID, created.ThreadID, "thread_succeeded")) == 0 {
			return false
		}
		th, ok := e.GetThread(super.ID)
		return ok && th.Status == domain.StatusSucceeded && th.WakeQueueCount == 0
	})
	blocks := superDoneBlocks(e, super.ID, created.ThreadID, "thread_succeeded")
	if len(blocks) != 1 {
		t.Fatalf("一次完成应恰投一条成功通知，实际 %d", len(blocks))
	}
	for _, want := range []string{created.ThreadID, "做事", "succeeded", "<threadSummary>\n", "only tree_read"} {
		if !strings.Contains(blocks[0].Text, want) {
			t.Fatalf("成功通知应含 %q，实际 %q", want, blocks[0].Text)
		}
	}
	// done 块已带完整 threadSummary，不得再催 Super 重复 tree_read 复读。
	if strings.Contains(blocks[0].Text, "Read it with tree_read to review") {
		t.Fatalf("成功通知不应再催生重复 tree_read 复读，实际 %q", blocks[0].Text)
	}
	// tree_send 追派后的第二次完成是新完成事件：再投一条（不被同键去重吞掉，也不重复投）。
	res = e.runSuperTool(ctx, super.ID, "tree_send",
		`{"description":"追派","threadId":"`+created.ThreadID+`","message":"再确认一次"}`)
	if res.IsErr {
		t.Fatalf("tree_send 失败: %s", res.Output)
	}
	waitFor(t, "追派后第二次成功通知", 10*time.Second, func() bool {
		return len(superDoneBlocks(e, super.ID, created.ThreadID, "thread_succeeded")) == 2
	})
	waitFor(t, "Super 消费第二条通知后回到终态", 10*time.Second, func() bool {
		th, ok := e.GetThread(super.ID)
		return ok && th.Status == domain.StatusSucceeded && th.WakeQueueCount == 0
	})
	if n := len(superDoneBlocks(e, super.ID, created.ThreadID, "thread_succeeded")); n != 2 {
		t.Fatalf("两次完成应恰投两条成功通知，实际 %d", n)
	}
}

// TestSuperCompletionCallbackCarriesFullSummary 是回归测试：Super 派发的 Thread 成功收尾时，
// 完成回调 done 块要带上该 Thread 的完整最终 summary，且不做 300/1000 字截断——
// 改前回调正文只有模板（根本没带 summary），补上后也不能在统一通知截断处被砍。
func TestSuperCompletionCallbackCarriesFullSummary(t *testing.T) {
	// >1000 rune 的最终 summary：同时越过 300 rune 与 notifySuper 原来的 1000 rune 上限。
	longSummary := strings.Repeat("长", 320) + "【结尾锚点】" + strings.Repeat("尾", 800)
	e := newSuperTestEngine(t, &superStubProvider{text: longSummary})
	super := mustEnsureSuper(t, e)
	ctx := context.Background()
	br, err := e.CreateBranch(ctx, "长汇总派发", []domain.Workspace{{Path: t.TempDir()}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	res := e.runSuperTool(ctx, super.ID, "tree_create_thread",
		`{"description":"派发长汇总任务","branchId":"`+br.ID+`","title":"长汇总","task":"目标:演示。验收:回复完成。"}`)
	if res.IsErr {
		t.Fatalf("tree_create_thread 失败: %s", res.Output)
	}
	var created struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal([]byte(res.Output), &created); err != nil || created.ThreadID == "" {
		t.Fatalf("tree_create_thread 回包不符: %s err=%v", res.Output, err)
	}
	waitFor(t, "派发 Thread 完成回调送达", 10*time.Second, func() bool {
		return len(superDoneBlocks(e, super.ID, created.ThreadID, "thread_succeeded")) > 0
	})
	blocks := superDoneBlocks(e, super.ID, created.ThreadID, "thread_succeeded")
	if len(blocks) != 1 {
		t.Fatalf("一次完成应恰投一条完成回调，实际 %d", len(blocks))
	}
	if !strings.Contains(blocks[0].Text, longSummary) {
		t.Fatalf("完成回调应完整带出 >300 字最终 summary（%d rune，含结尾锚点），实际正文 %d rune：%q",
			len([]rune(longSummary)), len([]rune(blocks[0].Text)), blocks[0].Text)
	}
}

// TestSuperCompletionEmptySummaryStillPointsToTreeRead：Thread 无 summary（空正文连续 3 次空跑后收尾）
// 时 done 块根本没有 <threadSummary> 可看，尾句不得引用不存在的摘要，仍得指路 tree_read 看结果。
func TestSuperCompletionEmptySummaryStillPointsToTreeRead(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: ""})
	super := mustEnsureSuper(t, e)
	ctx := context.Background()
	br, err := e.CreateBranch(ctx, "空汇总派发", []domain.Workspace{{Path: t.TempDir()}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	res := e.runSuperTool(ctx, super.ID, "tree_create_thread",
		`{"description":"派发空汇总任务","branchId":"`+br.ID+`","title":"空汇总","task":"目标:演示。验收:回复完成。"}`)
	if res.IsErr {
		t.Fatalf("tree_create_thread 失败: %s", res.Output)
	}
	var created struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal([]byte(res.Output), &created); err != nil || created.ThreadID == "" {
		t.Fatalf("tree_create_thread 回包不符: %s err=%v", res.Output, err)
	}
	waitFor(t, "空汇总完成回调送达", 10*time.Second, func() bool {
		return len(superDoneBlocks(e, super.ID, created.ThreadID, "thread_succeeded")) > 0
	})
	blocks := superDoneBlocks(e, super.ID, created.ThreadID, "thread_succeeded")
	if strings.Contains(blocks[0].Text, "<threadSummary>") {
		t.Fatalf("空汇总不应有 threadSummary 标签，实际 %q", blocks[0].Text)
	}
	if !strings.Contains(blocks[0].Text, "Read it with tree_read to review the result") {
		t.Fatalf("无摘要时尾句应仍指路 tree_read 看结果，实际 %q", blocks[0].Text)
	}
}

// TestSuperNotNotifiedForUndispatchedAndSuperSelfCompletion：不由 Super 派发的 Thread 成功不打扰
// 总管，Super 自身完成也不自唤醒；同一完成 rev 重复通知只投一次（新 rev 才再投）。
func TestSuperNotNotifiedForUndispatchedAndSuperSelfCompletion(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "普通完成"})
	super := mustEnsureSuper(t, e)
	ctx := context.Background()

	plain := e.CreateThread(ctx, "用户自建", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(ctx, plain.ID, "干活"); err != nil {
		t.Fatalf("Prompt 失败: %v", err)
	}
	waitThread(t, e, plain.ID, domain.StatusSucceeded, 10*time.Second)
	// 负向断言观察窗：等待可能迟到的（不应发生的）成功通知不会落进 Super。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, plain.ID, "thread_succeeded")); n != 0 {
		t.Fatalf("非 Super 派发的 Thread 成功不应通知 Super，实际 %d 条", n)
	}

	// Super 自身完成不得自唤醒。
	if _, err := e.PromptBlocks(ctx, super.ID, []BlockInput{{Kind: "text", Text: "汇报"}}); err != nil {
		t.Fatalf("PromptBlocks(super) 失败: %v", err)
	}
	waitThread(t, e, super.ID, domain.StatusSucceeded, 10*time.Second)
	// 负向断言观察窗：Super 自完成通知不应入自己的消息流/队列。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, super.ID, "thread_succeeded")); n != 0 {
		t.Fatalf("Super 自身完成不应通知自己，实际 %d 条", n)
	}

	// 同一完成 rev 重复调用只投一次；新 rev（新的一次完成）才再投。
	marked := e.CreateThread(ctx, "派发标记", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	if t2, ok := e.threads[marked.ID]; ok {
		t2.DispatchedBySuper = super.ID
		t2.Status = domain.StatusSucceeded
	}
	e.mu.Unlock()
	e.notifySuperThreadSucceeded(marked.ID, 101)
	e.notifySuperThreadSucceeded(marked.ID, 101)
	if n := len(superDoneBlocks(e, super.ID, marked.ID, "thread_succeeded")); n != 1 {
		t.Fatalf("同一完成 rev 重复通知应只投一次，实际 %d", n)
	}
	e.notifySuperThreadSucceeded(marked.ID, 102)
	if n := len(superDoneBlocks(e, super.ID, marked.ID, "thread_succeeded")); n != 2 {
		t.Fatalf("新完成 rev 应再投一条，实际 %d", n)
	}
	// 未派发标记的 Thread 直接调也不投（同步返回，无需观察窗）。
	e.notifySuperThreadSucceeded(plain.ID, 999)
	if n := len(superDoneBlocks(e, super.ID, plain.ID, "thread_succeeded")); n != 0 {
		t.Fatalf("未派发 Thread 不应通知 Super（直接调用亦然），实际 %d", n)
	}
}

// TestDispatchedBySuperPersistsAcrossReload：派发关联随轻头落盘，重启后仍保留
// （否则重启后派发 Thread 完成会丢通知）。
func TestDispatchedBySuperPersistsAcrossReload(t *testing.T) {
	dir := t.TempDir()
	prov := &superStubProvider{text: "完成"}
	e1 := newSuperTestEngine(t, prov)
	e1.SetStoreDir(dir)
	super := mustEnsureSuper(t, e1)
	ctx := context.Background()
	br, err := e1.CreateBranch(ctx, "持久化", []domain.Workspace{{Path: t.TempDir()}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	res := e1.runSuperTool(ctx, super.ID, "tree_create_thread",
		`{"description":"派发任务","branchId":"`+br.ID+`","title":"持久化派发","task":"目标:演示。验收:回复完成。"}`)
	if res.IsErr {
		t.Fatalf("tree_create_thread 失败: %s", res.Output)
	}
	var created struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal([]byte(res.Output), &created); err != nil || created.ThreadID == "" {
		t.Fatalf("tree_create_thread 回包不符: %s err=%v", res.Output, err)
	}
	waitThread(t, e1, created.ThreadID, domain.StatusSucceeded, 10*time.Second)
	waitFor(t, "Super 消费成功通知", 10*time.Second, func() bool {
		th, ok := e1.GetThread(super.ID)
		return ok && th.Status == domain.StatusSucceeded && th.WakeQueueCount == 0 &&
			len(superDoneBlocks(e1, super.ID, created.ThreadID, "thread_succeeded")) == 1
	})
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	e2 := newSuperTestEngine(t, prov)
	t.Cleanup(func() { _ = e2.CloseStateStore() })
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	got, ok := e2.GetThread(created.ThreadID)
	if !ok || got.DispatchedBySuper != super.ID {
		t.Fatalf("重启后派发关联应保留为 %s，实际 ok=%v %q", super.ID, ok, got.DispatchedBySuper)
	}
}

// TestSuperDispatchedCompletionStaysOutOfHumanInbox 是回归测试：Super 派发的 Thread 跑完，
// 结果只经 done 块回传 Super，不进人的收件箱、也不亮侧栏未读点；
// 人自己派的 Thread 完成照旧进收件箱（两者同一引擎同一时段对比）。
// 修前必红：终态统一标未读 + ListInbox 只按 Unread||NeedsUser 选，派发 Thread 混进人的收件箱。
func TestSuperDispatchedCompletionStaysOutOfHumanInbox(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "完成"})
	super := mustEnsureSuper(t, e)
	ctx := context.Background()
	br, err := e.CreateBranch(ctx, "派发不进收件箱", []domain.Workspace{{Path: t.TempDir()}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	res := e.runSuperTool(ctx, super.ID, "tree_create_thread",
		`{"description":"派发任务","branchId":"`+br.ID+`","title":"派发活","task":"目标:演示。验收:回复完成。"}`)
	if res.IsErr {
		t.Fatalf("tree_create_thread 失败: %s", res.Output)
	}
	var created struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal([]byte(res.Output), &created); err != nil || created.ThreadID == "" {
		t.Fatalf("tree_create_thread 回包不符: %s err=%v", res.Output, err)
	}
	// 人自己派的 Thread：同一时段跑完，照旧进收件箱。
	human := e.CreateThread(ctx, "人派活", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(ctx, human.ID, "干活"); err != nil {
		t.Fatalf("Prompt 失败: %v", err)
	}

	done := waitThread(t, e, created.ThreadID, domain.StatusSucceeded, 10*time.Second)
	if done.Unread {
		t.Fatalf("Super 派发的 Thread 完成不应标未读（否则侧栏亮未读点且无收件箱条目可熄）")
	}
	waitThread(t, e, human.ID, domain.StatusSucceeded, 10*time.Second)
	ids := make(map[string]bool)
	var inbox []string
	for _, it := range e.ListInbox() {
		ids[it.ID] = true
		inbox = append(inbox, it.ID)
	}
	if ids[created.ThreadID] {
		t.Fatalf("Super 派发的 %s 不应进人的收件箱，实际 %v", created.ThreadID, inbox)
	}
	if !ids[human.ID] {
		t.Fatalf("人派的 %s 完成应进收件箱，实际 %v", human.ID, inbox)
	}
	// 不进收件箱不等于不通知：完成回调 done 块照常送达 Super。
	waitFor(t, "派发 Thread 完成回调送达 Super", 10*time.Second, func() bool {
		return len(superDoneBlocks(e, super.ID, created.ThreadID, "thread_succeeded")) == 1
	})
}

// deferredGate 是一条子单任务的阻塞闸：gate 未关时子单 Stream 挂住（loop 活着，e.running 在册），
// entered 供事件等待「子单已进入 provider 阻塞」这个确定时点（AGENTS.md §5，不 sleep 猜时序）。
type deferredGate struct {
	gate    chan struct{}
	entered chan struct{}
	once    sync.Once
}

// dispatchTaskText 取请求里子单首条 dispatch 任务文本（按任务文本给不同子单分派不同闸）。
func dispatchTaskText(req providers.ChatReq) string {
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "dispatch" {
				return strings.TrimSpace(b.Text)
			}
		}
	}
	return ""
}

// superDeferredSpawnProvider 是「父派发后子单挂住」的脚本桩（复现 Super 派发 Thread
// 本轮先收尾、子单仍在跑的场景）：
//   - Super 自身请求回文本（被完成回调唤醒后能正常收尾）；
//   - 父 Thread 第 1 次主请求回 firstCalls（spawn 工具调用），之后每次回文本收尾；
//   - 子单请求（首条 dispatch 块）在按任务文本选的 gate 上阻塞，放行后回文本成功。
type superDeferredSpawnProvider struct {
	superID     string
	firstCalls  []providers.Block
	gates       map[string]*deferredGate
	failParents bool

	mu    sync.Mutex
	calls map[string]int
}

func (p *superDeferredSpawnProvider) Kind() string      { return "stub" }
func (p *superDeferredSpawnProvider) ModelName() string { return "stub" }

func (p *superDeferredSpawnProvider) Stream(ctx context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	if p.superID != "" && req.ThreadID == p.superID {
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "总管收到"}}}, nil
	}
	if task := dispatchTaskText(req); task != "" {
		if g := p.gates[task]; g != nil {
			g.once.Do(func() { close(g.entered) })
			select {
			case <-ctx.Done():
				return providers.Message{}, ctx.Err()
			case <-g.gate:
			}
			return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "子完成:" + task}}}, nil
		}
	}
	p.mu.Lock()
	n := p.calls[req.ThreadID]
	p.calls[req.ThreadID] = n + 1
	p.mu.Unlock()
	if n == 0 {
		return providers.Message{Role: "assistant", Blocks: p.firstCalls}, nil
	}
	if p.failParents {
		return providers.Message{}, fmt.Errorf("stub provider failure")
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "父完成"}}}, nil
}

func (p *superDeferredSpawnProvider) mainCalls(threadID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[threadID]
}

// dispatchFromSuper 经 tree_create_thread 派发一个顶层 Thread，返回其 ID。
func dispatchFromSuper(t *testing.T, e *Engine, superID, title string) string {
	t.Helper()
	ctx := context.Background()
	br, err := e.CreateBranch(ctx, title, []domain.Workspace{{Path: t.TempDir()}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	res := e.runSuperTool(ctx, superID, "tree_create_thread",
		`{"description":"派发任务","branchId":"`+br.ID+`","title":"`+title+`","task":"目标:演示。验收:回复完成。"}`)
	if res.IsErr {
		t.Fatalf("tree_create_thread 失败: %s", res.Output)
	}
	var created struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal([]byte(res.Output), &created); err != nil || created.ThreadID == "" {
		t.Fatalf("tree_create_thread 回包不符: %s err=%v", res.Output, err)
	}
	return created.ThreadID
}

func waitClosed(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("等待 %s 超时", what)
	}
}

// TestSuperDispatchedThreadWithRunningSubThreadDefersSucceededNotify 锁定 bug：
// Super 派发的顶层 Thread 本轮收尾（succeeded）时其 spawn 的 SubThread 还在跑，引擎不得
// 把这轮暂歇当完成回传 done block；等子单结束、父被唤醒走到真正空闲再恰回传一条。
func TestSuperDispatchedThreadWithRunningSubThreadDefersSucceededNotify(t *testing.T) {
	g := &deferredGate{gate: make(chan struct{}), entered: make(chan struct{})}
	prov := &superDeferredSpawnProvider{
		firstCalls: []providers.Block{{
			Kind: "toolcall", ToolID: "call_spawn_1", Name: "spawn",
			Args: `{"description":"派子任务","title":"子任务甲","task":"子任务甲","kind":"worker"}`,
		}},
		gates: map[string]*deferredGate{"子任务甲": g},
		calls: map[string]int{},
	}
	e := newSuperTestEngine(t, prov)
	super := mustEnsureSuper(t, e)
	prov.superID = super.ID
	parentID := dispatchFromSuper(t, e, super.ID, "延迟回报")
	// 子单进入 provider 阻塞（loop 活着，e.running 在册）。
	waitClosed(t, "子单进入 provider 阻塞", g.entered)
	th, _ := e.GetThread(parentID)
	if len(th.Children) != 1 {
		t.Fatalf("父应 spawn 出 1 个子单，实际 %v", th.Children)
	}
	childID := th.Children[0]
	// 父本轮收尾：succeeded，但子单仍在跑。
	waitFor(t, "父本轮收尾 succeeded（子单仍 running）", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		if !ok || cur.Status != domain.StatusSucceeded {
			return false
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.running[childID]
	})
	// 负向断言观察窗（AGENTS.md §5）：子单 running 期间不应过早回传 success done block。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 0 {
		t.Fatalf("子单仍 running 时不应回传 succeeded done block，实际 %d 条", n)
	}
	// 放行子单 → 子终态唤醒父 → 父起新一轮真收尾 → 恰回传一条。
	close(g.gate)
	waitSub(t, e, childID, domain.StatusSucceeded, 10*time.Second)
	waitFor(t, "子单结束后父真正空闲并回传完成回调", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusSucceeded && cur.WakeQueueCount == 0 &&
			len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")) == 1
	})
	// 负向观察窗：确认只发一条（不重复）。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 1 {
		t.Fatalf("完成回调应恰一条，实际 %d 条", n)
	}
}

// TestSuperDispatchedThreadNotifiesOnceOnlyAfterLastSubThreadSettles：两子单只放行一个时，
// 父被唤醒跑完一轮但还有子单在跑，仍不得回传；最后一个子单结束后才发且只发一条。
func TestSuperDispatchedThreadNotifiesOnceOnlyAfterLastSubThreadSettles(t *testing.T) {
	gA := &deferredGate{gate: make(chan struct{}), entered: make(chan struct{})}
	gB := &deferredGate{gate: make(chan struct{}), entered: make(chan struct{})}
	prov := &superDeferredSpawnProvider{
		firstCalls: []providers.Block{
			{Kind: "toolcall", ToolID: "call_spawn_1", Name: "spawn", Args: `{"description":"派子任务甲","title":"子甲","task":"子任务甲","kind":"worker"}`},
			{Kind: "toolcall", ToolID: "call_spawn_2", Name: "spawn", Args: `{"description":"派子任务乙","title":"子乙","task":"子任务乙","kind":"worker"}`},
		},
		gates: map[string]*deferredGate{"子任务甲": gA, "子任务乙": gB},
		calls: map[string]int{},
	}
	e := newSuperTestEngine(t, prov)
	super := mustEnsureSuper(t, e)
	prov.superID = super.ID
	parentID := dispatchFromSuper(t, e, super.ID, "最后一个子单")
	waitClosed(t, "子单甲进入 provider 阻塞", gA.entered)
	waitClosed(t, "子单乙进入 provider 阻塞", gB.entered)
	waitFor(t, "父本轮收尾 succeeded（两子单仍 running）", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusSucceeded && len(cur.Children) == 2
	})
	// 负向断言观察窗（AGENTS.md §5）：确认这段时间内不应发生的通知仍未出现。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 0 {
		t.Fatalf("子单仍 running 时不应回传 succeeded done block，实际 %d 条", n)
	}
	// 只放行子单甲：父被唤醒跑完一轮，但子单乙仍在跑 → 仍不得回传。
	close(gA.gate)
	waitFor(t, "父被甲唤醒后收尾一轮（乙仍 running）", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		// 父主请求第 3 次（spawn 轮 + 首轮收尾 + 被甲唤醒的新一轮）才表示甲确已唤醒父并跑完一轮。
		if !ok || cur.Status != domain.StatusSucceeded || prov.mainCalls(parentID) < 3 {
			return false
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return !e.running[parentID]
	})
	// 负向断言观察窗（AGENTS.md §5）：确认这段时间内不应发生的通知仍未出现。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 0 {
		t.Fatalf("尚有子单乙 running 时不应回传 succeeded done block，实际 %d 条", n)
	}
	// 放行乙（最后一个子单）→ 父再被唤醒走到真正空闲 → 恰发一条。
	close(gB.gate)
	waitFor(t, "最后子单结束后回传完成回调恰一条", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusSucceeded && cur.WakeQueueCount == 0 &&
			len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")) == 1
	})
	// 负向断言观察窗（AGENTS.md §5）：确认这段时间内不应发生的通知仍未出现。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 1 {
		t.Fatalf("完成回调应恰一条，实际 %d 条", n)
	}
}

// TestSuperDispatchedThreadNotifiesAfterSubThreadCancelledWithoutWake：子单被用户取消（设计上不唤醒父）
// 时，父此前被推迟的完成回调不能永久丢失：子单收尾复核补发恰一条。
func TestSuperDispatchedThreadNotifiesAfterSubThreadCancelledWithoutWake(t *testing.T) {
	g := &deferredGate{gate: make(chan struct{}), entered: make(chan struct{})}
	prov := &superDeferredSpawnProvider{
		firstCalls: []providers.Block{{
			Kind: "toolcall", ToolID: "call_spawn_1", Name: "spawn",
			Args: `{"description":"派子任务","title":"子任务甲","task":"子任务甲","kind":"worker"}`,
		}},
		gates: map[string]*deferredGate{"子任务甲": g},
		calls: map[string]int{},
	}
	e := newSuperTestEngine(t, prov)
	super := mustEnsureSuper(t, e)
	prov.superID = super.ID
	parentID := dispatchFromSuper(t, e, super.ID, "取消补发")
	waitClosed(t, "子单进入 provider 阻塞", g.entered)
	th, _ := e.GetThread(parentID)
	if len(th.Children) != 1 {
		t.Fatalf("父应 spawn 出 1 个子单，实际 %v", th.Children)
	}
	childID := th.Children[0]
	waitFor(t, "父本轮收尾 succeeded（子单仍 running）", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		if !ok || cur.Status != domain.StatusSucceeded {
			return false
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.running[childID]
	})
	// 负向断言观察窗：推迟期间不得回传。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 0 {
		t.Fatalf("子单仍 running 时不应回传 succeeded done block，实际 %d 条", n)
	}
	if err := e.Interrupt(childID); err != nil {
		t.Fatalf("Interrupt 子单失败: %v", err)
	}
	waitSub(t, e, childID, domain.StatusCancelled, 10*time.Second)
	waitFor(t, "子单取消后补发完成回调恰一条", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusSucceeded &&
			len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")) == 1
	})
	// 已被补发的回调不再重发：后续 rev 变动（如 recap 把 Rev +1）后再复核也不发第二条。
	e.mu.Lock()
	e.threads[parentID].Rev++
	e.mu.Unlock()
	e.maybeNotifySuperSettled(parentID)
	e.maybeNotifySuperSettled(parentID)
	// 负向断言观察窗（AGENTS.md §5）：确认这段时间内不应发生的通知仍未出现。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 1 {
		t.Fatalf("完成回调应恰一条（rev 变动不得重发），实际 %d 条", n)
	}
}

// TestSuperFailedDeferredNotifyPreservesPayload：失败回调被推迟后由子单取消补发，
// 回报正文须保留当时的原始失败原因（不是泛泛指路 tree_read）。
func TestSuperFailedDeferredNotifyPreservesPayload(t *testing.T) {
	g := &deferredGate{gate: make(chan struct{}), entered: make(chan struct{})}
	prov := &superDeferredSpawnProvider{
		firstCalls: []providers.Block{{
			Kind: "toolcall", ToolID: "call_spawn_1", Name: "spawn",
			Args: `{"description":"派子任务","title":"子任务甲","task":"子任务甲","kind":"worker"}`,
		}},
		gates:       map[string]*deferredGate{"子任务甲": g},
		calls:       map[string]int{},
		failParents: true,
	}
	e := newSuperTestEngine(t, prov)
	super := mustEnsureSuper(t, e)
	prov.superID = super.ID
	parentID := dispatchFromSuper(t, e, super.ID, "失败正文保真")
	waitClosed(t, "子单进入 provider 阻塞", g.entered)
	th, _ := e.GetThread(parentID)
	if len(th.Children) != 1 {
		t.Fatalf("父应 spawn 出 1 个子单，实际 %v", th.Children)
	}
	childID := th.Children[0]
	waitFor(t, "父本轮失败（子单仍 running）", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		if !ok || cur.Status != domain.StatusFailed {
			return false
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.running[childID]
	})
	// 负向断言观察窗（AGENTS.md §5）：确认这段时间内不应发生的通知仍未出现。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_failed")); n != 0 {
		t.Fatalf("子单仍 running 时不应回传 thread_failed done block，实际 %d 条", n)
	}
	// 取消子单（不唤醒父）→ 子单收尾复核父：补发那次失败回调，带原始失败原因。
	if err := e.Interrupt(childID); err != nil {
		t.Fatalf("Interrupt 子单失败: %v", err)
	}
	waitSub(t, e, childID, domain.StatusCancelled, 10*time.Second)
	waitFor(t, "子单取消后补发失败回调恰一条", 10*time.Second, func() bool {
		return len(superDoneBlocks(e, super.ID, parentID, "thread_failed")) == 1
	})
	blocks := superDoneBlocks(e, super.ID, parentID, "thread_failed")
	if !strings.Contains(blocks[0].Text, "stub provider failure") {
		t.Fatalf("推迟的失败回调应保留原始失败原因，实际 %q", blocks[0].Text)
	}
	// 负向断言观察窗（AGENTS.md §5）：确认这段时间内不应发生的通知仍未出现。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_failed")); n != 1 {
		t.Fatalf("失败回调应恰一条，实际 %d 条", n)
	}
}

// TestSuperDispatchedThreadWithRunningSubThreadDefersFailedNotify：failed 同门槛——
// 子单在跑时本轮失败不是终局（子单结束会唤醒父再跑一轮），不得当下发 thread_failed；
// 真正空闲后的最终失败才恰发一条。
func TestSuperDispatchedThreadWithRunningSubThreadDefersFailedNotify(t *testing.T) {
	g := &deferredGate{gate: make(chan struct{}), entered: make(chan struct{})}
	prov := &superDeferredSpawnProvider{
		firstCalls: []providers.Block{{
			Kind: "toolcall", ToolID: "call_spawn_1", Name: "spawn",
			Args: `{"description":"派子任务","title":"子任务甲","task":"子任务甲","kind":"worker"}`,
		}},
		gates:       map[string]*deferredGate{"子任务甲": g},
		calls:       map[string]int{},
		failParents: true,
	}
	e := newSuperTestEngine(t, prov)
	super := mustEnsureSuper(t, e)
	prov.superID = super.ID
	parentID := dispatchFromSuper(t, e, super.ID, "失败延迟")
	waitClosed(t, "子单进入 provider 阻塞", g.entered)
	th, _ := e.GetThread(parentID)
	if len(th.Children) != 1 {
		t.Fatalf("父应 spawn 出 1 个子单，实际 %v", th.Children)
	}
	childID := th.Children[0]
	waitFor(t, "父本轮失败（子单仍 running）", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		if !ok || cur.Status != domain.StatusFailed {
			return false
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.running[childID]
	})
	// 负向断言观察窗：子单 running 期间不应过早回传失败 done block。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_failed")); n != 0 {
		t.Fatalf("子单仍 running 时不应回传 thread_failed done block，实际 %d 条", n)
	}
	close(g.gate)
	waitSub(t, e, childID, domain.StatusSucceeded, 10*time.Second)
	waitFor(t, "子单结束后父真正空闲并回传失败回调恰一条", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusFailed && cur.WakeQueueCount == 0 &&
			len(superDoneBlocks(e, super.ID, parentID, "thread_failed")) == 1
	})
	// 负向断言观察窗（AGENTS.md §5）：确认这段时间内不应发生的通知仍未出现。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_failed")); n != 1 {
		t.Fatalf("失败回调应恰一条，实际 %d 条", n)
	}
}

// TestSuperNeedsUserNotGatedByRunningSubThread：needsUser 不走「本轮收工」门槛——
// 本轮在跑且子单也在跑时，ask_user 挂起的用户决策必须立即通知 Super，不得被推迟。
func TestSuperNeedsUserNotGatedByRunningSubThread(t *testing.T) {
	g := &deferredGate{gate: make(chan struct{}), entered: make(chan struct{})}
	prov := &superDeferredSpawnProvider{
		firstCalls: []providers.Block{
			{Kind: "toolcall", ToolID: "call_spawn_1", Name: "spawn", Args: `{"description":"派子任务","title":"子任务甲","task":"子任务甲","kind":"worker"}`},
			{Kind: "toolcall", ToolID: "call_ask_1", Name: "ask_user", Args: `{"description":"请用户拍板","question":"选哪条路？","options":[{"label":"A 路","description":"快"},{"label":"B 路","description":"稳"}],"allowFreeText":false}`},
		},
		gates: map[string]*deferredGate{"子任务甲": g},
		calls: map[string]int{},
	}
	e := newSuperTestEngine(t, prov)
	super := mustEnsureSuper(t, e)
	prov.superID = super.ID
	parentID := dispatchFromSuper(t, e, super.ID, "等决策不回推迟")
	waitClosed(t, "子单进入 provider 阻塞", g.entered)
	pending := waitPendingAsk(t, e, parentID)
	// needs_user 不被子单在跑拦掉：立即送达 Super（与完成回调的推迟相对照）。
	waitFor(t, "needs_user 立即送达 Super", 10*time.Second, func() bool {
		return len(superDoneBlocks(e, super.ID, parentID, "thread_needs_user")) == 1
	})
	// 此刻父在等答、子单仍 running，完成回调仍未提前回传。
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 0 {
		t.Fatalf("父还在等答/子单在跑时不应回传 succeeded done block，实际 %d 条", n)
	}
	// 答完让父收尾：子单仍在跑 → 仍不得回传。
	if err := e.AnswerAsk(parentID, pending.ID, 0, ""); err != nil {
		t.Fatalf("AnswerAsk 失败: %v", err)
	}
	waitFor(t, "父等答结束并收尾一轮（子单仍 running）", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		if !ok || cur.Status != domain.StatusSucceeded || cur.PendingAsk != nil {
			return false
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return prov.mainCalls(parentID) >= 2 && !e.running[parentID]
	})
	// 负向断言观察窗（AGENTS.md §5）：确认这段时间内不应发生的通知仍未出现。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 0 {
		t.Fatalf("子单仍 running 时不应回传 succeeded done block，实际 %d 条", n)
	}
	// 放行子单 → 父真正空闲 → 恰一条完成回调。
	close(g.gate)
	waitFor(t, "最后子单结束后回传完成回调恰一条", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusSucceeded && cur.WakeQueueCount == 0 &&
			len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")) == 1
	})
	// 负向断言观察窗（AGENTS.md §5）：确认这段时间内不应发生的通知仍未出现。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 1 {
		t.Fatalf("完成回调应恰一条，实际 %d 条", n)
	}
}

// TestSuperDeferredFailedNotifyDeliveredOnceRunningCleared 锁定失败出口的补发窗口：
// finishFailWithSteer 判就绪时本轮自身仍在 e.running 册上（finalize 才清），若子单在两者之间
// 以不唤醒父的方式收尾，子单复核时父仍 running 会被跳过；此时须由父 finalize 清完 running 后
// 复核自身补发一次。这里直接驱动 maybeNotifySuperSettled 锁住该行为（先 running 不补，清了才补）。
func TestSuperDeferredFailedNotifyDeliveredOnceRunningCleared(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "总管收到"})
	super := mustEnsureSuper(t, e)
	th := e.CreateThread(context.Background(), "失败待补发", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	t2 := e.threads[th.ID]
	t2.DispatchedBySuper = super.ID
	t2.Status = domain.StatusFailed
	e.running[th.ID] = true // 模拟 finishFailWithSteer 后、finalize 清 running 前的窗口
	e.deferSuperNotifyLocked(th.ID, domain.StatusFailed, 7, "原始失败原因")
	e.mu.Unlock()
	// running 未清：不就绪，不得投递。
	e.maybeNotifySuperSettled(th.ID)
	if n := len(superDoneBlocks(e, super.ID, th.ID, "thread_failed")); n != 0 {
		t.Fatalf("自身仍在 running 册上时不应补发，实际 %d 条", n)
	}
	e.mu.Lock()
	delete(e.running, th.ID)
	e.mu.Unlock()
	e.maybeNotifySuperSettled(th.ID)
	blocks := superDoneBlocks(e, super.ID, th.ID, "thread_failed")
	if len(blocks) != 1 {
		t.Fatalf("running 清完后应补发恰一条，实际 %d 条", len(blocks))
	}
	if !strings.Contains(blocks[0].Text, "原始失败原因") {
		t.Fatalf("补发应带原失败正文，实际 %q", blocks[0].Text)
	}
	e.maybeNotifySuperSettled(th.ID)
	if n := len(superDoneBlocks(e, super.ID, th.ID, "thread_failed")); n != 1 {
		t.Fatalf("补发后不得再发，实际 %d 条", n)
	}
}
