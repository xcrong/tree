package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/session"
)

// fakeStore 是 HTTP 层冒烟用的内存 ThreadStore：
// 只仿 Engine 的拒绝口径（不存在/已归档/串行），不跑 runLoop。
type fakeStore struct {
	mu         sync.Mutex
	branches   map[string]*session.Branch
	threads    map[string]*session.Thread
	subs       map[string]*session.SubThread
	bseq       int
	tseq       int
	bus        *EventBus
	storeDir   string // 附件落盘根（空=未启用，附件测试按需指向 t.TempDir()）
	effortSets int    // SetThreadProviderWithEffort 中 effort 非 nil 的调用次数（验未传 thinkingEffort 不触发）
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

func (f *fakeStore) CreateBranch(_ context.Context, title string, ws []session.Workspace) (session.Branch, error) {
	if len(ws) > 1 {
		return session.Branch{}, fmt.Errorf("Branch 只绑定单个文件夹，实际 %d 个", len(ws))
	}
	if len(ws) == 1 {
		if ws[0].Path == "" {
			return session.Branch{}, fmt.Errorf("工作区 0 Path 为空")
		}
		if !filepath.IsAbs(ws[0].Path) {
			return session.Branch{}, fmt.Errorf("工作区 0 Path 须为绝对路径：%q", ws[0].Path)
		}
		fi, err := os.Stat(ws[0].Path)
		if err != nil {
			return session.Branch{}, fmt.Errorf("工作区 Path 须指向已存在的目录：%q: %v", ws[0].Path, err)
		}
		if !fi.IsDir() {
			return session.Branch{}, fmt.Errorf("工作区 Path 须为目录：%q", ws[0].Path)
		}
	}
	title = strings.TrimSpace(title)
	if title == "" {
		if len(ws) == 1 {
			title = filepath.Base(ws[0].Path)
			if title == "" || title == "." {
				title = session.TempBranchTitle
			}
		} else {
			title = session.TempBranchTitle
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]session.Workspace, 0, len(ws))
	for _, w := range ws {
		cp = append(cp, session.Workspace{
			Path: w.Path, Repo: w.Repo,
			Scope:    append([]string(nil), w.Scope...),
			ReadOnly: w.ReadOnly,
		})
	}
	b := &session.Branch{ID: f.nextBranchID(), Title: title, ThreadIDs: []string{}, Workspaces: cp}
	f.branches[b.ID] = b
	return *b, nil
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

func (f *fakeStore) DeleteBranch(branchID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[branchID]
	if !ok {
		return fmt.Errorf("项目 %s 不存在", branchID)
	}
	var roots []string
	seen := map[string]bool{}
	for _, id := range b.ThreadIDs {
		if _, exists := f.threads[id]; exists && !seen[id] {
			seen[id] = true
			roots = append(roots, id)
		}
	}
	for id, t := range f.threads {
		if t.BranchID == branchID && !seen[id] {
			seen[id] = true
			roots = append(roots, id)
		}
	}
	parentOf := map[string]string{}
	var order []string
	for _, rid := range roots {
		parentOf[rid] = ""
		for _, cid := range f.threads[rid].Children {
			if _, exists := f.subs[cid]; exists {
				parentOf[cid] = rid
				order = append(order, cid)
			}
		}
		for id, s := range f.subs {
			if s.ParentThreadID == rid {
				if _, dup := parentOf[id]; !dup {
					parentOf[id] = rid
					order = append(order, id)
				}
			}
		}
	}
	order = append(order, roots...)
	for _, id := range order {
		delete(f.threads, id)
		delete(f.subs, id)
	}
	delete(f.branches, branchID)
	for _, id := range order {
		f.bus.Publish(Event{Type: EventThreadDeleted, ThreadID: id, ParentThreadID: parentOf[id], BranchID: branchID})
	}
	f.bus.Publish(Event{Type: EventBranchDeleted, BranchID: branchID})
	return nil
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
	return f.CreateThreadWithProviderEffort(context.Background(), title, ws, providerID, model, "")
}

func (f *fakeStore) CreateThreadWithProviderEffort(_ context.Context, title string, ws []session.Workspace, providerID, model, thinkingEffort string) session.Thread {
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
		ThinkingEffort: strings.ToLower(strings.TrimSpace(thinkingEffort)),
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

// ContextUsage 是 fakeStore 满足 ThreadStore 的最小桩：本文件测试不跑容量树。
func (f *fakeStore) ContextUsage(threadID string) (session.ContextUsage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.threads[threadID]; !ok {
		if _, ok := f.subs[threadID]; !ok {
			return session.ContextUsage{}, fmt.Errorf("Thread %s 不存在", threadID)
		}
	}
	return session.ContextUsage{}, nil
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

// SteerBlocks 冒烟：无跑中概念，直接复用 PromptBlocks 口径（空闲 steer 同 prompt）。
func (f *fakeStore) SteerBlocks(_ context.Context, threadID string, inputs []BlockInput) (string, error) {
	return f.PromptBlocks(context.Background(), threadID, inputs)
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
	return f.SetThreadProviderWithEffort(threadID, providerID, model, nil)
}

// SetThreadProviderWithEffort 仿 engine 原子口径：全部校验先于改存量，
// 非法强度时 provider/model 不动；effortSets 只计 effort 非 nil 的调用（验未传不触发）。
func (f *fakeStore) SetThreadProviderWithEffort(threadID, providerID, model string, effort *string) error {
	if providerID == "" && model != "" {
		return fmt.Errorf("provider 为空时 model 须为空")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if effort != nil {
		f.effortSets++
	}
	norm := ""
	if effort != nil {
		norm = strings.ToLower(strings.TrimSpace(*effort))
		switch norm {
		case "", "off", "none", "minimal", "low", "medium", "high", "xhigh", "max":
		default:
			return fmt.Errorf("思考强度非法 %q，应为空或 off|none|minimal|low|medium|high|xhigh|max", norm)
		}
	}
	if t, ok := f.threads[threadID]; ok {
		t.ProviderID = providerID
		t.Model = model
		if effort != nil {
			t.ThinkingEffort = norm
		}
		return nil
	}
	if _, ok := f.subs[threadID]; ok {
		return fmt.Errorf("子会话模型请在设置 Subagents 配，底栏不改子会话")
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func (f *fakeStore) SetThreadThinkingEffort(threadID, effort string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.effortSets++
	norm := strings.ToLower(strings.TrimSpace(effort))
	switch norm {
	case "", "off", "none", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		return fmt.Errorf("思考强度非法 %q，应为空或 off|none|minimal|low|medium|high|xhigh|max", norm)
	}
	if t, ok := f.threads[threadID]; ok {
		t.ThinkingEffort = norm
		return nil
	}
	if _, ok := f.subs[threadID]; ok {
		return fmt.Errorf("子会话思考强度请在设置 Subagents 配")
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func (f *fakeStore) LoadThreads(includeArchived bool) error { return nil }

func (f *fakeStore) ListCommands(threadID string) ([]prompt.Command, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.threads[threadID]; ok {
		return prompt.ListCommands(t.Workspaces), nil
	}
	if s, ok := f.subs[threadID]; ok {
		return prompt.ListCommands(s.Workspaces), nil
	}
	return nil, fmt.Errorf("Thread %s 不存在", threadID)
}

// CompactManual 是 fakeStore 满足 ThreadStore 的空桩：不跑压缩，只回规范化 mode 与零计数。
func (f *fakeStore) CompactManual(_, mode string) (string, int, int, error) {
	if mode == "" {
		mode = "snapshot"
	}
	return mode, 0, 0, nil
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
	if proj2["title"] != session.TempBranchTitle {
		t.Fatalf("空标题临时会话应回退临时名: %s", rec.Body.String())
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

	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t1"}`)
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
	// 临时 Branch 派生：Thread 工作区应兜底 /tmp/tree。
	if ws, _ := created["workspaces"].([]any); len(ws) != 1 {
		t.Fatalf("临时派生应为单工作区: %s", body)
	} else if m, _ := ws[0].(map[string]any); m["path"] != session.TempWorkspaceDir {
		t.Fatalf("临时派生应落 /tmp/tree: %s", body)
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

// TestHTTPSteer 跑中转向路由：200 回 {taskId}；空 blocks 400；不存在 404；归档后 409。
func TestHTTPSteer(t *testing.T) {
	srv, _, _ := newTestServer()

	rec := postJSON(t, srv, "/api/branches", `{"title":"demo"}`)
	var proj map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	brID, _ := proj["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t1"}`)
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)

	rec = postJSON(t, srv, "/api/threads/"+thID+"/steer", `{"blocks":[{"kind":"text","text":"转向"}]}`)
	if rec.Code != 200 {
		t.Fatalf("steer 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["taskId"] == "" {
		t.Fatalf("steer 回包不对: %s err=%v", rec.Body.String(), err)
	}

	rec = postJSON(t, srv, "/api/threads/"+thID+"/steer", `{}`)
	if rec.Code != 400 {
		t.Fatalf("steer 缺 blocks 应 400，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/threads/th_404/steer", `{"blocks":[{"kind":"text","text":"hi"}]}`)
	if rec.Code != 404 {
		t.Fatalf("steer 不存在应 404，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/archive", `{"archived":true}`)
	if rec.Code != 200 {
		t.Fatalf("归档失败: %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/steer", `{"blocks":[{"kind":"text","text":"hi"}]}`)
	if rec.Code != 409 {
		t.Fatalf("归档后 steer 应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
}

// TestHTTPSubthreadGone 手建 SubThread 口已删：POST /threads/{id}/subthreads 应 404。
// 开子只走 agent spawn 工具（Engine.SpawnSubThread 本体不动），HTTP 无手建入口。
func TestHTTPSubthreadGone(t *testing.T) {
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

	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"work"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var parent map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &parent); err != nil {
		t.Fatal(err)
	}
	thID, _ := parent["id"].(string)

	rec = postJSON(t, srv, "/api/threads/"+thID+"/subthreads", `{"title":"子","task":"做点事"}`)
	if rec.Code != 404 {
		t.Fatalf("手建 SubThread 口已删，应 404，实际 %d %s", rec.Code, rec.Body.String())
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
