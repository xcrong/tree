package domain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 写侧 AppendThreadMessages 不限制单条消息长度，读侧旧 bufio.Scanner 上限 16MB：
// 一条 >16MB 消息写入成功后，LoadAll 因 sc.Err() 整目录跳过，Thread 重启后凭空消失。
func TestLoadLargeMessageLine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	th := Thread{ID: "th_1", BranchID: "b1", Title: "big"}
	if err := SaveThreadMeta(dir, th); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", 17<<20)
	msgs := []Message{
		{Role: "user", Blocks: []Block{{Kind: "text", Text: "before"}}},
		{Role: "assistant", Blocks: []Block{{Kind: "text", Text: big}}},
		{Role: "user", Blocks: []Block{{Kind: "text", Text: "after"}}},
	}
	if err := AppendThreadMessages(dir, th.ID, msgs); err != nil {
		t.Fatalf("AppendThreadMessages 失败: %v", err)
	}
	threads, _, err := LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll 失败: %v", err)
	}
	if len(threads) != 1 || threads[0].ID != th.ID {
		t.Fatalf("超 16MB 单条消息不应让整个 Thread 消失，实际: %+v", threads)
	}
	got := threads[0].Messages
	if len(got) != 3 || got[0].Blocks[0].Text != "before" ||
		got[1].Blocks[0].Text != big || got[2].Blocks[0].Text != "after" {
		t.Fatalf("三条消息应完整保序回放，实际条数 %d", len(got))
	}
}

// 单行超过读侧上限时，只跳过该整行，前后完整消息仍按序保留，不产生半条消息。
func TestLoadSkipsOverLimitLineAndKeepsRest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	th := Thread{ID: "th_1", BranchID: "b1", Title: "overlimit"}
	if err := SaveThreadMeta(dir, th); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(Message{Role: "user", Blocks: []Block{{Kind: "text", Text: "before"}}})
	after, _ := json.Marshal(Message{Role: "assistant", Blocks: []Block{{Kind: "text", Text: "after"}}})
	// 用可调上限验证超限分支，避免为触发默认 64MB 上限再构造 64MB 测试文件。
	over := append([]byte(`{"Role":"user","Blocks":[{"Kind":"text","Text":"`), []byte(strings.Repeat("y", 4096))...)
	over = append(over, []byte(`"}]}`)...)
	cases := []struct {
		name string
		raw  []byte
		want []string
	}{
		{
			name: "中间超限行",
			raw:  append(append(append(append([]byte{}, before...), '\n'), over...), append(append([]byte{'\n'}, after...), '\n')...),
			want: []string{"before", "after"},
		},
		{
			name: "末尾超限行无换行",
			raw:  append(append(append(append([]byte{}, before...), '\n'), after...), append([]byte{'\n'}, over...)...),
			want: []string{"before", "after"},
		},
		{
			name: "连续超限行",
			raw:  append(append(append(append(append(append([]byte{}, before...), '\n'), over...), '\n'), over...), append(append([]byte{'\n'}, after...), '\n')...),
			want: []string{"before", "after"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(dir, th.ID, "thread.jsonl")
			if err := os.WriteFile(p, c.raw, 0o600); err != nil {
				t.Fatal(err)
			}
			msgs, err := readThreadMessagesLimit(filepath.Join(dir, th.ID), th.ID, 1024)
			if err != nil {
				t.Fatalf("超限行不应使消息流读失败: %v", err)
			}
			if len(msgs) != len(c.want) {
				t.Fatalf("应只跳过超限整行并保留前后消息，实际: %+v", msgs)
			}
			for i, w := range c.want {
				if len(msgs[i].Blocks) != 1 || msgs[i].Blocks[0].Text != w {
					t.Fatalf("第 %d 条消息应为 %q，实际 %+v", i, w, msgs[i])
				}
			}
		})
	}
}
