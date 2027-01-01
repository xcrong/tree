// 设置页「归档管理」的纯分组/过滤逻辑，组件与单测共用；分组口径与侧栏树一致（都用 groupKids）。
import { t } from "../../i18n";
import type { Branch, Thread } from "../../types";

export interface ArchiveGroup {
  /** 分组稳定键（折叠状态按它记）：已知 Branch 用 branchId，未知 Branch 用它自己的 branchId（可能是空串）。 */
  key: string;
  /** 已知 Branch 才带，未知 Branch（branchId 不在 branches 里）为 undefined——悬停全路径只认它；
   *  archived=true 表示该 Branch 本身已归档，组头提供「取消归档 Branch」入口。 */
  branch?: Branch;
  label: string;
  threads: Thread[];
}

/** 按 Branch 分组已归档 Thread，并把已归档 Branch 自身也列成组（即使其下暂无可显示的归档 Thread，
 *  也要能取消归档）。保持 branches 原顺序；未归档 Branch 只有确有归档 Thread 才成组（空 Branch 不占位）；
 *  branchId 不在 branches 里的 Thread 走兜底组，绝不因 Branch 未加载/已删而把归档 Thread 藏起来。
 *  query 命中 Thread 标题/id 或 Branch 标题即留；已归档 Branch 标题命中时整组保留（即使 0 条 Thread）。 */
export function groupArchivedThreads(branches: Branch[], archivedThreads: Thread[], query: string): ArchiveGroup[] {
  const q = query.trim().toLowerCase();
  const byBranchId = new Map<string, Thread[]>();
  for (const th of archivedThreads) {
    const arr = byBranchId.get(th.branchId) ?? [];
    arr.push(th);
    byBranchId.set(th.branchId, arr);
  }
  // Branch 标题命中时整组保留；否则只留标题或 id 命中的 Thread（id 即使有标题也参与匹配，便于按 id 找）。
  const matchThreads = (all: Thread[], branchHit: boolean) =>
    q === "" || branchHit
      ? all
      : all.filter((th) => th.title.toLowerCase().includes(q) || th.id.toLowerCase().includes(q));
  const groups: ArchiveGroup[] = [];
  const known = new Set(branches.map((b) => b.id));
  for (const b of branches) {
    const label = b.title || b.id;
    const branchHit = q !== "" && label.toLowerCase().includes(q);
    const threads = matchThreads(byBranchId.get(b.id) ?? [], branchHit);
    // 已归档 Branch：无 query 或 Branch 标题命中时恒入列（0 条归档 Thread 也要给取消归档入口）；
    // 未归档 Branch：维持原口径——只有确有命中的归档 Thread 才入列。
    const keep = b.archived ? q === "" || branchHit || threads.length > 0 : threads.length > 0;
    if (keep) groups.push({ key: b.id, branch: b, label, threads });
  }
  // 兜底组按首次出现顺序出（同一未知 branchId 合一组），标签取 branchId，空串回落「临时 Branch」。
  const unknown: string[] = [];
  for (const th of archivedThreads) {
    if (!known.has(th.branchId) && !unknown.includes(th.branchId)) unknown.push(th.branchId);
  }
  for (const bid of unknown) {
    const label = bid || t("临时 Branch");
    const branchHit = q !== "" && label.toLowerCase().includes(q);
    const threads = matchThreads(byBranchId.get(bid) ?? [], branchHit);
    if (threads.length > 0) groups.push({ key: bid, branch: undefined, label, threads });
  }
  return groups;
}
