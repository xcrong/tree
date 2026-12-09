import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// dev 时 /api 代理到 Go 后端 `tree --serve`（默认 8080）。
// 后端未就绪时前端自动降级本地 mock（见 src/api/mock.ts）。
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      "/api": {
        target: process.env.TREE_API_TARGET ?? "http://localhost:8080",
        changeOrigin: true,
      },
    },
  },
  preview: {
    port: 5173,
  },
});
