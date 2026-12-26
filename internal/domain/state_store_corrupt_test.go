package domain

import (
	"strings"
	"testing"
)

// 状态库行损坏不得静默跳过：LoadAllMeta/LoadBranches 只 warn 跳过时，engine 会把被跳过的
// Thread 行当成「盘上不存在」→ cleanBranchFile/cleanThreadChildren 把它从关联里剪掉 →
// 下一次 save 把剪过的列表回写，关联永久丢失（原本只是那行读不出，DB 里数据还在）。
// 故坏行一律返回带行 key 与原因的 error，且不返回部分列表。
// 修复前必失败依据：旧实现对每个坏行 slog.Warn 后 return nil，本用例断言 err != nil 必红。
func TestLoadAllMetaRejectsCorruptRows(t *testing.T) {
	cases := []struct {
		name string
		key  string
		raw  string
	}{
		{"JSON 损坏", "th_2", `{"ID":"th_2","Title":"截断`},
		{"空 ID", "th_2", `{}`},
		{"key 与 ID 不符", "th_2", `{"ID":"th_3","Title":"错位"}`},
		{"key 非法", "../x", `{"ID":"../x"}`},
		{"ID 前缀非法", "th_2", `{"ID":"br_2"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := OpenStateStore(dir)
			if err != nil {
				t.Fatalf("打开状态库失败: %v", err)
			}
			// 同时落一条好行：坏行存在时不得返回「好行部分列表」当读成功。
			if err := s.Apply(StateDelta{Threads: []Thread{
				{ID: "th_8", BranchID: "br_8", Kind: KindWorker, Title: "好行", Status: StatusSucceeded},
			}}); err != nil {
				t.Fatalf("落好行失败: %v", err)
			}
			if err := s.Close(); err != nil {
				t.Fatalf("关状态库失败: %v", err)
			}
			seedRawBucketRow(t, dir, bucketThreads, c.key, []byte(c.raw))

			s2, err := OpenStateStore(dir)
			if err != nil {
				t.Fatalf("重开状态库失败: %v", err)
			}
			defer func() { _ = s2.Close() }()
			threads, subs, err := s2.LoadAllMeta()
			if err == nil {
				t.Fatalf("坏行 %s/%s 必须让 LoadAllMeta 返回 error，实际返回 %d Thread + %d SubThread",
					c.key, c.raw, len(threads), len(subs))
			}
			if threads != nil || subs != nil {
				t.Fatalf("坏行时不得返回部分列表，实际 %d Thread + %d SubThread", len(threads), len(subs))
			}
			// 错误必须带行 key，运维才定位得到坏在哪一行。
			if !strings.Contains(err.Error(), c.key) {
				t.Fatalf("错误文案应带行 key %q，实际 %v", c.key, err)
			}
		})
	}
}

// LoadBranches 同型：坏行必须整体报错（不返回部分列表），否则 engine 拿部分列表继续跑、
// 随后 Sync 回写永久丢关联。
func TestLoadBranchesRejectsCorruptRows(t *testing.T) {
	cases := []struct {
		name string
		key  string
		raw  string
	}{
		{"JSON 损坏", "br_2", `{"id":"br_2","title":"截断`},
		{"空 ID", "br_2", `{}`},
		{"key 与 ID 不符", "br_2", `{"id":"br_3","threadIds":["th_8"]}`},
		{"key 非法", "../x", `{"id":"../x"}`},
		{"ID 前缀非法", "br_2", `{"id":"th_2"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := OpenStateStore(dir)
			if err != nil {
				t.Fatalf("打开状态库失败: %v", err)
			}
			if err := s.Apply(StateDelta{Branches: []Branch{
				{ID: "br_8", Title: "好行"},
			}}); err != nil {
				t.Fatalf("落好 Branch 失败: %v", err)
			}
			if err := s.Close(); err != nil {
				t.Fatalf("关状态库失败: %v", err)
			}
			seedRawBucketRow(t, dir, bucketBranches, c.key, []byte(c.raw))

			s2, err := OpenStateStore(dir)
			if err != nil {
				t.Fatalf("重开状态库失败: %v", err)
			}
			defer func() { _ = s2.Close() }()
			out, err := s2.LoadBranches(map[string]bool{}, nil)
			if err == nil {
				t.Fatalf("坏行 %s/%s 必须让 LoadBranches 返回 error，实际返回 %d Branch", c.key, c.raw, len(out))
			}
			if out != nil {
				t.Fatalf("坏行时不得返回部分列表，实际 %d Branch", len(out))
			}
			if !strings.Contains(err.Error(), c.key) {
				t.Fatalf("错误文案应带行 key %q，实际 %v", c.key, err)
			}
		})
	}
}
