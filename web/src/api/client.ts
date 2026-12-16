// API client：严格按新后端契约（R3，无任何历史兼容）。
//
//   GET    /api/health
//   GET    /api/branches -> [{id,title,threadIds,workspaces}]（空库可为空，后端不再自动建 Branch）
//   POST   /api/branches {title?,path?} -> 201 Branch（只建 Branch+落盘，不跑 loop；
//     path 为空=临时 Branch；非空须绝对路径已存在目录否则 400；空标题取 path Base 或“临时 Branch”）
//   GET    /api/branches/{branchId} -> Branch
//   DELETE /api/branches/{branchId} -> 级联删 Branch 下整棵子树（跑中整单 409，不存在 404）
//   POST   /api/branches/{branchId}/threads {title?,providerId?,model?,thinkingEffort?} -> 201 Thread 全量
//     （无 workspaces 入参，工作区后端从 Branch 快照派生，空 Branch兜底 /tmp/tree）
//   GET    /api/threads/{id} -> Thread/SubThread 全量（共用 th_ 序列，先主后子）
//   POST   /api/threads/{id}/prompt {blocks:[{kind,text?/imageId?}]} -> {taskId}（唯一图文入口，按序落盘）
//   POST   /api/threads/{id}/steer {blocks}（跑中转向，与 prompt 同口径）
//   GET    /api/threads/{id}/commands -> [{name,description}]（斜杠命令，只读）
//   GET    /api/threads/{id}/files?q=&limit= -> [{path}]（工作区文件相对路径，@ 补全，只读）
//   POST   /api/threads/{id}/compact {mode?} -> {mode,before,after}（手动压缩，空 mode=snapshot）
//   POST   /api/threads/{id}/interrupt
//   DELETE /api/threads/{id}（Thread 级联删整棵子树，先子后父逐条发 thread.deleted）
//   POST   /api/threads/{id}/archive {archived}
//   GET    /api/threads/{id}/git/diff -> {isGit,branch,hash,unstaged,staged,untracked,truncated}（只读，未暂存+已暂存 diff 原文）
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
//   GET    /api/events  (SSE，事件形如 {type, threadId, parentThreadId?, branchId?, taskId?, callId?, payload, at})
//
// 已删除：POST /api/threads/{id}/subthreads（前端不再手建子，唯一开子入口是 agent 的 spawn 工具），
//   PUT /api/threads/{id}/workspaces（前端不再绑定工作区）。
//
// JSON 键：id/branchId/parentThreadId/kind/title/status/children/messages/summary/verdict/workspaces/providerId/model。
// 无 depth/parentId/goal，无 provider 别名（只认 providerId）。
// 后端未就绪（fetch 失败/非 2xx）时调用方显示离线空态，不编假数据。
// 非 2xx 统一抛出后端 {error} 原文（中文），调用方直接展示 err.message。

import type {
  Block,
  Branch,
  CommandInfo,
  ContextInfo,
  DefaultsInfo,
  GitDiffInfo,
  GitStatusInfo,
  MCPServerInfo,
  Message,
  ProviderInfo,
  ProviderModelsResult,
  ProviderWrite,
  StreamEvent,
  Thread,
  UpdateResult,
  VersionInfo,
  Workspace,
} from "../types";
import { log } from "../log";
import { asRecord, asString, type RawRecord } from "../utils/asRecord";
import { normalizeUsage } from "../utils/usage";

const BASE = "";

