# Tree 产品概念规范（草案，留待统一）

> 状态：只记录目标概念，不改代码。代码统一另起任务。
> 相关实现：`internal/session/tree.go`（`Branch`/`Depth`/`Kind`）、`internal/engine/loop.go`（`CreateBranch`/`Spawn`）、`internal/transport/http.go`（REST）、`web/README.md`（侧栏/中央文档）。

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
- 磁盘落盘目录 `~/.local/share/tree/sessions/` 下的所有 `br_*.jsonl` 都属于同一棵 Tree。

### Branch（枝条 = 项目）

- 用户视角的“一枝”：一个项目。
- 例如：`tree` 仓库本身、一个新 App、一次调研主题。
- 职责：装 Thread 的筐 + 调度域。跨项目默认不共享 Workspace。
- 生命周期：创建 → 名下有 N 个 Thread → 归档/删除（删 Branch 不级联删 Thread，Thread 变孤儿由侧栏兜底挂载，见 `Engine.DeleteBranch` 注释）。

### Thread（会话 = 主 agent）

- Branch 下面的一个会话。用户发 prompt 起 `runLoop` 的单位。
- 里面跑的是**主 agent**：全工具（`worker`），可调 `spawn` 工具开 SubThread。
- 单 Thread 串行（`Prompt` 用 `TryLock` 快拒“正在跑”）。
- 对应现有代码的 `Depth1` 分支（`Kind=worker` 主力）。

### SubThread（子会话 = subagent）

- Thread 的主 agent 通过 `spawn {name?, task*, kind?}` 调度起来的子 agent。
- 只拿 `Goal + Workspace 路径约束` 包，不拿父全历史；首条消息为 `dispatch` 块。
- 终态后 `wakeParent` 把摘要/失败回抛给父 Thread（父跑中只追加，父空闲起新 turn）。
- `kind`：`worker`（实现，可再开子） / `scout`（搜集，`ReadOnly`，禁 spawn） / `reviewer`（审 Diff，出 `verdict`，不自动合回）。
- 对应现有代码的 `Depth2` 分支（`MaxDepth=2`，Depth2 的 spawn 按钮灰掉）。

## 3. 层级与数量

- 深度锁死 3 层：`Branch(项目) → Thread(主) → SubThread(子)`，禁再套娃。
- 同父下同时 running 上限 4，第 5 个拒绝（`MaxRunningSubs=4`，无真排队，调用方稍后重试）。
- 现状 Depth 编号（待统一时重命名）：
  - `Depth0` = 预留根筐（只调度不跑 LLM，生产 `CreateBranch` 实际直接建 Depth1，Depth0 目前只在单测出现）。
  - `Depth1` = 本规范的 Thread。
  - `Depth2` = 本规范的 SubThread。

## 4. 现状差异（统一时要改的）

1. 结构体名统一叫 `Branch`，注释里 `Depth0=Branch根筐 / Depth1=Session / Depth2=SubSession`，和本规范的 `Branch=项目 / Thread / SubThread` 对不上。
2. `Engine.CreateBranch` 实际建的是 Thread（Depth1），按本规范应叫 `CreateThread`；建 Branch（项目筐）的接口目前缺失（靠调用方自行组织 Depth0）。
3. `DefaultGoal = "NewThread"`、`SessionKind`、`store.go` 的“会话/分支”混用（分支头/会话目录/会话文件），前后端提示文案（“分支正在跑”“子分支”）都要按本规范过一遍。
4. 前端侧栏文案 `Branch(0/1/2)`、`新建子会话`、`Subagent created` 与本规范的 Branch/Thread/SubThread 三词要对齐。
5. `AGENTS.md §1` 的“三层压成一层：只有 Branch”是旧口径，统一时按本文重写。

## 5. 留待统一 TODO（不属本文任务）

- [ ] 定名：`Project/Branch` 二选一为主词，另一为别名；`Thread/Session` 同理；`SubThread/SubSession/subagent` 同理。
- [ ] 代码：`session/tree.go` 加 `IsProject/IsThread/IsSubThread`（或重命名），`CreateBranch → CreateProject/CreateThread` 拆分，`Spawn` 参数 `name/task` 与 `goal` 对齐。
- [ ] API：`POST /api/branches` 是建项目还是建 Thread 要定死；`spawn` 出参 `depth/goal` 按新名走。
- [ ] 文档：`AGENTS.md §1/§5/§6`、`web/README.md` 布局与联调点、`hintPage` 文案批量替换。
- [ ] 测试：`tree_test.go`、`branch_test.go`、`http_test.go` 里的 Depth0/分支字样同步改。
