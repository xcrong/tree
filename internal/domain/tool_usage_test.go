package domain

import (
	"encoding/binary"
	"encoding/json"
	"testing"
	"time"

	"go.etcd.io/bbolt"
)

func openToolUseStore(t *testing.T) *StateStore {
	t.Helper()
	s, err := OpenStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestToolUseAppendAndReport(t *testing.T) {
	s := openToolUseStore(t)
	now := time.Now().Truncate(time.Second)
	day := now.Format(toolUseDayFmt)
	rows := []ToolUse{
		{Ts: now.UnixMilli(), DurMs: 10, LockMs: 2, Tool: "read", Thread: "th_1", Kind: "worker",
			Origin: "top", Status: "ok", ArgsBytes: 40, OutBytes: 300, Model: "m-explicit"},
		{Ts: now.UnixMilli(), DurMs: 90, Tool: "read", Thread: "th_2", Sub: true, Kind: "explorer",
			Origin: "codemode", Parent: "codemode-read-1", Status: "err", ErrKind: "not_found",
			ErrMsg: "Path not found: ~/x", ArgsBytes: 50, OutBytes: 20, Spilled: true, ExitCode: -1},
		{Ts: now.UnixMilli(), DurMs: 50, Tool: "exec", Thread: "th_1", Origin: "top", Status: "err",
			ErrKind: "exec_nonzero", ErrMsg: "[exit 1] $ false", ArgsBytes: 20, OutBytes: 10, ExitCode: 1},
	}
	if err := s.AppendToolUse(rows); err != nil {
		t.Fatal(err)
	}
	rep, err := s.ToolUseReport(7, now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Days != 7 || rep.From != now.AddDate(0, 0, -6).Format(toolUseDayFmt) {
		t.Fatalf("窗口参数不符: %+v", rep)
	}
	if len(rep.Tools) != 2 || rep.Tools[0].Tool != "read" || rep.Tools[0].Calls != 2 || rep.Tools[0].Errs != 1 {
		t.Fatalf("read 聚合不符: %+v", rep.Tools)
	}
	r := rep.Tools[0]
	if r.DurP50Ms != 10 || r.DurP90Ms != 90 || r.DurMaxMs != 90 {
		t.Fatalf("分位数不符: %+v", r)
	}
	if r.ArgsBytes != 90 || r.OutBytes != 320 || r.Spilled != 1 {
		t.Fatalf("长度/截断不符: %+v", r)
	}
	if r.ErrKinds["not_found"] != 1 || r.Origins["top"] != 1 || r.Origins["codemode"] != 1 {
		t.Fatalf("错误分类/来源不符: %+v", r)
	}
	if len(r.ErrMsgs) != 1 || r.ErrMsgs[0].Msg != "Path not found: ~/x" || r.ErrMsgs[0].Count != 1 {
		t.Fatalf("高频错误首行不符: %+v", r.ErrMsgs)
	}
	if len(rep.Daily) != 2 || rep.Daily[1].Date != day || rep.Daily[1].Tool != "read" || rep.Daily[1].Calls != 2 || rep.Daily[1].Errs != 1 {
		t.Fatalf("daily 序列不符: %+v", rep.Daily)
	}
	if len(rep.Threads) != 2 || rep.Threads[0].Thread != "th_1" || rep.Threads[0].Calls != 2 || rep.Threads[0].Errs != 1 {
		t.Fatalf("top 线程不符: %+v", rep.Threads)
	}

	// 原始行保留了全部元数据字段（含显式 Model 快照），不存正文。
	var stored []ToolUse
	err = s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketToolUse).ForEach(func(_, v []byte) error {
			var row ToolUse
			if err := json.Unmarshal(v, &row); err != nil {
				return err
			}
			stored = append(stored, row)
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 3 {
		t.Fatalf("原始行数不符: %d", len(stored))
	}
	if stored[0].Model != "m-explicit" || stored[1].Parent != "codemode-read-1" {
		t.Fatalf("元数据行字段丢失: %+v", stored)
	}
}

func TestToolUseSeqMonotonicAndReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	batch := func(n int) {
		rows := make([]ToolUse, 0, n)
		for i := 0; i < n; i++ {
			rows = append(rows, ToolUse{Ts: now.UnixMilli(), Tool: "read", Thread: "th_1", Status: "ok", ExitCode: -1})
		}
		if err := s.AppendToolUse(rows); err != nil {
			t.Fatal(err)
		}
	}
	batch(3)
	seq1 := readToolUseSeq(t, s)
	batch(2)
	seq2 := readToolUseSeq(t, s)
	if seq1 != 3 || seq2 != 5 {
		t.Fatalf("seq 应单调递增 3→5，实际 %d→%d", seq1, seq2)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := OpenStateStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	batchOn := func(st *StateStore) {
		if err := st.AppendToolUse([]ToolUse{{Ts: now.UnixMilli(), Tool: "read", Thread: "th_1", Status: "ok", ExitCode: -1}}); err != nil {
			t.Fatal(err)
		}
	}
	batchOn(s2)
	if seq3 := readToolUseSeq(t, s2); seq3 != 6 {
		t.Fatalf("重开后 seq 应续到 6，实际 %d", seq3)
	}
	rep, err := s2.ToolUseReport(7, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Tools) != 1 || rep.Tools[0].Calls != 6 {
		t.Fatalf("跨 Close/重开后读不到全部行: %+v", rep.Tools)
	}
}

func readToolUseSeq(t *testing.T, s *StateStore) uint64 {
	t.Helper()
	var seq uint64
	err := s.db.View(func(tx *bbolt.Tx) error {
		raw := tx.Bucket(bucketMeta).Get([]byte(metaToolUseSeq))
		if len(raw) != 8 {
			t.Fatalf("seq 长度应为 8，实际 %d", len(raw))
		}
		seq = binary.BigEndian.Uint64(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return seq
}

func TestToolUsePruneRollupNoDoubleCount(t *testing.T) {
	s := openToolUseStore(t)
	now := time.Now()
	day := func(offset int) int64 {
		return now.AddDate(0, 0, offset).UnixMilli()
	}
	rows := []ToolUse{
		{Ts: day(-35), Tool: "read", Thread: "th_1", Status: "ok", DurMs: 10, OutBytes: 100, ExitCode: -1},
		{Ts: day(-35), Tool: "read", Thread: "th_1", Status: "err", ErrKind: "bad_args", DurMs: 5, ExitCode: -1},
		{Ts: day(-31), Tool: "read", Thread: "th_2", Status: "ok", DurMs: 20, OutBytes: 50, ExitCode: -1},
		{Ts: day(-5), Tool: "exec", Thread: "th_1", Status: "ok", DurMs: 30, ExitCode: 0},
		{Ts: day(0), Tool: "exec", Thread: "th_1", Status: "ok", DurMs: 40, ExitCode: 0},
	}
	if err := s.AppendToolUse(rows); err != nil {
		t.Fatal(err)
	}
	if err := s.RollupAndPruneToolUse(now, 30); err != nil {
		t.Fatal(err)
	}
	rawCount := 0
	if err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketToolUse).ForEach(func(_, _ []byte) error { rawCount++; return nil })
	}); err != nil {
		t.Fatal(err)
	}
	if rawCount != 2 {
		t.Fatalf("只应保留最近整天原始行 2 条，实际 %d", rawCount)
	}
	// 45 天窗口同时覆盖日聚合与原始行：总数必须是 5，不得重复计数。
	rep, err := s.ToolUseReport(45, now)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, a := range rep.Tools {
		total += a.Calls
	}
	if total != 5 || len(rep.Daily) != 4 {
		t.Fatalf("折叠后跨段查询应不重不漏: total=%d daily=%+v", total, rep.Daily)
	}
	var readAgg ToolUseAgg
	for _, a := range rep.Tools {
		if a.Tool == "read" {
			readAgg = a
		}
	}
	if readAgg.Calls != 3 || readAgg.Errs != 1 || readAgg.ErrKinds["bad_args"] != 1 || readAgg.OutBytes != 150 {
		t.Fatalf("日聚合合并结果不符: %+v", readAgg)
	}
	// 再次 prune 幂等：已折叠的日聚合不得被重复累加。
	if err := s.RollupAndPruneToolUse(now, 30); err != nil {
		t.Fatal(err)
	}
	rep2, err := s.ToolUseReport(45, now)
	if err != nil {
		t.Fatal(err)
	}
	total2 := 0
	for _, a := range rep2.Tools {
		total2 += a.Calls
	}
	if total2 != total {
		t.Fatalf("重复 prune 导致双计: %d vs %d", total2, total)
	}
	// 7 天窗口只含原始行，不含已折叠老数据。
	rep7, err := s.ToolUseReport(7, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep7.Tools) != 1 || rep7.Tools[0].Tool != "exec" || rep7.Tools[0].Calls != 2 {
		t.Fatalf("7 天窗口应仅含原始行: %+v", rep7.Tools)
	}
}

func TestToolUseEmptyReport(t *testing.T) {
	s := openToolUseStore(t)
	rep, err := s.ToolUseReport(7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Tools == nil || rep.Daily == nil || rep.Threads == nil {
		t.Fatalf("空库应返回空切片而非 null: %+v", rep)
	}
	if len(rep.Tools) != 0 || len(rep.Daily) != 0 || len(rep.Threads) != 0 {
		t.Fatalf("空库不该有数据: %+v", rep)
	}
}
