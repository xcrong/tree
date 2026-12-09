package tools

// ToolDef 是最小工具定义。
type ToolDef struct {
	Name        string
	Description string
	ReadOnly    bool
	Parameters  map[string]any
}

// Registry 是工具注册表。
type Registry struct {
	tools map[string]ToolDef
}

// NewRegistry 返回 read/list/write/exec 最小四工具，均默认放行（无审批）。
func NewRegistry() *Registry {
	r := &Registry{tools: map[string]ToolDef{}}
	r.Register(ToolDef{Name: "read", Description: "读文件", ReadOnly: true})
	r.Register(ToolDef{Name: "list", Description: "列目录", ReadOnly: true})
	r.Register(ToolDef{Name: "write", Description: "写文件", ReadOnly: false})
	r.Register(ToolDef{Name: "exec", Description: "执行 shell 命令", ReadOnly: false})
	return r
}

// Register 注册工具。
func (r *Registry) Register(t ToolDef) {
	if r.tools == nil {
		r.tools = map[string]ToolDef{}
	}
	r.tools[t.Name] = t
}

// Get 取工具定义。
func (r *Registry) Get(name string) (ToolDef, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// List 列出全部工具。
func (r *Registry) List() []ToolDef {
	out := make([]ToolDef, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	return out
}
