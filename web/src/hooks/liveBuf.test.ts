import { describe, expect, test } from "bun:test";
import { EMPTY_LIVE_BUF, liveBufAfterEvent, mergeLiveDelta, type LiveBuf } from "./liveBuf";

const delta = (p: Partial<LiveBuf>): LiveBuf => ({ ...EMPTY_LIVE_BUF, ...p });

describe("mergeLiveDelta", () => {
  test("四字段逐项拼接，返回新对象", () => {
    const cur = delta({ text: "A", thinking: "t1", summary: "s1", tool: "$x" });
    const next = mergeLiveDelta(cur, delta({ text: "B", thinking: "t2", summary: "s2", tool: "y" }));
    expect(next).toEqual({ text: "AB", thinking: "t1t2", summary: "s1s2", tool: "$xy", toolName: "", compact: "" });
    expect(next).not.toBe(cur);
    expect(cur.text).toBe("A");
  });
});

describe("liveBufAfterEvent", () => {
  test("tool_started 只清 tool，不清 text/thinking/summary", () => {
    const cur = delta({ text: "A", thinking: "t", summary: "s", tool: "$cmd" });
    expect(liveBufAfterEvent(cur, "thread.tool_started")).toEqual({
      text: "A",
      thinking: "t",
      summary: "s",
      tool: "",
      toolName: "",
      compact: "",
    });
  });

  test("tool_finished 全清（新对象）", () => {
    const cur = delta({ text: "A", thinking: "t", summary: "s", tool: "$cmd" });
    const next = liveBufAfterEvent(cur, "thread.tool_finished");
    expect(next).toEqual(EMPTY_LIVE_BUF);
    expect(next).not.toBe(cur);
    expect(next).not.toBe(EMPTY_LIVE_BUF);
  });

  test("turn_started/completed/failed/interrupted 全清，其余原样返回", () => {
    const cur = delta({ text: "A" });
    for (const t of ["thread.turn_started", "thread.completed", "thread.failed", "thread.interrupted"]) {
      expect(liveBufAfterEvent(cur, t)).toEqual(EMPTY_LIVE_BUF);
    }
    expect(liveBufAfterEvent(cur, "thread.task_updated")).toBe(cur);
  });
});

// 截图序列复现：旧逻辑攒满整个 turn 不清，tool_finished 拉回历史后 live 正文重复显示（A+B）。
describe("截图序列：tool_finished 交接后不应残留已落盘正文", () => {
  test("merge A+thinking → tool_started → tool_finished → merge B，text 只剩 B", () => {
    let buf: LiveBuf = { ...EMPTY_LIVE_BUF };
    buf = mergeLiveDelta(buf, delta({ text: "A", thinking: "think-A" }));
    buf = liveBufAfterEvent(buf, "thread.tool_started");
    buf = liveBufAfterEvent(buf, "thread.tool_finished");
    buf = mergeLiveDelta(buf, delta({ text: "B" }));
    expect(buf.text).toBe("B");
    expect(buf.thinking).toBe("");
  });
});
