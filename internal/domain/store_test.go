package domain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// applyState 打开状态库提交一批 delta 后关句柄：造数据统一走 StateStore 口径。
func applyState(t *testing.T, dir string, d StateDelta) {
	t.Helper()
	s, err := OpenStateStore(dir)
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

// loadAllMeta 打开状态库读全部轻头行后关句柄（回放口径）。
func loadAllMeta(t *testing.T, dir string) ([]Thread, []SubThread) {
	t.Helper()
	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	defer func() { _ = s.Close() }()
	threads, subs, err := s.LoadAllMeta()
	if err != nil {
		t.Fatalf("LoadAllMeta 失败: %v", err)
	}
	return threads, subs
}

// loadBig 打开状态库读单个线程的大字段行后关句柄。
func loadBig(t *testing.T, dir, id string) ThreadBig {
	t.Helper()
	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	defer func() { _ = s.Close() }()
	big, err := s.LoadBig(id)
	if err != nil {
		t.Fatalf("LoadBig %s 失败: %v", id, err)
	}
	return big
}

// saveThreadState 只写 Thread 的轻头与大字段（不碰消息流）。
func saveThreadState(t *testing.T, dir string, th Thread) {
	t.Helper()
	applyState(t, dir, StateDelta{Threads: []Thread{th}, Big: map[string]ThreadBig{th.ID: BigOfThread(th)}})
}

func saveSubState(t *testing.T, dir string, s SubThread) {
	t.Helper()
	applyState(t, dir, StateDelta{SubThreads: []SubThread{s}, Big: map[string]ThreadBig{s.ID: BigOfSubThread(s)}})
}

// saveFull 保存辅助：状态库轻头/大字段 + 全量消息一次落盘。
func saveFull(t *testing.T, dir string, th Thread) {
	t.Helper()
	saveThreadState(t, dir, th)
	if err := AppendThreadMessages(dir, th.ID, th.Messages); err != nil {
		t.Fatalf("AppendThreadMessages %s 失败: %v", th.ID, err)
	}
}

func saveSubFull(t *testing.T, dir string, s SubThread) {
	t.Helper()
	saveSubState(t, dir, s)
	if err := AppendThreadMessages(dir, s.ID, s.Messages); err != nil {
		t.Fatalf("AppendThreadMessages %s 失败: %v", s.ID, err)
	}
}

// 落盘→回放 round-trip：字段全量（轻头 + thread_big）+ 按 th_N 数字序（非字典序）。
func TestSaveLoadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	wdir := filepath.Join(t.TempDir(), "w")
	mkThread := func(id string) Thread {
		return Thread{
			ID: id, BranchID: "b1",
			Kind: KindWorker, Title: "t-" + id, Status: StatusSucceeded,
			Messages:     []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "hi"}}}},
			MessageCount: 1,
			PendingSteer: []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "queued-" + id}}, At: "2026-01-01T00:00:00Z"}},
			Summary:      "sum-" + id,
			Diff:         []byte(`{"call_id":"c"}`),
			Verdict:      "approve",
			Workspaces:   []Workspace{{Path: wdir, Repo: "r", Scope: []string{"a"}}},
		}
	}
	for _, id := range []string{"th_10", "th_2", "th_9"} {
		saveFull(t, dir, mkThread(id))
	}
	// 再落一个 SubThread th_11，挂到 th_2 下，验证 Children 保留合法边。
	sub := SubThread{
		ID: "th_11", ParentThreadID: "th_2", BranchID: "b1",
		Kind: KindWorker, Title: "sub-11", Status: StatusSucceeded,
		Messages:     []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "hi"}}}},
		MessageCount: 1,
		PendingSteer: []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "queued-sub"}}, At: "2026-01-01T00:00:00Z"}},
	}
	saveSubFull(t, dir, sub)
	th2 := mkThread("th_2")
	th2.Messages = nil // 二写只改元数据（Children 变更不碰消息流）。
	th2.Children = []string{"th_11", "th_11", "th_2", "th_999"}
	saveThreadState(t, dir, th2)

	threads, subs := loadAllMeta(t, dir)
	if len(threads) != 3 || threads[0].ID != "th_2" || threads[1].ID != "th_9" || threads[2].ID != "th_10" {
		t.Fatalf("数字序错误: %+v", threads)
	}
	if len(subs) != 1 || subs[0].ID != "th_11" {
		t.Fatalf("SubThread回放缺损: %+v", subs)
	}
	b := threads[0]
	if b.Title != "t-th_2" || b.Verdict != "approve" ||
		len(b.Messages) != 0 || b.MessageCount != 1 ||
		len(b.Workspaces) != 1 || b.Workspaces[0].Path != wdir {
		t.Fatalf("轻头字段回放缺损: %+v", b)
	}
	if len(b.Children) != 1 || b.Children[0] != "th_11" {
		t.Fatalf("Children 应去重+剪自环+dangling 只剩 th_11: %+v", b.Children)
	}
	if b.PendingSteer != nil || b.PendingSteerCount != 1 {
		t.Fatalf("轻头行只留计数、不载入队列明细: count=%d %+v", b.PendingSteerCount, b.PendingSteer)
	}
	big2 := loadBig(t, dir, "th_2")
	if big2.Summary != "sum-th_2" || string(big2.Diff) != `{"call_id":"c"}` {
		t.Fatalf("thread_big 大字段回放缺损: %+v", big2)
	}
	if len(big2.PendingSteer) != 1 || big2.PendingSteer[0].Blocks[0].Text != "queued-th_2" || big2.PendingSteer[0].At != "2026-01-01T00:00:00Z" {
		t.Fatalf("PendingSteer 落盘往返缺损: %+v", big2.PendingSteer)
	}
	if MaxThreadNum(threads, subs) != 11 {
		t.Fatalf("MaxThreadNum 应为 11")
	}
	if subs[0].ParentThreadID != "th_2" || subs[0].Title != "sub-11" {
		t.Fatalf("SubThread字段回放缺损: %+v", subs[0])
	}
	subBig := loadBig(t, dir, "th_11")
	if len(subBig.PendingSteer) != 1 || subBig.PendingSteer[0].Blocks[0].Text != "queued-sub" || subBig.PendingSteer[0].At != "2026-01-01T00:00:00Z" {
		t.Fatalf("SubThread PendingSteer 落盘往返缺损: %+v", subBig.PendingSteer)
	}
	// 消息流仍是一行一条 Message 的文件布局。
	sraw, err := os.ReadFile(filepath.Join(dir, "th_2", "thread.jsonl"))
	if err != nil {
		t.Fatalf("thread.jsonl 应存在: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(sraw), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("1 条消息应为 1 行，实际 %d", len(lines))
	}
	var msg Message
	if err := json.Unmarshal([]byte(lines[0]), &msg); err != nil || msg.Role != "user" {
		t.Fatalf("行须为 Message: %v %v", msg, err)
	}
}

