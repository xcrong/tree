package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/grafana/sobek"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/tools"
)

// normalizeCodemodeToolName 只匹配已知工具名与已知命名（裸别名、tools.<name>、
// mcp_<server>_<tool>、namespace.tool、mcp__server__tool）；解析不到就原样返回，
// 交给调用方的未知工具路径报错，绝不把未知名字静默剥成尾段换调别的工具。
func (e *Engine) normalizeCodemodeToolName(s string) string {
	s = strings.TrimSpace(s)
	if e.registry == nil {
		return s
	}
	if _, ok := e.registry.Get(s); ok {
		return s
	}
	if strings.HasPrefix(s, "tools.") {
		bare := strings.TrimPrefix(s, "tools.")
		if _, ok := e.registry.Get(bare); ok {
			return bare
		}
	}
	// 别名命名只在归一化键命中某个已注册工具名时生效（含 namespace 别名）。
	if strings.Contains(s, ".") || strings.Contains(s, "__") {
		key := codemodeToolKey(s)
		for _, def := range e.registry.List() {
			if codemodeToolKey(def.Name) == key {
				return def.Name
			}
		}
	}
	return s
}

// codemodeToolKey 把 mcp_docs_search / docs.search / mcp__docs__search 归一成同一检索键。
func codemodeToolKey(s string) string {
	s = looseCodemodeName(s)
	for strings.Contains(s, "__") {
		s = strings.ReplaceAll(s, "__", "_")
	}
	return s
}

// auditWriteCall 是外层 runTools 与片段内嵌套写共用的写审计口径：
// 执行前把 {call_id,name,args,at} 编码进 Diff 并落盘（Thread/SubThread 同口径），
// Diff 只是调用描述而非文件快照，不回滚文件——审计的价值在事后可追谁在何时写了什么。
func (e *Engine) auditWriteCall(threadID, callID, name, args string) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // 解 \u0026（& 可读）；args 双重编码保留但可读
	if err := enc.Encode(map[string]any{"call_id": callID, "name": name, "args": args, "at": time.Now().UTC().Format(time.RFC3339)}); err == nil {
		desc := bytes.TrimRight(buf.Bytes(), "\n") // Encoder 尾换行去掉，保持与 Marshal 同口径
		e.mu.Lock()
		if !e.ensureMsgsLocked(threadID) {
			e.warnConvLoadFailureLocked(threadID, "写审计")
			e.mu.Unlock()
			return
		}
		if tt, ok := e.threads[threadID]; ok {
			tt.Diff = desc
			e.markBigDirtyLocked(threadID)
			e.saveThreadLocked(tt)
		} else if ss, ok := e.subThreads[threadID]; ok {
			ss.Diff = desc
			e.markBigDirtyLocked(threadID)
			e.saveSubThreadLocked(ss)
		}
		e.mu.Unlock()
	}
}

// isExplorerSubThread 查Thread快照：只有能力表标只读的 SubThread 才适用（与 buildReq 同源）；
// Thread即便 Kind 被标成 explorer 也不适用（与 buildReq 的 readOnlySub 同口径）。
func (e *Engine) isExplorerSubThread(threadID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[threadID]
	return ok && s != nil && domain.Capability(false, s.Kind).ReadOnly
}

// codCallFunc bridges one nested call: JS args are JSON-round-tripped into
// the normal tool dispatch, and the tool result settles the returned promise.
func (e *Engine) codCallFunc(vm *sobek.Runtime, runCtx context.Context, threadID, name string, col *codemodeCollector) func(sobek.FunctionCall) sobek.Value {
	return func(call sobek.FunctionCall) sobek.Value {
		argsJSON := "{}"
		if len(call.Arguments) > 0 && !sobek.IsUndefined(call.Arguments[0]) && !sobek.IsNull(call.Arguments[0]) {
			b, err := json.Marshal(codemodeExport(call.Arguments[0]))
			if err != nil {
				p, _, reject := vm.NewPromise()
				_ = reject(codemodeJSError(vm, fmt.Sprintf("codemode: tools.%s args are not JSON-serializable: %v", name, err)))
				return vm.ToValue(p)
			}
			argsJSON = string(b)
		}
		return e.codDispatch(vm, runCtx, threadID, name, argsJSON, col)
	}
}

