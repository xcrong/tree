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
	capWorkerSub       = ThreadCapability{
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
func Capability(isThread bool, kind ThreadKind) ThreadCapability {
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
