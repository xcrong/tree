# treeagent — AGENTS.md

> Go 后端 + Web 前端的 agent harness。名字 Tree：世界就是一棵树。愿景：代码版 Notion，一切皆块（侧栏是 page 树，Branch 是块容器，Block 是内容）。

## 1. 一等公民：Branch / Thread / SubThread（三层）

```
Tree（产品/一棵树）
└── Branch（项目筐）
    └── Thread（主会话 = 主 agent）
        └── SubThread（子会话 = 派发出去的子 agent）
```

- Tree 是产品名，也是顶层容器，是 `Branch 集合 + Engine + Web UI` 的总称。落盘目录 `~/.local/share/tree/threads/` 下的 `br_*.json + th_*/（meta.json + thread.jsonl）` 都属于同一棵 Tree。
- Branch 是项目筐：绑定单个项目文件夹（不可改），只装 Thread ID，不跑 loop。职责是装 Thread 的筐 + 调度域，跨项目默认不共享 Workspace。ID 为 `br_N`，标题键为 `title`，空标题已绑定取 `filepath.Base(path)`、未绑定取 `"临时会话"`（`session.TempBranchTitle`，历史 `DefaultBranchTitle = "NewBranch"` 仅兼容保留）。`Workspaces` 只允许 0 或 1 个（>1 直接报错，Thread 派生只用第 0 个）；为空表示临时会话，筐下建 Thread 时兜底 `/tmp/tree`（`session.TempWorkspaceDir`，`0755` 幂等建目录）。生命周期：创建 → 名下有 N 个 Thread → 归档/删除（删 Branch 级联删整棵子树）。
- Thread 是 Branch 下的主会话：用户发 prompt 起 `runLoop` 的单位，里面跑的是主 agent。全工具（`worker` 主力），可调 `spawn` 工具开 SubThread。ID 为 `th_N`（与 SubThread 共用同一 `th_` 序列，互斥递增），`parentThreadId` 为空，标题键为 `title`，空标题回退 `DefaultThreadTitle = "NewThread"`（首轮成功后按首条 user 消息自动改写，LLM 起名失败回退截断 30 字）。
- SubThread 是 Thread 里主 agent 调度起来的子 agent。只拿 `Title + Workspace 路径约束` 包，不拿父全历史；首条消息为 `dispatch` 块。终态后 `wakeParent` 把摘要/失败回抛给父 Thread（父跑中只追加，父空闲起新 turn）。ID 同样为 `th_N`，`parentThreadId` 必填，`children` 恒空。`kind` 即 `ThreadKind`：`worker`（实现，可再开子） / `scout`（搜集，`ReadOnly`，禁开子） / `reviewer`（审 Diff，出 `verdict`，不自动合回）。
- 层级锁死 3 层：`Branch → Thread → SubThread`，禁再套娃。SubThread 的开子入口前后端都灰掉（后端 `CanSpawnSubThread` 拒绝，前端 SubThread 行无 `+` 入口）。
- 同父下同时 running 上限 4，第 5 个拒绝（`MaxRunningSubThreads = 4`，无真排队，调用方稍后重试）。

```go
type Branch struct {
  ID, Title string; ThreadIDs []string
  Workspaces []Workspace // 只允许 0 或 1 个（不可改）；空=临时会话，Thread 派生兜底 /tmp/tree
}
type Thread struct {
  ID, BranchID string; Kind ThreadKind; Title string
  Status Status // pending|running|awaiting_approval|succeeded|failed|cancelled|archived
  Messages []Message       // 本 Thread 独立历史（OpenCode 式 Parts），不继承父全量
  Summary string; Diff []byte; Verdict string
  Children []string        // 子 SubThread ID 列表
  Workspaces []Workspace; ProviderID, Model string
}
type SubThread struct {
  ID, ParentThreadID, BranchID string; Kind ThreadKind; Title string
  Status Status; Messages []Message
  Summary string; Diff []byte; Verdict string
  Workspaces []Workspace; ProviderID, Model string
}
type Workspace struct {
  Path string; Repo string   // Repo=git remote 指纹，搬家后 Locate 用
  Scope []string; ReadOnly bool
}
type ThreadKind string
const (
  KindWorker   ThreadKind = "worker"   // 实现，全工具，可再开子
  KindScout    ThreadKind = "scout"    // 搜集，ReadOnly=true，禁开子
  KindReviewer ThreadKind = "reviewer" // 审 Diff，出 verdict，不自动合回
)
```

