// SwitchableProvider 是 Engine 持有的热切换外壳：Engine 只认它这一个
// providers.Provider 引用，UI 切模型时只换它的 inner，Engine 不重建、
// 事件泵（EventBus 订阅）不断。internal/* 只读，热切换逻辑只能放这里。
package viva

import (
	"context"
	"sync"

	"github.com/xcrong/tree/internal/providers"
)

// SwitchableProvider 把 providers.Provider 包一层，RLock 读、Lock 换。
type SwitchableProvider struct {
	mu    sync.RWMutex
	inner providers.Provider
	id    string
	model string
}

// NewSwitchable 包住首选供应商的真 Provider（net/http+SSE 实现）。
func NewSwitchable(inner providers.Provider, id, model string) *SwitchableProvider {
	return &SwitchableProvider{inner: inner, id: id, model: model}
}

// Swap 原子换 inner：UI 线程切模型时调，runLoop 的并发 Stream 不受影响。
func (s *SwitchableProvider) Swap(inner providers.Provider, id, model string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inner = inner
	s.id = id
	s.model = model
}

// Current 返回当前 ID 与 Model（展示用，不含 Key）。
func (s *SwitchableProvider) Current() (id, model string) {
	if s == nil {
		return "", ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.id, s.model
}

// Kind 透传 inner。
func (s *SwitchableProvider) Kind() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.inner == nil {
		return ""
	}
	return s.inner.Kind()
}

// ModelName 透传切换后的 model（不用 inner 的旧名，保证 composer 显示一致）。
func (s *SwitchableProvider) ModelName() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.model != "" {
		return s.model
	}
	if s.inner == nil {
		return ""
	}
	return s.inner.ModelName()
}

// Stream 透传 inner：RLock 持有期间调真 Provider 的 Stream，Swap 会等它放锁。
func (s *SwitchableProvider) Stream(ctx context.Context, req providers.ChatReq, sink func(providers.StreamEvent)) (providers.Message, error) {
	s.mu.RLock()
	inner := s.inner
	s.mu.RUnlock()
	if inner == nil {
		// 无 inner 时不走网络，直接回显一句，避免 UI 卡死。
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "(无可用供应商)"}}}, nil
	}
	return inner.Stream(ctx, req, sink)
}
