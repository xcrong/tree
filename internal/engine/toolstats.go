package engine

import (
	"context"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/tools"
)

const (
	toolStatsFlushSize     = 64
	toolStatsFlushInterval = 2 * time.Second
	toolErrMsgMaxRunes     = 200
	// toolStatsRollupEvery 是折叠 30 天前原始行的时间节流：统计口径不需要秒级准确，
	// 每 6h 一次足够，避免每个 flush 都扫桶。
	toolStatsRollupEvery = 6 * time.Hour
	toolStatsKeepDays    = domain.ToolUseRawKeepDays
)

// toolOriginKey 在 ctx 上带外层 codemode 的 call_id：片段内嵌套调用的 Parent 用它
// （与 thread.jsonl / spill 的 call_id 同口径，而非 codDispatch 生成的审计 call_id）。
type toolOriginKey struct{}

func withToolOrigin(ctx context.Context, parentCallID string) context.Context {
	return context.WithValue(ctx, toolOriginKey{}, parentCallID)
}

func toolCallOriginFromCtx(ctx context.Context) (origin, parent string) {
	if ctx != nil {
		if id, ok := ctx.Value(toolOriginKey{}).(string); ok && id != "" {
			return "codemode", id
		}
	}
	return "top", ""
}

func originOfCtx(ctx context.Context) string {
	origin, _ := toolCallOriginFromCtx(ctx)
	return origin
}

// toolCallIDKey 在 ctx 上带本次工具调用的 call_id：顶层为 thread.jsonl 的 ToolID，
// codemode 嵌套为片段内审计 id。统计行据此回原文定位（聚合→轨迹跳转键）。
type toolCallIDKey struct{}

func withToolCallID(ctx context.Context, callID string) context.Context {
	if callID == "" {
		return ctx
	}
	return context.WithValue(ctx, toolCallIDKey{}, callID)
}

func toolCallIDFromCtx(ctx context.Context) string {
	if ctx != nil {
		if id, ok := ctx.Value(toolCallIDKey{}).(string); ok {
			return id
		}
	}
	return ""
}

// toolErrRule 按命中优先级排列：bad_args 必须在 not_found 前，否则
// "Could not find edits[1] in ..." 会被误判为 not_found；exec_nonzero 同理必须先于 not_found，
// 否则 "[error: fork/exec /bin/sh: no such file or directory]" 会被当成路径不存在。
type toolErrRule struct {
	kind    string
	needles []string
}

var toolErrRules = []toolErrRule{
	{"bad_args", []string{
		"cmd needs a string", "needs a string", "tool input is invalid",
		"edits[", "must not be empty", "must be one of", "tool args are not json",
		"invalid args json", "requires a task param", "code is required",
		"args are not json-serializable",
	}},
	{"timeout", []string{"timed out", "timeout", "context deadline"}},
	{"exec_nonzero", []string{"[exit ", "exit status ", "[error: "}},
	{"not_found", []string{"path not found:", "no such file or directory", "thread not found"}},
	{"unknown_tool", []string{"unknown tool "}},
	{"denied", []string{"explorer subthreads may only call read-only", "denied"}},
}

// classifyToolError 只从错误文本与输出归类（分类结果落库，正文不落库）。
// err != nil 表示来自 Handler/执行器的硬错误（未命中具体规则时归 handler_err），
// 仅 IsErr 输出未命中规则时归 other。
func classifyToolError(tool, output string, err error) string {
	text := strings.ToLower(errText(err)) + "\n" + strings.ToLower(output)
	for _, rule := range toolErrRules {
		for _, needle := range rule.needles {
			if strings.Contains(text, needle) {
				return rule.kind
			}
		}
	}
	if err != nil {
		return "handler_err"
	}
	return "other"
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

// sanitizeToolErrMsg 只留首行 ≤200 字，并把家目录绝对路径与 $HOME 前缀换成 ~，
// 避免本机用户名/路径随统计行外泄或撑大单行体积。
func sanitizeToolErrMsg(s string) string {
	line := firstLine(s)
	if line == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		switch {
		case line == home:
			line = "~"
		case strings.HasPrefix(line, home+"/"):
			line = "~" + line[len(home):]
		}
	}
	if rest, ok := strings.CutPrefix(line, "$HOME"); ok && (rest == "" || strings.HasPrefix(rest, "/")) {
		line = "~" + rest
	}
	r := []rune(line)
	if len(r) > toolErrMsgMaxRunes {
		line = string(r[:toolErrMsgMaxRunes])
	}
	return line
}