规则（MVP 锁死）：
- Branch 只做筐 + 调度，不跑 LLM；绑定单个文件夹、不可改（`Workspaces` 0 或 1 个，>1 报错）；空筐=临时会话，筐下建 Thread 兜底 `/tmp/tree`。冷启动空库默认建 `tmp` 临时筐绑 `/tmp/tree`（幂等，只在零筐时建一次）。Thread / SubThread 跑 loop；SubThread 的开子按钮灰掉。
- 父给子只给 `Title + 路径约束权限预算` 包，不给全历史；子回父只给 `Summary/Diff/Verdict`。SubThread 不可手建（无 `POST /threads/{id}/subthreads`，只走 agent `spawn` 工具调 `Engine.SpawnSubThread`）。
- 全 Thread 共享同一份磁盘 checkout，不做全量拷贝。Workspace 是范围不是拷贝，随 Branch 走，不再单改（无 `PUT /threads/{id}/workspaces`，`Engine.SetWorkspaces` 已删）。`--isolated`（git worktree）默认关，opt-in 才开。
- Revert = 截断消息到光标 + 按存的 `Diff` 逆向回滚。Spawn = 拷对话前缀 + 记 baseCommit，不拷文件。合回显式 `Merge into Parent`，不自动合。
- 工具缺路径时默认 `Workspaces[0]` 可写为 cwd，跨仓必须显式指。目录搬家弹 Locate，不自动复制。
- Reviewer：`verdict=approve/request_changes` 回抛父；想拿回改动走 `Pull Changes` 快照，不自动合。

## 2. 跑法：全抄 OpenCode，不重想

- `prompt → runLoop + 单 Thread 串行 + 子复用同一 loop 换定义`。
- `Thread/Message/Part(text/reasoning/toolcall/toolresult/dispatch/done) + ToolRegistry`，工具全自动放行、无审批（Approve 为形式 no-op，`awaiting_approval` 枚举保留但永不进入）；唯一硬拦是 Scope 越界（路径不在 Workspace 范围内）。
- 项目说明注入：`buildReq` 每 turn 把各 Workspace 根的 `AGENTS.md` 读入并前置为首条 `system` 消息（`internal/engine/instructions.go`；同路径去重、64KiB 上限、缺文件跳过；SubThread 经继承的 Workspace 同样生效）。不注入时模型看不到项目硬约束、必然漂移（例：tree 自改 web 时复活了已废除的 composer）。只认 Workspace 根，不向上爬目录、不读全局说明。
- `EventBus → SSE` 给所有 UI 订阅。Web/CLI/Remote 都是 `Engine` 客户端。
- Scheduler：同 Repo 写互斥（串行，write/exec 走排他锁）、读可并行（errgroup），无审批等待。取消 DFS 向下，失败只重试该子树（新 Attempt），写先存 `Diff` 做回滚。

```go
type Engine interface {
  CreateBranch(ctx context.Context, title string, ws []Workspace) (Branch, error)
  CreateThread(ctx context.Context, title string, ws []Workspace) Thread
  Prompt(ctx context.Context, threadID, text string) (taskID string, err error)
  Approve(ctx context.Context, callID string, ok bool) error
  Interrupt(threadID string) error
  Subscribe() <-chan Event
}
// 事件统一 thread.*：thread.created{parentThreadId?} / thread.turn_started / thread.tool_started|tool_finished / thread.task_updated / thread.completed|failed|interrupted|deleted|archived
// （approval_required 枚举保留，loop 不再发送；Approve 为 no-op）
```

## 3. LLM：内部统一，三协议只做转换

