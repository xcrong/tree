import { describe, expect, test } from "bun:test";
import { hasVisibleContent, shouldShowLive } from "./visible";

// 加载动画串台回归：闲置Thread 靠 "\n"/空格残留就挂出小树林，
// 切 master↔worker 看着像每次多一条。门控必须用可见字符判，不能裸 !== ""。
describe("shouldShowLive", () => {
  test("running 恒挂，增量全空也转树林", () => {
    expect(
      shouldShowLive("running", { text: "", thinking: "", summary: "", tool: "", compact: "" }),
    ).toBe(true);
  });

  test("闲置 + 全空不挂", () => {
    expect(
      shouldShowLive("succeeded", { text: "", thinking: "", summary: "", tool: "", compact: "" }),
    ).toBe(false);
    expect(
      shouldShowLive("pending", { text: "", thinking: "", summary: "", tool: "", compact: "" }),
    ).toBe(false);
    expect(
      shouldShowLive(undefined, { text: "", thinking: "", summary: "", tool: "", compact: "" }),
    ).toBe(false);
  });

  test("闲置 + 纯空白不挂（前导换行是幽灵树林主因）", () => {
    // 旧门控 liveText !== "" 会把 "\n" 当真，挂出光秃秃的树林+格言
    expect(
      shouldShowLive("succeeded", { text: "\n", thinking: "  ", summary: "\n\n", tool: "", compact: "" }),
    ).toBe(false);
    expect(hasVisibleContent("\n")).toBe(false);
  });

  test("闲置 + 可见增量仍挂（状态滞后窗口兜底，不丢流式）", () => {
    expect(
      shouldShowLive("pending", { text: "正文", thinking: "", summary: "", tool: "", compact: "" }),
    ).toBe(true);
    expect(
      shouldShowLive("succeeded", { text: "", thinking: "", summary: "", tool: "$ cmd", compact: "" }),
    ).toBe(true);
    expect(
      shouldShowLive("succeeded", {
        text: "",
        thinking: "",
        summary: "",
        tool: "",
        compact: "",
        reasoning: [{ kind: "reasoning", text: "已结束的思考" }],
      }),
    ).toBe(true);
  });
});
