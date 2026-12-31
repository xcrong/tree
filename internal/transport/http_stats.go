package transport

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

const (
	toolStatsDaysDefault = 7
	toolStatsDaysMin     = 1
	toolStatsDaysMax     = domain.StatsQueryMaxDays
)

type toolStatsErrMsgDTO struct {
	Msg   string `json:"msg"`
	Count int    `json:"count"`
}

type toolStatsAggDTO struct {
	Tool      string               `json:"tool"`
	Calls     int                  `json:"calls"`
	Errs      int                  `json:"errs"`
	ErrKinds  map[string]int       `json:"errKinds"`
	ErrMsgs   []toolStatsErrMsgDTO `json:"errMsgs"`
	DurP50Ms  int64                `json:"durP50Ms"`
	DurP90Ms  int64                `json:"durP90Ms"`
	DurMaxMs  int64                `json:"durMaxMs"`
	ArgsBytes int64                `json:"argsBytes"`
	OutBytes  int64                `json:"outBytes"`
	Spilled   int                  `json:"spilled"`
	Origins   map[string]int       `json:"origins"`
}

type toolStatsDayDTO struct {
	Date  string `json:"date"`
	Tool  string `json:"tool"`
	Calls int    `json:"calls"`
	Errs  int    `json:"errs"`
}

type toolStatsThreadDTO struct {
	Thread string `json:"thread"`
	Calls  int    `json:"calls"`
	Errs   int    `json:"errs"`
}

type toolStatsModelDTO struct {
	Model    string               `json:"model"`
	Calls    int                  `json:"calls"`
	Errs     int                  `json:"errs"`
	ErrKinds map[string]int       `json:"errKinds"`
	ErrMsgs  []toolStatsErrMsgDTO `json:"errMsgs"`
	OutBytes int64                `json:"outBytes"`
}

type toolStatsReportDTO struct {
	Days    int                  `json:"days"`
	From    string               `json:"from"`
	Tools   []toolStatsAggDTO    `json:"tools"`
	Models  []toolStatsModelDTO  `json:"models"`
	Daily   []toolStatsDayDTO    `json:"daily"`
	Threads []toolStatsThreadDTO `json:"threads"`
}

func toolStatsDTOOf(rep domain.ToolUseReport) toolStatsReportDTO {
	out := toolStatsReportDTO{
		Days:    rep.Days,
		From:    rep.From,
		Tools:   []toolStatsAggDTO{},
		Models:  []toolStatsModelDTO{},
		Daily:   []toolStatsDayDTO{},
		Threads: []toolStatsThreadDTO{},
	}
	for _, a := range rep.Tools {
		errKinds := a.ErrKinds
		if errKinds == nil {
			errKinds = map[string]int{}
		}
		origins := a.Origins
		if origins == nil {
			origins = map[string]int{}
		}
		errMsgs := []toolStatsErrMsgDTO{}
		for _, m := range a.ErrMsgs {
			errMsgs = append(errMsgs, toolStatsErrMsgDTO{Msg: m.Msg, Count: m.Count})
		}
		out.Tools = append(out.Tools, toolStatsAggDTO{
			Tool: a.Tool, Calls: a.Calls, Errs: a.Errs, ErrKinds: errKinds, ErrMsgs: errMsgs,
			DurP50Ms: a.DurP50Ms, DurP90Ms: a.DurP90Ms, DurMaxMs: a.DurMaxMs,
			ArgsBytes: a.ArgsBytes, OutBytes: a.OutBytes, Spilled: a.Spilled, Origins: origins,
		})
	}
	for _, m := range rep.Models {
		errKinds := m.ErrKinds
		if errKinds == nil {
			errKinds = map[string]int{}
		}
		errMsgs := []toolStatsErrMsgDTO{}
		for _, em := range m.ErrMsgs {
			errMsgs = append(errMsgs, toolStatsErrMsgDTO{Msg: em.Msg, Count: em.Count})
		}
		out.Models = append(out.Models, toolStatsModelDTO{
			Model: m.Model, Calls: m.Calls, Errs: m.Errs, ErrKinds: errKinds, ErrMsgs: errMsgs, OutBytes: m.OutBytes,
		})
	}
	for _, d := range rep.Daily {
		out.Daily = append(out.Daily, toolStatsDayDTO{Date: d.Date, Tool: d.Tool, Calls: d.Calls, Errs: d.Errs})
	}
	for _, th := range rep.Threads {
		out.Threads = append(out.Threads, toolStatsThreadDTO{Thread: th.Thread, Calls: th.Calls, Errs: th.Errs})
	}
	return out
}

