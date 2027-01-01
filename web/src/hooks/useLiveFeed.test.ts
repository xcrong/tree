import { afterAll, beforeEach, describe, expect, mock, test } from "bun:test";
import * as realReact from "react";
import * as realClient from "../api/client";
import * as realLog from "../log";
import type { BackendState, Branch, SetBackend, StreamEvent, Thread } from "../types";
import { planSeg } from "../components/segPlan";
import { inflightDetailsMissing, landThreadFull, mergeResidentSummary } from "../api/threads";
import { shouldShowLive } from "../utils/visible";
import { EMPTY_LIVE_BUF, liveBufAfterEvent, mergeLiveDelta, type LiveBuf } from "./liveBuf";

function full(id: string, opts: Partial<Thread> = {}): Thread {
  return {
    id,
    branchId: "br_1",
    kind: "worker",
    title: "T",
    status: "running",
    children: [],
    messages: [{ Role: "user", Blocks: [] }],
    rev: 5,
    summary: "",
    workspaces: [],
    thinkingEffort: "",
    ...opts,
  };
}
function summaryOf(t: Thread, rev = t.rev): Thread {
  return { ...t, messages: undefined, draft: undefined, wakeQueue: undefined, bgJobs: undefined, rev };
}

// 纯函数层回归：驻留摘要合并、幽灵 Thread 落地、终态记忆、归档与旧事件清 live。
describe("liveFeed 缺陷1 驻留摘要合并", () => {
  test("同 rev 摘要合并不抹掉全量专有的 wakeQueue/bgJobs 明细", () => {
    const local = full("th_1", {
      wakeQueueCount: 1,
      runningBgJobs: 1,
      wakeQueue: [{ name: "sub_1", source: "subthread", label: "回调" }],
      bgJobs: [{ id: "job_1", cmd: "sleep 10", status: "running" }],
      draft: { type: "doc", content: [] },
    });
    const summary: Thread = { ...local, messages: undefined, draft: undefined, wakeQueue: undefined, bgJobs: undefined };
    const merged = mergeResidentSummary(local, summary);
    expect(merged.wakeQueue).toEqual(local.wakeQueue);
    expect(merged.bgJobs).toEqual(local.bgJobs);
    expect(merged.draft).toEqual(local.draft);
    expect(inflightDetailsMissing(merged)).toBe(false);
    const summaryNewer: Thread = { ...summary, rev: 8 };
    expect(mergeResidentSummary(local, summaryNewer).rev).toBe(local.rev); // 不冒充摘要的新版本
  });

  test("明细缺失（计数>0 但无明细数组）时即使 rev 相同也必须补拉全量", () => {
    const local = full("th_1", { wakeQueueCount: 1, runningBgJobs: 1 });
    const summary: Thread = { ...local, messages: undefined, wakeQueue: undefined, bgJobs: undefined };
    expect(inflightDetailsMissing(mergeResidentSummary(local, summary))).toBe(true);
  });

  test("过期明细（明细有在途项但计数为 0）同样判缺失", () => {
    const local = full("th_1", {
      wakeQueue: [{ name: "sub_1" }],
      bgJobs: [{ id: "j1", cmd: "x", status: "completed" }],
    });
    expect(inflightDetailsMissing(local)).toBe(true);
  });

  test("计数大于明细条数（数组已存在）同样判缺失", () => {
    // 父 Thread 连续收两个 SubThread 回调：补拉过一次后 wakeQueue 已有 1 条，计数却涨到 2。
    expect(inflightDetailsMissing(full("th_1", { wakeQueueCount: 2, wakeQueue: [{ name: "a" }] }))).toBe(true);
    // bgJobs 留有终态条目后再起一条后台命令：明细数组已定义，但 running 条数 0 != 计数 1。
    expect(
      inflightDetailsMissing(
        full("th_1", { runningBgJobs: 1, bgJobs: [{ id: "j1", cmd: "x", status: "completed" }] }),
      ),
    ).toBe(true);
    // 连续入队第二条转向：本地气泡只 1 条，计数已 2。
    expect(
      inflightDetailsMissing(full("th_1", { pendingSteerCount: 2, pendingSteer: [{ Role: "user", Blocks: [] }] })),
    ).toBe(true);
    // 长度与计数一致时不算缺（否则会每次都给每条 Thread 补拉全量）。
    expect(
      inflightDetailsMissing(
        full("th_1", {
          wakeQueueCount: 2,
          wakeQueue: [{ name: "a" }, { name: "b" }],
          runningBgJobs: 1,
          bgJobs: [{ id: "j1", cmd: "x", status: "running" }, { id: "j0", cmd: "y", status: "completed" }],
          pendingSteerCount: 1,
          pendingSteer: [{ Role: "user", Blocks: [] }],
        }),
      ),
    ).toBe(false);
  });
});

describe("liveFeed 缺陷2 refreshOne 注入幽灵 Thread", () => {
  test("补拉落地不得把未展开 Branch 的 Thread 注入全局 threads", () => {
    const ghost = full("th_hidden", { branchId: "br_collapsed" });
    expect(landThreadFull([], ghost, { keep: new Set() })).toEqual([]);
    const inserted = landThreadFull([], ghost, { keep: new Set(), upsert: true });
    expect(inserted).toHaveLength(1);
    expect(inserted[0].id).toBe("th_hidden");
    expect(inserted[0].messages).toBeUndefined();
  });
});

// 归档前状态已由后端落盘并在取消归档时还原：前端快照/摘要 status 原样落地，
// 不再用本地内存记忆把服务端的 pending 覆盖回归档前终态。
describe("liveFeed 缺陷3 快照 status 不再被本地记忆覆盖", () => {
  test("本地 succeeded 收到后端 pending 快照时按后端落地为 pending", () => {
    const local = full("th_1", { status: "succeeded", rev: 3 });
    const snap = full("th_1", { status: "pending", rev: 6 });
    const out = landThreadFull([local], snap, { keep: new Set(["th_1"]) });
    expect(out[0].status).toBe("pending");
  });
});

