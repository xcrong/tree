package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
	"go.etcd.io/bbolt"
)

// seedState 直写状态库（造盘上已有行的现场）：与 engine 落盘同一套 StateStore API。
func seedState(t *testing.T, dir string, d domain.StateDelta) {
	t.Helper()
	s, err := domain.OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	if err := s.Apply(d); err != nil {
		_ = s.Close()
		t.Fatalf("写状态库失败: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
}

// 状态库打不开必须报错，不得当「空库」静默开跑：空集会让 nextThreadID 从 th_1 重号，
// 新消息直接追加进盘上别的 Thread 的 thread.jsonl。
func TestLoadThreadsErrorsWhenStateDBUnreadable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tree.db"), []byte("not a bbolt database"), 0o600); err != nil {
		t.Fatalf("造坏状态库失败: %v", err)
	}
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	if err := e.LoadThreads(true); err == nil {
		t.Fatal("坏状态库时 LoadThreads 必须返回 error，实际 nil（会把库当空集启动）")
	}
}

// 线程 ID 高水位单调：删掉最大号再重开，新 ID 不得复用旧号
// （复用会把新消息追加进那个号已经留盘的 thread.jsonl）。
func TestThreadIDHighWaterAfterDeletingMax(t *testing.T) {
	dir := t.TempDir()
	ws := []domain.Workspace{{Path: dir}}
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th1 := e1.CreateThread(context.Background(), "一", ws)
	th2 := e1.CreateThread(context.Background(), "二", ws)
	if th1.ID != "th_1" || th2.ID != "th_2" {
		t.Fatalf("前两个 Thread 应为 th_1/th_2，实际 %s/%s", th1.ID, th2.ID)
	}
	if err := e1.DeleteThread(th2.ID); err != nil {
		t.Fatalf("删 th_2 失败: %v", err)
	}
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	if got := len(e2.ListThreads(true)); got != 1 {
		t.Fatalf("只剩 th_1，实际 %d 个 Thread", got)
	}
	if next := e2.CreateThread(context.Background(), "新", ws); next.ID != "th_3" {
		t.Fatalf("删掉最大号后重开，新 ID 应为 th_3（不复用 th_2），实际 %s", next.ID)
	}
}

// 删光状态库里的线程行后再重开：高水位仍在，新 ID 不得回落到 th_1/th_2。
func TestThreadIDHighWaterSurvivesEmptyRows(t *testing.T) {
	dir := t.TempDir()
	ws := []domain.Workspace{{Path: dir}}
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th1 := e1.CreateThread(context.Background(), "一", ws)
	th2 := e1.CreateThread(context.Background(), "二", ws)
	for _, id := range []string{th2.ID, th1.ID} {
		if err := e1.DeleteThread(id); err != nil {
			t.Fatalf("删 %s 失败: %v", id, err)
		}
	}
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("空库重开 LoadThreads 失败: %v", err)
	}
	if got := len(e2.ListThreads(true)); got != 0 {
		t.Fatalf("行全删后应无 Thread，实际 %d 个", got)
	}
	if next := e2.CreateThread(context.Background(), "新", ws); next.ID != "th_3" {
		t.Fatalf("行清空后重开，新 ID 应仍为 th_3（高水位不回落），实际 %s", next.ID)
	}
}

// 旧盘 scout 读盘归一为 explorer：LoadThreads 后 Sync 不得把 scout 写回磁盘
// （否则每次退出都会抹掉历史数据修正，前端继续按非法 thread.kind 丢弃该线程）。
func TestLoadThreadsMigratesLegacyScoutKind(t *testing.T) {
	dir := t.TempDir()
	seedState(t, dir, domain.StateDelta{SubThreads: []domain.SubThread{{
		ID: "th_1", ParentThreadID: "th_parent", BranchID: "b1",
		Kind: domain.LegacyKindScout, Title: "旧只读", Status: domain.StatusArchived,
	}}})
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	if err := e.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	sub, ok := e.GetSubThread("th_1")
	if !ok || sub.Kind != domain.KindExplorer {
		t.Fatalf("旧盘 scout 应按 explorer 载入，实际 ok=%v kind=%q", ok, sub.Kind)
	}
	if err := e.Sync(); err != nil {
		t.Fatalf("Sync 失败: %v", err)
	}
	_, subs, err := e.StateStore().LoadAllMeta()
	if err != nil {
		t.Fatalf("读状态库失败: %v", err)
	}
	if len(subs) != 1 || subs[0].ID != "th_1" || subs[0].Kind != domain.KindExplorer {
		t.Fatalf("状态库应记 explorer 而非 scout: %+v", subs)
	}
}

