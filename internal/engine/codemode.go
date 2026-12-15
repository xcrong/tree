package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/grafana/sobek"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/filewrite"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/tools"
)

// codemodeTimeout bounds one snippet: sobek has no timers/event loop to wake
// a stuck script, so the watchdog must be able to interrupt it from outside.
var codemodeTimeout = 60 * time.Second

const (
	codemodeMaxOutputBytes = tools.ToolOutputMaxBytes
	codemodeMaxOutputItems = tools.ToolOutputMaxLines
	// store 上限防单脚本把跨调用仓库写成无界内存/磁盘：单值与全量同时设顶，
	// 超限以 RangeError 抛回 JS 让脚本自己降级，而不是静默截断坏数据。
	codemodeStoreMaxValueBytes = 256 << 10
	codemodeStoreMaxTotalBytes = 1 << 20
)

// codemodeCallable 是片段内可调的内置工具：写类工具与外层走同一条
// execWithRepoLock 通道，只是审计与锁粒度下沉到每次嵌套调用（见 codDispatch）。
var codemodeCallable = []string{"read", "list", "grep", "write", "edit", "exec"}

// codemodeBanned tools exist only as rejecting stubs, so calling one fails
// with a clear error instead of "not a function" or, worse, a silent no-op.
// spawn 禁入是因为在片段内开子会绕过 Branch→Thread→SubThread 三层锁死：
// SubThread的父子关系与唤醒链都由引擎外层管控，片段内程序化 spawn 无法追踪。
var codemodeBanned = []string{"codemode", "spawn"}

// codemodeExit is the vm.Interrupt payload for exit(): an uncatchable stop
// keeps JS try/catch from accidentally swallowing an explicit exit.
type codemodeExit struct{ value any }

// codemodeTimedOut is the vm.Interrupt payload from the watchdog goroutine.
type codemodeTimedOut struct{}

// codemodeCollector bounds what reaches the model's context: nested tool
// output never lands here unless the script puts it there (or stays silent).
// 超限后不再往内存里攒全文，而是流式落 spill 文件（见 spillNow），
// 结果只回截断前缀 + full output 路径，与 exec 的截断口径一致。
type codemodeCollector struct {
	parts     []string
	bytes     int
	lines     int
	truncated bool
	// toolResults backs the silent-script fallback (bare await aggregate),
	// capped separately so discarded reads cannot grow memory without bound.
	toolResults []string
	toolBytes   int
	toolLines   int
	toolCapped  bool
	// spillDir/spillName/spill/spillPath/spillOff/spillDone 组成截断落盘状态：
	// spillDir 为 Thread 的 tool-outputs 目录（ctx 注入），为空时落系统临时目录；
	// spillOff 表示建文件失败后停试（结果仍回截断文本，不因落盘失败炸片段）。
	spillDir    string
	spillName   string
	spill       *os.File
	spillPath   string
	spillBytes  int64
	spillOff    bool
	spillCapped bool
	spillDone   bool
}

func newCodemodeCollector(dir, callID string) *codemodeCollector {
	return &codemodeCollector{spillDir: dir, spillName: callID + "-codemode"}
}

// codemodeLineCount 行数口径与 tools.countOutputLines 一致：尾换行不另计一行。
func codemodeLineCount(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n") + 1
	if strings.HasSuffix(s, "\n") {
		n--
	}
	if n < 1 {
		n = 1
	}
	return n
}

func (c *codemodeCollector) add(part string) {
	partLines := codemodeLineCount(part)
	if !c.truncated && len(c.parts)+1 <= codemodeMaxOutputItems && c.lines+partLines <= codemodeMaxOutputItems && c.bytes+len(part)+1 <= codemodeMaxOutputBytes {
		c.parts = append(c.parts, part)
		c.bytes += len(part) + 1
		c.lines += partLines
		return
	}
	c.truncated = true
	c.spillWrite(part)
}

