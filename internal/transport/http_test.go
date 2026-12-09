package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/session"
)

// fakeStore 是 HTTP 层冒烟用的内存 BranchStore：
// 只仿 Engine 的拒绝口径（不存在/已归档/跑串行），不跑 runLoop。
type fakeStore struct {
	mu       sync.Mutex
	branches map[string]*session.Branch
	seq      int
	bus      *EventBus
}

func newFakeStore(bus *EventBus) *fakeStore {
	return &fakeStore{branches: map[string]*session.Branch{}, bus: bus}
}

func (f *fakeStore) nextID() string {
	f.seq++
	return fmt.Sprintf("br_%d", f.seq)
}

func (f *fakeStore) CreateBranch(_ context.Context, goal string, ws []session.Workspace) session.Branch {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := &session.Branch{
		ID: f.nextID(), Depth: 1, Kind: session.KindWorker,
		Goal: goal, Status: session.StatusPending, Workspaces: ws,
	}
	f.branches[b.ID] = b
	f.bus.Publish(Event{Type: EventBranchCreated, BranchID: b.ID, Payload: goal})
	return *b
}

func (f *fakeStore) Spawn(_ context.Context, parentID, name, task string, kind session.SessionKind) (session.Branch, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = task // fake 只建分支 Goal=name，不启动
	p, ok := f.branches[parentID]
	if !ok {
		return session.Branch{}, "", fmt.Errorf("父分支 %s 不存在", parentID)
	}
	if p.Status == session.StatusArchived {
		return session.Branch{}, "", fmt.Errorf("分支 %s 已归档，取消归档后可发", parentID)
	}
	if p.Depth >= session.MaxDepth {
		return session.Branch{}, "", fmt.Errorf("已到最大深度 %d，禁止再 spawn", session.MaxDepth)
	}
	if kind == "" {
		kind = session.KindWorker
	}
	child := &session.Branch{
		ID: f.nextID(), ParentID: parentID, Depth: p.Depth + 1, Kind: kind,
		Goal: name, Status: session.StatusPending,
		Workspaces: append([]session.Workspace(nil), p.Workspaces...),
	}
	f.branches[child.ID] = child
	p.Children = append(p.Children, child.ID)
	f.bus.Publish(Event{Type: EventBranchCreated, BranchID: child.ID, ParentID: parentID, Payload: name})
	return *child, "", nil
}

func (f *fakeStore) GetBranch(id string) (session.Branch, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[id]
	if !ok {
		return session.Branch{}, false
	}
	return *b, true
}

