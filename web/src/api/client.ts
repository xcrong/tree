// API client：严格按新后端契约（R3，无任何历史兼容）。
//
//   GET    /api/health
//   GET    /api/branches -> [{id,title,threadIds,activeThreadCount,workspaces}]（空库可为空，后端不再自动建 Branch）
//   POST   /api/branches {title?,path?} -> 201 Branch（只建 Branch+落盘，不跑 loop；
//     path 为空=临时 Branch；非空须绝对路径已存在目录否则 400；空标题取 path Base 或“临时 Branch”）
//   GET    /api/branches/{branchId} -> Branch
//   DELETE /api/branches/{branchId} -> 级联删 Branch 下整棵子树（跑中整单 409，不存在 404）
//   POST   /api/branches/{branchId}/threads {title?,providerId?,model?,thinkingEffort?} -> 201 Thread 全量
//     （无 workspaces 入参，工作区后端从 Branch 快照派生，空 Branch兜底 /tmp/tree）
//   GET    /api/threads/{id} -> Thread/SubThread 全量（共用 th_ 序列，先主后子）
//   POST   /api/threads/{id}/fork {messageIndex} -> 201 Thread 全量（从该条 user 消息分叉出新主 Thread）
//   POST   /api/threads/{id}/prompt {blocks:[{kind,text?/imageId?}]} -> {taskId}（唯一图文入口，按序落盘）
//   POST   /api/threads/{id}/steer {blocks}（跑中转向，与 prompt 同口径）
//   POST   /api/threads/{id}/compact /archive /prompt /steer /fork 均带 Idempotency-Key（同一 key 重发只回放不重做）
//   GET    /api/threads/{id}/commands -> [{name,description}]（斜杠命令，只读）
//   GET    /api/threads/{id}/files?q=&limit= -> [{path}]（工作区文件相对路径，@ 补全，只读）
//   POST   /api/threads/{id}/compact {mode?} -> {mode,before,after}（手动压缩，空 mode=snapshot）
//   POST   /api/threads/{id}/interrupt
//   DELETE /api/threads/{id}（Thread 级联删整棵子树，先子后父逐条发 thread.deleted）
//   POST   /api/threads/{id}/archive {archived}
//   GET    /api/threads/{id}/git/changes -> {isGit,branch,hash,ahead,behind,insertions,deletions,changes[]}（Git 视图状态栏 + 变更列表）
//   GET    /api/threads/{id}/git/file-diff?path=&staged=&oldPath= -> {binary,tooLarge,lines[]}
//   POST   /api/threads/{id}/git/{stage,unstage,discard,hunk,conflict,commit} -> {ok}
//   GET    /api/threads/{id}/git/{history,commit/{rev},branches,stashes,remotes,worktrees} + 对应写操作
//   GET    /api/threads/{id}/context -> {used,limit,limitSource,threshold,messages,model,providerId}（底栏容量树）
//   GET    /api/threads/{id}/terminal (WebSocket，Thread 工作区 PTY shell：上行文本 JSON write/resize/claim，下行文本控制帧+二进制输出；必带 ?slot=tab:terminal:N|right:main|2|3 命名空间实例键；围栏：仅 loopback + 同源，跨站/异 Origin/非本机 403)
//   POST   /api/threads/{id}/git/pull -> {ok,message,git}（快进拉取，失败抛 {error} 原文）
//   POST   /api/threads/{id}/git/push -> {ok,message,git}（推送当前分支，失败抛 {error} 原文）
//   GET    /api/providers -> [{id,current,kind,baseUrl,keySource,model,modelProfiles}]
//   POST   /api/providers {id,kind,baseUrl,modelProfiles?,apiKey?,apiKeyEnv?,apiKeyFile?} -> 201
//   PUT    /api/providers/:id 同体更新（ModelProfiles/kind 指针语义：未传=保持，非nil=整体替换/覆盖，kind 显式空=清除默认逐模型指定；baseUrl 空=保持；三 Key 全空=保持原 Key；模型不可写，只经 POST /current 落盘；每模型档案可带 kind 端点格式）
//   DELETE /api/providers/:id
//   GET    /api/providers/{id}/models -> {models,source,error?,details?}（details 仅上游成功时有，含 reasoning/reasoningLevels/contextTokens/maxOutputTokens）
//   POST   /api/providers/models/preview {kind,baseUrl,apiKey?...} -> 同上（未落盘表单值直拉）
//   POST   /api/providers/current {id, model?}
//   GET    /api/config/defaults
//   PUT    /api/config/defaults
//   GET    /api/events  (SSE，事件形如 {type, threadId, parentThreadId?, branchId?, taskId?, callId?, payload, at}；
//     信封额外带 v/seq/epoch/rev/baseRev/commandId，每条带 `id: <epoch>-<seq>` 行，首连可带 ?since=<epoch>-<seq>，
//     游标不可续传时发具名帧 `event: resync`)
//
// 已删除：POST /api/threads/{id}/subthreads（前端不再手建子，唯一开子入口是 agent 的 spawn 工具），
//   PUT /api/threads/{id}/workspaces（前端不再绑定工作区）。
//
// JSON 键：id/branchId/parentThreadId/kind/title/status/children/messages/summary/verdict/workspaces/providerId/model。
// 无 depth/parentId/goal，无 provider 别名（只认 providerId）。
// 后端未就绪（fetch 失败/非 2xx）时调用方显示离线空态，不编假数据。
// 非 2xx 统一抛出后端 {error} 原文（中文），调用方直接展示 err.message。

