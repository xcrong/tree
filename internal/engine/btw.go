package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/textutil"
	"github.com/xcrong/tree/internal/tools"
)

const (
	// btwMaxToolRounds 是 /btw 侧问的只读工具有界循环上限：超限不再执行工具，直接收尾。
	btwMaxToolRounds = 6
	// btwToolOutputMaxBytes 是单条只读工具结果回注侧问上下文的截断上限（不落 spill、不写审计）。
	btwToolOutputMaxBytes = 16 * 1024
)

// btwReadTools 是 /btw 允许下发的只读工具白名单：registry 的 ReadOnly 工具里再排掉
// spawn/codemode（那两枚不是只读问答该做的事）。执行点同样按白名单复核（双保险：写工具绝不执行）。
var btwReadTools = map[string]bool{
	"read": true,
	"ls":   true,
	"grep": true,
	"find": true,
}

// btwToolAllowed 判工具是否在侧问只读白名单内（buildReqCore 下发与执行点共用同一判定）。
func btwToolAllowed(name string) bool { return btwReadTools[name] }

// btwRun 是某 Thread 在跑的一轮侧问：同 Thread 同时只允许一轮（再问回 ErrConflict）。
type btwRun struct {
	recordID  string
	turnIndex int
	cancel    context.CancelFunc
	// deliverTo 非空 = 本轮是父 Thread 经 sub_btw 发起的只读侧问：终态答案要投回该父 Thread。
	// 走 PendingSteer 队列（同后台 exec 结果同一条路），绝不走用户面的 SteerBlocks
	//（那会清草稿、在跑中还会作废父挂着的 ask_user 卡片）。空 = 手工 /btw，零行为变化。
	deliverTo string
	// deadline >0 时本轮带后台硬超时（仅 sub_btw 用，手工 /btw 为 0 不设限）。
	deadline time.Duration
}

// btwAskOpts 是 askBtw 的内部选项：AskBtw 对外签名不变（HTTP 侧问），sub_btw 走内部入口。
type btwAskOpts struct {
	deliverTo string
	deadline  time.Duration
}

// /btw 侧问：以 Thread 当下上下文问一个旁路问题，答案只走 SSE 增量与 sidecar 历史
// （<storeDir>/<th_ID>/btw/<recordID>.json），绝不写 Thread.Messages、不 bump Rev、
// 不进 buildReq/modelMsgs、不写审计。与主 turn 互不阻塞（不取 threadLock、不等 running）。

// btwStoreDir 取落盘根目录（e.mu 保护）；空=未启落盘，历史留内存兜底。
func (e *Engine) btwStoreDir() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.storeDir
}

// btwThreadAlive 判 Thread/SubThread 是否仍在内存表：已删除的 Thread 不再写 btw sidecar，
// 防终态落盘把删掉的目录重新建出来。
func (e *Engine) btwThreadAlive(threadID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.threads[threadID]; ok {
		return true
	}
	_, ok := e.subThreads[threadID]
	return ok
}

// saveBtwRecord 落单个 topic：storeDir 非空走 sidecar 原子写，空则内存兜底（headless 单测）。
func (e *Engine) saveBtwRecord(threadID string, rec domain.BtwRecord) error {
	if !e.btwThreadAlive(threadID) {
		return nil
	}
	dir := e.btwStoreDir()
	if dir == "" {
		e.btwMu.Lock()
		if e.btwMem == nil {
			e.btwMem = map[string]map[string]domain.BtwRecord{}
		}
		if e.btwMem[threadID] == nil {
			e.btwMem[threadID] = map[string]domain.BtwRecord{}
		}
		e.btwMem[threadID][rec.ID] = cloneBtwRecord(rec)
		e.btwMu.Unlock()
		return nil
	}
	return domain.SaveBtwRecord(dir, threadID, rec)
}

