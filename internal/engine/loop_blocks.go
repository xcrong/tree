package engine

import (
	"context"
	"fmt"
	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"log/slog"
	"strings"
)

// BlockInput 是有序块输入（真源 internal/events.BlockInput，engine 侧别名）：
// text 块带 Text，image 块带 ImageID（附件 ID，经 OpenAttachment 反查 mime），
// quote 块带 Quote（引文+评论+定位锚，落盘成带 Quote 元数据的 text 块）。
type BlockInput = events.BlockInput

// QuoteInput 是引用块载荷（真源 internal/events.QuoteInput，engine 侧别名）。
type QuoteInput = events.QuoteInput

// inputsTextLen 是日志口径的块文本量：text 计 Text，quote 计模型侧文本全长（含 `> ` 前缀与空行，
// 与实际进模型的字符数同口径），image 不计。
func inputsTextLen(inputs []BlockInput) int {
	n := 0
	for _, in := range inputs {
		switch in.Kind {
		case "text":
			n += len(in.Text)
		case "quote":
			if in.Quote != nil {
				n += len(domain.QuotePromptText(quoteInfoFromInput(in.Quote)))
			}
		}
	}
	return n
}

// quoteInfoFromInput 把线上载荷（events.QuoteInput，小写键）转成领域形态（domain.QuoteInfo，磁盘 PascalCase）。
func quoteInfoFromInput(in *QuoteInput) domain.QuoteInfo {
	q := domain.QuoteInfo{Text: in.Text, Comment: in.Comment, CommentID: domain.SanitizeCommentID(in.CommentID)}
	if in.Anchor != nil {
		q.Anchor = domain.QuoteAnchor{
			Seg: in.Anchor.Seg, Block: in.Anchor.Block,
			Lead: in.Anchor.Lead, Tail: in.Anchor.Tail,
			Prefix: in.Anchor.Prefix, Suffix: in.Anchor.Suffix,
		}
	}
	return q
}

