// 与 internal/session/tree.go 对齐的前端类型。
// 字段名严格跟后端契约：id/parentId/depth/kind/goal/status/workspaces。

export type Status =
  | "pending"
  | "running"
  | "awaiting_approval"
  | "succeeded"
  | "failed"
  | "cancelled"
  | "archived";

export type SessionKind = "worker" | "scout" | "reviewer";

// 后端 Block.Kind：text | reasoning | toolcall | toolresult | dispatch | done
//（dispatch=父会话派发给子分支的首条指令，按 user 文本透传；done=子终态回父的一行完成提示，Name=子分支ID供跳转，Text=完整结果供 provider 消费，展示层只取首行）。
export type BlockKind = "text" | "reasoning" | "toolcall" | "toolresult" | "dispatch" | "done";

export interface Block {
  Kind: BlockKind;
  Text: string;
  ToolID: string;
  Name: string;
  Args: string;
  IsErr: boolean;
}

export type Role = "user" | "assistant" | "tool";

export interface Message {
  Role: Role;
  Blocks: Block[];
}

export interface Workspace {
  Path: string;
  Repo: string;
  Scope: string[];
  ReadOnly: boolean;
}

export interface Branch {
  id: string;
  parentId: string;
  children: string[];
  depth: 0 | 1 | 2;
  kind: SessionKind | "";
  goal: string;
  status: Status;
  messages: Message[];
  summary: string;
  verdict?: string;
  workspaces: Workspace[];
}

// ---- 展示层扩展（后端没有，只在前端用） ----
// user/assistant/tool/status/subagent：把 Message 按展示意图再分组。
export type ViewSpan =
  | { view: "user"; text: string }
  | { view: "assistant"; text: string }
  | { view: "reasoning"; text: string }
  | { view: "tool"; calls: Block[]; results: Block[] }
  | { view: "status"; text: string }
  | { view: "subagent"; branchId: string; goal: string; status: Status };

// SSE 事件：GET /api/events -> {type, branchId, parentId?, taskId?, callId?, payload, at}
// task.updated 的 payload 是 provider 增量：
//   {Type:"text_delta",Text} / {Type:"reasoning_delta",Text} /
//   {Type:"tool_args_delta",ToolID,ToolName,ToolArgsDelta} /
//   {Type:"usage",Usage:{InputTokens,OutputTokens}} / {Type:"done"} / string(重试提示)
// 后端 Go struct 无 json tag，键名首字母大写；前端解析时大小写兼容。
export interface StreamEvent {
  type: string;
  branchId: string;
  parentId?: string;
  taskId?: string;
  callId?: string;
  payload: unknown;
  at: string;
}

// provider：GET /api/providers -> [{id, model, current}]。
export interface ProviderInfo {
  id: string;
  model: string;
  current: boolean;
}
