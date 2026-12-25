import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { CommentInfo, StreamEvent } from "../types";
import {
  createComment,
  deleteComment,
  listComments,
  toComment,
  toErrorMessage,
  updateComment,
  type CommentCreateInput,
  type CommentPatchInput,
} from "../api/client";
import { log } from "../log";
import { showToast } from "../utils/toast";

// 边注评论状态：后端 comments.json 是唯一真相，本地只缓存 GET 响应与 SSE 增量，
// 绝不写 localStorage。切 Thread 立即重置并拉新列表（丢弃过期响应）。
type Snap = { tid: string; comments: CommentInfo[]; activeId: string | null };
const EMPTY_COMMENTS: CommentInfo[] = [];
const EMPTY: Snap = { tid: "", comments: EMPTY_COMMENTS, activeId: null };

// 归属不匹配（切 Thread 后 GET 还没回来/失败）时把它当空列表的当前 tid 兜底：
// 所有本地写/SSE 都按当前 tid 起底，不被旧 snap.tid 拦掉（否则要等 resync 才恢复）。
function snapFor(prev: Snap, tid: string): Snap {
  return prev.tid === tid ? prev : { tid, comments: EMPTY_COMMENTS, activeId: null };
}

export function useComments(selectedThreadId: string) {
  const [snap, setSnap] = useState<Snap>(EMPTY);
  // 渲染期按 tid 派生，切 Thread 当帧即清空旧评论，不等 effect。
  // 不匹配时用稳定 EMPTY_COMMENTS 引用：否则每次渲染都产生新数组，
  // 下游 effect（CommentsRail）会跟着流式重渲抖动。
  const comments = snap.tid === selectedThreadId ? snap.comments : EMPTY_COMMENTS;
  const activeId = snap.tid === selectedThreadId ? snap.activeId : null;
  const tidRef = useRef(selectedThreadId);
  const genRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);
  // GET 在途期间落地的本地写/SSE 增量：GET 返回的是请求时刻的快照，直接覆盖会把
  // 先到的 upsert/删除抹掉。每次 refresh 建一份 ops，快照回来后再重放合并。
  const opsRef = useRef<{ upserts: Map<string, CommentInfo>; deletes: Set<string> } | null>(null);

  const fail = useCallback((label: string, err: unknown) => {
    log.warn(label, `评论操作失败 thread=${tidRef.current}`, err);
    showToast(toErrorMessage(err), "error");
  }, []);

  // SSE 断线/重启/窗口淘汰触发 resync 时补拉评论快照（与 threads/inbox 对账同口径）。
  const refresh = useCallback(() => {
    const gen = ++genRef.current;
    abortRef.current?.abort();
    const tid = tidRef.current;
    if (!tid) return;
    const ctl = new AbortController();
    abortRef.current = ctl;
    const ops = { upserts: new Map<string, CommentInfo>(), deletes: new Set<string>() };
    opsRef.current = ops;
    listComments(tid, ctl.signal)
      .then((list) => {
        if (opsRef.current === ops) opsRef.current = null;
        if (gen !== genRef.current || ctl.signal.aborted || tidRef.current !== tid) return;
        const merged = new Map(list.map((c) => [c.id, c] as const));
        for (const id of ops.deletes) merged.delete(id);
        for (const [id, c] of ops.upserts) merged.set(id, c);
        const next = Array.from(merged.values());
        setSnap((prev) => {
          const keep = prev.tid === tid && prev.activeId !== null && merged.has(prev.activeId);
          return { tid, comments: next, activeId: keep ? prev.activeId : null };
        });
      })
      .catch((err) => {
        if (opsRef.current === ops) opsRef.current = null;
        if (gen !== genRef.current || ctl.signal.aborted) return;
        fail("comments.list_failed", err);
      });
  }, [fail]);

  useEffect(() => {
    tidRef.current = selectedThreadId;
  }, [selectedThreadId]);

  useEffect(() => {
    refresh();
    return () => {
      abortRef.current?.abort();
    };
  }, [selectedThreadId, refresh]);

  const upsert = useCallback((c: CommentInfo) => {
    opsRef.current?.upserts.set(c.id, c);
    opsRef.current?.deletes.delete(c.id);
    setSnap((prev) => {
      const base = snapFor(prev, tidRef.current);
      const idx = base.comments.findIndex((x) => x.id === c.id);
      const next = idx < 0
        ? [...base.comments, c]
        : base.comments.map((x, i) => (i === idx ? c : x));
      return { ...base, comments: next };
    });
  }, []);

  const removeLocal = useCallback((id: string) => {
    opsRef.current?.deletes.add(id);
    opsRef.current?.upserts.delete(id);
    setSnap((prev) => {
      const base = snapFor(prev, tidRef.current);
      return {
        ...base,
        comments: base.comments.filter((x) => x.id !== id),
        activeId: base.activeId === id ? null : base.activeId,
      };
    });
  }, []);

  // SSE 事件按 id upsert/删；只认当前 threadId。与写操作返回并进本地天然幂等。
  const applyEvent = useCallback((ev: StreamEvent) => {
    if (!ev.threadId || ev.threadId !== tidRef.current) return;
    if (ev.type === "thread.comment_created" || ev.type === "thread.comment_updated") {
      const c = toComment(ev.payload);
      if (!c || c.threadId !== ev.threadId) return;
      upsert(c);
    } else if (ev.type === "thread.comment_deleted") {
      const id = typeof ev.payload === "string" ? ev.payload : "";
      if (id) removeLocal(id);
    }
  }, [upsert, removeLocal]);

  const create = useCallback(async (input: CommentCreateInput): Promise<CommentInfo | null> => {
    const tid = tidRef.current;
    if (!tid) return null;
    try {
      const c = await createComment(tid, input);
      if (tidRef.current === tid) {
        upsert(c);
        setSnap((prev) => ({ ...snapFor(prev, tid), activeId: c.id }));
      }
      return c;
    } catch (err) {
      fail("comments.create_failed", err);
      return null;
    }
  }, [upsert, fail]);

  const update = useCallback(async (id: string, patch: CommentPatchInput): Promise<CommentInfo | null> => {
    const tid = tidRef.current;
    if (!tid) return null;
    try {
      const c = await updateComment(tid, id, patch);
      if (tidRef.current === tid) upsert(c);
      return c;
    } catch (err) {
      fail("comments.update_failed", err);
      return null;
    }
  }, [upsert, fail]);

  const remove = useCallback(async (id: string): Promise<void> => {
    const tid = tidRef.current;
    if (!tid) return;
    try {
      await deleteComment(tid, id);
      if (tidRef.current === tid) removeLocal(id);
    } catch (err) {
      fail("comments.delete_failed", err);
    }
  }, [removeLocal, fail]);

  const setActiveId = useCallback((id: string | null) => {
    setSnap((prev) => {
      const base = snapFor(prev, tidRef.current);
      // 只认当前列表里的评论：跨 Thread 的在途回调（如 create 后切走）设旧 id 时直接忽略。
      if (id !== null && !base.comments.some((c) => c.id === id)) return base;
      return base.activeId !== id ? { ...base, activeId: id } : base;
    });
  }, []);

  // 返回值做稳定化：此对象经 CommentsContext 下发，App/BlockStream 在流式期间每帧重渲，
  // 若每次都给新对象会强制造回所有 context 消费者（CommentsRail 等）。
  return useMemo(
    () => ({ comments, activeId, setActiveId, applyEvent, refresh, create, update, remove }),
    [comments, activeId, setActiveId, applyEvent, refresh, create, update, remove],
  );
}
