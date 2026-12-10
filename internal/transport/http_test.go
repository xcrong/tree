package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/session"
)

// fakeStore 是 HTTP 层冒烟用的内存 ThreadStore：
// 只仿 Engine 的拒绝口径（不存在/已归档/串行），不跑 runLoop。
type fakeStore struct {
	mu       sync.Mutex
	branches map[string]*session.Branch
	threads  map[string]*session.Thread
	subs     map[string]*session.SubThread
	bseq     int
	tseq     int
	bus      *EventBus
	storeDir string // 附件落盘根（空=未启用，附件测试按需指向 t.TempDir()）
}

func newFakeStore(bus *EventBus) *fakeStore {
	return &fakeStore{
		branches: map[string]*session.Branch{},
		threads:  map[string]*session.Thread{},
		subs:     map[string]*session.SubThread{},
		bus:      bus,
	}
}

func (f *fakeStore) nextBranchID() string {
	f.bseq++
	return fmt.Sprintf("br_%d", f.bseq)
}

func (f *fakeStore) nextThreadID() string {
	f.tseq++
	return fmt.Sprintf("th_%d", f.tseq)
}

func (f *fakeStore) CreateBranch(_ context.Context, title string) session.Branch {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.TrimSpace(title) == "" {
		title = session.DefaultBranchTitle
	} else {
		title = strings.TrimSpace(title)
	}
	b := &session.Branch{ID: f.nextBranchID(), Title: title, ThreadIDs: []string{}}
	f.branches[b.ID] = b
	return *b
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

func (f *fakeStore) ListBranches() []session.Branch {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]session.Branch, 0, len(f.branches))
	for _, b := range f.branches {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (f *fakeStore) AttachThread(branchID, threadID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[branchID]
	if !ok {
		return fmt.Errorf("项目 %s 不存在", branchID)
	}
	t, ok := f.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在", threadID)
	}
	t.BranchID = branchID
	for _, id := range b.ThreadIDs {
		if id == threadID {
			return nil
		}
	}
	b.ThreadIDs = append(b.ThreadIDs, threadID)
	return nil
}

func (f *fakeStore) CreateThread(_ context.Context, title string, ws []session.Workspace) session.Thread {
	return f.CreateThreadWithProvider(context.Background(), title, ws, "", "")
}

func (f *fakeStore) CreateThreadWithProvider(_ context.Context, title string, ws []session.Workspace, providerID, model string) session.Thread {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.TrimSpace(title) == "" {
		title = session.DefaultThreadTitle
	} else {
		title = strings.TrimSpace(title)
	}
	t := &session.Thread{
		ID: f.nextThreadID(), Kind: session.KindWorker,
		Title: title, Status: session.StatusPending, Workspaces: ws,
		ProviderID: providerID, Model: model,
	}
	f.threads[t.ID] = t
	f.bus.Publish(Event{Type: EventThreadCreated, ThreadID: t.ID, Payload: title})
	return *t
}

func (f *fakeStore) SpawnSubThread(_ context.Context, threadID, title, task string, kind session.ThreadKind) (session.SubThread, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.TrimSpace(task) == "" {
		return session.SubThread{}, "", fmt.Errorf("spawn 需要 task 参数")
	}
	p, ok := f.threads[threadID]
	if !ok {
		if _, okS := f.subs[threadID]; okS {
			return session.SubThread{}, "", fmt.Errorf("子会话禁止再开子")
		}
		return session.SubThread{}, "", fmt.Errorf("父 Thread %s 不存在", threadID)
	}
	if p.Status == session.StatusArchived {
		return session.SubThread{}, "", fmt.Errorf("已归档会话禁止再开子，请先取消归档")
	}
	running := 0
	for _, cid := range p.Children {
		if c, ok := f.subs[cid]; ok && c.Status == session.StatusRunning {
			running++
		}
	}
	if err := session.CheckRunningSubThreadLimit(running); err != nil {
		return session.SubThread{}, "", err
	}
	if kind == "" {
		kind = session.KindWorker
	}
	if kind != session.KindWorker && kind != session.KindScout && kind != session.KindReviewer {
		return session.SubThread{}, "", fmt.Errorf("spawn kind 非法：%q，只允许 worker|scout|reviewer", string(kind))
	}
	tidy := strings.TrimSpace(title)
	if tidy == "" {
		tidy = truncSubTitle(task)
	}
	child := &session.SubThread{
		ID: f.nextThreadID(), ParentThreadID: threadID, BranchID: p.BranchID,
		Kind: kind, Title: tidy, Status: session.StatusPending,
		Workspaces: append([]session.Workspace(nil), p.Workspaces...),
		Messages: []session.Message{{
			Role: "user", Blocks: []session.Block{{Kind: "dispatch", Text: task}},
		}},
	}
	if kind != session.KindWorker {
		for i := range child.Workspaces {
			child.Workspaces[i].ReadOnly = true
		}
	}
	f.subs[child.ID] = child
	p.Children = append(p.Children, child.ID)
	f.bus.Publish(Event{Type: EventThreadCreated, ThreadID: child.ID, ParentThreadID: threadID, BranchID: p.BranchID, Payload: tidy})
	return *child, "task_1", nil
}