// 新 Engine 裸建：storeDir 为空时落盘 no-op，照常跑。
// Create→Sync→新 Engine→Load：Thread全在，idSeq 不回绕，running 按 interrupted 恢复待续跑。
func TestPersistRoundTripAndIDSeq(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	m := e1.CreateThread(context.Background(), "main", []domain.Workspace{{Path: dir}})
	c, _, err := e1.SpawnSubThread(context.Background(), m.ID, "子", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	// 子自动启动并唤醒父：等两侧终态落定后再复位父 Thread（避免与父新 turn 竞态）。
	// wait 只看 Status，runLoop 的 running 标记 / Thread 锁在 return/defer 才清，
	// 故须轮询至 running 清除（原 Revert 生产入口已按死代码删除，此处直接复位引擎内状态）。
	waitSub(t, e1, c.ID, domain.StatusSucceeded, 10*time.Second)
	waitThread(t, e1, m.ID, domain.StatusSucceeded, 10*time.Second)
	dead := time.Now().Add(10 * time.Second)
	for {
		e1.mu.Lock()
		if !e1.running[m.ID] {
			th := e1.threads[m.ID]
			th.Messages = nil
			th.Diff = nil
			th.PendingSteer = nil
			e1.saveThreadLocked(th)
			e1.mu.Unlock()
			break
		}
		e1.mu.Unlock()
		if time.Now().After(dead) {
			t.Fatal("等父 Thread 收尾超时")
		}
		time.Sleep(20 * time.Millisecond)
	}
	e1.setStatus(m.ID, domain.StatusRunning) // 模拟崩溃前跑中
	if err := e1.Sync(); err != nil {
		t.Fatalf("Sync 失败: %v", err)
	}
	storedThreads, storedSubs, err := e1.StateStore().LoadAllMeta()
	if err != nil {
		t.Fatalf("读状态库失败: %v", err)
	}
	seen := map[string]bool{}
	for _, th := range storedThreads {
		seen[th.ID] = true
	}
	for _, s := range storedSubs {
		seen[s.ID] = true
	}
	for _, id := range []string{"th_1", "th_2"} {
		if !seen[id] {
			t.Fatalf("%s 应已落盘状态库，实际 %+v", id, seen)
		}
		if _, err := os.Stat(filepath.Join(dir, id, "thread.jsonl")); err != nil {
			t.Fatalf("%s/thread.jsonl 应已落盘: %v", id, err)
		}
	}

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	all := e2.ListThreads(true)
	subs := e2.ListSubThreads(true)
	if len(all) != 1 || all[0].ID != "th_1" {
		t.Fatalf("恢复Thread数量/排序错误: %+v", all)
	}
	if len(subs) != 1 || subs[0].ID != "th_2" {
		t.Fatalf("恢复SubThread数量/排序错误: %+v", subs)
	}
	if all[0].Status != domain.StatusInterrupted {
		t.Fatalf("running 重启后应标 interrupted 待续跑，实际 %s", all[0].Status)
	}
	if _, ok := e2.GetSubThread(c.ID); !ok {
		t.Fatalf("GetSubThread(%s) 应命中（复用现有接口恢复）", c.ID)
	}
	// 关键：新Thread ID 递增，不回绕到 th_1。
	next := e2.CreateThread(context.Background(), "再来", nil)
	if next.ID != "th_3" {
		t.Fatalf("恢复后新Thread应为 th_3，实际 %s", next.ID)
	}
	// 坏目录不崩恢复（元数据损坏的Thread目录整目录跳过）。
	if err := os.MkdirAll(filepath.Join(dir, "th_bad"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "th_bad", "meta.json"), []byte("{boom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e3 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatalf("坏文件不应崩恢复: %v", err)
	}
	if got := len(e3.ListThreads(true)) + len(e3.ListSubThreads(true)); got != 3 { // th_1,th_2 + 上面新建的 th_3
		t.Fatalf("坏目录应跳过，Thread数应为 3，实际 %d", got)
	}
}

// 归档 Thread 的 Branch 关联不因 LoadThreads(false) 剪枝而写丢：剪枝基准是全量盘上存在集，
// Sync 回写 Branch 时归档 Thread 的 ThreadIDs 必须保留。
func TestLoadThreadsFalseKeepsArchivedBranchLink(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "归档关联", []domain.Workspace{{Path: dir}})
	b, err := e1.CreateBranch(context.Background(), "br", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e1.AttachThread(b.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	if err := e1.ArchiveThread(th.ID, true); err != nil {
		t.Fatal(err)
	}
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(false); err != nil {
		t.Fatal(err)
	}
	if _, ok := e2.GetThread(th.ID); ok {
		t.Fatal("LoadThreads(false) 不应载入归档 Thread")
	}
	got, ok := e2.GetBranch(b.ID)
	if !ok || len(got.ThreadIDs) != 1 || got.ThreadIDs[0] != th.ID {
		t.Fatalf("归档 Thread 的 Branch 关联应在内存视图保留，实际 %+v ok=%v", got, ok)
	}
	if err := e2.Sync(); err != nil {
		t.Fatal(err)
	}
	e3 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatal(err)
	}
	b3, ok := e3.GetBranch(b.ID)
	if !ok || len(b3.ThreadIDs) != 1 || b3.ThreadIDs[0] != th.ID {
		t.Fatalf("Sync 回写后盘上 Branch 关联不得丢失，实际 %+v ok=%v", b3, ok)
	}
}

// 懒载入契约：启动只读 meta（Messages 空、MessageCount 正确），详情按需载入，
// 追加消息只写尾部；重新加载后无重复无丢失。
func TestLazyMessageLoadAndAppend(t *testing.T) {
	dir := t.TempDir()
	const id = "th_1"
	seedState(t, dir, domain.StateDelta{Threads: []domain.Thread{{
		ID: id, BranchID: "br_1", Kind: domain.KindWorker, Title: "懒载入", Status: domain.StatusSucceeded,
	}}})
	msgs := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q1"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a1"}}},
	}
	if err := domain.AppendThreadMessages(dir, id, msgs); err != nil {
		t.Fatalf("造消息流失败: %v", err)
	}

	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	if err := e.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	listed := e.ListThreads(true)
	if len(listed) != 1 || len(listed[0].Messages) != 0 || listed[0].MessageCount != len(msgs) {
		t.Fatalf("ListThreads 应 meta-only 且 MessageCount=%d，实际 %+v", len(msgs), listed)
	}
	if !e.ThreadExists(id) {
		t.Fatal("ThreadExists 应为 true")
	}
	meta, ok := e.GetThreadMeta(id)
	if !ok || len(meta.Messages) != 0 || meta.MessageCount != len(msgs) {
		t.Fatalf("GetThreadMeta 应 meta-only 且 MessageCount=%d，实际 %+v ok=%v", len(msgs), meta, ok)
	}
	got, ok := e.GetThread(id)
	if !ok || len(got.Messages) != len(msgs) || got.MessageCount != len(msgs) {
		t.Fatalf("GetThread 应载入 %d 条消息，实际 %+v ok=%v", len(msgs), got, ok)
	}

	e.mu.Lock()
	th := e.threads[id]
	th.Messages = append(th.Messages, domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}})
	e.saveThreadLocked(th)
	e.mu.Unlock()
	if n := e.ListThreads(true)[0].MessageCount; n != len(msgs)+1 {
		t.Fatalf("追加后 ListThreads.MessageCount 应为 %d，实际 %d", len(msgs)+1, n)
	}

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重新 LoadThreads 失败: %v", err)
	}
	disk, err := domain.LoadThreadMessages(dir, id)
	if err != nil {
		t.Fatalf("读回消息流失败: %v", err)
	}
	if len(disk) != len(msgs)+1 || disk[len(msgs)].Blocks[0].Text != "q2" {
		t.Fatalf("盘上应恰好 %d 条且末条为 q2，实际 %+v", len(msgs)+1, disk)
	}
	reloaded, ok := e2.GetThread(id)
	if !ok || len(reloaded.Messages) != len(msgs)+1 || reloaded.MessageCount != len(msgs)+1 {
		t.Fatalf("重新载入后消息数应 %d，实际 %+v ok=%v", len(msgs)+1, reloaded, ok)
	}
}

