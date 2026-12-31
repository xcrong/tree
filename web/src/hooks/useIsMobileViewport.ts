import { useEffect, useState } from "react";

const MOBILE_QUERY = "(max-width: 720px)";

/** 窄屏断点（与 styles.css 尾部移动端块的 720px 同口径）：移动抽屉的模态化 / inert 需要同一判定。 */
export function useIsMobileViewport(): boolean {
  const [isMobile, setIsMobile] = useState(() => window.matchMedia(MOBILE_QUERY).matches);
  useEffect(() => {
    const mq = window.matchMedia(MOBILE_QUERY);
    const onChange = () => setIsMobile(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);
  return isMobile;
}
