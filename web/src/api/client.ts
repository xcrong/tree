// API client：严格按新后端契约（R3，无任何历史兼容）。
//
//   GET    /api/health
//   GET    /api/branches -> [{id,title,threadIds}]
//   POST   /api/branches {title?} -> 201 Branch（只建筐+落盘，不跑 loop；空标题回退 NewBranch）
//   GET    /api/branches/{branchId} -> Branch
//   POST   /api/branches/{branchId}/threads {title?,workspaces?,providerId?,model?} -> 201 Thread 全量
//   GET    /api/threads/{id} -> Thread/SubThread 全量（共用 th_ 序列，先主后子）
//   POST   /api/threads/{id}/prompt {blocks:[{kind,text?/imageId?}]} -> {taskId}（唯一图文入口，按序落盘）
//   POST   /api/threads/{id}/subthreads {title?,task,kind?,providerId?,model?} -> 201 {subthreadId,title,taskId}
//   POST   /api/threads/{id}/interrupt
//   DELETE /api/threads/{id}（Thread 级联删整棵子树，先子后父逐条发 thread.deleted）
//   POST   /api/threads/{id}/archive {archived}
//   PUT    /api/threads/{id}/workspaces {workspaces:[{path,repo?,scope?,readOnly?}]} -> 200 会话全量
//   GET    /api/providers -> [{id,model,current,kind,baseUrl,models,keySource}]
//   POST   /api/providers {id,kind,baseUrl,model,models?,apiKey?,apiKeyEnv?,apiKeyFile?} -> 201
//   PUT    /api/providers/:id 同体更新（三 Key 全空=保持原 Key）
//   DELETE /api/providers/:id
//   GET    /api/providers/:id/models -> {models,source,error?}
//   POST   /api/providers/current {id, model?}
//   GET    /api/config/defaults
//   PUT    /api/config/defaults
//   GET    /api/events  (SSE，事件形如 {type, threadId, parentThreadId?, branchId?, taskId?, callId?, payload, at})
//
// JSON 键：id/branchId/parentThreadId/kind/title/status/children/messages/summary/verdict/workspaces/providerId/model。
// 无 depth/parentId/goal，无 provider 别名（只认 providerId）。
// 后端未就绪（fetch 失败/非 2xx）时调用方显示离线空态，不编假数据。
// 非 2xx 统一抛出后端 {error} 原文（中文），调用方直接展示 err.message。

import type {
  Block,
  Branch,
  DefaultsInfo,
  Message,
  ProviderInfo,
  ProviderModelsResult,
  ProviderWrite,
  StreamEvent,
  Thread,
  ThreadKind,
  Workspace,
} from "../types";

const BASE = "";

// 后端 DTO 是小写键（role/blocks/kind/text/toolId/...），前端类型是大写键
// （Role/Blocks/Kind/Text/...）：fetch 边界统一归一化，展示层只认大写。
function toBlock(raw: any): Block {
  const r = raw ?? {};
  const kind = r.kind ?? "";
  // image 引用归一：新键小写 imageId/imageUrl 优先，老盘 Name=attID / Args=mime 回退。
  const imageId =
    typeof r.imageId === "string" && r.imageId !== ""
      ? r.imageId
      : typeof r.ImageID === "string" && r.ImageID !== ""
        ? r.ImageID
        : kind === "image" && typeof r.name === "string"
          ? r.name
          : undefined;
  const imageUrl =
    typeof r.imageUrl === "string" && r.imageUrl !== ""
      ? r.imageUrl
      : typeof r.ImageURL === "string" && r.ImageURL !== ""
        ? r.ImageURL
        : typeof r.ImageUrl === "string" && r.ImageUrl !== ""
          ? r.ImageUrl
          : undefined;
  return {
    Kind: kind,
    Text: r.text ?? "",
    ToolID: r.toolId ?? "",
    Name: r.name ?? "",
    Args: r.args ?? "",
    IsErr: !!r.isErr,
    ...(imageId !== undefined ? { ImageID: imageId } : {}),
    ...(imageUrl !== undefined ? { ImageURL: imageUrl } : {}),
  };
}