// Branch 归属只认 meta：消息流读不出（权限/IO 失败）也不得把该 Thread 从归属表里漏掉、
// 从而误剪 Branch 边的关联。回归：Branch 恢复曾全量扫盘读所有 Thread（连消息流一起反序列化）
// 只为取 BranchID，既让启动峰值随消息总量线性涨，读不出的 Thread 还会被整目录跳过。
func TestLoadThreadsBranchOwnersSurviveUnreadableMessageStream(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 下 chmod 000 仍可读，造不出 IO 失败")
	}
	dir := t.TempDir()
	const id = "th_1"
	seedState(t, dir, domain.StateDelta{
		Threads: []domain.Thread{{
			ID: id, BranchID: "br_1", Kind: domain.KindWorker, Title: "meta 归属",
			Status: domain.StatusSucceeded, MessageCount: 1,
		}},
		Branches: []domain.Branch{{ID: "br_1", Title: "br", ThreadIDs: []string{id}}},
	})
	if err := os.MkdirAll(filepath.Join(dir, id), 0o700); err != nil {
		t.Fatalf("建 Thread 目录失败: %v", err)
	}
	msgPath := filepath.Join(dir, id, "thread.jsonl")
	if err := os.WriteFile(msgPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("造消息流失败: %v", err)
	}
	if err := os.Chmod(msgPath, 0); err != nil {
		t.Fatalf("改消息流权限失败: %v", err)
	}
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	if err := e.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	b, ok := e.GetBranch("br_1")
	if !ok || len(b.ThreadIDs) != 1 || b.ThreadIDs[0] != id {
		t.Fatalf("消息流读不出时 Branch 关联不得被误剪，实际 %+v ok=%v", b, ok)
	}
	if _, ok := e.GetThread(id); !ok {
		t.Fatal("Thread 元数据应照常载入")
	}
}

