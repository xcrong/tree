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
	toolStatsDaysMax     = 90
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

type toolStatsReportDTO struct {
	Days    int                  `json:"days"`
	From    string               `json:"from"`
	Tools   []toolStatsAggDTO    `json:"tools"`
	Daily   []toolStatsDayDTO    `json:"daily"`
	Threads []toolStatsThreadDTO `json:"threads"`
}

func toolStatsDTOOf(rep domain.ToolUseReport) toolStatsReportDTO {
	out := toolStatsReportDTO{
		Days:    rep.Days,
		From:    rep.From,
		Tools:   []toolStatsAggDTO{},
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
	for _, d := range rep.Daily {
		out.Daily = append(out.Daily, toolStatsDayDTO{Date: d.Date, Tool: d.Tool, Calls: d.Calls, Errs: d.Errs})
	}
	for _, th := range rep.Threads {
		out.Threads = append(out.Threads, toolStatsThreadDTO{Thread: th.Thread, Calls: th.Calls, Errs: th.Errs})
	}
	return out
}

// getToolStats 返回 GET /api/stats/tools?days=N（默认 7，clamp 1..90）。
func (s *Server) getToolStats(w http.ResponseWriter, r *http.Request) {
	days := toolStatsDaysDefault
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeErr(w, r, http.StatusBadRequest, fmt.Errorf("days 参数须为整数"))
			return
		}
		days = n
	}
	if days < toolStatsDaysMin {
		days = toolStatsDaysMin
	}
	if days > toolStatsDaysMax {
		days = toolStatsDaysMax
	}
	rep, err := s.eng.ToolUsageReport(days)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, toolStatsDTOOf(rep))
}