// statsDaysParam 解析 days（默认 7，clamp 1..StatsQueryMaxDays）；非法回 error。
func statsDaysParam(r *http.Request) (int, error) {
	days := toolStatsDaysDefault
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, fmt.Errorf("days 参数须为整数")
		}
		days = n
	}
	if days < toolStatsDaysMin {
		days = toolStatsDaysMin
	}
	if days > toolStatsDaysMax {
		days = toolStatsDaysMax
	}
	return days, nil
}

// statsPageParams 解析 limit/offset（clamp 在 domain.ClampStatsQuery 统一执行）；非法回 error。
func statsPageParams(r *http.Request) (limit, offset int, err error) {
	for _, kv := range []struct {
		name string
		dst  *int
	}{{"limit", &limit}, {"offset", &offset}} {
		if raw := strings.TrimSpace(r.URL.Query().Get(kv.name)); raw != "" {
			n, aerr := strconv.Atoi(raw)
			if aerr != nil {
				return 0, 0, fmt.Errorf("%s 参数须为整数", kv.name)
			}
			*kv.dst = n
		}
	}
	return limit, offset, nil
}

// getToolStats 返回 GET /api/stats/tools?days=N（默认 7，clamp 1..90）。
func (s *Server) getToolStats(w http.ResponseWriter, r *http.Request) {
	days, err := statsDaysParam(r)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	rep, err := s.eng.ToolUsageReport(days)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, toolStatsDTOOf(rep))
}

