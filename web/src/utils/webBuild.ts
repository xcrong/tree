import { log } from "../log";

// 前端构建身份与 chunk 加载失败的公共口径。
// buildId 由服务端从实际 index.html 派生并注入 <meta name="web-build">；
// dev（5173）或没有该 meta 时整套一致性检测静默跳过。

const RELOAD_KEY = "tree.buildReloadAt";
const RELOAD_WINDOW_MS = 10_000;

// Vite/Rolldown 与浏览器在动态 import 失败时的常见文案。
const CHUNK_ERROR_PATTERNS = [
  "failed to fetch dynamically imported module",
  "importing a module script failed",
  "error loading dynamically imported module",
  "chunkloaderror",
];

export function pageWebBuild(): string {
  return document.querySelector('meta[name="web-build"]')?.getAttribute("content")?.trim() ?? "";
}

export function isChunkLoadError(message: string): boolean {
  const lower = message.toLowerCase();
  return CHUNK_ERROR_PATTERNS.some((p) => lower.includes(p));
}

// 一次性自愈刷新：10s 内只允许一次；sessionStorage 不可用时降级为不再刷，防循环。
export function tryBuildReload(reason: string): boolean {
  if (typeof sessionStorage === "undefined") return false;
  const now = Date.now();
  try {
    const prev = Number(sessionStorage.getItem(RELOAD_KEY));
    if (Number.isFinite(prev) && prev > 0 && now - prev < RELOAD_WINDOW_MS) return false;
    sessionStorage.setItem(RELOAD_KEY, String(now));
  } catch {
    return false;
  }
  log.warn("web_build_reload", `chunk 加载失败触发一次性刷新（${reason}）`);
  window.location.reload();
  return true;
}
