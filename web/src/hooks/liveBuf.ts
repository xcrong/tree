// liveBuf：流式增量缓冲纯逻辑（无 React/import 副作用），供 useLiveFeed 与单测共用。
export interface LiveBuf {
  text: string;
  thinking: string;
  summary: string;
  tool: string;
  // 当前在流工具名（tool_started 事件带，SSE 的 tool_args_delta 也带 ToolName）：
  // 走马灯前缀显示，避免参数尾行看不出在跑谁；tool_finished/turn 终态随全清退场。
  toolName: string;
  // 压缩暂停期的独立进度块：只由 compact_progress 增量累积，
  // compact_progress_done/压缩完成/终态时清除，不并入正文/思考。
  compact: string;
}

export const EMPTY_LIVE_BUF: LiveBuf = { text: "", thinking: "", summary: "", tool: "", toolName: "", compact: "" };

export function mergeLiveDelta(cur: LiveBuf, d: LiveBuf): LiveBuf {
  return {
    text: cur.text + d.text,
    thinking: cur.thinking + d.thinking,
    summary: cur.summary + d.summary,
    tool: cur.tool + d.tool,
    toolName: d.toolName || cur.toolName,
    compact: cur.compact + d.compact,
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
  if (type === "thread.tool_started") return { ...cur, tool: "", toolName: "" };
  // 压缩进度是独立块：结束/压缩完成时只清它，不动正在流的正文/思考/工具。
  if (type === "compact.done" || type === "thread.compacted") return { ...cur, compact: "" };
  if (CLEAR_TYPES.has(type)) return { ...EMPTY_LIVE_BUF };
  return cur;
}
