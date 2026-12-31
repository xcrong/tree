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

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/prompt"
)

// fakeStore 是 HTTP 层冒烟用的内存 ThreadStore：
// 只仿 Engine 的拒绝口径（不存在/已归档/串行），不跑 runLoop。
type fakeStore struct {
	mu         sync.Mutex
	branches   map[string]*domain.Branch
	threads    map[string]*domain.Thread
	subs       map[string]*domain.SubThread
	bseq       int
	tseq       int
	bus        *EventBus
	storeDir   string // 附件落盘根（空=未启用，附件测试按需指向 t.TempDir()）
	effortSets int    // SetThreadProviderWithEffort 中 effort 非 nil 的调用次数（验未传 thinkingEffort 不触发）
}

func newFakeStore(bus *EventBus) *fakeStore {
	return &fakeStore{
		branches: map[string]*domain.Branch{},
		threads:  map[string]*domain.Thread{},
		subs:     map[string]*domain.SubThread{},
		bus:      bus,
	}
}

func (f *fakeStore) nextBranchID() string {
	f.bseq++
	return domain.BranchID(int64(f.bseq))
}

func (f *fakeStore) nextThreadID() string {
	f.tseq++
	return fmt.Sprintf("th_%d", f.tseq)
}

func (f *fakeStore) CreateBranch(_ context.Context, title string, ws []domain.Workspace) (domain.Branch, error) {
	if len(ws) > 1 {
		return domain.Branch{}, fmt.Errorf("Branch 只绑定单个文件夹，实际 %d 个", len(ws))
	}
	if len(ws) == 1 {
		if ws[0].Path == "" {
			return domain.Branch{}, fmt.Errorf("工作区 0 Path 为空")
		}
		if !filepath.IsAbs(ws[0].Path) {
			return domain.Branch{}, fmt.Errorf("工作区 0 Path 须为绝对路径：%q", ws[0].Path)
		}
		fi, err := os.Stat(ws[0].Path)
		if err != nil {
			return domain.Branch{}, fmt.Errorf("工作区 Path 须指向已存在的目录：%q: %v", ws[0].Path, err)
		}
		if !fi.IsDir() {
			return domain.Branch{}, fmt.Errorf("工作区 Path 须为目录：%q", ws[0].Path)
		}
	}
	cp := make([]domain.Workspace, 0, len(ws))
	for _, w := range ws {
		cp = append(cp, domain.Workspace{
			Path: w.Path, Repo: w.Repo,
			Scope:    append([]string(nil), w.Scope...),
			ReadOnly: w.ReadOnly,
		})
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	b := domain.NewBranch(f.nextBranchID(), title, cp)
	f.branches[b.ID] = &b
	return b, nil
}

func (f *fakeStore) GetBranch(id string) (domain.Branch, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[id]
	if !ok {
		return domain.Branch{}, false
	}
	return *b, true
}

func (f *fakeStore) DeleteBranch(branchID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[branchID]
	if !ok {
		return fmt.Errorf("Branch %s 不存在%w", branchID, ErrNotFound)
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

func (f *fakeStore) ListBranches() []domain.Branch {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Branch, 0, len(f.branches))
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
		return fmt.Errorf("Branch %s 不存在%w", branchID, ErrNotFound)
	}
	t, ok := f.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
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

func (f *fakeStore) CreateThreadWithProviderEffort(_ context.Context, title string, ws []domain.Workspace, providerID, model, thinkingEffort string) domain.Thread {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.TrimSpace(title) == "" {
		title = domain.DefaultThreadTitle
	} else {
		title = strings.TrimSpace(title)
	}
	t := &domain.Thread{
		ID: f.nextThreadID(), Kind: domain.KindWorker,
		Title: title, Status: domain.StatusPending, Workspaces: ws,
		ProviderID: providerID, Model: model,
		ThinkingEffort: strings.ToLower(strings.TrimSpace(thinkingEffort)),
	}
	f.threads[t.ID] = t
	f.bus.Publish(Event{Type: EventThreadCreated, ThreadID: t.ID, Payload: title})
	return *t
}

// CreateBranchThread 仿 Engine 的一步建 Thread：先挂 Branch 再发 thread.created（带 BranchID）。
func (f *fakeStore) CreateBranchThread(branchID, title string, ws []domain.Workspace, providerID, model, thinkingEffort string) (domain.Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.branches[branchID]
	if !ok {
		return domain.Thread{}, fmt.Errorf("Branch %s 不存在%w", branchID, ErrNotFound)
	}
	if strings.TrimSpace(title) == "" {
		title = domain.DefaultThreadTitle
	}
	t := &domain.Thread{
		ID: f.nextThreadID(), BranchID: branchID, Kind: domain.KindWorker,
		Title: title, Status: domain.StatusPending, Workspaces: ws,
		ProviderID: providerID, Model: model,
		ThinkingEffort: strings.ToLower(strings.TrimSpace(thinkingEffort)),
	}
	f.threads[t.ID] = t
	b.ThreadIDs = append(b.ThreadIDs, t.ID)
	f.bus.Publish(Event{Type: EventThreadCreated, ThreadID: t.ID, BranchID: branchID, Payload: title})
	return *t, nil
}

// ForkThread 仿 Engine 的分叉口径：校验主 Thread / 下标 / user 消息，继承该条之前的前缀与绑定、
// 该条文本进 draft 草稿，挂到源 Branch 并发 thread.created（带 BranchID），供 HTTP 层契约测试。
func (f *fakeStore) ForkThread(_ context.Context, threadID string, messageIndex int) (domain.Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	src, ok := f.threads[threadID]
	if !ok {
		if _, isSub := f.subs[threadID]; isSub {
			return domain.Thread{}, fmt.Errorf("不支持从 SubThread 分叉，请从主 Thread 分叉")
		}
		return domain.Thread{}, fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
	}
	if messageIndex < 0 || messageIndex >= len(src.Messages) {
		return domain.Thread{}, fmt.Errorf("分叉点非法：消息下标 %d 越界（共 %d 条）", messageIndex, len(src.Messages))
	}
	if src.Messages[messageIndex].Role != "user" {
		return domain.Thread{}, fmt.Errorf("分叉点非法：第 %d 条消息不是 user 消息", messageIndex)
	}
	msgs := make([]domain.Message, messageIndex)
	for i := 0; i < messageIndex; i++ {
		msgs[i] = domain.Message{Role: src.Messages[i].Role, At: src.Messages[i].At}
		if src.Messages[i].Blocks != nil {
			msgs[i].Blocks = append([]domain.Block(nil), src.Messages[i].Blocks...)
		}
	}
	// 草稿只镜像最小口径（文本段落），真正的 Doc 构造在 engine.forkDraftDoc。
	var nodes []map[string]any
	for _, b := range src.Messages[messageIndex].Blocks {
		if b.Kind == "text" && b.Text != "" {
			nodes = append(nodes, map[string]any{"type": "paragraph", "content": []map[string]any{{"type": "text", "text": b.Text}}})
		}
	}
	var draft string
	if len(nodes) > 0 {
		if raw, err := json.Marshal(map[string]any{"type": "doc", "content": nodes}); err == nil {
			draft = string(raw)
		}
	}
	t := &domain.Thread{
		ID: f.nextThreadID(), Kind: domain.KindWorker, Title: "🌿" + src.Title, Status: domain.StatusPending,
		BranchID: src.BranchID, Messages: msgs, Draft: draft,
		Workspaces: append([]domain.Workspace(nil), src.Workspaces...),
		ProviderID: src.ProviderID, Model: src.Model, ThinkingEffort: src.ThinkingEffort,
	}
	f.threads[t.ID] = t
	if b, ok := f.branches[src.BranchID]; ok {
		b.ThreadIDs = append(b.ThreadIDs, t.ID)
	}
	f.bus.Publish(Event{Type: EventThreadCreated, ThreadID: t.ID, BranchID: t.BranchID, Payload: t.Title})
	return *t, nil
}

func (f *fakeStore) GetThread(id string) (domain.Thread, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.threads[id]
	if !ok {
		return domain.Thread{}, false
	}
	return *t, true
}

func (f *fakeStore) GetSubThread(id string) (domain.SubThread, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.subs[id]
	if !ok {
		return domain.SubThread{}, false
	}
	return *s, true
}

// ReadThread/ReadSubThread：fakeStore 口径同 Get，但不存在回 ErrNotFound（严格读口契约）。
func (f *fakeStore) ReadThread(id string) (domain.Thread, error) {
	if t, ok := f.GetThread(id); ok {
		return t, nil
	}
	return domain.Thread{}, fmt.Errorf("Thread %s 不存在%w", id, ErrNotFound)
}

func (f *fakeStore) ReadSubThread(id string) (domain.SubThread, error) {
	if s, ok := f.GetSubThread(id); ok {
		return s, nil
	}
	return domain.SubThread{}, fmt.Errorf("Thread %s 不存在%w", id, ErrNotFound)
}

func (f *fakeStore) ThreadExists(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, okT := f.threads[id]
	_, okS := f.subs[id]
	return okT || okS
}

func (f *fakeStore) GetThreadMeta(id string) (domain.Thread, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.threads[id]
	if !ok {
		return domain.Thread{}, false
	}
	return *t, true
}

func (f *fakeStore) GetSubThreadMeta(id string) (domain.SubThread, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.subs[id]
	if !ok {
		return domain.SubThread{}, false
	}
	return *s, true
}

// ContextUsage 是 fakeStore 满足 ThreadStore 的最小桩：本文件测试不跑容量树。
func (f *fakeStore) ContextUsage(threadID string) (domain.ContextUsage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.threads[threadID]; !ok {
		if _, ok := f.subs[threadID]; !ok {
			return domain.ContextUsage{}, fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
		}
	}
	return domain.ContextUsage{}, nil
}

// PromptBlocks 仿 engine 口径：按 inputs 文档顺序组块
// （image 块 Name=attID，Args=经 OpenAttachment 反查的 mime）；附件非法报含附件/图片的错。
func (f *fakeStore) PromptBlocks(_ context.Context, threadID string, inputs []BlockInput) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	build := func() ([]domain.Block, error) {
		out := make([]domain.Block, 0, len(inputs))
		for _, in := range inputs {
			switch in.Kind {
			case "text":
				trimmed := strings.TrimSpace(in.Text)
				if trimmed == "" {
					continue
				}
				out = append(out, domain.Block{Kind: "text", Text: trimmed})
			case "quote":
				// 与 engine.buildOrderedBlocksLocked 同构：引用块落盘成 Kind=text + Quote 元数据。
				if in.Quote == nil || strings.TrimSpace(in.Quote.Text) == "" || strings.TrimSpace(in.Quote.Comment) == "" {
					return nil, fmt.Errorf("引用块非法：引文与评论都必填（Thread %s）", threadID)
				}
				q := domain.QuoteInfo{Text: in.Quote.Text, Comment: in.Quote.Comment}
				if a := in.Quote.Anchor; a != nil {
					q.Anchor = domain.QuoteAnchor{Seg: a.Seg, Block: a.Block, Lead: a.Lead, Tail: a.Tail, Prefix: a.Prefix, Suffix: a.Suffix}
				}
				out = append(out, domain.Block{Kind: "text", Text: domain.QuotePromptText(q), Quote: &q})
			case "image":
				attID := strings.TrimSpace(in.ImageID)
				if attID == "" {
					return nil, fmt.Errorf("附件图片为空：image 块缺少附件 ID（Thread %s）", threadID)
				}
				_, mime, err := domain.OpenAttachment(f.storeDir, threadID, attID)
				if err != nil {
					return nil, fmt.Errorf("附件图片 %q 读失败: %w", attID, err)
				}
				out = append(out, domain.Block{Kind: "image", Name: attID, Args: mime})
			default:
				return nil, fmt.Errorf("附件块 kind 非法 %q，仅支持 text/image/quote", in.Kind)
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("消息为空：至少一段非空文本或一个合法附件图片")
		}
		return out, nil
	}
	if t, ok := f.threads[threadID]; ok {
		if t.Status == domain.StatusArchived {
			return "", fmt.Errorf("Thread %s 已归档，取消归档后可发%w", threadID, ErrConflict)
		}
		blocks, err := build()
		if err != nil {
			return "", err
		}
		t.Messages = append(t.Messages, domain.Message{Role: "user", Blocks: blocks})
		return "task_1", nil
	}
	if s, ok := f.subs[threadID]; ok {
		if s.Status == domain.StatusArchived {
			return "", fmt.Errorf("SubThread %s 已归档，取消归档后可发%w", threadID, ErrConflict)
		}
		blocks, err := build()
		if err != nil {
			return "", err
		}
		s.Messages = append(s.Messages, domain.Message{Role: "user", Blocks: blocks})
		return "task_1", nil
	}
	return "", fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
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

// QueueBlocks 冒烟：无跑中概念，直接复用 PromptBlocks 口径（空闲 queue 同 prompt）。
func (f *fakeStore) QueueBlocks(_ context.Context, threadID string, inputs []BlockInput) (string, error) {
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
	return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
}

func (f *fakeStore) DeleteThread(threadID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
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
		return fmt.Errorf("SubThread %s 不存在%w", subID, ErrNotFound)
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
		return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
	}
	if archived {
		t.Status = domain.StatusArchived
	} else {
		t.Status = domain.StatusPending
	}
	f.bus.Publish(Event{Type: EventThreadArchived, ThreadID: threadID, BranchID: t.BranchID, Payload: archived})
	return nil
}

func (f *fakeStore) ArchiveSubThread(subID string, archived bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.subs[subID]
	if !ok {
		return fmt.Errorf("SubThread %s 不存在%w", subID, ErrNotFound)
	}
	if archived {
		s.Status = domain.StatusArchived
	} else {
		s.Status = domain.StatusPending
	}
	f.bus.Publish(Event{Type: EventThreadArchived, ThreadID: subID, BranchID: s.BranchID, Payload: archived})
	return nil
}

func (f *fakeStore) ListThreads(includeArchived bool) []domain.Thread {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.Thread
	for _, t := range f.threads {
		if !includeArchived && t.Status == domain.StatusArchived {
			continue
		}
		out = append(out, *t)
	}
	return out
}

func (f *fakeStore) ListSubThreads(includeArchived bool) []domain.SubThread {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.SubThread
	for _, s := range f.subs {
		if !includeArchived && s.Status == domain.StatusArchived {
			continue
		}
		out = append(out, *s)
	}
	return out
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
		norm = domain.NormalizeEffort(*effort)
		if !domain.ValidEffort(norm) {
			return fmt.Errorf("思考强度非法 %q，%s", norm, domain.EffortHint)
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
		return fmt.Errorf("SubThread 模型请在设置 SubThreads 配，底栏不改 SubThread")
	}
	return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
}

func (f *fakeStore) SetDraft(threadID, draft string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.threads[threadID]; ok {
		t.Draft = draft
		return nil
	}
	if s, ok := f.subs[threadID]; ok {
		s.Draft = draft
		return nil
	}
	return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
}

func (f *fakeStore) ListCommands(threadID string) ([]prompt.Command, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.threads[threadID]; ok {
		return prompt.ListCommands(t.Workspaces), nil
	}
	if s, ok := f.subs[threadID]; ok {
		return prompt.ListCommands(s.Workspaces), nil
	}
	return nil, fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
}

// CompactManual 是 fakeStore 满足 ThreadStore 的空桩：不跑压缩，只回规范化 mode 与零计数。
func (f *fakeStore) CompactManual(_, mode string) (string, int, int, error) {
	if mode == "" {
		mode = "local"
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

// TestHTTPThreadLifecycle 走全链：建 Branch→建 Thread→Branch 下列→取单→prompt→归档→
// 取消→中断→删→404。错误体统一 {error}；旧键 goal/depth/parentId 不得出现。
func TestHTTPThreadLifecycle(t *testing.T) {
	srv, _, _ := newTestServer()
	h := srv.Handler()

	rec := postJSON(t, srv, "/api/branches", `{"title":"demo"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var branch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	brID, _ := branch["id"].(string)
	if brID == "" || branch["title"] != "demo" {
		t.Fatalf("建 Branch回包不对: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/branches", `{"title":""}`)
	if rec.Code != 201 {
		t.Fatalf("空标题建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var branch2 map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch2); err != nil {
		t.Fatal(err)
	}
	if branch2["title"] != domain.TempBranchTitle {
		t.Fatalf("空标题临时 Branch应回退临时名: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches", nil))
	var plist []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &plist); err != nil || len(plist) != 2 {
		t.Fatalf("Branch 列表不对: %s err=%v", rec.Body.String(), err)
	}

	rec = postJSON(t, srv, "/api/branches/br_404/threads", `{"title":"x"}`)
	if rec.Code != 404 {
		t.Fatalf("未知 Branch建 Thread 应 404，实际 %d", rec.Code)
	}

	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"on-effort","thinkingEffort":"on"}`)
	if rec.Code != 201 {
		t.Fatalf("thinkingEffort=on 建 Thread 应 201，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
	var onCreated map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &onCreated); err != nil {
		t.Fatal(err)
	}
	if onID, _ := onCreated["id"].(string); onID != "" {
		req := httptest.NewRequest(http.MethodDelete, "/api/threads/"+onID, nil)
		recDel := httptest.NewRecorder()
		h.ServeHTTP(recDel, req)
		if recDel.Code != 200 {
			t.Fatalf("清理 on Thread 应 200，实际 %d 体=%s", recDel.Code, recDel.Body.String())
		}
	}
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"bad-effort","thinkingEffort":"banana"}`)
	if rec.Code != 400 {
		t.Fatalf("thinkingEffort=banana 应 400，实际 %d 体=%s", rec.Code, rec.Body.String())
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
	// 临时 Branch 派生：Thread 工作区应兜底临时工作区（按平台派生，见 domain.TempWorkspaceDir）。
	if ws, _ := created["workspaces"].([]any); len(ws) != 1 {
		t.Fatalf("临时派生应为单工作区: %s", body)
	} else if m, _ := ws[0].(map[string]any); m["path"] != domain.TempWorkspaceDir() {
		t.Fatalf("临时派生应落临时工作区: %s", body)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches/"+brID+"/threads", nil))
	var tlist []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &tlist); err != nil || len(tlist) != 1 || tlist[0]["id"] != thID {
		t.Fatalf("Branch 下列表不对: %s err=%v", rec.Body.String(), err)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+thID, nil))
	var single map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &single); err != nil {
		t.Fatal(err)
	}
	if _, ok := single["messages"]; !ok {
		t.Fatalf("单个 Thread应含 messages: %s", rec.Body.String())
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

// TestToWakeQueueSource text 块归 "user"（/queue 提示词），exec/子任务 done 判定保持。
func TestToWakeQueueSource(t *testing.T) {
	items := toWakeQueue([]domain.Block{
		{Kind: "text", Text: "排队提示词"},
		{Kind: "done", Name: "bg_1", Args: "exec", Text: "Background exec bg_1 completed"},
		{Kind: "done", Name: "th_2", Text: "SubThread th_2 (子) completed"},
	})
	if len(items) != 3 {
		t.Fatalf("应映射 3 项，实际 %d", len(items))
	}
	want := []string{"user", "exec", "subthread"}
	for i, w := range want {
		if items[i].Source != w {
			t.Fatalf("第 %d 项 source 应 %s，实际 %q", i, w, items[i].Source)
		}
	}
	if items[0].Label != "排队提示词" {
		t.Fatalf("text 块 label 应取正文首行，实际 %q", items[0].Label)
	}
}

// TestHTTPSubthreadGone 手建 SubThread 口已删：POST /threads/{id}/subthreads 应 404。
// 开子只走 agent spawn 工具（Engine.SpawnSubThread 本体不动），HTTP 无手建入口。
func TestHTTPSubthreadGone(t *testing.T) {
	srv, _, _ := newTestServer()

	rec := postJSON(t, srv, "/api/branches", `{"title":"main"}`)
	if rec.Code != 201 {
		t.Fatalf("建 Branch 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var branch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	brID, _ := branch["id"].(string)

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
	resync := false // 首帧 resync（连接未带游标）不是业务事件：跳过它的 data 行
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
			if strings.HasPrefix(r.line, "event: ") {
				resync = strings.TrimSpace(strings.TrimPrefix(r.line, "event: ")) == "resync"
				continue
			}
			if !strings.HasPrefix(r.line, "data: ") {
				continue // : connected / : ping / id: 跳过
			}
			if resync {
				resync = false
				continue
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
			if ev["v"] != float64(1) || ev["epoch"] != bus.Epoch() {
				t.Fatalf("事件信封不对: %v", ev)
			}
			return
		case <-dead:
			t.Fatal("SSE 收不到事件")
		}
	}
}

// TestStatusForCurrentPhrase 锁定 statusFor 只认哨兵：裸中文不再定码，
// 显式包裹 ErrConflict 的冲突仍判 409。
func TestStatusForCurrentPhrase(t *testing.T) {
	if got := statusFor(fmt.Errorf("当前路径不是目录")); got != http.StatusBadRequest {
		t.Fatalf("含「当前」但非冲突应 400，实际 %d", got)
	}
	if got := statusFor(fmt.Errorf("当前供应商 a 不可删: %w", ErrConflict)); got != http.StatusConflict {
		t.Fatalf("当前供应商不可删应 409，实际 %d", got)
	}
}
