import { toPendingAsk } from "../api/dto";
import type { PendingAsk } from "../types";
import { asRecord } from "../utils/asRecord";

// thread.ask_changed 载荷解析（纯函数）：{pendingAsk: {...}|null}。
// 返回 {pendingAsk} 表示认这条载荷（undefined=问题已回答/作废/中断，清除待答态）；
// 返回 null 表示不认（缺 pendingAsk 键、或非空但归一失败），调用方回退全量快照——
// pendingAsk 是唯一真值，半截问题绝不渲染成可点卡片。
export function askChangedPatch(payload: unknown): { pendingAsk: PendingAsk | undefined } | null {
  const ap = asRecord(payload);
  if (!("pendingAsk" in ap)) return null;
  if (ap.pendingAsk === null) return { pendingAsk: undefined };
  const pendingAsk = toPendingAsk(ap.pendingAsk);
  return pendingAsk !== undefined ? { pendingAsk } : null;
}
