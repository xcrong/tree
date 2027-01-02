// API client：端点调用层；后端契约清单见 ./CONTRACT.md，响应归一见 ./dto.ts，SSE 见 ./events.ts。

import type {
  Branch,
  BtwRecord,
  CommandInfo,
  CommentInfo,
  CommentStatus,
  ContextInfo,
  DashData,
  DefaultsInfo,
  FsCompleteResult,
  FsDirEntry,
  FsListResult,
  FsMkdirResult,
  FsRecentResult,
  FsSearchResult,
  GitStatusInfo,
  MCPServerInfo,
  ProviderInfo,
  ProviderModelsResult,
  ProviderWrite,
  QuoteAnchor,
  Thread,
  ToolsState,
  UpdateProgress,
  UpdateResult,
  VersionInfo,
  WorkspaceDir,
  WorkspaceFile,
  WorkspacePathInfo,
  WorkspacePathBatch,
} from "../types";
import { t } from "../i18n";
import { log } from "../log";
import { ApiError, BASE, errorMessageOf, req, reqTimeout, reqWithHeaders, toErrorMessage, writeHeaders } from "./http";
import {
  eventCursorOf,
  toBranch,
  toBtwRecord,
  toCommandInfo,
  toComment,
  toContextInfo,
  toDefaultsInfo,
  toGitActionResult,
  toGitStatus,
  toThread,
  toWorkspaceFilePaths,
  type CompactResult,
  type FsPickResult,
  type GitActionResult,
  type Health,
  type Snapshot,
  type UploadAttachmentResult,
} from "./dto";

export { ApiError, newIdempotencyKey, toErrorMessage } from "./http";
export * from "./gitView";
export {
  BLOCK_KINDS,
  toBlock,
  toBtwDelta,
  toBtwRecord,
  toComment,
  toGitStatus,
  toContextInfo,
  toGitActionResult,
  toDefaultsInfo,
  toCommandInfo,
  toWorkspaceFilePaths,
  type CompactResult,
  type FsPickResult,
  type GitActionResult,
  type Health,
  type Snapshot,
  type UploadAttachmentResult,
} from "./dto";
export { subscribeEvents } from "./events";

// 边注评论：GET/POST /api/threads/{id}/comments、PATCH/DELETE /api/threads/{id}/comments/{commentId}。
// 列表与写入回包走 toComment 归一（小驼峰、status 白名单）；失败抛后端 {error} 原文。
export interface CommentCreateInput {
  anchor: QuoteAnchor;
  excerpt: string;
  body: string;
}

export interface CommentPatchInput {
  body?: string;
  status?: CommentStatus;
}

function mustComment(raw: unknown): CommentInfo {
  const c = toComment(raw);
  if (!c) throw new Error(t("后端返回非法评论 ID，已拒绝该评论"));
  return c;
}

export async function listComments(threadId: string, signal?: AbortSignal): Promise<CommentInfo[]> {
  const r = await req<unknown[]>(
    `/api/threads/${encodeURIComponent(threadId)}/comments`,
    signal ? { signal } : undefined,
  );
  return (Array.isArray(r) ? r : []).map(toComment).filter((x): x is CommentInfo => x !== null);
}

export function createComment(threadId: string, input: CommentCreateInput): Promise<CommentInfo> {
  return req<unknown>(`/api/threads/${encodeURIComponent(threadId)}/comments`, {
    method: "POST",
    body: JSON.stringify(input),
  }).then(mustComment);
}

export function updateComment(
  threadId: string,
  commentId: string,
  patch: CommentPatchInput,
): Promise<CommentInfo> {
  const body: Record<string, unknown> = {};
  if (patch.body !== undefined) body.body = patch.body;
  if (patch.status !== undefined) body.status = patch.status;
  return req<unknown>(
    `/api/threads/${encodeURIComponent(threadId)}/comments/${encodeURIComponent(commentId)}`,
    { method: "PATCH", body: JSON.stringify(body) },
  ).then(mustComment);
}

