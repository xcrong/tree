package tools

import (
	"context"
	"sort"
	"sync"

	"github.com/xcrong/tree/internal/domain"
)

// 暴露档位沿用 pi 的 ToolExposure 口径；零值 "" 等同 direct，避免破坏既有 ToolDef 构造。
// direct/model-only 声明进 provider Tools 与 <tools>，codemode/deferred 只经 codemode 脚本调用；
// model-only 标识编排型工具（tree 的 codemode 始终 active，不像 pi 需 MCP 激活）。
const (
	ExposureDirect    = "direct"
	ExposureModelOnly = "model-only"
	ExposureDeferred  = "deferred"
)

// Declared 表示工具是否声明给模型（buildReq 的唯一判定口径）。
func (t ToolDef) Declared() bool {
	switch t.Exposure {
	case "", ExposureDirect, ExposureModelOnly:
		return true
	default:
		return false
	}
}

// ToolNamespace groups related tools, e.g. the tools of one MCP server.
type ToolNamespace struct {
	Name         string
	Aliases      []string
	Description  string
	Instructions string
}

// PendingNamespace 是连接中的命名空间：脚本按名调用其工具时可等它 settled（最多 60s），
// 不阻塞其它脚本逻辑；按约定 Err 只在 Ready 关闭后读取，同时以 mu 保护避免误用竞争。
type PendingNamespace struct {
	Namespace ToolNamespace
	done      chan struct{}
	mu        sync.Mutex
	settled   bool
	err       error
}

// Ready 在命名空间停止 pending（工具到齐或连接失败）时关闭。
func (p *PendingNamespace) Ready() <-chan struct{} { return p.done }

// Err 返回停止 pending 的原因；nil 表示工具已注册成功。
// 应在 Ready 关闭后读取；提前读取不产生数据竞争，但可能尚未得到最终结果。
func (p *PendingNamespace) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// ToolDef 是最小工具定义。
// Handler 非 nil 时该工具是外部派生工具（如 MCP 远程工具）：引擎执行时
// 先经 Registry.ExecuteHandler 调它，handled=false 时才走内置 Execute 分发。
type ToolDef struct {
	Name        string
	Description string
	ReadOnly    bool
	Parameters  map[string]any
	Handler     func(ctx context.Context, argsJSON string) (Result, error)
	Exposure    string
	Namespace   *ToolNamespace
}

// Registry 是工具注册表。
// MCP 启动时并发注册远程工具，故以 RWMutex 保护 Register/Get/List。
type Registry struct {
	mu      sync.RWMutex
	tools   map[string]ToolDef
	pending map[string]*PendingNamespace
}

// CallDescriptionField 是所有内置工具调用的第一个参数：模型填参前先用一句话说清
// 这次调用要干什么（最好含预期结果），既是反思/梳理，也供文档流展示与统计落库。
// 执行层只读它做展示与记账，不参与工具逻辑；历史调用没有它也照常执行（兼容旧会话）。
const CallDescriptionField = "description"

// callDescriptionSchema 是 description 参数的 schema（全工具同一份文案，防漂移）。
func callDescriptionSchema() map[string]any {
	return map[string]any{
		"type":        "string",
		"description": "REQUIRED first field: one short sentence (aim ≤20 chars, never a paragraph) saying what this call does and the expected result, e.g. \"run tests, expect green\". Write it before the other arguments.",
	}
}

