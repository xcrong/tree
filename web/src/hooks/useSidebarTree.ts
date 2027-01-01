// 侧栏折叠树与搜索：折叠持久化、搜索过滤与分组。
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

/** 单Branch 内按 parentThreadId 分组（跨 Branch无父子，后端保证同 Branch继承）：
 *  顶层 Thread 保持原顺序；父→子表新的在上（输入为旧→新，展示时反转）。
 *  侧栏树与设置页归档管理共用一个实现，避免两处分组口径漂移。 */
export function groupKids(list: Thread[]): { byParent: Map<string, Thread[]>; topLevel: Thread[] } {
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
}

export function useSidebarTree({ branches, threads }: { branches: Branch[]; threads: Thread[] }) {
  const [collapsed, setCollapsed] = useState<Set<string>>(loadCollapsed);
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
  const visibleBranches = searching
    ? branches.filter(
        (b) =>
          (b.title || b.id).toLowerCase().includes(q) ||
          branchPath(b).toLowerCase().includes(q) ||
          (filteredByBranch?.has(b.id) ?? false),
      )
    : branches;

  return {
    collapsed,
    toggle,
    groupKids,
    byBranch,
    searchOpen,
    setSearchOpen,
    query,
    setQuery,
    searching,
    filteredByBranch,
    visibleBranches,
  };
}