export function deleteComment(threadId: string, commentId: string): Promise<void> {
  return req<void>(
    `/api/threads/${encodeURIComponent(threadId)}/comments/${encodeURIComponent(commentId)}`,
    { method: "DELETE" },
  );
}

// /btw 侧问：GET/POST /api/threads/{id}/btw、POST /api/threads/{id}/btw/cancel。
// 记录在 sidecar（不进主消息流、不 bump Rev）；答案增量/终态另有 SSE thread.btw_delta / thread.btw_record。
function mustBtwRecord(raw: unknown): BtwRecord {
  const rec = toBtwRecord(raw);
  if (!rec) throw new Error(t("后端返回非法旁路提问记录，已拒绝"));
  return rec;
}

export async function listBtw(threadId: string, signal?: AbortSignal): Promise<BtwRecord[]> {
  const r = await req<{ records?: unknown[] }>(
    `/api/threads/${encodeURIComponent(threadId)}/btw`,
    signal ? { signal } : undefined,
  );
  const list = Array.isArray(r?.records) ? r.records : [];
  return list.map(toBtwRecord).filter((x): x is BtwRecord => x !== null);
}

// recordId 空=新 topic；非空=追加到该 topic（前几轮由后端重放）。回 200 + 已 checkpoint 的 running 记录。
export function askBtw(threadId: string, question: string, recordId?: string): Promise<BtwRecord> {
  const body: Record<string, unknown> = { question };
  if (recordId) body.recordId = recordId;
  return req<unknown>(`/api/threads/${encodeURIComponent(threadId)}/btw`, {
    method: "POST",
    body: JSON.stringify(body),
  }).then(mustBtwRecord);
}

// 取消在跑的侧问（保留已收部分文本）；无在跑回 cancelled=false。
export function cancelBtw(threadId: string, recordId: string): Promise<{ cancelled: boolean }> {
  return req<{ cancelled?: boolean }>(`/api/threads/${encodeURIComponent(threadId)}/btw/cancel`, {
    method: "POST",
    body: JSON.stringify({ recordId }),
  }).then((r) => ({ cancelled: r?.cancelled === true }));
}

export function getHealth(): Promise<Health> {
  return req<Health>("/api/health");
}

export async function listBranchesSnapshot(): Promise<Snapshot<Branch[]>> {
  const r = await reqWithHeaders<unknown[]>("/api/branches");
  return { data: r.data.map(toBranch), cursor: eventCursorOf(r.headers) };
}

export async function listBranches(): Promise<Branch[]> {
  return (await listBranchesSnapshot()).data;
}

// 建 Branch：POST /api/branches {title?,path?}（只建 Branch+落盘，不跑 loop）。
// path 为空=临时 Branch（空标题后端取“临时 Branch”）；非空须绝对路径已存在目录，否则 400；
// 空标题且已绑定取 path Base。
export function createBranch(input: { title?: string; path?: string }): Promise<Branch> {
  const body: Record<string, unknown> = {};
  if (input.title !== undefined) body.title = input.title;
  if (input.path !== undefined) body.path = input.path;
  return req<unknown>("/api/branches", {
    method: "POST",
    body: JSON.stringify(body),
  }).then(toBranch);
}

