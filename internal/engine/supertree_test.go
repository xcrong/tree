package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// superStubProvider 是 Super 测试的假 provider：默认回固定文本，failFor 命中的
// Thread 回非瞬时错误（终态 failed，验通知挂点）。
type superStubProvider struct {
	text    string
	failFor map[string]bool
}

func (p *superStubProvider) Kind() string      { return "stub" }
func (p *superStubProvider) ModelName() string { return "stub" }
func (p *superStubProvider) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if p.failFor[req.ThreadID] {
		return providers.Message{}, fmt.Errorf("stub provider failure")
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: p.text}}}, nil
}

// newSuperTestEngine 建带种子绑定的测试引擎：种子指向 test-snapshot 假供应商，
// Ensure/tree_create_thread 建出的 Thread 都能真跑 turn。
func newSuperTestEngine(t *testing.T, prov providers.Provider) *Engine {
	t.Helper()
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	e.ensureTestSnapshotBinding()
	e.SetSuperProviderSeed(func() ProviderRef { return ProviderRef{Provider: testProviderID, Model: "m"} })
	t.Cleanup(e.stopSuperCalendar)
	return e
}

func mustEnsureSuper(t *testing.T, e *Engine) domain.Thread {
	t.Helper()
	super, err := e.EnsureSuperThread()
	if err != nil {
		t.Fatalf("EnsureSuperThread 失败: %v", err)
	}
	return super
}

func TestEnsureSuperThreadIdempotent(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "ok"})
	first := mustEnsureSuper(t, e)
	second := mustEnsureSuper(t, e)
	if first.ID != second.ID {
		t.Fatalf("ensure 应幂等复用同一单例: %s vs %s", first.ID, second.ID)
	}
	if first.Kind != domain.KindSuper || first.Title != domain.SuperThreadTitle ||
		first.BranchID != "" || first.Workspaces != nil {
		t.Fatalf("Super 不变量不符: %+v", first)
	}
	if first.ProviderID != testProviderID {
		t.Fatalf("Super 应带种子绑定,实际 ProviderID=%q", first.ProviderID)
	}
	count := 0
	for _, th := range e.ListThreads(true) {
		if th.Kind == domain.KindSuper {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("kind=super 应恰好一个,实际 %d", count)
	}
	// KindSuper 不进工种白名单（防 spawn enum/配置泄漏）。
	if domain.ValidThreadKind(domain.KindSuper) {
		t.Fatal("KindSuper 不应进 ValidThreadKind 白名单")
	}
	for _, k := range domain.AllThreadKinds() {
		if k == domain.KindSuper {
			t.Fatal("KindSuper 不应进 AllThreadKinds")
		}
	}
	if err := first.CanSpawnSubThread(); err == nil {
		t.Fatal("Super 应显式拒绝 spawn")
	}
}

func toolNamesOf(req *providers.ChatReq) map[string]bool {
	names := map[string]bool{}
	for _, td := range req.Tools {
		names[td.Name] = true
	}
	return names
}

func TestSuperToolAllowlistBuildReq(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "ok"})
	super := mustEnsureSuper(t, e)
	normal := e.CreateThread(context.Background(), "普通", []domain.Workspace{{Path: t.TempDir()}})

	req, err := e.buildReqErr(super.ID)
	if err != nil || req == nil {
		t.Fatalf("buildReq(super) 失败: req=%v err=%v", req, err)
	}
	names := toolNamesOf(req)
	if len(names) != len(domain.SuperToolAllowlist) {
		t.Fatalf("Super 工具面应恰为 allowlist %v,实际 %v", domain.SuperToolAllowlist, names)
	}
	for _, want := range domain.SuperToolAllowlist {
		if !names[want] {
			t.Fatalf("Super 缺工具 %s,实际 %v", want, names)
		}
	}
	for _, banned := range []string{"read", "write", "edit", "exec", "grep", "find", "ls", "codemode", "spawn", "sub_list"} {
		if names[banned] {
			t.Fatalf("Super 不应拿到执行工具 %s", banned)
		}
	}
	// system 不含 codemode/dispatch/rules 执行文案。
	sys := req.Messages[0].Blocks[0].Text
	for _, banned := range []string{"<codemode>", "<dispatch>", "<rules>", "Workspaces[0]"} {
		if strings.Contains(sys, banned) {
			t.Fatalf("Super system 不应含 %q:\n%s", banned, sys)
		}
	}

	reqN, err := e.buildReqErr(normal.ID)
	if err != nil || reqN == nil {
		t.Fatalf("buildReq(normal) 失败: %v", err)
	}
	for name := range toolNamesOf(reqN) {
		if domain.IsSuperOnlyTool(name) {
			t.Fatalf("普通 Thread 不应拿到专属工具 %s", name)
		}
	}

	// btw 对 Super 是空工具名单。
	btwReq, _, err := e.buildBtwReq(super.ID)
	if err != nil || btwReq == nil {
		t.Fatalf("buildBtwReq(super) 失败: %v", err)
	}
	if len(btwReq.Tools) != 0 {
		t.Fatalf("Super btw 应空工具名单,实际 %v", toolNamesOf(btwReq))
	}

	// ToolCatalog 不收录专属工具（不可禁用口径）。
	for _, info := range e.ToolCatalog() {
		if domain.IsSuperOnlyTool(info.Name) {
			t.Fatalf("ToolCatalog 不应含专属工具 %s", info.Name)
		}
	}
}

