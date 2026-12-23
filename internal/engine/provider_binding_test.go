package engine

import (
	"context"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// TestSetThreadProvider 只改主显式：provider 空 + model 非空拒绝；子拒绝；全空允许（清空绑定）。
func TestSetThreadProvider(t *testing.T) {
	snapshot := &countingStub{name: "snapshot", model: "s"}
	e := New(snapshot, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThreadWithProvider(context.Background(), "t", nil, "a", "m1")
	if th.ProviderID != "a" || th.Model != "m1" {
		t.Fatalf("建时绑定应透传：%+v", th)
	}
	if err := e.SetThreadProvider(th.ID, "b", "m2"); err != nil {
		t.Fatalf("改绑定失败：%v", err)
	}
	got, ok := e.GetThread(th.ID)
	if !ok || got.ProviderID != "b" || got.Model != "m2" {
		t.Fatalf("改后应回显新绑定：%+v", got)
	}
	if err := e.SetThreadProvider(th.ID, "", "m"); err == nil {
		t.Fatalf("provider 空 + model 非空应 400")
	}
	if err := e.SetThreadProvider(th.ID, "", ""); err != nil {
		t.Fatalf("全空清空应允许：%v", err)
	}
	if err := e.SetThreadProvider("th_999", "a", "m"); err == nil {
		t.Fatalf("不存在应报错")
	}
	// 子拒绝。
	sub, _, err := e.SpawnSubThread(context.Background(), th.ID, "s", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetThreadProvider(sub.ID, "a", "m"); err == nil {
		t.Fatalf("子应拒绝底栏改")
	}
}

// TestSetThreadProviderWithEffortAtomic 三字段原子写：非法强度整体拒绝不改 provider/model；nil 不动强度；子/不存在拒绝。
func TestSetThreadProviderWithEffortAtomic(t *testing.T) {
	e := New(&countingStub{name: "snapshot", model: "s"}, events.NewEventBus(), tools.NewRegistry())
	e.SetProviderResolver(func(id, model string) (providers.Provider, error) {
		return &countingStub{name: id, model: model}, nil
	})
	th := e.CreateThreadWithProviderEffort(context.Background(), "t", nil, "a", "m1", "low")
	high := " HIGH "
	if err := e.SetThreadProviderWithEffort(th.ID, "b", "m2", &high); err != nil {
		t.Fatalf("三字段同写失败：%v", err)
	}
	got, _ := e.GetThread(th.ID)
	if got.ProviderID != "b" || got.Model != "m2" || got.ThinkingEffort != "high" {
		t.Fatalf("三字段应同写（强度规范化）：%+v", got)
	}
	// 非法强度：同单 provider/model 不落盘，存量整体不动。
	bad := "banana"
	if err := e.SetThreadProviderWithEffort(th.ID, "c", "m3", &bad); err == nil {
		t.Fatalf("非法强度应拒绝")
	}
	got, _ = e.GetThread(th.ID)
	if got.ProviderID != "b" || got.Model != "m2" || got.ThinkingEffort != "high" {
		t.Fatalf("非法强度应整体拒绝不改存量：%+v", got)
	}
	// nil=不动强度，只改绑定。
	if err := e.SetThreadProviderWithEffort(th.ID, "d", "m4", nil); err != nil {
		t.Fatalf("nil 强度应只改绑定：%v", err)
	}
	got, _ = e.GetThread(th.ID)
	if got.ProviderID != "d" || got.Model != "m4" || got.ThinkingEffort != "high" {
		t.Fatalf("nil 应保持存量强度：%+v", got)
	}
	if err := e.SetThreadProviderWithEffort("th_999", "a", "m", &high); err == nil {
		t.Fatalf("不存在应报错")
	}
	sub, _, err := e.SpawnSubThread(context.Background(), th.ID, "s", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetThreadProviderWithEffort(sub.ID, "a", "m", &high); err == nil {
		t.Fatalf("子应拒绝底栏改")
	}
	waitSub(t, e, sub.ID, domain.StatusSucceeded, 10*time.Second)
}

// TestResolveBindingSources 覆盖解析来源：Thread 只认显式绑定（空绑定/解析不了回 nil，不回落快照），
// SubThread 只有两个来源（工种值，空则父 Thread 显式绑定），两源都解析不出回 nil（不回落快照）。
func TestResolveBindingSources(t *testing.T) {
	snapshot := &countingStub{name: "snapshot", model: "s"}
	e := New(snapshot, events.NewEventBus(), tools.NewRegistry())
	provA := &countingStub{name: "a", model: "a"}
	provB := &countingStub{name: "b", model: "b"}
	e.SetProviderResolver(func(id string, _ string) (providers.Provider, error) {
		switch id {
		case "a":
			return provA, nil
		case "b":
			return provB, nil
		default:
			return nil, errTest("未知供应商 " + id)
		}
	})
	e.SetKindProviderDefaults(map[domain.ThreadKind]ProviderRef{domain.KindWorker: {Provider: "b"}})

	// Thread 空绑定回 nil：不静默改用快照，也不看工种默认。
	if p, _ := e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindExplorer}); p != nil {
		t.Fatalf("Thread 空绑定应无 provider，实际 %v", p)
	}
	// Thread显式仍赢。
	p, _ := e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindExplorer, ProviderID: "a"})
	if p != provA {
		t.Fatalf("Thread显式应赢，实际 %v", p)
	}
	// Thread 解析不了也回 nil（不回落快照）。
	if p, _ := e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindExplorer, ProviderID: "nope"}); p != nil {
		t.Fatalf("Thread 未知绑定应无 provider，实际 %v", p)
	}
	// Thread忽略工种默认（Worker 也不看 b）。
	if p, _ := e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindWorker}); p != nil {
		t.Fatalf("Thread应忽略工种默认，实际 %v", p)
	}
	// SubThread两源都空：工种空 + 无父 → nil（不回落全局快照）。
	ps, _ := e.resolveSubBinding(domain.SubThread{ID: "s", ParentThreadID: "x", Kind: domain.KindExplorer})
	if ps != nil {
		t.Fatalf("SubThread空工种无父应无 provider（不回落快照），实际 %v", ps)
	}
	// 父 Thread 存在但显式绑定为空：同样 nil。
	emptyParent := e.CreateThreadWithProvider(context.Background(), "空父", nil, "", "")
	ps, _ = e.resolveSubBinding(domain.SubThread{ID: "s", ParentThreadID: emptyParent.ID, Kind: domain.KindExplorer})
	if ps != nil {
		t.Fatalf("父 Thread 显式绑定为空应无 provider，实际 %v", ps)
	}
	// SubThread工种默认仍有效。
	ps, _ = e.resolveSubBinding(domain.SubThread{ID: "s", ParentThreadID: "x", Kind: domain.KindWorker})
	if ps != provB {
		t.Fatalf("SubThread工种应有效，实际 %v", ps)
	}
	// 工种默认解析失败时用父显式绑定兜底（第二源）。
	e.SetKindProviderDefaults(map[domain.ThreadKind]ProviderRef{domain.KindReviewer: {Provider: "nope"}})
	parentA := e.CreateThreadWithProvider(context.Background(), "父", nil, "a", "am")
	ps, ms := e.resolveSubBinding(domain.SubThread{ID: "s", ParentThreadID: parentA.ID, Kind: domain.KindReviewer})
	if ps != provA || ms != "am" {
		t.Fatalf("工种解析失败应回落父显式：prov=%v model=%q", ps, ms)
	}
}