// 删 Branch：DELETE /api/branches/{branchId}，级联删 Branch 下整棵子树（先子后父逐条 thread.deleted + 末条 branch.deleted）。
// 跑中禁删（后端 409），调用方展示 {error} 原文。
export function deleteBranch(id: string): Promise<void> {
  return req<void>(`/api/branches/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
}

// 归档/取消归档 Branch：POST /api/branches/{branchId}/archive {archived}。
// 归档级联归档该 Branch 下整棵子树（允许运行中，中断语义）；取消归档只恢复 Branch 自身（threads 保持归档）。
// 结果经 SSE thread.archived + branch.archived 同步；不存在 404，调用方展示 {error} 原文。
export function archiveBranch(id: string, archived: boolean): Promise<void> {
  return req<void>(`/api/branches/${encodeURIComponent(id)}/archive`, {
    method: "POST",
    body: JSON.stringify({ archived }),
  });
}

// 单条 Thread 回包：kind 非法已在 toThread 边界丢弃为 null，这里按失败抛出，不静默降级。
function mustThread(raw: unknown): Thread {
  const th = toThread(raw);
  if (th === null) throw new Error(t("后端返回非法 thread.kind，已拒绝该线程"));
  return th;
}

// Branch 下建 Thread：POST /api/branches/{branchId}/threads {title?,providerId?,model?}。
// 空标题后端回退占位（首轮成功后自动改写）；provider 别名已作废，只认 providerId。
// 无 workspaces 入参：工作区后端从 Branch 快照派生（空 Branch兜底 /tmp/tree）。
export function createThread(
  branchId: string,
  input: {
    title?: string;
    providerId?: string;
    model?: string;
    thinkingEffort?: string;
  },
): Promise<Thread> {
  const body: Record<string, unknown> = {};
  if (input.title !== undefined) body.title = input.title;
  if (input.providerId) body.providerId = input.providerId;
  if (input.model) body.model = input.model;
  if (input.thinkingEffort !== undefined) body.thinkingEffort = input.thinkingEffort;
  return req<unknown>(`/api/branches/${encodeURIComponent(branchId)}/threads`, {
    method: "POST",
    body: JSON.stringify(body),
  }).then(mustThread);
}

// 从源主 Thread 的第 messageIndex 条 user 消息分叉出新主 Thread：
// 继承该条之前的消息前缀与 Branch/工作区/模型绑定，该条内容进输入草稿（draft）预填编辑器、
// 不在历史里；不自动发送；返回新 Thread 全量。
// 调用方可传幂等键，客户端重试不会重复创建。
export function forkThread(id: string, messageIndex: number, idempotencyKey?: string): Promise<Thread> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/fork`, {
    method: "POST",
    headers: writeHeaders(idempotencyKey),
    body: JSON.stringify({ messageIndex }),
  }).then(mustThread);
}

// 首屏/补拉只拉最近轮数（长 Thread/Super Tree 不再整包 MB 级下发）；更早轮次向上滚动懒加载。
export const THREAD_TAIL_ROUNDS = 15;