// 后端 DTO 是小写键（role/blocks/kind/text/toolId/...），前端类型是大写键
// （Role/Blocks/Kind/Text/...）：fetch 边界统一归一化，展示层只认大写。
// 枚举白名单：后端回脏枚举会静默污染联合类型，故在边界校验。
// 缺失/空静默回退默认；非空非法值去重 warn 一次后回退。
const badEnumWarned = new Set<string>();
function pickEnum<T extends string>(field: string, v: unknown, allow: readonly T[], fallback: T): T {
  if (typeof v !== "string" || v === "") return fallback;
  if ((allow as readonly string[]).includes(v)) return v as T;
  const key = `${field}:${v}`;
  if (!badEnumWarned.has(key)) {
    badEnumWarned.add(key);
    log.warn("api.enum_fallback", `非法枚举已回退 ${key} -> ${fallback}`);
  }
  return fallback;
}
// fetch 边界的未类型化 JSON 一律先收成 Record<string, unknown>（utils/asRecord 唯一入口），
// 字段读取靠 typeof 窄化（asString/coerce），禁止 any 透传到展示层类型。
function toBlock(raw: unknown): Block {
  const r = asRecord(raw);
  const kind = pickEnum("block.kind", r.kind, ["text", "reasoning", "reasoning_summary", "toolcall", "toolresult", "dispatch", "done", "image", "compact"] as const, "text");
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
  // 压缩块元数据归一：后端 blockDTO.compact 下发（小写键），缺失按未知处理。
  const rc = asRecord(r.compact);
  const numOrUndef = (v: unknown): number | undefined =>
    typeof v === "number" && Number.isFinite(v) ? v : undefined;
  const strOrUndef = (v: unknown): string | undefined =>
    typeof v === "string" && v !== "" ? v : undefined;
  const compact =
    kind === "compact"
      ? {
          mode: pickEnum("block.compact.mode", rc.mode, ["auto", "soft", "snapshot"] as const, "auto"),
          ...(numOrUndef(rc.before) !== undefined ? { before: numOrUndef(rc.before) as number } : {}),
          ...(numOrUndef(rc.after) !== undefined ? { after: numOrUndef(rc.after) as number } : {}),
          ...(strOrUndef(rc.at) !== undefined ? { at: strOrUndef(rc.at) as string } : {}),
          ...(strOrUndef(rc.snapshotPath) !== undefined
            ? { snapshotPath: strOrUndef(rc.snapshotPath) as string }
            : {}),
        }
      : undefined;
  return {
    Kind: kind,
    Text: asString(r.text),
    ToolID: asString(r.toolId),
    Name: asString(r.name),
    Args: asString(r.args),
    IsErr: !!r.isErr,
    ...(imageId !== undefined ? { ImageID: imageId } : {}),
    ...(imageUrl !== undefined ? { ImageURL: imageUrl } : {}),
    ...(compact !== undefined ? { Compact: compact } : {}),
  };
}

function toMessage(raw: unknown): Message {
  const r = asRecord(raw);
  const at = typeof r.at === "string" && r.at !== "" ? r.at : typeof r.At === "string" && r.At !== "" ? r.At : undefined;
  return {
    Role: pickEnum("message.role", r.role, ["user", "assistant", "tool"] as const, "user"),
    Blocks: Array.isArray(r.blocks) ? r.blocks.map(toBlock) : [],
    ...(at !== undefined ? { At: at } : {}),
  };
}

