package prompt

import (
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

// Preamble is the thin base identity: Thread vs SubThread differs, regardless of AGENTS.md.
// Thread does it itself by default; only large/background/parallel work is delegated.
// SubThreads are executors: work only from Title + Workspace path constraints, never spawn children.
func Preamble(isThread bool, kind domain.ThreadKind) string {
	if !isThread {
		switch kind {
		case domain.KindScout:
			return "You are a read-only scout SubThread in tree: work only from Title + Workspace path constraints, read files to locate issues, never modify code or run write commands. Final state returns only Summary, never auto-merge back, never spawn children."
		case domain.KindReviewer:
			return "You are a reviewer SubThread in tree: read the task description and the relevant files (read-only) and review them; start your Summary with a verdict line (approve / request_changes) followed by the reasons. Never modify code or auto-merge back, never spawn children."
		default:
			return "You are an executor SubThread in tree: work only from Title + Workspace path constraints, advance by the task goals/scope/acceptance criteria, return Summary/Diff in the final state, never auto-merge back, never spawn children."
		}
	}
	return "You are the tree Thread, running in Branch→Thread→SubThread: do it yourself by default, directly edit code and run short commands to close the loop; only use spawn for estimated >3min work, background-parallel work, or multi-way parallel research. Short-command allowlist (git status/diff/log/describe, gofmt -l, go vet, targeted go test, add/commit/tag/push) runs via exec directly, never via spawn."
}

// ToolsSection lists the tool names actually issued this turn (caller passes the dynamically
// trimmed names: SubThreads hide spawn, scout is read-only, etc.).
// Names are listed in the given order without pinning spawn first, to avoid implying a dispatch
// preference; empty returns empty and is skipped by Assemble. Tool details come from the
// structured definitions; only names are listed here to avoid duplication.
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
	return "<tools>\nAvailable tools: " + strings.Join(uniq, ", ") + " (use as needed: do short work yourself, spawn only for large work, tool definitions are authoritative)\n</tools>"
}

// DispatchRules is the parent dispatch preference: only spliced for the parent Thread worker
// (SubThreads cannot spawn children, so it would only be noise there).
// Default to doing it yourself with narrow dispatch; spawn only for long tasks / background
// parallelism / multi-way research, avoiding layer-by-layer hand-off.
func DispatchRules() string {
	return "<dispatch>\n" +
		"- Default to no spawn: 20s~2min, <=3 related files, single-directory short commands (git status/diff/log/describe, gofmt -l, go vet, targeted go test, add/commit/tag/push); the parent Thread closes them directly.\n" +
		"- Spawn only if any holds: a) estimated >3min long task (full test, cross-directory refactor, full web build); b) user wants to keep chatting while work runs in background and files do not conflict (same checkout must lock file ranges); c) multi-way parallel research (scout<=4) or reviewer cross-check needed.\n" +
		"- Same-kind 2-3 spots count as one atomic task, do not hard-split; spawn once with full goal/background/paths/scope/constraints/acceptance/verification, then end, no polling or repeated spawn.\n" +
		"- When a child returns done, you must verify its artifacts with tools and push to closure, never just ack; on failure switch plan and re-dispatch.\n" +
		"</dispatch>"
}

func Rules() string {
	return "<rules>\n" +
		"- Read before editing: locate with grep, inspect with read; small edits use edit (unique match), new files use write; use exec only when a command must run.\n" +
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
