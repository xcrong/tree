import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import { getThread, getThreadBefore } from "../api/client";
import { landThreadFull, prependThreadPage } from "../api/threads";
import { log } from "../log";
import type { Thread } from "../types";
import { armCenterCard, takeEntryCard } from "./useScrollMemory";
import type { LiveBuf } from "./liveBuf";

// 选中驻留与补拉保障：统管所有直达 setSelectedThreadId 的路径（点选/删除邻位/归档邻位/删 Branch回落/启动恢复/SSE 回落），
// 以及切 Thread 加载指示灯与回父居中武装。
export function useThreadSelection({
  selectedThreadId,
  setSelectedThreadId,
  setSidebarOpen,
  setThreads,
  setLiveMap,
  threads,
  threadsRef,
  selectedRef,
  touchRecent,
  residentKeepIds,
}: {
  selectedThreadId: string;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setSidebarOpen: React.Dispatch<React.SetStateAction<boolean>>;
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setLiveMap: React.Dispatch<React.SetStateAction<Record<string, LiveBuf>>>;
  threads: Thread[];
  threadsRef: RefObject<Thread[]>;
  selectedRef: RefObject<string>;
  touchRecent: (id: string) => void;
  residentKeepIds: () => Set<string>;
}) {
  // 切 Thread 补拉飞行态：getThread 在途的目标 tid（""=不在拉），底部加载动画据此显隐；
  // seq 闸防快速连切时旧请求回来把新请求的指示提前熄掉。
  const [switchingThreadId, setSwitchingThreadId] = useState("");
  const [switchRetrySeq, setSwitchRetrySeq] = useState(0);
  const switchingSeqRef = useRef(0);
  const switchRetryRef = useRef(new Map<string, number>());
  // 选中补拉在飞集合：同一 id 已在飞时 effect 重跑不再双发（不同 id 可并行，seq 只管指示灯）。
  const inFlightRef = useRef<Set<string>>(new Set());

  // 清某Thread live 残留：非 running 的全量落库时顺手清（防终态拉取失败/前导空白留下的幽灵小树林）。
  const clearLiveFor = useCallback(
    (id: string) => {
      setLiveMap((prev) => {
        if (!(id in prev)) return prev;
        const next = { ...prev };
        delete next[id];
        return next;
      });
    },
    [setLiveMap],
  );

  // 选中驻留保障：统管所有直达 setSelectedThreadId 的路径（点选/删除邻位/归档邻位/删 Branch回落/启动恢复/SSE 回落）。
  // 驻留命中只 touchRecent+清幽灵+关指示灯不发请求；未驻留才补拉全量并按 LRU 剥离其余。
  // 依赖另加 threads.length：启动恢复选中时 selected 初值即存档值不会变化，摘要到达（长度 0→N）须能触发补拉，
  // 驻留命中/在飞守卫保证其余长度变化（新建/删除）重跑时不双发不误拉。
  useEffect(() => {
    if (!selectedThreadId) return;
    touchRecent(selectedThreadId);
    const cur = threadsRef.current.find((t) => t.id === selectedThreadId);
    if (!cur) return;
    if (cur.messages !== undefined) {
      if (cur.status !== "running") clearLiveFor(selectedThreadId);
      switchingSeqRef.current += 1;
      setSwitchingThreadId("");
      return;
    }
    if (inFlightRef.current.has(selectedThreadId)) return;
    inFlightRef.current.add(selectedThreadId);
    const seq = ++switchingSeqRef.current;
    setSwitchingThreadId(selectedThreadId);
    const settle = () => {
      if (switchingSeqRef.current === seq) setSwitchingThreadId("");
    };
    getThread(selectedThreadId)
      .then((full) => {
        inFlightRef.current.delete(selectedThreadId);
        switchRetryRef.current.delete(selectedThreadId);
        touchRecent(selectedThreadId);
        const keep = residentKeepIds();
        keep.add(full.id);
        setThreads((prev) => landThreadFull(prev, full, { keep }));
        if (full.status !== "running") clearLiveFor(selectedThreadId);
        settle();
      })
      .catch((err) => {
        inFlightRef.current.delete(selectedThreadId);
        settle();
        log.warn("app.select_refetch_failed", `选中补拉全量失败，保留摘要态 id=${selectedThreadId}（下次切入再试）`, err);
        const id = selectedThreadId;
        const n = (switchRetryRef.current.get(id) ?? 0) + 1;
        switchRetryRef.current.set(id, n);
        if (n <= 2) {
          window.setTimeout(() => {
            if (selectedRef.current !== id) return;
            if (threadsRef.current.find((t) => t.id === id)?.messages !== undefined) return;
            setSwitchRetrySeq((s) => s + 1);
          }, 2000);
        }
      });
  }, [selectedThreadId, threads.length, switchRetrySeq, touchRecent, residentKeepIds, clearLiveFor, threadsRef, setThreads, selectedRef]);

  // 选 Thread：回父居中武装（内注）+ 切选中 + touch LRU，补拉/清幽灵/开关切换指示由驻留保障 effect 统一接管。
  const handleSelectThread = useCallback(
    (id: string) => {
      // 回父居中（武装语义见 useScrollMemory 回父居中武装）：子→父时武装入口卡居中——
      // 从 spawn 卡进入居中 spawn 卡、从 done 卡进入居中 done 卡，无入口卡（侧栏直达）默认 spawn；
      // 必经此单入口，底部回父钮与侧栏点父行同覆盖。
      // refs 读最新选中保回调身份稳定（进 ThreadHistory memo 比较的 onOpenThread 不可随线程表刷新）。
      const current = threadsRef.current.find((t) => t.id === selectedRef.current);
      if (current?.parentThreadId === id) {
        armCenterCard(id, current.id, takeEntryCard(id, current.id) ?? "spawn");
      }
      touchRecent(id);
      setSelectedThreadId(id);
      // 手机抽屉里选完即回主区（桌面侧栏常驻，不关）。
      if (window.matchMedia("(max-width: 720px)").matches) setSidebarOpen(false);
    },
    [touchRecent, setSelectedThreadId, setSidebarOpen, selectedRef, threadsRef],
  );

  // 懒加载更早一页（分页窗口前移）：以当前 messagesFrom 为 before 拉上一页拼回窗口头。
  // 在飞守卫防滚动连发；失败保留现状返回 false，下次上滚再试。
  const earlierInFlightRef = useRef<Set<string>>(new Set());
  const loadEarlier = useCallback(
    async (id: string): Promise<boolean> => {
      const cur = threadsRef.current.find((t) => t.id === id);
      const before = cur?.messagesFrom ?? 0;
      if (!cur?.messages || before <= 0 || earlierInFlightRef.current.has(id)) return false;
      earlierInFlightRef.current.add(id);
      try {
        const page = await getThreadBefore(id, before);
        let loaded = false;
        setThreads((prev) => {
          const next = prependThreadPage(prev, page);
          loaded = next !== prev;
          return next;
        });
        return loaded;
      } catch (err) {
        log.warn("app.load_earlier_failed", `懒加载更早消息失败 id=${id} before=${before}`, err);
        return false;
      } finally {
        earlierInFlightRef.current.delete(id);
      }
    },
    [threadsRef, setThreads],
  );

  return { switchingThreadId, handleSelectThread, loadEarlier };
}
