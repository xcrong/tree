package domain

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.etcd.io/bbolt"
)

const (
	// metaToolUseSeq 是 tool_use 桶 8 字节大端序列计数器：与行写入同事务推进，只增不减。
	metaToolUseSeq = "tool_use_seq"
	// metaToolUseCount 是 tool_use 桶当前行数（与写入/删除同事务维护，旧库缺失时首写全桶计数一次）：
	// 原始行总行数硬上限靠它在写入路径当场执行，不等折叠节流。
	metaToolUseCount = "tool_use_count"
	toolUseDayFmt    = "2006-01-02"
	toolUseDaySplit  = "|"
	// toolUseErrMsgsMax 是每工具/每模型保留的高频错误首行条数（判读用，太多反而淹没重点）。
	toolUseErrMsgsMax = 5
)

// 轨迹数据采集硬上限（用户拍板：内部数据组织可以留，但不能无限采集）。
// 全部命名常量集中登记于此，改口径先改这里并同步 .agents/skills/tool-usage/SKILL.md。
const (
	// ToolUseRawKeepDays 是工具统计原始行保留天数：更早的整天折叠进日聚合后删除原始行。
	ToolUseRawKeepDays = 30
	// ToolUseRawMaxRows 是工具统计原始行总行数硬上限：写入路径超限即删最旧行（不折叠，
	// 宁可少一段最老明细也不让桶无限涨；被删行所在天尚无日聚合，不会与日聚合双计）。
	ToolUseRawMaxRows = 300_000
	// ToolUseDailyKeepDays 是日聚合保留天数：更早的日聚合在折叠清理时直接删除。
	ToolUseDailyKeepDays = 365
	// ToolUseDailyMaxKeys 是日聚合键数硬上限（天×工具名，防 MCP 工具名增殖撑爆）：
	// 超限按日期从旧到新删。
	ToolUseDailyMaxKeys = 20_000
	// ToolUseReportModelsMax 是报告模型维度最多返回的模型数（按 calls 降序截断）。
	ToolUseReportModelsMax = 50
	// StatsRowsQueryDefaultLimit / StatsRowsQueryMaxLimit 是原始行/turn 行查询单次返回条数默认与硬上限。
	StatsRowsQueryDefaultLimit = 100
	StatsRowsQueryMaxLimit     = 500
	// StatsRowsQueryMaxOffset 是原始行/turn 行查询 offset 硬上限（防深分页全桶扫描）。
	StatsRowsQueryMaxOffset = 10_000
	// StatsQueryMaxDays 是统计查询窗口天数硬上限（报告与原始行共用）。
	StatsQueryMaxDays = 90
)

// ToolUse 是单次工具真实执行的元数据行（不存 args/输出正文，只存长度、截断错误首行
// 与模型写的 description 一句话意图）。Desc 为 omitempty 新字段：旧行无此键照常解码，免迁移。
// JSON 键刻意短且全小写：状态库里按天可留几十万行，单行控制在 ~250B 内。
type ToolUse struct {
	Ts        int64  `json:"ts"`                // 执行开始时刻 unix ms
	DurMs     int64  `json:"durms"`             // 总耗时 ms
	LockMs    int64  `json:"lockms"`            // 等 repo 锁耗时 ms
	Tool      string `json:"tool"`              // 工具名
	Thread    string `json:"thread"`            // th_N
	Sub       bool   `json:"sub,omitempty"`     // 是否 SubThread
	Kind      string `json:"kind,omitempty"`    // worker/explorer/reviewer
	Origin    string `json:"origin,omitempty"`  // "top"|"codemode"
	Parent    string `json:"parent,omitempty"`  // 嵌套时父 call_id（外层 codemode 的 call_id）
	Status    string `json:"status,omitempty"`  // "ok"|"err"|"interrupted"|"disabled"
	ErrKind   string `json:"errkind,omitempty"` // classifyToolError 分类
	ErrMsg    string `json:"errmsg,omitempty"`  // 错误首行 ≤200 字，$HOME 前缀换成 ~
	ArgsBytes int    `json:"argsbytes,omitempty"`
	OutBytes  int    `json:"outbytes,omitempty"`
	Spilled   bool   `json:"spilled,omitempty"` // 结果被截断落盘
	ExitCode  int    `json:"exitcode"`          // exec 专用，-1=未知/不适用
	Bg        bool   `json:"bg,omitempty"`      // 后台 exec
	Model     string `json:"model,omitempty"`   // 调用当时 Thread/SubThread 的显式 Model 快照
	Desc      string `json:"desc,omitempty"`    // 模型写的 description 一句话意图（≤80 字截断；历史/MCP 调用为空）
	CallID    string `json:"callid,omitempty"`  // 顶层=thread.jsonl toolcall/toolresult 的 ToolID；codemode 嵌套=片段内审计 id（Parent 指外层）；旧行无此键兼容
}