// loadBtwRecord 读单个 topic（不存在回 ok=false，不报错）。
func (e *Engine) loadBtwRecord(threadID, recordID string) (domain.BtwRecord, bool, error) {
	dir := e.btwStoreDir()
	if dir == "" {
		e.btwMu.Lock()
		defer e.btwMu.Unlock()
		rec, ok := e.btwMem[threadID][recordID]
		if !ok {
			return domain.BtwRecord{}, false, nil
		}
		return cloneBtwRecord(rec), true, nil
	}
	return domain.LoadBtwRecord(dir, threadID, recordID)
}

// listBtwRecords 读该 Thread 的全部 topic（首轮时间升序）。
func (e *Engine) listBtwRecords(threadID string) ([]domain.BtwRecord, error) {
	dir := e.btwStoreDir()
	if dir == "" {
		e.btwMu.Lock()
		defer e.btwMu.Unlock()
		m := e.btwMem[threadID]
		out := make([]domain.BtwRecord, 0, len(m))
		for _, rec := range m {
			out = append(out, cloneBtwRecord(rec))
		}
		domain.SortBtwRecords(out)
		return out, nil
	}
	return domain.LoadBtwRecords(dir, threadID)
}

// cloneBtwRecord 深拷记录（Turns 切片独立）：调用方与后台循环各持一份，互不数据竞争。
func cloneBtwRecord(rec domain.BtwRecord) domain.BtwRecord {
	out := rec
	out.Turns = append([]domain.BtwTurn(nil), rec.Turns...)
	return out
}

// ListBtw 读该 Thread 的侧问历史（首轮时间升序，与 GET /btw 契约同口径）；无记录回空列表（不是 404）。
func (e *Engine) ListBtw(threadID string) ([]domain.BtwRecord, error) {
	if strings.TrimSpace(threadID) == "" {
		return nil, fmt.Errorf("Thread ID 为空")
	}
	recs, err := e.listBtwRecords(threadID)
	if err != nil {
		return nil, err
	}
	if recs == nil {
		recs = []domain.BtwRecord{}
	}
	return recs, nil
}

// AskBtw 起一轮 /btw 侧问：上下文照 buildReqErrWithEffort 同源取（同绑定/同 system 提示/同 modelMsgs 窗口），
// 但只下发只读工具子集；Thread 与 SubThread 都支持。主 turn 在跑时也能问（不取 threadLock、不查 running）。
// 同 Thread 已有侧问在跑回 ErrConflict。recordID 非空 = 追加到该 topic（前几轮按 user/assistant 重放），
// 空 = 新 topic。返回已 checkpoint 的 running 记录；答案增量经 thread.btw_delta、终态经 thread.btw_record。
func (e *Engine) AskBtw(threadID, recordID, question string) (domain.BtwRecord, error) {
	return e.askBtw(threadID, recordID, question, btwAskOpts{})
}