// countZeroStreamMsgs 是「状态库计数为 0、盘上已有 N 行」现场用的 N 条消息。
func countZeroStreamMsgs() []domain.Message {
	return []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q1"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a1"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}},
	}
}

func msgFirstText(m domain.Message) string {
	if len(m.Blocks) == 0 {
		return ""
	}
	return m.Blocks[0].Text
}

// seedCountZeroStream 造出「状态库轻头计数停在 0、盘上 thread.jsonl 已有 N 行」的现场：
// 写入顺序是先 append jsonl（含 fsync）再提交 bbolt，DB 提交失败或进程死在两次提交之间
// 就是这个形状。CreateThread 已经留下一条 MessageCount=0 的轻头行，再直写消息流即可复现。
func seedCountZeroStream(t *testing.T, dir string, msgs []domain.Message) string {
	t.Helper()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "计数停在零", []domain.Workspace{{Path: dir}})
	if err := domain.AppendThreadMessages(dir, th.ID, msgs); err != nil {
		t.Fatalf("造盘上消息流失败: %v", err)
	}
	threads, _, err := e.StateStore().LoadAllMeta()
	if err != nil {
		t.Fatalf("读状态库失败: %v", err)
	}
	if len(threads) != 1 || threads[0].MessageCount != 0 {
		t.Fatalf("现场前提不成立：轻头应只有 1 条且 MessageCount=0，实际 %+v", threads)
	}
	return th.ID
}

