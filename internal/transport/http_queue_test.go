package transport

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// /queue 排队路由与唤醒队列映射测试：从 http_test.go 拆出（加 /queue 测试后该文件 1048 行，
// 越过单文件 <1000 行红线）；仍留 transport 包内共用 newTestServer/postJSON/fakeStore。

// QueueBlocks 冒烟：无跑中概念，直接复用 PromptBlocks 口径（空闲 queue 同 prompt）。
func (f *fakeStore) QueueBlocks(_ context.Context, threadID string, inputs []BlockInput) (string, error) {
	return f.PromptBlocks(context.Background(), threadID, inputs)
}

// TestHTTPQueue 排队路由：空闲同 prompt 200 回 {taskId}；空 blocks 400；不存在 404；归档后 409。
func TestHTTPQueue(t *testing.T) {
	srv, _, _ := newTestServer()
	rec := postJSON(t, srv, "/api/branches", `{"title":"demo"}`)
	var branch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	brID, _ := branch["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t1"}`)
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)

	rec = postJSON(t, srv, "/api/threads/"+thID+"/queue", `{"blocks":[{"kind":"text","text":"排队"}]}`)
	if rec.Code != 200 {
		t.Fatalf("queue 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["taskId"] == "" {
		t.Fatalf("queue 回包不对: %s err=%v", rec.Body.String(), err)
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/queue", `{}`)
	if rec.Code != 400 {
		t.Fatalf("queue 缺 blocks 应 400，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/threads/th_404/queue", `{"blocks":[{"kind":"text","text":"hi"}]}`)
	if rec.Code != 404 {
		t.Fatalf("queue 不存在应 404，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/archive", `{"archived":true}`)
	if rec.Code != 200 {
		t.Fatalf("归档失败: %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/queue", `{"blocks":[{"kind":"text","text":"hi"}]}`)
	if rec.Code != 409 {
		t.Fatalf("归档后 queue 应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
}

// TestToWakeQueueSource text 块归 "user"（/queue 提示词），exec/子任务 done 判定保持；
// Super 派发 Thread 的三类回执（failed/succeeded/needs_user）按 Args 各自归类。
func TestToWakeQueueSource(t *testing.T) {
	items := toWakeQueue([]domain.Block{
		{Kind: "text", Text: "排队提示词"},
		{Kind: "done", Name: "bg_1", Args: "exec", Text: "Background exec bg_1 completed"},
		{Kind: "done", Name: "th_2", Text: "SubThread th_2 (子) completed"},
		{Kind: "done", Name: "th_3", Args: "thread_succeeded", Text: "[Thread completed] th_3 (派发) finished with status succeeded."},
		{Kind: "done", Name: "th_4", Args: "thread_failed", Text: "[Thread failed] th_4 (派发) ended in failure: boom"},
		{Kind: "done", Name: "th_5", Args: "thread_needs_user", Text: "[Thread needs user] th_5 (派发) is waiting on a user decision: 走哪条路？"},
	})
	if len(items) != 6 {
		t.Fatalf("应映射 6 项，实际 %d", len(items))
	}
	want := []string{"user", "exec", "subthread", "thread_succeeded", "thread_failed", "thread_needs_user"}
	for i, w := range want {
		if items[i].Source != w {
			t.Fatalf("第 %d 项 source 应 %s，实际 %q", i, w, items[i].Source)
		}
	}
	if items[0].Label != "排队提示词" {
		t.Fatalf("text 块 label 应取正文首行，实际 %q", items[0].Label)
	}
}