// askBtw 是 AskBtw 与 sub_btw 的共用入口：opt 零值等价于一次手工 /btw 侧问。
func (e *Engine) askBtw(threadID, recordID, question string, opt btwAskOpts) (domain.BtwRecord, error) {
	q, err := domain.SanitizeBtwQuestion(question)
	if err != nil {
		return domain.BtwRecord{}, err
	}
	if recordID != "" {
		if err := domain.ValidBtwRecordID(recordID); err != nil {
			return domain.BtwRecord{}, err
		}
	}
	if !e.btwThreadAlive(threadID) {
		return domain.BtwRecord{}, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	req, prov, err := e.buildBtwReq(threadID)
	if err != nil {
		return domain.BtwRecord{}, err
	}
	if req == nil {
		return domain.BtwRecord{}, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	if prov == nil {
		// 绑定口径不猜配置：没有可用供应商就是拒绝（与 runLoop 的 prov==nil 分支同源语义）。
		return domain.BtwRecord{}, fmt.Errorf("未配置可用的模型，请先在设置页配置供应商后重试")
	}
	var rec domain.BtwRecord
	if recordID == "" {
		id, idErr := domain.NewBtwRecordID()
		if idErr != nil {
			return domain.BtwRecord{}, idErr
		}
		rec = domain.BtwRecord{ID: id, ThreadID: threadID}
	} else {
		loaded, ok, lerr := e.loadBtwRecord(threadID, recordID)
		if lerr != nil {
			return domain.BtwRecord{}, lerr
		}
		if !ok {
			return domain.BtwRecord{}, fmt.Errorf("btw 记录 %s 不存在%w", recordID, apicontract.ErrNotFound)
		}
		rec = loaded
	}
	now := time.Now().UTC()
	turnIndex := len(rec.Turns)
	rec.Turns = append(rec.Turns, domain.BtwTurn{
		Question: q, Status: domain.BtwStatusRunning, CreatedAt: now, UpdatedAt: now,
	})
	// 超时只作用于 sub_btw 起的 run：手工 /btw 没有 deadline，行为与从前一致。
	var ctx context.Context
	var cancel context.CancelFunc
	if opt.deadline > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), opt.deadline)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	run := &btwRun{recordID: rec.ID, turnIndex: turnIndex, cancel: cancel, deliverTo: opt.deliverTo, deadline: opt.deadline}
	e.btwMu.Lock()
	if e.btwRuns == nil {
		e.btwRuns = map[string]*btwRun{}
	}
	if _, busy := e.btwRuns[threadID]; busy {
		e.btwMu.Unlock()
		cancel()
		return domain.BtwRecord{}, fmt.Errorf("Thread %s 已有旁路提问在跑，请先等待或取消%w", threadID, apicontract.ErrConflict)
	}
	e.btwRuns[threadID] = run
	e.btwMu.Unlock()
	// 先 checkpoint running 记录再起后台循环：进程若在此后硬崩，读取时按 interrupted 显示而非丢失。
	if err := e.saveBtwRecord(threadID, rec); err != nil {
		e.clearBtwRun(threadID, run)
		cancel()
		return domain.BtwRecord{}, fmt.Errorf("btw 历史落盘失败: %w", err)
	}
	go e.runBtwTurn(ctx, threadID, cloneBtwRecord(rec), turnIndex, prov, req, run)
	return cloneBtwRecord(rec), nil
}

// CancelBtw 取消该 Thread 在跑的侧问：recordID 非空时须匹配当前在跑的 topic，否则回 false。
// 取消由后台循环落到终态（保留已收部分文本、status=cancelled、推 thread.btw_record）；无在跑回 false。
func (e *Engine) CancelBtw(threadID, recordID string) (bool, error) {
	if strings.TrimSpace(threadID) == "" {
		return false, fmt.Errorf("Thread ID 为空")
	}
	e.btwMu.Lock()
	run := e.btwRuns[threadID]
	if run == nil || (recordID != "" && run.recordID != recordID) {
		e.btwMu.Unlock()
		return false, nil
	}
	cancel := run.cancel
	e.btwMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return true, nil
}

// clearBtwRun 摘除在跑登记（归属守卫：只清自己的那一条，不误抹后来者）。
func (e *Engine) clearBtwRun(threadID string, run *btwRun) {
	e.btwMu.Lock()
	if e.btwRuns[threadID] == run {
		delete(e.btwRuns, threadID)
	}
	e.btwMu.Unlock()
}

// cancelBtwForThread 删 Thread/SubThread 时顺手取消其在跑侧问（best-effort，不阻塞、不 panic）。
func (e *Engine) cancelBtwForThread(threadID string) {
	e.btwMu.Lock()
	run := e.btwRuns[threadID]
	delete(e.btwRuns, threadID)
	e.btwMu.Unlock()
	if run != nil && run.cancel != nil {
		run.cancel()
	}
}

