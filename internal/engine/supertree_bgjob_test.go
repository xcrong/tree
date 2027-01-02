package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// superDeferredBgProvider 是「父 Thread 起一个后台 exec 后本轮收尾」的脚本桩：
//   - Super 自身请求回文本（被完成回调唤醒后能正常收尾）；
//   - 目标 Thread 首次主请求回 exec-background 工具调用（长驻命令等 sentinel 文件放行才退出），
//     之后每次主请求回文本（failParents 时回非瞬时错误，落 failed 终态）；
//   - recap 请求回空。
type superDeferredBgProvider struct {
	superID     string
	cmd         string
	failParents bool

	mu    sync.Mutex
	calls map[string]int
}

func (p *superDeferredBgProvider) Kind() string      { return "stub" }
func (p *superDeferredBgProvider) ModelName() string { return "stub" }

func (p *superDeferredBgProvider) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	if p.superID != "" && req.ThreadID == p.superID {
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "总管收到"}}}, nil
	}
	p.mu.Lock()
	n := p.calls[req.ThreadID]
	p.calls[req.ThreadID] = n + 1
	p.mu.Unlock()
	if n == 0 {
		args := fmt.Sprintf(`{"description":"后台任务挂起","cmd":%q,"background":true,"timeout":5}`, p.cmd)
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "toolcall", ToolID: "call_bg_1", Name: "exec", Args: args}}}, nil
	}
	if p.failParents {
		return providers.Message{}, fmt.Errorf("stub provider failure")
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "父完成"}}}, nil
}

// runningBgJobsNow 取 Thread 当前在跑后台 job 数（与引擎就绪门槛同口径，持 e.mu）。
func runningBgJobsNow(e *Engine, threadID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, runningBg, _ := e.inflightSnapshotLocked(threadID)
	return runningBg
}

// waitSuperIdle 等 Super 把完成回调消费完并回到空闲（防测试收尾时在飞 loop 撞清理）。
func waitSuperIdle(t *testing.T, e *Engine, superID string) {
	t.Helper()
	waitFor(t, "Super 消费完成回调后回到空闲", 10*time.Second, func() bool {
		th, ok := e.GetThread(superID)
		if !ok || th.WakeQueueCount != 0 || th.Status != domain.StatusSucceeded {
			return false
		}
		e.mu.Lock()
		running := e.running[superID]
		e.mu.Unlock()
		return !running
	})
}

// TestSuperDispatchedThreadWithRunningBgJobDefersSucceededNotify 锁定 bug：Super 派发的顶层 Thread
// 本轮成功收尾时仍有在跑的后台 job，本轮只是暂歇（job 结束 done 块会唤醒 Thread 再跑一轮），
// 不得当下向 Super 回传 succeeded done block；等后台 job 结束、Thread 真正收工后恰回传一条。
func TestSuperDispatchedThreadWithRunningBgJobDefersSucceededNotify(t *testing.T) {
	skipNoShBg(t)
	sentinel := filepath.Join(t.TempDir(), "bg-release")
	cmd := fmt.Sprintf("while [ ! -f '%s' ]; do sleep 0.05; done; echo bg-done", sentinel)
	prov := &superDeferredBgProvider{cmd: cmd, calls: map[string]int{}}
	e := newSuperTestEngine(t, prov)
	e.SetStoreDir(t.TempDir())
	t.Cleanup(func() {
		_ = os.WriteFile(sentinel, nil, 0o644)
		e.ShutdownBgJobs(false)
		_ = e.CloseStateStore()
	})
	super := mustEnsureSuper(t, e)
	prov.superID = super.ID
	parentID := dispatchFromSuper(t, e, super.ID, "后台在跑延迟回报")
	// 父本轮收尾 succeeded，但后台 job 仍在跑。
	waitFor(t, "父本轮收尾 succeeded（后台 job 仍 running）", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusSucceeded && runningBgJobsNow(e, parentID) == 1
	})
	// 负向断言观察窗（AGENTS.md §5）：后台 job 仍 running 期间不应过早回传 success done block。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 0 {
		t.Fatalf("后台 job 仍 running 时不应回传 succeeded done block，实际 %d 条", n)
	}
	// 放行后台 job → done 块唤醒父再跑一轮真收尾 → 恰回传一条。
	if err := os.WriteFile(sentinel, nil, 0o644); err != nil {
		t.Fatalf("释放后台 job 失败: %v", err)
	}
	waitFor(t, "后台 job 结束后父真正空闲并回传完成回调恰一条", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusSucceeded && runningBgJobsNow(e, parentID) == 0 &&
			len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")) == 1
	})
	// 负向断言观察窗（AGENTS.md §5）：确认只发一条（不重复）。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_succeeded")); n != 1 {
		t.Fatalf("完成回调应恰一条，实际 %d 条", n)
	}
	waitSuperIdle(t, e, super.ID)
	waitBgIdle(t, e, parentID)
}

