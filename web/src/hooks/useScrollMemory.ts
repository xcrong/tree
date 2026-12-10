import { useEffect, useLayoutEffect, useRef, type RefObject } from "react";

// 阅读位置记忆：刷新 / 切会话后回到上次看到的位置。
// 原本只有「选中哪个会话」被持久化（tree.selectedThreadId），滚动位置一律从 0 开始 ——
// 于是刷新就跳回开头。这里把每个会话的滚动位置落 localStorage，并在内容到齐后恢复。
//
// 两条口径（两者同时记录，按场景二选一）：
// - gap = 距底距离。gap <= BOTTOM_GAP 视为「贴底」：刷新后按新高度重贴，
//   与 LiveMarkdown 的跟随判定（gap<=160 才跟随）同一阈值，刷新后流式增量照常跟随。
// - top = 绝对滚动位置。用户停在历史中间时用它：内容只在尾部增长，绝对位置稳定，
//   刷新后原样回到那一屏，不被「重贴底」拽走。
//
// 恢复窗口：历史是异步分片到齐的（boot 首帧只有空态，随后 setThreads 全量，子会话还要二次拉取），
// 单次恢复会被内容变高 clamp 掉，所以窗口内用 MutationObserver + rAF 持续校正；
// 用户一动手（滚轮/触摸/按下/按键）立即让位，窗口超时兜底。
export const BOTTOM_GAP = 160;

interface ScrollMemo {
  top: number; // 绝对滚动位置
  gap: number; // 距底距离（scrollHeight - scrollTop - clientHeight）
  at: number; // 最近一次写入时间（LRU 裁剪用）
}

const KEY = "tree.scrollMemory";
const MAX_ENTRIES = 200;
// 内容分片到齐（首屏 fan-out + 子会话二次拉取）都在此之内；超时后不再校正。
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
  } catch {
    // 无痕/禁用存储：退化为仅内存（本次会话内仍可记忆）
    return (cache = {});
  }
}

function writeAll(all: Record<string, ScrollMemo>) {
  cache = all;
  try {
    window.localStorage.setItem(KEY, JSON.stringify(all));
  } catch {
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

// 会话删除时清位（级联删整棵子树，逐 id 传）。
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

// 接线：scroller 恒为 App 的 .scroll（唯一纵向滚动容器），threadId 变化即换记忆槽。
export function useScrollMemory(scrollerRef: RefObject<HTMLElement | null>, threadId: string): void {
  const restoringRef = useRef(false);

  // 采集：只记用户真实滚动；恢复窗口内我们自己改 scrollTop，不覆盖记忆。
  useEffect(() => {
    const el = scrollerRef.current;
    if (!el || !threadId) return;
    let raf = 0;
    const onScroll = () => {
      if (restoringRef.current || raf) return;
      raf = requestAnimationFrame(() => {
        raf = 0;
        const gap = el.scrollHeight - el.scrollTop - el.clientHeight;
        rememberScroll(threadId, el.scrollTop, Math.max(0, gap));
      });
    };
    el.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      el.removeEventListener("scroll", onScroll);
      if (raf) cancelAnimationFrame(raf);
    };
  }, [threadId, scrollerRef]);

  // 恢复：threadId 变化即进入恢复窗口，内容每长高一次就重新对齐一次。
  // 用 useLayoutEffect：commit 后、paint 前落位，切会话不会闪一帧顶部。
  useLayoutEffect(() => {
    const el = scrollerRef.current;
    if (!el || !threadId) return;

    const memo = readAll()[threadId];
    restoringRef.current = true;

    const apply = () => {
      const max = Math.max(0, el.scrollHeight - el.clientHeight);
      if (!memo) {
        // 从未打开过（新会话/新子会话）：直接到底（gap=0），与用户手动滚到底同一位置；
        // 也让 LiveMarkdown 的 gap<=160 跟随判定在流式期继续成立。
        el.scrollTop = max;
        return;
      }
      if (memo.gap <= BOTTOM_GAP) {
        // 贴底：按距底距离重贴，内容增长后仍贴底（LiveMarkdown 的跟随判定继续成立）。
        el.scrollTop = Math.max(0, max - memo.gap);
        return;
      }
      // 停在历史中间：绝对位置，不随尾部增长漂移。
      el.scrollTop = Math.min(memo.top, max);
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
  }, [threadId, scrollerRef]);
}
