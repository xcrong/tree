package domain

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.etcd.io/bbolt"
)

// seedV1StateDB 手写一份 v1 布局的状态库（队列明细数组在轻头行、无计数键、schema_version=1），
// 模拟升级前的老库。meta 里必须带 legacy 迁移完成标记：否则 OpenStateStore 会先跑 legacy 迁移清桶。
func seedV1StateDB(t *testing.T, dir string, heads map[string]threadHeader, bigs map[string]ThreadBig) {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(dir, stateDBName), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("造 v1 状态库失败: %v", err)
	}
	defer db.Close()
	if err := db.Update(func(tx *bbolt.Tx) error {
		for _, name := range [][]byte{bucketThreads, bucketThreadBig, bucketBranches, bucketComments, bucketMeta} {
			if _, cerr := tx.CreateBucketIfNotExists(name); cerr != nil {
				return cerr
			}
		}
		bt, bb, meta := tx.Bucket(bucketThreads), tx.Bucket(bucketThreadBig), tx.Bucket(bucketMeta)
		for id, h := range heads {
			raw, merr := json.Marshal(h)
			if merr != nil {
				return merr
			}
			if perr := bt.Put([]byte(id), raw); perr != nil {
				return perr
			}
		}
		for id, big := range bigs {
			raw, merr := json.Marshal(big)
			if merr != nil {
				return merr
			}
			if perr := bb.Put([]byte(id), raw); perr != nil {
				return perr
			}
		}
		for k, v := range map[string]string{
			metaSchemaVersion:      "1",
			metaLegacyMigratedAt:   time.Now().UTC().Format(time.RFC3339Nano),
			metaLegacyMigratedFrom: legacyMigrationRelease,
		} {
			if perr := meta.Put([]byte(k), []byte(v)); perr != nil {
				return perr
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("写 v1 状态库失败: %v", err)
	}
}

// seedRawBucketRow 往已造好的状态库里直接写原始字节：用来造「解不出 JSON」的坏行，
// json.Marshal 造不出来。调用前必须先关掉造库时打开的句柄（bbolt 独占 flock）。
func seedRawBucketRow(t *testing.T, dir string, bucket []byte, key string, raw []byte) {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(dir, stateDBName), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("重开状态库写原始行失败: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte(key), raw)
	}); err != nil {
		t.Fatalf("写 %s/%s 原始行失败: %v", bucket, key, err)
	}
}

// rawBucketRow 读状态库某桶某键的原始字节（同包测试直接用已打开的句柄，不再另开 bbolt 句柄）。
func rawBucketRow(t *testing.T, s *StateStore, bucket []byte, key string) []byte {
	t.Helper()
	var out []byte
	if err := s.db.View(func(tx *bbolt.Tx) error {
		if v := tx.Bucket(bucket).Get([]byte(key)); v != nil {
			out = append([]byte(nil), v...)
		}
		return nil
	}); err != nil {
		t.Fatalf("读 %s 桶 %s 原始行失败: %v", bucket, key, err)
	}
	return out
}

// 坏 thread_big 行（截断 JSON）不得跳过升级：本事务末尾无条件把 schema_version 推到 2，
// 跳过＝该行永久停在 v1 形态且不再重试；此后任一不载 big 的轻头 save 会按计数把轻头
// 数组置 nil 写回，而 big 仍坏、dirtyBig 不标 → 队列明细（此时盘上唯一可读副本）静默
// 销毁、计数却留 1。修复前必失败依据：旧代码 continue 后轻头行仍带 WakeQueue/PendingSteer
// 数组键（断言 1 红）、LoadBig 对新行 unmarshal 仍失败（断言 2 红）、备份桶里没有记录
// （断言 3 红）。修复后该行先备份坏字节、再用可读的轻头队列重建干净 big 行并重写轻头，
// 升级后自洽、明细可继续消费，且重跑幂等。
func TestUpgradeStateLayoutRebuildsCorruptThreadBig(t *testing.T) {
	dir := t.TempDir()
	legacyHead := threadHeader{
		ID: "th_1", BranchID: "b1", Kind: KindWorker, Title: "坏大字段", Status: StatusSucceeded,
		WakeQueue: []Block{
			{Kind: "done", Name: "th_8", Args: "spawn", Text: "第一条回报"},
			{Kind: "done", Name: "th_9", Args: "spawn", Text: "第二条回报"},
		},
		PendingSteer: []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "待注入"}}, At: "2026-01-01T00:00:00Z"}},
		MessageCount: 3,
	}
	seedV1StateDB(t, dir, map[string]threadHeader{"th_1": legacyHead}, nil)
	corruptBig := []byte(`{"Summary":"旧摘要","Diff":"`)
	seedRawBucketRow(t, dir, bucketThreadBig, "th_1", corruptBig)

	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	// 1. 轻头行：旧数组键已抹掉，计数按数组派生（wake 2 / running bg 0 / steer 1）。
	rawHead := rawBucketRow(t, s, bucketThreads, "th_1")
	var gotHeader map[string]any
	if err := json.Unmarshal(rawHead, &gotHeader); err != nil {
		t.Fatalf("升级后轻头行应为合法 JSON: %v", err)
	}
	for _, legacyKey := range []string{"WakeQueue", "BgJobs", "PendingSteer"} {
		if _, has := gotHeader[legacyKey]; has {
			t.Fatalf("升级后轻头行不应再有数组键 %s: %s", legacyKey, rawHead)
		}
	}
	if gotHeader["WakeQueueCount"] != float64(2) || gotHeader["RunningBgJobs"] != float64(0) ||
		gotHeader["PendingSteerCount"] != float64(1) {
		t.Fatalf("升级后轻头计数应为 2/0/1，实际 %v", gotHeader)
	}

	// 2. thread_big：现在是可解码的新行，队列明细原样可读；坏行里本就解不出的
	//    Summary/Diff/Draft 写零值（不可读，不构成额外损失）。
	big, err := s.LoadBig("th_1")
	if err != nil {
		t.Fatalf("升级后 thread_big 必须可解码，实际失败: %v", err)
	}
	if len(big.WakeQueue) != 2 || big.WakeQueue[1].Text != "第二条回报" ||
		len(big.PendingSteer) != 1 || big.PendingSteer[0].Blocks[0].Text != "待注入" {
		t.Fatalf("轻头队列明细应原样写进 thread_big，实际 %+v", big)
	}
	if big.Summary != "" || len(big.Diff) != 0 || big.Draft != "" {
		t.Fatalf("坏 big 行的 Summary/Diff/Draft 不可读，应为零值，实际 %+v", big)
	}

	// 3. 坏字节留痕：备份桶里能读回原样字节。
	if backup := rawBucketRow(t, s, bucketBigCorrupt, "th_1"); string(backup) != string(corruptBig) {
		t.Fatalf("备份桶应能读回坏 big 原始字节：期望 %q 实际 %q", corruptBig, backup)
	}

	// 4. 模拟后续一次「不载 big 的轻头 save」（engine 的 setStatus/MarkThreadSeen 等路径）：
	//    队列明细必须仍在 thread_big、计数自洽——修复前这里明细已被静默销毁。
	threads, _, err := s.LoadAllMeta()
	if err != nil || len(threads) != 1 {
		t.Fatalf("LoadAllMeta 应为 1 个 Thread，实际 %d err=%v", len(threads), err)
	}
	saved := threads[0]
	saved.Status = StatusRunning
	if err := s.Apply(StateDelta{Threads: []Thread{saved}}); err != nil {
		t.Fatalf("模拟轻头 save 失败: %v", err)
	}
	bigAfter, err := s.LoadBig("th_1")
	if err != nil {
		t.Fatalf("轻头 save 后 thread_big 仍须可读: %v", err)
	}
	if len(bigAfter.WakeQueue) != 2 || len(bigAfter.PendingSteer) != 1 {
		t.Fatalf("轻头 save 不得丢队列明细，实际 %+v", bigAfter)
	}
	threads2, _, err := s.LoadAllMeta()
	if err != nil || len(threads2) != 1 {
		t.Fatalf("轻头 save 后 LoadAllMeta 失败: %v", err)
	}
	if threads2[0].Status != StatusRunning || threads2[0].WakeQueueCount != 2 || threads2[0].PendingSteerCount != 1 {
		t.Fatalf("轻头 save 后计数应仍为 2/1 且状态已更新，实际 %+v", threads2[0])
	}
	rawHeadSaved := rawBucketRow(t, s, bucketThreads, "th_1")
	rawBigSaved := rawBucketRow(t, s, bucketThreadBig, "th_1")
	if err := s.Close(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	// 5. 幂等：二次打开（schema_version 已 2）不再改动任何行。
	s2, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if again := rawBucketRow(t, s2, bucketThreads, "th_1"); string(again) != string(rawHeadSaved) {
		t.Fatalf("幂等升级不应再改轻头行：前 %s 后 %s", rawHeadSaved, again)
	}
	if again := rawBucketRow(t, s2, bucketThreadBig, "th_1"); string(again) != string(rawBigSaved) {
		t.Fatalf("幂等升级不应再改 thread_big 行：前 %s 后 %s", rawBigSaved, again)
	}
	if backup := rawBucketRow(t, s2, bucketBigCorrupt, "th_1"); string(backup) != string(corruptBig) {
		t.Fatalf("幂等升级不应覆盖备份字节：期望 %q 实际 %q", corruptBig, backup)
	}
}

