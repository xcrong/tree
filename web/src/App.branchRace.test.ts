import { afterAll, beforeEach, describe, expect, mock, test } from "bun:test";
import type { Branch, Thread } from "./types";

// 动态取真 react：同文件内的静态 import 会被本文件的 mock.module 绑定成桩自身。
const realReact = (import.meta as unknown as { require(id: string): typeof import("react") }).require("react");

// 最小 React hooks 桩：只驱动 App 的状态/effect 周期，通过 Sidebar props 读回 threads；
// 仅 mock 外部 react 包，业务模块全走真实现（fetch 边界用桩响应控制时序），
// 避免 bun test 同进程内 mock.module 对其它测试文件的静态 import 造成污染。
type HookState = {
  values: unknown[];
  effects: Array<{ deps?: unknown[]; cleanup?: () => void; fn: () => void | (() => void) }>;
  idx: number;
  effIdx: number;
};
let current: HookState | null = null;
let renderFn: (() => unknown) | null = null;

type SidebarProps = {
  threads?: Thread[];
  allThreads?: Thread[];
  branches?: Branch[];
  onToggleBranch?: (id: string) => Promise<void> | void;
  onDeleteBranch?: (id: string) => Promise<void> | void;
  [key: string]: unknown;
};
let sidebarProps: SidebarProps = {};

function captureSidebar(node: unknown) {
  if (!node || typeof node !== "object") return;
  const el = node as { type?: unknown; props?: { children?: unknown } };
  if (el.props && typeof el.props === "object" && "onToggleBranch" in el.props) sidebarProps = el.props as SidebarProps;
  const children = el.props?.children;
  if (Array.isArray(children)) for (const c of children) captureSidebar(c);
  else captureSidebar(children);
}

let renderCount = 0;
function rerender() {
  if (!renderFn) return;
  if (++renderCount > 100) throw new Error("render loop");
  current!.idx = 0;
  current!.effIdx = 0;
  captureSidebar(renderFn());
}

const active = () => current !== null;

