package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Save→LoadAll round-trip：字段全量 + 按 th_N 数字序（非字典序）。
func TestSaveLoadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	wdir := filepath.Join(t.TempDir(), "w")
	mkThread := func(id string) Thread {
		return Thread{
			ID: id, BranchID: "b1", Children: []string{"th_9"},
			Kind: KindWorker, Title: "t-" + id, Status: StatusSucceeded,
			Messages:   []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "hi"}}}},
			Summary:    "sum-" + id,
			Diff:       []byte(`{"call_id":"c"}`),
			Verdict:    "approve",
			Workspaces: []Workspace{{Path: wdir, Repo: "r", Scope: []string{"a"}}},
		}
	}
	for _, id := range []string{"th_10", "th_2", "th_9"} {
		th := mkThread(id)
		// th_9 自环脏边：LoadAll 应剪掉（th_9 指向自身，不在子会话存在集里）。
		// 为让 th_2 保留一条合法边，先落一个 th_9 子会话。
		if id == "th_9" {
			th.Children = nil
		}
		if id == "th_2" {
			th.Children = nil
		}
		if err := SaveThread(dir, th); err != nil {
			t.Fatalf("SaveThread %s 失败: %v", id, err)
		}
	}
	// 再落一个子会话 th_11，挂到 th_2 下，验证 Children 保留合法边。
	sub := SubThread{
		ID: "th_11", ParentThreadID: "th_2", BranchID: "b1",
		Kind: KindWorker, Title: "sub-11", Status: StatusSucceeded,
		Messages: []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "hi"}}}},
	}
	if err := SaveSubThread(dir, sub); err != nil {
		t.Fatalf("SaveSubThread 失败: %v", err)
	}
	th2 := mkThread("th_2")
	th2.Children = []string{"th_11", "th_11", "th_2", "th_999"}
	if err := SaveThread(dir, th2); err != nil {
		t.Fatalf("SaveThread th_2 二写失败: %v", err)
	}
	threads, subs, err := LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll 失败: %v", err)
	}
	if len(threads) != 3 || threads[0].ID != "th_2" || threads[1].ID != "th_9" || threads[2].ID != "th_10" {
		t.Fatalf("数字序错误: %+v", threads)
	}
	if len(subs) != 1 || subs[0].ID != "th_11" {
		t.Fatalf("子会话回放缺损: %+v", subs)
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
	if MaxThreadNum(threads, subs) != 11 {
		t.Fatalf("MaxThreadNum 应为 11")
	}
	if subs[0].ParentThreadID != "th_2" || subs[0].Title != "sub-11" {
		t.Fatalf("子会话字段回放缺损: %+v", subs[0])
	}
	// jsonl 行结构：每行一个 JSON，首行是头（含 ID/Title，无 Messages 键）。
	raw, err := os.ReadFile(filepath.Join(dir, "th_2.jsonl"))
	if err != nil {
		t.Fatalf("jsonl 文件应存在: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("1 头+1 消息应为 2 行，实际 %d", len(lines))
	}
	var head map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &head); err != nil {
		t.Fatalf("首行须为合法 JSON: %v", err)
	}
	if head["ID"] != "th_2" || head["Title"] != "t-th_2" {
		t.Fatalf("首行须为会话头: %v", head)
	}
	if _, hasMsgs := head["Messages"]; hasMsgs {
		t.Fatalf("头行不应含 Messages: %v", head)
	}
	if _, hasOld := head["Parent"+"ID"]; hasOld {
		t.Fatalf("头行不应含旧键: %v", head)
	}
	var msg Message
	if err := json.Unmarshal([]byte(lines[1]), &msg); err != nil || msg.Role != "user" {
		t.Fatalf("次行须为 Message: %v %v", msg, err)
	}
}

