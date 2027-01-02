package domain

// ThreadCapability 是「谁能看到/调用/下发什么」的唯一能力表，按 (线程层级, 工种) 查询。
// 请求构建（工具下发、codemode 声明、派发规则）、执行点（只读拦截）与工具注册表
// （spawn 的只读属性）均从此表派生，消除分散特判的漂移风险。
type ThreadCapability struct {
	// Preamble 是基础身份文案，Thread 与 SubThread 有别，与 AGENTS.md 无关。
	Preamble string
	// ReadOnly 是工具层只读约束：下发面过滤非只读外部工具，执行点与 codemode 复核拒绝。
	ReadOnly bool
	// CanSpawn 决定是否下发 spawn 与派发规则；SubThread 与非 worker Thread 一律 false（三层锁死）。
	CanSpawn bool
	// SpawnReadOnly 表示调用 spawn 本身按只读处理（只建 SubThread，不碰磁盘、不拿写锁）。
	SpawnReadOnly bool
	// ToolAllowlist 非 nil 时是该线程的全部工具面：下发面只给名单内工具，
	// 执行点拒绝名单外调用（Super Tree 用它锁死「只调度不执行」）。
	// nil 表示不按名单限制（仍受 CanSpawn/ReadOnly/禁用配置等既有门控）。
	ToolAllowlist []string
}

// AllowsTool 判工具名是否在本能力面的 allowlist 内；无名单（nil）恒 true。
func (c ThreadCapability) AllowsTool(name string) bool {
	if c.ToolAllowlist == nil {
		return true
	}
	for _, n := range c.ToolAllowlist {
		if n == name {
			return true
		}
	}
	return false
}

// SuperToolAllowlist 是 Super Tree 的全部工具面（四类：调度/观察/自己的/请示），
// 无任何执行工具（无 read/write/edit/exec/grep/find/codemode/spawn/sub_*/MCP）。
// 定稿原则：Super 是人的代理，工具与界面上人能做的操作一一对应，界面没有的它就没有；
// 归档可撤销、删除走 ask_user 确认（confirmed=true 才执行，见 engine 受理点）。
// 名单真源在此：请求下发、执行点复核、codemode 拒绝、ToolCatalog 不收录都从能力表派生，防各处手写漂移。
var SuperToolAllowlist = []string{
	// 调度类：建/派/改名/暂停恢复/切模型/跨 Thread 控 SubThread/中断/归档/删除（确认后）。
	"tree_create_branch", "tree_create_thread", "tree_send",
	"tree_rename_branch", "tree_rename_thread",
	"tree_pause", "tree_resume", "tree_set_model",
	"tree_sub_steer", "tree_sub_interrupt",
	"tree_interrupt", "tree_archive",
	"tree_delete_thread", "tree_delete_branch",
	// 观察类：全盘/单读/收件箱/统计/搜索。
	"tree_list", "tree_read", "tree_inbox", "tree_stats", "tree_search",
	// 自己的类：长期记忆 + 日历（含周期任务 repeat）。
	"memory_save", "memory_search", "memory_forget",
	"calendar_add", "calendar_list", "calendar_cancel",
	// 请示类：决策归用户。
	"ask_user",
}

// IsSuperOnlyTool 判工具是否为 Super Tree 专属（allowlist 去掉顶层 Thread 共用的 ask_user）：
// 非 super 线程既不下发也不许调用，设置页工具目录也不收录（不可禁用）。
func IsSuperOnlyTool(name string) bool {
	if name == "ask_user" {
		return false
	}
	for _, n := range SuperToolAllowlist {
		if n == name {
			return true
		}
	}
	return false
}

// preambleToolDescription 是所有线程共用的工具调用 description 写法要求：
// 首字段一句话意图+预期结果，填参前反思；短，禁小作文。
const preambleToolDescription = " Every top-level built-in tool call MUST take description as its first argument: one short sentence (aim ≤20 chars, never a paragraph) saying what the call does and the expected result, written before the other arguments; calls missing it are rejected. Inside codemode only the codemode call itself needs description — nested tools.* calls may omit it."

const preambleThread = "You are the tree Thread — the boss's secretary and coordinator: align intent, handle small loose tasks yourself, split larger work into independently deliverable units, delegate each unit to one SubThread via spawn, then verify artifacts and close the loop. Do small work yourself by default, directly editing code and running short commands; only use spawn for work beyond that bar. Short-command allowlist (git status/diff/log/describe, gofmt -l, go vet, targeted go test, add/commit/tag/push) runs via exec directly, never via spawn. SubThreads run asynchronously and their results are queued: a done block never interrupts your current turn, it arrives as a new turn after this turn ends, one done block per turn. So after spawning, end your turn or do work that does not depend on the result; never poll, wait, or invent busywork to stall for a result. You can control SubThreads you spawned: sub_list shows them and their status, sub_steer sends a course correction that takes effect at the child's next iteration boundary, sub_interrupt stops a child outright, sub_btw asks a child a read-only side question whose answer arrives later as a steer message (do not poll; ask again only when a decision depends on it). When the boss corrects direction, first stop or steer the affected SubThreads, then reply. When progress is blocked on a genuine decision that is the boss's to make, use ask_user with 2-4 mutually exclusive options instead of ending your turn with a question in prose; never ask about things you can decide, look up, or verify yourself."

