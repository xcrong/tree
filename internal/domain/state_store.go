// Package domain 的 bbolt 元数据状态库：线程轻头、大字段、Branch、边注评论集中落在 tree.db。
// 消息流 thread.jsonl、附件、产物仍留文件，避免启动/退出重写全量 meta.json。
package domain

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"go.etcd.io/bbolt"
)

var (
	bucketThreads      = []byte("threads")
	bucketThreadBig    = []byte("thread_big")
	bucketBranches     = []byte("branches")
	bucketComments     = []byte("comments")
	bucketMeta         = []byte("meta")
	bucketToolUse      = []byte("tool_use")
	bucketToolUseDaily = []byte("tool_use_daily")
	bucketTurnUse      = []byte("turn_use")
	// bucketBigCorrupt 存放布局升级时读不出来的 thread_big 行原始字节（键=线程 ID）：
	// 坏行必须被重建成自洽状态才能升级，但原字节要留痕供运维追溯，故单独一个桶，
	// 不污染 thread_big 主数据（主数据必须是可解码的新行）。
	bucketBigCorrupt = []byte("thread_big_corrupt")
)

const (
	stateDBName            = "tree.db"
	metaSchemaVersion      = "schema_version"
	metaLegacyMigratedAt   = "legacy_migrated_at"
	metaLegacyMigratedFrom = "legacy_migrated_from"
	// metaIDHighWater 是 th_N 序列的单调高水位（整数字符串）：与线程行同事务推进，只增不减。
	// 没有它时 ID 只能从现存行推算，删掉最大号/库读成空集后新线程会重号，追加进别人的消息流。
	metaIDHighWater = "id_high_water"
	// metaInstanceSalt 是本机实例的随机盐（32 位十六进制）：派生对外会话标识时混进 th_ ID，
	// 否则两台机器的 th_7 会派生出同一个会话 id（共用同一网关时掉进同一个渠道亲和桶）。
	// 首次读时生成并落盘，之后恒定（不随重启变）。
	metaInstanceSalt = "instance_salt"
	// stateSchemaVersion 是状态库布局版本（见 state_upgrade.go）：1 明细数组在轻头行，
	// 2 明细数组搬进 thread_big、轻头只留计数。按整数比较，高于本版本的库必须拒绝打开。
	stateSchemaVersion = 2
)

// StateStore 是一次 OpenStateStore 的句柄；bbolt.DB 自身保证并发事务串行化。
// 同 key 的多次打开共享同一个 *bbolt.DB（见 stateStoreRef），但每个句柄各自记「是否已关」：
// 否则两个调用方共用一个指针时，任一方 Close 两次就把别人的引用也扣掉了。
type StateStore struct {
	db  *bbolt.DB
	key string
	// closed 是本句柄的幂等标记（stateStoreMu 保护）：重复 Close 直接 no-op，不再扣共享项 refs。
	closed bool
}

// 同进程按规范化目录共享一个 bbolt 句柄：bbolt 独占 flock，重复打开同一目录
// 会卡 Timeout 后失败；引用计数归零才真关。
// 记 db 而非某个代表句柄：Close 比「map 里是不是我打开的这同一个库」来防旧句柄误关新库。
type stateStoreRef struct {
	db   *bbolt.DB
	refs int
}

var (
	stateStoreMu sync.Mutex
	stateStores  = map[string]*stateStoreRef{}
)

// canonicalStateDirKey 把状态目录规范成共享表 key：绝对路径 + 解析符号链接后的真实路径。
// macOS /var 实为 /private/var、软链目录、dir/../dir 等别名必须归到同一 key，否则同一物理目录
// 被当成两个库：第二次 bbolt.Open 撞自己独占的 flock 卡 5s 超时失败。
// 调用前目录已 MkdirAll，EvalSymlinks 一般能成功；失败（权限/异常路径）回退 Clean(abs) 并告警——
// 宁可失去别名归一，也不能因此打不开状态库。
func canonicalStateDirKey(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("规范化状态目录失败: %w", err)
	}
	abs = filepath.Clean(abs)
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		slog.Warn("状态目录真实路径解析失败，回退绝对路径作共享 key", "dir", dir, "err", errText(err))
		return abs, nil
	}
	return filepath.Clean(real), nil
}