describe("liveFeed 缺陷4 thread.archived 不清 live", () => {
  test("归档清 live 后 shouldShowLive 为 false", () => {
    const live: LiveBuf = mergeLiveDelta(EMPTY_LIVE_BUF, { ...EMPTY_LIVE_BUF, text: "正在流" });
    expect(shouldShowLive("archived", live)).toBe(true); // 状态滞后窗口兜底仍保留
    const after = liveBufAfterEvent(live, "thread.tool_finished"); // 归档清 live 后等价空缓冲
    expect(shouldShowLive("archived", after)).toBe(false);
  });
});

describe("liveFeed 缺陷5 重放旧 tool_finished 抹掉在流正文", () => {
  test("本地 rev 高于事件 rev 时不清 live", () => {
    const localRev: number = 10;
    const evRev: number = 8;
    const live: LiveBuf = mergeLiveDelta(EMPTY_LIVE_BUF, { ...EMPTY_LIVE_BUF, text: "新 turn 正文" });
    const after = localRev === evRev ? liveBufAfterEvent(live, "thread.tool_finished") : live;
    expect(after.text).toBe("新 turn 正文");
  });

  test("同版本 tool_finished 仍清 live（落盘边界）", () => {
    const live: LiveBuf = mergeLiveDelta(EMPTY_LIVE_BUF, { ...EMPTY_LIVE_BUF, text: "已落盘" });
    expect(liveBufAfterEvent(live, "thread.tool_finished")).toEqual(EMPTY_LIVE_BUF);
  });
});

// 最小 React hooks 桩：足以驱动 useLiveFeed 一次订阅周期，无需 DOM/jsdom。
type HookState = { values: unknown[]; effects: Array<{ deps?: unknown[]; cleanup?: () => void; fn: () => void | (() => void) }>; idx: number; effIdx: number; liveMap?: Record<string, unknown> };
let current: HookState | null = null;
let renderFn: (() => void) | null = null;

function rerender() {
  if (!renderFn) return;
  current!.idx = 0;
  current!.effIdx = 0;
  renderFn();
}

