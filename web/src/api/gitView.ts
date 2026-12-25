// Git 视图（crossh 风格 6 页）接口：/api/threads/{id}/git/* 的读写归一。
// 单独成文件是为守住「单文件 <1000 行」；调用方仍从 api/client 导入（client 里 re-export）。
import type {
  GitBranch,
  GitChange,
  GitChangesResult,
  GitCommitDetail,
  GitCommitFile,
  GitCommitSummary,
  GitDiffLine,
  GitFileDiff,
  GitHistory,
  GitImageSide,
  GitRef,
  GitRemote,
  GitStash,
  GitWorktree,
} from "../types";
import { log } from "../log";
import { asRecord, asString, pickEnum } from "../utils/asRecord";
import { req } from "./http";

// ===== Git 视图（crossh 风格 6 页）：/api/threads/{id}/git/* =====
// workdir 一律由服务端按 Thread 取，前端只传相对路径/分支名等参数。
// 写操作失败统一由 req 抛后端 {error} 中文原文，调用方直接展示。
function gitBase(id: string): string {
  return `/api/threads/${encodeURIComponent(id)}/git`;
}

// 写操作只认回包 ok；失败由 req 抛后端 {error} 原文。
async function postJSON(path: string, body: unknown): Promise<void> {
  await req<unknown>(path, { method: "POST", body: JSON.stringify(body) });
}

// 已警告过的 key：8s 轮询下同一处缺失会一直复现，只记一次不刷屏。
const warnedListKeys = new Set<string>();

// 列表回包统一形如 { <key>: [...] }：非数组按空列表处理（后端未就绪时不留半截假数据）；
// 但 key 缺失/不是数组说明前后端约定漂移了，静默成空列表会看着像「后端就是没数据」，
// 故留一条日志（每 key 一次）。
function listOf(raw: unknown, key: string): unknown[] {
  const v = asRecord(raw)[key];
  if (Array.isArray(v)) return v;
  if (!warnedListKeys.has(key)) {
    warnedListKeys.add(key);
    log.warn("git_view.list_payload_missing", `Git 列表回包字段缺失或不是数组 key=${key}`, v);
  }
  return [];
}

// 可选字符串/数字：空串与脏值一律省略，避免 undefined 到处透传到展示层。
function optStr(v: unknown): string | undefined {
  return typeof v === "string" && v !== "" ? v : undefined;
}

