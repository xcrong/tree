import { describe, expect, test } from "bun:test";
import {
  activateTab,
  addTerminal,
  closeTab,
  openDiff,
  parseTabsByThread,
  resolveThreadTabs,
  setThreadPanelOpen,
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

  test("panelOpen：旧数据无字段回 false，setThreadPanelOpen 只改目标 Thread，closeTab 保留开合态", () => {
    // 旧落盘数据没有 panelOpen 字段时解析为默认关，不因 undefined 误判开。
    const parsed = parseTabsByThread({
      A: { diff: false, terminals: [], nextTerminal: 1, active: "thread" },
      B: { diff: false, terminals: [], nextTerminal: 1, active: "thread", panelOpen: true },
    });
    expect(parsed.A.panelOpen).toBe(false);
    expect(parsed.B.panelOpen).toBe(true);
    expect(resolveThreadTabs(parsed, "missing").panelOpen).toBe(false);

    // 只改目标 Thread：A 开不影响 B，复位 A 也不影响 B。
    let store = setThreadPanelOpen(parsed, "A", true);
    expect(store.A.panelOpen).toBe(true);
    expect(store.B.panelOpen).toBe(true);
    store = setThreadPanelOpen(store, "A", false);
    expect(store.A.panelOpen).toBe(false);
    expect(store.B.panelOpen).toBe(true);
    expect(setThreadPanelOpen(store, "A", false)).toBe(store);

    // 关终端 Tab / 改动 Tab 都不能顺手关面板（面板开合与主区 Tab 彼此独立）。
    store = setThreadPanelOpen(store, "B", true);
    store = addTerminal(store, "B");
    store = closeTab(store, "B", "terminal:1");
    expect(store.B.panelOpen).toBe(true);
    store = openDiff(store, "B");
    store = closeTab(store, "B", "diff");
    expect(store.B.panelOpen).toBe(true);
  });
});