// openSpill 懒建 spill 文件：溢出续写时把已保留前缀一并补进文件，
// 之后所有溢出文本只进文件不再进内存，避免“为截断而全量驻留”把上限形同虚设。
func (c *codemodeCollector) openSpill() { c.openSpillMode(true) }

// openSpillMode 的 writePrefix=false 供 spillText 整段落盘用：全文已含前缀，
// 再写前缀只会让落盘文件重复头段。
func (c *codemodeCollector) openSpillMode(writePrefix bool) {
	if c.spill != nil || c.spillOff || c.spillDone {
		return
	}
	f, path, err := tools.OpenSpillFile(c.spillDir, c.spillName)
	if err != nil {
		slog.Warn("codemode 截断落盘失败", "dir", c.spillDir, "err", logging.ErrText(err, 200))
		c.spillOff = true
		return
	}
	c.spill = f
	c.spillPath = path
	if writePrefix {
		for _, p := range c.parts {
			c.writeSpill(p)
		}
	}
}

func (c *codemodeCollector) spillWrite(part string) {
	if c.spillOff || c.spillDone {
		return
	}
	c.openSpill()
	c.writeSpill(part)
}

func (c *codemodeCollector) writeSpill(part string) {
	if c.spill == nil || c.spillOff {
		return
	}
	data := part + "\n"
	remain := int64(tools.ToolOutputMaxSpillBytes) - c.spillBytes
	if remain <= 0 {
		c.spillCapped = true
		return
	}
	if int64(len(data)) > remain {
		data = data[:remain]
		c.spillCapped = true
	}
	n, err := c.spill.WriteString(data)
	c.spillBytes += int64(n)
	if err == nil && n == len(data) {
		return
	}
	slog.Warn("codemode 截断落盘写入失败", "path", c.spillPath, "err", logging.ErrText(err, 200))
	c.spillOff = true
	path := c.spillPath
	if c.spill != nil {
		_ = c.spill.Close()
		c.spill = nil
	}
	c.spillPath = ""
	c.spillBytes = 0
	if path != "" {
		_ = os.Remove(path)
	}
}

// spillText 把整段已组装文本（返回值/静默回退溢出）一次落盘，供尚未走过 add 溢出路径的截断收尾用。
func (c *codemodeCollector) spillText(full string) {
	if c.spillOff || c.spillDone || c.spillPath != "" {
		return
	}
	c.openSpillMode(false)
	if c.spill == nil {
		return
	}
	c.writeSpill(full)
}

// closeSpill 关 spill 文件并返回路径（幂等）：收尾时调用，之后溢出写入直接丢弃。
func (c *codemodeCollector) closeSpill() string {
	if c.spill != nil {
		_ = c.spill.Sync()
		_ = c.spill.Close()
		c.spill = nil
	}
	if c.spillPath != "" {
		c.spillDone = true
	}
	return c.spillPath
}

// spilled 表示本次 codemode 结果已带落盘路径（结构化标记，供引擎跳过二次截断）。
func (c *codemodeCollector) spilled() bool {
	return c.spillPath != "" && !c.spillOff
}

// spillNote 返回截断落盘的尾注，收尾统一拼在截断文本之后（与工具统一落盘口径同语义）：
// 路径单独一行，下一步读取指引另起一行，模型可直接用 read 的 offset/limit 续读。
func (c *codemodeCollector) spillNote() string {
	if c.spillOff {
		return ""
	}
	p := c.closeSpill()
	if p == "" || !c.truncated {
		return ""
	}
	note := "full output: " + p + "\nUse read with offset/limit to continue."
	if c.spillCapped {
		note = fmt.Sprintf("...[spill file capped at %d bytes; later output omitted]\n", tools.ToolOutputMaxSpillBytes) + note
	}
	return note
}

func (c *codemodeCollector) addToolResult(out string) {
	if c.toolCapped {
		return
	}
	if c.toolBytes+len(out)+1 > codemodeMaxOutputBytes || c.toolLines+codemodeLineCount(out) > codemodeMaxOutputItems {
		c.toolCapped = true
		return
	}
	c.toolResults = append(c.toolResults, out)
	c.toolBytes += len(out) + 1
	c.toolLines += codemodeLineCount(out)
}