内部只认 `Message{Role, Blocks[text/reasoning/toolcall/toolresult/dispatch/done]}/ToolDef/StreamEvent`。
`Chat Completion / Responses / Anthropic Messages` 各一文件做 `toProvider/fromProvider`，Go 手写 `net/http+SSE`，不用各家 SDK。
坑：Chat 按 `index` 拼 `arguments`；Responses 区分 `id vs call_id`；Anthropic `thinking+signature` 原样回传；流全是 `start→delta→stop` 拼完整 toolcall 再投递；只首字节前可重试。单测用 `testdata/*.sse.jsonl` 回放。
配置：`~/.config/tree/config.toml`（TOML，0600），`[providers.<id>] kind/base_url/default_model + [[providers.<id>.model_profiles]] + Key 三选一 api_key > api_key_file > api_key_env`。明文 `api_key` 直写允许（抄 OpenCode）但启动 warn，日志/展示永不吐明文。`default_model` 为该供应商默认模型（须命中其 `model_profiles` 某一档案 ID，空=未设）；`model_profiles[]` 每项 `{id, context_tokens?, max_output_tokens?, thinking_options?[], parallel_tool_calls? *bool, system_prompt_updates? *bool}`（`0/nil` 皆=未知省略；`ThinkingOptions[0]`=该档案默认档位，可含 `on` 二进制档或网关自定义档，含 `off` 才可关闭；`SystemPromptUpdates` 本轮只存/透传不改变注入行为）。旧键 `model/models/thinking_effort/model_efforts` 无字段直接忽略、无档案旧配置 `Validate` 报错重配。`[defaults] provider/model` 为老盘兼容保留（主只用显式、子只用工种值或父主，新代码忽略全局）；`[defaults.kinds.worker|scout|reviewer]` 为子会话唯一来源（空则用父主模型兜底，主会话忽略）。Thread 主模型只有显式（新建继承选中主会话或底栏现值，底栏切即改当前会话）。子会话不接受显式透传，`spawn` 工具不再传模型（无 `POST /subthreads` 手建口）。`GET /api/providers/{id}/models` 从上游 `/v1/models` 拉取候选（失败回已配列表，`details[]` 仅上游成功时有）；前端拉取后用 `details[].{model,reasoning,reasoningLevels,contextTokens,maxOutputTokens}` 建档/补齐档案（已存在行不覆盖）。Web 设置页（状态栏 ⚙）左侧垂直标签：LLM Providers 管供应商增删改、拉模型（`POST/PUT /api/providers` 写入体 `{id,kind,baseUrl,defaultModel? *string（nil=保持/新建空，空串=清除）,modelProfiles? *[]DTO（nil=保持，空数组=清空→后端400）}`；更新未传字段保持原值；新建要求至少 1 个档案），Subagents 只配子会话工种默认，落盘同文件；主模型只用底栏（`POST /api/providers/current` 切运行时快照做展示与老空主迁移兜底 + `PUT /api/threads/{id}/provider` 改主显式）。
思考强度：内部统一 `ChatReq.ThinkingEffort`（规范化 trim+小写，白名单空/`off|none|minimal|low|medium|high|xhigh|max`，非法 400；`on` 为二进制档，各协议自行翻译）；三协议各一处映射——chat 发顶层 `reasoning_effort`、responses 发 `reasoning.effort`（两者空/`off`/`none` 皆省略；`parallel_tool_calls` 仅档案 `false` 时发 `false`，`nil` 省略），anthropic 按档位阶梯发 `thinking{type:enabled,budget_tokens}` 并把 `max_tokens` 抬升到 `budget+1024`（不足时）、`off`/`none` 发 `disabled`、空不加字段；`max_tokens` 口径 `req.MaxTokens > 0` 用 req，否则档案 `MaxOutputTokens > 0` 用它，否则 `4096`（thinking 抬升即在此基上封顶比较）。生效优先级：会话显式 `req.ThinkingEffort` → 该模型档案 `ThinkingOptions[0]` → 空（走网关默认）。子会话工种 `[defaults.kinds.*] thinking_effort` 为 spawn 快照来源，主会话级 `Thread/SubThread.ThinkingEffort` 经底栏强度下拉（`PUT /api/threads/{id}/provider` 三字段同传，只改强度亦然；新建 Thread 带底栏现值）。上游 `/v1/models` 自动解析 `reasoning_levels`/`supported_reasoning_levels`，经 `GET /api/providers/{id}/models` 的 `details[].{model,reasoning,reasoningLevels,contextTokens,maxOutputTokens}` 回前端；底栏强度下拉选项来源：当前模型档案 `ThinkingOptions` 原样（仅前置“自动”）→ 档案缺失/空档位回落 `details.reasoningLevels`（前置“自动/关闭”）→ 再回落内置档位表；表单内按模型渲染发现档位，无发现数据回落内置表。
在线更新（单二进制原地替换）：端点 `GET /api/version`（`?force=1` 强制刷新，否则读 20 分钟内存缓存；`updater` 未注入回 501）、`POST /api/update`（无更新回 200 `{alreadyUpToDate:true}` 不 500，成功后先写 200 再 `go ScheduleRestart()` 500ms 后重启，不掐响应）、`POST /api/rollback`（无 `.backup` 回 409 中文错）。资产匹配：release assets 名归一化（小写、`-`/`_`统一）后同时含 `runtime.GOOS` 与 `runtime.GOARCH`，`.tar.gz` 优先于裸二进制、同类取 size>0 第一个，无命中中文错含当前平台。`checksums.txt` 有则验（`sha256  文件名` 行式）、无则跳过。重启语义：unix 原地 `syscall.Exec` / windows 直接 `os.Exit(0)` 靠手动拉起（stub 文件保证交叉编译）。回滚语义：`.backup` 单级（当前 exe 可丢弃不保留，避免链式混乱；成功保留 `.backup` 供回滚，回滚读不出版本则空）。安全域：API 30s/下载 10min 超时、https + `github.com`/`objects.githubusercontent.com` 双 host 白名单（跳转逐跳验，防 SSRF）、下载上限 200MB、token 只取 env `UPDATE_GITHUB_TOKEN` 且只发 `api.github.com`、临时文件落 exe 同目录（保证 rename 同文件系统）；开发模式守卫（路径含 `go-build` 或在系统临时目录下拒绝）。实现分层：`transport` 只定 `Updater` 接口 + `UpdateInfo/UpdateResult` DTO + 路由（仿照 `ProviderStore` + `SetProviders` 模式），`cmd/tree/updater.go`（main 包）做实现，组装处 `srv.SetUpdater(newUpdater(version.Version))`。