import type {
  BgJob,
  Block,
  BlockKind,
  Branch,
  CommandInfo,
  ContextInfo,
  DefaultsInfo,
  GitStatusInfo,
  KindDefault,
  MCPServerInfo,
  Message,
  ProviderInfo,
  ProviderModelsResult,
  ProviderWrite,
  QuoteAnchor,
  QuoteInfo,
  StreamEvent,
  Thread,
  ThreadKind,
  UpdateResult,
  VersionInfo,
  WakeQueueItem,
  Workspace,
} from "../types";
import { log } from "../log";
import { asRecord, asString, pickEnum } from "../utils/asRecord";
import { usageFromRaw } from "../utils/usage";
import { ApiError, BASE, req, reqTimeout, reqWithHeaders, toErrorMessage } from "./http";

// 后端 DTO 是小写键（role/blocks/kind/text/toolId/...），前端类型是大写键
// （Role/Blocks/Kind/Text/...）：fetch 边界统一归一化，展示层只认大写。
// fetch 边界的未类型化 JSON 一律先收成 Record<string, unknown>（utils/asRecord 唯一入口），
// 字段读取靠 typeof 窄化（asString/coerce），禁止 any 透传到展示层类型。
// BlockKind 白名单唯一真源（含 compact_progress）：fetch 边界（toBlock）与 SSE 增量解析共用，
// 未知/脏 kind 一律归 text（不把脏枚举透传成未知渲染分支）。
export const BLOCK_KINDS = [
  "text",
  "reasoning",
  "reasoning_summary",
  "toolcall",
  "toolresult",
  "dispatch",
  "done",
  "image",
  "compact",
  "compact_progress",
] as const satisfies readonly BlockKind[];

export function isBlockKind(v: unknown): v is BlockKind {
  return typeof v === "string" && (BLOCK_KINDS as readonly string[]).includes(v);
}

