import type { Status } from "../types";

// 归档前终态记忆：归档只是封存（archived），取消归档要恢复归档前终态（succeeded/failed 等），
// 不能一律打回 pending；App 本地归档与 useLiveFeed 的 thread.archived 事件两路共用同一份记忆。
const TERMINAL_STATUSES: ReadonlySet<Status> = new Set<Status>([
  "succeeded",
  "failed",
  "cancelled",
  "interrupted",
]);
const lastTerminal = new Map<string, Status>();

export function rememberTerminalStatus(id: string, status: Status): void {
  // 非终态（running/pending）说明新一轮已取代上次终态：旧记忆必须失效。
  // 否则跑中归档时 setStatus 因 archived 封存返回 (0,0)，cancelled 尾态不发事件，
  // 解归档就会把上一轮的 succeeded/failed 当归档前终态恢复，本地钉死在过期状态。
  if (TERMINAL_STATUSES.has(status)) lastTerminal.set(id, status);
  else if (status !== "archived") lastTerminal.delete(id);
}

export function forgetTerminalStatus(id: string): void {
  lastTerminal.delete(id);
}

// 取消归档的落地状态：有终态记忆恢复记忆；否则本地停在 archived 才回落 pending
// （不再无条件 pending：本地已被别的路径改成非归档态时保留现值）。
export function unarchivedStatus(id: string, current: Status): Status {
  const remembered = lastTerminal.get(id);
  if (remembered !== undefined) return remembered;
  return current === "archived" ? "pending" : current;
}

// 快照/摘要落地口径：后端取消归档会把 status 重置为 pending；本地已有该 Thread 终态记忆
// 且到达态恰为 pending 时恢复记忆（真实新态如 running/succeeded 等不拦截）。
export function preferTerminalStatus(id: string, incoming: Status): Status {
  if (incoming !== "pending") return incoming;
  return lastTerminal.get(id) ?? incoming;
}