// ToolUseDaily 是整天前移后的日聚合（键 = YYYY-MM-DD|tool）。
// 只聚合可从原始行无损折叠的字段；分位数/线程维度无法从和值还原，仅由窗口内原始行给出。
type ToolUseDaily struct {
	N        int            `json:"n"`
	Errs     int            `json:"errs"`
	DurSumMs int64          `json:"durSumMs,omitempty"`
	OutBytes int64          `json:"outBytes,omitempty"`
	ErrKinds map[string]int `json:"errKinds,omitempty"`
}

// ToolUseErrMsg 是同一工具的高频错误首行 Top N（判读「为什么失败」靠它，
// 而 errKinds 只给分类）。只由原始行统计：日聚合不保留正文。
type ToolUseErrMsg struct {
	Msg   string `json:"msg"`
	Count int    `json:"count"`
}

type ToolUseAgg struct {
	Tool      string          `json:"tool"`
	Calls     int             `json:"calls"`
	Errs      int             `json:"errs"`
	ErrKinds  map[string]int  `json:"errKinds"`
	ErrMsgs   []ToolUseErrMsg `json:"errMsgs"`
	DurP50Ms  int64           `json:"durP50Ms"`
	DurP90Ms  int64           `json:"durP90Ms"`
	DurMaxMs  int64           `json:"durMaxMs"`
	ArgsBytes int64           `json:"argsBytes"`
	OutBytes  int64           `json:"outBytes"`
	Spilled   int             `json:"spilled"`
	Origins   map[string]int  `json:"origins"`
}

type ToolUseDay struct {
	Date  string `json:"date"`
	Tool  string `json:"tool"`
	Calls int    `json:"calls"`
	Errs  int    `json:"errs"`
}

type ToolUseThread struct {
	Thread string `json:"thread"`
	Calls  int    `json:"calls"`
	Errs   int    `json:"errs"`
}

// ToolUseModelAgg 是按模型聚合（只来自原始行：日聚合不存模型，超出原始行保留窗无此维度）。
// Model 为空表示调用当时 Thread 无显式 Model 快照（旧行/未绑定），不猜。
type ToolUseModelAgg struct {
	Model    string          `json:"model"`
	Calls    int             `json:"calls"`
	Errs     int             `json:"errs"`
	ErrKinds map[string]int  `json:"errKinds"`
	ErrMsgs  []ToolUseErrMsg `json:"errMsgs"`
	OutBytes int64           `json:"outBytes"`
}

type ToolUseReport struct {
	Days    int               `json:"days"`
	From    string            `json:"from"`
	Tools   []ToolUseAgg      `json:"tools"`
	Models  []ToolUseModelAgg `json:"models"`
	Daily   []ToolUseDay      `json:"daily"`
	Threads []ToolUseThread   `json:"threads"`
}

// EmptyToolUseReport 返回空切片已初始化的报告（无状态库/空库一律输出 [] 而非 null）。
func EmptyToolUseReport(days int) ToolUseReport {
	if days < 1 {
		days = 1
	}
	return ToolUseReport{
		Days:    days,
		Tools:   []ToolUseAgg{},
		Models:  []ToolUseModelAgg{},
		Daily:   []ToolUseDay{},
		Threads: []ToolUseThread{},
	}
}

