package transport

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// TestHTTPForkThread 锁定 POST /api/threads/{id}/fork 契约：
// messageIndex 必填、前缀消息只到该条之前（该条进 draft 草稿）、绑定继承、Branch 关联、
// 错误码（不存在 404 / SubThread、越界、非 user 400）。
func TestHTTPForkThread(t *testing.T) {
	srv, fake, _ := newTestServer()
	rec := postJSON(t, srv, "/api/branches", `{"title":"p"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var br map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &br); err != nil {
		t.Fatal(err)
	}
	brID, _ := br["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"源","providerId":"a","model":"m","thinkingEffort":"high"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	srcID, _ := created["id"].(string)

	// 四条消息：user / assistant / user / assistant，分叉点 2。
	fake.mu.Lock()
	src := fake.threads[srcID]
	src.Workspaces = []domain.Workspace{{Path: t.TempDir()}}
	src.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q1"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a1"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a2"}}},
	}
	fake.subs["th_sub"] = &domain.SubThread{ID: "th_sub", ParentThreadID: srcID, BranchID: brID, Kind: domain.KindWorker, Status: domain.StatusPending}
	fake.mu.Unlock()

	rec = postJSON(t, srv, "/api/threads/"+srcID+"/fork", `{"messageIndex":2}`)
	if rec.Code != 201 {
		t.Fatalf("分叉应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Event-Cursor") == "" {
		t.Fatalf("分叉快照应带 X-Event-Cursor")
	}
	var forked map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &forked); err != nil {
		t.Fatal(err)
	}
	if forked["id"] == srcID || forked["title"] != "从此处分叉" || forked["branchId"] != brID ||
		forked["providerId"] != "a" || forked["model"] != "m" || forked["thinkingEffort"] != "high" {
		t.Fatalf("分叉回包头不对: %s", rec.Body.String())
	}
	msgs, _ := forked["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("分叉历史只应含分叉点之前的 2 条消息: %s", rec.Body.String())
	}
	draftRaw, _ := json.Marshal(forked["draft"])
	if !strings.Contains(string(draftRaw), "q2") {
		t.Fatalf("分叉点 user 消息应进 draft 草稿: %s", rec.Body.String())
	}
	bodies := []string{"q1", "a1"}
	for i, m := range msgs {
		item, _ := m.(map[string]any)
		blocks, _ := item["blocks"].([]any)
		if len(blocks) == 0 {
			t.Fatalf("消息 %d 无块: %v", i, m)
		}
		blk, _ := blocks[0].(map[string]any)
		if blk["text"] != bodies[i] {
			t.Fatalf("消息 %d 文本应 %q，实际 %v", i, bodies[i], blk["text"])
		}
	}
	// 源消息原文未改。
	fake.mu.Lock()
	srcMsgs := fake.threads[srcID].Messages
	branchIDs := fake.branches[brID].ThreadIDs
	fake.mu.Unlock()
	if len(srcMsgs) != 4 || len(branchIDs) != 2 || branchIDs[1] != forked["id"] {
		t.Fatalf("源消息或 Branch 关联不对: src=%d branch=%v", len(srcMsgs), branchIDs)
	}

	// 错误码：缺参数 / 非法下标 / 非 user / SubThread / 不存在。
	for _, tc := range []struct {
		id, body string
		want     int
	}{
		{srcID, `{}`, 400},
		{srcID, `{"messageIndex":-1}`, 400},
		{srcID, `{"messageIndex":4}`, 400},
		{srcID, `{"messageIndex":1}`, 400},
		{"th_sub", `{"messageIndex":0}`, 400},
		{"th_999", `{"messageIndex":0}`, 404},
		{srcID, `not-json`, 400},
	} {
		r := postJSON(t, srv, "/api/threads/"+tc.id+"/fork", tc.body)
		if r.Code != tc.want {
			t.Fatalf("fork %s %s 应 %d，实际 %d %s", tc.id, tc.body, tc.want, r.Code, r.Body.String())
		}
		if !strings.Contains(r.Body.String(), "error") {
			t.Fatalf("错误响应应带 error: %s", r.Body.String())
		}
	}
}