func TestSuperToolGateBothDirections(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "ok"})
	super := mustEnsureSuper(t, e)
	normal := e.CreateThread(context.Background(), "普通", []domain.Workspace{{Path: t.TempDir()}})

	for _, name := range []string{"exec", "read", "write", "codemode", "spawn", "sub_list", "mcp_x_y"} {
		if msg := e.superToolGate(super.ID, name); msg == "" {
			t.Fatalf("Super 调 %s 应被拒", name)
		}
	}
	for _, name := range domain.SuperToolAllowlist {
		if msg := e.superToolGate(super.ID, name); msg != "" {
			t.Fatalf("Super 调 %s 应放行,实际拒绝: %s", name, msg)
		}
	}
	for _, name := range domain.SuperToolAllowlist {
		if name == "ask_user" {
			continue
		}
		if msg := e.superToolGate(normal.ID, name); msg == "" {
			t.Fatalf("普通 Thread 调专属工具 %s 应被拒", name)
		}
		// 受理点直调同样拒绝。
		if res := e.runSuperTool(context.Background(), normal.ID, name, `{}`); !res.IsErr {
			t.Fatalf("普通 Thread 直调 runSuperTool(%s) 应被拒,实际 %s", name, res.Output)
		}
	}
	// codemode 内调专属工具拒绝（普通 Thread 脚本面）。
	res := e.runCodemode(context.Background(), normal.ID,
		`{"description":"试调度","code":"return await tools.tree_list({})"}`)
	if !res.IsErr || !strings.Contains(res.Output, "tree_list") {
		t.Fatalf("codemode 内 tree_list 应被拒,实际 %+v", res)
	}
	// Super 调 codemode 本身被 runTools 门控拒绝：经 runTools 落 IsErr 结果闭合批次。
	e.mu.Lock()
	if h, ok := e.convLocked(super.ID); ok {
		*h.msgs = append(*h.msgs, domain.Message{Role: "assistant", Blocks: []domain.Block{
			{Kind: "toolcall", ToolID: "c1", Name: "exec", Args: `{"description":"跑命令","cmd":"echo hi"}`},
		}})
		h.save()
	}
	e.mu.Unlock()
	if !e.runTools(context.Background(), super.ID, "task_x", []providers.Block{
		{Kind: "toolcall", ToolID: "c1", Name: "exec", Args: `{"description":"跑命令","cmd":"echo hi"}`},
	}) {
		t.Fatal("runTools 应继续 loop（拒绝以 toolresult 闭合）")
	}
	got, _ := e.GetThread(super.ID)
	last := got.Messages[len(got.Messages)-1]
	if len(last.Blocks) != 1 || last.Blocks[0].Kind != "toolresult" || !last.Blocks[0].IsErr ||
		!strings.Contains(last.Blocks[0].Text, "Super Tree may only call") {
		t.Fatalf("Super exec 应落拒绝 toolresult,实际 %+v", last)
	}
}