// MessageCount==0 不得当作「内存消息流就是完整真相」：jsonl 才是真相。
// 重启后 GetThread 必须拿到盘上 N 条、已落盘计数校成 N、列表口径同步，且不改写任何已有行。
func TestLoadThreadsRecoversCountZeroMessageStream(t *testing.T) {
	dir := t.TempDir()
	msgs := countZeroStreamMsgs()
	id := seedCountZeroStream(t, dir, msgs)

	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	if err := e.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	// 列表只看计数不看消息：未载入时走盘上计数，卡在 0 会让前端永远显示 0 条。
	if listed := e.ListThreads(true); len(listed) != 1 || listed[0].MessageCount != len(msgs) {
		t.Fatalf("ListThreads.MessageCount 应为 %d，实际 %+v", len(msgs), listed)
	}
	got, ok := e.GetThread(id)
	if !ok {
		t.Fatalf("GetThread(%s) 未命中", id)
	}
	if len(got.Messages) != len(msgs) {
		t.Fatalf("GetThread 应载入盘上 %d 条消息，实际 %d 条（历史静默消失）", len(msgs), len(got.Messages))
	}
	for i := range msgs {
		if msgFirstText(got.Messages[i]) != msgFirstText(msgs[i]) {
			t.Fatalf("第 %d 条消息错位：期望 %q 实际 %q", i, msgFirstText(msgs[i]), msgFirstText(got.Messages[i]))
		}
	}
	e.mu.Lock()
	persisted := e.persisted[id]
	e.mu.Unlock()
	if persisted != len(msgs) {
		t.Fatalf("已落盘计数应校正为 %d，实际 %d", len(msgs), persisted)
	}
	// 载入是只读：不得重写/截断已有行。
	disk, err := domain.LoadThreadMessages(dir, id)
	if err != nil {
		t.Fatalf("读回消息流失败: %v", err)
	}
	if len(disk) != len(msgs) {
		t.Fatalf("载入后盘上应仍是 %d 行，实际 %d 行", len(msgs), len(disk))
	}
	for i := range msgs {
		if msgFirstText(disk[i]) != msgFirstText(msgs[i]) {
			t.Fatalf("盘上第 %d 行被改写：期望 %q 实际 %q", i, msgFirstText(msgs[i]), msgFirstText(disk[i]))
		}
	}
}

// 承接上面现场：重启后在这个「盘上 N 行、内存 0 条」的状态下再发一条消息，
// 盘上应恰好 N+1 行且老消息原序在前、新消息在末，内存与已落盘计数同为 N+1。
// （修复前内存只有 1 条、persisted 从 0 起算，后续追加与压缩窗口全部错位。）
func TestAppendAfterCountZeroRecoveryKeepsStreamOrder(t *testing.T) {
	dir := t.TempDir()
	msgs := countZeroStreamMsgs()
	id := seedCountZeroStream(t, dir, msgs)

	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	if err := e.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}

	const newText = "重启后的新消息"
	e.mu.Lock()
	h, ok := e.convLocked(id)
	if !ok {
		e.mu.Unlock()
		t.Fatalf("convLocked(%s) 未命中", id)
	}
	if !e.appendMessageLocked(h, domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: newText}}}) {
		e.mu.Unlock()
		t.Fatalf("追加被拒（不应归档不适）")
	}
	memLen, persisted := len(*h.msgs), e.persisted[id]
	e.mu.Unlock()
	if memLen != len(msgs)+1 {
		t.Fatalf("内存应有 %d 条，实际 %d 条", len(msgs)+1, memLen)
	}
	if persisted != len(msgs)+1 {
		t.Fatalf("已落盘计数应为 %d，实际 %d", len(msgs)+1, persisted)
	}

	disk, err := domain.LoadThreadMessages(dir, id)
	if err != nil {
		t.Fatalf("读回消息流失败: %v", err)
	}
	if len(disk) != len(msgs)+1 {
		t.Fatalf("盘上应恰好 %d 行，实际 %d 行", len(msgs)+1, len(disk))
	}
	for i := range msgs {
		if msgFirstText(disk[i]) != msgFirstText(msgs[i]) {
			t.Fatalf("新增后老消息错位：第 %d 行期望 %q 实际 %q", i, msgFirstText(msgs[i]), msgFirstText(disk[i]))
		}
	}
	if got := msgFirstText(disk[len(msgs)]); got != newText {
		t.Fatalf("末行应为新消息，实际 %q", got)
	}

	// 再重开一次：消息不减不多、顺序不变（锁住「此后每次加载都错位」）。
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重新 LoadThreads 失败: %v", err)
	}
	reloaded, ok := e2.GetThread(id)
	if !ok {
		t.Fatalf("重开后 GetThread(%s) 未命中", id)
	}
	if len(reloaded.Messages) != len(msgs)+1 || msgFirstText(reloaded.Messages[len(msgs)]) != newText {
		t.Fatalf("重开后应为 %d 条且末条为新消息，实际 %+v", len(msgs)+1, reloaded.Messages)
	}
}

