package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/tools"
)

// subcontrol.go：主线程控制已派发 SubThread 的工具层（sub_list/sub_steer/sub_interrupt/sub_btw）。
// 引擎能力早已齐备（SteerBlocks 的 PendingSteer 队列、Interrupt 的 cancelDFS、WakeQueue），
// 缺的只是 agent 工具入口与父子权限校验；三工具分开不合并，参数 schema 极简，弱模型也填不错。
// 与 spawn 同门控：只下发给能 spawn 的顶层 worker Thread（loop_req），执行点在此再校验一遍。

// subControlTools 是三工具名集（分发/门控共用，避免各处手写字符串漂移）。
var subControlTools = map[string]bool{
	"sub_list":      true,
	"sub_steer":     true,
	"sub_interrupt": true,
	"sub_btw":       true,
}

func isSubControlTool(name string) bool { return subControlTools[name] }

// ownChildLocked 校验调用方是能 spawn 的顶层 Thread 且 childID 是它自己的子（调用方须持 e.mu）。
// 非自己的/不存在的 id 回清晰英文错（模型面文案），不泄露别的 Thread 的子信息。
func (e *Engine) ownChildLocked(parentID, childID string) (*domain.SubThread, error) {
	p, ok := e.threads[parentID]
	if !ok {
		if _, isSub := e.subThreads[parentID]; isSub {
			return nil, fmt.Errorf("SubThreads cannot control other SubThreads")
		}
		return nil, fmt.Errorf("Thread %s not found", parentID)
	}
	if err := p.CanSpawnSubThread(); err != nil {
		return nil, err
	}
	child, ok := e.subThreads[childID]
	if !ok {
		return nil, fmt.Errorf("SubThread %s not found; use sub_list to see your SubThreads", childID)
	}
	if child.ParentThreadID != parentID {
		return nil, fmt.Errorf("SubThread %s does not belong to this Thread; you can only control SubThreads you spawned (use sub_list)", childID)
	}
	return child, nil
}

// runSubControlTool 是三工具的统一受理点（runTools 与 codDispatch 共用，镜像 runSpawnTool）：
// 参数/权限拒绝一律回 IsErr toolresult，不炸 loop；用量统计口径与 spawn 一致。
func (e *Engine) runSubControlTool(ctx context.Context, parentID, name, argsJSON string) (res tools.Result) {
	start := time.Now()
	origin, parent := toolCallOriginFromCtx(ctx)
	defer func() {
		status, errKind, msg := toolResultStatus(name, res, nil)
		e.recordToolUse(domain.ToolUse{
			Ts: start.UnixMilli(), DurMs: time.Since(start).Milliseconds(),
			Tool: name, Thread: parentID, Origin: origin, Parent: parent, CallID: toolCallIDFromCtx(ctx),
			Status: status, ErrKind: errKind, ErrMsg: sanitizeToolErrMsg(msg),
			ArgsBytes: len(argsJSON), OutBytes: len(res.Output), ExitCode: -1, Desc: tools.CallDescription(argsJSON),
		})
	}()
	args, perr := tools.ParseArgsMap(argsJSON)
	tools.NormalizeArgs(name, args)
	if perr != nil {
		return tools.Result{Output: fmt.Sprintf("Tool args are not JSON: %v", perr), IsErr: true}
	}
	switch name {
	case "sub_list":
		return e.runSubListTool(parentID)
	case "sub_steer":
		childID, err := tools.StringArg(args, "subthreadId", true)
		if err != nil || strings.TrimSpace(childID) == "" {
			return tools.Result{Output: "sub_steer requires a subthreadId param (see sub_list)", IsErr: true}
		}
		message, err := tools.StringArg(args, "message", true)
		if err != nil || strings.TrimSpace(message) == "" {
			return tools.Result{Output: "sub_steer requires a non-empty message param", IsErr: true}
		}
		return e.runSubSteerTool(ctx, parentID, strings.TrimSpace(childID), message)
	case "sub_interrupt":
		childID, err := tools.StringArg(args, "subthreadId", true)
		if err != nil || strings.TrimSpace(childID) == "" {
			return tools.Result{Output: "sub_interrupt requires a subthreadId param (see sub_list)", IsErr: true}
		}
		return e.runSubInterruptTool(parentID, strings.TrimSpace(childID))
	case "sub_btw":
		childID, err := tools.StringArg(args, "subthreadId", true)
		if err != nil || strings.TrimSpace(childID) == "" {
			return tools.Result{Output: "sub_btw requires a subthreadId param (see sub_list)", IsErr: true}
		}
		question, err := tools.StringArg(args, "question", true)
		if err != nil || strings.TrimSpace(question) == "" {
			return tools.Result{Output: "sub_btw requires a non-empty question param", IsErr: true}
		}
		return e.runSubBtwTool(parentID, strings.TrimSpace(childID), question)
	}
	return tools.Result{Output: fmt.Sprintf("unknown tool %s", name), IsErr: true}
}

