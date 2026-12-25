import { useEffect, useLayoutEffect, useRef, type RefObject } from "react";
import { BOTTOM_GAP, setScrollRestoring } from "./useFollowBottom";
import { readJson, writeJson } from "../utils/appStorage";

interface ScrollMemo {
  top: number;
  gap: number;
  at: number;
}

export function restoreScrollTop(memo: ScrollMemo | undefined, max: number): number {
  if (!memo) return max;
  if (memo.gap <= BOTTOM_GAP) return Math.max(0, max - memo.gap);
  return Math.min(memo.top, max);
}

export function scrollSlot(threadId: string, active: boolean): string {
  return active ? threadId : "";
}

const KEY = "tree.scrollMemory";
const MAX_ENTRIES = 200;
const RESTORE_WINDOW_MS = 5000;
const NAV_KEYS = new Set(["PageUp", "PageDown", "Home", "End", "ArrowUp", "ArrowDown", " "]);

let cache: Record<string, ScrollMemo> | null = null;

function decodeScroll(v: unknown): Record<string, ScrollMemo> {
  if (typeof v !== "object" || v === null || Array.isArray(v)) return {};
  const out: Record<string, ScrollMemo> = {};
  for (const [id, m] of Object.entries(v as Record<string, unknown>)) {
    const r = m as Partial<ScrollMemo> | null;
    if (!r || typeof r !== "object") continue;
    const top = Number(r.top);
    const gap = Number(r.gap);
    if (!Number.isFinite(top) || !Number.isFinite(gap)) continue;
    out[id] = {
      top: Math.max(0, top),
      gap: Math.max(0, gap),
      at: Number.isFinite(Number(r.at)) ? Number(r.at) : 0,
    };
  }
  return out;
}

function readAll(): Record<string, ScrollMemo> {
  if (cache) return cache;
  return (cache = readJson(KEY, decodeScroll, {}));
}

function writeAll(all: Record<string, ScrollMemo>) {
  cache = all;
  writeJson(KEY, all);
}

function prune(all: Record<string, ScrollMemo>): Record<string, ScrollMemo> {
  const ids = Object.keys(all);
  if (ids.length <= MAX_ENTRIES) return all;
  const out: Record<string, ScrollMemo> = {};
  const keep = ids.sort((a, b) => all[b].at - all[a].at).slice(0, MAX_ENTRIES);
  for (const id of keep) out[id] = all[id];
  return out;
}

function rememberScroll(threadId: string, top: number, gap: number) {
  if (!threadId) return;
  const all = { ...readAll() };
  all[threadId] = { top: Math.max(0, top), gap: Math.max(0, gap), at: Date.now() };
  writeAll(prune(all));
}

export function forgetScroll(ids: Iterable<string>) {
  const all = { ...readAll() };
  let changed = false;
  for (const id of ids) {
    if (id in all) {
      delete all[id];
      changed = true;
    }
  }
  if (changed) writeAll(all);
}

type CenterCardKind = "spawn" | "done";

interface PendingCenter {
  threadId: string;
  childId: string;
  kind: CenterCardKind;
  at: number;
}

let pendingCenter: PendingCenter | null = null;
const CENTER_ARM_TTL_MS = 60_000;

export function armCenterCard(threadId: string, childId: string, kind: CenterCardKind): void {
  if (!threadId || !childId) return;
  pendingCenter = { threadId, childId, kind, at: Date.now() };
}

export function consumePendingCenter(
  threadId: string,
): { childId: string; kind: CenterCardKind } | undefined {
  if (!pendingCenter) return undefined;
  const pending = pendingCenter;
  pendingCenter = null;
  if (pending.threadId !== threadId) return undefined;
  if (Date.now() - pending.at > CENTER_ARM_TTL_MS) return undefined;
  return { childId: pending.childId, kind: pending.kind };
}

// 只读窥视已武装的入口卡 DOM id，供段窗口化提前把目标段挂载起来；消费仍归 useScrollMemory。
export function pendingCenterCardId(threadId: string): string | null {
  if (!pendingCenter || pendingCenter.threadId !== threadId) return null;
  if (Date.now() - pendingCenter.at > CENTER_ARM_TTL_MS) return null;
  return `${pendingCenter.kind}-${pendingCenter.childId}`;
}

const entryCards = new Map<string, { childId: string; kind: CenterCardKind }>();

export function rememberEntryCard(threadId: string, childId: string, kind: CenterCardKind): void {
  if (!threadId || !childId) return;
  entryCards.set(threadId, { childId, kind });
}

export function takeEntryCard(threadId: string, childId: string): CenterCardKind | undefined {
  const entry = entryCards.get(threadId);
  entryCards.delete(threadId);
  if (!entry || entry.childId !== childId) return undefined;
  return entry.kind;
}