## 4. 分层与 import 铁律

```
cmd/tree/              // web server 启动器，薄（go run 起本地服务 + 开浏览器）
webdist_*.go           // 根内嵌 holder：dev 空（!release）/ release 烤 web/dist（-tags release），cmd 经 SetEmbeddedFS 注入
internal/engine/       // scheduler+loop（含 spawn.go 子派发与唤醒、branches.go 项目筐、persist.go 落盘）
internal/session/      // tree.go: Branch/Thread/SubThread/ThreadKind + store.go: br_ solo JSON 与 th_ 目录（meta.json + thread.jsonl 追加）落盘
internal/providers/    // chat|responses|anthropic 转换器
internal/tools/        // registry+exec+permission+mcp
internal/transport/    // Engine iface + EventBus + http（REST/SSE）
web/                   // 前端（React + TipTap 尾输入 + react-markdown 历史渲染），独立构建，go:embed 进二进制
# 旧桌面 GUI 已删除（2026-12-09）：不足为参考，不再保留
```

**`internal/engine|session|tools|providers|transport` 永不 import 任何 UI**（任何 UI 都不引），前后端只经 `transport/http`（REST+SSE）通信，保证 `go test ./internal/...` 不依赖任何 UI 可跑。

## 5. Web UI

技术路线（讨论定稿，前后端分离）：
- `go run ./cmd/tree` 起本地 server（磁盘 `web/dist`，缺失走提示页），默认不开浏览器（`--open` 才开）；开发时前端 `bun run dev` 代 `proxy` 到 Go；桌面感后续再套 webview 壳（Wails/Tauri/Electron），先浏览器跑通。
- 前端：`React + TipTap`（仅尾输入一处单实例）+ `react-markdown/remark-gfm`（历史纯 React 只读渲染）；自定义块：`text/reasoning/toolcall/toolresult/dispatch/done/SubThread 卡/Diff/文件`；侧栏 `Branch → Thread → SubThread` 三级树手写，不用现成 Notion 克隆整站。BlockNote/Mantine 已于 2026-12-09 退场，不要再按其文档与 API 开发、不要重新引入。
- 块约束：中央单文档（Notion 形）全宽左对齐；`files|record|bubbles` 三 tab 删除，`文件+Diff` 降级为流顶置块；无独立 composer，尾空段落即输入位——它是消息流最后一个可编辑的段落块（无边框卡片、无按钮栏，历史纯 React 只读、仅尾块 TipTap 可编辑），当前块 `Cmd/Ctrl+Enter` 发给 agent；模型切换下沉底瘦状态栏。
- 尾输入草稿：按 `threadId` 各存各的（`web/src/components/tailDrafts.ts`，含图片块本地态），切 Thread 装回来不清空、`Cmd+Z` 不跨 Thread 回滚（换文档重建 editor state 顺带清 history）；发送成功才 `drop` 该 Thread 草稿与其 objectURL。
- 侧栏三级：`Branch 筐 → Thread → SubThread`（筐可切；SubThread 行无 `+` 入口，无开子弹窗；SubThread `children` 恒空）。级联删除文案按 `Delete N SubThreads` 口径（名词英文、动词中文）。
- 三级路由（统一 `th_`，三级只此一套）：
  - `GET /api/branches` / `POST /api/branches {title?,path?}`（建 Branch 筐，只建筐不跑 loop；`path` 空=临时会话，非空须绝对路径且存在是目录，否则 400；空标题已绑定取 path Base、未绑定取"临时会话"）
  - `GET /api/branches/{branchId}`（取筐 `{id,title,threadIds,workspaces}`） / `DELETE /api/branches/{branchId}`（删筐，级联删筐下整棵子树，跑中整单 409）
  - `POST /api/branches/{branchId}/threads {title?,providerId?,model?}`（筐下建 Thread，工作区从 Branch 快照派生，未绑定兜底 `/tmp/tree`；无 `workspaces` 入参）
  - `GET /api/threads/{id}`（Thread/SubThread 全量，共用 `th_` 序列；`parentThreadId` 区分，SubThread `children` 恒空）
  - `POST /api/threads/{id}/prompt {text}` / `POST /api/threads/{id}/interrupt` / `DELETE /api/threads/{id}` / `POST /api/threads/{id}/archive`（无 `POST /threads/{id}/subthreads` 手建口、无 `PUT /threads/{id}/workspaces` 单改口）
  - `GET /api/providers` / `POST /api/providers/current` / `GET /api/config/defaults` 等供应商配置接口
  - `GET /api/events`（SSE）
