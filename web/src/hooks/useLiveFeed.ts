import { useEffect, useRef, useState } from "react";
import type { Block, Branch, Message, Status, Thread } from "../types";
import { getThread, listBranches, subscribeEvents } from "../api/client";
import { isThreadGoneError } from "../components/tailDrafts";
import { collectSubtreeIds, loadBranchFullThreads, reconcileThreads, stripThread, upsertThread } from "../api/threads";
import { log } from "../log";
import { asRecord, asString } from "../utils/asRecord";
import { normalizeUsage } from "../utils/usage";
import {
  EMPTY_LIVE_BUF,
  liveBufAfterEvent,
  liveBufAfterReasoningDone,
  mergeLiveDelta,
  type LiveBuf,
} from "./liveBuf";

// tool_finished 增量载荷解析（后端 transport.ToolFinishedPayload，经 SSE 下发为小写键）。
// 合法即 {messages(1-2 条), total}，非法/缺失回 null 调用方回退全量。
type IncrementalPayload = { messages: Message[]; total: number };
const BLOCK_KINDS = new Set([
  "text",
  "reasoning",
  "reasoning_summary",
  "toolcall",
  "toolresult",
  "dispatch",
  "done",
  "image",
]);
function parseIncrementalBlock(raw: unknown): Block {
  const r = asRecord(raw);
  const kindRaw = asString(r.kind ?? r.Kind);
  const kind = (BLOCK_KINDS.has(kindRaw) ? kindRaw : "text") as Block["Kind"];
  const out: Block = {
    Kind: kind,
    Text: asString(r.text ?? r.Text),
    ToolID: asString(r.toolId ?? r.ToolID),
    Name: asString(r.name ?? r.Name),
    Args: asString(r.args ?? r.Args),
    IsErr: !!((r as Record<string, unknown>).isErr ?? r.IsErr),
  };
  const imageId = r.imageId ?? r.ImageID;
  const imageUrl = r.imageUrl ?? r.ImageURL ?? r.ImageUrl;
  if (typeof imageId === "string" && imageId !== "") out.ImageID = imageId;
  if (typeof imageUrl === "string" && imageUrl !== "") out.ImageURL = imageUrl;
  return out;
}
function parseToolFinishedPayload(payload: unknown): IncrementalPayload | null {
  const r = asRecord(payload);
  const rawMsgs = r.messages ?? r.Messages;
  const rawTotal = r.total ?? r.Total;
  if (!Array.isArray(rawMsgs) || typeof rawTotal !== "number" || !Number.isInteger(rawTotal)) return null;
  if (rawMsgs.length === 0 || rawMsgs.length > 2 || rawTotal < 0) return null;
  const messages: Message[] = [];
  for (const m of rawMsgs) {
    const mr = asRecord(m);
    const role = asString(mr.role ?? mr.Role);
    if (role !== "assistant" && role !== "tool" && role !== "user") return null;
    const blocksRaw = mr.blocks ?? mr.Blocks;
    if (!Array.isArray(blocksRaw)) return null;
    messages.push({
      Role: role as Message["Role"],
      Blocks: blocksRaw.map(parseIncrementalBlock),
      ...(() => {
        const at = mr.at ?? mr.At;
        return typeof at === "string" && at !== "" ? { At: at } : {};
      })(),
    });
  }
  return { messages, total: rawTotal };
}