mock.module("react", () => ({
  ...realReact,
  default: realReact,
  useState<T>(init: T | (() => T)): [T, (v: T | ((prev: T) => T)) => void] {
    if (!active()) return realReact.useState(init);
    const s = current!;
    const i = s.idx++;
    const slot = s.values[i] as { v: T; setter: (v: T | ((prev: T) => T)) => void } | undefined;
    if (!slot) {
      const created: { v: T; setter: (v: T | ((prev: T) => T)) => void } = {
        v: typeof init === "function" ? (init as () => T)() : init,
        setter: () => {},
      };
      created.setter = (v: T | ((prev: T) => T)) => {
        const prev = created.v;
        const next = typeof v === "function" ? (v as (p: T) => T)(prev) : v;
        if (next === prev) return;
        created.v = next;
        rerender();
      };
      s.values[i] = created;
    }
    const cur = s.values[i] as { v: T; setter: (v: T | ((prev: T) => T)) => void };
    return [cur.v, cur.setter];
  },
  useRef<T>(init: T): { current: T } {
    if (!active()) return realReact.useRef(init);
    const s = current!;
    const i = s.idx++;
    if (!(i in s.values)) s.values[i] = { current: init };
    return s.values[i] as { current: T };
  },
  useSyncExternalStore<T>(subscribe: (cb: () => void) => () => void, getSnapshot: () => T, getServerSnapshot?: () => T): T {
    if (!active()) return realReact.useSyncExternalStore(subscribe, getSnapshot, getServerSnapshot);
    // 桩只驱动单次挂载/重渲，不接订阅：直接读快照（App 的 useT 订阅 locale）。
    return getSnapshot();
  },
  useEffect(fn: () => void | (() => void), deps?: unknown[]) {
    if (!active()) return realReact.useEffect(fn, deps as never);
    const s = current!;
    const i = s.effIdx++;
    const prev = s.effects[i];
    const same = prev && deps && prev.deps && deps.length === prev.deps.length && deps.every((d, k) => Object.is(d, prev.deps![k]));
    if (same) return;
    prev?.cleanup?.();
    s.effects[i] = { deps, fn, cleanup: undefined };
    const cleanup = fn();
    if (typeof cleanup === "function") s.effects[i].cleanup = cleanup;
  },
  useLayoutEffect(fn: () => void | (() => void), deps?: unknown[]) {
    if (!active()) return realReact.useLayoutEffect(fn, deps as never);
    const s = current!;
    const i = s.effIdx++;
    const prev = s.effects[i];
    const same = prev && deps && prev.deps && deps.length === prev.deps.length && deps.every((d, k) => Object.is(d, prev.deps![k]));
    if (same) return;
    prev?.cleanup?.();
    s.effects[i] = { deps, fn, cleanup: undefined };
    const cleanup = fn();
    if (typeof cleanup === "function") s.effects[i].cleanup = cleanup;
  },
  useMemo<T>(fn: () => T, deps?: unknown[]): T {
    if (!active()) return realReact.useMemo(fn, deps as never);
    const s = current!;
    const i = s.idx++;
    const prev = s.values[i] as { v: T; deps?: unknown[] } | undefined;
    const same = prev && deps && prev.deps && deps.length === prev.deps.length && deps.every((d, k) => Object.is(d, prev.deps![k]));
    if (same) return prev!.v;
    const v = fn();
    s.values[i] = { v, deps };
    return v;
  },
  useCallback<T>(fn: T, deps?: unknown[]): T {
    if (!active()) return (realReact.useCallback as (fn: unknown, deps?: unknown[]) => unknown)(fn, deps) as T;
    const s = current!;
    const i = s.idx++;
    const prev = s.values[i] as { v: T; deps?: unknown[] } | undefined;
    const same = prev && deps && prev.deps && deps.length === prev.deps.length && deps.every((d, k) => Object.is(d, prev.deps![k]));
    if (same) return prev!.v;
    s.values[i] = { v: fn, deps };
    return fn;
  },
}));

const { default: App } = await import("./App.tsx");

afterAll(() => {
  current = null;
  renderFn = null;
  globalThis.fetch = prevFetch;
  globalThis.window = prevWindow;
  globalThis.document = prevDocument;
  globalThis.EventSource = prevEventSource;
  globalThis.localStorage = prevLocalStorage;
  globalThis.requestAnimationFrame = prevRaf;
  globalThis.cancelAnimationFrame = prevCancelRaf;
});

const branch: Branch = { id: "br_1", title: "B1", archived: false, threadIds: ["th_1"], activeThreadCount: 1, workspaces: [] };
const ghostRaw = {
  id: "th_1", branchId: "br_1", kind: "worker", title: "T", status: "pending",
  children: [], messages: [], rev: 1, summary: "", workspaces: [], thinkingEffort: "",
};

let resolveSnapshot: ((body: unknown) => void) | null = null;
let snapshotRequests = 0;
let deferredSnapshot = false;

const prevFetch = globalThis.fetch;
const prevWindow = globalThis.window;
const prevDocument = globalThis.document;
const prevEventSource = globalThis.EventSource;
const prevLocalStorage = globalThis.localStorage;
const prevRaf = globalThis.requestAnimationFrame;
const prevCancelRaf = globalThis.cancelAnimationFrame;