// 轻头队列全空但 thread_big 行损坏：坏行同样不能放过。升级末尾无条件把 schema_version
// 推到 2，跳过＝该行以损坏形态永久停在「已升级」库上，此后 LoadBig 每次报错，
// engine 读侧/写侧只能持续失败且再无备份留痕。修复前必挂：旧代码只在轻头队列非空时才
// 读 thread_big，损坏行既没备份也没重建，升级返回 nil、schema 已到 2。
func TestUpgradeStateLayoutRebuildsCorruptThreadBigWithoutQueue(t *testing.T) {
	dir := t.TempDir()
	seedV1StateDB(t, dir, map[string]threadHeader{
		"th_1": {ID: "th_1", BranchID: "b1", Kind: KindWorker, Title: "空队列坏大字段", Status: StatusSucceeded, MessageCount: 3},
	}, nil)
	corruptBig := []byte(`{"Summary":"盘上摘要","Diff":[1,2`)
	seedRawBucketRow(t, dir, bucketThreadBig, "th_1", corruptBig)

	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	big, err := s.LoadBig("th_1")
	if err != nil {
		t.Fatalf("升级后损坏的 thread_big 行必须被重建为可解码行，实际失败: %v", err)
	}
	if len(big.WakeQueue) != 0 || len(big.BgJobs) != 0 || len(big.PendingSteer) != 0 {
		t.Fatalf("轻头无队列时重建行队列应为空，实际 %+v", big)
	}
	if backup := rawBucketRow(t, s, bucketBigCorrupt, "th_1"); string(backup) != string(corruptBig) {
		t.Fatalf("坏 big 原始字节应备份留痕：期望 %q 实际 %q", corruptBig, backup)
	}
	rawHead := rawBucketRow(t, s, bucketThreads, "th_1")
	rawBig := rawBucketRow(t, s, bucketThreadBig, "th_1")
	// 轻头行只重写为干净形态（无旧数组键），且升级后自洽。
	var gotHeader map[string]any
	if err := json.Unmarshal(rawHead, &gotHeader); err != nil {
		t.Fatalf("升级后轻头行应为合法 JSON: %v", err)
	}
	for _, legacyKey := range []string{"WakeQueue", "BgJobs", "PendingSteer"} {
		if _, has := gotHeader[legacyKey]; has {
			t.Fatalf("升级后轻头行不应再有数组键 %s: %s", legacyKey, rawHead)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	// 幂等：二次打开不再改动任何行。
	s2, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if again := rawBucketRow(t, s2, bucketThreadBig, "th_1"); string(again) != string(rawBig) {
		t.Fatalf("幂等升级不应再改 thread_big 行：前 %s 后 %s", rawBig, again)
	}
	if backup := rawBucketRow(t, s2, bucketBigCorrupt, "th_1"); string(backup) != string(corruptBig) {
		t.Fatalf("幂等升级不应覆盖备份字节：期望 %q 实际 %q", corruptBig, backup)
	}
}

// 旧库（明细数组在轻头行、big 里没有）打开时一次性升级：数组搬进 thread_big、
// 轻头只留计数并删掉旧数组键，盘上原值读出后与升级前一致；升级幂等。
func TestUpgradeStateLayoutMovesQueuesToThreadBig(t *testing.T) {
	dir := t.TempDir()
	legacyHead := threadHeader{
		ID: "th_1", BranchID: "b1", Kind: KindWorker, Title: "旧库", Status: StatusSucceeded,
		WakeQueue: []Block{{Kind: "done", Name: "th_9", Args: "spawn", Text: "子回报"}},
		// 两条登记：1 running + 1 终态 —— 计数只数 running，明细全搬。
		BgJobs: []BackgroundJob{
			{ID: "bg_1", Status: "running", Cmd: "echo hi"},
			{ID: "bg_2", Status: "completed", Cmd: "echo done"},
		},
		PendingSteer: []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "待注入"}}, At: "2026-01-01T00:00:00Z"}},
		MessageCount: 3,
	}
	legacySub := threadHeader{
		ID: "th_2", ParentThreadID: "th_1", BranchID: "b1", Kind: KindWorker, Title: "旧子", Status: StatusSucceeded,
		PendingSteer: []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "子的待注入"}}}},
	}
	seedV1StateDB(t, dir,
		map[string]threadHeader{"th_1": legacyHead, "th_2": legacySub},
		map[string]ThreadBig{"th_1": {Summary: "旧摘要", Diff: []byte(`{"call_id":"c"}`), Draft: `{"type":"doc"}`}},
	)

	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	rawHead := rawBucketRow(t, s, bucketThreads, "th_1")
	// 轻头行：旧数组键已删，只留计数。
	var got map[string]any
	if err := json.Unmarshal(rawHead, &got); err != nil {
		t.Fatalf("升级后轻头行应为合法 JSON: %v", err)
	}
	for _, legacyKey := range []string{"WakeQueue", "BgJobs", "PendingSteer"} {
		if _, has := got[legacyKey]; has {
			t.Fatalf("升级后轻头行不应再有数组键 %s: %s", legacyKey, rawHead)
		}
	}
	if got["WakeQueueCount"] != float64(1) || got["RunningBgJobs"] != float64(1) || got["PendingSteerCount"] != float64(1) {
		t.Fatalf("升级后轻头计数应为 1/1/1（bg 只数 running），实际 %v", got)
	}

	// thread_big 行：数组搬进来了，原有 Summary/Diff/Draft 一字未动。
	big, err := s.LoadBig("th_1")
	if err != nil {
		t.Fatalf("读 thread_big 失败: %v", err)
	}
	if big.Summary != "旧摘要" || string(big.Diff) != `{"call_id":"c"}` || big.Draft != `{"type":"doc"}` {
		t.Fatalf("升级不得改动原有大字段，实际 %+v", big)
	}
	if len(big.WakeQueue) != 1 || big.WakeQueue[0].Name != "th_9" || !strings.Contains(big.WakeQueue[0].Text, "子回报") {
		t.Fatalf("WakeQueue 应原样搬进 thread_big，实际 %+v", big.WakeQueue)
	}
	if len(big.BgJobs) != 2 || big.BgJobs[0].ID != "bg_1" || big.BgJobs[1].Cmd != "echo done" {
		t.Fatalf("BgJobs 应原样搬进 thread_big，实际 %+v", big.BgJobs)
	}
	if len(big.PendingSteer) != 1 || big.PendingSteer[0].Blocks[0].Text != "待注入" || big.PendingSteer[0].At != "2026-01-01T00:00:00Z" {
		t.Fatalf("PendingSteer 应原样搬进 thread_big，实际 %+v", big.PendingSteer)
	}

	// 轻头行读出的元数据：计数对、数组空（明细按需从 thread_big 载入）。
	threads, subs, err := s.LoadAllMeta()
	if err != nil {
		t.Fatalf("LoadAllMeta 失败: %v", err)
	}
	if len(threads) != 1 || len(subs) != 1 {
		t.Fatalf("应为 1 Thread + 1 SubThread，实际 %d + %d", len(threads), len(subs))
	}
	th, sub := threads[0], subs[0]
	if th.WakeQueueCount != 1 || th.RunningBgJobs != 1 || th.PendingSteerCount != 1 {
		t.Fatalf("轻头线程计数应为 1/1/1，实际 %d/%d/%d", th.WakeQueueCount, th.RunningBgJobs, th.PendingSteerCount)
	}
	if th.WakeQueue != nil || th.BgJobs != nil || th.PendingSteer != nil {
		t.Fatalf("启动热路径不应解码队列明细（应为 nil），实际 %+v / %+v / %+v", th.WakeQueue, th.BgJobs, th.PendingSteer)
	}
	if sub.PendingSteerCount != 1 || sub.PendingSteer != nil {
		t.Fatalf("SubThread 计数应为 1 且明细为 nil，实际 count=%d %+v", sub.PendingSteerCount, sub.PendingSteer)
	}
	subBig, err := s.LoadBig("th_2")
	if err != nil {
		t.Fatalf("读 SubThread thread_big 失败: %v", err)
	}
	if len(subBig.PendingSteer) != 1 || subBig.PendingSteer[0].Blocks[0].Text != "子的待注入" {
		t.Fatalf("SubThread 待注入队列应原样搬进 thread_big，实际 %+v", subBig.PendingSteer)
	}

	// 载入后回到内存本体（等价 engine 的 ensureBig 路径）：明细与升级前一致，计数仍自洽。
	th.ApplyBig(big)
	if len(th.WakeQueue) != 1 || th.WakeQueue[0].Name != "th_9" || th.WakeQueueCount != 1 ||
		th.RunningBgJobs != 1 || len(th.BgJobs) != 2 || th.PendingSteerCount != 1 || len(th.PendingSteer) != 1 {
		t.Fatalf("载入后明细/计数应与升级前一致，实际 %+v", th)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	// 幂等：再打开一次，升级不再跑（轻头行一字未变，数据仍完整）。
	s2, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if again := rawBucketRow(t, s2, bucketThreads, "th_1"); string(again) != string(rawHead) {
		t.Fatalf("幂等升级不应再改轻头行：前 %s 后 %s", rawHead, again)
	}
	if big2, err := s2.LoadBig("th_1"); err != nil || len(big2.WakeQueue) != 1 || len(big2.BgJobs) != 2 {
		t.Fatalf("幂等升级后 thread_big 应完好，实际 %+v err=%v", big2, err)
	}
}