func TestSuperTreeCreateThreadAndSendChain(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "任务完成"})
	super := mustEnsureSuper(t, e)
	dir := t.TempDir()

	res := e.runSuperTool(context.Background(), super.ID, "tree_create_branch",
		`{"description":"建分支","title":"项目","path":"`+dir+`"}`)
	if res.IsErr {
		t.Fatalf("tree_create_branch 失败: %s", res.Output)
	}
	var br struct {
		BranchID string `json:"branchId"`
	}
	if err := json.Unmarshal([]byte(res.Output), &br); err != nil || br.BranchID == "" {
		t.Fatalf("tree_create_branch 回包不符: %s err=%v", res.Output, err)
	}

	res = e.runSuperTool(context.Background(), super.ID, "tree_create_thread",
		`{"description":"派活","branchId":"`+br.BranchID+`","title":"做事","task":"目标:演示。范围:当前目录。验收:回复完成。"}`)
	if res.IsErr {
		t.Fatalf("tree_create_thread 失败: %s", res.Output)
	}
	var created struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal([]byte(res.Output), &created); err != nil || created.ThreadID == "" {
		t.Fatalf("tree_create_thread 回包不符: %s err=%v", res.Output, err)
	}
	done := waitThread(t, e, created.ThreadID, domain.StatusSucceeded, 10*time.Second)
	if done.BranchID != br.BranchID || done.ProviderID != testProviderID {
		t.Fatalf("派发 Thread 归属/绑定不符: %+v", done)
	}
	if len(done.Messages) == 0 || !strings.Contains(done.Messages[0].Blocks[0].Text, "Dispatched by Super Tree") {
		t.Fatalf("首条指令应带派发标记,实际 %+v", done.Messages)
	}

	// tree_list 能看到 Branch 与 Thread。
	res = e.runSuperTool(context.Background(), super.ID, "tree_list", `{"description":"看全盘"}`)
	if res.IsErr || !strings.Contains(res.Output, br.BranchID) || !strings.Contains(res.Output, created.ThreadID) {
		t.Fatalf("tree_list 应含新建 Branch/Thread: %s", res.Output)
	}
	// tree_read 摘要。
	res = e.runSuperTool(context.Background(), super.ID, "tree_read",
		`{"description":"读状态","threadId":"`+created.ThreadID+`"}`)
	if res.IsErr || !strings.Contains(res.Output, `"status":"succeeded"`) {
		t.Fatalf("tree_read 应回 succeeded 状态: %s", res.Output)
	}

	// tree_send 追派一轮。
	res = e.runSuperTool(context.Background(), super.ID, "tree_send",
		`{"description":"追派","threadId":"`+created.ThreadID+`","message":"再确认一次"}`)
	if res.IsErr {
		t.Fatalf("tree_send 失败: %s", res.Output)
	}
	waitFor(t, "tree_send 消息落盘且再次成功", 10*time.Second, func() bool {
		th, ok := e.GetThread(created.ThreadID)
		if !ok || th.Status != domain.StatusSucceeded {
			return false
		}
		for _, m := range th.Messages {
			for _, b := range m.Blocks {
				if strings.Contains(b.Text, "再确认一次") {
					return true
				}
			}
		}
		return false
	})

	// tree_archive 归档派发 Thread；归档 Super 自身拒绝。
	res = e.runSuperTool(context.Background(), super.ID, "tree_archive",
		`{"description":"归档","threadId":"`+created.ThreadID+`","archived":true}`)
	if res.IsErr {
		t.Fatalf("tree_archive 失败: %s", res.Output)
	}
	if th, _ := e.GetThread(created.ThreadID); th.Status != domain.StatusArchived {
		t.Fatalf("归档后状态应 archived,实际 %s", th.Status)
	}
	res = e.runSuperTool(context.Background(), super.ID, "tree_archive",
		`{"description":"归档自己","threadId":"`+super.ID+`","archived":true}`)
	if !res.IsErr {
		t.Fatal("tree_archive Super 自身应被拒")
	}
}