var (
	toolExitBracketRe = regexp.MustCompile(`\[exit (\d+)\]`)
	toolExitStatusRe  = regexp.MustCompile(`exit status (\d+)`)
)

func toolExitCode(tool, output string) int {
	if tool != "exec" {
		return -1
	}
	for _, re := range []*regexp.Regexp{toolExitBracketRe, toolExitStatusRe} {
		if m := re.FindStringSubmatch(output); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				return n
			}
		}
	}
	return -1
}

func toolResultStatus(tool string, res tools.Result, err error) (status, errKind, msg string) {
	if !res.IsErr && err == nil {
		return "ok", "", ""
	}
	if err != nil {
		msg = err.Error()
	} else {
		msg = res.Output
	}
	return "err", classifyToolError(tool, res.Output, err), msg
}

// toolUseThreadSnapshot 短暂取 e.mu 读调用当时的显式 Model/Kind/SubThread 快照；
// 返回后再拿 statsMu，锁序永不嵌套。
func (e *Engine) toolUseThreadSnapshot(threadID string) (sub bool, kind, model string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[threadID]; ok && t != nil {
		return false, string(t.Kind), t.Model
	}
	if s, ok := e.subThreads[threadID]; ok && s != nil {
		return true, string(s.Kind), s.Model
	}
	return false, "", ""
}

// recordToolUse 追加一条元数据到 statsMu 保护的缓冲区；攒够 64 条或距上次 flush 超过 2s
// 即摘走缓冲落盘（flush 全程不持 e.mu，StateStore 只在最后短暂取一次）。
// 未启用持久化（StateStore==nil）时直接丢弃，不 panic。
func (e *Engine) recordToolUse(row domain.ToolUse) {
	sub, kind, model := e.toolUseThreadSnapshot(row.Thread)
	row.Sub, row.Kind, row.Model = sub, kind, model
	if row.Origin == "" {
		row.Origin = "top"
	}
	if row.Status == "" {
		row.Status = "ok"
	}
	if row.Tool != "exec" {
		// 非 exec 不适用退出码；exec 的 0 是真实成功退出码，不能一律抹成 -1。
		row.ExitCode = -1
	}
	now := time.Now()
	if row.Ts == 0 {
		row.Ts = now.UnixMilli()
	}
	e.toolStatsMu.Lock()
	e.toolStatsBuf = append(e.toolStatsBuf, row)
	var rows []domain.ToolUse
	if len(e.toolStatsBuf) >= toolStatsFlushSize ||
		(!e.toolStatsLastFlush.IsZero() && now.Sub(e.toolStatsLastFlush) >= toolStatsFlushInterval) {
		rows = e.toolStatsBuf
		e.toolStatsBuf = nil
		e.toolStatsLastFlush = now
	} else if e.toolStatsLastFlush.IsZero() {
		e.toolStatsLastFlush = now
	}
	e.toolStatsMu.Unlock()
	if len(rows) > 0 {
		e.writeToolUseRows(rows)
	}
}

// recordToolReject 记非执行路径（禁用/打断/片段拒绝）：DurMs=0，与真实执行同口径进统计。
func (e *Engine) recordToolReject(tool, threadID, origin, parent, callID, status, errKind, msg string, argsBytes int, desc string) {
	if origin == "" {
		origin, parent = "top", ""
	}
	e.recordToolUse(domain.ToolUse{
		Tool: tool, Thread: threadID, Origin: origin, Parent: parent, CallID: callID,
		Status: status, ErrKind: errKind, ErrMsg: sanitizeToolErrMsg(msg),
		ArgsBytes: argsBytes, ExitCode: -1, Desc: desc,
	})
}

