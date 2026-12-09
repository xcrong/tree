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

- 侧栏：Branch(0/1/2) 树，手写；Depth2 的 fork 入口不渲染（MaxDepth=2）。
- 中央：单文档（Notion 形），一分支一个可编辑 editor，无独立 composer。
  - 标题 `h1` = Goal；user 原话进引用块；
    assistant 正文经 markdown 解析进排版块；
    reasoning/toolcall/toolresult 进代码块；subagent 进文档下方导航卡。
- 输入：文档尾独立输入块（历史只读锁死，只有尾块可编辑），
  当前块 `Cmd/Ctrl+Enter` 发给 agent发送后清空；历史块改不动，
  SSE 刷新不再丢输入光标。
- 底部：瘦状态栏（provider 选择 + model 文本 + usage/后端状态）。

## 后端联调点

已按契约接好（`src/api/client.ts`）：

- `GET /api/health`（启动探测，失败即离线空态）
- `GET /api/branches` / `POST /api/branches`
- `GET /api/branches/:id`（列表只回摘要，选中补拉全量才有 messages）
- `POST /api/branches/:id/prompt`（body `{text}`，回 `{taskId}`）
- `POST /api/branches/:id/interrupt`
- `DELETE /api/branches/:id`
- `POST /api/branches/:id/archive`
- `GET /api/providers` / `POST /api/providers/current`（provider 列表与热切换）
- `GET /api/events`（SSE，`{type, branchId, payload, at}`；收到后拉全量刷新）

等后端 `--serve` 就绪：

1. 真实 `GET /api/branches`  shape 以后端为准做一次字段联调
  （前端已按 `id/parentId/depth/kind/goal/status/workspaces` 写死）。
2. `prompt` 的增量流式（`turn.started/tool.started/finished/task.updated`）
   目前是“发完拉全量”，流式拼块等事件 type 定稿后再细化。
3. `archive/delete` 按钮尚未接 UI（client 已备好），等分支生命周期联调时再加。
4. 顶置文件/Diff 暂无数据源（后端无 files 接口）：live 下隐藏，
   等后端 `Diff` 下发格式确定后以 `FileDiffBar` 接真数据。

## 未验证项（声明）

- 真机浏览器渲染 / IME 中文输入：仅 `bun run build` 通过，未在浏览器实测。
- BlockNote 版本升级：锁定 `0.26.x` 核心三件；升级前重查 xl-* 污染。
