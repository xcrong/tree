package engine

import (
	"testing"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// TestResolveBindingGlobalDefaultProvider 覆盖全局默认供应商层：
// 分支 > kind > 全局默认 ID > 快照；全局非法/已清除回落快照（POST current 路径）。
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
	e.SetKindProviderDefaults(map[session.SessionKind]ProviderRef{session.KindWorker: {ProviderID: "b"}})
	e.SetDefaultProviderID("g")

	// 无分支/kind 绑定（scout 无 kind 默认）走全局默认层，压过快照。
	p, _ := e.resolveBinding(session.Branch{ID: "x", Kind: session.KindScout})
	if p != provG {
		t.Fatalf("全局默认应压过快照，实际 %v", p)
	}
	// 分支显式仍赢全局。
	p, _ = e.resolveBinding(session.Branch{ID: "x", Kind: session.KindScout, ProviderID: "a"})
	if p != provA {
		t.Fatalf("分支显式应压过全局默认，实际 %v", p)
	}
	// kind 默认仍赢全局。
	p, _ = e.resolveBinding(session.Branch{ID: "x", Kind: session.KindWorker})
	if p != provB {
		t.Fatalf("kind 默认应压过全局默认，实际 %v", p)
	}
	// 全局 ID 非法回落快照，不阻断。
	e.SetDefaultProviderID("nope")
	p, _ = e.resolveBinding(session.Branch{ID: "x", Kind: session.KindScout})
	if p != snapshot {
		t.Fatalf("全局非法应回落快照，实际 %v", p)
	}
	// 清除全局层（POST current 切换时）回落快照，保运行时切换语义。
	e.SetDefaultProviderID("")
	p, _ = e.resolveBinding(session.Branch{ID: "x", Kind: session.KindScout})
	if p != snapshot {
		t.Fatalf("清除全局层应回落快照，实际 %v", p)
	}
}

// TestInvalidateProviderCacheUpdateDeleteSwitch 覆盖按 ID 失效语义：
// Update 改实现后绑定分支立即用新对象（旧缓存不遮蔽）；Delete 后该 ID 不可再解析
// （providerByID 报错、resolveBinding 回落快照）；无关 ID 缓存不受影响。
// Switch 口径（见 InvalidateProviderCache 注释）：清缓存后绑定分支 Model 空时回落
// 配置钉死模型，不保留运行时 model 覆盖；覆盖只对无绑定回落快照的分支生效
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
	pb, _ := e.resolveBinding(session.Branch{ID: "x", Kind: session.KindScout, ProviderID: "a"})
	if pb.ModelName() != "v2" {
		t.Fatalf("绑定分支应立即用新实现：%v", pb.ModelName())
	}

	// Delete：删 backing + 失效后该 ID 不可再解析，回落快照。
	delete(backing, "a")
	e.InvalidateProviderCache("a")
	if _, err := e.providerByID("a"); err == nil {
		t.Fatalf("删掉的 ID 应不可再解析")
	}
	pDel, _ := e.resolveBinding(session.Branch{ID: "x", Kind: session.KindScout, ProviderID: "a"})
	if pDel != snapshot {
		t.Fatalf("删掉的 ID 应回落快照，实际 %v", pDel)
	}

	// Switch：运行时覆盖 run-m 只换快照，b 配置仍是 cfg-m。
	runtime := &countingStub{name: "b-runtime", model: "run-m"}
	e.SetProvider(runtime)
	e.SetDefaultProviderID("")
	e.InvalidateProviderCache("b")
	bound, boundModel := e.resolveBinding(session.Branch{ID: "x", Kind: session.KindScout, ProviderID: "b"})
	if bound.ModelName() != "cfg-m" {
		t.Fatalf("绑定分支应回落配置钉死模型 cfg-m，实际 %v", bound.ModelName())
	}
	if boundModel != "" {
		t.Fatalf("绑定分支 Model 空时不应保留运行时覆盖，实际 %q", boundModel)
	}
	unbound, _ := e.resolveBinding(session.Branch{ID: "y", Kind: session.KindScout})
	if unbound != runtime {
		t.Fatalf("无绑定分支应走运行时快照，实际 %v", unbound)
	}
}
