# tree-web

tree agent harness 的 Web UI（React + TipTap + react-markdown）。只做展示与交互壳，
以后端契约为准；后端未就绪时显示离线空态，不编任何假数据。

## 许可（必读）

| 依赖 | 许可 | 结论 |
|---|---|---|
| ProseMirror | MIT（官网明示可商用） | 随便用 |
| TipTap 核心（`@tiptap/react` + `@tiptap/starter-kit`） | MIT | 随便用，**Pro 扩展别碰** |
| react-markdown + remark-gfm | MIT | 历史只读渲染，随便用 |

历史渲染走 `react-markdown`（纯 React，无编辑器 schema），
输入走单 TipTap 实例（`StarterKit` 仅段落），不装 BlockNote/Mantine。

## 概念（T6：名词英文，动词中文）

- `Branch`：项目筐，只装 Thread ID（`{id,title,threadIds}`），不跑 loop，可切。
- `Thread`：顶层会话（`parentThreadId` 为空），可开子。
- `SubThread`：子会话（`parentThreadId` 必填，`children` 恒空，无 spawn 入口）。
- `ThreadKind`：`worker | scout | reviewer`（`defaults.kinds` 键保留原值）。
- 侧栏三级：`Branch 筐 → Thread → SubThread`（筐可切；SubThread 行无 `+` 入口）。

## 布局（AGENTS.md §5）

- 侧栏：`Branch/Thread/SubThread` 树，手写；标题 `Threads`；节点类 `node-title`；
  折叠 key `tree.threads.collapsed`；级联删除文案按 `Delete N SubThreads` 口径（动词中文、名词英文）。
- 中央：单文档（Notion 形），历史只读 + 尾部 TipTap 输入，无独立 composer。
  - 标题 `h1` = title；user 原话进引用块；
    assistant 正文经 `react-markdown + remark-gfm` 解析进排版块；
    toolcall + 紧随 tool 结果按 ToolID 配对压成 `toolrun` 纯 React 折叠块
    （`$ name ›`，默认折叠，点开展开暗色 terminal）；
    孤儿 tool 结果回退代码块；spawn 在调用处内联 SubThread 卡
    （`SubThread created: title (kind) ›`，整行可点跳转，经 `ViewSpan.subthread` 消费）；
    done 在 user 消息位置内联一行（点跳 SubThread，`parseDoneLabel` 主语为子会话）。
  - `dispatch` 卡标题为“来自父 Thread 指令（`parentThreadId`）”，来源只取 `parentThreadId`。
  - reasoning 进原生 `details` 折叠块，不再走代码块。
- 输入：文档尾 TipTap 单实例（仅段落），`Cmd/Ctrl+Enter` 发送后清空回焦；
  切 Thread 清空输入；历史纯只读，SSE 刷新不丢输入光标；
  非 Branch 筐（Thread/SubThread）才显示输入，Branch 筐无 loop 无输入。
- 底部：瘦状态栏（provider/model 二合一下拉 + usage/后端状态；选项来自 `GET /api/providers`，切换走 `POST /api/providers/current` 切运行时 + `PUT /api/threads/{id}/provider` 改当前会话，主模型只走底栏）。

## 后端联调点

已按契约接好（`src/api/client.ts`，无历史兼容）：

- `GET /api/health`（启动探测，失败即离线空态）
- `GET /api/branches` / `POST /api/branches`（建 Branch 筐 `{title?}`，只建筐不跑 loop）
- `GET /api/branches/{branchId}`（取筐；`{id,title,threadIds}`）
- `POST /api/branches/{branchId}/threads`（建 Thread `{title?,workspaces?,providerId?,model?}`）
- `GET /api/threads/{id}`（Thread/SubThread 全量；`parentThreadId` 区分，SubThread `children` 恒空）
- `POST /api/threads/{id}/prompt`（body `{text}`，回 `{taskId}`）
- `POST /api/threads/{id}/subthreads`（开 SubThread `{title?,task,kind?}` → 201 `{subthreadId,title,taskId}`；子单来源走设置工种值，不接受模型透传；禁开子/已归档/满员 409）
- `POST /api/threads/{id}/interrupt`
- `DELETE /api/threads/{id}`（Thread 级联删整棵子树，SubThread 删单个）
- `POST /api/threads/{id}/archive {archived}`（归档/取消归档，侧栏可切换显示已归档）
- `PUT /api/threads/{id}/workspaces`（事后绑定工作区）
- `PUT /api/threads/{id}/provider`（改当前会话显式模型 `{providerId?,model?}`，主模型走底栏用这个）
- `GET /api/providers` / `POST /api/providers/current`（provider 列表与热切换，主会话运行时快照）
- `PUT /api/providers/:id` / `GET /api/providers/:id/models` / `GET /api/config/defaults` / `PUT /api/config/defaults`（供应商配置与子会话工种默认，`defaults.kinds` 只认 `worker|scout|reviewer`，主会话忽略工种/全局）
- `POST /api/fs/pick`（原生目录选择：后端弹系统框，取消为 `{path:null,cancelled:true}`）
- `GET /api/events`（SSE，`{type,threadId,parentThreadId?,branchId?,taskId?,callId?,payload,at}`；`thread.created/completed/failed/interrupted/deleted/archived/turn_started/tool_started/tool_finished/task_updated`；`task.updated` 载荷 `text_delta/reasoning_delta/reasoning_summary_delta/tool_args_delta/usage/done`）

等后端 `--serve` 就绪：

1. 真实 shape 以后端为准做一次字段联调
   （前端已按 `id/branchId/parentThreadId/kind/title/status/children/messages/summary/verdict/workspaces/providerId/model` 写死；无 `depth/parentId/goal`，无 provider 别名）。
2. `prompt` 的增量流式目前是“发完拉全量 + `task.updated` 拼 `liveMap`”，流式拼块等事件 type 定稿后再细化。
3. 侧栏已接 `新建 Thread/删除/归档/取消归档/新建 SubThread/切 Branch 筐`（`archive/delete/spawn` 经 client 直调；
   SubThread 无 spawn 入口、运行中禁删由后端 409 兜底）。
4. 顶置文件/Diff 暂无数据源（后端无 files 接口）：live 下隐藏，
   等后端 `Diff` 下发格式确定后以 `FileDiffBar` 接真数据。

## 未验证项（声明）

- 真机浏览器渲染 / IME 中文输入：仅 `bun run build` 通过，未在浏览器实测。