// injectCallDescription 给内置工具 schema 注入 description 首字段并标 required 首位。
// 只在 NewRegistry 对内置集做：MCP 远程工具 schema 归服务器所有，不注入（转发时
// 多塞未知字段可能被服务器拒），其调用没有 description 时展示/统计自然留空。
func injectCallDescription(t *ToolDef) {
	if t.Parameters == nil {
		t.Parameters = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	props, _ := t.Parameters["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		t.Parameters["properties"] = props
	}
	if _, exists := props[CallDescriptionField]; !exists {
		props[CallDescriptionField] = callDescriptionSchema()
	}
	switch req := t.Parameters["required"].(type) {
	case []string:
		for _, r := range req {
			if r == CallDescriptionField {
				return
			}
		}
		t.Parameters["required"] = append([]string{CallDescriptionField}, req...)
	case []any:
		for _, r := range req {
			if r == CallDescriptionField {
				return
			}
		}
		t.Parameters["required"] = append([]any{CallDescriptionField}, req...)
	default:
		t.Parameters["required"] = []string{CallDescriptionField}
	}
}

// NewRegistry 返回内置工具集（read/ls/write/exec/edit/spawn/sub_steer/sub_interrupt/sub_list/grep/find/ast_*/codemode），均默认放行（无审批）。
// Parameters 字段名必须与 exec.go execute 取法一致（每工具另有 description 首字段，见 injectCallDescription）：
// read{path,offset,limit}/ls{path,limit}/write{path,content}/exec{cmd,cwd,timeout,background}/edit{path,edits:[{oldText,newText}]}/spawn{title,task,kind}/sub_steer{subthreadId,message}/sub_interrupt{subthreadId}/sub_list{}/grep{pattern,path,glob,ignoreCase,literal,context,limit}/find{pattern,path,limit}/codemode{code}。
func NewRegistry() *Registry {
	r := &Registry{tools: map[string]ToolDef{}}
	r.Register(ToolDef{
		Name:        "read",
		Description: "Read the contents of a file. Supports text files and images (jpg, png, gif, webp, bmp). Images are sent as attachments. For text files, output is truncated to 2000 lines or 50KB (whichever is hit first). Use offset/limit for large files. When you need the full file, continue with offset until complete.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path":   map[string]any{"type": "string", "description": "Path to the file to read (relative or absolute)"},
				"offset": map[string]any{"type": "number", "description": "Line number to start reading from (1-indexed)"},
				"limit":  map[string]any{"type": "number", "description": "Maximum number of lines to read"},
			},
			"required": []string{"path"},
		},
	})
	r.Register(ToolDef{
		Name:        "ls",
		Description: "List directory contents. Returns entries sorted alphabetically, with '/' suffix for directories. Includes dotfiles. Output is truncated to 500 entries or 50KB (whichever is hit first).",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path":  map[string]any{"type": "string", "description": "Directory to list (default: current directory)"},
				"limit": map[string]any{"type": "number", "description": "Maximum number of entries to return (default: 500)"},
			},
		},
	})
	r.Register(ToolDef{
		Name:        "write",
		Description: "Write content to a file. Creates the file if it doesn't exist, overwrites if it does. Automatically creates parent directories.",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":     "object",
			"required": []string{"path", "content"},
			"properties": map[string]any{
				"path":    map[string]any{"type": "string", "description": "Path to the file to write (relative or absolute)"},
				"content": map[string]any{"type": "string", "description": "Content to write to the file"},
			},
		},
	})
	r.Register(ToolDef{
		Name:        "edit",
		Description: "Edit a single file using exact text replacement. Every edits[].oldText must match a unique, non-overlapping region of the original file. If two changes affect the same block or nearby lines, merge them into one edit instead of emitting overlapping edits. Do not include large unchanged regions just to connect distant changes.",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":     "object",
			"required": []string{"path", "edits"},
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "Path to the file to edit (relative or absolute)"},
				"edits": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type":     "object",
						"required": []string{"oldText", "newText"},
						"properties": map[string]any{
							"oldText": map[string]any{"type": "string", "description": "Exact text for one targeted replacement. It must be unique in the original file and must not overlap with any other edits[].oldText in the same call."},
							"newText": map[string]any{"type": "string", "description": "Replacement text for this targeted edit."},
						},
					},
					"description": "One or more targeted replacements. Each edit is matched against the original file, not incrementally. Do not include overlapping or nested edits. If two changes touch the same block or nearby lines, merge them into one edit instead.",
				},
			},
		},
	})
	r.Register(ToolDef{
		Name:        "exec",
		Description: "Run shell command(s): single string, or array of commands run serially in the same cwd (each in its own shell; cd does not persist between array items, use cwd instead). Foreground: per-command timeout via timeout seconds (default 60, max 300); pass a larger timeout explicitly (up to 300) for slow commands. Background (background=true, single command only, top-level Thread direct or codemode-nested only, SubThreads rejected): timeout is the max lifetime (default 900, max 900); returns immediately with a jobId and logPath, and when the job finishes it automatically wakes this Thread with a new turn, so do not poll — use it for finite long tasks (builds/tests/downloads/CI waits). Interactive or resident services belong in the terminal; parallel work needing mid-course judgement should go to spawn SubThreads. Foreground child-process leftovers are still killed after each command. No background daemons (&/nohup/serve) in foreground mode. Foreground output is capped at 2000 lines / 64KB (first third and last two-thirds kept, progress-bar frames collapsed); when truncated, the full output is saved to a file and its path is included in the result for read with offset/limit or grep. Background logs are capped at about 64MB (the job is killed and reported failed beyond that), and background jobs are killed when this Thread is archived or the program stops. Prefer read/list/grep/ast_grep/ast_outline for reading files; use exec only when a command or test must run",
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
		Description: "Start a SubThread and run it automatically: title=short SubThread title (falls back to truncating task), task=task text for the SubThread (required, must state goal/scope/acceptance), kind=worker|explorer|reviewer (default worker). Only creates the SubThread, touches no disk and takes no write lock, treated as read; the child model only uses the SubThreads settings (role defaults, empty inherits the parent Thread model), never pass a model here. One small task per call. The child runs asynchronously and its result is queued: the done block never interrupts your current turn, it arrives as a new turn after this turn ends (one done block per turn), so after spawning end your turn or do work that does not depend on the result — never poll, wait, or invent busywork to stall for it. When the done block arrives you must verify its artifacts with tools and continue to closure, never reply with an empty ack. Control children you spawned with sub_list/sub_steer/sub_interrupt.",
		ReadOnly:    domain.SpawnReadOnly(),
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
	// sub_* 三工具与 spawn 同门控（只下发能 spawn 的顶层 worker Thread，见 loop_req）：
	// sub_list 只读；sub_steer/sub_interrupt 改子线程走向，按写操作处理（审计+写锁口径）。
	r.Register(ToolDef{
		Name:        "sub_list",
		Description: "List the SubThreads you spawned (most recent 50) with subthreadId, title, kind, status and whether each is still running. Use it to recover ids after context compaction or to check who is still working before steering/interrupting. Read-only.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties":           map[string]any{},
		},
	})
	r.Register(ToolDef{
		Name:        "sub_steer",
		Description: "Send a course-correction message to a running SubThread you spawned. It is queued and takes effect at the child's next iteration boundary; it does not interrupt the tool batch the child is currently running. Use it when direction changes but the child should keep going. Only your own SubThreads can be steered (see sub_list for ids).",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"subthreadId": map[string]any{"type": "string", "description": "Id of your SubThread, as returned by spawn or sub_list"},
				"message":     map[string]any{"type": "string", "description": "Correction/instruction text for the SubThread"},
			},
			"required": []string{"subthreadId", "message"},
		},
	})
	r.Register(ToolDef{
		Name:        "sub_interrupt",
		Description: "Stop a running SubThread you spawned, immediately. Its terminal report still comes back through the queue as a done block (marked interrupted, arriving as a new turn after this turn ends), so you will know it stopped; partial file changes it already made remain on disk. Use it when the dispatched task is wrong or no longer needed. Only your own SubThreads can be interrupted (see sub_list for ids).",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"subthreadId": map[string]any{"type": "string", "description": "Id of your SubThread, as returned by spawn or sub_list"},
			},
			"required": []string{"subthreadId"},
		},
	})
	r.Register(ToolDef{
		Name:        "grep",
		Description: "Search file contents for a pattern. Returns matching lines with file paths and line numbers. Respects .gitignore. Output is truncated to 100 matches or 50KB (whichever is hit first). Long lines are truncated to 500 chars.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"pattern":    map[string]any{"type": "string", "description": "Search pattern (regex or literal string)"},
				"path":       map[string]any{"type": "string", "description": "Directory or file to search (default: current directory)"},
				"glob":       map[string]any{"type": "string", "description": "Filter files by glob pattern relative to path, e.g. 'src/**/*.ts'. Without '/', e.g. '*.ts', it matches file names at any depth"},
				"ignoreCase": map[string]any{"type": "boolean", "description": "Case-insensitive search (default: false)"},
				"literal":    map[string]any{"type": "boolean", "description": "Treat pattern as literal string instead of regex (default: false)"},
				"context":    map[string]any{"type": "number", "description": "Number of lines to show before and after each match (default: 0)"},
				"limit":      map[string]any{"type": "number", "description": "Maximum number of matches to return (default: 100)"},
			},
			"required": []string{"pattern"},
		},
	})
	r.Register(ToolDef{
		Name:        "find",
		Description: "Search for files by glob pattern. Returns matching file paths relative to the search directory. Respects .gitignore. Output is truncated to 1000 results or 50KB (whichever is hit first).",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "Glob pattern relative to the search directory, e.g. 'src/**/*.ts'. Without '/', e.g. '*.ts', it matches file names at any depth"},
				"path":    map[string]any{"type": "string", "description": "Directory to search in (default: current directory)"},
				"limit":   map[string]any{"type": "number", "description": "Maximum number of results (default: 1000)"},
			},
			"required": []string{"pattern"},
		},
	})
	r.Register(ToolDef{
		Name:        "ast_grep",
		Description: "Search code structurally with ast-grep (tree-sitter AST matching). Give exactly one of pattern (an AST pattern that matches whole AST nodes, not substrings) or rule (inline YAML rule with id, language and rule fields). Optional lang sets the pattern language, glob filters paths (gitignore-style, ! excludes), path sets the search directory or file (default: current directory), limit defaults to 100. Zero matches is ambiguous: ast-grep still exits 0 when the pattern/rule AST shape is wrong, so validate with ast_grep_test (test a rule on a snippet) or ast_grep_debug (inspect the parsed pattern) before searching the whole repo; for inside/has relational rules add stopBy: end. Respects ignore files. Read-only (no rewrite); output capped at 100 matches / 50KB.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "AST pattern to match whole nodes (provide exactly one of pattern or rule)"},
				"rule":    map[string]any{"type": "string", "description": "Inline YAML rule containing id, language and rule fields (provide exactly one of pattern or rule)"},
				"lang":    map[string]any{"type": "string", "description": "Language of the pattern (e.g. Go, JavaScript, Python); only used with pattern"},
				"path":    map[string]any{"type": "string", "description": "Directory or file to search (default: current directory)"},
				"glob":    map[string]any{"type": "string", "description": "Include/exclude file paths in gitignore style; prefix with ! to exclude"},
				"limit":   map[string]any{"type": "number", "description": "Maximum number of matches to return (default: 100)"},
			},
		},
	})
	r.Register(ToolDef{
		Name:        "ast_grep_test",
		Description: "Test an inline YAML ast-grep rule (id, language, rule fields) against a code snippet via stdin and return formatted matches. Zero matches returns an error because the rule likely never matched: try adding stopBy: end to inside/has relational rules. Validate a rule here before scanning the whole repository.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"rule": map[string]any{"type": "string", "description": "Inline YAML rule containing id, language and rule fields"},
				"code": map[string]any{"type": "string", "description": "Code snippet to test the rule against (passed via stdin)"},
			},
			"required": []string{"rule", "code"},
		},
	})
	r.Register(ToolDef{
		Name:        "ast_grep_debug",
		Description: "Print the tree-sitter parse tree of an ast-grep pattern for an explicitly specified lang; format is one of cst, ast, pattern, sexp (default cst). Use this to check the pattern's AST shape before searching, since zero matches with exit code 0 can also mean the pattern is wrong. Read-only.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"code":   map[string]any{"type": "string", "description": "AST pattern to inspect"},
				"lang":   map[string]any{"type": "string", "description": "Language of the pattern (required explicitly)"},
				"format": map[string]any{"type": "string", "description": "Debug tree format", "enum": []string{"cst", "ast", "pattern", "sexp"}, "default": "cst"},
			},
			"required": []string{"code", "lang"},
		},
	})
	r.Register(ToolDef{
		Name:        "ast_outline",
		Description: "Get a cheap structural map of source code before reading files, using ast-grep outline (text with 1-based line numbers): directory input shows the exported surface, file input shows local structure. Optional items (auto|structure|exports|imports|all), view (auto|names|signatures|digest|expanded), type and match regex narrow the outline. It lists structure only and does not resolve references or a call graph; use ast_grep for structural search. Output capped at 50KB.",
		ReadOnly:    true,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path":  map[string]any{"type": "string", "description": "Directory or file to outline (default: current directory)"},
				"items": map[string]any{"type": "string", "description": "Top-level items to include", "enum": []string{"auto", "structure", "exports", "imports", "all"}},
				"view":  map[string]any{"type": "string", "description": "Text presentation", "enum": []string{"auto", "names", "signatures", "digest", "expanded"}},
				"type":  map[string]any{"type": "string", "description": "Keep only top-level items of these comma-separated symbol types"},
				"match": map[string]any{"type": "string", "description": "Keep only top-level items matching this regex"},
			},
		},
	})
	// ask_user 只下发顶层 Thread（loop_req 门控）、codemode 内禁用：它挂起当前 turn 等用户决策，
	// 答案作为 toolresult 回到模型。ReadOnly=false（改变会话走向，非纯读；btw 白名单自然排除）。
	r.Register(ToolDef{
		Name:        "ask_user",
		Description: "Ask the user a decision question and wait for their answer: the turn suspends (no model rounds burned) until they pick an option or type a free-text reply, then their answer returns as this tool's result and you continue. Use ONLY for genuine decisions that are the user's to make and that block progress (product direction, destructive/irreversible choices, mutually exclusive paths with real trade-offs) — never for things you can decide, look up, or verify yourself, and never as a progress report. Give 2-4 mutually exclusive options with short labels (add a one-line description when the trade-off is not obvious); set allowFreeText when none of the options may fit. Call it alone, not in a batch with other tools. If the user instead sends a new message, the question is voided and that message takes over.",
		ReadOnly:    false,
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"question": map[string]any{"type": "string", "description": "The decision question, one or two sentences, with the context needed to choose"},
				"options": map[string]any{
					"type":        "array",
					"description": "2-4 mutually exclusive options",
					"items": map[string]any{
						"type":     "object",
						"required": []string{"label"},
						"properties": map[string]any{
							"label":       map[string]any{"type": "string", "description": "Short option label; this exact text is returned as the answer when picked"},
							"description": map[string]any{"type": "string", "description": "Optional one-line trade-off/consequence of this option"},
						},
					},
				},
				"allowFreeText": map[string]any{"type": "boolean", "description": "Also let the user type a free-text answer instead of picking an option", "default": false},
			},
			"required": []string{"question", "options"},
		},
	})
	// 描述只留固定文案并指向 <codemode> section：声明由 prompt 从注册表 schema 渲染，
	// 本处再抄一份 TS 副本必然与 section 漂移，故禁止手写副本（section 是唯一真相源）。
	r.Register(ToolDef{
		Name:        "codemode",
		Exposure:    ExposureModelOnly,
		Description: "Run a JS snippet combining many tool calls in one round trip: call codemode itself with description as the first argument (one short sentence) before code. code MUST be JS (an async function body, top-level await and return allowed), NEVER raw shell. To run shell inside, wrap it like await tools.exec({cmd:\"git status --short\"}); to run one shell command prefer exec directly instead of codemode. Nested results stay inside the snippet and only text()/console/return output comes back (throw Error to fail, exit(value) to stop early; if the script emits nothing, nested results are joined and returned). No fs/network/timers/event loop; codemode inside the snippet is rejected. The full JS surface (tools.* declarations, store/load, and discovery globals api/searchTools/describeTool/describeNamespace) is rendered in the <codemode> section of the system prompt from the registry schemas — see that section for callable tools and globals.",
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
	// 内置集全量注入 description 首字段（MCP 工具走 RegisterOrReplaceHandler，不在此列）。
	for name, def := range r.tools {
		injectCallDescription(&def)
		r.tools[name] = def
	}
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

// RegisterOrReplaceHandler 注册或原子替换带 Handler 的外部工具（MCP 重连等场景）。
// 同名内置工具（Handler 为 nil）不被覆盖，返回 false；其余情况写入并返回 true。
func (r *Registry) RegisterOrReplaceHandler(t ToolDef) bool {
	if t.Handler == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = map[string]ToolDef{}
	}
	if old, ok := r.tools[t.Name]; ok && old.Handler == nil {
		return false
	}
	r.tools[t.Name] = t
	return true
}

// UnregisterHandler 仅注销属于 namespace 的外部 Handler 工具（MCP 服务器移除/禁用）。
// 内置工具与其它命名空间的同名工具不受影响。
func (r *Registry) UnregisterHandler(name, namespace string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if def, ok := r.tools[name]; ok && def.Handler != nil &&
		def.Namespace != nil && def.Namespace.Name == namespace {
		delete(r.tools, name)
	}
}

// RegisterPending 登记一个连接中的命名空间，返回其 settled 句柄。
// 重复注册同名命名空间复用既有句柄，不重置等待者。
func (r *Registry) RegisterPending(ns ToolNamespace) *PendingNamespace {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[string]*PendingNamespace{}
	}
	if p, ok := r.pending[ns.Name]; ok {
		return p
	}
	p := &PendingNamespace{Namespace: ns, done: make(chan struct{})}
	r.pending[ns.Name] = p
	return p
}