func (c *codemodeCollector) String() string {
	out := strings.Join(c.parts, "\n")
	if c.truncated {
		note := fmt.Sprintf("...[codemode output truncated: over %d bytes or %d items]", codemodeMaxOutputBytes, codemodeMaxOutputItems)
		if budget := codemodeMaxOutputBytes - len(note) - 1; budget >= 0 && len(out) > budget {
			out = out[:budget]
			if i := strings.LastIndexByte(out, '\n'); i > 0 {
				out = out[:i]
			}
		}
		if out != "" {
			out += "\n"
		}
		out += note
	}
	return out
}

// appendCodemodeNote 追加 spill 尾注并保证最终文本不超过字节上限（尾注优先保留）。
func appendCodemodeNote(out, note string) string {
	if note == "" {
		return out
	}
	if budget := codemodeMaxOutputBytes - len(note) - 1; budget >= 0 && len(out) > budget {
		out = out[:budget]
		if i := strings.LastIndexByte(out, '\n'); i > 0 {
			out = out[:i]
		}
	}
	if out != "" {
		out += "\n"
	}
	return out + note
}

// output 是收尾口径：截断文本后拼 spill 尾注并关文件，错误路径与成功路径共用同一拼法。
func (c *codemodeCollector) output() string {
	return appendCodemodeNote(c.String(), c.spillNote())
}

// assemble merges emitted output, an optional return/exit value, and the
// silent-script fallback, then applies the hard byte cap last.
func (c *codemodeCollector) assemble(extra string, hasExtra bool) string {
	out := c.String()
	if hasExtra && extra != "" {
		if out != "" {
			out += "\n"
		}
		out += extra
	}
	if out == "" && !hasExtra && !c.truncated && len(c.parts) == 0 && len(c.toolResults) > 0 {
		out = strings.Join(c.toolResults, "\n")
	}
	if codemodeLineCount(out) > codemodeMaxOutputItems {
		if !c.truncated {
			c.truncated = true
			c.spillText(out)
		}
		lines := strings.Split(out, "\n")
		if len(lines) > codemodeMaxOutputItems {
			out = strings.Join(lines[:codemodeMaxOutputItems], "\n")
		}
		out += fmt.Sprintf("\n...[codemode output truncated: over %d lines]", codemodeMaxOutputItems)
	}
	if len(out) > codemodeMaxOutputBytes {
		// 返回值/静默回退也可能单独溢出：尚未走 add 溢出路径时整段落盘，
		// 已走过时 spill 文件已含 emit 全文，这里只截断显示文本。
		if !c.truncated {
			c.truncated = true
			c.spillText(out)
		}
		marker := fmt.Sprintf("\n...[codemode output truncated: over %d bytes]", codemodeMaxOutputBytes)
		if budget := codemodeMaxOutputBytes - len(marker); budget >= 0 && len(out) > budget {
			out = out[:budget]
			if i := strings.LastIndexByte(out, '\n'); i > 0 {
				out = out[:i]
			}
		}
		out += marker
	}
	return appendCodemodeNote(out, c.spillNote())
}

// runCodemode executes one JS snippet in a fresh VM per call, because a
// script can pollute its own realm and sobek runtimes are single-goroutine.
// A panic must never take down the engine loop that invoked the snippet.
func (e *Engine) runCodemode(ctx context.Context, threadID, argsJSON string) (res tools.Result) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("codemode panic", "thread", threadID, "err", logging.ErrText(fmt.Errorf("%v", r), 300))
			res = tools.Result{Output: fmt.Sprintf("codemode: %v", r), IsErr: true}
		}
	}()
	return e.runCodemodeInner(ctx, threadID, argsJSON)
}

