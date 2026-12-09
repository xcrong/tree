# Tree 产品概念规范（已落地（2026-12-09））

> 状态：已落地（2026-12-09）。名词英文 + 动词中文；Branch=项目筐 / Thread=主会话 / SubThread=子会话；Title；统一 th_；三级路由；统一 thread.*。
> 相关实现：`internal/session/tree.go`（`Branch`/`Thread`/`SubThread`/`ThreadKind`）、`internal/engine/loop.go`（`CreateBranch`/`CreateThread`/`SpawnSubThread`）、`internal/transport/http.go`（REST）、`web/README.md`（侧栏/中央文档）。

## 1. 一句话

```
Tree（产品/一棵树）
└── Branch（枝条 = 项目）
    └── Thread（会话 = 主 agent）
        └── SubThread（子会话 = subagent）
```

- Tree 是产品名，也是顶层容器。
- Branch 是 Tree 上的枝条，**等价于项目（Project）**。
- Thread 是 Branch 下面的会话，**等价于 session**，里面跑的是主 agent。
- SubThread 是 Thread 里主 agent 调度起来的 subagent 会话。

## 2. 定义

### Tree（树/产品）

- 整个应用。一棵树。
- 不对应任何单个代码结构体，是 `Tree = Branch 集合 + Engine + Web UI` 的总称。
- 磁盘落盘目录 `~/.local/share/tree/threads/` 下的所有 `br_*.json + th_*/（meta.json + thread.jsonl）` 都属于同一棵 Tree。

### Branch（枝条 = 项目）

- 用户视角的“一枝”：一个项目。
- 例如：`tree` 仓库本身、一个新 App、一次调研主题。
- 职责：装 Thread 的筐 + 调度域。跨项目默认不共享 Workspace。
- 生命周期：创建 → 名下有 N 个 Thread → 归档/删除（删 Branch 级联删整棵子树，见 `Engine.DeleteThread` 注释）。

### Thread（会话 = 主 agent）

- Branch 下面的一个会话。用户发 prompt 起 `runLoop` 的单位。
- 里面跑的是**主 agent**：全工具（`worker`），可调 `spawn` 工具开 SubThread。
- 单 Thread 串行（`Prompt` 用 `TryLock` 快拒“正在跑”）。
- 对应代码的 Thread（`Kind=worker` 主力）。

### SubThread（子会话 = subagent）

- Thread 的主 agent 通过 `spawn {name?, task*, kind?}` 调度起来的子 agent。
- 只拿 `Title + Workspace 路径约束` 包，不拿父全历史；首条消息为 `dispatch` 块。
- 终态后 `wakeParent` 把摘要/失败回抛给父 Thread（父跑中只追加，父空闲起新 turn）。
- `kind`：`worker`（实现，可再开子） / `scout`（搜集，`ReadOnly`，禁开子） / `reviewer`（审 Diff，出 `verdict`，不自动合回）。
- SubThread 无开子入口（前后端都灰掉）。

## 3. 层级与数量

- 深度锁死 3 层：`Branch(项目) → Thread(主) → SubThread(子)`，禁再套娃。
- 同父下同时 running 上限 4，第 5 个拒绝（`MaxRunningSubThreads=4`，无真排队，调用方稍后重试）。
- 层级编号统一为 Branch/Thread/SubThread 三类型（历史：曾用 Depth0/Depth1/Depth2 称 Branch根筐/Session/SubSession，已于 2026-12-09 落地统一）。

## 4. 现状差异（已落地，逐项划掉）

1. ~~结构体名统一叫 `Branch`，注释里 `Depth0=Branch根筐 / Depth1=Session / Depth2=SubSession`，和本规范的 `Branch=项目 / Thread / SubThread` 对不上。~~ → 已落地：`session/tree.go` 已拆为 `Branch`/`Thread`/`SubThread`/`ThreadKind` 三类型，注释同步三名。
2. ~~`Engine.CreateBranch` 实际建的是 Thread（Depth1），按本规范应叫 `CreateThread`；建 Branch（项目筐）的接口目前缺失（靠调用方自行组织 Depth0）。~~ → 已落地：`CreateBranch` 只建项目筐，`CreateThread` 建主会话，`SpawnSubThread` 开子会话，三接口各归其位。
3. ~~`DefaultGoal = "NewThread"`、`SessionKind`、`store.go` 的“会话/分支”混用（分支头/会话目录/会话文件），前后端提示文案（“分支正在跑”“子分支”）都要按本规范过一遍。~~ → 已落地：统一为 `DefaultThreadTitle`/`DefaultBranchTitle`/`ThreadKind`，落盘与提示文案统一 `Thread`/`SubThread`，`wakeParent` 主语为“子会话”。
4. ~~前端侧栏文案 `Branch(0/1/2)`、`新建子会话`、`Subagent created` 与本规范的 Branch/Thread/SubThread 三词要对齐。~~ → 已落地：侧栏为 `Branch → Thread → SubThread` 三级，`SubThread` 行无开子入口，`SubThread created` 卡与 `thread.*` 事件对齐。
5. ~~`AGENTS.md §1` 的“三层压成一层：只有 Branch”是旧口径，统一时按本文重写。~~ → 已落地：`AGENTS.md §1` 已按本文 §1-§3 重写为三层定义。

## 5. 落地验收单（2026-12-09 已落地）

- [x] 定名已落地：主词为 `Branch`/`Thread`/`SubThread`/`ThreadKind`/`Title`，口语 subagent 即 SubThread（子会话）。
- [x] 代码已落地：`session/tree.go` 为 `Branch`/`Thread`/`SubThread` 三类型，`CreateBranch` 建项目筐、`CreateThread` 建主会话、`SpawnSubThread {title,task,kind}` 开子会话。
- [x] API 已落地：`POST /api/branches` 建项目筐，`POST /api/branches/{branchId}/threads` 建 Thread，`POST /api/threads/{id}/subthreads` 出参 `{subthreadId,title,taskId}`，事件统一 `thread.*`。
- [x] 文档已落地：`AGENTS.md §1/§5/§6`、`web/README.md`、`hintPage` 已按三层三路由与 `thread.*` 重写。
- [x] 测试已落地：`tree_test.go`、`branch_test.go`、`http_test.go` 已同步三名与新路由，旧键仅在历史断言中出现。
