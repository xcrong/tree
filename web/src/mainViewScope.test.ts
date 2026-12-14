import { describe, expect, test } from "bun:test";
import {
  activateTab,
  addTerminal,
  closeTab,
  openDiff,
  parseTabsByThread,
  resolveThreadTabs,
  withoutThreadTabs,
  type ThreadTabs,
} from "./utils/mainView";

// 覆盖 App.tsx 的派生口径：tabs = tabsByThread[selectedThreadId] ?? 默认（只有 Thread）。
describe("主视图动态 Tab 按Thread 隔离", () => {
  test("默认只有 Thread，切 Thread各自恢复自己的列表与选中", () => {
    let store: Record<string, ThreadTabs> = {};
    expect(resolveThreadTabs(store, "A").active).toBe("thread");
    expect(resolveThreadTabs(store, "A").terminals).toEqual([]);

    store = openDiff(store, "A");
    store = addTerminal(store, "A");
    expect(resolveThreadTabs(store, "A").diff).toBe(true);
    expect(resolveThreadTabs(store, "A").terminals).toEqual(["terminal:1"]);
    // B 无记忆，不能跟随 A 的动态 Tab
    expect(resolveThreadTabs(store, "B").active).toBe("thread");
    expect(resolveThreadTabs(store, "B").diff).toBe(false);
  });

  test("改动单例：重复点击只聚焦，关闭后可重建", () => {
    let store = openDiff({}, "A");
    store = activateTab(store, "A", "thread");
    const again = openDiff(store, "A");
    expect(again.A.diff).toBe(true);
    expect(again.A.active).toBe("diff");
    // 同态返回原引用，不额外重渲
    expect(openDiff(again, "A")).toBe(again);

    const closed = closeTab(again, "A", "diff");
    expect(closed.A.diff).toBe(false);
    expect(closed.A.active).toBe("thread");
    expect(openDiff(closed, "A").A.active).toBe("diff");
  });

  test("终端可多开逐个关闭，Thread 不可关，id 不复用", () => {
    let store = addTerminal({}, "A");
    store = addTerminal(store, "A");
    store = addTerminal(store, "A");
    expect(store.A.terminals).toEqual(["terminal:1", "terminal:2", "terminal:3"]);
    expect(store.A.active).toBe("terminal:3");
    expect(closeTab(store, "A", "thread")).toBe(store);

    store = activateTab(store, "A", "terminal:1");
    store = closeTab(store, "A", "terminal:1");
    expect(store.A.terminals).toEqual(["terminal:2", "terminal:3"]);
    expect(store.A.active).toBe("terminal:2");
    const added = addTerminal(store, "A").A.terminals;
    expect(added[added.length - 1]).toBe("terminal:4");
  });

  test("落盘脏数据过滤，删 Thread摘除记忆", () => {
    const parsed = parseTabsByThread({
      A: { diff: true, terminals: ["terminal:1", "terminal:1", "bad"], nextTerminal: 1, active: "nope" },
      B: "terminal",
      "": { diff: true, terminals: [], nextTerminal: 1, active: "thread" },
    });
    expect(Object.keys(parsed)).toEqual(["A"]);
    expect(parsed.A.terminals).toEqual(["terminal:1"]);
    expect(parsed.A.nextTerminal).toBe(2);
    expect(parsed.A.active).toBe("thread");

    let store = openDiff(parsed, "B");
    store = withoutThreadTabs(store, new Set(["B"]));
    expect(Object.keys(store)).toEqual(["A"]);
    expect(withoutThreadTabs(store, ["missing"])).toBe(store);
  });
});
