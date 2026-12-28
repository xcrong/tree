import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { Message } from "../types";
import type { SegRange } from "../utils/segSplit";
import { segKey } from "../utils/streamKeys";
import { planSeg } from "../components/segPlan";
import { parseDoneLabel } from "../utils/doneLabel";
import { pendingCenterCardId } from "./useScrollMemory";

// 段真窗口化：每个段常驻只留一个 <section class="seg" id="seg-..."> 轻壳，
// 离屏段的 SegView 整棵从 React/DOM 卸载，壳按该段实测高度占位。
// 铁律：没实测过（没渲染出过真高）的段一律不卸载——占位只能靠猜，猜错就会让整条流的总高
// 凭空变化；流式期 .scroll 又关了 scroll anchoring，于是视口直接落进空白占位盒、
// 自动跟随也跟着松手（实测复现：总高 5869 → 17569，一屏 1242px 全是空白占位）。
// 实测过再卸：占位 = 它挂上时的高，挂/卸都不改布局。
// 代价：离屏段文字不在 DOM 里，浏览器 Ctrl+F 搜不到（content-visibility 时代能搜到）。
export const SEG_ESTIMATE_PX = 240;
// 进入窗口早于视口 600px 预挂；退出要离视口 1200px 才卸，600px 迟滞带防边界抖动。
const ENTER_MARGIN = "600px 0px 600px 0px";
const EXIT_MARGIN = "1200px 0px 1200px 0px";
const INITIAL_MARGIN_PX = 600;
const PIN_TTL_MS = 1800;
const CENTER_PIN_TTL_MS = 6000;
const INVALIDATE_DEBOUNCE_MS = 150;

// 高度缓存按 Thread 隔离（存 .seg border-box 全高，含 padding-top:14px）：
// 切回同一 Thread 复用实测值，窗口/侧栏/面板宽度变化时全清重学，杜绝跨 Thread 串高。
// 只认实测：没实测的段不卸载（见 isMounted），占位恒等于它挂上时的高——卸载不改布局。
// 不做估值外推：任何「按别的段猜我多高」都会让总高随样本变化忽大忽小（曾用均值、中位数，
// 一次新样本就能让全部未访段的占位整体跳千余 px，视口落进空白占位盒；挂上还原真高又变矮，
// 被顶出 1200px 退出带 → 卸载 → 占位弹回 → 落回 600px 进入带 → 再挂上，来回疯抖）。
type ThreadHeights = { map: Map<string, number> };
const heightCaches = new Map<string, ThreadHeights>();
const MAX_CACHED_THREADS = 24;

function heightsOf(tid: string): ThreadHeights {
  let th = heightCaches.get(tid);
  if (!th) {
    if (heightCaches.size >= MAX_CACHED_THREADS) {
      const oldest = heightCaches.keys().next().value;
      if (oldest !== undefined) heightCaches.delete(oldest);
    }
    th = { map: new Map() };
    heightCaches.set(tid, th);
  }
  return th;
}

// 返回值：这个 key 是首次拿到实测高（= 从此允许卸载，调用方要补一次重渲染让它生效）。
export function recordSegHeight(tid: string, key: string, h: number): boolean {
  const th = heightsOf(tid);
  const isNew = !th.map.has(key);
  if (th.map.get(key) === h) return false;
  th.map.set(key, h);
  return isNew;
}

// 有没有实测过（渲染出过真高）：没有就不能卸载、占位也就无从对齐。
export function hasSegHeight(tid: string, key: string): boolean {
  return heightsOf(tid).map.has(key);
}

// 卸载态占位：只对已实测的段用（见 isMounted），取它挂上时的高。
// 兜底常量留给「缓存被清（改宽度）后尚未重测」的瞬态，正常路径走不到。
export function segPlaceholderHeight(tid: string, key: string): number {
  return heightsOf(tid).map.get(key) ?? SEG_ESTIMATE_PX;
}

export function clearSegHeightCaches(): void {
  heightCaches.clear();
}

// 回父入口卡（#spawn-<id> / #done-<id>）在消息流里的归属段：
// 该段不预先挂载的话，useScrollMemory 的 getElementById 重试 5s 也永远找不到卡片。
function findCardSegKey(msgs: Message[], segs: SegRange[], cardId: string): string | null {
  if (cardId.startsWith("spawn-")) {
    const sid = cardId.slice("spawn-".length);
    for (const seg of segs) {
      const rest = seg.start + (seg.userIdx !== null ? 1 : 0);
      if (planSeg(msgs, rest, seg.end).some((i) => i.t === "spawn" && i.subthreadId === sid)) {
        return segKey(msgs, seg);
      }
    }
    return null;
  }
  if (cardId.startsWith("done-")) {
    const target = cardId.slice("done-".length);
    for (let k = 0; k < msgs.length; k++) {
      const m = msgs[k];
      if (m.Role !== "user") continue;
      const hit = (m.Blocks ?? []).some((b) => {
        if ((b.Kind as string) !== "done" || b.Args === "exec") return false;
        return (b.Name || parseDoneLabel(b.Text ?? "").id || "").trim() === target;
      });
      if (!hit) continue;
      const seg = segs.find((s) => k >= s.start && k < s.end);
      return seg ? segKey(msgs, seg) : null;
    }
  }
  return null;
}

