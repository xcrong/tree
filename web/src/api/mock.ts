// 本地 mock：后端 --serve 未就绪时照常渲染。
// 形状与真实 API 一致（Branch 字段名：id/parentId/depth/kind/goal/status/workspaces）。

import type { Branch } from "../types";

export const MOCK_BRANCHES: Branch[] = [
  {
    id: "b-root",
    parentId: "",
    children: ["b-sess-1", "b-sess-2"],
    depth: 0,
    kind: "",
    goal: "tree agent harness（根筐，只调度）",
    status: "succeeded",
    messages: [],
    summary: "",
    workspaces: [{ Path: "/Users/xiancongrong/Code/tree", Repo: "", Scope: [], ReadOnly: false }],
  },
  {
    id: "b-sess-1",
    parentId: "b-root",
    children: ["b-sub-1"],
    depth: 1,
    kind: "worker",
    goal: "实现 web 脚手架（mock 演示）",
    status: "running",
    messages: [
      { Role: "user", Blocks: [{ Kind: "text", Text: "搭一个 React + BlockNote 的块式 UI", ToolID: "", Name: "", Args: "", IsErr: false }] },
      {
        Role: "assistant",
        Blocks: [
          { Kind: "reasoning", Text: "先定布局：侧栏树 + 中央块流 + 末尾输入块 + 底状态栏。", ToolID: "", Name: "", Args: "", IsErr: false },
          { Kind: "text", Text: "好的，脚手架已经按 **AGENTS.md §5** 落好，中央是单块流，全宽左对齐去气泡。", ToolID: "", Name: "", Args: "", IsErr: false },
          { Kind: "toolcall", Text: "", ToolID: "call-1", Name: "read", Args: "{\"path\":\"internal/session/tree.go\"}", IsErr: false },
        ],
      },
      {
        Role: "tool",
        Blocks: [{ Kind: "toolresult", Text: "Block{Kind,Text,ToolID,Name,Args,IsErr} / Message{Role,Blocks}", ToolID: "call-1", Name: "read", Args: "", IsErr: false }],
      },
      {
        Role: "assistant",
        Blocks: [{ Kind: "text", Text: "契约已对齐，继续写前端组件。", ToolID: "", Name: "", Args: "", IsErr: false }],
      },
    ],
    summary: "",
    workspaces: [{ Path: "/Users/xiancongrong/Code/tree", Repo: "", Scope: ["web/"], ReadOnly: false }],
  },
  {
    id: "b-sub-1",
    parentId: "b-sess-1",
    children: [],
    depth: 2,
    kind: "scout",
    goal: "搜集 BlockNote 许可与版本信息（只读）",
    status: "succeeded",
    messages: [
      { Role: "user", Blocks: [{ Kind: "text", Text: "确认 BlockNote 核心许可", ToolID: "", Name: "", Args: "", IsErr: false }] },
      { Role: "assistant", Blocks: [{ Kind: "text", Text: "BN 核心 MPL-2.0，可闭源商用；xl-* 是 GPL，禁用。", ToolID: "", Name: "", Args: "", IsErr: false }] },
    ],
    summary: "许可确认完成",
    workspaces: [{ Path: "/Users/xiancongrong/Code/tree", Repo: "", Scope: ["web/"], ReadOnly: true }],
  },
  {
    id: "b-sess-2",
    parentId: "b-root",
    children: [],
    depth: 1,
    kind: "reviewer",
    goal: "审 web 脚手架 Diff（verdict 演示）",
    status: "pending",
    messages: [],
    summary: "",
    verdict: "",
    workspaces: [{ Path: "/Users/xiancongrong/Code/tree", Repo: "", Scope: ["web/"], ReadOnly: true }],
  },
];

export const MOCK_FILES = [
  { path: "web/src/App.tsx", lines: "+120" },
  { path: "web/src/components/BlockStream.tsx", lines: "+86" },
];

export const MOCK_DIFF_STAT = "5 files changed, +312 −18";

export const MOCK_STATUS = {
  provider: "internal-mock",
  model: "mock-model-0",
  usage: "tokens 1.2k / 128k",
  backend: "mock（/api 不可达，已降级）" as string,
};