// btwQuestionText 是下发给模型的本轮提问包裹：明说这是不进主对话的旁路提问、只读、直接回答。
func btwQuestionText(q string) string {
	return "<btw>\nEphemeral side question about this conversation.\n" +
		"Answer briefly and directly from the conversation context already provided.\n" +
		"Lookups (only where the tool list allows) are only for facts missing from context; never modify files or act.\n" +
		"NEVER ask follow-up questions.\nQuestion:\n" + q + "\n</btw>"
}

// btwDeltaKind 是 thread.btw_delta 的增量类别：空=正文，reasoning=思考，tool=工具行走马灯。
const (
	btwDeltaReasoning = "reasoning"
	btwDeltaTool      = "tool"
)

// publishBtwDelta 推一条侧问增量（瞬时、不落盘、不带 Rev）；kind 空=正文（进 sidecar answer）。
func (e *Engine) publishBtwDelta(threadID, recordID string, turnIndex int, kind, text string) {
	if text == "" {
		return
	}
	e.bus.Publish(events.Event{
		Type:     events.EventThreadBtwDelta,
		ThreadID: threadID,
		Payload:  events.BtwDeltaPayload{RecordID: recordID, TurnIndex: turnIndex, Text: text, Kind: kind},
	})
}

// btwToolTicker 是工具执行期的走马灯行（单行，参数压平后截断）。
func btwToolTicker(call providers.Block) string {
	args := strings.Join(strings.Fields(call.Args), " ")
	if args == "" {
		return "$ " + call.Name
	}
	return "$ " + call.Name + " " + textutil.TruncRunes(args, 120)
}

// runBtwTool 执行侧问的只读工具：白名单 + registry ReadOnly 双复核（绝不执行写工具），
// 走既有读锁执行路径（同 Thread 读并行），不写审计、不落 tool-outputs、不 bump Rev。
func (e *Engine) runBtwTool(ctx context.Context, threadID string, call providers.Block) tools.Result {
	if !btwToolAllowed(call.Name) {
		return tools.Result{Output: fmt.Sprintf("旁路提问只允许只读工具，已拒绝 %s", call.Name), IsErr: true}
	}
	def, ok := e.registry.Get(call.Name)
	if !ok || !def.ReadOnly {
		return tools.Result{Output: fmt.Sprintf("旁路提问只允许只读工具，已拒绝 %s", call.Name), IsErr: true}
	}
	res := e.execWithRepoLock(withToolCallID(ctx, call.ToolID), threadID, call.Name, call.Args)
	if len(res.Output) > btwToolOutputMaxBytes {
		res.Output = textutil.TruncRunes(res.Output, btwToolOutputMaxBytes) + "\n[...truncated...]"
	}
	return res
}

