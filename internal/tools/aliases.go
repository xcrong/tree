package tools

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// argError 标记「参数形状错」（缺参/类型错/枚举错）：dispatch 据此在错误尾部附
// 该工具的期望形状，模型一轮内自纠；运行期错误（文件不存在等）不附，避免噪声。
type argError struct{ err error }

func (e *argError) Error() string { return e.err.Error() }
func (e *argError) Unwrap() error { return e.err }

func argErrf(format string, a ...any) error {
	return &argError{err: fmt.Errorf(format, a...)}
}

// IsArgError 判错误是否为参数形状错（engine 入口附期望形状尾注用）。
func IsArgError(err error) bool {
	var ae *argError
	return errors.As(err, &ae)
}

// toolArgShapes 是各工具期望参数形状的一行说明：参数报错时附在尾部，
// 让弱模型照形状重发，而不是原样重试到轮次耗尽（Oppi/OpenClaw 轨迹教训）。
var toolArgShapes = map[string]string{
	"read":               `{"description":"…","path":"…","offset":1,"limit":2000}`,
	"ls":                 `{"description":"…","path":"…","limit":500}`,
	"write":              `{"description":"…","path":"…","content":"…"}`,
	"edit":               `{"description":"…","path":"…","edits":[{"oldText":"<exact text>","newText":"<replacement>"}]}`,
	"exec":               `{"description":"…","cmd":"…","cwd":"…","timeout":60,"background":false}`,
	"grep":               `{"description":"…","pattern":"…","path":"…","glob":"…","ignoreCase":false,"literal":false,"context":0,"limit":100}`,
	"find":               `{"description":"…","pattern":"<glob>","path":"…","limit":1000}`,
	"spawn":              `{"description":"…","task":"…","title":"…","kind":"worker|explorer|reviewer"}`,
	"sub_list":           `{"description":"…"}`,
	"sub_steer":          `{"description":"…","subthreadId":"…","message":"…"}`,
	"sub_interrupt":      `{"description":"…","subthreadId":"…"}`,
	"sub_btw":            `{"description":"…","subthreadId":"…","question":"…"}`,
	"ask_user":           `{"description":"…","question":"…","options":[{"label":"…","description":"…"}],"allowFreeText":false}`,
	"codemode":           `{"description":"…","code":"<JS snippet>"}`,
	"tree_list":          `{"description":"…"}`,
	"tree_create_branch": `{"description":"…","title":"…","path":"/abs/dir"}`,
	"tree_create_thread": `{"description":"…","branchId":"br_1","title":"…","task":"goal/scope/acceptance"}`,
	"tree_send":          `{"description":"…","threadId":"th_1","message":"…"}`,
	"tree_read":          `{"description":"…","threadId":"th_1"}`,
	"tree_interrupt":     `{"description":"…","threadId":"th_1"}`,
	"tree_archive":       `{"description":"…","threadId":"th_1","archived":true}`,
	"tree_rename_branch": `{"description":"…","branchId":"br_1","title":"…"}`,
	"tree_rename_thread": `{"description":"…","threadId":"th_1","title":"…"}`,
	"tree_pause":         `{"description":"…","threadId":"th_1"}`,
	"tree_resume":        `{"description":"…","threadId":"th_1"}`,
	"tree_set_model":     `{"description":"…","threadId":"th_1","providerId":"…","model":"…","thinkingEffort":"high"}`,
	"tree_sub_steer":     `{"description":"…","subthreadId":"th_2","message":"…"}`,
	"tree_sub_interrupt": `{"description":"…","subthreadId":"th_2"}`,
	"tree_delete_thread": `{"description":"…","threadId":"th_1","confirmed":true}`,
	"tree_delete_branch": `{"description":"…","branchId":"br_1","confirmed":true}`,
	"tree_inbox":         `{"description":"…"}`,
	"tree_stats":         `{"description":"…","days":7}`,
	"tree_search":        `{"description":"…","query":"…","limit":20}`,
	"memory_save":        `{"description":"…","text":"…"}`,
	"memory_search":      `{"description":"…","query":"…"}`,
	"memory_forget":      `{"description":"…","id":"mem_…"}`,
	"calendar_add":       `{"description":"…","at":"2027-01-01T09:00:00+08:00","text":"…","repeat":""}`,
	"calendar_list":      `{"description":"…"}`,
	"calendar_cancel":    `{"description":"…","id":"cal_…"}`,
}

