import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// dev 时 /api 代理到 Go 后端 `go run ./cmd/tree`（默认 3417）。
// 后端跑在别的端口时（比如 3174），启动前端前先指过去：
//   TREE_API_TARGET=http://localhost:3174 bun run dev
// 否则 /api/* 会被代理到一个没在监听的端口，吃 Vite 回的 502。
// 后端未就绪时前端显示离线空态（App.tsx），不编假数据。
export default defineConfig({
  // CSS Modules：kebab 类名（.comment-card）→ 驼峰键（styles.commentCard）；
  // check-css.mjs 的 module 对账与 DESIGN_SYSTEM §8 都按这一约定。
  css: {
    modules: {
      localsConvention: "camelCaseOnly",
    },
  },
  plugins: [react(), tailwindcss()],
  server: {
    port: 5173,
    proxy: {
      "/api": {
        target: process.env.TREE_API_TARGET ?? "http://localhost:3417",
        // 终端 WS 走同一条代理：没 ws:true 的话 ws://localhost:5173/api/.../terminal
        // 升不了级，浏览器只看到 "closed before the connection is established"。
        ws: true,
        // 必须保留浏览器 Host（别改成后端 Host）：后端终端围栏要求
        // Origin.Host == r.Host（terminalOriginMatches），coder/websocket 的
        // Accept 自带同源检查也一样；changeOrigin:true 会把 Host 改写成后端
        // 地址、Origin 却还是 localhost:5173，两边一对不上直接 403。
        changeOrigin: false,
      },
    },
  },
  preview: {
    port: 5173,
  },
});
