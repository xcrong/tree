package session

import (
	"strings"
	"testing"
)

func TestValidateThread(t *testing.T) {
	empty := &Thread{ID: "th_1"}
	if err := empty.ValidateThread(); err == nil {
		t.Fatal("空 Kind 应拒绝")
	}
	illegal := &Thread{ID: "th_1", Kind: ThreadKind("evil")}
	if err := illegal.ValidateThread(); err == nil {
		t.Fatal("非法 Kind 应拒绝")
	}
	for _, k := range []ThreadKind{KindWorker, KindScout, KindReviewer} {
		ok := &Thread{ID: "th_1", Kind: k}
		if err := ok.ValidateThread(); err != nil {
			t.Fatalf("%s 应合法: %v", k, err)
		}
	}
}

func TestValidateSubThread(t *testing.T) {
	noParent := &SubThread{ID: "th_2", Kind: KindWorker}
	if err := noParent.ValidateSubThread(); err == nil {
		t.Fatal("空 ParentThreadID 应拒绝")
	}
	noKind := &SubThread{ID: "th_2", ParentThreadID: "th_1"}
	if err := noKind.ValidateSubThread(); err == nil {
		t.Fatal("空 Kind 应拒绝")
	}
	illegal := &SubThread{ID: "th_2", ParentThreadID: "th_1", Kind: ThreadKind("evil")}
	if err := illegal.ValidateSubThread(); err == nil {
		t.Fatal("非法 Kind 应拒绝")
	}
	ok := &SubThread{ID: "th_2", ParentThreadID: "th_1", Kind: KindWorker}
	if err := ok.ValidateSubThread(); err != nil {
		t.Fatalf("合法子会话应通过: %v", err)
	}
}

func TestKindSpawnPolicy(t *testing.T) {
	s := &Thread{ID: "th_1", Kind: KindScout}
	if err := s.CanSpawnSubThread(); err == nil {
		t.Fatal("scout 应禁开子")
	}
	r := &Thread{ID: "th_1", Kind: KindReviewer}
	if err := r.CanSpawnSubThread(); err == nil {
		t.Fatal("reviewer 应禁开子")
	}
	w := &Thread{ID: "th_1", Kind: KindWorker}
	if err := w.CanSpawnSubThread(); err != nil {
		t.Fatalf("worker 应可开子: %v", err)
	}
}

func TestRunningSubThreadLimit(t *testing.T) {
	if MaxRunningSubThreads != 4 {
		t.Fatalf("上限应为 4，实际 %d", MaxRunningSubThreads)
	}
	if err := CheckRunningSubThreadLimit(4); err == nil {
		t.Fatal("4 个 running 时第 5 个应拒绝")
	} else if !strings.Contains(err.Error(), "稍后重试") {
		t.Fatalf("无真队列应提示稍后重试，实际 %v", err)
	}
	if err := CheckRunningSubThreadLimit(3); err != nil {
		t.Fatalf("3 个时应可跑: %v", err)
	}
}

// 归档语义：archived 禁开子，ValidateThread 不动
// （archived 不改变校验，worker+archived 照过校验）。
func TestArchivedStatus(t *testing.T) {
	a := &Thread{ID: "th_1", Kind: KindWorker, Status: StatusArchived}
	if err := a.CanSpawnSubThread(); err == nil {
		t.Fatal("已归档会话应禁开子")
	}
	if err := a.ValidateThread(); err != nil {
		t.Fatalf("archived 不应影响校验: %v", err)
	}
	w := &Thread{ID: "th_1", Kind: KindWorker, Status: StatusSucceeded}
	if err := w.CanSpawnSubThread(); err != nil {
		t.Fatalf("非归档 worker 应可开子: %v", err)
	}
}

func TestDefaultThreadTitle(t *testing.T) {
	if DefaultThreadTitle != "NewThread" {
		t.Fatalf("默认标题应沿用 NewThread，实际 %q", DefaultThreadTitle)
	}
}

func TestDefaultCWD(t *testing.T) {
	th := &Thread{Kind: KindWorker, Workspaces: []Workspace{{Path: "/w", ReadOnly: true}, {Path: "/w2"}}}
	if cwd, err := th.DefaultCWD(); err != nil || cwd != "/w" {
		t.Fatalf("Thread 应取首个 Workspace（只读仅展示，不卡写），实际 %q %v", cwd, err)
	}
	sub := &SubThread{Kind: KindWorker, Workspaces: []Workspace{{Path: "/s"}}}
	if cwd, err := sub.DefaultCWD(); err != nil || cwd != "/s" {
		t.Fatalf("子会话应取首个，实际 %q %v", cwd, err)
	}
	empty := &Thread{Kind: KindWorker}
	if _, err := empty.DefaultCWD(); err == nil {
		t.Fatal("无 Workspace 应报错")
	}
	emptySub := &SubThread{Kind: KindWorker}
	if _, err := emptySub.DefaultCWD(); err == nil {
		t.Fatal("子会话无 Workspace 应报错")
	}
}

func TestAwaitingApprovalKept(t *testing.T) {
	if StatusAwaitingApproval != "awaiting_approval" {
		t.Fatalf("no-op 口径应保留，实际 %q", StatusAwaitingApproval)
	}
}
