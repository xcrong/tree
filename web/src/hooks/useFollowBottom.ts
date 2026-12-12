import { useEffect, useLayoutEffect, useRef } from "react";

// 贴底跟随的状态机：全仓只有这一份口径（LiveMarkdown 流式跟随 + BlockStream 新段跟随共用）。
// 两处各建一个 hook 实例、各挂一份监听在同一个 .scroll 上——事件同源、口径同源，
// 故两份 following 必然同步；不建 context/store 单实例共享，省掉跨组件状态面。
// 状态机不区分程序化滚位与用户滚位（同原 LiveMarkdown 口径）：恢复跳位若向上跳会误松手，
// 但后续 gap 事件（恢复窗口内的持续校正）落回距底 80 内即自愈。
export const FOLLOW_GAP = 160;
export const RESUME_GAP = 80;
// 恢复口径（useScrollMemory 贴底判定）与跟随口径共用同一数值，定义点仍只此一处，
// 别名供恢复侧引用，避免两个 160 后续改一处漏一处。
export const BOTTOM_GAP = FOLLOW_GAP;

export type FollowEvent =
  | { type: "scrollUp" }
  | { type: "wheelUp" }
  | { type: "gap"; gap: number };

// 迟滞双阈值：向上滚（哪怕还贴在底边附近）立即松手，因为用户刚起滚就被正文增量顶回去翻不上去；
// 距底 80 内才重新认定贴底。中间带（80<gap<=FOLLOW_GAP，是否跟随）保持原状态，
// 否则阈值附近的普通滚动会让跟随反复开关。
export function nextFollowing(prev: boolean, ev: FollowEvent): boolean {
  if (ev.type === "scrollUp" || ev.type === "wheelUp") return false;
  if (ev.gap <= RESUME_GAP) return true;
  return prev;
}

// 返回 following 引用（非 state）：调用方在自己的 effect 里读 .current 做贴底判定，
// 滚动事件高频翻转不需要触发重渲染。初值 true = 默认跟随（同原 holdRef 初值 false 的语义）。
// scroller 挂载时不可得（BlockStream 在 thread 未到时渲染空态、无 .scroll 祖先）时先不挂，
// 靠每次 commit 的 layout effect 惰性重试——纯 effect 挂一次的话，空态期挂不上就永远挂不上。
export function useFollowBottom(getScroller: () => HTMLElement | null): { current: boolean } {
  const followingRef = useRef(true);
  const attachedRef = useRef<{
    scroller: HTMLElement;
    onScroll: () => void;
    onWheel: (e: WheelEvent) => void;
  } | null>(null);

  const detach = () => {
    const att = attachedRef.current;
    if (!att) return;
    att.scroller.removeEventListener("scroll", att.onScroll);
    att.scroller.removeEventListener("wheel", att.onWheel);
    attachedRef.current = null;
  };

  useLayoutEffect(() => {
    const scroller = getScroller();
    if (!scroller) return;
    // 同一 scroller 重试到也别重复挂：重复挂会让同一事件把状态机推两遍（无害但浪费）。
    if (attachedRef.current?.scroller === scroller) return;
    detach();
    let lastTop: number | null = scroller.scrollTop;
    const onScroll = () => {
      const top = scroller.scrollTop;
      const last = lastTop;
      lastTop = top;
      if (last === null) return;
      if (top < last - 5) {
        followingRef.current = nextFollowing(followingRef.current, { type: "scrollUp" });
        return;
      }
      const gap = scroller.scrollHeight - top - scroller.clientHeight;
      followingRef.current = nextFollowing(followingRef.current, { type: "gap", gap });
    };
    const onWheel = (e: WheelEvent) => {
      if (e.deltaY < 0) {
        followingRef.current = nextFollowing(followingRef.current, { type: "wheelUp" });
      }
    };
    scroller.addEventListener("scroll", onScroll, { passive: true });
    scroller.addEventListener("wheel", onWheel, { passive: true });
    attachedRef.current = { scroller, onScroll, onWheel };
  });

  useEffect(() => {
    return () => {
      const att = attachedRef.current;
      if (!att) return;
      att.scroller.removeEventListener("scroll", att.onScroll);
      att.scroller.removeEventListener("wheel", att.onWheel);
      attachedRef.current = null;
    };
  }, []);

  return followingRef;
}
