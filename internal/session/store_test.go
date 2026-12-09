package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Save→LoadAll round-trip：字段全量 + 按 br_N 数字序（非字典序）。
func TestSaveLoadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	wdir := filepath.Join(t.TempDir(), "w")
	mk := func(id string) Branch {
		return Branch{
			ID: id, ParentID: "br_1", Children: []string{"br_9"},
			Depth: 1, Kind: KindWorker, Goal: "g-" + id, Status: StatusSucceeded,
			Messages:   []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "hi"}}}},
			Summary:    "sum-" + id,
			Diff:       []byte(`{"call_id":"c"}`),
			Verdict:    "approve",
			Workspaces: []Workspace{{Path: wdir, Repo: "r", Scope: []string{"a"}}},
		}
	}
	for _, id := range []string{"br_10", "br_2", "br_9"} {
		if err := SaveBranch(dir, mk(id)); err != nil {
			t.Fatalf("SaveBranch %s 失败: %v", id, err)
		}
	}
	all, err := LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll 失败: %v", err)
	}
	if len(all) != 3 || all[0].ID != "br_2" || all[1].ID != "br_9" || all[2].ID != "br_10" {
		t.Fatalf("数字序错误: %+v", all)
	}
	b := all[0]
	if b.Goal != "g-br_2" || b.Summary != "sum-br_2" || b.Verdict != "approve" ||
		len(b.Messages) != 1 || string(b.Diff) != `{"call_id":"c"}` ||
		len(b.Workspaces) != 1 || b.Workspaces[0].Path != wdir {
		t.Fatalf("字段回放缺损: %+v", b)
	}
	if MaxBranchNum(all) != 10 {
		t.Fatalf("MaxBranchNum 应为 10")
	}
	// jsonl 行结构：每行一个 JSON，首行是头（含 ID/Goal，无 Messages 键）。
	raw, err := os.ReadFile(filepath.Join(dir, "br_2.jsonl"))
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
	if head["ID"] != "br_2" || head["Goal"] != "g-br_2" {
		t.Fatalf("首行须为分支头: %v", head)
	}
	if _, hasMsgs := head["Messages"]; hasMsgs {
		t.Fatalf("头行不应含 Messages: %v", head)
	}
	var msg Message
	if err := json.Unmarshal([]byte(lines[1]), &msg); err != nil || msg.Role != "user" {
		t.Fatalf("次行须为 Message: %v %v", msg, err)
	}
}

// 坏文件整文件跳过、坏消息行只跳过该行；不存在的目录返回空不报错。
func TestLoadSkipsCorrupt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.jsonl"), []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "noid.jsonl"), []byte("{\"Goal\":\"x\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 半坏文件：头合法 + 一行坏消息 + 一行好消息 → 分支保留，好消息保留。
	head, _ := json.Marshal(headerOf(Branch{ID: "br_7", Depth: 1, Goal: "half"}))
	good, _ := json.Marshal(Message{Role: "user", Blocks: []Block{{Kind: "text", Text: "ok"}}})
	partial := string(head) + "\n{boom\n" + string(good) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "br_7.jsonl"), []byte(partial), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveBranch(dir, Branch{ID: "br_1", Depth: 1, Goal: "ok"}); err != nil {
		t.Fatal(err)
	}
	all, err := LoadAll(dir)
	if err != nil {
		t.Fatalf("坏文件不应导致整体失败: %v", err)
	}
	if len(all) != 2 || all[0].ID != "br_1" || all[1].ID != "br_7" {
		t.Fatalf("应剩 br_1 + 半坏 br_7: %+v", all)
	}
	if len(all[1].Messages) != 1 || all[1].Messages[0].Role != "user" {
		t.Fatalf("半坏文件的好消息行应保留: %+v", all[1].Messages)
	}
	if all, err := LoadAll(filepath.Join(dir, "no-such-dir")); err != nil || len(all) != 0 {
		t.Fatalf("不存在目录应返回空nil，实际 %+v, %v", all, err)
	}
}

// 目录 0700、文件 0600：组/他位必须全零（umask 再宽也得守住）。
func TestStorePerms(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := SaveBranch(dir, Branch{ID: "br_1"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("目录组/他位须为零: %v %v", fi.Mode(), err)
	}
	fi, err := os.Stat(filepath.Join(dir, "br_1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if p := fi.Mode().Perm(); p&0o077 != 0 || p&0o600 != 0o600 {
		t.Fatalf("文件须为 0600 形（组/他零+属主读写），实际 %o", p)
	}
}

func TestBranchNum(t *testing.T) {
	for id, want := range map[string]int{"br_1": 1, "br_007": 7, "br_0": 0} {
		if n, ok := BranchNum(id); !ok || n != want {
			t.Fatalf("%s 应解析为 %d，实际 %d,%v", id, want, n, ok)
		}
	}
	for _, id := range []string{"", "root", "br_", "br_x", "br_-1", "br_1x", "BR_1"} {
		if n, ok := BranchNum(id); ok {
			t.Fatalf("%s 应解析失败，实际 %d", id, n)
		}
	}
	if MaxBranchNum(nil) != -1 || MaxBranchNum([]Branch{{ID: "root"}}) != -1 {
		t.Fatal("无有效 br_N 时应为 -1")
	}
}

// TestDeleteBranchFile 删盘文件：删后 LoadAll 见不到；幂等（再删 nil）；
// 归档分支文件留盘且状态回放（Sync 带 archived 同口径）。
func TestDeleteBranchFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := SaveBranch(dir, Branch{ID: "br_1", Depth: 1, Goal: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveBranch(dir, Branch{ID: "br_2", Depth: 1, Goal: "b", Status: StatusArchived}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteBranchFile(dir, "br_1"); err != nil {
		t.Fatalf("删盘失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "br_1.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("br_1.jsonl 应没了: %v", err)
	}
	if err := DeleteBranchFile(dir, "br_1"); err != nil {
		t.Fatalf("重复删应幂等 nil: %v", err)
	}
	for _, id := range []string{"", "a/b"} {
		if err := DeleteBranchFile(dir, id); err == nil {
			t.Fatalf("非法 ID %q 应报错", id)
		}
	}
	all, err := LoadAll(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].ID != "br_2" || all[0].Status != StatusArchived {
		t.Fatalf("归档分支应留盘且状态回放: %+v", all)
	}
}
