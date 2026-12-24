// 侧栏折叠树与搜索：折叠持久化、归档分区强制展开、搜索过滤与分组。
// 从 Sidebar.tsx 机械搬出；强制键变化的开合仍按原时机在渲染期调整。
import { useMemo, useState } from "react";
import { t } from "../i18n";
import type { Branch, Thread } from "../types";
import { readJson, writeJson } from "../utils/appStorage";

const COLLAPSED_KEY = "tree.threads.collapsed";

function loadCollapsed(): Set<string> {
  // 走 appStorage 唯一存储底座：缺失/脏形状/无痕统一回空集（全展开）。
  const arr = readJson(
    COLLAPSED_KEY,
    (v) => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : []),
    [],
  );
  return new Set(arr);
}

/** Branch 行绑定路径：只用于 tooltip 全路径展示，行内不再铺路径。 */
export function branchPath(b: Branch): string {
  const p = (b.workspaces ?? [])[0]?.Path ?? "";
  return p !== "" ? p : t("临时 Branch");
}

/** 已归档分区强制展开键：搜索命中归档优先，其次选中归档项；都没有回 null。键不变=同一强制态，键变化=新信号。 */
export function archivedForcedKey(searching: boolean, hasArchivedHit: boolean, selectedArchivedId: string | null): string | null {
  if (searching && hasArchivedHit) return "search";
  return selectedArchivedId ? `sel:${selectedArchivedId}` : null;
}

/** 强制键变化时的开合：新键到达（非 null）自动展开，键解除保持用户手动态——同一强制态下手动折叠不再被顶开。 */
export function archivedOpenAfterForcedChange(prevForcedKey: string | null, forcedKey: string | null, open: boolean): boolean {
  return prevForcedKey !== forcedKey && forcedKey !== null ? true : open;
}