function toWorkspace(raw: unknown): Workspace {
  const r = asRecord(raw);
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

// Branch DTO：{id,title,threadIds,workspaces}（workspaces 只 0 或 1 个，空=临时 Branch）。
function toBranch(raw: unknown): Branch {
  const r = asRecord(raw);
  const ids = Array.isArray(r.threadIds) ? r.threadIds : [];
  return {
    id: asString(r.id),
    title: asString(r.title),
    threadIds: ids.filter((x: unknown): x is string => typeof x === "string"),
    workspaces: Array.isArray(r.workspaces) ? r.workspaces.map(toWorkspace) : [],
  };
}

// Thread 全量 DTO：Thread 与 SubThread 同形（后者多 parentThreadId、children 恒空）。
function toThread(raw: unknown): Thread {
  const r = asRecord(raw);
  const kids = Array.isArray(r.children) ? r.children : [];
  const u = r.usage ?? r.Usage ?? null;
  const n = u != null ? normalizeUsage(u) : undefined;
  const usage =
    n != null
      ? { inputTokens: n.input, outputTokens: n.output, cachedTokens: n.cached, ...(n.tps != null ? { lastTps: n.tps } : {}) }
      : undefined;
  // 全 0/全空也保留对象与否由调用方 normalize 决定；此处原样透传，空即 undefined。
  const hasUsage =
    usage != null &&
    (usage.inputTokens != null || usage.outputTokens != null || usage.cachedTokens != null || usage.lastTps != null);
  // 草稿：后端全量直透 TipTap Doc 对象（旧串形兼容 parse 一次）；非对象一律按无处理。
  let draft: Record<string, unknown> | undefined;
  const rawDraft: unknown = (r as RawRecord).draft ?? (r as RawRecord).Draft;
  if (typeof rawDraft === "string" && rawDraft.trim() !== "") {
    try {
      const parsed: unknown = JSON.parse(rawDraft);
      if (typeof parsed === "object" && parsed !== null) draft = parsed as Record<string, unknown>;
    } catch (e) {
      log.warn("api.draft_parse_failed", "旧串形草稿解析失败，按无草稿处理", e);
      // 脏草稿按无处理，不污染输入
    }
  } else if (typeof rawDraft === "object" && rawDraft !== null) {
    draft = rawDraft as Record<string, unknown>;
  }
  return {
    id: asString(r.id),
    branchId: asString(r.branchId),
    ...(typeof r.parentThreadId === "string" && r.parentThreadId !== ""
      ? { parentThreadId: r.parentThreadId }
      : {}),
    kind: pickEnum("thread.kind", r.kind, ["worker", "scout", "reviewer"] as const, "worker"),
    title: asString(r.title),
    status: pickEnum("thread.status", r.status, ["pending", "running", "awaiting_approval", "succeeded", "failed", "cancelled", "interrupted", "archived"] as const, "pending"),
    children: kids.filter((x: unknown): x is string => typeof x === "string"),
    // 摘要接口无 messages：缺失即摘要态，不兜底 []（[] 只表示全量拉回的空 Thread）。
    ...(Array.isArray(r.messages) ? { messages: r.messages.map(toMessage) } : {}),
    ...(typeof r.messageCount === "number" && Number.isFinite(r.messageCount)
      ? { messageCount: r.messageCount }
      : {}),
    summary: typeof r.summary === "string" ? r.summary : "",
    ...(typeof r.verdict === "string" && r.verdict !== "" ? { verdict: r.verdict } : {}),
    workspaces: Array.isArray(r.workspaces) ? r.workspaces.map(toWorkspace) : [],
    ...(typeof r.providerId === "string" && r.providerId !== "" ? { providerId: r.providerId } : {}),
    ...(typeof r.model === "string" && r.model !== "" ? { model: r.model } : {}),
    thinkingEffort: typeof r.thinkingEffort === "string" ? r.thinkingEffort : "",
    ...(hasUsage ? { usage } : {}),
    ...(draft !== undefined ? { draft } : {}),
  };
}

// 后端错误体一律 {error} 中文；网络层异常走 fetch 原错。
function toErrorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err ?? "请求失败");
}

// HTTP 错误：message 保持后端 {error} 原文（UI 直展），另挂 status 供调用方判型（如 404 删本地）。
export class ApiError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  return reqInner<T>(path, init, undefined);
}

// 带超时的请求（在线更新下载替换耗时，fetch 超时 5 分钟；超时抛中文错）。
async function reqTimeout<T>(path: string, init: RequestInit | undefined, ms: number): Promise<T> {
  const ctl = new AbortController();
  const timer = window.setTimeout(() => ctl.abort(), ms);
  try {
    return await reqInner<T>(path, init, ctl.signal);
  } catch (e) {
    if (ctl.signal.aborted) { log.warn("api.timeout", (init?.method ?? "GET") + " " + path + " 请求超时", e); throw new Error(`${init?.method ?? "GET"} ${path} 请求超时`); }
    throw e;
  } finally {
    window.clearTimeout(timer);
  }
}