// 窗口集合收在 class 实例里，所有变更经 emit 统一触发一次 React 重渲染，
// IO/RO 回调与布局阶段都能同步提交，不靠 useState 逐处散落。
// inWindow 只由 IntersectionObserver 维护（进窗加、出窗删），pin 是临时强制挂载；
// 挂载判定取两者并集：pin 到期解除后自然回落到 inWindow 成员关系，不会留下永久挂载的段。
class WinStore {
  tid = "";
  inWindow = new Set<string>();
  pinned = new Set<string>();

  reset(tid: string, emit: () => void): void {
    this.tid = tid;
    this.inWindow = new Set();
    this.pinned = new Set();
    emit();
  }

  add(keys: string[], emit: () => void): void {
    const next = new Set(this.inWindow);
    let changed = false;
    for (const k of keys) {
      if (!k || next.has(k)) continue;
      next.add(k);
      changed = true;
    }
    if (!changed) return;
    this.inWindow = next;
    emit();
  }

  remove(keys: string[], emit: () => void): void {
    const next = new Set(this.inWindow);
    let changed = false;
    for (const k of keys) {
      if (next.delete(k)) changed = true;
    }
    if (!changed) return;
    this.inWindow = next;
    emit();
  }

  pin(key: string, emit: () => void): void {
    if (this.pinned.has(key)) return;
    this.pinned = new Set(this.pinned).add(key);
    emit();
  }

  unpin(key: string, emit: () => void): void {
    if (!this.pinned.has(key)) return;
    const pinned = new Set(this.pinned);
    pinned.delete(key);
    this.pinned = pinned;
    emit();
  }

  isMounted(key: string): boolean {
    return this.inWindow.has(key) || this.pinned.has(key);
  }
}

export type SegWindow = {
  /** Thread 身份，供 ThreadHistory memo 比较器判窗口状态是否同代。 */
  threadId: string;
  revision: number;
  isMounted: (key: string, isTail: boolean) => boolean;
  placeholderHeight: (key: string) => number;
  shellRef: (key: string) => (el: HTMLElement | null) => void;
  pin: (key: string, ttlMs?: number) => void;
  pinByAnchor: (anchorId: string) => void;
};

