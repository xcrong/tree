import { readJson } from "./appStorage";

// 主视图 Tab 按 Thread 隔离：Thread 固定首位不可关，改动/文件浏览单例，文件与终端多开。
// 落盘为 { [threadId]: ThreadTabs }；终端 id 只在 Thread 内唯一且自增不复用，
// 免得关掉再新建时 React 复用旧实例、误接上同一 Thread的旧 attach；
// 文件 Tab 用 "file:<相对路径>" 唯一标识（相对工作区根，唯一且天然与 Thread 绑定）。
type TerminalTabId = `terminal:${number}`;
export type FileTabId = `file:${string}`;
export type TabId = "thread" | "diff" | "files" | FileTabId | TerminalTabId;

export interface ThreadTabs {
  /** 改动 Tab 是否已创建（只由底栏 git 状态点击创建）。 */
  diff: boolean;
  /** 工作区文件浏览 Tab 是否已创建（单例，右上「浏览工作区文件」钮创建）。 */
  files: boolean;
  /** 打开的文件 Tab 列表（相对路径唯一，上限 20，超出丢最旧）。 */
  fileTabs: FileTabId[];
  terminals: TerminalTabId[];
  nextTerminal: number;
  /** 当前选中 Tab；始终指向上面真实存在的一项。 */
  active: TabId;
  /** 右侧终端面板是否在该 Thread 打开（按 Thread 隔离，不跨 Thread 共享）。 */
  panelOpen: boolean;
}

export const TABS_BY_THREAD_KEY = "tree.tabsByThread";
// 上限：防跨端删除残留 + 常年累积撑大 localStorage；超限丢最旧（对象插入序首个）。
const TABS_MAX_ENTRIES = 200;
const FILE_TABS_MAX = 20;

const EMPTY_TABS: ThreadTabs = {
  diff: false,
  files: false,
  fileTabs: [],
  terminals: [],
  nextTerminal: 1,
  active: "thread",
  panelOpen: false,
};
const TERMINAL_ID = /^terminal:\d+$/;

function isTerminalTabId(v: unknown): v is TerminalTabId {
  return typeof v === "string" && TERMINAL_ID.test(v);
}

function isFileTabId(v: unknown): v is FileTabId {
  return typeof v === "string" && v.startsWith("file:") && v.length > "file:".length;
}

export function fileTabPath(id: FileTabId): string {
  return id.slice("file:".length);
}

function isTabId(v: unknown): v is TabId {
  return v === "thread" || v === "diff" || v === "files" || isFileTabId(v) || isTerminalTabId(v);
}

/** 展示顺序即关闭后的回落顺序：优先左侧邻居，最左则取右侧，全关完回到 Thread。 */
function tabOrder(t: ThreadTabs): TabId[] {
  const out: TabId[] = ["thread"];
  if (t.diff) out.push("diff");
  if (t.files) out.push("files");
  out.push(...t.fileTabs);
  out.push(...t.terminals);
  return out;
}

// 落盘解析：脏结构整项丢弃；缺字段按 false/[] 兼容旧落盘，文件/终端 id 去重。
function parseThreadTabs(v: unknown): ThreadTabs | null {
  if (!v || typeof v !== "object" || Array.isArray(v)) return null;
  const o = v as Record<string, unknown>;
  const terminals: TerminalTabId[] = [];
  const seenTerminals = new Set<string>();
  if (Array.isArray(o.terminals)) {
    for (const t of o.terminals) {
      if (isTerminalTabId(t) && !seenTerminals.has(t)) {
        seenTerminals.add(t);
        terminals.push(t);
      }
    }
  }
  const fileTabs: FileTabId[] = [];
  const seenFiles = new Set<string>();
  if (Array.isArray(o.fileTabs)) {
    for (const f of o.fileTabs) {
      if (isFileTabId(f) && !seenFiles.has(f)) {
        seenFiles.add(f);
        fileTabs.push(f);
        if (fileTabs.length >= FILE_TABS_MAX) break;
      }
    }
  }
  let nextTerminal =
    typeof o.nextTerminal === "number" && Number.isInteger(o.nextTerminal) && o.nextTerminal > 0
      ? o.nextTerminal
      : 1;
  for (const t of terminals) {
    nextTerminal = Math.max(nextTerminal, Number(t.slice("terminal:".length)) + 1);
  }
  const parsed: ThreadTabs = {
    diff: o.diff === true,
    files: o.files === true,
    fileTabs,
    terminals,
    nextTerminal,
    active: "thread",
    panelOpen: o.panelOpen === true,
  };
  if (isTabId(o.active) && tabOrder(parsed).includes(o.active)) parsed.active = o.active;
  return parsed;
}

export function parseTabsByThread(raw: unknown): Record<string, ThreadTabs> {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return {};
  const out: Record<string, ThreadTabs> = {};
  for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
    const tabs = k ? parseThreadTabs(v) : null;
    if (tabs) out[k] = tabs;
    if (Object.keys(out).length >= TABS_MAX_ENTRIES) break;
  }
  return out;
}

