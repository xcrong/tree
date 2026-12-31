package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// supertree_tools_test.go：Super 四类工具补齐的受理用例（改名/暂停恢复/切模型/
// 跨 Thread 控 SubThread/删除确认/收件箱/统计/搜索）。时序一律事件/状态等待。

func superTool(t *testing.T, e *Engine, superID, name, args string) tools.Result {
	t.Helper()
	return e.runSuperTool(context.Background(), superID, name, args)
}

func TestSuperRenameBranchAndThread(t *testing.T) {
	bus := events.NewEventBus()
	e := New(&superStubProvider{text: "ok"}, bus, tools.NewRegistry())
	e.ensureTestSnapshotBinding()
	e.SetSuperProviderSeed(func() ProviderRef { return ProviderRef{Provider: testProviderID, Model: "m"} })
	t.Cleanup(e.stopSuperCalendar)
	super := mustEnsureSuper(t, e)
	dir := t.TempDir()
	br, err := e.CreateBranch(context.Background(), "旧分支", []domain.Workspace{{Path: dir}})
	if err != nil {
		t.Fatal(err)
	}
	th := e.CreateThread(context.Background(), "旧标题", []domain.Workspace{{Path: dir}})
	child, _, err := e.SpawnSubThread(context.Background(), th.ID, "旧子标题", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
	// 父被子终态唤醒跑一轮，等它收尾再订阅，避免无关事件混入断言窗口。
	waitFor(t, "父收尾", 10*time.Second, func() bool {
		p, ok := e.GetThread(th.ID)
		return ok && p.Status == domain.StatusSucceeded && p.WakeQueueCount == 0
	})
	sub := subscribeEvents(t, bus)

	if res := superTool(t, e, super.ID, "tree_rename_branch",
		`{"description":"改名","branchId":"`+br.ID+`","title":"新分支"}`); res.IsErr {
		t.Fatalf("tree_rename_branch 失败: %s", res.Output)
	}
	if got, _ := e.GetBranch(br.ID); got.Title != "新分支" {
		t.Fatalf("Branch 标题应更新,实际 %q", got.Title)
	}
	if res := superTool(t, e, super.ID, "tree_rename_thread",
		`{"description":"改名","threadId":"`+th.ID+`","title":"新标题"}`); res.IsErr {
		t.Fatalf("tree_rename_thread 失败: %s", res.Output)
	}
	if got, _ := e.GetThread(th.ID); got.Title != "新标题" {
		t.Fatalf("Thread 标题应更新,实际 %q", got.Title)
	}
	// SubThread 同样可改名。
	if res := superTool(t, e, super.ID, "tree_rename_thread",
		`{"description":"改子名","threadId":"`+child.ID+`","title":"新子标题"}`); res.IsErr {
		t.Fatalf("tree_rename_thread(SubThread) 失败: %s", res.Output)
	}
	if got, _ := e.GetSubThread(child.ID); got.Title != "新子标题" {
		t.Fatalf("SubThread 标题应更新,实际 %q", got.Title)
	}
	// 事件同步：branch.updated + 两条 thread.title_updated（子带 parentId）。
	seen := map[string]events.Event{}
	waitFor(t, "改名事件齐", 10*time.Second, func() bool {
		for {
			select {
			case ev := <-sub:
				seen[string(ev.Type)+"/"+ev.ThreadID+ev.BranchID] = ev
			default:
				_, bOK := seen["branch.updated/"+br.ID]
				_, tOK := seen["thread.title_updated/"+th.ID]
				_, sOK := seen["thread.title_updated/"+child.ID]
				return bOK && tOK && sOK
			}
		}
	})
	if ev := seen["thread.title_updated/"+child.ID]; ev.ParentThreadID != th.ID || ev.Payload != "新子标题" {
		t.Fatalf("子改名事件应带 parentId 与新标题,实际 %+v", ev)
	}
	// Super 自身不可改名；不存在/空标题拒绝。
	for _, args := range []string{
		`{"description":"改自己","threadId":"` + super.ID + `","title":"总管2"}`,
		`{"description":"改不存在","threadId":"th_99999","title":"x"}`,
		`{"description":"空标题","threadId":"` + th.ID + `","title":"  "}`,
	} {
		if res := superTool(t, e, super.ID, "tree_rename_thread", args); !res.IsErr {
			t.Fatalf("tree_rename_thread %s 应被拒,实际 %s", args, res.Output)
		}
	}
	if res := superTool(t, e, super.ID, "tree_rename_branch",
		`{"description":"改不存在","branchId":"br_99999","title":"x"}`); !res.IsErr {
		t.Fatal("tree_rename_branch 不存在 Branch 应被拒")
	}
	if got, _ := e.GetThread(super.ID); got.Title != domain.SuperThreadTitle {
		t.Fatalf("Super 标题应固定,实际 %q", got.Title)
	}
}

func TestSuperPauseResumeThread(t *testing.T) {
	stub := &pauseStreamStub{started: make(chan struct{}), release: make(chan struct{}), text: "续完"}
	e := newSuperTestEngine(t, stub)
	super := mustEnsureSuper(t, e)
	th := e.CreateThread(context.Background(), "暂停对象", []domain.Workspace{{Path: t.TempDir()}})
	// 未运行不能暂停；Super 自身不可暂停/恢复。
	if res := superTool(t, e, super.ID, "tree_pause",
		`{"description":"暂停","threadId":"`+th.ID+`"}`); !res.IsErr {
		t.Fatal("tree_pause 未运行 Thread 应被拒")
	}
	if res := superTool(t, e, super.ID, "tree_pause",
		`{"description":"暂停自己","threadId":"`+super.ID+`"}`); !res.IsErr {
		t.Fatal("tree_pause Super 自身应被拒")
	}
	if _, err := e.Prompt(context.Background(), th.ID, "做活"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stub.started:
	case <-time.After(10 * time.Second):
		t.Fatal("provider 流未开始")
	}
	if res := superTool(t, e, super.ID, "tree_pause",
		`{"description":"暂停","threadId":"`+th.ID+`"}`); res.IsErr {
		t.Fatalf("tree_pause 失败: %s", res.Output)
	}
	close(stub.release)
	waitThread(t, e, th.ID, domain.StatusPaused, 10*time.Second)
	waitThreadIdle(t, e, th.ID)
	if res := superTool(t, e, super.ID, "tree_resume",
		`{"description":"恢复","threadId":"`+th.ID+`"}`); res.IsErr {
		t.Fatalf("tree_resume 失败: %s", res.Output)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	// 已终态不能再恢复。
	if res := superTool(t, e, super.ID, "tree_resume",
		`{"description":"再恢复","threadId":"`+th.ID+`"}`); !res.IsErr {
		t.Fatal("tree_resume 非暂停态应被拒")
	}
}

func TestSuperPauseResumeSubThread(t *testing.T) {
	stub := &pauseStreamStub{started: make(chan struct{}), release: make(chan struct{}), text: "子续完"}
	e := newSuperTestEngine(t, stub)
	super := mustEnsureSuper(t, e)
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-stub.started:
	case <-time.After(10 * time.Second):
		t.Fatal("子 provider 流未开始")
	}
	if res := superTool(t, e, super.ID, "tree_pause",
		`{"description":"暂停子","threadId":"`+child.ID+`"}`); res.IsErr {
		t.Fatalf("tree_pause(SubThread) 失败: %s", res.Output)
	}
	close(stub.release)
	waitSub(t, e, child.ID, domain.StatusPaused, 10*time.Second)
	if res := superTool(t, e, super.ID, "tree_resume",
		`{"description":"恢复子","threadId":"`+child.ID+`"}`); res.IsErr {
		t.Fatalf("tree_resume(SubThread) 失败: %s", res.Output)
	}
	waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
}

func TestSuperSetModel(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "ok"})
	super := mustEnsureSuper(t, e)
	th := e.CreateThread(context.Background(), "切模型", []domain.Workspace{{Path: t.TempDir()}})
	child, _, err := e.SpawnSubThread(context.Background(), th.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)

	// 正常切换（含强度）。
	res := superTool(t, e, super.ID, "tree_set_model",
		`{"description":"切模型","threadId":"`+th.ID+`","providerId":"`+testProviderID+`","model":"model-x","thinkingEffort":"high"}`)
	if res.IsErr {
		t.Fatalf("tree_set_model 失败: %s", res.Output)
	}
	got, _ := e.GetThread(th.ID)
	if got.ProviderID != testProviderID || got.Model != "model-x" || got.ThinkingEffort != "high" {
		t.Fatalf("绑定应更新,实际 %+v", got)
	}
	// 强度未传=不动存量；传空串=清除。
	res = superTool(t, e, super.ID, "tree_set_model",
		`{"description":"切模型","threadId":"`+th.ID+`","providerId":"`+testProviderID+`","model":"model-y"}`)
	if res.IsErr {
		t.Fatalf("tree_set_model(无强度) 失败: %s", res.Output)
	}
	if got, _ = e.GetThread(th.ID); got.Model != "model-y" || got.ThinkingEffort != "high" {
		t.Fatalf("强度未传应保持,实际 model=%q effort=%q", got.Model, got.ThinkingEffort)
	}
	res = superTool(t, e, super.ID, "tree_set_model",
		`{"description":"清强度","threadId":"`+th.ID+`","providerId":"`+testProviderID+`","model":"model-y","thinkingEffort":""}`)
	if res.IsErr {
		t.Fatalf("tree_set_model(清强度) 失败: %s", res.Output)
	}
	if got, _ = e.GetThread(th.ID); got.ThinkingEffort != "" {
		t.Fatalf("强度传空应清除,实际 %q", got.ThinkingEffort)
	}
	// Super 自身可切。
	res = superTool(t, e, super.ID, "tree_set_model",
		`{"description":"切自己","threadId":"`+super.ID+`","providerId":"`+testProviderID+`","model":"super-model"}`)
	if res.IsErr {
		t.Fatalf("tree_set_model(Super 自身) 失败: %s", res.Output)
	}
	if got, _ = e.GetThread(super.ID); got.Model != "super-model" {
		t.Fatalf("Super 模型应更新,实际 %q", got.Model)
	}
	// 拒绝面：不存在的 provider（resolver 构建不出）/非法强度/provider 空带 model/
	// SubThread/不存在 Thread——且拒绝不落盘部分字段。
	before, _ := e.GetThread(th.ID)
	for _, args := range []string{
		`{"description":"坏供应商","threadId":"` + th.ID + `","providerId":"no-such-provider","model":"m"}`,
		`{"description":"坏强度","threadId":"` + th.ID + `","providerId":"` + testProviderID + `","model":"m","thinkingEffort":"turbo"}`,
		`{"description":"空供应商带模型","threadId":"` + th.ID + `","providerId":"","model":"m"}`,
		`{"description":"切子","threadId":"` + child.ID + `","providerId":"` + testProviderID + `","model":"m"}`,
		`{"description":"不存在","threadId":"th_99999","providerId":"` + testProviderID + `","model":"m"}`,
	} {
		if res := superTool(t, e, super.ID, "tree_set_model", args); !res.IsErr {
			t.Fatalf("tree_set_model %s 应被拒,实际 %s", args, res.Output)
		}
	}
	if after, _ := e.GetThread(th.ID); after.ProviderID != before.ProviderID ||
		after.Model != before.Model || after.ThinkingEffort != before.ThinkingEffort {
		t.Fatalf("拒绝不得落盘部分字段: before=%+v after=%+v", before, after)
	}
}

