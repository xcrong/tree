# tree-web

tree agent harness 的 Web UI（React + BlockNote）。只做展示与交互壳，
以后端契约为准；后端未就绪时用本地 mock 照常渲染。

## 许可（必读）

| 依赖 | 许可 | 结论 |
|---|---|---|
| ProseMirror | MIT（官网明示可商用） | 随便用 |
| TipTap 核心 | MIT（`ueberdosis/tiptap`） | 随便用，**Pro 扩展别碰** |
| BlockNote 核心（`@blocknote/core/react/mantine`） | MPL-2.0 | 允许闭源商用；义务仅一条：改了 BN 自己的源文件才需公开。本项目只调包、不改 BN 源码 |

**禁装 `@blocknote/xl-*`**（`xl-ai/xl-pdf/xl-docx/...` 是 `GPL-3.0 OR PROPRIETARY`，
闭源用须买 Business）。`package.json` 只锁核心三件，CI/验收用
`grep -r "xl-" package.json` 卡住。

## 开发

```sh
cd web
pnpm install
pnpm dev        # http://localhost:5173，/api 代理到 http://localhost:8080
pnpm build
```

无后端时页面自动降级 mock（侧栏树 + 块流 + 输入块 + 状态栏均可渲染，
侧栏出现 `mock` 角标）。

## 布局（AGENTS.md §5）

- 侧栏：Branch(0/1/2) 树，手写；Depth2 的 fork 入口不渲染（MaxDepth=2）。
- 中央：单块流，全宽左对齐，去气泡。
  - `text → BlockNote` 只读；`reasoning →` 折叠；
    `toolcall/toolresult → Tool Activity` 组；`subagent（children 分支）→` 独立卡；
    文件 + Diff → 流顶置块（`FileDiffBar`）。
- 末尾：可编辑输入块（独立 BlockNote，滚动区外），`Cmd/Ctrl+Enter` 发送；
  发送后内容以只读形式进流，本块清空（长出新空块）。
- 底部：瘦状态栏（provider 选择 + model 文本 + usage/后端状态）。

## 后端联调点

已按契约接好（`src/api/client.ts`）：

- `GET /api/health`（启动探测，失败即 mock）
- `GET /api/branches` / `POST /api/branches`
- `GET /api/branches/:id`
- `POST /api/branches/:id/prompt`（body `{text}`，回 `{taskId}`）
- `POST /api/branches/:id/interrupt`
- `DELETE /api/branches/:id`
- `POST /api/branches/:id/archive`
- `GET /api/events`（SSE，`{type, branchId, payload, at}`；收到后拉全量刷新）

等后端 `--serve` 就绪：

1. 真实 `GET /api/branches`  shape 以后端为准做一次字段联调
  （前端已按 `id/parentId/depth/kind/goal/status/workspaces` 写死）。
2. `prompt` 的增量流式（`turn.started/tool.started/finished/task.updated`）
   目前是“发完拉全量”，流式拼块等事件 type 定稿后再细化。
3. `archive/delete` 按钮尚未接 UI（client 已备好），等分支生命周期联调时再加。
4. 顶置文件/Diff 目前是 mock 展示（`MOCK_FILES/MOCK_DIFF_STAT`），
   等后端 `Diff` 下发格式确定后替换。

## 未验证项（声明）

- 真机浏览器渲染 / IME 中文输入：仅 `pnpm build` 通过，未在浏览器实测。
- BlockNote 版本升级：锁定 `0.26.x` 核心三件；升级前重查 xl-* 污染。