// SSE + liveMap 增量聚合：原来全挤在 App.tsx 的大 useEffect 里，这里收敛一处。
// - 流式 delta（text/reasoning/summary/tool_args）攒在局部 pending，rAF 一帧 flush 一次 setLiveMap，
//   把 50-100evt/s 合成 60fps（Vercel streamdown 同理），肉眼无差、React 压力降一个数量级。
// - 结构性事件（turn_started/tool_started/终态/删除）直接改 liveMap 并丢弃该 Thread pending，防旧增量清空后又冒出来。
// - turn_started/终态之外的 task.updated 未知载荷不拉全量，避免逐 delta 轰后端；
//   tool_finished 命中增量载荷就免 GET（非法/对不上才兜底全量），
//   completed/failed/interrupted/title_updated 仍拉全量兜底
//   （标题 runLoop 起手并行精修，title_updated 到即刷新侧栏）。
// - usage 增量累计进 threads[threadId].usage（与后端 Thread 元数据累计口径一致），
//   状态栏直接读选中 Thread.usage，不再走瞬时 status 字符串。
export function useLiveFeed({
  online,
  threads,
  setThreads,
  setSelectedThreadId,
  setBackendText,
  setBranches,
  setOpenBranchIds,
  loadedRef,
  onThreadGone,
}: {
  online: boolean;
  threads: Thread[];
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setBackendText: React.Dispatch<React.SetStateAction<string>>;
  setBranches?: React.Dispatch<React.SetStateAction<Branch[]>>;
  setOpenBranchIds?: React.Dispatch<React.SetStateAction<string[]>>;
  // 已拉过摘要的Branch集（App 持有）：重连对账只重拉已展开的 Branch，未展开的不惊动。
  loadedRef: React.RefObject<Set<string>>;
  // SSE 确认 Thread 已删除时通知宿主清理按 Thread 存的本地记忆（tabs）：hook 不感知 tabsByThread 的形状。
  onThreadGone?: (drop: Set<string>) => void;
}) {
  const [liveMap, setLiveMap] = useState<Record<string, LiveBuf>>({});
  // threads 快照 + 已确认长度：事件回调内同步读最新，不触发重订阅。
  // lenRef 优先（增量命中后同步更新，覆盖 render 滞后）；缺失回 threadsRef 全量长度。
  const threadsRef = useRef(threads);
  // ref 只在 commit 后同步（render 期写 ref 会被 react/refs 拦）；SSE 回调都在 commit 后触发，
  // 且本同步必须跑在订阅 effect 之前，声明顺序即保证。
  useEffect(() => {
    threadsRef.current = threads;
  }, [threads]);
  const lenRef = useRef<Record<string, number>>({});

  useEffect(() => {
    if (!online) return;
    type Pending = Record<string, LiveBuf>;
    const pending: Pending = {};
    let raf = 0;
    // 取消订阅（下线/重订）后，在途的重连对账请求不再落地。
    let cancelled = false;
    const timers = new Set<number>();
    const later = (fn: () => void, ms: number) => {
      const h = window.setTimeout(() => {
        timers.delete(h);
        fn();
      }, ms);
      timers.add(h);
    };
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
    const clearLiveAfterToolFinished = (tid: string) => {
      setLiveMap((prev) => {
        if (!(tid in prev)) return prev;
        const next = { ...prev };
        next[tid] = liveBufAfterEvent(prev[tid], "thread.tool_finished");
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
      delete lenRef.current[tid];
      // 增量与 live 一并清：只摘列表不清缓冲，残留的 rAF 增量会把已删 Thread 又画回来。
      dropPending(tid);
      onThreadGone?.(new Set([tid]));
      setThreads((prev) => prev.filter((x) => x.id !== tid));
      setSelectedThreadId((prev) => (prev === tid ? "" : prev));
      deleteLive(tid);
    };
    const getKnownLen = (id: string): number | null => {
      if (id in lenRef.current) return lenRef.current[id];
      const cur = threadsRef.current.find((x) => x.id === id);
      if (!cur) return null;
      if (cur.messages !== undefined) return cur.messages.length;
      // 摘要态无常驻长度，回退摘要的 messageCount；老后端两者皆无则 null 走全量兜底。
      return typeof cur.messageCount === "number" ? cur.messageCount : null;
    };
    // 驻留判定：该 id 在当前 threads 快照中有 messages（[] 亦算驻留，undefined 才是摘要态）。
    const isResident = (id: string): boolean =>
      threadsRef.current.find((x) => x.id === id)?.messages !== undefined;
    // 全量落库按驻留剥离：非驻留Thread 只更新摘要字段，不把历史常驻内存；驻留判定以到达时刻快照为准。
    const upsertWithResident = (id: string, full: Thread) => {
      const resident = isResident(id);
      lenRef.current[id] = full.messages?.length ?? 0;
      setThreads((prev) => upsertThread(prev, resident ? full : stripThread(full)));
    };
    const refreshOne = (id: string) => {
      getThread(id)
        .then((t) => {
          upsertWithResident(id, t);
        })
        .catch((err) => {
          if (!isThreadGoneError(err)) {
            log.warn("feed.refresh_failed", `getThread(${id}) 瞬时失败，保留本地Thread`, err);
            return;
          }
          // 删后竞态：全量拉取 404 已无此Thread，本地摘除。走 removeGoneThread 统一口径
          //（长度记忆/pending/live/tabs/列表/选中一起摘），不留半摘除的幽灵。
          removeGoneThread(id);
        });
    };
    const removeSubtree = (id: string) => {
      // 先从当前 threadsRef 算整棵子树的 drop 集：选中态要连后代一起清，
      // 否则选中SubThread 被删后 selectedThreadId 悬空指向已不存在的 Thread。
      const drop = collectSubtreeIds(threadsRef.current, id);
      onThreadGone?.(drop);
      for (const did of drop) dropPending(did);
      // 长度记忆随子树一起摘除，防复用旧 total 误判。
      for (const did of drop) delete lenRef.current[did];
      setThreads((prev) => prev.filter((t) => !drop.has(t.id)));
      setSelectedThreadId((prev) => (prev === "" || !drop.has(prev) ? prev : ""));
      setLiveMap((prev) => {
        if (![...drop].some((did) => did in prev)) return prev;
        const next = { ...prev };
        for (const did of drop) delete next[did];
        return next;
      });
    };
    // 断线重连后的一次全量对账。
    // 为何需要：后端 SSE 是内存 fanout（无 id/Last-Event-ID，Publish 无订阅者即丢），断线期间
    // （后端原地重启/网络抖动/休眠唤醒）的 thread.tool_finished/completed/failed/interrupted/deleted
    // 不会补发；而本 hook 全部状态迁移只靠事件驱动，于是一个 turn 如果在断线里收尾，
    // status 就永远停在 running（底栏停止钮常驻、shouldShowLive 恒真、消息缺后半段）。
    // 所以在重连成功这一个离散时刻主动拉一次真值（Branch + 已展开 Branch 的摘要 + 驻留全量），
    // 不加轮询定时器：续传能力属于后端协议，这里只是把丢事件造成的不一致补回来。
    const resyncOnce = async () => {
      // 旧连接残留的 rAF 增量先落地，后续按真值统一清理（否则清理后迟到又被加回来）。
      flushPending();
      let brs: Branch[];
      try {
        brs = await listBranches();
      } catch (e) {
        log.warn("feed.resync_branches_failed", "重连对账拉 Branch 列表失败，保留本地状态等下次重连", e);
        return;
      }
      if (cancelled) return;
      const liveBranchIds = new Set(brs.map((b) => b.id));
      setBranches?.(brs);
      setOpenBranchIds?.((prev) => prev.filter((id) => liveBranchIds.has(id)));
      // 断线期被删的 Branch：展开记忆一并清，与 branch.deleted 同口径，也防它日后被展开时被 loadedRef 短路。
      for (const id of loadedRef.current) if (!liveBranchIds.has(id)) loadedRef.current.delete(id);
      // 只重拉「已展开加载过摘要」的 Branch；未展开的保持未加载（展开时自会拉）。
      const loaded = brs.filter((b) => loadedRef.current.has(b.id));
      const fetched = await Promise.all(
        loaded.map(async (b) => {
          try {
            return { id: b.id, list: await loadBranchFullThreads(b) };
          } catch (e) {
            log.warn("feed.resync_branch_failed", `重连对账拉摘要失败，该 Branch 保持本地状态 branch=${b.id}`, e);
            return { id: b.id, list: null };
          }
        }),
      );
      if (cancelled) return;
      const reconciled = new Set(fetched.filter((r) => r.list !== null).map((r) => r.id));
      const fresh = fetched.flatMap((r) => r.list ?? []);
      const freshById = new Map(fresh.map((t) => [t.id, t]));
      const prev = threadsRef.current;
      // 断线期被删的 Thread（含整棵子树、含被删 Branch 下的）：与 thread.deleted 同口径摘除。
      const roots = new Set<string>();
      for (const t of prev) {
        if (!liveBranchIds.has(t.branchId)) roots.add(t.id);
        else if (reconciled.has(t.branchId) && !freshById.has(t.id)) roots.add(t.id);
      }
      const gone = new Set<string>();
      for (const id of roots) for (const did of collectSubtreeIds(prev, id)) gone.add(did);
      if (gone.size > 0) {
        onThreadGone?.(gone);
        for (const id of gone) delete lenRef.current[id];
        setSelectedThreadId((cur) => (cur !== "" && gone.has(cur) ? "" : cur));
      }
      // 长度记忆整体作废：断线期丢过落盘事件，旧 total 已不可信。删掉让 getKnownLen 回落
      // 到摘要 messageCount/本地实际长度，增量对不上只会退回一次全量，不会误判「已是最新」。
      for (const id of Object.keys(lenRef.current)) delete lenRef.current[id];
      // 驻留（有 messages）的本地条目：保留本地全量消息与草稿，只同步真值摘要字段，
      // 当前在看的 Thread 不会因对账而丢内容，滚动位置与正在输入的草稿也不动。
      const residents = prev.filter((t) => t.messages !== undefined && !gone.has(t.id));
      setThreads((cur) => reconcileThreads(cur, fresh, gone));
      // live 增量按真值清理：已非 running 的（断线期已收尾）增量属于上轮 turn，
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
      // 驻留 Thread 的历史可能缺断线期的后半段：真值已非 running（终态丢了）、条数对不上
      //（中途丢过 tool_finished 落盘）或该 Branch 摘要本轮没核到，就补一次全量；
      // 仍在 running 且条数相符的不动，不重置滚动、不碰正在看的正文。
      for (const t of residents) {
        const f = freshById.get(t.id);
        const localLen = t.messages?.length ?? 0;
        if (!f || f.status !== "running" || (typeof f.messageCount === "number" && f.messageCount !== localLen)) {
          refreshOne(t.id);
        }
      }
      // 底栏瞬时文案也可能停在 running…/tool: x：真值里（含未参与对账的本地条目）无人 running 就复位。
      const anyRunning =
        fresh.some((t) => t.status === "running") ||
        prev.some((t) => t.status === "running" && !gone.has(t.id) && !freshById.has(t.id));
      if (!anyRunning) setBackendText("connected（/api）");
    };
    // 一次重连只对账一次；对账在途时又重连只置位，收尾后补跑一轮，防连续抖动拉爆。
    let resyncing = false;
    let resyncQueued = false;
    const onReconnect = () => {
      if (resyncing) {
        resyncQueued = true;
        return;
      }
      resyncing = true;
      void resyncOnce().finally(() => {
        resyncing = false;
        if (cancelled || !resyncQueued) return;
        resyncQueued = false;
        onReconnect();
      });
    };
    const off = subscribeEvents(
      (ev) => {
        const t = ev.type;
        // branch.deleted 的 ThreadID 为空、BranchID 为被删 Branch（各 Thread thread.deleted 先行）：
        // 跨端同步时摘 Branch + 摘其下 Thread + 收展开态；选中与增量由先行的 thread.deleted 逐条清，这里只兜底。
        if (t === "branch.deleted") {
          const bid = ev.branchId ?? "";
          if (!bid) return;
          setBranches?.((prev) => prev.filter((b) => b.id !== bid));
          setOpenBranchIds?.((prev) => prev.filter((id) => id !== bid));
          // 长度记忆随Branch 内Thread一起清，防残留 total 误判后续增量。
          const branchDrop = new Set<string>();
          for (const x of threadsRef.current) {
            if (x.branchId === bid) {
              delete lenRef.current[x.id];
              branchDrop.add(x.id);
            }
          }
          if (branchDrop.size > 0) onThreadGone?.(branchDrop);
          setThreads((prev) => prev.filter((x) => x.branchId !== bid));
          return;
        }
        if (!ev.threadId) return;
        if (t === "thread.deleted") {
          removeSubtree(ev.threadId);
          return;
        }
        if (t === "thread.created") {
          getThread(ev.threadId)
            .then((th) => {
              upsertWithResident(ev.threadId, th);
            })
            .catch((err) => {
              if (!isThreadGoneError(err)) {
                log.warn("feed.thread_created_refetch_failed", `getThread(${ev.threadId}) 新建补拉失败`, err);
              }
            });
          return;
        }
        if (t === "thread.archived") {
          const p = ev.payload;
          if (typeof p === "boolean") {
            const archived = p;
            setThreads((prev) =>
              prev.map((x) =>
                x.id === ev.threadId
                  ? { ...x, status: archived ? ("archived" as Status) : ("pending" as Status) }
                  : x,
              ),
            );
            // 与本地归档邻位落点不一致是既有行为（本地走 neighbor，这里清空），
            // 本次只去开关耦合，不统一，列规划项。
            if (archived) {
              setSelectedThreadId((prev) => (prev === ev.threadId ? "" : prev));
            }
          }
          refreshOne(ev.threadId);
          return;
        }
        if (t === "thread.turn_started") {
          dropPending(ev.threadId);
          setLiveMap((prev) => ({ ...prev, [ev.threadId]: { ...EMPTY_LIVE_BUF } }));
          setBackendText("running…");
          refreshOne(ev.threadId);
          return;
        }
        if (t === "thread.task_updated") {
          const p = ev.payload as unknown;
          if (typeof p === "string") {
            if (p.trim() !== "") setBackendText(p);
            return;
          }
          if (p && typeof p === "object") {
            const o = p as Record<string, unknown>;
            const kind = String(o.Type ?? o.type ?? "");
            if (kind === "compact_progress") {
              const d = String(o.Text ?? o.text ?? "");
              if (d) queueDelta(ev.threadId, "compact", d);
              return;
            }
            if (kind === "compact_progress_done") {
              clearCompact(ev.threadId);
              return;
            }
            // 压缩进度块若在，说明压缩已结束、正式增量开始：done 事件即便丢了也顺手清掉。
            clearCompact(ev.threadId);
            // 思考块结束：先 flush 同帧 pending（保证尾片不漏），再用后端全量文本落块并清走马灯。
            // reasoning_done 与 reasoning_summary_done 是独立字段的结束边界，不等整个 assistant 落盘。
            if (kind === "reasoning_done" || kind === "reasoning_summary_done") {
              const d = String(o.Text ?? o.text ?? "");
              if (!d) return;
              flushPending();
              setLiveMap((prev) => {
                const cur = prev[ev.threadId] ?? { ...EMPTY_LIVE_BUF };
                const next = liveBufAfterReasoningDone(
                  cur,
                  kind === "reasoning_done" ? "reasoning" : "summary",
                  d,
                );
                return next === cur ? prev : { ...prev, [ev.threadId]: next };
              });
              return;
            }
            if (kind === "text_delta") {
              const d = String(o.Text ?? o.text ?? "");
              if (d) queueDelta(ev.threadId, "text", d);
              return;
            }
            if (kind === "reasoning_delta") {
              const d = String(o.Text ?? o.text ?? "");
              if (d) queueDelta(ev.threadId, "thinking", d);
              return;
            }
            if (kind === "reasoning_summary_delta") {
              const d = String(o.Text ?? o.text ?? "");
              if (d) queueDelta(ev.threadId, "summary", d);
              return;
            }
            if (kind === "tool_args_delta") {
              const d = String(o.ToolArgsDelta ?? o.toolArgsDelta ?? o.args ?? "");
              const toolName = String(o.ToolName ?? o.toolName ?? "");
              if (d || toolName) queueDelta(ev.threadId, "tool", d, toolName);
              return;
            }
            if (kind === "usage") {
              const { input: inp, output: out, cached } = normalizeUsage(o.Usage ?? o.usage);
              if (inp == null && out == null && cached == null) return;
              setThreads((prev) =>
                prev.map((t) => {
                  if (t.id !== ev.threadId) return t;
                  const cur = normalizeUsage(t.usage);
                  // 累加口径与后端 addUsage 一致：已有 + 增量；任一侧有值即建账。
                  const nextIn = inp != null || cur.input != null ? (cur.input ?? 0) + (inp ?? 0) : undefined;
                  const nextOut = out != null || cur.output != null ? (cur.output ?? 0) + (out ?? 0) : undefined;
                  const nextHit = cached != null || cur.cached != null ? (cur.cached ?? 0) + (cached ?? 0) : undefined;
                  return {
                    ...t,
                    usage: { inputTokens: nextIn, outputTokens: nextOut, cachedTokens: nextHit },
                  };
                }),
              );
              return;
            }
            if (kind === "done") return;
          }
          return;
        }
        if (t === "thread.tool_started") {
          const name = (ev.payload as unknown)?.toString?.() ?? "";
          if (name) setBackendText(`tool: ${name}`);
          // 工具切换只清本轮 tool 参数残留，不清已流出的正文/思考：
          // 之前直接整块 EMPTY 会把看着的正文抽掉（高塌一下），完成态再长回来就是一跳。
          // toolName 同步记下（走马灯前缀），与参数残留一并清掉旧的。
          if (pending[ev.threadId]) {
            pending[ev.threadId].tool = "";
            pending[ev.threadId].toolName = name;
          }
          setLiveMap((prev) => {
            const cur = prev[ev.threadId];
            if (cur && cur.tool === "" && cur.toolName === name) return prev;
            const base = cur ? liveBufAfterEvent(cur, "thread.tool_started") : { ...EMPTY_LIVE_BUF };
            return { ...prev, [ev.threadId]: { ...base, toolName: name } };
          });
          return;
        }
        if (t === "thread.tool_finished") {
          // 后端 appendAssistant 在 runTools 前、tool_finished 在 appendToolResult 后发布：
          // 载荷带本次落盘的 1-2 条与落盘后总数，命中即可免 GET 全量。
          // dropPending 先行，防 rAF 残留增量在清 live 后又冒出来（A+B 重叠）。
          dropPending(ev.threadId);
          const parsed = parseToolFinishedPayload(ev.payload);
          const known = parsed ? getKnownLen(ev.threadId) : null;
          if (parsed && known !== null && known + parsed.messages.length === parsed.total) {
            lenRef.current[ev.threadId] = parsed.total;
            clearLiveAfterToolFinished(ev.threadId);
            // 非驻留Thread不把增量消息常驻：长度已更新、live 已清，历史待选中补拉时一并取回。
            if (!isResident(ev.threadId)) return;
            setThreads((prev) => {
              // 同一 ToolID 已在历史里（重复事件/全量竞态）就不追加，防重复块。
              const seen = new Set<string>();
              for (const m of prev.find((x) => x.id === ev.threadId)?.messages ?? []) {
                for (const b of m.Blocks ?? []) {
                  if (b.Kind === "toolresult" && b.ToolID) seen.add(b.ToolID);
                }
              }
              if (
                parsed.messages.some((m) =>
                  (m.Blocks ?? []).some(
                    (b) => b.Kind === "toolresult" && b.ToolID !== "" && seen.has(b.ToolID),
                  ),
                )
              ) {
                return prev;
              }
              return prev.map((x) =>
                x.id === ev.threadId
                  ? { ...x, messages: [...(x.messages ?? []), ...parsed.messages] }
                  : x,
              );
            });
            return;
          }
          if (parsed && known !== null && known >= parsed.total) {
            // 重复/过期事件：历史已是落盘后状态，只清 live，不再并历史。
            clearLiveAfterToolFinished(ev.threadId);
            return;
          }
          // 载荷缺失/非法、长度对不上或本地无 Thread：回退全量，交接口径与终态一致。
          // 单次重试兜底瞬时抖动；仍失败只清 tool 参数残留（ticker 幽灵），正文/思考保留等下次全量。
          const toolTid = ev.threadId;
          const fetchToolFull = (retriesLeft: number) => {
            getThread(toolTid)
              .then((full) => {
                upsertWithResident(toolTid, full);
                clearLiveAfterToolFinished(toolTid);
              })
              .catch((err) => {
                if (isThreadGoneError(err)) {
                  removeGoneThread(toolTid);
                  return;
                }
                if (retriesLeft > 0) {
                  later(() => fetchToolFull(retriesLeft - 1), 1000);
                  return;
                }
                log.warn("feed.tool_finished_refetch_failed", `getThread(${toolTid}) tool_finished 回退失败，已重试仍失败，仅清 tool 防 ticker 幽灵`, err);
                setLiveMap((prev) => {
                  if (!(toolTid in prev) || prev[toolTid].tool === "") return prev;
                  const next = { ...prev };
                  next[toolTid] = liveBufAfterEvent(prev[toolTid], "thread.tool_started");
                  return next;
                });
              });
          };
          fetchToolFull(1);
          return;
        }
        if (t === "thread.compacted") {
          // 压缩完成：清掉压缩进度块（done 增量可能丢），拉全量让摘要 user 块进入历史。
          clearCompact(ev.threadId);
          refreshOne(ev.threadId);
          return;
        }
        if (t === "thread.title_updated") {
          // 标题并行精修完成：只刷该 Thread 全量（侧栏+流顶标题），不碰 live 增量与后端状态。
          refreshOne(ev.threadId);
          return;
        }
        if (t === "thread.completed" || t === "thread.failed" || t === "thread.interrupted") {
          dropPending(ev.threadId);
          const terminalTid = ev.threadId;
          const optimistic: Status =
            t === "thread.completed" ? "succeeded" : t === "thread.failed" ? "failed" : "cancelled";
          setThreads((prev) =>
            prev.map((x) => (x.id === terminalTid ? { ...x, status: optimistic } : x)),
          );
          if (t === "thread.completed") setBackendText("connected（/api）");
          else if (t === "thread.failed") setBackendText("failed，见日志");
          else setBackendText("cancelled");
          // 原子交接：完成瞬间先留着 live（高度不塌），等全量回来再同帧清 live + 并历史。
          // 之前“先清 live 再异步拉全量”两帧：新 Thread 首轮 live 一清就塌到只剩短历史
          //（max=0，scrollTop 被 clamp 到开头），全量长回来时还停在开头。
          // 现在同帧交接，scrollTop 数字不动=视觉不动，完成是什么状态就 stay。
          // 乐观 status 先行：本地 status 不再卡 running，shouldShowLive 与 scroll streaming 类即时退场；
          // 瞬时失败按 1s/2s/4s 最多重试 3 次，仍失败强制删 live 防永久幽灵（404 才摘除）。
          const terminalDelays = [1000, 2000, 4000];
          const fetchTerminal = (idx: number) => {
            getThread(terminalTid)
              .then((full) => {
                upsertWithResident(terminalTid, full);
                deleteLive(terminalTid);
              })
              .catch((err) => {
                if (isThreadGoneError(err)) {
                  removeGoneThread(terminalTid);
                  return;
                }
                if (idx < terminalDelays.length) {
                  later(() => fetchTerminal(idx + 1), terminalDelays[idx]);
                  return;
                }
                log.warn("feed.terminal_refetch_failed", `getThread(${terminalTid}) 终态重试 3 次仍失败，强制清 live 防幽灵`, err);
                deleteLive(terminalTid);
              });
          };
          fetchTerminal(0);
          return;
        }
        refreshOne(ev.threadId);
      },
      (err) => log.warn("feed.sse_error", "SSE 连接出错或事件解析失败（浏览器将自动重连）", err),
      onReconnect,
    );
    return () => {
      cancelled = true;
      if (raf) cancelAnimationFrame(raf);
      for (const h of timers) clearTimeout(h);
      off();
    };
  }, [online, setThreads, setSelectedThreadId, setBackendText, setBranches, setOpenBranchIds, loadedRef, onThreadGone]);

  return { liveMap, setLiveMap };
}