function toMessage(raw: any): Message {
  const r = raw ?? {};
  return {
    Role: r.role,
    Blocks: Array.isArray(r.blocks) ? r.blocks.map(toBlock) : [],
  };
}

function toWorkspace(raw: any): Workspace {
  const r = raw ?? {};
  const path = typeof r.path === "string" ? r.path : (typeof r.Path === "string" ? r.Path : "");
  const repo = typeof r.repo === "string" ? r.repo : (typeof r.Repo === "string" ? r.Repo : "");
  const scopeRaw = Array.isArray(r.scope) ? r.scope : (Array.isArray(r.Scope) ? r.Scope : []);
  const readOnly = typeof r.readOnly === "boolean" ? r.readOnly : !!r.ReadOnly;
  return {
    Path: path,
    Repo: repo,
    Scope: scopeRaw.filter((x: unknown): x is string => typeof x === "string"),
    ReadOnly: readOnly,
  };
}

// 项目筐 DTO：{id,title,threadIds}。
function toBranch(raw: any): Branch {
  const r = raw ?? {};
  const ids = Array.isArray(r.threadIds) ? r.threadIds : [];
  return {
    id: r.id ?? "",
    title: r.title ?? "",
    threadIds: ids.filter((x: unknown): x is string => typeof x === "string"),
  };
}

// 会话全量 DTO：Thread 与 SubThread 同形（后者多 parentThreadId、children 恒空）。
function toThread(raw: any): Thread {
  const r = raw ?? {};
  const kids = Array.isArray(r.children) ? r.children : [];
  const u = (r.usage ?? r.Usage ?? null) as Record<string, unknown> | null;
  const asNum = (v: unknown): number | undefined =>
    typeof v === "number" && Number.isFinite(v) ? v : undefined;
  const usage =
    u != null
      ? {
          inputTokens: asNum(u.inputTokens ?? u.InputTokens ?? u.input_tokens),
          outputTokens: asNum(u.outputTokens ?? u.OutputTokens ?? u.output_tokens),
          cachedTokens: asNum(
            u.cachedTokens ?? u.CachedTokens ?? u.cached_tokens ?? u.cache_read_input_tokens,
          ),
        }
      : undefined;
  // 全 0/全空也保留对象与否由调用方 normalize 决定；此处原样透传，空即 undefined。
  const hasUsage =
    usage != null && (usage.inputTokens != null || usage.outputTokens != null || usage.cachedTokens != null);
  return {
    id: r.id ?? "",
    branchId: r.branchId ?? "",
    ...(typeof r.parentThreadId === "string" && r.parentThreadId !== ""
      ? { parentThreadId: r.parentThreadId }
      : {}),
    kind: r.kind ?? "worker",
    title: r.title ?? "",
    status: r.status ?? "pending",
    children: kids.filter((x: unknown): x is string => typeof x === "string"),
    messages: Array.isArray(r.messages) ? r.messages.map(toMessage) : [],
    summary: typeof r.summary === "string" ? r.summary : "",
    ...(typeof r.verdict === "string" && r.verdict !== "" ? { verdict: r.verdict } : {}),
    workspaces: Array.isArray(r.workspaces) ? r.workspaces.map(toWorkspace) : [],
    ...(typeof r.providerId === "string" && r.providerId !== "" ? { providerId: r.providerId } : {}),
    ...(typeof r.model === "string" && r.model !== "" ? { model: r.model } : {}),
    ...(hasUsage ? { usage } : {}),
  };
}