export function toBlock(raw: unknown): Block {
  const r = asRecord(raw);
  const kind = pickEnum("block.kind", r.kind, BLOCK_KINDS, "text");
  // 压缩块元数据归一：后端 blockDTO.compact 下发（小写键），缺失按未知处理。
  const rc = asRecord(r.compact);
  const numOrUndef = (v: unknown): number | undefined =>
    typeof v === "number" && Number.isFinite(v) ? v : undefined;
  const strOrUndef = (v: unknown): string | undefined =>
    typeof v === "string" && v !== "" ? v : undefined;
  const compact =
    kind === "compact"
      ? {
          mode: pickEnum("block.compact.mode", rc.mode, ["local", "auto", "soft", "snapshot"] as const, "auto"),
          ...(numOrUndef(rc.before) !== undefined ? { before: numOrUndef(rc.before) as number } : {}),
          ...(numOrUndef(rc.after) !== undefined ? { after: numOrUndef(rc.after) as number } : {}),
          ...(strOrUndef(rc.at) !== undefined ? { at: strOrUndef(rc.at) as string } : {}),
          ...(strOrUndef(rc.snapshotPath) !== undefined
            ? { snapshotPath: strOrUndef(rc.snapshotPath) as string }
            : {}),
          ...(strOrUndef(rc.archivePath) !== undefined
            ? { archivePath: strOrUndef(rc.archivePath) as string }
            : {}),
          ...(numOrUndef(rc.version) !== undefined ? { version: numOrUndef(rc.version) as number } : {}),
          ...(numOrUndef(rc.frames) !== undefined ? { frames: numOrUndef(rc.frames) as number } : {}),
          ...(numOrUndef(rc.omittedChars) !== undefined
            ? { omittedChars: numOrUndef(rc.omittedChars) as number }
            : {}),
        }
      : undefined;
  // 引用块元数据归一：后端 blockDTO.quote 下发（小写键）；引文/评论缺一即按普通文本块处理
  // （宁可不渲染引用卡片，也不把不完整元数据当引用块展示）。
  const rq = asRecord(r.quote);
  const rqa = asRecord(rq.anchor);
  const anchor: QuoteAnchor = {
    ...(strOrUndef(rqa.seg) !== undefined ? { seg: strOrUndef(rqa.seg) as string } : {}),
    ...(strOrUndef(rqa.block) !== undefined ? { block: strOrUndef(rqa.block) as string } : {}),
    ...(strOrUndef(rqa.lead) !== undefined ? { lead: strOrUndef(rqa.lead) as string } : {}),
    ...(strOrUndef(rqa.tail) !== undefined ? { tail: strOrUndef(rqa.tail) as string } : {}),
    ...(strOrUndef(rqa.prefix) !== undefined ? { prefix: strOrUndef(rqa.prefix) as string } : {}),
    ...(strOrUndef(rqa.suffix) !== undefined ? { suffix: strOrUndef(rqa.suffix) as string } : {}),
  };
  const quote: QuoteInfo | undefined =
    kind === "text" && strOrUndef(rq.text) !== undefined && strOrUndef(rq.comment) !== undefined
      ? { text: strOrUndef(rq.text) as string, comment: strOrUndef(rq.comment) as string, anchor }
      : undefined;
  return {
    Kind: kind,
    Text: asString(r.text),
    ToolID: asString(r.toolId),
    Name: asString(r.name),
    Args: asString(r.args),
    IsErr: !!r.isErr,
    ...(compact !== undefined ? { Compact: compact } : {}),
    ...(quote !== undefined ? { Quote: quote } : {}),
  };
}

function toMessage(raw: unknown): Message {
  const r = asRecord(raw);
  const at = typeof r.at === "string" && r.at !== "" ? r.at : undefined;
  return {
    Role: pickEnum("message.role", r.role, ["user", "assistant", "tool"] as const, "user"),
    Blocks: Array.isArray(r.blocks) ? r.blocks.map(toBlock) : [],
    ...(at !== undefined ? { At: at } : {}),
  };
}

function toWorkspace(raw: unknown): Workspace {
  const r = asRecord(raw);
  const scopeRaw = Array.isArray(r.scope) ? r.scope : [];
  return {
    Path: asString(r.path),
    Repo: asString(r.repo),
    Scope: scopeRaw.filter((x: unknown): x is string => typeof x === "string"),
    ReadOnly: !!r.readOnly,
  };
}

// Branch DTO：{id,title,threadIds,activeThreadCount,workspaces}（workspaces 只 0 或 1 个，空=临时 Branch）。
// activeThreadCount 是后端按真实状态统计的未归档顶层 Thread 数；旧后端缺该字段时回退 threadIds.length。
function toBranch(raw: unknown): Branch {
  const r = asRecord(raw);
  const ids = Array.isArray(r.threadIds) ? r.threadIds : [];
  const threadIds = ids.filter((x: unknown): x is string => typeof x === "string");
  const activeCount = r.activeThreadCount;
  return {
    id: asString(r.id),
    title: asString(r.title),
    threadIds,
    activeThreadCount: typeof activeCount === "number" && Number.isInteger(activeCount) && activeCount >= 0
      ? activeCount
      : threadIds.length,
    workspaces: Array.isArray(r.workspaces) ? r.workspaces.map(toWorkspace) : [],
  };
}

// 在途明细归一：逐项容错，脏项丢弃；字符串/枚举/可选数字缺省一律省略，不补默认值。
const BG_JOB_STATUSES = ["running", "completed", "failed", "timeout", "killed", "lost"] as const;
const WAKE_SOURCES = ["subthread", "exec"] as const;

