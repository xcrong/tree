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

## 开发

```sh
cd web
bun install
bun run dev     # http://localhost:5173，/api 代理到 Go 服务
bun run build
```

无后端时页面显示离线空态（侧栏空、中央提示、输入禁用），不断言任何假数据。

## 布局（AGENTS.md §5）

- 侧栏：Branch(0/1/2) 树，手写；Depth2 的 spawn 入口不渲染（MaxDepth=2）。
- 中央：单文档（Notion 形），历史只读 + 尾部 TipTap 输入，无独立 composer。
  - 标题 `h1` = Goal；user 原话进引用块；
    assistant 正文经 `react-markdown + remark-gfm` 解析进排版块；
    toolcall + 紧随 tool 结果按 ToolID 配对压成 `toolrun` 纯 React 折叠块
   （`Ran N commands ›` / `$ cmd`，默认折叠，点开展开暗色 terminal）；
    孤儿 tool 结果回退代码块；spawn 在调用处内联子分支卡
    （`Subagent created: goal (kind) ›`，整行可点跳转）；
    done 在 user 消息位置内联一行（点跳子分支）。
  - reasoning 进原生 `details` 折叠块，不再走代码块。
- 输入：文档尾 TipTap 单实例（仅段落），`Cmd/Ctrl+Enter` 发送后清空回焦；
  切分支清空输入；历史纯只读，SSE 刷新不丢输入光标。
- 底部：瘦状态栏（provider 选择器 + model 选择器 + usage/后端状态；两项选项均来自 `GET /api/providers`，切换走 `POST /api/providers/current`）。

## 后端联调点

已按契约接好（`src/api/client.ts`）：

- `GET /api/health`（启动探测，失败即离线空态）
- `GET /api/branches` / `POST /api/branches`
- `GET /api/branches/:id`（列表只回摘要，选中补拉全量才有 messages）
- `POST /api/branches/:id/prompt`（body `{text}`，回 `{taskId}`）
- `POST /api/branches/:id/interrupt`
- `DELETE /api/branches/:id`
- `POST /api/branches/:id/spawn {name, task, kind?}` -> 201 全量（子会话新建并自动启动，首条为 dispatch 指令块，Depth2/已归档/满员 409）
- `POST /api/branches/:id/archive {archived}`（归档/取消归档，侧栏可切换显示已归档）
- `GET /api/providers` / `POST /api/providers/current`（provider 列表与热切换）
- `GET /api/events`（SSE，`{type, branchId, payload, at}`；收到后拉全量刷新）

等后端 `--serve` 就绪：

1. 真实 `GET /api/branches`  shape 以后端为准做一次字段联调
  （前端已按 `id/parentId/depth/kind/goal/status/workspaces` 写死）。
2. `prompt` 的增量流式（`turn.started/tool.started/finished/task.updated`）
   目前是“发完拉全量”，流式拼块等事件 type 定稿后再细化。
3. 侧栏已接 `新建/删除/归档/取消归档/新建子会话`（`archive/delete/spawn` 经 client 直调；
   Depth0 根筐禁删禁归档、Depth2 禁 spawn、运行中禁删由后端 409 兜底）。
4. 顶置文件/Diff 暂无数据源（后端无 files 接口）：live 下隐藏，
   等后端 `Diff` 下发格式确定后以 `FileDiffBar` 接真数据。

## 未验证项（声明）

- 真机浏览器渲染 / IME 中文输入：仅 `bun run build` 通过，未在浏览器实测。
