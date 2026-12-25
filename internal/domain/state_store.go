// Package domain 的 bbolt 元数据状态库：线程轻头、大字段、Branch、边注评论集中落在 tree.db。
// 消息流 thread.jsonl、附件、产物仍留文件，避免启动/退出重写全量 meta.json。
package domain

import (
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
	bucketThreads   = []byte("threads")
	bucketThreadBig = []byte("thread_big")
	bucketBranches  = []byte("branches")
	bucketComments  = []byte("comments")
	bucketMeta      = []byte("meta")
)

const (
	stateDBName            = "tree.db"
	metaSchemaVersion      = "schema_version"
	metaLegacyMigratedAt   = "legacy_migrated_at"
	metaLegacyMigratedFrom = "legacy_migrated_from"
	// metaIDHighWater 是 th_N 序列的单调高水位（整数字符串）：与线程行同事务推进，只增不减。
	// 没有它时 ID 只能从现存行推算，删掉最大号/库读成空集后新线程会重号，追加进别人的消息流。
	metaIDHighWater    = "id_high_water"
	stateSchemaVersion = "1"
)

// StateStore 是单文件 bbolt 状态库；bbolt.DB 自身保证并发事务串行化。
type StateStore struct {
	db  *bbolt.DB
	key string
}

// 同进程按规范化目录共享一个 bbolt 句柄：bbolt 独占 flock，重复打开同一目录
// 会卡 Timeout 后失败；引用计数归零才真关。
type stateStoreRef struct {
	s    *StateStore
	refs int
}

var (
	stateStoreMu sync.Mutex
	stateStores  = map[string]*stateStoreRef{}
)

// ThreadBig 是单独存放的大字段，避免 LoadAllMeta 解码 36MB 级 JSON。
type ThreadBig struct {
	Summary string
	Diff    []byte
	Draft   string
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
func OpenStateStore(dir string) (*StateStore, error) {
	if dir == "" {
		return nil, fmt.Errorf("存储目录为空")
	}
	key, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("规范化状态目录失败: %w", err)
	}
	key = filepath.Clean(key)
	stateStoreMu.Lock()
	defer stateStoreMu.Unlock()
	if r := stateStores[key]; r != nil {
		r.refs++
		return r.s, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("建状态目录失败: %w", err)
	}
	db, err := bbolt.Open(filepath.Join(dir, stateDBName), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("打开状态库失败: %w", err)
	}
	s := &StateStore{db: db, key: key}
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
	stateStores[key] = &stateStoreRef{s: s, refs: 1}
	return s, nil
}

// Close 递减引用计数，归零才真关 bbolt；重复 Close 幂等。
func (s *StateStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	stateStoreMu.Lock()
	defer stateStoreMu.Unlock()
	r := stateStores[s.key]
	if r == nil || r.s != s {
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
		for _, name := range [][]byte{bucketThreads, bucketThreadBig, bucketBranches, bucketComments, bucketMeta} {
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
		if old, err := strconv.Atoi(string(raw)); err == nil && old >= n {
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

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// lightHeader 抹掉大字段，只保留轻头；Summary/Diff/Draft 仅由 thread_big 承载。
func lightHeader(h threadHeader) threadHeader {
	h.Summary = ""
	h.Diff = nil
	h.Draft = ""
	return h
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

// LoadAllMeta 读轻头行，语义与 legacy LoadAllMeta 一致（Messages/大字段空，MessageCount 来自库）。
func (s *StateStore) LoadAllMeta() ([]Thread, []SubThread, error) {
	var threads []Thread
	var subs []SubThread
	err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketThreads).ForEach(func(_, v []byte) error {
			var h threadHeader
			if uerr := json.Unmarshal(v, &h); uerr != nil || h.ID == "" {
				slog.Warn("状态库轻头行损坏已跳过", "err", errText(uerr))
				return nil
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
func (s *StateStore) LoadBranches(present map[string]bool, owners map[string]string) ([]Branch, error) {
	var out []Branch
	err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketBranches).ForEach(func(_, v []byte) error {
			var bf branchFile
			if uerr := json.Unmarshal(v, &bf); uerr != nil || bf.ID == "" {
				slog.Warn("状态库 Branch 行损坏已跳过", "err", errText(uerr))
				return nil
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