func TestSuperSubSteerInterruptAcrossThreads(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "ok", entered: make(chan struct{})}
	defer close(gate.ch)
	e := newSuperTestEngine(t, gate)
	super := mustEnsureSuper(t, e)
	dir := t.TempDir()
	other := e.CreateThread(context.Background(), "别人", []domain.Workspace{{Path: dir}})
	child, _, err := e.SpawnSubThread(context.Background(), other.ID, "别人的子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("子未进入 provider 阻塞")
	}
	// 跨 Thread 转向（不限自己 spawn 的；super 本就不 spawn）。
	res := superTool(t, e, super.ID, "tree_sub_steer",
		`{"description":"转向","subthreadId":"`+child.ID+`","message":"改走 B 方案"}`)
	if res.IsErr {
		t.Fatalf("tree_sub_steer 失败: %s", res.Output)
	}
	got, _ := e.GetSubThread(child.ID)
	if len(got.PendingSteer) != 1 ||
		!strings.Contains(got.PendingSteer[0].Blocks[0].Text, "[Steer from Super Tree] 改走 B 方案") {
		t.Fatalf("steer 应入队且带 Super 来源标记,实际 %+v", got.PendingSteer)
	}
	// 跨 Thread 中断。
	res = superTool(t, e, super.ID, "tree_sub_interrupt",
		`{"description":"中断子","subthreadId":"`+child.ID+`"}`)
	if res.IsErr || !strings.Contains(res.Output, `"interrupted":true`) {
		t.Fatalf("tree_sub_interrupt 应成功叫停,实际 %s", res.Output)
	}
	waitSub(t, e, child.ID, domain.StatusCancelled, 10*time.Second)
	// 终态子再转向拒绝；不存在的子拒绝；顶层 Thread id 不是 SubThread 也拒绝。
	for _, tc := range []struct{ name, args string }{
		{"tree_sub_steer", `{"description":"转向终态","subthreadId":"` + child.ID + `","message":"x"}`},
		{"tree_sub_steer", `{"description":"转向不存在","subthreadId":"th_99999","message":"x"}`},
		{"tree_sub_interrupt", `{"description":"中断顶层","subthreadId":"` + other.ID + `"}`},
	} {
		if res := superTool(t, e, super.ID, tc.name, tc.args); !res.IsErr {
			t.Fatalf("%s %s 应被拒,实际 %s", tc.name, tc.args, res.Output)
		}
	}
	// 已终态 interrupt 回 interrupted=false（不报错）。
	res = superTool(t, e, super.ID, "tree_sub_interrupt",
		`{"description":"再中断","subthreadId":"`+child.ID+`"}`)
	if res.IsErr || !strings.Contains(res.Output, `"interrupted":false`) {
		t.Fatalf("终态子 tree_sub_interrupt 应回 false,实际 %s", res.Output)
	}
}

