package engine

import (
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/tools"
)

// toolsOptions 是 [tools] 配置的运行时快照（atomic.Value 存 toolsOptions 值）：
// 请求构建、执行点与 codemode 发现面统一读同一快照，避免三处判定漂移。
type toolsOptions struct {
	Disabled map[string]bool
}

// SetDisabledTools 设置被配置禁用的工具名单（nil/空=全放行）。
// 语义同 pi-roam「Switched off means refused」：下一次请求工具消失，
// 模型既有调用被拒，已在执行中的调用允许跑完。未注册的名字仍按名禁用
// （可能是尚未连接的 MCP 工具），只 warn 不拒（由 serve 从 [tools] 配置注入）。
func (e *Engine) SetDisabledTools(names []string) {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		if n == "" {
			continue
		}
		m[n] = true
		if e.registry != nil {
			if _, ok := e.registry.Get(n); !ok {
				slog.Warn("tools.disabled 含未注册工具名，仍按名禁用（可能来自尚未连接的 MCP）", "tool", n)
			}
		}
	}
	e.toolsOpts.Store(toolsOptions{Disabled: m})
}

// isToolDisabled 是请求构建、执行点与 codemode 发现面共用的唯一禁用判定。
func (e *Engine) isToolDisabled(name string) bool {
	if v := e.toolsOpts.Load(); v != nil {
		if o, ok := v.(toolsOptions); ok {
			return o.Disabled[name]
		}
	}
	return false
}

// enabledTools 返回注册表里未被配置禁用的工具（按 Name 排序）：
// codemode 发现面与 <codemode> 声明共用此判定，避免列出或解释已禁工具。
func (e *Engine) enabledTools() []tools.ToolDef {
	if e.registry == nil {
		return nil
	}
	var out []tools.ToolDef
	for _, d := range e.registry.List() {
		if !e.isToolDisabled(d.Name) {
			out = append(out, d)
		}
	}
	return out
}

// enabledNamespaces 只保留至少有一个未被禁用工具的命名空间：
// <codemode> 按 namespace 折叠展示，不能借命名空间名泄露已禁工具。
func (e *Engine) enabledNamespaces() []tools.ToolNamespace {
	if e.registry == nil {
		return nil
	}
	active := map[string]bool{}
	for _, d := range e.registry.List() {
		if !e.isToolDisabled(d.Name) && d.Namespace != nil && d.Namespace.Name != "" {
			active[d.Namespace.Name] = true
		}
	}
	var out []tools.ToolNamespace
	for _, ns := range e.registry.Namespaces() {
		if active[ns.Name] {
			out = append(out, ns)
		}
	}
	return out
}

// disabledToolResult 是顶层 toolcall 与执行点复核的拒绝结果（风格与既有工具错误一致）。
func disabledToolResult(name string) tools.Result {
	return tools.Result{Output: fmt.Sprintf("tool %s is disabled by configuration", name), IsErr: true}
}

// disabledCodemodeMessage 是 codemode 发现面/嵌套分发的拒绝文案。
func disabledCodemodeMessage(name string) string {
	return fmt.Sprintf("codemode: tools.%s is disabled by configuration", name)
}