function toWakeQueueItem(raw: unknown): WakeQueueItem | null {
  const r = asRecord(raw);
  const name = asString(r.name);
  if (!name) return null;
  const source =
    typeof r.source === "string" && (WAKE_SOURCES as readonly string[]).includes(r.source)
      ? (r.source as WakeQueueItem["source"])
      : undefined;
  // label 为唤醒块首行，可能缺失/很长；边界只收非空串，截断留给展示层。
  const label = typeof r.label === "string" && r.label.trim() !== "" ? r.label.trim() : undefined;
  return {
    name,
    ...(source !== undefined ? { source } : {}),
    ...(label !== undefined ? { label } : {}),
  };
}

function toBgJob(raw: unknown): BgJob | null {
  const r = asRecord(raw);
  const id = asString(r.id);
  const cmd = asString(r.cmd);
  // id/cmd/status 是必需三元组，缺一即为脏项；枚举不猜默认（running/终态混猜会误导展示）。
  if (!id || !cmd) return null;
  if (typeof r.status !== "string" || !(BG_JOB_STATUSES as readonly string[]).includes(r.status)) return null;
  const status = r.status as BgJob["status"];
  const startedAt = typeof r.startedAt === "string" && r.startedAt !== "" ? r.startedAt : undefined;
  const timeoutSec = typeof r.timeoutSec === "number" && Number.isFinite(r.timeoutSec) ? r.timeoutSec : undefined;
  const exitCode = typeof r.exitCode === "number" && Number.isFinite(r.exitCode) ? r.exitCode : undefined;
  const errText = typeof r.errText === "string" && r.errText !== "" ? r.errText : undefined;
  const toolCallId = typeof r.toolCallId === "string" && r.toolCallId !== "" ? r.toolCallId : undefined;
  return {
    id,
    cmd,
    status,
    ...(startedAt !== undefined ? { startedAt } : {}),
    ...(timeoutSec !== undefined ? { timeoutSec } : {}),
    ...(typeof r.hasExit === "boolean" ? { hasExit: r.hasExit } : {}),
    ...(exitCode !== undefined ? { exitCode } : {}),
    ...(errText !== undefined ? { errText } : {}),
    ...(toolCallId !== undefined ? { toolCallId } : {}),
  };
}

// Thread 全量 DTO：Thread 与 SubThread 同形（后者多 parentThreadId、children 恒空）。
function toThread(raw: unknown): Thread {
  const r = asRecord(raw);
  const kids = Array.isArray(r.children) ? r.children : [];
  // usage 归一/构造走 utils/usage 唯一入口（空/全未知省略，不编 0）。
  const usage = usageFromRaw(r.usage);
  // 草稿：后端全量直透 TipTap Doc 对象（DTO draft 字段）；非对象一律按无处理。
  const rawDraft: unknown = r.draft;
  const draft =
    typeof rawDraft === "object" && rawDraft !== null ? (rawDraft as Record<string, unknown>) : undefined;
  return {
    id: asString(r.id),
    branchId: asString(r.branchId),
    ...(typeof r.parentThreadId === "string" && r.parentThreadId !== ""
      ? { parentThreadId: r.parentThreadId }
      : {}),
    kind: pickEnum("thread.kind", r.kind, ["worker", "explorer", "reviewer"] as const, "worker"),
    title: asString(r.title),
    status: pickEnum("thread.status", r.status, ["pending", "running", "succeeded", "failed", "cancelled", "interrupted", "archived"] as const, "pending"),
    children: kids.filter((x: unknown): x is string => typeof x === "string"),
    // 摘要接口无 messages：缺失即摘要态，不兜底 []（[] 只表示全量拉回的空 Thread）。
    ...(Array.isArray(r.messages) ? { messages: r.messages.map(toMessage) } : {}),
    ...(typeof r.messageCount === "number" && Number.isFinite(r.messageCount)
      ? { messageCount: r.messageCount }
      : {}),
    // per-thread 版本号（事件 rev 守卫的基准）：DTO 恒带；缺失/脏值按 0（等价本地未知版本，下一快照恒被接受）。
    rev: typeof r.rev === "number" && Number.isFinite(r.rev) ? r.rev : 0,
    summary: typeof r.summary === "string" ? r.summary : "",
    ...(typeof r.verdict === "string" && r.verdict !== "" ? { verdict: r.verdict } : {}),
    workspaces: Array.isArray(r.workspaces) ? r.workspaces.map(toWorkspace) : [],
    ...(typeof r.providerId === "string" && r.providerId !== "" ? { providerId: r.providerId } : {}),
    ...(typeof r.model === "string" && r.model !== "" ? { model: r.model } : {}),
    thinkingEffort: typeof r.thinkingEffort === "string" ? r.thinkingEffort : "",
    ...(usage !== undefined ? { usage } : {}),
    ...(draft !== undefined ? { draft } : {}),
    // 在途计数：为 0 时后端省略；这里只在存在且为有限非负数时写入，绝不编 0。
    ...(typeof r.wakeQueueCount === "number" && Number.isFinite(r.wakeQueueCount) && r.wakeQueueCount >= 0
      ? { wakeQueueCount: r.wakeQueueCount }
      : {}),
    ...(typeof r.runningBgJobs === "number" && Number.isFinite(r.runningBgJobs) && r.runningBgJobs >= 0
      ? { runningBgJobs: r.runningBgJobs }
      : {}),
    ...(Array.isArray(r.wakeQueue)
      ? { wakeQueue: r.wakeQueue.map(toWakeQueueItem).filter((x): x is WakeQueueItem => x !== null) }
      : {}),
    ...(Array.isArray(r.bgJobs)
      ? { bgJobs: r.bgJobs.map(toBgJob).filter((x): x is BgJob => x !== null) }
      : {}),
  };
}

