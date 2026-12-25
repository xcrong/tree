package providerctl

import (
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// TestSetDefaultsPersistsMaterializedModel 守 C2：SetDefaults 物化出的模型必须
// 同步落盘到 [defaults].model 并返回，不能落盘旧模型导致重启后用户选择丢失。
func TestSetDefaultsPersistsMaterializedModel(t *testing.T) {
	c := testCtl(t)
	c.defaultProvider, c.defaultModel = "a", "m1"

	out, err := c.SetDefaults(apicontract.DefaultsInfo{Provider: "a", Model: "m2"})
	if err != nil {
		t.Fatalf("SetDefaults 失败: %v", err)
	}
	if out.Model != "m2" || c.defaultModel != "m2" || c.model != "m2" {
		t.Fatalf("应统一为新模型 m2: out=%q defaultModel=%q model=%q", out.Model, c.defaultModel, c.model)
	}
	cfg, err := providers.LoadConfigFileFull(c.cfgPath)
	if err != nil {
		t.Fatalf("落盘回读失败: %v", err)
	}
	if cfg.DefaultProvider != "a" || cfg.DefaultModel != "m2" {
		t.Fatalf("[defaults].model 应落盘 m2，实际 %+v", cfg)
	}
}

type barrierHooks struct {
	onInvalidate func(id string)
}

func (h barrierHooks) InvalidateProviderCache(id string) {
	if h.onInvalidate != nil {
		h.onInvalidate(id)
	}
}
func (h barrierHooks) SetKindProviderDefaults(map[domain.ThreadKind]providers.ProviderRef) {}
func (h barrierHooks) SetLLMJudgeContinue(bool)                                            {}
func (h barrierHooks) SetAutoThinkingEffort(bool)                                          {}
func (h barrierHooks) SetRetryEnabled(bool)                                                {}

// TestDefaultsSwitchActivationSerialized 守锁外 activate 交错：并发 SwitchProvider 与
// SetDefaults 的“落盘 + swap + current/model 写回”必须串行，否则快照与内存/磁盘分叉。
func TestDefaultsSwitchActivationSerialized(t *testing.T) {
	c := testCtl(t)
	c.defaultProvider, c.defaultModel = "a", "m1"
	c.all = append(c.all, providers.CustomProvider{
		ID: "b", Kind: providers.KindChat, BaseURL: "http://y", APIKey: "k",
		Model: "bm1", ModelProfiles: []providers.ModelProfile{{ID: "bm1"}, {ID: "bm2"}},
	})

	var snapMu sync.Mutex
	var swapOrder []string
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstDone := make(chan struct{})
	secondDone := make(chan struct{})
	c.swap = func(p providers.Provider) {
		snapMu.Lock()
		swapOrder = append(swapOrder, p.ModelName())
		snapMu.Unlock()
	}
	c.hooks = barrierHooks{onInvalidate: func(id string) {
		if id == "b" {
			close(firstEntered)
			<-releaseFirst
		}
	}}

	// G1 卡在 swap 之后、current/model 写回之前，给 G2 制造交错窗口；
	// 若激活已串行化，G2 会等 G1 释放后再跑，超时兜底避免测试死锁。
	go func() {
		defer close(firstDone)
		_, _ = c.SwitchProvider("b", "bm2")
	}()
	<-firstEntered
	go func() {
		defer close(secondDone)
		_, _ = c.SetDefaults(apicontract.DefaultsInfo{Provider: "a", Model: "m2"})
	}()
	select {
	case <-secondDone:
	case <-time.After(300 * time.Millisecond):
	}
	close(releaseFirst)
	<-firstDone
	<-secondDone

	cfg, err := providers.LoadConfigFileFull(c.cfgPath)
	if err != nil {
		t.Fatalf("落盘回读失败: %v", err)
	}
	defs := c.GetDefaults()
	snapMu.Lock()
	order := append([]string(nil), swapOrder...)
	snapMu.Unlock()
	if len(order) == 0 || order[len(order)-1] != cfg.DefaultModel {
		t.Fatalf("最后 swap 的快照与磁盘默认分叉: swapOrder=%v disk=%s/%s", order, cfg.DefaultProvider, cfg.DefaultModel)
	}
	if cfg.DefaultProvider != defs.Provider || cfg.DefaultModel != defs.Model {
		t.Fatalf("磁盘与默认分叉: disk=%s/%s defaults=%s/%s", cfg.DefaultProvider, cfg.DefaultModel, defs.Provider, defs.Model)
	}
	for _, p := range c.ListProviders() {
		if p.Current && (p.ID != defs.Provider || p.Model != defs.Model) {
			t.Fatalf("当前供应商与默认分叉: %+v vs %+v (swapOrder=%v)", p, defs, order)
		}
	}
}
