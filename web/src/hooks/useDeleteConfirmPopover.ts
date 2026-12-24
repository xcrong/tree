// 设置页侧栏删除确认弹窗：arm 快照核对、行锚点计算、Esc/外点/滚动关闭与级联文案。
// 从 Sidebar.tsx 机械搬出，快照失效仍在渲染期派生，不用 effect 清零。
import { useEffect, useRef, useState, type RefObject, type MouseEvent as ReactMouseEvent } from "react";
import { useEscapeKey } from "./useEscapeKey";
import type { Branch, Thread } from "../types";

type ArmedDelete = {
  kind: "thread" | "branch";
  id: string;
  sel: string;
  confirmTitle: string;
  confirmDesc: string;
  anchorTop: number;
  anchorBottom: number;
  above: boolean;
  open: boolean;
};

// 确认态只看目标本身是否仍可删：SSE 用量/摘要刷新会替换整表数组引用，
// 旧口径要求数组引用全等会让确认卡在用户阅读期间随机消失（2026-02-24 UI 审计 P0）。
export function armedTargetAlive(
  kind: "thread" | "branch",
  id: string,
  lists: { threads?: Thread[]; allThreads?: Thread[]; branches?: Branch[]; archived?: Thread[] },
): boolean {
  if (kind === "branch") {
    if (!(lists.branches ?? []).some((b) => b.id === id)) return false;
    return !(lists.allThreads ?? lists.threads ?? []).some((t) => t.branchId === id && t.status === "running");
  }
  const all = [...(lists.threads ?? []), ...(lists.allThreads ?? []), ...(lists.archived ?? [])];
  const target = all.find((t) => t.id === id);
  return !!target && target.status !== "running";
}