async function reqInner<T>(path: string, init: RequestInit | undefined, signal: AbortSignal | undefined): Promise<T> {
  let res: Response;
  try {
    res = await fetch(`${BASE}${path}`, {
      headers: { "Content-Type": "application/json" },
      ...init,
      ...(signal ? { signal } : {}),
    });
  } catch (e) {
    // 取消是调用方的正常流程（@ 补全连打取消上一个请求 / reqTimeout 超时自取消）：
    // 不是后端不可达，不记 error 日志，但仍抛错让调用方按 signal.aborted 判型丢弃。
    if (signal?.aborted === true || init?.signal?.aborted === true) {
      throw new Error(`请求已取消：${path}`);
    }
    log.error("api.unreachable", `${init?.method ?? "GET"} ${path} 后端不可达`, e);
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
    } catch (e) {
      log.debug("api.error_body_parse_failed", "错误体非 JSON，回退状态码原文 path=" + path, e);
      // 非 JSON 错误体：回退状态码原文
      try {
        const text = await res.text();
        if (text.trim() !== "") msg = text.trim().slice(0, 300);
      } catch (e) {
        log.debug("api.error_body_read_failed", "错误体读取失败 path=" + path, e);
        // 忽略
      }
    }
    log.warn("api.http_error", `${init?.method ?? "GET"} ${path} -> ${res.status}: ${msg}`);
    throw new ApiError(msg, res.status);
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
  return req<unknown[]>("/api/branches").then((list) => list.map(toBranch));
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

// 取 Thread 或 SubThread 全量（共用 th_ 序列，先主后子）。
export function getThread(id: string): Promise<Thread> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}`).then(toThread);
}

// Branch 下摘要列表：主+子摘要（含 messageCount，无 messages/children/summary/draft），前端长期持有形态。
export function listBranchThreads(branchId: string): Promise<Thread[]> {
  return req<unknown[]>(`/api/branches/${encodeURIComponent(branchId)}/threads`).then((list) =>
    list.map(toThread),
  );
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

// 底栏上下文容量：GET /api/threads/{id}/context。后端全小写键（used/limit/limitSource/...），
// 旧大写首字母键回退；数字只收有限数，缺失/非法按省略（展示层据 undefined 判未知，不编数）。
function toContextInfo(raw: unknown): ContextInfo {
  const r = asRecord(raw);
  const asNum = (v: unknown): number | undefined =>
    typeof v === "number" && Number.isFinite(v) ? v : undefined;
  // 小写键优先，旧首字母大写键回退；不把非法/缺失值编成 0。
  const pickNum = (lower: string, upper: string): number | undefined => asNum(r[lower]) ?? asNum(r[upper]);
  const used = pickNum("used", "Used");
  const limit = pickNum("limit", "Limit");
  const threshold = pickNum("threshold", "Threshold");
  const messages = pickNum("messages", "Messages");
  const limitSource = pickEnum(
    "context.limitSource",
    r.limitSource ?? r.LimitSource ?? r.limit_source,
    ["profile", "default", "unknown"] as const,
    "unknown",
  );
  const model = asString(r.model) || asString(r.Model);
  const providerId = asString(r.providerId) || asString(r.ProviderId);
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

// 工作区改动：GET /api/threads/{id}/git/diff（只读，workdir 服务端取，不信任前端 path）。
// diff 原文原样透传（后端已按行截断并给 truncated），非 git 仓回 {isGit:false}。
function toGitDiff(raw: unknown): GitDiffInfo {
  const r = asRecord(raw);
  return {
    isGit: !!r.isGit,
    ...(asString(r.branch) !== "" ? { branch: asString(r.branch) } : {}),
    ...(asString(r.hash) !== "" ? { hash: asString(r.hash) } : {}),
    unstaged: asString(r.unstaged),
    staged: asString(r.staged),
    untracked: Array.isArray(r.untracked)
      ? r.untracked.filter((x): x is string => typeof x === "string")
      : [],
    truncated: !!r.truncated,
  };
}

export function getGitDiff(id: string): Promise<GitDiffInfo> {
  return req<unknown>(`/api/threads/${encodeURIComponent(id)}/git/diff`).then(toGitDiff);
}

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

// 跑中转向：POST /api/threads/{id}/steer {blocks}（与 prompt 同口径）。
// 空闲行为同 prompt；跑中 cancel 旧 loop 起新 turn（200 新 taskId）。
// 失败抛后端 {error} 原文，调用方展示 err.message。
export function steerThread(id: string, blocks: PromptBlock[]): Promise<{ taskId: string }> {
  return req<{ taskId: string }>(`/api/threads/${encodeURIComponent(id)}/steer`, {
    method: "POST",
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

export function compactThread(id: string, mode?: string): Promise<CompactResult> {
  const body: Record<string, unknown> = {};
  if (mode) body.mode = mode;
  return req<CompactResult>(`/api/threads/${encodeURIComponent(id)}/compact`, {
    method: "POST",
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

export function archiveThread(id: string, archived: boolean): Promise<void> {
  return req<void>(`/api/threads/${encodeURIComponent(id)}/archive`, {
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

export function getDefaults(): Promise<DefaultsInfo> {
  return req<DefaultsInfo>("/api/config/defaults");
}

export function setDefaults(input: DefaultsInfo): Promise<DefaultsInfo> {
  return req<DefaultsInfo>("/api/config/defaults", {
    method: "PUT",
    body: JSON.stringify(input),
  });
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