// buildOrderedBlocksLocked 把 inputs 按文档顺序组为落盘块：text 块判空用 TrimSpace，
// 落盘去尾留头（TrimRight 只去右侧空白，保留开头空格与缩进），
// image 块 {Kind:"image", Name:attID, Args:mime(经 OpenAttachment 反查), Text:""}，空 text 块丢弃，
// quote 块落成 {Kind:"text", Text:QuotePromptText(引文+评论), Quote:&QuoteInfo}（Kind 保持 text，
// 三协议 provider/压缩摘要/判官/spawn 都按 text 透传，零分支改动；Quote 只作展示与高亮元数据）。
// 调用方须持有 e.mu（读 e.storeDir）。kind 非法/空附件 ID/附件读不到/引用块缺引文或评论均返回含中文错；
// 组完为空（无有效块）返回含“空/附件”的中文错（400 口径）。
func (e *Engine) buildOrderedBlocksLocked(threadID string, inputs []BlockInput) ([]domain.Block, error) {
	out := make([]domain.Block, 0, len(inputs))
	for _, in := range inputs {
		switch in.Kind {
		case "text":
			// 判空 TrimSpace（纯空白丢弃），落盘只 TrimRight 去右侧空白，
			// 保留开头空格与缩进（代码块/排版敏感输入不被剥头）。
			if strings.TrimSpace(in.Text) == "" {
				continue
			}
			out = append(out, domain.Block{Kind: "text", Text: strings.TrimRight(in.Text, " \t\r\n\v\f")})
		case "quote":
			if in.Quote == nil {
				return nil, fmt.Errorf("引用块缺少 quote 内容（Thread %s）", threadID)
			}
			q := quoteInfoFromInput(in.Quote)
			// 引文与评论都必填：空评论的引用块对模型无意义，前端已禁发，此处兜 400。
			if strings.TrimSpace(q.Text) == "" {
				return nil, fmt.Errorf("引用块缺少被引用的前文（Thread %s）", threadID)
			}
			if strings.TrimSpace(q.Comment) == "" {
				return nil, fmt.Errorf("引用块评论为空（Thread %s）", threadID)
			}
			q.Comment = strings.TrimRight(q.Comment, " \t\r\n\v\f")
			out = append(out, domain.Block{Kind: "text", Text: domain.QuotePromptText(q), Quote: &q})
		case "image":
			attID := strings.TrimSpace(in.ImageID)
			if attID == "" {
				return nil, fmt.Errorf("附件图片为空：image 块缺少附件 ID（Thread %s）", threadID)
			}
			if e.storeDir == "" {
				return nil, fmt.Errorf("附件未启用，图片无法读取（Thread %s 请先配置落盘）", threadID)
			}
			_, mime, err := domain.OpenAttachment(e.storeDir, threadID, attID)
			if err != nil {
				return nil, fmt.Errorf("附件图片 %q 读失败: %w", attID, err)
			}
			out = append(out, domain.Block{Kind: "image", Name: attID, Args: mime, Text: ""})
		default:
			return nil, fmt.Errorf("附件块 kind 非法 %q，仅支持 text/image/quote", in.Kind)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("消息为空：至少一段非空文本或一个合法附件图片")
	}
	return out, nil
}

// startTurnLocked 起 turn 的登记尾段（调用方须持 e.mu 且已置 Status=Running）：
// 发 taskID、挂可中断 ctx、登记 running/cancels/turnTask。落盘与起 goroutine 由调用方做。
func (e *Engine) startTurnLocked(ctx context.Context, threadID string) (context.Context, string) {
	taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
	// 生命周期由 Interrupt/cancelDFS 管理：WithoutCancel 只保留 values（deadline 一并丢弃），
	// 使 UI 断开/上游超时不杀后台任务，再 WithCancel 挂可中断的 cancel。
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if e.turnTask == nil {
		e.turnTask = map[string]string{}
	}
	e.cancels[threadID] = cancel
	e.running[threadID] = true
	e.turnTask[threadID] = taskID
	// 新 turn 开始即作废上一终态遗留的待补发 Super 回调：新的终态会重新判定/登记。
	delete(e.superPending, threadID)
	// 新 turn 起手不继承上一轮残留的暂停请求（正常收尾/恢复/steer 都从这里起跑）：
	// 内存与落盘字段一起清，随调用方随后的那次 h.save() 落盘（所有调用方都在本函数后 save）。
	e.clearPauseRequestLocked(threadID)
	return runCtx, taskID
}

// validateTurnInputsLocked 是 Prompt/Steer/Queue 共用的受理校验段（调用方须持 e.mu）：
// 归档/工作区校验 → 斜杠展开 → 校验附件块，返回按文档顺序组好的落盘块。
// 校验失败返回中文错（调用方负责 slog 与 Unlock，语义与旧四分支逐字一致）。
func (e *Engine) validateTurnInputsLocked(op string, h convHandle, inputs []BlockInput) ([]domain.Block, error) {
	label := ""
	if h.isSub {
		label = "SubThread"
	}
	if *h.status == domain.StatusArchived {
		slog.Warn(op+" 拒绝："+label+"已归档", "thread", h.id)
		if h.isSub {
			return nil, fmt.Errorf("SubThread %s 已归档，取消归档后可发%w", h.id, apicontract.ErrConflict)
		}
		return nil, fmt.Errorf("Thread %s 已归档，取消归档后可发%w", h.id, apicontract.ErrConflict)
	}
	// Super Tree 无 Workspace 是设计形态（只调度不执行），豁免工作区要求。
	if len(h.ws) == 0 && h.kind != domain.KindSuper {
		slog.Warn(op+" 拒绝："+label+"未绑定工作区", "thread", h.id)
		return nil, fmt.Errorf("Thread未绑定工作区，请先绑定后再发")
	}
	expanded, err := e.expandSlashInputs(h.ws, inputs)
	if err != nil {
		slog.Warn(op+" 拒绝：未知斜杠命令", "thread", h.id, "err", err.Error())
		return nil, err
	}
	blocks, err := e.buildOrderedBlocksLocked(h.id, expanded)
	if err != nil {
		// 「块非法」统称：buildOrderedBlocksLocked 除附件外还校验引用块（空评论/缺引文），
		// 只提附件会误导排障；具体原因在 err 里。
		slog.Warn(op+" 拒绝：块非法", "thread", h.id, "err", err.Error())
		return nil, err
	}
	return blocks, nil
}

// prepareTurnLocked 是 Prompt/Steer 共用的受理前半段（调用方须持 e.mu）：
// 先做 validateTurnInputsLocked 的校验段，再按是否跑中分流。
// inTurn（running 且 turn 未终态）一律入队 PendingSteer：不直写 Messages，
// 免得 steer 落在正在流式的思考上方、或排在本轮 assistant 之前；落盘时机交给 drainPendingSteerLocked。
// 空闲/终态窗先闭合尾部悬空的工具批次，再 drain 残余队列，最后直接追加本条 user 消息起新 turn。
// 校验失败返回中文错（调用方负责 slog 与 Unlock，语义与旧四分支逐字一致）。
func (e *Engine) prepareTurnLocked(op string, h convHandle, inputs []BlockInput, inTurn bool) error {
	blocks, err := e.validateTurnInputsLocked(op, h, inputs)
	if err != nil {
		return err
	}
	if inTurn {
		*h.pending = append(*h.pending, stampMsg(domain.Message{Role: "user", Blocks: blocks}))
		*h.draft = ""
		// 待注入队列与草稿同住 thread_big：标 big 脏，随下面那次 save 一并落盘。
		e.markBigDirtyLocked(h.id)
		// 入队是可观察的持久变更：save + bump Rev + 发 thread.inflight_changed（前端据此展示排队气泡）。
		e.inflightChangedLocked(h.id)
		slog.Info("steer 入队待空隙落盘", "thread", h.id, "blocks", len(blocks))
		return nil
	}
	// 空闲/终态窗：先把尾部悬空的工具批次闭合，再落残余 steer，最后追加本条 user 消息。
	// 批次未闭合时 drainPendingSteerLocked 的守卫会整批不落盘（返回 false），若仍照旧追加新 user，
	// 新消息就插进了 toolcall 与其合成结果之间（合成结果要等下一次发请求前才补在流尾），
	// 破坏线性时间流且被要求 tool_result 紧跟 tool_use 的网关直接拒。
	// 闭合口径与 startSteerTurnLocked / repairDanglingToolResults 一致。
	if missing := danglingToolCalls(*h.msgs); len(missing) > 0 {
		// 空闲窗发新消息且有待答问题：问题作废，悬空 ask_user 用 void 文案闭合（非中断口径）。
		text := syntheticUserInterruptToolResultText
		if t, ok := e.threads[h.id]; ok && t.PendingAsk != nil {
			e.clearPendingAskLocked(h.id)
			text = askVoidToolResultText
		}
		added := e.appendSyntheticToolResultsLocked(h, missing, text)
		slog.Warn(op+" 前补悬空工具结果", "thread", h.id, "missing", missing, "added", added)
	}
	e.drainPendingSteerLocked(h)
	// 防御：合成结果受 appendMessageLocked 归档封存守卫等约束可能写不进（added < len(missing)），
	// 此时连新 user 消息也不能落盘——宁可直接拒，也别静默写出一份错序的历史。
	// 判据直接看批次是否闭合：drainPendingSteerLocked 返回 false 也可能只是队列本来为空。
	if hasOpenToolBatch(*h.msgs) {
		slog.Warn(op+" 拒绝：历史工具批次未闭合", "thread", h.id)
		return fmt.Errorf("%s%s 历史工具批次未闭合，无法落新消息，请稍后重试%w", h.label(), h.id, apicontract.ErrConflict)
	}
	*h.msgs = append(*h.msgs, stampMsg(domain.Message{Role: "user", Blocks: blocks}))
	// 发送即清草稿：与消息同一次 save，前端清编辑器后不被补拉复活（草稿在 thread_big，须标 big 脏）。
	*h.draft = ""
	e.markBigDirtyLocked(h.id)
	return nil
}

// PromptBlocks 是唯一图文入口：接受真正的有序块（Notion 式），按文档顺序落盘。
// 校验：至少一段非空 text 或一个合法 image 块，否则中文错（含空/附件，400 口径）；
// image 块逐个经 OpenAttachment 反查 mime，非法直接中文错（400 口径含附件/图片）；
// Thread/SubThread 双分支追加 user 消息，成功走现有 saveThreadLocked/runLoop 路。
func (e *Engine) PromptBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error) {
	if e.restarting.Load() {
		return "", fmt.Errorf("服务正在更新重启，请稍后重试")
	}
	textLen := inputsTextLen(inputs)
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("prompt 拒绝：Thread串行中", "thread", threadID, "textLen", textLen)
		return "", fmt.Errorf("Thread %s 正在跑，单 Thread 串行%w", threadID, apicontract.ErrConflict)
	}
	defer l.Unlock()
	e.mu.Lock()
	h, ok := e.convLocked(threadID)
	if !ok {
		err := e.convUnreachableErrLocked(threadID)
		e.mu.Unlock()
		slog.Warn("prompt 拒绝：Thread不可访问", "thread", threadID, "known", len(e.threads)+len(e.subThreads))
		return "", err
	}
	// 归档判定须先于 running（跑中归档合法，旧口径先回已归档）。
	if *h.status == domain.StatusArchived {
		e.mu.Unlock()
		slog.Warn("prompt 拒绝：已归档", "thread", threadID)
		return "", fmt.Errorf("%s%s 已归档，取消归档后可发%w", h.label(), threadID, apicontract.ErrConflict)
	}
	if e.running[threadID] {
		e.mu.Unlock()
		slog.Warn("prompt 拒绝：Thread串行中", "thread", threadID, "textLen", textLen)
		return "", fmt.Errorf("Thread %s 正在跑，单 Thread 串行%w", threadID, apicontract.ErrConflict)
	}
	// 子单空闲窗收新消息会当场起新 turn：父下 running 已满员就拒（铁律：同父 ≤4），
	// 校验在 prepareTurnLocked 之前（它会 drain 待注入队列/追消息，拒后不得留半改状态）。
	if err := e.checkParentRunningSlotLocked(threadID); err != nil {
		e.mu.Unlock()
		slog.Warn("prompt 拒绝：同父 running SubThread 已满员", "thread", threadID, "textLen", textLen, "err", err.Error())
		return "", err
	}
	if err := e.prepareTurnLocked("prompt", h, inputs, false); err != nil {
		e.mu.Unlock()
		return "", err
	}
	// 新 turn 开始：清未读（随下面 h.save 落盘，不额外 bump rev）。
	e.clearUnreadLocked(threadID)
	*h.status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(ctx, threadID)
	h.save()
	e.mu.Unlock()

	slog.Info("prompt 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
	go e.runLoop(runCtx, threadID, taskID)
	return taskID, nil
}
