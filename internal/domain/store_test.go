package domain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// 保存辅助：meta + 全量消息一次落盘（新Thread初始化口径）。
func saveFull(t *testing.T, dir string, th Thread) {
	t.Helper()
	if err := SaveThreadMeta(dir, th); err != nil {
		t.Fatalf("SaveThreadMeta %s 失败: %v", th.ID, err)
	}
	if err := AppendThreadMessages(dir, th.ID, th.Messages); err != nil {
		t.Fatalf("AppendThreadMessages %s 失败: %v", th.ID, err)
	}
}

func saveSubFull(t *testing.T, dir string, s SubThread) {
	t.Helper()
	if err := SaveSubThreadMeta(dir, s); err != nil {
		t.Fatalf("SaveSubThreadMeta %s 失败: %v", s.ID, err)
	}
	if err := AppendThreadMessages(dir, s.ID, s.Messages); err != nil {
		t.Fatalf("AppendThreadMessages %s 失败: %v", s.ID, err)
	}
}

// Save→LoadAll round-trip：字段全量 + 按 th_N 数字序（非字典序）。
func TestSaveLoadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	wdir := filepath.Join(t.TempDir(), "w")
	mkThread := func(id string) Thread {
		return Thread{
			ID: id, BranchID: "b1", Children: []string{"th_9"},
			Kind: KindWorker, Title: "t-" + id, Status: StatusSucceeded,
			Messages:     []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "hi"}}}},
			PendingSteer: []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "queued-" + id}}, At: "2026-01-01T00:00:00Z"}},
			Summary:      "sum-" + id,
			Diff:         []byte(`{"call_id":"c"}`),
			Verdict:      "approve",
			Workspaces:   []Workspace{{Path: wdir, Repo: "r", Scope: []string{"a"}}},
		}
	}
	for _, id := range []string{"th_10", "th_2", "th_9"} {
		th := mkThread(id)
		// th_9 自环脏边：LoadAll 应剪掉（th_9 指向自身，不在 SubThread 存在集里）。
		// 为让 th_2 保留一条合法边，先落一个 th_9 SubThread。
		if id == "th_9" {
			th.Children = nil
		}
		if id == "th_2" {
			th.Children = nil
		}
		saveFull(t, dir, th)
	}
	// 再落一个 SubThread th_11，挂到 th_2 下，验证 Children 保留合法边。
	sub := SubThread{
		ID: "th_11", ParentThreadID: "th_2", BranchID: "b1",
		Kind: KindWorker, Title: "sub-11", Status: StatusSucceeded,
		Messages:     []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "hi"}}}},
		PendingSteer: []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "queued-sub"}}, At: "2026-01-01T00:00:00Z"}},
	}
	saveSubFull(t, dir, sub)
	th2 := mkThread("th_2")
	th2.Children = []string{"th_11", "th_11", "th_2", "th_999"}
	// 二写只改元数据（Children 变更不碰消息流）。
	if err := SaveThreadMeta(dir, th2); err != nil {
		t.Fatalf("SaveThreadMeta th_2 二写失败: %v", err)
	}
	threads, subs, err := LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll 失败: %v", err)
	}
	if len(threads) != 3 || threads[0].ID != "th_2" || threads[1].ID != "th_9" || threads[2].ID != "th_10" {
		t.Fatalf("数字序错误: %+v", threads)
	}
	if len(subs) != 1 || subs[0].ID != "th_11" {
		t.Fatalf("SubThread回放缺损: %+v", subs)
	}
	b := threads[0]
	if b.Title != "t-th_2" || b.Summary != "sum-th_2" || b.Verdict != "approve" ||
		len(b.Messages) != 1 || string(b.Diff) != `{"call_id":"c"}` ||
		len(b.Workspaces) != 1 || b.Workspaces[0].Path != wdir {
		t.Fatalf("字段回放缺损: %+v", b)
	}
	if len(b.Children) != 1 || b.Children[0] != "th_11" {
		t.Fatalf("Children 应去重+剪自环+dangling 只剩 th_11: %+v", b.Children)
	}
	if len(b.PendingSteer) != 1 || b.PendingSteer[0].Blocks[0].Text != "queued-th_2" || b.PendingSteer[0].At != "2026-01-01T00:00:00Z" {
		t.Fatalf("PendingSteer meta 往返缺损: %+v", b.PendingSteer)
	}
	if len(subs[0].PendingSteer) != 1 || subs[0].PendingSteer[0].Blocks[0].Text != "queued-sub" || subs[0].PendingSteer[0].At != "2026-01-01T00:00:00Z" {
		t.Fatalf("SubThread PendingSteer meta 往返缺损: %+v", subs[0].PendingSteer)
	}
	if MaxThreadNum(threads, subs) != 11 {
		t.Fatalf("MaxThreadNum 应为 11")
	}
	if subs[0].ParentThreadID != "th_2" || subs[0].Title != "sub-11" {
		t.Fatalf("SubThread字段回放缺损: %+v", subs[0])
	}
	// 目录布局：th_2/ 下 meta.json + thread.jsonl。
	mraw, err := os.ReadFile(filepath.Join(dir, "th_2", "meta.json"))
	if err != nil {
		t.Fatalf("meta.json 应存在: %v", err)
	}
	var head map[string]any
	if err := json.Unmarshal(mraw, &head); err != nil {
		t.Fatalf("meta.json 须为合法 JSON: %v", err)
	}
	if head["ID"] != "th_2" || head["Title"] != "t-th_2" {
		t.Fatalf("meta.json 须为 Thread 头: %v", head)
	}
	if _, hasMsgs := head["Messages"]; hasMsgs {
		t.Fatalf("meta.json 不应含 Messages: %v", head)
	}
	if _, hasOld := head["Parent"+"ID"]; hasOld {
		t.Fatalf("meta.json 不应含旧键: %v", head)
	}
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

