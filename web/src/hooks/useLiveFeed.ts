import { useEffect, useRef, useState } from "react";
import type { Block, Branch, Message, Status, Thread } from "../types";
import type { StatusInfo } from "../components/StatusBar";
import { getThread, subscribeEvents } from "../api/client";
import { upsertThread } from "../api/threads";
import { EMPTY_LIVE_BUF, liveBufAfterEvent, mergeLiveDelta, type LiveBuf } from "./liveBuf";

export type { LiveBuf };

// tool_finished 增量载荷解析（后端 transport.ToolFinishedPayload，经 SSE 下发为小写键）。
// 合法即 {messages(1-2 条), total}，非法/缺失回 null 调用方回退全量。
type IncrementalPayload = { messages: Message[]; total: number };
function asRecord(raw: unknown): Record<string, unknown> {
  return typeof raw === "object" && raw !== null ? (raw as Record<string, unknown>) : {};
}
function asString(v: unknown): string {
  return typeof v === "string" ? v : "";
}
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
    });
  }
  return { messages, total: rawTotal };
}

// SSE + liveMap 增量聚合：原来全挤在 App.tsx 的大 useEffect 里，这里收敛一处。
// - 流式 delta（text/reasoning/summary/tool_args）攒在局部 pending，rAF 一帧 flush 一次 setLiveMap，
//   把 50-100evt/s 合成 60fps（Vercel streamdown 同理），肉眼无差、React 压力降一个数量级。
// - 结构性事件（turn_started/tool_started/终态/删除）直接改 liveMap 并丢弃该会话 pending，防旧增量清空后又冒出来。
// - turn_started/终态之外的 task.updated 未知载荷不拉全量，避免逐 delta 轰后端；
//   tool_finished 命中增量载荷就免 GET（非法/对不上才兜底全量），
//   completed/failed/interrupted/title_updated 仍拉全量兜底
//   （标题 runLoop 起手并行精修，title_updated 到即刷新侧栏）。
// - usage 增量累计进 threads[threadId].usage（与后端 Thread 元数据累计口径一致），
//   状态栏直接读选中 Thread.usage，不再走瞬时 status 字符串。
export function useLiveFeed({
  online,
  showArchived,
  threads,
  setThreads,
  setSelectedThreadId,
  setStatus,
  setBranches,
  setOpenBranchIds,
}: {
  online: boolean;
  showArchived: boolean;
  threads: Thread[];
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setStatus: React.Dispatch<React.SetStateAction<StatusInfo>>;
  setBranches?: React.Dispatch<React.SetStateAction<Branch[]>>;
  setOpenBranchIds?: React.Dispatch<React.SetStateAction<string[]>>;
}) {
  const [liveMap, setLiveMap] = useState<Record<string, LiveBuf>>({});
  // threads 快照 + 已确认长度：事件回调内同步读最新，不触发重订阅。
  // lenRef 优先（增量命中后同步更新，覆盖 render 滞后）；缺失回 threadsRef 全量长度。
  const threadsRef = useRef(threads);
  threadsRef.current = threads;
  const lenRef = useRef<Record<string, number>>({});

  useEffect(() => {
    if (!online) return;
    type Pending = Record<string, LiveBuf>;
    const pending: Pending = {};
    let raf = 0;
    const timers: number[] = [];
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
          if (!d.text && !d.thinking && !d.summary && !d.tool && !d.compact) continue;
          const cur = next[tid] ?? { ...EMPTY_LIVE_BUF };
          next[tid] = mergeLiveDelta(cur, d);
          changed = true;
        }
        return changed ? next : prev;
      });
    };
    const queueDelta = (tid: string, field: keyof LiveBuf, d: string) => {
      if (!d) return;
      const cur = pending[tid] ?? { ...EMPTY_LIVE_BUF };
      cur[field] += d;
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
    // 仅真不存在（404）才允许删本地会话：client.ts reqInner 抛错只保留 message，
    // 有 {error} 时状态码被后端原文覆盖，GET /api/threads/{id} 的 404 是 "Thread {id} 不存在"
    // （后端 statusFor 对含“不存在”一律 404）；无 JSON 体回退 "GET … -> 404"。
    // 网络抖动为 "后端不可达：…" / 5xx，不含这两者，绝不能放大成误删。
    const isThreadGone = (err: unknown): boolean => {
      if ((err as { status?: unknown } | null)?.status === 404) return true;
      const msg = err instanceof Error ? err.message : String(err ?? "");
      return /\b404\b/.test(msg) || msg.includes("不存在");
    };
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
      setThreads((prev) => prev.filter((x) => x.id !== tid));
      setSelectedThreadId((prev) => (prev === tid ? "" : prev));
      deleteLive(tid);
    };
    const getKnownLen = (id: string): number | null => {
      if (id in lenRef.current) return lenRef.current[id];
      const cur = threadsRef.current.find((x) => x.id === id);
      return cur ? (cur.messages?.length ?? 0) : null;
    };
    const refreshOne = (id: string) => {
      getThread(id)
        .then((t) => {
          lenRef.current[id] = t.messages?.length ?? 0;
          setThreads((prev) => upsertThread(prev, t));
        })
        .catch((err) => {
          if (!isThreadGone(err)) {
            console.warn(`[useLiveFeed] getThread(${id}) 瞬时失败，保留本地会话`, err);
            return;
          }
          // 删后竞态：全量拉取 404 已无此会话，本地摘除；长度记忆一并清掉。
          delete lenRef.current[id];
          setThreads((prev) => prev.filter((x) => x.id !== id));
          setSelectedThreadId((prev) => (prev === id ? "" : prev));
        });
    };
    const removeSubtree = (id: string) => {
      dropPending(id);
      // 长度记忆随子树一起摘除，防复用旧 total 误判。
      setThreads((prev) => {
        const drop = new Set<string>([id]);
        let grown = true;
        while (grown) {
          grown = false;
          for (const t of prev) {
            if (t.parentThreadId && drop.has(t.parentThreadId) && !drop.has(t.id)) {
              drop.add(t.id);
              grown = true;
            }
          }
        }
        for (const did of drop) delete lenRef.current[did];
        return prev.filter((t) => !drop.has(t.id));
      });
      setSelectedThreadId((prev) => (prev === "" ? prev : prev === id ? "" : prev));
      setLiveMap((prev) => {
        if (!(id in prev)) return prev;
        const next = { ...prev };
        delete next[id];
        return next;
      });
    };
    const off = subscribeEvents(
      (ev) => {
        const t = ev.type;
        // branch.deleted 的 ThreadID 为空、BranchID 为被删筐（各会话 thread.deleted 先行）：
        // 跨端同步时摘筐 + 摘其下会话 + 收展开态；选中与增量由先行的 thread.deleted 逐条清，这里只兜底。
        if (t === "branch.deleted") {
          const bid = ev.branchId ?? "";
          if (!bid) return;
          setBranches?.((prev) => prev.filter((b) => b.id !== bid));
          setOpenBranchIds?.((prev) => prev.filter((id) => id !== bid));
          // 长度记忆随筐内会话一起清，防残留 total 误判后续增量。
          for (const x of threadsRef.current) {
            if (x.branchId === bid) delete lenRef.current[x.id];
          }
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
              lenRef.current[ev.threadId] = th.messages?.length ?? 0;
              setThreads((prev) => upsertThread(prev, th));
            })
            .catch(() => {});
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
            if (archived && !showArchived) {
              setSelectedThreadId((prev) => (prev === ev.threadId ? "" : prev));
            }
          }
          refreshOne(ev.threadId);
          return;
        }
        if (t === "thread.turn_started") {
          dropPending(ev.threadId);
          setLiveMap((prev) => ({ ...prev, [ev.threadId]: { ...EMPTY_LIVE_BUF } }));
          setStatus((s) => ({ ...s, backend: "running…" }));
          refreshOne(ev.threadId);
          return;
        }
        if (t === "thread.task_updated") {
          const p = ev.payload as unknown;
          if (typeof p === "string") {
            if (p.trim() !== "") setStatus((s) => ({ ...s, backend: p }));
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
              if (d) queueDelta(ev.threadId, "tool", d);
              return;
            }
            if (kind === "usage") {
              const u = (o.Usage ?? o.usage ?? {}) as Record<string, unknown>;
              const asNum = (v: unknown): number | undefined =>
                typeof v === "number" && Number.isFinite(v) ? v : undefined;
              // 大小兼容 + 多协议缓存键：responses input_tokens_details.cached_tokens、
              // anthropic cache_read_input_tokens、chat prompt_tokens_details.cached_tokens
              // 在后端已归一为 CachedTokens/cachedTokens，前端再兜底直读。
              const inp = asNum(u.InputTokens ?? u.inputTokens ?? u.input_tokens);
              const out = asNum(u.OutputTokens ?? u.outputTokens ?? u.output_tokens);
              const details = (u.input_tokens_details ?? u.InputTokensDetails) as Record<string, unknown> | undefined;
              const cached =
                asNum(u.CachedTokens ?? u.cachedTokens ?? u.cached_tokens ?? u.cache_read_input_tokens) ??
                (details ? asNum(details.cached_tokens ?? details.CachedTokens) : undefined);
              if (inp == null && out == null && cached == null) return;
              setThreads((prev) =>
                prev.map((t) => {
                  if (t.id !== ev.threadId) return t;
                  const cur = (t.usage ?? {}) as Record<string, unknown>;
                  const curIn = asNum(cur.inputTokens ?? cur.InputTokens);
                  const curOut = asNum(cur.outputTokens ?? cur.OutputTokens);
                  const curHit = asNum(cur.cachedTokens ?? cur.CachedTokens);
                  // 累加口径与后端 addUsage 一致：已有 + 增量；任一侧有值即建账。
                  const nextIn = inp != null || curIn != null ? (curIn ?? 0) + (inp ?? 0) : undefined;
                  const nextOut = out != null || curOut != null ? (curOut ?? 0) + (out ?? 0) : undefined;
                  const nextHit = cached != null || curHit != null ? (curHit ?? 0) + (cached ?? 0) : undefined;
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
          if (name) setStatus((s) => ({ ...s, backend: `tool: ${name}` }));
          // 工具切换只清本轮 tool 参数残留，不清已流出的正文/思考：
          // 之前直接整块 EMPTY 会把看着的正文抽掉（高塌一下），完成态再长回来就是一跳。
          if (pending[ev.threadId]) pending[ev.threadId].tool = "";
          setLiveMap((prev) => {
            if (!(ev.threadId in prev)) return prev;
            const cur = prev[ev.threadId];
            if (cur.tool === "") return prev;
            const next = { ...prev };
            next[ev.threadId] = liveBufAfterEvent(cur, "thread.tool_started");
            return next;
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
          // 载荷缺失/非法、长度对不上或本地无会话：回退全量，交接口径与终态一致。
          // 单次重试兜底瞬时抖动；仍失败只清 tool 参数残留（ticker 幽灵），正文/思考保留等下次全量。
          const toolTid = ev.threadId;
          const fetchToolFull = (retriesLeft: number) => {
            getThread(toolTid)
              .then((full) => {
                lenRef.current[toolTid] = full.messages?.length ?? 0;
                setThreads((prev) => upsertThread(prev, full));
                clearLiveAfterToolFinished(toolTid);
              })
              .catch((err) => {
                if (isThreadGone(err)) {
                  removeGoneThread(toolTid);
                  return;
                }
                if (retriesLeft > 0) {
                  timers.push(window.setTimeout(() => fetchToolFull(retriesLeft - 1), 1000));
                  return;
                }
                console.warn(`[useLiveFeed] getThread(${toolTid}) tool_finished 回退失败，已重试仍失败，仅清 tool 防 ticker 幽灵`, err);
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
          // 标题并行精修完成：只刷该会话全量（侧栏+流顶标题），不碰 live 增量与后端状态。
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
          if (t === "thread.completed") setStatus((s) => ({ ...s, backend: "connected（/api）" }));
          else if (t === "thread.failed") setStatus((s) => ({ ...s, backend: "failed，见日志" }));
          else setStatus((s) => ({ ...s, backend: "cancelled" }));
          // 原子交接：完成瞬间先留着 live（高度不塌），等全量回来再同帧清 live + 并历史。
          // 之前“先清 live 再异步拉全量”两帧：新会话首轮 live 一清就塌到只剩短历史
          //（max=0，scrollTop 被 clamp 到开头），全量长回来时还停在开头。
          // 现在同帧交接，scrollTop 数字不动=视觉不动，完成是什么状态就 stay。
          // 乐观 status 先行：本地 status 不再卡 running，shouldShowLive 与 scroll streaming 类即时退场；
          // 瞬时失败按 1s/2s/4s 最多重试 3 次，仍失败强制删 live 防永久幽灵（404 才摘除）。
          const terminalDelays = [1000, 2000, 4000];
          const fetchTerminal = (idx: number) => {
            getThread(terminalTid)
              .then((full) => {
                lenRef.current[terminalTid] = full.messages?.length ?? 0;
                setThreads((prev) => upsertThread(prev, full));
                deleteLive(terminalTid);
              })
              .catch((err) => {
                if (isThreadGone(err)) {
                  removeGoneThread(terminalTid);
                  return;
                }
                if (idx < terminalDelays.length) {
                  timers.push(window.setTimeout(() => fetchTerminal(idx + 1), terminalDelays[idx]));
                  return;
                }
                console.warn(`[useLiveFeed] getThread(${terminalTid}) 终态重试 3 次仍失败，强制清 live 防幽灵`, err);
                deleteLive(terminalTid);
              });
          };
          fetchTerminal(0);
          return;
        }
        refreshOne(ev.threadId);
      },
      () => {},
    );
    return () => {
      if (raf) cancelAnimationFrame(raf);
      for (const h of timers) clearTimeout(h);
      off();
    };
  }, [online, showArchived, setThreads, setSelectedThreadId, setStatus, setBranches, setOpenBranchIds]);

  return { liveMap, setLiveMap };
}