export { ApiError, toErrorMessage } from "./http";

export interface Health {
  ok: boolean;
  version?: string;
}

export function getHealth(): Promise<Health> {
  return req<Health>("/api/health");
}

// 快照回包：数据 + 该快照的事件游标（X-Event-Cursor 头，形如 <epoch>-<seq>）。
// 后端保证「读状态前先取游标」，所以该游标总能安全地当作 SSE 的 since 起点。
// 该头是契约必给项：缺失/空串记 warn 并按不可续传处理（cursor 为 ""），不静默当正常路径。
// 只有启动链需要游标（先用游标定下标再订阅），其余调用方拿纯数据即可。
export interface Snapshot<T> {
  data: T;
  cursor: string;
}

function cursorOf(headers: Headers): string {
  const raw = (headers.get("X-Event-Cursor") ?? "").trim();
  if (raw === "") {
    log.warn("api.event_cursor_missing", "快照响应缺少 X-Event-Cursor 头，本次快照不可作为事件续传起点");
  }
  return raw;
}

export async function listBranchesSnapshot(): Promise<Snapshot<Branch[]>> {
  const r = await reqWithHeaders<unknown[]>("/api/branches");
  return { data: r.data.map(toBranch), cursor: cursorOf(r.headers) };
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
  }).then(toThread);
}

// 从源主 Thread 的第 messageIndex 条 user 消息分叉出新主 Thread：
// 继承消息前缀（含该条）、Branch/工作区/模型绑定，不自动发送；返回新 Thread 全量。
// 调用方可传幂等键，客户端重试不会重复创建。
export function forkThread(id: string, messageIndex: number, idempotencyKey?: string): Promise<Thread> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/fork`, {
    method: "POST",
    headers: writeHeaders(idempotencyKey),
    body: JSON.stringify({ messageIndex }),
  }).then(toThread);
}

// 取 Thread 或 SubThread 全量（共用 th_ 序列，先主后子）。
export function getThread(id: string): Promise<Thread> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}`).then(toThread);
}

// Branch 下摘要列表：主+子摘要（含 messageCount，无 messages/children/summary/draft），前端长期持有形态。
export async function listBranchThreadsSnapshot(branchId: string): Promise<Snapshot<Thread[]>> {
  const r = await reqWithHeaders<unknown[]>(`/api/branches/${encodeURIComponent(branchId)}/threads`);
  return { data: r.data.map(toThread), cursor: cursorOf(r.headers) };
}

export async function listBranchThreads(branchId: string): Promise<Thread[]> {
  return (await listBranchThreadsSnapshot(branchId)).data;
}

