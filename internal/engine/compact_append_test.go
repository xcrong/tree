package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// 复现：压缩「先改内存再落盘」。落盘失败（磁盘满/追加失败）时 compactNow 报错
// 被 ensureCompacted 只 warn 掉，但内存已是压缩后的 next、persisted 还是旧值，
// 下一次 saveThreadLocked 的尾部追加从此与盘上错位。
// 压缩只追加（只写那条压缩块），故这里从「重写失败」改为「追加失败」注入。
// 锁死口径：追加失败 ⇒ 内存消息序列、persisted、入参头块元数据都保持调用前原样，
// 下次 save 只追加真正的新消息（不重复、不多出压缩头块）。
func TestCompactAppendFailureCommitsNothing(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	storeDir := t.TempDir()
	e.SetStoreDir(storeDir)
	th := e.CreateThread(context.Background(), "追加失败", []domain.Workspace{{Path: t.TempDir()}})
	snap := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q1"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a1"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a2"}}},
	}
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = append([]domain.Message(nil), snap...)
	// 先把当前流正常落盘，模拟 persisted == len(snap)。
	if err := e.persistThreadLocked(thr); err != nil {
		e.mu.Unlock()
		t.Fatalf("初始落盘失败: %v", err)
	}
	e.mu.Unlock()

	// 注入写失败：把 Thread 目录换成同名普通文件，AppendThreadMessages 的 MkdirAll 必然报错
	// （不依赖 chmod，root 下也稳定失败）。
	threadDir := filepath.Join(storeDir, th.ID)
	backup := filepath.Join(storeDir, "backup-"+th.ID)
	if err := os.Rename(threadDir, backup); err != nil {
		t.Fatalf("备份 Thread 目录失败: %v", err)
	}
	if err := os.WriteFile(threadDir, []byte("block"), 0o600); err != nil {
		t.Fatalf("占位文件创建失败: %v", err)
	}

	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "summary",
		Compact: &domain.CompactInfo{Mode: "auto"}}}}
	e.mu.Lock()
	before, after, err := e.applyCompactLocked(th.ID, snap, 2, head)
	got := append([]domain.Message(nil), thr.Messages...)
	persisted := e.persisted[th.ID]
	e.mu.Unlock()
	if err == nil {
		t.Fatal("追加应失败")
	}
	if before != len(snap) || after != 0 {
		t.Fatalf("追加失败回值应为 (%d, 0)，实际 (%d, %d)", len(snap), before, after)
	}
	if len(got) != len(snap) {
		t.Fatalf("追加失败后内存不得多出压缩头块：条数 %d，期望 %d", len(got), len(snap))
	}
	for i := range snap {
		if got[i].Role != snap[i].Role || got[i].Blocks[0].Text != snap[i].Blocks[0].Text {
			t.Fatalf("追加失败后内存第 %d 条被改动：%+v", i, got[i])
		}
	}
	if persisted != len(snap) {
		t.Fatalf("追加失败后 persisted 应仍为 %d，实际 %d", len(snap), persisted)
	}
	if ci := head.Blocks[0].Compact; ci.Before != 0 || ci.After != 0 || ci.KeptFrom != 0 {
		t.Fatalf("追加失败时不得污染入参头块元数据：%+v", ci)
	}

	// 恢复目录后追加一条新消息再 save：盘上应为原流 + 新消息，
	// 不得把压缩头块或重复末条追加进去。
	if err := os.Remove(threadDir); err != nil {
		t.Fatalf("清理占位文件失败: %v", err)
	}
	if err := os.Rename(backup, threadDir); err != nil {
		t.Fatalf("恢复 Thread 目录失败: %v", err)
	}
	e.mu.Lock()
	thr.Messages = append(thr.Messages, domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q3"}}})
	e.saveThreadLocked(thr)
	e.mu.Unlock()

	threads, _, err := domain.LoadAll(storeDir)
	if err != nil {
		t.Fatalf("读盘失败: %v", err)
	}
	var disk []domain.Message
	found := false
	for i := range threads {
		if threads[i].ID == th.ID {
			disk, found = threads[i].Messages, true
		}
	}
	if !found {
		t.Fatal("盘上找不到该 Thread")
	}
	if len(disk) != len(snap)+1 {
		t.Fatalf("下次 save 应只追加 1 条新消息（共 %d 条），实际 %d 条：%+v", len(snap)+1, len(disk), disk)
	}
	for i := range snap {
		if disk[i].Blocks[0].Text != snap[i].Blocks[0].Text {
			t.Fatalf("盘上第 %d 条被改动：%q", i, disk[i].Blocks[0].Text)
		}
	}
	if last := disk[len(snap)]; last.Role != "user" || isCompactOnly(last) || last.Blocks[0].Text != "q3" {
		t.Fatalf("盘上末条应为新消息 q3（不得是压缩头块/重复末条），实际 %+v", last)
	}
}