func (f *fakeStore) Prompt(_ context.Context, branchID, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[branchID]
	if !ok {
		return "", fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Status == session.StatusArchived {
		return "", fmt.Errorf("分支 %s 已归档，取消归档后可发", branchID)
	}
	b.Messages = append(b.Messages, session.Message{
		Role: "user", Blocks: []session.Block{{Kind: "text", Text: text}},
	})
	return "task_1", nil
}

func (f *fakeStore) Approve(_ context.Context, _ string, _ bool) error { return nil }

func (f *fakeStore) Interrupt(branchID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.branches[branchID]; !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	return nil
}

func (f *fakeStore) DeleteBranch(branchID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[branchID]
	if !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Depth == 0 {
		return fmt.Errorf("Depth0 根筐不可删")
	}
	delete(f.branches, branchID)
	f.bus.Publish(Event{Type: EventBranchDeleted, BranchID: branchID})
	return nil
}

func (f *fakeStore) ArchiveBranch(branchID string, archived bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[branchID]
	if !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	if archived {
		b.Status = session.StatusArchived
	} else {
		b.Status = session.StatusPending
	}
	f.bus.Publish(Event{Type: EventBranchArchived, BranchID: branchID, Payload: archived})
	return nil
}

func (f *fakeStore) Subscribe() <-chan Event { return f.bus.Subscribe() }

func (f *fakeStore) ListBranches(includeArchived bool) []session.Branch {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []session.Branch
	for _, b := range f.branches {
		if !includeArchived && b.Status == session.StatusArchived {
			continue
		}
		out = append(out, *b)
	}
	return out
}

func newTestServer() (*Server, *fakeStore, *EventBus) {
	bus := NewEventBus()
	fake := newFakeStore(bus)
	return NewServer(fake, bus, ""), fake, bus
}

func postJSON(t *testing.T, srv *Server, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestHTTPHealth(t *testing.T) {
	srv, _, _ := newTestServer()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != 200 {
		t.Fatalf("health 码=%d", rec.Code)
	}
	var got map[string]bool
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got["ok"] {
		t.Fatalf("health 体=%s err=%v", rec.Body.String(), err)
	}
}

// TestHTTPBranchLifecycle 走全链：建→列→单→prompt→归档→取消→中断→删→404。
// 错误体统一 {error}。
func TestHTTPBranchLifecycle(t *testing.T) {
	srv, _, _ := newTestServer()
	h := srv.Handler()

	rec := postJSON(t, srv, "/api/branches", `{"goal":"demo","workspaces":[{"path":"/tmp","scope":[]}]}`)
	if rec.Code != 201 {
		t.Fatalf("建分支码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id, _ := created["id"].(string)
	if id == "" || created["goal"] != "demo" || created["status"] != "pending" {
		t.Fatalf("建分支回包字段不对: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches", nil))
	var list []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0]["id"] != id {
		t.Fatalf("列表不对: %s err=%v", rec.Body.String(), err)
	}
	for _, k := range []string{"id", "parentId", "depth", "kind", "goal", "status", "workspaces"} {
		if _, ok := list[0][k]; !ok {
			t.Fatalf("列表缺字段 %s: %s", k, rec.Body.String())
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches/"+id, nil))
	var single map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &single); err != nil {
		t.Fatal(err)
	}
	if _, ok := single["messages"]; !ok {
		t.Fatalf("单分支应含 messages: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/branches/"+id+"/prompt", `{"text":"hi"}`)
	var pr map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &pr); err != nil || pr["taskId"] == "" {
		t.Fatalf("prompt 回包不对: %s err=%v", rec.Body.String(), err)
	}

	rec = postJSON(t, srv, "/api/branches/br_404/prompt", `{"text":"hi"}`)
	if rec.Code != 404 {
		t.Fatalf("prompt 不存在应 404，实际 %d", rec.Code)
	}
	var errBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody["error"] == "" {
		t.Fatalf("错误体应为 {error}: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/branches/"+id+"/archive", `{"archived":true}`)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Fatalf("归档应回 {}，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/branches/"+id+"/prompt", `{"text":"hi"}`)
	if rec.Code != 409 {
		t.Fatalf("归档后 prompt 应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/branches/"+id+"/archive", `{"archived":false}`)
	if rec.Code != 200 {
		t.Fatalf("取消归档失败: %d %s", rec.Code, rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/branches/"+id+"/interrupt", `{}`)
	if rec.Code != 200 {
		t.Fatalf("中断失败: %d %s", rec.Code, rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/branches/"+id, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("删除失败: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches/"+id, nil))
	if rec.Code != 404 {
		t.Fatalf("删后应 404，实际 %d", rec.Code)
	}

	rec = postJSON(t, srv, "/api/branches", `{"goal":}`)
	if rec.Code != 400 {
		t.Fatalf("坏 JSON 应 400，实际 %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/nope", nil))
	if rec.Code != 404 {
		t.Fatalf("未知 api 应 404，实际 %d", rec.Code)
	}
}

// TestHTTPSpawn 开子分支并自动启动：成功 201 回全量 → 空 task 400 → 非法 kind 400 →
// 父不存在 404 → Depth2 再 spawn 409；name 为空按 task 截断。
func TestHTTPSpawn(t *testing.T) {
	srv, _, _ := newTestServer()

	rec := postJSON(t, srv, "/api/branches", `{"goal":"main","workspaces":[]}`)
	if rec.Code != 201 {
		t.Fatalf("建父码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var parent map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &parent); err != nil {
		t.Fatal(err)
	}
	pid, _ := parent["id"].(string)
	if pid == "" {
		t.Fatalf("父缺 id: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/branches/"+pid+"/spawn", `{"name":"子","task":"做点事"}`)
	if rec.Code != 201 {
		t.Fatalf("spawn 成功应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var child map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &child); err != nil {
		t.Fatal(err)
	}
	cid, _ := child["id"].(string)
	if cid == "" || child["parentId"] != pid || child["goal"] != "子" {
		t.Fatalf("spawn 回包不对: %s", rec.Body.String())
	}
	if _, ok := child["messages"]; !ok {
		t.Fatalf("spawn 回包应含 messages 全量: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/branches/"+pid+"/spawn", `{"name":"x","task":""}`)
	if rec.Code != 400 {
		t.Fatalf("空 task 应 400，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/branches/"+pid+"/spawn", `{"name":"x","task":"y","kind":"nope"}`)
	if rec.Code != 400 {
		t.Fatalf("非法 kind 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/branches/br_404/spawn", `{"name":"x","task":"y"}`)
	if rec.Code != 404 {
		t.Fatalf("父不存在应 404，实际 %d", rec.Code)
	}
	// Depth2（child 已 depth2：fake 里父 depth1 → 子 depth2）再 spawn 应 409。
	rec = postJSON(t, srv, "/api/branches/"+cid+"/spawn", `{"name":"孙","task":"再做点"}`)
	if rec.Code != 409 {
		t.Fatalf("Depth2 再 spawn 应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
	// name 为空按 task 截断：goal 应为 task 前 30 字。
	rec = postJSON(t, srv, "/api/branches/"+pid+"/spawn", `{"task":"帮我整理目录结构"}`)
	if rec.Code != 201 {
		t.Fatalf("空 name 应按 task 截断成功，实际 %d %s", rec.Code, rec.Body.String())
	}
	var auto map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &auto); err != nil {
		t.Fatal(err)
	}
	if auto["goal"] != "帮我整理目录结构" {
		t.Fatalf("空 name 应回退 task，实际 %s", rec.Body.String())
	}
}

// TestHTTPEventsSSE 冒烟：HTTP 订阅能收到 bus 事件，字段对齐契约。
func TestHTTPEventsSSE(t *testing.T) {
	srv, _, bus := newTestServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("SSE 头不对: %q", ct)
	}
	time.Sleep(200 * time.Millisecond) // 等订阅建好
	bus.Publish(Event{Type: EventBranchCreated, BranchID: "br_9", Payload: "hello"})

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	dead := time.After(5 * time.Second)
	for {
		type res struct {
			line string
			ok   bool
		}
		ch := make(chan res, 1)
		go func() {
			if sc.Scan() {
				ch <- res{sc.Text(), true}
			} else {
				ch <- res{"", false}
			}
		}()
		select {
		case r := <-ch:
			if !r.ok {
				t.Fatalf("SSE 断流: %v", sc.Err())
			}
			if !strings.HasPrefix(r.line, "data: ") {
				continue // : connected / : ping 跳过
			}
			var ev map[string]any
			if err := json.Unmarshal([]byte(strings.TrimPrefix(r.line, "data: ")), &ev); err != nil {
				t.Fatal(err)
			}
			if ev["type"] != "branch.created" || ev["branchId"] != "br_9" || ev["payload"] != "hello" {
				t.Fatalf("事件字段不对: %v", ev)
			}
			if _, ok := ev["at"].(string); !ok {
				t.Fatalf("事件缺 at: %v", ev)
			}
			return
		case <-dead:
			t.Fatal("SSE 收不到事件")
		}
	}
}

// fakeProviders 是 providers 接口冒烟用的内存实现。
type fakeProviders struct {
	mu      sync.Mutex
	all     []ProviderInfo
	current string
	failID  string // 该 id 切换时模拟构建失败
}

func (f *fakeProviders) ListProviders() []ProviderInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]ProviderInfo(nil), f.all...)
	for i := range out {
		out[i].Current = out[i].ID == f.current
	}
	return out
}

func (f *fakeProviders) SwitchProvider(id, model string) (ProviderInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.all {
		if p.ID == id {
			if id == f.failID {
				return ProviderInfo{}, fmt.Errorf("构建供应商 %s 失败: 假错", id)
			}
			if model != "" {
				p.Model = model
			}
			f.current = id
			p.Current = true
			return p, nil
		}
	}
	return ProviderInfo{}, fmt.Errorf("未知供应商 %s", id)
}

// TestHTTPProviders 覆盖 providers 接口：未接通 501 → 列表 current 标记 →
// 切换生效 → 未知 id 404 → 构建失败 500。
func TestHTTPProviders(t *testing.T) {
	srv, _, _ := newTestServer()
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	if rec.Code != 501 {
		t.Fatalf("未接 providers 应 501，实际 %d", rec.Code)
	}

	fake := &fakeProviders{
		all:     []ProviderInfo{{ID: "magpie", Model: "m-1"}, {ID: "other", Model: "m-2"}},
		current: "magpie",
		failID:  "other",
	}
	srv.SetProviders(fake)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	var list []ProviderInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !list[0].Current || list[0].ID != "magpie" || list[0].Model != "m-1" {
		t.Fatalf("列表不对: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/providers/current", `{"id":""}`)
	if rec.Code != 400 {
		t.Fatalf("空 id 应 400，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/providers/current", `{"id":"nope"}`)
	if rec.Code != 404 {
		t.Fatalf("未知 id 应 404，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/providers/current", `{"id":"other"}`)
	if rec.Code != 500 {
		t.Fatalf("构建失败应 500，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/providers/current", `{"id":"other","model":"m-9"}`)
	if rec.Code != 500 {
		t.Fatalf("构建失败与 model 无关，应 500，实际 %d", rec.Code)
	}

	fake.mu.Lock()
	fake.failID = ""
	fake.mu.Unlock()
	rec = postJSON(t, srv, "/api/providers/current", `{"id":"other","model":"m-9"}`)
	if rec.Code != 200 {
		t.Fatalf("切换应 200，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
	var info ProviderInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "other" || info.Model != "m-9" || !info.Current {
		t.Fatalf("切换回包不对: %s", rec.Body.String())
	}
	if got := fake.ListProviders(); !got[1].Current || got[0].Current {
		t.Fatalf("切换后 current 未翻转: %+v", got)
	}
}

// TestHTTPStaticHint 缺 dist 时根路径给可读提示页（不 500）。
func TestHTTPStaticHint(t *testing.T) {
	srv, _, _ := newTestServer()
	if srv.staticDir != "" {
		t.Skip("本地已有 web/dist，提示页分支不适用")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 200 {
		t.Fatalf("提示页应 200，实际 %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("提示页应为 html: %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "web/dist") {
		t.Fatalf("提示页应提 web/dist: %s", rec.Body.String())
	}
}
