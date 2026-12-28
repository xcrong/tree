import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import ErrorBoundary from "./components/ErrorBoundary";
import { installGlobalLogHandlers, log } from "./log";
import { tryBuildReload } from "./utils/webBuild";
import { initTheme } from "./utils/theme";
import { initLocale } from "./i18n";
import "./styles/vendor.css";
import "./styles/tokens.css";
import "./styles.css";
import "./styles/comments.css";
import "./styles/settings.css";
import "./styles/gitview.css";
import "./styles/mobile.css";
import "./styles/files.css";

// 首屏先读缓存设 dataset（light/dark 显式值；system/无值则删属性跟随系统），防浅/深闪烁。
initTheme();
// 语言同理抢在首帧前定下（html lang + 标题），其余文案渲染期按 locale 取。
initLocale();
installGlobalLogHandlers();
// Vite/Rolldown 动态 import 失败是构建版本过期的强信号：记日志后走一次性自愈刷新。
window.addEventListener("vite:preloadError", (e) => {
  log.error("vite_preload_error", "动态模块预加载失败", e.payload);
  tryBuildReload("vite:preloadError");
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ErrorBoundary>
      <App />
    </ErrorBoundary>
  </StrictMode>,
);