func TestSuperDeleteRequiresConfirmation(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "ok"})
	super := mustEnsureSuper(t, e)
	dir := t.TempDir()
	br, err := e.CreateBranch(context.Background(), "待删分支", []domain.Workspace{{Path: dir}})
	if err != nil {
		t.Fatal(err)
	}
	th := e.CreateThread(context.Background(), "待删", []domain.Workspace{{Path: dir}})
	if err := e.AttachThread(br.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	child, _, err := e.SpawnSubThread(context.Background(), th.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
	waitFor(t, "父收尾", 10*time.Second, func() bool {
		p, ok := e.GetThread(th.ID)
		return ok && p.Status == domain.StatusSucceeded && p.WakeQueueCount == 0
	})

	// 未确认一律响亮拒绝（缺失/false/字符串 "true" 都不算确认）且目标完好。
	for _, args := range []string{
		`{"description":"删","threadId":"` + th.ID + `"}`,
		`{"description":"删","threadId":"` + th.ID + `","confirmed":false}`,
		`{"description":"删","threadId":"` + th.ID + `","confirmed":"true"}`,
	} {
		res := superTool(t, e, super.ID, "tree_delete_thread", args)
		if !res.IsErr || !strings.Contains(res.Output, "ask_user") {
			t.Fatalf("未确认删除应拒绝并指路 ask_user,实际 %s", res.Output)
		}
	}
	if _, ok := e.GetThread(th.ID); !ok {
		t.Fatal("未确认删除后 Thread 应完好")
	}
	if res := superTool(t, e, super.ID, "tree_delete_branch",
		`{"description":"删分支","branchId":"`+br.ID+`"}`); !res.IsErr {
		t.Fatal("未确认删 Branch 应被拒")
	}
	// Super 自身确认了也不可删。
	if res := superTool(t, e, super.ID, "tree_delete_thread",
		`{"description":"删自己","threadId":"`+super.ID+`","confirmed":true}`); !res.IsErr {
		t.Fatal("tree_delete_thread Super 自身应被拒")
	}
	// 确认后删单个 SubThread（父保留）。
	if res := superTool(t, e, super.ID, "tree_delete_thread",
		`{"description":"删子","threadId":"`+child.ID+`","confirmed":true}`); res.IsErr {
		t.Fatalf("确认删 SubThread 失败: %s", res.Output)
	}
	if _, ok := e.GetSubThread(child.ID); ok {
		t.Fatal("SubThread 应已删除")
	}
	// 确认后删 Branch 级联删其下 Thread；Super 不受波及。
	if res := superTool(t, e, super.ID, "tree_delete_branch",
		`{"description":"删分支","branchId":"`+br.ID+`","confirmed":true}`); res.IsErr {
		t.Fatalf("确认删 Branch 失败: %s", res.Output)
	}
	if _, ok := e.GetBranch(br.ID); ok {
		t.Fatal("Branch 应已删除")
	}
	if _, ok := e.GetThread(th.ID); ok {
		t.Fatal("Branch 下 Thread 应级联删除")
	}
	if _, ok := e.GetThread(super.ID); !ok {
		t.Fatal("删 Branch 后 Super 应仍在")
	}
	// 不存在目标拒绝。
	if res := superTool(t, e, super.ID, "tree_delete_thread",
		`{"description":"删不存在","threadId":"th_99999","confirmed":true}`); !res.IsErr {
		t.Fatal("删不存在 Thread 应被拒")
	}
}

func TestSuperDeleteRunningRefused(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "ok", entered: make(chan struct{})}
	defer close(gate.ch)
	e := newSuperTestEngine(t, gate)
	super := mustEnsureSuper(t, e)
	th := e.CreateThread(context.Background(), "跑中", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "做活"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("Thread 未进入 provider 阻塞")
	}
	// 跑中确认删除也拒绝（引擎口径），目标完好。
	if res := superTool(t, e, super.ID, "tree_delete_thread",
		`{"description":"删跑中","threadId":"`+th.ID+`","confirmed":true}`); !res.IsErr {
		t.Fatal("跑中 Thread 确认删除应被拒")
	}
	if _, ok := e.GetThread(th.ID); !ok {
		t.Fatal("跑中拒绝删除后 Thread 应完好")
	}
}

