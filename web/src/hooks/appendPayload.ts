import type { Message } from "../types";
import { toBlock } from "../api/client";
import { asRecord, asString } from "../utils/asRecord";

// assistant_appended / tool_finished 增量载荷解析（后端 transport.AppendPayload，经 SSE 下发为小写键）。
// 合法即 {messages(1-2 条), total?}：messages 是本次落盘的 assistant 或 toolresult，
// total 是落盘后的总条数，仅当摘要计数（messageCount）用；对齐由 tail 条件 + per-thread rev 守卫把关。
// 非法/缺失回 null → 调用方拉全量。
export type AppendPayload = { messages: Message[]; total?: number };
// 增量消息的 blocks 走 client 边界同一个 toBlock（BlockKind 白名单唯一真源，含 compact/compact_progress）：
// 未知 kind 归 text，块形状与全量路径完全一致。
export function parseAppendPayload(payload: unknown): AppendPayload | null {
  const r = asRecord(payload);
  const rawMsgs = r.messages;
  const rawTotal = r.total;
  if (!Array.isArray(rawMsgs)) return null;
  if (rawMsgs.length === 0 || rawMsgs.length > 2) return null;
  const total = typeof rawTotal === "number" && Number.isInteger(rawTotal) && rawTotal >= 0 ? rawTotal : undefined;
  const messages: Message[] = [];
  for (const m of rawMsgs) {
    const mr = asRecord(m);
    const role = asString(mr.role);
    if (role !== "assistant" && role !== "tool" && role !== "user") return null;
    const blocksRaw = mr.blocks;
    if (!Array.isArray(blocksRaw)) return null;
    messages.push({
      Role: role as Message["Role"],
      Blocks: blocksRaw.map(toBlock),
      ...(() => {
        const at = mr.at;
        return typeof at === "string" && at !== "" ? { At: at } : {};
      })(),
    });
  }
  return { messages, ...(total !== undefined ? { total } : {}) };
}
