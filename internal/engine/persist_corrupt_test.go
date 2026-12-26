package engine

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
	"go.etcd.io/bbolt"
)

// rawStateRowBytes 读 tree.db 指定桶/键的原始字节：唯一能证明某行没被回写覆盖的真相。
// 调用前必须先关掉状态库句柄（bbolt 独占 flock，同一文件开不了第二个句柄）。
func rawStateRowBytes(t *testing.T, dir, bucket, key string) []byte {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(dir, "tree.db"), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	defer func() { _ = db.Close() }()
	var raw []byte
	if err := db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return nil
		}
		if v := b.Get([]byte(key)); v != nil {
			raw = append([]byte(nil), v...)
		}
		return nil
	}); err != nil {
		t.Fatalf("读 %s/%s 原始行失败: %v", bucket, key, err)
	}
	return raw
}

// putRawStateRowBytes 把指定桶/键的行写成给定原始字节（造坏行/修复行用）。
func putRawStateRowBytes(t *testing.T, dir, bucket, key string, raw []byte) {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(dir, "tree.db"), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Update(func(tx *bbolt.Tx) error {
		b, cerr := tx.CreateBucketIfNotExists([]byte(bucket))
		if cerr != nil {
			return cerr
		}
		return b.Put([]byte(key), raw)
	}); err != nil {
		t.Fatalf("写 %s/%s 原始行失败: %v", bucket, key, err)
	}
}

// seedBranchAndThread 造「Branch br_1（ThreadIDs 含 th_1）+ Thread th_1」的状态库并关句柄，
// 返回 Branch 行与 Thread 行的原始字节（后者供修复后原样写回）。
func seedBranchAndThread(t *testing.T, dir string) (branchRaw, threadRaw []byte) {
	t.Helper()
	s, err := domain.OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	if err := s.Apply(domain.StateDelta{
		Threads: []domain.Thread{{
			ID: "th_1", BranchID: "br_1", Kind: domain.KindWorker, Title: "关联者", Status: domain.StatusSucceeded,
		}},
		Branches: []domain.Branch{{ID: "br_1", Title: "关联分支", ThreadIDs: []string{"th_1"}}},
	}); err != nil {
		t.Fatalf("落 Branch+Thread 失败: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	return rawStateRowBytes(t, dir, "branches", "br_1"), rawStateRowBytes(t, dir, "threads", "th_1")
}

// 核心连锁：Thread 行损坏时 LoadThreads 必须启动失败——修前 LoadAllMeta 只 warn 跳过，
// 被跳过的 th_1 不在 present/owners → cleanBranchFile 把 Branch.ThreadIDs 里的 th_1 当
// 「缺盘/归属不符」剪掉 → 此后任意一次 Branch save 把剪过的列表回写，关联永久丢失。
// 修复后：坏行让 LoadAllMeta 返回 error → LoadThreads 返回 error、内存未建立、无任何剪枝/回写，
// DB 原样保留；修好该行后重开，Branch 与 Thread 的关联仍在。
// 修复前必失败依据：旧链路 LoadThreads 返回 nil（跳过坏行继续跑），本用例 err == nil 断言必红。
func TestLoadThreadsFailsOnCorruptThreadRowKeepingBranchLinks(t *testing.T) {
	dir := t.TempDir()
	branchBefore, goodThreadRow := seedBranchAndThread(t, dir)
	if len(branchBefore) == 0 || len(goodThreadRow) == 0 {
		t.Fatal("种数据失败：Branch/Thread 原始行应存在")
	}
	putRawStateRowBytes(t, dir, "threads", "th_1", []byte(`{"ID":"th_1","Title":"截断`))

	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	if err := e.LoadThreads(true); err == nil {
		t.Fatal("Thread 行损坏时 LoadThreads 必须返回 error（修前 warn 跳过后空 Branch 继续跑，关联被剪枝回写）")
	}
	// 失败路径不得建立内存态（于是也不会有任何剪枝/回写）。
	if got := len(e.ListThreads(true)); got != 0 {
		t.Fatalf("启动失败时不应载入任何 Thread，实际 %d 个", got)
	}
	if got := len(e.ListBranches()); got != 0 {
		t.Fatalf("启动失败时不应载入任何 Branch，实际 %d 个", got)
	}
	if err := e.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	// 失败期间 DB 未被动过：Branch 行原始字节一字未变（关联还在）。
	if got := rawStateRowBytes(t, dir, "branches", "br_1"); !bytes.Equal(got, branchBefore) {
		t.Fatalf("启动失败期间不得改写 Branch 行：\n前 %s\n后 %s", branchBefore, got)
	}

	// 修好该 Thread 行后重开：启动成功，Branch.ThreadIDs 仍含 th_1（证明失败期间没写坏关联）。
	putRawStateRowBytes(t, dir, "threads", "th_1", goodThreadRow)
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("修好坏行后 LoadThreads 应成功，实际: %v", err)
	}
	defer func() { _ = e2.CloseStateStore() }()
	br, ok := e2.GetBranch("br_1")
	if !ok {
		t.Fatal("修好后 Branch br_1 应能载入")
	}
	if len(br.ThreadIDs) != 1 || br.ThreadIDs[0] != "th_1" {
		t.Fatalf("修好后 Branch.ThreadIDs 应仍含 th_1，实际 %v", br.ThreadIDs)
	}
}

// loadBranchesLocked 的 LoadBranches error 必须冒泡到 LoadThreads：修前只 warn 后 return，
// Branch 变空继续跑（挂空的 Branch 列表会被 Sync 当成真相回写，同样丢关联）。
// 修复前必失败依据：旧实现 warn 后 return、LoadThreads 无错返回，本用例 err == nil 断言必红。
func TestLoadThreadsFailsOnCorruptBranchRow(t *testing.T) {
	dir := t.TempDir()
	branchBefore, _ := seedBranchAndThread(t, dir)
	putRawStateRowBytes(t, dir, "branches", "br_1", []byte(`{"id":"br_1","threadIds":`))

	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	if err := e.LoadThreads(true); err == nil {
		t.Fatal("Branch 行损坏时 LoadThreads 必须返回 error（修前 warn 后空 branches 继续跑）")
	}
	if got := len(e.ListThreads(true)); got != 0 {
		t.Fatalf("启动失败时不应载入任何 Thread，实际 %d 个", got)
	}
	if got := len(e.ListBranches()); got != 0 {
		t.Fatalf("启动失败时不应载入任何 Branch，实际 %d 个", got)
	}
	if err := e.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	if got := rawStateRowBytes(t, dir, "branches", "br_1"); !bytes.Equal(got, []byte(`{"id":"br_1","threadIds":`)) {
		t.Fatalf("坏 Branch 行不得被改写：%s（原始行前为 %s）", got, branchBefore)
	}
}