// truncSubTitle 按 task 截断 30 rune 作默认子会话标题。
func truncSubTitle(task string) string {
	t := strings.Join(strings.Fields(task), " ")
	if t == "" {
		return session.DefaultThreadTitle
	}
	r := []rune(t)
	if len(r) > 30 {
		return string(r[:30]) + "…"
	}
	return t
}

func (f *fakeStore) GetThread(id string) (session.Thread, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.threads[id]
	if !ok {
		return session.Thread{}, false
	}
	return *t, true
}

func (f *fakeStore) GetSubThread(id string) (session.SubThread, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.subs[id]
	if !ok {
		return session.SubThread{}, false
	}
	return *s, true
}

func (f *fakeStore) Prompt(_ context.Context, threadID, text string) (string, error) {
	return f.PromptBlocks(context.Background(), threadID, []BlockInput{{Kind: "text", Text: text}})
}

// PromptBlocks 仿 engine 口径：按 inputs 文档顺序组块
// （image 块 Name=attID，Args=经 OpenAttachment 反查的 mime）；附件非法报含附件/图片的错。
func (f *fakeStore) PromptBlocks(_ context.Context, threadID string, inputs []BlockInput) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	build := func() ([]session.Block, error) {
		out := make([]session.Block, 0, len(inputs))
		for _, in := range inputs {
			switch in.Kind {
			case "text":
				trimmed := strings.TrimSpace(in.Text)
				if trimmed == "" {
					continue
				}
				out = append(out, session.Block{Kind: "text", Text: trimmed})
			case "image":
				attID := strings.TrimSpace(in.ImageID)
				if attID == "" {
					return nil, fmt.Errorf("附件图片为空：image 块缺少附件 ID（会话 %s）", threadID)
				}
				_, mime, err := session.OpenAttachment(f.storeDir, threadID, attID)
				if err != nil {
					return nil, fmt.Errorf("附件图片 %q 读失败: %w", attID, err)
				}
				out = append(out, session.Block{Kind: "image", Name: attID, Args: mime})
			default:
				return nil, fmt.Errorf("附件块 kind 非法 %q，仅支持 text/image", in.Kind)
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("消息为空：至少一段非空文本或一个合法附件图片")
		}
		return out, nil
	}
	if t, ok := f.threads[threadID]; ok {
		if t.Status == session.StatusArchived {
			return "", fmt.Errorf("Thread %s 已归档，取消归档后可发", threadID)
		}
		blocks, err := build()
		if err != nil {
			return "", err
		}
		t.Messages = append(t.Messages, session.Message{Role: "user", Blocks: blocks})
		return "task_1", nil
	}
	if s, ok := f.subs[threadID]; ok {
		if s.Status == session.StatusArchived {
			return "", fmt.Errorf("子会话 %s 已归档，取消归档后可发", threadID)
		}
		blocks, err := build()
		if err != nil {
			return "", err
		}
		s.Messages = append(s.Messages, session.Message{Role: "user", Blocks: blocks})
		return "task_1", nil
	}
	return "", fmt.Errorf("Thread %s 不存在", threadID)
}

// StoreDir 暴露附件落盘根（transport 复用 engine.storeDir 口径，Server 不持 dir）。
func (f *fakeStore) StoreDir() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.storeDir
}

