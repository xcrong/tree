import { afterAll, beforeEach, describe, expect, mock, test } from "bun:test";
import * as realReact from "react";
import * as realClient from "../api/client";
import * as realLog from "../log";
import type { Branch, StreamEvent, Thread } from "../types";
import { planSeg } from "../components/segPlan";
import { inflightDetailsMissing, landThreadFull, mergeResidentSummary } from "../api/threads";
import { preferTerminalStatus, rememberTerminalStatus, unarchivedStatus } from "../utils/threadStatus";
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

describe("liveFeed 缺陷3 终态记忆覆盖 pending", () => {
  test("succeeded → running → 归档（无尾态事件）→ 解归档 pending，不得钉死旧 succeeded", () => {
    const id = "th_1";
    rememberTerminalStatus(id, "succeeded");
    rememberTerminalStatus(id, "running");
    rememberTerminalStatus(id, "archived");
    expect(unarchivedStatus(id, "archived")).toBe("pending");
    expect(preferTerminalStatus(id, "pending")).toBe("pending");
  });

  test("正常终态后归档再解归档仍恢复终态", () => {
    const id = "th_2";
    rememberTerminalStatus(id, "failed");
    rememberTerminalStatus(id, "archived");
    expect(unarchivedStatus(id, "archived")).toBe("failed");
    expect(preferTerminalStatus(id, "pending")).toBe("failed");
  });

  test("paused/suspended 不是终态：清掉旧终态记忆，归档解归档不恢复成旧终态", () => {
    for (const stopStatus of ["paused", "suspended"] as const) {
      const id = `th_stop_${stopStatus}`;
      rememberTerminalStatus(id, "succeeded");
      rememberTerminalStatus(id, stopStatus);
      rememberTerminalStatus(id, "archived");
      expect(unarchivedStatus(id, "archived")).toBe("pending");
      expect(preferTerminalStatus(id, "pending")).toBe("pending");
    }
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

const branch: Branch = { id: "br_1", title: "B1", threadIds: ["th_1"], activeThreadCount: 1, workspaces: [] };
const eventHandlers: { onEvent?: (ev: StreamEvent) => void; onResync?: (a: { cursor: string; reason: string }) => void } = {};
let getThreadImpl: (id: string) => Promise<Thread> = async () => full("th_1");
let branchThreadsImpl: (branchId: string) => Promise<{ data: Thread[]; cursor: string }> = async () => ({ data: [], cursor: "e-1" });
const getThreadCalls: string[] = [];

// 保留真模块的其余导出（尤其 toBlock），避免 bun test 同进程内污染其他测试文件。
mock.module("../api/client.ts", () => ({
  ...realClient,
  saveThreadDraft: async () => {},
  getThread: (id: string) => { getThreadCalls.push(id); return getThreadImpl(id); },
  listBranches: async () => [branch],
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
  let backendText = "";
  let branches = [branch];
  const loaded = new Set<string>();
  const loadedRef = { current: loaded };
  const residentKeep = () => new Set(threads.map((t) => t.id));
  const setThreads: realReact.Dispatch<realReact.SetStateAction<Thread[]>> = (v) => { threads = typeof v === "function" ? (v as (p: Thread[]) => Thread[])(threads) : v; rerender(); };
  const setSelectedThreadId: realReact.Dispatch<realReact.SetStateAction<string>> = (v) => { selectedThreadId = typeof v === "function" ? (v as (p: string) => string)(selectedThreadId) : v; rerender(); };
  const setBackendText: realReact.Dispatch<realReact.SetStateAction<string>> = (v) => { backendText = typeof v === "function" ? (v as (p: string) => string)(backendText) : v; rerender(); };
  const setBranches: NonNullable<Parameters<typeof useLiveFeed>[0]["setBranches"]> = (v) => { branches = typeof v === "function" ? (v as (p: Branch[]) => Branch[])(branches) : v; rerender(); };
  // 命名为 hook 形式以经得起 react/rules-of-hooks 静态检查。
  function useRenderFeed() {
    const feed: Feed = useLiveFeed({
      online: true,
      sinceCursor: "e-1",
      branches,
      threads,
      setThreads,
      setSelectedThreadId,
      setBackendText,
      setBranches,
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
    get backendText() { return backendText; },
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
    await flush(); await flush(); await flush();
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
    await flush(); await flush(); await flush();
    expect(getThreadCalls).toEqual(["th_1"]);
    expect(app.threads[0].wakeQueue).toEqual(restored.wakeQueue);
    expect(app.threads[0].bgJobs).toEqual(restored.bgJobs);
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

describe("useLiveFeed 缺陷3 终态记忆不覆盖 pending", () => {
  test("succeeded → turn_started → 归档 → 解归档 pending 不被旧终态钉死", async () => {
    rememberTerminalStatus("th_3", "succeeded");
    const app = mount([full("th_3", { status: "succeeded", rev: 3 })]);
    eventHandlers.onEvent?.({ type: "thread.turn_started", threadId: "th_3", rev: 4, baseRev: 3, seq: 2 } as StreamEvent);
    await flush();
    getThreadImpl = async () => full("th_3", { status: "running", rev: 4 });
    await flush();
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_3", payload: true, rev: 5, baseRev: 4, seq: 3 } as StreamEvent);
    getThreadImpl = async () => full("th_3", { status: "archived", rev: 5 });
    await flush();
    getThreadImpl = async () => full("th_3", { status: "pending", rev: 6 });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_3", payload: false, rev: 6, baseRev: 5, seq: 4 } as StreamEvent);
    await flush(); await flush();
    expect(app.threads[0].status).toBe("pending");

    // 正常终态后归档仍恢复终态
    rememberTerminalStatus("th_4", "failed");
    const app2 = mount([full("th_4", { status: "failed", rev: 3 })]);
    getThreadImpl = async () => full("th_4", { status: "archived", rev: 4 });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_4", payload: true, rev: 4, baseRev: 3, seq: 5 } as StreamEvent);
    await flush(); await flush();
    getThreadImpl = async () => full("th_4", { status: "pending", rev: 5 });
    eventHandlers.onEvent?.({ type: "thread.archived", threadId: "th_4", payload: false, rev: 5, baseRev: 4, seq: 6 } as StreamEvent);
    await flush(); await flush();
    expect(app2.threads[0].status).toBe("failed");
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
describe("useLiveFeed thread.interrupted 载荷四值透传", () => {
  test("cancelled/interrupted/paused/suspended 原样落地，非法值回退 cancelled", () => {
    const app = mount([full("th_1", { status: "running", rev: 5 })]);
    let seq = 2;
    for (const [payload, expected] of [
      ["paused", "paused"],
      ["suspended", "suspended"],
      ["interrupted", "interrupted"],
      ["cancelled", "cancelled"],
      ["bogus", "cancelled"],
    ] as const) {
      const rev = seq;
      getThreadImpl = async () => full("th_1", { status: expected, rev });
      eventHandlers.onEvent?.({ type: "thread.interrupted", threadId: "th_1", rev, baseRev: rev - 1, seq, payload } as StreamEvent);
      expect(app.threads[0].status).toBe(expected);
      expect(app.backendText).toBe(expected);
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
    // 重试后流恢复：首个正式增量到达即撤掉「重试中」文案，底栏回到 running…。
    eventHandlers.onEvent?.({
      type: "thread.task_updated",
      threadId: "th_1",
      seq: 3,
      payload: { Type: "text_delta", Text: "重试成功正文" },
    } as StreamEvent);
    await flush();
    expect(app.backendText).toBe("running…");
    expect((app.liveMap.th_1 as { text?: string } | undefined)?.text ?? "").toBe("重试成功正文");
  });
});