export function useSegWindow(
  threadId: string,
  msgs: Message[],
  segs: SegRange[],
  getScroller: () => HTMLElement | null,
): SegWindow {
  const [store] = useState(() => new WinStore());
  const [revision, setRevision] = useState(0);
  const emit = useCallback(() => setRevision((n) => n + 1), []);

  const shellsRef = useRef(new Map<string, HTMLElement>());
  const refCacheRef = useRef(new Map<string, (el: HTMLElement | null) => void>());
  const pinTimersRef = useRef(new Map<string, number>());
  const enterObRef = useRef<IntersectionObserver | null>(null);
  const exitObRef = useRef<IntersectionObserver | null>(null);
  const roRef = useRef<ResizeObserver | null>(null);

  const pin = useCallback((key: string, ttlMs = PIN_TTL_MS) => {
    if (!key) return;
    const prev = pinTimersRef.current.get(key);
    if (prev !== undefined) window.clearTimeout(prev);
    const timer = window.setTimeout(() => {
      pinTimersRef.current.delete(key);
      store.unpin(key, emit);
    }, ttlMs);
    pinTimersRef.current.set(key, timer);
    store.pin(key, emit);
  }, [store, emit]);

  const pinByAnchor = useCallback((anchorId: string) => {
    if (anchorId.startsWith("seg-")) pin(anchorId.slice("seg-".length));
  }, [pin]);

  const registerShell = useCallback((key: string, el: HTMLElement | null) => {
    const prev = shellsRef.current.get(key);
    if (prev && prev !== el) {
      enterObRef.current?.unobserve(prev);
      exitObRef.current?.unobserve(prev);
      roRef.current?.unobserve(prev);
    }
    if (el) {
      shellsRef.current.set(key, el);
      enterObRef.current?.observe(el);
      exitObRef.current?.observe(el);
      roRef.current?.observe(el);
    } else {
      shellsRef.current.delete(key);
    }
  }, []);

  const shellRef = useCallback((key: string) => {
    let fn = refCacheRef.current.get(key);
    if (!fn) {
      fn = (el: HTMLElement | null) => registerShell(key, el);
      refCacheRef.current.set(key, fn);
    }
    return fn;
  }, [registerShell]);

  // 观察器与窗口状态按 Thread 重建，避免跨 Thread 残留 mounted/pin。
  useLayoutEffect(() => {
    for (const t of pinTimersRef.current.values()) window.clearTimeout(t);
    pinTimersRef.current.clear();
    enterObRef.current?.disconnect();
    exitObRef.current?.disconnect();
    roRef.current?.disconnect();
    enterObRef.current = null;
    exitObRef.current = null;
    roRef.current = null;
    store.reset(threadId, emit);
    const scroller = getScroller();
    if (!threadId || !scroller) return;

    const keyOf = (el: Element): string => (el as HTMLElement).dataset.segKey ?? "";
    const enterOb = new IntersectionObserver(
      (entries) => store.add(entries.filter((e) => e.isIntersecting).map((e) => keyOf(e.target)), emit),
      { root: scroller, rootMargin: ENTER_MARGIN, threshold: 0 },
    );
    const exitOb = new IntersectionObserver(
      (entries) => store.remove(entries.filter((e) => !e.isIntersecting).map((e) => keyOf(e.target)), emit),
      { root: scroller, rootMargin: EXIT_MARGIN, threshold: 0 },
    );
    // 挂载段的高度一律入账（不只认视口内），尾段也记：占位是给卸载态用的，必须跟
    // 「它挂上时实际占多少」一致——尾段一旦不再是尾段（下一轮进来）就要靠这份实测高卸载。
    // 首次拿到实测高要补一次重渲染：从这一刻起这段才允许卸载（见 isMounted）。
    // .seg 已摘掉 content-visibility/contain-intrinsic-size，offsetHeight 恒为真实渲染高。
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver((entries) => {
      let fresh = false;
      for (const e of entries) {
        const el = e.target as HTMLElement;
        const k = el.dataset.segKey;
        if (!k || el.dataset.segMounted !== "1") continue;
        const h = el.offsetHeight;
        if (h > 0 && recordSegHeight(threadId, k, h)) fresh = true;
      }
      if (fresh) emit();
    }) : null;
    enterObRef.current = enterOb;
    exitObRef.current = exitOb;
    roRef.current = ro;

    const rb = scroller.getBoundingClientRect();
    const initial: string[] = [];
    for (const [k, el] of shellsRef.current) {
      enterOb.observe(el);
      exitOb.observe(el);
      ro?.observe(el);
      const b = el.getBoundingClientRect();
      if (b.bottom >= rb.top - INITIAL_MARGIN_PX && b.top <= rb.bottom + INITIAL_MARGIN_PX) initial.push(k);
    }
    // 首帧同步挂载视口附近的段（不靠 IO 回调异步回来），避免初始/切 Thread 时先亮占位再跳版。
    store.add(initial, emit);
    return () => {
      enterOb.disconnect();
      exitOb.disconnect();
      ro?.disconnect();
    };
  }, [threadId, getScroller, store, emit]);

  // 回父居中武装后提前挂上入口卡所在段；消息晚到（补拉中）时 messages 变化会再试一次。
  useLayoutEffect(() => {
    if (!threadId) return;
    const cardId = pendingCenterCardId(threadId);
    if (!cardId) return;
    const key = findCardSegKey(msgs, segs, cardId);
    if (key) pin(key, CENTER_PIN_TTL_MS);
  }, [threadId, msgs, segs, pin]);

  // 窗口宽度变化（含侧栏缩放、右面板开合）让实测高度失效：清缓存，由 ResizeObserver 重学。
  useEffect(() => {
    if (!threadId) return;
    let timer = 0;
    const invalidate = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(clearSegHeightCaches, INVALIDATE_DEBOUNCE_MS);
    };
    window.addEventListener("resize", invalidate);
    const scroller = getScroller();
    let lastWidth = scroller?.clientWidth ?? 0;
    const ro = typeof ResizeObserver !== "undefined" && scroller ? new ResizeObserver(() => {
      const w = scroller.clientWidth;
      if (Math.abs(w - lastWidth) > 2) { lastWidth = w; invalidate(); }
    }) : null;
    if (scroller) ro?.observe(scroller);
    return () => {
      window.removeEventListener("resize", invalidate);
      window.clearTimeout(timer);
      ro?.disconnect();
    };
  }, [threadId, getScroller]);

  const isMounted = useCallback((key: string, isTail: boolean) => {
    if (isTail) return true;
    // 没实测过（没渲染出过真高）的段绝不卸载：卸了只能拿常量顶位，总高必错。
    if (!hasSegHeight(threadId, key)) return true;
    if (store.tid !== threadId) return false;
    return store.isMounted(key);
  }, [store, threadId]);

  const placeholderHeight = useCallback((key: string) => segPlaceholderHeight(threadId, key), [threadId]);

  return useMemo<SegWindow>(() => ({
    threadId,
    revision,
    isMounted,
    placeholderHeight,
    shellRef,
    pin,
    pinByAnchor,
  }), [threadId, revision, isMounted, placeholderHeight, shellRef, pin, pinByAnchor]);
}
