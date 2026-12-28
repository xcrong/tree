package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// 有 running 后台 exec 的 Thread 挂在 Branch 下时：DeleteBranch 与 DeleteThread 同口径——
// 不拒删而是连同在途 bg 一起收口（整组杀进程、清 runtime、删目录），删完不留孤儿。
func TestDeleteBranchKillsRunningBgJob(t *testing.T) {
	skipNoShBg(t)
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	ws := t.TempDir()
	b, err := e.CreateBranch(ctx, "b", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	th := e.CreateThread(ctx, "t", []domain.Workspace{{Path: ws}})
	if err := e.AttachThread(b.ID, th.ID); err != nil {
		t.Fatalf("AttachThread 失败: %v", err)
	}
	msg, _ := runBgExecTool(t, e, th.ID, "c1", `{"cmd":"sleep 30","background":true,"timeout":60}`)
	if msg.Blocks[0].IsErr {
		t.Fatalf("bg 启动不应标错: %+v", msg.Blocks[0])
	}
	job := bgJobFromToolResult(t, e, th.ID, msg)
	if err := e.DeleteBranch(b.ID); err != nil {
		t.Fatalf("有 running 后台 exec 时 DeleteBranch 应成功: %v", err)
	}
	if _, ok := e.GetBranch(b.ID); ok {
		t.Fatal("删除后 Branch 应已摘除")
	}
	if _, ok := e.GetThread(th.ID); ok {
		t.Fatal("删除后 Thread 应已摘除")
	}
	if _, err := os.Stat(filepath.Join(dir, th.ID)); !os.IsNotExist(err) {
		t.Fatalf("删除后 Thread 目录应已删: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && tools.PidAlive(job.PID) {
		time.Sleep(20 * time.Millisecond)
	}
	if tools.PidAlive(job.PID) {
		t.Fatalf("删除后 bg 进程应已被杀 pid=%d", job.PID)
	}
}

// DeleteBranch 摘除内存表必须与 DeleteThread 同口径（复用 deleteConvsLocked）：
// codemode store 内存层（codestores/codemodeLoaded）不能残留，PendingSteer 随 Thread 本体一并删除。
func TestDeleteBranchCleansConvsStateMaps(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	ws := t.TempDir()
	b, err := e.CreateBranch(ctx, "b", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	th := e.CreateThread(ctx, "t", []domain.Workspace{{Path: ws}})
	if err := e.AttachThread(b.ID, th.ID); err != nil {
		t.Fatalf("AttachThread 失败: %v", err)
	}
	e.mu.Lock()
	e.threads[th.ID].PendingSteer = []domain.Message{{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "排队中的 steer"}}}}
	e.mu.Unlock()
	e.codestoreMu.Lock()
	e.codestores[th.ID] = map[string]any{"k": "v"}
	e.codestoreLoaded[th.ID] = true
	e.codestoreMu.Unlock()
	if err := e.DeleteBranch(b.ID); err != nil {
		t.Fatalf("DeleteBranch 失败: %v", err)
	}
	e.mu.Lock()
	_, threadLeft := e.threads[th.ID]
	_, lockLeft := e.locks[th.ID]
	e.mu.Unlock()
	if threadLeft || lockLeft {
		t.Fatalf("删 Branch 后应清空 threads/locks，实际 thread=%v lock=%v", threadLeft, lockLeft)
	}
	e.codestoreMu.Lock()
	_, storeLeft := e.codestores[th.ID]
	_, loadedLeft := e.codestoreLoaded[th.ID]
	e.codestoreMu.Unlock()
	if storeLeft || loadedLeft {
		t.Fatalf("删 Branch 后应清空 codemode store 内存表，实际 store=%v loaded=%v", storeLeft, loadedLeft)
	}
}