func TestSuperInbox(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "完成"})
	super := mustEnsureSuper(t, e)
	dir := t.TempDir()
	unread := e.CreateThread(context.Background(), "未读结果", []domain.Workspace{{Path: dir}})
	if _, err := e.Prompt(context.Background(), unread.ID, "做活"); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, unread.ID, domain.StatusSucceeded, 10*time.Second)
	asking := e.CreateThread(context.Background(), "等决策", []domain.Workspace{{Path: dir}})
	// 直接落 PendingAsk 造 needsUser（ask_user 挂起的等价状态）；
	// Super 自身也挂一个，验收件箱排除自身。
	e.mu.Lock()
	askingT := e.threads[asking.ID]
	askingT.PendingAsk = &domain.PendingAsk{
		ID: "ask_1", Question: "走 A 还是 B?", CreatedAt: time.Now().UTC(),
	}
	e.saveThreadLocked(askingT)
	superT := e.threads[super.ID]
	superT.PendingAsk = &domain.PendingAsk{ID: "ask_super", Question: "自己的问题", CreatedAt: time.Now().UTC()}
	superT.Unread = true
	e.saveThreadLocked(superT)
	e.mu.Unlock()

	res := superTool(t, e, super.ID, "tree_inbox", `{"description":"看收件箱"}`)
	if res.IsErr {
		t.Fatalf("tree_inbox 失败: %s", res.Output)
	}
	var got struct {
		Inbox []map[string]any `json:"inbox"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal([]byte(res.Output), &got); err != nil {
		t.Fatalf("tree_inbox 非 JSON: %v %s", err, res.Output)
	}
	if got.Total != 2 || len(got.Inbox) != 2 {
		t.Fatalf("收件箱应恰 2 条（排除 Super 自身）,实际 %s", res.Output)
	}
	// needsUser 优先。
	if got.Inbox[0]["threadId"] != asking.ID || got.Inbox[0]["needsUser"] != true ||
		got.Inbox[0]["pendingQuestion"] != "走 A 还是 B?" {
		t.Fatalf("首条应为等决策 Thread,实际 %v", got.Inbox[0])
	}
	if got.Inbox[1]["threadId"] != unread.ID || got.Inbox[1]["unread"] != true ||
		got.Inbox[1]["status"] != "succeeded" || got.Inbox[1]["doneAt"] == nil {
		t.Fatalf("次条应为未读终态且带 doneAt,实际 %v", got.Inbox[1])
	}
}

func TestSuperStats(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "ok"})
	e.SetStoreDir(t.TempDir())
	t.Cleanup(func() { _ = e.CloseStateStore() })
	super := mustEnsureSuper(t, e)
	// 造一 ok 一 err 的用量行。
	if res := superTool(t, e, super.ID, "tree_list", `{"description":"看全盘"}`); res.IsErr {
		t.Fatalf("tree_list 失败: %s", res.Output)
	}
	if res := superTool(t, e, super.ID, "tree_read",
		`{"description":"读不存在","threadId":"th_99999"}`); !res.IsErr {
		t.Fatal("tree_read 不存在应报错（造 err 行）")
	}
	res := superTool(t, e, super.ID, "tree_stats", `{"description":"看统计","days":7}`)
	if res.IsErr {
		t.Fatalf("tree_stats 失败: %s", res.Output)
	}
	var got struct {
		Days       int              `json:"days"`
		TotalCalls int              `json:"totalCalls"`
		TotalErrs  int              `json:"totalErrs"`
		ErrorRate  float64          `json:"errorRate"`
		TopTools   []map[string]any `json:"topTools"`
		TopModels  []map[string]any `json:"topModels"`
	}
	if err := json.Unmarshal([]byte(res.Output), &got); err != nil {
		t.Fatalf("tree_stats 非 JSON: %v %s", err, res.Output)
	}
	if got.Days != 7 || got.TotalCalls < 2 || got.TotalErrs < 1 ||
		got.ErrorRate <= 0 || got.ErrorRate >= 1 {
		t.Fatalf("统计摘要不符: %s", res.Output)
	}
	foundList := false
	for _, item := range got.TopTools {
		if item["tool"] == "tree_list" {
			foundList = true
		}
	}
	if !foundList {
		t.Fatalf("Top 工具应含 tree_list: %s", res.Output)
	}
	if len(got.TopModels) == 0 || got.TopModels[0]["model"] != "m" {
		t.Fatalf("Top 模型应为种子模型 m: %s", res.Output)
	}
	// days clamp 1..90。
	for args, want := range map[string]int{
		`{"description":"统计","days":999}`: 90,
		`{"description":"统计","days":0}`:   1,
		`{"description":"统计"}`:            7,
	} {
		res := superTool(t, e, super.ID, "tree_stats", args)
		var clamped struct {
			Days int `json:"days"`
		}
		if res.IsErr || json.Unmarshal([]byte(res.Output), &clamped) != nil || clamped.Days != want {
			t.Fatalf("tree_stats %s 应 clamp days=%d,实际 %s", args, want, res.Output)
		}
	}
}

func TestSuperSearch(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "已处理完毕"})
	super := mustEnsureSuper(t, e)
	dir := t.TempDir()
	byTitle := e.CreateThread(context.Background(), "香蕉计划", []domain.Workspace{{Path: dir}})
	byMsg := e.CreateThread(context.Background(), "普通任务", []domain.Workspace{{Path: dir}})
	if _, err := e.Prompt(context.Background(), byMsg.ID, "研究苹果派配方"); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, byMsg.ID, domain.StatusSucceeded, 10*time.Second)
	bySummary := e.CreateThread(context.Background(), "另一件", []domain.Workspace{{Path: dir}})
	e.mu.Lock()
	st := e.threads[bySummary.ID]
	st.Summary = "结论:橙子汁已交付"
	st.Recaps = map[int]string{0: "葡萄干小结"}
	e.saveThreadLocked(st)
	e.mu.Unlock()

	search := func(query string) []map[string]any {
		t.Helper()
		res := superTool(t, e, super.ID, "tree_search",
			`{"description":"搜索","query":"`+query+`"}`)
		if res.IsErr {
			t.Fatalf("tree_search %q 失败: %s", query, res.Output)
		}
		var got struct {
			Hits []map[string]any `json:"hits"`
		}
		if err := json.Unmarshal([]byte(res.Output), &got); err != nil {
			t.Fatalf("tree_search 非 JSON: %v %s", err, res.Output)
		}
		return got.Hits
	}
	if hits := search("香蕉"); len(hits) != 1 || hits[0]["threadId"] != byTitle.ID || hits[0]["field"] != "title" {
		t.Fatalf("标题命中不符: %v", hits)
	}
	if hits := search("苹果派"); len(hits) != 1 || hits[0]["threadId"] != byMsg.ID || hits[0]["field"] != "message" ||
		!strings.Contains(hits[0]["snippet"].(string), "苹果派") {
		t.Fatalf("消息命中不符: %v", hits)
	}
	if hits := search("橙子"); len(hits) != 1 || hits[0]["threadId"] != bySummary.ID || hits[0]["field"] != "summary" {
		t.Fatalf("Summary 命中不符: %v", hits)
	}
	if hits := search("葡萄干"); len(hits) != 1 || hits[0]["field"] != "recap" {
		t.Fatalf("recap 命中不符: %v", hits)
	}
	if hits := search("不存在的词xyz"); len(hits) != 0 {
		t.Fatalf("无命中应回空,实际 %v", hits)
	}
	// limit clamp ≤50 且结果注明消息口径。
	res := superTool(t, e, super.ID, "tree_search",
		`{"description":"搜索","query":"计划","limit":999}`)
	if res.IsErr || !strings.Contains(res.Output, `"limit":50`) ||
		!strings.Contains(res.Output, "already loaded in memory") {
		t.Fatalf("tree_search 应 clamp limit 并注明口径,实际 %s", res.Output)
	}
	if res := superTool(t, e, super.ID, "tree_search", `{"description":"空查询","query":" "}`); !res.IsErr {
		t.Fatal("tree_search 空 query 应被拒")
	}
}