// rawThreadBigRow 读 tree.db 里 thread_big 桶该 id 的原始字节：唯一能证明大字段行没被覆盖的真相。
// 调用前必须先关掉引擎的状态库句柄（bbolt 独占 flock，同一文件开不了第二个句柄）。
func rawThreadBigRow(t *testing.T, dir, id string) []byte {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(dir, "tree.db"), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	defer db.Close()
	var raw []byte
	if err := db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte("thread_big"))
		if b == nil {
			return nil
		}
		if v := b.Get([]byte(id)); v != nil {
			raw = append([]byte(nil), v...)
		}
		return nil
	}); err != nil {
		t.Fatalf("读 thread_big 原始行失败: %v", err)
	}
	return raw
}

// putRawThreadBigRow 把 thread_big 该 id 的行写成给定原始字节（造损坏行用）。
func putRawThreadBigRow(t *testing.T, dir, id string, raw []byte) {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(dir, "tree.db"), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	defer db.Close()
	if err := db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte("thread_big"))
		if err != nil {
			return err
		}
		return b.Put([]byte(id), raw)
	}); err != nil {
		t.Fatalf("写 thread_big 原始行失败: %v", err)
	}
}

// 大字段懒载入读盘失败时必须按失败处理（不置 bigLoaded）：此刻内存里 Summary/Diff/Draft 还是零值，
// 一旦认定已载入，随后任何一次 save 都会经 dirtyBig/flushStateLocked 把零值写回 thread_big，
// 把盘上的大字段永久清零。修复前本用例必挂：SetDraft 静默回 nil，并把该行覆盖成全零值 JSON。
func TestBigLoadFailureDoesNotZeroThreadBigRow(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "主", []domain.Workspace{{Path: dir}})
	if err := e1.SetDraft(th.ID, `{"type":"doc"}`); err != nil {
		t.Fatalf("建草稿失败: %v", err)
	}
	if err := e1.Sync(); err != nil {
		t.Fatalf("Sync 失败: %v", err)
	}
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	// 截断的 JSON：LoadBig 的 json.Unmarshal 必然报错，模拟行损坏/读事务瞬时失败。
	corrupt := []byte(`{"Summary":"盘上摘要","Diff":[1,2`)
	putRawThreadBigRow(t, dir, th.ID, corrupt)

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	err := e2.SetDraft(th.ID, `{"type":"doc","content":[{"type":"paragraph"}]}`)
	if err == nil {
		t.Fatal("大字段读失败时 SetDraft 必须显式报错，实际回 nil（零值会被当真相落盘）")
	}
	if errors.Is(err, apicontract.ErrNotFound) {
		t.Fatalf("大字段读失败不得伪装成「Thread 不存在」(404): %v", err)
	}
	if serr := e2.Sync(); serr != nil {
		t.Fatalf("Sync 失败: %v", serr)
	}
	if cerr := e2.CloseStateStore(); cerr != nil {
		t.Fatalf("关状态库失败: %v", cerr)
	}
	if got := rawThreadBigRow(t, dir, th.ID); !bytes.Equal(got, corrupt) {
		t.Fatalf("读失败后 thread_big 行被改写：期望原样 %q，实际 %q", corrupt, got)
	}
}

// 正常可读时行为不变：大字段能懒载入，随后 save 仍把改动写进 thread_big，且不伤原有 Summary/Diff。
func TestBigLoadHappyPathStillPersistsDraft(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "主", []domain.Workspace{{Path: dir}})
	// 直接播一行带 Summary/Diff 的大字段，模拟盘上已有历史摘要的会话。
	if err := e1.StateStore().Apply(domain.StateDelta{Big: map[string]domain.ThreadBig{
		th.ID: {Summary: "盘上摘要", Diff: []byte("盘上改档")},
	}}); err != nil {
		t.Fatalf("播大字段行失败: %v", err)
	}
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	const draft = `{"type":"doc"}`
	if err := e2.SetDraft(th.ID, draft); err != nil {
		t.Fatalf("正常可读时 SetDraft 不应失败: %v", err)
	}
	got, err := e2.StateStore().LoadBig(th.ID)
	if err != nil {
		t.Fatalf("读回大字段失败: %v", err)
	}
	if got.Summary != "盘上摘要" || string(got.Diff) != "盘上改档" {
		t.Fatalf("正常 save 不应清零已有大字段，实际 %+v", got)
	}
	if got.Draft != draft {
		t.Fatalf("草稿应已写入，实际 %q", got.Draft)
	}
}

