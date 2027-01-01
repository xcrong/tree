package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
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
	for _, want := range []string{created.ThreadID, "做事", "succeeded", "tree_read"} {
		if !strings.Contains(blocks[0].Text, want) {
			t.Fatalf("成功通知应含 %q，实际 %q", want, blocks[0].Text)
		}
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
