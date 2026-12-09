import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// dev 时 /api 代理到 Go 后端 `go run ./cmd/tree`（默认 3417）。
// 后端未就绪时前端显示离线空态（App.tsx），不编假数据。
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      "/api": {
        target: process.env.TREE_API_TARGET ?? "http://localhost:3417",
        changeOrigin: true,
      },
    },
  },
  preview: {
    port: 5173,
  },
});
