import { useEffect, useLayoutEffect, useRef } from "react";

export const FOLLOW_GAP = 160;
export const RESUME_GAP = 80;
export const BOTTOM_GAP = FOLLOW_GAP;

// 回到底部按钮显隐与跟随恢复共用 FOLLOW_GAP：按钮出现区与「贴底」定义同源，不另立阈值。
export function shouldShowBackToBottom(gap: number): boolean {
  return gap > FOLLOW_GAP;
}

type FollowEvent =
  | { type: "scrollUp" }
  | { type: "wheelUp" }
  | { type: "gap"; gap: number };

export function nextFollowing(prev: boolean, ev: FollowEvent): boolean {
  if (ev.type === "scrollUp" || ev.type === "wheelUp") return false;
  if (ev.gap <= RESUME_GAP) return true;
  return prev;
}

let restoringCount = 0;

export function setScrollRestoring(on: boolean): void {
  restoringCount += on ? 1 : -1;
  if (restoringCount < 0) restoringCount = 0;
}

export function isScrollRestoring(): boolean {
  return restoringCount > 0;
}

// 发送广播：尾输入发送即恢复跟随（用户亲手发送，不受上翻松手/距底闸限制）。
export const FOLLOW_BOTTOM_EVENT = "tree:follow-bottom";
export function requestFollowBottom(): void {
  window.dispatchEvent(new Event(FOLLOW_BOTTOM_EVENT));
}

export interface FollowBottomRef {
  current: boolean;
  /** 最近一次滚动/贴底量测到的距底 gap。内容 append 后再量 gap 会被新增高度
   * 本身撑过阈值（新段+流式块 >160px 时跟随被自己挡住），故跟随闸必须用
   * append 前的 lastGap，而不是 append 后的实时 gap。 */
  lastGap: number;
}

export function useFollowBottom(getScroller: () => HTMLElement | null): FollowBottomRef {
  const followingRef = useRef<FollowBottomRef>({ current: true, lastGap: 0 });
  const following = followingRef.current;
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
    if (attachedRef.current?.scroller === scroller) return;
    detach();
    const gap0 = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
    following.lastGap = Math.max(0, gap0);
    if (gap0 > FOLLOW_GAP) following.current = false;
    else if (gap0 <= RESUME_GAP) following.current = true;
    let lastTop: number | null = scroller.scrollTop;
    const onScroll = () => {
      const top = scroller.scrollTop;
      const last = lastTop;
      lastTop = top;
      if (last === null) return;
      const gap = Math.max(0, scroller.scrollHeight - top - scroller.clientHeight);
      following.lastGap = gap;
      if (isScrollRestoring()) return;
      if (top < last - 2) {
        following.current = nextFollowing(following.current, { type: "scrollUp" });
        return;
      }
      following.current = nextFollowing(following.current, { type: "gap", gap });
    };
    const onWheel = (e: WheelEvent) => {
      if (e.deltaY < 0) {
        following.current = nextFollowing(following.current, { type: "wheelUp" });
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

  useEffect(() => {
    const onRequest = () => {
      following.current = true;
      following.lastGap = 0;
      const scroller = getScroller();
      if (scroller) scroller.scrollTop = scroller.scrollHeight;
    };
    window.addEventListener(FOLLOW_BOTTOM_EVENT, onRequest);
    return () => window.removeEventListener(FOLLOW_BOTTOM_EVENT, onRequest);
    // getScroller 调用方均 useCallback 稳定或内联读 ref，挂载期绑一次即可。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // oxlint-disable-next-line react/refs -- 返回的是跟随状态对象本身（非渲染读值），调用方只在 effect/回调里读写
  return followingRef.current;
}
