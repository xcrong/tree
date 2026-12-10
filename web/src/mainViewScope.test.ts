import { describe, expect, test } from "bun:test";
import {
  parseViewByThread,
  resolveMainView,
  withViewForThread,
  withoutThreadViews,
} from "./utils/mainView";

// 回归：会话 A 在 Thread，切到会话 B 开终端，切回 A 应还是 Thread（原来全局串台）。
// 覆盖 App.tsx 的派生口径：mainView = viewByThread[selectedThreadId] ?? "thread"。
describe("主视图 Tab 按会话隔离（Thread/改动/终端）", () => {
  test("A=Thread，切 B 开终端，切回 A 应还是 Thread", () => {
    let store: Record<string, "thread" | "diff" | "terminal"> = {};

    // 会话 A 打开 Thread
    let selected = "A";
    store = withViewForThread(store, selected, "thread");
    expect(resolveMainView(store, selected)).toBe("thread");

    // 切到会话 B（无记忆回落 thread，而不是跟随 A）
    selected = "B";
    expect(resolveMainView(store, selected)).toBe("thread");

    // 在 B 打开终端，只写 B 一项
    store = withViewForThread(store, selected, "terminal");
    expect(resolveMainView(store, selected)).toBe("terminal");

    // 切回 A：恢复 A 自己的 Thread，不被 B 污染
    selected = "A";
    expect(resolveMainView(store, selected)).toBe("thread");

    // 再切回 B：B 仍是 terminal
    selected = "B";
    expect(resolveMainView(store, selected)).toBe("terminal");
  });

  test("无记忆回落 thread，无选中回落 thread", () => {
    expect(resolveMainView({}, "new-thread")).toBe("thread");
    expect(resolveMainView({ A: "terminal" }, "")).toBe("thread");
  });

  test("脏数据不进记忆，删会话摘除记忆", () => {
    const parsed = parseViewByThread({ A: "terminal", B: "nope", C: 1, "": "thread" });
    expect(parsed).toEqual({ A: "terminal" });

    let store = withViewForThread({ A: "thread" }, "B", "terminal");
    store = withoutThreadViews(store, new Set(["B"]));
    expect(store).toEqual({ A: "thread" });
    // 无命中原样返回，不触发重渲
    expect(withoutThreadViews(store, ["missing"])).toBe(store);
  });
});
