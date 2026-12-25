// liveBuf：流式增量缓冲纯逻辑（无 React/import 副作用），供 useLiveFeed 与单测共用。
type LiveReasoningKind = "reasoning" | "summary";

// 已结束的思考块：后端在思考块结束（reasoning_done / reasoning_summary_done）时带全量文本下发。
// 与 thinking/summary 的“当前走马灯”分离：落块后立即清走马灯字段，后续新思考重新攒。
interface LiveReasoningBlock {
  kind: LiveReasoningKind;
  text: string;
}

export interface LiveBuf {
  text: string;
  thinking: string;
  summary: string;
  tool: string;
  // 当前在流工具名（tool_args_delta 事件带 ToolName）：走马灯前缀显示，
  // 避免参数尾行看不出在跑谁；assistant_appended/turn 终态随全清退场。
  // tool_started 只清不设：工具参数真值在 assistant_appended 的 toolcall 块中，
  // 若在那里再写 toolName 会让已清过的光头 `$ exec` 走马灯复活。
  toolName: string;
  // 压缩暂停期的独立进度块：只由 compact_progress 增量累积，
  // compact_progress_done/压缩完成/终态时清除，不并入正文/思考。
  compact: string;
  // 已结束的思考块，按到达顺序渲染为 details.reasoning-block；assistant_appended/turn 终态随全清。
  reasoning: LiveReasoningBlock[];
}

export const EMPTY_LIVE_BUF: LiveBuf = {
  text: "",
  thinking: "",
  summary: "",
  tool: "",
  toolName: "",
  compact: "",
  reasoning: [],
};

// thinking/tool 只供走马灯取末行（≤200 码点），流式期间全文常驻只会让长 reasoning/tool_args
// 无界攒内存、每帧全量扫描；text/compact 是渲染数据源、summary 绑着判重口径，都不能截，故只有这两个字段留尾窗。
// 思考块结束后由 reasoning_done 的全量文本一次性接管，尾窗不影响最终折叠块内容。
const TAIL_WINDOW = 4096;

function tailWindow(s: string): string {
  // 窗口以最后一个非空白字符结尾，否则尾随超长空白独占窗口、走马灯为空且判重把新思考当已落盘。
  // 残余：按字符截窗不保证超长空白之前的行首 token 留存（>4096 连续空白后仅剩尾词的极端情形只剩外观差）。
  let end = s.length;
  while (end > 0 && /\s/.test(s[end - 1])) end--;
  let start = Math.max(0, end - TAIL_WINDOW);
  if (start < end) {
    const first = s.charCodeAt(start);
    // 截断点若落在代理对中间，首码元会是孤低位代理、渲染成乱码，跳过它。
    if (first >= 0xdc00 && first <= 0xdfff) start++;
  }
  return s.slice(start, end);
}

export function mergeLiveDelta(cur: LiveBuf, d: LiveBuf): LiveBuf {
  return {
    text: cur.text + d.text,
    thinking: tailWindow(cur.thinking + d.thinking),
    summary: cur.summary + d.summary,
    tool: tailWindow(cur.tool + d.tool),
    toolName: d.toolName || cur.toolName,
    compact: cur.compact + d.compact,
    reasoning: cur.reasoning ?? [],
  };
}

// 思考块结束：全量文本落成折叠块，当前走马灯清空（后续新思考从空串重新攒）。
export function liveBufAfterReasoningDone(
  cur: LiveBuf,
  kind: LiveReasoningKind,
  text: string,
): LiveBuf {
  if (text.trim() === "") return cur;
  return {
    ...cur,
    thinking: kind === "reasoning" ? "" : cur.thinking,
    summary: kind === "summary" ? "" : cur.summary,
    reasoning: [...(cur.reasoning ?? []), { kind, text }],
  };
}

const CLEAR_TYPES = new Set([
  "thread.assistant_appended",
  "thread.tool_finished",
  "thread.turn_started",
  "thread.completed",
  "thread.failed",
  "thread.interrupted",
]);

export function liveBufAfterEvent(cur: LiveBuf, type: string): LiveBuf {
  // tool_started 只清本轮 tool 参数与残留工具名，不清正文/思考：
  // assistant 已落盘即清过 live，名字由历史 toolcall 承载，不再由此复活走马灯。
  if (type === "thread.tool_started") return { ...cur, tool: "", toolName: "" };
  // 压缩进度是独立块：结束/压缩完成时只清它，不动正在流的正文/思考/工具。
  if (type === "compact.done" || type === "thread.compacted") return { ...cur, compact: "" };
  if (CLEAR_TYPES.has(type)) return { ...EMPTY_LIVE_BUF };
  return cur;
}
