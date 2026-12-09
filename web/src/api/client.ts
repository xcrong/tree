// API client：严格按后端契约（与后端子分支对齐）。
//
//   GET    /api/health
//   GET    /api/branches
//   POST   /api/branches {goal, workspaces}
//   GET    /api/branches/:id
//   POST   /api/branches/:id/prompt {text}
//   POST   /api/branches/:id/spawn {name, task, kind?} -> 201 Branch（建后自动启动，首条为 dispatch 指令块）
//   POST   /api/branches/:id/interrupt
//   DELETE /api/branches/:id
//   POST   /api/branches/:id/archive {archived}
//   GET    /api/events  (SSE，事件形如 {type, branchId, payload, at})
//
// 字段名：id/parentId/depth/kind/goal/status/workspaces。
// 后端未就绪（fetch 失败/非 2xx）时调用方显示离线空态，不编假数据。

import type { Block, Branch, Message, ProviderInfo, StreamEvent } from "../types";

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

function toBranch(raw: any): Branch {
  const r = raw ?? {};
  return { ...r, messages: Array.isArray(r.messages) ? r.messages.map(toMessage) : [] };
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${BASE}${path}`, {
    headers: { "Content-Type": "application/json" },
    ...init,
  });
  if (!res.ok) throw new Error(`${init?.method ?? "GET"} ${path} -> ${res.status}`);
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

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

export function createBranch(input: {
  goal: string;
  workspaces?: Branch["workspaces"];
}): Promise<Branch> {
  return req<any>("/api/branches", {
    method: "POST",
    body: JSON.stringify(input),
  }).then(toBranch);
}

export function spawnBranch(
  parentId: string,
  input: { name: string; task: string; kind?: string },
): Promise<Branch> {
  return req<any>(`/api/branches/${encodeURIComponent(parentId)}/spawn`, {
    method: "POST",
    body: JSON.stringify(input),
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
