package domain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func msgLine(t *testing.T, text string) string {
	t.Helper()
	raw, err := json.Marshal(Message{Role: "user", Blocks: []Block{{Kind: "text", Text: text}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// 追加前必须把文件尾校正到完整记录边界：flush 中断/断电/ENOSPC 留下的半截尾行若不先处理，
// 新消息会被拼在残片后面合成一行非法 JSON，读侧整行丢弃 → 新消息静默消失。
// 判据与读侧 readThreadMessages 同口径（末段能否 json.Unmarshal 成 Message）：
// 残片截到上一个 '\n' 之后，完整记录只是缺结尾换行的补一个 '\n'（截了会与读侧有效条数错位、重发重复）。
func TestAppendRebuildsTailBoundary(t *testing.T) {
	old := msgLine(t, "old")
	cases := []struct {
		name    string
		initial string
		want    []string // 追加后 LoadAll 回放出的消息文本序列
	}{
		{name: "空文件", initial: "", want: []string{"new"}},
		{name: "完整行结尾", initial: old + "\n", want: []string{"old", "new"}},
		{name: "半截尾行", initial: old + "\n" + `{"Role":"user","Blocks":[{"Kind":"text","Te`, want: []string{"old", "new"}},
		{name: "仅一条残行再无换行", initial: `{"Role":"user","Blo`, want: []string{"new"}},
		{name: "完整记录缺结尾换行", initial: old, want: []string{"old", "new"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "threads")
			if err := SaveThreadMeta(dir, Thread{ID: "th_1", BranchID: "b1", Title: "t"}); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, "th_1", "thread.jsonl")
			if err := os.WriteFile(p, []byte(c.initial), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := AppendThreadMessages(dir, "th_1", []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "new"}}}}); err != nil {
				t.Fatalf("追加失败: %v", err)
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if len(raw) == 0 || raw[len(raw)-1] != '\n' {
				t.Fatalf("追加后文件尾须为完整记录边界(\\n): %q", raw)
			}
			threads, _, err := LoadAll(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(threads) != 1 {
				t.Fatalf("应回放 1 个 Thread: %+v", threads)
			}
			var got []string
			for _, m := range threads[0].Messages {
				for _, b := range m.Blocks {
					got = append(got, b.Text)
				}
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("回放消息应为 %v，实际 %v", c.want, got)
			}
		})
	}
}
