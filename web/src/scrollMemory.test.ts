import { afterEach, beforeEach, describe, expect, test } from "bun:test";
import * as React from "react";
import {
  armCenterCard,
  consumePendingCenter,
  rememberEntryCard,
  restoreScrollTop,
  scrollSlot,
  takeEntryCard,
  useScrollMemory,
} from "./hooks/useScrollMemory";

// 复现：Thread 末尾新建终端再切回 Thread，阅读位置回到开头。
// 切去终端/改动 Tab 时 .scroll 连同 BlockStream 一起卸载、切回是全新节点（scrollTop=0），
// 故恢复槽位须随 Tab 在场切换走 id → "" → id，恢复 effect 才会重跑并落回离开位置；
// 只认 threadId 变化时槽位恒为同一 id，回到 Thread 不触发任何恢复。
describe("切去终端 Tab 再切回，Thread 阅读位置不丢", () => {
  test("槽位随在场切换：离开清空、回来恢复同一 Thread", () => {
    const onThread = scrollSlot("T1", true);
    const onTerminal = scrollSlot("T1", false);
    const backOnThread = scrollSlot("T1", true);
    expect(onThread).toBe("T1");
    expect(onTerminal).toBe("");
    expect(backOnThread).toBe("T1");
    // 相邻两态必须不同：同值时 React 不重跑 effect，位置就停在新节点的 0
    expect(onTerminal).not.toBe(onThread);
    expect(backOnThread).not.toBe(onTerminal);
  });

  test("在终端 Tab 里切 Thread：槽位保持空，切回 Thread 才落到新 Thread", () => {
    expect(scrollSlot("T2", false)).toBe("");
    expect(scrollSlot("T2", true)).toBe("T2");
    expect(scrollSlot("", true)).toBe("");
  });

  test("离开时在末尾（贴底），切回仍在末尾而不是开头", () => {
    const memo = { top: 9000, gap: 0, at: 1 };
    expect(restoreScrollTop(memo, 9000)).toBe(9000);
    // 离开后内容继续生长，贴底按距底距离重贴到新底
    expect(restoreScrollTop(memo, 12000)).toBe(12000);
    // 距底 100px 内仍按 gap 重贴，不被拽到绝对旧位置
    expect(restoreScrollTop({ top: 8900, gap: 100, at: 1 }, 12000)).toBe(11900);
  });

  test("离开时停在历史中间，切回原绝对位置；无记忆的新 Thread 直接到底", () => {
    expect(restoreScrollTop({ top: 3000, gap: 5000, at: 1 }, 9000)).toBe(3000);
    // 内容变短时 clamp 到当前底，不越界
    expect(restoreScrollTop({ top: 3000, gap: 5000, at: 1 }, 2000)).toBe(2000);
    expect(restoreScrollTop(undefined, 9000)).toBe(9000);
  });
});

// 回父定位：子→父时武装「把进入时的那张卡居中」——从 spawn 卡进入居中 spawn 卡、
// 从 done 卡进入居中 done 卡，两卡不互兜；恢复窗口里按卡 id 直接定位元素，
// 不走绝对 scrollTop（离屏段 content-visibility 估算高度 + 浏览器 anchoring 会把绝对位顶偏，实测无效）。
describe("回到父 Thread：居中进入时的那张卡（武装只消费一次）", () => {
  test("武装带入口类型消费一次，再消费为空", () => {
    armCenterCard("M1", "C1", "done");
    expect(consumePendingCenter("M1")).toEqual({ childId: "C1", kind: "done" });
    expect(consumePendingCenter("M1")).toBeUndefined();
  });

  test("错配槽位消费：陈旧武装被清，不落到别的线程上", () => {
    armCenterCard("M2", "C2", "spawn");
    expect(consumePendingCenter("M-OTHER")).toBeUndefined();
    expect(consumePendingCenter("M2")).toBeUndefined();
  });

  test("入口卡记忆：记哪张卡进入，回父时取哪张；错配子线程丢弃", () => {
    rememberEntryCard("M3", "C3", "spawn");
    expect(takeEntryCard("M3", "C3")).toBe("spawn");
    expect(takeEntryCard("M3", "C3")).toBeUndefined();
    rememberEntryCard("M4", "C4", "done");
    expect(takeEntryCard("M4", "C-OTHER")).toBeUndefined();
    expect(takeEntryCard("M4", "C4")).toBeUndefined();
  });
});