func TestSuperMemoryCRUDAndLimits(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "ok"})
	e.SetStoreDir(t.TempDir())
	t.Cleanup(func() { _ = e.CloseStateStore() })
	super := mustEnsureSuper(t, e)
	ctx := context.Background()

	res := e.runSuperTool(ctx, super.ID, "memory_save", `{"description":"记偏好","text":"用户喜欢简洁汇报"}`)
	if res.IsErr {
		t.Fatalf("memory_save 失败: %s", res.Output)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(res.Output), &saved); err != nil || saved.ID == "" {
		t.Fatalf("memory_save 回包不符: %s", res.Output)
	}
	res = e.runSuperTool(ctx, super.ID, "memory_search", `{"description":"查记忆","query":"简洁"}`)
	if res.IsErr || !strings.Contains(res.Output, saved.ID) {
		t.Fatalf("memory_search 应命中: %s", res.Output)
	}
	// system 注入含记忆精简版。
	req, err := e.buildReqErr(super.ID)
	if err != nil || req == nil {
		t.Fatalf("buildReq(super) 失败: %v", err)
	}
	if sys := req.Messages[0].Blocks[0].Text; !strings.Contains(sys, "<memory>") || !strings.Contains(sys, "用户喜欢简洁汇报") {
		t.Fatalf("Super system 应注入记忆:\n%s", sys)
	}
	// 单条超长响亮拒绝。
	long := strings.Repeat("长", superMemoryMaxRunes+1)
	res = e.runSuperTool(ctx, super.ID, "memory_save",
		`{"description":"记长文","text":"`+long+`"}`)
	if !res.IsErr {
		t.Fatal("memory_save 超长应被拒")
	}
	// forget 后查不到；重复 forget 报错。
	res = e.runSuperTool(ctx, super.ID, "memory_forget", `{"description":"删记忆","id":"`+saved.ID+`"}`)
	if res.IsErr {
		t.Fatalf("memory_forget 失败: %s", res.Output)
	}
	res = e.runSuperTool(ctx, super.ID, "memory_forget", `{"description":"再删","id":"`+saved.ID+`"}`)
	if !res.IsErr {
		t.Fatal("memory_forget 不存在条目应报错")
	}
	// 条数上限：直填满桶后再 save 拒绝。
	st := e.StateStore()
	for i := 0; i < superMemoryMaxEntries; i++ {
		if err := st.PutSuperMemory(domain.SuperMemoryEntry{
			ID: fmt.Sprintf("mem_fill_%d", i), Text: "填充",
			CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	res = e.runSuperTool(ctx, super.ID, "memory_save", `{"description":"记一条","text":"溢出"}`)
	if !res.IsErr || !strings.Contains(res.Output, "full") {
		t.Fatalf("memory 满时 save 应响亮拒绝: %s", res.Output)
	}
}

func TestSuperCalendarDueDelivery(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "收到提醒"})
	e.SetStoreDir(t.TempDir())
	t.Cleanup(func() { _ = e.CloseStateStore() })
	super := mustEnsureSuper(t, e)
	ctx := context.Background()
	st := e.StateStore()
	now := time.Now().UTC()

	// 工具面：未来条目可加、可列、可取消；过去时刻拒绝。
	future := now.Add(2 * time.Hour).Format(time.RFC3339)
	res := e.runSuperTool(ctx, super.ID, "calendar_add",
		`{"description":"加提醒","at":"`+future+`","text":"两小时后跟进","repeat":"daily"}`)
	if res.IsErr {
		t.Fatalf("calendar_add 失败: %s", res.Output)
	}
	var added struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(res.Output), &added); err != nil || added.ID == "" {
		t.Fatalf("calendar_add 回包不符: %s", res.Output)
	}
	res = e.runSuperTool(ctx, super.ID, "calendar_add",
		`{"description":"加过去","at":"`+now.Add(-time.Hour).Format(time.RFC3339)+`","text":"过去"}`)
	if !res.IsErr {
		t.Fatal("calendar_add 过去时刻应被拒")
	}
	res = e.runSuperTool(ctx, super.ID, "calendar_list", `{"description":"列日历"}`)
	if res.IsErr || !strings.Contains(res.Output, added.ID) {
		t.Fatalf("calendar_list 应含新条目: %s", res.Output)
	}
	res = e.runSuperTool(ctx, super.ID, "calendar_cancel", `{"description":"取消","id":"`+added.ID+`"}`)
	if res.IsErr {
		t.Fatalf("calendar_cancel 失败: %s", res.Output)
	}

	// 到期投递：一次性 overdue 删除并唤醒 Super；周期 overdue 只补投一次并顺延。
	if err := st.PutSuperCalendar(domain.SuperCalendarEntry{
		ID: "cal_once", At: now.Add(-time.Minute), Text: "一次性跟进",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSuperCalendar(domain.SuperCalendarEntry{
		ID: "cal_daily", At: now.Add(-72 * time.Hour), Text: "每日巡检", Repeat: "daily",
	}); err != nil {
		t.Fatal(err)
	}
	e.checkSuperCalendar(now)
	entries, err := st.ListSuperCalendar()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].ID != "cal_daily" || !entries[0].At.After(now) {
		t.Fatalf("到期后应只剩顺延的周期条目: %+v", entries)
	}
	// 两条提醒都进 Super 消息流（WakeQueue 逐条起 turn 消费）。
	waitFor(t, "日历提醒唤醒 Super", 10*time.Second, func() bool {
		th, ok := e.GetThread(super.ID)
		if !ok {
			return false
		}
		seen := map[string]bool{}
		for _, m := range th.Messages {
			for _, b := range m.Blocks {
				if b.Kind == "done" && b.Args == "calendar" {
					seen[b.Name] = true
				}
			}
		}
		return seen["cal_once"] && seen["cal_daily"]
	})
	// 再次判定不重复投递（一次性已删、周期已顺延）。
	e.checkSuperCalendar(now)
	th, _ := e.GetThread(super.ID)
	count := 0
	for _, m := range th.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "done" && b.Args == "calendar" {
				count++
			}
		}
	}
	if count != 2 {
		t.Fatalf("日历提醒应恰投递两次,实际 %d", count)
	}
}

