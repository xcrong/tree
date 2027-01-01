// 后端 DTO 是小写键（role/blocks/kind/text/toolId/...），前端类型是大写键
// （Role/Blocks/Kind/Text/...）：fetch 边界统一归一化，展示层只认大写。
// 未类型化 JSON 一律先收成 Record<string, unknown>（utils/asRecord 唯一入口），
// 字段读取靠 typeof 窄化，禁止 any 透传到展示层类型。
// BlockKind 白名单唯一真源（含 compact_progress）：fetch 边界（toBlock）与 SSE 增量解析共用，
// 未知/脏 kind 一律归 text（不把脏枚举透传成未知渲染分支）。

import type {
  BgJob,
  Block,
  BlockKind,
  Branch,
  BtwRecord,
  BtwStatus,
  BtwTurn,
  CommandInfo,
  CommentInfo,
  CommentStatus,
  ContextInfo,
  DefaultsInfo,
  GitStatusInfo,
  KindDefault,
  Message,
  PendingAsk,
  QuoteAnchor,
  QuoteInfo,
  StreamEvent,
  Thread,
  ThreadKind,
  WakeQueueItem,
  Workspace,
} from "../types";
import { log } from "../log";
import { asRecord, asString, pickEnum } from "../utils/asRecord";
import { usageFromRaw } from "../utils/usage";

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

export function toQuoteAnchor(raw: unknown): QuoteAnchor {
  const rqa = asRecord(raw);
  const strOrUndef = (v: unknown): string | undefined =>
    typeof v === "string" && v !== "" ? v : undefined;
  return {
    ...(strOrUndef(rqa.seg) !== undefined ? { seg: strOrUndef(rqa.seg) as string } : {}),
    ...(strOrUndef(rqa.block) !== undefined ? { block: strOrUndef(rqa.block) as string } : {}),
    ...(strOrUndef(rqa.lead) !== undefined ? { lead: strOrUndef(rqa.lead) as string } : {}),
    ...(strOrUndef(rqa.tail) !== undefined ? { tail: strOrUndef(rqa.tail) as string } : {}),
    ...(strOrUndef(rqa.prefix) !== undefined ? { prefix: strOrUndef(rqa.prefix) as string } : {}),
    ...(strOrUndef(rqa.suffix) !== undefined ? { suffix: strOrUndef(rqa.suffix) as string } : {}),
  };
}

// 评论 DTO 归一：小驼峰键，status 白名单回退 open；id 缺失按脏项丢弃。
export function toComment(raw: unknown): CommentInfo | null {
  const r = asRecord(raw);
  const id = asString(r.id);
  if (!id) return null;
  return {
    id,
    threadId: asString(r.threadId),
    anchor: toQuoteAnchor(r.anchor),
    excerpt: asString(r.excerpt),
    body: asString(r.body),
    status: pickEnum("comment.status", r.status, ["open", "resolved"] as const, "open") as CommentStatus,
    createdAt: asString(r.createdAt),
    updatedAt: asString(r.updatedAt),
  };
}

// /btw 侧问边界归一（与 toComment 同风格）：id 缺失/状态非白名单即丢弃（返回 null）。
export const BTW_STATUSES = ["running", "complete", "cancelled", "error", "interrupted"] as const satisfies readonly BtwStatus[];

function toBtwTurn(raw: unknown): BtwTurn | null {
  const r = asRecord(raw);
  const status = BTW_STATUSES.find((s) => s === r.status);
  if (!status) return null;
  const err = asString(r.error);
  return {
    question: asString(r.question),
    answer: asString(r.answer),
    status,
    createdAt: asString(r.createdAt),
    updatedAt: asString(r.updatedAt),
    ...(err !== "" ? { error: err } : {}),
  };
}

export function toBtwRecord(raw: unknown): BtwRecord | null {
  const r = asRecord(raw);
  const id = asString(r.id);
  if (id === "") return null;
  const turnsRaw = Array.isArray(r.turns) ? r.turns : [];
  const turns: BtwTurn[] = [];
  for (const item of turnsRaw) {
    const turn = toBtwTurn(item);
    if (turn) turns.push(turn);
  }
  return { id, threadId: asString(r.threadId), turns };
}

