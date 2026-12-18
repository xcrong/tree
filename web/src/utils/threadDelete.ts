import type { Thread } from "../types";
import { collectSubtreeIds } from "../api/threads";

// 删除 Thread 的本地级联摘除：drop 集与 next 都以传入的“当前列表”为准。
// DELETE 返回后 state 里可能已被 SSE thread.deleted 摘掉部分条目，仍留着的是本地要补摘的部分；
// 删除期间并发新增的无关 Thread 不在子树内，会原样保留——用点击时的闭包快照整表回写做不到这点。
export function removeThreadSubtree(
  list: Thread[],
  rootId: string,
): { drop: Set<string>; next: Thread[] } {
  const drop = collectSubtreeIds(list, rootId);
  return { drop, next: list.filter((t) => !drop.has(t.id)) };
}