// ThreadBig 是单独存放的大字段与队列明细，避免 LoadAllMeta 解码 36MB 级 JSON 与大数组：
// Summary/Diff/Draft 是大字段，WakeQueue/BgJobs/PendingSteer 是可以很大的明细数组
// （PendingSteer 每条是整条 user 消息）；轻头行只留计数，big 未载入时只有计数可信。
type ThreadBig struct {
	Summary      string
	Diff         []byte
	Draft        string
	WakeQueue    []Block
	BgJobs       []BackgroundJob
	PendingSteer []Message
}

// StateDelta 是一次事务内合并提交的变更集合。
// Big 缺键表示保持原值不动；DeleteThreads/DeleteBranches 只删库内记录，不删磁盘目录。
type StateDelta struct {
	Threads        []Thread
	SubThreads     []SubThread
	Big            map[string]ThreadBig
	Branches       []Branch
	Comments       map[string][]Comment
	DeleteThreads  []string
	DeleteBranches []string
}

// OpenStateStore 打开 dir/tree.db；库中无完成标记时先做一次性存量迁移（见 state_migrate.go）。
// 每次调用返回独立句柄（同 key 共享底层 *bbolt.DB，引用计数 +1），调用方各自负责 Close。
func OpenStateStore(dir string) (*StateStore, error) {
	if dir == "" {
		return nil, fmt.Errorf("存储目录为空")
	}
	// 建目录提前到共享表查询之前：EvalSymlinks 要路径各级真实存在才解析得出真实路径，
	// 而 key 必须用真实路径（/var/x 与 /private/var/x 是同一物理目录）。
	// 正常路径语义与原实现等价（原来也是查不到共享项就建目录），MkdirAll 对已存在目录是 no-op。
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("建状态目录失败: %w", err)
	}
	key, err := canonicalStateDirKey(dir)
	if err != nil {
		return nil, err
	}
	stateStoreMu.Lock()
	defer stateStoreMu.Unlock()
	if r := stateStores[key]; r != nil {
		r.refs++
		return &StateStore{db: r.db, key: key}, nil
	}
	db, err := bbolt.Open(filepath.Join(dir, stateDBName), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("打开状态库失败: %w", err)
	}
	s := &StateStore{db: db, key: key}
	// 版本门禁必须在任何写事务之前：比代码更新的库一律 fail-fast 拒绝打开，
	// 绝不能被 ensureBuckets / legacy 迁移 / 布局升级改写或降级。
	ver, err := s.schemaVersion()
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := rejectNewerSchemaVersion(ver); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.ensureBuckets(); err != nil {
		_ = db.Close()
		return nil, err
	}
	migrated, err := s.legacyMigrated()
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	// TODO(legacy-migration): 与 state_migrate.go 一同在 3 个 release 后删除（见该文件头注删除清单）。
	if !migrated {
		if err := s.migrateLegacy(dir); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("存量状态迁移失败: %w", err)
		}
	}
	// 布局升级（幂等）：旧库把队列明细留在轻头行，打开时一次性搬进 thread_big，失败不破坏旧数据。
	if err := s.upgradeStateLayout(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("状态库布局升级失败: %w", err)
	}
	stateStores[key] = &stateStoreRef{db: db, refs: 1}
	return s, nil
}

// Close 释放本句柄：同 key 还有别的打开句柄时递减引用计数，归零才真关 bbolt。
// 同一句柄重复 Close 幂等（closed 标记在锁内判，不再扣计数）；共享表项已指向别的 db
// （旧句柄在库被关掉、同 key 新库打开之后才 Close）时什么都不做，不碰新库的引用。
func (s *StateStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	stateStoreMu.Lock()
	defer stateStoreMu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	r := stateStores[s.key]
	if r == nil || r.db != s.db {
		return nil
	}
	if r.refs > 1 {
		r.refs--
		return nil
	}
	delete(stateStores, s.key)
	return s.db.Close()
}