// 取 Thread 或 SubThread（共用 th_ 序列，先主后子）。默认只拉最近 THREAD_TAIL_ROUNDS 轮
// （回包 messagesFrom 标窗口偏移）；full=true 拉全量（确需完整历史时显式声明）。
export function getThread(id: string, opts?: { full?: boolean }): Promise<Thread> {
  const qs = opts?.full ? "" : `?tailRounds=${THREAD_TAIL_ROUNDS}`;
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}${qs}`).then(mustThread);
}

// 懒加载更早一页：before=当前窗口起始下标（messagesFrom），回该下标之前最近 rounds 轮。
export function getThreadBefore(id: string, before: number, rounds = THREAD_TAIL_ROUNDS): Promise<Thread> {
  return req<unknown>(
    `/api/threads/${encodeURIComponent(id)}?before=${before}&rounds=${rounds}`,
  ).then(mustThread);
}

// Branch 下摘要列表：主+子摘要（含 messageCount，无 messages/children/summary/draft），前端长期持有形态。
export async function listBranchThreadsSnapshot(branchId: string): Promise<Snapshot<Thread[]>> {
  const r = await reqWithHeaders<unknown[]>(`/api/branches/${encodeURIComponent(branchId)}/threads`);
  return { data: r.data.map(toThread).filter((x): x is Thread => x !== null), cursor: eventCursorOf(r.headers) };
}

// Super Tree：GET /api/super 回单例总管 Thread 的摘要 DTO（与 Branch threads 列表项同形，
// kind="super"、branchId=""、workspaces=[]）；其余端点（prompt/steer/ask/provider/draft/SSE）复用普通 Thread。
// 快照版带 X-Event-Cursor 供启动链定 SSE 起点；失败由调用方降级（无置顶入口，不阻断启动）。
export async function getSuperSnapshot(): Promise<Snapshot<Thread>> {
  const r = await reqWithHeaders<unknown>("/api/super");
  return { data: mustThread(r.data), cursor: eventCursorOf(r.headers) };
}

export async function getSuper(): Promise<Thread> {
  return (await getSuperSnapshot()).data;
}

// 收件箱：GET /api/inbox 列未读终态结果（逐项 toThread，丢弃非法项）。
export async function listInbox(signal?: AbortSignal): Promise<Thread[]> {
  const r = await req<unknown[]>("/api/inbox", signal ? { signal } : undefined);
  return (Array.isArray(r) ? r : []).map(toThread).filter((x): x is Thread => x !== null);
}

// 侧栏 dash 聚合：GET /api/dash（后端全量真相）；形状在边界归一，非法项丢弃、计数缺失按 0。
export async function getDash(signal?: AbortSignal): Promise<DashData> {
  const r = await req<unknown>("/api/dash", signal ? { signal } : undefined);
  const rec = (v: unknown): Record<string, unknown> =>
    typeof v === "object" && v !== null ? (v as Record<string, unknown>) : {};
  const num = (v: unknown): number => (typeof v === "number" && Number.isFinite(v) && v > 0 ? Math.floor(v) : 0);
  const rows = (v: unknown) =>
    (Array.isArray(v) ? v : [])
      .map((x) => rec(x))
      .filter((x) => typeof x.id === "string" && x.id !== "")
      .map((x) => ({
        id: x.id as string,
        branchId: typeof x.branchId === "string" ? x.branchId : "",
        title: typeof x.title === "string" ? x.title : "",
        ...(typeof x.startedAt === "string" && x.startedAt !== "" ? { startedAt: x.startedAt } : {}),
        ...(num(x.runningKids) > 0 ? { runningKids: num(x.runningKids) } : {}),
      }));
  const root = rec(r);
  const today = rec(root.today);
  return {
    running: rows(root.running),
    waiting: rows(root.waiting),
    branches: (Array.isArray(root.branches) ? root.branches : [])
      .map((x) => rec(x))
      .filter((x) => typeof x.id === "string" && x.id !== "")
      .map((x) => ({ id: x.id as string, running: num(x.running), waiting: num(x.waiting) })),
    today: {
      succeeded: num(today.succeeded),
      failed: num(today.failed),
      usageTokens: num(today.usageTokens),
    },
  };
}

// 单条/全部标已读：POST /api/threads/{id}/seen 与 POST /api/inbox/seen（200 空体）。
export function markThreadSeen(id: string): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}/seen`, { method: "POST" });
}

export function markAllSeen(): Promise<void> {
  return req<void>("/api/inbox/seen", { method: "POST" });
}

export function getGitStatus(id: string): Promise<GitStatusInfo> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/git`).then(toGitStatus);
}

export function getThreadContext(id: string): Promise<ContextInfo> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/context`).then(toContextInfo);
}

export function gitPull(id: string): Promise<GitActionResult> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/git/pull`, {
    method: "POST",
  }).then(toGitActionResult);
}

export function gitPush(id: string): Promise<GitActionResult> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/git/push`, {
    method: "POST",
  }).then(toGitActionResult);
}

// PromptBlocks：POST /api/threads/{id}/prompt 唯一图文入口（无兼容）：
// {blocks:[{kind:"text",text}|{kind:"image",imageId}|{kind:"quote",quote:{text,comment,anchor}}]}，
// 顺序即落盘/历史顺序。quote 块由后端落成 Kind=text 且带 quote 元数据的块（见 domain.QuotePromptText）。
export interface PromptQuote {
  text: string;
  comment: string;
  anchor?: QuoteAnchor;
  commentId?: string;
}

