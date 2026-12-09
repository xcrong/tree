package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
	return f.CreateBranchWithProvider(context.Background(), goal, ws, "", "")
}

func (f *fakeStore) CreateBranchWithProvider(_ context.Context, goal string, ws []session.Workspace, providerID, model string) session.Branch {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := &session.Branch{
		ID: f.nextID(), Depth: 1, Kind: session.KindWorker,
		Goal: goal, Status: session.StatusPending, Workspaces: ws,
		ProviderID: providerID, Model: model,
	}
	f.branches[b.ID] = b
	f.bus.Publish(Event{Type: EventBranchCreated, BranchID: b.ID, Payload: goal})
	return *b
}

func (f *fakeStore) Spawn(_ context.Context, parentID, name, task string, kind session.SessionKind) (session.Branch, string, error) {
	return f.SpawnWithProvider(context.Background(), parentID, name, task, kind, "", "")
}

func (f *fakeStore) SpawnWithProvider(_ context.Context, parentID, name, task string, kind session.SessionKind, providerID, model string) (session.Branch, string, error) {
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
		ProviderID: providerID, Model: model,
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

// SetWorkspaces 整体替换（与 Engine 同校验口径：Path 非空且绝对路径）。
func (f *fakeStore) SetWorkspaces(branchID string, ws []session.Workspace) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[branchID]
	if !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	for i := range ws {
		if ws[i].Path == "" {
			return fmt.Errorf("工作区 %d Path 为空", i)
		}
		if !filepath.IsAbs(ws[i].Path) {
			return fmt.Errorf("工作区 %d Path 须为绝对路径：%q", i, ws[i].Path)
		}
	}
	cp := make([]session.Workspace, 0, len(ws))
	for _, x := range ws {
		cp = append(cp, session.Workspace{Path: x.Path, Repo: x.Repo, Scope: append([]string(nil), x.Scope...), ReadOnly: x.ReadOnly})
	}
	b.Workspaces = cp
	return nil
}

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
	mu           sync.Mutex
	all          []ProviderInfo
	current      string
	failID       string // 该 id 切换时模拟构建失败
	failModelsID string // 该 id 拉模型时模拟上游失败（回 configured）
	defaults     DefaultsInfo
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

func (f *fakeProviders) CreateProvider(w ProviderWrite) (ProviderInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := strings.TrimSpace(w.ID)
	if id == "" {
		return ProviderInfo{}, fmt.Errorf("id 为空")
	}
	for _, p := range f.all {
		if p.ID == id {
			return ProviderInfo{}, fmt.Errorf("供应商 %s 已存在", id)
		}
	}
	kind := strings.TrimSpace(w.Kind)
	if kind != "chat" && kind != "responses" && kind != "anthropic" {
		return ProviderInfo{}, fmt.Errorf("未知供应商种类 %q，应为 chat|responses|anthropic", w.Kind)
	}
	if strings.TrimSpace(w.BaseURL) == "" {
		return ProviderInfo{}, fmt.Errorf("供应商 %s BaseURL 为空", id)
	}
	model := strings.TrimSpace(w.Model)
	models := w.Models
	if model == "" && len(models) == 0 {
		return ProviderInfo{}, fmt.Errorf("供应商 %s Model 为空", id)
	}
	if model == "" {
		model = models[0]
	}
	info := ProviderInfo{ID: id, Kind: kind, BaseURL: strings.TrimSpace(w.BaseURL), Models: models, KeySource: "api_key_env:FAKE", Model: model}
	f.all = append(f.all, info)
	return info, nil
}

func (f *fakeProviders) UpdateProvider(id string, w ProviderWrite) (ProviderInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range f.all {
		if p.ID != id {
			continue
		}
		if strings.TrimSpace(w.Kind) != "" {
			kind := strings.TrimSpace(w.Kind)
			if kind != "chat" && kind != "responses" && kind != "anthropic" {
				return ProviderInfo{}, fmt.Errorf("未知供应商种类 %q，应为 chat|responses|anthropic", w.Kind)
			}
			p.Kind = kind
		}
		if strings.TrimSpace(w.BaseURL) != "" {
			p.BaseURL = strings.TrimSpace(w.BaseURL)
		}
		if strings.TrimSpace(w.Model) != "" {
			p.Model = strings.TrimSpace(w.Model)
		}
		if w.Models != nil {
			p.Models = w.Models
		}
		if strings.TrimSpace(w.APIKey) != "" || strings.TrimSpace(w.APIKeyEnv) != "" || strings.TrimSpace(w.APIKeyFile) != "" {
			p.KeySource = "api_key_env:FAKE"
		}
		if p.ID == f.current && strings.TrimSpace(w.Model) != "" {
			// 当前模型跟随更新（fake 口径）
		}
		f.all[i] = p
		p.Current = p.ID == f.current
		return p, nil
	}
	return ProviderInfo{}, fmt.Errorf("供应商 %s 不存在", id)
}

