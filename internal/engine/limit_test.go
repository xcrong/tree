package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// limit_test.go：铁律「同一父 Thread 同时 running 的 SubThread ≤4」的 engine 级锁死。
// spawn 满员拒绝只是一条入口；「暂停 1 个 → spawn 补位 → 恢复被暂停的那个」能把同父 running
// 顶成 5，故 ResumeThread 与空闲窗起新 turn 的 steer/prompt 入口必须走同一条父限额校验。

// limitErrText 是 domain.CheckRunningSubThreadLimit 的拒绝文案前缀：各入口同口径，便于前端/测试识别。
const limitErrText = "Same-Thread running limit reached"

// createPausedSubThread 登记一个「停在边界、等用户恢复」的 SubThread（不在 e.running 里），
// 是「暂停 1 个 → 满员 → 再恢复它」这条绕过路径的起点。
func createPausedSubThread(t *testing.T, e *Engine, parent domain.Thread, title string) domain.SubThread {
	t.Helper()
	sub := createIdleSubThread(t, e, parent, title)
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[sub.ID]
	if !ok {
		t.Fatalf("SubThread %s 不存在", sub.ID)
	}
	s.Messages = []domain.Message{stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "dispatch", Text: "干活"}}})}
	s.Status = domain.StatusPaused
	e.saveSubThreadLocked(s)
	return sub
}

// countRunningChildren 数 parentID 下在跑的子单（断言用，口径同 engine 限额：只认 e.running）。
func countRunningChildren(t *testing.T, e *Engine, parentID string) int {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, cid := range e.childSubThreadsLocked(parentID) {
		if e.running[cid] {
			n++
		}
	}
	return n
}

// spawnRunningChildren 用阻塞 provider 把 MaxRunningSubThreads 个同父子单挂住在 running
// （loop 卡在 Stream → e.running 在册），返回其 ID；gate 放行后它们陆续终态。
func spawnRunningChildren(t *testing.T, e *Engine, parentID string) []string {
	t.Helper()
	ids := make([]string, 0, domain.MaxRunningSubThreads)
	for i := 0; i < domain.MaxRunningSubThreads; i++ {
		sub, _, err := e.SpawnSubThread(context.Background(), parentID, fmt.Sprintf("子%d", i+1), "干点活", domain.KindWorker)
		if err != nil {
			t.Fatalf("第 %d 个子单不应被拒: %v", i+1, err)
		}
		ids = append(ids, sub.ID)
	}
	return ids
}

// TestSpawnRunningLimit 同父已有 4 个 running 子单时第 5 个 spawn 被拒：
// 释放第 1 个（补位）后再 spawn 才放行。
func TestSpawnRunningLimit(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "子完成"}
	e := New(gate, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "满员父", []domain.Workspace{{Path: t.TempDir()}})
	kids := spawnRunningChildren(t, e, parent.ID)
	if got := countRunningChildren(t, e, parent.ID); got != domain.MaxRunningSubThreads {
		t.Fatalf("4 个挂住的子单应都在 e.running（%d），实际 %d", domain.MaxRunningSubThreads, got)
	}
	if _, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子5", "干点活", domain.KindWorker); err == nil {
		t.Fatal("同父已有 4 个 running 时第 5 个 spawn 应被拒")
	} else if !strings.Contains(err.Error(), limitErrText) {
		t.Fatalf("拒绝文案应与 domain 限额同口径（含 %q），实际 %v", limitErrText, err)
	}
	if p, _ := e.GetThread(parent.ID); len(p.Children) != len(kids) {
		t.Fatalf("被拒的 spawn 不得建出子单，Children=%v", p.Children)
	}
	close(gate.ch)
	for _, id := range kids {
		waitSub(t, e, id, domain.StatusSucceeded, 10*time.Second)
	}
	waitFor(t, "同父子单 running 归零", 10*time.Second, func() bool {
		return countRunningChildren(t, e, parent.ID) == 0
	})
	// 有空位后再 spawn 必须放行（限额不是永久封锁）。
	extra, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子5", "干点活", domain.KindWorker)
	if err != nil {
		t.Fatalf("空位释放后 spawn 应放行: %v", err)
	}
	waitSub(t, e, extra.ID, domain.StatusSucceeded, 10*time.Second)
}

