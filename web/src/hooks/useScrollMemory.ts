import { useEffect, useLayoutEffect, useRef, type RefObject } from "react";
import { BOTTOM_GAP } from "./useFollowBottom";
import { log } from "../log";

// BOTTOM_GAP 的定义点在 useFollowBottom（跟随与恢复共用同一数值，单一定义点防改漏）；
// 此处只 re-export 兼容既有 importer，恢复算法本身仍只认这个值。
export { BOTTOM_GAP };

// 阅读位置记忆：刷新 / 切 Thread 后回到上次看到的位置。
// 原本只有「选中哪个Thread」被持久化（tree.selectedThreadId），滚动位置一律从 0 开始 ——
// 于是刷新就跳回开头。这里把每个Thread的滚动位置落 localStorage，并在内容到齐后恢复。
//
// 两条口径（两者同时记录，按场景二选一）：
// - gap = 距底距离。gap <= BOTTOM_GAP 视为「贴底」：刷新后按新高度重贴，
//   与 LiveMarkdown 的跟随判定（gap<=160 才跟随）同一阈值，刷新后流式增量照常跟随。
// - top = 绝对滚动位置。用户停在历史中间时用它：内容只在尾部增长，绝对位置稳定，
//   刷新后原样回到那一屏，不被「重贴底」拽走。
//
// 恢复窗口：历史是异步分片到齐的（boot 首帧只有空态，随后 setThreads 全量，SubThread 还要二次拉取），
// 单次恢复会被内容变高 clamp 掉，所以窗口内用 MutationObserver + rAF 持续校正；
// 用户一动手（滚轮/触摸/按下/按键）立即让位，窗口超时兜底。
export interface ScrollMemo {
  top: number; // 绝对滚动位置
  gap: number; // 距底距离（scrollHeight - scrollTop - clientHeight）
  at: number; // 最近一次写入时间（LRU 裁剪用）
}

// 恢复落位：无记忆到底（新 Thread 直接贴底，与手动滚到底同位，LiveMarkdown 的 gap<=160 跟随判定继续成立）、
// 贴底按 gap 重贴、停在历史中间按绝对 top 并 clamp 到当前上限。
export function restoreScrollTop(memo: ScrollMemo | undefined, max: number): number {
  if (!memo) return max;
  if (memo.gap <= BOTTOM_GAP) return Math.max(0, max - memo.gap);
  return Math.min(memo.top, max);
}

// 恢复槽位：不在 Thread Tab 时 .scroll 已连同 BlockStream 一起卸载，切回是全新节点（scrollTop=0）。
// 只认 threadId 变化的话，切去终端/改动 Tab 再切回同一 Thread 不会重跑恢复，位置就停在开头；
// 故槽位随在场切换在 id 与 "" 间往返，回来时必然重跑恢复落回离开位置。
export function scrollSlot(threadId: string, active: boolean): string {
  return active ? threadId : "";
}

const KEY = "tree.scrollMemory";
const MAX_ENTRIES = 200;
// 内容分片到齐（首屏 fan-out + SubThread 二次拉取）都在此之内；超时后不再校正。
const RESTORE_WINDOW_MS = 5000;
// 用户主动交互即停止校正：滚轮/触摸/指针按下（含拖滚动条、点输入位）/按键翻页。
const USER_INPUT_EVENTS = ["wheel", "touchstart", "pointerdown", "keydown"] as const;

// 全量读写走模块级缓存：滚动事件高频触发，不想每次都 JSON.parse。
// 多标签页各自一份内存缓存，极端并发下以最后写入者为准（只丢浏览位置，无数据风险）。
let cache: Record<string, ScrollMemo> | null = null;

function readAll(): Record<string, ScrollMemo> {
  if (cache) return cache;
  try {
    const raw = window.localStorage.getItem(KEY);
    if (!raw) return (cache = {});
    const v: unknown = JSON.parse(raw);
    if (typeof v !== "object" || v === null || Array.isArray(v)) return (cache = {});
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
    return (cache = out);
  } catch (e) {
    log.warn("scroll_memory.load_failed", "滚动位置读取失败，退化为仅内存", e);
    // 无痕/禁用存储：退化为仅内存（本次运行内仍可记忆）
    return (cache = {});
  }
}

