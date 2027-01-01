package tools

// registry_super.go：Super Tree 专属工具的 schema 注册（与 registry.go 同包拆文件防超行）。
// 参数形状与 engine/supertree.go 的受理取法一致；description 首字段由 NewRegistry 统一注入。

func superToolParams(props map[string]any, required ...string) map[string]any {
	p := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           props,
	}
	if len(required) > 0 {
		p["required"] = required
	}
	return p
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func registerSuperTools(r *Registry) {
	r.Register(ToolDef{
		Name:        "tree_list",
		Description: "List the whole board — complete and not truncated: all Branches (id/title/path/threadCount) and every unarchived Thread/SubThread (id/branchId/parentId/title/kind/status/needsUser/unread/latest recap or summary tail). Archived threads are excluded; use tree_search to find those. Call this first to see what exists and what is running before dispatching. Super Tree only.",
		ReadOnly:    true,
		Parameters:  superToolParams(map[string]any{}),
	})
	r.Register(ToolDef{
		Name:        "tree_create_branch",
		Description: "Create a Branch bound to a folder. title is required; path is optional — when given it must be an existing absolute directory path, when omitted the Branch is unbound and its Threads run in a temporary workspace. Returns the new branchId. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"title": strProp("Branch title, short and descriptive"),
			"path":  strProp("Optional absolute path of an existing directory to bind"),
		}, "title"),
	})
	r.Register(ToolDef{
		Name:        "tree_create_thread",
		Description: "Create a top-level Thread in a Branch and start it immediately with task as its first instruction. The Thread cannot see this conversation, so task must be self-contained: goal, scope (paths/files), constraints, and acceptance criteria (how completion is verified). Returns the new threadId; the Thread runs asynchronously and its outcomes (completion, failure, needs-user) are pushed back to you as done blocks — do not poll. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"branchId": strProp("Branch id from tree_list or tree_create_branch"),
			"title":    strProp("Short Thread title"),
			"task":     strProp("Self-contained first instruction: goal, scope, constraints, acceptance criteria"),
		}, "branchId", "title", "task"),
	})
	r.Register(ToolDef{
		Name:        "tree_send",
		Description: "Send a message to an existing Thread or SubThread: queued into its current turn at the next iteration boundary when running, or starts a new turn when idle/finished. Use it to steer, answer, or assign follow-up work. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"threadId": strProp("Target Thread/SubThread id from tree_list"),
			"message":  strProp("Message text; be specific about what to do and how to verify"),
		}, "threadId", "message"),
	})
	r.Register(ToolDef{
		Name:        "tree_read",
		Description: "Read one Thread/SubThread's state: status, needsUser/unread, summary, latest recap, and a bounded excerpt of its most recent messages (summaries only, never the full transcript). Use it to check progress or diagnose a failure before steering. Super Tree only.",
		ReadOnly:    true,
		Parameters: superToolParams(map[string]any{
			"threadId": strProp("Thread/SubThread id from tree_list"),
		}, "threadId"),
	})
	r.Register(ToolDef{
		Name:        "tree_interrupt",
		Description: "Interrupt a running Thread (including its SubThreads) or a single SubThread, immediately. Partial changes already made stay on disk. Confirm with the user first when interrupting work you did not dispatch. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"threadId": strProp("Thread/SubThread id from tree_list"),
		}, "threadId"),
	})
	r.Register(ToolDef{
		Name:        "tree_archive",
		Description: "Archive (archived=true) or unarchive (archived=false) a Thread/SubThread. Archiving interrupts it and hides it from the sidebar; it is reversible, so prefer it over tree_delete_thread when in doubt. Confirm with the user before archiving work that may still matter. Super Tree itself cannot be archived. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"threadId": strProp("Thread/SubThread id from tree_list"),
			"archived": map[string]any{"type": "boolean", "description": "true to archive, false to unarchive"},
		}, "threadId", "archived"),
	})
	r.Register(ToolDef{
		Name:        "tree_rename_branch",
		Description: "Rename a Branch. The new title shows in the sidebar immediately. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"branchId": strProp("Branch id from tree_list"),
			"title":    strProp("New Branch title, short and descriptive"),
		}, "branchId", "title"),
	})
	r.Register(ToolDef{
		Name:        "tree_rename_thread",
		Description: "Rename a Thread or SubThread. The new title shows in the sidebar immediately. Super Tree's own title is fixed and cannot be renamed. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"threadId": strProp("Thread/SubThread id from tree_list"),
			"title":    strProp("New title, short and descriptive"),
		}, "threadId", "title"),
	})
	r.Register(ToolDef{
		Name:        "tree_pause",
		Description: "Pause a running Thread or SubThread at its next iteration boundary (cooperative: the current step finishes, then status becomes paused; SubThreads of a paused Thread keep running). Resume later with tree_resume. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"threadId": strProp("Thread/SubThread id from tree_list"),
		}, "threadId"),
	})
	r.Register(ToolDef{
		Name:        "tree_resume",
		Description: "Resume a paused/suspended Thread or SubThread; a new turn continues from its persisted history. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"threadId": strProp("Thread/SubThread id from tree_list"),
		}, "threadId"),
	})
	r.Register(ToolDef{
		Name:        "tree_set_model",
		Description: "Switch a top-level Thread's provider/model/thinking effort, exactly like the UI bottom bar (Super Tree itself included; SubThreads cannot be switched — their models live in Settings). providerId must be an existing usable provider; model is free-form; thinkingEffort omitted keeps the current value, empty string clears it to auto. A running turn keeps its current model; the next turn uses the new binding. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"threadId":       strProp("Top-level Thread id from tree_list (may be Super Tree itself)"),
			"providerId":     strProp("Provider id to bind; empty unbinds (then model must be empty)"),
			"model":          strProp("Model name under that provider; empty uses the provider default"),
			"thinkingEffort": strProp("Optional thinking effort (e.g. off/low/medium/high); omit to keep, empty string to clear to auto"),
		}, "threadId", "providerId", "model"),
	})
	r.Register(ToolDef{
		Name:        "tree_sub_steer",
		Description: "Steer any SubThread across Threads (not only ones you dispatched — you never spawn): the message takes effect at its next iteration boundary. Finished/archived SubThreads cannot be steered; send follow-up work to the parent Thread with tree_send instead. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"subthreadId": strProp("SubThread id from tree_list"),
			"message":     strProp("Course correction; be specific about what to change"),
		}, "subthreadId", "message"),
	})
	r.Register(ToolDef{
		Name:        "tree_sub_interrupt",
		Description: "Interrupt any running SubThread across Threads immediately; partial changes stay on disk and the terminal report is queued to its parent Thread. Confirm with the user first when interrupting work you did not dispatch. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"subthreadId": strProp("SubThread id from tree_list"),
		}, "subthreadId"),
	})
	r.Register(ToolDef{
		Name:        "tree_delete_thread",
		Description: "Permanently delete a Thread (with its SubThreads) or a single SubThread. IRREVERSIBLE: you MUST first ask the user via ask_user and get explicit confirmation for this exact target, then pass confirmed=true; calls without it are refused. Running targets are refused — interrupt/archive first or wait. Prefer tree_archive (reversible) when in doubt. Super Tree itself cannot be deleted. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"threadId":  strProp("Thread/SubThread id from tree_list"),
			"confirmed": map[string]any{"type": "boolean", "description": "Must be true, and only after the user explicitly confirmed this deletion via ask_user"},
		}, "threadId", "confirmed"),
	})
	r.Register(ToolDef{
		Name:        "tree_delete_branch",
		Description: "Permanently delete a Branch with all its Threads/SubThreads. IRREVERSIBLE: you MUST first ask the user via ask_user and get explicit confirmation for this exact Branch, then pass confirmed=true; calls without it are refused. Branches with running Threads are refused. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"branchId":  strProp("Branch id from tree_list"),
			"confirmed": map[string]any{"type": "boolean", "description": "Must be true, and only after the user explicitly confirmed this deletion via ask_user"},
		}, "branchId", "confirmed"),
	})
	r.Register(ToolDef{
		Name:        "tree_inbox",
		Description: "List what needs the user: Threads waiting on a decision (needsUser, with the pending question) first, then unread finished results newest first. Bounded; Super Tree itself is excluded. Super Tree only.",
		ReadOnly:    true,
		Parameters:  superToolParams(map[string]any{}),
	})
	r.Register(ToolDef{
		Name:        "tree_stats",
		Description: "Tool/model usage summary over the last days (default 7, clamped 1..90): total calls, errors, error rate, top tools and top models. Bounded summary, not raw rows. Super Tree only.",
		ReadOnly:    true,
		Parameters: superToolParams(map[string]any{
			"days": map[string]any{"type": "number", "description": "Lookback window in days, 1..90 (default 7)"},
		}),
	})
	r.Register(ToolDef{
		Name:        "tree_search",
		Description: "Search Threads/SubThreads — archived ones included, they are not in tree_list — by substring (case-insensitive) across title, summary, latest recap, and message text of already-loaded threads; returns bounded hits with threadId/title/field/snippet. Use it to find past or archived work before dispatching duplicates, then tree_read a hit for detail. Super Tree only.",
		ReadOnly:    true,
		Parameters: superToolParams(map[string]any{
			"query": strProp("Substring to search for"),
			"limit": map[string]any{"type": "number", "description": "Max hits, 1..50 (default 20)"},
		}, "query"),
	})
	r.Register(ToolDef{
		Name:        "memory_save",
		Description: "Save one durable fact or user preference to long-term memory (survives restarts, shown to you in future turns). One fact per call, concise and self-contained; do not save transient task state. Hard limits apply and are reported when hit. Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"text": strProp("The fact/preference to remember, one concise statement"),
		}, "text"),
	})
	r.Register(ToolDef{
		Name:        "memory_search",
		Description: "Search long-term memory by substring (case-insensitive); empty query lists recent entries. Returns entry ids usable with memory_forget. Super Tree only.",
		ReadOnly:    true,
		Parameters: superToolParams(map[string]any{
			"query": strProp("Substring to search for; omit to list recent entries"),
		}),
	})
	r.Register(ToolDef{
		Name:        "memory_forget",
		Description: "Delete one long-term memory entry by id (from memory_search). Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"id": strProp("Memory entry id from memory_search"),
		}, "id"),
	})
	r.Register(ToolDef{
		Name:        "calendar_add",
		Description: "Schedule a reminder/follow-up: at the given time you are woken with a done block carrying the text, so write it as an instruction to your future self. at must be RFC3339 in the future (include timezone offset); repeat is \"\" (once), \"daily\", or \"weekly\". Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"at":     strProp("Due time, RFC3339 with timezone, e.g. 2027-01-01T09:00:00+08:00"),
			"text":   strProp("Reminder text / instruction for when it fires"),
			"repeat": map[string]any{"type": "string", "description": "Repeat cadence", "enum": []string{"", "daily", "weekly"}, "default": ""},
		}, "at", "text"),
	})
	r.Register(ToolDef{
		Name:        "calendar_list",
		Description: "List scheduled calendar reminders (id/at/text/repeat), soonest first. Super Tree only.",
		ReadOnly:    true,
		Parameters:  superToolParams(map[string]any{}),
	})
	r.Register(ToolDef{
		Name:        "calendar_cancel",
		Description: "Cancel one scheduled calendar reminder by id (from calendar_list). Super Tree only.",
		ReadOnly:    false,
		Parameters: superToolParams(map[string]any{
			"id": strProp("Calendar entry id from calendar_list"),
		}, "id"),
	})
}