// 底栏 git 一眼状态：GET /api/threads/{id}/git（workdir 服务端从 Thread 取，不信任前端 path）。
// 非 git 仓回 {isGit:false}（200，前端隐藏该段）；thread 不存在抛 404 原文。
function toGitStatus(raw: unknown): GitStatusInfo {
  const r = asRecord(raw);
  const asNum = (v: unknown): number | undefined =>
    typeof v === "number" && Number.isFinite(v) ? v : undefined;
  const asStr = (v: unknown): string | undefined =>
    typeof v === "string" && v !== "" ? v : undefined;
  return {
    isGit: !!r.isGit,
    ...(asStr(r.branch) !== undefined ? { branch: asStr(r.branch) as string } : {}),
    ...(asStr(r.hash) !== undefined ? { hash: asStr(r.hash) as string } : {}),
    ...(asStr(r.upstream) !== undefined ? { upstream: asStr(r.upstream) as string } : {}),
    ...(asNum(r.ahead) !== undefined ? { ahead: asNum(r.ahead) as number } : {}),
    ...(asNum(r.behind) !== undefined ? { behind: asNum(r.behind) as number } : {}),
    ...(asNum(r.staged) !== undefined ? { staged: asNum(r.staged) as number } : {}),
    ...(asNum(r.unstaged) !== undefined ? { unstaged: asNum(r.unstaged) as number } : {}),
    ...(asNum(r.untracked) !== undefined ? { untracked: asNum(r.untracked) as number } : {}),
    ...(asNum(r.insertions) !== undefined ? { insertions: asNum(r.insertions) as number } : {}),
    ...(asNum(r.deletions) !== undefined ? { deletions: asNum(r.deletions) as number } : {}),
    ...(typeof r.dirty === "boolean" ? { dirty: r.dirty } : {}),
  };
}

export function getGitStatus(id: string): Promise<GitStatusInfo> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/git`).then(toGitStatus);
}

// 底栏上下文容量：GET /api/threads/{id}/context。后端全小写键（used/limit/limitSource/...）；
// 数字只收有限数，缺失/非法按省略（展示层据 undefined 判未知，不编数）。
function toContextInfo(raw: unknown): ContextInfo {
  const r = asRecord(raw);
  const asNum = (v: unknown): number | undefined =>
    typeof v === "number" && Number.isFinite(v) ? v : undefined;
  const used = asNum(r.used);
  const limit = asNum(r.limit);
  const threshold = asNum(r.threshold);
  const messages = asNum(r.messages);
  const limitSource = pickEnum(
    "context.limitSource",
    r.limitSource,
    ["profile", "default", "unknown"] as const,
    "unknown",
  );
  const model = asString(r.model);
  const providerId = asString(r.providerId);
  return {
    ...(used !== undefined ? { used } : {}),
    ...(limit !== undefined ? { limit } : {}),
    limitSource,
    ...(threshold !== undefined ? { threshold } : {}),
    ...(messages !== undefined ? { messages } : {}),
    ...(model !== "" ? { model } : {}),
    ...(providerId !== "" ? { providerId } : {}),
  };
}

export function getThreadContext(id: string): Promise<ContextInfo> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/context`).then(toContextInfo);
}

export * from "./gitView";

// 推拉结果：POST /api/threads/{id}/git/pull|push 回包（ok/message/git，git 缺失时省略）。
export interface GitActionResult {
  ok: boolean;
  message: string;
  git?: GitStatusInfo;
}

// 推拉回包归一：message 原样透传，git 有才走 toGitStatus（缺失省略）；失败由 req 抛后端 {error} 原文。
function toGitActionResult(raw: unknown): GitActionResult {
  const r = asRecord(raw);
  const gitRaw = r.git;
  const hasGit = typeof gitRaw === "object" && gitRaw !== null;
  return {
    ok: !!r.ok,
    message: asString(r.message),
    ...(hasGit ? { git: toGitStatus(gitRaw) } : {}),
  };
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
}

export type PromptBlock =
  | { kind: "text"; text: string }
  | { kind: "image"; imageId: string }
  | { kind: "quote"; quote: PromptQuote };

