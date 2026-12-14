package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// TestHTTPThreadProviderBinding 建 Thread 透传 providerId/model 并回显；
// 旧 provider 别名已作废（传了按忽略，不回显）。
func TestHTTPThreadProviderBinding(t *testing.T) {
	srv, _, _ := newTestServer()
	fake := &fakeProviders{
		all:     []ProviderInfo{{ID: "a", Model: "m1"}},
		current: "a",
	}
	srv.SetProviders(fake)

	rec := postJSON(t, srv, "/api/branches", `{"title":"p"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var branch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	brID, _ := branch["id"].(string)

	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t","providerId":"a","model":"mm"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created["providerId"] != "a" || created["model"] != "mm" {
		t.Fatalf("建 Thread 应回显绑定: %s", rec.Body.String())
	}
	// 旧别名 provider 已作废：传了按忽略，回包不回显。
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t2","provider":"a","model":"m2"}`)
	if rec.Code != 201 {
		t.Fatalf("旧别名应被忽略仍 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var created2 map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created2); err != nil {
		t.Fatal(err)
	}
	if pid, _ := created2["providerId"].(string); pid != "" {
		t.Fatalf("旧 provider 别名应作废不透传: %s", rec.Body.String())
	}
	// 未知 providerId 早 400。
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t3","providerId":"nope"}`)
	if rec.Code != 400 {
		t.Fatalf("未知 providerId 应 400，实际 %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	if strings.Contains(strings.ToLower(rec.Body.String()), "secret") || strings.Contains(rec.Body.String(), "假明文") {
		t.Fatalf("列表不应含明文: %s", rec.Body.String())
	}
}

// TestHTTPThreadThinkingEffort PUT provider 带 thinkingEffort 落存量、
// 非法值 400、未传 thinkingEffort 不调用 setter（保持存量）、传空清除。
func TestHTTPThreadThinkingEffort(t *testing.T) {
	srv, fake, _ := newTestServer()
	rec := postJSON(t, srv, "/api/branches", `{"title":"p"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var branch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	brID, _ := branch["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)

	put := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRecorder()
		srv.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodPut, "/api/threads/"+thID+"/provider", strings.NewReader(body)))
		return r
	}
	stored := func() string {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.threads[thID].ThinkingEffort
	}
	calls := func() int {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.effortSets
	}

	// 预置存量后未传 thinkingEffort：不调 setter，存量保持。
	fake.mu.Lock()
	fake.threads[thID].ThinkingEffort = "low"
	fake.mu.Unlock()
	rec = put(`{"providerId":"a","model":"m"}`)
	if rec.Code != 200 {
		t.Fatalf("PUT 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	if calls() != 0 || stored() != "low" {
		t.Fatalf("未传 thinkingEffort 不应调 setter/改存量，calls=%d stored=%q", calls(), stored())
	}
	var dto map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto["thinkingEffort"] != "low" {
		t.Fatalf("回包应回显存量强度: %s", rec.Body.String())
	}

	// 传强度：规范化落到 fakeStore 并回显。
	rec = put(`{"providerId":"a","model":"m","thinkingEffort":" HIGH "}`)
	if rec.Code != 200 {
		t.Fatalf("带强度 PUT 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	if calls() != 1 || stored() != "high" {
		t.Fatalf("强度应落存量，calls=%d stored=%q", calls(), stored())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto["thinkingEffort"] != "high" {
		t.Fatalf("回包应回显新强度: %s", rec.Body.String())
	}

	// 非法值 400，且原子拒绝：同单里的 provider/model 不落盘、存量强度不动。
	rec = put(`{"providerId":"b","model":"m2","thinkingEffort":"banana"}`)
	if rec.Code != 400 {
		t.Fatalf("非法强度应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	fake.mu.Lock()
	bind := fake.threads[thID]
	fake.mu.Unlock()
	if bind.ProviderID != "a" || bind.Model != "m" || bind.ThinkingEffort != "high" {
		t.Fatalf("非法强度应整体拒绝不改存量，实际 provider=%q model=%q effort=%q", bind.ProviderID, bind.Model, bind.ThinkingEffort)
	}

	// 传空=清除回自动。
	rec = put(`{"providerId":"a","model":"m","thinkingEffort":""}`)
	if rec.Code != 200 {
		t.Fatalf("传空清除应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	if stored() != "" {
		t.Fatalf("传空应清除存量，实际 %q", stored())
	}
}

// TestThreadStripReasoningTransparents 守下发剥离口：思考透传值
// （Signature/Encrypted/Redacted + 借道 Args）永不到前端，
// reasoning_encrypted 整块过滤；非思考块与落盘存储不受影响。
func TestThreadStripReasoningTransparents(t *testing.T) {
	const (
		sigVal = "SIG-SECRET-111"
		encVal = "ENC-SECRET-222"
		redVal = "RED-SECRET-333"
	)
	srv, fake, _ := newTestServer()
	rec := postJSON(t, srv, "/api/branches", `{"title":"p"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var branch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	brID, _ := branch["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)

	fake.mu.Lock()
	th := fake.threads[thID]
	th.Messages = []domain.Message{{
		Role: "assistant",
		Blocks: []domain.Block{
			{Kind: "reasoning", Text: "想了一想", Args: sigVal, Signature: sigVal},
			{Kind: "reasoning_summary", Text: "摘要", Signature: sigVal},
			{Kind: "reasoning_encrypted", Text: "", Encrypted: encVal},
			{Kind: "reasoning", Text: "", Redacted: redVal},
			{Kind: "text", Text: "答复"},
			{Kind: "toolcall", Name: "read", Args: `{"path":"x"}`},
		},
	}}
	fake.mu.Unlock()

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+thID, nil))
	if rec.Code != 200 {
		t.Fatalf("单个 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, secret := range []string{sigVal, encVal, redVal, "reasoning_encrypted", "signature", "encrypted", "redacted"} {
		if strings.Contains(body, secret) {
			t.Fatalf("下发不应含 %q: %s", secret, body)
		}
	}
	var single threadDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &single); err != nil {
		t.Fatal(err)
	}
	if len(single.Messages) != 1 {
		t.Fatalf("消息数=%d", len(single.Messages))
	}
	blocks := single.Messages[0].Blocks
	// reasoning_encrypted 被过滤：6 块进、5 块出。
	if len(blocks) != 5 {
		t.Fatalf("块数应 5（过滤 encrypted），实际 %d: %+v", len(blocks), blocks)
	}
	if blocks[0].Kind != "reasoning" || blocks[0].Text != "想了一想" || blocks[0].Args != "" {
		t.Fatalf("reasoning 应留 Text、剥 Args: %+v", blocks[0])
	}
	if blocks[1].Kind != "reasoning_summary" || blocks[1].Text != "摘要" {
		t.Fatalf("summary 应保留: %+v", blocks[1])
	}
	if blocks[3].Kind != "text" || blocks[3].Text != "答复" {
		t.Fatalf("text 应保留: %+v", blocks[3])
	}
	if blocks[4].Kind != "toolcall" || blocks[4].Args != `{"path":"x"}` {
		t.Fatalf("toolcall Args 不应被剥: %+v", blocks[4])
	}

	// 落盘不断链：存储里的透传值仍在（剥离只发生在下发转换）。
	fake.mu.Lock()
	stored := *fake.threads[thID]
	fake.mu.Unlock()
	if len(stored.Messages[0].Blocks) != 6 || stored.Messages[0].Blocks[2].Encrypted != encVal || stored.Messages[0].Blocks[0].Signature != sigVal {
		t.Fatalf("存储不应被下发剥离改动: %+v", stored.Messages)
	}

	// SSE 口同样剥离：Payload 携 Thread 时不外泄透传值。
	raw, err := json.Marshal(fromEvent(Event{Type: EventThreadCreated, ThreadID: thID, Payload: stored}))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{sigVal, encVal, redVal, "reasoning_encrypted"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("SSE 不应含 %q: %s", secret, raw)
		}
	}
}

// TestHTTPWorkspacesGone Thread 级绑定口已删：PUT /threads/{id}/workspaces 应 404。
// 工作区只随 Branch（建 Branch时 path 绑定，不可改），不再单改。
func TestHTTPWorkspacesGone(t *testing.T) {
	srv, _, _ := newTestServer()
	h := srv.Handler()

	rec := postJSON(t, srv, "/api/branches", `{"title":"p"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var branch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	brID, _ := branch["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)

	for _, target := range []string{"/api/threads/" + thID + "/workspaces", "/api/threads/th_404/workspaces"} {
		req := httptest.NewRequest(http.MethodPut, target, strings.NewReader(`{"workspaces":[{"path":"/tmp"}]}`))
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 404 {
			t.Fatalf("Thread 级绑定口已删，%s 应 404，实际 %d %s", target, rec.Code, rec.Body.String())
		}
	}
}

// TestHTTPStaticHint 缺 dist 时根路径给可读提示页（不 500）。
func TestHTTPStaticHint(t *testing.T) {
	srv, _, _ := newTestServer()
	if srv.staticDir != "" {
		t.Skip("本地已有 web/dist，提示页场景不适用")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 200 {
		t.Fatalf("提示页应 200，实际 %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("提示页应为 html: %q", ct)
	}
}

// TestHTTPListBranchThreadsSummaries Branch 下摘要列表含Thread+SubThread：子带 parentThreadId/title，
// Thread 与 SubThread 均无 messages 键，messageCount 为落盘消息条数。
func TestHTTPListBranchThreadsSummaries(t *testing.T) {
	srv, fake, _ := newTestServer()
	rec := postJSON(t, srv, "/api/branches", `{"title":"p"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var branch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	brID, _ := branch["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"Thread"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)

	// 直插 SubThread 与 Thread 消息（摘要列表不应下发正文，只给计数与标题）。
	fake.mu.Lock()
	fake.threads[thID].Messages = []domain.Message{{Role: "user"}}
	fake.subs["th_sub"] = &domain.SubThread{
		ID: "th_sub", ParentThreadID: thID, BranchID: brID,
		Kind: domain.KindWorker, Title: "SubThread 标题", Status: domain.StatusPending,
		Messages: []domain.Message{{Role: "user"}, {Role: "assistant"}},
	}
	fake.mu.Unlock()

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches/"+brID+"/threads", nil))
	if rec.Code != 200 {
		t.Fatalf("列摘要码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var list []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("摘要应含 Thread+SubThread 共 2 条，实际 %d：%s", len(list), rec.Body.String())
	}
	byID := map[string]map[string]any{}
	for _, item := range list {
		byID[item["id"].(string)] = item
	}
	sub, ok := byID["th_sub"]
	if !ok {
		t.Fatalf("摘要缺 SubThread：%s", rec.Body.String())
	}
	if sub["parentThreadId"] != thID || sub["title"] != "SubThread 标题" {
		t.Fatalf("SubThread 摘要 parent/title 不对：%v", sub)
	}
	for id, item := range byID {
		if _, has := item["messages"]; has {
			t.Fatalf("摘要 %s 不应带 messages 正文：%v", id, item)
		}
	}
	if got := byID[thID]["messageCount"]; got != float64(1) {
		t.Fatalf("主摘要 messageCount 应为 1，实际 %v", got)
	}
	if got := sub["messageCount"]; got != float64(2) {
		t.Fatalf("子摘要 messageCount 应为 2，实际 %v", got)
	}
}
