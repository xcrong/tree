package engine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// SetAutoThinkingEffort 热开关每 turn 自动判定思考强度（providerctl 落盘 [defaults].auto_thinking_effort 后经 hooks 调用）。
// 新 turn 生效：turnState.setup 读该标志，在跑 turn 沿用本 turn 已判定的覆盖。
func (e *Engine) SetAutoThinkingEffort(on bool) {
	e.autoThinkingEffort.Store(on)
}

// decideEffort 在 turn 起手判一次思考强度，结果存 s.effortOverride 供本 turn 全部迭代复用。
// 判官只吃最后一条 user 侧文本与候选档位；失败/超时/空回/输出不命中候选集一律 fail-open，
// 保持无覆盖时的自然解析口径。全程不持 e.mu（threadLock 可持，与主流一致）。
func (s *turnState) decideEffort(orig string) {
	e, threadID := s.e, s.threadID
	if !e.autoThinkingEffort.Load() || s.prov == nil {
		return
	}
	start := time.Now()
	lastUser := e.lastUserText(threadID)
	judgeProv, judgeModel := e.effortJudgeBinding(s.prov, s.model)
	candidates := effortCandidates(s.prov, s.model)
	var chosen, reason string
	var err error
	switch {
	case lastUser == "":
		err = fmt.Errorf("无 user 文本可判")
	case judgeProv == nil || judgeModel == "":
		err = fmt.Errorf("判官模型不可用")
	default:
		chosen, reason, err = judgeEffort(s.ctx, threadID, e.sessionID(threadID), judgeProv, judgeModel, lastUser, candidates)
	}
	if err != nil {
		chosen = ""
	}
	if chosen != "" {
		s.effortOverride = chosen
	}
	slog.Info("思考强度自动判定", "thread", threadID, "effort", firstNonEmpty(chosen, orig), "orig", orig,
		"candidates", candidates, "reason", reason, "elapsed", time.Since(start), "err", errText(err))
}

// effortJudgeBinding 判官绑定：优先 [defaults.kinds.worker] 显式 provider+model；
// 未配置（或解析失败）回退本 turn 自身解析出的 provider+model。
func (e *Engine) effortJudgeBinding(fallback providers.Provider, fallbackModel string) (providers.Provider, string) {
	kd := e.kindDefault(domain.KindWorker)
	if kd.Provider != "" {
		p, err := e.providerFor(kd.Provider, kd.Model)
		if err == nil && p != nil {
			return p, firstNonEmpty(kd.Model, p.ModelName())
		}
		slog.Warn("思考强度判官工种绑定解析失败回退本 turn 模型", "provider", kd.Provider, "model", kd.Model, "err", errText(err))
	}
	return fallback, fallbackModel
}

// lastUserText 取最后一条 user 消息的正文（dispatch/done 块同口径），按 rune 截断到与二判相同的上限；
// 不带工具结果与整段历史，避免长上下文拖慢判官并干扰档位判断。
func (e *Engine) lastUserText(threadID string) string {
	e.mu.Lock()
	if !e.ensureMsgsLocked(threadID) {
		e.warnConvLoadFailureLocked(threadID, "读最后用户消息")
	}
	var msgs []domain.Message
	if t, ok := e.threads[threadID]; ok {
		msgs = t.Messages
	} else if s, ok := e.subThreads[threadID]; ok {
		msgs = s.Messages
	}
	var parts []string
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		for _, b := range msgs[i].Blocks {
			switch b.Kind {
			case "text", "dispatch", "done":
				if t := strings.TrimSpace(b.Text); t != "" {
					parts = append(parts, t)
				}
			}
		}
		if len(parts) > 0 {
			break
		}
	}
	e.mu.Unlock()
	if len(parts) == 0 {
		return ""
	}
	return headTailRunes(strings.TrimSpace(strings.Join(parts, "\n")), judgeMaxRunes)
}

// headTailRunes 按 rune 上限保留头尾、中间省略：长输入常是贴大段日志/代码后追问，
// 只留头部会把真正的诉求丢掉。
func headTailRunes(s string, n int) string {
	r := []rune(s)
	if n <= 0 {
		return ""
	}
	if len(r) <= n {
		return s
	}
	head := n / 2
	tail := n - head
	return string(r[:head]) + "\n…\n" + string(r[len(r)-tail:])
}

// effortCandidates 取实际请求模型的档案 ThinkingOptions；档案未声明档位时回退白名单去空串。
func effortCandidates(prov providers.Provider, model string) []string {
	if opts := providers.EffortOptionsFor(prov, model); len(opts) > 0 {
		return opts
	}
	var out []string
	for _, v := range domain.ValidEfforts() {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// judgeEffort 用 Worker 工种模型判一次档位：显式 off 关思考，英文 prompt + 首行硬解析，
// normalize 后必须命中候选集，否则回空串由调用方 fail-open。
// 不设判官级超时：慢模型/网关常超过短上限，超时只会白白丢掉判定；
// 防永挂交给 provider 自带口径（首字节 60s、空闲 3min、单次 10min），turn 取消直接透传。
func judgeEffort(ctx context.Context, threadID, sessionID string, prov providers.Provider, model, lastText string, candidates []string) (string, string, error) {
	msg, err := prov.Stream(ctx, providers.ChatReq{
		Model:          model,
		Messages:       []providers.Message{{Role: "user", Blocks: []providers.Block{{Kind: "text", Text: buildEffortJudgePrompt(lastText, candidates)}}}},
		ThinkingEffort: "off",
		ThreadID:       threadID,
		SessionID:      sessionID,
	}, nil)
	if err != nil {
		return "", "", err
	}
	raw := firstEffortLine(msg.Text())
	chosen := domain.NormalizeEffort(raw)
	for _, c := range candidates {
		if chosen == c {
			return chosen, raw, nil
		}
	}
	return "", raw, nil
}

func buildEffortJudgePrompt(lastText string, candidates []string) string {
	return "You are a thinking-effort judge for the tree agent. Choose one reasoning effort from the allowed list for the user's latest request.\n" +
		"Allowed efforts: " + strings.Join(candidates, ", ") + "\n" +
		"Reply with exactly one word on the first line, verbatim from the allowed list. No explanation.\n" +
		"User request (head and tail kept; middle may be elided with …):\n<request>\n" + strings.TrimSpace(lastText) + "\n</request>\n" +
		"Output exactly one allowed effort word on the first line."
}

func firstEffortLine(s string) string {
	t := strings.TrimSpace(s)
	if i := strings.Index(t, "\n"); i >= 0 {
		t = t[:i]
	}
	return strings.TrimSpace(t)
}
