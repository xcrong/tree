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
	metaToolUseSeq  = "tool_use_seq"
	toolUseDayFmt   = "2006-01-02"
	toolUseDaySplit = "|"
	// toolUseErrMsgsMax 是每工具保留的高频错误首行条数（判读用，太多反而淹没重点）。
	toolUseErrMsgsMax = 5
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

type ToolUseReport struct {
	Days    int             `json:"days"`
	From    string          `json:"from"`
	Tools   []ToolUseAgg    `json:"tools"`
	Daily   []ToolUseDay    `json:"daily"`
	Threads []ToolUseThread `json:"threads"`
}

// EmptyToolUseReport 返回空切片已初始化的报告（无状态库/空库一律输出 [] 而非 null）。
func EmptyToolUseReport(days int) ToolUseReport {
	if days < 1 {
		days = 1
	}
	return ToolUseReport{
		Days:    days,
		Tools:   []ToolUseAgg{},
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

// AppendToolUse 在单个写事务内追加元数据行并同事务推进 seq 计数器。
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
		for _, row := range rows {
			raw, err := json.Marshal(row)
			if err != nil {
				return fmt.Errorf("工具使用统计编码失败: %w", err)
			}
			seq++
			if err := b.Put(toolUseKey(seq), raw); err != nil {
				return err
			}
		}
		return saveToolUseSeq(meta, seq)
	})
}

// RollupAndPruneToolUse 按整天把早于今天减 keepDays 那天的原始行折叠进 tool_use_daily，
// 折叠与删除同事务。不按行数截断：只删整天的行，否则窗口查询会把日聚合与残余原始行重复计数。
func (s *StateStore) RollupAndPruneToolUse(now time.Time, keepDays int) error {
	if keepDays < 1 {
		keepDays = 1
	}
	cutoff := toolUseDayOf(now.AddDate(0, 0, -keepDays))
	return s.db.Update(func(tx *bbolt.Tx) error {
		bRaw := tx.Bucket(bucketToolUse)
		bDaily := tx.Bucket(bucketToolUseDaily)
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
	return rep, nil
}