// 坏轻头行一律中止升级并回滚：跳过坏行会把 schema_version 推到 2 而该行永久停在 v1 形态
// （运维修好后也不再升级，后续轻头 save 静默抹掉队列明细）。修前必挂：旧代码跳过坏行、
// 打开成功且 schema 已到 2。
func TestUpgradeStateLayoutRejectsCorruptHeadRow(t *testing.T) {
	dir := t.TempDir()
	seedV1StateDB(t, dir, map[string]threadHeader{"th_1": {ID: "th_1", Kind: KindWorker, Title: "好行", Status: StatusPending}}, nil)
	seedRawBucketRow(t, dir, bucketThreads, "th_2", []byte(`{"ID":"th_2"`)) // 截断 JSON
	if s, err := OpenStateStore(dir); err == nil {
		_ = s.Close()
		t.Fatalf("坏轻头行必须让升级失败，实际打开成功")
	}
	// 事务已回滚（schema 仍是 1）：修好该行后重开自动重跑升级，轻头数组搬进 big。
	good := []byte(`{"ID":"th_2","Kind":"worker","Status":"pending","WakeQueue":[{"Kind":"done","Text":"回报"}]}`)
	seedRawBucketRow(t, dir, bucketThreads, "th_2", good)
	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("修好坏行后重开应成功: %v", err)
	}
	defer func() { _ = s.Close() }()
	var gotHead map[string]any
	if err := json.Unmarshal(rawBucketRow(t, s, bucketThreads, "th_2"), &gotHead); err != nil {
		t.Fatalf("升级后轻头行应为合法 JSON: %v", err)
	}
	if _, has := gotHead["WakeQueue"]; has {
		t.Fatalf("升级后轻头行不应再有数组键 WakeQueue（有计数键除外）: %v", gotHead)
	}
	if big, err := s.LoadBig("th_2"); err != nil || len(big.WakeQueue) != 1 {
		t.Fatalf("升级应把 th_2 队列明细搬进 thread_big，实际 %+v err=%v", big, err)
	}
}