// TestInvalidateProviderCacheUpdateDeleteSwitch 覆盖按 ID 失效语义：
// Update 改实现后绑定Thread立即用新对象（旧缓存不遮蔽）；Delete 后该 ID 不可再解析
// （providerFor 报错、resolveBinding 回 nil）；无关 ID 缓存不受影响。
// Switch 换运行时快照只影响无显式绑定的解析（SubThread 兜底），绑定 Thread 仍只用显式。
func TestInvalidateProviderCacheUpdateDeleteSwitch(t *testing.T) {
	snapshot := &countingStub{name: "snapshot", model: "s"}
	e := New(snapshot, events.NewEventBus(), tools.NewRegistry())
	backing := map[string]*countingStub{
		"a": {name: "a", model: "v1"},
		"b": {name: "b", model: "cfg-m"},
	}
	builds := map[string]int{}
	e.SetProviderResolver(func(id string, _ string) (providers.Provider, error) {
		builds[id]++
		if p, ok := backing[id]; ok {
			return p, nil
		}
		return nil, errTest("未知供应商 " + id)
	})

	// 预热缓存：a/b 各构建一次。
	p1, err := e.providerFor("a", "")
	if err != nil || p1.ModelName() != "v1" {
		t.Fatalf("预热 a 失败：%v %v", p1, err)
	}
	if _, err := e.providerFor("b", ""); err != nil {
		t.Fatal(err)
	}
	if builds["a"] != 1 || builds["b"] != 1 {
		t.Fatalf("预热应各构建一次：%v", builds)
	}

	// Update：换 backing 但不清缓存仍走旧对象，证明缓存遮蔽存在。
	backing["a"] = &countingStub{name: "a", model: "v2"}
	pStale, err := e.providerFor("a", "")
	if err != nil || pStale.ModelName() != "v1" {
		t.Fatalf("不清缓存应仍走旧对象：%v %v", pStale, err)
	}
	// 按 ID 失效后立即用新实现，且无关 ID 不重建。
	e.InvalidateProviderCache("a")
	p2, err := e.providerFor("a", "")
	if err != nil || p2.ModelName() != "v2" {
		t.Fatalf("失效后应走新实现：%v %v", p2, err)
	}
	if builds["a"] != 2 || builds["b"] != 1 {
		t.Fatalf("应只重建 a：%v", builds)
	}
	pb, _ := e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindExplorer, ProviderID: "a"})
	if pb.ModelName() != "v2" {
		t.Fatalf("绑定Thread应立即用新实现：%v", pb.ModelName())
	}

	// Delete：删 backing + 失效后该 ID 不可再解析，绑定它的 Thread 无 provider。
	delete(backing, "a")
	e.InvalidateProviderCache("a")
	if _, err := e.providerFor("a", ""); err == nil {
		t.Fatalf("删掉的 ID 应不可再解析")
	}
	pDel, _ := e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindExplorer, ProviderID: "a"})
	if pDel != nil {
		t.Fatalf("删掉的 ID 不该回退到任何 provider，实际 %v", pDel)
	}

	// Switch：运行时覆盖 run-m 只换快照，b 配置仍是 cfg-m。
	runtime := &countingStub{name: "b-runtime", model: "run-m"}
	e.SetProvider(runtime)
	e.InvalidateProviderCache("b")
	bound, boundModel := e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindExplorer, ProviderID: "b"})
	if bound.ModelName() != "cfg-m" {
		t.Fatalf("绑定Thread应回落配置钉死模型 cfg-m，实际 %v", bound.ModelName())
	}
	if boundModel != "" {
		t.Fatalf("绑定Thread Model 空时不应保留运行时覆盖，实际 %q", boundModel)
	}
	// 无绑定 Thread 换快照也不跟着走：它没有 provider（由 runLoop 判失败）。
	unbound, _ := e.resolveBinding(domain.Thread{ID: "y", Kind: domain.KindExplorer})
	if unbound != nil {
		t.Fatalf("无绑定Thread应无 provider，实际 %v", unbound)
	}
}

