package domain

// 测试专用校验入口（生产零引用：创建路径硬编码 KindWorker、加载路径不校验，
// 唯一生产调用点 ValidateSubThread 保留在 tree.go）。同包测试照旧调用。

import "fmt"

// ValidateThread checks the Thread: Kind must be worker/explorer/reviewer.
// Only Kind is checked, not Status: archived is a seal state and does not change validation semantics.
func (t *Thread) ValidateThread() error {
	if t.Kind == "" {
		return fmt.Errorf("Thread Kind must not be empty")
	}
	if !ValidThreadKind(t.Kind) {
		return fmt.Errorf("Invalid Thread Kind: %q", string(t.Kind))
	}
	return nil
}