export type PromptBlock =
  | { kind: "text"; text: string }
  | { kind: "image"; imageId: string }
  | { kind: "quote"; quote: PromptQuote };

export function promptThread(id: string, blocks: PromptBlock[], idempotencyKey?: string): Promise<{ taskId: string }> {
  return req<{ taskId: string }>(`/api/threads/${encodeURIComponent(id)}/prompt`, {
    method: "POST",
    headers: writeHeaders(idempotencyKey),
    body: JSON.stringify({ blocks }),
  });
}

// 跑中转向：POST /api/threads/{id}/steer {blocks}（与 prompt 同口径）。
// 空闲行为同 prompt；跑中 cancel 旧 loop 起新 turn（200 新 taskId）。
// 失败抛后端 {error} 原文，调用方展示 err.message。
export function steerThread(id: string, blocks: PromptBlock[], idempotencyKey?: string): Promise<{ taskId: string }> {
  return req<{ taskId: string }>(`/api/threads/${encodeURIComponent(id)}/steer`, {
    method: "POST",
    headers: writeHeaders(idempotencyKey),
    body: JSON.stringify({ blocks }),
  });
}

// 排队：POST /api/threads/{id}/queue {blocks}（与 prompt 同口径）。
// 跑中把提示词排进持久化 WakeQueue（200 空 taskId），当前 turn 终态后自动起新 turn 消费，不中途 steer；
// 空闲直接按 prompt 起新 turn（200 新 taskId）。跑中/空闲由后端按真实运行态分流。
// 失败抛后端 {error} 原文，调用方展示 err.message。
export function queueThread(id: string, blocks: PromptBlock[], idempotencyKey?: string): Promise<{ taskId: string }> {
  return req<{ taskId: string }>(`/api/threads/${encodeURIComponent(id)}/queue`, {
    method: "POST",
    headers: writeHeaders(idempotencyKey),
    body: JSON.stringify({ blocks }),
  });
}

// 手动压缩：POST /api/threads/{id}/compact {mode?}，空 mode=后端默认 local（本地归档，无 LLM）。
// 成功回 {mode,before,after}；失败抛后端 {error} 原文。
export function compactThread(id: string, mode?: string, idempotencyKey?: string): Promise<CompactResult> {
  const body: Record<string, unknown> = {};
  if (mode) body.mode = mode;
  return req<CompactResult>(`/api/threads/${encodeURIComponent(id)}/compact`, {
    method: "POST",
    headers: writeHeaders(idempotencyKey),
    body: JSON.stringify(body),
  });
}

// 附件上传：POST /api/threads/{id}/attachments（multipart，字段名 image）。
// 绕过 json req（Content-Type 由浏览器按 FormData 边界自动生成，不可手设）。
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
    log.error("api.unreachable", `POST /api/threads/${threadId}/attachments 后端不可达`, e);
    throw new Error(t("后端不可达：{detail}", { detail: toErrorMessage(e) }));
  }
  if (!res.ok) {
    const label = `POST /api/threads/${threadId}/attachments -> ${res.status}`;
    const msg = await errorMessageOf(res, label, `thread=${threadId}`);
    log.warn("api.http_error", `${label}: ${msg}`);
    throw new ApiError(msg, res.status);
  }
  return (await res.json()) as UploadAttachmentResult;
}

// 附件回读 URL：GET /api/threads/{id}/attachments/{attId}（二进制直回，按 mime 展示）。
export function attachmentUrl(threadId: string, attId: string): string {
  return `${BASE}/api/threads/${encodeURIComponent(threadId)}/attachments/${encodeURIComponent(attId)}`;
}

export function interruptThread(id: string): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}/interrupt`, {
    method: "POST",
  });
}

// 协作式暂停：running 线程在下一个安全边界才真正变 paused（状态暂时仍可能是 running）；
// 系统性暂停 suspended 同样用 resumeThread 续跑。两者对 Thread 与 SubThread 均可用。
export function pauseThread(id: string): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}/pause`, {
    method: "POST",
  });
}

