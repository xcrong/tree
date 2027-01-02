import { useEffect, useRef, useState } from "react";
import { getDash } from "../api/client";
import { log } from "../log";
import type { DashData } from "../types";

// 侧栏 dash 聚合缓存：后端 GET /api/dash 是唯一真相（全量 Thread 状态，不依赖前端展开了哪些
// Branch），本 hook 只缓存响应。刷新时机：挂载、依赖信号变化（SSE 驱动的 branches/threads/
// inbox 变化，防抖合并）、30s 兜底轮询（未展开 Branch 的状态变化 + 今日汇总跨天）。
// 拉取失败保留旧值，不闪空。
export function useDash(deps: readonly unknown[]): DashData | null {
  const [dash, setDash] = useState<DashData | null>(null);
  const genRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);
  const timerRef = useRef<number | null>(null);

  useEffect(() => {
    const refresh = () => {
      const gen = ++genRef.current;
      abortRef.current?.abort();
      const ctl = new AbortController();
      abortRef.current = ctl;
      getDash(ctl.signal)
        .then((d) => {
          if (gen === genRef.current) setDash(d);
        })
        .catch((err) => {
          if (gen !== genRef.current || ctl.signal.aborted) return;
          log.warn("dash.refresh_failed", "拉取侧栏 dash 聚合失败，保留当前值", err);
        });
    };
    // 依赖变化防抖 800ms：流式输出期间 threads 高频变化，合并成一次拉取。
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      refresh();
    }, 800);
    const interval = window.setInterval(refresh, 30_000);
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
      window.clearInterval(interval);
    };
    // deps 由调用方给状态信号（branches/threads/inbox 等引用变化即刷新）。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);

  useEffect(
    () => () => {
      genRef.current += 1;
      abortRef.current?.abort();
    },
    [],
  );

  return dash;
}
