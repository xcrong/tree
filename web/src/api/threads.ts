import type { Branch, Thread } from "../types";
import { getThread } from "../api/client";

// 同 id 合并：已存在用新快照替换，不存在才追加。
// 新建 Thread 竞态下 SSE 先到与 POST 后到可能各追加一次，裸追加会同 id 进两条（见 threads.test.ts）。
export function upsertThread(list: Thread[], t: Thread): Thread[] {
  return list.some((x) => x.id === t.id) ? list.map((x) => (x.id === t.id ? t : x)) : [...list, t];
}

// replaceThread 已存在则整快照替换，不存在则丢弃（返回原引用以便 React 跳过重渲）。
// 与 upsertThread 的区别：补拉/切换类回写只认已在列表中的会话，幽灵 id 不入列。
export function replaceThread(list: Thread[], t: Thread): Thread[] {
  return list.some((x) => x.id === t.id) ? list.map((x) => (x.id === t.id ? t : x)) : list;
}

// 筐下全量拉取：Branch.threadIds 只装顶层 Thread，子会话在 parent.children 里，
// 必须二次 fan-out 拉子会话，否则刷新/切筐即丢 SubThread。
// boot 首屏与切筐两处原来各抄一份，这里收敛一处。
export async function loadBranchFullThreads(branch: Branch | undefined): Promise<Thread[]> {
  if (!branch || branch.threadIds.length === 0) return [];
  const settled = await Promise.all(branch.threadIds.map((id) => getThread(id).catch(() => null)));
  const mains = settled.filter((t): t is Thread => t !== null);
  const childIds = [...new Set(mains.flatMap((t) => t.children ?? []))].filter(
    (id) => !mains.some((m) => m.id === id),
  );
  if (childIds.length === 0) return mains;
  const settledSubs = await Promise.all(childIds.map((id) => getThread(id).catch(() => null)));
  return [...mains, ...settledSubs.filter((t): t is Thread => t !== null)];
}

// 展示顺序：筐序 → 筐内顶层（数组序）→ 其子（新的在上，与 Sidebar 渲染一致）。
// 删除后找“紧挨着上面”以此为准，不按 threads 数组裸序（跨筐追加会乱序）。
export function displayOrder(branches: Branch[], threads: Thread[], showArchived: boolean): Thread[] {
  const vis = showArchived ? threads : threads.filter((t) => t.status !== "archived");
  const byId = new Map(vis.map((t) => [t.id, t]));
  const kids = new Map<string, Thread[]>();
  for (const t of vis) {
    if (t.parentThreadId && byId.has(t.parentThreadId)) {
      const arr = kids.get(t.parentThreadId) ?? [];
      arr.push(t);
      kids.set(t.parentThreadId, arr);
    }
  }
  const out: Thread[] = [];
  for (const b of branches) {
    for (const t of vis) {
      if (t.branchId !== b.id) continue;
      if (t.parentThreadId && byId.has(t.parentThreadId)) continue;
      out.push(t);
      for (const k of [...(kids.get(t.id) ?? [])].reverse()) out.push(k);
    }
  }
  return out;
}

// 删除后焦点：展示序里紧挨着上面的存活项，无上面则取下面，都没有返回 ""。
export function neighborAfterDelete(order: Thread[], drop: Set<string>, deletedId: string): string {
  const idx = order.findIndex((t) => t.id === deletedId);
  if (idx < 0) return "";
  for (let i = idx - 1; i >= 0; i--) {
    if (!drop.has(order[i].id)) return order[i].id;
  }
  for (let i = idx + 1; i < order.length; i++) {
    if (!drop.has(order[i].id)) return order[i].id;
  }
  return "";
}

// 本地级联摘除：删 Thread 时其子孙 SubThread 一并摘除（后端同样级联删并逐条发 thread.deleted，SSE 只是兜底）。
export function collectSubtreeIds(all: Thread[], rootId: string): Set<string> {
  const drop = new Set<string>([rootId]);
  let grown = true;
  while (grown) {
    grown = false;
    for (const t of all) {
      if (t.parentThreadId && drop.has(t.parentThreadId) && !drop.has(t.id)) {
        drop.add(t.id);
        grown = true;
      }
    }
  }
  return drop;
}
