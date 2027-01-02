package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/grafana/sobek"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/tools"
)

// runCodemode executes one JS snippet in a fresh VM per call, because a
// script can pollute its own realm and sobek runtimes are single-goroutine.
// A panic must never take down the engine loop that invoked the snippet.
func (e *Engine) runCodemode(ctx context.Context, threadID, argsJSON string) (res tools.Result) {
	start := time.Now()
	// codemode 自身恒为顶层调用；ctx 上的标记只给下传 VM 的嵌套调用继承。
	origin, parent := "top", ""
	defer func() {
		status, errKind, msg := toolResultStatus("codemode", res, nil)
		e.recordToolUse(domain.ToolUse{
			Ts: start.UnixMilli(), DurMs: time.Since(start).Milliseconds(),
			Tool: "codemode", Thread: threadID, Origin: origin, Parent: parent, CallID: toolCallIDFromCtx(ctx),
			Status: status, ErrKind: errKind, ErrMsg: sanitizeToolErrMsg(msg),
			ArgsBytes: len(argsJSON), OutBytes: len(res.Output), Spilled: res.Spilled,
			ExitCode: -1, Desc: tools.CallDescription(argsJSON),
		})
	}()
	defer func() {
		if r := recover(); r != nil {
			// 物化/错误文案阶段再进 JS 被看门狗中断时会以不可捕获异常 panic 到这里：按超时口径返回。
			var ie *sobek.InterruptedError
			if err, ok := r.(error); ok && errors.As(err, &ie) {
				if _, timedOut := ie.Value().(codemodeTimedOut); timedOut {
					res = tools.Result{Output: codemodeInterruptOutput("", ctx), IsErr: true}
					return
				}
			}
			slog.Error("codemode panic", "thread", threadID, "err", logging.ErrText(fmt.Errorf("%v", r), 300))
			res = tools.Result{Output: fmt.Sprintf("codemode: %v", r), IsErr: true}
		}
	}()
	return e.runCodemodeInner(ctx, threadID, argsJSON)
}

