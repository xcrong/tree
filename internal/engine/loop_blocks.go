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
	q := domain.QuoteInfo{Text: in.Text, Comment: in.Comment}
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
	return runCtx, taskID
}

// prepareTurnLocked 是 Prompt/Steer 共用的受理前半段（调用方须持 e.mu）：
// 归档/工作区校验 → 斜杠展开 → 校验附件块 → 追加 user 消息并清草稿。
// deferInBatch 只在跑中 steer 置 true：工具批次未闭合时改为入队，由 runLoop 在批次收口后补落盘，
// 避免 user 消息把 assistant toolcall 与 toolresult 切开。
// isSub 只影响错误文案的“SubThread”前缀；msgs/draft 经指针回写Thread字段。
// 校验失败返回中文错（调用方负责 slog 与 Unlock，语义与旧四分支逐字一致）。
func (e *Engine) prepareTurnLocked(op, threadID string, isSub bool, ws []domain.Workspace, inputs []BlockInput, archived, deferInBatch bool, msgs *[]domain.Message, draft *string) error {
	label := ""
	if isSub {
		label = "SubThread"
	}
	if archived {
		slog.Warn(op+" 拒绝："+label+"已归档", "thread", threadID)
		if isSub {
			return fmt.Errorf("SubThread %s 已归档，取消归档后可发%w", threadID, apicontract.ErrConflict)
		}
		return fmt.Errorf("Thread %s 已归档，取消归档后可发%w", threadID, apicontract.ErrConflict)
	}
	if len(ws) == 0 {
		slog.Warn(op+" 拒绝："+label+"未绑定工作区", "thread", threadID)
		return fmt.Errorf("Thread未绑定工作区，请先绑定后再发")
	}
	expanded, err := e.expandSlashInputs(ws, inputs)
	if err != nil {
		slog.Warn(op+" 拒绝：未知斜杠命令", "thread", threadID, "err", err.Error())
		return err
	}
	blocks, err := e.buildOrderedBlocksLocked(threadID, expanded)
	if err != nil {
		// 「块非法」统称：buildOrderedBlocksLocked 除附件外还校验引用块（空评论/缺引文），
		// 只提附件会误导排障；具体原因在 err 里。
		slog.Warn(op+" 拒绝：块非法", "thread", threadID, "err", err.Error())
		return err
	}
	if deferInBatch && hasOpenToolBatch(*msgs) {
		e.pendingSteer[threadID] = append(e.pendingSteer[threadID], blocks...)
		*draft = ""
		slog.Info("steer 延后到工具批次收口", "thread", threadID)
		return nil
	}
	// 先补落此前批次内延后的 steer，保 user 消息顺序（turn 终态已落盘，此处只兜残余；done 走 WakeQueue 不经此路）。
	e.flushPendingSteerLocked(threadID)
	*msgs = append(*msgs, stampMsg(domain.Message{Role: "user", Blocks: blocks}))
	// 发送即清草稿：与消息同一次 save，前端清编辑器后不被补拉复活。
	*draft = ""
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
	if t, ok := e.threads[threadID]; ok {
		// 归档判定须先于 running（跑中归档合法，旧口径先回已归档）。
		if t.Status == domain.StatusArchived {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：已归档", "thread", threadID)
			return "", fmt.Errorf("Thread %s 已归档，取消归档后可发%w", threadID, apicontract.ErrConflict)
		}
		if e.running[threadID] {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：Thread串行中", "thread", threadID, "textLen", textLen)
			return "", fmt.Errorf("Thread %s 正在跑，单 Thread 串行%w", threadID, apicontract.ErrConflict)
		}
		if err := e.prepareTurnLocked("prompt", threadID, false, t.Workspaces, inputs, t.Status == domain.StatusArchived, false, &t.Messages, &t.Draft); err != nil {
			e.mu.Unlock()
			return "", err
		}
		t.Status = domain.StatusRunning
		runCtx, taskID := e.startTurnLocked(ctx, threadID)
		e.saveThreadLocked(t)
		e.mu.Unlock()

		slog.Info("prompt 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	if s, ok := e.subThreads[threadID]; ok {
		if s.Status == domain.StatusArchived {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：SubThread已归档", "thread", threadID)
			return "", fmt.Errorf("SubThread %s 已归档，取消归档后可发%w", threadID, apicontract.ErrConflict)
		}
		if e.running[threadID] {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：SubThread串行中", "thread", threadID, "textLen", textLen)
			return "", fmt.Errorf("SubThread %s 正在跑，单 Thread 串行%w", threadID, apicontract.ErrConflict)
		}
		if err := e.prepareTurnLocked("prompt", threadID, true, s.Workspaces, inputs, s.Status == domain.StatusArchived, false, &s.Messages, &s.Draft); err != nil {
			e.mu.Unlock()
			return "", err
		}
		s.Status = domain.StatusRunning
		runCtx, taskID := e.startTurnLocked(ctx, threadID)
		e.saveSubThreadLocked(s)
		e.mu.Unlock()

		slog.Info("prompt 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	e.mu.Unlock()
	slog.Warn("prompt 拒绝：Thread不存在", "thread", threadID, "known", len(e.threads)+len(e.subThreads))
	return "", fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
}