func toolUseDayOf(t time.Time) string {
	return toolUseDay(t.UnixMilli(), t.Location())
}

func toolUseDay(ts int64, loc *time.Location) string {
	return time.UnixMilli(ts).In(loc).Format(toolUseDayFmt)
}

func toolUseKey(seq uint64) []byte {
	k := make([]byte, 8)
	binary.BigEndian.PutUint64(k, seq)
	return k
}

func loadToolUseSeq(meta *bbolt.Bucket) (uint64, error) {
	raw := meta.Get([]byte(metaToolUseSeq))
	if raw == nil {
		return 0, nil
	}
	if len(raw) != 8 {
		return 0, fmt.Errorf("工具使用统计 seq 损坏（长度 %d）", len(raw))
	}
	return binary.BigEndian.Uint64(raw), nil
}

func saveToolUseSeq(meta *bbolt.Bucket, seq uint64) error {
	return meta.Put([]byte(metaToolUseSeq), toolUseKey(seq))
}

// loadBucketCount 读 meta 里的桶行数计数；旧库无计数时全桶数一次并回填
// （只在首写发生，之后写入/删除同事务维护，硬上限判定 O(1)）。
func loadBucketCount(meta, b *bbolt.Bucket, key string) (int64, error) {
	raw := meta.Get([]byte(key))
	if raw != nil {
		if len(raw) != 8 {
			return 0, fmt.Errorf("统计行数计数 %s 损坏（长度 %d）", key, len(raw))
		}
		return int64(binary.BigEndian.Uint64(raw)), nil
	}
	var n int64
	if err := b.ForEach(func(_, _ []byte) error { n++; return nil }); err != nil {
		return 0, err
	}
	if err := saveBucketCount(meta, key, n); err != nil {
		return 0, err
	}
	return n, nil
}

func saveBucketCount(meta *bbolt.Bucket, key string, n int64) error {
	if n < 0 {
		n = 0
	}
	return meta.Put([]byte(key), toolUseKey(uint64(n)))
}

// pruneOldestRows 在写事务内从桶头（seq 最旧）删到至多 maxRows 行，返回删除数。
// 键是 8 字节大端 seq，游标序即写入序。调用方负责同步行数计数。
func pruneOldestRows(b *bbolt.Bucket, count, maxRows int64) (int64, error) {
	excess := count - maxRows
	if excess <= 0 {
		return 0, nil
	}
	var delKeys [][]byte
	c := b.Cursor()
	for k, _ := c.First(); k != nil && int64(len(delKeys)) < excess; k, _ = c.Next() {
		delKeys = append(delKeys, append([]byte(nil), k...))
	}
	for _, k := range delKeys {
		if err := b.Delete(k); err != nil {
			return 0, err
		}
	}
	return int64(len(delKeys)), nil
}

func toolUseIsErr(row ToolUse) bool {
	return row.Status != "" && row.Status != "ok"
}

func addToolUseDaily(d *ToolUseDaily, row ToolUse) {
	d.N++
	if toolUseIsErr(row) {
		d.Errs++
		if d.ErrKinds == nil {
			d.ErrKinds = map[string]int{}
		}
		kind := row.ErrKind
		if kind == "" {
			kind = "other"
		}
		d.ErrKinds[kind]++
	}
	d.DurSumMs += row.DurMs
	d.OutBytes += int64(row.OutBytes)
}

