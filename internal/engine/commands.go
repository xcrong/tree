package engine

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/prompt"
)

// ListCommands 列该Thread工作区的可用斜杠命令（供 /api 补全与错误提示）。
// 不存在回中文错（404 口径），与 GetThread 同语义。
func (e *Engine) ListCommands(threadID string) ([]prompt.Command, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[threadID]; ok {
		return prompt.ListCommands(t.Workspaces), nil
	}
	if s, ok := e.subThreads[threadID]; ok {
		return prompt.ListCommands(s.Workspaces), nil
	}
	return nil, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
}

// expandSlashInputs 若首个非空 text 块是 /name 则展开成命令全文（args 拼入）。
// 调用方须持有 e.mu；未知命令回 400 中文错（含可用列表），非斜杠原样返回。
func (e *Engine) expandSlashInputs(ws []domain.Workspace, inputs []BlockInput) ([]BlockInput, error) {
	idx := -1
	for i, in := range inputs {
		if in.Kind != "text" {
			continue
		}
		if strings.TrimSpace(in.Text) == "" {
			continue
		}
		idx = i
		break
	}
	if idx < 0 {
		return inputs, nil
	}
	expanded, name, ok, err := prompt.ExpandSlash(ws, inputs[idx].Text)
	if err != nil {
		return nil, err
	}
	if !ok {
		return inputs, nil
	}
	out := append([]BlockInput(nil), inputs...)
	out[idx].Text = expanded
	slog.Info("斜杠命令已展开", "cmd", name, "fromLen", len(inputs[idx].Text), "toLen", len(expanded))
	return out, nil
}
