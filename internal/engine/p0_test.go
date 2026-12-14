package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

func newChatProviderForP0(t *testing.T, url string) providers.Provider {
	t.Helper()
	return providers.NewChatProvider(url, "m", "k", http.DefaultClient)
}

func testMsgP0(text string) providers.Message {
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: text}}}
}

// Revert 跑中快拒：runLoop 持Thread 锁时 Revert 须立即报“正在跑”，不得阻塞。
func TestRevertWhileRunningFailsFast(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	bus := transport.NewEventBus()
	e := New(newChatProviderForP0(t, srv.URL), bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "慢任务", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := e.Revert(th.ID, 0)
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("Revert 跑中应快拒，实际耗时 %v（疑似阻塞在Thread 锁上）", el)
	}
	if err == nil || !strings.Contains(err.Error(), "正在跑") {
		t.Fatalf("跑中 Revert 应报“正在跑/稍后重试”，实际 err=%v", err)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
}

// Delete 跑中快拒：跑中删须报“正在跑”，防删 map/文件竞态。
func TestDeleteWhileRunningFailsFast(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	bus := transport.NewEventBus()
	e := New(newChatProviderForP0(t, srv.URL), bus, tools.NewRegistry())
	e.SetStoreDir(t.TempDir())
	th := e.CreateThread(context.Background(), "慢任务", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := e.DeleteThread(th.ID)
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("Delete 跑中应快拒，实际耗时 %v", el)
	}
	if err == nil || !strings.Contains(err.Error(), "正在跑") {
		t.Fatalf("跑中 Delete 应报“正在跑/稍后重试”，实际 err=%v", err)
	}
	if _, ok := e.GetThread(th.ID); !ok {
		t.Fatal("跑中快拒后Thread应仍在（未删）")
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
}

// cancelDFS 环保护：Children 自环/重复不得栈溢出，且被环指向的SubThread仍被取消。
func TestCancelDFSWithCycle(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	ctx := context.Background()
	a := e.CreateThread(ctx, "a", nil)
	b, _, err := e.SpawnSubThread(ctx, a.ID, "b", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	// 先等后台 runLoop 全部落定（子成功会唤醒父跑新 turn），再装测试 cancel，
	// 否则后台新 turn 会覆盖 e.cancels 造成 flake。
	waitSub(t, e, b.ID, domain.StatusSucceeded, 10*time.Second)
	waitThread(t, e, a.ID, domain.StatusSucceeded, 10*time.Second)
	deadIdle := time.Now().Add(10 * time.Second)
	for {
		e.mu.Lock()
		r1 := e.running[a.ID]
		r2 := e.running[b.ID]
		e.mu.Unlock()
		pl := e.threadLock(a.ID)
		if !r1 && !r2 && pl.TryLock() {
			pl.Unlock()
			break
		}
		if time.Now().After(deadIdle) {
			t.Fatalf("父子未闲置，无法构造")
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.mu.Lock()
	// 造脏边：重复 + 自环（LoadAll 清洗前脏数据形态）。
	e.threads[a.ID].Children = []string{b.ID, b.ID, a.ID}
	bCan := make(chan struct{})
	aCan := make(chan struct{})
	aCtx, aCancel := context.WithCancel(context.Background())
	bCtx, bCancel := context.WithCancel(context.Background())
	_ = aCtx
	_ = bCtx
	e.cancels[a.ID] = func() { closeOnceP0(aCan, aCancel) }
	e.cancels[b.ID] = func() { closeOnceP0(bCan, bCancel) }
	e.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := e.Interrupt(a.ID); err != nil {
			t.Errorf("环上 Interrupt 不应报错: %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelDFS 环上2秒未返回（疑似栈溢出/死循环）")
	}
	select {
	case <-aCan:
	default:
		t.Fatal("a 的 cancel 未被调用")
	}
	select {
	case <-bCan:
	default:
		t.Fatal("环指向 b 的 cancel 未被调用")
	}
}

var p0Once sync.Mutex

func closeOnceP0(ch chan struct{}, cancel context.CancelFunc) {
	p0Once.Lock()
	defer p0Once.Unlock()
	select {
	case <-ch:
	default:
		close(ch)
	}
	cancel()
}

// Sync 并发追加不丢：Sync 持 mu 全程写，并发 append+Sync 后文件与内存一致。
// 旧快照外写会丢更新（快照陈旧覆盖后写），此回归锁住该语义。
func TestSyncConcurrentAppendNoLoss(t *testing.T) {
	dir := t.TempDir()
	e := New(nil, transport.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "并发", nil)
	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.appendAssistant(th.ID, testMsgP0("hi"))
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.Sync()
		}()
	}
	wg.Wait()
	mem, ok := e.GetThread(th.ID)
	if !ok {
		t.Fatal("Thread丢失")
	}
	if len(mem.Messages) != n {
		t.Fatalf("内存消息应为 %d，实际 %d", n, len(mem.Messages))
	}
	// 不再补 Sync：并发期内最后一次持锁写即应为全量；陈旧快照覆盖会丢。
	threads, _, err := domain.LoadAll(dir)
	if err != nil {
		t.Fatal(err)
	}
	var disk *domain.Thread
	for i := range threads {
		if threads[i].ID == th.ID {
			disk = &threads[i]
			break
		}
	}
	if disk == nil {
		t.Fatal("落盘Thread丢失")
	}
	if len(disk.Messages) != n {
		t.Fatalf("并发 Sync 丢更新：内存 %d，落盘 %d", len(mem.Messages), len(disk.Messages))
	}
}
