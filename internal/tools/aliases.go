package tools

import (
	"errors"
	"fmt"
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
	"read":           `{"description":"…","path":"…","offset":1,"limit":2000}`,
	"ls":             `{"description":"…","path":"…","limit":500}`,
	"write":          `{"description":"…","path":"…","content":"…"}`,
	"edit":           `{"description":"…","path":"…","edits":[{"oldText":"<exact text>","newText":"<replacement>"}]}`,
	"exec":           `{"description":"…","cmd":"…","cwd":"…","timeout":60,"background":false}`,
	"grep":           `{"description":"…","pattern":"…","path":"…","glob":"…","ignoreCase":false,"literal":false,"context":0,"limit":100}`,
	"find":           `{"description":"…","pattern":"<glob>","path":"…","limit":1000}`,
	"ast_grep":       `{"description":"…","pattern":"…","lang":"Go","path":"…","glob":"…","limit":100} (or "rule":"<YAML>")`,
	"ast_grep_test":  `{"description":"…","rule":"<YAML>","code":"<snippet>"}`,
	"ast_grep_debug": `{"description":"…","code":"<pattern>","lang":"Go","format":"cst"}`,
	"ast_outline":    `{"description":"…","path":"…","items":"auto","view":"auto"}`,
	"spawn":          `{"description":"…","task":"…","title":"…","kind":"worker|explorer|reviewer"}`,
	"sub_list":       `{"description":"…"}`,
	"sub_steer":      `{"description":"…","subthreadId":"…","message":"…"}`,
	"sub_interrupt":  `{"description":"…","subthreadId":"…"}`,
	"ask_user":       `{"description":"…","question":"…","options":[{"label":"…","description":"…"}],"allowFreeText":false}`,
	"codemode":       `{"description":"…","code":"<JS snippet>"}`,
}

// ArgShapeTail 回参数报错尾注（未知工具回空串）。
func ArgShapeTail(toolName string) string {
	shape, ok := toolArgShapes[toolName]
	if !ok {
		return ""
	}
	return "\nExpected " + toolName + " args: " + shape
}

// toolArgAliases 是别名→正式名的归一表：弱模型常按其它 harness 的习惯传参
// （Claude Code 的 file_path/old_string、OpenClaw 的 command/timeoutSeconds），
// 原生 toolcall 路径此前直接报缺参、模型原样重试浪费轮次。正式名到场时正式名优先，
// 别名键保留在 map 里不删（argKeyList 回显与审计仍看得到模型实际传了什么）。
var toolArgAliases = map[string]map[string]string{
	"read": {
		"file_path": "path", "filepath": "path", "filePath": "path", "filename": "path",
		"start_line": "offset", "startLine": "offset", "line_offset": "offset",
		"max_lines": "limit", "maxLines": "limit",
	},
	"ls": {
		"dir": "path", "directory": "path", "file_path": "path",
		"max_entries": "limit", "maxEntries": "limit",
	},
	"write": {
		"file_path": "path", "filepath": "path", "filePath": "path", "filename": "path",
		"text": "content", "body": "content",
	},
	"edit": {
		"file_path": "path", "filepath": "path", "filePath": "path", "filename": "path",
		"old_string": "oldText", "old_str": "oldText",
		"new_string": "newText", "new_str": "newText",
	},
	"exec": {
		"command": "cmd", "script": "cmd",
		"workdir": "cwd", "working_directory": "cwd", "workingDirectory": "cwd",
		"timeoutSeconds": "timeout", "timeout_seconds": "timeout",
		"run_in_background": "background", "runInBackground": "background",
	},
	"grep": {
		"query": "pattern", "search": "pattern", "regex": "pattern",
		"file_path": "path", "dir": "path", "directory": "path",
		"case_insensitive": "ignoreCase", "caseInsensitive": "ignoreCase",
		"max_results": "limit", "maxResults": "limit",
	},
	"find": {
		"glob": "pattern", "query": "pattern",
		"dir": "path", "directory": "path", "file_path": "path",
		"max_results": "limit", "maxResults": "limit",
	},
	"ast_grep": {
		"language": "lang", "file_path": "path", "dir": "path",
		"max_results": "limit", "maxResults": "limit",
	},
	"ast_grep_test": {
		"snippet": "code",
	},
	"ast_grep_debug": {
		"pattern": "code", "language": "lang",
	},
	"ast_outline": {
		"file_path": "path", "dir": "path", "directory": "path",
	},
	"spawn": {
		"prompt": "task", "instruction": "task", "instructions": "task",
		"name": "title", "agent_type": "kind", "agentType": "kind",
	},
	"sub_steer": {
		"id": "subthreadId", "threadId": "subthreadId", "subThreadId": "subthreadId", "sub_thread_id": "subthreadId",
		"text": "message", "instruction": "message",
	},
	"sub_interrupt": {
		"id": "subthreadId", "threadId": "subthreadId", "subThreadId": "subthreadId", "sub_thread_id": "subthreadId",
	},
	"ask_user": {
		"prompt": "question", "choices": "options",
		"allow_free_text": "allowFreeText", "allow_free_input": "allowFreeText",
	},
	"codemode": {
		"script": "code",
	},
}

// NormalizeArgs 把别名键归一到正式名（原地改 map）：正式名缺席且别名到场才填，
// 正式名优先。edit 的 edits[] 项与 ask_user 的 options[] 项做一层嵌套归一。
// dispatch/后台 exec/spawn/sub_*/ask_user/codemode 各入口共用，保证口径一致；
// 文本回捞路径（textcalls）已有 command/workdir 别名，与此表同义不冲突。
func NormalizeArgs(toolName string, args map[string]any) {
	if args == nil {
		return
	}
	for alias, canonical := range toolArgAliases[toolName] {
		if _, ok := args[canonical]; ok {
			continue
		}
		if v, ok := args[alias]; ok && v != nil {
			args[canonical] = v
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
				if _, ok := obj["label"]; !ok {
					for _, alias := range []string{"text", "value", "title"} {
						if v, ok := obj[alias]; ok && v != nil {
							obj["label"] = v
							break
						}
					}
				}
				if _, ok := obj["description"]; !ok {
					if v, ok := obj["detail"]; ok && v != nil {
						obj["description"] = v
					}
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
	for alias, canonical := range map[string]string{
		"old_string": "oldText", "old_str": "oldText",
		"new_string": "newText", "new_str": "newText",
	} {
		if _, ok := obj[canonical]; ok {
			continue
		}
		if v, ok := obj[alias]; ok && v != nil {
			obj[canonical] = v
		}
	}
}
