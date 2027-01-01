package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

// ArchiveBranch 仿 Engine 归档语义：归档级联归档整棵子树（记 PreArchiveStatus、归属盖各自顶层 Thread ID、
// 清 unread），取消归档只翻 Branch 自身、threads 保持归档；目标态已一致时 no-op 不发事件。
// （放本文件：http_test.go 已贴 1000 行红线，fakeStore 的归档实现随归档测试走。）
func (f *fakeStore) ArchiveBranch(branchID string, archived bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[branchID]
	if !ok {
		return fmt.Errorf("Branch %s 不存在%w", branchID, ErrNotFound)
	}
	changed := b.Archived != archived
	if !archived {
		if !changed {
			return nil
		}
		b.Archived = false
		f.bus.Publish(Event{Type: EventBranchArchived, BranchID: branchID, Payload: false})
		return nil
	}
	b.Archived = true
	for _, id := range b.ThreadIDs {
		t, ok := f.threads[id]
		if !ok {
			continue
		}
		if t.Status != domain.StatusArchived {
			t.PreArchiveStatus = t.Status
			t.ArchiveID = id
			t.Status = domain.StatusArchived
			t.Unread = false
			f.bus.Publish(Event{Type: EventThreadArchived, ThreadID: id, BranchID: branchID, Payload: true})
		}
		for _, cid := range t.Children {
			s, ok := f.subs[cid]
			if !ok || s.Status == domain.StatusArchived {
				continue
			}
			s.PreArchiveStatus = s.Status
			s.ArchiveID = id
			s.Status = domain.StatusArchived
			f.bus.Publish(Event{Type: EventThreadArchived, ThreadID: cid, ParentThreadID: id, BranchID: branchID, Payload: true})
		}
	}
	if changed {
		f.bus.Publish(Event{Type: EventBranchArchived, BranchID: branchID, Payload: true})
	}
	return nil
}