// ArgShapeTail 回参数报错尾注（未知工具回空串）。
func ArgShapeTail(toolName string) string {
	shape, ok := toolArgShapes[toolName]
	if !ok {
		return ""
	}
	return "\nExpected " + toolName + " args: " + shape
}

// argAlias 是一条别名→正式名归一规则。表内顺序即优先级：正式名（非空）永远优先，
// 多个别名同时到场时靠前的赢，避免 map 迭代随机选一个执行。
type argAlias struct{ alias, canonical string }

func aliases(pairs ...string) []argAlias {
	out := make([]argAlias, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, argAlias{pairs[i], pairs[i+1]})
	}
	return out
}

// toolArgAliases 是别名→正式名的归一表：弱模型常按其它 harness 的习惯传参
// （Claude Code 的 file_path/old_string、OpenClaw 的 command/timeoutSeconds），
// 也常把相邻工具的参数名串过来——最典型的是 exec 传 codemode 的 code
// （实测反复出现：{"description":"…","code":"sed -n …"} 报 cmd missing 整轮空转）。
// 别名键保留在 map 里不删（argKeyList 回显与审计仍看得到模型实际传了什么）。
// description 故意不设任何别名：首字段口径不变，缺失仍由引擎响亮拒绝。
// 删除的 confirmed 同样不设别名：确认字段必须原样显式传，不接受近义猜测。
var toolArgAliases = map[string][]argAlias{
	"read": aliases(
		"file_path", "path", "filepath", "path", "filePath", "path", "filename", "path", "file", "path",
		"start_line", "offset", "startLine", "offset", "line_offset", "offset", "start", "offset", "from_line", "offset",
		"max_lines", "limit", "maxLines", "limit", "lines", "limit", "count", "limit",
	),
	"ls": aliases(
		"dir", "path", "directory", "path", "folder", "path", "cwd", "path", "file_path", "path",
		"max_entries", "limit", "maxEntries", "limit", "count", "limit",
	),
	"write": aliases(
		"file_path", "path", "filepath", "path", "filePath", "path", "filename", "path", "file", "path",
		"text", "content", "body", "content", "contents", "content", "data", "content",
	),
	"edit": aliases(
		"file_path", "path", "filepath", "path", "filePath", "path", "filename", "path", "file", "path",
		"changes", "edits", "replacements", "edits",
		"old_string", "oldText", "old_str", "oldText", "old", "oldText", "before", "oldText",
		"new_string", "newText", "new_str", "newText", "new", "newText", "after", "newText",
	),
	"exec": aliases(
		// code 排 command 之后：两者同到场时 command 更像本意，code 多半是串了 codemode。
		"command", "cmd", "code", "cmd", "script", "cmd",
		"shell_command", "cmd", "shellCommand", "cmd", "command_line", "cmd", "commandLine", "cmd",
		"shell", "cmd", "commands", "cmd", "cmds", "cmd",
		"workdir", "cwd", "working_directory", "cwd", "workingDirectory", "cwd", "working_dir", "cwd",
		"dir", "cwd", "directory", "cwd",
		"timeoutSeconds", "timeout", "timeout_seconds", "timeout", "timeoutSec", "timeout", "timeout_secs", "timeout",
		"run_in_background", "background", "runInBackground", "background", "async", "background", "bg", "background",
	),
	"grep": aliases(
		"query", "pattern", "search", "pattern", "regex", "pattern", "text", "pattern",
		"file_path", "path", "dir", "path", "directory", "path", "folder", "path",
		"include", "glob", "glob_pattern", "glob", "globPattern", "glob", "file_pattern", "glob",
		"case_insensitive", "ignoreCase", "caseInsensitive", "ignoreCase", "ignore_case", "ignoreCase",
		"fixed", "literal", "fixed_string", "literal", "fixedString", "literal",
		"context_lines", "context", "contextLines", "context",
		"max_results", "limit", "maxResults", "limit", "count", "limit",
	),
	"find": aliases(
		"glob", "pattern", "query", "pattern", "name_pattern", "pattern", "namePattern", "pattern", "include", "pattern",
		"dir", "path", "directory", "path", "folder", "path", "file_path", "path",
		"max_results", "limit", "maxResults", "limit", "count", "limit",
	),
	"spawn": aliases(
		"prompt", "task", "instruction", "task", "instructions", "task", "message", "task",
		"name", "title", "agent_type", "kind", "agentType", "kind", "type", "kind", "role", "kind",
	),
	"sub_steer": aliases(
		"id", "subthreadId", "threadId", "subthreadId", "subThreadId", "subthreadId", "sub_thread_id", "subthreadId", "targetId", "subthreadId",
		"text", "message", "instruction", "message", "prompt", "message",
	),
	"sub_interrupt": aliases(
		"id", "subthreadId", "threadId", "subthreadId", "subThreadId", "subthreadId", "sub_thread_id", "subthreadId", "targetId", "subthreadId",
	),
	"sub_btw": aliases(
		"id", "subthreadId", "threadId", "subthreadId", "subThreadId", "subthreadId", "sub_thread_id", "subthreadId", "targetId", "subthreadId",
		"message", "question", "query", "question", "text", "question", "prompt", "question",
	),
	"ask_user": aliases(
		"prompt", "question", "text", "question", "message", "question",
		"choices", "options",
		"allow_free_text", "allowFreeText", "allow_free_input", "allowFreeText", "freeText", "allowFreeText",
	),
	"codemode": aliases(
		"script", "code", "js", "code", "javascript", "code", "snippet", "code", "source", "code",
	),
	// Super 专属工具别名：id/name/provider/effort/q 等弱模型常见写法归一到正式名。
	"tree_create_branch": aliases(
		"name", "title",
		"dir", "path", "directory", "path", "folder", "path", "workspace", "path", "workspacePath", "path",
	),
	"tree_create_thread": aliases(
		"branch_id", "branchId", "branch", "branchId",
		"name", "title",
		"prompt", "task", "instruction", "task", "message", "task",
	),
	"tree_send": aliases(
		"id", "threadId", "targetId", "threadId", "thread_id", "threadId",
		"text", "message", "instruction", "message", "prompt", "message",
	),
	"tree_read": aliases(
		"id", "threadId", "targetId", "threadId", "thread_id", "threadId",
	),
	"tree_interrupt": aliases(
		"id", "threadId", "targetId", "threadId", "thread_id", "threadId",
	),
	"tree_archive": aliases(
		"id", "threadId", "targetId", "threadId", "thread_id", "threadId",
		"archive", "archived", "isArchived", "archived",
	),
	"tree_rename_branch": aliases(
		"id", "branchId", "branch_id", "branchId", "name", "title", "newTitle", "title", "new_title", "title",
	),
	"tree_rename_thread": aliases(
		"id", "threadId", "thread_id", "threadId", "name", "title", "newTitle", "title", "new_title", "title",
	),
	"tree_pause": aliases(
		"id", "threadId", "thread_id", "threadId",
	),
	"tree_resume": aliases(
		"id", "threadId", "thread_id", "threadId",
	),
	"tree_set_model": aliases(
		"id", "threadId", "thread_id", "threadId", "provider", "providerId", "provider_id", "providerId",
		"modelName", "model", "model_name", "model",
		"effort", "thinkingEffort", "thinking_effort", "thinkingEffort",
	),
	"tree_sub_steer": aliases(
		"id", "subthreadId", "threadId", "subthreadId", "subThreadId", "subthreadId", "sub_thread_id", "subthreadId", "targetId", "subthreadId",
		"text", "message", "instruction", "message", "prompt", "message",
	),
	"tree_sub_interrupt": aliases(
		"id", "subthreadId", "threadId", "subthreadId", "subThreadId", "subthreadId", "sub_thread_id", "subthreadId", "targetId", "subthreadId",
	),
	"tree_delete_thread": aliases(
		"id", "threadId", "thread_id", "threadId",
	),
	"tree_delete_branch": aliases(
		"id", "branchId", "branch_id", "branchId",
	),
	"tree_stats": aliases(
		"rangeDays", "days", "lookbackDays", "days", "windowDays", "days",
	),
	"tree_search": aliases(
		"q", "query", "keyword", "query", "text", "query", "max_results", "limit", "maxResults", "limit",
	),
	"memory_save": aliases(
		"content", "text", "fact", "text", "memory", "text",
	),
	"memory_search": aliases(
		"q", "query", "keyword", "query", "text", "query",
	),
	"memory_forget": aliases(
		"memoryId", "id", "entryId", "id", "memory_id", "id",
	),
	"calendar_add": aliases(
		"time", "at", "when", "at", "dueAt", "at", "due_at", "at", "date", "at", "scheduledAt", "at",
		"title", "text", "message", "text", "reminder", "text", "content", "text",
		"recurrence", "repeat", "frequency", "repeat",
	),
	"calendar_cancel": aliases(
		"calendarId", "id", "entryId", "id", "eventId", "id", "calendar_id", "id",
	),
}

