// 主题三态工具（浅色/深色/跟随系统）：独立于组件层，供 main.tsx 首屏与 Settings 通用区共用，
// 避免 main/Settings 跨层 import 组件文件。localStorage key tree.theme 持久化，
// document.documentElement.dataset.theme 切换，无值=跟随系统（tokens 的
// prefers-color-scheme 回落块接管，无需 JS 监听）。
import { log } from "../log";

export type ThemeMode = "light" | "dark" | "system";

export const THEME_KEY = "tree.theme";

export function loadTheme(): ThemeMode {
  try {
    const raw = localStorage.getItem(THEME_KEY);
    return raw === "light" || raw === "dark" ? raw : "system";
  } catch (e) {
    log.warn("theme.load_failed", "主题读取失败，按跟随系统处理", e);
    return "system";
  }
}

export function applyTheme(mode: ThemeMode): void {
  const root = document.documentElement;
  if (mode === "light") root.dataset.theme = "light";
  else if (mode === "dark") root.dataset.theme = "dark";
  else delete root.dataset.theme;
}

/** 首屏调用：读缓存即设 dataset，抢在首帧渲染前，避免浅/深闪烁。 */
export function initTheme(): void {
  try {
    applyTheme(loadTheme());
  } catch (e) {
    log.warn("theme.init_failed", "主题初始化失败，保持跟随系统", e);
    // localStorage 不可用时保持跟随系统
  }
}
