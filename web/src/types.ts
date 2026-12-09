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

export type ProviderKind = "chat" | "responses" | "anthropic";

// 后端 Block.Kind：text | reasoning | reasoning_summary | toolcall | toolresult | dispatch | done
//（dispatch=父会话派发给子分支的首条指令，按 user 文本透传；done=子终态回父的一行完成提示，Name=子分支ID供跳转，Text=完整结果供 provider 消费，展示层只取首行）。
// reasoning=原文思考；reasoning_summary=摘要展示块（Text 为摘要文本）。
// 加密思考块后端已在 transport 过滤，前端没有这个块，不加入类型（见 BlockStream 兜底跳过）。
export type BlockKind =
  | "text"
  | "reasoning"
  | "reasoning_summary"
  | "toolcall"
  | "toolresult"
  | "dispatch"
  | "done";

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
  // 后端 Branch DTO 新增（summary+full 都有，camelCase）：
  // 有值才展示，无值（空串/缺失）按未绑定处理。
  providerId?: string;
  model?: string;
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
// 后端 Go struct 无 json tag，键名首字母大写；前端解析时大小兼容。
export interface StreamEvent {
  type: string;
  branchId: string;
  parentId?: string;
  taskId?: string;
  callId?: string;
  payload: unknown;
  at: string;
}

// provider：GET /api/providers -> [{id,model,current,kind,baseUrl,models,keySource}]。
// kind/baseUrl/models/keySource 为后端新增描述字段（keySource 仅来源描述，永无明文）。
// 设为可选以兼容旧缓存/旧后端：缺失按空处理，不编假数据。
export interface ProviderInfo {
  id: string;
  model: string;
  current: boolean;
  kind?: string;
  baseUrl?: string;
  models?: string[];
  keySource?: string;
}

// POST/PUT /api/providers 写入体。更新时三 Key 全空=保持原 Key 不变。
export interface ProviderWrite {
  id?: string;
  kind: string;
  baseUrl: string;
  model: string;
  models?: string[];
  apiKey?: string;
  apiKeyEnv?: string;
  apiKeyFile?: string;
}

export interface KindDefault {
  provider: string;
  model: string;
}

// GET/PUT /api/config/defaults。kinds 只认 worker|scout|reviewer。
export interface DefaultsInfo {
  provider: string;
  model?: string;
  kinds?: Partial<Record<SessionKind, KindDefault>>;
}

// GET /api/providers/{id}/models -> {models,source,error?}。
// 上游失败也 200，source 为 configured；不存在 404。
export interface ProviderModelsResult {
  models: string[];
  source: "upstream" | "configured";
  error?: string;
}
