# tree-web

tree agent harness 的 Web UI（React + BlockNote）。只做展示与交互壳，
以后端契约为准；后端未就绪时显示离线空态，不编任何假数据。

## 许可（必读）

| 依赖 | 许可 | 结论 |
|---|---|---|
| ProseMirror | MIT（官网明示可商用） | 随便用 |
| TipTap 核心（`ueberdosis/tiptap`） | MIT | 随便用，**Pro 扩展别碰** |
| BlockNote 核心（`@blocknote/core/react/mantine`） | MPL-2.0 | 允许闭源商用；义务仅一条：改了 BN 自己的源文件才需公开。本项目只调包、不改 BN 源码 |

**禁装 `@blocknote/xl-*`**（`xl-ai/xl-pdf/xl-docx/...` 是 `GPL-3.0 OR PROPRIETARY`，
闭源用须买 Business）。`package.json` 只锁核心三件，CI/验收用
`grep -r "xl-" package.json` 卡住。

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
- 中央：单文档（Notion 形），一分支一个可编辑 editor，无独立 composer。
  - 标题 `h1` = Goal；user 原话进引用块；
    assistant 正文经 markdown 解析进排版块；
    toolcall + 紧随 tool 结果按 ToolID 配对压成 `toolrun` 自定义块
   （`Ran N commands ›` / `$ cmd`，默认折叠，点开展开暗色 terminal）；
    孤儿 tool 结果回退代码块；subagent 进文档下方单行导航
    （`Subagent created: goal (kind) ›`，整行可点跳转）。
- 输入：文档尾独立输入块（历史只读锁死，只有尾块可编辑），
  当前块 `Cmd/Ctrl+Enter` 发给 agent发送后清空；历史块改不动，
  SSE 刷新不再丢输入光标。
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
- BlockNote 版本升级：锁定 `0.26.x` 核心三件；升级前重查 xl-* 污染。