func (s *StateStore) ensureBuckets() error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		for _, name := range [][]byte{bucketThreads, bucketThreadBig, bucketBranches, bucketComments, bucketMeta, bucketBigCorrupt, bucketToolUse, bucketToolUseDaily, bucketTurnUse} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return fmt.Errorf("建桶 %s 失败: %w", name, err)
			}
		}
		return nil
	})
}

// legacyMigrated 以 meta 桶的完成标记为准：标记缺失即视为未完成，重跑迁移。
func (s *StateStore) legacyMigrated() (bool, error) {
	var ok bool
	err := s.db.View(func(tx *bbolt.Tx) error {
		ok = tx.Bucket(bucketMeta).Get([]byte(metaLegacyMigratedAt)) != nil
		return nil
	})
	return ok, err
}

// bumpIDHighWater 在给定写事务内把线程 ID 高水位推到 max(现值, n)，n<0 表示本批无有效 ID。
// 必须与线程行写入同一事务：行落盘则高水位必已涨，进程崩溃也不会留下「行在而水位漏涨」。
func bumpIDHighWater(meta *bbolt.Bucket, n int) error {
	if n < 0 {
		return nil
	}
	if raw := meta.Get([]byte(metaIDHighWater)); raw != nil {
		old, err := strconv.Atoi(string(raw))
		if err != nil {
			// 既有水位损坏不得拿本次 n 静默覆盖：IDHighWater 读它时 fail-fast（宁可启动失败也不重号），
			// 这里若改写会把读不懂的旧水位悄悄降成行最大号，放出一个本应被挡住的复号口子。
			return fmt.Errorf("线程 ID 高水位损坏 %q: %w", raw, err)
		}
		if old >= n {
			return nil
		}
	}
	return meta.Put([]byte(metaIDHighWater), []byte(strconv.Itoa(n)))
}

// IDHighWater 返回线程 ID 高水位；无记录返回 -1（老库还没写过线程行）。
// 值不可解析按错误返回：读不出水位就无法保证 ID 不复用，宁可启动失败也不重号。
func (s *StateStore) IDHighWater() (int, error) {
	n := -1
	err := s.db.View(func(tx *bbolt.Tx) error {
		raw := tx.Bucket(bucketMeta).Get([]byte(metaIDHighWater))
		if raw == nil {
			return nil
		}
		v, perr := strconv.Atoi(string(raw))
		if perr != nil {
			return fmt.Errorf("线程 ID 高水位损坏 %q: %w", raw, perr)
		}
		n = v
		return nil
	})
	if err != nil {
		return -1, err
	}
	return n, nil
}

