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

// NewRegistry 返回 read/list/write/exec/edit/spawn 最小六工具，均默认放行（无审批）。
// Parameters 字段名必须与 exec.go Execute 取法一致：
// read{path}/list{path}/write{path,content}/exec{cmd,cwd}/edit{path,oldString,newString,replaceAll}/spawn{title,task,kind}。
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
		Description: "写文件：新建或覆写整个文件；已存在文件的小改请用 edit",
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
		Name:        "edit",
		Description: "增量编辑已存在文件：精确匹配 oldString 并替换为 newString（默认只允许唯一匹配；replaceAll=true 才允许多处全换；newString 为空表示删除）。新建文件请用 write",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path":       map[string]any{"type": "string", "description": "文件路径，须已存在"},
				"oldString":  map[string]any{"type": "string", "description": "要匹配的原文片段，须精确一致"},
				"newString":  map[string]any{"type": "string", "description": "替换后的新片段，为空表示删除"},
				"replaceAll": map[string]any{"type": "boolean", "description": "允许多处全换，缺省 false", "default": false},
			},
			"required": []string{"path", "oldString"},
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
		Description: "开子会话并自动启动：title=子会话短标题（为空按 task 截断），task=派发给子会话的指令正文（必填），kind=worker|scout|reviewer（默认 worker）。子模型只走设置 Subagents（工种值，空继承父主模型），此处不传模型。",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"title": map[string]any{"type": "string", "description": "子会话短标题，为空按 task 截断 30 字"},
				"task":  map[string]any{"type": "string", "description": "派发给子会话的指令正文"},
				"kind":  map[string]any{"type": "string", "description": "会话类型", "enum": []string{"worker", "scout", "reviewer"}, "default": "worker"},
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
