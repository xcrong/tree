package tools

import (
	"context"
	"sort"
	"sync"

	"github.com/xcrong/tree/internal/domain"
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

// NewRegistry 返回 read/list/write/exec/edit/spawn/grep/codemode 八工具，均默认放行（无审批）。
// Parameters 字段名必须与 exec.go Execute 取法一致：
// read{path,offset,limit}/list{path}/write{path,content}/exec{cmd,cwd,timeout,background}/edit{path,oldString,newString,replaceAll}/spawn{title,task,kind}/grep{pattern,path,limit}/codemode{code}。
func NewRegistry() *Registry {
	r := &Registry{tools: map[string]ToolDef{}}
	r.Register(ToolDef{
		Name:        "read",
		Description: "Read a file (read-only): paged by lines (default 2000, max 2000, 64KB cap), offset is 1-based like an editor. Relative paths anchor to the Workspace root; cross-repo must use explicit paths; read before editing. When output is truncated, the result includes the next offset to use.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path":   map[string]any{"type": "string", "description": "File path; relative paths anchor to the writable Workspace"},
				"offset": map[string]any{"type": "integer", "description": "Start line (1-based), default 1", "default": 1},
				"limit":  map[string]any{"type": "integer", "description": "Lines to read, default 2000, max 2000", "default": 2000},
			},
			"required": []string{"path"},
		},
	})
	r.Register(ToolDef{
		Name:        "list",
		Description: "List a directory (read-only): directory names carry a trailing /, one per line. Defaults to the Workspace root; relative paths anchor to the Workspace root. Capped at 500 entries with a truncation notice.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "Directory path, defaults to the Workspace root"},
			},
		},
	})
	r.Register(ToolDef{
		Name:        "write",
		Description: "Write a file: create or overwrite the whole file; relative paths anchor to the Workspace root. For small edits to existing files use edit (incremental unique match); use write only for new files",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path":    map[string]any{"type": "string", "description": "File path"},
				"content": map[string]any{"type": "string", "description": "File content"},
			},
			"required": []string{"path", "content"},
		},
	})
	r.Register(ToolDef{
		Name:        "edit",
		Description: "Incrementally edit an existing file: exactly match oldString and replace with newString (unique match by default; replaceAll=true allows replacing all occurrences; empty newString means deletion). Relative paths anchor to the Workspace root; only for small edits to existing files, use write for new files",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path":       map[string]any{"type": "string", "description": "File path, must already exist"},
				"oldString":  map[string]any{"type": "string", "description": "Source snippet to match, must match exactly"},
				"newString":  map[string]any{"type": "string", "description": "Replacement snippet, empty means deletion"},
				"replaceAll": map[string]any{"type": "boolean", "description": "Allow replacing all occurrences, default false", "default": false},
			},
			"required": []string{"path", "oldString"},
		},
	})
	r.Register(ToolDef{
		Name:        "exec",
		Description: "Run shell command(s): single string, or array of commands run serially in the same cwd (each in its own shell; cd does not persist between array items, use cwd instead). Foreground: per-command timeout via timeout seconds (default 60, max 300); pass a larger timeout explicitly (up to 300) for slow commands. Background (background=true, single command only, top-level Thread direct or codemode-nested only, SubThreads rejected): timeout is the max lifetime (default 900, max 900); returns immediately with a jobId and logPath, and when the job finishes it automatically wakes this Thread with a new turn, so do not poll — use it for finite long tasks (builds/tests/downloads/CI waits). Interactive or resident services belong in the terminal; parallel work needing mid-course judgement should go to spawn SubThreads. Foreground child-process leftovers are still killed after each command. No background daemons (&/nohup/serve) in foreground mode. Foreground output is capped at 2000 lines / 64KB (last lines kept); when truncated, the full output is saved to a file and its path is included in the result for read with offset/limit. Background logs are capped at about 64MB (the job is killed and reported failed beyond that), and background jobs are killed when this Thread is archived or the program stops. Prefer read/list/grep for reading files; use exec only when a command or test must run",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"cmd": map[string]any{
					"description": "Shell command string, or array of commands run serially in the same cwd",
					"anyOf": []any{
						map[string]any{"type": "string"},
						map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
				},
				"cwd":        map[string]any{"type": "string", "description": "Working directory, defaults to the Workspace root"},
				"timeout":    map[string]any{"type": "number", "description": "Foreground: per-command timeout in seconds, default 60, max 300. Background: max lifetime in seconds, default 900, max 900"},
				"background": map[string]any{"type": "boolean", "description": "Run as a background job (single command only, top-level Thread incl. codemode-nested; SubThreads rejected): returns immediately with jobId/logPath and wakes this Thread on completion; do not poll", "default": false},
			},
			"required": []string{"cmd"},
		},
	})
	// 工种白名单由 domain 派生（与 engine/providers 同一真源，防漂移）。
	kindEnum := make([]string, 0, 3)
	for _, k := range domain.AllThreadKinds() {
		kindEnum = append(kindEnum, string(k))
	}
	r.Register(ToolDef{
		Name:        "spawn",
		Description: "Start a SubThread and run it automatically: title=short SubThread title (falls back to truncating task), task=task text for the SubThread (required, must state goal/scope/acceptance), kind=worker|scout|reviewer (default worker). Only creates the SubThread, touches no disk and takes no write lock, treated as read; the child model only uses the SubThreads settings (role defaults, empty inherits the parent Thread model), never pass a model here. One small task per call; when the child finishes it returns a done block with the full summary, you must verify its artifacts with tools and continue to closure, never reply with an empty ack.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"title": map[string]any{"type": "string", "description": "SubThread short title, falls back to truncating task (30 chars)"},
				"task":  map[string]any{"type": "string", "description": "Instruction text dispatched to the SubThread"},
				"kind":  map[string]any{"type": "string", "description": "Thread kind", "enum": kindEnum, "default": string(domain.KindWorker)},
			},
			"required": []string{"task"},
		},
	})
	r.Register(ToolDef{
		Name:        "grep",
		Description: "Search file contents by regex (read-only), returning path:line:text, skipping .git/node_modules/binaries. Default 50 matching lines (max 200); context=N also shows N lines before and after each match (max 50) and those lines count toward the limit; lines longer than 500 chars are clipped with a notice. Locate with grep first, then inspect with read; defaults to the Workspace root, relative paths anchor to the Workspace root",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "Regular expression"},
				"path":    map[string]any{"type": "string", "description": "File or directory to search from, defaults to the Workspace root"},
				"limit":   map[string]any{"type": "integer", "description": "Max matching lines to return, default 50, max 200", "default": 50},
				"context": map[string]any{"type": "integer", "description": "Lines of context to show before and after each match (like rg -C), default 0, max 50; context lines count toward limit", "default": 0},
			},
			"required": []string{"pattern"},
		},
	})
	// 描述只留固定文案并指向 <codemode> section：声明由 prompt 从注册表 schema 渲染，
	// 本处再抄一份 TS 副本必然与 section 漂移，故禁止手写副本（section 是唯一真相源）。
	r.Register(ToolDef{
		Name:        "codemode",
		Description: "Run a JS snippet combining many tool calls in one round trip: code MUST be JS (an async function body, top-level await and return allowed), NEVER raw shell. To run shell inside, wrap it like await tools.exec({cmd:\"git status --short\"}); to run one shell command prefer exec directly instead of codemode. Nested results stay inside the snippet and only text()/console/return output comes back (throw Error to fail, exit(value) to stop early; if the script emits nothing, nested results are joined and returned). No fs/network/timers/event loop; codemode/spawn inside the snippet are rejected. The full JS surface (tools.* declarations, store/load, and discovery globals ALL_TOOLS/api/searchTools/describeTool/describeNamespace) is rendered in the <codemode> section of the system prompt from the registry schemas — see that section for callable tools and globals.",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"code": map[string]any{"type": "string", "description": "JS snippet body, NEVER raw shell (wrap shell like await tools.exec({cmd:\"git status --short\"})); top-level await/return allowed; see the <codemode> system section for callable tools and globals"},
			},
			"required": []string{"code"},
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