const jsonResponse = (body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json", "X-Event-Cursor": "e-1", ...headers } });

globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const url = typeof input === "string" ? input : input instanceof URL ? input.pathname : input.url;
  const path = url.startsWith("/") ? url : new URL(url).pathname;
  if (path === "/api/branches" && (init?.method ?? "GET") === "GET") return jsonResponse([branch]);
  if (path === "/api/branches/br_1/threads") {
    snapshotRequests++;
    if (!deferredSnapshot) return new Response(JSON.stringify({ error: "startup snapshot unavailable" }), { status: 500 });
    return new Promise<Response>((resolve) => { resolveSnapshot = (data) => resolve(jsonResponse(data)); });
  }
  if (path === "/api/branches/br_1" && init?.method === "DELETE") return new Response(null, { status: 204 });
  if (path === "/api/health") return jsonResponse({ ok: true });
  if (path === "/api/providers") return jsonResponse([]);
  if (path === "/api/config/defaults") return jsonResponse({});
  if (path === "/api/version") return jsonResponse({ hasUpdate: false });
  return new Response(JSON.stringify({ error: `unhandled ${init?.method ?? "GET"} ${path}` }), { status: 404 });
}) as typeof fetch;

globalThis.window = {
  matchMedia: () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }),
  history: { replaceState: () => {}, pushState: () => {} },
  location: { hash: "" },
  setTimeout: globalThis.setTimeout,
  clearTimeout: globalThis.clearTimeout,
  setInterval: globalThis.setInterval,
  clearInterval: globalThis.clearInterval,
  addEventListener: () => {},
  removeEventListener: () => {},
} as unknown as Window & typeof globalThis;
globalThis.document = {
  addEventListener: () => {},
  removeEventListener: () => {},
  querySelector: () => null,
} as unknown as Document;
class StubEventSource {
  addEventListener() {}
  removeEventListener() {}
  close() {}
}
globalThis.EventSource = StubEventSource as unknown as typeof EventSource;
globalThis.localStorage = {
  getItem: () => null,
  setItem: () => {},
  removeItem: () => {},
} as unknown as Storage;
globalThis.requestAnimationFrame = ((cb: FrameRequestCallback) => { cb(0); return 1; }) as typeof requestAnimationFrame;
globalThis.cancelAnimationFrame = (() => {}) as typeof cancelAnimationFrame;

function mountApp() {
  renderCount = 0;
  current = { values: [], effects: [], idx: 0, effIdx: 0 };
  renderFn = () => App();
  captureSidebar(renderFn());
}

const flush = () => new Promise<void>((r) => queueMicrotask(r));
const drain = async () => { for (let i = 0; i < 8; i++) await flush(); };

beforeEach(() => {
  resolveSnapshot = null;
  snapshotRequests = 0;
  deferredSnapshot = false;
  sidebarProps = {};
});

// 最小复现：展开 Branch 的 loadBranchThreads 在途期间删除该 Branch；
// 响应到达时不得把已删 Branch 的 Thread 重新插回形成幽灵行。
describe("App 竞态 在途展开响应不得复活已删 Branch", () => {
  test("loadBranchThreads 响应到达时 Branch 已删 → threads 无幽灵行", async () => {
    mountApp();
    // 等启动链完成（首个分支摘要失败，loadedRef 保持未加载，展开态为 br_1）
    for (let i = 0; i < 8; i++) await flush();
    expect(sidebarProps.branches?.map((b) => b.id)).toEqual(["br_1"]);
    expect(sidebarProps.allThreads ?? []).toEqual([]);

    // 先收起再展开，令本次展开真正发起 loadBranchThreads
    sidebarProps.onToggleBranch!("br_1");
    deferredSnapshot = true;
    void sidebarProps.onToggleBranch!("br_1");
    await flush();
    expect(snapshotRequests).toBe(2);
    expect(resolveSnapshot).not.toBeNull();

    // 展开请求在途时删掉 Branch（handleDeleteBranch 已按旧快照清 threads）
    sidebarProps.onDeleteBranch!("br_1");
    await drain();
    expect(sidebarProps.branches).toEqual([]);
    expect(sidebarProps.allThreads).toEqual([]);

    // 在途展开响应此时才回来
    resolveSnapshot!([ghostRaw]);
    await drain();
    expect(sidebarProps.allThreads ?? []).toEqual([]);
    expect(sidebarProps.threads ?? []).toEqual([]);
  });
});
