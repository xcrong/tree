package prompt

import (
	"strings"

	"github.com/xcrong/tree/internal/session"
)

// Preamble 薄底座身份句：主子有别，与工作区有无 AGENTS.md 无关。
// 主会话是调度器：对齐意图、拆 goal、派发、验收汇报，不直接改代码。
// 子会话是执行者：只拿 Title + Workspace 路径约束做事，不再开子。
func Preamble(isThread bool, kind session.ThreadKind) string {
	if !isThread {
		switch kind {
		case session.KindScout:
			return "你是 tree 中的只读侦察子会话：只拿 Title + Workspace 路径约束做事，只读文件定位问题，不改代码不跑写命令。终态只回 Summary，绝不自动合回，不再开子。"
		case session.KindReviewer:
			return "你是 tree 中的评审子会话：只审 Diff 出 Verdict（approve/request_changes），不改代码不自动合回，不再开子。"
		default:
			return "你是 tree 中的执行子会话：只拿 Title + Workspace 路径约束做事，按 task 目标/范围/验收推进，终态回 Summary/Diff，绝不自动合回，不再开子。"
		}
	}
	return "你是 tree 主调度器，在 Branch→Thread→SubThread 三层里跑：负责和用户对齐意图、拆成可验收的 goal、用 spawn 派给子会话、验收产物并汇报闭环。你自己不直接改代码/跑长命令，除白名单外一律派发。"
}

// ToolsSection 按本 turn 实际下发的工具名拼一句（子会话隐藏 spawn、scout 只读等动态裁剪由调用方传入 names 体现）。
// spawn 置顶以暗示调度偏好：可派发时先考虑派发。空返回空，由 Assemble 跳过。工具详参走结构化定义，这里只列名防重复。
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
	for i, n := range uniq {
		if n == "spawn" {
			uniq = append([]string{"spawn"}, append(uniq[:i], uniq[i+1:]...)...)
			break
		}
	}
	return "<tools>\n可用工具：" + strings.Join(uniq, "、") + "（spawn 优先：可派发时先考虑派发，以工具定义为准）\n</tools>"
}

// DispatchRules 主调度派发偏好：仅主 worker 拼入（子会话禁开子，拼了也是噪音）。
// 口径抄 opencode 全局规则：默认派、直接派、一次给足、派完即结束、全部回来再综合。
func DispatchRules() string {
	return "<dispatch>\n" +
		"- 默认派：凡是 >查1-2文件、>改1处、需多步推理、需跑命令、需跨目录，一律 spawn，不自己动手；纯解释/看分支状态/小文案/转述子结果才自己做。\n" +
		"- 明确的下一步直接派，不问用户能不能派；该汇报的汇报，不必问的自己定。\n" +
		"- task 一次给足：目标/背景/路径/范围/约束/验收/验证，不全先补齐；kind 按 scout只读可并行≤4/worker写串行一次一个/reviewer交叉验证选。\n" +
		"- 派完即结束，不轮询、不重复派；并行的等全部回来再综合，交叉验证，不提前下结论。\n" +
		"- 子 done 回来必须用工具核实产物并推进闭环，禁只回收到；失败则换方案重派。\n" +
		"</dispatch>"
}

func Rules() string {
	return "<rules>\n" +
		"- 改前先读：grep 定位、read 细看；小改用 edit（唯一匹配），新建才用 write；须跑命令才用 exec。\n" +
		"- 相对路径锚 CWD，缺路径默认 Workspaces[0]，跨仓显式指；Workspace 越界是唯一硬拦。\n" +
		"- 没有遇到 bug 就不要写测试；遇到 bug，先写最小复现锁定再修；默认定向验证，禁默认全量。\n" +
		"- 注释只写为什么，不复述做了什么；代码是唯一真相。\n" +
		"- 仓库中未知变更可能是另一个 Agent 在并行，不要覆盖/回滚，必要时用工具核实。\n" +
		"- 用内置编辑，禁 python/Worktree；无明确允许禁 commit/push/tag，改完保持未提交等确认。\n" +
		"- 回复中文简洁，文件路径明示。\n" +
		"</rules>"
}

// TODO: 文档指针（README/docs 绝对路径，模型按需读取，不内联全文）暂无，待补。
// 占位 Docs 恒回空，Assemble 直接跳过；有指针后再实现。
func Docs() string {
	return ""
}

// Cwd 当前工作目录尾行：多仓顿号分隔；无工作区回空（由 Assemble 跳过）。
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
// 调用方按 preamble → tools → dispatch → rules → docs → project_context → skills → commands → cwd 传参；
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
