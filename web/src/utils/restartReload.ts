// 更新/回滚成功后等后端重启回来再刷新页面。
// 只轮询 GET /api/health：更新回包后后端还睡 500ms 才交接重启，旧进程在这段窗口里
// 仍会正常应答，所以「health 通」不能直接当作重启完成；判据是看到一次不可达（重启窗口）
// 后恢复，或 webBuild / version 换成新的（新进程已就绪；纯后端更新时 webBuild 不变，
// 且交接空窗可能短于轮询间隔，故以 version 变化兜住）。超时（重启失败 / 新实例起不来）
// 返 false，由调用方退回手动刷新提示，不无限等。

import { getHealth } from "../api/client";
import { log } from "../log";
import { pageWebBuild } from "./webBuild";

const POLL_INTERVAL_MS = 400;
const RESTART_TIMEOUT_MS = 90_000;

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => window.setTimeout(resolve, ms));
}

// 返回 true 表示已触发刷新（reload 后本函数不会再被观察到后续状态）；
// false 表示等到超时仍未确认后端重启完成，页面保持原样等用户手刷。
export async function waitRestartThenReload(): Promise<boolean> {
  const localBuild = pageWebBuild();
  const deadline = Date.now() + RESTART_TIMEOUT_MS;
  let sawDown = false;
  let baseVersion = "";
  while (Date.now() < deadline) {
    await sleep(POLL_INTERVAL_MS);
    try {
      const h = await getHealth();
      if (baseVersion === "" && h.version) baseVersion = h.version;
      const swappedBuild = localBuild !== "" && !!h.webBuild && h.webBuild !== localBuild;
      const swappedVersion = baseVersion !== "" && !!h.version && h.version !== baseVersion;
      if (h.ok && (sawDown || swappedBuild || swappedVersion)) {
        log.info("update_restart_reload", "后端重启完成，自动刷新页面");
        window.location.reload();
        return true;
      }
    } catch {
      // 重启窗口里的不可达是预期信号，不记日志
      sawDown = true;
    }
  }
  log.warn("update_restart_timeout", "等待后端重启超时，未自动刷新页面");
  return false;
}
