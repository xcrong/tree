import { useEffect, useState } from "react";
import type { Branch, Status, Thread } from "../types";
import type { StatusInfo } from "../components/StatusBar";
import { getThread, subscribeEvents } from "../api/client";
import { upsertThread } from "../api/threads";
import { EMPTY_LIVE_BUF, liveBufAfterEvent, mergeLiveDelta, type LiveBuf } from "./liveBuf";

export type { LiveBuf };

// SSE + liveMap 增量聚合：原来全挤在 App.tsx 的大 useEffect 里，这里收敛一处。
// - 流式 delta（text/reasoning/summary/tool_args）攒在局部 pending，rAF 一帧 flush 一次 setLiveMap，
//   把 50-100evt/s 合成 60fps（Vercel streamdown 同理），肉眼无差、React 压力降一个数量级。
// - 结构性事件（turn_started/tool_started/终态/删除）直接改 liveMap 并丢弃该会话 pending，防旧增量清空后又冒出来。
// - turn_started/终态之外的 task.updated 未知载荷不拉全量，避免逐 delta 轰后端；
//   tool_finished/completed/failed/interrupted/title_updated 才拉全量兜底
//   （标题 runLoop 起手并行精修，title_updated 到即刷新侧栏）。
// - usage 增量累计进 threads[threadId].usage（与后端 Thread 元数据累计口径一致），
//   状态栏直接读选中 Thread.usage，不再走瞬时 status 字符串。
export function useLiveFeed({
  online,
  showArchived,
  setThreads,
  setSelectedThreadId,
  setStatus,
  setBranches,
  setOpenBranchIds,
}: {
  online: boolean;
  showArchived: boolean;
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setStatus: React.Dispatch<React.SetStateAction<StatusInfo>>;
  setBranches?: React.Dispatch<React.SetStateAction<Branch[]>>;
  setOpenBranchIds?: React.Dispatch<React.SetStateAction<string[]>>;
}) {
  const [liveMap, setLiveMap] = useState<Record<string, LiveBuf>>({});

  useEffect(() => {
    if (!online) return;
    type Pending = Record<string, LiveBuf>;
    const pending: Pending = {};
    let raf = 0;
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
    const refreshOne = (id: string) => {
      getThread(id)
        .then((t) => setThreads((prev) => upsertThread(prev, t)))
        .catch((err) => {
          if (!isThreadGone(err)) {
            console.warn(`[useLiveFeed] getThread(${id}) 瞬时失败，保留本地会话`, err);
            return;
          }
          // 删后竞态：全量拉取 404 已无此会话，本地摘除。
          setThreads((prev) => prev.filter((x) => x.id !== id));
          setSelectedThreadId((prev) => (prev === id ? "" : prev));
        });
    };
    const removeSubtree = (id: string) => {
      dropPending(id);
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
            .then((th) => setThreads((prev) => upsertThread(prev, th)))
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
          // 原子交接（仿 completed）：后端 appendAssistant 在 runTools 前、tool_finished 在
          // appendToolResult 后发布，拉全量时本轮 assistant 已落盘；先清 live 再同帧并历史，
          // 防已落盘正文留在 live 里与历史重复（底部 A+B）。dropPending 防 rAF 残留增量复活。
          dropPending(ev.threadId);
          getThread(ev.threadId)
            .then((full) => {
              setThreads((prev) => upsertThread(prev, full));
              setLiveMap((prev) => {
                if (!(ev.threadId in prev)) return prev;
                const next = { ...prev };
                next[ev.threadId] = liveBufAfterEvent(prev[ev.threadId], "thread.tool_finished");
                return next;
              });
            })
            .catch((err) => {
              if (!isThreadGone(err)) {
                console.warn(`[useLiveFeed] getThread(${ev.threadId}) 瞬时失败，保留本地会话`, err);
                return;
              }
              setThreads((prev) => prev.filter((x) => x.id !== ev.threadId));
              setSelectedThreadId((prev) => (prev === ev.threadId ? "" : prev));
              setLiveMap((prev) => {
                if (!(ev.threadId in prev)) return prev;
                const next = { ...prev };
                delete next[ev.threadId];
                return next;
              });
            });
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
          if (t === "thread.completed") setStatus((s) => ({ ...s, backend: "connected（/api）" }));
          else if (t === "thread.failed") setStatus((s) => ({ ...s, backend: "failed，见日志" }));
          else setStatus((s) => ({ ...s, backend: "cancelled" }));
          // 原子交接：完成瞬间先留着 live（高度不塌），等全量回来再同帧清 live + 并历史。
          // 之前“先清 live 再异步拉全量”两帧：新会话首轮 live 一清就塌到只剩短历史
          //（max=0，scrollTop 被 clamp 到开头），全量长回来时还停在开头。
          // 现在同帧交接，scrollTop 数字不动=视觉不动，完成是什么状态就 stay。
          getThread(ev.threadId)
            .then((full) => {
              setThreads((prev) => upsertThread(prev, full));
              setLiveMap((prev) => {
                if (!(ev.threadId in prev)) return prev;
                const next = { ...prev };
                delete next[ev.threadId];
                return next;
              });
            })
            .catch((err) => {
              if (!isThreadGone(err)) {
                console.warn(`[useLiveFeed] getThread(${ev.threadId}) 瞬时失败，保留本地会话`, err);
                return;
              }
              setThreads((prev) => prev.filter((x) => x.id !== ev.threadId));
              setSelectedThreadId((prev) => (prev === ev.threadId ? "" : prev));
              setLiveMap((prev) => {
                if (!(ev.threadId in prev)) return prev;
                const next = { ...prev };
                delete next[ev.threadId];
                return next;
              });
            });
          return;
        }
        refreshOne(ev.threadId);
      },
      () => {},
    );
    return () => {
      if (raf) cancelAnimationFrame(raf);
      off();
    };
  }, [online, showArchived, setThreads, setSelectedThreadId, setStatus, setBranches, setOpenBranchIds]);

  return { liveMap, setLiveMap };
}
