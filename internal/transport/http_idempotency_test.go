package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// postWithKey 发一条带 Idempotency-Key 的 POST，回状态码与响应体。
func postWithKey(t *testing.T, srv *Server, path, body, key string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// newBranchThread 建 Branch + Thread，返回两个 ID。
func newBranchThread(t *testing.T, srv *Server) (string, string) {
	t.Helper()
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
	if brID == "" || thID == "" {
		t.Fatalf("建 Branch/Thread 失败: br=%q th=%q body=%s", brID, thID, rec.Body.String())
	}
	return brID, thID
}

// 幂等键：同一条命令重试（同 key 重复 POST）只执行一次 handler，第二次回放同一响应体。
// 客户端重试！= 用户发了两次消息：不会多落一条 user 消息。
func TestIdempotencyKeyReplaysCommand(t *testing.T) {
	srv, fake, _ := newTestServer()
	_, thID := newBranchThread(t, srv)
	body := `{"blocks":[{"kind":"text","text":"hi"}]}`

	code1, body1 := postWithKey(t, srv, "/api/threads/"+thID+"/prompt", body, "key-1")
	code2, body2 := postWithKey(t, srv, "/api/threads/"+thID+"/prompt", body, "key-1")
	if code1 != 200 || code2 != 200 {
		t.Fatalf("两次 prompt 都应 200，实际 %d/%d: %s / %s", code1, code2, body1, body2)
	}
	if body1 != body2 {
		t.Fatalf("第二次应回放同一响应体: %q vs %q", body1, body2)
	}
	th, _ := fake.GetThread(thID)
	if n := len(th.Messages); n != 1 {
		t.Fatalf("重复请求应只执行一次 handler，实际落了 %d 条消息", n)
	}

	// 没带该头的请求行为完全不变：连发两次就真的执行两次。
	if code, b := postWithKey(t, srv, "/api/threads/"+thID+"/prompt", body, ""); code != 200 {
		t.Fatalf("无 key 的 prompt 应 200，实际 %d %s", code, b)
	}
	if code, b := postWithKey(t, srv, "/api/threads/"+thID+"/prompt", body, ""); code != 200 {
		t.Fatalf("无 key 的 prompt 应 200，实际 %d %s", code, b)
	}
	if th, _ = fake.GetThread(thID); len(th.Messages) != 3 {
		t.Fatalf("无 key 的两次 prompt 应各执行一次，实际共 %d 条消息", len(th.Messages))
	}

	// 键按 (method, path, key) 命名：同一个 key 用在别的路由上是另一条命令，照常执行。
	code3, body3 := postWithKey(t, srv, "/api/threads/"+thID+"/archive", `{"archived":true}`, "key-1")
	if code3 != 200 || strings.TrimSpace(body3) != "{}" {
		t.Fatalf("同 key 不同路径应另行执行: %d %q", code3, body3)
	}
}

// 失败响应不入缓存：同 key 重试在条件变了之后必须真的重新执行，
// 不能被十分钟前的 409 冻住（归档→发不出去→取消归档→重试应成功）。
func TestIdempotencyDoesNotCacheFailures(t *testing.T) {
	srv, fake, _ := newTestServer()
	_, thID := newBranchThread(t, srv)
	body := `{"blocks":[{"kind":"text","text":"hi"}]}`

	if code, _ := postWithKey(t, srv, "/api/threads/"+thID+"/archive", `{"archived":true}`, "key-a"); code != 200 {
		t.Fatalf("归档应 200，实际 %d", code)
	}
	code, _ := postWithKey(t, srv, "/api/threads/"+thID+"/prompt", body, "key-b")
	if code != http.StatusConflict {
		t.Fatalf("归档后 prompt 应 409，实际 %d", code)
	}
	if code, _ := postWithKey(t, srv, "/api/threads/"+thID+"/archive", `{"archived":false}`, "key-c"); code != 200 {
		t.Fatalf("取消归档应 200，实际 %d", code)
	}
	// 同一 key 重试：条件已恢复，应真的执行（不是回放旧 409）。
	code, out := postWithKey(t, srv, "/api/threads/"+thID+"/prompt", body, "key-b")
	if code != 200 {
		t.Fatalf("取消归档后同 key 重试应 200，实际 %d %s", code, out)
	}
	if th, _ := fake.GetThread(thID); len(th.Messages) != 1 {
		t.Fatalf("重试应在此时执行一次，实际 %d 条消息", len(th.Messages))
	}
}