export function useSidebarTree({
  branches,
  threads,
  allThreads,
  archivedThreads,
  selectedThreadId,
  openBranchIds,
  onToggleBranch,
  onArchive,
}: {
  branches: Branch[];
  threads: Thread[];
  allThreads?: Thread[];
  archivedThreads: Thread[];
  selectedThreadId: string;
  openBranchIds: string[];
  onToggleBranch: (id: string) => void;
  onArchive: (id: string, archived: boolean) => void;
}) {
  const [collapsed, setCollapsed] = useState<Set<string>>(loadCollapsed);
  // 归档分区开合仅会话内存；分支组收起同理，空集=全展开。
  const [archivedOpen, setArchivedOpen] = useState(false);
  // 上一渲染的强制展开键：键变化时在渲染期按 archivedOpenAfterForcedChange 顶开（不走 effect 同步）。
  const [prevArchivedForcedKey, setPrevArchivedForcedKey] = useState<string | null>(null);
  const [archivedCollapsedBranches, setArchivedCollapsedBranches] = useState<Set<string>>(new Set());
  // 顶栏搜索：按标题过滤 Branch/Thread，只作用于已加载数据，不触发 fan-out。
  const [searchOpen, setSearchOpen] = useState(false);
  const [query, setQuery] = useState("");

  const toggle = (id: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      // 有则删、无则加
      if (prev.has(id)) next.delete(id);
      else next.add(id);
      writeJson(COLLAPSED_KEY, [...next]);
      return next;
    });
  };

  // 同Branch 内按 parentThreadId 组 SubThread（跨 Branch无父子，后端保证同 Branch继承）。
  const byBranch = useMemo(() => {
    const m = new Map<string, Thread[]>();
    for (const t of threads) {
      const arr = m.get(t.branchId) ?? [];
      arr.push(t);
      m.set(t.branchId, arr);
    }
    return m;
  }, [threads]);

  const archivedByBranch = useMemo(() => {
    const m = new Map<string, Thread[]>();
    for (const t of archivedThreads) {
      const arr = m.get(t.branchId) ?? [];
      arr.push(t);
      m.set(t.branchId, arr);
    }
    return m;
  }, [archivedThreads]);

  // 搜索只看已加载数据：Branch 名/路径/Thread 标题命中即留，不触发 fan-out；
  // 有 query 时命中Branch强制展开。
  const q = query.trim().toLowerCase();
  const searching = searchOpen && q !== "";
  const filteredByBranch = useMemo(() => {
    if (!searching) return null;
    const m = new Map<string, Thread[]>();
    for (const t of threads) {
      if (!(t.title || t.id).toLowerCase().includes(q)) continue;
      const arr = m.get(t.branchId) ?? [];
      arr.push(t);
      m.set(t.branchId, arr);
    }
    return m;
  }, [threads, searching, q]);
  const filteredArchivedByBranch = useMemo(() => {
    if (!searching) return null;
    const m = new Map<string, Thread[]>();
    for (const t of archivedThreads) {
      if (!(t.title || t.id).toLowerCase().includes(q)) continue;
      const arr = m.get(t.branchId) ?? [];
      arr.push(t);
      m.set(t.branchId, arr);
    }
    return m;
  }, [archivedThreads, searching, q]);
  const visibleBranches = searching
    ? branches.filter(
        (b) =>
          (b.title || b.id).toLowerCase().includes(q) ||
          branchPath(b).toLowerCase().includes(q) ||
          (filteredByBranch?.has(b.id) ?? false) ||
          (filteredArchivedByBranch?.has(b.id) ?? false),
      )
    : branches;
  // 强制展开信号：搜索命中归档或选中归档项时成键——新键自动展开，同一键内点标题折叠生效，
  // 不再像旧口径恒顶开（选中归档项时点「已归档」折不掉）。键变化的顶开在渲染期做状态调整。
  const archivedForced = archivedForcedKey(
    searching,
    (filteredArchivedByBranch?.size ?? 0) > 0,
    archivedThreads.some((t) => t.id === selectedThreadId) ? selectedThreadId : null,
  );
  if (prevArchivedForcedKey !== archivedForced) {
    setPrevArchivedForcedKey(archivedForced);
    setArchivedOpen(archivedOpenAfterForcedChange(prevArchivedForcedKey, archivedForced, archivedOpen));
  }
  const effectiveArchivedOpen = archivedOpen;

  // 单Branch 内分组：顶层 Thread 保持原顺序；父→子表新的在上（输入为旧→新，展示时反转）。
  const groupKids = (list: Thread[]) => {
    const byId = new Map(list.map((t) => [t.id, t]));
    const byParent = new Map<string, Thread[]>();
    for (const t of list) {
      if (!t.parentThreadId || !byId.has(t.parentThreadId)) continue;
      const arr = byParent.get(t.parentThreadId) ?? [];
      arr.push(t);
      byParent.set(t.parentThreadId, arr);
    }
    for (const [pid, arr] of byParent) byParent.set(pid, arr.slice().reverse());
    const topLevel = list.filter((t) => !t.parentThreadId || !byId.has(t.parentThreadId));
    return { byParent, topLevel };
  };

  // 分区内取消归档先保证活跃树可见：展开所属 Branch 并摘除自身/祖先折叠，否则行落到收起子树里看不见。
  const handleArchivedRowArchive = (t: Thread, archived: boolean) => {
    if (!archived) {
      if (!openBranchIds.includes(t.branchId)) onToggleBranch(t.branchId);
      const source = allThreads ?? threads;
      const byId = new Map(source.map((x) => [x.id, x]));
      const seen = new Set<string>();
      let cur: Thread | undefined = t;
      const toRemove = new Set<string>();
      while (cur && !seen.has(cur.id)) {
        seen.add(cur.id);
        toRemove.add(cur.id);
        cur = cur.parentThreadId ? byId.get(cur.parentThreadId) : undefined;
      }
      setCollapsed((prev) => {
        if (![...toRemove].some((id) => prev.has(id))) return prev;
        const next = new Set(prev);
        for (const id of toRemove) next.delete(id);
        writeJson(COLLAPSED_KEY, [...next]);
        return next;
      });
    }
    onArchive(t.id, archived);
  };

  return {
    collapsed,
    toggle,
    groupKids,
    handleArchivedRowArchive,
    byBranch,
    archivedByBranch,
    searchOpen,
    setSearchOpen,
    query,
    setQuery,
    searching,
    filteredByBranch,
    filteredArchivedByBranch,
    visibleBranches,
    effectiveArchivedOpen,
    setArchivedOpen,
    archivedCollapsedBranches,
    setArchivedCollapsedBranches,
  };
}