// TestResumeCannotExceedParentLimit 锁定绕过路径「暂停 1 个 → spawn 补位 → 恢复被暂停的那个」：
// 同父 4 个在跑时 ResumeThread 被拒且不留半改状态；空闲窗 steer/prompt 起新 turn 同口径被拒；
// startSteerTurnLocked（bg 完成唤醒/重启尾扫入口）也不得为它抢跑起 turn。空位释放后可恢复。
func TestResumeCannotExceedParentLimit(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "子完成"}
	e := New(gate, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "满员父", []domain.Workspace{{Path: t.TempDir()}})
	kids := spawnRunningChildren(t, e, parent.ID)
	paused := createPausedSubThread(t, e, parent, "被暂停的子")

	// ① ResumeThread：满员时恢复被暂停的子单必须被拒，状态原样停在 paused（校验在改状态之前）。
	if err := e.ResumeThread(paused.ID); err == nil {
		t.Fatal("同父已有 4 个 running 时 ResumeThread 应被拒")
	} else if !strings.Contains(err.Error(), limitErrText) {
		t.Fatalf("拒绝文案应与 spawn 限额同口径（含 %q），实际 %v", limitErrText, err)
	}
	got, _ := e.GetSubThread(paused.ID)
	if got.Status != domain.StatusPaused {
		t.Fatalf("恢复被拒后状态须保持 paused，实际 %s", got.Status)
	}
	if got.PauseRequested != "" {
		t.Fatalf("恢复被拒不得动暂停请求字段，实际 %q", got.PauseRequested)
	}
	if n := countRunningChildren(t, e, parent.ID); n != domain.MaxRunningSubThreads {
		t.Fatalf("恢复被拒后父下在跑数不得变，实际 %d", n)
	}

	// ② steer 入口：空闲窗 steer 会当场起新 turn，同样受同父限额约束（与 spawn 同文案）。
	if _, err := e.SteerBlocks(context.Background(), paused.ID, []BlockInput{{Kind: "text", Text: "再说一句"}}); err == nil {
		t.Fatal("满员时对空闲子单 SteerBlocks 应被拒")
	} else if !strings.Contains(err.Error(), limitErrText) {
		t.Fatalf("steer 拒绝文案应与限额同口径（含 %q），实际 %v", limitErrText, err)
	}

	// ③ prompt 入口：空闲子单收新消息即起新 turn，同口径被拒。
	if _, err := e.PromptBlocks(context.Background(), paused.ID, []BlockInput{{Kind: "text", Text: "再来一单"}}); err == nil {
		t.Fatal("满员时对空闲子单 PromptBlocks 应被拒")
	} else if !strings.Contains(err.Error(), limitErrText) {
		t.Fatalf("prompt 拒绝文案应与限额同口径（含 %q），实际 %v", limitErrText, err)
	}

	// ④ startSteerTurnLocked（bg 完成唤醒 / 重启尾扫的起 turn 入口）：满员时不得为子单抢跑起 turn。
	e.mu.Lock()
	_, _, started := e.startSteerTurnLocked(paused.ID)
	e.mu.Unlock()
	if started {
		t.Fatal("startSteerTurnLocked 不得为满员父下的子单起 turn")
	}

	if n := countRunningChildren(t, e, parent.ID); n != domain.MaxRunningSubThreads {
		t.Fatalf("三条拒绝路径都不得改动父下在跑数，实际 %d", n)
	}
	if got, _ = e.GetSubThread(paused.ID); got.Status != domain.StatusPaused {
		t.Fatalf("拒绝路径不得改动子单状态，实际 %s", got.Status)
	}

	// ⑤ 空位释放后可恢复：放行挂住的 4 个 loop，等 running 归零再 resume。
	close(gate.ch)
	for _, id := range kids {
		waitSub(t, e, id, domain.StatusSucceeded, 10*time.Second)
	}
	waitFor(t, "同父子单 running 归零", 10*time.Second, func() bool {
		return countRunningChildren(t, e, parent.ID) == 0
	})
	if err := e.ResumeThread(paused.ID); err != nil {
		t.Fatalf("空位释放后 ResumeThread 应成功: %v", err)
	}
	waitSub(t, e, paused.ID, domain.StatusSucceeded, 10*time.Second)
}
