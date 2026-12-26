package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// 大字段懒载入失败时读侧不得返回零值快照：此刻内存里 Summary/Diff/Draft 还是零值，
// 若 GetThread 仍回 ok=true，前端会把「草稿/总结/diff 全空」当真相落地。
func TestGetThreadDoesNotReturnZeroSnapshotOnBigLoadFailure(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "主", []domain.Workspace{{Path: dir}})
	if err := e1.SetDraft(th.ID, `{"type":"doc"}`); err != nil {
		t.Fatalf("建草稿失败: %v", err)
	}
	sub := createIdleSubThread(t, e1, th, "子")
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	corrupt := []byte(`{"Summary":"盘上摘要","Diff":[1,2`)
	putRawThreadBigRow(t, dir, th.ID, corrupt)
	putRawThreadBigRow(t, dir, sub.ID, corrupt)

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	if got, ok := e2.GetThread(th.ID); ok {
		t.Fatalf("大字段读失败时 GetThread 不得返回零值成功快照：%+v", got)
	}
	if got, ok := e2.GetSubThread(sub.ID); ok {
		t.Fatalf("大字段读失败时 GetSubThread 不得返回零值成功快照：%+v", got)
	}
}

// 消息流懒载入失败是内部读错（可重试），不得伪装成「Thread 不存在」(404)，
// 可返回 error 的入口必须显式报读失败而不是静默成功/报 400。
func TestMessageStreamLoadFailureSurfacesAsStorageError(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "主", []domain.Workspace{{Path: dir}})
	msgs := []domain.Message{{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "历史消息"}}}}
	if err := domain.AppendThreadMessages(dir, th.ID, msgs); err != nil {
		t.Fatalf("写消息流失败: %v", err)
	}
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	// 把消息流占成同名目录：LoadThreadMessages 的 open 必然 EISDIR。
	msgPath := filepath.Join(dir, th.ID, "thread.jsonl")
	if err := os.Remove(msgPath); err != nil {
		t.Fatalf("删消息流失败: %v", err)
	}
	if err := os.Mkdir(msgPath, 0o700); err != nil {
		t.Fatalf("造消息流占位目录失败: %v", err)
	}

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}

	check := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s 必须显式报错，实际 nil", name)
		}
		if errors.Is(err, apicontract.ErrNotFound) {
			t.Fatalf("%s 消息流读失败不得伪装成「Thread 不存在」(404): %v", name, err)
		}
		if !errors.Is(err, apicontract.ErrStorage) {
			t.Fatalf("%s 读失败应带内部存储读错哨兵，实际: %v", name, err)
		}
	}

	check("PauseThread", e2.PauseThread(th.ID))
	_, caErr := e2.ContextUsage(th.ID)
	check("ContextUsage", caErr)
	check("ArchiveThread", e2.ArchiveThread(th.ID, true))
	_, _, _, cmErr := e2.CompactManual(th.ID, "local")
	check("CompactManual", cmErr)
	_, fkErr := e2.ForkThread(context.Background(), th.ID, 0)
	check("ForkThread", fkErr)
	_, _, _, _, pfErr := e2.compactPreflight(th.ID, 100)
	check("compactPreflight", pfErr)
	_, brErr := e2.buildReqErr(th.ID)
	check("buildReqErr", brErr)
}
