package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/grafana/sobek"

	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/tools"
)

const codemodeDefaultSearchLimit = 8

// pending namespace 单次等待上限（比 codemodeTimeout 60s 略短，先给出明确连接错误而非看门狗超时；
// var 供测试压缩等待时间）。
var codemodePendingWait = 55 * time.Second

// codemodeCatalog 是单次发现调用时注册表 + 命名空间 + pending 的快照。
type codemodeCatalog struct {
	defs    []tools.ToolDef
	nsMap   map[string]tools.ToolNamespace
	aliases map[string]string
	pending map[string]*tools.PendingNamespace
}

func (e *Engine) codemodeCatalog() codemodeCatalog {
	c := codemodeCatalog{
		nsMap:   map[string]tools.ToolNamespace{},
		aliases: map[string]string{},
		pending: map[string]*tools.PendingNamespace{},
	}
	if e.registry == nil {
		return c
	}
	c.defs = e.registry.List()
	for _, ns := range e.registry.Namespaces() {
		c.nsMap[ns.Name] = ns
		for _, alias := range append([]string{ns.Name}, ns.Aliases...) {
			if k := looseCodemodeName(alias); k != "" {
				c.aliases[k] = ns.Name
			}
		}
	}
	for _, p := range e.registry.PendingNamespaces() {
		c.pending[p.Namespace.Name] = p
		if _, ok := c.nsMap[p.Namespace.Name]; !ok {
			c.nsMap[p.Namespace.Name] = p.Namespace
		}
		for _, alias := range append([]string{p.Namespace.Name}, p.Namespace.Aliases...) {
			if k := looseCodemodeName(alias); k != "" {
				c.aliases[k] = p.Namespace.Name
			}
		}
	}
	return c
}

// looseCodemodeName 把 mcp_docs_search / docs.search / mcp__docs__search 归一成同一检索键，
// 方便按 namespace 别名与工具局部名匹配（与 pi 的 looseName 同目的）。
func looseCodemodeName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "/", "__")
	s = strings.ReplaceAll(s, ".", "__")
	s = strings.ReplaceAll(s, "-", "_")
	s = strings.TrimPrefix(s, "mcp__")
	s = strings.TrimPrefix(s, "mcp_")
	return strings.Trim(s, "_")
}

func (c codemodeCatalog) namespaceBy(name string) (tools.ToolNamespace, bool) {
	ns, ok := c.nsMap[c.aliases[looseCodemodeName(name)]]
	return ns, ok && looseCodemodeName(name) != ""
}

func (c codemodeCatalog) pendingFor(name string) *tools.PendingNamespace {
	key := c.aliases[looseCodemodeName(name)]
	if key == "" {
		key = looseCodemodeName(name)
	}
	if p, ok := c.pending[key]; ok {
		return p
	}
	// 按名调用该 server 的工具：mcp_docs_search / docs.search / mcp__docs__search 等。
	for alias, nsName := range c.aliases {
		if alias != "" && (strings.HasPrefix(key, alias+"_") || strings.HasPrefix(key, alias+"__")) {
			if p, ok := c.pending[nsName]; ok {
				return p
			}
		}
	}
	return nil
}

func (c codemodeCatalog) toolsOf(nsName string) []tools.ToolDef {
	var out []tools.ToolDef
	for _, d := range c.defs {
		if d.Namespace != nil && d.Namespace.Name == nsName {
			out = append(out, d)
		}
	}
	return out
}

func codemodeToolInfo(d tools.ToolDef) map[string]any {
	m := map[string]any{
		"name":        d.Name,
		"description": d.Description,
		"readOnly":    d.ReadOnly,
		"signature":   prompt.ToolSignature(d),
	}
	if d.Namespace != nil && d.Namespace.Name != "" {
		m["namespace"] = d.Namespace.Name
	}
	if props, ok := d.Parameters["properties"].(map[string]any); ok && len(props) > 0 {
		// 延迟工具不下发 JSON Schema，发现面回原始 parameters 补上字段级契约。
		m["parameters"] = d.Parameters
	}
	return m
}

// codemodePendingCall 是等待 pending namespace 的脚本调用：入队即返回 Promise，
// JS 其余逻辑照常执行，runCodemodeInner 在 VM 回到 Go 后驱动 settle。
type codemodePendingCall struct {
	ns       *tools.PendingNamespace
	deadline time.Time
	reject   func(any) error
	action   func()
}

type codemodeDiscovery struct {
	e        *Engine
	vm       *sobek.Runtime
	runCtx   context.Context
	threadID string
	col      *codemodeCollector
	pending  []*codemodePendingCall
}