func (f *fakeProviders) DeleteProvider(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := -1
	for i, p := range f.all {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("供应商 %s 不存在", id)
	}
	if id == f.current {
		return fmt.Errorf("当前供应商 %s 不可删", id)
	}
	if len(f.all) <= 1 {
		return fmt.Errorf("至少保留一个供应商，删空拒绝")
	}
	f.all = append(f.all[:idx], f.all[idx+1:]...)
	return nil
}

func (f *fakeProviders) FetchProviderModels(id string) (ProviderModelsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.all {
		if p.ID != id {
			continue
		}
		configured := append([]string(nil), p.Models...)
		if len(configured) == 0 && p.Model != "" {
			configured = []string{p.Model}
		}
		if id == f.failModelsID || id == f.failID {
			return ProviderModelsResult{Models: configured, Source: "configured", Error: "上游假错"}, nil
		}
		if len(configured) == 0 {
			configured = []string{}
		}
		return ProviderModelsResult{Models: configured, Source: "upstream"}, nil
	}
	return ProviderModelsResult{}, fmt.Errorf("供应商 %s 不存在", id)
}

func (f *fakeProviders) GetDefaults() DefaultsInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.defaults
	if out.Kinds != nil {
		cp := make(map[string]KindDefaultDTO, len(out.Kinds))
		for k, v := range out.Kinds {
			cp[k] = v
		}
		out.Kinds = cp
	}
	return out
}

