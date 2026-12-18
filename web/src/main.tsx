import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import ErrorBoundary from "./components/ErrorBoundary";
import { installGlobalLogHandlers } from "./log";
import { initTheme } from "./utils/theme";
import "./styles/tokens.css";
import "./styles.css";
import "./styles/gitview.css";
import "./styles/mobile.css";

// 首屏先读缓存设 dataset（light/dark 显式值；system/无值则删属性跟随系统），防浅/深闪烁。
initTheme();
installGlobalLogHandlers();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ErrorBoundary>
      <App />
    </ErrorBoundary>
  </StrictMode>,
);
