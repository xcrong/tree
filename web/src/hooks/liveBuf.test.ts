import { describe, expect, test } from "bun:test";
import { EMPTY_LIVE_BUF, liveBufAfterEvent, liveBufAfterReasoningDone, mergeLiveDelta, type LiveBuf } from "./liveBuf";

const delta = (p: Partial<LiveBuf>): LiveBuf => ({ ...EMPTY_LIVE_BUF, ...p });

describe("mergeLiveDelta", () => {
  test("四字段逐项拼接，返回新对象", () => {
    const cur = delta({ text: "A", thinking: "t1", summary: "s1", tool: "$x" });
    const next = mergeLiveDelta(cur, delta({ text: "B", thinking: "t2", summary: "s2", tool: "y" }));
    expect(next).toEqual({ text: "AB", thinking: "t1t2", summary: "s1s2", tool: "$xy", toolName: "", compact: "", reasoning: [] });
    expect(next).not.toBe(cur);
    expect(cur.text).toBe("A");
  });

  test("thinking/tool 只留最后 4096 码元，text/summary/compact 不截", () => {
    const long = "a".repeat(2000) + "b".repeat(3000);
    const next = mergeLiveDelta(
      EMPTY_LIVE_BUF,
      delta({ thinking: long, tool: long, text: long, summary: long, compact: long }),
    );
    const tail = "a".repeat(1096) + "b".repeat(3000);
    expect(next.thinking).toBe(tail);
    expect(next.tool).toBe(tail);
    expect(next.text).toBe(long);
    expect(next.summary).toBe(long);
    expect(next.compact).toBe(long);
  });

  test("尾窗截在代理对中间时丢掉孤低位代理", () => {
    const next = mergeLiveDelta(EMPTY_LIVE_BUF, delta({ thinking: "😀".repeat(3000) + "a" }));
    expect(next.thinking).toBe("😀".repeat(2047) + "a");
  });

  test("尾随超长换行不独占尾窗：窗口以最后一个非空白字符结尾", () => {
    const next = mergeLiveDelta(EMPTY_LIVE_BUF, delta({ thinking: "hello" + "\n".repeat(5000) }));
    expect(next.thinking).toBe("hello");
  });

  test("尾随超长空格不吞思考正文：新思考留在尾窗内不被判重跳过", () => {
    const next = mergeLiveDelta(EMPTY_LIVE_BUF, delta({ thinking: "UNRECORDED new thought" + " ".repeat(5000) }));
    expect(next.thinking).toBe("UNRECORDED new thought");
  });
});

describe("liveBufAfterReasoningDone", () => {
  test("全量思考落块并清空当前走马灯", () => {
    const cur = delta({ text: "正文", thinking: "走马灯尾窗", tool: "$cmd" });
    const next = liveBufAfterReasoningDone(cur, "reasoning", "完整思考");
    expect(next.reasoning).toEqual([{ kind: "reasoning", text: "完整思考" }]);
    expect(next.thinking).toBe("");
    expect(next.text).toBe("正文");
    expect(next.tool).toBe("$cmd");
  });

  test("多段思考依次落块，后续增量从头攒新的走马灯", () => {
    let buf = liveBufAfterReasoningDone(EMPTY_LIVE_BUF, "reasoning", "第一段");
    buf = mergeLiveDelta(buf, delta({ thinking: "第二段" }));
    expect(buf.thinking).toBe("第二段");
    expect(buf.reasoning).toEqual([{ kind: "reasoning", text: "第一段" }]);
    buf = liveBufAfterReasoningDone(buf, "reasoning", "第二段");
    expect(buf.thinking).toBe("");
    expect(buf.reasoning).toEqual([
      { kind: "reasoning", text: "第一段" },
      { kind: "reasoning", text: "第二段" },
    ]);
  });

  test("summary_done 同样落块，走马灯切到 summary 之外的字段", () => {
    const next = liveBufAfterReasoningDone(delta({ summary: "摘要尾窗" }), "summary", "完整摘要");
    expect(next.reasoning).toEqual([{ kind: "summary", text: "完整摘要" }]);
    expect(next.summary).toBe("");
  });
});

describe("liveBufAfterEvent", () => {
  test("tool_started 只清 tool 与 toolName，不清 text/thinking/summary/reasoning", () => {
    const cur = delta({ text: "A", thinking: "t", summary: "s", tool: "$cmd", toolName: "exec", reasoning: [{ kind: "reasoning", text: "想" }] });
    expect(liveBufAfterEvent(cur, "thread.tool_started")).toEqual({
      text: "A",
      thinking: "t",
      summary: "s",
      tool: "",
      toolName: "",
      compact: "",
      reasoning: [{ kind: "reasoning", text: "想" }],
    });
  });

  test("assistant_appended 落盘即全清（新对象，保留空值真值供 grove 常驻）", () => {
    const cur = delta({ text: "A", thinking: "t", summary: "s", tool: "$cmd", toolName: "exec" });
    const next = liveBufAfterEvent(cur, "thread.assistant_appended");
    expect(next).toEqual(EMPTY_LIVE_BUF);
    expect(next).not.toBe(cur);
    expect(next).not.toBe(EMPTY_LIVE_BUF);
  });

  test("tool_finished 全清（新对象）", () => {
    const cur = delta({ text: "A", thinking: "t", summary: "s", tool: "$cmd" });
    const next = liveBufAfterEvent(cur, "thread.tool_finished");
    expect(next).toEqual(EMPTY_LIVE_BUF);
    expect(next).not.toBe(cur);
    expect(next).not.toBe(EMPTY_LIVE_BUF);
  });

  test("turn_started/completed/failed/interrupted 全清，其余原样返回", () => {
    const cur = delta({ text: "A", reasoning: [{ kind: "reasoning", text: "想" }] });
    for (const t of ["thread.assistant_appended", "thread.turn_started", "thread.completed", "thread.failed", "thread.interrupted"]) {
      expect(liveBufAfterEvent(cur, t)).toEqual(EMPTY_LIVE_BUF);
    }
    expect(liveBufAfterEvent(cur, "thread.task_updated")).toBe(cur);
  });
});

// 截图序列复现：旧逻辑攒满整个 turn 不清，交接后 live 正文重复显示（A+B）。
describe("截图序列：落盘交接后不应残留已落盘正文", () => {
  test("merge A+thinking → tool_started → assistant_appended → tool_started → tool_finished → merge B，text 只剩 B", () => {
    let buf: LiveBuf = { ...EMPTY_LIVE_BUF };
    buf = mergeLiveDelta(buf, delta({ text: "A", thinking: "think-A", tool: "{\"cmd\":\"ls\"}", toolName: "exec" }));
    buf = liveBufAfterEvent(buf, "thread.tool_started");
    buf = liveBufAfterEvent(buf, "thread.assistant_appended");
    buf = liveBufAfterEvent(buf, "thread.tool_started");
    buf = liveBufAfterEvent(buf, "thread.tool_finished");
    buf = mergeLiveDelta(buf, delta({ text: "B" }));
    expect(buf.text).toBe("B");
    expect(buf.thinking).toBe("");
    expect(buf.tool).toBe("");
    expect(buf.toolName).toBe("");
  });
});