func (e *Engine) runCodemodeInner(ctx context.Context, threadID, argsJSON string) tools.Result {
	start := time.Now()
	// codemode 参数与其它工具同口径归一（script/js/snippet→code，正式名优先）；
	// description 首字段口径不变（顶层缺失已在 runTools 响亮拒绝）。
	args, err := tools.ParseArgsMap(argsJSON)
	if err != nil {
		return tools.Result{Output: fmt.Sprintf("codemode: invalid args JSON: %v", err), IsErr: true}
	}
	tools.NormalizeArgs("codemode", args)
	if raw, ok := args["code"]; ok && raw != nil {
		if _, isStr := raw.(string); !isStr {
			return tools.Result{Output: "codemode: code needs a string", IsErr: true}
		}
	}
	code, _ := args["code"].(string)
	in := struct{ Code string }{Code: code}
	if strings.TrimSpace(in.Code) == "" {
		return tools.Result{Output: "codemode: code is required", IsErr: true}
	}
	vm := sobek.New()
	spillDir, spillCallID := tools.SpillTargetFromCtx(ctx)
	col := newCodemodeCollector(spillDir, spillCallID)
	finish := func(res tools.Result) tools.Result {
		if col.spilled() {
			res.Spilled = true
		}
		if res.IsErr {
			slog.Warn("codemode 执行失败", "thread", threadID, "codeLen", len(in.Code), "outLen", len(res.Output), "elapsed", time.Since(start))
		} else {
			slog.Info("codemode 执行", "thread", threadID, "desc", tools.CallDescription(argsJSON), "codeLen", len(in.Code), "outLen", len(res.Output), "elapsed", time.Since(start))
		}
		return res
	}
	_, parentCallID := toolCallOriginFromCtx(ctx)
	baseCtx, cancel := context.WithTimeout(ctx, codemodeTimeout)
	runCtx := withToolOrigin(baseCtx, parentCallID)
	stopCh := make(chan struct{})
	watchDone := make(chan struct{})
	var stopOnce sync.Once
	stopWatchdog := func() {
		stopOnce.Do(func() {
			close(stopCh)
			<-watchDone
			cancel()
		})
	}
	defer stopWatchdog()
	go func() {
		defer close(watchDone)
		select {
		case <-runCtx.Done():
			// 看门狗活到物化与错误文案构造结束：这些阶段会再进 JS，getter/toString 可死循环。
			vm.Interrupt(codemodeTimedOut{})
		case <-stopCh:
		}
	}()

	tx, disc := e.injectCodemode(vm, runCtx, threadID, col)

	// Same-line opener keeps sobek line numbers aligned with the model's code.
	src := "(async () => {" + in.Code + "\n})()"
	v, runErr := vm.RunString(src)

	if runErr != nil {
		var ie *sobek.InterruptedError
		if errors.As(runErr, &ie) {
			switch val := ie.Value().(type) {
			case codemodeExit:
				extra, has := "", val.value != nil
				if has {
					extra = codemodeStringifyGo(val.value)
				}
				// exit 是显式成功收尾（带返回值），store 写入与正常成功同口径提交。
				e.commitCodemodeStore(threadID, tx.working)
				return finish(tools.Result{Output: col.assemble(extra, has)})
			case codemodeTimedOut:
				return finish(tools.Result{Output: codemodeInterruptOutput(col.output(), ctx), IsErr: true})
			default:
				return finish(tools.Result{Output: codemodeWithPartial(col.output(), fmt.Sprintf("codemode: interrupted: %v", ie.Value())), IsErr: true})
			}
		}
		// 裸 shell 当 JS 是另一类高频 SyntaxError（如 git status 直接塞 code）：
		// 先分流 shell 再提示反引号，否则 backtick hint 文不对题把人带偏。
		msg := fmt.Sprintf("codemode: %v", runErr)
		if strings.Contains(msg, "SyntaxError") {
			if codemodeLooksLikeShell(in.Code) {
				msg += " [hint: code MUST be JS, not shell; wrap shell like await tools.exec({cmd:\"git status --short\"}) or call exec directly instead of codemode]"
			} else {
				msg += " [hint: JS template literals cannot contain raw backticks (e.g. Go struct tags); escape each as \\` or use a single direct edit/write call]"
			}
		}
		return finish(tools.Result{Output: codemodeWithPartial(col.output(), msg), IsErr: true})
	}

	p, ok := codemodePromise(v)
	if !ok {
		// The wrapper always returns a promise; anything else is internal breakage.
		return finish(tools.Result{Output: fmt.Sprintf("codemode: unexpected result %v", v), IsErr: true})
	}
	// pending namespace 的等待在 VM 交回 Go 后驱动，不阻塞脚本里其它逻辑。
	disc.pump(p)
	if runCtx.Err() != nil {
		return finish(tools.Result{Output: codemodeInterruptOutput(col.output(), ctx), IsErr: true})
	}
	switch p.State() {
	case sobek.PromiseStateFulfilled:
		extra, hasExtra := "", false
		if ret := p.Result(); ret != nil && !sobek.IsUndefined(ret) && !sobek.IsNull(ret) {
			extra, hasExtra = codemodeStringify(vm, ret), true
		}
		if runCtx.Err() != nil { // 物化期被看门狗打断（如 getter 吞掉中断）：半截值不能当成功
			return finish(tools.Result{Output: codemodeInterruptOutput(col.output(), ctx), IsErr: true})
		}
		// 只有成功脚本的 store 写入才提交：失败脚本整体丢弃写入，
		// 否则半截状态会被下次调用当真值读走（与 pi 的事务语义一致）。
		e.commitCodemodeStore(threadID, tx.working)
		return finish(tools.Result{Output: col.assemble(extra, hasExtra)})
	case sobek.PromiseStateRejected:
		msg := codemodeRejectMessage(vm, p.Result())
		return finish(tools.Result{Output: codemodeWithPartial(col.output(), "codemode: "+msg), IsErr: true})
	default:
		// No event loop remains to settle it: every tool promise resolves
		// synchronously, so pending here means the script awaited a promise
		// nothing in codemode can ever resolve.
		return finish(tools.Result{Output: codemodeWithPartial(col.output(), "codemode: script did not settle (pending promise; no timers/event loop in codemode)"), IsErr: true})
	}
}

