// liveBuf：流式增量缓冲纯逻辑（无 React/import 副作用），供 useLiveFeed 与单测共用。
export interface LiveBuf {
  text: string;
  thinking: string;
  summary: string;
  tool: string;
}

export const EMPTY_LIVE_BUF: LiveBuf = { text: "", thinking: "", summary: "", tool: "" };

export function mergeLiveDelta(cur: LiveBuf, d: LiveBuf): LiveBuf {
  return {
    text: cur.text + d.text,
    thinking: cur.thinking + d.thinking,
    summary: cur.summary + d.summary,
    tool: cur.tool + d.tool,
  };
}

const CLEAR_TYPES = new Set([
  "thread.tool_finished",
  "thread.turn_started",
  "thread.completed",
  "thread.failed",
  "thread.interrupted",
]);

export function liveBufAfterEvent(cur: LiveBuf, type: string): LiveBuf {
  if (type === "thread.tool_started") return { ...cur, tool: "" };
  if (CLEAR_TYPES.has(type)) return { ...EMPTY_LIVE_BUF };
  return cur;
}