func (e *Engine) writeToolUseRows(rows []domain.ToolUse) {
	st := e.StateStore()
	if st == nil {
		return
	}
	if err := st.AppendToolUse(rows); err != nil {
		slog.Warn("工具使用统计落盘失败", "rows", len(rows), "err", logging.ErrText(err, 200))
		return
	}
	e.maybeRollupToolUsage(st)
}

// maybeRollupToolUsage 按 6h 节流把保留窗外的整天原始行折叠进 tool_use_daily 并删除
// （含日聚合保留窗/键数上限清理，见 domain.RollupAndPruneToolUse），
// 不这样 tool_use 桶会无限增长（日聚合要有人写才不是死代码）。
// 先占位再干活：并发 flush 不会各自扫一遍桶；失败留到下个窗口重试。
func (e *Engine) maybeRollupToolUsage(st *domain.StateStore) {
	now := time.Now()
	e.toolStatsMu.Lock()
	if !e.toolStatsLastRollup.IsZero() && now.Sub(e.toolStatsLastRollup) < toolStatsRollupEvery {
		e.toolStatsMu.Unlock()
		return
	}
	e.toolStatsLastRollup = now
	e.toolStatsMu.Unlock()
	if err := st.RollupAndPruneToolUse(now, toolStatsKeepDays); err != nil {
		slog.Warn("工具使用统计折叠失败", "err", logging.ErrText(err, 200))
	}
}

// FlushToolUsage 把缓冲区剩余行一次性落盘；先摘走缓冲再取 StateStore，不持 e.mu。
func (e *Engine) FlushToolUsage() {
	e.toolStatsMu.Lock()
	rows := e.toolStatsBuf
	e.toolStatsBuf = nil
	e.toolStatsLastFlush = time.Now()
	e.toolStatsMu.Unlock()
	if len(rows) > 0 {
		e.writeToolUseRows(rows)
	}
}

// ToolUsageReport 先 flush 再查库；无状态库返回空报告+nil（单测/未启用持久化路径）。
func (e *Engine) ToolUsageReport(days int) (domain.ToolUseReport, error) {
	e.FlushToolUsage()
	st := e.StateStore()
	if st == nil {
		return domain.EmptyToolUseReport(days), nil
	}
	return st.ToolUseReport(days, time.Now())
}

// ToolUseRows 先 flush 再查原始行；无状态库返回空页+nil。
func (e *Engine) ToolUseRows(q domain.ToolUseRowsQuery) (domain.ToolUseRowsPage, error) {
	e.FlushToolUsage()
	st := e.StateStore()
	if st == nil {
		_, limit, offset := domain.ClampStatsQuery(q.Days, q.Limit, q.Offset)
		return domain.ToolUseRowsPage{Rows: []domain.ToolUse{}, Limit: limit, Offset: offset}, nil
	}
	return st.ToolUseRows(q, time.Now())
}

// TodayTurnSummary 汇总今日 turn 记录（侧栏 dash）；无状态库返回零值+nil。
func (e *Engine) TodayTurnSummary() (domain.TurnDaySummary, error) {
	st := e.StateStore()
	if st == nil {
		return domain.TurnDaySummary{}, nil
	}
	return st.TurnUseDaySummary(time.Now())
}

// TurnUseRows 查 turn 记录行；无状态库返回空页+nil。
func (e *Engine) TurnUseRows(q domain.TurnUseRowsQuery) (domain.TurnUseRowsPage, error) {
	st := e.StateStore()
	if st == nil {
		_, limit, offset := domain.ClampStatsQuery(q.Days, q.Limit, q.Offset)
		return domain.TurnUseRowsPage{Rows: []domain.TurnUse{}, Limit: limit, Offset: offset}, nil
	}
	return st.TurnUseRows(q, time.Now())
}
