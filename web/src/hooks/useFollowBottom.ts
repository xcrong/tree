import { useEffect, useLayoutEffect, useRef } from "react";

export const FOLLOW_GAP = 160;
export const RESUME_GAP = 80;
export const BOTTOM_GAP = FOLLOW_GAP;

// 回到底部按钮显隐与跟随恢复共用 FOLLOW_GAP：按钮出现区与「贴底」定义同源，不另立阈值。
export function shouldShowBackToBottom(gap: number): boolean {
  return gap > FOLLOW_GAP;
}

export type FollowEvent =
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
    if (attachedRef.current?.scroller === scroller) return;
    detach();
    const gap0 = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
    if (gap0 > FOLLOW_GAP) followingRef.current = false;
    else if (gap0 <= RESUME_GAP) followingRef.current = true;
    let lastTop: number | null = scroller.scrollTop;
    const onScroll = () => {
      const top = scroller.scrollTop;
      const last = lastTop;
      lastTop = top;
      if (last === null) return;
      if (isScrollRestoring()) return;
      if (top < last - 2) {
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