// 后端错误体一律 {error} 中文；网络层异常走 fetch 原错。
function toErrorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err ?? "请求失败");
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  let res: Response;
  try {
    res = await fetch(`${BASE}${path}`, {
      headers: { "Content-Type": "application/json" },
      ...init,
    });
  } catch (e) {
    throw new Error(`后端不可达：${toErrorMessage(e)}`);
  }
  if (!res.ok) {
    let msg = `${init?.method ?? "GET"} ${path} -> ${res.status}`;
    try {
      const body: unknown = await res.clone().json();
      if (typeof body === "object" && body !== null) {
        const errText = (body as Record<string, unknown>)["error"];
        if (typeof errText === "string" && errText.trim() !== "") msg = errText;
      }
    } catch {
      // 非 JSON 错误体：回退状态码原文
      try {
        const text = await res.text();
        if (text.trim() !== "") msg = text.trim().slice(0, 300);
      } catch {
        // 忽略
      }
    }
    throw new Error(msg);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

export { toErrorMessage };

export interface Health {
  ok: boolean;
  version?: string;
}

export function getHealth(): Promise<Health> {
  return req<Health>("/api/health");
}

export function listBranches(): Promise<Branch[]> {
  return req<any[]>("/api/branches").then((list) => list.map(toBranch));
}

// 建项目筐：POST /api/branches {title?}（空标题后端回退 NewBranch）。
// 只建筐+落盘，不跑 loop。
export function createBranch(input: { title?: string }): Promise<Branch> {
  const body: Record<string, unknown> = {};
  if (input.title !== undefined) body.title = input.title;
  return req<any>("/api/branches", {
    method: "POST",
    body: JSON.stringify(body),
  }).then(toBranch);
}

export function getBranch(id: string): Promise<Branch> {
  return req<any>(`/api/branches/${encodeURIComponent(id)}`).then(toBranch);
}

// PUT /api/threads/{id}/workspaces 入参（后端小写契约：{path,repo?,scope?,readOnly?}）。
// createThread 的 workspaces 同样归一成小写下发（后端大小写兼容，但统一小写更稳）。
export interface WorkspaceInput {
  path: string;
  repo?: string;
  scope?: string[];
  readOnly?: boolean;
}

type WorkspaceLike = Thread["workspaces"][number] | WorkspaceInput | Record<string, unknown>;

function toWorkspaceDTO(w: WorkspaceLike): Record<string, unknown> {
  const r = w as Record<string, unknown>;
  const path = typeof r["path"] === "string" ? (r["path"] as string) : (typeof r["Path"] === "string" ? (r["Path"] as string) : "");
  const repo = typeof r["repo"] === "string" ? (r["repo"] as string) : (typeof r["Repo"] === "string" ? (r["Repo"] as string) : undefined);
  const scope = Array.isArray(r["scope"])
    ? (r["scope"] as unknown[])
    : Array.isArray(r["Scope"])
      ? (r["Scope"] as unknown[])
      : undefined;
  const readOnly =
    typeof r["readOnly"] === "boolean" ? (r["readOnly"] as boolean) : typeof r["ReadOnly"] === "boolean" ? (r["ReadOnly"] as boolean) : undefined;
  const out: Record<string, unknown> = { path };
  if (repo !== undefined) out.repo = repo;
  if (scope !== undefined) out.scope = scope;
  if (readOnly !== undefined) out.readOnly = readOnly;
  return out;
}

// 筐下建 Thread：POST /api/branches/{branchId}/threads {title?,workspaces?,providerId?,model?}。
// 空标题后端回退 NewThread（首轮成功后自动改写）；provider 别名已作废，只认 providerId。
export function createThread(
  branchId: string,
  input: {
    title?: string;
    workspaces?: WorkspaceLike[];
    providerId?: string;
    model?: string;
  },
): Promise<Thread> {
  const body: Record<string, unknown> = {};
  if (input.title !== undefined) body.title = input.title;
  if (input.workspaces !== undefined) body.workspaces = input.workspaces.map(toWorkspaceDTO);
  if (input.providerId) body.providerId = input.providerId;
  if (input.model) body.model = input.model;
  return req<any>(`/api/branches/${encodeURIComponent(branchId)}/threads`, {
    method: "POST",
    body: JSON.stringify(body),
  }).then(toThread);
}

// 取 Thread 或 SubThread 全量（共用 th_ 序列，先主后子）。
export function getThread(id: string): Promise<Thread> {
  return req<any>(`/api/threads/${encodeURIComponent(id)}`).then(toThread);
}

// PromptBlocks：POST /api/threads/{id}/prompt 唯一图文入口（无兼容）：
// {blocks:[{kind:"text",text}|{kind:"image",imageId}]}，顺序即落盘/历史顺序。
export interface PromptBlock {
  kind: "text" | "image";
  text?: string;
  imageId?: string;
}

export function promptThread(id: string, blocks: PromptBlock[]): Promise<{ taskId: string }> {
  return req<{ taskId: string }>(`/api/threads/${encodeURIComponent(id)}/prompt`, {
    method: "POST",
    body: JSON.stringify({ blocks }),
  });
}

// 附件上传：POST /api/threads/{id}/attachments（multipart，字段名 image）。
// 成功 201 {attId,mime,size,url}；失败抛后端 {error} 原文。
// 绕过 json req（Content-Type 由浏览器按 FormData 边界自动生成，不可手设）。
export interface UploadAttachmentResult {
  attId: string;
  mime: string;
  size: number;
  url: string;
}

export async function uploadAttachment(threadId: string, file: File | Blob): Promise<UploadAttachmentResult> {
  const form = new FormData();
  const name = file instanceof File && file.name ? file.name : "pasted.png";
  form.append("image", file, name);
  let res: Response;
  try {
    res = await fetch(`${BASE}/api/threads/${encodeURIComponent(threadId)}/attachments`, {
      method: "POST",
      body: form,
    });
  } catch (e) {
    throw new Error(`后端不可达：${toErrorMessage(e)}`);
  }
  if (!res.ok) {
    let msg = `POST /api/threads/${threadId}/attachments -> ${res.status}`;
    try {
      const body: unknown = await res.clone().json();
      if (typeof body === "object" && body !== null) {
        const errText = (body as Record<string, unknown>)["error"];
        if (typeof errText === "string" && errText.trim() !== "") msg = errText;
      }
    } catch {
      try {
        const text = await res.text();
        if (text.trim() !== "") msg = text.trim().slice(0, 300);
      } catch {
        // 忽略
      }
    }
    throw new Error(msg);
  }
  return (await res.json()) as UploadAttachmentResult;
}

// 附件回读 URL：GET /api/threads/{id}/attachments/{attId}（二进制直回，按 mime 展示）。
export function attachmentUrl(threadId: string, attId: string): string {
  return `${BASE}/api/threads/${encodeURIComponent(threadId)}/attachments/${encodeURIComponent(attId)}`;
}

// 开子会话并自动启动：POST /api/threads/{id}/subthreads {title?,task,kind?,providerId?,model?}。
// title 为空后端按 task 截断 30 字；kind 为空默认 worker，只允许 worker|scout|reviewer。
// 成功 201 回 {subthreadId,title,taskId}，全量按需再 GET /api/threads/{subthreadId}。
export interface SpawnSubThreadResult {
  subthreadId: string;
  title: string;
  taskId: string;
}

export function spawnSubThread(
  id: string,
  input: {
    title?: string;
    task: string;
    kind?: ThreadKind | string;
  },
): Promise<SpawnSubThreadResult> {
  const body: Record<string, unknown> = { task: input.task };
  if (input.title !== undefined) body.title = input.title;
  if (input.kind) body.kind = input.kind;
  return req<SpawnSubThreadResult>(`/api/threads/${encodeURIComponent(id)}/subthreads`, {
    method: "POST",
    body: JSON.stringify(body),
  });
}

export function interruptThread(id: string): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}/interrupt`, {
    method: "POST",
  });
}

// Thread 级联删整棵子树（先子后父逐条 thread.deleted）；SubThread 删单个。
// 跑中禁删（后端 409），调用方展示 {error} 原文。
export function deleteThread(id: string): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
}

export function archiveThread(id: string, archived: boolean): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}/archive`, {
    method: "POST",
    body: JSON.stringify({ archived }),
  });
}

