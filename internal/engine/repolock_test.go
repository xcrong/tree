package engine

// 同 WS 双 Thread 并发 exec 互不阻塞的回归测试。
// 背景：repoKey 曾按 WS Path|Repo|Scope 哈希，同目录多 Thread 抢同一把 RWMutex，
// exec（ReadOnly=false）拿写独占，导致一 Thread 的长命令阻塞另一 Thread 的 ls 直到 60s 看门狗。
// 用户已选择去共享彻底独立：锁只隔离同 thread 内并行工具调用，不跨 thread 共享。

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

// TestRepoKeyIsolatesThreads 同 WS 不同 thread 必须落到不同的锁 key（确定性，不依赖计时）。
func TestRepoKeyIsolatesThreads(t *testing.T) {
	ws := []domain.Workspace{{Path: "/tmp/same", Repo: "r", Scope: []string{"a"}}}
	ka, kb := repoKey(ws, "th_1"), repoKey(ws, "th_2")
	if ka == kb {
		t.Fatalf("同 WS 双 thread 共用锁 key=%q，应彻底独立", ka)
	}
	e := New(nil, nil, nil)
	if e.repoLockByKey(ka) == e.repoLockByKey(kb) {
		t.Fatalf("同 WS 双 thread 共用同一把锁，应每 thread 一把")
	}
	// 同 thread 内仍稳定命中同一把锁（同 thread 并行工具调用互斥不受影响）。
	if e.repoLockByKey(ka) != e.repoLockByKey(repoKey(ws, "th_1")) {
		t.Fatalf("同 thread 应命中同一把锁")
	}
}

// TestExecAcrossThreadsDoesNotBlock 同 WS 下 A 跑 sleep 5 时 B 跑 echo 应秒回（行为级）。
func TestExecAcrossThreadsDoesNotBlock(t *testing.T) {
	e := New(nil, nil, nil)
	ctx := context.Background()
	ws := []domain.Workspace{{Path: t.TempDir()}}
	ta := e.CreateThread(ctx, "a", ws)
	tb := e.CreateThread(ctx, "b", ws)

	marker := filepath.Join(ws[0].Path, "a-running")
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.execWithRepoLock(ctx, ta.ID, "exec", `{"cmd":"touch a-running; sleep 5","timeout":30}`)
	}()
	waitFor(t, "A 已持有写锁并开始执行", 10*time.Second, func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})

	start := time.Now()
	res := e.execWithRepoLock(ctx, tb.ID, "exec", `{"cmd":"echo ok","timeout":10}`)
	if el := time.Since(start); el >= 3*time.Second {
		t.Fatalf("B 被 A 阻塞 %.1fs，应秒回（thread 独立锁）: %+v", el.Seconds(), res)
	}
	if res.IsErr {
		t.Fatalf("B 执行失败: %+v", res)
	}
	<-done
}
