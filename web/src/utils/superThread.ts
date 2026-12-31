// Super Tree（kind="super" 单例总管 Thread）的派生与过滤口径唯一真源。
// 它与普通 Thread 同住 threads 并集（SSE/驻留/选中全复用），但展示面只在侧栏置顶入口出现：
// 普通树/归档区/搜索/计数/收件箱一律先经 withoutSuperThreads 过滤，防重复出现与假计数。
import type { Thread } from "../types";

export function isSuperThread(t: Pick<Thread, "kind"> | undefined | null): boolean {
  return t?.kind === "super";
}

/** 并集里的 Super Tree 摘要（启动拉取失败降级时为 undefined，入口不渲染）。 */
export function findSuperThread(list: readonly Thread[]): Thread | undefined {
  return list.find((t) => isSuperThread(t));
}

/** 摘掉 Super Tree 的普通面列表（保持原序；无 super 时原样返回保引用）。 */
export function withoutSuperThreads(list: Thread[]): Thread[] {
  return list.some((t) => isSuperThread(t)) ? list.filter((t) => !isSuperThread(t)) : list;
}

/**
 * 置顶入口状态点分级（与收件箱/侧栏行同一注意力口径）：
 * needsUser/paused 紫（等你）优先，其次未读失败红、未读完成 accent 点，
 * 再其次 running 呼吸；已读终态/空闲不亮点（形态由大像素树本身表达）。
 */
export type SuperDot = "waiting" | "failed" | "unread" | "running" | null;

export function superDotOf(t: Pick<Thread, "status" | "unread" | "needsUser">): SuperDot {
  if (t.needsUser || t.status === "paused") return "waiting";
  if (t.unread && t.status === "failed") return "failed";
  if (t.unread) return "unread";
  if (t.status === "running") return "running";
  return null;
}
