// API client：严格按后端契约（与后端子分支对齐）。
//
//   GET    /api/health
//   GET    /api/branches
//   POST   /api/branches {goal, workspaces, providerId?, provider?(别名), model?}
//   GET    /api/branches/:id
//   POST   /api/branches/:id/prompt {text}
//   POST   /api/branches/:id/spawn {name, task, kind?, providerId?, provider?(别名), model?} -> 201 Branch（建后自动启动，首条为 dispatch 指令块）
//   POST   /api/branches/:id/interrupt
//   DELETE /api/branches/:id
//   POST   /api/branches/:id/archive {archived}
//   PUT    /api/branches/:id/workspaces {workspaces:[{path,repo?,scope?,readOnly?}]} -> 200 Branch
//   GET    /api/providers -> [{id,model,current,kind,baseUrl,models,keySource}]
//   POST   /api/providers {id,kind,baseUrl,model,models?,apiKey?,apiKeyEnv?,apiKeyFile?} -> 201
//   PUT    /api/providers/:id 同体更新（三 Key 全空=保持原 Key）
//   DELETE /api/providers/:id
//   GET    /api/providers/:id/models -> {models,source,error?}
//   POST   /api/providers/current {id, model?}
//   GET    /api/config/defaults
//   PUT    /api/config/defaults
//   GET    /api/events  (SSE，事件形如 {type, branchId, payload, at})
//
// 字段名：id/parentId/depth/kind/goal/status/workspaces；Branch 另有 providerId/model。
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
  Workspace,
} from "../types";

const BASE = "";

// 后端 DTO 是小写键（role/blocks/kind/text/toolId/...），前端类型是大写键
// （Role/Blocks/Kind/Text/...）：fetch 边界统一归一化，展示层只认大写。
function toBlock(raw: any): Block {
  const r = raw ?? {};
  return {
    Kind: r.kind ?? "",
    Text: r.text ?? "",
    ToolID: r.toolId ?? "",
    Name: r.name ?? "",
    Args: r.args ?? "",
    IsErr: !!r.isErr,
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

function toBranch(raw: any): Branch {
  const r = raw ?? {};
  return {
    ...r,
    messages: Array.isArray(r.messages) ? r.messages.map(toMessage) : [],
    workspaces: Array.isArray(r.workspaces) ? r.workspaces.map(toWorkspace) : [],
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

// PUT /api/branches/{id}/workspaces 入参（后端小写契约：{path,repo?,scope?,readOnly?}）。
// createBranch 的 workspaces 同样归一成小写下发（后端大小写兼容，但统一小写更稳）。
export interface WorkspaceInput {
  path: string;
  repo?: string;
  scope?: string[];
  readOnly?: boolean;
}

type WorkspaceLike = Branch["workspaces"][number] | WorkspaceInput | Record<string, unknown>;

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

export function createBranch(input: {
  goal: string;
  workspaces?: WorkspaceLike[];
  providerId?: string;
  provider?: string;
  model?: string;
}): Promise<Branch> {
  const body: Record<string, unknown> = { goal: input.goal };
  if (input.workspaces !== undefined) body.workspaces = input.workspaces.map(toWorkspaceDTO);
  if (input.providerId) body.providerId = input.providerId;
  if (input.provider) body.provider = input.provider;
  if (input.model) body.model = input.model;
  return req<any>("/api/branches", {
    method: "POST",
    body: JSON.stringify(body),
  }).then(toBranch);
}

export function spawnBranch(
  parentId: string,
  input: {
    name: string;
    task: string;
    kind?: string;
    providerId?: string;
    provider?: string;
    model?: string;
  },
): Promise<Branch> {
  const body: Record<string, unknown> = { name: input.name, task: input.task };
  if (input.kind) body.kind = input.kind;
  if (input.providerId) body.providerId = input.providerId;
  if (input.provider) body.provider = input.provider;
  if (input.model) body.model = input.model;
  return req<any>(`/api/branches/${encodeURIComponent(parentId)}/spawn`, {
    method: "POST",
    body: JSON.stringify(body),
  }).then(toBranch);
}

export function getBranch(id: string): Promise<Branch> {
  return req<any>(`/api/branches/${encodeURIComponent(id)}`).then(toBranch);
}

export function promptBranch(id: string, text: string): Promise<{ taskId: string }> {
  return req<{ taskId: string }>(`/api/branches/${encodeURIComponent(id)}/prompt`, {
    method: "POST",
    body: JSON.stringify({ text }),
  });
}

export function interruptBranch(id: string): Promise<void> {
  return req<void>(`/api/branches/${encodeURIComponent(id)}/interrupt`, {
    method: "POST",
  });
}

export function deleteBranch(id: string): Promise<void> {
  return req<void>(`/api/branches/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
}

export function archiveBranch(id: string, archived: boolean): Promise<void> {
  return req<void>(`/api/branches/${encodeURIComponent(id)}/archive`, {
    method: "POST",
    body: JSON.stringify({ archived }),
  });
}

// 事后绑定工作区：PUT /api/branches/{id}/workspaces {workspaces:[{path,repo?,scope?,readOnly?}]}。
// 成功 200 回完整分支；失败抛后端 {error} 原文（400 校验/404 不存在/409 跑中）。
export function setWorkspaces(branchId: string, workspaces: WorkspaceLike[]): Promise<Branch> {
  return req<any>(`/api/branches/${encodeURIComponent(branchId)}/workspaces`, {
    method: "PUT",
    body: JSON.stringify({ workspaces: workspaces.map(toWorkspaceDTO) }),
  }).then(toBranch);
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