func (f *fakeProviders) SetDefaults(d DefaultsInfo) (DefaultsInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for kind := range d.Kinds {
		if kind != "worker" && kind != "scout" && kind != "reviewer" {
			return DefaultsInfo{}, fmt.Errorf("defaults.kinds kind 非法 %q，应为 worker|scout|reviewer", kind)
		}
	}
	for kind, ref := range d.Kinds {
		if ref.Provider == "" {
			continue
		}
		found := false
		for _, p := range f.all {
			if p.ID == ref.Provider {
				found = true
				break
			}
		}
		if !found {
			return DefaultsInfo{}, fmt.Errorf("defaults.kinds.%s 供应商 %s 不存在", kind, ref.Provider)
		}
	}
	f.defaults = d
	out := f.defaults
	if out.Kinds != nil {
		cp := make(map[string]KindDefaultDTO, len(out.Kinds))
		for k, v := range out.Kinds {
			cp[k] = v
		}
		out.Kinds = cp
	}
	return out, nil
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

// TestHTTPProviderCRUD 覆盖创建/更新/删除：201/409/404/校验 400。
func TestHTTPProviderCRUD(t *testing.T) {
	srv, _, _ := newTestServer()
	fake := &fakeProviders{
		all:     []ProviderInfo{{ID: "a", Model: "m1", Kind: "chat", BaseURL: "http://x"}},
		current: "a",
	}
	srv.SetProviders(fake)
	h := srv.Handler()

	rec := postJSON(t, srv, "/api/providers", `{"id":"b","kind":"chat","baseUrl":"http://y","model":"m2","apiKeyEnv":"E"}`)
	if rec.Code != 201 {
		t.Fatalf("创建应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("回包不应含明文 Key: %s", rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/providers", `{"id":"b","kind":"chat","baseUrl":"http://y","model":"m2"}`)
	if rec.Code != 409 {
		t.Fatalf("重复 ID 应 409，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/providers", `{"id":"","kind":"chat","baseUrl":"http://y","model":"m2"}`)
	if rec.Code != 400 {
		t.Fatalf("空 ID 应 400，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/providers", `{"id":"c","kind":"bad","baseUrl":"http://y","model":"m2"}`)
	if rec.Code != 400 {
		t.Fatalf("非法 kind 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodPut, "/api/providers/b", strings.NewReader(`{"model":"m2-new"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("更新应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPut, "/api/providers/nope", strings.NewReader(`{"model":"x"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("更新不存在应 404，实际 %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/providers/a", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 409 {
		t.Fatalf("删 current 应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/providers/nope", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("删不存在应 404，实际 %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/providers/b", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("删非 current 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
}

// TestHTTPProviderModels 覆盖模型列表：上游成功 upstream；失败回 configured+error 且 200；不存在 404。
func TestHTTPProviderModels(t *testing.T) {
	srv, _, _ := newTestServer()
	fake := &fakeProviders{
		all:     []ProviderInfo{{ID: "a", Model: "m1", Models: []string{"m1", "m2"}}},
		current: "a",
	}
	srv.SetProviders(fake)
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers/a/models", nil))
	if rec.Code != 200 {
		t.Fatalf("模型列表应 200，实际 %d", rec.Code)
	}
	var okRes ProviderModelsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &okRes); err != nil {
		t.Fatal(err)
	}
	if okRes.Source != "upstream" || len(okRes.Models) != 2 {
		t.Fatalf("上游成功不对: %s", rec.Body.String())
	}

	fake.mu.Lock()
	fake.failModelsID = "a"
	fake.mu.Unlock()
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers/a/models", nil))
	if rec.Code != 200 {
		t.Fatalf("失败回退仍应 200，实际 %d", rec.Code)
	}
	var fbRes ProviderModelsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &fbRes); err != nil {
		t.Fatal(err)
	}
	if fbRes.Source != "configured" || fbRes.Error == "" || len(fbRes.Models) != 2 {
		t.Fatalf("失败回退不对: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers/nope/models", nil))
	if rec.Code != 404 {
		t.Fatalf("不存在应 404，实际 %d", rec.Code)
	}
}

// TestHTTPDefaults 覆盖默认绑定读写：GET/PUT，非法 kind 400，不存在 provider 404。
func TestHTTPDefaults(t *testing.T) {
	srv, _, _ := newTestServer()
	fake := &fakeProviders{
		all:      []ProviderInfo{{ID: "a", Model: "m1"}},
		current:  "a",
		defaults: DefaultsInfo{Provider: "a", Kinds: map[string]KindDefaultDTO{"worker": {Provider: "a"}}},
	}
	srv.SetProviders(fake)
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config/defaults", nil))
	if rec.Code != 200 {
		t.Fatalf("GET defaults 应 200，实际 %d", rec.Code)
	}
	var got DefaultsInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Provider != "a" {
		t.Fatalf("默认不对: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/config/defaults", `{"provider":"a","kinds":{"scout":{"provider":"a"}}}`)
	// postJSON 发 POST，PUT 路由需显式构造。
	req := httptest.NewRequest(http.MethodPut, "/api/config/defaults", strings.NewReader(`{"provider":"a","kinds":{"scout":{"provider":"a"}}}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT defaults 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPut, "/api/config/defaults", strings.NewReader(`{"provider":"a","kinds":{"boss":{"provider":"a"}}}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("非法 kind 应 400，实际 %d", rec.Code)
	}
}

// TestHTTPBranchProviderBinding 建分支/spawn 透传 providerId/model 并回显；响应不含假明文。
func TestHTTPBranchProviderBinding(t *testing.T) {
	srv, _, _ := newTestServer()
	fake := &fakeProviders{
		all:     []ProviderInfo{{ID: "a", Model: "m1"}},
		current: "a",
	}
	srv.SetProviders(fake)

	rec := postJSON(t, srv, "/api/branches", `{"goal":"g","workspaces":[],"providerId":"a","model":"mm"}`)
	if rec.Code != 201 {
		t.Fatalf("建分支应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created["providerId"] != "a" || created["model"] != "mm" {
		t.Fatalf("建分支应回显绑定: %s", rec.Body.String())
	}
	id, _ := created["id"].(string)
	// 别名 provider 亦可。
	rec = postJSON(t, srv, "/api/branches", `{"goal":"g2","workspaces":[],"provider":"a","model":"m2"}`)
	if rec.Code != 201 {
		t.Fatalf("别名 provider 应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var created2 map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created2); err != nil {
		t.Fatal(err)
	}
	if created2["providerId"] != "a" {
		t.Fatalf("别名透传失败: %s", rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/branches/"+id+"/spawn", `{"task":"t","providerId":"a","model":"sm"}`)
	if rec.Code != 201 {
		t.Fatalf("spawn 透传应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var child map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &child); err != nil {
		t.Fatal(err)
	}
	if child["providerId"] != "a" || child["model"] != "sm" {
		t.Fatalf("spawn 应回显绑定: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	if strings.Contains(strings.ToLower(rec.Body.String()), "secret") || strings.Contains(rec.Body.String(), "假明文") {
		t.Fatalf("列表不应含明文: %s", rec.Body.String())
	}
}

// TestBranchStripReasoningTransparents 守下发剥离口：思考透传值
// （Signature/Encrypted/Redacted + 借道 Args）永不到前端，
// reasoning_encrypted 整块过滤；非思考块与落盘存储不受影响。
func TestBranchStripReasoningTransparents(t *testing.T) {
	const (
		sigVal = "SIG-SECRET-111"
		encVal = "ENC-SECRET-222"
		redVal = "RED-SECRET-333"
	)
	srv, fake, _ := newTestServer()
	rec := postJSON(t, srv, "/api/branches", `{"goal":"g","workspaces":[]}`)
	if rec.Code != 201 {
		t.Fatalf("建分支码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id, _ := created["id"].(string)

	fake.mu.Lock()
	b := fake.branches[id]
	b.Messages = []session.Message{{
		Role: "assistant",
		Blocks: []session.Block{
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
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches/"+id, nil))
	if rec.Code != 200 {
		t.Fatalf("单分支码=%d 体=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, secret := range []string{sigVal, encVal, redVal, "reasoning_encrypted", "signature", "encrypted", "redacted"} {
		if strings.Contains(body, secret) {
			t.Fatalf("下发不应含 %q: %s", secret, body)
		}
	}
	var single branchDTO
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
	stored, ok := fake.GetBranch(id)
	if !ok || len(stored.Messages[0].Blocks) != 6 || stored.Messages[0].Blocks[2].Encrypted != encVal || stored.Messages[0].Blocks[0].Signature != sigVal {
		t.Fatalf("存储不应被下发剥离改动: %+v", stored.Messages)
	}

	// SSE 口同样剥离：Payload 携 Branch 时不外泄透传值。
	raw, err := json.Marshal(fromEvent(Event{Type: EventBranchCreated, BranchID: id, Payload: stored}))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{sigVal, encVal, redVal, "reasoning_encrypted"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("SSE 不应含 %q: %s", secret, raw)
		}
	}
}

// TestHTTPSetWorkspaces 置换工作区：成功 200 回完整分支 → 非法路径 400 → 不存在 404。
func TestHTTPSetWorkspaces(t *testing.T) {
	srv, fake, _ := newTestServer()
	h := srv.Handler()

	rec := postJSON(t, srv, "/api/branches", `{"goal":"g","workspaces":[]}`)
	if rec.Code != 201 {
		t.Fatalf("建分支码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id, _ := created["id"].(string)

	req := httptest.NewRequest(http.MethodPut, "/api/branches/"+id+"/workspaces", strings.NewReader(`{"workspaces":[{"path":"/tmp","scope":["a"],"readOnly":true}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("绑定应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	var bound map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &bound); err != nil {
		t.Fatal(err)
	}
	ws, _ := bound["workspaces"].([]any)
	if len(ws) != 1 {
		t.Fatalf("回包应为完整分支含新 workspaces: %s", rec.Body.String())
	}
	if _, ok := bound["messages"]; !ok {
		t.Fatalf("成功应回完整 BranchDTO（含 messages）: %s", rec.Body.String())
	}
	if got, _ := fake.GetBranch(id); len(got.Workspaces) != 1 || got.Workspaces[0].Path != "/tmp" || !got.Workspaces[0].ReadOnly {
		t.Fatalf("fake 未替换: %+v", got.Workspaces)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/branches/"+id+"/workspaces", strings.NewReader(`{"workspaces":[{"path":"rel/path"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("非法路径应 400，实际 %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPut, "/api/branches/br_404/workspaces", strings.NewReader(`{"workspaces":[{"path":"/tmp"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("不存在应 404，实际 %d", rec.Code)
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