// TestSuperDispatchedThreadWithRunningBgJobDefersFailedNotify：failed 同门槛——后台 job 在跑时
// 本轮失败不是终局（job 结束会唤醒 Thread 再跑一轮），不得当下发 thread_failed；
// 后台 job 收尾后真正空闲的最终失败才恰发一条。
func TestSuperDispatchedThreadWithRunningBgJobDefersFailedNotify(t *testing.T) {
	skipNoShBg(t)
	sentinel := filepath.Join(t.TempDir(), "bg-release")
	cmd := fmt.Sprintf("while [ ! -f '%s' ]; do sleep 0.05; done; echo bg-done", sentinel)
	prov := &superDeferredBgProvider{cmd: cmd, calls: map[string]int{}, failParents: true}
	e := newSuperTestEngine(t, prov)
	e.SetStoreDir(t.TempDir())
	t.Cleanup(func() {
		_ = os.WriteFile(sentinel, nil, 0o644)
		e.ShutdownBgJobs(false)
		_ = e.CloseStateStore()
	})
	super := mustEnsureSuper(t, e)
	prov.superID = super.ID
	parentID := dispatchFromSuper(t, e, super.ID, "后台在跑失败延迟")
	waitFor(t, "父本轮失败（后台 job 仍 running）", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusFailed && runningBgJobsNow(e, parentID) == 1
	})
	// 负向断言观察窗（AGENTS.md §5）：后台 job 仍 running 期间不应过早回传 failed done block。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_failed")); n != 0 {
		t.Fatalf("后台 job 仍 running 时不应回传 thread_failed done block，实际 %d 条", n)
	}
	if err := os.WriteFile(sentinel, nil, 0o644); err != nil {
		t.Fatalf("释放后台 job 失败: %v", err)
	}
	waitFor(t, "后台 job 结束后父真正空闲并回传失败回调恰一条", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parentID)
		return ok && cur.Status == domain.StatusFailed && runningBgJobsNow(e, parentID) == 0 &&
			len(superDoneBlocks(e, super.ID, parentID, "thread_failed")) == 1
	})
	blocks := superDoneBlocks(e, super.ID, parentID, "thread_failed")
	if !strings.Contains(blocks[0].Text, "stub provider failure") {
		t.Fatalf("失败回调应带原始失败原因，实际 %q", blocks[0].Text)
	}
	// 负向断言观察窗（AGENTS.md §5）：确认只发一条（不重复）。
	time.Sleep(250 * time.Millisecond)
	if n := len(superDoneBlocks(e, super.ID, parentID, "thread_failed")); n != 1 {
		t.Fatalf("失败回调应恰一条，实际 %d 条", n)
	}
	waitSuperIdle(t, e, super.ID)
	waitBgIdle(t, e, parentID)
}