func (e *Engine) runCodemodeInner(ctx context.Context, threadID, argsJSON string) tools.Result {
	start := time.Now()
	var in struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return tools.Result{Output: fmt.Sprintf("codemode: invalid args JSON: %v", err), IsErr: true}
	}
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
			slog.Info("codemode 执行", "thread", threadID, "codeLen", len(in.Code), "outLen", len(res.Output), "elapsed", time.Since(start))
		}
		return res
	}
	runCtx, cancel := context.WithTimeout(ctx, codemodeTimeout)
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
			vm.Interrupt(codemodeTimedOut{})
		case <-stopCh:
		}
	}()

	tx := e.injectCodemode(vm, runCtx, threadID, col)

	// Same-line opener keeps sobek line numbers aligned with the model's code.
	src := "(async () => {" + in.Code + "\n})()"
	v, runErr := vm.RunString(src)
	stopWatchdog()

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
	switch p.State() {
	case sobek.PromiseStateFulfilled:
		// 只有成功脚本的 store 写入才提交：失败脚本整体丢弃写入，
		// 否则半截状态会被下次调用当真值读走（与 pi 的事务语义一致）。
		e.commitCodemodeStore(threadID, tx.working)
		ret := p.Result()
		if ret == nil || sobek.IsUndefined(ret) || sobek.IsNull(ret) {
			return finish(tools.Result{Output: col.assemble("", false)})
		}
		return finish(tools.Result{Output: col.assemble(codemodeStringify(vm, ret), true)})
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

// codemodeStoreTx 是单次片段的 store 事务工作副本：store() 只写这里，
// 片段失败时整体丢弃、成功时才由 commitCodemodeStore 落内存与磁盘，
// 这样半截状态不会污染下一次调用读到的值。
type codemodeStoreTx struct {
	working map[string]any
	sizes   map[string]int
	total   int
}

func newCodemodeStoreTx(m map[string]any) *codemodeStoreTx {
	tx := &codemodeStoreTx{working: m, sizes: make(map[string]int, len(m))}
	for k, v := range m {
		if b, err := json.Marshal(v); err == nil {
			tx.sizes[k] = len(b)
			tx.total += len(b)
		}
	}
	return tx
}

// injectCodemode wires the JS surface; every nested call goes through
// execWithRepoLock so repo locking stays fine-grained per tool instead of
// held across the whole snippet (a held outer RWMutex would deadlock the
// inner read lock from the same goroutine).
// 返回本次片段的 store 事务，成功路径由 runCodemodeInner 提交、失败路径丢弃。
func (e *Engine) injectCodemode(vm *sobek.Runtime, runCtx context.Context, threadID string, col *codemodeCollector) *codemodeStoreTx {
	toolsObj := vm.NewObject()
	for _, name := range codemodeCallable {
		_ = toolsObj.Set(name, e.codCallFunc(vm, runCtx, threadID, name, col))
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

	e.injectCodemodeDiscovery(vm, runCtx, threadID, col)

	tx := newCodemodeStoreTx(e.codestoreWorking(threadID))
	_ = vm.Set("store", func(call sobek.FunctionCall) sobek.Value {
		if len(call.Arguments) == 0 {
			return sobek.Undefined()
		}
		key := call.Argument(0).String()
		var val any
		if len(call.Arguments) > 1 && !sobek.IsUndefined(call.Arguments[1]) {
			val = codemodeExport(call.Arguments[1])
		}
		raw, err := json.Marshal(val)
		if err != nil {
			codemodeThrowNamed(vm, "TypeError", fmt.Sprintf("codemode: store(%q) value is not JSON-serializable: %v", key, err))
		}
		if len(raw) > codemodeStoreMaxValueBytes {
			codemodeThrowNamed(vm, "RangeError", fmt.Sprintf("codemode: store(%q) value over %d bytes", key, codemodeStoreMaxValueBytes))
		}
		var norm any
		if err := json.Unmarshal(raw, &norm); err != nil {
			codemodeThrowNamed(vm, "TypeError", fmt.Sprintf("codemode: store(%q) value is not JSON-serializable: %v", key, err))
		}
		if tx.total-tx.sizes[key]+len(raw) > codemodeStoreMaxTotalBytes {
			codemodeThrowNamed(vm, "RangeError", fmt.Sprintf("codemode: store total over %d bytes", codemodeStoreMaxTotalBytes))
		}
		tx.total += len(raw) - tx.sizes[key]
		tx.sizes[key] = len(raw)
		tx.working[key] = norm
		return sobek.Undefined()
	})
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
	return tx
}

// injectCodemodeDiscovery 注入工具发现面：ALL_TOOLS 名单 + api/searchTools/
// describeTool/describeNamespace，让片段能自助发现注册表里的工具（含运行时
// 注册的 MCP 工具）再决定调法，而不是把全部声明硬塞进每次 prompt。
// 匹配只用名字前缀：工具名本身就是最稳定的检索键，BM25 类全文排序对
// “按名找工具”没有增益，还会引入不可预测的排序，故简化为前缀匹配。
func (e *Engine) injectCodemodeDiscovery(vm *sobek.Runtime, runCtx context.Context, threadID string, col *codemodeCollector) {
	defs := []tools.ToolDef{}
	if e.registry != nil {
		defs = e.registry.List()
	}
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.Name)
	}
	_ = vm.Set("ALL_TOOLS", names)

	search := func(query string) []any {
		q := strings.ToLower(query)
		out := []any{}
		for _, d := range defs {
			if q == "" || strings.HasPrefix(strings.ToLower(d.Name), q) {
				out = append(out, codemodeToolInfo(d))
			}
		}
		return out
	}
	byNamespace := func(ns string) []any {
		out := []any{}
		for _, d := range defs {
			if d.Name == ns || strings.HasPrefix(d.Name, ns+"_") || strings.HasPrefix(d.Name, ns+".") {
				out = append(out, codemodeToolInfo(d))
			}
		}
		return out
	}
	_ = vm.Set("searchTools", func(call sobek.FunctionCall) sobek.Value {
		q := ""
		if len(call.Arguments) > 0 && !sobek.IsUndefined(call.Arguments[0]) && !sobek.IsNull(call.Arguments[0]) {
			q = call.Argument(0).String()
		}
		return vm.ToValue(search(q))
	})
	_ = vm.Set("describeTool", func(call sobek.FunctionCall) sobek.Value {
		if len(call.Arguments) == 0 {
			return sobek.Undefined()
		}
		name := e.normalizeCodemodeToolName(call.Argument(0).String())
		for _, d := range defs {
			if d.Name == name {
				return vm.ToValue(codemodeToolInfo(d))
			}
		}
		return sobek.Undefined()
	})
	_ = vm.Set("describeNamespace", func(call sobek.FunctionCall) sobek.Value {
		ns := ""
		if len(call.Arguments) > 0 && !sobek.IsUndefined(call.Arguments[0]) && !sobek.IsNull(call.Arguments[0]) {
			ns = call.Argument(0).String()
		}
		return vm.ToValue(byNamespace(ns))
	})
	// api 是 tools.* 之外的按名分发口：api(tool,args)、api({tool,args}) 均可，
	// api({query})/api({namespace}) 则回发现结果的 JSON 文本（与工具调用同为 Promise<string>）。
	_ = vm.Set("api", func(call sobek.FunctionCall) sobek.Value {
		p, resolve, reject := vm.NewPromise()
		if len(call.Arguments) == 0 || sobek.IsUndefined(call.Arguments[0]) || sobek.IsNull(call.Arguments[0]) {
			_ = reject(codemodeJSError(vm, "codemode: api requires a tool name or {query}/{namespace}"))
			return vm.ToValue(p)
		}
		first := call.Arguments[0]
		if obj := first.ToObject(vm); obj != nil && !sobek.IsUndefined(first) && typeofValue(vm, first) == "object" {
			opts := codemodeExport(first)
			m, _ := opts.(map[string]any)
			if q, ok := m["query"].(string); ok {
				_ = resolve(codemodeJSONString(search(q)))
				return vm.ToValue(p)
			}
			if ns, ok := m["namespace"].(string); ok {
				_ = resolve(codemodeJSONString(byNamespace(ns)))
				return vm.ToValue(p)
			}
			if tn, ok := m["tool"].(string); ok {
				argsJSON := "{}"
				if m["args"] != nil {
					if b, err := json.Marshal(m["args"]); err == nil {
						argsJSON = string(b)
					}
				}
				return e.codDispatch(vm, runCtx, threadID, e.normalizeCodemodeToolName(tn), argsJSON, col)
			}
			_ = reject(codemodeJSError(vm, "codemode: api object form requires {query}, {namespace} or {tool,args}"))
			return vm.ToValue(p)
		}
		name := e.normalizeCodemodeToolName(first.String())
		argsJSON := "{}"
		if len(call.Arguments) > 1 && !sobek.IsUndefined(call.Arguments[1]) && !sobek.IsNull(call.Arguments[1]) {
			b, err := json.Marshal(codemodeExport(call.Arguments[1]))
			if err != nil {
				_ = reject(codemodeJSError(vm, fmt.Sprintf("codemode: api(%s) args are not JSON-serializable: %v", name, err)))
				return vm.ToValue(p)
			}
			argsJSON = string(b)
		}
		return e.codDispatch(vm, runCtx, threadID, name, argsJSON, col)
	})
}