// injectCodemode wires the JS surface; every nested call goes through
// execWithRepoLock so repo locking stays fine-grained per tool instead of
// held across the whole snippet (a held outer RWMutex would deadlock the
// inner read lock from the same goroutine).
// 返回本次片段的 store 事务，成功路径由 runCodemodeInner 提交、失败路径丢弃。
func (e *Engine) injectCodemode(vm *sobek.Runtime, runCtx context.Context, threadID string, col *codemodeCollector) (*codemodeStoreTx, *codemodeDiscovery) {
	toolsObj := vm.NewObject()
	builtin := make(map[string]bool, len(codemodeCallable))
	for _, name := range codemodeCallable {
		builtin[name] = true
		if e.isToolDisabled(name) {
			continue
		}
		_ = toolsObj.Set(name, e.codCallFunc(vm, runCtx, threadID, name, col))
	}
	// deferred/MCP 工具也挂到 tools 上（对齐 pi 的 ctx.tools 覆盖 direct + deferred）：
	// 脚本搜到后可直接 tools.<name>({...}) 调，不必再写 api("name", ...) 的字符串分发。
	// 只挂注册表里非 banned、未被配置禁用的其余工具；banned 的 stub 在下面覆盖成拒绝函数。
	if e.registry != nil {
		for _, d := range e.registry.List() {
			// Super 专属工具不挂载（codDispatch 亦拒绝）：脚本面不该看见总管调度工具。
			if builtin[d.Name] || codemodeIsBanned(d.Name) || e.isToolDisabled(d.Name) || domain.IsSuperOnlyTool(d.Name) {
				continue
			}
			_ = toolsObj.Set(d.Name, e.codCallFunc(vm, runCtx, threadID, d.Name, col))
		}
	}
	for _, name := range codemodeBanned {
		_ = toolsObj.Set(name, codemodeBannedFunc(vm, name))
	}
	_ = vm.Set("tools", toolsObj)

	emit := func(call sobek.FunctionCall) sobek.Value {
		parts := make([]string, 0, len(call.Arguments))
		for _, arg := range call.Arguments {
			parts = append(parts, codemodeStringifyArg(vm, arg))
		}
		col.add(strings.Join(parts, " "))
		return sobek.Undefined()
	}
	_ = vm.Set("text", emit)

	consoleObj := vm.NewObject()
	for _, m := range []string{"log", "info", "warn", "error", "debug"} {
		_ = consoleObj.Set(m, emit)
	}
	_ = vm.Set("console", consoleObj)

	disc := e.injectCodemodeDiscovery(vm, runCtx, threadID, col)

	tx := e.injectCodemodeStore(vm, threadID)
	_ = vm.Set("load", func(call sobek.FunctionCall) sobek.Value {
		if len(call.Arguments) == 0 {
			return sobek.Undefined()
		}
		val, ok := tx.working[call.Argument(0).String()]
		if !ok {
			return sobek.Undefined()
		}
		// 每次 load 给克隆值：脚本对返回值的事后修改不能回写事务工作副本，
		// 否则失败片段靠别名也能污染已提交状态、或成功片段被半截修改带偏。
		return vm.ToValue(cloneCodemodeValue(val))
	})
	_ = vm.Set("exit", func(call sobek.FunctionCall) sobek.Value {
		var val any
		if len(call.Arguments) > 0 && !sobek.IsUndefined(call.Arguments[0]) {
			val = codemodeExport(call.Arguments[0])
		}
		vm.Interrupt(codemodeExit{value: val})
		return sobek.Undefined()
	})
	return tx, disc
}

func codemodeJSError(vm *sobek.Runtime, msg string) sobek.Value {
	return codemodeNamedErrorValue(vm, "Error", msg)
}

// codemodeNamedErrorValue 按构造器名建 JS 错误对象（Error/RangeError/TypeError）：
// instanceof 与 .name 都与原生一致，模型 catch 后按类型降级的判断才靠得住。
func codemodeNamedErrorValue(vm *sobek.Runtime, ctorName, msg string) sobek.Value {
	if ctor := vm.GlobalObject().Get(ctorName); ctor != nil && !sobek.IsUndefined(ctor) {
		if obj, err := vm.New(ctor, vm.ToValue(msg)); err == nil && obj != nil {
			return obj
		}
	}
	return vm.NewGoError(fmt.Errorf("%s", msg))
}

// codemodeThrowNamed 直接以 JS 异常抛出：原生函数 panic 一个错误 Value 会被 sobek
// 转成可 catch 的JS exception（与引擎内部 panic(newError(...)) 同机制），
// 而返回错误值只能靠脚本自觉检查，不符合 store() 同步函数的调用习惯。
func codemodeThrowNamed(vm *sobek.Runtime, ctorName, msg string) {
	panic(codemodeNamedErrorValue(vm, ctorName, msg))
}

func codemodePromise(v sobek.Value) (*sobek.Promise, bool) {
	if v == nil {
		return nil, false
	}
	p, ok := v.Export().(*sobek.Promise)
	return p, ok
}