export function useDeleteConfirmPopover({
  sidebarRef,
  selectedThreadId,
  sidebarOpen,
  threads,
  allThreads,
  branches,
  archivedThreads,
}: {
  sidebarRef: RefObject<HTMLElement | null>;
  selectedThreadId: string;
  sidebarOpen: boolean;
  threads: Thread[];
  allThreads?: Thread[];
  branches: Branch[];
  archivedThreads: Thread[];
}) {
  // 就地弹窗删除：点垃圾桶在行边浮一确认卡（不撑行高），再点删除才执行。
  // 复用 Settings 的 btn is-danger armed + btn is-ghost 取消，不新起按钮样式。
  // arm 态带快照（选中 + threads/branches/allThreads 引用）：切选中/列表刷新即渲染期派生失效，
  // 不再用 effect 同步清零（set-state-in-effect）；过期快照读出来就是 null。
  // kind 必存：Thread id 与 Branch id 同为随机串，单 id 会串行。
  const [armed, setArmed] = useState<ArmedDelete | null>(null);
  const popoverRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLElement | null>(null);
  const armedValid =
    armed &&
    armed.sel === selectedThreadId &&
    armed.open === sidebarOpen &&
    armedTargetAlive(armed.kind, armed.id, { threads, allThreads, branches, archived: archivedThreads })
      ? armed
      : null;
  const isConfirming = (kind: "thread" | "branch", id: string): boolean =>
    armedValid !== null && armedValid.kind === kind && armedValid.id === id;
  // 锚点：行相对侧栏的上下边，弹窗贴行下沿（下方不够贴上沿，用 translateY(-100%) 免量弹窗高）。
  const anchorOf = (e: ReactMouseEvent<HTMLElement>): { anchorTop: number; anchorBottom: number; above: boolean } | null => {
    const sidebar = sidebarRef.current;
    const row = (e.currentTarget as HTMLElement).closest(".tree-row");
    if (!sidebar || !row) return null;
    const s = sidebar.getBoundingClientRect();
    const r = row.getBoundingClientRect();
    const spaceBelow = s.bottom - r.bottom;
    const spaceAbove = r.top - s.top;
    const above = spaceBelow < 150 && spaceAbove > spaceBelow;
    return { anchorTop: r.top - s.top, anchorBottom: r.bottom - s.top, above };
  };

  // 级联语义：按 parentThreadId 链数该 Thread 的全部子孙（含各级 SubThread）。
  const descendantCounts = (() => {
    const source = allThreads ?? threads;
    const byParent = new Map<string, string[]>();
    for (const t of source) {
      if (!t.parentThreadId) continue;
      const arr = byParent.get(t.parentThreadId) ?? [];
      arr.push(t.id);
      byParent.set(t.parentThreadId, arr);
    }
    const memo = new Map<string, number>();
    const count = (id: string, visiting: Set<string>): number => {
      const hit = memo.get(id);
      if (hit !== undefined) return hit;
      if (visiting.has(id)) return 0; // parent 链成环时切断递归，防爆栈
      visiting.add(id);
      let n = 0;
      for (const kid of byParent.get(id) ?? []) n += 1 + count(kid, visiting);
      visiting.delete(id);
      memo.set(id, n);
      return n;
    };
    for (const t of source) count(t.id, new Set<string>());
    return memo;
  })();

  // 级联文案：有子孙点名 N 个 SubThread 一并删除，无子孙只提示删磁盘文件（T6：动词中文，名词英文）。
  const deleteTitle = (t: Thread): string => {
    const n = descendantCounts.get(t.id) ?? 0;
    const name = t.title || t.id;
    return n > 0
      ? `删除 Thread“${name}”？其下 ${n} 个 SubThread 将一并删除，相关文件会从磁盘删除。`
      : `删除 Thread“${name}”？该 Thread 的相关文件会从磁盘删除。`;
  };

  // Branch 级联文案：点名Branch 下 N 个 Thread 一并删除（T6 口径：动词中文，名词英文）。
  const deleteBranchTitle = (b: Branch): string => {
    const n = b.threadIds.length;
    const name = b.title || b.id;
    return n > 0
      ? `删除 Branch“${name}”？其下 ${n} 个 Thread 将一并删除，相关文件会从磁盘删除。`
      : `删除 Branch“${name}”？该 Branch 的相关文件会从磁盘删除。`;
  };

  // 弹窗拆分版：标题加粗、后果 warn 色，tooltip 仍用上两 full 串。
  const threadConfirm = (t: Thread): { title: string; desc: string } => {
    const n = descendantCounts.get(t.id) ?? 0;
    const name = t.title || t.id;
    return n > 0
      ? { title: `删除 Thread“${name}”？`, desc: `其下 ${n} 个 SubThread 将一并删除，相关文件会从磁盘删除。` }
      : { title: `删除 Thread“${name}”？`, desc: `该 Thread 的相关文件会从磁盘删除。` };
  };
  const branchConfirm = (b: Branch): { title: string; desc: string } => {
    const n = b.threadIds.length;
    const name = b.title || b.id;
    return n > 0
      ? { title: `删除 Branch“${name}”？`, desc: `其下 ${n} 个 Thread 将一并删除，相关文件会从磁盘删除。` }
      : { title: `删除 Branch“${name}”？`, desc: `该 Branch 的相关文件会从磁盘删除。` };
  };

  const armThread = (t: Thread, e: ReactMouseEvent<HTMLElement>) => {
    if (isConfirming("thread", t.id)) return;
    const anchor = anchorOf(e);
    if (!anchor) return;
    const c = threadConfirm(t);
    triggerRef.current = e.currentTarget as HTMLElement;
    setArmed({ kind: "thread", id: t.id, sel: selectedThreadId, open: sidebarOpen, confirmTitle: c.title, confirmDesc: c.desc, ...anchor });
  };
  const armBranch = (b: Branch, e: ReactMouseEvent<HTMLElement>) => {
    if (isConfirming("branch", b.id)) return;
    const anchor = anchorOf(e);
    if (!anchor) return;
    const c = branchConfirm(b);
    triggerRef.current = e.currentTarget as HTMLElement;
    setArmed({ kind: "branch", id: b.id, sel: selectedThreadId, open: sidebarOpen, confirmTitle: c.title, confirmDesc: c.desc, ...anchor });
  };
  const disarm = (retarget = false) => {
    setArmed(null);
    if (retarget) triggerRef.current?.focus();
  };
  // 弹窗期：Esc 关（焦点归还垃圾桶；IME 组字豁免走 useEscapeKey 捕获阶段），
  // 弹窗/垃圾桶外点按关，滚轮/resize 关（锚点会漂移）。
  useEscapeKey(armedValid != null, () => disarm(true), { capture: true, preventDefault: true });
  useEffect(() => {
    if (!armedValid) return;
    const onPointer = (e: PointerEvent) => {
      const t = e.target as HTMLElement | null;
      if (t?.closest?.(".delete-popover") || t?.closest?.("[data-delete-btn]")) return;
      disarm();
    };
    const onScrollOrResize = () => disarm();
    document.addEventListener("pointerdown", onPointer, true);
    document.addEventListener("scroll", onScrollOrResize, true);
    window.addEventListener("resize", onScrollOrResize);
    return () => {
      document.removeEventListener("pointerdown", onPointer, true);
      document.removeEventListener("scroll", onScrollOrResize, true);
      window.removeEventListener("resize", onScrollOrResize);
    };
  }, [armedValid]);

  return { popoverRef, armedValid, isConfirming, armThread, armBranch, disarm, deleteTitle, deleteBranchTitle };
}
