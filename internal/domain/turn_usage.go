package domain

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"

	"go.etcd.io/bbolt"
)

// turn 记录行：每轮 runLoop 终态落一条，给轨迹分析提供结果标签与版本/模型逐轮快照
// （此前只有 Thread 累计 usage 与最后一次 Status，改提示词前后无法切片对比）。
// 与工具统计同口径：只存元数据不存正文，采集带硬上限（见下方常量）。

const (
	metaTurnUseSeq   = "turn_use_seq"
	metaTurnUseCount = "turn_use_count"
)

// Turn 记录采集硬上限（与工具统计上限同登记在 tool_usage.go 的常量组旁，改口径同步 skill）。
const (
	// TurnUseKeepDays 是 turn 记录保留天数：写入路径删更早的行。
	TurnUseKeepDays = 90
	// TurnUseMaxRows 是 turn 记录总行数硬上限：超限删最旧（与保留天数先到先删）。
	TurnUseMaxRows = 100_000
)

// TurnUse 是单轮 turn 的元数据行。Status 为终态字面量（succeeded/failed/cancelled/
// paused/suspended/archived/interrupted）；ErrKind 只在失败类终态有值
// （provider_error/context_overflow/no_provider/build_req/compact 等粗分类）。
type TurnUse struct {
	Ts          int64  `json:"ts"` // turn 开始时刻 unix ms
	Thread      string `json:"thread"`
	Task        string `json:"task,omitempty"`
	Sub         bool   `json:"sub,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Model       string `json:"model,omitempty"`
	Provider    string `json:"provider,omitempty"` // 供应商 ID（解析失败时为尝试绑定的 ID）
	TreeVersion string `json:"treeversion,omitempty"`
	Status      string `json:"status"`
	DurMs       int64  `json:"durms"`
	Iterations  int    `json:"iterations"`
	UsageIn     int    `json:"usagein,omitempty"`
	UsageOut    int    `json:"usageout,omitempty"`
	UsageCached int    `json:"usagecached,omitempty"`
	ErrKind     string `json:"errkind,omitempty"`
}

// AppendTurnUse 追加一条 turn 记录并同事务执行硬上限清理：
// 先删早于 TurnUseKeepDays 的行，再删到至多 TurnUseMaxRows 行（最旧优先）。
// 行按写入序（seq 键）即时间序，清理只扫桶头，成本与删除数成正比。
func (s *StateStore) AppendTurnUse(row TurnUse, now time.Time) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		meta := tx.Bucket(bucketMeta)
		b := tx.Bucket(bucketTurnUse)
		seqRaw := meta.Get([]byte(metaTurnUseSeq))
		var seq uint64
		if seqRaw != nil {
			if len(seqRaw) != 8 {
				return fmt.Errorf("turn 记录 seq 损坏（长度 %d）", len(seqRaw))
			}
			seq = binary.BigEndian.Uint64(seqRaw)
		}
		count, err := loadBucketCount(meta, b, metaTurnUseCount)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(row)
		if err != nil {
			return fmt.Errorf("turn 记录编码失败: %w", err)
		}
		seq++
		if err := b.Put(toolUseKey(seq), raw); err != nil {
			return err
		}
		count++
		if err := meta.Put([]byte(metaTurnUseSeq), toolUseKey(seq)); err != nil {
			return err
		}
		// 保留窗清理：从最旧行起删过期行（新行 Ts 为 turn 开始时刻，刚写的行不会过期，
		// 除非 turn 本身跑了超过保留窗——那时它也该被删，口径一致）。
		cutoffMs := now.AddDate(0, 0, -TurnUseKeepDays).UnixMilli()
		var delKeys [][]byte
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var old TurnUse
			if err := json.Unmarshal(v, &old); err != nil {
				return fmt.Errorf("turn 记录行 %x 解码失败: %w", k, err)
			}
			if old.Ts >= cutoffMs {
				break
			}
			delKeys = append(delKeys, append([]byte(nil), k...))
		}
		for _, k := range delKeys {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		count -= int64(len(delKeys))
		deleted, err := pruneOldestRows(b, count, TurnUseMaxRows)
		if err != nil {
			return err
		}
		count -= deleted
		return saveBucketCount(meta, metaTurnUseCount, count)
	})
}

// TurnUseRowsQuery 是 turn 记录查询过滤条件（空字段不过滤），分页上限同工具原始行。
type TurnUseRowsQuery struct {
	Thread string
	Model  string
	Status string
	Days   int
	Limit  int
	Offset int
}

// TurnUseRowsPage 是一页 turn 记录（新→旧）。
type TurnUseRowsPage struct {
	Rows    []TurnUse
	Limit   int
	Offset  int
	HasMore bool
}

// TurnUseRows 按新→旧扫 turn 记录并过滤分页（上限 clamp 同 ToolUseRows）。
func (s *StateStore) TurnUseRows(q TurnUseRowsQuery, now time.Time) (TurnUseRowsPage, error) {
	days, limit, offset := ClampStatsQuery(q.Days, q.Limit, q.Offset)
	page := TurnUseRowsPage{Rows: []TurnUse{}, Limit: limit, Offset: offset}
	loc := now.Location()
	from := now.AddDate(0, 0, -(days - 1)).Format(toolUseDayFmt)
	today := toolUseDay(now.UnixMilli(), loc)
	skipped := 0
	err := s.db.View(func(tx *bbolt.Tx) error {
		c := tx.Bucket(bucketTurnUse).Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			var row TurnUse
			if err := json.Unmarshal(v, &row); err != nil {
				return fmt.Errorf("turn 记录行解码失败: %w", err)
			}
			day := toolUseDay(row.Ts, loc)
			if day < from || day > today {
				continue
			}
			if q.Thread != "" && row.Thread != q.Thread {
				continue
			}
			if q.Model != "" && row.Model != q.Model {
				continue
			}
			if q.Status != "" && row.Status != q.Status {
				continue
			}
			if skipped < offset {
				skipped++
				continue
			}
			if len(page.Rows) >= limit {
				page.HasMore = true
				return nil
			}
			page.Rows = append(page.Rows, row)
		}
		return nil
	})
	if err != nil {
		return TurnUseRowsPage{}, err
	}
	return page, nil
}

// TurnDaySummary 是某一天 turn 记录的汇总（侧栏 dash「今日完成/失败/用量」读它）。
// Succeeded/Failed 只数顶层 Thread 的终态轮（SubThread 完成算在父 Thread 上，不重复计）；
// UsageTokens 是全部轮（含 SubThread）的输入+输出 token 总和，真实消耗口径。
type TurnDaySummary struct {
	Succeeded   int
	Failed      int
	UsageTokens int64
}

// TurnUseDaySummary 汇总 now 所在本地日（按 turn 开始时刻归日）的 turn 记录。
// 行按写入序即时间序，倒扫到昨日即停，成本与今日行数成正比。
func (s *StateStore) TurnUseDaySummary(now time.Time) (TurnDaySummary, error) {
	var out TurnDaySummary
	loc := now.Location()
	today := toolUseDay(now.UnixMilli(), loc)
	err := s.db.View(func(tx *bbolt.Tx) error {
		c := tx.Bucket(bucketTurnUse).Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			var row TurnUse
			if err := json.Unmarshal(v, &row); err != nil {
				return fmt.Errorf("turn 记录行解码失败: %w", err)
			}
			day := toolUseDay(row.Ts, loc)
			if day < today {
				break
			}
			if day > today {
				continue
			}
			out.UsageTokens += int64(row.UsageIn) + int64(row.UsageOut)
			if row.Sub {
				continue
			}
			switch Status(row.Status) {
			case StatusSucceeded:
				out.Succeeded++
			case StatusFailed:
				out.Failed++
			}
		}
		return nil
	})
	return out, err
}