func (e *Engine) injectCodemodeDiscovery(vm *sobek.Runtime, runCtx context.Context, threadID string, col *codemodeCollector) *codemodeDiscovery {
	d := &codemodeDiscovery{e: e, vm: vm, runCtx: runCtx, threadID: threadID, col: col}
	names := make([]string, 0)
	if e.registry != nil {
		for _, def := range e.registry.List() {
			names = append(names, def.Name)
		}
	}
	// ALL_TOOLS 名单只在脚本里提供（prompt 仅声明类型），兼容既有脚本而不付每次请求 token。
	_ = vm.Set("ALL_TOOLS", names)

	_ = vm.Set("searchTools", func(call sobek.FunctionCall) sobek.Value {
		q, opts := discoverySearchArgs(call)
		return vm.ToValue(d.search(q, opts))
	})
	_ = vm.Set("describeTool", func(call sobek.FunctionCall) sobek.Value {
		if len(call.Arguments) == 0 {
			return sobek.Undefined()
		}
		name := e.normalizeCodemodeToolName(call.Argument(0).String())
		for _, def := range d.catalog().defs {
			if def.Name == name {
				return vm.ToValue(codemodeToolInfo(def))
			}
		}
		return sobek.Undefined()
	})
	_ = vm.Set("describeNamespace", func(call sobek.FunctionCall) sobek.Value {
		if len(call.Arguments) == 0 {
			return sobek.Undefined()
		}
		info, ok := d.namespaceInfo(call.Argument(0).String())
		if !ok {
			return sobek.Undefined()
		}
		return vm.ToValue(info)
	})
	_ = vm.Set("api", func(call sobek.FunctionCall) sobek.Value {
		return d.api(call)
	})
	return d
}

// discoverySearchArgs 解析 searchTools(query, {limit?, namespace?}) 与 api({query,...})。
func discoverySearchArgs(call sobek.FunctionCall) (string, map[string]any) {
	if len(call.Arguments) == 0 {
		return "", nil
	}
	if s, ok := codemodeExport(call.Arguments[0]).(string); ok {
		var opts map[string]any
		if len(call.Arguments) > 1 {
			opts, _ = codemodeExport(call.Arguments[1]).(map[string]any)
		}
		return s, opts
	}
	m, _ := codemodeExport(call.Arguments[0]).(map[string]any)
	q, _ := m["query"].(string)
	return q, m
}

func (d *codemodeDiscovery) catalog() codemodeCatalog { return d.e.codemodeCatalog() }

// search 用 BM25 在 name/description/parameters/namespace 字段上排序，默认返回 8 条，
// 空 query 返回全部（可按 namespace 过滤）。
func (d *codemodeDiscovery) search(query string, opts map[string]any) []map[string]any {
	c := d.catalog()
	limit := codemodeDefaultSearchLimit
	within := ""
	if opts != nil {
		if n, ok := opts["limit"].(float64); ok && n > 0 {
			limit = int(n)
		}
		if ns, ok := opts["namespace"].(string); ok {
			within = ns
		}
	}
	pool := c.defs
	var allowed map[string]bool
	if within != "" {
		allowed = map[string]bool{}
		for nsName := range c.aliases {
			if looseCodemodeName(within) == looseCodemodeName(nsName) {
				allowed[nsName] = true
			}
		}
		if ns, ok := c.namespaceBy(within); ok {
			allowed[ns.Name] = true
		}
		filtered := pool[:0]
		for _, def := range pool {
			if def.Namespace != nil && allowed[def.Namespace.Name] {
				filtered = append(filtered, def)
			}
		}
		pool = filtered
	}
	if strings.TrimSpace(query) == "" {
		out := make([]map[string]any, 0, len(pool))
		for _, def := range pool {
			out = append(out, codemodeToolInfo(def))
		}
		return out
	}
	docs := make([]tools.SearchDocument, 0, len(pool))
	for _, def := range pool {
		doc := tools.SearchDocument{Name: def.Name, Text: tools.ToolSearchText(def)}
		// 同一 namespace 内所有候选共享 namespace 文本，纳入只会抬高全部候选、无区分度。
		if within == "" && def.Namespace != nil {
			if ns, ok := c.nsMap[def.Namespace.Name]; ok {
				doc.NamespaceText = strings.Join([]string{ns.Name, ns.Description, ns.Instructions}, " ")
			}
		}
		docs = append(docs, doc)
	}
	ranked := tools.RankDocuments(query, docs, limit)
	byName := make(map[string]tools.ToolDef, len(pool))
	for _, def := range pool {
		byName[def.Name] = def
	}
	out := make([]map[string]any, 0, len(ranked))
	for _, name := range ranked {
		if def, ok := byName[name]; ok {
			out = append(out, codemodeToolInfo(def))
		}
	}
	return out
}