// codDispatch 是 tools.* 与 api() 共用的嵌套分发：ban 拦截 → explorer 只读拦截 →
// 写审计 → spawn/后台 exec 特判 → execWithRepoLock。explorer 拦截必须在这里做（而非只靠 buildReq 不下发）：
// 片段是程序化入口，模型可绕过下发清单直接拼调用，执行点拦截才是真边界；
// 且必须覆盖内置写工具——execWithRepoLock 现有的 explorer 检查只拦带 Handler 的
// MCP 工具，内置 write/edit/exec 走 Execute 分发时不在其列。
func (e *Engine) codDispatch(vm *sobek.Runtime, runCtx context.Context, threadID, name, argsJSON string, col *codemodeCollector) sobek.Value {
	p, resolve, reject := vm.NewPromise()
	origin, parent := toolCallOriginFromCtx(runCtx)
	// callID 是本片段内审计/统计 id；统计里的 Parent 统一用 ctx 携带的外层 codemode call_id，
	// 与 thread.jsonl 的 toolcall/toolresult 可对齐。拒绝路径同样带它，聚合能定位到这次嵌套调用。
	callID := fmt.Sprintf("codemode-%s-%d", name, time.Now().UnixNano())
	runCtx = withToolCallID(runCtx, callID)
	if e.isToolDisabled(name) {
		msg := disabledCodemodeMessage(name)
		e.recordToolReject(name, threadID, origin, parent, callID, "disabled", "disabled", msg, len(argsJSON), tools.CallDescription(argsJSON))
		_ = reject(codemodeJSError(vm, msg))
		return vm.ToValue(p)
	}
	if codemodeIsBanned(name) {
		msg := fmt.Sprintf("codemode: tools.%s is unavailable inside codemode", name)
		e.recordToolReject(name, threadID, origin, parent, callID, "err", "denied", msg, len(argsJSON), tools.CallDescription(argsJSON))
		_ = reject(codemodeBannedError(vm, name))
		return vm.ToValue(p)
	}
	// Super 专属工具在 codemode 内一律拒绝（对任何调用方）：总管调度是顶层决策动作，
	// 不许脚本批量派活/改记忆；非 Super 更无权触碰。Super 调执行工具同样在此拒绝
	// （它本无 codemode，此为绕过下发的双保险）。
	if domain.IsSuperOnlyTool(name) {
		msg := fmt.Sprintf("codemode: tools.%s is a Super Tree scheduling tool and is unavailable inside codemode; call it directly", name)
		e.recordToolReject(name, threadID, origin, parent, callID, "err", "denied", msg, len(argsJSON), tools.CallDescription(argsJSON))
		_ = reject(codemodeJSError(vm, msg))
		return vm.ToValue(p)
	}
	if gateMsg := e.superToolGate(threadID, name); gateMsg != "" {
		e.recordToolReject(name, threadID, origin, parent, callID, "err", "denied", gateMsg, len(argsJSON), tools.CallDescription(argsJSON))
		_ = reject(codemodeJSError(vm, gateMsg))
		return vm.ToValue(p)
	}
	if e.isExplorerSubThread(threadID) && !e.isReadOnly(name) {
		msg := fmt.Sprintf("codemode: explorer SubThreads may only call read-only tools; tools.%s denied", name)
		e.recordToolReject(name, threadID, origin, parent, callID, "err", "denied", msg, len(argsJSON), tools.CallDescription(argsJSON))
		_ = reject(codemodeJSError(vm, msg))
		return vm.ToValue(p)
	}
	if !e.isReadOnly(name) {
		e.auditWriteCall(threadID, callID, name, argsJSON)
	}
	// codemode 嵌套 bg 与顶层 exec 共用 runBackgroundExec（SubThread 在其中拒）：参数面与 exec 同源，
	// 语义面靠这里拦截才成立，否则 background 会落前台 dispatch 被片段 60s 超时误杀。
	// 解析失败不拦截，交 dispatch 回既有错误口径（非 bool/数组>1 的拒绝文案不变）。
	var res tools.Result
	handled := false
	if name == "exec" {
		if spec, perr := tools.ParseBackgroundExec(argsJSON); perr == nil && spec.Background {
			res = e.runBackgroundExec(runCtx, threadID, callID, spec)
			handled = true
		}
	}
	// spawn 与 runTools 同源 runSpawnTool（与 runBackgroundExec 一样靠这里受理）：
	// 不拿 repo 锁、不写 Diff；三层锁死/并发上限/归档拒绝全由 SpawnSubThread 权威检查。
	if name == "spawn" {
		res = e.runSpawnTool(runCtx, threadID, argsJSON)
		handled = true
	}
	// sub_* 与 runTools 同源 runSubControlTool（写审计已在上方按只读口径做过）。
	if isSubControlTool(name) {
		res = e.runSubControlTool(runCtx, threadID, name, argsJSON)
		handled = true
	}
	if !handled {
		res = e.execWithRepoLock(runCtx, threadID, name, argsJSON)
	}
	if res.IsErr {
		// 点名失败工具：一段片段里常见多次嵌套调用，只回输出（如 [exit 1]）
		// 模型定位不到是哪一次调用炸的。
		_ = reject(codemodeJSError(vm, fmt.Sprintf("tools.%s failed: %s", name, res.Output)))
	} else {
		col.addToolResult(res.Output)
		// A resolve error here means the VM was interrupted mid-call;
		// the outer RunString error path reports that stop.
		_ = resolve(res.Output)
	}
	return vm.ToValue(p)
}

func codemodeIsBanned(name string) bool {
	for _, b := range codemodeBanned {
		if b == name {
			return true
		}
	}
	return false
}

func codemodeBannedError(vm *sobek.Runtime, name string) sobek.Value {
	return codemodeJSError(vm, fmt.Sprintf("codemode: tools.%s is unavailable inside codemode", name))
}

func codemodeBannedFunc(vm *sobek.Runtime, name string) func(sobek.FunctionCall) sobek.Value {
	return func(call sobek.FunctionCall) sobek.Value {
		p, _, reject := vm.NewPromise()
		_ = reject(codemodeBannedError(vm, name))
		return vm.ToValue(p)
	}
}

// codemodeJSError builds a real JS Error so catch (e) { e.message } works
