// API client：严格按后端契约（与后端子分支对齐）。
//
//   GET    /api/health
//   GET    /api/branches
//   POST   /api/branches
//   GET    /api/branches/:id
//   POST   /api/branches/:id/prompt
//   POST   /api/branches/:id/interrupt
//   DELETE /api/branches/:id
//   POST   /api/branches/:id/archive
//   GET    /api/events  (SSE，事件形如 {type, branchId, payload, at})
//
// 字段名：id/parentId/depth/kind/goal/status/workspaces。
// 后端未就绪（fetch 失败/非 2xx）时调用方应降级到 src/api/mock.ts。

import type { Branch, StreamEvent } from "../types";

const BASE = "";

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
  return req<Branch[]>("/api/branches");
}

export function createBranch(input: {
  goal: string;
  parentId?: string;
  kind?: string;
  workspaces?: Branch["workspaces"];
}): Promise<Branch> {
  return req<Branch>("/api/branches", {
    method: "POST",
    body: JSON.stringify(input),
  });
}

export function getBranch(id: string): Promise<Branch> {
  return req<Branch>(`/api/branches/${encodeURIComponent(id)}`);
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

export function archiveBranch(id: string): Promise<Branch> {
  return req<Branch>(`/api/branches/${encodeURIComponent(id)}/archive`, {
    method: "POST",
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