// 幂等键：同一 key 重复 POST 后端只回放上次响应、不重复执行。
// 默认每次调用新发一个（一次点击 = 一次提交）；调用方自己重试时把同一次的 key 传回来。
// 非安全上下文（http://<LAN-IP>）无 crypto.randomUUID，退回时间+随机数（幂等只需够用的唯一性）。
export function newIdempotencyKey(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") return crypto.randomUUID();
  return `k-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

function writeHeaders(idempotencyKey?: string): Record<string, string> {
  return { "Idempotency-Key": idempotencyKey ?? newIdempotencyKey() };
}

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

// 手动压缩：POST /api/threads/{id}/compact {mode?}，空 mode=后端默认 snapshot。
// 成功回 {mode,before,after}（mode 为后端规范化后的 snapshot|soft，before/after 为消息条数）；
// 失败抛后端 {error} 原文（跑中/归档/无需压缩等），调用方展示 err.message。
export interface CompactResult {
  mode: string;
  before: number;
  after: number;
}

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
    log.error("api.unreachable", `POST /api/threads/${threadId}/attachments 后端不可达`, e);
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
    } catch (e) {
      log.debug("api.error_body_parse_failed", "附件上传错误体非 JSON，回退状态码原文 thread=" + threadId, e);
      try {
        const text = await res.text();
        if (text.trim() !== "") msg = text.trim().slice(0, 300);
      } catch (e2) {
        log.debug("api.error_body_read_failed", "附件上传错误体读取失败 thread=" + threadId, e2);
        // 忽略
      }
    }
    log.warn("api.http_error", `POST /api/threads/${threadId}/attachments -> ${res.status}: ${msg}`);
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
// thinkingEffort 未传=不动、""=清除回自动；调用方须三字段一起传。失败抛后端 {error} 原文。
export function setThreadProvider(id: string, providerId: string, model: string, thinkingEffort?: string): Promise<Thread> {
  const body: Record<string, unknown> = { providerId, model };
  if (thinkingEffort !== undefined) body.thinkingEffort = thinkingEffort;
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/provider`, {
    method: "PUT",
    body: JSON.stringify(body),
  }).then(toThread);
}

