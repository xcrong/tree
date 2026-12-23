package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 最小复现：Branch DTO 必须带按真实 Thread 状态统计的 activeThreadCount，
// 且 threadIds 保持全量语义（含归档）；否则侧栏未展开的 Branch 会把归档 Thread 也计入，
// 展开后才变小。
func TestBranchActiveThreadCount(t *testing.T) {
	srv, _, _ := newTestServer()
	h := srv.Handler()
	readBranch := func(path string) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s 码=%d 体=%s", path, rec.Code, rec.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	rec := postJSON(t, srv, "/api/branches", `{"title":"demo"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var br map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &br); err != nil {
		t.Fatal(err)
	}
	brID := br["id"].(string)
	if got := br["activeThreadCount"]; got != float64(0) {
		t.Fatalf("空 Branch activeThreadCount 应为 0，实际 %v", got)
	}

	var ids []string
	for i := 0; i < 3; i++ {
		r := postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t"}`)
		if r.Code != http.StatusCreated {
			t.Fatalf("建 Thread 码=%d 体=%s", r.Code, r.Body.String())
		}
		var th map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &th); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, th["id"].(string))
	}

	// 归档一个：列表和单 Branch 都要报 2，threadIds 仍是 3 个全量。
	r := postJSON(t, srv, "/api/threads/"+ids[1]+"/archive", `{"archived":true}`)
	if r.Code != http.StatusOK {
		t.Fatalf("归档码=%d 体=%s", r.Code, r.Body.String())
	}
	for _, path := range []string{"/api/branches", "/api/branches/" + brID} {
		var b map[string]any
		if path == "/api/branches" {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			var list []map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
				t.Fatalf("Branch 列表不对: %s err=%v", rec.Body.String(), err)
			}
			b = list[0]
		} else {
			b = readBranch(path)
		}
		if got := b["activeThreadCount"]; got != float64(2) {
			t.Fatalf("GET %s activeThreadCount 应为 2，实际 %v", path, got)
		}
		if got := b["threadIds"]; len(got.([]any)) != 3 {
			t.Fatalf("GET %s threadIds 应保持全量 3 个，实际 %v", path, got)
		}
	}

	// 取消归档恢复 3。
	r = postJSON(t, srv, "/api/threads/"+ids[1]+"/archive", `{"archived":false}`)
	if r.Code != http.StatusOK {
		t.Fatalf("取消归档码=%d 体=%s", r.Code, r.Body.String())
	}
	if got := readBranch("/api/branches/" + brID)["activeThreadCount"]; got != float64(3) {
		t.Fatalf("取消归档后 activeThreadCount 应为 3，实际 %v", got)
	}
}
