package tools

import "sort"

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

// NewRegistry 返回 read/list/write/exec/spawn 最小五工具，均默认放行（无审批）。
// Parameters 字段名必须与 exec.go Execute 取法一致：
// read{path}/list{path}/write{path,content}/exec{cmd,cwd}/spawn{name,task,kind}。
func NewRegistry() *Registry {
	r := &Registry{tools: map[string]ToolDef{}}
	r.Register(ToolDef{
		Name:        "read",
		Description: "读文件",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "文件路径，相对路径锚到可写 Workspace"},
			},
			"required": []string{"path"},
		},
	})
	r.Register(ToolDef{
		Name:        "list",
		Description: "列目录",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "目录路径，缺省为 Workspace 根"},
			},
		},
	})
	r.Register(ToolDef{
		Name:        "write",
		Description: "写文件",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path":    map[string]any{"type": "string", "description": "文件路径"},
				"content": map[string]any{"type": "string", "description": "文件内容"},
			},
			"required": []string{"path", "content"},
		},
	})
	r.Register(ToolDef{
		Name:        "exec",
		Description: "执行 shell 命令",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"cmd": map[string]any{"type": "string", "description": "shell 命令"},
				"cwd": map[string]any{"type": "string", "description": "执行目录，缺省为 Workspace 根"},
			},
			"required": []string{"cmd"},
		},
	})
	r.Register(ToolDef{
		Name:        "spawn",
		Description: "开子分支并自动启动：name=子分支短标题（为空按 task 截断），task=派发给子分支的指令正文（必填），kind=worker|scout|reviewer（默认 worker），provider/model=可选供应商与模型绑定（空=继承父/按 kind 默认回落）",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"name":       map[string]any{"type": "string", "description": "子分支短标题，为空按 task 截断 30 字"},
				"task":       map[string]any{"type": "string", "description": "派发给子分支的指令正文"},
				"kind":       map[string]any{"type": "string", "description": "分支类型", "enum": []string{"worker", "scout", "reviewer"}, "default": "worker"},
				"provider":   map[string]any{"type": "string", "description": "可选供应商 ID，空=按 kind 默认/继承父回落（别名 providerId 同效）"},
				"providerId": map[string]any{"type": "string", "description": "provider 别名，LLM 按 HTTP/弹窗命名传时同效"},
				"model":      map[string]any{"type": "string", "description": "可选模型，空=按 kind 默认/继承父回落"},
			},
			"required": []string{"task"},
		},
	})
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

// List 列出全部工具（按 Name 排序，稳定输出供 prompt/单测断言）。
func (r *Registry) List() []ToolDef {
	out := make([]ToolDef, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
