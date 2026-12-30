package engine

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/textutil"
)

// 实验性 LLM 二判：冒号快车道覆盖不了的非冒号偷懒收尾（如“再确认……。”说完就停），
// 用本 turn 同款 provider/model（Thread即主 agent）对最后一条 assistant 做一次终止判定。
// 默认关闭（[defaults].llm_judge_continue，设置页通用可开）：每轮收尾都多一次模型调用，
// 不打开的既有确定性续跑（冒号/截断/空正文/未知工具）不受影响。
// Fail-open：判官失败/超时/空回一律按完工放行，不堵正常收尾；是否续跑仍受同 turn 连续上限约束。
const (
	judgeTimeout  = 20 * time.Second
	judgeMaxRunes = 2000
	judgeMaxMsgs  = 8
)

// SetLLMJudgeContinue 热开关 LLM 二判续跑（providerctl 落盘 [defaults].llm_judge_continue 后经 hooks 调用）。
// 新 turn 生效：在跑的 turn 每次收尾重新读该标志。
func (e *Engine) SetLLMJudgeContinue(on bool) {
	e.llmJudge.Store(on)
}

// judgeUnfinished 判最后一条无工具调用的 assistant 是否烂尾：true=续跑，false=放行。
// 空正文直接放行（省一次调用）；prov 为空直接放行（runLoop 已提前 return，此处双保险）。
// 判官只做 DONE/CONTINUE 二分类，不需要思考：显式 off 关闭思考，避免空强度回落
// 到档案 ThinkingOptions[0]（如 muse-ember 首档 minimal，或某些模型首档 xhigh/max
// 导致判官白白烧高档思考费，且网关日志里出现与主 turn 不一致的 minimal 干扰排查）。
func (e *Engine) judgeUnfinished(ctx context.Context, prov providers.Provider, model, threadID, lastText string) bool {
	if prov == nil {
		return false
	}
	trimmed := strings.TrimSpace(lastText)
	if trimmed == "" {
		return false
	}
	recent := e.recentTranscript(threadID, judgeMaxMsgs, judgeMaxRunes)
	jctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), judgeTimeout)
	defer cancel()
	msg, err := prov.Stream(jctx, providers.ChatReq{
		Model:          model,
		Messages:       []providers.Message{{Role: "user", Blocks: []providers.Block{{Kind: "text", Text: buildJudgePrompt(recent, lastText)}}}},
		ThinkingEffort: "off",
		ThreadID:       threadID,
		SessionID:      e.sessionID(threadID),
	}, nil)
	if err != nil {
		slog.Warn("LLM二判失败按完工放行", "thread", threadID, "err", logging.ErrText(err, 200))
		return false
	}
	verdict, raw := parseJudgeVerdict(msg.Text())
	slog.Info("LLM二判结果", "thread", threadID, "continue", verdict, "verdict", raw)
	return verdict
}

// recentTranscript 取最近若干条 user/assistant 正文拼证据（tool 结果体量大不带，只看人话），
// 超长按 rune 截尾保留最近；调用方无需持锁。
func (e *Engine) recentTranscript(threadID string, maxMsgs, maxRunes int) string {
	e.mu.Lock()
	if !e.ensureMsgsLocked(threadID) {
		e.warnConvLoadFailureLocked(threadID, "读二判证据")
	}
	var msgs []domain.Message
	if t, ok := e.threads[threadID]; ok {
		msgs = append([]domain.Message(nil), t.Messages...)
	} else if s, ok := e.subThreads[threadID]; ok {
		msgs = append([]domain.Message(nil), s.Messages...)
	}
	e.mu.Unlock()
	if len(msgs) > maxMsgs {
		msgs = msgs[len(msgs)-maxMsgs:]
	}
	var sb strings.Builder
	for _, m := range msgs {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		var parts []string
		for _, b := range m.Blocks {
			switch b.Kind {
			case "text", "dispatch", "done":
				if t := strings.TrimSpace(b.Text); t != "" {
					parts = append(parts, t)
				}
			}
		}
		if len(parts) == 0 {
			continue
		}
		role := "user"
		if m.Role == "assistant" {
			role = "assistant"
		}
		sb.WriteString("[" + role + "] " + strings.Join(parts, "\n") + "\n")
	}
	out := strings.TrimSpace(sb.String())
	return textutil.TailRunes(out, maxRunes)
}

// buildJudgePrompt 组二判 prompt：英文指令（与仓内 system 同口径）+ 最近 history + 待判末句，
// 首行只回 CONTINUE/DONE 便于硬解析。v2：显式等待态（等SubThread done、前提未到）判 DONE，
// 悬置时偏 DONE（子回 done 会自动唤醒父起新 turn，误放行可恢复，误续跑只会空转）。
// v3：陈述式任务项 + 本轮零工具调用即未完工（th_137“长手写 margin…”误判 DONE 样本），
// 用 history 里“说话→干活”模式作证；等待态规则不变。
func buildJudgePrompt(recent, last string) string {
	return "You are a loop-termination judge for the tree agent. The agent just finished a turn WITHOUT calling any tools.\n" +
		"Reply CONTINUE if EITHER:\n" +
		"(a) the last reply promises, previews, or implies further verification, investigation, or follow-up work that can and should be done RIGHT NOW with tools in this turn, but was NOT performed (e.g. says it will verify/confirm/check something next);\n" +
		"(b) the last reply states a concrete task, fix, or next step - even as a plain statement without promise words (e.g. '统一 X 与 Y', '替换 Z') - with no evidence it was performed. NOTE: this reply made ZERO tool calls this turn, so a task-style statement means the work was announced but NOT executed. Use the history as evidence: if similar steps previously each required tool calls, the same applies here.\n" +
		"Reply DONE if ANY of these holds:\n" +
		"- the described work is complete, or the reply is a genuine final summary/report with no pending follow-up;\n" +
		"- the reply explicitly defers action until an external event (e.g. waiting for a SubThread's done message, or waiting for the user) with nothing actionable left in this turn (waiting state);\n" +
		"- the reply only announces a future plan whose precondition has not arrived yet.\n" +
		"When in doubt between a waiting state and unfinished work, prefer DONE: the agent will be woken with a new turn when the SubThread returns, so a missed continuation recovers by itself, while a wrong continuation only burns tokens.\n" +
		"Recent history (oldest first, may be truncated):\n<recent>\n" + strings.TrimSpace(recent) + "\n</recent>\n" +
		"Last reply under judgment:\n<last>\n" + strings.TrimSpace(last) + "\n</last>\n" +
		"Output exactly one word on the first line: CONTINUE or DONE."
}

// parseJudgeVerdict 硬解析二判首行：精确命中优先，混写时按关键词兜底（CONTINUE 需同时排除 DONE）；
// 空回按完工放行。返回 (是否续跑, 首行原文供日志)。
func parseJudgeVerdict(s string) (bool, string) {
	t := strings.TrimSpace(s)
	if t == "" {
		return false, ""
	}
	first := t
	if i := strings.Index(first, "\n"); i >= 0 {
		first = first[:i]
	}
	first = strings.TrimSpace(first)
	switch up := strings.ToUpper(first); up {
	case "CONTINUE":
		return true, first
	case "DONE":
		return false, first
	default:
		if strings.Contains(up, "CONTINUE") && !strings.Contains(up, "DONE") {
			return true, first
		}
		return false, first
	}
}
