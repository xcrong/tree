package engine

import (
	"fmt"
	"log/slog"
	"sort"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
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

// disabledToolsSnapshot 返回当前 atomic 快照里的禁用集合（只读，不复制；
// SetDisabledTools 每次都换新 map，故并发读安全）。
func (e *Engine) disabledToolsSnapshot() map[string]bool {
	if v := e.toolsOpts.Load(); v != nil {
		if o, ok := v.(toolsOptions); ok {
			return o.Disabled
		}
	}
	return nil
}

// ToolCatalog 返回注册表全部已注册工具（按 Name 排序），Disabled 取自当前快照；
// registry nil 回空列表。供设置页工具开关展示，与请求构建/执行点同源。
// Super 专属工具不进目录：它们是总管的固定工具面，不可禁用，设置页也不该出现。
func (e *Engine) ToolCatalog() []apicontract.ToolInfo {
	if e.registry == nil {
		return []apicontract.ToolInfo{}
	}
	disabled := e.disabledToolsSnapshot()
	defs := e.registry.List()
	out := make([]apicontract.ToolInfo, 0, len(defs))
	for _, d := range defs {
		if domain.IsSuperOnlyTool(d.Name) {
			continue
		}
		out = append(out, apicontract.ToolInfo{
			Name: d.Name, Description: d.Description,
			ReadOnly: d.ReadOnly, Disabled: disabled[d.Name],
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DisabledTools 返回当前快照的禁用名单（排序副本，含未注册名）。
func (e *Engine) DisabledTools() []string {
	disabled := e.disabledToolsSnapshot()
	out := make([]string, 0, len(disabled))
	for name, on := range disabled {
		if on {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// isToolDisabled 是请求构建、执行点与 codemode 发现面共用的唯一禁用判定。
func (e *Engine) isToolDisabled(name string) bool {
	return e.disabledToolsSnapshot()[name]
}

// enabledTools 返回注册表里未被配置禁用的工具（按 Name 排序）：
// codemode 发现面与 <codemode> 声明共用此判定，避免列出或解释已禁工具。
// Super 专属工具同样排除：发现面不向普通 Thread 暴露总管调度工具。
func (e *Engine) enabledTools() []tools.ToolDef {
	if e.registry == nil {
		return nil
	}
	var out []tools.ToolDef
	for _, d := range e.registry.List() {
		if !e.isToolDisabled(d.Name) && !domain.IsSuperOnlyTool(d.Name) {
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