// thread.btw_delta 载荷归一：recordId/turnIndex/text 均必填，缺失或非法回 null（丢弃该增量）。
// kind 空=正文增量（进 answer），“reasoning”=思考增量（只展示），“tool”=工具行走马灯；未识别值回退空串。
export function toBtwDelta(
  raw: unknown,
): { recordId: string; turnIndex: number; text: string; kind: "" | "reasoning" | "tool" } | null {
  const r = asRecord(raw);
  const recordId = asString(r.recordId);
  const turnIndex = typeof r.turnIndex === "number" && Number.isInteger(r.turnIndex) && r.turnIndex >= 0 ? r.turnIndex : -1;
  const text = asString(r.text);
  if (recordId === "" || turnIndex < 0 || text === "") return null;
  const rawKind = asString(r.kind);
  const kind = rawKind === "reasoning" || rawKind === "tool" ? rawKind : "";
  return { recordId, turnIndex, text, kind };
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
  const anchor: QuoteAnchor = toQuoteAnchor(rq.anchor);
  const commentId = strOrUndef(rq.commentId);
  const quote: QuoteInfo | undefined =
    kind === "text" && strOrUndef(rq.text) !== undefined && strOrUndef(rq.comment) !== undefined
      ? {
          text: strOrUndef(rq.text) as string,
          comment: strOrUndef(rq.comment) as string,
          ...(commentId !== undefined ? { commentId } : {}),
          anchor,
        }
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

// Branch DTO：{id,title,archived,threadIds,activeThreadCount,workspaces}（workspaces 只 0 或 1 个，空=临时 Branch）。
// archived 缺失/false=活跃；activeThreadCount 是后端按真实状态统计的未归档顶层 Thread 数；旧后端缺该字段时回退 threadIds.length。
export function toBranch(raw: unknown): Branch {
  const r = asRecord(raw);
  const ids = Array.isArray(r.threadIds) ? r.threadIds : [];
  const threadIds = ids.filter((x: unknown): x is string => typeof x === "string");
  const activeCount = r.activeThreadCount;
  return {
    id: asString(r.id),
    title: asString(r.title),
    archived: r.archived === true,
    threadIds,
    activeThreadCount: typeof activeCount === "number" && Number.isInteger(activeCount) && activeCount >= 0
      ? activeCount
      : threadIds.length,
    workspaces: Array.isArray(r.workspaces) ? r.workspaces.map(toWorkspace) : [],
  };
}

// 在途明细归一：逐项容错，脏项丢弃；字符串/枚举/可选数字缺省一律省略，不补默认值。
const BG_JOB_STATUSES = ["running", "completed", "failed", "timeout", "killed", "lost"] as const;
const WAKE_SOURCES = ["subthread", "exec", "user", "calendar", "thread_failed", "thread_succeeded", "thread_needs_user"] as const;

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

// 工种白名单唯一真源（toThread 严格校验与 toDefaultsInfo 键过滤共用）。
// super 是单例总管 Thread（GET /api/super 摘要与全量同形），不在白名单会被整条丢弃，入口永不出现。
const THREAD_KINDS: readonly ThreadKind[] = ["worker", "explorer", "reviewer", "super"];

// 轮末小结归一：只收非负整数下标键 + 非空字符串值；全空则省略（空卡片不渲染）。
function toRecaps(raw: unknown): Record<string, string> | undefined {
  const r = asRecord(raw);
  const out: Record<string, string> = {};
  for (const [key, val] of Object.entries(r)) {
    if (!/^(0|[1-9]\d*)$/.test(key)) continue;
    if (typeof val !== "string" || val.trim() === "") continue;
    out[key] = val;
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

// Thread 全量 DTO：Thread 与 SubThread 同形（后者多 parentThreadId、children 恒空）。
// kind 不兜底：白名单外（如旧盘 scout）丢弃该线程并打 error，脏数据不静默伪装成 worker。
export function toThread(raw: unknown): Thread | null {
  const r = asRecord(raw);
  const kindRaw = r.kind;
  if (typeof kindRaw !== "string" || !(THREAD_KINDS as readonly string[]).includes(kindRaw)) {
    log.error(
      "api.thread_dropped",
      `非法 thread.kind，丢弃该线程 id=${asString(r.id)} kind=${String(kindRaw)}`,
    );
    return null;
  }
  const kids = Array.isArray(r.children) ? r.children : [];
  // usage 归一/构造走 utils/usage 唯一入口（空/全未知省略，不编 0）。
  const usage = usageFromRaw(r.usage);
  // 草稿：后端全量直透 TipTap Doc 对象（DTO draft 字段）；非对象一律按无处理。
  const rawDraft: unknown = r.draft;
  const draft =
    typeof rawDraft === "object" && rawDraft !== null ? (rawDraft as Record<string, unknown>) : undefined;
  const recaps = toRecaps(r.recaps);
  const pendingAsk = toPendingAsk(r.pendingAsk);
  return {
    id: asString(r.id),
    branchId: asString(r.branchId),
    ...(typeof r.parentThreadId === "string" && r.parentThreadId !== ""
      ? { parentThreadId: r.parentThreadId }
      : {}),
    kind: kindRaw as ThreadKind,
    title: asString(r.title),
    status: pickEnum("thread.status", r.status, ["pending", "running", "succeeded", "failed", "cancelled", "interrupted", "paused", "suspended", "archived"] as const, "pending"),
    children: kids.filter((x: unknown): x is string => typeof x === "string"),
    // 摘要接口无 messages：缺失即摘要态，不兜底 []（[] 只表示全量拉回的空 Thread）。
    ...(Array.isArray(r.messages) ? { messages: r.messages.map(toMessage) } : {}),
    ...(typeof r.messagesFrom === "number" && Number.isFinite(r.messagesFrom) && r.messagesFrom > 0
      ? { messagesFrom: Math.floor(r.messagesFrom) }
      : {}),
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
    ...(typeof r.pendingSteerCount === "number" && Number.isFinite(r.pendingSteerCount) && r.pendingSteerCount >= 0
      ? { pendingSteerCount: r.pendingSteerCount }
      : {}),
    ...(Array.isArray(r.wakeQueue)
      ? { wakeQueue: r.wakeQueue.map(toWakeQueueItem).filter((x): x is WakeQueueItem => x !== null) }
      : {}),
    ...(Array.isArray(r.bgJobs)
      ? { bgJobs: r.bgJobs.map(toBgJob).filter((x): x is BgJob => x !== null) }
      : {}),
    ...(Array.isArray(r.pendingSteer)
      ? { pendingSteer: r.pendingSteer.map(toMessage) }
      : {}),
    // 未读终态结果只在后端显式 true 时写入（绝不编 false，避免覆盖本地已有真值）；
    // doneAt 仅收非空字符串。
    ...(r.unread === true ? { unread: true } : {}),
    ...(typeof r.doneAt === "string" && r.doneAt !== "" ? { doneAt: r.doneAt } : {}),
    ...(recaps !== undefined ? { recaps } : {}),
    // ask_user 待答：needsUser 只认显式 true（同 unread 口径，绝不编 false 覆盖本地真值）；
    // pendingAsk 明细仅全量快照有，摘要缺失即省略（驻留合并时由 mergeResidentSummary 按 needsUser 决定去留）。
    ...(r.needsUser === true ? { needsUser: true } : {}),
    ...(pendingAsk !== undefined ? { pendingAsk } : {}),
  };
}

// ask_user 待答问题归一（快照 DTO pendingAsk 与 thread.ask_changed 载荷同形态，一份归一两处用）：
// id/toolCallId/question 非空串、options 为 2–4 个带非空 label 的对象才认；脏数据整条按无处理，
// 不把半截问题渲染成可点卡片（后端校验本就保证形态，这里只防线上传输损坏）。
export function toPendingAsk(raw: unknown): PendingAsk | undefined {
  if (typeof raw !== "object" || raw === null) return undefined;
  const r = asRecord(raw);
  const id = asString(r.id);
  const toolCallId = asString(r.toolCallId);
  const question = asString(r.question);
  if (!id || !toolCallId || !question) return undefined;
  if (!Array.isArray(r.options) || r.options.length < 2 || r.options.length > 4) return undefined;
  const options: PendingAsk["options"] = [];
  for (const o of r.options) {
    const or = asRecord(o);
    const label = asString(or.label);
    if (!label) return undefined;
    const description = asString(or.description);
    options.push({ label, ...(description ? { description } : {}) });
  }
  const createdAt = asString(r.createdAt);
  return {
    id,
    toolCallId,
    question,
    options,
    ...(r.allowFreeText === true ? { allowFreeText: true } : {}),
    ...(createdAt ? { createdAt } : {}),
  };
}

export function eventCursorOf(headers: Headers): string {
  const raw = (headers.get("X-Event-Cursor") ?? "").trim();
  if (raw === "") {
    log.warn("api.event_cursor_missing", "快照响应缺少 X-Event-Cursor 头，本次快照不可作为事件续传起点");
  }
  return raw;
}

// 底栏 git 一眼状态：GET /api/threads/{id}/git（workdir 服务端从 Thread 取，不信任前端 path）。
// 非 git 仓回 {isGit:false}（200，前端隐藏该段）；thread 不存在抛 404 原文。
export function toGitStatus(raw: unknown): GitStatusInfo {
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

// 底栏上下文容量：GET /api/threads/{id}/context。后端全小写键（used/limit/limitSource/...）；
// 数字只收有限数、字符串只收非空串，缺失/非法按省略（展示层据 undefined 判未知，不编数）。
export function toContextInfo(raw: unknown): ContextInfo {
  const r = asRecord(raw);
  const asNum = (v: unknown): number | undefined =>
    typeof v === "number" && Number.isFinite(v) ? v : undefined;
  const asStr = (v: unknown): string | undefined =>
    typeof v === "string" && v !== "" ? v : undefined;
  const used = asNum(r.used);
  const limit = asNum(r.limit);
  const threshold = asNum(r.threshold);
  const messages = asNum(r.messages);
  const model = asStr(r.model);
  const providerId = asStr(r.providerId);
  const limitSource = pickEnum(
    "context.limitSource",
    r.limitSource,
    ["profile", "default", "unknown"] as const,
    "unknown",
  );
  return {
    ...(used !== undefined ? { used } : {}),
    ...(limit !== undefined ? { limit } : {}),
    limitSource,
    ...(threshold !== undefined ? { threshold } : {}),
    ...(messages !== undefined ? { messages } : {}),
    ...(model !== undefined ? { model } : {}),
    ...(providerId !== undefined ? { providerId } : {}),
  };
}

// 推拉结果：POST /api/threads/{id}/git/pull|push 回包（ok/message/git，git 缺失时省略）。
export interface GitActionResult {
  ok: boolean;
  message: string;
  git?: GitStatusInfo;
}

// 推拉回包归一：message 原样透传，git 有才走 toGitStatus（缺失省略）；失败由 req 抛后端 {error} 原文。
export function toGitActionResult(raw: unknown): GitActionResult {
  const r = asRecord(raw);
  const gitRaw = r.git;
  const hasGit = typeof gitRaw === "object" && gitRaw !== null;
  return {
    ok: !!r.ok,
    message: asString(r.message),
    ...(hasGit ? { git: toGitStatus(gitRaw) } : {}),
  };
}

// DefaultsInfo 边界归一（与 toThread 同风格）：master/kinds 的 provider/model/thinkingEffort
// 缺失或空串省略（空=未设/跟随父级），展示层不必到处空串兜底。

export function toDefaultsInfo(raw: unknown): DefaultsInfo {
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
  const mr = asRecord(r.master);
  const mProvider = asString(mr.provider);
  const mModel = asString(mr.model);
  const mEffort = asString(mr.thinkingEffort);
  const master: KindDefault | undefined =
    mProvider === "" && mModel === "" && mEffort === ""
      ? undefined
      : {
          ...(mProvider !== "" ? { provider: mProvider } : {}),
          ...(mModel !== "" ? { model: mModel } : {}),
          ...(mEffort !== "" ? { thinkingEffort: mEffort } : {}),
        };
  const model = asString(r.model);
  const validEfforts = Array.isArray(r.validEfforts)
    ? r.validEfforts.filter((v): v is string => typeof v === "string")
    : undefined;
  return {
    provider: asString(r.provider),
    ...(model !== "" ? { model } : {}),
    ...(master ? { master } : {}),
    llmJudgeContinue: r.llmJudgeContinue === true,
    autoThinkingEffort: r.autoThinkingEffort === true,
    retryEnabled: r.retryEnabled !== false,
    ...(Object.keys(kinds).length > 0 ? { kinds } : {}),
    ...(validEfforts && validEfforts.length > 0 ? { validEfforts } : {}),
  };
}

// SSE 事件信封边界归一（与 toThread 同风格）：threadId 等可选字段缺失/空串省略
// （branch.deleted 无 threadId）；rev/baseRev 只有持久事件才带，缺失保持 undefined
// （不能归 0——0 会被 rev 守卫误判成已应用）；payload 形状随 type 原样透传，由 useLiveFeed 解析。
export function toStreamEvent(raw: unknown): StreamEvent {
  const r = asRecord(raw);
  const num = (v: unknown): number | undefined =>
    typeof v === "number" && Number.isFinite(v) ? v : undefined;
  const opt = (v: unknown): string | undefined =>
    typeof v === "string" && v !== "" ? v : undefined;
  const rev = num(r.rev);
  const baseRev = num(r.baseRev);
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

// 斜杠命令逐项归一：name 缺失按脏项丢弃，description 仅供补全展示。
export function toCommandInfo(raw: unknown): CommandInfo | null {
  const r = asRecord(raw);
  const name = asString(r.name);
  if (name === "") return null;
  const desc = asString(r.description);
  return desc !== "" ? { name, description: desc } : { name };
}

// 工作区文件索引逐项归一：只收非空 path。
export function toWorkspaceFilePaths(raw: unknown): string[] {
  return (Array.isArray(raw) ? raw : [])
    .map((item) => asString(asRecord(item).path))
    .filter((p) => p !== "");
}

export interface Health {
  ok: boolean;
  version?: string;
  webBuild?: string;
}

// 快照回包：数据 + 该快照的事件游标（X-Event-Cursor 头，形如 <epoch>-<seq>）。
// 后端保证「读状态前先取游标」，所以该游标总能安全地当作 SSE 的 since 起点。
// 该头是契约必给项：缺失/空串记 warn 并按不可续传处理（cursor 为 ""），不静默当正常路径。
// 只有启动链需要游标（先用游标定下标再订阅），其余调用方拿纯数据即可。
export interface Snapshot<T> {
  data: T;
  cursor: string;
}

// 手动压缩：POST /api/threads/{id}/compact {mode?}，空 mode=后端默认 local。
// 成功回 {mode,before,after}（mode 为后端规范化后的 local|soft，before/after 为消息条数）；
// 失败抛后端 {error} 原文（跑中/归档/无需压缩等），调用方展示 err.message。
export interface CompactResult {
  mode: string;
  before: number;
  after: number;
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

// 原生目录选择（后端在宿主机显示器上弹系统框）：
// POST /api/fs/pick -> {path: string|null, cancelled}，取消为 {path:null,cancelled:true}。
// 501 表示当前环境不支持（无桌面/缺工具），调用方回落目录树；其余失败抛后端 {error} 原文。
export interface FsPickResult {
  path: string | null;
  cancelled: boolean;
}
