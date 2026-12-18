package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// 有 running 后台 exec 的 Thread 挂在 Branch 下时：DeleteBranch 必须与 DeleteThread 同口径拒删，
// 不能删掉运行中 job 的日志目录（否则 watcher 收尾丢弃唤醒块、runtime 滞留）；终态后才可删。
func TestDeleteBranchRejectsRunningBgJob(t *testing.T) {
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
	e.threads[th.ID].BgJobs = []domain.BackgroundJob{{
		ID: "bg_1", ToolCallID: "c1", Cmd: "sleep 30", Status: bgJobStatusRunning,
		StartedAt: time.Now().UTC(), TimeoutSec: 60,
	}}
	e.mu.Unlock()
	err = e.DeleteBranch(b.ID)
	if err == nil {
		t.Fatal("有 running 后台 exec 时 DeleteBranch 应拒删")
	}
	if !strings.Contains(err.Error(), "后台") {
		t.Fatalf("拒绝信息应点明后台 exec，实际 %v", err)
	}
	if _, ok := e.GetBranch(b.ID); !ok {
		t.Fatal("拒绝后 Branch 应仍在")
	}
	if _, ok := e.GetThread(th.ID); !ok {
		t.Fatal("拒绝后 Thread 应仍在")
	}
	if _, err := os.Stat(filepath.Join(dir, th.ID)); err != nil {
		t.Fatalf("拒绝后 Thread 目录应仍在: %v", err)
	}
	// 标终态后守卫放行，整棵 Branch 正常删掉。
	e.mu.Lock()
	e.threads[th.ID].BgJobs[0].Status = bgJobStatusCompleted
	e.mu.Unlock()
	if err := e.DeleteBranch(b.ID); err != nil {
		t.Fatalf("bg 终态后 DeleteBranch 应成功: %v", err)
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
}

// DeleteBranch 摘除内存表必须与 DeleteThread 同口径（复用 deleteConvsLocked）：
// pendingSteer 与 codemode store 内存层（codestores/codemodeLoaded）都不能残留。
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
	e.pendingSteer[th.ID] = []domain.Block{{Kind: "text", Text: "排队中的 steer"}}
	e.mu.Unlock()
	e.codestoreMu.Lock()
	e.codestores[th.ID] = map[string]any{"k": "v"}
	e.codestoreLoaded[th.ID] = true
	e.codestoreMu.Unlock()
	if err := e.DeleteBranch(b.ID); err != nil {
		t.Fatalf("DeleteBranch 失败: %v", err)
	}
	e.mu.Lock()
	_, pendingLeft := e.pendingSteer[th.ID]
	_, threadLeft := e.threads[th.ID]
	_, lockLeft := e.locks[th.ID]
	e.mu.Unlock()
	if pendingLeft || threadLeft || lockLeft {
		t.Fatalf("删 Branch 后应清空 pendingSteer/threads/locks，实际 pending=%v thread=%v lock=%v", pendingLeft, threadLeft, lockLeft)
	}
	e.codestoreMu.Lock()
	_, storeLeft := e.codestores[th.ID]
	_, loadedLeft := e.codestoreLoaded[th.ID]
	e.codestoreMu.Unlock()
	if storeLeft || loadedLeft {
		t.Fatalf("删 Branch 后应清空 codemode store 内存表，实际 store=%v loaded=%v", storeLeft, loadedLeft)
	}
}