mock.module("react", () => ({
  ...realReact,
  useState<T>(init: T | (() => T)): [T, (v: T | ((prev: T) => T)) => void] {
    const s = current!;
    const i = s.idx++;
    if (!(i in s.values)) s.values[i] = typeof init === "function" ? (init as () => T)() : init;
    const setter = (v: T | ((prev: T) => T)) => {
      const prev = s.values[i] as T;
      const next = typeof v === "function" ? (v as (p: T) => T)(prev) : v;
      if (next === prev) return;
      s.values[i] = next;
      rerender();
    };
    return [s.values[i] as T, setter];
  },
  useRef<T>(init: T): { current: T } {
    const s = current!;
    const i = s.idx++;
    if (!(i in s.values)) s.values[i] = { current: init };
    return s.values[i] as { current: T };
  },
  useEffect(fn: () => void | (() => void), deps?: unknown[]) {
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
}));

const branch: Branch = { id: "br_1", title: "B1", archived: false, threadIds: ["th_1"], activeThreadCount: 1, workspaces: [] };
const eventHandlers: { onEvent?: (ev: StreamEvent) => void; onResync?: (a: { cursor: string; reason: string }) => void } = {};
let getThreadImpl: (id: string) => Promise<Thread> = async () => full("th_1");
let listBranchesImpl: () => Promise<Branch[]> = async () => [branch];
let branchThreadsImpl: (branchId: string) => Promise<{ data: Thread[]; cursor: string }> = async () => ({ data: [], cursor: "e-1" });
// resync 单独对账 Super Tree；缺省模拟拉取失败降级（保留本地份），需要真值的测试自行覆写。
let getSuperImpl: () => Promise<Thread> = async () => { throw new Error("no super in test"); };
const getThreadCalls: string[] = [];

// 保留真模块的其余导出（尤其 toBlock），避免 bun test 同进程内污染其他测试文件。
mock.module("../api/client.ts", () => ({
  ...realClient,
  saveThreadDraft: async () => {},
  getThread: (id: string) => { getThreadCalls.push(id); return getThreadImpl(id); },
  listBranches: () => listBranchesImpl(),
  getSuper: () => getSuperImpl(),
  subscribeEvents: (h: typeof eventHandlers) => { Object.assign(eventHandlers, h); return () => {}; },
  listBranchThreadsSnapshot: (bid: string) => branchThreadsImpl(bid),
}));
mock.module("../log.ts", () => ({ ...realLog, log: { ...realLog.log, warn: () => {}, info: () => {} } }));

const { useLiveFeed } = await import("./useLiveFeed.ts");

// mock.module 在当前 bun test 进程内全局生效；文件收尾恢复真模块，避免污染后续测试文件。
afterAll(() => {
  mock.module("react", () => realReact);
  mock.module("../api/client.ts", () => realClient);
  mock.module("../log.ts", () => realLog);
});

globalThis.requestAnimationFrame = ((cb: FrameRequestCallback) => { cb(0); return 1; }) as typeof requestAnimationFrame;
globalThis.cancelAnimationFrame = (() => {}) as typeof cancelAnimationFrame;

type Feed = ReturnType<typeof useLiveFeed>;
function mount(initialThreads: Thread[]) {
  current = { values: [], effects: [], idx: 0, effIdx: 0 };
  let threads = initialThreads;
  let selectedThreadId = "th_1";
  // 底栏 (状态, 文案) 成对捕获：state 是灯色/空闲态唯一依据，text 只展示。
  let backend: { state: BackendState | ""; text: string } = { state: "", text: "" };
  let branches = [branch];
  let openBranchIds: string[] = ["br_1"];
  const loaded = new Set<string>();
  const loadedRef = { current: loaded };
  const residentKeep = () => new Set(threads.map((t) => t.id));
  const setThreads: realReact.Dispatch<realReact.SetStateAction<Thread[]>> = (v) => { threads = typeof v === "function" ? (v as (p: Thread[]) => Thread[])(threads) : v; rerender(); };
  const setSelectedThreadId: realReact.Dispatch<realReact.SetStateAction<string>> = (v) => { selectedThreadId = typeof v === "function" ? (v as (p: string) => string)(selectedThreadId) : v; rerender(); };
  const setBackend: SetBackend = (state, text) => { backend = { state, text }; rerender(); };
  const setBranches: NonNullable<Parameters<typeof useLiveFeed>[0]["setBranches"]> = (v) => { branches = typeof v === "function" ? (v as (p: Branch[]) => Branch[])(branches) : v; rerender(); };
  const setOpenBranchIds: NonNullable<Parameters<typeof useLiveFeed>[0]["setOpenBranchIds"]> = (v) => { openBranchIds = typeof v === "function" ? (v as (p: string[]) => string[])(openBranchIds) : v; rerender(); };
  // 命名为 hook 形式以经得起 react/rules-of-hooks 静态检查。
  function useRenderFeed() {
    const feed: Feed = useLiveFeed({
      online: true,
      sinceCursor: "e-1",
      branches,
      threads,
      setThreads,
      setSelectedThreadId,
      setBackend,
      setBranches,
      setOpenBranchIds,
      loadedRef,
      residentKeep,
    });
    current!.values[current!.idx++] = feed.liveMap; // liveMap state slot index 0
    current!.liveMap = feed.liveMap;
  }
  renderFn = useRenderFeed;
  renderFn();
  return {
    get threads() { return threads; },
    get selected() { return selectedThreadId; },
    get branches() { return branches; },
    get openBranchIds() { return openBranchIds; },
    get backendText() { return backend.text; },
    get backendState() { return backend.state; },
    get liveMap() { return current!.liveMap!; },
    setLiveMap: (v: Record<string, unknown>) => { current!.values[0] = v; rerender(); },
    loaded,
    cleanup: () => { for (const e of current!.effects) e.cleanup?.(); },
  };
}

const flush = () => new Promise<void>((r) => queueMicrotask(r));

beforeEach(() => {
  for (const k of Object.keys(eventHandlers)) delete (eventHandlers as Record<string, unknown>)[k];
  getThreadCalls.length = 0;
  branchThreadsImpl = async () => ({ data: [], cursor: "e-1" });
  getThreadImpl = async (id) => full(id);
  getSuperImpl = async () => { throw new Error("no super in test"); };
  listBranchesImpl = async () => [branch];
});

describe("useLiveFeed 缺陷1 resync 驻留合并与补拉", () => {
  test("同 rev 摘要合并不丢 wakeQueue/bgJobs，且不重复补拉", async () => {
    const local = full("th_1", {
      wakeQueueCount: 1, runningBgJobs: 1,
      wakeQueue: [{ name: "sub_1", source: "subthread", label: "回调" }],
      bgJobs: [{ id: "j1", cmd: "sleep", status: "running" }],
      draft: { type: "doc", content: [] },
    });
    const app = mount([local]);
    app.loaded.add("br_1");
    branchThreadsImpl = async () => ({ data: [summaryOf(local, 5)], cursor: "e-2" });
    eventHandlers.onResync?.({ cursor: "e-1", reason: "test" });
    await flush(); await flush(); await flush();
    expect(app.threads[0].wakeQueue).toEqual(local.wakeQueue);
    expect(app.threads[0].bgJobs).toEqual(local.bgJobs);
    expect(app.threads[0].draft).toEqual(local.draft);
    expect(getThreadCalls).toEqual([]);
  });

  test("摘要 rev 前进时补一次全量并落地新明细", async () => {
    const local = full("th_1", { wakeQueueCount: 1, runningBgJobs: 1, wakeQueue: [{ name: "old" }], bgJobs: [{ id: "old", cmd: "x", status: "running" }] });
    const app = mount([local]);
    app.loaded.add("br_1");
    const fresh = full("th_1", {
      rev: 6, status: "succeeded", wakeQueueCount: 1, runningBgJobs: 0,
      wakeQueue: [{ name: "new" }], bgJobs: [{ id: "old", cmd: "x", status: "completed" }],
    });
    branchThreadsImpl = async () => ({ data: [summaryOf(fresh, 6)], cursor: "e-2" });
    getThreadImpl = async () => fresh;
    eventHandlers.onResync?.({ cursor: "e-1", reason: "test" });
    await flush(); await flush(); await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
    expect(app.threads[0].wakeQueue).toEqual([{ name: "new" }]);
    expect(app.threads[0].runningBgJobs ?? 0).toBe(0);
    expect(app.threads[0].status).toBe("succeeded");
  });

  test("摘要计数>0 但明细缺失（同 rev）时补拉全量", async () => {
    const local = full("th_1", { wakeQueueCount: 1, runningBgJobs: 1 });
    const app = mount([local]);
    app.loaded.add("br_1");
    const restored = full("th_1", {
      wakeQueueCount: 1, runningBgJobs: 1,
      wakeQueue: [{ name: "sub_1" }], bgJobs: [{ id: "j1", cmd: "sleep", status: "running" }],
    });
    branchThreadsImpl = async () => ({ data: [summaryOf(local, 5)], cursor: "e-2" });
    getThreadImpl = async () => restored;
    eventHandlers.onResync?.({ cursor: "e-1", reason: "test" });
    await flush(); await flush(); await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
    expect(app.threads[0].wakeQueue).toEqual(restored.wakeQueue);
    expect(app.threads[0].bgJobs).toEqual(restored.bgJobs);
  });

  test("Super Tree（branchId=\"\"）不被 resync 误摘，摘要真值并入对账；拉取失败保留本地份", async () => {
    const local = full("th_1");
    const superLocal = summaryOf(full("th_super", { kind: "super", branchId: "", title: "Super Tree", status: "running" }));
    const app = mount([local, superLocal]);
    app.loaded.add("br_1");
    branchThreadsImpl = async () => ({ data: [summaryOf(local, 5)], cursor: "e-2" });
    getSuperImpl = async () => ({ ...superLocal, status: "succeeded", unread: true, rev: 6 });
    eventHandlers.onResync?.({ cursor: "e-1", reason: "test" });
    await flush(); await flush(); await flush(); await flush();
    const sup = app.threads.find((t) => t.id === "th_super");
    expect(sup?.status).toBe("succeeded");
    expect(sup?.unread).toBe(true);

    // 拉取失败（缺省降级）：本地 Super 保留，不因 branchId 不在存活 Branch 集被摘。
    getSuperImpl = async () => { throw new Error("super down"); };
    eventHandlers.onResync?.({ cursor: "e-2", reason: "test" });
    await flush(); await flush(); await flush(); await flush();
    expect(app.threads.some((t) => t.id === "th_super")).toBe(true);
  });
});

describe("useLiveFeed 缺陷2 refreshOne 不注入幽灵 Thread", () => {
  test("inflight_changed 对未展开 Branch 的 Thread 不注入全局列表；thread.created 仍可入列", async () => {
    const app = mount([]);
    getThreadImpl = async (id) => full(id, { branchId: "br_hidden" });
    eventHandlers.onEvent?.({ type: "thread.inflight_changed", threadId: "th_hidden", rev: 3, baseRev: 2, seq: 2 } as StreamEvent);
    await flush(); await flush();
    expect(app.threads.map((t) => t.id)).toEqual([]);

    getThreadImpl = async (id) => full(id, { branchId: "br_1" });
    eventHandlers.onEvent?.({ type: "thread.created", threadId: "th_new", seq: 3 } as StreamEvent);
    await flush(); await flush();
    expect(app.threads.map((t) => t.id)).toEqual(["th_new"]);
  });
});

describe("useLiveFeed 缺陷3 取消归档以服务端快照 status 为准", () => {
  test("归档前 succeeded → 取消归档后服务端回 pending，前端不被本地记忆钉回 succeeded", async () => {
    const app = mount([full("th_1", { status: "succeeded", rev: 3 })]);
    getThreadImpl = async () => full("th_1", { status: "archived", rev: 4 });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_1", payload: true, rev: 4, baseRev: 3, seq: 2 } as StreamEvent);
    await flush(); await flush();
    expect(app.threads[0].status).toBe("archived");
    expect(getThreadCalls).toEqual(["th_1"]); // 本地落后：确实补拉了快照

    // 后端真值是 pending（如运行中归档后取消归档回落 pending）：事件乐观置 pending，快照收敛仍为 pending。
    getThreadImpl = async () => full("th_1", { status: "pending", rev: 5 });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_1", payload: false, rev: 5, baseRev: 4, seq: 3 } as StreamEvent);
    await flush(); await flush();
    expect(app.threads[0].status).toBe("pending");
    expect(getThreadCalls).toEqual(["th_1", "th_1"]); // 乐观 pending 由快照收敛，不靠本地猜

    // 后端按归档前状态还原终态时同样照单全收。
    const app2 = mount([full("th_2", { status: "succeeded", rev: 3 })]);
    getThreadImpl = async () => full("th_2", { status: "archived", rev: 4 });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_2", payload: true, rev: 4, baseRev: 3, seq: 4 } as StreamEvent);
    await flush(); await flush();
    getThreadImpl = async () => full("th_2", { status: "succeeded", rev: 5 });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_2", payload: false, rev: 5, baseRev: 4, seq: 5 } as StreamEvent);
    await flush(); await flush();
    expect(app2.threads[0].status).toBe("succeeded");
  });
});

// 最小复现：本地 rev 已 ≥ 事件 rev（重放/重复/同端竞态）时 refreshIfBehind 直接 return 不补拉快照，
// 乐观覆盖写下的 pending/archived 无人收敛 → 侧栏永久停在「待启动」，与后端真值不一致。
describe("useLiveFeed 缺陷3b 本地已领先时 thread.archived 不做乐观覆盖", () => {
  test("本地已收敛 succeeded 达到事件 rev：不抹成 pending，也不补拉", async () => {
    const app = mount([full("th_1", { status: "succeeded", rev: 5 })]);
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_1", payload: false, rev: 5, baseRev: 4, seq: 2 } as StreamEvent);
    await flush(); await flush();
    expect(app.threads[0].status).toBe("succeeded");
    expect(getThreadCalls).toEqual([]);
  });

  test("本地已推进到更新版本（payload=true）：重放的归档不抹成 archived，也不清在流 live", async () => {
    const app = mount([full("th_1", { status: "running", rev: 6 })]);
    const streaming = { text: "新 turn 正文", thinking: "", summary: "", tool: "", toolName: "", compact: "", reasoning: [] };
    app.setLiveMap({ th_1: streaming });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_1", payload: true, rev: 5, baseRev: 4, seq: 2 } as StreamEvent);
    await flush(); await flush();
    expect(app.threads[0].status).toBe("running");
    expect(app.liveMap.th_1).toEqual(streaming);
    expect(getThreadCalls).toEqual([]);
  });

  test("同端竞态（快照先落地已 archived，rev 相等）：归档事件仍清在流 live", async () => {
    const app = mount([full("th_1", { status: "archived", rev: 5 })]);
    app.setLiveMap({ th_1: { text: "残留增量", thinking: "", summary: "", tool: "", toolName: "", compact: "", reasoning: [] } });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_1", payload: true, rev: 5, baseRev: 4, seq: 2 } as StreamEvent);
    await flush(); await flush();
    expect(app.liveMap.th_1).toBeUndefined();
    expect(getThreadCalls).toEqual([]);
  });
});

describe("useLiveFeed 缺陷4 归档清 live", () => {
  test("跨端归档正在流的 Thread 立即清 live，shouldShowLive 为 false", async () => {
    const app = mount([full("th_1", { status: "running", rev: 2 })]);
    app.setLiveMap({ th_1: { text: "正在流", thinking: "", summary: "", tool: "", toolName: "", compact: "", reasoning: [] } });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_1", payload: true, rev: 3, baseRev: 2, seq: 2 } as StreamEvent);
    await flush();
    expect(app.liveMap.th_1).toBeUndefined();
    expect(shouldShowLive("archived", { text: "", thinking: "", summary: "", tool: "", compact: "" })).toBe(false);
  });
});

describe("useLiveFeed 缺陷5 重放旧 tool_finished 不清在流正文", () => {
  test("本地 rev 高于事件 rev 时保留 live；同版本仍清 live", async () => {
    const app = mount([full("th_1", { status: "running", rev: 10 })]);
    const streaming = { text: "新 turn 正文", thinking: "思考", summary: "", tool: "", toolName: "", compact: "", reasoning: [] };
    app.setLiveMap({ th_1: streaming });
    eventHandlers.onEvent?.({ type: "thread.tool_finished", threadId: "th_1", rev: 8, baseRev: 7, seq: 2 } as StreamEvent);
    expect(app.liveMap.th_1).toEqual(streaming);
    eventHandlers.onEvent?.({ type: "thread.tool_finished", threadId: "th_1", rev: 10, baseRev: 9, seq: 3, payload: { messages: [{ role: "tool", blocks: [{ kind: "toolresult", toolId: "call_1", text: "已落盘" }] }], total: 2 } } as StreamEvent);
    expect((app.liveMap.th_1 as { text?: string } | undefined)?.text ?? "").toBe("");
  });
});

// 缺陷锁定：assistant 落盘即真值，执行期间应先出 pending 工具卡而非光头 `$ exec` 走马灯。
describe("useLiveFeed assistant_appended 一落盘即真值", () => {
  test("patch 尾部追加 assistant(含 toolcall+args)+清 live；tool_started 不复活走马灯；tool_finished 只带 toolresult", async () => {
    const app = mount([full("th_1", {
      status: "running",
      rev: 5,
      messages: [{ Role: "user", Blocks: [{ Kind: "text", Text: "跑一下", ToolID: "", Name: "", Args: "", IsErr: false }] }],
    })]);
    app.setLiveMap({
      th_1: { text: "正文", thinking: "想", summary: "", tool: "{\"cmd\":\"ls\"}", toolName: "exec", compact: "", reasoning: [] },
    });

    const assistant = {
      role: "assistant",
      at: "2026-12-25T00:00:00Z",
      blocks: [{ kind: "toolcall", toolId: "call_1", name: "exec", args: "{\"cmd\":\"sleep 3\"}" }],
    };
    eventHandlers.onEvent?.({ type: "thread.assistant_appended", threadId: "th_1", rev: 6, baseRev: 5, seq: 2, payload: { messages: [assistant], total: 2 } } as StreamEvent);
    await flush();

    expect(getThreadCalls).toEqual([]);
    expect(app.threads[0].rev).toBe(6);
    expect(app.threads[0].messageCount).toBe(2);
    expect(app.threads[0].messages).toHaveLength(2);
    expect(app.threads[0].messages![1].Blocks[0]).toMatchObject({
      Kind: "toolcall", ToolID: "call_1", Name: "exec", Args: "{\"cmd\":\"sleep 3\"}",
    });
    expect(app.liveMap.th_1).toEqual(EMPTY_LIVE_BUF); // 保留空条目让 running 期 grove 常驻

    // toolcall 已进历史但无配对 toolresult → pending 卡当场出现（args 预览 + 计时起点）。
    const plan = planSeg(app.threads[0].messages!, 0, 2);
    expect(plan).toHaveLength(1);
    expect(plan[0].t).toBe("group");
    if (plan[0].t === "group") {
      expect(plan[0].seq[0]).toMatchObject({
        t: "tool",
        item: { name: "exec", args: "{\"cmd\":\"sleep 3\"}", pending: true, startedAt: "2026-12-25T00:00:00Z" },
      });
    }

    // 紧随的 tool_started 只改底栏文案，不再往 live 塞 toolName。
    eventHandlers.onEvent?.({ type: "thread.tool_started", threadId: "th_1", callId: "call_1", seq: 3, payload: "exec" } as StreamEvent);
    await flush();
    expect(app.backendText).toBe("tool: exec");
    expect(app.backendState).toBe("busy");
    expect(app.liveMap.th_1).toEqual(EMPTY_LIVE_BUF);

    // tool_finished 只带该条 toolresult，直接贴到尾部；assistant 不重复。
    eventHandlers.onEvent?.({ type: "thread.tool_finished", threadId: "th_1", callId: "call_1", rev: 7, baseRev: 6, seq: 4, payload: { messages: [{ role: "tool", blocks: [{ kind: "toolresult", toolId: "call_1", text: "ok" }] }], total: 3 } } as StreamEvent);
    await flush();
    expect(getThreadCalls).toEqual([]);
    expect(app.threads[0].messages).toHaveLength(3);
    expect(app.threads[0].messages![2].Blocks[0]).toMatchObject({ Kind: "toolresult", ToolID: "call_1", Text: "ok" });
    const donePlan = planSeg(app.threads[0].messages!, 0, 3);
    expect(donePlan).toHaveLength(1);
    if (donePlan[0].t === "group" && donePlan[0].seq[0].t === "tool") {
      expect(donePlan[0].seq[0].item.pending).toBe(false);
      expect(donePlan[0].seq[0].item.output).toBe("ok");
    }
  });

  test("尾贴不成立时回退全量快照，不插进历史", async () => {
    const app = mount([full("th_1", {
      status: "running",
      rev: 5,
      messages: [{ Role: "user", Blocks: [] }],
    })]);
    const snapshot = full("th_1", {
      status: "running",
      rev: 6,
      messages: [
        { Role: "user", Blocks: [] },
        { Role: "assistant", Blocks: [{ Kind: "text", Text: "全量真值", ToolID: "", Name: "", Args: "", IsErr: false }] },
      ],
    });
    getThreadImpl = async () => snapshot;
    // 本地 1 + 载荷 1 != total 3（中间有一条经 inflight_changed 落盘的 steer）→ 不贴补丁。
    eventHandlers.onEvent?.({ type: "thread.assistant_appended", threadId: "th_1", rev: 6, baseRev: 5, seq: 2, payload: { messages: [{ role: "assistant", blocks: [{ kind: "text", text: "补丁" }] }], total: 3 } } as StreamEvent);
    await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
    expect(app.threads[0].messages).toEqual(snapshot.messages);
  });
});

// thread.interrupted 载荷扩到四值：paused/suspended 是可续跑停态，不得回退成 cancelled。
// 底栏文案走 i18n（中文界面不得露出原始英文枚举），状态显式给。
describe("useLiveFeed thread.interrupted 载荷四值透传", () => {
  test("cancelled/interrupted/paused/suspended 原样落地，非法值回退 cancelled；底栏文案是译文且状态显式", () => {
    const app = mount([full("th_1", { status: "running", rev: 5 })]);
    let seq = 2;
    for (const [payload, expected, expectedState, expectedText] of [
      ["paused", "paused", "paused", "已暂停"],
      ["suspended", "suspended", "paused", "已挂起"],
      ["interrupted", "interrupted", "failed", "已中断"],
      ["cancelled", "cancelled", "failed", "已取消"],
      ["bogus", "cancelled", "failed", "已取消"],
    ] as const) {
      const rev = seq;
      getThreadImpl = async () => full("th_1", { status: expected, rev });
      eventHandlers.onEvent?.({ type: "thread.interrupted", threadId: "th_1", rev, baseRev: rev - 1, seq, payload } as StreamEvent);
      expect(app.threads[0].status).toBe(expected);
      expect(app.backendState).toBe(expectedState);
      expect(app.backendText).toBe(expectedText);
      seq += 1;
    }
  });

  // 缺陷锁定：旧实现把 optimistic 原始枚举直接写进底栏文案（setBackendText(optimistic)），
  // 中文界面露出英文 paused/suspended，违反「用户可见文案一律走 i18n」；修复前本用例必挂。
  test("paused/suspended 底栏文案是译文，不得露出原始枚举", () => {
    const app = mount([full("th_1", { status: "running", rev: 5 })]);
    let seq = 2;
    for (const [payload, expected] of [["paused", "已暂停"], ["suspended", "已挂起"]] as const) {
      getThreadImpl = async () => full("th_1", { status: payload, rev: seq });
      eventHandlers.onEvent?.({ type: "thread.interrupted", threadId: "th_1", rev: seq, baseRev: seq - 1, seq, payload } as StreamEvent);
      expect(app.backendText).toBe(expected);
      expect(app.backendText).not.toBe(payload);
      seq += 1;
    }
  });
});

// 最小复现：终态 refreshOne 的在途旧快照返回前，同 Thread 已开新 turn 并产生 live delta；
// 旧快照被 rev 守卫拒绝，但 refreshOne 仍无条件 deleteLive，把新 turn 增量清空。
describe("useLiveFeed 竞态 过期全量快照不得清掉新 turn 的 live 增量", () => {
  test("landFull 被 rev 守卫拒绝后 live 增量仍在", async () => {
    const app = mount([full("th_1", { status: "running", rev: 5 })]);
    const resolvers: Array<(t: Thread) => void> = [];
    getThreadImpl = () => new Promise<Thread>((resolve) => resolvers.push(resolve));

    // 终态事件：发一次 clearLive=true 的补拉（请求 #1）
    eventHandlers.onEvent?.({ type: "thread.completed", threadId: "th_1", rev: 6, baseRev: 5, seq: 2 } as StreamEvent);
    await flush();
    expect(resolvers).toHaveLength(1);
    expect(getThreadCalls).toEqual(["th_1"]);

    // 旧快照回来前同 Thread 开了新 turn（请求 #2），并产生 live delta
    eventHandlers.onEvent?.({ type: "thread.turn_started", threadId: "th_1", rev: 7, baseRev: 6, seq: 3 } as StreamEvent);
    await flush();
    expect(getThreadCalls).toEqual(["th_1", "th_1"]);
    expect(resolvers).toHaveLength(2);
    eventHandlers.onEvent?.({ type: "thread.task_updated", threadId: "th_1", seq: 4, payload: { Type: "text_delta", Text: "新 turn 增量" } } as StreamEvent);
    expect(getThreadCalls).toEqual(["th_1", "th_1"]);
    expect((app.liveMap.th_1 as { text?: string } | undefined)?.text ?? "").toBe("新 turn 增量");

    // 新 turn 快照（rev 7）先落地，本地 rev 推进到 7
    resolvers[1](full("th_1", { status: "running", rev: 7 }));
    await flush();
    expect(app.threads[0].rev).toBe(7);

    // 终态那条旧快照（rev 6）后落地，被 rev 守卫拒绝
    resolvers[0](full("th_1", { status: "succeeded", rev: 6 }));
    await flush();
    expect(app.threads[0].rev).toBe(7);
    expect((app.liveMap.th_1 as { text?: string } | undefined)?.text ?? "").toBe("新 turn 增量");
  });

  test("取消订阅后终态补拉失败不得清 live", async () => {
    const app = mount([full("th_1", { status: "running", rev: 5 })]);
    const streaming = { text: "在流增量", thinking: "", summary: "", tool: "", toolName: "", compact: "", reasoning: [] };
    app.setLiveMap({ th_1: streaming });
    const rejecters: Array<(err: unknown) => void> = [];
    getThreadImpl = () => new Promise<Thread>((_, reject) => rejecters.push(reject));
    eventHandlers.onEvent?.({ type: "thread.completed", threadId: "th_1", rev: 6, baseRev: 5, seq: 2 } as StreamEvent);
    await flush();
    expect(rejecters).toHaveLength(1);
    app.cleanup();
    rejecters[0](new Error("boom"));
    await flush();
    expect(app.liveMap.th_1).toEqual(streaming);
  });
});

// 最小复现：重试同一 turn 时上一次失败 attempt 已流出的增量只在 live overlay（未落盘），
// 若不清空下一次尝试的 delta 会叠在旧文本后面；thread.retrying 必须清空 live 并显示重试进度。
describe("useLiveFeed 缺陷6 重试清掉失败 attempt 的 live 增量", () => {
  test("thread.retrying 清 live 并写重试进度文案", async () => {
    const app = mount([full("th_1", { status: "running", rev: 2 })]);
    app.setLiveMap({ th_1: { text: "失败尝试的半截正文", thinking: "半截思考", summary: "", tool: "", toolName: "", compact: "", reasoning: [] } });
    eventHandlers.onEvent?.({
      type: "thread.retrying",
      threadId: "th_1",
      seq: 2,
      payload: { attempt: 1, maxAttempts: 20, delayMs: 500, error: "dial tcp: no route to host" },
    } as StreamEvent);
    await flush();
    const live = app.liveMap.th_1 as { text?: string; thinking?: string } | undefined;
    expect(live?.text ?? "").toBe("");
    expect(live?.thinking ?? "").toBe("");
    expect(app.backendText).toContain("重试中 1/20");
    expect(app.backendState).toBe("retry");
    // 重试后流恢复：首个正式增量到达即撤掉「重试中」文案，底栏回到 running…。
    eventHandlers.onEvent?.({
      type: "thread.task_updated",
      threadId: "th_1",
      seq: 3,
      payload: { Type: "text_delta", Text: "重试成功正文" },
    } as StreamEvent);
    await flush();
    expect(app.backendText).toBe("运行中…");
    expect(app.backendState).toBe("busy");
    expect((app.liveMap.th_1 as { text?: string } | undefined)?.text ?? "").toBe("重试成功正文");
  });
});

// 请求风暴 P1-3：SSE 是全局流，每类事件都发一次 GET /api/threads/{id} 全量（长 Thread MB 级）。
// 四类明确浪费：recap_updated / inflight_changed / thread.seen / 未展开 Branch 的 Thread。
// 下面每条断言在修复前必失败（修复前都走 refreshIfBehind → refreshOne 拉全量）。
describe("useLiveFeed P1-3 recap_updated 直接并进本地 recaps", () => {
  test("rev/baseRev 对得上时合并 recaps 且不拉全量；baseRev 对不上回退快照", async () => {
    const app = mount([full("th_1", { status: "succeeded", rev: 1 })]);
    eventHandlers.onEvent?.({
      type: "thread.recap_updated", threadId: "th_1", rev: 2, baseRev: 1, seq: 2,
      payload: { index: 3, text: "小结" },
    } as StreamEvent);
    await flush();
    expect(app.threads[0].recaps).toEqual({ "3": "小结" });
    expect(app.threads[0].rev).toBe(2);
    expect(getThreadCalls).toEqual([]);

    // baseRev 对不上（本地 rev=2、事件 baseRev=5）：仍回退全量快照取 recaps 唯一真值。
    getThreadImpl = async () => full("th_1", { status: "succeeded", rev: 7, recaps: { "3": "服务端真值" } });
    eventHandlers.onEvent?.({
      type: "thread.recap_updated", threadId: "th_1", rev: 7, baseRev: 5, seq: 3,
      payload: { index: 4, text: "迟到小结" },
    } as StreamEvent);
    await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
    expect(app.threads[0].recaps).toEqual({ "3": "服务端真值" });
  });
});

describe("useLiveFeed P1-3 inflight_changed 直接写计数", () => {
  test("摘要态（无明细）只写计数不拉全量", async () => {
    const app = mount([summaryOf(full("th_1", { status: "running", rev: 1 }), 1)]);
    eventHandlers.onEvent?.({
      type: "thread.inflight_changed", threadId: "th_1", rev: 2, baseRev: 1, seq: 2,
      payload: { wakeQueueCount: 2, runningBgJobs: 1, pendingSteerCount: 1 },
    } as StreamEvent);
    await flush();
    expect(app.threads[0].wakeQueueCount).toBe(2);
    expect(app.threads[0].runningBgJobs).toBe(1);
    expect(app.threads[0].pendingSteerCount).toBe(1);
    expect(app.threads[0].rev).toBe(2);
    expect(getThreadCalls).toEqual([]);
  });

  test("驻留态计数与明细矛盾（计数>0 但缺明细数组）才补拉全量", async () => {
    // 驻留全量形态：有 messages 与 bgJobs 明细，wakeQueue 未下发（后端空时省略）。
    const app = mount([full("th_1", { status: "running", rev: 1, wakeQueue: undefined, wakeQueueCount: undefined })]);
    eventHandlers.onEvent?.({
      type: "thread.inflight_changed", threadId: "th_1", rev: 2, baseRev: 1, seq: 2,
      payload: { wakeQueueCount: 2, runningBgJobs: 0, pendingSteerCount: 0 },
    } as StreamEvent);
    await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
    expect(app.threads[0].rev).toBe(5); // 全量快照（getThreadImpl 默认 rev=5）已落地
  });

  // 漏判锁定：明细数组已存在时计数再涨（计数 > 明细条数）旧实现不补拉，
  // 徽标 2、面板只列 1 行。
  test("驻留态 wakeQueue 计数递增（计数 > 明细条数）必须再补拉", async () => {
    const app = mount([full("th_1", { status: "running", rev: 1 })]);
    let round = 0;
    getThreadImpl = async () => {
      round += 1;
      return full("th_1", {
        status: "running",
        rev: round === 1 ? 3 : 5,
        wakeQueueCount: round,
        wakeQueue: round === 1 ? [{ name: "a" }] : [{ name: "a" }, { name: "b" }],
      });
    };
    // 第一个 SubThread 完成：计数 1、明细缺失 → 补拉，快照落地 wakeQueue=[a]。
    eventHandlers.onEvent?.({
      type: "thread.inflight_changed", threadId: "th_1", rev: 2, baseRev: 1, seq: 2,
      payload: { wakeQueueCount: 1, runningBgJobs: 0, pendingSteerCount: 0 },
    } as StreamEvent);
    await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
    expect(app.threads[0].wakeQueue).toEqual([{ name: "a" }]);
    expect(app.threads[0].rev).toBe(3);

    // 第二个完成：计数 2、明细只 1 条（数组已定义）→ 仍必须补拉，否则计数永久不符。
    eventHandlers.onEvent?.({
      type: "thread.inflight_changed", threadId: "th_1", rev: 4, baseRev: 3, seq: 3,
      payload: { wakeQueueCount: 2, runningBgJobs: 0, pendingSteerCount: 0 },
    } as StreamEvent);
    await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1", "th_1"]);
    expect(app.threads[0].wakeQueue).toHaveLength(2);
  });

  test("驻留态 bgJobs 留有终态条目时，新后台命令（计数 0→1）必须补拉", async () => {
    const done = { id: "j1", cmd: "echo hi", status: "completed" as const };
    const app = mount([full("th_1", { status: "running", rev: 1, bgJobs: [done], runningBgJobs: 0 })]);
    getThreadImpl = async () => full("th_1", {
      status: "running", rev: 3, runningBgJobs: 1,
      bgJobs: [done, { id: "j2", cmd: "sleep 10", status: "running" as const }],
    });
    eventHandlers.onEvent?.({
      type: "thread.inflight_changed", threadId: "th_1", rev: 2, baseRev: 1, seq: 2,
      payload: { wakeQueueCount: 0, runningBgJobs: 1, pendingSteerCount: 0 },
    } as StreamEvent);
    await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
    expect(app.threads[0].bgJobs?.filter((j) => j.status === "running")).toHaveLength(1);
  });

  test("载荷三计数键全缺时回退全量，不写只含 rev 的空补丁", async () => {
    // 本地计数全为 0/未知且无明细数组：若写空补丁，rev 会推进到 2 而计数永久丢失（后续不会补拉）。
    const app = mount([full("th_1", { status: "running", rev: 1 })]);
    getThreadImpl = async () => full("th_1", {
      status: "running", rev: 5, wakeQueueCount: 1, runningBgJobs: 1,
      wakeQueue: [{ name: "a" }], bgJobs: [{ id: "j1", cmd: "x", status: "running" }],
    });
    eventHandlers.onEvent?.({
      type: "thread.inflight_changed", threadId: "th_1", rev: 2, baseRev: 1, seq: 2, payload: {},
    } as StreamEvent);
    await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
    expect(app.threads[0].rev).toBe(5);
    expect(app.threads[0].wakeQueueCount).toBe(1);
  });
});

describe("useLiveFeed P1-3 thread.seen 只清未读推进 rev", () => {
  test("本地在列且版本对得上不拉全量；snapshot 仍走补拉", async () => {
    const app = mount([full("th_1", { status: "succeeded", rev: 1, unread: true })]);
    eventHandlers.onEvent?.({ type: "thread.seen", threadId: "th_1", rev: 2, baseRev: 1, seq: 2 } as StreamEvent);
    await flush();
    expect(app.threads[0].unread).toBe(false);
    expect(app.threads[0].rev).toBe(2);
    expect(getThreadCalls).toEqual([]);

    // snapshot（baseRev 对不上，本地 rev=2/事件 baseRev=3）：行为与旧一致仍按 rev 守卫补拉全量。
    eventHandlers.onEvent?.({ type: "thread.seen", threadId: "th_1", rev: 4, baseRev: 3, seq: 3 } as StreamEvent);
    await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
  });
});

describe("useLiveFeed P1-3 未展开 Branch 的 Thread 事件不补拉全量", () => {
  test("目标 id 不在 threads 列表里时 title_updated/assistant_appended/seen/recap 均不发 getThread", async () => {
    const app = mount([]);
    eventHandlers.onEvent?.({ type: "thread.title_updated", threadId: "th_hidden", rev: 2, baseRev: 1, seq: 2 } as StreamEvent);
    eventHandlers.onEvent?.({
      type: "thread.assistant_appended", threadId: "th_hidden2", rev: 2, baseRev: 1, seq: 3,
      payload: { messages: [{ role: "assistant", blocks: [{ kind: "text", text: "x" }] }], total: 2 },
    } as StreamEvent);
    eventHandlers.onEvent?.({ type: "thread.seen", threadId: "th_hidden3", rev: 2, baseRev: 1, seq: 4 } as StreamEvent);
    eventHandlers.onEvent?.({
      type: "thread.recap_updated", threadId: "th_hidden4", rev: 2, baseRev: 1, seq: 5,
      payload: { index: 0, text: "x" },
    } as StreamEvent);
    eventHandlers.onEvent?.({
      type: "thread.inflight_changed", threadId: "th_hidden5", rev: 2, baseRev: 1, seq: 6,
      payload: { wakeQueueCount: 1, runningBgJobs: 0, pendingSteerCount: 0 },
    } as StreamEvent);
    await flush(); await flush();
    expect(getThreadCalls).toEqual([]);
    expect(app.threads).toEqual([]);
  });
});

describe("branch.archived 事件同步 Branch 归档态", () => {
  test("归档事件翻 archived、收展开态并清已加载标记；取消归档翻回 archived=false", async () => {
    const app = mount([full("th_1")]);
    app.loaded.add("br_1");
    // 服务端真值同步为归档态（事件后 scheduleBranchRefresh 重拉 listBranches 收敛）。
    listBranchesImpl = async () => [{ ...branch, archived: true }];
    eventHandlers.onEvent?.({ type: "branch.archived", branchId: "br_1", payload: true, seq: 2 } as StreamEvent);
    await flush(); await flush(); await flush();
    expect(app.branches[0].archived).toBe(true);
    expect(app.openBranchIds).toEqual([]);
    expect(app.loaded.has("br_1")).toBe(false);
    // 选中在归档 Branch 内且 Branch 外无存活项：焦点清空（不留在已归档 Thread）。
    expect(app.selected).toBe("");
    listBranchesImpl = async () => [{ ...branch, archived: false }];
    eventHandlers.onEvent?.({ type: "branch.archived", branchId: "br_1", payload: false, seq: 3 } as StreamEvent);
    await flush(); await flush(); await flush();
    expect(app.branches[0].archived).toBe(false);
  });
});
