package session

import (
	"strings"
	"testing"
)

func TestDepthLimit(t *testing.T) {
	b := &Branch{Depth: 2, Kind: KindWorker}
	if err := b.CanSpawn(); err == nil {
		t.Fatal("Depth2 应禁止 spawn")
	}
	b0 := &Branch{Depth: 0, Kind: KindWorker}
	if err := b0.ValidateDepth(); err == nil {
		t.Fatal("Depth0 不应带 Kind")
	}
}

func TestKindSpawnPolicy(t *testing.T) {
	s := &Branch{Depth: 1, Kind: KindScout}
	if err := s.CanSpawn(); err == nil {
		t.Fatal("scout 应禁 spawn")
	}
	r := &Branch{Depth: 1, Kind: KindReviewer}
	if err := r.CanSpawn(); err == nil {
		t.Fatal("reviewer 应禁 spawn")
	}
	w := &Branch{Depth: 1, Kind: KindWorker}
	if err := w.CanSpawn(); err != nil {
		t.Fatalf("worker 应可 spawn: %v", err)
	}
}

func TestRunningLimit(t *testing.T) {
	if err := CheckRunningLimit(4); err == nil {
		t.Fatal("4 个 running 时第 5 个应拒绝")
	} else if !strings.Contains(err.Error(), "稍后重试") {
		t.Fatalf("无真队列应提示稍后重试，实际 %v", err)
	}
	if err := CheckRunningLimit(3); err != nil {
		t.Fatalf("3 个时应可跑: %v", err)
	}
}

// TestDepthKindRules Depth0 根筐只调度不跑 LLM（spawn 出 Depth1 由 Engine.Spawn 保证，
// CanSpawn 放行）；Depth>0 空 Kind 逃逸拒绝。
func TestDepthKindRules(t *testing.T) {
	root := &Branch{Depth: 0}
	if err := root.CanSpawn(); err != nil {
		t.Fatalf("Depth0 根筐应可 spawn 出 Depth1: %v", err)
	}
	if err := root.ValidateDepth(); err != nil {
		t.Fatalf("Depth0 空 Kind 应合法: %v", err)
	}
	empty := &Branch{Depth: 1}
	if err := empty.ValidateDepth(); err == nil {
		t.Fatal("Depth1 空 Kind 应拒绝（逃逸）")
	}
	empty2 := &Branch{Depth: 2, Kind: KindWorker}
	if err := empty2.ValidateDepth(); err != nil {
		t.Fatalf("Depth2 非空 Kind 应合法: %v", err)
	}
}

// TestArchivedStatus 归档语义：archived 禁 spawn（灰掉），ValidateDepth 不动
// （archived 不改变层级，Depth1+archived 照过；Depth0+Kind 照拦）。
func TestArchivedStatus(t *testing.T) {
	a := &Branch{Depth: 1, Kind: KindWorker, Status: StatusArchived}
	if err := a.CanSpawn(); err == nil {
		t.Fatal("已归档分支应禁 spawn")
	}
	if err := a.ValidateDepth(); err != nil {
		t.Fatalf("archived 不应影响层级校验: %v", err)
	}
	w := &Branch{Depth: 1, Kind: KindWorker, Status: StatusSucceeded}
	if err := w.CanSpawn(); err != nil {
		t.Fatalf("非归档 worker 应可 spawn: %v", err)
	}
}