// 追加语义：轻头重写不碰消息，多次追加只在尾部增长。
func TestAppendOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	th := Thread{ID: "th_1", BranchID: "b1", Title: "a"}
	saveFull(t, dir, th)
	// 轻头二写（改标题）后消息流行数不变。
	th.Title = "b"
	saveThreadState(t, dir, th)
	msgs, err := readThreadMessages(filepath.Join(dir, "th_1"), "th_1")
	if err != nil || len(msgs) != 0 {
		t.Fatalf("空消息流应为 0 行: %+v %v", msgs, err)
	}
	// 两次追加各 1 条 → 2 行。
	for _, text := range []string{"one", "two"} {
		if err := AppendThreadMessages(dir, "th_1", []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: text}}}}); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err = readThreadMessages(filepath.Join(dir, "th_1"), "th_1")
	if err != nil || len(msgs) != 2 || msgs[0].Blocks[0].Text != "one" || msgs[1].Blocks[0].Text != "two" {
		t.Fatalf("追加应保序增长: %+v %v", msgs, err)
	}
	// 空批次 no-op。
	if err := AppendThreadMessages(dir, "th_1", nil); err != nil {
		t.Fatalf("空追加应为 nil: %v", err)
	}
}

// 坏消息行只跳过该行、同 Thread 其余消息保留；空库（无行）返回空不报错。
func TestLoadSkipsCorrupt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	saveThreadState(t, dir, Thread{ID: "th_7", BranchID: "b1", Title: "half"})
	td := filepath.Join(dir, "th_7")
	if err := os.MkdirAll(td, 0o700); err != nil {
		t.Fatal(err)
	}
	good, _ := json.Marshal(Message{Role: "user", Blocks: []Block{{Kind: "text", Text: "ok"}}})
	if err := os.WriteFile(filepath.Join(td, "thread.jsonl"), []byte("{boom\n"+string(good)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	msgs, err := LoadThreadMessages(dir, "th_7")
	if err != nil {
		t.Fatalf("坏消息行不应导致整体失败: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Role != "user" || msgs[0].Blocks[0].Text != "ok" {
		t.Fatalf("坏行应跳过、好消息保留: %+v", msgs)
	}
	emptyDir := filepath.Join(t.TempDir(), "threads")
	threads, subs := loadAllMeta(t, emptyDir)
	if len(threads) != 0 || len(subs) != 0 {
		t.Fatalf("空库应返回空，实际 %+v %+v", threads, subs)
	}
}

// 目录 0700、文件 0600：组/他位必须全零（umask 再宽也得守住）。
// Windows 无 Unix 权限位，整测跳过（功能由其它单测覆盖）。
func TestStorePerms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 无 Unix 权限位，权限口径不适用")
	}
	dir := filepath.Join(t.TempDir(), "threads")
	one := []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "hi"}}}}
	saveFull(t, dir, Thread{ID: "th_1", BranchID: "b1", Messages: one})
	saveSubFull(t, dir, SubThread{ID: "th_2", ParentThreadID: "th_1", BranchID: "b1", Messages: one})
	if fi, err := os.Stat(dir); err != nil {
		t.Fatalf("状态根目录应存在: %v", err)
	} else if fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("目录组/他位须为零: %v", fi.Mode())
	}
	for _, p := range []string{
		filepath.Join(dir, stateDBName),
		filepath.Join(dir, "th_1"),
		filepath.Join(dir, "th_2"),
		filepath.Join(dir, "th_1", "thread.jsonl"),
		filepath.Join(dir, "th_2", "thread.jsonl"),
	} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm&0o077 != 0 {
			t.Fatalf("组/他位须为零，实际 %o %s", perm, p)
		}
		if !fi.IsDir() {
			if perm := fi.Mode().Perm(); perm&0o600 != 0o600 {
				t.Fatalf("文件须含 0600，实际 %o %s", perm, p)
			}
		}
	}
}

