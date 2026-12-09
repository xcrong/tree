# treeagent — AGENTS.md

> Go + Viva 的 agent harness。名字 Tree：世界就是一棵树，树上只长 Branch。愿景：代码版 Notion，一切皆块（侧栏是 page 树，Branch 是块容器，Block 是内容）。

## 1. 一等公民：Branch（Project + Thread 合一）

Delta 的 `Project（筐）+ Thread（活）+ Worktree（拷贝）` 三层压成一层：只有 `Branch`。

```go
const MaxDepth = 2        // 0=Branch根筐 1=Session 2=SubSession，禁再套娃
const MaxRunningSubs = 4  // 同父下同时 running 上限，第5个排队

type Branch struct {
  ID, ParentID string; Children []string
  Depth int // 0/1/2
  Goal string; Status Status // pending|running|awaiting_approval|succeeded|failed|cancelled
  Messages []Message        // 本分支独立历史（OpenCode 式 Parts），不继承父全量
  Summary string; Diff []byte
  Workspaces []Workspace
}
type Workspace struct {
  Path string; Repo string   // Repo=git remote指纹，搬家后Locate用
  Scope []string; ReadOnly bool
}
type SessionKind string
const (
  KindWorker   SessionKind = "worker"   // 实现，全工具，可再开子
  KindScout    SessionKind = "scout"    // 搜集，ReadOnly=true，禁fork
  KindReviewer SessionKind = "reviewer" // 审Diff，出verdict，不自动合回
)
```

规则（MVP 锁死）：
- `Depth0` 只做筐+调度，不跑 LLM；`Depth1/2` 跑 loop；`Depth2` 的 fork 按钮灰掉（抄 Delta Scout/Reviewer 禁套娃）。
- 父给子只给 `Goal+背景路径约束权限预算` 包，不给全历史；子回父只给 `Summary/Diff/Verdict`。
- 全 Thread 共享同一份磁盘 checkout，不做 DeltaDB/全量拷贝。Workspace 是范围不是拷贝。`--isolated`（git worktree）默认关，opt-in 才开。
- Revert = 截断消息到光标 + 按 Node 存的 `Diff` 逆向回滚。Fork = 拷对话前缀 + 记 baseCommit，不拷文件。合回显式 `Merge into Parent`，不自动合。
- 工具缺路径时默认 `Workspaces[0] 可写` 为 cwd，跨仓必须显式指。目录搬家弹 Locate，不自动复制。
- Reviewer：`verdict=approve/request_changes` 回抛父；想拿回改动走 `Pull Changes` 快照，不自动合。

## 2. 跑法：全抄 OpenCode，不重想

- `prompt → loop → runLoop + 单Session串行 + 子复用同一loop换定义`。
- `Session/Message/Part(text/reasoning/toolcall/toolresult) + ToolRegistry`，工具全自动放行、无审批（Approve 为形式 no-op，`awaiting_approval` 枚举保留但永不进入）；唯一硬拦是 Scope 越界（路径不在 Workspace 范围内）。
- `EventBus → SSE` 给所有 UI 订阅。Viva/CLI/Web/Remote 都是 `Engine` 客户端。
- Scheduler：同 Repo 写互斥（串行，write/exec 走排他锁）、读可并行（errgroup），无审批等待。取消 DFS 向下，失败只重试该子树（新 Attempt），写先存 `Diff` 做回滚。

```go
type Engine interface {
  CreateBranch(ctx context.Context, goal string, ws []Workspace) Branch
  Prompt(ctx context.Context, branchID, text string) (taskID string, err error)
  Approve(ctx context.Context, callID string, ok bool) error
  Interrupt(branchID string) error
  Subscribe() <-chan Event
}
// 事件：branch.created{parentID} / turn.started / tool.started/finished / task.updated
// （approval_required 枚举保留，loop 不再发送；Approve 为 no-op）
```

## 3. LLM：内部统一，三协议只做转换

内部只认 `Message{Role, Blocks[text/reasoning/toolcall/toolresult]}/ToolDef/StreamEvent`。
`Chat Completion / Responses / Anthropic Messages` 各一文件做 `toProvider/fromProvider`，Go 手写 `net/http+SSE`，不用各家 SDK。
坑：Chat按`index`拼`arguments`；Responses区分`id vs call_id`；Anthropic `thinking+signature`原样回传；流全是`start→delta→stop`拼完整toolcall再投递；只首字节前可重试。单测用 `testdata/*.sse.jsonl` 回放。
配置：`~/.config/tree/config.toml`（TOML，0600），`[providers.<id>] kind/base_url/model + Key三选一 api_key > api_key_file > api_key_env`。明文 `api_key` 直写允许（抄 OpenCode）但启动 warn，日志/展示永不吐明文。

