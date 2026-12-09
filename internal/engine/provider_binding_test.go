package engine

import (
	"context"
	"testing"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// TestSetThreadProvider 只改主显式：provider 空 + model 非空拒绝；子拒绝；全空允许（老空主迁移态）。
func TestSetThreadProvider(t *testing.T) {
	snapshot := &countingStub{name: "snapshot", model: "s"}
	e := New(snapshot, transport.NewEventBus(), tools.NewRegistry())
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
		t.Fatalf("全空清空应允许（迁移态）：%v", err)
	}
	if err := e.SetThreadProvider("th_999", "a", "m"); err == nil {
		t.Fatalf("不存在应报错")
	}
	// 子拒绝。
	sub, _, err := e.SpawnSubThread(context.Background(), th.ID, "s", "做点事", session.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetThreadProvider(sub.ID, "a", "m"); err == nil {
		t.Fatalf("子应拒绝底栏改")
	}
}

// TestResolveBindingGlobalDefaultProvider 覆盖新语义：
// 主会话只有显式；子会话只有一个来源（工种值，空则父主）。
func TestResolveBindingGlobalDefaultProvider(t *testing.T) {
	snapshot := &countingStub{name: "snapshot", model: "s"}
	e := New(snapshot, transport.NewEventBus(), tools.NewRegistry())
	provA := &countingStub{name: "a", model: "a"}
	provB := &countingStub{name: "b", model: "b"}
	provG := &countingStub{name: "g", model: "g"}
	e.SetProviderResolver(func(id string) (providers.Provider, error) {
		switch id {
		case "a":
			return provA, nil
		case "b":
			return provB, nil
		case "g":
			return provG, nil
		default:
			return nil, errTest("未知供应商 " + id)
		}
	})
	e.SetKindProviderDefaults(map[session.ThreadKind]ProviderRef{session.KindWorker: {ProviderID: "b"}})
	e.SetDefaultProviderID("g")

	// 主会话空绑定直接走快照，不看工种/全局。
	p, _ := e.resolveBinding(session.Thread{ID: "x", Kind: session.KindScout})
	if p != snapshot {
		t.Fatalf("主会话空绑定应走快照，实际 %v", p)
	}
	// 主会话显式仍赢。
	p, _ = e.resolveBinding(session.Thread{ID: "x", Kind: session.KindScout, ProviderID: "a"})
	if p != provA {
		t.Fatalf("会话显式应赢，实际 %v", p)
	}
	// 主会话忽略工种默认（Worker 也不看 b）。
	p, _ = e.resolveBinding(session.Thread{ID: "x", Kind: session.KindWorker})
	if p != snapshot {
		t.Fatalf("主会话应忽略工种默认走快照，实际 %v", p)
	}
	// 子会话单来源：工种值；空工种则回落父主模型（此处无父，回落快照），忽略全局。
	ps, _ := e.resolveSubBinding(session.SubThread{ID: "s", ParentThreadID: "x", Kind: session.KindScout})
	if ps != snapshot {
		t.Fatalf("子会话空工种无父应回落快照（忽略全局），实际 %v", ps)
	}
	// 子会话工种默认仍有效。
	ps, _ = e.resolveSubBinding(session.SubThread{ID: "s", ParentThreadID: "x", Kind: session.KindWorker})
	if ps != provB {
		t.Fatalf("子会话工种应有效，实际 %v", ps)
	}
	// 全局改动不影响子（单来源忽略全局）。
	e.SetDefaultProviderID("nope")
	ps, _ = e.resolveSubBinding(session.SubThread{ID: "s", ParentThreadID: "x", Kind: session.KindWorker})
	if ps != provB {
		t.Fatalf("子会话应仍走工种不受全局影响，实际 %v", ps)
	}
	e.SetDefaultProviderID("")
	ps, _ = e.resolveSubBinding(session.SubThread{ID: "s", ParentThreadID: "x", Kind: session.KindWorker})
	if ps != provB {
		t.Fatalf("子会话应仍走工种，实际 %v", ps)
	}
}

// TestInvalidateProviderCacheUpdateDeleteSwitch 覆盖按 ID 失效语义：
// Update 改实现后绑定会话立即用新对象（旧缓存不遮蔽）；Delete 后该 ID 不可再解析
// （providerByID 报错、resolveBinding 回落快照）；无关 ID 缓存不受影响。
// Switch 口径（见 InvalidateProviderCache 注释）：清缓存后绑定会话 Model 空时回落
// 配置钉死模型，不保留运行时 model 覆盖；覆盖只对无绑定回落快照的会话生效
// （经 effectiveModel 取快照内置模型）。
func TestInvalidateProviderCacheUpdateDeleteSwitch(t *testing.T) {
	snapshot := &countingStub{name: "snapshot", model: "s"}
	e := New(snapshot, transport.NewEventBus(), tools.NewRegistry())
	backing := map[string]*countingStub{
		"a": {name: "a", model: "v1"},
		"b": {name: "b", model: "cfg-m"},
	}
	builds := map[string]int{}
	e.SetProviderResolver(func(id string) (providers.Provider, error) {
		builds[id]++
		if p, ok := backing[id]; ok {
			return p, nil
		}
		return nil, errTest("未知供应商 " + id)
	})

	// 预热缓存：a/b 各构建一次。
	p1, err := e.providerByID("a")
	if err != nil || p1.ModelName() != "v1" {
		t.Fatalf("预热 a 失败：%v %v", p1, err)
	}
	if _, err := e.providerByID("b"); err != nil {
		t.Fatal(err)
	}
	if builds["a"] != 1 || builds["b"] != 1 {
		t.Fatalf("预热应各构建一次：%v", builds)
	}

	// Update：换 backing 但不清缓存仍走旧对象，证明缓存遮蔽存在。
	backing["a"] = &countingStub{name: "a", model: "v2"}
	pStale, err := e.providerByID("a")
	if err != nil || pStale.ModelName() != "v1" {
		t.Fatalf("不清缓存应仍走旧对象：%v %v", pStale, err)
	}
	// 按 ID 失效后立即用新实现，且无关 ID 不重建。
	e.InvalidateProviderCache("a")
	p2, err := e.providerByID("a")
	if err != nil || p2.ModelName() != "v2" {
		t.Fatalf("失效后应走新实现：%v %v", p2, err)
	}
	if builds["a"] != 2 || builds["b"] != 1 {
		t.Fatalf("应只重建 a：%v", builds)
	}
	pb, _ := e.resolveBinding(session.Thread{ID: "x", Kind: session.KindScout, ProviderID: "a"})
	if pb.ModelName() != "v2" {
		t.Fatalf("绑定会话应立即用新实现：%v", pb.ModelName())
	}

	// Delete：删 backing + 失效后该 ID 不可再解析，回落快照。
	delete(backing, "a")
	e.InvalidateProviderCache("a")
	if _, err := e.providerByID("a"); err == nil {
		t.Fatalf("删掉的 ID 应不可再解析")
	}
	pDel, _ := e.resolveBinding(session.Thread{ID: "x", Kind: session.KindScout, ProviderID: "a"})
	if pDel != snapshot {
		t.Fatalf("删掉的 ID 应回落快照，实际 %v", pDel)
	}

	// Switch：运行时覆盖 run-m 只换快照，b 配置仍是 cfg-m。
	runtime := &countingStub{name: "b-runtime", model: "run-m"}
	e.SetProvider(runtime)
	e.SetDefaultProviderID("")
	e.InvalidateProviderCache("b")
	bound, boundModel := e.resolveBinding(session.Thread{ID: "x", Kind: session.KindScout, ProviderID: "b"})
	if bound.ModelName() != "cfg-m" {
		t.Fatalf("绑定会话应回落配置钉死模型 cfg-m，实际 %v", bound.ModelName())
	}
	if boundModel != "" {
		t.Fatalf("绑定会话 Model 空时不应保留运行时覆盖，实际 %q", boundModel)
	}
	unbound, _ := e.resolveBinding(session.Thread{ID: "y", Kind: session.KindScout})
	if unbound != runtime {
		t.Fatalf("无绑定会话应走运行时快照，实际 %v", unbound)
	}
}