type toolUseRowDTO struct {
	Ts        int64  `json:"ts"`
	DurMs     int64  `json:"durMs"`
	LockMs    int64  `json:"lockMs"`
	Tool      string `json:"tool"`
	Thread    string `json:"thread"`
	Sub       bool   `json:"sub,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Origin    string `json:"origin,omitempty"`
	Parent    string `json:"parent,omitempty"`
	CallID    string `json:"callId,omitempty"`
	Status    string `json:"status,omitempty"`
	ErrKind   string `json:"errKind,omitempty"`
	ErrMsg    string `json:"errMsg,omitempty"`
	ArgsBytes int    `json:"argsBytes,omitempty"`
	OutBytes  int    `json:"outBytes,omitempty"`
	Spilled   bool   `json:"spilled,omitempty"`
	ExitCode  int    `json:"exitCode"`
	Bg        bool   `json:"bg,omitempty"`
	Model     string `json:"model,omitempty"`
	Desc      string `json:"desc,omitempty"`
}

type toolUseRowsDTO struct {
	Rows    []toolUseRowDTO `json:"rows"`
	Limit   int             `json:"limit"`
	Offset  int             `json:"offset"`
	HasMore bool            `json:"hasMore"`
}

// getToolUseRows 返回 GET /api/stats/tooluse?tool=&errKind=&model=&thread=&days=&limit=&offset=
// 原始行新→旧分页（limit 硬上限 StatsRowsQueryMaxLimit，days 硬上限 StatsQueryMaxDays）。
// 行带 callId，可回 thread.jsonl 按 ToolID 定位原文（codemode 嵌套行 parent 指外层调用）。
func (s *Server) getToolUseRows(w http.ResponseWriter, r *http.Request) {
	days, err := statsDaysParam(r)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	limit, offset, err := statsPageParams(r)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	q := r.URL.Query()
	page, err := s.eng.ToolUseRows(domain.ToolUseRowsQuery{
		Tool: strings.TrimSpace(q.Get("tool")), ErrKind: strings.TrimSpace(q.Get("errKind")),
		Model: strings.TrimSpace(q.Get("model")), Thread: strings.TrimSpace(q.Get("thread")),
		Days: days, Limit: limit, Offset: offset,
	})
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	out := toolUseRowsDTO{Rows: []toolUseRowDTO{}, Limit: page.Limit, Offset: page.Offset, HasMore: page.HasMore}
	for _, row := range page.Rows {
		out.Rows = append(out.Rows, toolUseRowDTO{
			Ts: row.Ts, DurMs: row.DurMs, LockMs: row.LockMs, Tool: row.Tool, Thread: row.Thread,
			Sub: row.Sub, Kind: row.Kind, Origin: row.Origin, Parent: row.Parent, CallID: row.CallID,
			Status: row.Status, ErrKind: row.ErrKind, ErrMsg: row.ErrMsg,
			ArgsBytes: row.ArgsBytes, OutBytes: row.OutBytes, Spilled: row.Spilled,
			ExitCode: row.ExitCode, Bg: row.Bg, Model: row.Model, Desc: row.Desc,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type turnUseRowDTO struct {
	Ts          int64  `json:"ts"`
	Thread      string `json:"thread"`
	Task        string `json:"task,omitempty"`
	Sub         bool   `json:"sub,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Model       string `json:"model,omitempty"`
	Provider    string `json:"provider,omitempty"`
	TreeVersion string `json:"treeVersion,omitempty"`
	Status      string `json:"status"`
	DurMs       int64  `json:"durMs"`
	Iterations  int    `json:"iterations"`
	UsageIn     int    `json:"usageIn,omitempty"`
	UsageOut    int    `json:"usageOut,omitempty"`
	UsageCached int    `json:"usageCached,omitempty"`
	ErrKind     string `json:"errKind,omitempty"`
}

type turnUseRowsDTO struct {
	Rows    []turnUseRowDTO `json:"rows"`
	Limit   int             `json:"limit"`
	Offset  int             `json:"offset"`
	HasMore bool            `json:"hasMore"`
}

// getTurnUseRows 返回 GET /api/stats/turns?thread=&model=&status=&days=&limit=&offset=
// turn 记录行新→旧分页（上限口径同原始行查询）。
func (s *Server) getTurnUseRows(w http.ResponseWriter, r *http.Request) {
	days, err := statsDaysParam(r)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	limit, offset, err := statsPageParams(r)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	q := r.URL.Query()
	page, err := s.eng.TurnUseRows(domain.TurnUseRowsQuery{
		Thread: strings.TrimSpace(q.Get("thread")), Model: strings.TrimSpace(q.Get("model")),
		Status: strings.TrimSpace(q.Get("status")),
		Days:   days, Limit: limit, Offset: offset,
	})
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	out := turnUseRowsDTO{Rows: []turnUseRowDTO{}, Limit: page.Limit, Offset: page.Offset, HasMore: page.HasMore}
	for _, row := range page.Rows {
		out.Rows = append(out.Rows, turnUseRowDTO{
			Ts: row.Ts, Thread: row.Thread, Task: row.Task, Sub: row.Sub, Kind: row.Kind,
			Model: row.Model, Provider: row.Provider, TreeVersion: row.TreeVersion, Status: row.Status,
			DurMs: row.DurMs, Iterations: row.Iterations,
			UsageIn: row.UsageIn, UsageOut: row.UsageOut, UsageCached: row.UsageCached, ErrKind: row.ErrKind,
		})
	}
	writeJSON(w, http.StatusOK, out)
}
