import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import { initTheme } from "./components/StatusBar";
import "./styles/tokens.css";
import "./styles.css";

// 首屏先读缓存设 dataset（light/dark 显式值；system/无值则删属性跟随系统），防浅/深闪烁。
initTheme();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
