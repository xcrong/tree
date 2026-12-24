// TreeAgent 官网（assets-only Worker，无 Worker 脚本）：静态文件都在 public/。
// 本地/CI 部署都是 `cf deploy ./public`（传目录会跳过构建，直接传静态资产）。
// 自定义域名与 notFound 行为在这里声明；文件本身由 Cloudflare 的边缘缓存提供。
import { defineConfig } from "cf/config";

export default defineConfig({
	worker: {
		name: "tree-web",
		compatibilityDate: "2026-12-24",
		domains: ["tree.xcrong.me"],
		assets: {
			htmlHandling: "auto-trailing-slash",
			notFoundHandling: "404-page",
		},
	},
});