## 4. 分层与 import 铁律

```
cmd/tree/              // viva启动器，薄
internal/engine/       // scheduler+loop
internal/session/      // tree.go: Branch/Workspace/Kind
internal/providers/    // chat|responses|anthropic 转换器
internal/tools/        // registry+exec+permission+mcp
internal/transport/    // Engine iface + EventBus
ui/viva/               // 唯一可 import viva：model/chat/messages/sidebar/dialogs/actions/effects
```

**`internal/engine|session|tools|providers|transport` 永不 `import viva`**，保证 `go test ./internal/...` headless 可跑。

## 5. Viva UI（v0.6.12，`viva doctor` 已过）

- 仓库 skill：`.agents/skills/building-with-viva/{SKILL.md,recipes.md,VERSION}`，与 go.mod 内 viva 版本同步；升级 viva（`go get github.com/vivaui/viva@<新版>`）后重下两个 curl（见 VERSION 内命令），并把 VERSION 改成新版本号。
- 模型：`page` 每帧重跑只读 model，点哪改哪；`ui.Run` 单窗，`app.RunApplication+ui.OpenWindow` 多窗；后台走 `ui.Effect/NewEffectKeyed`，禁 page 起 goroutine 碰窗口。**⚠️ 大坑：`viva dev` 下裸 `Invalidator.Post` 不可用（reload worker 从不跑 OnWake/runPosted，回调永不执行），事件泵必须走 `ui.Effect`，`Take` 在 page 消费。**
- 件（复用优先，不造轮子）：`message/bubble/messagescroller` 消息流（+`Scroll.Follow`）；`markdown.View+codeeditor.View/Diff` 渲染；`collapsible/sidebar/tabs` 布局；`toast/empty/badge/kbd/spinner` 状态反馈；`TextField/TextArea` 输入（IME原生）；`List/Tree` 虚拟化（长列表禁`Scroll+for`）；`menubar/command/ContextMenu + AddStatusItem + Toasts` 菜单托盘；`DropFiles/OpenFiles` 文件；`Shortcut/keymap` 快捷键。详见 https://vivaui.dev/zh/components/，用前 `go doc ui/<包>`，不存在的符号不发明。
- 侧栏即树：`Project>Thread` 已吃掉，只画 `Branch(0/1/2)` 三级 + Workspace 角标 + Kind 颜色点（抄 Delta Plain/Reviews/Merge/Subagents 过滤）。
- 命令：`viva dev .`（保状态热重载）/ `viva build --target darwin,windows,linux,web` / `viva package` / `go tool viva`（go.mod tool行锁定版本）。
- 三坑：`Row`内`TextField`无`Grow`隐形；`Button`循环缺`c.KeyInt(id)`点错行；存`ui.C/Box/Canvas`跨帧、`Effect`放`Memo`内、goroutine读`Field/Editor`必错。`Choice/Tabs/Select`声明即写值。

## 6. Subagent 派发协议（本仓最高优先级）

主线程=调度器：对齐、拆任务、派发、验收汇报。轻活主线，重活（多目录/多文件/长测试/并行调研）派 subagent。
- 派 explore/refactor 必要求先加载 ast-grep skill，走 `outline→rules→dry-run`，搞不定回退 rg；验收查此链。
- 派 ui 必要求先读仓库 skill（`.agents/skills/building-with-viva/SKILL.md+recipes.md`），verify 按 skill §5 顺序：`app.Driver` 单测 → headless `layout/tree/expect` → 实窗（IME/焦点/关窗/GPU 未测必须声明未验证项）。
- 派写任务一次一个（串行），必须给足：目标/背景/路径/范围/约束/验收/验证，不全先补齐。派完简短汇报即结束，不轮询、不重复派。
- 读/调研可并行，全部返回再综合，不提前下结论。
- 先搜索/复用，不造轮子；`gh` 看 GitHub。

## 7. 文件与 Git / 测试

- 编辑用内置工具，禁 `python`；禁 Worktree；无明确允许禁 `commit/push/tag`（含 subagent），改完保持未提交等确认。
- commit 禁 `Co-authored-by`。默认定向测试，禁 `cargo test --workspace`（本仓即禁全量 `go test ./...`），全绿只在明确要求/发布前跑。
- 只在核心处加测试（核心逻辑/信任边界/回归风险），禁装饰性单测。
- Go 1.27+，`gofmt/go vet/viva vet/go test` 全绿才算完。

`gofmt` 全净，`go test` 全绿即收工。