func TestSuperGuards(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "ok"})
	super := mustEnsureSuper(t, e)
	br, err := e.CreateBranch(context.Background(), "b", []domain.Workspace{{Path: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ArchiveThread(super.ID, true); err == nil {
		t.Fatal("ArchiveThread(Super) 应被拒")
	}
	if err := e.DeleteThread(super.ID); err == nil {
		t.Fatal("DeleteThread(Super) 应被拒")
	}
	if _, err := e.ForkThread(context.Background(), super.ID, 0); err == nil {
		t.Fatal("ForkThread(Super) 应被拒")
	}
	if err := e.AttachThread(br.ID, super.ID); err == nil {
		t.Fatal("AttachThread(Super) 应被拒")
	}
	// 删 Branch 级联不到 Super。
	if err := e.DeleteBranch(br.ID); err != nil {
		t.Fatalf("DeleteBranch 失败: %v", err)
	}
	if _, ok := e.GetThread(super.ID); !ok {
		t.Fatal("删 Branch 后 Super 应仍在")
	}
	// 无 Workspace 也能发消息（validateTurnInputs 豁免）。
	if _, err := e.PromptBlocks(context.Background(), super.ID,
		[]BlockInput{{Kind: "text", Text: "汇报一下"}}); err != nil {
		t.Fatalf("Super 无 Workspace 发消息应放行: %v", err)
	}
	waitThread(t, e, super.ID, domain.StatusSucceeded, 10*time.Second)
}

func TestSuperNotifiedOnThreadFailure(t *testing.T) {
	prov := &superStubProvider{text: "总管收到", failFor: map[string]bool{}}
	e := newSuperTestEngine(t, prov)
	super := mustEnsureSuper(t, e)
	victim := e.CreateThread(context.Background(), "会失败", []domain.Workspace{{Path: t.TempDir()}})
	prov.failFor[victim.ID] = true
	if _, err := e.Prompt(context.Background(), victim.ID, "干活"); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, victim.ID, domain.StatusFailed, 10*time.Second)
	waitFor(t, "失败通知唤醒 Super", 10*time.Second, func() bool {
		th, ok := e.GetThread(super.ID)
		if !ok {
			return false
		}
		for _, m := range th.Messages {
			for _, b := range m.Blocks {
				if b.Kind == "done" && b.Args == "thread_failed" && b.Name == victim.ID {
					return true
				}
			}
		}
		return false
	})
	// 同一事件键重复通知去重（防同一失败被投两次）。
	if !e.superNotifyOnce("test-key") || e.superNotifyOnce("test-key") {
		t.Fatal("superNotifyOnce 同键第二次应回 false")
	}
	// Super 自身事件不投。
	e.notifySuper("self-key", super.ID, "thread_failed", "不该出现")
	th, _ := e.GetThread(super.ID)
	for _, m := range th.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, "不该出现") {
				t.Fatal("Super 自身事件不应投递")
			}
		}
	}
	if th.WakeQueueCount != 0 {
		t.Fatalf("Super 自身事件不应入队,queue=%d", th.WakeQueueCount)
	}
}