function optNum(v: unknown): number | undefined {
  return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

function numOr0(v: unknown): number {
  return optNum(v) ?? 0;
}

function strList(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : [];
}

// 变更状态白名单：脏值回退 "M"，否则列表按字形渲染会漏项。
const CHANGE_STATUSES = ["M", "A", "D", "R", "!", "?"] as const;

function toGitChange(raw: unknown): GitChange {
  const r = asRecord(raw);
  const oldPath = optStr(r.oldPath);
  return {
    path: asString(r.path),
    ...(oldPath !== undefined ? { oldPath } : {}),
    status: pickEnum("git.change.status", r.status, CHANGE_STATUSES, "M"),
    staged: !!r.staged,
    insertions: numOr0(r.insertions),
    deletions: numOr0(r.deletions),
  };
}

function toGitChanges(raw: unknown): GitChangesResult {
  const r = asRecord(raw);
  const branch = optStr(r.branch);
  const hash = optStr(r.hash);
  const ahead = optNum(r.ahead);
  const behind = optNum(r.behind);
  const insertions = optNum(r.insertions);
  const deletions = optNum(r.deletions);
  return {
    isGit: !!r.isGit,
    ...(branch !== undefined ? { branch } : {}),
    ...(hash !== undefined ? { hash } : {}),
    ...(ahead !== undefined ? { ahead } : {}),
    ...(behind !== undefined ? { behind } : {}),
    ...(insertions !== undefined ? { insertions } : {}),
    ...(deletions !== undefined ? { deletions } : {}),
    changes: Array.isArray(r.changes) ? r.changes.map(toGitChange) : [],
    ...(r.truncated === true ? { truncated: true } : {}),
  };
}

export function getGitChanges(id: string): Promise<GitChangesResult> {
  return req<unknown>(`${gitBase(id)}/changes`).then(toGitChanges);
}

const DIFF_LINE_KINDS = ["hunk", "ctx", "add", "del"] as const;

function toGitDiffLine(raw: unknown): GitDiffLine {
  const r = asRecord(raw);
  const hunkIndex = optNum(r.hunkIndex);
  const oldLn = optNum(r.oldLn);
  const newLn = optNum(r.newLn);
  return {
    kind: pickEnum("git.diff.kind", r.kind, DIFF_LINE_KINDS, "ctx"),
    ...(hunkIndex !== undefined ? { hunkIndex } : {}),
    ...(oldLn !== undefined ? { oldLn } : {}),
    ...(newLn !== undefined ? { newLn } : {}),
    text: asString(r.text),
  };
}

// 图片差异侧元数据：只有可展示的图片侧才出现，mime 必须是 image/*。
function toGitImageSide(raw: unknown): GitImageSide | undefined {
  const r = asRecord(raw);
  const mime = optStr(r.mime);
  if (mime === undefined || !mime.startsWith("image/")) return undefined;
  const version = optStr(r.version);
  return {
    mime,
    size: Math.max(0, numOr0(r.size)),
    ...(version !== undefined ? { version } : {}),
  };
}

function toGitImageDiff(raw: unknown): GitFileDiff["image"] {
  const r = asRecord(raw);
  const old = toGitImageSide(r.old);
  const newSide = toGitImageSide(r.new);
  if (!old && !newSide) return undefined;
  return {
    ...(old !== undefined ? { old } : {}),
    ...(newSide !== undefined ? { new: newSide } : {}),
  };
}

// 文件差异：binary/tooLarge 为真时 lines 可为空，展示层据此换提示文案；
// image 存在时展示两侧图片预览。
function toGitFileDiff(raw: unknown): GitFileDiff {
  const r = asRecord(raw);
  const image = toGitImageDiff(r.image);
  return {
    ...(r.binary === true ? { binary: true } : {}),
    ...(r.tooLarge === true ? { tooLarge: true } : {}),
    ...(image !== undefined ? { image } : {}),
    lines: Array.isArray(r.lines) ? r.lines.map(toGitDiffLine) : [],
  };
}

export function getGitFileDiff(id: string, path: string, staged: boolean, oldPath?: string): Promise<GitFileDiff> {
  const q = `path=${encodeURIComponent(path)}&staged=${staged ? 1 : 0}${oldPath ? `&oldPath=${encodeURIComponent(oldPath)}` : ""}`;
  return req<unknown>(`${gitBase(id)}/file-diff?${q}`).then(toGitFileDiff);
}

// 只给已存在的差异侧拼 URL；其余情况由 DiffBody 决定展示哪几块。
// version 进 v 参数：内容变化换 URL，浏览器才会重拉图（同 src 不会重发请求）。
export function gitFileImageUrl(
  id: string,
  side: "old" | "new",
  path: string,
  staged: boolean,
  oldPath?: string,
  version?: string,
): string {
  const q = `path=${encodeURIComponent(path)}&staged=${staged ? 1 : 0}&side=${side}${oldPath ? `&oldPath=${encodeURIComponent(oldPath)}` : ""}${version ? `&v=${encodeURIComponent(version)}` : ""}`;
  return `${gitBase(id)}/file-image?${q}`;
}

export function gitCommitImageUrl(
  id: string,
  rev: string,
  side: "old" | "new",
  path: string,
  oldPath?: string,
  version?: string,
): string {
  const q = `path=${encodeURIComponent(path)}&side=${side}${oldPath ? `&oldPath=${encodeURIComponent(oldPath)}` : ""}${version ? `&v=${encodeURIComponent(version)}` : ""}`;
  return `${gitBase(id)}/commit/${encodeURIComponent(rev)}/image?${q}`;
}

export function gitStage(id: string, paths: string[]): Promise<void> {
  return postJSON(`${gitBase(id)}/stage`, { paths });
}

export function gitUnstage(id: string, paths: string[]): Promise<void> {
  return postJSON(`${gitBase(id)}/unstage`, { paths });
}

export function gitDiscard(id: string, paths: string[]): Promise<void> {
  return postJSON(`${gitBase(id)}/discard`, { paths });
}

export function gitHunk(
  id: string,
  body: { path: string; orig?: string; staged: boolean; index: number },
): Promise<void> {
  return postJSON(`${gitBase(id)}/hunk`, body);
}

export type GitConflictResolution = "ours" | "theirs" | "mark";

export function gitConflict(id: string, path: string, resolution: GitConflictResolution): Promise<void> {
  return postJSON(`${gitBase(id)}/conflict`, { path, resolution });
}

export function gitCommit(id: string, message: string): Promise<void> {
  return postJSON(`${gitBase(id)}/commit`, { message });
}

function toGitCommitSummary(raw: unknown): GitCommitSummary {
  const r = asRecord(raw);
  return {
    id: asString(r.id),
    shortId: asString(r.shortId),
    author: asString(r.author),
    date: asString(r.date),
    subject: asString(r.subject),
    parents: strList(r.parents),
  };
}

const REF_KINDS = ["branch", "remote", "tag", "head"] as const;

function toGitRef(raw: unknown): GitRef {
  const r = asRecord(raw);
  return {
    name: asString(r.name),
    target: asString(r.target),
    kind: pickEnum("git.ref.kind", r.kind, REF_KINDS, "head"),
    current: !!r.current,
  };
}

function toGitHistory(raw: unknown): GitHistory {
  const r = asRecord(raw);
  return {
    entries: Array.isArray(r.entries) ? r.entries.map(toGitCommitSummary) : [],
    refs: Array.isArray(r.refs) ? r.refs.map(toGitRef) : [],
  };
}

export function getGitHistory(id: string, limit = 200): Promise<GitHistory> {
  return req<unknown>(`${gitBase(id)}/history?limit=${limit}`).then(toGitHistory);
}

function toGitCommitFile(raw: unknown): GitCommitFile {
  const r = asRecord(raw);
  const oldPath = optStr(r.oldPath);
  return {
    path: asString(r.path),
    ...(oldPath !== undefined ? { oldPath } : {}),
    insertions: numOr0(r.insertions),
    deletions: numOr0(r.deletions),
    binary: !!r.binary,
  };
}

function toGitCommitDetail(raw: unknown): GitCommitDetail {
  const r = asRecord(raw);
  return {
    summary: toGitCommitSummary(r.summary),
    body: asString(r.body),
    files: Array.isArray(r.files) ? r.files.map(toGitCommitFile) : [],
  };
}

export function getGitCommit(id: string, rev: string): Promise<GitCommitDetail> {
  return req<unknown>(`${gitBase(id)}/commit/${encodeURIComponent(rev)}`).then(toGitCommitDetail);
}

export function getGitCommitDiff(id: string, rev: string, path: string, oldPath?: string): Promise<GitFileDiff> {
  const q = `path=${encodeURIComponent(path)}${oldPath ? `&oldPath=${encodeURIComponent(oldPath)}` : ""}`;
  return req<unknown>(`${gitBase(id)}/commit/${encodeURIComponent(rev)}/diff?${q}`).then(toGitFileDiff);
}

function toGitBranch(raw: unknown): GitBranch {
  const r = asRecord(raw);
  const upstream = optStr(r.upstream);
  return {
    name: asString(r.name),
    current: !!r.current,
    ...(upstream !== undefined ? { upstream } : {}),
    ahead: numOr0(r.ahead),
    behind: numOr0(r.behind),
    upstreamGone: !!r.upstreamGone,
    subject: asString(r.subject),
  };
}

export function getGitBranches(id: string): Promise<GitBranch[]> {
  return req<unknown>(`${gitBase(id)}/branches`).then((raw) =>
    listOf(raw, "branches").map(toGitBranch),
  );
}

export function gitSwitchBranch(id: string, branch: string): Promise<void> {
  return postJSON(`${gitBase(id)}/switch`, { branch });
}

function toGitStash(raw: unknown): GitStash {
  const r = asRecord(raw);
  return {
    selector: asString(r.selector),
    id: asString(r.id),
    date: asString(r.date),
    message: asString(r.message),
  };
}

export function getGitStashes(id: string): Promise<GitStash[]> {
  return req<unknown>(`${gitBase(id)}/stashes`).then((raw) => listOf(raw, "stashes").map(toGitStash));
}

export type GitStashAction = "push" | "apply" | "pop" | "drop";

export function gitStash(id: string, action: GitStashAction, selector?: string): Promise<void> {
  return postJSON(`${gitBase(id)}/stash`, { action, ...(selector ? { selector } : {}) });
}

function toGitRemote(raw: unknown): GitRemote {
  const r = asRecord(raw);
  const fetchUrl = optStr(r.fetchUrl);
  const pushUrl = optStr(r.pushUrl);
  return {
    name: asString(r.name),
    ...(fetchUrl !== undefined ? { fetchUrl } : {}),
    ...(pushUrl !== undefined ? { pushUrl } : {}),
  };
}

export function getGitRemotes(id: string): Promise<GitRemote[]> {
  return req<unknown>(`${gitBase(id)}/remotes`).then((raw) => listOf(raw, "remotes").map(toGitRemote));
}

export type GitRemoteAction = "add" | "remove" | "fetch" | "fetchAll";

export function gitRemote(
  id: string,
  action: GitRemoteAction,
  body?: { name?: string; url?: string },
): Promise<void> {
  return postJSON(`${gitBase(id)}/remote`, {
    action,
    ...(body?.name ? { name: body.name } : {}),
    ...(body?.url ? { url: body.url } : {}),
  });
}

function toGitWorktree(raw: unknown): GitWorktree {
  const r = asRecord(raw);
  const branch = optStr(r.branch);
  const lockReason = optStr(r.lockReason);
  const prunableReason = optStr(r.prunableReason);
  return {
    path: asString(r.path),
    head: asString(r.head),
    ...(branch !== undefined ? { branch } : {}),
    detached: !!r.detached,
    bare: !!r.bare,
    locked: !!r.locked,
    ...(lockReason !== undefined ? { lockReason } : {}),
    prunable: !!r.prunable,
    ...(prunableReason !== undefined ? { prunableReason } : {}),
    isMain: !!r.isMain,
  };
}

export function getGitWorktrees(id: string): Promise<GitWorktree[]> {
  return req<unknown>(`${gitBase(id)}/worktrees`).then((raw) =>
    listOf(raw, "worktrees").map(toGitWorktree),
  );
}

type GitWorktreeAction = "add" | "remove" | "prune" | "lock" | "unlock";

export function gitWorktree(
  id: string,
  action: GitWorktreeAction,
  body?: { path?: string; branch?: string; reason?: string; force?: boolean },
): Promise<void> {
  return postJSON(`${gitBase(id)}/worktree`, {
    action,
    ...(body?.path ? { path: body.path } : {}),
    ...(body?.branch ? { branch: body.branch } : {}),
    ...(body?.reason ? { reason: body.reason } : {}),
    ...(body?.force ? { force: true } : {}),
  });
}