export function resumeThread(id: string): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}/resume`, {
    method: "POST",
  });
}

// 回答 ask_user 待答问题：POST /api/threads/{id}/ask/answer {askId, optionIndex} 点选，
// 或 {askId, freeText} 自由输入（optionIndex 缺省即自由输入，与后端 http_ask 口径一致）。
// 问题已作废/被答（askId 对不上）后端回 409，调用方展示 {error} 原文并等快照收敛卡片状态。
export function answerAsk(
  id: string,
  askId: string,
  answer: { optionIndex: number } | { freeText: string },
): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}/ask/answer`, {
    method: "POST",
    headers: writeHeaders(),
    body: JSON.stringify({ askId, ...answer }),
  });
}

// Thread 级联删整棵子树（先子后父逐条 thread.deleted）；SubThread 删单个。
// 跑中禁删（后端 409），调用方展示 {error} 原文。
export function deleteThread(id: string): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
}

export function archiveThread(id: string, archived: boolean, idempotencyKey?: string): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}/archive`, {
    method: "POST",
    headers: writeHeaders(idempotencyKey),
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

// 更新 Thread 显式模型绑定：PUT /api/threads/{id}/provider {providerId,model,thinkingEffort?}。
// thinkingEffort 未传=不动、（历史语义）""=清空未设；调用方须三字段一起传。失败抛后端 {error} 原文。
export function setThreadProvider(id: string, providerId: string, model: string, thinkingEffort?: string): Promise<Thread> {
  const body: Record<string, unknown> = { providerId, model };
  if (thinkingEffort !== undefined) body.thinkingEffort = thinkingEffort;
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/provider`, {
    method: "PUT",
    body: JSON.stringify(body),
  }).then(mustThread);
}