func typeofValue(vm *sobek.Runtime, v sobek.Value) string {
	if v == nil {
		return "undefined"
	}
	// sobek Value 没有现成的 typeof 导出：对象型 Export 为 map/slice 时才算 object 分发，
	// 其余（string/number 等）走按名分发，避免把字符串参数误判成 opts 对象。
	switch codemodeExport(v).(type) {
	case map[string]any:
		return "object"
	default:
		if o := v.ToObject(vm); o != nil {
			if _, isArr := codemodeExport(v).([]any); isArr {
				return "object"
			}
			// 函数/类实例的 Export 非 map 时不进 opts 分支，按名路径报错更可诊断。
			return "other"
		}
		return "other"
	}
}

func codemodeToolInfo(d tools.ToolDef) map[string]any {
	return map[string]any{
		"name":        d.Name,
		"description": d.Description,
		"readOnly":    d.ReadOnly,
		"parameters":  d.Parameters,
	}
}

func codemodeJSONString(v any) string {
	if b, err := json.Marshal(v); err == nil {
		return string(b)
	}
	return fmt.Sprint(v)
}

// normalizeCodemodeToolName 把 api 的 "tools.read" / "namespace.tool" 写法归一到注册名：
// 先按原样查注册表，再剥 tools. 前缀与 namespace 前缀查，查不到时返回剥离后的段，
// 让后续分发按未知工具报错，而不是在发现层静默猜错目标。
func (e *Engine) normalizeCodemodeToolName(s string) string {
	s = strings.TrimSpace(s)
	if e.registry != nil {
		if _, ok := e.registry.Get(s); ok {
			return s
		}
	}
	if strings.HasPrefix(s, "tools.") {
		s = strings.TrimPrefix(s, "tools.")
	}
	if e.registry != nil {
		if _, ok := e.registry.Get(s); ok {
			return s
		}
	}
	if i := strings.LastIndex(s, "."); i >= 0 && i+1 < len(s) {
		tail := s[i+1:]
		if e.registry == nil {
			return tail
		}
		if _, ok := e.registry.Get(tail); ok {
			return tail
		}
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
	if err := enc.Encode(map[string]string{"call_id": callID, "name": name, "args": args, "at": time.Now().UTC().Format(time.RFC3339)}); err == nil {
		desc := bytes.TrimRight(buf.Bytes(), "\n") // Encoder 尾换行去掉，保持与 Marshal 同口径
		e.mu.Lock()
		if tt, ok := e.threads[threadID]; ok {
			tt.Diff = desc
			e.saveThreadLocked(tt)
		} else if ss, ok := e.subThreads[threadID]; ok {
			ss.Diff = desc
			e.saveSubThreadLocked(ss)
		}
		e.mu.Unlock()
	}
}

// isScoutSubThread 查Thread快照：只有SubThread池中的 scout 才算只读侦察Thread，
// Thread即便 Kind 被标成 scout 也不适用（与 buildReq 的 isScoutSub 同口径）。
func (e *Engine) isScoutSubThread(threadID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[threadID]
	return ok && s != nil && s.Kind == domain.KindScout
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

// codDispatch 是 tools.* 与 api() 共用的嵌套分发：ban 拦截 → scout 只读拦截 →
// 写审计 → execWithRepoLock。scout 拦截必须在这里做（而非只靠 buildReq 不下发）：
// 片段是程序化入口，模型可绕过下发清单直接拼调用，执行点拦截才是真边界；
// 且必须覆盖内置写工具——execWithRepoLock 现有的 scout 检查只拦带 Handler 的
// MCP 工具，内置 write/edit/exec 走 Execute 分发时不在其列。
func (e *Engine) codDispatch(vm *sobek.Runtime, runCtx context.Context, threadID, name, argsJSON string, col *codemodeCollector) sobek.Value {
	p, resolve, reject := vm.NewPromise()
	if codemodeIsBanned(name) {
		_ = reject(codemodeBannedError(vm, name))
		return vm.ToValue(p)
	}
	if e.isScoutSubThread(threadID) && !e.isReadOnly(name) {
		_ = reject(codemodeJSError(vm, fmt.Sprintf("codemode: scout SubThreads may only call read-only tools; tools.%s denied", name)))
		return vm.ToValue(p)
	}
	if !e.isReadOnly(name) {
		e.auditWriteCall(threadID, fmt.Sprintf("codemode-%s-%d", name, time.Now().UnixNano()), name, argsJSON)
	}
	res := e.execWithRepoLock(runCtx, threadID, name, argsJSON)
	if res.IsErr {
		_ = reject(codemodeJSError(vm, res.Output))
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
	if name == "spawn" {
		// spawn 禁入的理由与 tools 声明处注释同源：片段内开子会绕过三层锁死，单独点名防模型反复重试。
		return codemodeJSError(vm, "codemode: tools.spawn is unavailable inside codemode (would bypass Branch->Thread->SubThread layers)")
	}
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
// the way model-written snippets expect.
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

// codemodeStorePath 返回 store 落盘路径（<threadDir>/codemode/store.json）：
// 与 thread.jsonl 同属一个 Thread 目录，删除 Thread 时随 RemoveAll 级联清理。
func codemodeStorePath(storeDir, threadID string) string {
	dir, err := domain.ThreadCodemodeDir(storeDir, threadID)
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "store.json")
}

// codemodeLegacyStorePath 保留旧扁平路径（storeDir/codemode_<threadID>.json）读取，
// 供升级后首次加载旧 store；新写入一律走 codemodeStorePath，提交成功后删除旧文件。
func codemodeLegacyStorePath(storeDir, threadID string) string {
	if storeDir == "" || threadID == "" || strings.ContainsAny(threadID, "/\\\x00") || strings.Contains(threadID, "..") {
		return ""
	}
	return filepath.Join(storeDir, "codemode_"+threadID+".json")
}

// migrateLegacyCodemodeStore 启动时把旧扁平 store 文件迁进 Thread 目录（懒迁移）：
// 新路径已存在则旧文件直接清掉；新路径缺失则 rename 旧文件过去，失败保留旧文件由读取兜底。
func migrateLegacyCodemodeStore(storeDir, threadID string) {
	newPath := codemodeStorePath(storeDir, threadID)
	oldPath := codemodeLegacyStorePath(storeDir, threadID)
	if newPath == "" || oldPath == "" {
		return
	}
	if _, err := os.Stat(oldPath); err != nil {
		return
	}
	if _, err := os.Stat(newPath); err == nil {
		_ = os.Remove(oldPath)
		return
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o700); err != nil {
		return
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		slog.Warn("codemode store 旧文件迁移失败，继续读旧路径", "thread", threadID, "err", logging.ErrText(err, 200))
	}
}

func cloneCodemodeValue(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return v
	}
	return out
}

func cloneCodemodeMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneCodemodeValue(v)
	}
	return out
}

