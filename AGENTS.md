# treeagent — AGENTS.md

> Go 后端 + Web 前端的 agent harness。名字 Tree：世界就是一棵树，树上只长 Branch。愿景：代码版 Notion，一切皆块（侧栏是 page 树，Branch 是块容器，Block 是内容）。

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
- `EventBus → SSE` 给所有 UI 订阅。Web/CLI/Remote 都是 `Engine` 客户端（旧 Viva 客户端已冻结，不再迭代）。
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
cmd/tree/              // web server 启动器，薄（go run 起本地服务 + 开浏览器）
internal/engine/       // scheduler+loop
internal/session/      // tree.go: Branch/Workspace/Kind
internal/providers/    // chat|responses|anthropic 转换器
internal/tools/        // registry+exec+permission+mcp
internal/transport/    // Engine iface + EventBus + http（REST/SSE）
web/                   // 前端（React + BlockNote/TipTap/ProseMirror），独立构建，go:embed 进二进制
# ui/viva/ 已删除（2026-12-09）：旧 Viva GUI 不足为参考，不再保留
```

**`internal/engine|session|tools|providers|transport` 永不 import 任何 UI**（旧 viva / 新 web 都不引），前后端只经 `transport/http`（REST+SSE）通信，保证 `go test ./internal/...` 不依赖任何 UI 可跑。

## 5. Web UI（Viva 已弃用，skill 已清理）

技术路线（讨论定稿，前后端分离）：
- `go run ./cmd/tree` 起本地 server（`go:embed web/dist` 单二进制），打印 URL + 自动开浏览器；开发时前端 `vite dev` 代 `proxy` 到 Go；桌面感后续再套 webview 壳（Wails/Tauri/Electron），先浏览器跑通。
- 前端：`React + BlockNote`（`ProseMirror/TipTap` 之上）二次开发；自定义块：`text/reasoning/toolcall/toolresult/subagent/Diff/文件`；侧栏 `Branch(0/1/2)` 树手写，不用现成 Notion 克隆整站。
- 块约束：只做展现、不做拖拽排序、不做 `/` 转块嵌套拖；中央单块流全宽左对齐、去气泡（`Bubble/Justify` 退掉）；`files|record|bubbles` 三 tab 删除，`文件+Diff` 降级为流顶置块；最后一块为可编辑输入块（`Cmd+Enter` 发送变只读再长新空块），输入块先放滚动区外；模型切换下沉底瘦状态栏，顶栏只留分支名+状态。

许可证（2026-12-09 已核验，免费商用结论）：
- `ProseMirror`：`MIT`，官网明示可商用，随便用。
- `TipTap` 核心：`MIT`（`ueberdosis/tiptap`），随便用；**Pro 扩展**（协同注释/版本/文档转换/AI）要订阅，别碰。
- `BlockNote` 核心（`@blocknote/core/react/mantine`）：`MPL-2.0`，允许闭源商用无需订阅；义务仅一条：改了 BN 自己的源文件才需公开，自有业务代码不用开源。`@blocknote/xl-*`（AI/多列/导出 PDF/Word/ODT/邮件）是 `GPL-3.0 OR PROPRIETARY`，闭源用须买 Business（$195/月），`package.json` 锁死只装核心三件，禁 `xl-*`。
- 旧 `.agents/skills/building-with-viva/`（SKILL.md/recipes.md/VERSION）已删除；`viva dev/build/package/doctor/vet` 命令作废；`ui/viva/` 已删除，`go.mod` 内 viva 依赖待后端 `--serve` 落地时一起摘（本轮只删 UI 目录，不改 Go 代码）。

## 6. Subagent 派发协议（本仓最高优先级）

主线程=调度器：对齐、拆任务、派发、验收汇报。轻活主线，重活（多目录/多文件/长测试/并行调研）派 subagent。
- 派 explore/refactor 必要求先加载 ast-grep skill，走 `outline→rules→dry-run`，搞不定回退 rg；验收查此链。
- 派 web 前端任务必须给足目标/背景/路径/范围/约束/验收/验证；verify：后端定向 `go test` + 前端 `vitest/playwright`（`web/` 落地后补齐断言），旧 viva 的 `app.Driver → headless layout/tree/expect → 实窗` 链路作废。
- 派写任务一次一个（串行），必须给足：目标/背景/路径/范围/约束/验收/验证，不全先补齐。派完简短汇报即结束，不轮询、不重复派。
- 读/调研可并行，全部返回再综合，不提前下结论。
- 先搜索/复用，不造轮子；`gh` 看 GitHub。

## 7. 文件与 Git / 测试

- 编辑用内置工具，禁 `python`；禁 Worktree；无明确允许禁 `commit/push/tag`（含 subagent），改完保持未提交等确认。
- commit 禁 `Co-authored-by`。平时定向测试，发布前才跑全量（`go test ./...`）；默认禁全量。
- 只在核心处加测试（核心逻辑/信任边界/回归风险），禁装饰性单测。
- Go 1.27+，`gofmt/go vet/go test` 全绿才算完（旧 `viva vet` 作废；前端命令待 `web/` 落地后补）。

`gofmt` 全净，`go test` 全绿即收工。