// 复现：Thread Tab 停在最底部（或历史中间），新建 Git/终端 Tab 再切回 Thread，位置回到最顶部。
// 恢复窗口内用户一滚动（滚轮/触摸/指针按下/翻页键）就让位：tookOverRef=true；
// 但「离开 Tab」时槽位变 "" 走了早退，prevSlotRef 还留着原 id、接管态没清，
// 切回同一 Thread 槽位又是同一 id，于是命中「已接管 → 跳过恢复」的短路，全新 .scroll
// 节点（scrollTop=0）无人落位，就停在最顶部。
// Bun 测试环境无 DOM/渲染器：注入最小 React dispatcher 驱动真实 hook 的状态机与 effect 注册/清理。
type ValueSlot = { value?: unknown };
type EffectSlot = { deps?: readonly unknown[]; destroy?: () => void };

function depsEqual(a: readonly unknown[] | undefined, b: readonly unknown[] | undefined): boolean {
  return !!a && !!b && a.length === b.length && a.every((v, i) => Object.is(v, b[i]));
}

const reactInternals = (
  React as unknown as {
    __CLIENT_INTERNALS_DO_NOT_USE_OR_WARN_USERS_THEY_CANNOT_UPGRADE: { H: unknown };
  }
).__CLIENT_INTERNALS_DO_NOT_USE_OR_WARN_USERS_THEY_CANNOT_UPGRADE;

class FakeScroller {
  scrollTop = 0;
  scrollHeight = 5000;
  clientHeight = 500;
  private listeners = new Map<string, Set<(e: unknown) => void>>();
  addEventListener(type: string, fn: (e: unknown) => void): void {
    const set = this.listeners.get(type) ?? new Set<(e: unknown) => void>();
    set.add(fn);
    this.listeners.set(type, set);
  }
  removeEventListener(type: string, fn: (e: unknown) => void): void {
    this.listeners.get(type)?.delete(fn);
  }
  dispatchScroll(): void {
    for (const fn of this.listeners.get("scroll") ?? []) fn({});
  }
}

class FakeWindow {
  private listeners = new Map<string, Set<(e: unknown) => void>>();
  private timers = new Map<number, () => void>();
  private seq = 0;
  addEventListener(type: string, fn: (e: unknown) => void): void {
    const set = this.listeners.get(type) ?? new Set<(e: unknown) => void>();
    set.add(fn);
    this.listeners.set(type, set);
  }
  removeEventListener(type: string, fn: (e: unknown) => void): void {
    this.listeners.get(type)?.delete(fn);
  }
  dispatch(type: string, ev: unknown = {}): void {
    for (const fn of this.listeners.get(type) ?? []) fn(ev);
  }
  // 只登记不真正计时：恢复窗口超时不在本用例范围，留着定时器会拖住测试进程。
  setTimeout(fn: () => void): number {
    const id = ++this.seq;
    this.timers.set(id, fn);
    return id;
  }
  clearTimeout(id: number): void {
    this.timers.delete(id);
  }
}

let win: FakeWindow;
let rafSeq = 0;
let rafQueue = new Map<number, () => void>();

function flushRaf(): void {
  const cbs = [...rafQueue.values()];
  rafQueue = new Map();
  for (const cb of cbs) cb();
}

function memoryStorage(seed: Record<string, string>): {
  getItem(k: string): string | null;
  setItem(k: string, v: string): void;
} {
  const map = new Map(Object.entries(seed));
  return {
    getItem: (k) => map.get(k) ?? null,
    setItem: (k, v) => {
      map.set(k, v);
    },
  };
}

function makeScrollDriver() {
  const values: ValueSlot[] = [];
  const effects: EffectSlot[] = [];
  let vIdx = 0;
  let eIdx = 0;
  const scrollerRef: { current: HTMLElement | null } = { current: null };
  const runEffect = (create: () => (() => void) | void, deps?: readonly unknown[]) => {
    const slot = (effects[eIdx++] ??= {});
    if (depsEqual(slot.deps, deps)) return;
    slot.destroy?.();
    slot.deps = deps;
    slot.destroy = create() ?? undefined;
  };
  const dispatcher = {
    useRef<T>(init: T) {
      const slot = (values[vIdx++] ??= {});
      if (!("value" in slot)) slot.value = { current: init };
      return slot.value as { current: T };
    },
    useEffect(create: () => (() => void) | void, deps?: readonly unknown[]) {
      runEffect(create, deps);
    },
    useLayoutEffect(create: () => (() => void) | void, deps?: readonly unknown[]) {
      runEffect(create, deps);
    },
  };
  const prevDispatcher = reactInternals.H;
  const render = (scroller: FakeScroller | null, threadId: string, active: boolean, revision = "1") => {
    scrollerRef.current = scroller as unknown as HTMLElement | null;
    vIdx = 0;
    eIdx = 0;
    reactInternals.H = dispatcher;
    try {
      // 测试驱动直接注入 React dispatcher，没有组件壳，故局部豁免 rules-of-hooks。
      // oxlint-disable-next-line react-hooks/rules-of-hooks
      useScrollMemory(scrollerRef, threadId, active, revision);
    } finally {
      reactInternals.H = prevDispatcher;
    }
  };
  return { render };
}