// InstanceSalt 返回本实例的随机盐（32 位十六进制）；库里没有则生成并落盘（同一写事务内完成，
// 并发读到的都是同一个值）。落盘后的值跨重启不变，删库/换目录才会换（对外会话标识随之换新）。
func (s *StateStore) InstanceSalt() (string, error) {
	salt := ""
	err := s.db.Update(func(tx *bbolt.Tx) error {
		meta := tx.Bucket(bucketMeta)
		if raw := meta.Get([]byte(metaInstanceSalt)); len(raw) > 0 {
			salt = string(raw)
			return nil
		}
		buf := make([]byte, 16)
		if _, rerr := rand.Read(buf); rerr != nil {
			return fmt.Errorf("生成实例盐失败: %w", rerr)
		}
		salt = hex.EncodeToString(buf)
		return meta.Put([]byte(metaInstanceSalt), []byte(salt))
	})
	if err != nil {
		return "", err
	}
	return salt, nil
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// lightHeader 抹掉大字段与队列明细，只保留轻头：Summary/Diff/Draft 与三个队列数组仅由
// thread_big 承载，轻头只留计数。计数缺位（旧盘/存量迁移来源只有数组）时就地按数组派生，
// 让任何来源写进状态库的轻头行计数都正确。PreArchiveStatus/ArchiveID/PauseRequested 是
// 归档与暂停判定的真相，随轻头原样保留（取消归档无需懒载 thread_big）。
func lightHeader(h threadHeader) threadHeader {
	h.Summary, h.Diff, h.Draft = "", nil, ""
	h.WakeQueueCount, h.RunningBgJobs, h.PendingSteerCount = headerQueueCounts(h)
	h.WakeQueue, h.BgJobs, h.PendingSteer = nil, nil, nil
	return h
}

// BigOfThread 取 Thread 的 thread_big 行内容（大字段 + 队列明细）：落盘与迁移共用这一处映射，
// 免得字段增删时漏搬。
func BigOfThread(t Thread) ThreadBig {
	return ThreadBig{
		Summary: t.Summary, Diff: t.Diff, Draft: t.Draft,
		WakeQueue: t.WakeQueue, BgJobs: t.BgJobs, PendingSteer: t.PendingSteer,
	}
}

// BigOfSubThread 口径同 BigOfThread（SubThread 没有 WakeQueue/BgJobs）。
func BigOfSubThread(s SubThread) ThreadBig {
	return ThreadBig{
		Summary: s.Summary, Diff: s.Diff, Draft: s.Draft,
		PendingSteer: s.PendingSteer,
	}
}

// bigOfHeader 从旧格式轻头行取大字段 + 队列明细，供存量迁移（legacy meta.json / v1 库升级）落 thread_big。
func bigOfHeader(h threadHeader) ThreadBig {
	return ThreadBig{
		Summary: h.Summary, Diff: h.Diff, Draft: h.Draft,
		WakeQueue: h.WakeQueue, BgJobs: h.BgJobs, PendingSteer: h.PendingSteer,
	}
}

// ApplyBig 把 thread_big 行灌回内存本体，并由载入后的数组重算计数：载入后数组是权威，
// 计数只是镜像（轻头行里的计数从此只作交叉校验）。
// 轻头计数比载入的明细多＝thread_big 行缺失或损坏（明细真丢了）：留痕告警，仍以数组为准。
func (t *Thread) ApplyBig(big ThreadBig) {
	if t.WakeQueueCount > len(big.WakeQueue) || t.RunningBgJobs > CountRunningBgJobs(big.BgJobs) ||
		t.PendingSteerCount > len(big.PendingSteer) {
		slog.Warn("Thread 队列明细少于轻头计数，以明细为准",
			"thread", t.ID, "wakeQueueCount", t.WakeQueueCount, "runningBgJobs", t.RunningBgJobs,
			"pendingSteerCount", t.PendingSteerCount)
	}
	t.Summary, t.Diff, t.Draft = big.Summary, big.Diff, big.Draft
	t.WakeQueue, t.BgJobs, t.PendingSteer = big.WakeQueue, big.BgJobs, big.PendingSteer
	t.SyncQueueCounts()
}

// ApplyBig 口径同 Thread.ApplyBig。
func (s *SubThread) ApplyBig(big ThreadBig) {
	if s.PendingSteerCount > len(big.PendingSteer) {
		slog.Warn("SubThread 队列明细少于轻头计数，以明细为准",
			"thread", s.ID, "pendingSteerCount", s.PendingSteerCount)
	}
	s.Summary, s.Diff, s.Draft = big.Summary, big.Diff, big.Draft
	s.PendingSteer = big.PendingSteer
	s.SyncQueueCounts()
}

func isEmptyDelta(d StateDelta) bool {
	return len(d.Threads) == 0 && len(d.SubThreads) == 0 && len(d.Big) == 0 &&
		len(d.Branches) == 0 && len(d.Comments) == 0 &&
		len(d.DeleteThreads) == 0 && len(d.DeleteBranches) == 0
}

// Apply 在单个 bbolt 写事务内提交整批变更；空 delta 直接 no-op。
func (s *StateStore) Apply(d StateDelta) error {
	if isEmptyDelta(d) {
		return nil
	}
	for i := range d.Threads {
		if err := validThreadID(d.Threads[i].ID); err != nil {
			return err
		}
	}
	for i := range d.SubThreads {
		if err := validThreadID(d.SubThreads[i].ID); err != nil {
			return err
		}
	}
	for id := range d.Big {
		if err := validThreadID(id); err != nil {
			return err
		}
	}
	for i := range d.Branches {
		if err := validBranchID(d.Branches[i].ID); err != nil {
			return err
		}
	}
	for id := range d.Comments {
		if err := validThreadID(id); err != nil {
			return err
		}
	}
	for _, id := range d.DeleteThreads {
		if err := validThreadID(id); err != nil {
			return err
		}
	}
	for _, id := range d.DeleteBranches {
		if err := validBranchID(id); err != nil {
			return err
		}
	}

	return s.db.Update(func(tx *bbolt.Tx) error {
		bThreads := tx.Bucket(bucketThreads)
		bBig := tx.Bucket(bucketThreadBig)
		bBranches := tx.Bucket(bucketBranches)
		bComments := tx.Bucket(bucketComments)

		putJSON := func(b *bbolt.Bucket, key string, v any) error {
			raw, err := json.Marshal(v)
			if err != nil {
				return fmt.Errorf("状态编码失败 %s: %w", key, err)
			}
			return b.Put([]byte(key), raw)
		}
		for i := range d.Threads {
			t := d.Threads[i]
			if err := putJSON(bThreads, t.ID, lightHeader(headerOfThread(t))); err != nil {
				return err
			}
		}
		for i := range d.SubThreads {
			sub := d.SubThreads[i]
			if err := putJSON(bThreads, sub.ID, lightHeader(headerOfSubThread(sub))); err != nil {
				return err
			}
		}
		// 高水位与本批行同事务推进（不另起事务、不异步），只增不减：删行不回落，
		// LoadThreads 播种 idSeq 时据它挡住 ID 复用。
		if err := bumpIDHighWater(tx.Bucket(bucketMeta), MaxThreadNum(d.Threads, d.SubThreads)); err != nil {
			return err
		}
		for id, big := range d.Big {
			if err := putJSON(bBig, id, big); err != nil {
				return err
			}
		}
		for i := range d.Branches {
			if err := putJSON(bBranches, d.Branches[i].ID, branchFileOf(d.Branches[i])); err != nil {
				return err
			}
		}
		for id, cs := range d.Comments {
			if len(cs) == 0 {
				if err := bComments.Delete([]byte(id)); err != nil {
					return err
				}
				continue
			}
			sorted := append([]Comment(nil), cs...)
			sortComments(sorted)
			if err := putJSON(bComments, id, sorted); err != nil {
				return err
			}
		}
		// 删除放在写入之后：同批里既有删除又有陈旧更新时，删除意图优先，避免已删线程被复活。
		for _, id := range d.DeleteThreads {
			key := []byte(id)
			for _, b := range []*bbolt.Bucket{bThreads, bBig, bComments} {
				if err := b.Delete(key); err != nil {
					return err
				}
			}
		}
		for _, id := range d.DeleteBranches {
			if err := bBranches.Delete([]byte(id)); err != nil {
				return err
			}
		}
		return nil
	})
}

// LoadAllMeta 读轻头行，语义与 legacy LoadAllMeta 一致（Messages/大字段/队列明细空，
// MessageCount 与三个队列计数来自库）：启动热路径不解码大数组与队列明细。
// 桶 key 是行的权威 ID：key 必须过 validThreadID 且必须等于行内 ID（空 key/空 ID 同损坏）。
// 任何一行损坏都返回带行 key 与原因的 error，绝不 warn 后跳过：跳过会让上层把该 Thread 当成
// 「盘上不存在」→ cleanBranchFile/cleanThreadChildren 把它从 Branch.ThreadIDs/Thread.Children
// 剪掉 → 此后任意一次 save 把剪过的列表回写，关联永久丢失（原本只是那行读不出，数据还在库）。
// 返错则启动失败、内存不建立、零剪枝零回写，DB 原样保留，修好坏行重启即可恢复。
func (s *StateStore) LoadAllMeta() ([]Thread, []SubThread, error) {
	var threads []Thread
	var subs []SubThread
	err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketThreads).ForEach(func(k, v []byte) error {
			key := string(k)
			if verr := validThreadID(key); verr != nil {
				return fmt.Errorf("状态库轻头行 key 非法 %q: %w", key, verr)
			}
			var h threadHeader
			if uerr := json.Unmarshal(v, &h); uerr != nil {
				return fmt.Errorf("状态库轻头行 %s 解码失败: %w", key, uerr)
			}
			if h.ID != key {
				return fmt.Errorf("状态库轻头行 %s 损坏: 行内 ID %q 与 key 不符", key, h.ID)
			}
			h.Kind = NormalizeThreadKind(h.Kind)
			if h.ParentThreadID == "" {
				threads = append(threads, h.thread(nil))
			} else {
				subs = append(subs, h.subThread(nil))
			}
			return nil
		})
	})
	if err != nil {
		return nil, nil, err
	}
	cleanThreadChildren(threads, subs)
	sort.Slice(threads, func(i, j int) bool { return CompareThreadID(threads[i].ID, threads[j].ID) < 0 })
	sort.Slice(subs, func(i, j int) bool { return CompareThreadID(subs[i].ID, subs[j].ID) < 0 })
	return threads, subs, nil
}