func (f *fakeStore) Interrupt(threadID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.threads[threadID]; ok {
		return nil
	}
	if _, ok := f.subs[threadID]; ok {
		return nil
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func (f *fakeStore) Revert(threadID string, keepMsgs int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.threads[threadID]; ok {
		if t.Status == session.StatusArchived {
			return fmt.Errorf("Thread %s 已归档，取消归档后可改", threadID)
		}
		if keepMsgs < 0 || keepMsgs > len(t.Messages) {
			return fmt.Errorf("keepMsgs %d 越界", keepMsgs)
		}
		t.Messages = append([]session.Message(nil), t.Messages[:keepMsgs]...)
		return nil
	}
	if s, ok := f.subs[threadID]; ok {
		if s.Status == session.StatusArchived {
			return fmt.Errorf("子会话 %s 已归档，取消归档后可改", threadID)
		}
		if keepMsgs < 0 || keepMsgs > len(s.Messages) {
			return fmt.Errorf("keepMsgs %d 越界", keepMsgs)
		}
		s.Messages = append([]session.Message(nil), s.Messages[:keepMsgs]...)
		return nil
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func (f *fakeStore) DeleteThread(threadID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在", threadID)
	}
	branchID := t.BranchID
	order := []string{}
	for _, cid := range t.Children {
		if _, ok := f.subs[cid]; ok {
			order = append(order, cid)
		}
	}
	order = append(order, threadID)
	for _, id := range order {
		delete(f.threads, id)
		delete(f.subs, id)
	}
	if b, ok := f.branches[branchID]; ok {
		kept := make([]string, 0, len(b.ThreadIDs))
		for _, id := range b.ThreadIDs {
			if id != threadID {
				kept = append(kept, id)
			}
		}
		b.ThreadIDs = kept
	}
	parentOf := map[string]string{threadID: ""}
	for _, cid := range order {
		if cid != threadID {
			parentOf[cid] = threadID
		}
	}
	for _, id := range order {
		f.bus.Publish(Event{Type: EventThreadDeleted, ThreadID: id, ParentThreadID: parentOf[id], BranchID: branchID})
	}
	return nil
}

func (f *fakeStore) DeleteSubThread(subID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.subs[subID]
	if !ok {
		return fmt.Errorf("子会话 %s 不存在", subID)
	}
	parentID := s.ParentThreadID
	branchID := s.BranchID
	delete(f.subs, subID)
	if p, ok := f.threads[parentID]; ok {
		kept := make([]string, 0, len(p.Children))
		for _, cid := range p.Children {
			if cid != subID {
				kept = append(kept, cid)
			}
		}
		p.Children = kept
	}
	f.bus.Publish(Event{Type: EventThreadDeleted, ThreadID: subID, ParentThreadID: parentID, BranchID: branchID})
	return nil
}

func (f *fakeStore) ArchiveThread(threadID string, archived bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在", threadID)
	}
	if archived {
		t.Status = session.StatusArchived
	} else {
		t.Status = session.StatusPending
	}
	f.bus.Publish(Event{Type: EventThreadArchived, ThreadID: threadID, BranchID: t.BranchID, Payload: archived})
	return nil
}

func (f *fakeStore) ArchiveSubThread(subID string, archived bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.subs[subID]
	if !ok {
		return fmt.Errorf("子会话 %s 不存在", subID)
	}
	if archived {
		s.Status = session.StatusArchived
	} else {
		s.Status = session.StatusPending
	}
	f.bus.Publish(Event{Type: EventThreadArchived, ThreadID: subID, BranchID: s.BranchID, Payload: archived})
	return nil
}

func (f *fakeStore) Subscribe() <-chan Event { return f.bus.Subscribe() }

// SetWorkspaces 整体替换（与 Engine 同校验口径：Path 非空且绝对路径）。
func (f *fakeStore) SetWorkspaces(threadID string, ws []session.Workspace) error {
	f.mu.Lock()
	defer f.mu.Unlock()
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
	if t, ok := f.threads[threadID]; ok {
		t.Workspaces = cp
		return nil
	}
	if s, ok := f.subs[threadID]; ok {
		s.Workspaces = cp
		return nil
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func (f *fakeStore) ListThreads(includeArchived bool) []session.Thread {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []session.Thread
	for _, t := range f.threads {
		if !includeArchived && t.Status == session.StatusArchived {
			continue
		}
		out = append(out, *t)
	}
	return out
}

func (f *fakeStore) ListSubThreads(includeArchived bool) []session.SubThread {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []session.SubThread
	for _, s := range f.subs {
		if !includeArchived && s.Status == session.StatusArchived {
			continue
		}
		out = append(out, *s)
	}
	return out
}

func (f *fakeStore) SetThreadProvider(threadID, providerID, model string) error {
	if providerID == "" && model != "" {
		return fmt.Errorf("provider 为空时 model 须为空")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.threads[threadID]; ok {
		t.ProviderID = providerID
		t.Model = model
		return nil
	}
	if _, ok := f.subs[threadID]; ok {
		return fmt.Errorf("子会话模型请在设置 Subagents 配，底栏不改子会话")
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func (f *fakeStore) LoadThreads(includeArchived bool) error { return nil }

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

// TestHTTPThreadLifecycle 走全链：建项目→建 Thread→筐下列→取单→prompt→归档→
// 取消→中断→删→404。错误体统一 {error}；旧键 goal/depth/parentId 不得出现。
func TestHTTPThreadLifecycle(t *testing.T) {
	srv, _, _ := newTestServer()
	h := srv.Handler()

	rec := postJSON(t, srv, "/api/branches", `{"title":"demo"}`)
	if rec.Code != 201 {
		t.Fatalf("建项目码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var proj map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	brID, _ := proj["id"].(string)
	if brID == "" || proj["title"] != "demo" {
		t.Fatalf("建项目回包不对: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/branches", `{"title":""}`)
	if rec.Code != 201 {
		t.Fatalf("空标题建项目码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var proj2 map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &proj2); err != nil {
		t.Fatal(err)
	}
	if proj2["title"] != session.DefaultBranchTitle {
		t.Fatalf("空标题应回退默认项目名: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches", nil))
	var plist []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &plist); err != nil || len(plist) != 2 {
		t.Fatalf("项目列表不对: %s err=%v", rec.Body.String(), err)
	}

	rec = postJSON(t, srv, "/api/branches/br_404/threads", `{"title":"x"}`)
	if rec.Code != 404 {
		t.Fatalf("未知项目建 Thread 应 404，实际 %d", rec.Code)
	}

	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t1","workspaces":[{"path":"/tmp","scope":[]}]}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)
	if thID == "" || created["branchId"] != brID || created["title"] != "t1" ||
		created["status"] != "pending" || created["kind"] != "worker" {
		t.Fatalf("建 Thread 回包不对: %s", rec.Body.String())
	}
	body := rec.Body.String()
	for _, old := range []string{`"goal"`, `"depth"`, `"parentId"`, `"provider":`} {
		if strings.Contains(body, old) {
			t.Fatalf("回包含旧键 %s: %s", old, body)
		}
	}
	for _, k := range []string{"id", "branchId", "kind", "title", "status", "workspaces", "children", "messages"} {
		if _, ok := created[k]; !ok {
			t.Fatalf("建 Thread 缺字段 %s: %s", k, body)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches/"+brID+"/threads", nil))
	var tlist []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &tlist); err != nil || len(tlist) != 1 || tlist[0]["id"] != thID {
		t.Fatalf("筐下列表不对: %s err=%v", rec.Body.String(), err)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+thID, nil))
	var single map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &single); err != nil {
		t.Fatal(err)
	}
	if _, ok := single["messages"]; !ok {
		t.Fatalf("单会话应含 messages: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/threads/"+thID+"/prompt", `{"blocks":[{"kind":"text","text":"hi"}]}`)
	var pr map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &pr); err != nil || pr["taskId"] == "" {
		t.Fatalf("prompt 回包不对: %s err=%v", rec.Body.String(), err)
	}

	rec = postJSON(t, srv, "/api/threads/th_404/prompt", `{"blocks":[{"kind":"text","text":"hi"}]}`)
	if rec.Code != 404 {
		t.Fatalf("prompt 不存在应 404，实际 %d", rec.Code)
	}
	var errBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody["error"] == "" {
		t.Fatalf("错误体应为 {error}: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/threads/"+thID+"/archive", `{"archived":true}`)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Fatalf("归档应回 {}，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/prompt", `{"blocks":[{"kind":"text","text":"hi"}]}`)
	if rec.Code != 409 {
		t.Fatalf("归档后 prompt 应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/archive", `{"archived":false}`)
	if rec.Code != 200 {
		t.Fatalf("取消归档失败: %d %s", rec.Code, rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/threads/"+thID+"/interrupt", `{}`)
	if rec.Code != 200 {
		t.Fatalf("中断失败: %d %s", rec.Code, rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/threads/"+thID, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("删除失败: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+thID, nil))
	if rec.Code != 404 {
		t.Fatalf("删后应 404，实际 %d", rec.Code)
	}

	rec = postJSON(t, srv, "/api/branches", `{"title":}`)
	if rec.Code != 400 {
		t.Fatalf("坏 JSON 应 400，实际 %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/nope", nil))
	if rec.Code != 404 {
		t.Fatalf("未知 api 应 404，实际 %d", rec.Code)
	}
	// 旧分支路由（历史：Branch/Depth 时代）全部作废。
	for _, p := range []string{"/api/branches/" + brID + "/prompt", "/api/branches/" + brID + "/spawn", "/api/branches/" + brID + "/interrupt", "/api/branches/" + brID + "/archive"} {
		rec = postJSON(t, srv, p, `{}`)
		if rec.Code != 404 {
			t.Fatalf("旧路由 %s 应 404，实际 %d", p, rec.Code)
		}
	}
}

// TestHTTPSubthreads 开子会话并自动启动：成功 201 {subthreadId,title,taskId} →
// 空 task 400 → 非法 kind 400 → 父不存在 404 → 子会话再开 409；title 为空按 task 截断。
func TestHTTPSubthreads(t *testing.T) {
	srv, _, _ := newTestServer()

	rec := postJSON(t, srv, "/api/branches", `{"title":"main"}`)
	if rec.Code != 201 {
		t.Fatalf("建项目码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var proj map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	brID, _ := proj["id"].(string)

	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"work","workspaces":[]}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var parent map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &parent); err != nil {
		t.Fatal(err)
	}
	thID, _ := parent["id"].(string)

	rec = postJSON(t, srv, "/api/threads/"+thID+"/subthreads", `{"title":"子","task":"做点事"}`)
	if rec.Code != 201 {
		t.Fatalf("开子成功应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var opened map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	subID := opened["subthreadId"]
	if subID == "" || opened["title"] != "子" || opened["taskId"] == "" {
		t.Fatalf("开子回包应为 {subthreadId,title,taskId}: %s", rec.Body.String())
	}
	for _, k := range []string{"subthreadId", "title", "taskId"} {
		if _, ok := opened[k]; !ok {
			t.Fatalf("开子缺字段 %s: %s", k, rec.Body.String())
		}
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+subID, nil))
	var single map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &single); err != nil {
		t.Fatal(err)
	}
	if single["parentThreadId"] != thID || single["branchId"] != brID {
		t.Fatalf("子单取 parentThreadId/branchId 不对: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/threads/"+thID+"/subthreads", `{"title":"x","task":""}`)
	if rec.Code != 400 {
		t.Fatalf("空 task 应 400，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/subthreads", `{"title":"x","task":"y","kind":"nope"}`)
	if rec.Code != 400 {
		t.Fatalf("非法 kind 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/threads/th_404/subthreads", `{"title":"x","task":"y"}`)
	if rec.Code != 404 {
		t.Fatalf("父不存在应 404，实际 %d", rec.Code)
	}
	// 子会话再开子应 409（engine 禁止）。
	rec = postJSON(t, srv, "/api/threads/"+subID+"/subthreads", `{"title":"孙","task":"再做点"}`)
	if rec.Code != 409 {
		t.Fatalf("子会话再开子应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
	// title 为空按 task 截断。
	rec = postJSON(t, srv, "/api/threads/"+thID+"/subthreads", `{"task":"帮我整理目录结构"}`)
	if rec.Code != 201 {
		t.Fatalf("空 title 应按 task 截断成功，实际 %d %s", rec.Code, rec.Body.String())
	}
	var auto map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &auto); err != nil {
		t.Fatal(err)
	}
	if auto["title"] != "帮我整理目录结构" {
		t.Fatalf("空 title 应回退 task，实际 %s", rec.Body.String())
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
	bus.Publish(Event{Type: EventThreadCreated, ThreadID: "th_9", BranchID: "br_1", Payload: "hello"})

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
			if ev["type"] != "thread.created" || ev["threadId"] != "th_9" || ev["branchId"] != "br_1" || ev["payload"] != "hello" {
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
		t.Fatalf("更新不存在应 404，实际 %d %s", rec.Code, rec.Body.String())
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
		t.Fatalf("删不存在应 404，实际 %d %s", rec.Code, rec.Body.String())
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

// TestHTTPThreadProviderBinding 建 Thread/开子透传 providerId/model 并回显；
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
		t.Fatalf("建项目码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var proj map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	brID, _ := proj["id"].(string)

	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t","workspaces":[],"providerId":"a","model":"mm"}`)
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
	thID, _ := created["id"].(string)
	// 旧别名 provider 已作废：传了按忽略，回包不回显。
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t2","workspaces":[],"provider":"a","model":"m2"}`)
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
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t3","workspaces":[],"providerId":"nope"}`)
	if rec.Code != 400 {
		t.Fatalf("未知 providerId 应 400，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/subthreads", `{"task":"t"}`)
	if rec.Code != 201 {
		t.Fatalf("开子应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var opened map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	subID := opened["subthreadId"]
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+subID, nil))
	var child map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &child); err != nil {
		t.Fatal(err)
	}
	// 子单来源：忽略透传，空工种默认+空父显式则空（由设置 Subagents 或父主模型决定）。
	if _, has := child["parentThreadId"]; !has {
		t.Fatalf("子应有 parentThreadId: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	if strings.Contains(strings.ToLower(rec.Body.String()), "secret") || strings.Contains(rec.Body.String(), "假明文") {
		t.Fatalf("列表不应含明文: %s", rec.Body.String())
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
		t.Fatalf("建项目码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var proj map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	brID, _ := proj["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t","workspaces":[]}`)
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
	th.Messages = []session.Message{{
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
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+thID, nil))
	if rec.Code != 200 {
		t.Fatalf("单会话码=%d 体=%s", rec.Code, rec.Body.String())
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

// TestHTTPSetWorkspaces 置换工作区：成功 200 回完整会话 → 非法路径 400 → 不存在 404。
func TestHTTPSetWorkspaces(t *testing.T) {
	srv, fake, _ := newTestServer()
	h := srv.Handler()

	rec := postJSON(t, srv, "/api/branches", `{"title":"p"}`)
	if rec.Code != 201 {
		t.Fatalf("建项目码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var proj map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	brID, _ := proj["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t","workspaces":[]}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)

	req := httptest.NewRequest(http.MethodPut, "/api/threads/"+thID+"/workspaces", strings.NewReader(`{"workspaces":[{"path":"/tmp","scope":["a"],"readOnly":true}]}`))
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
		t.Fatalf("回包应为完整会话含新 workspaces: %s", rec.Body.String())
	}
	if _, ok := bound["messages"]; !ok {
		t.Fatalf("成功应回完整 ThreadDTO（含 messages）: %s", rec.Body.String())
	}
	fake.mu.Lock()
	stored := *fake.threads[thID]
	fake.mu.Unlock()
	if len(stored.Workspaces) != 1 || stored.Workspaces[0].Path != "/tmp" || !stored.Workspaces[0].ReadOnly {
		t.Fatalf("fake 未替换: %+v", stored.Workspaces)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/threads/"+thID+"/workspaces", strings.NewReader(`{"workspaces":[{"path":"rel/path"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("非法路径应 400，实际 %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPut, "/api/threads/th_404/workspaces", strings.NewReader(`{"workspaces":[{"path":"/tmp"}]}`))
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
	if !strings.Contains(rec.Body.String(), "web/dist") {
		t.Fatalf("提示页应提 web/dist: %s", rec.Body.String())
	}
}