// subListMax 是 sub_list 单次回的最大条数（取最近派发的）：长寿父 Thread 的子可达数百，
// 全量回会把刚压缩完的上下文再撑爆；找更早的 id 靠标题/状态也无从下手，截断并报 total。
const subListMax = 50

func (e *Engine) runSubListTool(parentID string) tools.Result {
	e.mu.Lock()
	p, ok := e.threads[parentID]
	if !ok {
		e.mu.Unlock()
		if _, isSub := e.subThreads[parentID]; isSub {
			return tools.Result{Output: "SubThreads cannot control other SubThreads", IsErr: true}
		}
		return tools.Result{Output: fmt.Sprintf("Thread %s not found", parentID), IsErr: true}
	}
	if err := p.CanSpawnSubThread(); err != nil {
		e.mu.Unlock()
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	ids := e.childSubThreadsLocked(parentID)
	sort.Slice(ids, func(i, j int) bool { return domain.CompareThreadID(ids[i], ids[j]) < 0 })
	total := len(ids)
	if len(ids) > subListMax {
		ids = ids[len(ids)-subListMax:]
	}
	items := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		s := e.subThreads[id]
		items = append(items, map[string]any{
			"subthreadId": s.ID,
			"title":       s.Title,
			"kind":        string(s.Kind),
			"status":      string(s.Status),
			"running":     e.running[id],
		})
	}
	e.mu.Unlock()
	out, err := json.Marshal(map[string]any{"subthreads": items, "total": total})
	if err != nil {
		return tools.Result{Output: fmt.Sprintf("sub_list encoding failed: %v", err), IsErr: true}
	}
	return tools.Result{Output: string(out)}
}

func (e *Engine) runSubSteerTool(ctx context.Context, parentID, childID, message string) tools.Result {
	return e.steerSubThreadTool(ctx, parentID, childID, message, false)
}

