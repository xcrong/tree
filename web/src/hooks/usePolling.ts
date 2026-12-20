import { useEffect, useRef } from "react";

// usePolling：enabled 时立即跑一次 load，之后每 intervalMs 跑一次，窗口 focus 也跑一次。
// 页面隐藏（document.hidden）时跳过本轮，focus 回来立即补一次（各调用点不再各自手写守卫）。
// pollKey 变化视同重新订阅（seq 闸作废上一轮在途响应，防切 Thread 后旧响应覆盖错位）。
// load 收到 stillCurrent 守卫：回调里先判守卫再 setState。
export function usePolling(
  enabled: boolean,
  intervalMs: number,
  pollKey: string,
  load: (stillCurrent: () => boolean) => void,
) {
  const loadRef = useRef(load);
  // ref 只在 commit 后同步：render 期写 ref 会被 react/refs 拦，轮询回调也只在 commit 后触发。
  // 本 effect 必须声明在订阅 effect 之前，同轮的 run() 才能读到最新 load。
  useEffect(() => {
    loadRef.current = load;
  }, [load]);
  useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    let seq = 0;
    const run = () => {
      // 后台标签页不刷接口：隐藏时直接跳过（不占 seq），focus 回来立即补一次。
      if (document.hidden) return;
      const my = ++seq;
      loadRef.current(() => !cancelled && my === seq);
    };
    run();
    const timer = window.setInterval(run, intervalMs);
    const onFocus = () => run();
    window.addEventListener("focus", onFocus);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
      window.removeEventListener("focus", onFocus);
    };
  }, [enabled, intervalMs, pollKey]);
}
