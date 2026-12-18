package engine

// 测试专用便利入口（生产零引用，已从生产代码移出，防死代码再长）：
// 生产分别走 CreateThreadWithProviderEffort / PromptBlocks / SetThreadProviderWithEffort。
// 同包测试照旧调用；跨包需要请显式用生产入口，不在此处加导出。

import (
	"context"
	"fmt"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// CreateThread 建 Thread（title 空回退 DefaultThreadTitle），并显式绑定当前快照供应商。
//
// 生产里 Thread 只认显式绑定（空绑定 = 未配置，runLoop 的 prov==nil 分支直接判该 turn 失败），
// 而测试引擎用 New(stub, ...) 把供应商塞进快照、并不起 resolver；这里把快照挂到
// testProviderID 下并按需注入最小 resolver（见 ensureTestSnapshotBinding）。
func (e *Engine) CreateThread(ctx context.Context, title string, ws []domain.Workspace) domain.Thread {
	e.ensureTestSnapshotBinding()
	return e.CreateThreadWithProviderEffort(ctx, title, ws, testProviderID, "", "")
}

// testProviderID 是测试专用显式绑定 ID（见 ensureTestSnapshotBinding）；它会随 meta.json 落盘，
// 所以重载后的 Engine（如续跑用例）也要先调一次 ensureTestSnapshotBinding。
const testProviderID = "test-snapshot"

// ensureTestSnapshotBinding 给未注入 resolver 的测试 Engine 装上「testProviderID → 当前快照供应商」。
// 已注入真 resolver 的用例保持原样（测试自己的供应商表说了算）。
func (e *Engine) ensureTestSnapshotBinding() {
	e.bindingMu.Lock()
	injected := e.resolver != nil
	e.bindingMu.Unlock()
	if injected {
		return
	}
	e.SetProviderResolver(func(id, _ string) (providers.Provider, error) {
		if id == testProviderID {
			if p := e.getProvider(); p != nil {
				return p, nil
			}
		}
		return nil, fmt.Errorf("测试 Engine 只解析 %s", id)
	})
}

// CreateThreadWithProvider 同 CreateThread 并带显式供应商/模型绑定。
func (e *Engine) CreateThreadWithProvider(ctx context.Context, title string, ws []domain.Workspace, providerID, model string) domain.Thread {
	return e.CreateThreadWithProviderEffort(ctx, title, ws, providerID, model, "")
}

// Prompt 单 text 块最小情形：等价于 PromptBlocks(ctx, threadID, [{Kind:"text", Text:text}])。
func (e *Engine) Prompt(ctx context.Context, threadID, text string) (string, error) {
	return e.PromptBlocks(ctx, threadID, []BlockInput{{Kind: "text", Text: text}})
}

// SetThreadProvider 等价于 SetThreadProviderWithEffort(..., effort=nil)。
func (e *Engine) SetThreadProvider(threadID, providerID, model string) error {
	return e.SetThreadProviderWithEffort(threadID, providerID, model, nil)
}

// SetThreadThinkingEffort 只改 Thread 思考强度：SubThread 拒绝，强度走设置 SubThreads 工种默认。
// effort 先规范化再校验白名单；合法（空=清除回自动）写入 Thread 存量并落盘。
func (e *Engine) SetThreadThinkingEffort(threadID, effort string) error {
	norm, verr := domain.ValidateEffort(effort)
	if verr != nil {
		return verr
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[threadID]; ok {
		t.ThinkingEffort = norm
		e.saveThreadLocked(t)
		return nil
	}
	if _, ok := e.subThreads[threadID]; ok {
		return fmt.Errorf("SubThread 思考强度请在设置 SubThreads 配")
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}