// toolCanonicalFields 是各工具正式参数名（不含 description）：宽松键匹配的靶子。
// 模型把正式名写成 Cmd / branch_id / ignore_case / allow-free-text 时按
// 「去 _/-/空格 + 小写」等价归一；description 不在此列，首字段口径不放宽。
var toolCanonicalFields = map[string][]string{
	"read":               {"path", "offset", "limit"},
	"ls":                 {"path", "limit"},
	"write":              {"path", "content"},
	"edit":               {"path", "edits", "oldText", "newText"},
	"exec":               {"cmd", "cwd", "timeout", "background"},
	"grep":               {"pattern", "path", "glob", "ignoreCase", "literal", "context", "limit"},
	"find":               {"pattern", "path", "limit"},
	"spawn":              {"title", "task", "kind"},
	"sub_steer":          {"subthreadId", "message"},
	"sub_interrupt":      {"subthreadId"},
	"sub_btw":            {"subthreadId", "question"},
	"ask_user":           {"question", "options", "allowFreeText"},
	"codemode":           {"code"},
	"tree_create_branch": {"title", "path"},
	"tree_create_thread": {"branchId", "title", "task"},
	"tree_send":          {"threadId", "message"},
	"tree_read":          {"threadId"},
	"tree_interrupt":     {"threadId"},
	"tree_archive":       {"threadId", "archived"},
	"tree_rename_branch": {"branchId", "title"},
	"tree_rename_thread": {"threadId", "title"},
	"tree_pause":         {"threadId"},
	"tree_resume":        {"threadId"},
	"tree_set_model":     {"threadId", "providerId", "model", "thinkingEffort"},
	"tree_sub_steer":     {"subthreadId", "message"},
	"tree_sub_interrupt": {"subthreadId"},
	"tree_delete_thread": {"threadId", "confirmed"},
	"tree_delete_branch": {"branchId", "confirmed"},
	"tree_stats":         {"days"},
	"tree_search":        {"query", "limit"},
	"memory_save":        {"text"},
	"memory_search":      {"query"},
	"memory_forget":      {"id"},
	"calendar_add":       {"at", "text", "repeat"},
	"calendar_cancel":    {"id"},
}

