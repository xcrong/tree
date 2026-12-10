package prompt

import "fmt"

// TitlePrefix 是起名请求的 user 消息前缀：测试桩靠它识别标题请求，
// 与正常对话区分（正常 turn 从不带此前缀）。
const TitlePrefix = "给下面这条用户消息起一个简短中文标题只输出标题本身不超过10个字不要标点不要引号：\n"

// TitleMaxInput 起名输入上限（rune），超长截断后送模型。
const TitleMaxInput = 500

// TitleMaxLen 起名结果上限（rune），超长加 …。
const TitleMaxLen = 10

// TruncRunes 按 rune 截断：超长回前 n 个 + …，短直接回原串。
// deriveTitle 标题截断与 rewriteTitle 共用（30 rune 标题）。
func TruncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// BuildWakeCompleted 拼父唤醒消息（子成功）：全文回抛 Summary（不截断、不塞 Diff）。
// 首行保持“子会话 {id}（{title}）已完成”以兼容前端 parseDoneLabel 与旧断言，
// 后跟 <subThreadResult> 数据块与核实指令（指令在块外，避免与子产物混淆）。
func BuildWakeCompleted(childID, childTitle, summary string) string {
	return fmt.Sprintf("子会话 %s（%s）已完成\n<subThreadResult id=%q status=\"completed\">\n%s\n</subThreadResult>\n子会话已完成你派发的任务，请调用工具核实其产物并推进后续工作，禁止只回复收到。",
		childID, childTitle, childID, summary)
}

// BuildWakeFailed 拼父唤醒消息（子失败）：格式同成功分支，status=failed。
func BuildWakeFailed(childID, childTitle, errText string) string {
	return fmt.Sprintf("子会话 %s（%s）已失败\n<subThreadResult id=%q status=\"failed\">\n%s\n</subThreadResult>\n子会话任务失败，请查看错误并决定重试或换方案推进后续工作，禁止只回复收到。",
		childID, childTitle, childID, errText)
}
