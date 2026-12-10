package engine

import (
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/session"
)

// maxInstructionsBytes 薄封装：真实实现已收拢到 internal/prompt，
// 此处保留同名常量与函数供旧测试与 buildReq 过渡，行为与 prompt 一致。
const maxInstructionsBytes = prompt.MaxInstructionsBytes

func loadInstructions(ws []session.Workspace) string {
	return prompt.LoadInstructions(ws)
}

func truncateRunes(s string, maxBytes int) string {
	return prompt.TruncateRunes(s, maxBytes)
}
