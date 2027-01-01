// 设置页「归档管理」的纯分组/过滤逻辑，组件与单测共用；分组口径与侧栏树一致（都用 groupKids）。
import { t } from "../../i18n";
import type { Branch, Thread } from "../../types";

export interface ArchiveGroup {
  /** 分组稳定键（折叠状态按它记）：已知 Branch 用 branchId，未知 Branch 用它自己的 branchId（可能是空串）。 */
  key: string;
  /** 已知 Branch 才带，未知 Branch（branchId 不在 branches 里）为 undefined——悬停全路径只认它。 */
  branch?: Branch;
  label: string;
  threads: Thread[];
}

/** 按 Branch 分组已归档 Thread：保持 branches 原顺序；branchId 不在 branches 里的 Thread 走兜底组，
 *  绝不因 Branch 未加载/已删而把归档 Thread 藏起来。query 命中 Thread 标题/id 或 Branch 标题即留。 */
export function groupArchivedThreads(branches: Branch[], archivedThreads: Thread[], query: string): ArchiveGroup[] {
  const q = query.trim().toLowerCase();
  const byBranchId = new Map<string, Thread[]>();
  for (const th of archivedThreads) {
    const arr = byBranchId.get(th.branchId) ?? [];
    arr.push(th);
    byBranchId.set(th.branchId, arr);
  }
  const groups: ArchiveGroup[] = [];
  const push = (key: string, branch: Branch | undefined, label: string, all: Thread[]) => {
    // Branch 标题命中时整组保留；否则只留标题或 id 命中的那些（id 即使有标题也参与匹配，便于按 id 找）。
    const branchHit = q !== "" && label.toLowerCase().includes(q);
    const threads =
      q === "" || branchHit
        ? all
        : all.filter((th) => th.title.toLowerCase().includes(q) || th.id.toLowerCase().includes(q));
    if (threads.length > 0) groups.push({ key, branch, label, threads });
  };
  const known = new Set(branches.map((b) => b.id));
  for (const b of branches) {
    const all = byBranchId.get(b.id);
    if (!all || all.length === 0) continue;
    push(b.id, b, b.title || b.id, all);
  }
  // 兜底组按首次出现顺序出（同一未知 branchId 合一组），标签取 branchId，空串回落「临时 Branch」。
  const unknown: string[] = [];
  for (const th of archivedThreads) {
    if (!known.has(th.branchId) && !unknown.includes(th.branchId)) unknown.push(th.branchId);
  }
  for (const bid of unknown) {
    push(bid, undefined, bid || t("临时 Branch"), byBranchId.get(bid) ?? []);
  }
  return groups;
}
