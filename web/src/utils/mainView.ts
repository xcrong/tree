import type { MainView } from "../components/MainTabs";

// 主视图 Tab 按会话隔离：每个 Thread 记住自己上次停在哪个 Tab（Thread/改动/终端），
// 切会话时恢复该会话自己的值，而不是被全局最后一个值污染。
// 落盘 key 为 map：{ [threadId]: MainView }，旧全局 "tree.mainView" 已废弃（见 App 持久化处清理）。
export const MAIN_VIEW_BY_THREAD_KEY = "tree.mainViewByThread";

// 上限：防 SSE 跨端删除残留 + 常年累积撑大 localStorage；超限丢最旧（对象插入序首个）。
export const MAIN_VIEW_MAX_ENTRIES = 200;

export function isMainView(v: unknown): v is MainView {
  return v === "thread" || v === "diff" || v === "terminal";
}

// 落盘解析：只认自有可枚举 string key + 合法 MainView，其余丢弃（防手改/旧版本脏数据）。
export function parseViewByThread(raw: unknown): Record<string, MainView> {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return {};
  const out: Record<string, MainView> = {};
  for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
    if (k && isMainView(v)) out[k] = v;
  }
  return out;
}

export function loadViewByThread(): Record<string, MainView> {
  try {
    if (typeof localStorage === "undefined") return {};
    const raw = localStorage.getItem(MAIN_VIEW_BY_THREAD_KEY);
    if (!raw) return {};
    return parseViewByThread(JSON.parse(raw));
  } catch {
    return {};
  }
}

// 选中会话当前 Tab：无选中回落 "thread"（空态恒回 Thread，不跟随上次全局值）。
export function resolveMainView(
  viewByThread: Record<string, MainView>,
  threadId: string,
  fallback: MainView = "thread",
): MainView {
  if (!threadId) return fallback;
  return viewByThread[threadId] ?? fallback;
}

// 记住某会话的 Tab：空 id 直接原样返回（避免 [""] 脏 key）；同值同引用，防无效重渲。
export function withViewForThread(
  prev: Record<string, MainView>,
  threadId: string,
  view: MainView,
): Record<string, MainView> {
  if (!threadId || !isMainView(view)) return prev;
  if (prev[threadId] === view) return prev;
  const next: Record<string, MainView> = { ...prev, [threadId]: view };
  const keys = Object.keys(next);
  if (keys.length > MAIN_VIEW_MAX_ENTRIES) {
    const overflow = keys.length - MAIN_VIEW_MAX_ENTRIES;
    for (let i = 0; i < overflow; i++) delete next[keys[i]];
  }
  return next;
}

// 删会话/删项目时摘除其 Tab 记忆：无命中原样返回，调用方直接 setViewByThread(prev => ...) 即可。
export function withoutThreadViews(
  prev: Record<string, MainView>,
  dropIds: Set<string> | string[],
): Record<string, MainView> {
  const drop = dropIds instanceof Set ? dropIds : new Set(dropIds);
  if (drop.size === 0) return prev;
  let changed = false;
  for (const id of drop) {
    if (id && id in prev) {
      changed = true;
      break;
    }
  }
  if (!changed) return prev;
  const next = { ...prev };
  for (const id of drop) delete next[id];
  return next;
}
