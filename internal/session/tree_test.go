package session

import "testing"

func TestDepthLimit(t *testing.T) {
	b := &Branch{Depth: 2, Kind: KindWorker}
	if err := b.CanFork(); err == nil {
		t.Fatal("Depth2 应禁止 fork")
	}
	b0 := &Branch{Depth: 0, Kind: KindWorker}
	if err := b0.ValidateDepth(); err == nil {
		t.Fatal("Depth0 不应带 Kind")
	}
}

func TestKindForkPolicy(t *testing.T) {
	s := &Branch{Depth: 1, Kind: KindScout}
	if err := s.CanFork(); err == nil {
		t.Fatal("scout 应禁 fork")
	}
	r := &Branch{Depth: 1, Kind: KindReviewer}
	if err := r.CanFork(); err == nil {
		t.Fatal("reviewer 应禁 fork")
	}
	w := &Branch{Depth: 1, Kind: KindWorker}
	if err := w.CanFork(); err != nil {
		t.Fatalf("worker 应可 fork: %v", err)
	}
}

func TestRunningLimit(t *testing.T) {
	if err := CheckRunningLimit(4); err == nil {
		t.Fatal("4 个 running 时第 5 个应排队")
	}
	if err := CheckRunningLimit(3); err != nil {
		t.Fatalf("3 个时应可跑: %v", err)
	}
}

// TestArchivedStatus 归档语义：archived 禁 fork（灰掉），ValidateDepth 不动
// （archived 不改变层级，Depth1+archived 照过；Depth0+Kind 照拦）。
func TestArchivedStatus(t *testing.T) {
	a := &Branch{Depth: 1, Kind: KindWorker, Status: StatusArchived}
	if err := a.CanFork(); err == nil {
		t.Fatal("已归档分支应禁 fork")
	}
	if err := a.ValidateDepth(); err != nil {
		t.Fatalf("archived 不应影响层级校验: %v", err)
	}
	w := &Branch{Depth: 1, Kind: KindWorker, Status: StatusSucceeded}
	if err := w.CanFork(); err != nil {
		t.Fatalf("非归档 worker 应可 fork: %v", err)
	}
}