// 事后绑定工作区：PUT /api/threads/{id}/workspaces {workspaces:[{path,repo?,scope?,readOnly?}]}。
// Thread/SubThread 通用；整体替换（缺字段=清空）；成功 200 回完整会话；
// 失败抛后端 {error} 原文（400 校验/404 不存在/409 跑中）。
export function setWorkspaces(threadId: string, workspaces: WorkspaceLike[]): Promise<Thread> {
  return req<any>(`/api/threads/${encodeURIComponent(threadId)}/workspaces`, {
    method: "PUT",
    body: JSON.stringify({ workspaces: workspaces.map(toWorkspaceDTO) }),
  }).then(toThread);
}

// provider 列表与切换：GET /api/providers，POST /api/providers/current。
// 后端未实现（501）或失败时调用方降级（保持本地选择）。
export function listProviders(): Promise<ProviderInfo[]> {
  return req<ProviderInfo[]>("/api/providers");
}

export function switchProvider(id: string, model?: string): Promise<ProviderInfo> {
  const body = model ? { id, model } : { id };
  return req<ProviderInfo>("/api/providers/current", {
    method: "POST",
    body: JSON.stringify(body),
  });
}

// 更新会话显式模型绑定：PUT /api/threads/{id}/provider {providerId?,model?}。
// 空=清除回落；成功 200 回完整会话，失败抛后端 {error} 原文。
export function setThreadProvider(id: string, providerId: string, model: string): Promise<Thread> {
  return req<any>(`/api/threads/${encodeURIComponent(id)}/provider`, {
    method: "PUT",
    body: JSON.stringify({ providerId, model }),
  }).then(toThread);
}