// steerSubThreadTool 是 sub_steer 与 Super tree_sub_steer 共用的转向内核：
// 普通父 Thread 须 ownChild（只能控自己 spawn 的）；Super 是人的代理，放宽到任意
// SubThread（不限自己 spawn 的，super 本就不 spawn），来源标记随之区分。
func (e *Engine) steerSubThreadTool(ctx context.Context, callerID, childID, message string, asSuper bool) tools.Result {
	e.mu.Lock()
	var child *domain.SubThread
	var err error
	if asSuper {
		child, err = e.anySubThreadLocked(childID)
	} else {
		child, err = e.ownChildLocked(callerID, childID)
	}
	if err != nil {
		e.mu.Unlock()
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	// 终态/归档的子不再转向：SteerBlocks 对终态会起新 turn 复活它，那是 spawn 新任务的语义，
	// 不是纠偏；明确拒绝并指路，避免主线程误以为还在改原来的活。
	if child.Status == domain.StatusArchived || isTurnTerminal(child.Status) {
		status := child.Status
		e.mu.Unlock()
		hint := "spawn a new SubThread for follow-up work"
		if asSuper {
			hint = "send follow-up work to its parent Thread with tree_send instead"
		}
		return tools.Result{Output: fmt.Sprintf("SubThread %s is %s and cannot be steered; %s", childID, status, hint), IsErr: true}
	}
	parentID := child.ParentThreadID
	e.mu.Unlock()
	// 标明来源：子只拿到 Title+路径约束包，一条裸 user 消息看不出是父的纠偏还是新任务。
	source := "[Steer from parent Thread] "
	if asSuper {
		source = "[Steer from Super Tree] "
	}
	if _, err := e.SteerBlocks(ctx, childID, []BlockInput{{Kind: "text", Text: source + message}}); err != nil {
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	out, _ := json.Marshal(map[string]any{
		"subthreadId":    childID,
		"parentThreadId": parentID,
		"queued":         true,
		"note":           "Steer queued; it takes effect at the child's next iteration boundary and does not interrupt its current tool batch.",
	})
	return tools.Result{Output: string(out)}
}

// anySubThreadLocked 取任意 SubThread（Super 跨 Thread 控制用，调用方须持 e.mu）；
// 不存在回清晰英文错并指路 tree_list。
func (e *Engine) anySubThreadLocked(childID string) (*domain.SubThread, error) {
	child, ok := e.subThreads[childID]
	if !ok {
		return nil, fmt.Errorf("SubThread %s not found; use tree_list to see SubThreads", childID)
	}
	return child, nil
}

func (e *Engine) runSubInterruptTool(parentID, childID string) tools.Result {
	return e.interruptSubThreadTool(parentID, childID, false)
}

// interruptSubThreadTool 是 sub_interrupt 与 Super tree_sub_interrupt 共用的中断内核：
// 权限口径同 steerSubThreadTool（父须 ownChild，Super 任意）；终态回报恒入父 WakeQueue，
// Super 侧另由失败/终态通知挂点感知，不在此重复投递。
func (e *Engine) interruptSubThreadTool(callerID, childID string, asSuper bool) tools.Result {
	e.mu.Lock()
	var child *domain.SubThread
	var err error
	if asSuper {
		child, err = e.anySubThreadLocked(childID)
	} else {
		child, err = e.ownChildLocked(callerID, childID)
	}
	if err != nil {
		e.mu.Unlock()
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	if !e.running[childID] {
		status := child.Status
		e.mu.Unlock()
		out, _ := json.Marshal(map[string]any{
			"subthreadId": childID,
			"interrupted": false,
			"status":      string(status),
			"note":        "SubThread is not running; nothing to interrupt and no wake report will follow.",
		})
		return tools.Result{Output: string(out)}
	}
	parentID := child.ParentThreadID
	// 先登记「终态须回 interrupted 回报」再取消：子 loop 的取消收尾凭此标记入队 WakeQueue，
	// 与子终态同事务落盘（见 finishCancelWithSteer）。登记与 running 判定同一临界区，
	// 子若已抢先终态则上面已按未运行返回，不会留孤儿标记。
	if e.subInterruptWake == nil {
		e.subInterruptWake = map[string]bool{}
	}
	e.subInterruptWake[childID] = true
	e.mu.Unlock()
	if err := e.Interrupt(childID); err != nil {
		e.mu.Lock()
		delete(e.subInterruptWake, childID)
		e.mu.Unlock()
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	note := "Interrupt sent. The terminal report is queued and will arrive as a new turn after this turn ends; it will not interrupt this turn."
	if asSuper {
		note = "Interrupt sent. The terminal report is queued to the parent Thread; check the outcome with tree_read."
	}
	out, _ := json.Marshal(map[string]any{
		"subthreadId":    childID,
		"parentThreadId": parentID,
		"interrupted":    true,
		"note":           note,
	})
	return tools.Result{Output: string(out)}
}

// takeSubInterruptWakeLocked 消费 sub_interrupt 登记（调用方须持 e.mu）：
// 子终态路径（成功/失败/取消/暂停）一律先取走标记，防陈旧标记在子日后被用户取消时误发回报。
func (e *Engine) takeSubInterruptWakeLocked(childID string) bool {
	if !e.subInterruptWake[childID] {
		return false
	}
	delete(e.subInterruptWake, childID)
	return true
}

// wakeParentInterruptedLocked 把 sub_interrupt 的终态回报入父 WakeQueue（调用方须持 e.mu，
// 不 flush：与子取消终态同事务提交，口径同 wakeParentLocked）。回 (父 id, 是否已入队)。
func (e *Engine) wakeParentInterruptedLocked(childID string) (string, bool) {
	child, ok := e.subThreads[childID]
	if !ok || child.ParentThreadID == "" {
		return "", false
	}
	wake := prompt.BuildWakeInterrupted(childID, child.Title)
	if !e.appendWakeLocked(child.ParentThreadID, domain.Block{Kind: "done", Name: childID, Text: wake}) {
		return "", false
	}
	return child.ParentThreadID, true
}

// finishInterruptedChildLocked 是取消收尾里 sub_interrupt 回报的统一收口（调用方须持 e.mu）：
// 消费登记；命中且确为子线程时入队回报并回 wakeStart（解锁后起父 loop），否则零值。
// 子状态落盘由调用方在同一临界区完成，本函数只管入队与父侧收口。
func (e *Engine) finishInterruptedChildLocked(childID string) wakeStart {
	if !e.takeSubInterruptWakeLocked(childID) {
		return wakeStart{}
	}
	parentID, queued := e.wakeParentInterruptedLocked(childID)
	if !queued {
		return wakeStart{}
	}
	return e.finishWakeLocked(parentID, childID, true)
}