func TestThreadNum(t *testing.T) {
	for id, want := range map[string]int{"th_1": 1, "th_007": 7, "th_0": 0} {
		if n, ok := ThreadNum(id); !ok || n != want {
			t.Fatalf("%s 应解析为 %d，实际 %d,%v", id, want, n, ok)
		}
	}
	oldBad := string([]byte{'b', 'r', '_'}) + "1"
	for _, id := range []string{"", "root", "th_", "th_x", "th_-1", "th_1x", "TH_1", oldBad, "nope"} {
		if n, ok := ThreadNum(id); ok {
			t.Fatalf("%s 应解析失败，实际 %d", id, n)
		}
	}
	if MaxThreadNum(nil, nil) != -1 || MaxThreadNum([]Thread{{ID: "root"}}, nil) != -1 {
		t.Fatal("无有效 th_N 时应为 -1")
	}
	if MaxThreadNum([]Thread{{ID: "th_3"}}, []SubThread{{ID: "th_9"}}) != 9 {
		t.Fatal("Thread 与 SubThread 应共用单 th_ 序列取最大")
	}
}

// TestDeleteThreadDir 删盘目录：删后目录没了；幂等（再删 nil）；
// 归档 Thread 目录留盘且状态可读（库内行由 engine 的 delta 删）。
func TestDeleteThreadDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	one := []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "hi"}}}}
	saveFull(t, dir, Thread{ID: "th_1", BranchID: "b1", Title: "a", Messages: one})
	saveFull(t, dir, Thread{ID: "th_2", BranchID: "b1", Title: "b", Status: StatusArchived, Messages: one})
	if err := DeleteThreadDir(dir, "th_1"); err != nil {
		t.Fatalf("删盘失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "th_1")); !os.IsNotExist(err) {
		t.Fatalf("th_1 目录应没了: %v", err)
	}
	if err := DeleteThreadDir(dir, "th_1"); err != nil {
		t.Fatalf("重复删应幂等 nil: %v", err)
	}
	for _, id := range []string{"", "a/b", string([]byte{'b', 'r', '_'}) + "1"} {
		if err := DeleteThreadDir(dir, id); err == nil {
			t.Fatalf("非法 ID %q 应报错", id)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "th_2", "thread.jsonl")); err != nil {
		t.Fatalf("归档 Thread 目录应留盘: %v", err)
	}
	// 删盘只删目录不碰库内行；行由 engine 一并提交 DeleteThreads。
	applyState(t, dir, StateDelta{DeleteThreads: []string{"th_1"}})
	threads, _ := loadAllMeta(t, dir)
	if len(threads) != 1 || threads[0].ID != "th_2" || threads[0].Status != StatusArchived {
		t.Fatalf("归档Thread应留盘且状态回放: %+v", threads)
	}
}