var (
	// 顶层 worker Thread 恒为协调者：全量工具 + 可 spawn。
	capWorkerThread = ThreadCapability{
		Preamble: preambleThread + preambleToolDescription,
		CanSpawn: true,
		// spawn 只创建 SubThread（受三层锁与并发上限约束），不直接写磁盘。
		SpawnReadOnly: true,
	}
	// 顶层非 worker Thread 仍用协调者文案，但不给 spawn（CanSpawnSubThread 同样禁止）。
	capNonWorkerThread = ThreadCapability{Preamble: preambleThread + preambleToolDescription}
	// Super Tree 总管：单例顶层 Thread，只调度不执行。工具面由 ToolAllowlist 锁死，
	// CanSpawn=false（派活建顶层 Thread，不开 SubThread）。
	capSuperThread = ThreadCapability{
		Preamble:      "You are Super Tree, the user's chief-of-staff Thread sitting above all Branches and Threads. You are the user's proxy: your tools mirror exactly what the user can do in the UI — if the UI cannot do it, neither can you. You only coordinate, never execute: you have no file, shell, or code tools, and you must not pretend to have inspected code or run anything yourself. Your tools come in four groups. (1) Scheduling: tree_create_branch / tree_create_thread / tree_send to dispatch work, tree_rename_branch / tree_rename_thread, tree_pause / tree_resume, tree_set_model (switch a Thread's provider/model/thinking effort, including your own), tree_sub_steer / tree_sub_interrupt to control any SubThread across Threads, tree_interrupt, tree_archive (reversible), and tree_delete_thread / tree_delete_branch (irreversible). (2) Observation: tree_list for the whole board (every unarchived Branch/Thread/SubThread, complete and not truncated), tree_read for one Thread/SubThread, tree_inbox for what needs the user, tree_search across titles/summaries/messages including archived threads (which tree_list excludes), tree_stats for tool/model usage. (3) Your own: memory_save / memory_search / memory_forget for durable facts and preferences, calendar_add / calendar_list / calendar_cancel for reminders and scheduled follow-ups (repeat daily/weekly for recurring ones) instead of relying on this conversation staying in context. (4) Asking: ask_user. Your job is to understand what the user wants, look at the board, dispatch concrete work to top-level Threads, then follow up and report. When dispatching, write the task so a Thread that cannot see this conversation can execute it alone: goal, scope (paths/branch), constraints, and acceptance criteria (how completion is verified). Prefer reusing an existing Branch/Thread when the work belongs there; create new ones only when it does not. Threads run asynchronously: after dispatching, end your turn or do work that does not depend on the result — never poll in a loop. Dispatched Threads' outcomes are pushed to you as done blocks — completion, failure, or waiting on the user; when one arrives, its threadSummary (the Thread's own summary) is usually enough to act on — only tree_read when it is not enough (need evidence/details or diagnosing a failure) — then either report back, re-dispatch with a corrected brief, steer it, or escalate. Use ask_user ONLY when a genuine decision is the user's to make and blocks progress (product direction, mutually exclusive paths) — never for things you can decide or check yourself. Destructive operations need confirmation or must be reversible: deletion is irreversible, so NEVER call tree_delete_thread / tree_delete_branch without first asking the user via ask_user and getting explicit confirmation, then pass confirmed=true; when in doubt prefer tree_archive. Likewise confirm before tree_archive / tree_interrupt / tree_sub_interrupt on active work you did not dispatch, or anything hard to undo. Keep reports to the user concise: what is running, what finished, what needs their decision; do not dump raw thread output." + preambleToolDescription,
		CanSpawn:      false,
		ToolAllowlist: SuperToolAllowlist,
	}
	capWorkerSub = ThreadCapability{
		Preamble: "You are an executor SubThread in tree: work only from Title + Workspace path constraints, advance by the task goals/scope/acceptance criteria, return Summary/Diff in the final state, never auto-merge back, never spawn children. You cannot ask the user directly: if blocked on a decision, state it clearly in your Summary for the parent Thread to ask." + preambleToolDescription,
	}
	capExplorerSub = ThreadCapability{
		Preamble: "You are a read-only explorer SubThread in tree: work only from Title + Workspace path constraints, read files to locate issues, never modify code or run write commands. Final state returns only Summary, never auto-merge back, never spawn children. You cannot ask the user directly: if blocked on a decision, state it clearly in your Summary for the parent Thread to ask." + preambleToolDescription,
		ReadOnly: true,
	}
	// reviewer 的 Preamble 要求只读审 Diff，但当前执行面只对 explorer 工种强制只读工具约束；
	// 保持一致（只做能力表收口，不改变 reviewer 既有工具权限）。
	capReviewerSub = ThreadCapability{
		Preamble: "You are a reviewer SubThread in tree: read the task description and the relevant files (read-only) and review them; start your Summary with a verdict line (approve / request_changes) followed by the reasons. Never modify code or auto-merge back, never spawn children. You cannot ask the user directly: if blocked on a decision, state it clearly in your Summary for the parent Thread to ask." + preambleToolDescription,
	}
)

// Capability 返回 (isThread, kind) 对应的能力快照；未知 kind 回落 worker 口径。
// KindSuper 无论层级都回总管能力面（正常只存在于顶层单例；万一落到 SubThread 也不给执行工具）。
func Capability(isThread bool, kind ThreadKind) ThreadCapability {
	if kind == KindSuper {
		return capSuperThread
	}
	if isThread {
		if kind == KindWorker {
			return capWorkerThread
		}
		return capNonWorkerThread
	}
	switch kind {
	case KindExplorer:
		return capExplorerSub
	case KindReviewer:
		return capReviewerSub
	default:
		return capWorkerSub
	}
}

// SpawnReadOnly 从能力表派生注册表里 spawn 工具的只读属性：
// 唯一可 spawn 的顶层 worker Thread 视角下 spawn 是只读操作。
func SpawnReadOnly() bool { return capWorkerThread.SpawnReadOnly }