// 读失败后保持「未载入」的重试语义：状态库恢复可读后，下一次访问必须重新载入成功，
// 且此前的失败不得在盘上留下零值；同时不得因重试把日志刷成灾。
func TestBigLoadRetriesAfterStoreBecomesReadable(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "主", []domain.Workspace{{Path: dir}})
	if err := e1.SetDraft(th.ID, `{"type":"doc"}`); err != nil {
		t.Fatalf("建草稿失败: %v", err)
	}
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	putRawThreadBigRow(t, dir, th.ID, []byte(`{"Summary":"半截
`))

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	if err := e2.SetDraft(th.ID, `{"type":"doc","content":[{"type":"paragraph"}]}`); err == nil {
		t.Fatal("坏行未修时 SetDraft 必须报错，实际 success")
	}
	// 把行修好，等价于 DB 恢复可读（同一处于打开状态的共享句柄写入）。
	if err := e2.StateStore().Apply(domain.StateDelta{Big: map[string]domain.ThreadBig{
		th.ID: {Summary: "恢复后的摘要", Diff: []byte("恢复后的改档")},
	}}); err != nil {
		t.Fatalf("修复大字段行失败: %v", err)
	}
	const draft = `{"type":"doc"}`
	if err := e2.SetDraft(th.ID, draft); err != nil {
		t.Fatalf("状态库恢复可读后 SetDraft 应重试载入并成功，实际 %v", err)
	}
	got, err := e2.StateStore().LoadBig(th.ID)
	if err != nil {
		t.Fatalf("读回大字段失败: %v", err)
	}
	if got.Summary != "恢复后的摘要" || string(got.Diff) != "恢复后的改档" {
		t.Fatalf("重试载入应守住修复后的大字段，实际 %+v", got)
	}
	if got.Draft != draft {
		t.Fatalf("草稿应写入，实际 %q", got.Draft)
	}
}