// codestoreWorking 返回本次片段的 store 工作副本：内存有则克隆，无则从磁盘懒加载后克隆。
// 懒加载只尝试一次（codestoreLoaded 标记），坏文件只 warn 回空表，
// 因为 store 是辅助状态，读盘失败不该让整个Thread主流程陪葬。
func (e *Engine) codestoreWorking(threadID string) map[string]any {
	dir := e.StoreDir()
	e.codestoreMu.Lock()
	defer e.codestoreMu.Unlock()
	if e.codestores == nil {
		e.codestores = map[string]map[string]any{}
	}
	if e.codestoreLoaded == nil {
		e.codestoreLoaded = map[string]bool{}
	}
	if m, ok := e.codestores[threadID]; ok {
		return cloneCodemodeMap(m)
	}
	m := map[string]any{}
	if !e.codestoreLoaded[threadID] {
		e.codestoreLoaded[threadID] = true
		if p := codemodeStorePath(dir, threadID); p != "" {
			raw, err := os.ReadFile(p)
			if os.IsNotExist(err) {
				// 旧扁平文件兜底读一次；下次成功 store() 会写到新目录并删旧文件。
				if legacy := codemodeLegacyStorePath(dir, threadID); legacy != "" {
					raw, err = os.ReadFile(legacy)
				}
			}
			if err == nil {
				var disk map[string]any
				if uerr := json.Unmarshal(raw, &disk); uerr == nil && disk != nil {
					m = disk
				} else if uerr != nil {
					slog.Warn("codemode store 落盘损坏已忽略", "thread", threadID, "err", logging.ErrText(uerr, 200))
				}
			} else if !os.IsNotExist(err) {
				slog.Warn("codemode store 落盘读取失败已忽略", "thread", threadID, "err", logging.ErrText(err, 200))
			}
		}
	}
	e.codestores[threadID] = m
	return cloneCodemodeMap(m)
}

