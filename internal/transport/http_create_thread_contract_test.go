package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// 建 Thread 契约：响应带 X-Event-Cursor（与 fork 同坐标系），
// 且首条 thread.created 事件已带 BranchID（先挂 Branch 再发事件，首快照与全量一致）。
func TestHTTPCreateThreadSnapshotCursorAndEventBranch(t *testing.T) {
	srv, fake, bus := newTestServer()
	rec := postJSON(t, srv, "/api/branches", `{"title":"b"}`)
	var br map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &br); err != nil {
		t.Fatal(err)
	}
	brID, _ := br["id"].(string)
	sub, _ := bus.SubscribeSince(bus.Head())
	cur := bus.Head() // 与 handler 内 snapshotCursor 同一坐标系（此时尚无事件）

	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("建 Thread 应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Event-Cursor"); got != formatCursor(cur) {
		t.Fatalf("响应 X-Event-Cursor 应=%q，实际=%q", formatCursor(cur), got)
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)
	if created["branchId"] != brID {
		t.Fatalf("全量 Thread 应带 branchId=%q，实际 %v", brID, created["branchId"])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ev, gap, ok := sub.Next(ctx)
	if !ok || gap || ev.Type != EventThreadCreated || ev.ThreadID != thID || ev.BranchID != brID {
		t.Fatalf("首条 thread.created 应带 BranchID=%q：ev=%+v gap=%v ok=%v", brID, ev, gap, ok)
	}
	th, _ := fake.GetThread(thID)
	if th.BranchID != brID {
		t.Fatalf("Thread.BranchID 应=%q，实际=%q", brID, th.BranchID)
	}
}

// statusFor 显式哨兵优先：ErrConflict 无论文案如何都 409（校验类文案不会误翻码）。
func TestStatusForErrConflictSentinel(t *testing.T) {
	if got := statusFor(fmt.Errorf("任意文案：至少一段空目录: %w", ErrConflict)); got != http.StatusConflict {
		t.Fatalf("ErrConflict 应 409，实际 %d", got)
	}
}