beforeEach(() => {
  win = new FakeWindow();
  rafSeq = 0;
  rafQueue = new Map();
  const g = globalThis as Record<string, unknown>;
  g.window = win;
  g.requestAnimationFrame = (cb: () => void): number => {
    const id = ++rafSeq;
    rafQueue.set(id, cb);
    return id;
  };
  g.cancelAnimationFrame = (id: number): void => {
    rafQueue.delete(id);
  };
  g.MutationObserver = class {
    observe(): void { /* 内容变长驱动不在本用例范围：首帧同步 apply 即可断言落位 */ }
    disconnect(): void {}
  };
  g.ResizeObserver = g.MutationObserver;
  // 日志阈值拉到 error：滚动记忆走这份内存存储，同时免掉控制台/后端转发噪声。
  g.localStorage = memoryStorage({ "tree.logLevel": "error" });
});

afterEach(() => {
  const g = globalThis as Record<string, unknown>;
  for (const k of ["window", "requestAnimationFrame", "cancelAnimationFrame", "MutationObserver", "ResizeObserver", "localStorage"]) {
    delete g[k];
  }
});

// 让出恢复窗口（轮内用户一动手即接管），再把 el 当前位记进滚动记忆（贴底 gap=0 / 中间按绝对位）。
function takeOverAndRemember(el: FakeScroller, top: number): void {
  win.dispatch("wheel", { deltaY: -120 });
  el.scrollTop = top;
  el.dispatchScroll();
  flushRaf();
}

describe("新建 Git/终端 Tab 再切回 Thread：阅读位置不回到顶部", () => {
  test("离开前已在恢复窗口内滚动让位，切走再切回仍落回离开位置（贴底）", () => {
    const driver = makeScrollDriver();
    const onThread = new FakeScroller();
    onThread.scrollHeight = 5000;
    onThread.clientHeight = 500;
    onThread.scrollTop = 4500;
    driver.render(onThread, "T-tab-roundtrip-bottom", true);
    takeOverAndRemember(onThread, 4500);

    // 新建终端 Tab：Thread 视图卸载、槽位变空
    driver.render(null, "T-tab-roundtrip-bottom", false);
    // 切回 Thread：全新 .scroll 节点，scrollTop 天然 0
    const back = new FakeScroller();
    back.scrollHeight = 5000;
    back.clientHeight = 500;
    driver.render(back, "T-tab-roundtrip-bottom", true);
    expect(back.scrollTop).toBe(4500);

    // 再来一轮（读着读着又新建 Tab 切回）：接管态每轮都要作废，不只是一次性放行
    takeOverAndRemember(back, 4500);
    driver.render(null, "T-tab-roundtrip-bottom", false);
    const back2 = new FakeScroller();
    back2.scrollHeight = 5000;
    back2.clientHeight = 500;
    driver.render(back2, "T-tab-roundtrip-bottom", true);
    expect(back2.scrollTop).toBe(4500);
  });

  test("停在历史中间，切走再切回仍在原位置（不被拽到底）", () => {
    const driver = makeScrollDriver();
    const onThread = new FakeScroller();
    onThread.scrollHeight = 5000;
    onThread.clientHeight = 500;
    onThread.scrollTop = 3000;
    driver.render(onThread, "T-tab-roundtrip-mid", true);
    takeOverAndRemember(onThread, 3000);

    driver.render(null, "T-tab-roundtrip-mid", false);
    const back = new FakeScroller();
    back.scrollHeight = 5000;
    back.clientHeight = 500;
    driver.render(back, "T-tab-roundtrip-mid", true);
    expect(back.scrollTop).toBe(3000);
  });
});