// 消息流追加失败（thread.jsonl 打不开）时状态库轻头仍必须标脏落盘：
// 失败路径曾直接 return 跳过 markDirty，本次 save 的 Status/Rev 只留在内存，而调用方已把带
// 新 rev 的事件 Publish 出去（客户端 rev 大于盘上 rev，违反 bumpRevSaveLocked 的不变量），
// 重启即双回退。同时轻头 MessageCount 必须是盘上真实行数（0），不得写成内存超前的条数。
func TestPersistTailFailureStillPersistsLightHeader(t *testing.T) {
	dir := t.TempDir()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "追加失败", []domain.Workspace{{Path: dir}})

	// 把消息流占成同名目录：AppendThreadMessages 的 open 必然 EISDIR。
	// 不用 chmod（root 下无效），也不依赖权限位。
	msgPath := filepath.Join(dir, th.ID, "thread.jsonl")
	if err := os.Remove(msgPath); err != nil {
		t.Fatalf("删空消息流失败: %v", err)
	}
	if err := os.Mkdir(msgPath, 0o700); err != nil {
		t.Fatalf("造消息流占位目录失败: %v", err)
	}

	const newText = "追加失败时的消息"
	e.mu.Lock()
	h, ok := e.convLocked(th.ID)
	if !ok {
		e.mu.Unlock()
		t.Fatalf("convLocked(%s) 未命中", th.ID)
	}
	appended := e.appendMessageLocked(h, domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: newText}}})
	memLen, persisted := len(*h.msgs), e.persisted[th.ID]
	e.mu.Unlock()
	if !appended {
		t.Fatal("追加被拒（非归档状态不应发生）")
	}
	if memLen != 1 {
		t.Fatalf("内存应有 1 条消息，实际 %d 条", memLen)
	}
	if persisted != 0 {
		t.Fatalf("追加失败不得推进已落盘计数（下次 save 要重发这批），实际 %d", persisted)
	}

	// 带 rev/status 变更的持久发布点：setStatus 就是「同一把锁内 bump rev → 落盘 → 发事件」路径。
	base, rev := e.setStatus(th.ID, domain.StatusSucceeded)
	if rev != base+1 || rev <= th.Rev {
		t.Fatalf("setStatus 应推进 rev：base=%d rev=%d 建 Thread 时 rev=%d", base, rev, th.Rev)
	}
	threads, _, err := e.StateStore().LoadAllMeta()
	if err != nil {
		t.Fatalf("读状态库失败: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("状态库应有 1 行，实际 %+v", threads)
	}
	got := threads[0]
	if got.Rev != rev {
		t.Fatalf("消息流追加失败时轻头 rev 仍必须落盘为新值 %d（事件已带该 rev 发出），实际 %d", rev, got.Rev)
	}
	if got.Status != domain.StatusSucceeded {
		t.Fatalf("消息流追加失败时轻头 Status 仍必须落盘为 %s，实际 %s", domain.StatusSucceeded, got.Status)
	}
	if got.MessageCount != 0 {
		t.Fatalf("轻头计数必须是盘上真实行数 0，不得写成内存超前的 %d（重启按计数取历史会缺行）", got.MessageCount)
	}

	// 重试链路完好：路径修好后再 save 一次，待发的消息补齐、计数跟上、rev 不再跳。
	if err := os.Remove(msgPath); err != nil {
		t.Fatalf("移除占位目录失败: %v", err)
	}
	e.mu.Lock()
	e.saveThreadLocked(e.threads[th.ID])
	persisted = e.persisted[th.ID]
	e.mu.Unlock()
	if persisted != 1 {
		t.Fatalf("重试成功后已落盘计数应为 1，实际 %d", persisted)
	}
	disk, derr := domain.LoadThreadMessages(dir, th.ID)
	if derr != nil {
		t.Fatalf("读回消息流失败: %v", derr)
	}
	if len(disk) != 1 || msgFirstText(disk[0]) != newText {
		t.Fatalf("重试后盘上应恰好 1 条且为待发消息，实际 %+v", disk)
	}
	if threads, _, err = e.StateStore().LoadAllMeta(); err != nil {
		t.Fatalf("读状态库失败: %v", err)
	}
	got = threads[0]
	if got.MessageCount != 1 {
		t.Fatalf("重试成功后轻头计数应为 1，实际 %d", got.MessageCount)
	}
	if got.Rev != rev {
		t.Fatalf("补发消息这类 save 不得再动 rev：期望 %d，实际 %d", rev, got.Rev)
	}
}

// 零消息新 Thread 建空消息流失败（EnsureThreadFile 出错）时，该 Thread 仍必须进状态库：
// 失败路径曾跳过 markDirty，于是它连行都留不下，重启即整条静默消失。
func TestEnsureThreadFileFailureStillPersistsThreadRow(t *testing.T) {
	dir := t.TempDir()
	// 占住 th_1 的落盘目录名：CreateThread 分到 th_1 后 EnsureThreadFile 的 MkdirAll 必然失败。
	if err := os.WriteFile(filepath.Join(dir, "th_1"), []byte("占位"), 0o600); err != nil {
		t.Fatalf("造目录占位文件失败: %v", err)
	}
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "建空失败", []domain.Workspace{{Path: dir}})
	if th.ID != "th_1" {
		t.Fatalf("新 Thread 应为 th_1，实际 %s", th.ID)
	}
	threads, _, err := e.StateStore().LoadAllMeta()
	if err != nil {
		t.Fatalf("读状态库失败: %v", err)
	}
	if len(threads) != 1 || threads[0].ID != th.ID {
		t.Fatalf("建空消息流失败时该零消息 Thread 仍必须落状态库行，实际 %+v", threads)
	}
	if threads[0].Status != domain.StatusPending || threads[0].Rev != th.Rev {
		t.Fatalf("轻头应已记状态/版本，实际 %+v", threads[0])
	}
	if threads[0].MessageCount != 0 {
		t.Fatalf("零消息 Thread 计数应为 0，实际 %d", threads[0].MessageCount)
	}
	// 重开引擎：线程仍必须在（修复前该行不存在，整条消失）。
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	if _, ok := e2.GetThreadMeta(th.ID); !ok {
		t.Fatalf("重开后零消息 Thread %s 必须仍在（修复前整条消失）", th.ID)
	}
}