export function createProvider(input: ProviderWrite & { id: string }): Promise<ProviderInfo> {
  return req<ProviderInfo>("/api/providers", {
    method: "POST",
    body: JSON.stringify(input),
  });
}

export function updateProvider(id: string, input: ProviderWrite): Promise<ProviderInfo> {
  return req<ProviderInfo>(`/api/providers/${encodeURIComponent(id)}`, {
    method: "PUT",
    body: JSON.stringify(input),
  });
}

export function deleteProvider(id: string): Promise<void> {
  return req<void>(`/api/providers/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
}

export function fetchProviderModels(id: string): Promise<ProviderModelsResult> {
  return req<ProviderModelsResult>(`/api/providers/${encodeURIComponent(id)}/models`);
}

export function getDefaults(): Promise<DefaultsInfo> {
  return req<DefaultsInfo>("/api/config/defaults");
}

export function setDefaults(input: DefaultsInfo): Promise<DefaultsInfo> {
  return req<DefaultsInfo>("/api/config/defaults", {
    method: "PUT",
    body: JSON.stringify(input),
  });
}

// 目录浏览（WorkspaceDialog 目录树选择用，只读）：
// GET /api/fs/roots -> {home, cwd}；GET /api/fs/list?path=<绝对路径>。
// 失败抛后端 {error} 原文，调用方行内展示 err.message。
export interface FsRoots {
  home: string;
  cwd: string;
}

export interface FsDirEntry {
  name: string;
  hasChildren: boolean;
}

export interface FsListResult {
  path: string;
  dirs: FsDirEntry[];
  truncated?: boolean;
}

export function getFsRoots(): Promise<FsRoots> {
  return req<FsRoots>("/api/fs/roots");
}

export function listFsDir(path: string): Promise<FsListResult> {
  return req<FsListResult>(`/api/fs/list?path=${encodeURIComponent(path)}`);
}

// SSE 订阅。返回取消函数。
export function subscribeEvents(
  onEvent: (ev: StreamEvent) => void,
  onError?: (err: unknown) => void,
): () => void {
  const src = new EventSource("/api/events");
  src.onmessage = (msg) => {
    try {
      onEvent(JSON.parse(msg.data) as StreamEvent);
    } catch (err) {
      onError?.(err);
    }
  };
  src.onerror = (err) => onError?.(err);
  return () => src.close();
}