// looseArgKey 把参数键压成宽松比较形：小写并去掉 _/-/空格。
func looseArgKey(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	k = strings.ReplaceAll(k, "_", "")
	k = strings.ReplaceAll(k, "-", "")
	k = strings.ReplaceAll(k, " ", "")
	return k
}

// argValueUsable 判一个参数值能否当正式值用：nil 与空串视同没传
// （模型常先占位 cmd:"" 再把真命令写进 code，空占位不该挡住别名）。
// false/0 是合法正式值（background/archived/offset），不在此列。
func argValueUsable(v any) bool {
	if v == nil {
		return false
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
		return false
	}
	return true
}

// fillCanonical 在正式名缺席/为空时用候选值填入；正式名已有可用值则不动（正式名优先）。
func fillCanonical(args map[string]any, canonical string, v any) {
	if !argValueUsable(v) {
		return
	}
	if cur, ok := args[canonical]; ok && argValueUsable(cur) {
		return
	}
	args[canonical] = v
}

// NormalizeArgs 把别名键归一到正式名（原地改 map）：正式名非空优先，别名按表序填空；
// 正式名/别名的大小写与下划线变体（Cmd、branch_id、timeout-seconds）同样归一。
// edit 的 edits[] 项与 ask_user 的 options[] 项做一层嵌套归一。
// dispatch/后台 exec/spawn/sub_*/ask_user/codemode/Super 各入口共用，保证口径一致；
// 文本回捞路径（textcalls）已有 command/workdir 别名，与此表同义不冲突——
// 无显式工具名时 code 仍推断 codemode，只有显式 exec 的 code 才归一成 cmd。
func NormalizeArgs(toolName string, args map[string]any) {
	if args == nil {
		return
	}
	// 宽松键索引：loose 形 → 实际键列表（排序后确定性遍历）。
	loose := map[string][]string{}
	for k := range args {
		lk := looseArgKey(k)
		loose[lk] = append(loose[lk], k)
	}
	for lk := range loose {
		sort.Strings(loose[lk])
	}
	lookup := func(key string) (any, bool) {
		if v, ok := args[key]; ok && argValueUsable(v) {
			return v, true
		}
		for _, actual := range loose[looseArgKey(key)] {
			if v := args[actual]; argValueUsable(v) {
				return v, true
			}
		}
		if v, ok := args[key]; ok {
			return v, true
		}
		return nil, false
	}
	// 先宽松正式名（Cmd→cmd），再按表序别名（command/code/script→cmd）。
	for _, canonical := range toolCanonicalFields[toolName] {
		if v, ok := lookup(canonical); ok {
			fillCanonical(args, canonical, v)
		}
	}
	for _, rule := range toolArgAliases[toolName] {
		if v, ok := lookup(rule.alias); ok {
			fillCanonical(args, rule.canonical, v)
		}
	}
	switch toolName {
	case "edit":
		normalizeEditItems(args["edits"])
	case "ask_user":
		if opts, ok := args["options"].([]any); ok {
			for _, item := range opts {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				for _, alias := range []string{"text", "value", "title", "name"} {
					if v, ok := obj[alias]; ok {
						fillCanonical(obj, "label", v)
						break
					}
				}
				if v, ok := obj["detail"]; ok {
					fillCanonical(obj, "description", v)
				}
			}
		}
	}
}

func normalizeEditItems(raw any) {
	switch v := raw.(type) {
	case []any:
		for _, item := range v {
			if obj, ok := item.(map[string]any); ok {
				normalizeEditItem(obj)
			}
		}
	case map[string]any:
		normalizeEditItem(v)
	}
}

func normalizeEditItem(obj map[string]any) {
	for _, rule := range aliases(
		"old_string", "oldText", "old_str", "oldText", "old", "oldText", "before", "oldText", "find", "oldText",
		"new_string", "newText", "new_str", "newText", "new", "newText", "after", "newText", "replace", "newText",
	) {
		if v, ok := obj[rule.alias]; ok {
			fillCanonical(obj, rule.canonical, v)
		}
	}
	// 嵌套项的正式名宽松变体（old_text/new_text）同样归一。
	for _, canonical := range []string{"oldText", "newText"} {
		for k, v := range obj {
			if looseArgKey(k) == looseArgKey(canonical) {
				fillCanonical(obj, canonical, v)
			}
		}
	}
}
