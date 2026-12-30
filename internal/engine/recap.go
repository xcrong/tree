// 轮末小结（recap）：turn 成功收尾后异步调本 turn 同款模型，用 1–2 句平白语言总结本轮工作。
// 小结只落 Thread/SubThread 元数据并经 SSE 推送展示，绝不拼进 buildReq/modelMsgs；
// 任何失败/空回复一律静默 warn，不阻塞 completed、不改其它状态。
package engine

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/providers"
)

const recapTimeout = 20 * time.Second

// 剥行首标签的大小写不敏感清单（模型偶尔自作主张加 "Recap:" / "小结：" 之类前缀）。
var recapLabels = []string{"recap:", "summary:", "recap：", "summary：", "小结:", "小结：", "总结:", "总结："}

// startRecap 在 thread.completed/wakeParent 之后调用：e.mu 下快照本 turn 的消息切片
// [turnBaseMsgs, curLen)，校验末条为 assistant，再起异步 goroutine；不阻塞主循环。
func (e *Engine) startRecap(ctx context.Context, threadID string, prov providers.Provider, model string, turnBaseMsgs, curLen int) {
	if prov == nil || curLen <= turnBaseMsgs {
		return
	}
	e.mu.Lock()
	if !e.ensureMsgsLocked(threadID) {
		e.warnConvLoadFailureLocked(threadID, "轮末小结")
		e.mu.Unlock()
		return
	}
	var msgs []domain.Message
	var ok bool
	if t, found := e.threads[threadID]; found {
		if turnBaseMsgs >= 0 && curLen <= len(t.Messages) {
			msgs = append([]domain.Message(nil), t.Messages[recapStartIndex(t.Messages, turnBaseMsgs):curLen]...)
			ok = true
		}
	} else if s, found := e.subThreads[threadID]; found {
		if turnBaseMsgs >= 0 && curLen <= len(s.Messages) {
			msgs = append([]domain.Message(nil), s.Messages[recapStartIndex(s.Messages, turnBaseMsgs):curLen]...)
			ok = true
		}
	}
	e.mu.Unlock()
	if !ok || len(msgs) == 0 || msgs[len(msgs)-1].Role != "assistant" {
		return
	}
	// 下标恒取本轮末条 assistant 的全局下标（与快照起点无关）：前端按它把小结贴回该段。
	index := curLen - 1
	go e.generateRecap(ctx, threadID, prov, model, index, msgs)
}

// recapStartIndex 把快照起点前移到本轮触发消息：setup() 取 turnBaseMsgs 时，
// 本轮的 user 消息（prompt 追加或 WakeQueue 的 done 块）已在 runLoop 起手前落盘，
// 直接从 turnBaseMsgs 切片会把本轮请求排除在外（小结看不到用户在问什么）。
// 向前纳入最近一段连续 user 消息；找不到（异常/旧数据）则退回 turnBaseMsgs。
func recapStartIndex(msgs []domain.Message, turnBaseMsgs int) int {
	if turnBaseMsgs > len(msgs) {
		turnBaseMsgs = len(msgs)
	}
	if turnBaseMsgs < 0 {
		return 0
	}
	i := turnBaseMsgs - 1
	for i >= 0 && msgs[i].Role == "user" && !isCompactOnly(msgs[i]) {
		i--
	}
	if i < turnBaseMsgs-1 {
		return i + 1
	}
	return turnBaseMsgs
}

// buildRecapTranscript 把本 turn 消息压成紧凑 transcript（纯函数，便于自测）：
// user text/dispatch/done/引用评论、assistant 文本、toolcall 名称+截断参数、toolresult 截断；
// 跳过 reasoning/compact/image 等展示或续链块。超输入上限时保头部用户请求与尾部最终回答，砍中间。
func buildRecapTranscript(msgs []domain.Message) string {
	var lines []string
	for _, m := range msgs {
		switch m.Role {
		case "user":
			for _, b := range m.Blocks {
				switch b.Kind {
				case "text", "dispatch", "done":
					// done 是子回报（WakeQueue 回调 turn）/后台命令终态（steer 落盘）的用户消息，
					// 原文含完整回报与日志路径，截断后再喂。
					text := b.Text
					if b.Quote != nil {
						text = b.Quote.Comment
					}
					text = strings.Join(strings.Fields(text), " ")
					if b.Kind == "done" {
						text = truncRunes(text, 300)
					}
					if text != "" {
						lines = append(lines, "user: "+text)
					}
				}
			}
		case "assistant":
			for _, b := range m.Blocks {
				switch b.Kind {
				case "text":
					if text := strings.Join(strings.Fields(b.Text), " "); text != "" {
						lines = append(lines, "assistant: "+text)
					}
				case "toolcall":
					name := strings.TrimSpace(b.Name)
					args := strings.Join(strings.Fields(b.Args), " ")
					lines = append(lines, "tool call: "+name+" "+truncRunes(args, 160))
				}
			}
		case "tool":
			for _, b := range m.Blocks {
				if b.Kind == "toolresult" {
					text := strings.Join(strings.Fields(b.Text), " ")
					lines = append(lines, "tool result: "+truncRunes(text, 200))
				}
			}
		}
	}
	return cutRecapTranscript(strings.Join(lines, "\n"))
}

