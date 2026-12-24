import { useEffect, useState } from "react";
import { getHealth } from "../api/client";
import { pageWebBuild } from "../utils/webBuild";

const CHECK_INTERVAL_MS = 60_000;

// 检测页面构建与服务端当前 index 是否一致；不一致只提示用户手刷
// （不自动刷新：保住草稿与常驻终端会话）。meta 为空时整套检测静默跳过。
export function useBuildFreshness(): boolean {
  const [stale, setStale] = useState(false);
  useEffect(() => {
    const localBuild = pageWebBuild();
    if (!localBuild) return;
    let cancelled = false;
    const check = () => {
      // 隐藏标签页不发请求；变 visible 时补一次。
      if (document.hidden) return;
      void getHealth()
        .then((h) => {
          if (!cancelled && h.webBuild && h.webBuild !== localBuild) setStale(true);
        })
        .catch(() => {
          // 请求失败静默：离线或后端重启中不该误报构建过期。
        });
    };
    check();
    const timer = window.setInterval(check, CHECK_INTERVAL_MS);
    const onVisibility = () => {
      if (!document.hidden) check();
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, []);
  return stale;
}