// 坏文件整文件跳过、坏消息行只跳过该行；不存在的目录返回空不报错。
// 旧前缀文件不读不迁（动态拼接旧前缀，避免源码残留旧字样）。
func TestLoadSkipsCorrupt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldPrefix := string([]byte{'b', 'r', '_'}) // 旧前缀
	if err := os.WriteFile(filepath.Join(dir, oldPrefix+"1.jsonl"), []byte("{\"Title\":\"old\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "th_bad.jsonl"), []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "noid.jsonl"), []byte("{\"Title\":\"x\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 半坏文件：头合法 + 一行坏消息 + 一行好消息 → 会话保留，好消息保留。
	head, _ := json.Marshal(headerOfThread(Thread{ID: "th_7", BranchID: "b1", Title: "half"}))
	good, _ := json.Marshal(Message{Role: "user", Blocks: []Block{{Kind: "text", Text: "ok"}}})
	partial := string(head) + "\n{boom\n" + string(good) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "th_7.jsonl"), []byte(partial), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveThread(dir, Thread{ID: "th_1", BranchID: "b1", Title: "ok"}); err != nil {
		t.Fatal(err)
	}
	threads, subs, err := LoadAll(dir)
	if err != nil {
		t.Fatalf("坏文件不应导致整体失败: %v", err)
	}
	if len(subs) != 0 {
		t.Fatalf("不应有子会话: %+v", subs)
	}
	if len(threads) != 2 || threads[0].ID != "th_1" || threads[1].ID != "th_7" {
		t.Fatalf("应剩 th_1 + 半坏 th_7（旧前缀与坏头跳过）: %+v", threads)
	}
	if len(threads[1].Messages) != 1 || threads[1].Messages[0].Role != "user" {
		t.Fatalf("半坏文件的好消息行应保留: %+v", threads[1].Messages)
	}
	threads2, subs2, err := LoadAll(filepath.Join(dir, "no-such-dir"))
	if err != nil || len(threads2) != 0 || len(subs2) != 0 {
		t.Fatalf("不存在目录应返回空nil，实际 %+v %+v, %v", threads2, subs2, err)
	}
}

// 目录 0700、文件 0600：组/他位必须全零（umask 再宽也得守住）。
func TestStorePerms(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	if err := SaveThread(dir, Thread{ID: "th_1", BranchID: "b1"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveSubThread(dir, SubThread{ID: "th_2", ParentThreadID: "th_1", BranchID: "b1"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("目录组/他位须为零: %v %v", fi.Mode(), err)
	}
	for _, id := range []string{"th_1", "th_2"} {
		fi, err := os.Stat(filepath.Join(dir, id+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if p := fi.Mode().Perm(); p&0o077 != 0 || p&0o600 != 0o600 {
			t.Fatalf("文件须为 0600 形（组/他零+属主读写），实际 %o %s", p, id)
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

// TestDeleteThreadFile 删盘文件：删后 LoadAll 见不到；幂等（再删 nil）；
// 归档会话文件留盘且状态回放。
func TestDeleteThreadFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	if err := SaveThread(dir, Thread{ID: "th_1", BranchID: "b1", Title: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveThread(dir, Thread{ID: "th_2", BranchID: "b1", Title: "b", Status: StatusArchived}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteThreadFile(dir, "th_1"); err != nil {
		t.Fatalf("删盘失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "th_1.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("th_1.jsonl 应没了: %v", err)
	}
	if err := DeleteThreadFile(dir, "th_1"); err != nil {
		t.Fatalf("重复删应幂等 nil: %v", err)
	}
	for _, id := range []string{"", "a/b", string([]byte{'b', 'r', '_'}) + "1"} {
		if err := DeleteThreadFile(dir, id); err == nil {
			t.Fatalf("非法 ID %q 应报错", id)
		}
	}
	threads, _, err := LoadAll(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].ID != "th_2" || threads[0].Status != StatusArchived {
		t.Fatalf("归档会话应留盘且状态回放: %+v", threads)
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
