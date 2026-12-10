import type { Branch, Thread } from "../types";
import { getThread } from "../api/client";

// 同 id 合并：已存在用新快照替换，不存在才追加。
// 新建 Thread 竞态下 SSE 先到与 POST 后到可能各追加一次，裸追加会同 id 进两条（见 threads.test.ts）。
export function upsertThread(list: Thread[], t: Thread): Thread[] {
  return list.some((x) => x.id === t.id) ? list.map((x) => (x.id === t.id ? t : x)) : [...list, t];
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
