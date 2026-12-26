//go:build unix

package domain

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const rlimitHelperEnv = "TREE_TEST_RLIMIT_FSIZE_HELPER"

// 写入中途失败（ENOSPC/EFBIG 等）必须把文件截回写前 offset：engine 失败不推进已落盘计数，
// 下次 save 会重发同一批，半截写进去的行不抹掉就会整批重复。
// 用 RLIMIT_FSIZE 造一次真实的部分写失败（Unix 专有：Windows 无 rlimit，此文件不参与）。
//
// 注意：RLIMIT_FSIZE 是进程级限制，直接在测试进程调低会顺带把 go test 的
// -test.testlogfile 写入也拦成 EFBIG，整个包随机 FAIL。这里通过子进程执行真实写失败段，
// 子进程不带 -test.testlogfile。
func TestAppendRollsBackPartialWrite(t *testing.T) {
	if os.Getenv(rlimitHelperEnv) != "1" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("定位测试二进制失败: %v", err)
		}
		cmd := exec.Command(exe, "-test.run=^TestAppendRollsBackPartialWrite$", "-test.v")
		cmd.Env = append(os.Environ(), rlimitHelperEnv+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("rlimit 子进程失败: %v\n%s", err, out)
		}
		return
	}

	dir := filepath.Join(t.TempDir(), "threads")
	saveFull(t, dir, Thread{ID: "th_1", BranchID: "b1", Title: "t",
		Messages: []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "old"}}}}})
	p := filepath.Join(dir, "th_1", "thread.jsonl")
	before, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	old := syscall.Rlimit{}
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatalf("取 rlimit 失败: %v", err)
	}
	// 只留 8 字节余量：本批消息超过 bufio 的 4096 字节缓冲，必然分多次 write，
	// 第一把落盘后下一把就撞上 EFBIG（darwin 只在 write 起点 ≥ limit 时拒绝）。
	limit := old
	limit.Cur = uint64(before.Size()) + 8
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatalf("设 rlimit 失败: %v", err)
	}
	batch := []Message{
		{Role: "assistant", Blocks: []Block{{Kind: "text", Text: "two" + strings.Repeat("x", 3000)}}},
		{Role: "user", Blocks: []Block{{Kind: "text", Text: "three" + strings.Repeat("y", 3000)}}},
	}
	aerr := AppendThreadMessages(dir, "th_1", batch)
	// 先恢复限制：下面的重发不能被同一条限制再砍。
	if rerr := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); rerr != nil {
		t.Fatalf("恢复 rlimit 失败: %v", rerr)
	}
	if aerr == nil {
		t.Fatal("rlimit 限制下追加应失败")
	}
	after, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() {
		t.Fatalf("失败后文件长度应回滚到写前 %d，实际 %d", before.Size(), after.Size())
	}
	// engine 口径：失败不推计数，下次 save 重发同一批 → 回放必须恰好 3 条、不重复。
	if err := AppendThreadMessages(dir, "th_1", batch); err != nil {
		t.Fatalf("回滚后重发同一批应成功: %v", err)
	}
	msgs, err := readThreadMessages(filepath.Join(dir, "th_1"), "th_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 || msgs[0].Blocks[0].Text != "old" || msgs[1].Blocks[0].Text != batch[0].Blocks[0].Text || msgs[2].Blocks[0].Text != batch[1].Blocks[0].Text {
		t.Fatalf("回滚后重发同一批应恰好 3 条不重复: %+v", msgs)
	}
}
