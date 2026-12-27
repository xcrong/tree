import { useEffect, useRef, useState } from "react";
import type { Branch, Message, SetBackend, Status, StreamEvent, Thread } from "../types";
import { getThread, listBranches, subscribeEvents, toBlock } from "../api/client";
import { isThreadGoneError } from "../components/tailDrafts";
import { acceptSnapshot, canApplyAppendPatch, collectSubtreeIds, inflightCountPatch, inflightDetailsMissing, landThreadFull, loadBranchThreads, mergeResidentSummary, neighborAfterArchive } from "../api/threads";
import { log } from "../log";
import { t } from "../i18n";
import { asRecord, asString } from "../utils/asRecord";
import {
  connectedBackendText,
  failedBackendText,
  interruptedBackend,
  retryingBackendText,
  type StopStatus,
} from "../utils/backendStatus";
import { parseCursor } from "../utils/eventCursor";
import { addUsage, normalizeUsage } from "../utils/usage";
import {
  EMPTY_LIVE_BUF,
  liveBufAfterEvent,
  liveBufAfterReasoningDone,
  mergeLiveDelta,
  type LiveBuf,
} from "./liveBuf";

// assistant_appended / tool_finished 增量载荷解析（后端 transport.AppendPayload，经 SSE 下发为小写键）。
// 合法即 {messages(1-2 条), total?}：messages 是本次落盘的 assistant 或 toolresult，
// total 是落盘后的总条数，仅当摘要计数（messageCount）用；对齐由 tail 条件 + per-thread rev 守卫把关。
// 非法/缺失回 null → 调用方拉全量。
type AppendPayload = { messages: Message[]; total?: number };
// 增量消息的 blocks 走 client 边界同一个 toBlock（BlockKind 白名单唯一真源，含 compact/compact_progress）：
// 未知 kind 归 text，块形状与全量路径完全一致。
function parseAppendPayload(payload: unknown): AppendPayload | null {
  const r = asRecord(payload);
  const rawMsgs = r.messages;
  const rawTotal = r.total;
  if (!Array.isArray(rawMsgs)) return null;
  if (rawMsgs.length === 0 || rawMsgs.length > 2) return null;
  const total = typeof rawTotal === "number" && Number.isInteger(rawTotal) && rawTotal >= 0 ? rawTotal : undefined;
  const messages: Message[] = [];
  for (const m of rawMsgs) {
    const mr = asRecord(m);
    const role = asString(mr.role);
    if (role !== "assistant" && role !== "tool" && role !== "user") return null;
    const blocksRaw = mr.blocks;
    if (!Array.isArray(blocksRaw)) return null;
    messages.push({
      Role: role as Message["Role"],
      Blocks: blocksRaw.map(toBlock),
      ...(() => {
        const at = mr.at;
        return typeof at === "string" && at !== "" ? { At: at } : {};
      })(),
    });
  }
  return { messages, ...(total !== undefined ? { total } : {}) };
}