// TestSuperDeferredNotifyGatedByRunningBgJob 直接锁就绪门槛与去重键：后台 job 在跑时终态回调
// 只登记待补发不投递；job 标终态后补发恰一条（沿用 succeeded:thread:rev 去重键，重复复核不再发）。
func TestSuperDeferredNotifyGatedByRunningBgJob(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "总管收到"})
	super := mustEnsureSuper(t, e)
	th := e.CreateThread(context.Background(), "后台门槛", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	t2 := e.threads[th.ID]
	t2.DispatchedBySuper = super.ID
	t2.Status = domain.StatusSucceeded
	if !e.ensureBigLocked(th.ID) {
		e.mu.Unlock()
		t.Fatal("ensureBigLocked 失败")
	}
	t2.BgJobs = append(t2.BgJobs, domain.BackgroundJob{ID: "bg_gate", Status: bgJobStatusRunning, Cmd: "sleep 10"})
	e.markBigDirtyLocked(th.ID)
	e.mu.Unlock()
	e.notifySuperThreadSucceeded(th.ID, 7)
	if n := len(superDoneBlocks(e, super.ID, th.ID, "thread_succeeded")); n != 0 {
		t.Fatalf("后台 job 仍 running 时不应回传 succeeded done block，实际 %d 条", n)
	}
	e.mu.Lock()
	if _, ok := e.superPending[th.ID]; !ok {
		e.mu.Unlock()
		t.Fatal("未就绪应登记待补发记录")
	}
	tt := e.threads[th.ID]
	tt.BgJobs[0].Status = bgJobStatusCompleted
	e.markBigDirtyLocked(th.ID)
	e.mu.Unlock()
	e.maybeNotifySuperSettled(th.ID)
	if n := len(superDoneBlocks(e, super.ID, th.ID, "thread_succeeded")); n != 1 {
		t.Fatalf("后台 job 结束后应补发恰一条，实际 %d 条", n)
	}
	// 同一去重键重复调用只投一次（沿用 succeeded:thread:rev 键）；补发后待补发记录已消费。
	e.notifySuperThreadSucceeded(th.ID, 7)
	e.maybeNotifySuperSettled(th.ID)
	if n := len(superDoneBlocks(e, super.ID, th.ID, "thread_succeeded")); n != 1 {
		t.Fatalf("补发后同一去重键不得重发，实际 %d 条", n)
	}
}

// TestSuperDeferredNotifyFlushedWhenBgFinishesWithoutNewTurn 锁 finishBgJobOnce 末尾的补发口：
// 后台 job 结束但 startSteerTurnLocked 拒绝起新 turn（这里用停机门模拟暂停/系统收尾类出口）时，
// 此前被 bg 在跑推迟的 Super 回调仍须由该出口按原 rev 补发一次，不能永久挂着。
func TestSuperDeferredNotifyFlushedWhenBgFinishesWithoutNewTurn(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "总管收到"})
	super := mustEnsureSuper(t, e)
	th := e.CreateThread(context.Background(), "后台收尾补发", []domain.Workspace{{Path: t.TempDir()}})
	const jobID = "bg_flush_on_finish"
	e.mu.Lock()
	t2 := e.threads[th.ID]
	t2.DispatchedBySuper = super.ID
	t2.Status = domain.StatusSucceeded
	if !e.ensureBigLocked(th.ID) {
		e.mu.Unlock()
		t.Fatal("ensureBigLocked 失败")
	}
	t2.BgJobs = append(t2.BgJobs, domain.BackgroundJob{
		ID: jobID, Status: bgJobStatusRunning, Cmd: "sleep 1", StartedAt: time.Now().UTC(),
	})
	e.markBigDirtyLocked(th.ID)
	e.mu.Unlock()
	e.notifySuperThreadSucceeded(th.ID, 11)
	if n := len(superDoneBlocks(e, super.ID, th.ID, "thread_succeeded")); n != 0 {
		t.Fatalf("后台 job 仍 running 时不应回传 succeeded done block，实际 %d 条", n)
	}
	// 停机门位：startSteerTurnLocked 拒绝起新 turn，收尾只能靠 finishBgJobOnce 末尾补发。
	e.bgClosed.Store(true)
	e.finishBgJob(th.ID, jobID, bgTerminalResult{status: bgJobStatusCompleted, exitCode: 0, hasExit: true})
	if n := len(superDoneBlocks(e, super.ID, th.ID, "thread_succeeded")); n != 1 {
		t.Fatalf("后台 job 收尾不起新 turn 时应补发恰一条，实际 %d 条", n)
	}
	// 幂等：重复收尾 / 再复核都不得重发（沿用 succeeded:thread:rev 去重键）。
	e.finishBgJob(th.ID, jobID, bgTerminalResult{status: bgJobStatusCompleted})
	e.maybeNotifySuperSettled(th.ID)
	if n := len(superDoneBlocks(e, super.ID, th.ID, "thread_succeeded")); n != 1 {
		t.Fatalf("补发后不得重发，实际 %d 条", n)
	}
}