// 存输入草稿：PUT /api/threads/{id}/draft {draft: Doc|null}（空=清掉）。
// 调用方 1s 节流 + 切 Thread/卸载时刷一次；失败静默（下次节流重试，不打断输入）。
export function saveThreadDraft(id: string, draft: Record<string, unknown> | null): Promise<Thread> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/draft`, {
    method: "PUT",
    body: JSON.stringify({ draft }),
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

// DefaultsInfo 边界归一（与 toThread 同风格）：kinds 只认 worker|explorer|reviewer，
// provider/model/thinkingEffort 缺失或空串省略（空=跟随父级），展示层不必到处 \"\" 兜底。
const THREAD_KINDS: readonly ThreadKind[] = ["worker", "explorer", "reviewer"];

function toDefaultsInfo(raw: unknown): DefaultsInfo {
  const r = asRecord(raw);
  const kindsRaw = asRecord(r.kinds);
  const kinds: Partial<Record<ThreadKind, KindDefault>> = {};
  for (const k of THREAD_KINDS) {
    const kr = asRecord(kindsRaw[k]);
    const provider = asString(kr.provider);
    const model = asString(kr.model);
    const thinkingEffort = asString(kr.thinkingEffort);
    if (provider === "" && model === "" && thinkingEffort === "") continue;
    kinds[k] = {
      ...(provider !== "" ? { provider } : {}),
      ...(model !== "" ? { model } : {}),
      ...(thinkingEffort !== "" ? { thinkingEffort } : {}),
    };
  }
  const model = asString(r.model);
  return {
    provider: asString(r.provider),
    ...(model !== "" ? { model } : {}),
    llmJudgeContinue: r.llmJudgeContinue === true,
    ...(Object.keys(kinds).length > 0 ? { kinds } : {}),
  };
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

// 原生目录选择（后端在宿主机显示器上弹系统框）：
// POST /api/fs/pick -> {path: string|null, cancelled}，取消为 {path:null,cancelled:true}。
// 501 表示当前环境不支持（无桌面/缺工具），调用方回落目录树；其余失败抛后端 {error} 原文。
export interface FsPickResult {
  path: string | null;
  cancelled: boolean;
}

export function pickNativeDir(): Promise<FsPickResult> {
  return req<FsPickResult>("/api/fs/pick", { method: "POST" });
}

// 在线更新：GET /api/version（force=true 强制刷新，否则读后端 20 分钟缓存）。
// detail 见 web/src/types.ts VersionInfo。
export function fetchVersion(force?: boolean): Promise<VersionInfo> {
  return req<VersionInfo>(force ? "/api/version?force=1" : "/api/version");
}

// 执行更新：POST /api/update（下载替换耗时，fetch 超时 5 分钟）。
// 无更新回 {updated:false,alreadyUpToDate:true}（200，不抛错）；
// 真更新成功后后端 500ms 原地重启，调用方提示用户稍后手动刷新。
export function performUpdate(): Promise<UpdateResult> {
  return reqTimeout<UpdateResult>("/api/update", { method: "POST" }, 5 * 60 * 1000);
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
    list
      .map((raw) => {
        const r = asRecord(raw);
        const name = asString(r.name);
        if (name === "") return null;
        const desc = asString(r.description);
        return desc !== "" ? { name, description: desc } : { name };
      })
      .filter((x): x is CommandInfo => x !== null),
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
  ).then((list) =>
    (Array.isArray(list) ? list : [])
      .map((raw) => asString(asRecord(raw).path))
      .filter((p) => p !== ""),
  );
}

// SSE 订阅。返回取消函数。
// since：建连游标（<epoch>-<seq>，来自快照响应头 X-Event-Cursor）。服务端从该游标之后补发；
//   之后的断线重连不需前端插手——每条事件带 `id: <epoch>-<seq>` 行，浏览器自动回带
//   Last-Event-ID，续传由协议本身负责（旧的重连回调启发式已不需要）。
// onResync：收到具名帧 `event: resync`（data: {cursor, reason}），表示游标不可续传
//  （后端重启/落后于回放窗口），调用方重拉当前可见快照即可。具名帧不进 onmessage，
//   必须在同一个 EventSource 上另挂 listener。
export interface ResyncFrame {
  // 服务端当前游标（<epoch>-<seq>）：本地基线据此对齐。
  cursor: string;
  reason: string;
}

export interface EventStreamOptions {
  since?: string;
  onEvent: (ev: StreamEvent) => void;
  onResync?: (frame: ResyncFrame) => void;
  onError?: (err: unknown) => void;
}

// SSE 事件信封边界归一（与 toThread 同风格）：threadId 等可选字段缺失/空串省略
// （branch.deleted 无 threadId）；rev/baseRev 只有持久事件才带，缺失保持 undefined
// （不能归 0——0 会被 rev 守卫误判成已应用）；payload 形状随 type 原样透传，由 useLiveFeed 解析。
function toStreamEvent(raw: unknown): StreamEvent {
  const r = asRecord(raw);
  const num = (v: unknown): number | undefined =>
    typeof v === "number" && Number.isFinite(v) ? v : undefined;
  const opt = (v: unknown): string | undefined =>
    typeof v === "string" && v !== "" ? v : undefined;
  const rev = num(r.rev);
  const baseRev = num(r.baseRev);
  const commandId = opt(r.commandId);
  const threadId = opt(r.threadId);
  const parentThreadId = opt(r.parentThreadId);
  const branchId = opt(r.branchId);
  const taskId = opt(r.taskId);
  const callId = opt(r.callId);
  return {
    v: num(r.v) ?? 0,
    seq: num(r.seq) ?? 0,
    epoch: asString(r.epoch),
    ...(rev !== undefined ? { rev } : {}),
    ...(baseRev !== undefined ? { baseRev } : {}),
    ...(commandId !== undefined ? { commandId } : {}),
    type: asString(r.type),
    ...(threadId !== undefined ? { threadId } : {}),
    ...(parentThreadId !== undefined ? { parentThreadId } : {}),
    ...(branchId !== undefined ? { branchId } : {}),
    ...(taskId !== undefined ? { taskId } : {}),
    ...(callId !== undefined ? { callId } : {}),
    payload: r.payload,
    at: asString(r.at),
  };
}

export function subscribeEvents({ since, onEvent, onResync, onError }: EventStreamOptions): () => void {
  const url = since ? `/api/events?since=${encodeURIComponent(since)}` : "/api/events";
  const src = new EventSource(url);
  src.onmessage = (msg) => {
    try {
      onEvent(toStreamEvent(JSON.parse(msg.data)));
    } catch (err) {
      onError?.(err);
    }
  };
  // resync 是具名事件（event: resync），不会进 onmessage，必须单独监听。
  // 载荷解析失败也当不可续传处理（reason=unknown）：宁可多拉一次快照。
  src.addEventListener("resync", (ev) => {
    const raw = (ev as MessageEvent).data as unknown;
    try {
      const o = asRecord(typeof raw === "string" ? JSON.parse(raw) : raw);
      onResync?.({ cursor: asString(o.cursor), reason: asString(o.reason) || "unknown" });
    } catch (err) {
      onError?.(err);
      onResync?.({ cursor: "", reason: "unknown" });
    }
  });
  src.onerror = (err) => onError?.(err);
  return () => src.close();
}
