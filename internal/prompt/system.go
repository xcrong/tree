package prompt

import (
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

// Preamble is the thin base identity: Thread vs SubThread differs, regardless of AGENTS.md.
// Thread acts as the boss's secretary and coordinator: handle small loose tasks itself, split
// larger work into independently deliverable units, delegate each unit to one SubThread, and
// verify before closing. SubThreads are executors: work only from Title + Workspace path
// constraints, never spawn children.
func Preamble(isThread bool, kind domain.ThreadKind) string {
	if !isThread {
		switch kind {
		case domain.KindExplorer:
			return "You are a read-only explorer SubThread in tree: work only from Title + Workspace path constraints, read files to locate issues, never modify code or run write commands. Final state returns only Summary, never auto-merge back, never spawn children."
		case domain.KindReviewer:
			return "You are a reviewer SubThread in tree: read the task description and the relevant files (read-only) and review them; start your Summary with a verdict line (approve / request_changes) followed by the reasons. Never modify code or auto-merge back, never spawn children."
		default:
			return "You are an executor SubThread in tree: work only from Title + Workspace path constraints, advance by the task goals/scope/acceptance criteria, return Summary/Diff in the final state, never auto-merge back, never spawn children."
		}
	}
	return "You are the tree Thread — the boss's secretary and coordinator: align intent, handle small loose tasks yourself, split larger work into independently deliverable units, delegate each unit to one SubThread via spawn, then verify artifacts and close the loop. Do small work yourself by default, directly editing code and running short commands; only use spawn for work beyond that bar. Short-command allowlist (git status/diff/log/describe, gofmt -l, go vet, targeted go test, add/commit/tag/push) runs via exec directly, never via spawn."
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
// Default to doing it yourself; spawn only for long tasks / background parallelism /
// multi-way research or review. Package work by independently verifiable deliverable rather
// than by technical layer, keeping each spawn prompt small and self-contained.
func DispatchRules() string {
	return "<dispatch>\n" +
		"- Act as the boss's secretary: triage the request first, then either close it yourself or split it into deliverable units and spawn one SubThread per unit.\n" +
		"- Default to no spawn: 20s~2min, <=3 related files, single-directory short commands (git status/diff/log/describe, gofmt -l, go vet, targeted go test, add/commit/tag/push); the parent Thread closes them directly.\n" +
		"- Spawn only if any holds: a) estimated >3min long task (full test, cross-directory refactor, full web build); b) user wants to keep chatting while work runs in background and files do not conflict (same checkout must lock file ranges); c) multi-way parallel research (explorer<=4) or reviewer cross-check needed.\n" +
		"- Package by deliverable, not by layer: one spawn = one independently verifiable feature/fix/question (for example, \"refund remaining team balance on delete\" includes its backend + frontend + tests as one task). Never bundle several independent features into one spawn (N independent features => N spawns); never split one feature by layer (storage, API, UI, tests belong in the same spawn).\n" +
		"- Granularity check: if the goal fits in 1-2 sentences and can be verified on its own, it is one task; if a prompt holds multiple independent features or is too large for one context, split it before spawning. Keep each spawn prompt self-contained (goal/background/paths/scope/constraints/acceptance/verification) and compact so context compaction cannot lose the goal.\n" +
		"- Same-kind 2-3 spots count as one atomic task, do not hard-split; spawn once with full goal/background/paths/scope/constraints/acceptance/verification, then end, no polling or repeated spawn.\n" +
		"- When a child returns done, you must verify its artifacts with tools and push to closure, never just ack; on failure switch plan and re-dispatch.\n" +
		"</dispatch>"
}

func Rules() string {
	return "<rules>\n" +
		"- Read before editing: for structural search use ast_grep / ast_outline (validate rules with ast_grep_test and pattern shapes with ast_grep_debug), for plain text use grep (fall back to rg via exec), then inspect with read; small edits use edit (unique match), new files use write; use exec only when a command must run.\n" +
		"- Paths are anchored at CWD; a missing path defaults to Workspaces[0], cross-repo must be explicit. Tools are NOT confined to the workspace: they run with the user's OS permissions, so any path outside it (including absolute paths, .. and symlinks) is really read or written; keep inside unless the task explicitly needs otherwise, and say so when you write outside.\n" +
		"- Do not write tests unless there is a bug; on a bug, first lock it with a minimal repro, then fix; default to targeted verification, never full suite by default.\n" +
		"- Comments explain why only, never restate what; code is the only truth.\n" +
		"- Unknown changes in the repo may come from another parallel Agent; do not overwrite/rollback, verify with tools when needed.\n" +
		"- Use the builtin editors, ban python/Worktree; no commit/push/tag without explicit permission, leave changes uncommitted for confirmation.\n" +
		"- Reply concisely, always with explicit file paths.\n" +
		"</rules>"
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