// key 是权威 ID：行内 ID 与 key 不符时升级以 key 修正，升级后 LoadAllMeta 正常且队列明细不丢。
func TestUpgradeStateLayoutFixesMismatchedIDToKey(t *testing.T) {
	dir := t.TempDir()
	head := threadHeader{
		ID: "th_9", Kind: KindWorker, Title: "ID 不符", Status: StatusSucceeded,
		WakeQueue:    []Block{{Kind: "done", Name: "th_8", Args: "spawn", Text: "回报"}},
		MessageCount: 1,
	}
	seedV1StateDB(t, dir, map[string]threadHeader{"th_1": head}, nil)
	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("升级打开失败: %v", err)
	}
	defer func() { _ = s.Close() }()
	threads, _, err := s.LoadAllMeta()
	if err != nil {
		t.Fatalf("升级后 LoadAllMeta 应成功（行内 ID 已按 key 修正）: %v", err)
	}
	if len(threads) != 1 || threads[0].ID != "th_1" {
		t.Fatalf("行内 ID 应以 key 修正为 th_1，实际 %+v", threads)
	}
	if big, err := s.LoadBig("th_1"); err != nil || len(big.WakeQueue) != 1 {
		t.Fatalf("升级应把队列明细搬进 thread_big，实际 %+v err=%v", big, err)
	}
}

