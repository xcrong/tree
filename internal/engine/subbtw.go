package engine

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/tools"
)

// subbtw.go：sub_btw —— 父 Thread 对自己派发的 SubThread 发起一次「/btw 式只读侧问」。
// 语义就是在那子上手工发一次 /btw（复用 btw 引擎：同绑定/同 system 提示/同 modelMsgs 窗口、
// 只读白名单、≤6 轮工具循环、16KB 截断，记录落 <storeDir>/<subID>/btw/ 并发同样 SSE），
// 区别只在终态多一步：把答案按 PendingSteer 队列投回父（同后台 exec 结果的同一队列）。
// 异步受理、不阻塞父 turn、不打扰子（不写子 Messages、不 bump 子 Rev）。

// subBtwTimeout 是 sub_btw 后台侧问的硬超时（仅对 sub_btw 起的 run 生效，手工 /btw 不受影响）。
// 用 var 而非 const：测试注入小值验证超时收尾与投递路径，产品口径仍是 180s。
var subBtwTimeout = 180 * time.Second

// runSubBtwTool 受理一次 sub_btw：参数/权限拒绝回 IsErr toolresult（不炸 loop），
// 受理成功立刻回 ack JSON —— btw 引擎是后台 goroutine，答案稍后以 done 块进父的 PendingSteer。
// 用量统计口径沿用调用方（runSubControlTool 的 defer），此处不重复记，避免一次调用两条账。
func (e *Engine) runSubBtwTool(parentID, childID, question string) tools.Result {
	// 权限用现成的 ownChildLocked：只自己的子、只顶层可 spawn 的 Thread、子线程调用被拒。
	// 终态的子也能问（transcript 还在），故不额外卡 Status。
	e.mu.Lock()
	_, err := e.ownChildLocked(parentID, childID)
	e.mu.Unlock()
	if err != nil {
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	rec, err := e.askBtw(childID, "", question, btwAskOpts{deliverTo: parentID, deadline: subBtwTimeout})
	if err != nil {
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	out, merr := json.Marshal(map[string]any{
		"subthreadId": childID,
		"recordId":    rec.ID,
		"status":      "running",
		"note": "Side question accepted and running in the background; it does not block this turn and does not disturb the SubThread. " +
			"The answer arrives later as a steer message (a done block with Args=\"sub_btw\") in your message stream, in the same queue as background exec results. " +
			"Do not poll; ask again only when a decision depends on it.",
	})
	if merr != nil {
		return tools.Result{Output: fmt.Sprintf("sub_btw started (record %s) but encoding failed: %v", rec.ID, merr), IsErr: true}
	}
	return tools.Result{Output: string(out)}
}

// deliverBtwToParent 把 sub_btw 侧问的终态投回父 Thread，完全照 bgjobs 的 finishBgJobOnce 路径：
// 只入 PendingSteer（父跑中由当前 loop 在迭代边界 drain，空闲/终态当场起新 turn，paused/suspended
// 留队列等恢复）。绝不调用用户面的 SteerBlocks：那会清父的草稿，跑中还会作废父挂着的 ask_user 卡片。
// 终态一律投递（complete 给答案；error/timeout/cancelled 给 failed 首行 + 部分答案 + 原因）。
func (e *Engine) deliverBtwToParent(childID string, run *btwRun, rec domain.BtwRecord, status domain.BtwStatus, errText string, timedOut bool) {
	answer := ""
	if run.turnIndex >= 0 && run.turnIndex < len(rec.Turns) {
		answer = rec.Turns[run.turnIndex].Answer
	}
	parentID := run.deliverTo

	e.mu.Lock()
	// 子已被删（cancelBtwForThread 路径）＝父没有可问的对象，丢弃不投；标题在同一临界区取。
	child, ok := e.subThreads[childID]
	if !ok {
		e.mu.Unlock()
		return
	}
	var text string
	if status == domain.BtwStatusComplete {
		text = prompt.BuildSubBtwAnswer(childID, child.Title, answer)
	} else {
		text = prompt.BuildSubBtwFailed(childID, child.Title, answer, subBtwFailReason(run, status, errText, timedOut))
	}
	t, ok := e.threads[parentID]
	if !ok || t == nil || t.Status == domain.StatusArchived || t.Kind == "" {
		e.mu.Unlock()
		return
	}
	// PendingSteer 住 thread_big：未载入时数组是 nil，直接 append 会被后续落盘回写覆盖成空。
	if !e.ensureBigLocked(parentID) {
		e.mu.Unlock()
		return
	}
	t.PendingSteer = append(t.PendingSteer, stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{{
		Kind: "done", Name: childID, Args: "sub_btw", Text: text,
	}}}))
	e.markBigDirtyLocked(parentID)
	runCtx, taskID, started := e.startSteerTurnLocked(parentID)
	if started {
		e.mu.Unlock()
		go e.runLoop(runCtx, parentID, taskID)
		return
	}
	e.inflightChangedLocked(parentID)
	e.mu.Unlock()
}

// subBtwFailReason 组装失败块的尾行说明：超时写清上限（%g 省掉 180s→3m0s 的换算）、
// provider 错误带原文、取消给中性说明（部分答案已在上面的 side result 块里）。
func subBtwFailReason(run *btwRun, status domain.BtwStatus, errText string, timedOut bool) string {
	switch {
	case timedOut:
		return fmt.Sprintf("Side question did not complete: timed out after %gs", run.deadline.Seconds())
	case status == domain.BtwStatusError:
		if errText != "" {
			return "Side question failed: " + errText
		}
		return "Side question failed"
	default:
		return "Side question did not complete: cancelled"
	}
}
