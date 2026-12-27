import { afterAll, describe, expect, mock, test } from "bun:test";
import * as realReact from "react";
import * as realClient from "../api/client";
import * as realLog from "../log";
import type { Branch, ProviderInfo, StatusInfo, Thread } from "../types";
import type { ThreadTabs } from "../utils/mainView";
import type { LiveBuf } from "./liveBuf";

// 最小 React hooks 桩：useThreadMutations 只用 useCallback（回调结果直接调用，无需记忆化），
// 其余 hooks 沿用真模块，故无需 DOM/jsdom。
mock.module("react", () => ({
  ...realReact,
  useCallback: <T,>(fn: T): T => fn,
}));

let getThreadImpl: (id: string) => Promise<Thread> = async (id) => full(id, { status: "pending" });
const archiveCalls: Array<{ id: string; archived: boolean }> = [];

// 保留真模块的其余导出，避免 bun test 同进程内污染其他测试文件。
mock.module("../api/client.ts", () => ({
  ...realClient,
  archiveThread: async (id: string, archived: boolean) => {
    archiveCalls.push({ id, archived });
  },
  compactThread: async () => ({ mode: "local", before: 10, after: 3 }),
  getThread: (id: string) => getThreadImpl(id),
}));
mock.module("../log.ts", () => ({ ...realLog, log: { ...realLog.log, warn: () => {}, info: () => {} } }));

const { useThreadMutations } = await import("./useThreadMutations.ts");

afterAll(() => {
  mock.module("react", () => realReact);
  mock.module("../api/client.ts", () => realClient);
  mock.module("../log.ts", () => realLog);
});

function full(id: string, opts: Partial<Thread> = {}): Thread {
  return {
    id,
    branchId: "br_1",
    kind: "worker",
    title: "T",
    status: "pending",
    children: [],
    rev: 5,
    summary: "",
    workspaces: [],
    thinkingEffort: "",
    ...opts,
  };
}

const flush = () => new Promise<void>((r) => queueMicrotask(r));

type Mutations = ReturnType<typeof useThreadMutations>;

function noopSet<T>(): React.Dispatch<React.SetStateAction<T>> {
  return (() => {}) as React.Dispatch<React.SetStateAction<T>>;
}

function mount(initialThreads: Thread[], selected?: Thread) {
  let threads = initialThreads;
  let mutations: Mutations | undefined;
  const backendCalls: Array<{ state: string; text: string }> = [];
  // 命名为 hook 形式以经得起 react/rules-of-hooks 静态检查；经 renderFn 间接调用，
  // mount 本身不是 hook，直接调用会被 oxlint 判为 hook 调用位置非法。
  function useRenderMutations() {
    mutations = useThreadMutations({
      online: true,
      selected,
      selectedThreadId: selected?.id ?? "",
      selectedRef: { current: "" },
      status: { provider: "p", model: "m", thinkingEffort: "", backendState: "idle", backend: "" } as StatusInfo,
      derivedSelection: { provider: "p", model: "m", thinkingEffort: "" },
      activeBranch: undefined,
      sending: false,
      stopping: false,
      pauseRequestedId: null,
      resumePendingId: null,
      setPauseRequestedId: noopSet<string | null>(),
      setResumePendingId: noopSet<string | null>(),
      openBranchIds: [],
      recentRef: { current: [] },
      branchesRef: { current: [] as Branch[] },
      threadsRef: { current: threads },
      setBackend: (state, text) => {
        backendCalls.push({ state, text });
      },
      setSending: noopSet<boolean>(),
      setStopping: noopSet<boolean>(),
      setProviders: noopSet<ProviderInfo[]>(),
      setThreads: (v) => {
        threads = typeof v === "function" ? (v as (p: Thread[]) => Thread[])(threads) : v;
      },
      setTabsByThread: noopSet<Record<string, ThreadTabs>>(),
      setSelectedThreadId: noopSet<string>(),
      setLiveMap: noopSet<Record<string, LiveBuf>>(),
      removeThreadTabs: () => {},
      refreshBranches: () => {},
      residentKeepIds: () => new Set(threads.map((t) => t.id)),
      handleCreate: async () => false,
      askBtw: async () => false,
      openBtwHistory: () => {},
    });
  }
  let renderFn: (() => void) | null = null;
  renderFn = useRenderMutations;
  renderFn();
  return {
    get threads() {
      return threads;
    },
    mutations: mutations!,
    backendCalls,
  };
}

// 取消归档的乐观写只许翻「本地仍在归档态」的条目：父节点取消归档时级联扫到已被 SSE 收敛成
// 终态的子项（子项 rev 已等于事件 rev，后续判 applied 不补拉，父线程的 getThread 也只收敛父本身），
// 无条件写 pending 就会把子项真值永久压回「待启动」。
describe("useThreadMutations handleArchive 乐观写守卫", () => {
  test("子项本地已 failed（非 archived）时，父取消归档的乐观写不得把它压回 pending", async () => {
    const parent = full("th_p", { status: "archived", children: ["th_c"], rev: 7 });
    const child = full("th_c", { status: "failed", parentThreadId: "th_p", rev: 7 });
    const app = mount([parent, child]);
    // 挂住补拉，单独看乐观写那一刻的落地状态。
    getThreadImpl = () => new Promise<Thread>(() => {});
    await app.mutations.handleArchive("th_p", false);
    await flush();
    const byId = new Map(app.threads.map((t) => [t.id, t]));
    expect(byId.get("th_c")!.status).toBe("failed");
    expect(byId.get("th_p")!.status).toBe("pending"); // 父仍在本地归档态 → 乐观翻 pending
  });
});

// /compact 成功反馈必须走 notice（灯绿 + 文案可见）：归 idle 会被底栏 !isIdle 条件吞掉文案，
// 旧实现（绿点 + 文案可见）不会丢这句完成反馈。
describe("useThreadMutations /compact 成功反馈", () => {
  test("压缩完成后底栏状态是 notice 且文案含已压缩，不得归 idle", async () => {
    const t0 = full("th_1", { status: "pending" });
    getThreadImpl = async (id) => full(id, { status: "pending" }); // 上一用例把它挂成永不 resolve
    const app = mount([t0], t0);
    const ok = await app.mutations.handleSend([{ kind: "text", text: "/compact" }]);
    expect(ok).toBe(true);
    const last = app.backendCalls[app.backendCalls.length - 1];
    expect(last.state).toBe("notice");
    expect(last.text).toContain("已压缩");
    expect(app.backendCalls.some((c) => c.state === "idle")).toBe(false);
  });
});