// cutRecapTranscript 按 rune 保头尾砍中间：头部放用户请求（1/3 预算），尾部放最终回答（余下预算）。
func cutRecapTranscript(s string) string {
	runes := []rune(s)
	if len(runes) <= prompt.RecapMaxInput {
		return s
	}
	headBudget := prompt.RecapMaxInput / 3
	tailBudget := prompt.RecapMaxInput - headBudget - 1 // 中间的 "…"
	head := strings.TrimRight(string(runes[:headBudget]), "\n")
	tail := strings.TrimLeft(string(runes[len(runes)-tailBudget:]), "\n")
	return head + "\n…\n" + tail
}

// cleanRecapText 后处理：trim、去包裹 markdown（代码块/**/反引号）、剥行首标签、
// 空白折单行、空则返回、截断 RecapMaxLen。
func cleanRecapText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "```") {
		if _, rest, ok := strings.Cut(s, "\n"); ok {
			if i := strings.LastIndex(rest, "```"); i >= 0 {
				rest = rest[:i]
			}
			s = strings.TrimSpace(rest)
		}
	}
	s = strings.TrimLeft(s, "`*_")
	lower := strings.ToLower(s)
	for _, label := range recapLabels {
		if strings.HasPrefix(lower, label) {
			s = strings.TrimSpace(s[len(label):])
			break
		}
	}
	s = strings.Trim(s, " \t`*_")
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	return truncRunes(s, prompt.RecapMaxLen)
}

// generateRecap 调本 turn 同款 provider/model 生成小结；失败或空一律只 warn 返回。
// ctx 用 WithoutCancel 脱离已收尾 turn 的取消，20s 超时兜底；不记 usage、不改模型请求。
func (e *Engine) generateRecap(ctx context.Context, threadID string, prov providers.Provider, model string, index int, msgs []domain.Message) {
	transcript := buildRecapTranscript(msgs)
	if strings.TrimSpace(transcript) == "" {
		return
	}
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recapTimeout)
	defer cancel()
	resp, err := prov.Stream(tctx, providers.ChatReq{
		Model: model,
		Messages: []providers.Message{{
			Role:   "user",
			Blocks: []providers.Block{{Kind: "text", Text: prompt.RecapPrefix + transcript}},
		}},
		ThinkingEffort: "off",
		ThreadID:       threadID,
		SessionID:      e.sessionID(threadID),
	}, nil)
	if err != nil {
		slog.Warn("LLM 轮末小结失败", "thread", threadID, "err", logging.ErrText(err, 200))
		return
	}
	text := cleanRecapText(resp.Text())
	if text == "" {
		return
	}
	e.storeRecap(threadID, index, text)
}

// storeRecap 落库并发布 thread.recap_updated：与现有 bumpRevLocked+save 范式一致，
// 先改内存/落盘状态库再发带 Rev/BaseRev 的持久事件；同键同值跳过，归档/已删静默返回。
func (e *Engine) storeRecap(threadID string, index int, text string) {
	if text == "" {
		return
	}
	e.mu.Lock()
	h, ok := e.convLocked(threadID)
	if !ok || *h.status == domain.StatusArchived {
		if !ok {
			e.warnConvLoadFailureLocked(threadID, "落盘轮末小结")
		}
		e.mu.Unlock()
		return
	}
	recaps := *h.recaps
	if recaps[index] == text {
		e.mu.Unlock()
		return
	}
	if recaps == nil {
		recaps = make(map[int]string)
	}
	recaps[index] = text
	*h.recaps = recaps
	baseRev, rev := e.bumpRevLocked(threadID)
	h.save()
	parentID, branchID := h.parentID, h.branchID
	e.mu.Unlock()
	e.bus.Publish(events.Event{
		Type: events.EventThreadRecapUpdated, ThreadID: threadID,
		ParentThreadID: parentID, BranchID: branchID,
		Rev: rev, BaseRev: baseRev,
		Payload: events.RecapPayload{Index: index, Text: text},
	})
}
