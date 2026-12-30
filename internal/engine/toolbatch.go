package engine

import "github.com/xcrong/tree/internal/domain"

// toolbatch.go 是「工具批次未闭合」判定的唯一真源：锚 = 最后一条带 toolcall 的 assistant，
// 按 ToolID 计数配对（空 ID 与同批重复 ID 都不提前判闭合），返回仍缺配对 toolresult 的调用 ID
// （按出现序，含重复）。hasOpenToolBatch 与 danglingToolCalls 共用同一实现。
// compact.go 的 callResultSplit 问的是另一件事（整表能否在 s 处切成两侧），复用会串口径。

// openToolBatchCalls 返回最后一条带 toolcall 的 assistant 中尚未配对 toolresult 的调用 ID。
// 只看尾部那条：loop 恒为「一轮 assistant＋其工具批次结果」成组落盘，更早批次不重复补。
func openToolBatchCalls(msgs []domain.Message) []string {
	idx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "assistant" {
			continue
		}
		for _, b := range msgs[i].Blocks {
			if b.Kind == "toolcall" {
				idx = i
				break
			}
		}
		if idx >= 0 {
			break
		}
	}
	if idx < 0 {
		return nil
	}
	pending := make(map[string]int)
	for _, b := range msgs[idx].Blocks {
		if b.Kind == "toolcall" {
			pending[b.ToolID]++
		}
	}
	for _, m := range msgs[idx+1:] {
		for _, b := range m.Blocks {
			if b.Kind != "toolresult" {
				continue
			}
			if n := pending[b.ToolID]; n > 1 {
				pending[b.ToolID] = n - 1
			} else if n == 1 {
				delete(pending, b.ToolID)
			}
		}
	}
	var missing []string
	for _, b := range msgs[idx].Blocks {
		if b.Kind != "toolcall" || pending[b.ToolID] <= 0 {
			continue
		}
		pending[b.ToolID]--
		missing = append(missing, b.ToolID)
	}
	return missing
}

// hasOpenToolBatch 判消息流尾部是否停在未闭合的工具批次（锚的 toolcall 尚有未配对 toolresult）：
// loop 不会在批次收口前越过它，故只看尾部那条。
func hasOpenToolBatch(msgs []domain.Message) bool {
	return len(openToolBatchCalls(msgs)) > 0
}

// danglingToolCalls 返回尾部 assistant 中缺配对 toolresult 的调用（按出现序，含重复），
// 供重启恢复/发请求前按出现序补合成错误结果闭合批次。
func danglingToolCalls(msgs []domain.Message) []string {
	return openToolBatchCalls(msgs)
}

// closeOpenToolBatchSnapshot 在快照副本尾部给未闭合批次补合成 toolresult（不碰原消息流）：
// 旁路提问（btw）与主 turn 并行、不能像主 loop 那样把合成结果落盘进真历史，
// 但把悬空 function_call 直接发给 responses API 会被网关以
// "No tool output found for function call" 拒。补占位结果既闭合批次，
// 又让侧问模型知道该工具还在主对话里跑（进度类问题正需要这个信息）。
func closeOpenToolBatchSnapshot(msgs []domain.Message) []domain.Message {
	missing := openToolBatchCalls(msgs)
	if len(missing) == 0 {
		return msgs
	}
	out := append([]domain.Message(nil), msgs...)
	for _, id := range missing {
		out = append(out, domain.Message{Role: "tool", Blocks: []domain.Block{{
			Kind:   "toolresult",
			ToolID: id,
			Text:   "(tool call still running in the main conversation; its result is not available yet)",
		}}})
	}
	return out
}