// LoadBig 取单个线程的大字段；无记录=零值不报错。
func (s *StateStore) LoadBig(id string) (ThreadBig, error) {
	if err := validThreadID(id); err != nil {
		return ThreadBig{}, err
	}
	var big ThreadBig
	err := s.db.View(func(tx *bbolt.Tx) error {
		v := tx.Bucket(bucketThreadBig).Get([]byte(id))
		if v == nil {
			return nil
		}
		return json.Unmarshal(v, &big)
	})
	return big, err
}

// LoadBranches 语义与 legacy LoadBranches 一致：按 present/owners 剪枝并按 br_N 排序。
// key 校验与坏行政策同 LoadAllMeta（key 是权威 ID、必须过 validBranchID 且等于行内 ID；
// 坏行返回 error 不返回部分列表）——跳过一个 Branch 行等于把这个 Branch 从内存里抹掉，
// 随后的回写会连带丢掉它挂的关联。present/owners 剪枝本身保留，只剪「真缺盘/真改挂」的残留。
func (s *StateStore) LoadBranches(present map[string]bool, owners map[string]string) ([]Branch, error) {
	var out []Branch
	err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketBranches).ForEach(func(k, v []byte) error {
			key := string(k)
			if verr := validBranchID(key); verr != nil {
				return fmt.Errorf("状态库 Branch 行 key 非法 %q: %w", key, verr)
			}
			var bf branchFile
			if uerr := json.Unmarshal(v, &bf); uerr != nil {
				return fmt.Errorf("状态库 Branch 行 %s 解码失败: %w", key, uerr)
			}
			if bf.ID != key {
				return fmt.Errorf("状态库 Branch 行 %s 损坏: 行内 ID %q 与 key 不符", key, bf.ID)
			}
			out = append(out, cleanBranchFile(bf, present, owners))
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return CompareBranchID(out[i].ID, out[j].ID) < 0 })
	return out, nil
}

// LoadComments 语义与 legacy LoadComments 一致：缺记录=空，排序同口径。
func (s *StateStore) LoadComments(threadID string) ([]Comment, error) {
	if err := validThreadID(threadID); err != nil {
		return nil, err
	}
	var comments []Comment
	err := s.db.View(func(tx *bbolt.Tx) error {
		v := tx.Bucket(bucketComments).Get([]byte(threadID))
		if v == nil {
			return nil
		}
		return json.Unmarshal(v, &comments)
	})
	if err != nil {
		return nil, fmt.Errorf("Thread %s 评论解码失败: %w", threadID, err)
	}
	sortComments(comments)
	return comments, nil
}
