import { afterEach, beforeEach, describe, expect, test } from "bun:test";
import * as React from "react";
import { useHoverPeek } from "./useHoverPeek";

// 复现两枚 useHoverPeek 实例（ContextTree / InflightBadge）同开时一次 Esc 的关闭语义。
// Bun 测试环境无 DOM 库，故用：1) 支持 stopImmediatePropagation 的假 document；
// 2) 注入 React 19 dispatcher 的最小 hook 驱动，真实跑 hook 的状态机与 effect 注册/清理。
type KeyListener = (e: FakeKeyEvent) => void;

class FakeKeyEvent {
  key = "Escape";
  isComposing = false;
  keyCode = 0;
  stopped = false;
  immediateStopped = false;
  stopPropagation() { this.stopped = true; }
  stopImmediatePropagation() { this.immediateStopped = true; }
  preventDefault() {}
}

class FakeDocument {
  private listeners = new Map<string, KeyListener[]>();
  addEventListener(type: string, fn: KeyListener) {
    const list = this.listeners.get(type) ?? [];
    list.push(fn);
    this.listeners.set(type, list);
  }
  removeEventListener(type: string, fn: KeyListener) {
    const list = this.listeners.get(type);
    if (!list) return;
    const idx = list.indexOf(fn);
    if (idx >= 0) list.splice(idx, 1);
  }
  listenerCount(type: string) { return this.listeners.get(type)?.length ?? 0; }
  pressEscape(init: Partial<FakeKeyEvent> = {}): FakeKeyEvent {
    const e = Object.assign(new FakeKeyEvent(), init);
    for (const fn of this.listeners.get("keydown") ?? []) {
      if (e.immediateStopped) break;
      fn(e);
    }
    return e;
  }
}

type ValueSlot = { value?: unknown; deps?: readonly unknown[] };
type EffectSlot = { deps?: readonly unknown[]; destroy?: () => void };

function depsEqual(a: readonly unknown[] | undefined, b: readonly unknown[] | undefined): boolean {
  return !!a && !!b && a.length === b.length && a.every((v, i) => Object.is(v, b[i]));
}

function mountHoverPeek() {
  const values: ValueSlot[] = [];
  const effects: EffectSlot[] = [];
  let idx = 0;
  let effectIdx = 0;
  let rerender: () => void = () => {};
  let peek!: ReturnType<typeof useHoverPeek>;
  const internals = (
    React as unknown as {
      __CLIENT_INTERNALS_DO_NOT_USE_OR_WARN_USERS_THEY_CANNOT_UPGRADE: { H: unknown };
    }
  ).__CLIENT_INTERNALS_DO_NOT_USE_OR_WARN_USERS_THEY_CANNOT_UPGRADE;
  const prevDispatcher = internals.H;
  const dispatcher = {
    useState<S>(init: S | (() => S)) {
      const slot = (values[idx++] ??= {});
      if (!("value" in slot)) slot.value = typeof init === "function" ? (init as () => S)() : init;
      const set = (next: S | ((prev: S) => S)) => {
        const prev = slot.value as S;
        const value = typeof next === "function" ? (next as (p: S) => S)(prev) : next;
        if (Object.is(prev, value)) return;
        slot.value = value;
        rerender();
      };
      return [slot.value as S, set] as const;
    },
    useRef<T>(init: T) {
      const slot = (values[idx++] ??= {});
      if (!("value" in slot)) slot.value = { current: init };
      return slot.value as { current: T };
    },
    useCallback(fn: (...args: never[]) => unknown, deps: readonly unknown[]) {
      const slot = (values[idx++] ??= {});
      if (!("value" in slot) || !depsEqual(slot.deps, deps)) {
        slot.value = fn;
        slot.deps = deps;
      }
      return slot.value as (...args: never[]) => unknown;
    },
    useEffect(create: () => (() => void) | void, deps?: readonly unknown[]) {
      const slot = (effects[effectIdx++] ??= {});
      if (depsEqual(slot.deps, deps)) return;
      slot.destroy?.();
      slot.deps = deps;
      slot.destroy = create() ?? undefined;
    },
  };
  function renderHook() {
    idx = 0;
    effectIdx = 0;
    internals.H = dispatcher;
    // 测试驱动直接注入 React dispatcher，没有组件函数壳，故局部豁免 rules-of-hooks。
    // oxlint-disable-next-line react-hooks/rules-of-hooks
    peek = useHoverPeek();
    internals.H = prevDispatcher;
  }
  rerender = renderHook;
  renderHook();
  return {
    get peek() { return peek; },
    unmount() {
      for (const effect of effects) effect.destroy?.();
    },
  };
}

