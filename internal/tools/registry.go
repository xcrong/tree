package tools

import (
	"context"
	"sort"
	"sync"
)

// ToolDef 是最小工具定义。
// Handler 非 nil 时该工具是外部派生工具（如 MCP 远程工具）：引擎执行时
// 先经 Registry.ExecuteHandler 调它，handled=false 时才走内置 Execute 分发。
type ToolDef struct {
	Name        string
	Description string
	ReadOnly    bool
	Parameters  map[string]any
	Handler     func(ctx context.Context, argsJSON string) (Result, error)
}

// Registry 是工具注册表。
// MCP 启动时并发注册远程工具，故以 RWMutex 保护 Register/Get/List。
type Registry struct {
	mu    sync.RWMutex
	tools map[string]ToolDef
}

// NewRegistry 返回 read/list/write/exec/edit/spawn/grep 七工具，均默认放行（无审批）。
// Parameters 字段名必须与 exec.go Execute 取法一致：
// read{path,offset,limit}/list{path}/write{path,content}/exec{cmd,cwd}/edit{path,oldString,newString,replaceAll}/spawn{title,task,kind}/grep{pattern,path,limit}。
func NewRegistry() *Registry {
	r := &Registry{tools: map[string]ToolDef{}}
	r.Register(ToolDef{
		Name:        "read",
		Description: "读文件（只读）：默认按行分页，大文件用 offset/limit 分段读。相对路径锚到 Workspace 根，跨仓须显式指路径；改前先读",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path":   map[string]any{"type": "string", "description": "文件路径，相对路径锚到可写 Workspace"},
				"offset": map[string]any{"type": "integer", "description": "起始行（0-based），缺省0", "default": 0},
				"limit":  map[string]any{"type": "integer", "description": "按行取多少行，缺省2000，上限5000", "default": 2000},
			},
			"required": []string{"path"},
		},
	})
	r.Register(ToolDef{
		Name:        "list",
		Description: "列目录（只读）：目录名带/后缀，一行一个。缺省列 Workspace 根，相对路径锚到 Workspace 根",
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
		Description: "写文件：新建或覆写整个文件；相对路径锚到 Workspace 根。已存在文件的小改请用 edit（增量唯一匹配），只在新建时用 write",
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
		Description: "增量编辑已存在文件：精确匹配 oldString 并替换为 newString（默认只允许唯一匹配；replaceAll=true 才允许多处全换；newString 为空表示删除）。相对路径锚到 Workspace 根；只做已存在文件的小改，新建文件请用 write",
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
		Description: "执行 shell 命令：cwd 缺省为 Workspace 根，跨仓须显式指 cwd。优先用 read/list/grep 读文件，须跑命令或测试时才用 exec",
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
		Description: "开子会话并自动启动：title=子会话短标题（为空按 task 截断），task=派发给子会话的任务正文（必填，须写清目标/范围/验收标准），kind=worker|scout|reviewer（默认 worker）。只建会话不碰盘、不拿写锁，按读处理；子模型只走设置 Subagents（工种值，空继承父主模型），此处不传模型。任务必填，一次只派一个小任务；子终态会自动以 done 块带全文摘要回来唤醒你，你必须用工具验收子产物并继续推进到闭环，禁止只空回。",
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
	r.Register(ToolDef{
		Name:        "grep",
		Description: "按正则搜文件内容（只读）并返回 path:行:文本，跳过 .git/node_modules/二进制。先 grep 定位再 read 细看；缺省搜 Workspace 根，相对路径锚到 Workspace 根",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "正则表达式"},
				"path":    map[string]any{"type": "string", "description": "搜索起点文件或目录，缺省为 Workspace 根"},
				"limit":   map[string]any{"type": "integer", "description": "最多返回多少条，缺省50，上限200", "default": 50},
			},
			"required": []string{"pattern"},
		},
	})
	return r
}

// Register 注册工具。
func (r *Registry) Register(t ToolDef) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = map[string]ToolDef{}
	}
	r.tools[t.Name] = t
}

// Get 取工具定义。
func (r *Registry) Get(name string) (ToolDef, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// List 列出全部工具（按 Name 排序，稳定输出供 prompt/单测断言）。
func (r *Registry) List() []ToolDef {
	r.mu.RLock()
	out := make([]ToolDef, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ExecuteHandler 若工具带有 Handler（MCP 等外部工具）则调它并回 handled=true；
// 无 Handler 或工具不在注册表中回 handled=false，由引擎走原内置分发。
func (r *Registry) ExecuteHandler(ctx context.Context, name, argsJSON string) (Result, bool, error) {
	def, ok := r.Get(name)
	if !ok || def.Handler == nil {
		return Result{}, false, nil
	}
	res, err := def.Handler(ctx, argsJSON)
	return res, true, err
}
