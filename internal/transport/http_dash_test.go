package transport

import (
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

func TestDashOfAggregatesRunningWaitingAndBranches(t *testing.T) {
	now := time.Date(2027, 1, 2, 13, 0, 0, 0, time.UTC)
	threads := []domain.Thread{
		{ID: "th_1", BranchID: "br_1", Title: "跑中父", Status: domain.StatusRunning, TurnStartedAt: now.Add(-4 * time.Minute)},
		{ID: "th_2", BranchID: "br_1", Title: "等子回调", Status: domain.StatusSucceeded},
		{ID: "th_3", BranchID: "br_2", Title: "等决策", Status: domain.StatusRunning, TurnStartedAt: now.Add(-time.Minute),
			PendingAsk: &domain.PendingAsk{ID: "ask_1"}},
		{ID: "th_4", BranchID: "br_2", Title: "已归档", Status: domain.StatusArchived},
		{ID: "th_5", Title: "Super Tree", Kind: domain.KindSuper, Status: domain.StatusRunning, TurnStartedAt: now},
		{ID: "th_6", BranchID: "br_2", Title: "空闲", Status: domain.StatusSucceeded},
	}
	subs := []domain.SubThread{
		{ID: "th_11", ParentThreadID: "th_1", BranchID: "br_1", Status: domain.StatusRunning, TurnStartedAt: now.Add(-3 * time.Minute)},
		{ID: "th_12", ParentThreadID: "th_1", BranchID: "br_1", Status: domain.StatusRunning, TurnStartedAt: now.Add(-2 * time.Minute)},
		{ID: "th_13", ParentThreadID: "th_2", BranchID: "br_1", Status: domain.StatusRunning, TurnStartedAt: now.Add(-12 * time.Minute)},
		{ID: "th_14", ParentThreadID: "th_6", BranchID: "br_2", Status: domain.StatusSucceeded},
	}
	dash := dashOf(threads, subs, domain.TurnDaySummary{Succeeded: 12, Failed: 1, UsageTokens: 1200000})

	if len(dash.Running) != 3 {
		t.Fatalf("运行中应只列 3 个顶层 Thread（Sub 折进父、Super 不进），实际 %+v", dash.Running)
	}
	// 按开始时刻升序：等子回调（子 -12m）→ 跑中父（-4m）→ 等决策（-1m）。
	if dash.Running[0].ID != "th_2" || dash.Running[1].ID != "th_1" || dash.Running[2].ID != "th_3" {
		t.Fatalf("运行中排序不对: %+v", dash.Running)
	}
	if dash.Running[1].RunningKids != 2 {
		t.Fatalf("跑中父 RunningKids 应为 2，实际 %d", dash.Running[1].RunningKids)
	}
	if want := now.Add(-12 * time.Minute).Format(time.RFC3339); dash.Running[0].StartedAt != want {
		t.Fatalf("父未跑时 StartedAt 应取最早 running 子 %s，实际 %s", want, dash.Running[0].StartedAt)
	}
	if len(dash.Waiting) != 1 || dash.Waiting[0].ID != "th_3" {
		t.Fatalf("等你决策应只有 th_3，实际 %+v", dash.Waiting)
	}
	counts := map[string]dashBranchDTO{}
	for _, c := range dash.Branches {
		counts[c.ID] = c
	}
	if counts["br_1"].Running != 2 || counts["br_1"].Waiting != 0 {
		t.Fatalf("br_1 计数应 running=2 waiting=0，实际 %+v", counts["br_1"])
	}
	if counts["br_2"].Running != 1 || counts["br_2"].Waiting != 1 {
		t.Fatalf("br_2 计数应 running=1 waiting=1，实际 %+v", counts["br_2"])
	}
	if dash.Today.Succeeded != 12 || dash.Today.Failed != 1 || dash.Today.UsageTokens != 1200000 {
		t.Fatalf("今日汇总透传不对: %+v", dash.Today)
	}
}
