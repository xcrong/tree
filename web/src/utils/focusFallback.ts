import type { Branch, Thread } from "../types";
import { displayOrder, neighborAfterArchive, neighborAfterDelete } from "../api/threads";

// 焦点只从侧栏可见（已展开）Branch 的展示序里回落，防落到未展开 Branch 的不可见 Thread。
export function visibleDisplayOrder(branches: Branch[], openBranchIds: string[], threads: Thread[]): Thread[] {
  return displayOrder(branches.filter((b) => openBranchIds.includes(b.id)), threads);
}

// 删 Thread 后的焦点回落：展示序里紧挨着上面的存活项（删首个则取下面），不再跳首个。
// 归档区删除选中归档项：该项不在活跃序内 neighbor 为空，回落活跃序首项。
// 展示序同样按最新快照算，避免并发新建/删除让邻位错位。
export function focusAfterDeleteThread(
  branches: Branch[],
  openBranchIds: string[],
  threads: Thread[],
  drop: Set<string>,
  deletedId: string,
): string {
  const order = visibleDisplayOrder(branches, openBranchIds, threads);
  return neighborAfterDelete(order, drop, deletedId) || order[0]?.id || "";
}

// 删 Branch 后的焦点回落：选中落到被删 Branch 时切到展示序首个存活项，无存活即清空。
// 并发新增到该 Branch 的 Thread 不在 drop 里，故按当前快照的 branchId 判定；
// 已被 SSE 摘掉的选中项（快照里找不到）也一并回落，不留悬空 id。
// 焦点只从侧栏可见（已展开）Branch 的展示序里回落，防落到未展开 Branch 的不可见 Thread。
export function focusAfterDeleteBranch(
  nextBranches: Branch[],
  openBranchIds: string[],
  nextThreads: Thread[],
  deletedBranchId: string,
  prevSelected: string,
  threadsBeforeDelete: Thread[],
): string {
  if (prevSelected === "") return prevSelected;
  const cur = threadsBeforeDelete.find((t) => t.id === prevSelected);
  if (cur && cur.branchId !== deletedBranchId) return prevSelected;
  return visibleDisplayOrder(nextBranches, openBranchIds, nextThreads)[0]?.id ?? "";
}

// 归档后的焦点：只在焦点受影响时回落（返回新焦点），归档区不承载主视图焦点。
export function focusAfterArchive(
  branches: Branch[],
  threads: Thread[],
  archivedId: string,
  selectedId: string,
): string | null {
  return neighborAfterArchive(branches, threads, archivedId, selectedId);
}
