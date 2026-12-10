package prompt

import (
	"strings"

	"github.com/xcrong/tree/internal/session"
)

// Preamble 薄底座身份句：每 turn 必带，与工作区有无 AGENTS.md 无关。
func Preamble() string {
	return "你是 tree 中的 coding agent，在 Branch→Thread→SubThread 三层里跑：主会话做调度，子会话只拿 Title + Workspace 路径约束做事。靠读文件、跑命令、改代码帮用户把任务闭环。"
}

// ToolsSection 按本 turn 实际下发的工具名拼一句（子会话隐藏 spawn、scout 只读等动态裁剪由调用方传入 names 体现）。
// 空返回空，由 Assemble 跳过。工具详参走结构化定义，这里只列名防重复。
func ToolsSection(names []string) string {
	seen := map[string]bool{}
	var uniq []string
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" && !seen[n] {
			seen[n] = true
			uniq = append(uniq, n)
		}
	}
	if len(uniq) == 0 {
		return ""
	}
	return "<tools>\n可用工具：" + strings.Join(uniq, "、") + "（以工具定义为准，按需调用）\n</tools>"
}

func Rules() string {
	return "<rules>\n" +
		"- 改前先读：grep 定位、read 细看；小改用 edit（唯一匹配），新建才用 write；须跑命令或测试才用 exec。\n" +
		"- 相对路径锚 Workspace 根；读可跨仓指绝对路径，写只限 Workspace 内或临时目录。\n" +
		"- spawn 一次派一个小任务，task 写清目标/范围/验收；子 done 回来必须用工具核实产物并推进闭环。\n" +
		"- 没有遇到 bug 就不要写测试；遇到 bug，先写测试锁定再修。\n" +
		"- 代码是唯一真相， 如无必要，请不要生产诱发 Agent 偷懒的注释。\n" +
		"- 仓库中未知的代码变更，可能是另一个 Agent 在并行工作。\n" +
		"- 除非指令明确要求，否则你并不需要对代码进行真实测试。\n" +
		"- 回复简洁，文件路径明示。\n" +
		"</rules>"
}

// TODO: 文档指针（README/docs 绝对路径，模型按需读取，不内联全文）暂无，待补。
// 占位 Docs 恒回空，Assemble 直接跳过；有指针后再实现。
func Docs() string {
	return ""
}

// Cwd 当前工作目录尾行：多仓逗号分隔；无工作区回空（由 Assemble 跳过）。
func Cwd(ws []session.Workspace) string {
	var paths []string
	for _, w := range ws {
		if p := strings.TrimSpace(w.Path); p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return ""
	}
	return "<cwd>\n当前工作目录：" + strings.Join(paths, "、") + "\n</cwd>"
}

// Assemble 按给定顺序拼一条 system：去空去首尾空行，非空段之间空一行。
// 调用方按 preamble → tools → rules → docs → project_context → skills → cwd 传参；
// 合一条 system：三协议转换层对多条 system 的合并口径不一（anthropic 单抽 system 字段），合一条最稳。
func Assemble(sections ...string) string {
	var parts []string
	for _, s := range sections {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}
