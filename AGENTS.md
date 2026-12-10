# treeagent — AGENTS.md

> Go 后端 + Web 前端的 agent harness。愿景：代码版 Notion，一切皆块（侧栏是 page 树，Branch 是块容器，Block 是内容）。
> 本文件只留硬约束与口径；实现细节（结构体、路由、事件、字段全表）以代码为准，不在此复述。

## 1. 三层模型（锁死，不可扩展）

```
Tree（产品/一棵树）
└── Branch（项目筐）
    └── Thread（主会话 = 主 agent）
        └── SubThread（子会话 = 派发出去的子 agent）
```

- **Branch**：只装 Thread ID、不跑 loop；绑定单个文件夹不可改，`Workspaces` 只允许 0 或 1 个（>1 报错，派生只用第 0 个）。空=临时会话，筐下建 Thread 兜底 `/tmp/tree`（`session.TempWorkspaceDir`）。删 Branch 级联删整棵子树，运行中拒绝（409）。ID=`br_N`，空标题：已绑定取路径名、未绑定取「临时会话」。
- **Thread**：跑 `runLoop` 的主 agent，可用 `spawn` 工具开 SubThread。ID=`th_N`（与 SubThread 共用同一序列），`parentThreadId` 为空。
- **SubThread**：只能经 agent `spawn` 工具创建（无手建口）；只拿 `Title + Workspace 路径约束`，不拿父全历史，首条为 `dispatch` 块；终态经 `wakeParent` 只回 `Summary/Diff/Verdict`（父跑中只追加、空闲起新 turn）。`children` 恒空。`kind`：`worker`（全工具、可再开子）/ `scout`（只读、禁开子）/ `reviewer`（出 `verdict`，不自动合回）。
- 层级锁死 3 层，禁套娃：SubThread 的开子入口前后端都灰掉。同父同时 running 上限 4（`MaxRunningSubThreads`），第 5 个拒绝、无排队。
- 全 Thread 共享同一份磁盘 checkout，不拷贝；Workspace 是范围、随 Branch 走，不单独改。`--isolated`（git worktree）默认关、opt-in 才开。Revert=截断消息+按存的 `Diff` 逆向回滚；合回/Pull 一律显式，绝不自动合。
- 工具缺路径时默认 `Workspaces[0]` 为 cwd，跨仓必须显式指；目录搬家弹 Locate，不自动复制。落盘：`~/.local/share/tree/threads/`（`br_*.json` + `th_*/meta.json + thread.jsonl`）。

## 2. 运行模型

- `prompt → runLoop`，单 Thread 串行；子复用同一 loop 换定义。
- 工具全自动放行、无审批（`Approve` 为 no-op，`awaiting_approval` 永不进入）；唯一硬拦是 Scope 越界（路径不在 Workspace 范围内）。
- 跑中发消息走 steer 空挡插入：不 cancel 当前 turn、只追加 user 消息落盘，当前 loop 在下一迭代边界（本轮回复+工具批次完成后）消费；硬停走 Interrupt/停止按钮，两者勿混。
- Scheduler：同 Repo 写互斥串行、读可并行；取消 DFS 向下；失败只重试该子树（新 Attempt）；写先存 `Diff` 备回滚。
- `EventBus → SSE`；Web/CLI/Remote 都是 `Engine` 客户端。

## 3. 项目说明注入（口径勿改，改了必漂移）

`buildReq` 每 turn 只读各 Workspace **根**的 `AGENTS.md`（`internal/engine/instructions.go`：同路径去重、64KiB 上限、缺文件跳过），前置为首条 `system` 消息；SubThread 经继承 Workspace 同样生效。不向上爬目录、不读全局说明。不注入时模型看不到硬约束，必然复活已废弃的东西。

## 4. LLM、配置与在线更新

- 内部只认统一 `Message/Blocks/ToolDef/StreamEvent`；Chat/Responses/Anthropic 三协议各一文件做转换，Go 手写 `net/http+SSE`，不用各家 SDK。既知坑：Chat 按 `index` 拼 `arguments`；Responses 区分 `id` 与 `call_id`；Anthropic `thinking+signature` 原样回传；流 `start→delta→stop` 拼完整 toolcall 再投递；只在首字节前可重试；单测用 `testdata/*.sse.jsonl` 回放。LLM 请求头统一带 `x-session-id`：值=该会话的 `th_` ID（同会话各轮固定，SubThread 用自身 ID 与父隔离），只进请求头不进请求体；一次性调用（如 LLM 起名）不带。
- 配置 `~/.config/tree/config.toml`（0600）：Key 三选一 `api_key > api_key_file > api_key_env`，明文直写允许但启动 warn，日志/展示永不吐明文。供应商须有 `model_profiles`（新建至少 1 个，旧无档案配置 `Validate` 报错重配，旧键直接忽略）；档案项 `{id, context/output tokens, thinking_options, parallel_tool_calls?, system_prompt_updates?}`，`0/nil`=未知省略。
- 模型选择：主会话只有显式（新建继承选中会话或底栏现值，底栏切换即改当前会话）；子会话唯一来源 `[defaults.kinds.worker|scout|reviewer]`（空则用父主模型），绝不经 `spawn` 工具透传。`[defaults] provider/model` 仅老盘兼容，新代码忽略。
- 思考强度：`ThinkingEffort` 规范化 trim+小写，白名单 空/`off|none|minimal|low|medium|high|xhigh|max`（`on` 为二进制档、各协议自译），非法 400。优先级：会话显式 → 档案 `ThinkingOptions[0]` → 空（网关默认）。映射：chat 发 `reasoning_effort`、responses 发 `reasoning.effort`（空/`off`/`none` 省略，`parallel_tool_calls` 仅档案 `false` 时发）；anthropic 按档位发 `thinking.budget_tokens`（`off/none` 发 `disabled`、空不加字段），必要时把 `max_tokens` 抬升到 `budget+1024`。`max_tokens`：req>0 用 req，否则档案值，否则 4096。
- 在线更新（单二进制原地替换，`transport` 只定 `Updater` 接口，实现在 `cmd/tree/updater.go`）：`GET /api/version`（20 分钟缓存，`?force=1` 刷新）、`POST /api/update`（无更新 200 `alreadyUpToDate`；成功先回响应再延迟重启）、`POST /api/rollback`（无 `.backup` 回 409）。安全域勿动：https + github host 白名单逐跳验、下载上限 200MB、API 30s/下载 10min 超时、token 只取 env `UPDATE_GITHUB_TOKEN` 且只发 `api.github.com`、有 `checksums.txt` 必验、临时文件落 exe 同目录、开发模式（`go-build`/系统临时目录）拒绝、`.backup` 单级。