// 存输入草稿：PUT /api/threads/{id}/draft {draft: Doc|null}（空=清掉）。
// 调用方 1s 节流 + 切 Thread/卸载时刷一次；失败静默（下次节流重试，不打断输入）。
export function saveThreadDraft(id: string, draft: Record<string, unknown> | null): Promise<Thread> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/draft`, {
    method: "PUT",
    body: JSON.stringify({ draft }),
  }).then(mustThread);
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

// 用未落盘的表单值直拉上游模型（新建/编辑时先拉后存）；上游失败回 configured+error 且 200。
export function previewProviderModels(input: ProviderWrite): Promise<ProviderModelsResult> {
  return req<ProviderModelsResult>("/api/providers/models/preview", {
    method: "POST",
    body: JSON.stringify(input),
  });
}

// MCP 服务器只读列表：GET /api/mcp/servers -> {servers:[{id,url,enabled,connected,error?,tools}]}。
// 未启用 MCP 时后端回空列表（200 不 404）；失败抛后端 {error} 原文，调用方显示不可达。
export function getMCPServers(): Promise<MCPServerInfo[]> {
  return req<{ servers: MCPServerInfo[] }>("/api/mcp/servers").then(
    (r) => r.servers ?? [],
  );
}

export function getDefaults(): Promise<DefaultsInfo> {
  return req<unknown>("/api/config/defaults").then(toDefaultsInfo);
}

export function setDefaults(input: DefaultsInfo): Promise<DefaultsInfo> {
  return req<unknown>("/api/config/defaults", {
    method: "PUT",
    body: JSON.stringify(input),
  }).then(toDefaultsInfo);
}

// 工具开关：GET/PUT /api/config/tools -> {tools,disabled}（[tools].disabled 真源，含未注册禁用名）。
// PUT 严格只认 {disabled:[...]}（未知字段 400），回包为保存+热生效后的最新状态。
export function getToolsState(): Promise<ToolsState> {
  return req<ToolsState>("/api/config/tools");
}

export function setToolsDisabled(disabled: string[]): Promise<ToolsState> {
  return req<ToolsState>("/api/config/tools", {
    method: "PUT",
    body: JSON.stringify({ disabled }),
  });
}

// 原生目录选择（后端在宿主机显示器上弹系统框）：501 表示环境不支持，弹窗内展示一行错误不关窗。
export function pickNativeDir(): Promise<FsPickResult> {
  return req<FsPickResult>("/api/fs/pick", { method: "POST" });
}

// 远端目录浏览（folder picker 主路径）：path 空/~ 走家目录；只列子目录，hidden=1 含点开头项。
export function fsList(path: string, hidden?: boolean, limit?: number, signal?: AbortSignal): Promise<FsListResult> {
  const q = new URLSearchParams();
  if (path) q.set("path", path);
  if (hidden) q.set("hidden", "1");
  if (limit !== undefined) q.set("limit", String(limit));
  return req<FsListResult>(`/api/fs/list?${q.toString()}`, signal ? { signal } : undefined);
}

// 输入路径补全：拆最近已存在目录 + 末段前缀，并判 exists 以决定是否显示「新建 <path>」。
export function fsComplete(typed: string, signal?: AbortSignal): Promise<FsCompleteResult> {
  return req<FsCompleteResult>(`/api/fs/complete?path=${encodeURIComponent(typed)}`, signal ? { signal } : undefined);
}

// 建缺失的各级目录，已存在则原样；返回解析后绝对路径。
export function fsMkdir(path: string): Promise<FsMkdirResult> {
  return req<FsMkdirResult>("/api/fs/mkdir", {
    method: "POST",
    body: JSON.stringify({ path }),
  });
}

// 在 base 下有界搜目录（20000 条 / 2s / top20，partial 标记是否截断）。
export function fsSearch(base: string, query: string, signal?: AbortSignal): Promise<FsSearchResult> {
  return req<FsSearchResult>(
    `/api/fs/search?path=${encodeURIComponent(base)}&q=${encodeURIComponent(query)}`,
    signal ? { signal } : undefined,
  );
}

// 最近目录（后端持久化，最多 8 条，新的在前）。
export function fsRecent(signal?: AbortSignal): Promise<FsRecentResult> {
  return req<FsRecentResult>("/api/fs/recent", signal ? { signal } : undefined);
}

export type { FsCompleteResult, FsDirEntry, FsListResult, FsMkdirResult, FsRecentResult, FsSearchResult };

// 在线更新：GET /api/version（force=true 强制刷新，否则读后端 20 分钟缓存）。
// detail 见 web/src/types.ts VersionInfo。
export function fetchVersion(force?: boolean): Promise<VersionInfo> {
  return req<VersionInfo>(force ? "/api/version?force=1" : "/api/version");
}

// 执行更新：POST /api/update（下载替换耗时，fetch 超时 5 分钟）。
// 无更新回 {updated:false,alreadyUpToDate:true}（200，不抛错）；
// 真更新成功后后端 500ms 原地重启，调用方用 waitRestartThenReload 等重启回来自动刷新。
export function performUpdate(): Promise<UpdateResult> {
  // 超时须大于后端下载上限（10 分钟）：旧 5 分钟会先掐断请求，服务端随之取消下载。
  return reqTimeout<UpdateResult>("/api/update", { method: "POST" }, 12 * 60 * 1000);
}

// 更新进度：GET /api/update/progress（下载在服务端跑，前端轮询画进度条；
// 连接断开后也可凭它确认更新终态，不必靠 POST 响应猜）。
export function fetchUpdateProgress(): Promise<UpdateProgress> {
  return req<UpdateProgress>("/api/update/progress");
}

// 回滚到上版：POST /api/rollback（无 .backup 时后端 409，抛中文错）。
// 成功后后端同样 500ms 原地重启。
export function rollback(): Promise<UpdateResult> {
  return reqTimeout<UpdateResult>("/api/rollback", { method: "POST" }, 5 * 60 * 1000);
}

// 斜杠命令列表：GET /api/threads/{id}/commands，供编辑器 / 补全（只读）。
// 后端按工作区去重排序；失败抛后端 {error} 原文，调用方降级隐藏补全。
export function listCommands(id: string): Promise<CommandInfo[]> {
  return req<unknown[]>(`/api/threads/${encodeURIComponent(id)}/commands`).then((list) =>
    (Array.isArray(list) ? list : []).map(toCommandInfo).filter((x): x is CommandInfo => x !== null),
  );
}

// 工作区文件索引（@ 补全）：GET /api/threads/{id}/files?q=&limit=，后端已在 Thread 的
// 工作区内遍历过滤（忽略表 + 缓存），前端只做 query 透传与 path 归一。
// signal 供连打取消上一个在途请求（abort 抛错，调用方按 signal.aborted 丢弃即可）；
// 其余失败同既有口径抛后端 {error} 原文，调用方静默降级为空候选。
export function searchWorkspaceFiles(
  threadId: string,
  query: string,
  signal?: AbortSignal,
): Promise<string[]> {
  const params = new URLSearchParams();
  if (query !== "") params.set("q", query);
  const qs = params.toString();
  return req<unknown[]>(
    `/api/threads/${encodeURIComponent(threadId)}/files${qs === "" ? "" : `?${qs}`}`,
    signal ? { signal } : undefined,
  ).then((list) => toWorkspaceFilePaths(list));
}

// 工作区只读目录浏览：GET /api/threads/{id}/fs?path=&hidden=&limit=
// path 相对工作区根（空=根）或家目录/临时目录下的绝对路径；hidden=1 含点开头项；limit 默认 500 上限 2000。
export function listWorkspaceDir(
  threadId: string,
  path: string,
  hidden = false,
  limit?: number,
  signal?: AbortSignal,
): Promise<WorkspaceDir> {
  const q = new URLSearchParams();
  if (path) q.set("path", path);
  if (hidden) q.set("hidden", "1");
  if (limit !== undefined) q.set("limit", String(limit));
  const qs = q.toString();
  return req<WorkspaceDir>(
    `/api/threads/${encodeURIComponent(threadId)}/fs${qs === "" ? "" : `?${qs}`}`,
    signal ? { signal } : undefined,
  );
}

// 工作区只读文件内容：GET /api/threads/{id}/file?path=
export function getWorkspaceFile(
  threadId: string,
  path: string,
  signal?: AbortSignal,
): Promise<WorkspaceFile> {
  const q = new URLSearchParams({ path });
  return req<WorkspaceFile>(
    `/api/threads/${encodeURIComponent(threadId)}/file?${q.toString()}`,
    signal ? { signal } : undefined,
  );
}

// 路径判定：GET /api/threads/{id}/path?path=（相对路径或允许的绝对路径；点 chip 时决定开文件/开目录浏览/提示）
export function statWorkspacePath(threadId: string, path: string): Promise<WorkspacePathInfo> {
  const q = new URLSearchParams({ path });
  return req<WorkspacePathInfo>(`/api/threads/${encodeURIComponent(threadId)}/path?${q.toString()}`);
}

// 批量路径判定：POST /api/threads/{id}/paths（一段消息里的路径 chip 汇聚成批一次探完，
// 确认 missing/denied 的 chip 退化成普通文本不再可点）
export function statWorkspacePaths(threadId: string, paths: string[]): Promise<WorkspacePathBatch> {
  return req<WorkspacePathBatch>(`/api/threads/${encodeURIComponent(threadId)}/paths`, {
    method: "POST",
    body: JSON.stringify({ paths }),
  });
}

// 原字节地址：GET /api/threads/{id}/file-raw?path=（图片 viewer 与下载共用）
export function workspaceFileRawUrl(threadId: string, path: string): string {
  return `${BASE}/api/threads/${encodeURIComponent(threadId)}/file-raw?${new URLSearchParams({ path }).toString()}`;
}
