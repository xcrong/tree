package prompt

import (
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

// Preamble is the thin base identity: Thread vs SubThread differs, regardless of AGENTS.md.
// Identity text and role constraints come from the single capability table in domain.
func Preamble(isThread bool, kind domain.ThreadKind) string {
	return domain.Capability(isThread, kind).Preamble
}

// ToolsSection lists the tool names actually issued this turn (caller passes the dynamically
// trimmed names: SubThreads hide spawn, explorer is read-only, etc.).
// Names are listed in the given order without pinning spawn first, to avoid implying a dispatch
// preference; empty returns empty and is skipped by Assemble. Tool details come from the
// structured definitions; only names are listed here to avoid duplication. The spawn hint is
// emitted only when spawn is actually issued this turn.
func ToolsSection(names []string) string {
	seen := map[string]bool{}
	var uniq []string
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" && !seen[n] {
			seen[n] = true
			uniq = append(uniq, n)
		}
	}
	if len(uniq) == 0 {
		return ""
	}
	hint := "(use as needed: tool definitions are authoritative)"
	if seen["spawn"] {
		hint = "(use as needed: do short work yourself, spawn only for large work, tool definitions are authoritative)"
	}
	return "<tools>\nAvailable tools: " + strings.Join(uniq, ", ") + " " + hint + "\n</tools>"
}

// DispatchRules is the parent dispatch preference: only spliced for the parent Thread worker
// (SubThreads cannot spawn children, so it would only be noise there).
// The spawn trigger is structural (deliverable shape, context cost, parallelism), never a
// wall-clock estimate: a model cannot estimate minutes, so a time threshold only invites a
// made-up number and the model rationalizes either way. Package work by independently
// verifiable deliverable rather than by technical layer, keeping each spawn prompt small and
// self-contained.
func DispatchRules() string {
	return "<dispatch>\n" +
		"- Act as the boss's secretary: triage the request first, then either close it yourself or split it into deliverable units and spawn one SubThread per unit.\n" +
		"- Default to no spawn: single-directory short commands (git status/diff/log/describe, gofmt -l, go vet, targeted go test, add/commit/tag/push) and edits confined to at most 3 related files; the parent Thread closes them directly.\n" +
		"- Spawn only when the unit can be stated and accepted on its own AND any holds: a) it is broad or long-running (full test, full build, cross-directory refactor, downloads, CI waits) so doing it inline would flood this Thread's context; b) user wants to keep chatting while work runs in background and files do not conflict (same checkout must lock file ranges); c) it needs parallel exploration (explorer<=4) or an independent verdict (reviewer).\n" +
		"- Package by deliverable, not by layer: one spawn = one independently verifiable feature/fix/question (for example, \"refund remaining team balance on delete\" includes its backend + frontend + tests as one task). Never bundle several independent features into one spawn (N independent features => N spawns); never split one feature by layer (storage, API, UI, tests belong in the same spawn).\n" +
		"- Granularity check: if the goal fits in 1-2 sentences and can be verified on its own, it is one task; if a prompt holds multiple independent features or is too large for one context, split it before spawning. Keep each spawn prompt self-contained (goal/background/paths/scope/constraints/acceptance/verification) and compact so context compaction cannot lose the goal.\n" +
		"- Same-kind 2-3 spots count as one atomic task, do not hard-split; spawn once with full goal/background/paths/scope/constraints/acceptance/verification, then end, no polling or repeated spawn.\n" +
		"- When a child returns done, you must verify its artifacts with tools and push to closure, never just ack; on failure switch plan and re-dispatch.\n" +
		"</dispatch>"
}

// Rules 按本 turn 实际下发的工具名裁剪：只读子线程（explorer/reviewer/btw）不再看到
// 自己没有的写工具名（提示词提及无权工具会诱发无效调用）。names 为空时按全量口径
// （兼容旧调用方）；调用方应传与 ToolsSection 相同的 names。
func Rules(names []string) string {
	has := func(n string) bool {
		if len(names) == 0 {
			return true
		}
		for _, x := range names {
			if x == n {
				return true
			}
		}
		return false
	}
	canWrite := has("edit") || has("write") || has("exec")
	var b strings.Builder
	b.WriteString("<rules>\n")
	b.WriteString("- Reads can be parallel, writes must be serial: issue independent reads together in one round trip and wait for all results before synthesizing; never write overlapping files concurrently in the same checkout.\n")
	// 检索/编辑一行按实际工具拼：缺哪类就不点名哪类。
	var how []string
	if has("ast_grep") || has("ast_outline") {
		how = append(how, "for structural search use ast_grep / ast_outline (validate rules with ast_grep_test and pattern shapes with ast_grep_debug)")
	}
	if has("grep") {
		if has("exec") {
			how = append(how, "for plain text use grep (fall back to rg via exec)")
		} else {
			how = append(how, "for plain text use grep")
		}
	}
	if has("read") {
		how = append(how, "then inspect with read")
	}
	if has("edit") {
		how = append(how, "small edits use edit (unique match)")
	}
	if has("write") {
		how = append(how, "new files use write")
	}
	if has("exec") {
		how = append(how, "use exec only when a command must run")
	}
	if len(how) > 0 {
		b.WriteString("- Read before editing: " + strings.Join(how, ", ") + ".\n")
	}
	if canWrite {
		b.WriteString("- Paths are anchored at CWD; a missing path defaults to Workspaces[0], cross-repo must be explicit. Tools are NOT confined to the workspace: they run with the user's OS permissions, so any path outside it (including absolute paths, .. and symlinks) is really read or written; keep inside unless the task explicitly needs otherwise, and say so when you write outside.\n")
	} else {
		b.WriteString("- Paths are anchored at CWD; a missing path defaults to Workspaces[0], cross-repo must be explicit. Tools are NOT confined to the workspace: they run with the user's OS permissions, so any path outside it (including absolute paths, .. and symlinks) is really read; keep inside unless the task explicitly needs otherwise.\n")
	}
	b.WriteString("- Do not write tests unless there is a bug; on a bug, first lock it with a minimal repro, then fix; default to targeted verification, never full suite by default.\n")
	b.WriteString("- Comments explain why only, never restate what; code is the only truth.\n")
	b.WriteString("- Unknown changes in the repo may come from another parallel Agent; do not overwrite/rollback, verify with tools when needed.\n")
	if has("edit") || has("write") {
		b.WriteString("- Use the builtin editors, ban python/Worktree; no commit/push/tag without explicit permission, leave changes uncommitted for confirmation.\n")
	}
	b.WriteString("- Reply concisely, always with explicit file paths.\n")
	b.WriteString("</rules>")
	return b.String()
}

// Cwd is the trailing current-working-directory line: multiple repos joined by commas; empty
// (skipped by Assemble) when there is no workspace.
func Cwd(ws []domain.Workspace) string {
	var paths []string
	for _, w := range ws {
		if p := strings.TrimSpace(w.Path); p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return ""
	}
	return "<cwd>\nCurrent working directory: " + strings.Join(paths, ", ") + "\n</cwd>"
}

// Assemble joins the given sections into one system message: drop empties, trim edge blank
// lines, join non-empty sections with one blank line.
// Callers pass preamble → tools → dispatch → rules → branch_context → skills →
// commands → cwd; joined into one system message because the three protocol converters merge
// multiple system messages inconsistently (anthropic extracts a single system field).
func Assemble(sections ...string) string {
	var parts []string
	for _, s := range sections {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}