export function loadTabsByThread(): Record<string, ThreadTabs> {
  // 走 appStorage 唯一存储底座：无痕/JSON 脏数据由底座记日志并回退空表。
  return readJson(TABS_BY_THREAD_KEY, parseTabsByThread, {});
}

/** 无记忆即默认只有 Thread；返回常量引用，空 Thread不因派生而产生新对象。 */
export function resolveThreadTabs(
  store: Record<string, ThreadTabs>,
  threadId: string,
): ThreadTabs {
  return (threadId && store[threadId]) || EMPTY_TABS;
}

function updateTabs(
  store: Record<string, ThreadTabs>,
  threadId: string,
  fn: (t: ThreadTabs) => ThreadTabs,
): Record<string, ThreadTabs> {
  if (!threadId) return store;
  const prev = store[threadId] ?? EMPTY_TABS;
  const next = fn(prev);
  if (next === prev) return store;
  const out = { ...store, [threadId]: next };
  const keys = Object.keys(out);
  if (keys.length > TABS_MAX_ENTRIES) {
    for (let i = 0; i < keys.length - TABS_MAX_ENTRIES; i++) delete out[keys[i]];
  }
  return out;
}

export function activateTab(store: Record<string, ThreadTabs>, threadId: string, id: TabId) {
  return updateTabs(store, threadId, (t) => {
    if (t.active === id || !tabOrder(t).includes(id)) return t;
    return { ...t, active: id };
  });
}

/** 右侧面板开合只写当前 Thread 一项：A 开着不影响 B 的默认关（Thread 间隔离）。 */
export function setThreadPanelOpen(store: Record<string, ThreadTabs>, threadId: string, open: boolean) {
  return updateTabs(store, threadId, (t) => (t.panelOpen === open ? t : { ...t, panelOpen: open }));
}

/** 改动单例：已存在只聚焦，重复点击不新建；Thread 固定不在 terminals 里。 */
export function openDiff(store: Record<string, ThreadTabs>, threadId: string) {
  return updateTabs(store, threadId, (t) =>
    t.diff && t.active === "diff" ? t : { ...t, diff: true, active: "diff" },
  );
}

/** 文件浏览单例：已存在只聚焦，重复点击不新建。 */
export function openFiles(store: Record<string, ThreadTabs>, threadId: string) {
  return updateTabs(store, threadId, (t) =>
    t.files && t.active === "files" ? t : { ...t, files: true, active: "files" },
  );
}

/** 打开一个文件 Tab：已开则复用聚焦；新开超上限丢最旧（fileTabs 首项）。 */
export function openFileTab(store: Record<string, ThreadTabs>, threadId: string, path: string) {
  if (!path || path.startsWith("file:")) return store;
  const id: FileTabId = `file:${path}`;
  return updateTabs(store, threadId, (t) => {
    if (t.fileTabs.includes(id)) return t.active === id ? t : { ...t, active: id };
    const fileTabs = [...t.fileTabs, id].slice(-FILE_TABS_MAX);
    return { ...t, fileTabs, active: id };
  });
}

/** 只有终端可新建：每次生成新 id 并聚焦，不影响 diff 与其他终端。 */
export function addTerminal(store: Record<string, ThreadTabs>, threadId: string) {
  return updateTabs(store, threadId, (t) => {
    const id: TerminalTabId = `terminal:${t.nextTerminal}`;
    return {
      ...t,
      terminals: [...t.terminals, id],
      nextTerminal: t.nextTerminal + 1,
      active: id,
    };
  });
}

/** Thread 不可关；关掉选中项后按展示顺序落到相邻项。 */
export function closeTab(store: Record<string, ThreadTabs>, threadId: string, id: TabId) {
  if (id === "thread") return store;
  return updateTabs(store, threadId, (t) => {
    const order = tabOrder(t);
    const idx = order.indexOf(id);
    if (idx < 0) return t;
    const remaining = order.filter((x) => x !== id);
    return {
      diff: id === "diff" ? false : t.diff,
      files: id === "files" ? false : t.files,
      fileTabs: isFileTabId(id) ? t.fileTabs.filter((x) => x !== id) : t.fileTabs,
      terminals: isTerminalTabId(id) ? t.terminals.filter((x) => x !== id) : t.terminals,
      nextTerminal: t.nextTerminal,
      active: remaining[Math.min(idx, remaining.length - 1)] ?? "thread",
      panelOpen: t.panelOpen,
    };
  });
}

/** 删 Thread/删 Branch时摘除其 Tab 记忆：无命中原样返回，调用方直接 set 即可。 */
export function withoutThreadTabs(
  store: Record<string, ThreadTabs>,
  dropIds: Set<string> | string[],
): Record<string, ThreadTabs> {
  const drop = dropIds instanceof Set ? dropIds : new Set(dropIds);
  if (drop.size === 0) return store;
  let changed = false;
  for (const id of drop) {
    if (id && id in store) {
      changed = true;
      break;
    }
  }
  if (!changed) return store;
  const next = { ...store };
  for (const id of drop) delete next[id];
  return next;
}