func (d *codemodeDiscovery) namespaceInfo(name string) (map[string]any, bool) {
	c := d.catalog()
	ns, ok := c.namespaceBy(name)
	if !ok {
		return nil, false
	}
	toolsIn := c.toolsOf(ns.Name)
	names := make([]string, 0, len(toolsIn))
	for _, t := range toolsIn {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	info := map[string]any{"name": ns.Name, "tools": names}
	if ns.Description != "" {
		info["description"] = ns.Description
	}
	if ns.Instructions != "" {
		info["instructions"] = ns.Instructions
	}
	return info, true
}

func (d *codemodeDiscovery) api(call sobek.FunctionCall) sobek.Value {
	vm := d.vm
	p, resolve, reject := vm.NewPromise()
	fail := func(msg string) sobek.Value {
		_ = reject(codemodeJSError(vm, msg))
		return vm.ToValue(p)
	}
	if len(call.Arguments) == 0 || sobek.IsUndefined(call.Arguments[0]) || sobek.IsNull(call.Arguments[0]) {
		return fail("codemode: api requires a tool name or {query}/{namespace}")
	}
	first := call.Arguments[0]
	if typeofValue(vm, first) == "object" {
		m, _ := codemodeExport(first).(map[string]any)
		if m == nil {
			return fail("codemode: api object form requires {query}, {namespace} or {tool,args}")
		}
		if q, ok := m["query"].(string); ok {
			return d.apiDiscover(p, resolve, reject, q, m)
		}
		if ns, ok := m["namespace"].(string); ok {
			return d.apiNamespace(p, resolve, reject, ns)
		}
		if tn, ok := m["tool"].(string); ok {
			return d.apiCall(p, resolve, reject, tn, argsJSONOf(m["args"]))
		}
		return fail("codemode: api object form requires {query}, {namespace} or {tool,args}")
	}
	name := first.String()
	argsJSON := "{}"
	if len(call.Arguments) > 1 && !sobek.IsUndefined(call.Arguments[1]) && !sobek.IsNull(call.Arguments[1]) {
		b, err := json.Marshal(codemodeExport(call.Arguments[1]))
		if err != nil {
			return fail(fmt.Sprintf("codemode: api(%s) args are not JSON-serializable: %v", name, err))
		}
		argsJSON = string(b)
	}
	return d.apiCall(p, resolve, reject, name, argsJSON)
}

func argsJSONOf(v any) string {
	if v == nil {
		return "{}"
	}
	if b, err := json.Marshal(v); err == nil {
		return string(b)
	}
	return "{}"
}

func (d *codemodeDiscovery) apiCall(p *sobek.Promise, resolve, reject func(any) error, name, argsJSON string) sobek.Value {
	vm := d.vm
	normalized := d.e.normalizeCodemodeToolName(name)
	if def, ok := d.e.registry.Get(normalized); ok {
		_ = resolve(d.e.codDispatch(vm, d.runCtx, d.threadID, def.Name, argsJSON, d.col))
		return vm.ToValue(p)
	}
	c := d.catalog()
	if pending := c.pendingFor(name); pending != nil {
		// 等待不占用 VM：返回 Promise 后脚本可继续执行其它语句（pi executePending 口径）。
		d.enqueue(pending, reject, func() {
			d.apiCallAfterPending(resolve, reject, name, argsJSON)
		})
		return vm.ToValue(p)
	}
	_ = reject(codemodeJSError(vm, fmt.Sprintf("codemode: unknown tool %q (use searchTools or api({query}) to discover tools)", name)))
	return vm.ToValue(p)
}

// apiCallAfterPending 在 pending namespace settled 后再解析名字，并对连接失败/超时/无此工具给出明确报错。
func (d *codemodeDiscovery) apiCallAfterPending(resolve, reject func(any) error, name, argsJSON string) {
	normalized := d.e.normalizeCodemodeToolName(name)
	if def, ok := d.e.registry.Get(normalized); ok {
		_ = resolve(d.e.codDispatch(d.vm, d.runCtx, d.threadID, def.Name, argsJSON, d.col))
		return
	}
	// 名字本身 naming 了一个 namespace（如 api("mcp_docs")）且无工具同名：回 namespace 信息。
	if info, ok := d.namespaceInfo(name); ok {
		_ = resolve(codemodeJSONString(info))
		return
	}
	_ = reject(codemodeJSError(d.vm, fmt.Sprintf("codemode: tool %q is not available after the namespace settled", name)))
}

func (d *codemodeDiscovery) apiDiscover(p *sobek.Promise, resolve, reject func(any) error, query string, opts map[string]any) sobek.Value {
	vm := d.vm
	ns, _ := opts["namespace"].(string)
	c := d.catalog()
	if ns != "" {
		if pending := c.pendingFor(ns); pending != nil && len(c.toolsOf(pending.Namespace.Name)) == 0 {
			d.enqueue(pending, reject, func() {
				_ = resolve(codemodeJSONString(d.search(query, opts)))
			})
			return vm.ToValue(p)
		}
	}
	_ = resolve(codemodeJSONString(d.search(query, opts)))
	return vm.ToValue(p)
}

func (d *codemodeDiscovery) apiNamespace(p *sobek.Promise, resolve, reject func(any) error, ns string) sobek.Value {
	vm := d.vm
	c := d.catalog()
	if pending := c.pendingFor(ns); pending != nil && len(c.toolsOf(pending.Namespace.Name)) == 0 {
		d.enqueue(pending, reject, func() {
			info, ok := d.namespaceInfo(ns)
			if !ok {
				_ = reject(codemodeJSError(vm, fmt.Sprintf("codemode: no namespace named %q", ns)))
				return
			}
			_ = resolve(codemodeJSONString(info))
		})
		return vm.ToValue(p)
	}
	info, ok := d.namespaceInfo(ns)
	if !ok {
		_ = reject(codemodeJSError(vm, fmt.Sprintf("codemode: no namespace named %q", ns)))
		return vm.ToValue(p)
	}
	_ = resolve(codemodeJSONString(info))
	return vm.ToValue(p)
}

func (d *codemodeDiscovery) enqueue(ns *tools.PendingNamespace, reject func(any) error, action func()) {
	d.pending = append(d.pending, &codemodePendingCall{
		ns:       ns,
		deadline: time.Now().Add(codemodePendingWait),
		reject:   reject,
		action:   action,
	})
}

// pump 在外层 RunString 把控制权交回 Go 后驱动 pending 调用：
// 等 namespace settled 或 60s 到期，再在主 goroutine 上解析 Promise 并排空 jobs，
// 既保证 sobek 单 goroutine 约束，也不阻塞脚本里不依赖该 namespace 的其它逻辑。
func (d *codemodeDiscovery) pump(outer *sobek.Promise) {
	if d == nil || len(d.pending) == 0 {
		return
	}
	for outer.State() == sobek.PromiseStatePending && len(d.pending) > 0 && d.runCtx.Err() == nil {
		var wait <-chan struct{}
		soonest := time.Time{}
		for _, c := range d.pending {
			if wait == nil && c.ns != nil && c.ns.Ready() != nil {
				wait = c.ns.Ready()
			}
			if soonest.IsZero() || c.deadline.Before(soonest) {
				soonest = c.deadline
			}
		}
		var timer *time.Timer
		if !soonest.IsZero() {
			timer = time.NewTimer(time.Until(soonest))
		}
		var timerC <-chan time.Time
		if timer != nil {
			timerC = timer.C
		}
		select {
		case <-d.runCtx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-wait:
		case <-timerC:
		}
		if timer != nil {
			timer.Stop()
		}
		remaining := d.pending[:0]
		for _, c := range d.pending {
			done := false
			select {
			case <-c.ns.Ready():
				done = true
			default:
			}
			switch {
			case done && c.ns.Err() != nil:
				_ = c.reject(codemodeJSError(d.vm, fmt.Sprintf("codemode: %s failed to connect: %v", c.ns.Namespace.Name, c.ns.Err())))
			case done:
				c.action()
			case !c.deadline.After(time.Now()):
				_ = c.reject(codemodeJSError(d.vm, fmt.Sprintf("codemode: %s is still connecting after %s", c.ns.Namespace.Name, codemodePendingWait)))
			default:
				remaining = append(remaining, c)
			}
		}
		d.pending = remaining
		// 触发 sobek job 队列排空，让 await 挂起的 async 函数继续执行。
		_, _ = d.vm.RunString("")
	}
}

func codemodeJSONString(v any) string {
	if b, err := json.Marshal(v); err == nil {
		return string(b)
	}
	return fmt.Sprint(v)
}

// typeofValue 区分对象型 opts 与字符串/基本值：只有 map 才走 api 的 options 分支。
func typeofValue(vm *sobek.Runtime, v sobek.Value) string {
	if v == nil {
		return "undefined"
	}
	switch codemodeExport(v).(type) {
	case map[string]any:
		return "object"
	default:
		if o := v.ToObject(vm); o != nil {
			return "other"
		}
		return "other"
	}
}