// runBtwTurn 是侧问的一次旁路模型循环（有界工具循环 ≤btwMaxToolRounds 轮）。
// 文本增量经 thread.btw_delta 下发；结束时更新记录、落盘并推 thread.btw_record（不带 Rev）。
// 取消保留已收部分文本（status=cancelled）；provider 失败记 error；绝不碰 Thread.Messages/Rev/审计。
func (e *Engine) runBtwTurn(ctx context.Context, threadID string, rec domain.BtwRecord, turnIndex int, prov providers.Provider, req *providers.ChatReq, run *btwRun) {
	defer run.cancel()
	msgs := append([]providers.Message(nil), req.Messages...)
	// follow-up：前几轮按 user/assistant 消息重放（先问先答），再接本轮问题。
	for i := 0; i < turnIndex && i < len(rec.Turns); i++ {
		t := rec.Turns[i]
		msgs = append(msgs, providers.Message{Role: "user", Blocks: []providers.Block{{Kind: "text", Text: btwQuestionText(t.Question)}}})
		if strings.TrimSpace(t.Answer) != "" {
			msgs = append(msgs, providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: t.Answer}}})
		}
	}
	msgs = append(msgs, providers.Message{Role: "user", Blocks: []providers.Block{{Kind: "text", Text: btwQuestionText(rec.Turns[turnIndex].Question)}}})

	var answer strings.Builder
	status := domain.BtwStatusComplete
	errText := ""
	toolRounds := 0
	for {
		if ctx.Err() != nil {
			status = domain.BtwStatusCancelled
			break
		}
		roundReq := *req
		roundReq.Messages = msgs
		var roundText strings.Builder
		streamed := false
		msg, err := prov.Stream(ctx, roundReq, func(ev providers.StreamEvent) {
			switch ev.Type {
			case "text_delta":
				if ev.Text == "" {
					return
				}
				streamed = true
				roundText.WriteString(ev.Text)
				answer.WriteString(ev.Text)
				e.publishBtwDelta(threadID, rec.ID, turnIndex, "", ev.Text)
			case "reasoning_delta", "reasoning_summary_delta":
				// 思考增量只喂前端走马灯/临时块，不进 sidecar（历史只存可见正文，同 oh-my-pi 口径）。
				e.publishBtwDelta(threadID, rec.ID, turnIndex, btwDeltaReasoning, ev.Text)
			}
		})
		if err != nil {
			if ctx.Err() != nil {
				status = domain.BtwStatusCancelled
			} else {
				status = domain.BtwStatusError
				errText = textutil.TruncRunes(err.Error(), 500)
			}
			break
		}
		// 网关可能不逐段发 text_delta：用完整正文补齐差额，避免答案丢失或重复。
		full := msg.Text()
		if full != "" {
			switch {
			case !streamed:
				answer.WriteString(full)
				e.publishBtwDelta(threadID, rec.ID, turnIndex, "", full)
			case strings.HasPrefix(full, roundText.String()) && len(full) > roundText.Len():
				tail := full[roundText.Len():]
				answer.WriteString(tail)
				e.publishBtwDelta(threadID, rec.ID, turnIndex, "", tail)
			}
		}
		calls := msg.ToolCalls()
		if len(calls) == 0 {
			break
		}
		if toolRounds >= btwMaxToolRounds {
			if strings.TrimSpace(answer.String()) == "" {
				status = domain.BtwStatusError
				errText = "旁路提问工具调用轮次超限"
			}
			break
		}
		toolRounds++
		msgs = append(msgs, msg)
		for _, call := range calls {
			e.publishBtwDelta(threadID, rec.ID, turnIndex, btwDeltaTool, btwToolTicker(call))
			res := e.runBtwTool(ctx, threadID, call)
			msgs = append(msgs, providers.Message{Role: "tool", Blocks: []providers.Block{{
				Kind: "toolresult", ToolID: call.ToolID, Text: res.Output, IsErr: res.IsErr,
			}}})
		}
		if ctx.Err() != nil {
			status = domain.BtwStatusCancelled
			break
		}
	}

	now := time.Now().UTC()
	rec.Turns[turnIndex].Answer = answer.String()
	rec.Turns[turnIndex].Status = status
	rec.Turns[turnIndex].UpdatedAt = now
	if status == domain.BtwStatusError {
		rec.Turns[turnIndex].Error = errText
	}
	// 先落盘终态再摘在跑登记：期间同 Thread 的新侧问回 409，不会与本次写同一 topic 竞争。
	if err := e.saveBtwRecord(threadID, rec); err != nil {
		slog.Warn("btw 记录落盘失败", "thread", threadID, "record", rec.ID, "err", logging.ErrText(err, 200))
	}
	e.clearBtwRun(threadID, run)
	e.bus.Publish(events.Event{
		Type:     events.EventThreadBtwRecord,
		ThreadID: threadID,
		Payload:  events.BtwRecordPayload{Record: rec},
	})
	// 投递放在落盘与摘登之后：父收到的答案与 sidecar/SSE 的终态一致，且此时同子已可再问下一场。
	if run.deliverTo != "" {
		e.deliverBtwToParent(threadID, run, rec, status, errText, errors.Is(ctx.Err(), context.DeadlineExceeded))
	}
}