- 事件统一 `thread.*` + `branch.deleted`：`thread.created/completed/failed/interrupted/deleted/archived/turn_started/tool_started/tool_finished/task_updated` + `branch.deleted`（删筐，ThreadID 为空、BranchID 为被删筐，各会话 `thread.deleted` 先行）（`task.updated` 载荷 `text_delta/reasoning_delta/reasoning_summary_delta/tool_args_delta/usage/done`）；`threadId/parentThreadId/branchId/taskId/callId/payload/at`；JSON 键 `id/branchId/parentThreadId/kind/title/status/children/messages/summary/verdict/workspaces/providerId/model`。

许可证（2026-12-09 已核验；BlockNote 退场后随依赖调整，免费商用结论不变）：
- `ProseMirror`：`MIT`，官网明示可商用，随便用。
- `TipTap` 核心（`@tiptap/react` + `@tiptap/starter-kit`）：`MIT`，随便用；**Pro 扩展**（协同注释/版本/文档转换/AI）要订阅，别碰，只装核心两件。
- `react-markdown` + `remark-gfm`：`MIT`，历史只读渲染，随便用。
- BlockNote/Mantine 已退场（2026-12-09）：`package.json`/`bun.lock`/`node_modules` 均无 `@blocknote/*`、`@mantine/*`，禁止重新引入；原 BlockNote 核心 `MPL-2.0` 义务与 `@blocknote/xl-*`（`GPL-3.0 OR PROPRIETARY`）禁令随退场失效，但方向保留——不装任何 GPL/Proprietary 扩展。
- 旧桌面技能与旧桌面命令已作废；旧 UI 目录已删除，`go.mod` 内旧 GUI 依赖待后端 `--serve` 落地时一起摘（本轮只删 UI 目录，不改 Go 代码）。

## 6. SubThread 派发协议（本仓最高优先级）

主线程 = 调度器：对齐、拆任务、派发、验收汇报。轻活主线，重活（多目录/多文件/长测试/并行调研）派 SubThread。（口语 subagent 即 SubThread，下同。）
- 派 explore/refactor 必要求先加载 ast-grep skill，走 `outline→rules→dry-run`，搞不定回退 rg；验收查此链。
- 派 web 前端任务必须给足目标/背景/路径/范围/约束/验收/验证；verify：后端定向 `go test` + 前端 `vitest/playwright`（`web/` 落地后补齐断言），旧桌面测试链路作废。
- 派写任务一次一个（串行），且任务要小（一次一两个改动点，大活拆多轮串行交付；弱模型如 ember 更是如此，大包任务必翻车）。必须给足：目标/背景/路径/范围/约束/验收/验证，不全先补齐。派完简短汇报即结束，不轮询、不重复派。
- 读/调研可并行，全部返回再综合，不提前下结论。
- 先搜索/复用，不造轮子；`gh` 看 GitHub。

## 7. 文件与 Git / 测试

- 编辑用内置工具，禁 `python`；禁 Worktree；无明确允许禁 `commit/push/tag`（含 SubThread），改完保持未提交等确认。
- 单文件 <1000 行（按 `wc -l` 计）：超限按职责拆文件/拆包；生成文件（`bun.lock`、构建产物）与 `testdata` 回放数据除外。
- commit 禁 `Co-authored-by`。平时定向测试，发布前才跑全量（`go test ./...`）；默认禁全量。
- 测试只在出 bug 时补：先写最小复现测试捕获 bug 再修；无 bug 不主动加测试，禁装饰性/覆盖率式单测（核心逻辑/信任边界/回归风险亦同）。
- Go 1.27+，`gofmt/go vet/go test` 全绿才算完；前端验证命令：`bun run build`（=`tsc --noEmit && vite build`，`web/` 下执行）。

`gofmt` 全净，`go test` 全绿即收工。