// v1 库（c41a784 引入 id_high_water 之前建的）多半没有高水位键或水位低于行最大号，
// 升级 v2 必须同事务按行补齐高水位：删最大号后若水位缺失，重启 LoadThreads 只按剩余行
// 播种 idSeq，新线程会复用已删线程的号、消息追加进别人的流。
// 修前必红依据：旧 upgradeStateLayout 只把 schema_version 推到 2、从不写 id_high_water，
// 打开后 IDHighWater() 返回 -1（断言 1 红）；删 th_7 再重启后水位仍 -1（断言 2 红）。
func TestUpgradeStateLayoutBackfillsIDHighWater(t *testing.T) {
	dir := t.TempDir()
	seedV1StateDB(t, dir, map[string]threadHeader{
		"th_3": {ID: "th_3", BranchID: "b1", Kind: KindWorker, Title: "三", Status: StatusSucceeded},
		"th_7": {ID: "th_7", BranchID: "b1", Kind: KindWorker, Title: "七", Status: StatusSucceeded},
	}, nil)

	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	if hw, herr := s.IDHighWater(); herr != nil || hw != 7 {
		t.Fatalf("升级应把高水位补齐为行最大号 7，实际 %d err=%v", hw, herr)
	}
	// 删最大号：Apply 的 delta 无 Thread，bumpIDHighWater(-1) 不动水位，全靠升级补的那份守住。
	if err := s.Apply(StateDelta{DeleteThreads: []string{"th_7"}}); err != nil {
		t.Fatalf("删 th_7 失败: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	s2, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("重开状态库失败: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if hw, herr := s2.IDHighWater(); herr != nil || hw != 7 {
		t.Fatalf("删最大号后高水位必须仍守 7（不复号），实际 %d err=%v", hw, herr)
	}
	threads, _, err := s2.LoadAllMeta()
	if err != nil || len(threads) != 1 || threads[0].ID != "th_3" {
		t.Fatalf("删 th_7 后应只剩 th_3，实际 %+v err=%v", threads, err)
	}
}

// 升级只升不降：库里已有更高高水位（已被写过，如行曾到过 20）时，升级按行最大号算出的 3
// 不得把 20 覆盖回去——降水位会让删掉的 th_20 及其之后被复用。
func TestUpgradeStateLayoutKeepsHigherIDHighWater(t *testing.T) {
	dir := t.TempDir()
	seedV1StateDB(t, dir, map[string]threadHeader{
		"th_3": {ID: "th_3", BranchID: "b1", Kind: KindWorker, Title: "三", Status: StatusSucceeded},
	}, nil)
	seedRawBucketRow(t, dir, bucketMeta, metaIDHighWater, []byte("20"))

	s, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	defer func() { _ = s.Close() }()
	if hw, herr := s.IDHighWater(); herr != nil || hw != 20 {
		t.Fatalf("已有更高高水位 20 不得被升级降下去，实际 %d err=%v", hw, herr)
	}
}

// 既有水位损坏（不可解析）时升级必须中止：bumpIDHighWater 若拿行最大号静默覆盖，
// 读不懂的旧水位（可能远大于现有行）就被悄悄降成 3，放出一个本应被 IDHighWater fail-fast 挡住的复号口子。
func TestUpgradeStateLayoutRejectsCorruptIDHighWater(t *testing.T) {
	dir := t.TempDir()
	seedV1StateDB(t, dir, map[string]threadHeader{
		"th_3": {ID: "th_3", BranchID: "b1", Kind: KindWorker, Title: "三", Status: StatusSucceeded},
	}, nil)
	seedRawBucketRow(t, dir, bucketMeta, metaIDHighWater, []byte("abc"))
	if s, err := OpenStateStore(dir); err == nil {
		_ = s.Close()
		t.Fatalf("既有水位损坏时升级必须失败，实际打开成功")
	}
}

// 盘上库版本高于代码版本时必须 fail-fast 拒绝打开：旧实现只判 ==，把 "3" 当未升级库
// 走 v1→v2 重写（lightHeader 结构体往返丢未知键），末尾还把版本写回 "2"＝降级覆盖新版库。
// 修前必红依据：OpenStateStore 返回 nil（断言 1 红）、schema_version 与轻头行字节被改写（断言 2 红）。
func TestUpgradeStateLayoutRejectsNewerSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	seedV1StateDB(t, dir, map[string]threadHeader{
		"th_1": {
			ID: "th_1", BranchID: "b1", Kind: KindWorker, Title: "新版库", Status: StatusSucceeded,
			WakeQueue:    []Block{{Kind: "done", Name: "th_9", Args: "spawn", Text: "新版队列"}},
			MessageCount: 1,
		},
	}, nil)
	const newer = "3"
	seedRawBucketRow(t, dir, bucketMeta, metaSchemaVersion, []byte(newer))

	// 全库字节快照：拒绝打开时不仅 schema_version，任何桶任何行都不许被改写。
	snapshot := func() map[string]map[string][]byte {
		t.Helper()
		db, err := bbolt.Open(filepath.Join(dir, stateDBName), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("打开快照句柄失败: %v", err)
		}
		defer func() { _ = db.Close() }()
		out := map[string]map[string][]byte{}
		if err := db.View(func(tx *bbolt.Tx) error {
			return tx.ForEach(func(bucket []byte, b *bbolt.Bucket) error {
				rows := map[string][]byte{}
				if err := b.ForEach(func(k, v []byte) error {
					rows[string(k)] = append([]byte(nil), v...)
					return nil
				}); err != nil {
					return err
				}
				out[string(bucket)] = rows
				return nil
			})
		}); err != nil {
			t.Fatalf("读全库快照失败: %v", err)
		}
		return out
	}
	before := snapshot()
	if got := string(before[string(bucketMeta)][metaSchemaVersion]); got != newer {
		t.Fatalf("快照 schema_version 应为 %s，实际 %q", newer, got)
	}

	s, err := OpenStateStore(dir)
	if err == nil {
		_ = s.Close()
		t.Fatalf("库版本 %s 高于代码版本时必须拒绝打开，实际打开成功", newer)
	}
	if !strings.Contains(err.Error(), "高于") {
		t.Fatalf("错误须说明库版本高于代码版本，实际 %v", err)
	}
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("拒绝打开不得改写库内 schema_version 与任何行：前 %v 后 %v", before, after)
	}
}
