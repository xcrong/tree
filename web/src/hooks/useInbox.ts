import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { listInbox, markAllSeen, markThreadSeen } from "../api/client";
import { log } from "../log";
import type { Thread } from "../types";
import { setDocTitleUnread } from "../utils/docTitle";
import { withoutSuperThreads } from "../utils/superThread";

// 收件箱（等你决策 + 未读终态结果）：后端 meta.json 是唯一真相，本 hook 只缓存 GET /api/inbox 的响应，
// 绝不把已读判定落 localStorage；已读写操作落后端后经 thread.seen SSE 同步所有客户端。
// Super Tree 派发出去的 Thread 后端已排除（终态/待答回传总管），本 hook 只再摘 Super 单例的展示面。
export function useInbox({
  online,
  selectedThreadId,
  onLocalSeen,
  onLocalSeenAll,
}: {
  online: boolean;
  selectedThreadId: string;
  // 本端标已读成功后立即熄掉主列表红点（不等 SSE 往返；rev 不变，后续快照照常按 rev 守卫覆盖）。
  onLocalSeen?: (id: string) => void;
  onLocalSeenAll?: (ids: ReadonlySet<string>) => void;
}) {
  const [inbox, setInbox] = useState<Thread[]>([]);
  const genRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);
  const timerRef = useRef<number | null>(null);
  // 单飞：同一 Thread 的标已读 POST 在途时不重复发（自动已读 effect 与手动点击可能同帧触发）。
  const seenFlightsRef = useRef(new Map<string, Promise<void>>());
  const allFlightRef = useRef<Promise<void> | null>(null);
  const inboxRef = useRef(inbox);
  useEffect(() => {
    inboxRef.current = inbox;
  }, [inbox]);
  // Super Tree 只在侧栏置顶入口露面：收件箱展示面（chip/popover/移动端/标题计数）过滤掉它，
  // 其未读/等你由置顶入口状态点承担；原始列表仍留给自动已读与全部已读（选中 Super 照样熄点）。
  const visibleInbox = useMemo(() => withoutSuperThreads(inbox), [inbox]);
  // 标签页/窗口标题前缀未读计数（窗口不聚焦也看得见）：与收件箱同一份后端真相，0 时前缀消失。
  useEffect(() => {
    setDocTitleUnread(visibleInbox.length);
  }, [visibleInbox]);

  // generation + abort 双层兜住慢响应：旧请求（含已 abort 的）绝不能盖掉新快照。
  const refresh = useCallback(() => {
    const gen = ++genRef.current;
    abortRef.current?.abort();
    const ctl = new AbortController();
    abortRef.current = ctl;
    listInbox(ctl.signal)
      .then((list) => {
        if (gen === genRef.current) setInbox(list);
      })
      .catch((err) => {
        if (gen !== genRef.current || ctl.signal.aborted) return;
        log.warn("inbox.refresh_failed", "拉取收件箱失败，保留当前列表", err);
      });
  }, []);

  // SSE 终态/已读/归档/删除风暴合并成一次拉取（useLiveFeed 的 onInboxDirty 调它）。
  const scheduleRefresh = useCallback(() => {
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      refresh();
    }, 150);
  }, [refresh]);

  useEffect(() => {
    if (online) refresh();
    return () => {
      genRef.current += 1;
      abortRef.current?.abort();
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };
  }, [online, refresh]);

  const markSeen = useCallback(
    (id: string): Promise<void> => {
      const inflight = seenFlightsRef.current.get(id);
      if (inflight) return inflight;
      const p = markThreadSeen(id)
        .then(() => {
          // 成功后本地置 unread=false 并补拉真值收敛；同时等你决策的条目只熄未读、仍留在收件箱
          // （标已读清不掉待答问题），纯未读条目才摘除。
          setInbox((prev) =>
            prev
              .map((x) => (x.id === id ? { ...x, unread: false } : x))
              .filter((x) => x.id !== id || x.needsUser),
          );
          onLocalSeen?.(id);
          refresh();
        })
        .catch((err) => {
          log.warn("inbox.mark_seen_failed", `标已读失败 thread=${id}`, err);
          // 失败（含 404 已删）不本地熄点，拉一次真值收敛，别让红点滞留到下一事件。
          refresh();
        })
        .finally(() => {
          seenFlightsRef.current.delete(id);
        });
      seenFlightsRef.current.set(id, p);
      return p;
    },
    [onLocalSeen, refresh],
  );

  const markAll = useCallback((): Promise<void> => {
    if (allFlightRef.current) return allFlightRef.current;
    const p = markAllSeen()
      .then(() => {
        const ids = new Set(inboxRef.current.map((x) => x.id));
        // 全部已读只清未读：等你决策条目保留（问题还在等回答），其余摘除，补拉真值收敛。
        setInbox((prev) => prev.filter((x) => x.needsUser).map((x) => ({ ...x, unread: false })));
        onLocalSeenAll?.(ids);
        refresh();
      })
      .catch((err) => {
        log.warn("inbox.mark_all_failed", "全部标已读失败", err);
        refresh();
      })
      .finally(() => {
        allFlightRef.current = null;
      });
    allFlightRef.current = p;
    return p;
  }, [onLocalSeenAll, refresh]);

  // 自动已读：当前选中的顶层 Thread 在收件箱里、且窗口有焦点且可见时标已读。
  // 依赖 inbox + selectedThreadId：切选中、收件箱刷新、focus、visibilitychange 都会重查。
  useEffect(() => {
    if (!online || !selectedThreadId) return;
    const check = () => {
      if (!document.hasFocus() || document.visibilityState === "hidden") return;
      // 只对未读条目自动标已读：纯等你决策条目标已读清不掉问题，还会与补拉形成 POST 循环。
      const hit = inboxRef.current.find((x) => x.id === selectedThreadId && !x.parentThreadId && x.unread);
      if (hit) void markSeen(selectedThreadId);
    };
    check();
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", check);
    return () => {
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", check);
    };
  }, [online, selectedThreadId, inbox, markSeen]);

  return { inbox: visibleInbox, refresh, scheduleRefresh, markSeen, markAll };
}
