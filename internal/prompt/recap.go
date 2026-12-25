// Package prompt 的 recap 部分：轮末小结的模型侧 meta-prompt 与输入/输出上限。
// 约定仿 TitlePrefix：测试桩靠 RecapPrefix 识别小结请求，正常对话与标题请求都不带它。
package prompt

// RecapPrefix 是小结请求的英文 meta-prompt 前缀（模型侧指令恒英文，小结正文与用户请求同语言）。
// 要求 1–2 句平白语言、先给结果结论、不写根因叙事与次要步骤、无 markdown/代码块/列表/标签，
// 只输出小结正文。小结不进入后续模型上下文，仅展示用。
const RecapPrefix = "Summarize what was accomplished in this agent turn in 1-2 plain sentences, in the same language as the user's request (do not translate). Lead with the outcome, skip root-cause narration and minor steps. Output only the recap text: no markdown, no code blocks, no lists, no labels or quotes.\n\n"

// RecapMaxInput 是小结 transcript 的输入上限（rune）；超出时保留头部用户请求与尾部最终回答，砍中间。
const RecapMaxInput = 4000

// RecapMaxLen 是小结正文的输出上限（rune）；仅作兜底截断。
const RecapMaxLen = 200
