import { useEffect, useRef } from "react";

// usePolling：enabled 时立即跑一次 load，之后每 intervalMs 跑一次，窗口 focus 也跑一次。
// pollKey 变化视同重新订阅（seq 闸作废上一轮在途响应，防切会话后旧响应覆盖错位）。
// load 收到 stillCurrent 守卫：回调里先判守卫再 setState。
export function usePolling(
  enabled: boolean,
  intervalMs: number,
  pollKey: string,
  load: (stillCurrent: () => boolean) => void,
) {
  const loadRef = useRef(load);
  loadRef.current = load;
  useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    let seq = 0;
    const run = () => {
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
