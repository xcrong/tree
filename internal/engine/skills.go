package engine

import (
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/session"
)

// 薄封装：skills 清单与 system 组装的真实实现已收拢到 internal/prompt，
// 此处保留同名常量与函数供旧测试与 buildReq 过渡，行为与 prompt 一致。
const (
	maxSkillManifestBytes = prompt.MaxSkillManifestBytes
	maxSkillsPerWorkspace = prompt.MaxSkillsPerWorkspace
)

func parseSkillFrontmatter(data []byte) (name, description string) {
	return prompt.ParseSkillFrontmatter(data)
}

func loadSkills(ws []session.Workspace) string {
	return prompt.LoadSkills(ws)
}

func combineSystemPrompt(instructions, skills string) string {
	return prompt.CombineSystemPrompt(instructions, skills)
}
