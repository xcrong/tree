package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// TestForkThread 锁定分叉契约：
// 前缀深拷只到该条之前（分叉点 user 消息不进历史、进输入草稿）、继承 Branch/工作区/模型绑定、
// Branch 关联落盘、thread.created 事件信封（BranchID + Rev/BaseRev）、不改源 Thread，
// 以及非法分叉点拒绝。
func TestForkThread(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewEventBus()
	e := New(nil, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()

	br, err := e.CreateBranch(ctx, "目录", []domain.Workspace{{Path: dir, Scope: []string{"a"}}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	src := e.CreateThreadWithProviderEffort(ctx, "源", br.Workspaces, "p1", "m1", "high")
	if err := e.AttachThread(br.ID, src.ID); err != nil {
		t.Fatalf("AttachThread 失败: %v", err)
	}
	// 放四条消息：user / assistant / user(带 Quote) / assistant，分叉点为下标 2。
	e.mu.Lock()
	th := e.threads[src.ID]
	th.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q1"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a1"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2", Quote: &domain.QuoteInfo{Text: "引文", Comment: "评论"}}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a2"}}},
	}
	e.saveThreadLocked(th)
	e.mu.Unlock()

	sub, _ := bus.SubscribeSince(bus.Head())
	forked, err := e.ForkThread(ctx, src.ID, 2)
	if err != nil {
		t.Fatalf("ForkThread 失败: %v", err)
	}
	if forked.ID == src.ID || forked.Title != ForkTitlePrefix+"源" || forked.Status != domain.StatusPending {
		t.Fatalf("新 Thread 头不对: %+v", forked)
	}
	if forked.BranchID != br.ID || forked.ProviderID != "p1" || forked.Model != "m1" || forked.ThinkingEffort != "high" {
		t.Fatalf("分叉未继承绑定: %+v", forked)
	}
	if len(forked.Workspaces) != 1 || forked.Workspaces[0].Path != dir || len(forked.Workspaces[0].Scope) != 1 || forked.Workspaces[0].Scope[0] != "a" {
		t.Fatalf("分叉未继承工作区: %+v", forked.Workspaces)
	}
	if len(forked.Messages) != 2 || forked.Messages[0].Role != "user" || forked.Messages[1].Role != "assistant" {
		t.Fatalf("消息前缀不对（分叉点 user 消息不应进历史）: %+v", forked.Messages)
	}
	// 分叉点 user 消息进输入草稿：引用块（attrs 八字段，对齐前端 sanitizeLoadedDraft 口径）。
	var draft struct {
		Type    string `json:"type"`
		Content []struct {
			Type    string         `json:"type"`
			Attrs   map[string]any `json:"attrs"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"content"`
	}
	if err := json.Unmarshal([]byte(forked.Draft), &draft); err != nil {
		t.Fatalf("草稿应为合法 Doc JSON: %v draft=%q", err, forked.Draft)
	}
	if draft.Type != "doc" || len(draft.Content) != 1 {
		t.Fatalf("草稿内容数不对: %q", forked.Draft)
	}
	if q := draft.Content[0]; q.Type != "quote" || q.Attrs["text"] != "引文" || q.Attrs["comment"] != "评论" || len(q.Attrs) != 8 {
		t.Fatalf("草稿引用块不对: %+v（draft=%q）", q, forked.Draft)
	}
	// 深拷：改新消息不得影响源 Thread。
	forked.Messages[0].Blocks[0].Text = "改新"
	cur, ok := e.GetThread(src.ID)
	if !ok || len(cur.Messages) != 4 || cur.Messages[0].Blocks[0].Text != "q1" || cur.Messages[2].Blocks[0].Quote.Comment != "评论" {
		t.Fatalf("分叉改动了源 Thread: %+v", cur.Messages)
	}
	e.mu.Lock()
	orig := e.threads[src.ID]
	orig.Messages[3].Blocks[0].Text = "源后续"
	e.saveThreadLocked(orig)
	e.mu.Unlock()
	gotFork, ok := e.GetThread(forked.ID)
	if !ok || len(gotFork.Messages) != 2 {
		t.Fatalf("源 Thread 后续改动影响了分叉: %+v", gotFork)
	}

	// Branch 关联：内存与落盘均含新 Thread。
	gotBr, ok := e.GetBranch(br.ID)
	if !ok || len(gotBr.ThreadIDs) != 2 || gotBr.ThreadIDs[0] != src.ID || gotBr.ThreadIDs[1] != forked.ID {
		t.Fatalf("Branch 关联不对: %+v", gotBr)
	}
	branches, err := e.StateStore().LoadBranches(nil, nil)
	if err != nil || len(branches) != 1 || len(branches[0].ThreadIDs) != 2 {
		t.Fatalf("Branch 落盘不对: %+v err=%v", branches, err)
	}

	// 事件信封：thread.created 带 BranchID 与 Rev/BaseRev。
	ev, gap, ok := sub.Next(ctxTimeout(t, 2*time.Second))
	if !ok || gap || ev.Type != events.EventThreadCreated || ev.ThreadID != forked.ID || ev.BranchID != br.ID || ev.BaseRev != 0 || ev.Rev != 1 {
		t.Fatalf("thread.created 事件不对: ev=%+v gap=%v ok=%v", ev, gap, ok)
	}

	// 重启恢复：新 Engine 读盘可见新 Thread 的 Branch 关联与前缀消息。
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	restored, ok := e2.GetThread(forked.ID)
	if !ok || restored.BranchID != br.ID || len(restored.Messages) != 2 || restored.ProviderID != "p1" || restored.Model != "m1" || restored.ThinkingEffort != "high" {
		t.Fatalf("分叉落盘恢复不对: %+v ok=%v", restored, ok)
	}
	if !strings.Contains(restored.Draft, "引文") {
		t.Fatalf("分叉草稿未随元数据落盘恢复: %q", restored.Draft)
	}

	// 非法输入：不存在 404 文案、SubThread 400、越界/非 user 400。
	if _, err := e.ForkThread(ctx, "th_999", 0); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("不存在源应报不存在，实际 %v", err)
	}
	// 直接放一个 SubThread 进内存表，验分叉入口明确拒 SubThread（不跑 loop）。
	e.mu.Lock()
	e.subThreads["th_sub"] = &domain.SubThread{ID: "th_sub", ParentThreadID: src.ID, BranchID: br.ID, Kind: domain.KindWorker, Status: domain.StatusPending}
	e.mu.Unlock()
	if _, err := e.ForkThread(ctx, "th_sub", 0); err == nil || !strings.Contains(err.Error(), "SubThread") {
		t.Fatalf("SubThread 应被明确拒绝，实际 %v", err)
	}
	for _, idx := range []int{-1, 4, 1} {
		if _, err := e.ForkThread(ctx, src.ID, idx); err == nil || !strings.Contains(err.Error(), "分叉点非法") {
			t.Fatalf("非法下标 %d 应报分叉点非法，实际 %v", idx, err)
		}
	}
}

func ctxTimeout(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}