function writeAll(all: Record<string, ScrollMemo>) {
  cache = all;
  try {
    window.localStorage.setItem(KEY, JSON.stringify(all));
  } catch (e) {
    log.warn("scroll_memory.save_failed", "滚动位置持久化失败（配额满/无痕），仅内存保留", e);
    // 配额满/无痕：内存缓存已更新，不阻塞交互
  }
}

// 超上限按 at 丢最旧，避免无限增长。
function prune(all: Record<string, ScrollMemo>): Record<string, ScrollMemo> {
  const ids = Object.keys(all);
  if (ids.length <= MAX_ENTRIES) return all;
  const out: Record<string, ScrollMemo> = {};
  const keep = ids.sort((a, b) => all[b].at - all[a].at).slice(0, MAX_ENTRIES);
  for (const id of keep) out[id] = all[id];
  return out;
}

export function rememberScroll(threadId: string, top: number, gap: number) {
  if (!threadId) return;
  const all = { ...readAll() };
  all[threadId] = { top: Math.max(0, top), gap: Math.max(0, gap), at: Date.now() };
  writeAll(prune(all));
}

// Thread删除时清位（级联删整棵子树，逐 id 传）。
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

// 接线：scroller 恒为 App 的 .scroll（唯一纵向滚动容器，Thread Tab 在场时），
// 槽位（见 scrollSlot）变化即换记忆槽；active=false（终端/改动 Tab）时整体让位、不采集不恢复。
export function useScrollMemory(
  scrollerRef: RefObject<HTMLElement | null>,
  threadId: string,
  active: boolean,
): void {
  const slot = scrollSlot(threadId, active);
  const restoringRef = useRef(false);

  // 采集：只记用户真实滚动；恢复窗口内我们自己改 scrollTop，不覆盖记忆。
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

  // 恢复：槽位变化即进入恢复窗口，内容每长高一次就重新对齐一次。
  // 用 useLayoutEffect：commit 后、paint 前落位，切 Thread 不会闪一帧顶部。
  useLayoutEffect(() => {
    const el = scrollerRef.current;
    if (!el || !slot) return;

    const memo = readAll()[slot];
    restoringRef.current = true;

    const apply = () => {
      const max = Math.max(0, el.scrollHeight - el.clientHeight);
      el.scrollTop = restoreScrollTop(memo, max);
    };

    let stopped = false;
    let scheduled = false;
    let raf = 0;
    let mo: MutationObserver | null = null;
    let timer = 0;

    const stop = () => {
      if (stopped) return;
      stopped = true;
      restoringRef.current = false;
      if (raf) cancelAnimationFrame(raf);
      scheduled = false;
      mo?.disconnect();
      el.removeEventListener("load", onLoad, true);
      for (const t of USER_INPUT_EVENTS) window.removeEventListener(t, onUserInput, { capture: true });
      window.clearTimeout(timer);
    };
    const schedule = () => {
      if (stopped || scheduled) return;
      scheduled = true;
      raf = requestAnimationFrame(() => {
        scheduled = false;
        if (!stopped) apply();
      });
    };
    // 图片懒加载完会继续撑高内容，且 load 不冒泡（capture 才拿得到）。
    const onLoad = () => schedule();
    const onUserInput = () => stop();

    apply();
    mo = new MutationObserver(schedule);
    mo.observe(el, { childList: true, subtree: true, characterData: true });
    el.addEventListener("load", onLoad, true);
    for (const t of USER_INPUT_EVENTS) window.addEventListener(t, onUserInput, { capture: true, passive: true });
    timer = window.setTimeout(stop, RESTORE_WINDOW_MS);

    return stop;
  }, [slot, scrollerRef]);
}