function isEditableTarget(t: EventTarget | null): boolean {
  if (!(t instanceof HTMLElement)) return false;
  const tag = t.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || t.isContentEditable;
}

export function useScrollMemory(
  scrollerRef: RefObject<HTMLElement | null>,
  threadId: string,
  active: boolean,
  revision: string | number = "",
): void {
  const slot = scrollSlot(threadId, active);
  const restoringRef = useRef(false);
  const tookOverRef = useRef(false);
  const prevSlotRef = useRef("");

  useEffect(() => {
    const el = scrollerRef.current;
    if (!el || !slot) return;
    let raf = 0;
    const onScroll = () => {
      if (restoringRef.current || raf) return;
      raf = requestAnimationFrame(() => {
        raf = 0;
        const gap = el.scrollHeight - el.scrollTop - el.clientHeight;
        rememberScroll(slot, el.scrollTop, Math.max(0, gap));
      });
    };
    el.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      el.removeEventListener("scroll", onScroll);
      if (raf) cancelAnimationFrame(raf);
    };
  }, [slot, scrollerRef]);

  useLayoutEffect(() => {
    // 槽位一变（含离场到空槽）就作废接管态：离开 Tab 时 .scroll 已卸载，切回是全新节点
    //（scrollTop=0），旧节点的「用户已接管」不得挡住回来的恢复，否则切回同一 Thread
    // 直接短路停在最顶部。故槽位登记先于空槽早退。
    if (prevSlotRef.current !== slot) {
      tookOverRef.current = false;
      prevSlotRef.current = slot;
    }
    const el = scrollerRef.current;
    if (!el || !slot) return;
    if (tookOverRef.current) return;

    const memo = readAll()[slot];
    const center = consumePendingCenter(slot);
    let centered = false;
    restoringRef.current = true;
    setScrollRestoring(true);

    const apply = () => {
      if (center) {
        const card = document.getElementById(`${center.kind}-${center.childId}`);
        if (card) {
          centered = true;
          card.scrollIntoView({ block: "center" });
        }
        return;
      }
      const max = Math.max(0, el.scrollHeight - el.clientHeight);
      el.scrollTop = restoreScrollTop(memo, max);
    };

    let stopped = false;
    let scheduled = false;
    let raf = 0;
    let mo: MutationObserver | null = null;
    let ro: ResizeObserver | null = null;
    let timer = 0;
    let expireStopTimer = 0;

    const stop = (user: boolean) => {
      if (stopped) return;
      stopped = true;
      if (user) tookOverRef.current = true;
      restoringRef.current = false;
      setScrollRestoring(false);
      if (raf) cancelAnimationFrame(raf);
      scheduled = false;
      mo?.disconnect();
      ro?.disconnect();
      el.removeEventListener("load", onLoad, true);
      el.removeEventListener("pointerdown", onUserInput, true);
      window.removeEventListener("wheel", onUserInput, true);
      window.removeEventListener("touchstart", onUserInput, true);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("resize", onResize);
      window.clearTimeout(timer);
      window.clearTimeout(expireStopTimer);
    };
    const armTimer = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(onExpire, RESTORE_WINDOW_MS);
    };
    const schedule = () => {
      if (stopped || scheduled) return;
      scheduled = true;
      armTimer();
      raf = requestAnimationFrame(() => {
        scheduled = false;
        if (!stopped) apply();
      });
    };
    const onLoad = () => schedule();
    const onResize = () => schedule();
    const onUserInput = () => stop(true);
    const onKeyDown = (e: KeyboardEvent) => {
      if (!NAV_KEYS.has(e.key)) return;
      if (isEditableTarget(e.target)) return;
      stop(true);
    };
    const onExpire = () => {
      if (center && !centered) {
        const max = Math.max(0, el.scrollHeight - el.clientHeight);
        el.scrollTop = restoreScrollTop(memo, max);
        expireStopTimer = window.setTimeout(() => stop(false), 120);
        return;
      }
      stop(false);
    };

    apply();
    armTimer();
    mo = new MutationObserver(schedule);
    mo.observe(el, { childList: true, subtree: true, characterData: true });
    if (typeof ResizeObserver !== "undefined") {
      ro = new ResizeObserver(schedule);
      ro.observe(el);
    }
    el.addEventListener("load", onLoad, true);
    el.addEventListener("pointerdown", onUserInput, true);
    window.addEventListener("wheel", onUserInput, { capture: true, passive: true });
    window.addEventListener("touchstart", onUserInput, { capture: true, passive: true });
    window.addEventListener("keydown", onKeyDown, { capture: true });
    window.addEventListener("resize", onResize);

    return () => stop(false);
  }, [slot, revision, scrollerRef]);
}