// 追加语义：meta 重写不碰消息，多次追加只在尾部增长。
func TestAppendOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	th := Thread{ID: "th_1", BranchID: "b1", Title: "a"}
	saveFull(t, dir, th)
	// meta 二写（改标题）后消息流行数不变。
	th.Title = "b"
	if err := SaveThreadMeta(dir, th); err != nil {
		t.Fatal(err)
	}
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

// 坏目录整目录跳过、坏消息行只跳过该行；不存在的目录返回空不报错。
// 旧扁平文件不读不迁。
func TestLoadSkipsCorrupt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// 旧扁平文件（目录而非 th_ 目录）：一律忽略。
	if err := os.WriteFile(filepath.Join(dir, "th_1.jsonl"), []byte("{\"Title\":\"old\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 坏 meta 目录：ID 非法。
	badDir := filepath.Join(dir, "th_bad")
	if err := os.MkdirAll(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "meta.json"), []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 半坏目录：meta 合法 + 一行坏消息 + 一行好消息 → Thread保留，好消息保留。
	goodDir := filepath.Join(dir, "th_7")
	if err := os.MkdirAll(goodDir, 0o700); err != nil {
		t.Fatal(err)
	}
	head, _ := json.Marshal(headerOfThread(Thread{ID: "th_7", BranchID: "b1", Title: "half"}))
	good, _ := json.Marshal(Message{Role: "user", Blocks: []Block{{Kind: "text", Text: "ok"}}})
	if err := os.WriteFile(filepath.Join(goodDir, "meta.json"), append(head, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goodDir, "thread.jsonl"), []byte("{boom\n"+string(good)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 目录名与 meta ID 不符 → 跳过。
	mismatchDir := filepath.Join(dir, "th_8")
	if err := os.MkdirAll(mismatchDir, 0o700); err != nil {
		t.Fatal(err)
	}
	head8, _ := json.Marshal(headerOfThread(Thread{ID: "th_9", BranchID: "b1"}))
	if err := os.WriteFile(filepath.Join(mismatchDir, "meta.json"), append(head8, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	saveFull(t, dir, Thread{ID: "th_1", BranchID: "b1", Title: "ok"})
	threads, subs, err := LoadAll(dir)
	if err != nil {
		t.Fatalf("坏目录不应导致整体失败: %v", err)
	}
	if len(subs) != 0 {
		t.Fatalf("不应有SubThread: %+v", subs)
	}
	if len(threads) != 2 || threads[0].ID != "th_1" || threads[1].ID != "th_7" {
		t.Fatalf("应剩 th_1 + 半坏 th_7: %+v", threads)
	}
	if len(threads[1].Messages) != 1 || threads[1].Messages[0].Role != "user" {
		t.Fatalf("半坏目录的好消息行应保留: %+v", threads[1].Messages)
	}
	threads2, subs2, err := LoadAll(filepath.Join(dir, "no-such-dir"))
	if err != nil || len(threads2) != 0 || len(subs2) != 0 {
		t.Fatalf("不存在目录应返回空nil，实际 %+v %+v, %v", threads2, subs2, err)
	}
}

// 目录 0700、文件 0600：组/他位必须全零（umask 再宽也得守住）。
// Windows 无 Unix 权限位，整测跳过（功能由其它单测覆盖）。
func TestStorePerms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 无 Unix 权限位，权限口径不适用")
	}
	dir := filepath.Join(t.TempDir(), "threads")
	saveFull(t, dir, Thread{ID: "th_1", BranchID: "b1"})
	saveSubFull(t, dir, SubThread{ID: "th_2", ParentThreadID: "th_1", BranchID: "b1"})
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("目录组/他位须为零: %v %v", fi.Mode(), err)
	}
	for _, p := range []string{
		filepath.Join(dir, "th_1"),
		filepath.Join(dir, "th_2"),
		filepath.Join(dir, "th_1", "meta.json"),
		filepath.Join(dir, "th_1", "thread.jsonl"),
		filepath.Join(dir, "th_2", "meta.json"),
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

// TestDeleteThreadDir 删盘目录：删后 LoadAll 见不到；幂等（再删 nil）；
// 归档 Thread 目录留盘且状态回放。
func TestDeleteThreadDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	saveFull(t, dir, Thread{ID: "th_1", BranchID: "b1", Title: "a"})
	saveFull(t, dir, Thread{ID: "th_2", BranchID: "b1", Title: "b", Status: StatusArchived})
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
	threads, _, err := LoadAll(dir)
	if err != nil {
		t.Fatal(err)
	}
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
// 以及 meta.json 缺该键时按零值（空）解码。
func TestThinkingEffortMetaRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	saveFull(t, dir, Thread{ID: "th_1", Kind: KindWorker, Title: "t", Status: StatusSucceeded, ThinkingEffort: "high"})
	saveSubFull(t, dir, SubThread{ID: "th_2", ParentThreadID: "th_1", Kind: KindWorker, Title: "s", Status: StatusSucceeded, ThinkingEffort: "low"})
	// 手写一份无 ThinkingEffort 键的 meta.json：缺键即零值。
	oldDir := filepath.Join(dir, "th_3")
	if err := os.MkdirAll(oldDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldMeta := `{"ID":"th_3","Kind":"worker","Title":"old","Status":"succeeded"}`
	if err := os.WriteFile(filepath.Join(oldDir, "meta.json"), []byte(oldMeta), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "thread.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	threads, subs, err := LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll 失败: %v", err)
	}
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