// TestProviderForPerModelCache 覆盖端点格式绑模型后的缓存键：
// 同一供应商不同模型分别构建且互不遮蔽；Invalidate 按供应商清全部模型，他供应商不动。
func TestProviderForPerModelCache(t *testing.T) {
	e := New(&countingStub{name: "snapshot", model: "s"}, events.NewEventBus(), tools.NewRegistry())
	builds := map[string]int{}
	e.SetProviderResolver(func(id, model string) (providers.Provider, error) {
		builds[id+"/"+model]++
		return &countingStub{name: id + "/" + model, model: model}, nil
	})
	p1, err := e.providerFor("gw", "m-responses")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := e.providerFor("gw", "m-chat")
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 || p1.ModelName() != "m-responses" || p2.ModelName() != "m-chat" {
		t.Fatalf("同供应商不同模型应分别构建，实际 %v / %v", p1.ModelName(), p2.ModelName())
	}
	if _, err := e.providerFor("gw", "m-responses"); err != nil {
		t.Fatal(err)
	}
	if builds["gw/m-responses"] != 1 || builds["gw/m-chat"] != 1 {
		t.Fatalf("同供应商+模型应只构建一次，实际 %v", builds)
	}
	if _, err := e.providerFor("other", "m-chat"); err != nil {
		t.Fatal(err)
	}
	e.InvalidateProviderCache("gw")
	if _, err := e.providerFor("gw", "m-chat"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.providerFor("other", "m-chat"); err != nil {
		t.Fatal(err)
	}
	if builds["gw/m-chat"] != 2 || builds["other/m-chat"] != 1 {
		t.Fatalf("失效只应清目标供应商，实际 %v", builds)
	}
}

// TestSetThreadThinkingEffort Thread设/清强度、buildReq 携带、非法/子/不存在拒绝。
func TestSetThreadThinkingEffort(t *testing.T) {
	snapshot := &countingStub{name: "snapshot", model: "s"}
	e := New(snapshot, events.NewEventBus(), tools.NewRegistry())
	e.SetProviderResolver(func(id, model string) (providers.Provider, error) {
		return &countingStub{name: id, model: model}, nil
	})
	th := e.CreateThreadWithProviderEffort(context.Background(), "t", nil, "a", "m1", " High ")
	if th.ThinkingEffort != "high" {
		t.Fatalf("建时强度应规范化存入，实际 %q", th.ThinkingEffort)
	}
	if req := e.buildReq(th.ID); req == nil || req.ThinkingEffort != "high" {
		t.Fatalf("buildReq 应携带Thread强度，实际 %+v", req)
	}
	if err := e.SetThreadThinkingEffort(th.ID, " LOW "); err != nil {
		t.Fatalf("设强度失败：%v", err)
	}
	got, ok := e.GetThread(th.ID)
	if !ok || got.ThinkingEffort != "low" {
		t.Fatalf("改后应回显新强度：%+v", got)
	}
	if req := e.buildReq(th.ID); req == nil || req.ThinkingEffort != "low" {
		t.Fatalf("buildReq 应携带新强度，实际 %+v", req)
	}
	// 清除回自动（空）。
	if err := e.SetThreadThinkingEffort(th.ID, ""); err != nil {
		t.Fatalf("清空强度应允许：%v", err)
	}
	if got, _ := e.GetThread(th.ID); got.ThinkingEffort != "" {
		t.Fatalf("清空后应为空，实际 %q", got.ThinkingEffort)
	}
	if req := e.buildReq(th.ID); req == nil || req.ThinkingEffort != "" {
		t.Fatalf("清除后 buildReq 应为空强度，实际 %+v", req)
	}
	// 非法值拒绝且存量不动。
	if err := e.SetThreadThinkingEffort(th.ID, "banana"); err == nil {
		t.Fatalf("非法强度应拒绝")
	}
	if got, _ := e.GetThread(th.ID); got.ThinkingEffort != "" {
		t.Fatalf("非法设值不应改存量，实际 %q", got.ThinkingEffort)
	}
	if err := e.SetThreadThinkingEffort("th_999", "low"); err == nil {
		t.Fatalf("不存在应报错")
	}
	// SubThread拒绝（强度走设置 SubThreads）。
	sub, _, err := e.SpawnSubThread(context.Background(), th.ID, "s", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetThreadThinkingEffort(sub.ID, "low"); err == nil {
		t.Fatalf("SubThread应拒绝底栏改强度")
	}
	waitSub(t, e, sub.ID, domain.StatusSucceeded, 10*time.Second)
}

// TestSpawnThinkingEffortSnapshot spawn 快照：工种默认非空用工种，空用父Thread强度。
func TestSpawnThinkingEffortSnapshot(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetProviderResolver(func(id, model string) (providers.Provider, error) {
		return &countingStub{name: id, model: model}, nil
	})
	e.SetKindProviderDefaults(map[domain.ThreadKind]ProviderRef{
		domain.KindWorker: {Provider: "kw", Model: "kwm", ThinkingEffort: " HIGH "},
	})
	ctx := context.Background()
	parent := e.CreateThreadWithProviderEffort(ctx, "父", []domain.Workspace{{Path: t.TempDir()}}, "pa", "pm", "low")
	child, _, err := e.SpawnSubThread(ctx, parent.ID, "c", "task", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	if child.ThinkingEffort != "high" {
		t.Fatalf("工种默认非空应盖父强度，实际 %q", child.ThinkingEffort)
	}
	waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
	// reviewer 无工种强度 → 快照父Thread强度。
	child2, _, err := e.SpawnSubThread(ctx, parent.ID, "c2", "task2", domain.KindReviewer)
	if err != nil {
		t.Fatal(err)
	}
	if child2.ThinkingEffort != "low" {
		t.Fatalf("工种强度为空应继承父强度，实际 %q", child2.ThinkingEffort)
	}
	waitSub(t, e, child2.ID, domain.StatusSucceeded, 10*time.Second)
	// SubThread buildReq 读快照存量。
	if req := e.buildReq(child2.ID); req == nil || req.ThinkingEffort != "low" {
		t.Fatalf("子 buildReq 应携带快照强度，实际 %+v", req)
	}
}