## 5. 分层与 import 铁律

```
cmd/tree/            // web server 启动器，薄
webdist_*.go         // 根内嵌 holder：dev 空 / release 烤 web/dist（-tags release）
internal/engine/     // scheduler+loop（spawn、branches、persist）
internal/session/    // Branch/Thread/SubThread 类型 + 落盘
internal/providers/  // 三协议转换器
internal/tools/      // registry+exec+permission+mcp
internal/transport/  // Engine iface + EventBus + http（REST/SSE）
web/                 // React 前端，独立构建，go:embed 进二进制
```

**`internal/engine|session|tools|providers|transport` 永不 import 任何 UI**；前后端只经 `transport/http` 通信，保证 `go test ./internal/...` 不依赖 UI。

## 6. Web UI

- `go run ./cmd/tree` 起本地服务（读磁盘 `web/dist`，缺失走提示页），默认不开浏览器（`--open` 才开）；开发时 `bun run dev` 代理到 Go。
- 前端：React + TipTap（仅尾输入一处单实例）+ react-markdown 历史只读渲染，侧栏三级树手写。只用 MIT 核心依赖（ProseMirror / TipTap 核心 / react-markdown+remark-gfm），禁 GPL/Proprietary 扩展与 TipTap Pro，禁 BlockNote/Mantine。
- 中央单文档全宽左对齐，无独立 composer：消息流尾空段落即输入位（历史纯只读、仅尾块可编辑），`Cmd/Ctrl+Enter` 发送；模型切换沉底瘦状态栏。
- 尾输入草稿按 `threadId` 各存各的（`web/src/components/tailDrafts.ts`）：切 Thread 装回不清空、`Cmd+Z` 不跨 Thread、发送成功才丢弃该 Thread 草稿。
- 路由与事件统一走 `th_` 与 `thread.*`（定义在 `internal/transport/http`，以代码为准）；无手建 SubThread 口、无单改 Workspaces 口。级联删除文案口径：`Delete N SubThreads`（名词英文、动词中文）。

## 7. SubThread 派发协议（本仓最高优先级）

主线程=调度器：对齐、拆任务、派发、验收汇报。轻活主线做，重活（多目录/多文件/长测试/并行调研）派 SubThread（口语 subagent 即 SubThread）。

- 派 explore/refactor 必须先加载 ast-grep skill，走 `outline→rules→dry-run`，搞不定回退 rg；验收查此链。
- 派写任务一次一个、且任务要小（一次一两个改动点，大活拆多轮串行）；必须给足目标/背景/路径/范围/约束/验收/验证，不全先补齐。派完简短汇报即结束，不轮询、不重复派。
- 读/调研可并行，全部返回再综合，不提前下结论。先搜索/复用，不造轮子；`gh` 看 GitHub。

## 8. 文件、Git 与测试

- 编辑用内置工具，禁 `python`；禁 Worktree；无明确允许禁 `commit/push/tag`（含 SubThread），改完保持未提交等确认。
- 单文件 <1000 行（`wc -l`）：超限按职责拆文件/拆包（`bun.lock`、构建产物、`testdata` 除外）。发版红线：`internal/guard/lines_test.go`（只查手写源码 `.go/.ts/.tsx/.css`）+ `release.yml` 的红线校验步（`gofmt`/`go vet`/`go test ./internal/...`）双拦，超限直接红灯拦发版。
- commit 禁 `Co-authored-by`。平时定向测试、禁默认全量，发布前才跑全量。
- commit 须写清具体变更：标题中文一句话，body 说清改了什么/为什么；用户可见的加 `Release-Note: 一句话` 页脚。发版唯一入口是 release skill（`.agents/skills/release/SKILL.md`）：Agent 从上个 tag 汇总到当前，落盘 `changelogs/<版本>.md`，Release 页面直接读该文件。
- 测试只在出 bug 时补：先写最小复现测试捕获 bug 再修；无 bug 不主动加测试，禁装饰性/覆盖率式单测。
- 收工标准：`gofmt` 全净、`go vet` 与定向 `go test` 全绿；前端在 `web/` 下跑 `bun run build`（=`tsc --noEmit && vite build`）。
