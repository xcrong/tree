import { useEffect, type RefObject } from "react";
import { threadIdFromHash } from "./useAppPersistence";
import type { StartupState } from "./useAppStartup";
import type { Thread } from "../types";

// 落地 hash 与启动态的协调：ready 镜像、一次性 hash 纠正与失效兜底。
export function useAppHashSync({
  startupState,
  startupReadyRef,
  hashApplyRef,
  hashRestoredRef,
  threads,
  threadsRef,
  selectedThreadId,
  selectedRef,
  setSelectedThreadId,
}: {
  startupState: StartupState;
  startupReadyRef: RefObject<boolean>;
  hashApplyRef: RefObject<boolean>;
  hashRestoredRef: RefObject<boolean>;
  threads: Thread[];
  threadsRef: RefObject<Thread[]>;
  selectedThreadId: string;
  selectedRef: RefObject<string>;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
}) {
  // ready 镜像（写给 useAppPersistence 的启动中守卫）：effect 声明在 persistence 之后，
  // 同 commit 里 persistence 的 effect 先读旧值、随后本 effect 才翻转，ready 当帧的选中
  // 变化继续走启动中口径（保落地 hash / replace 对齐），绝不在此帧 pushState 添历史条目。
  useEffect(() => {
    startupReadyRef.current = startupState === "ready";
  }, [startupState, startupReadyRef]);
  // 落地 hash 纠正（只一次）：useAppStartup 的恢复只认 localStorage，已可能把选中覆写成
  // 存档 Thread 或首个 Thread；ready 当帧读当前 hash——命中已加载摘要才切过去（与初值同
  // 口径的 hash 优先），未命中（不存在/摘要未加载）降级空态并 replace 掉坏 hash，等后续
  // 校验 effect 不再重复处理。置标记前先比对选中，保证标记必被写侧消费、不残留误判。
  useEffect(() => {
    if (startupState !== "ready" || hashRestoredRef.current) return;
    hashRestoredRef.current = true;
    const hashId = threadIdFromHash(window.location.hash);
    if (!hashId) return;
    if (threadsRef.current.some((t) => t.id === hashId)) {
      if (hashId !== selectedRef.current) {
        hashApplyRef.current = true;
        setSelectedThreadId(hashId);
      }
      return;
    }
    if (selectedRef.current !== "") {
      hashApplyRef.current = true;
      setSelectedThreadId("");
    } else {
      // 选中已空（含启动回落空库）：状态不变不会触发写侧 effect，直接 replace 坏 hash。
      window.history.replaceState(null, "", "#/");
    }
  }, [startupState, hashRestoredRef, hashApplyRef, threadsRef, selectedRef, setSelectedThreadId]);
  // hash 失效兜底：ready 且摘要已到齐后，选中项不在已加载并集（hash 指向不存在 Thread、
  // 或其 Branch 未展开摘要未加载）即降级空态选择，不白屏；清选走 apply 标记让写侧 replace，
  // 不 push 历史。正常点选/新建/删除回落的选中恒在并集内，不误清。
  useEffect(() => {
    if (startupState !== "ready" || !selectedThreadId) return;
    if (threads.some((t) => t.id === selectedThreadId)) return;
    hashApplyRef.current = true;
    setSelectedThreadId("");
  }, [startupState, threads, selectedThreadId, hashApplyRef, setSelectedThreadId]);
}