// commitCodemodeStore 把成功片段的 store 工作副本提交进内存并 best-effort 落盘：
// 落盘失败只 warn 不回滚内存层（本次Thread内仍可见），下次成功调用会重写整文件自愈。
func (e *Engine) commitCodemodeStore(threadID string, working map[string]any) {
	dir := e.StoreDir()
	e.codestoreMu.Lock()
	if e.codestores == nil {
		e.codestores = map[string]map[string]any{}
	}
	if e.codestoreLoaded == nil {
		e.codestoreLoaded = map[string]bool{}
	}
	e.codestores[threadID] = cloneCodemodeMap(working)
	e.codestoreLoaded[threadID] = true
	e.codestoreMu.Unlock()
	p := codemodeStorePath(dir, threadID)
	if p == "" {
		return
	}
	raw, err := json.Marshal(working)
	if err != nil {
		slog.Warn("codemode store 编码失败已忽略", "thread", threadID, "err", logging.ErrText(err, 200))
		return
	}
	// 与 internal/domain 落盘同口径（0700 目录 + 0600 文件原子写）：store 内容含模型中间状态，按敏感数据待。
	if err := filewrite.WriteAtomic(p, raw, 0o700); err != nil {
		slog.Warn("codemode store 落盘失败已忽略", "thread", threadID, "err", logging.ErrText(err, 200))
		return
	}
	// 新路径写成功即清旧扁平文件，完成一次懒迁移。
	if legacy := codemodeLegacyStorePath(dir, threadID); legacy != "" {
		_ = os.Remove(legacy)
	}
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