let doc: FakeDocument;
beforeEach(() => {
  doc = new FakeDocument();
  (globalThis as { document?: unknown }).document = doc;
  (globalThis as { window?: unknown }).window = { setTimeout, clearTimeout };
});
afterEach(() => {
  delete (globalThis as { document?: unknown }).document;
  delete (globalThis as { window?: unknown }).window;
});

describe("useHoverPeek Esc 协调", () => {
  test("两面板同开按一次 Esc 只关栈顶（最近打开）的一个，第二次 Esc 才关另一个", () => {
    const a = mountHoverPeek();
    a.peek.onTogglePin();
    expect(a.peek.open).toBe(true);
    const b = mountHoverPeek();
    b.peek.onTogglePin();
    expect(b.peek.open).toBe(true);

    const ev = doc.pressEscape();
    expect(ev.immediateStopped).toBe(true);
    expect(b.peek.open).toBe(false);
    expect(a.peek.open).toBe(true);

    doc.pressEscape();
    expect(a.peek.open).toBe(false);
    expect(b.peek.open).toBe(false);
    expect(doc.listenerCount("keydown")).toBe(0);
  });

  test("IME 组字期（isComposing / keyCode 229）Esc 不关任何浮层", () => {
    const a = mountHoverPeek();
    a.peek.onTogglePin();
    const b = mountHoverPeek();
    b.peek.onTogglePin();

    doc.pressEscape({ isComposing: true });
    expect(a.peek.open).toBe(true);
    expect(b.peek.open).toBe(true);
    doc.pressEscape({ keyCode: 229 });
    expect(a.peek.open).toBe(true);
    expect(b.peek.open).toBe(true);

    doc.pressEscape();
    expect(b.peek.open).toBe(false);
    expect(a.peek.open).toBe(true);
  });

  test("先开的实例关掉再重开后成为栈顶，Esc 优先关它", () => {
    const a = mountHoverPeek();
    a.peek.onTogglePin();
    const b = mountHoverPeek();
    b.peek.onTogglePin();

    a.peek.onTogglePin(); // 先关 A，栈中只剩 B
    expect(a.peek.open).toBe(false);
    expect(b.peek.open).toBe(true);
    a.peek.onTogglePin(); // 再开 A，A 成为栈顶
    expect(a.peek.open).toBe(true);

    doc.pressEscape();
    expect(a.peek.open).toBe(false);
    expect(b.peek.open).toBe(true);
  });

  test("栈顶实例卸载后 Esc 落到剩余浮层，且监听不泄漏", () => {
    const a = mountHoverPeek();
    a.peek.onTogglePin();
    const b = mountHoverPeek();
    b.peek.onTogglePin();

    b.unmount();
    expect(doc.listenerCount("keydown")).toBe(1);

    doc.pressEscape();
    expect(a.peek.open).toBe(false);
    expect(doc.listenerCount("keydown")).toBe(0);
  });

  test("非 Esc 键不触发关闭", () => {
    const a = mountHoverPeek();
    a.peek.onTogglePin();
    const ev = doc.pressEscape({ key: "Enter" });
    expect(a.peek.open).toBe(true);
    expect(ev.immediateStopped).toBe(false);
  });
});