func codemodeRejectMessage(vm *sobek.Runtime, reason sobek.Value) string {
	if reason == nil {
		return "unknown error"
	}
	if obj := reason.ToObject(vm); obj != nil {
		if m := obj.Get("message"); m != nil && !sobek.IsUndefined(m) && !sobek.IsNull(m) {
			return m.String()
		}
	}
	return reason.String()
}

func codemodeInterruptOutput(partial string, parent context.Context) string {
	if parent.Err() != nil {
		return codemodeWithPartial(partial, "codemode: interrupted: "+parent.Err().Error())
	}
	return codemodeWithPartial(partial, fmt.Sprintf("codemode: timed out after %s", codemodeTimeout))
}

func codemodeWithPartial(partial, msg string) string {
	if strings.TrimSpace(partial) == "" {
		return msg
	}
	suffix := "\n[" + msg + "]"
	// 尾注（full output 路径 + 续读提示）永远保留：错误后缀插在尾注之前，
	// 预览超预算时先裁预览正文，避免把落盘路径挤出上限。
	if idx := strings.LastIndex(partial, "\nfull output: "); idx >= 0 {
		head, note := partial[:idx], partial[idx:]
		budget := codemodeMaxOutputBytes - len(note) - len(suffix)
		if budget >= 0 && len(head) > budget {
			head = head[:budget]
			if i := strings.LastIndexByte(head, '\n'); i > 0 {
				head = head[:i]
			}
		}
		return head + suffix + note
	}
	if budget := codemodeMaxOutputBytes - len(suffix); budget >= 0 && len(partial) > budget {
		partial = partial[:budget]
		if i := strings.LastIndexByte(partial, '\n'); i > 0 {
			partial = partial[:i]
		}
	}
	return partial + suffix
}

// codemodeLooksLikeShell 识别裸 shell 误塞 code：不含 tools./await 等 JS 痕迹，
// 却以常见 shell 动词开头或带 shell 管道符。只用于 SyntaxError 分流 hint，不拦正常 JS。
func codemodeLooksLikeShell(code string) bool {
	t := strings.TrimSpace(code)
	if t == "" {
		return false
	}
	if strings.Contains(t, "tools.") || strings.Contains(t, "await ") || strings.Contains(t, "text(") || strings.Contains(t, "console.") {
		return false
	}
	// $ 开头或 shebang 几乎必是 shell 粘贴。
	if strings.HasPrefix(t, "$") || strings.HasPrefix(t, "#!") {
		return true
	}
	first := t
	if i := strings.IndexAny(t, " \t\r\n;|&"); i >= 0 {
		first = t[:i]
	}
	first = strings.TrimLeft(first, "$")
	switch first {
	case "git", "ls", "cd", "cat", "echo", "grep", "go", "bun", "npm", "node",
		"mkdir", "rm", "cp", "mv", "touch", "chmod", "make", "docker", "kubectl",
		"curl", "wget", "tar", "zip", "unzip", "find", "sed", "awk", "ps", "kill":
		return true
	}
	// 无 JS 痕迹却带 shell 管道/链符，大概率是整行 shell。
	if strings.Contains(t, " | ") || strings.Contains(t, "&&") || strings.Contains(t, "--short") {
		return true
	}
	return false
}

// codemodeExport converts a JS value to plain Go via sobek's Export; the
// recover guards exotic values (functions, cycles) that Export may reject.
func codemodeExport(v sobek.Value) (out any) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	if v == nil {
		return nil
	}
	return v.Export()
}

func codemodeStringify(vm *sobek.Runtime, v sobek.Value) string {
	if v == nil || sobek.IsUndefined(v) || sobek.IsNull(v) {
		return ""
	}
	exp := codemodeExport(v)
	if s, ok := exp.(string); ok {
		return s
	}
	if exp != nil {
		if b, err := json.Marshal(exp); err == nil {
			return string(b)
		}
	}
	return v.String()
}

func codemodeStringifyArg(vm *sobek.Runtime, v sobek.Value) string {
	if v == nil || sobek.IsUndefined(v) {
		return "undefined"
	}
	if sobek.IsNull(v) {
		return "null"
	}
	return codemodeStringify(vm, v)
}

func codemodeStringifyGo(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	if b, err := json.Marshal(v); err == nil {
		return string(b)
	}
	return fmt.Sprint(v)
}