// ResolvePending 结束等待（err 非空表示连接失败，工具不会到齐）；重复调用只保留首次结果，不重复关闭。
func (r *Registry) ResolvePending(p *PendingNamespace, err error) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.settled {
		p.mu.Unlock()
		return
	}
	p.settled = true
	p.err = err
	p.mu.Unlock()

	r.mu.Lock()
	if r.pending[p.Namespace.Name] == p {
		delete(r.pending, p.Namespace.Name)
	}
	r.mu.Unlock()
	close(p.done)
}

// PendingNamespaces 返回仍在连接中的命名空间快照（按 Name 排序）。
func (r *Registry) PendingNamespaces() []*PendingNamespace {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*PendingNamespace, 0, len(r.pending))
	for _, p := range r.pending {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Namespace.Name < out[j].Namespace.Name })
	return out
}

// Namespaces 返回已注册工具的命名空间快照（按 Name 排序）。
func (r *Registry) Namespaces() []ToolNamespace {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := map[string]ToolNamespace{}
	for _, t := range r.tools {
		if t.Namespace != nil && t.Namespace.Name != "" {
			seen[t.Namespace.Name] = *t.Namespace
		}
	}
	out := make([]ToolNamespace, 0, len(seen))
	for _, ns := range seen {
		out = append(out, ns)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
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