func TestThreadsDir(t *testing.T) {
	d := ThreadsDir()
	if !strings.HasSuffix(d, filepath.Join("tree", "threads")) {
		t.Fatalf("落盘目录应为 threads：%s", d)
	}
	oldFrag := string([]byte{'s', 'e', 's', 's', 'i', 'o', 'n', 's'})
	if strings.Contains(d, oldFrag) {
		t.Fatalf("落盘目录不应再含旧字样：%s", d)
	}
}

// TestThinkingEffortMetaRoundTrip 守 ThinkingEffort 落盘往返（主/子），
// 以及旧轻头行缺该键时按零值（空）解码。
func TestThinkingEffortMetaRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	saveFull(t, dir, Thread{ID: "th_1", Kind: KindWorker, Title: "t", Status: StatusSucceeded, ThinkingEffort: "high"})
	saveSubFull(t, dir, SubThread{ID: "th_2", ParentThreadID: "th_1", Kind: KindWorker, Title: "s", Status: StatusSucceeded, ThinkingEffort: "low"})
	// 手写一份无 ThinkingEffort 键的轻头行：缺键即零值。
	seedRawBucketRow(t, dir, bucketThreads, "th_3", []byte(`{"ID":"th_3","Kind":"worker","Title":"old","Status":"succeeded"}`))
	threads, subs := loadAllMeta(t, dir)
	if len(threads) != 2 || threads[0].ThinkingEffort != "high" || threads[1].ThinkingEffort != "" {
		t.Fatalf("Thread 强度往返/缺键零值错误: %+v", threads)
	}
	if len(subs) != 1 || subs[0].ThinkingEffort != "low" {
		t.Fatalf("SubThread 强度往返错误: %+v", subs)
	}
}

func TestValidThreadID(t *testing.T) {
	if err := validThreadID("th_1"); err != nil {
		t.Fatalf("th_1 应合法: %v", err)
	}
	for _, id := range []string{"", "a/b", "th_../x", string([]byte{'b', 'r', '_'}) + "1"} {
		if err := validThreadID(id); err == nil {
			t.Fatalf("非法 ID %q 应报错", id)
		}
	}
}
