package domain

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"go.etcd.io/bbolt"
)

func countBucket(t *testing.T, s *StateStore, bucket []byte) int {
	t.Helper()
	n := 0
	if err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucket).ForEach(func(_, _ []byte) error { n++; return nil })
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestToolUseReportModelsAndRowsQuery(t *testing.T) {
	s := openToolUseStore(t)
	now := time.Now().Truncate(time.Second)
	rows := []ToolUse{
		{Ts: now.UnixMilli(), Tool: "exec", Thread: "th_1", Status: "err", ErrKind: "bad_args",
			ErrMsg: "cmd needs a string, missing (got keys: command)", Model: "m-weak", CallID: "call_1", ExitCode: -1},
		{Ts: now.UnixMilli(), Tool: "exec", Thread: "th_1", Status: "err", ErrKind: "bad_args",
			ErrMsg: "cmd needs a string, missing (got keys: command)", Model: "m-weak", CallID: "call_2", ExitCode: -1},
		{Ts: now.UnixMilli(), Tool: "read", Thread: "th_2", Status: "ok", Model: "m-strong", CallID: "call_3", ExitCode: -1, OutBytes: 10},
		{Ts: now.AddDate(0, 0, -10).UnixMilli(), Tool: "read", Thread: "th_2", Status: "ok", Model: "m-strong", CallID: "call_old", ExitCode: -1},
	}
	if err := s.AppendToolUse(rows); err != nil {
		t.Fatal(err)
	}
	rep, err := s.ToolUseReport(7, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Models) != 2 || rep.Models[0].Model != "m-weak" || rep.Models[0].Calls != 2 || rep.Models[0].Errs != 2 {
		t.Fatalf("模型聚合不符: %+v", rep.Models)
	}
	if rep.Models[0].ErrKinds["bad_args"] != 2 || len(rep.Models[0].ErrMsgs) != 1 || rep.Models[0].ErrMsgs[0].Count != 2 {
		t.Fatalf("模型错误维度不符: %+v", rep.Models[0])
	}
	// 原始行查询：过滤 + 分页 + callId 跳转键。
	page, err := s.ToolUseRows(ToolUseRowsQuery{Model: "m-weak", ErrKind: "bad_args", Days: 7, Limit: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 || !page.HasMore || page.Rows[0].CallID != "call_2" {
		t.Fatalf("原始行第一页不符（应新→旧）: %+v", page)
	}
	page2, err := s.ToolUseRows(ToolUseRowsQuery{Model: "m-weak", Days: 7, Limit: 1, Offset: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Rows) != 1 || page2.HasMore || page2.Rows[0].CallID != "call_1" {
		t.Fatalf("原始行第二页不符: %+v", page2)
	}
	// 窗口外行不返回；limit/days/offset clamp 到硬上限。
	page3, err := s.ToolUseRows(ToolUseRowsQuery{Thread: "th_2", Days: 7, Limit: 99999, Offset: -5}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(page3.Rows) != 1 || page3.Limit != StatsRowsQueryMaxLimit || page3.Offset != 0 {
		t.Fatalf("窗口/clamp 不符: %+v", page3)
	}
	if d, l, o := ClampStatsQuery(9999, 9999, 999999); d != StatsQueryMaxDays || l != StatsRowsQueryMaxLimit || o != StatsRowsQueryMaxOffset {
		t.Fatalf("clamp 上限不符: %d %d %d", d, l, o)
	}
	// 旧行无 callid 键兼容解码。
	var old ToolUse
	if err := json.Unmarshal([]byte(`{"ts":1,"tool":"read","thread":"th_1","exitcode":-1}`), &old); err != nil || old.CallID != "" {
		t.Fatalf("旧行应兼容解码: %+v %v", old, err)
	}
}

func TestToolUseRawMaxRowsEnforcedOnAppend(t *testing.T) {
	s := openToolUseStore(t)
	now := time.Now()
	rows := make([]ToolUse, 0, 5)
	for i := 0; i < 5; i++ {
		rows = append(rows, ToolUse{Ts: now.UnixMilli(), Tool: "read", Thread: "th_1", Status: "ok", ExitCode: -1, CallID: fmt.Sprintf("call_%d", i)})
	}
	if err := s.AppendToolUse(rows); err != nil {
		t.Fatal(err)
	}
	// 把行数计数拨到上限附近（免真写 30 万行）：再写 1 行应删最旧 4 行回到上限内。
	if err := s.db.Update(func(tx *bbolt.Tx) error {
		return saveBucketCount(tx.Bucket(bucketMeta), metaToolUseCount, ToolUseRawMaxRows+3)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendToolUse([]ToolUse{{Ts: now.UnixMilli(), Tool: "read", Thread: "th_1", Status: "ok", ExitCode: -1, CallID: "call_new"}}); err != nil {
		t.Fatal(err)
	}
	if n := countBucket(t, s, bucketToolUse); n != 2 {
		t.Fatalf("超限应删最旧行，剩余应为 2，实际 %d", n)
	}
	page, err := s.ToolUseRows(ToolUseRowsQuery{Days: 7}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 2 || page.Rows[0].CallID != "call_new" || page.Rows[1].CallID != "call_4" {
		t.Fatalf("保留的应是最新的行: %+v", page.Rows)
	}
}

func TestToolUseDailyPruneAndKeyCap(t *testing.T) {
	s := openToolUseStore(t)
	now := time.Now()
	// 超日聚合保留窗的原始行直接丢弃，不折叠；保留窗内的老行正常折叠。
	rows := []ToolUse{
		{Ts: now.AddDate(0, 0, -(ToolUseDailyKeepDays + 10)).UnixMilli(), Tool: "read", Thread: "th_1", Status: "ok", ExitCode: -1},
		{Ts: now.AddDate(0, 0, -40).UnixMilli(), Tool: "read", Thread: "th_1", Status: "ok", ExitCode: -1},
	}
	if err := s.AppendToolUse(rows); err != nil {
		t.Fatal(err)
	}
	// 预置超键数上限的日聚合（日期都在保留窗内，靠键数上限删最旧）。
	if err := s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(bucketToolUseDaily)
		for i := 0; i < ToolUseDailyMaxKeys+5; i++ {
			day := now.AddDate(0, 0, -100).Format(toolUseDayFmt)
			if err := b.Put([]byte(fmt.Sprintf("%s|tool_%05d", day, i)), []byte(`{"n":1,"errs":0}`)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RollupAndPruneToolUse(now, ToolUseRawKeepDays); err != nil {
		t.Fatal(err)
	}
	if n := countBucket(t, s, bucketToolUse); n != 0 {
		t.Fatalf("原始行应全部折叠/丢弃，实际 %d", n)
	}
	if n := countBucket(t, s, bucketToolUseDaily); n != ToolUseDailyMaxKeys {
		t.Fatalf("日聚合键数应压到上限 %d，实际 %d", ToolUseDailyMaxKeys, n)
	}
	// 超保留窗那天不得有日聚合。
	oldDay := now.AddDate(0, 0, -(ToolUseDailyKeepDays + 10)).Format(toolUseDayFmt)
	found := false
	if err := s.db.View(func(tx *bbolt.Tx) error {
		found = tx.Bucket(bucketToolUseDaily).Get([]byte(oldDay+"|read")) != nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatalf("超保留窗日聚合不应存在: %s", oldDay)
	}
}

func TestTurnUseAppendPruneAndQuery(t *testing.T) {
	s := openToolUseStore(t)
	now := time.Now().Truncate(time.Second)
	// 过期行（超保留窗）写入后即被清理。
	if err := s.AppendTurnUse(TurnUse{
		Ts: now.AddDate(0, 0, -(TurnUseKeepDays + 1)).UnixMilli(), Thread: "th_old", Status: "succeeded",
	}, now); err != nil {
		t.Fatal(err)
	}
	if n := countBucket(t, s, bucketTurnUse); n != 0 {
		t.Fatalf("过期 turn 行应被删，实际 %d", n)
	}
	for _, row := range []TurnUse{
		{Ts: now.UnixMilli(), Thread: "th_1", Task: "task_1", Model: "m-a", Provider: "p-a",
			TreeVersion: "2026.12.31.1", Status: "succeeded", DurMs: 1200, Iterations: 3, UsageIn: 100, UsageOut: 50},
		{Ts: now.UnixMilli(), Thread: "th_1", Task: "task_2", Model: "m-a", Provider: "p-a",
			TreeVersion: "2026.12.31.1", Status: "failed", ErrKind: "provider_error", Iterations: 1},
		{Ts: now.UnixMilli(), Thread: "th_2", Model: "m-b", Status: "succeeded", Iterations: 2},
	} {
		if err := s.AppendTurnUse(row, now); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.TurnUseRows(TurnUseRowsQuery{Model: "m-a", Status: "failed", Days: 7}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 || page.Rows[0].ErrKind != "provider_error" || page.Rows[0].TreeVersion == "" {
		t.Fatalf("turn 查询过滤不符: %+v", page.Rows)
	}
	// 总行数硬上限：把计数拨到上限，再写一行删最旧。
	if err := s.db.Update(func(tx *bbolt.Tx) error {
		return saveBucketCount(tx.Bucket(bucketMeta), metaTurnUseCount, TurnUseMaxRows)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendTurnUse(TurnUse{Ts: now.UnixMilli(), Thread: "th_new", Status: "succeeded"}, now); err != nil {
		t.Fatal(err)
	}
	if n := countBucket(t, s, bucketTurnUse); n != 3 {
		t.Fatalf("超限应删最旧 turn 行，剩余应为 3，实际 %d", n)
	}
	page2, err := s.TurnUseRows(TurnUseRowsQuery{Days: 7, Limit: 9999}, now)
	if err != nil {
		t.Fatal(err)
	}
	if page2.Limit != StatsRowsQueryMaxLimit || len(page2.Rows) != 3 || page2.Rows[0].Thread != "th_new" {
		t.Fatalf("turn 分页/clamp 不符: %+v", page2)
	}
}

func TestTurnUseDaySummary(t *testing.T) {
	s := openToolUseStore(t)
	now := time.Now().Truncate(time.Second)
	rows := []TurnUse{
		// 昨日行不计入今日（倒扫到昨日即停）。
		{Ts: now.AddDate(0, 0, -1).UnixMilli(), Thread: "th_old", Status: "succeeded", UsageIn: 999, UsageOut: 999},
		{Ts: now.UnixMilli(), Thread: "th_1", Status: "succeeded", UsageIn: 100, UsageOut: 50},
		{Ts: now.UnixMilli(), Thread: "th_2", Status: "failed", UsageIn: 10, UsageOut: 0},
		// SubThread 轮只计用量、不计完成/失败（算在父 Thread 上）。
		{Ts: now.UnixMilli(), Thread: "th_3", Sub: true, Status: "succeeded", UsageIn: 40, UsageOut: 20},
		{Ts: now.UnixMilli(), Thread: "th_4", Status: "paused", UsageIn: 1, UsageOut: 1},
	}
	for _, row := range rows {
		if err := s.AppendTurnUse(row, now); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := s.TurnUseDaySummary(now)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Succeeded != 1 || sum.Failed != 1 || sum.UsageTokens != 222 {
		t.Fatalf("今日汇总不符: %+v", sum)
	}
}
