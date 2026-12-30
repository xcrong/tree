package transport

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// fakeStore 的默认统计实现：既有 HTTP 测试裸用 fakeStore 时满足 ThreadStore 接口。
func (f *fakeStore) ToolUsageReport(days int) (domain.ToolUseReport, error) {
	return domain.EmptyToolUseReport(days), nil
}

type statsStore struct {
	*fakeStore
	report domain.ToolUseReport
	err    error
	days   int
	calls  int
}

func (s *statsStore) ToolUsageReport(days int) (domain.ToolUseReport, error) {
	s.days = days
	s.calls++
	if s.err != nil {
		return domain.ToolUseReport{}, s.err
	}
	if s.report.Tools == nil {
		return domain.EmptyToolUseReport(days), nil
	}
	rep := s.report
	rep.Days = days
	return rep, nil
}

func getToolStats(t *testing.T, srv *Server, query string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/stats/tools"+query, nil))
	return rec
}

func TestHTTPStatsToolsDefaultsAndClamp(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
		want  int
	}{
		{"默认 7 天", "", 7},
		{"下界 clamp", "?days=0", 1},
		{"负数 clamp", "?days=-5", 1},
		{"上界 clamp", "?days=999", 90},
		{"正常值", "?days=14", 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := NewEventBus()
			store := &statsStore{fakeStore: newFakeStore(bus)}
			srv := NewServer(store, bus, "")
			rec := getToolStats(t, srv, tc.query)
			if rec.Code != http.StatusOK {
				t.Fatalf("应 200，实际 %d %s", rec.Code, rec.Body.String())
			}
			if store.calls != 1 || store.days != tc.want {
				t.Fatalf("days 口径不符: calls=%d days=%d want=%d", store.calls, store.days, tc.want)
			}
			var got toolStatsReportDTO
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Days != tc.want || got.Tools == nil || got.Daily == nil || got.Threads == nil {
				t.Fatalf("空数据应输出空切片与 clamp 后 days: %s", rec.Body.String())
			}
			if len(got.Tools) != 0 || len(got.Daily) != 0 || len(got.Threads) != 0 {
				t.Fatalf("空数据应为空: %s", rec.Body.String())
			}
		})
	}
}

func TestHTTPStatsToolsBadDays(t *testing.T) {
	bus := NewEventBus()
	store := &statsStore{fakeStore: newFakeStore(bus)}
	srv := NewServer(store, bus, "")
	rec := getToolStats(t, srv, "?days=abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 days 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	if store.calls != 0 {
		t.Fatalf("非法参数不该查询引擎")
	}
}

func TestHTTPStatsToolsDataShape(t *testing.T) {
	bus := NewEventBus()
	store := &statsStore{
		fakeStore: newFakeStore(bus),
		report: domain.ToolUseReport{
			From: "2026-01-01",
			Tools: []domain.ToolUseAgg{{
				Tool: "read", Calls: 3, Errs: 1,
				ErrKinds: map[string]int{"not_found": 1},
				DurP50Ms: 10, DurP90Ms: 90, DurMaxMs: 90,
				ArgsBytes: 100, OutBytes: 400, Spilled: 1,
				Origins: map[string]int{"top": 2, "codemode": 1},
			}},
			Daily:   []domain.ToolUseDay{{Date: "2026-01-01", Tool: "read", Calls: 3, Errs: 1}},
			Threads: []domain.ToolUseThread{{Thread: "th_1", Calls: 3, Errs: 1}},
		},
	}
	srv := NewServer(store, bus, "")
	rec := getToolStats(t, srv, "?days=3")
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["days"] != float64(3) || got["from"] != "2026-01-01" {
		t.Fatalf("days/from 不符: %s", rec.Body.String())
	}
	tools, ok := got["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools 形状不符: %s", rec.Body.String())
	}
	a := tools[0].(map[string]any)
	for k, want := range map[string]any{
		"tool": "read", "calls": float64(3), "errs": float64(1),
		"durP50Ms": float64(10), "durP90Ms": float64(90), "durMaxMs": float64(90),
		"argsBytes": float64(100), "outBytes": float64(400), "spilled": float64(1),
	} {
		if a[k] != want {
			t.Fatalf("tools[0].%s = %v, want %v", k, a[k], want)
		}
	}
	if got["daily"].([]any)[0].(map[string]any)["date"] != "2026-01-01" {
		t.Fatalf("daily 形状不符: %s", rec.Body.String())
	}
	if got["threads"].([]any)[0].(map[string]any)["thread"] != "th_1" {
		t.Fatalf("threads 形状不符: %s", rec.Body.String())
	}
}

func TestHTTPStatsToolsError(t *testing.T) {
	bus := NewEventBus()
	store := &statsStore{fakeStore: newFakeStore(bus), err: errors.New("状态库读失败")}
	srv := NewServer(store, bus, "")
	rec := getToolStats(t, srv, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("错误应按既有口径返回 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["error"] == "" {
		t.Fatalf("错误体不符: %s", rec.Body.String())
	}
}
