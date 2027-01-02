package transport

import (
	"net/http"
	"sort"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

// dashThreadDTO 是侧栏 Super Tree dash card 里的一行 Thread（运行中/等你决策列表）。
// 只列顶层 Thread：SubThread 的运行折进父 Thread 的 RunningKids，不单独成行。
type dashThreadDTO struct {
	ID          string `json:"id"`
	BranchID    string `json:"branchId"`
	Title       string `json:"title"`
	StartedAt   string `json:"startedAt,omitempty"` // 本轮开始时刻 RFC3339（运行时长）；未知省略
	RunningKids int    `json:"runningKids,omitempty"`
}

// dashBranchDTO 是 Branch 行/汇总行的状态计数（折叠时也看得见）：
// Running 是该 Branch 下处于运行态的顶层 Thread 数（自身 running 或有 running SubThread，
// 按顶层去重）；Waiting 是等你决策（needsUser）的顶层 Thread 数。
type dashBranchDTO struct {
	ID      string `json:"id"`
	Running int    `json:"running"`
	Waiting int    `json:"waiting"`
}

type dashTodayDTO struct {
	Succeeded   int   `json:"succeeded"`
	Failed      int   `json:"failed"`
	UsageTokens int64 `json:"usageTokens"`
}

// dashDTO 是 GET /api/dash 的全量聚合：侧栏 dash card 与 Branch 状态计数共用一份后端真相，
// 不依赖前端展开了哪些 Branch。Super 单例不进 Running/Waiting 列表（它的状态由卡片头
// 状态点承担），也不计入 Branch 计数（无 Branch 归属）。
type dashDTO struct {
	Running  []dashThreadDTO `json:"running"`
	Waiting  []dashThreadDTO `json:"waiting"`
	Branches []dashBranchDTO `json:"branches"`
	Today    dashTodayDTO    `json:"today"`
}

// dashOf 把全量 Thread/SubThread 快照聚合成 dash 口径（纯函数，单测直测）。
// threads/subs 须为未归档口径（ListThreads(false) 同款）；归档行即使混入也跳过兜底。
func dashOf(threads []domain.Thread, subs []domain.SubThread, today domain.TurnDaySummary) dashDTO {
	out := dashDTO{
		Running:  []dashThreadDTO{},
		Waiting:  []dashThreadDTO{},
		Branches: []dashBranchDTO{},
		Today: dashTodayDTO{
			Succeeded:   today.Succeeded,
			Failed:      today.Failed,
			UsageTokens: today.UsageTokens,
		},
	}
	// running SubThread 按父聚合：计数 + 最早开始时刻（父未跑时时长从子起算）。
	type kidAgg struct {
		count    int
		earliest time.Time
	}
	kids := map[string]*kidAgg{}
	for _, st := range subs {
		if st.Status != domain.StatusRunning {
			continue
		}
		agg := kids[st.ParentThreadID]
		if agg == nil {
			agg = &kidAgg{}
			kids[st.ParentThreadID] = agg
		}
		agg.count++
		if !st.TurnStartedAt.IsZero() && (agg.earliest.IsZero() || st.TurnStartedAt.Before(agg.earliest)) {
			agg.earliest = st.TurnStartedAt
		}
	}
	branchCounts := map[string]*dashBranchDTO{}
	branchOf := func(id string) *dashBranchDTO {
		c := branchCounts[id]
		if c == nil {
			c = &dashBranchDTO{ID: id}
			branchCounts[id] = c
		}
		return c
	}
	for _, t := range threads {
		if t.Status == domain.StatusArchived || t.IsSuper() {
			continue
		}
		agg := kids[t.ID]
		runningKids := 0
		if agg != nil {
			runningKids = agg.count
		}
		if t.Status == domain.StatusRunning || runningKids > 0 {
			started := t.TurnStartedAt
			if t.Status != domain.StatusRunning || started.IsZero() {
				// 父未跑（等子回调）或父开始时刻未知：时长从最早 running 子起算。
				if agg != nil && !agg.earliest.IsZero() && (started.IsZero() || t.Status != domain.StatusRunning) {
					started = agg.earliest
				}
			}
			row := dashThreadDTO{ID: t.ID, BranchID: t.BranchID, Title: t.Title, RunningKids: runningKids}
			if !started.IsZero() {
				row.StartedAt = started.UTC().Format(time.RFC3339)
			}
			out.Running = append(out.Running, row)
			if t.BranchID != "" {
				branchOf(t.BranchID).Running++
			}
		}
		if t.NeedsUser() {
			out.Waiting = append(out.Waiting, dashThreadDTO{ID: t.ID, BranchID: t.BranchID, Title: t.Title})
			if t.BranchID != "" {
				branchOf(t.BranchID).Waiting++
			}
		}
	}
	// 运行中按开始时刻升序（跑最久的在前），未知时刻沉底；同刻按 ID 稳定序。
	sort.Slice(out.Running, func(i, j int) bool {
		a, b := out.Running[i], out.Running[j]
		if (a.StartedAt == "") != (b.StartedAt == "") {
			return b.StartedAt == ""
		}
		if a.StartedAt != b.StartedAt {
			return a.StartedAt < b.StartedAt
		}
		return domain.CompareThreadID(a.ID, b.ID) < 0
	})
	sort.Slice(out.Waiting, func(i, j int) bool {
		return domain.CompareThreadID(out.Waiting[i].ID, out.Waiting[j].ID) < 0
	})
	for _, c := range branchCounts {
		out.Branches = append(out.Branches, *c)
	}
	sort.Slice(out.Branches, func(i, j int) bool { return out.Branches[i].ID < out.Branches[j].ID })
	return out
}

// getDash 返回侧栏 dash 聚合（GET /api/dash）：运行中/等你决策 Thread、
// 各 Branch 状态计数、今日完成/失败/用量。今日汇总读失败只降级为零值，
// 不拖垮整份 dash（状态列表才是主信息）。
func (s *Server) getDash(w http.ResponseWriter, _ *http.Request) {
	today, _ := s.eng.TodayTurnSummary()
	writeJSON(w, http.StatusOK, dashOf(s.eng.ListThreads(false), s.eng.ListSubThreads(false), today))
}