// AppendToolUse 在单个写事务内追加元数据行并同事务推进 seq 计数器；
// 写后行数超 ToolUseRawMaxRows 即同事务删最旧行（硬上限当场执行，不等折叠节流）。
func (s *StateStore) AppendToolUse(rows []ToolUse) error {
	if len(rows) == 0 {
		return nil
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		meta := tx.Bucket(bucketMeta)
		seq, err := loadToolUseSeq(meta)
		if err != nil {
			return err
		}
		b := tx.Bucket(bucketToolUse)
		count, err := loadBucketCount(meta, b, metaToolUseCount)
		if err != nil {
			return err
		}
		for _, row := range rows {
			raw, err := json.Marshal(row)
			if err != nil {
				return fmt.Errorf("工具使用统计编码失败: %w", err)
			}
			seq++
			if err := b.Put(toolUseKey(seq), raw); err != nil {
				return err
			}
			count++
		}
		deleted, err := pruneOldestRows(b, count, ToolUseRawMaxRows)
		if err != nil {
			return err
		}
		count -= deleted
		if err := saveBucketCount(meta, metaToolUseCount, count); err != nil {
			return err
		}
		return saveToolUseSeq(meta, seq)
	})
}

// RollupAndPruneToolUse 按整天把早于今天减 keepDays 那天的原始行折叠进 tool_use_daily，
// 折叠与删除同事务；同时删早于 ToolUseDailyKeepDays 的日聚合、日聚合键超
// ToolUseDailyMaxKeys 时按日期删最旧。不按天数外的方式截断原始行（行数硬上限在
// AppendToolUse 写入路径执行），否则窗口查询会把日聚合与残余原始行重复计数。
func (s *StateStore) RollupAndPruneToolUse(now time.Time, keepDays int) error {
	if keepDays < 1 {
		keepDays = 1
	}
	cutoff := toolUseDayOf(now.AddDate(0, 0, -keepDays))
	dailyCutoff := toolUseDayOf(now.AddDate(0, 0, -ToolUseDailyKeepDays))
	return s.db.Update(func(tx *bbolt.Tx) error {
		meta := tx.Bucket(bucketMeta)
		bRaw := tx.Bucket(bucketToolUse)
		bDaily := tx.Bucket(bucketToolUseDaily)
		count, err := loadBucketCount(meta, bRaw, metaToolUseCount)
		if err != nil {
			return err
		}
		var delKeys [][]byte
		if err := bRaw.ForEach(func(k, v []byte) error {
			var row ToolUse
			if err := json.Unmarshal(v, &row); err != nil {
				return fmt.Errorf("工具使用统计行 %x 解码失败: %w", k, err)
			}
			day := toolUseDay(row.Ts, now.Location())
			if day >= cutoff {
				return nil
			}
			// 已超日聚合保留窗的老行直接丢弃，不折叠出马上要删的日聚合。
			if day >= dailyCutoff {
				dk := []byte(day + toolUseDaySplit + row.Tool)
				var d ToolUseDaily
				if raw := bDaily.Get(dk); raw != nil {
					if err := json.Unmarshal(raw, &d); err != nil {
						return fmt.Errorf("工具使用统计日聚合 %s 解码失败: %w", dk, err)
					}
				}
				addToolUseDaily(&d, row)
				raw, err := json.Marshal(d)
				if err != nil {
					return fmt.Errorf("工具使用统计日聚合编码失败: %w", err)
				}
				if err := bDaily.Put(dk, raw); err != nil {
					return err
				}
			}
			delKeys = append(delKeys, append([]byte(nil), k...))
			return nil
		}); err != nil {
			return err
		}
		for _, k := range delKeys {
			if err := bRaw.Delete(k); err != nil {
				return err
			}
		}
		count -= int64(len(delKeys))
		if err := saveBucketCount(meta, metaToolUseCount, count); err != nil {
			return err
		}
		// 日聚合保留窗 + 键数硬上限：键序为 YYYY-MM-DD|tool，字典序即日期序。
		var dailyKeys [][]byte
		if err := bDaily.ForEach(func(k, _ []byte) error {
			day, _, ok := strings.Cut(string(k), toolUseDaySplit)
			if !ok || day < dailyCutoff {
				dailyKeys = append(dailyKeys, append([]byte(nil), k...))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, k := range dailyKeys {
			if err := bDaily.Delete(k); err != nil {
				return err
			}
		}
		// 键数仍超限（工具名增殖）：从最旧日期开始删到上限内。
		var remaining [][]byte
		if err := bDaily.ForEach(func(k, _ []byte) error {
			remaining = append(remaining, append([]byte(nil), k...))
			return nil
		}); err != nil {
			return err
		}
		if excess := len(remaining) - ToolUseDailyMaxKeys; excess > 0 {
			for _, k := range remaining[:excess] {
				if err := bDaily.Delete(k); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

type toolUseAccum struct {
	agg     ToolUseAgg
	durs    []int64
	errMsgs map[string]int
}

// topToolUseErrMsgs 把错误首行计数收敛成按次数降序的 Top N；同次数按文案排序，
// 保证同一份数据每次输出顺序稳定（便于对比与快照测试）。
func topToolUseErrMsgs(counts map[string]int) []ToolUseErrMsg {
	out := make([]ToolUseErrMsg, 0, len(counts))
	for msg, n := range counts {
		out = append(out, ToolUseErrMsg{Msg: msg, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Msg < out[j].Msg
	})
	if len(out) > toolUseErrMsgsMax {
		out = out[:toolUseErrMsgsMax]
	}
	return out
}

func newToolUseAccum(tool string) *toolUseAccum {
	return &toolUseAccum{agg: ToolUseAgg{
		Tool:     tool,
		ErrKinds: map[string]int{},
		Origins:  map[string]int{"top": 0, "codemode": 0},
	}}
}

func toolUsePercentile(sorted []int64, p int) int64 {
	if len(sorted) == 0 {
		return 0
	}
	i := (len(sorted)*p+99)/100 - 1
	if i < 0 {
		i = 0
	}
	if i >= len(sorted) {
		i = len(sorted) - 1
	}
	return sorted[i]
}

// ToolUseReport 聚合窗口内统计：窗口 = 早于最早原始行那天的日聚合（老数据）
// ∪ 原始行聚合，两段按天互斥，绝不重复计数。分位数/线程维度只来自原始行。
func (s *StateStore) ToolUseReport(days int, now time.Time) (ToolUseReport, error) {
	if days < 1 {
		days = 1
	}
	rep := EmptyToolUseReport(days)
	loc := now.Location()
	today := toolUseDay(now.UnixMilli(), loc)
	rep.From = now.AddDate(0, 0, -(days - 1)).Format(toolUseDayFmt)
	// 原始桶只含整天未折叠的行；日聚合里早于最早原始行那天的键必然是已折叠的老数据。
	earliestRaw := "9999-12-31"
	accs := map[string]*toolUseAccum{}
	accFor := func(tool string) *toolUseAccum {
		if a, ok := accs[tool]; ok {
			return a
		}
		a := newToolUseAccum(tool)
		accs[tool] = a
		return a
	}
	dayMap := map[string]*ToolUseDay{}
	dayFor := func(day, tool string) *ToolUseDay {
		k := day + toolUseDaySplit + tool
		if d, ok := dayMap[k]; ok {
			return d
		}
		d := &ToolUseDay{Date: day, Tool: tool}
		dayMap[k] = d
		return d
	}
	threads := map[string]*ToolUseThread{}
	type modelAccum struct {
		agg     ToolUseModelAgg
		errMsgs map[string]int
	}
	models := map[string]*modelAccum{}

	err := s.db.View(func(tx *bbolt.Tx) error {
		if err := tx.Bucket(bucketToolUse).ForEach(func(_, v []byte) error {
			var row ToolUse
			if err := json.Unmarshal(v, &row); err != nil {
				return fmt.Errorf("工具使用统计行解码失败: %w", err)
			}
			day := toolUseDay(row.Ts, loc)
			if day < earliestRaw {
				earliestRaw = day
			}
			if day < rep.From || day > today {
				return nil
			}
			a := accFor(row.Tool)
			a.agg.Calls++
			if toolUseIsErr(row) {
				a.agg.Errs++
				kind := row.ErrKind
				if kind == "" {
					kind = "other"
				}
				a.agg.ErrKinds[kind]++
				if row.ErrMsg != "" {
					if a.errMsgs == nil {
						a.errMsgs = map[string]int{}
					}
					a.errMsgs[row.ErrMsg]++
				}
			}
			a.agg.ArgsBytes += int64(row.ArgsBytes)
			a.agg.OutBytes += int64(row.OutBytes)
			if row.Spilled {
				a.agg.Spilled++
			}
			origin := row.Origin
			if origin == "" {
				origin = "top"
			}
			a.agg.Origins[origin]++
			a.durs = append(a.durs, row.DurMs)
			d := dayFor(day, row.Tool)
			d.Calls++
			if toolUseIsErr(row) {
				d.Errs++
			}
			ma := models[row.Model]
			if ma == nil {
				ma = &modelAccum{agg: ToolUseModelAgg{Model: row.Model, ErrKinds: map[string]int{}}}
				models[row.Model] = ma
			}
			ma.agg.Calls++
			ma.agg.OutBytes += int64(row.OutBytes)
			if toolUseIsErr(row) {
				ma.agg.Errs++
				kind := row.ErrKind
				if kind == "" {
					kind = "other"
				}
				ma.agg.ErrKinds[kind]++
				if row.ErrMsg != "" {
					if ma.errMsgs == nil {
						ma.errMsgs = map[string]int{}
					}
					ma.errMsgs[row.ErrMsg]++
				}
			}
			if row.Thread != "" {
				th := threads[row.Thread]
				if th == nil {
					th = &ToolUseThread{Thread: row.Thread}
					threads[row.Thread] = th
				}
				th.Calls++
				if toolUseIsErr(row) {
					th.Errs++
				}
			}
			return nil
		}); err != nil {
			return err
		}
		return tx.Bucket(bucketToolUseDaily).ForEach(func(k, v []byte) error {
			day, tool, ok := strings.Cut(string(k), toolUseDaySplit)
			if !ok || day < rep.From || day > today || day >= earliestRaw {
				return nil
			}
			var d ToolUseDaily
			if err := json.Unmarshal(v, &d); err != nil {
				return fmt.Errorf("工具使用统计日聚合 %s 解码失败: %w", k, err)
			}
			a := accFor(tool)
			a.agg.Calls += d.N
			a.agg.Errs += d.Errs
			a.agg.OutBytes += d.OutBytes
			for kind, n := range d.ErrKinds {
				a.agg.ErrKinds[kind] += n
			}
			pd := dayFor(day, tool)
			pd.Calls += d.N
			pd.Errs += d.Errs
			return nil
		})
	})
	if err != nil {
		return ToolUseReport{}, err
	}
	for _, a := range accs {
		sort.Slice(a.durs, func(i, j int) bool { return a.durs[i] < a.durs[j] })
		a.agg.DurP50Ms = toolUsePercentile(a.durs, 50)
		a.agg.DurP90Ms = toolUsePercentile(a.durs, 90)
		if len(a.durs) > 0 {
			a.agg.DurMaxMs = a.durs[len(a.durs)-1]
		}
		a.agg.ErrMsgs = topToolUseErrMsgs(a.errMsgs)
		rep.Tools = append(rep.Tools, a.agg)
	}
	sort.Slice(rep.Tools, func(i, j int) bool {
		if rep.Tools[i].Calls != rep.Tools[j].Calls {
			return rep.Tools[i].Calls > rep.Tools[j].Calls
		}
		return rep.Tools[i].Tool < rep.Tools[j].Tool
	})
	for _, d := range dayMap {
		rep.Daily = append(rep.Daily, *d)
	}
	sort.Slice(rep.Daily, func(i, j int) bool {
		if rep.Daily[i].Date != rep.Daily[j].Date {
			return rep.Daily[i].Date < rep.Daily[j].Date
		}
		return rep.Daily[i].Tool < rep.Daily[j].Tool
	})
	for _, th := range threads {
		rep.Threads = append(rep.Threads, *th)
	}
	sort.Slice(rep.Threads, func(i, j int) bool {
		if rep.Threads[i].Calls != rep.Threads[j].Calls {
			return rep.Threads[i].Calls > rep.Threads[j].Calls
		}
		if rep.Threads[i].Errs != rep.Threads[j].Errs {
			return rep.Threads[i].Errs > rep.Threads[j].Errs
		}
		return rep.Threads[i].Thread < rep.Threads[j].Thread
	})
	if len(rep.Threads) > 10 {
		rep.Threads = rep.Threads[:10]
	}
	for _, ma := range models {
		ma.agg.ErrMsgs = topToolUseErrMsgs(ma.errMsgs)
		rep.Models = append(rep.Models, ma.agg)
	}
	sort.Slice(rep.Models, func(i, j int) bool {
		if rep.Models[i].Calls != rep.Models[j].Calls {
			return rep.Models[i].Calls > rep.Models[j].Calls
		}
		if rep.Models[i].Errs != rep.Models[j].Errs {
			return rep.Models[i].Errs > rep.Models[j].Errs
		}
		return rep.Models[i].Model < rep.Models[j].Model
	})
	if len(rep.Models) > ToolUseReportModelsMax {
		rep.Models = rep.Models[:ToolUseReportModelsMax]
	}
	return rep, nil
}

// ToolUseRowsQuery 是原始行查询过滤条件（空字段不过滤）。Days/Limit/Offset 在查询内
// clamp 到硬上限（StatsQueryMaxDays / StatsRowsQueryMaxLimit / StatsRowsQueryMaxOffset）。
type ToolUseRowsQuery struct {
	Tool    string
	ErrKind string
	Model   string
	Thread  string
	Days    int
	Limit   int
	Offset  int
}

// ToolUseRowsPage 是一页原始行（新→旧）与分页信息；HasMore 表示 offset+len 之后还有匹配行。
type ToolUseRowsPage struct {
	Rows    []ToolUse
	Limit   int
	Offset  int
	HasMore bool
}

// ClampStatsQuery 把统计查询的 days/limit/offset clamp 到硬上限（transport 与 domain 共用口径）。
func ClampStatsQuery(days, limit, offset int) (int, int, int) {
	if days < 1 {
		days = 1
	}
	if days > StatsQueryMaxDays {
		days = StatsQueryMaxDays
	}
	if limit < 1 {
		limit = StatsRowsQueryDefaultLimit
	}
	if limit > StatsRowsQueryMaxLimit {
		limit = StatsRowsQueryMaxLimit
	}
	if offset < 0 {
		offset = 0
	}
	if offset > StatsRowsQueryMaxOffset {
		offset = StatsRowsQueryMaxOffset
	}
	return days, limit, offset
}

// ToolUseRows 按新→旧扫原始行并过滤分页。只查原始行（已折叠进日聚合的老行不在此列，
// 与报告的模型维度同口径）；行带 CallID，可回 thread.jsonl 按 ToolID 定位原文。
func (s *StateStore) ToolUseRows(q ToolUseRowsQuery, now time.Time) (ToolUseRowsPage, error) {
	days, limit, offset := ClampStatsQuery(q.Days, q.Limit, q.Offset)
	page := ToolUseRowsPage{Rows: []ToolUse{}, Limit: limit, Offset: offset}
	loc := now.Location()
	from := now.AddDate(0, 0, -(days - 1)).Format(toolUseDayFmt)
	today := toolUseDay(now.UnixMilli(), loc)
	skipped := 0
	err := s.db.View(func(tx *bbolt.Tx) error {
		c := tx.Bucket(bucketToolUse).Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			var row ToolUse
			if err := json.Unmarshal(v, &row); err != nil {
				return fmt.Errorf("工具使用统计行解码失败: %w", err)
			}
			day := toolUseDay(row.Ts, loc)
			if day < from || day > today {
				continue
			}
			if q.Tool != "" && row.Tool != q.Tool {
				continue
			}
			if q.ErrKind != "" && row.ErrKind != q.ErrKind {
				continue
			}
			if q.Model != "" && row.Model != q.Model {
				continue
			}
			if q.Thread != "" && row.Thread != q.Thread {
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
		return ToolUseRowsPage{}, err
	}
	return page, nil
}
