package mcp

import (
	"context"
	"testing"
	"time"
)

// 等同一 server 的串行槽必须响应 ctx：父 ctx 已取消/超时后要立刻返回 false，
// 不能像不可取消的 Mutex 那样空等前序调用跑完（callTimeout 90s）。
func TestServerConnAcquireRespectsCtx(t *testing.T) {
	c := newServerConn(ServerConfig{ID: "s"}, nil)
	if !c.acquire(context.Background()) {
		t.Fatal("空槽首次 acquire 应成功")
	}
	defer c.release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if c.acquire(ctx) {
		t.Fatal("已取消的 ctx 不应拿到槽")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("已取消应立即返回，实际耗时 %s", time.Since(start))
	}

	actx, acancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer acancel()
	start = time.Now()
	if c.acquire(actx) {
		t.Fatal("超时的 ctx 不应拿到槽")
	}
	if d := time.Since(start); d < 40*time.Millisecond || d > time.Second {
		t.Fatalf("应在超时点返回，实际 %s", d)
	}
}

// 串行化语义不变：槽被占时后到者拿不到，释放后才能拿到。
func TestServerConnSerializes(t *testing.T) {
	c := newServerConn(ServerConfig{ID: "s"}, nil)
	if !c.acquire(context.Background()) {
		t.Fatal("首次 acquire 应成功")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if c.acquire(ctx) {
		t.Fatal("槽被占时不应再拿到")
	}
	c.release()
	if !c.acquire(context.Background()) {
		t.Fatal("释放后应可再次 acquire")
	}
	c.release()
}