// TestHTTPBranchArchive：POST /api/branches/{id}/archive {archived} 的归档/取消归档契约：
// 归档级联归档整棵子树（threads status archived、Branch archived=true、activeThreadCount=0），
// 取消归档只恢复 Branch 自身（threads 保持归档）；GET /api/branches 全量含已归档 Branch 且带 archived 字段；
// 已归档 Branch 建 Thread 409；不存在 404；SSE 先级联 thread.archived(true) 后 branch.archived(true)。
func TestHTTPBranchArchive(t *testing.T) {
	srv, _, bus := newTestServer()
	h := srv.Handler()
	getJSON := func(path string) map[string]any {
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
	brID, _ := br["id"].(string)
	if br["archived"] != false {
		t.Fatalf("新建 Branch 应 archived=false，实际 %v", br["archived"])
	}
	var tids []string
	for i := 0; i < 2; i++ {
		r := postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t"}`)
		if r.Code != http.StatusCreated {
			t.Fatalf("建 Thread 码=%d 体=%s", r.Code, r.Body.String())
		}
		var th map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &th); err != nil {
			t.Fatal(err)
		}
		tids = append(tids, th["id"].(string))
	}

	sub, _ := bus.SubscribeSince(bus.Head())
	rec = postJSON(t, srv, "/api/branches/"+brID+"/archive", `{"archived":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("归档 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	gotB := getJSON("/api/branches/" + brID)
	if gotB["archived"] != true || gotB["activeThreadCount"] != float64(0) {
		t.Fatalf("归档后 Branch 应 archived=true 且 activeThreadCount=0，实际 %v", gotB)
	}
	if ids, _ := gotB["threadIds"].([]any); len(ids) != 2 {
		t.Fatalf("threadIds 应保持全量 2 个，实际 %v", gotB["threadIds"])
	}
	// 列表口径：全量含已归档 Branch（不按 archived 过滤），archived 字段标出。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/branches 码=%d", rec.Code)
	}
	var list []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range list {
		if it["id"] == brID {
			found = true
			if it["archived"] != true {
				t.Fatalf("列表项应带 archived=true，实际 %v", it)
			}
		}
	}
	if !found {
		t.Fatalf("列表应含已归档 Branch %s（全量含归档，前端按 archived 过滤）: %v", brID, list)
	}
	for _, tid := range tids {
		if got := getJSON("/api/threads/" + tid); got["status"] != "archived" {
			t.Fatalf("归档 Branch 应级联归档 Thread %s，实际 status=%v", tid, got["status"])
		}
	}
	if r := postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"x"}`); r.Code != http.StatusConflict {
		t.Fatalf("已归档 Branch 建 Thread 应 409，实际 %d %s", r.Code, r.Body.String())
	}
	// 事件：级联 thread.archived(true) 先行，末条 branch.archived(true)。
	var evs []Event
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		ev, _, ok := sub.Next(ctx)
		cancel()
		if !ok {
			t.Fatalf("未等到 branch.archived，已收 %d 条: %+v", len(evs), evs)
		}
		evs = append(evs, ev)
		if ev.Type == EventBranchArchived {
			break
		}
	}
	if len(evs) != len(tids)+1 {
		t.Fatalf("应发 %d 条 thread.archived + 1 条 branch.archived，实际 %d 条", len(tids), len(evs))
	}
	for i, tid := range tids {
		if evs[i].Type != EventThreadArchived || evs[i].ThreadID != tid || evs[i].Payload != true || evs[i].BranchID != brID {
			t.Fatalf("第 %d 条应为 thread.archived(%s,true)，实际 %+v", i, tid, evs[i])
		}
	}
	if evs[len(evs)-1].Type != EventBranchArchived || evs[len(evs)-1].Payload != true || evs[len(evs)-1].BranchID != brID {
		t.Fatalf("末条应为 branch.archived(true)，实际 %+v", evs[len(evs)-1])
	}

	// 取消归档 Branch：只恢复 Branch 自身，threads 保持归档；只发 branch.archived(false)。
	rec = postJSON(t, srv, "/api/branches/"+brID+"/archive", `{"archived":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("取消归档 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	if gotB := getJSON("/api/branches/" + brID); gotB["archived"] != false {
		t.Fatalf("取消归档后 Branch 应 archived=false，实际 %v", gotB["archived"])
	}
	for _, tid := range tids {
		if got := getJSON("/api/threads/" + tid); got["status"] != "archived" {
			t.Fatalf("取消归档 Branch 不得复活 Thread %s，实际 status=%v", tid, got["status"])
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	ev, _, ok := sub.Next(ctx)
	cancel()
	if !ok || ev.Type != EventBranchArchived || ev.Payload != false || ev.BranchID != brID {
		t.Fatalf("取消归档 Branch 应只发 branch.archived(false)，实际 ok=%v %+v", ok, ev)
	}
	// 负向断言（取消归档 Branch 不应补发 thread.archived）：观察窗内无后续事件。
	ctx, cancel = context.WithTimeout(context.Background(), 120*time.Millisecond)
	_, _, extra := sub.Next(ctx)
	cancel()
	if extra {
		t.Fatal("取消归档 Branch 不应额外发事件（尤其不得发 thread.archived）")
	}
	// 恢复活跃后可再建 Thread。
	if r := postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"x"}`); r.Code != http.StatusCreated {
		t.Fatalf("取消归档 Branch 后建 Thread 应 201，实际 %d %s", r.Code, r.Body.String())
	}
	if r := postJSON(t, srv, "/api/branches/br_404/archive", `{"archived":true}`); r.Code != http.StatusNotFound {
		t.Fatalf("归档不存在 Branch 应 404，实际 %d %s", r.Code, r.Body.String())
	}
	if r := postJSON(t, srv, "/api/branches/"+brID+"/archive", `{"archived":`); r.Code != http.StatusBadRequest {
		t.Fatalf("坏 JSON 应 400，实际 %d %s", r.Code, r.Body.String())
	}
}