// SSE + liveMap 增量聚合：原来全挤在 App.tsx 的大 useEffect 里，这里收敛一处。
// 事件消费的新规则（三件事，职责不混）：
// - seq 游标：只用于续传。全局单调，去重靠 `seq <= lastSeq` 直接丢；`seq > lastSeq+1` 缺号、
//   或 epoch 变了（后端重启）→ 触发一次 resyncOnce。seq 不参与任何业务排序。
// - rev 守卫：持久事件（带 rev/baseRev）的落地依据。本地 rev 已 ≥ 事件 rev = 重放/重复，整条跳过；
//   baseRev == 本地 rev 才能直接把载荷补丁并进本地（assistant_appended/tool_finished 有补丁）；
//   否则对该 Thread 拉一次全量快照，快照落地同样过 rev 守卫（旧快照不覆盖新状态）。
// - resync：收到具名帧 `event: resync` 时重拉当前可见快照（Branch + 已展开 Branch 摘要 + 驻留全量），
//   自愈断线/重启/多端期间丢的状态（如卡 running）。
// 瞬时事件（task_updated 各 delta / tool_started / compact_progress）只走 live overlay，不参与 rev。
//
// 流式 delta（text/reasoning/summary/tool_args）攒在局部 pending，rAF 一帧 flush 一次 setLiveMap，
// 把 50-100evt/s 合成 60fps（Vercel streamdown 同理），肉眼无差、React 压力降一个数量级。
// 结构性事件（turn_started/tool_started/终态/删除）直接改 liveMap 并丢弃该 Thread pending，
// 防旧增量清空后又冒出来。
// usage 增量累计进 threads[threadId].usage（与后端 Thread 元数据累计口径一致），
// 状态栏直接读选中 Thread.usage，不再走瞬时 status 字符串。
export function useLiveFeed({
  online,
  sinceCursor,
  branches,
  threads,
  setThreads,
  setSelectedThreadId,
  setBackend,
  setBranches,
  setOpenBranchIds,
  loadedRef,
  onThreadGone,
  residentKeep,
  onInboxDirty,
  onCommentEvent,
  onBtwEvent,
  onResync,
}: {
  online: boolean;
  // 当前 Branch 顺序只用于归档/删除后的主视图邻位回落；不参与订阅重建。
  branches: Branch[];
  // 事件续传起点（启动快照的 X-Event-Cursor）：undefined=启动快照还没回来，先不订阅；
  // 空串=快照缺游标头（契约违背，client 已记 warn），按不可续传处理。
  sinceCursor: string | undefined;
  threads: Thread[];
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setBackend: SetBackend;
  setBranches?: React.Dispatch<React.SetStateAction<Branch[]>>;
  setOpenBranchIds?: React.Dispatch<React.SetStateAction<string[]>>;
  // 已拉过摘要的 Branch 集（App 持有）：resync 只重拉已展开的 Branch，未展开的不惊动。
  loadedRef: React.RefObject<Set<string>>;
  // SSE 确认 Thread 已删除时通知宿主清理按 Thread 存的本地记忆（tabs）：hook 不感知 tabsByThread 的形状。
  onThreadGone?: (drop: Set<string>) => void;
  // 驻留保活集（App 的 residentKeepIds：LRU 最近 N ∪ 选中，唯一真源）：全量快照落地按它判驻留。
  residentKeep: () => ReadonlySet<string>;
  // 收件箱失效信号（App 传 debounce 刷新）：终态/已读/归档/删除等影响未读集的事件后调一次。
  onInboxDirty?: () => void;
  // 边注评论事件回调（App 经 ref 桥接到 useComments.applyEvent）：
  // 走本条既有 SSE 连接，不新增 EventSource；只收 thread.comment_*，不进 threads/liveMap 逻辑。
  onCommentEvent?: (ev: StreamEvent) => void;
  // /btw 侧问事件回调（App 经 ref 桥接到 useBtw.applyEvent）：只收 thread.btw_delta / thread.btw_record，
  // 与评论同口径不进 threads/liveMap（不带 Rev，不参与消息流）。
  onBtwEvent?: (ev: StreamEvent) => void;
  // SSE 不可续传（重启/断线/窗口淘汰）时补拉评论快照。
  onResync?: () => void;
}) {
  const [liveMap, setLiveMap] = useState<Record<string, LiveBuf>>({});
  // threads 快照：事件回调内同步读最新（rev 守卫的本地基准），不触发重订阅。
  // ref 只在 commit 后同步（render 期写 ref 会被 react/refs 拦）；SSE 回调都在 commit 后触发，
  // 且本同步必须跑在订阅 effect 之前，声明顺序即保证。
  // 同一批事件连发时本镜像可能滞后一条（commit 未到）→ 守卫退化为多拉一次全量，安全侧。
  const threadsRef = useRef(threads);
  // 正在退避重试的 Thread（重试成功后首个正式增量到达即撤掉底栏「重试中」文案）。
  const retryingRef = useRef<string | null>(null);
  useEffect(() => {
    threadsRef.current = threads;
  }, [threads]);
  const branchesRef = useRef(branches);
  useEffect(() => {
    branchesRef.current = branches;
  }, [branches]);
  // 评论事件回调镜像：App 传入的闭包随 selectedThreadId 变化，不能进订阅 effect 依赖（会重建 SSE）。
  const onCommentEventRef = useRef(onCommentEvent);
  useEffect(() => {
    onCommentEventRef.current = onCommentEvent;
  }, [onCommentEvent]);
  const onBtwEventRef = useRef(onBtwEvent);
  useEffect(() => {
    onBtwEventRef.current = onBtwEvent;
  }, [onBtwEvent]);
  const onResyncRef = useRef(onResync);
  useEffect(() => {
    onResyncRef.current = onResync;
  }, [onResync]);

  useEffect(() => {
    if (!online || sinceCursor === undefined) return;
    // Branch 元数据（threadIds + activeThreadCount）真值刷新：
    // 归档/取消归档、跨端新建删除都以服务端列表为准，不靠本地增量推计数（级联/重放易漂）。
    // 在途时只置位、收尾补跑一轮；knownCreated 兜住 thread.created 与 Branch 快照的到达时序
    // （后端已改为先挂 Branch 再发事件，此处保留防御，见 applyKnownCreated）。
    const knownCreated = new Map<string, string>(); // tid -> branchId（已确认活跃的顶层新 Thread）
    let refreshingBranches = false;
    let branchRefreshQueued = false;
    let branchGen = 0; // resync 起点递增：在途的旧刷新不得盖掉更新的权威快照。
    const applyKnownCreated = (brs: Branch[]): Branch[] => {
      if (knownCreated.size === 0) return brs;
      let out = brs;
      for (const [tid, bid] of knownCreated) {
        const b = out.find((x) => x.id === bid);
        if (!b || b.threadIds.includes(tid)) {
          knownCreated.delete(tid);
          continue;
        }
        out = out.map((x) =>
          x.id === bid
            ? { ...x, threadIds: [...x.threadIds, tid], activeThreadCount: x.activeThreadCount + 1 }
            : x,
        );
      }
      return out;
    };
    const runBranchRefresh = async () => {
      refreshingBranches = true;
      const gen = branchGen;
      try {
        const brs = await listBranches();
        if (cancelled || gen !== branchGen) return;
        setBranches?.(applyKnownCreated(brs));
      } catch (e) {
        log.warn("feed.branches_refresh_failed", "重拉 Branch 列表失败，保留本地计数等下次收敛", e);
      } finally {
        refreshingBranches = false;
        if (branchRefreshQueued && !cancelled) {
          branchRefreshQueued = false;
          void runBranchRefresh();
        }
      }
    };
    const scheduleBranchRefresh = () => {
      if (cancelled) return;
      if (refreshingBranches) {
        branchRefreshQueued = true;
        return;
      }
      void runBranchRefresh();
    };
    const refreshBranchesIfTopLevel = (tid: string) => {
      if (branchesRef.current.some((b) => b.threadIds.includes(tid))) scheduleBranchRefresh();
    };
    type Pending = Record<string, LiveBuf>;
    const pending: Pending = {};
    let raf = 0;
    // 取消订阅（下线/重订）后，在途的 resync 请求不再落地。
    let cancelled = false;
    const flushPending = () => {
      raf = 0;
      const keys = Object.keys(pending);
      if (keys.length === 0) return;
      const snap: Pending = {};
      for (const k of keys) {
        snap[k] = pending[k];
        delete pending[k];
      }
      setLiveMap((prev) => {
        let changed = false;
        const next = { ...prev };
        for (const [tid, d] of Object.entries(snap)) {
          if (!d.text && !d.thinking && !d.summary && !d.tool && !d.toolName && !d.compact) continue;
          const cur = next[tid] ?? { ...EMPTY_LIVE_BUF };
          next[tid] = mergeLiveDelta(cur, d);
          changed = true;
        }
        return changed ? next : prev;
      });
    };
    type LiveDeltaField = "text" | "thinking" | "summary" | "tool" | "toolName" | "compact";
    const queueDelta = (tid: string, field: LiveDeltaField, d: string, toolName = "") => {
      if (!d && !toolName) return;
      const cur = pending[tid] ?? { ...EMPTY_LIVE_BUF };
      if (field === "tool") cur.tool += d;
      else if (field === "toolName") cur.toolName = d;
      else cur[field] += d;
      if (toolName) cur.toolName = toolName;
      pending[tid] = cur;
      if (!raf) raf = requestAnimationFrame(flushPending);
    };
    const dropPending = (tid: string) => {
      delete pending[tid];
    };
    // 压缩进度块是独立增量字段：结束时只清它，不碰同 turn 正在流的正文/思考。
    // pending 里残留的 compact 也一起清，防 rAF 迟到把已清的块又加回来。
    const clearCompact = (tid: string) => {
      if (pending[tid]) pending[tid].compact = "";
      setLiveMap((prev) => {
        if (!(tid in prev) || !prev[tid].compact) return prev;
        const next = { ...prev };
        next[tid] = liveBufAfterEvent(prev[tid], "compact.done");
        return next;
      });
    };
    // 仅真不存在（ApiError.status===404）才允许删本地Thread，判定收敛在 tailDrafts.isThreadGoneError。
    const clearLiveAfterAppend = (
      tid: string,
      type: "thread.assistant_appended" | "thread.tool_finished",
    ) => {
      setLiveMap((prev) => {
        if (!(tid in prev)) return prev;
        const next = { ...prev };
        // 保留 EMPTY_LIVE_BUF 条目（不 deleteLive）：running 期 grove 常驻，
        // 且清过一轮后 tool_started 不会再把 toolName 塞回 live。
        next[tid] = liveBufAfterEvent(prev[tid], type);
        return next;
      });
    };
    const deleteLive = (tid: string) => {
      setLiveMap((prev) => {
        if (!(tid in prev)) return prev;
        const next = { ...prev };
        delete next[tid];
        return next;
      });
    };
    const removeGoneThread = (tid: string) => {
      // 增量与 live 一并清：只摘列表不清缓冲，残留的 rAF 增量会把已删 Thread 又画回来。
      dropPending(tid);
      onThreadGone?.(new Set([tid]));
      setThreads((prev) => prev.filter((x) => x.id !== tid));
      setSelectedThreadId((prev) => (prev === tid ? "" : prev));
      deleteLive(tid);
    };
    // 本地 rev（rev 守卫的比对基准）：列表里还没有该 Thread（首次加载）= undefined。
    const localRev = (id: string): number | undefined => threadsRef.current.find((x) => x.id === id)?.rev;
    // 该 Thread 是否在当前全局列表里：SSE 是全局流，未展开 Branch 下的 Thread 不在列表里，
    // 对它拉全量回来 landFull 也会「不存在且不 upsert」原样丢弃（纯浪费，长 Thread 一次 MB 级）。
    const hasLocalThread = (id: string): boolean => threadsRef.current.some((x) => x.id === id);
    // 持久事件的版本判定（唯一口径）：
    //   applied  = 本地 rev 已 ≥ 事件 rev（重放/重复），整条事件无需落地；
    //   patch    = baseRev 跟本地 rev 对得上，可直接把载荷补丁并进本地；
    //   snapshot = 对不上（本地落后/超前/列表里没有该 Thread）或事件没带 rev，拉一次全量快照。
    const revVerdict = (ev: { rev?: number; baseRev?: number }, id: string): "applied" | "patch" | "snapshot" => {
      const local = localRev(id);
      if (typeof ev.rev !== "number") return "snapshot";
      if (local !== undefined && ev.rev <= local) return "applied";
      if (local !== undefined && ev.baseRev === local) return "patch";
      return "snapshot";
    };
    // 全量快照落地：走 api/threads.landThreadFull（rev 守卫 + 驻留剥离 + LRU 唯一入口），
    // 驻留判定只认 App 的 residentKeepIds（LRU 最近 N ∪ 选中），不另立本地口径。
    // 默认不 upsert（补拉只更新已在列条目，防已删/未展开 Branch 的 Thread 复活成幽灵）；
    // 仅 SSE 首见（thread.created）显式传 { upsert: true }。
    // 返回快照是否被接受（按当前 threadsRef 的 rev 守卫同步判定），供 clearLive 判定用。
    const landFull = (full: Thread, opts?: { upsert?: boolean }): boolean => {
      const keep = residentKeep();
      const cur = threadsRef.current.find((x) => x.id === full.id);
      const accepted = (cur !== undefined || opts?.upsert === true) && acceptSnapshot(cur, full);
      setThreads((prev) => landThreadFull(prev, full, { keep, upsert: opts?.upsert === true }));
      return accepted;
    };
    // 拉该 Thread 全量并按 rev 守卫落地。clearLive=true 时仅在快照被接受后清 live 增量：
    // 旧快照被 rev 守卫拒绝说明本地已推进到更新的版本（同 Thread 已开新 turn），
    // 此刻无条件清 live 会把新 turn 的增量抹掉；取消订阅后的在途响应同样不碰 live。
    // retries 只给终态补拉用（默认 0）：终态之后不会有新事件再来，一次瞬时失败就会把
    // UI 永久停在旧快照上；限次重试与事件风暴无关，不会变成轮询。
    const refreshOne = (id: string, opts?: { clearLive?: boolean; retries?: number }) => {
      const clearLive = opts?.clearLive === true;
      const retries = opts?.retries ?? 0;
      getThread(id)
        .then((t) => {
          if (cancelled) return;
          const accepted = landFull(t);
          if (clearLive && accepted && !cancelled) deleteLive(id);
        })
        .catch((err) => {
          if (cancelled) return;
          if (!isThreadGoneError(err)) {
            log.warn("feed.refresh_failed", `getThread(${id}) 瞬时失败，保留本地Thread`, err);
            if (clearLive) deleteLive(id);
            if (retries > 0 && !cancelled) {
              window.setTimeout(() => {
                if (!cancelled) refreshOne(id, { clearLive, retries: retries - 1 });
              }, 800);
            }
            return;
          }
          // 删后竞态：全量拉取 404 已无此Thread，本地摘除。走 removeGoneThread 统一口径
          //（pending/live/tabs/列表/选中一起摘），不留半摘除的幽灵。
          removeGoneThread(id);
          knownCreated.delete(id);
          refreshBranchesIfTopLevel(id);
        });
    };
    // 只需刷新就能收敛的事件（archived/compacted/title_updated/未知类型）：
    // 本地 rev 已 ≥ 事件 rev 就不必再拉一发（重放重叠窗口里常见）。
    const refreshIfBehind = (ev: StreamEvent, id: string, opts?: { clearLive?: boolean }) => {
      // 未展开 Branch 下的 Thread（列表无此条）直接早退：补拉落地必被丢弃，
      // 展开 Branch 时自有摘要接口对齐，不必为全局流里每条事件发一次全量。
      if (!hasLocalThread(id)) return;
      if (revVerdict(ev, id) === "applied") return;
      refreshOne(id, opts);
    };
    // assistant_appended / tool_finished 共用的落地：rev 守卫 + 尾部追加 + 同帧清 live。
    // 消息流是线性时间流，只许尾部追加；尾贴条件（本地条数 + 载荷条数 == total）不成立一律回退全量。
    const applyAppendEvent = (
      ev: StreamEvent,
      tid: string,
      clearType: "thread.assistant_appended" | "thread.tool_finished",
    ) => {
      // dropPending 先行，防 rAF 残留增量在清 live 后又冒出来（A+B 重叠）。
      dropPending(tid);
      const parsed = parseAppendPayload(ev.payload);
      const verdict = revVerdict(ev, tid);
      if (verdict === "applied") {
        // 仅当本地版本正好等于事件版本才清 live（该事件即当前落盘边界）。
        // 本地 rev 更高说明异步全量已先把版本推前，这是回放的旧事件，
        // 此刻仍在流的正文/思考属于更新的一轮，不能抹掉。
        if (localRev(tid) === ev.rev) clearLiveAfterAppend(tid, clearType);
        return;
      }
      // rev 对得上只说明「事件没漏」，不等于「本地消息正好是服务端的前缀」：
      // 经独立 inflight_changed 落盘的追加会让本地比服务端少几条，工具执行期间落过全量快照
      // 又会让本地多几条——两种都会把补丁贴错位置，所以还要求「载荷恰好是本地之后的尾部」。
      const localMsgs = threadsRef.current.find((x) => x.id === tid)?.messages;
      const patchTailOK = canApplyAppendPatch(
        localMsgs?.length,
        parsed?.messages.length ?? 0,
        parsed?.total,
      );
      const evRev = ev.rev;
      if (verdict === "patch" && parsed && patchTailOK && typeof evRev === "number") {
        // 与落盘消息同帧清 live（保留 EMPTY_LIVE_BUF 条目让 running 期 grove 常驻）。
        clearLiveAfterAppend(tid, clearType);
        setThreads((prev) =>
          prev.map((x) => {
            if (x.id !== tid) return x;
            // 版本二次确认（以状态为准）：镜像可能滞后一帧，而状态已被另一路快照推到更新版本。
            if (x.rev !== ev.baseRev) return x;
            const next: Thread = {
              ...x,
              rev: evRev,
              ...(parsed.total !== undefined ? { messageCount: parsed.total } : {}),
            };
            // 非驻留（摘要态）不把增量消息常驻内存：只推进版本与条数，历史待选中补拉时一并取回。
            return x.messages === undefined
              ? next
              : { ...next, messages: [...x.messages, ...parsed.messages] };
          }),
        );
        return;
      }
      // 未展开 Branch 的 Thread（列表无此条）同样不拉：与 refreshIfBehind 同口径，
      // 快照落地会被 landFull 丢弃。
      if (!hasLocalThread(tid)) return;
      // 版本对不上（本地落后/超前/无 rev）或载荷非法/尾贴不成立：拉一次全量，走 rev 守卫落地。
      refreshOne(tid, { clearLive: true });
    };
    const removeSubtree = (id: string) => {
      // 先从当前 threadsRef 算整棵子树的 drop 集：选中态要连后代一起清，
      // 否则选中SubThread 被删后 selectedThreadId 悬空指向已不存在的 Thread。
      const drop = collectSubtreeIds(threadsRef.current, id);
      onThreadGone?.(drop);
      for (const did of drop) {
        dropPending(did);
      }
      setThreads((prev) => prev.filter((t) => !drop.has(t.id)));
      setSelectedThreadId((prev) => (prev === "" || !drop.has(prev) ? prev : ""));
      setLiveMap((prev) => {
        if (![...drop].some((did) => did in prev)) return prev;
        const next = { ...prev };
        for (const did of drop) delete next[did];
        return next;
      });
    };
    // resync：重拉「当前可见快照」自愈（Branch 列表 + 已展开 Branch 的摘要 + 驻留 Thread 的全量）。
    // 为何需要：断线/后端重启/多端操作期间的事件没送达（或游标已被回放窗口淘汰），
    // 而本 hook 的状态迁移只靠事件驱动，于是一个 turn 如果在空窗里收尾，status 就永远停在
    // running（底栏停止钮常驻、shouldShowLive 恒真、消息缺后半段）。
    // 触发时机只有三个（不再有「重连启发式」）：收到 `event: resync` 帧、seq 缺号、epoch 变了。
    // 不加轮询定时器：续传本身就是后端协议的能力，这里只把丢事件造成的不一致补回来。
    const resyncOnce = async () => {
      // 旧连接残留的 rAF 增量先落地，后续按真值统一清理（否则清理后迟到又被加回来）。
      flushPending();
      branchGen++;
      let brs: Branch[];
      try {
        brs = await listBranches();
      } catch (e) {
        log.warn("feed.resync_branches_failed", "resync 拉 Branch 列表失败，保留本地状态等下次 resync", e);
        return;
      }
      if (cancelled) return;
      // 空窗期被删的已知新 Thread：从乐观兜底集摘掉，免得 resync 后再把它挂回 Branch。
      for (const tid of knownCreated.keys()) {
        if (!threadsRef.current.some((t) => t.id === tid)) knownCreated.delete(tid);
      }
      const liveBranchIds = new Set(brs.map((b) => b.id));
      setBranches?.(applyKnownCreated(brs));
      setOpenBranchIds?.((prev) => prev.filter((id) => liveBranchIds.has(id)));
      // 已删的 Branch：展开记忆一并清，与 branch.deleted 同口径，也防它日后被展开时被 loadedRef 短路。
      for (const id of loadedRef.current) if (!liveBranchIds.has(id)) loadedRef.current.delete(id);
      // 只重拉「已展开加载过摘要」的 Branch；未展开的保持未加载（展开时自会拉）。
      const loaded = brs.filter((b) => loadedRef.current.has(b.id));
      const fetched = await Promise.all(
        loaded.map(async (b) => {
          try {
            return { id: b.id, list: (await loadBranchThreads(b)).threads };
          } catch (e) {
            log.warn("feed.resync_branch_failed", `resync 拉摘要失败，该 Branch 保持本地状态 branch=${b.id}`, e);
            return { id: b.id, list: null };
          }
        }),
      );
      if (cancelled) return;
      const reconciled = new Set(fetched.filter((r) => r.list !== null).map((r) => r.id));
      // 摘要 status 原样落地：归档前状态由后端落盘并在取消归档时还原，前端不再本地记忆覆盖。
      const fresh = fetched.flatMap((r) => r.list ?? []);
      const freshById = new Map(fresh.map((t) => [t.id, t]));
      const prev = threadsRef.current;
      // 空窗期被删的 Thread（含整棵子树、含被删 Branch 下的）：与 thread.deleted 同口径摘除。
      const roots = new Set<string>();
      for (const t of prev) {
        if (!liveBranchIds.has(t.branchId)) roots.add(t.id);
        else if (reconciled.has(t.branchId) && !freshById.has(t.id)) roots.add(t.id);
      }
      const gone = new Set<string>();
      for (const id of roots) for (const did of collectSubtreeIds(prev, id)) gone.add(did);
      if (gone.size > 0) {
        onThreadGone?.(gone);
        setSelectedThreadId((cur) => (cur !== "" && gone.has(cur) ? "" : cur));
      }
      // 真值摘要逐条落地（全部受 rev 守卫约束）：
      // - 本地没有（空窗期新建）：直接入列；
      // - 非驻留：新摘要 rev 不小于本地就整条盖（摘要态本就没有历史要保）；
      // - 驻留：本地全量消息与草稿保留，只同步摘要字段（状态不卡 running），
      //   但 rev 仍记本地那个（rev 描述的是本地这份 messages 的版本，不能冒充新版本）；
      //   本地缺的消息由下面的驻留补拉收敛。
      // 例外：服务端 rev 反而更小（meta.json 回滚）——resync 是权威对账，
      // 此时本地 rev 不可信，按服务端把 rev 降回去，否则 rev 守卫会把这个 Thread 永久冻在旧状态上。
      const residents = prev.filter((t) => t.messages !== undefined && !gone.has(t.id));
      setThreads((cur) => {
        let out = cur.filter((t) => !gone.has(t.id));
        for (const f of fresh) {
          const local = out.find((t) => t.id === f.id);
          if (!local) {
            out = [...out, f];
            continue;
          }
          const regressed = f.rev < local.rev;
          if (!regressed && !acceptSnapshot(local, f)) continue;
          if (local.messages === undefined) {
            out = out.map((t) => (t.id === f.id ? f : t));
            continue;
          }
          out = out.map((t) =>
            t.id === f.id
              ? mergeResidentSummary(local, f, regressed ? f.rev : local.rev)
              : t,
          );
        }
        return out;
      });
      // live 增量按真值清理：已非 running 的（空窗期已收尾）增量属于上轮 turn，
      // 留着会常驻走马灯/小树林；已删的一并摘掉。仍在 running 的保留（流续上就是同一段正文）。
      setLiveMap((cur) => {
        let changed = false;
        const next = { ...cur };
        for (const tid of Object.keys(cur)) {
          const t = freshById.get(tid);
          if (gone.has(tid) || (t && t.status !== "running")) {
            delete next[tid];
            changed = true;
          }
        }
        return changed ? next : cur;
      });
      // 驻留 Thread 的历史与在途明细可能缺空窗期的后半段：真值 rev 与本地不同、
      // 或在途明细缺失/与摘要计数不符，就补一次全量；明细完整且同 rev 的不动，
      // 不重置滚动、不碰正在看的正文，也不会每次 resync 重复拉取。
      for (const t of residents) {
        const f = freshById.get(t.id);
        const merged = f ? mergeResidentSummary(t, f, f.rev < t.rev ? f.rev : t.rev) : t;
        const needFull = !f || f.rev !== t.rev || inflightDetailsMissing(merged);
        if (needFull) refreshOne(t.id);
      }
      // 底栏瞬时文案也可能停在 running…/tool: x：真值里（含未参与对账的本地条目）无人 running 就复位。
      const anyRunning =
        fresh.some((t) => t.status === "running") ||
        prev.some((t) => t.status === "running" && !gone.has(t.id) && !freshById.has(t.id));
      if (!anyRunning) setBackend("idle", connectedBackendText());
    };
    // 一次 resync 只跑一轮；在途时又触发只置位，收尾后补跑一轮，防连续抖动拉爆。
    let resyncing = false;
    let resyncQueued = false;
    const scheduleResync = () => {
      if (resyncing) {
        resyncQueued = true;
        return;
      }
      resyncing = true;
      void resyncOnce().finally(() => {
        resyncing = false;
        // resync 兜住断线/重启/回放窗口淘汰：跨端空窗期的新未读与已读不会经事件到达，收件箱必须一起对账。
        onInboxDirty?.();
        onResyncRef.current?.();
        if (cancelled || !resyncQueued) return;
        resyncQueued = false;
        scheduleResync();
      });
    };
    // seq 游标（只做续传）：从启动快照的游标起算，所以首条事件 seq 大于 起点+1 就是真缺号。
    const startCursor = parseCursor(sinceCursor);
    let lastEpoch = startCursor?.epoch ?? "";
    let lastSeq = startCursor?.seq ?? 0;
    let haveCursor = startCursor !== null;
    // 去重与缺号判定：返回 false 表示这条事件已经收过（重放/重复/乱序），整条丢弃。
    const acceptSeq = (ev: { seq?: number; epoch?: string }): boolean => {
      if (typeof ev.seq !== "number") return true;
      const epoch = typeof ev.epoch === "string" ? ev.epoch : "";
      if (!haveCursor) {
        lastEpoch = epoch || lastEpoch;
        lastSeq = ev.seq;
        haveCursor = true;
        return true;
      }
      if (epoch !== "" && epoch !== lastEpoch) {
        // epoch 变了=后端重启过：旧游标作废，事件序号重新计数，按 resync 自愈。
        log.warn("feed.epoch_changed", `事件 epoch 变了（后端重启）：${lastEpoch} -> ${epoch}，触发 resync`);
        lastEpoch = epoch;
        lastSeq = ev.seq;
        scheduleResync();
        return true;
      }
      if (ev.seq <= lastSeq) return false;
      if (ev.seq > lastSeq + 1) {
        log.warn("feed.seq_gap", `事件缺号 lastSeq=${lastSeq} seq=${ev.seq}，触发 resync 补状态`);
        scheduleResync();
      }
      lastSeq = ev.seq;
      return true;
    };
    const off = subscribeEvents({
      since: sinceCursor,
      onResync: ({ reason, cursor }) => {
        // 帧里带的是服务端当前游标：先对齐本地基线（epoch 变了就重新起算），
        // 否则重拉后的下一帧会被误判成缺号/旧事件。
        const c = parseCursor(cursor);
        if (c !== null) {
          lastEpoch = c.epoch;
          lastSeq = c.seq;
          haveCursor = true;
        }
        log.warn("feed.resync_frame", `服务端要求 resync reason=${reason}，重拉当前可见快照`);
        scheduleResync();
      },
      onError: (err) => log.warn("feed.sse_error", "SSE 连接出错或事件解析失败（浏览器将自动重连）", err),
      onEvent: (ev) => {
        const et = ev.type;
        if (!acceptSeq(ev)) return;
        // branch.deleted 的 ThreadID 为空、BranchID 为被删 Branch（各 Thread thread.deleted 先行）：
        // 跨端同步时摘 Branch + 摘其下 Thread + 收展开态；选中与增量由先行的 thread.deleted 逐条清，这里只兜底。
        if (et === "branch.deleted") {
          const bid = ev.branchId ?? "";
          if (!bid) return;
          setBranches?.((prev) => prev.filter((b) => b.id !== bid));
          setOpenBranchIds?.((prev) => prev.filter((id) => id !== bid));
          const branchDrop = new Set<string>();
          for (const x of threadsRef.current) if (x.branchId === bid) branchDrop.add(x.id);
          if (branchDrop.size > 0) {
            onThreadGone?.(branchDrop);
          }
          setThreads((prev) => prev.filter((x) => x.branchId !== bid));
          onInboxDirty?.();
          return;
        }
        if (!ev.threadId) return;
        // 边注评论不 bump Rev、不写 meta.json：先交评论回调再 return，绝不进 threads/liveMap 逻辑。
        if (et === "thread.comment_created" || et === "thread.comment_updated" || et === "thread.comment_deleted") {
          onCommentEventRef.current?.(ev);
          return;
        }
        // /btw 侧问亦不 bump Rev、不进消息流：先交侧问回调再 return。
        if (et === "thread.btw_delta" || et === "thread.btw_record") {
          onBtwEventRef.current?.(ev);
          return;
        }
        const tid = ev.threadId;
        if (et === "thread.deleted") {
          knownCreated.delete(tid);
          removeSubtree(tid);
          refreshBranchesIfTopLevel(tid);
          onInboxDirty?.();
          return;
        }
        if (et === "thread.created") {
          getThread(tid)
            .then((th) => {
              landFull(th, { upsert: true });
              // thread.created 已携 branchId（后端先挂 Branch 再发事件）；先按真值乐观挂到 Branch，
              // 再以服务端列表收敛（applyKnownCreated 兜住旧序快照与跨端时序）。
              if (!th.parentThreadId && th.branchId) {
                knownCreated.set(tid, th.branchId);
                setBranches?.((prev) => prev.map((b) =>
                  b.id === th.branchId && !b.threadIds.includes(tid)
                    ? { ...b, threadIds: [...b.threadIds, tid], activeThreadCount: b.activeThreadCount + 1 }
                    : b,
                ));
                scheduleBranchRefresh();
              }
            })
            .catch((err) => {
              if (!isThreadGoneError(err)) {
                log.warn("feed.thread_created_refetch_failed", `getThread(${tid}) 新建补拉失败`, err);
              }
            });
          return;
        }
        if (et === "thread.archived") {
          const p = ev.payload;
          if (typeof p === "boolean") {
            const archived = p;
            // 乐观覆盖只在本地确实落后时做：本地 rev 已 ≥ 事件 rev（重放/重复/同端竞态）时
            // refreshIfBehind 直接 return 不补拉快照，此刻写下的乐观值无人收敛，
            // 会把已收敛的后端真值（succeeded/failed 或已取消归档的运行态）永久抹成 pending/archived。
            const behind = revVerdict(ev, tid) !== "applied";
            const local = threadsRef.current.find((x) => x.id === tid);
            // 仍要清在途流的两条路：本地落后（正常收事件）、本地已是归档态（快照先落地的同端竞态）；
            // 本地已推进到更新版本的重放一律不动，免得抹掉新 turn 的在流正文。
            const touched = behind || local?.status === "archived";
            // 归档即中断在途流：与终态分支同口径清 live 缓冲与 pending，
            // 否则非 running 下 shouldShowLive 仍因残留可见字符常驻 LiveMarkdown/TreeGrove。
            if (archived && touched) {
              dropPending(tid);
              deleteLive(tid);
            }
            if (behind) {
              setThreads((prev) =>
                prev.map((x) =>
                  // 乐观翻转之后由 refreshIfBehind 拉快照收敛：取消归档的真实状态
                  // （后端按归档前状态还原的终态或 pending）只认服务端，不在本地猜。
                  x.id === tid
                    ? { ...x, status: archived ? ("archived" as Status) : ("pending" as Status) }
                    : x,
                ),
              );
            }
            if (archived && touched) {
              // 归档父 Thread 会级联归档其 SubThread；当前若正看其中任意一项，
              // 按归档前的展示序找邻位，避免主视图落到已归档面板。
              setSelectedThreadId((current) => {
                const focus = neighborAfterArchive(branchesRef.current, threadsRef.current, tid, current);
                return focus === null ? current : focus;
              });
            }
          }
          refreshIfBehind(ev, tid, { clearLive: typeof p === "boolean" && p });
          // 归档/取消归档（含级联与多端事件）后以服务端真值收敛 Branch 活跃计数。
          scheduleBranchRefresh();
          onInboxDirty?.();
          return;
        }
        if (et === "thread.seen") {
          // 别端（或本端）标已读：后端 MarkThreadSeen 只清未读 + bump rev，没有别的状态变化，
          // 所以本地已在列且版本对得上时只熄未读并推进 rev，不必为它拉一次全量快照。
          const verdict = revVerdict(ev, tid);
          const evRev = ev.rev;
          if (verdict !== "snapshot" && typeof evRev === "number") {
            setThreads((prev) =>
              prev.map((x) => {
                if (x.id !== tid) return x;
                // applied：本地 rev 已 ≥ 事件 rev，不倒退版本，只熄未读。
                if (verdict === "applied") return x.unread ? { ...x, unread: false } : x;
                // 版本二次确认（同 applyAppendEvent）：镜像可能滞后一帧，对不上只熄未读不推 rev。
                if (x.rev !== ev.baseRev) return x.unread ? { ...x, unread: false } : x;
                return { ...x, unread: false, rev: evRev };
              }),
            );
            onInboxDirty?.();
            return;
          }
          // snapshot（本地无该条/缺 rev）：仍走原路，先乐观熄未读再按 rev 守卫补拉。
          setThreads((prev) => prev.map((x) => (x.id === tid ? { ...x, unread: false } : x)));
          refreshIfBehind(ev, tid);
          onInboxDirty?.();
          return;
        }
        if (et === "thread.turn_started") {
          dropPending(tid);
          retryingRef.current = null;
          setLiveMap((prev) => ({ ...prev, [tid]: { ...EMPTY_LIVE_BUF } }));
          setBackend("busy", t("运行中…"));
          refreshIfBehind(ev, tid);
          onInboxDirty?.();
          return;
        }
        if (et === "thread.retrying") {
          // 可恢复错误重试中：上一次失败 attempt 已流出的增量只活在 live overlay（未落盘），
          // 必须先丢掉 pending 并清空缓冲，否则新尝试的 delta 会叠在旧文本后面。
          dropPending(tid);
          setLiveMap((prev) => ({ ...prev, [tid]: { ...EMPTY_LIVE_BUF } }));
          const rp = asRecord(ev.payload);
          const attempt = typeof rp.attempt === "number" ? rp.attempt : 0;
          const max = typeof rp.maxAttempts === "number" ? rp.maxAttempts : 0;
          const delayMs = typeof rp.delayMs === "number" ? rp.delayMs : 0;
          setBackend("retry", retryingBackendText(attempt, max, delayMs));
          retryingRef.current = tid;
          return;
        }
        if (et === "thread.task_updated") {
          // payload 是 providers.StreamEvent（Go struct 无 json tag，键名首字母大写）或重试提示字符串。
          const p = ev.payload as unknown;
          if (typeof p === "string") {
            // 载荷字符串是「续跑」提示（后端 loop_turn 的 contStrikes 文案）：thread 仍在跑 → busy。
            if (p.trim() !== "") setBackend("busy", p);
            return;
          }
          if (p && typeof p === "object") {
            const o = p as Record<string, unknown>;
            const kind = String(o.Type ?? "");
            // 重试后流恢复：首个非压缩进度增量到达即撤掉底栏「重试中」文案，恢复 running…。
            if (retryingRef.current === tid && kind !== "compact_progress" && kind !== "compact_progress_done") {
              retryingRef.current = null;
              setBackend("busy", t("运行中…"));
            }
            if (kind === "compact_progress") {
              const d = String(o.Text ?? "");
              if (d) queueDelta(tid, "compact", d);
              return;
            }
            if (kind === "compact_progress_done") {
              clearCompact(tid);
              return;
            }
            // 压缩进度块若在，说明压缩已结束、正式增量开始：done 事件即便丢了也顺手清掉。
            clearCompact(tid);
            // 思考块结束：先 flush 同帧 pending（保证尾片不漏），再用后端全量文本落块并清走马灯。
            // reasoning_done 与 reasoning_summary_done 是独立字段的结束边界，不等整个 assistant 落盘。
            if (kind === "reasoning_done" || kind === "reasoning_summary_done") {
              const d = String(o.Text ?? "");
              if (!d) return;
              flushPending();
              setLiveMap((prev) => {
                const cur = prev[tid] ?? { ...EMPTY_LIVE_BUF };
                const next = liveBufAfterReasoningDone(
                  cur,
                  kind === "reasoning_done" ? "reasoning" : "summary",
                  d,
                );
                return next === cur ? prev : { ...prev, [tid]: next };
              });
              return;
            }
            if (kind === "text_delta") {
              const d = String(o.Text ?? "");
              if (d) queueDelta(tid, "text", d);
              return;
            }
            if (kind === "reasoning_delta") {
              const d = String(o.Text ?? "");
              if (d) queueDelta(tid, "thinking", d);
              return;
            }
            if (kind === "reasoning_summary_delta") {
              const d = String(o.Text ?? "");
              if (d) queueDelta(tid, "summary", d);
              return;
            }
            if (kind === "tool_args_delta") {
              const d = String(o.ToolArgsDelta ?? "");
              const toolName = String(o.ToolName ?? "");
              if (d || toolName) queueDelta(tid, "tool", d, toolName);
              return;
            }
            if (kind === "usage") {
              const delta = o.Usage;
              const { input: inp, output: out, cached } = normalizeUsage(delta);
              if (inp == null && out == null && cached == null) return;
              setThreads((prev) =>
                prev.map((t) => {
                  if (t.id !== tid) return t;
                  // 累加唯一入口 utils/usage.addUsage（已有 + 增量；保留原 lastTps，SSE 增量不带）。
                  const usage = addUsage(t.usage, delta);
                  return usage ? { ...t, usage } : t;
                }),
              );
              return;
            }
            if (kind === "done") return;
          }
          return;
        }
        if (et === "thread.tool_started") {
          const name = (ev.payload as unknown)?.toString?.() ?? "";
          if (name) setBackend("busy", `tool: ${name}`);
          // 工具切换只清本轮 tool 参数与 toolName 残留，不清已流出的正文/思考；
          // assistant_appended 已清过 live 且工具参数真值进了历史，此处不再写 toolName，
          // 否则已退场的光头 `$ exec` 走马灯又会复活。
          if (pending[tid]) {
            pending[tid].tool = "";
            pending[tid].toolName = "";
          }
          setLiveMap((prev) => {
            const cur = prev[tid];
            if (!cur || (cur.tool === "" && cur.toolName === "")) return prev;
            return { ...prev, [tid]: liveBufAfterEvent(cur, "thread.tool_started") };
          });
          return;
        }
        if (et === "thread.assistant_appended") {
          // assistant 一落盘即真值：立即并进历史，pending 工具卡与 args 预览当场出现，无需强刷。
          applyAppendEvent(ev, tid, "thread.assistant_appended");
          return;
        }
        if (et === "thread.tool_finished") {
          // 载荷恒只带该条 toolresult；清 live 在 assistant_appended 丢失时兜底生效。
          applyAppendEvent(ev, tid, "thread.tool_finished");
          return;
        }
        if (et === "thread.compacted") {
          // 压缩完成：清掉压缩进度块（done 增量可能丢），拉全量让摘要 user 块进入历史。
          clearCompact(tid);
          refreshIfBehind(ev, tid);
          return;
        }
        if (et === "thread.title_updated") {
          // 标题并行精修完成：只刷该 Thread 全量（侧栏+流顶标题），不碰 live 增量与后端状态。
          refreshIfBehind(ev, tid);
          return;
        }
        if (et === "thread.inflight_changed") {
          // 在途计数变更：载荷 {wakeQueueCount,runningBgJobs,pendingSteerCount}（键名小写）直接写本地，
          // 不为此拉全量；只有驻留态（带 messages 的全量形态）且计数与明细矛盾时才补一次快照，
          // 因为明细数组（wakeQueue/bgJobs/pendingSteer）只在全量快照里下发。
          // 载荷解析（含「三键全缺不认」口径）在 api/threads.inflightCountPatch。
          const verdict = revVerdict(ev, tid);
          if (verdict === "applied") return;
          const counts = inflightCountPatch(ev.payload);
          const evRev = ev.rev;
          if (verdict === "patch" && counts !== null && typeof evRev === "number") {
            const patch = { ...counts, rev: evRev };
            setThreads((prev) =>
              prev.map((x) => {
                if (x.id !== tid) return x;
                // 版本二次确认（同 applyAppendEvent）：镜像可能滞后一帧。
                if (x.rev !== ev.baseRev) return x;
                return { ...x, ...patch };
              }),
            );
            // 摘要态（messages undefined）本来就没明细数组，不为它补拉；
            // 只有驻留态才按 inflightDetailsMissing 判计数与明细是否矛盾（缺明细/过期明细）。
            const local = threadsRef.current.find((x) => x.id === tid);
            if (local && local.messages !== undefined && inflightDetailsMissing({ ...local, ...patch })) {
              refreshOne(tid);
            }
            return;
          }
          // 版本对不上或载荷非法（含三计数键全缺）：回退一次全量（rev 守卫落地）。
          refreshIfBehind(ev, tid);
          return;
        }
        if (et === "thread.recap_updated") {
          // 轮末小结落库：载荷就是 RecapPayload{index,text}（小写键），
          // 直接并进本地 recaps（键=下标十进制串），不必为一条小结拉 MB 级全量快照。
          const verdict = revVerdict(ev, tid);
          if (verdict === "applied") return;
          const rp = asRecord(ev.payload);
          const index = rp.index;
          const text = rp.text;
          const evRev = ev.rev;
          if (
            verdict === "patch" &&
            typeof evRev === "number" &&
            typeof index === "number" &&
            Number.isInteger(index) &&
            index >= 0 &&
            typeof text === "string"
          ) {
            setThreads((prev) =>
              prev.map((x) => {
                if (x.id !== tid) return x;
                // 版本二次确认（同 applyAppendEvent）：镜像可能滞后一帧。
                if (x.rev !== ev.baseRev) return x;
                return {
                  ...x,
                  rev: evRev,
                  recaps: { ...x.recaps, [String(index)]: text },
                };
              }),
            );
            return;
          }
          // 版本对不上或载荷非法：仍走全量快照（recaps 唯一真值）。
          refreshIfBehind(ev, tid);
          return;
        }
        if (et === "thread.completed" || et === "thread.failed" || et === "thread.interrupted") {
          dropPending(tid);
          // thread.interrupted 载荷带停态字符串（"cancelled"|"interrupted"|"paused"|"suspended"）：
          // 乐观态与后端一致，不再一律先显示成 cancelled；缺失/非法回退 cancelled。
          const interruptedPayload: StopStatus = typeof ev.payload === "string" &&
            (ev.payload === "cancelled" || ev.payload === "interrupted" || ev.payload === "paused" || ev.payload === "suspended")
            ? (ev.payload as StopStatus)
            : "cancelled";
          const optimistic: Status = et === "thread.completed"
            ? "succeeded"
            : et === "thread.failed"
              ? "failed"
              : interruptedPayload;
          setThreads((prev) => prev.map((x) => (x.id === tid ? { ...x, status: optimistic } : x)));
          if (et === "thread.completed") setBackend("idle", connectedBackendText());
          else if (et === "thread.failed") setBackend("failed", failedBackendText());
          else {
            const stop = interruptedBackend(interruptedPayload);
            setBackend(stop.state, stop.text);
          }
          retryingRef.current = null;
          // 乐观 status 先行：本地 status 不再卡 running，shouldShowLive 与 scroll streaming 类即时退场。
          // 本地收敛到最终状态需要一次全量（持久消息只在快照里）；丢了还有 resync 兜底
          //（seq 缺号 / 服务端 resync 帧），只在失败时补一次限次重试（终态之后没有新事件再来）。
          // 本地 rev 已 ≥ 事件 rev = 幂等重放，快照内容本地已有，不用再拉。
          if (revVerdict(ev, tid) === "applied") {
            deleteLive(tid);
            if (et === "thread.completed" || et === "thread.failed") onInboxDirty?.();
            return;
          }
          // 原子交接：完成瞬间先留着 live（高度不塌），等全量回来再同帧清 live + 并历史。
          // 之前“先清 live 再异步拉全量”两帧：新 Thread 首轮 live 一清就塌到只剩短历史
          //（max=0，scrollTop 被 clamp 到开头），全量长回来时还停在开头。
          // 现在同帧交接，scrollTop 数字不动=视觉不动，完成是什么状态就 stay。
          refreshOne(tid, { clearLive: true, retries: 1 });
          if (et === "thread.completed" || et === "thread.failed") onInboxDirty?.();
          return;
        }
        refreshIfBehind(ev, tid);
      },
    });
    return () => {
      cancelled = true;
      if (raf) cancelAnimationFrame(raf);
      off();
    };
  }, [online, sinceCursor, setThreads, setSelectedThreadId, setBackend, setBranches, setOpenBranchIds, loadedRef, onThreadGone, residentKeep, onInboxDirty]);

  return { liveMap, setLiveMap };
}
