// tree 的官网静态站 + 在线更新清单/资产镜像/安装脚本入口，跑在 Cloudflare Workers 上，
// 域名 tree.xcrong.me（单域：官网与更新通道同域，安装命令更短，不必维护第二个子域）。
// 入口 src/index.js 只处理在线更新路由（/latest、/download/*、/tools/*、/install.sh、
// /install.ps1、/healthz），其余路径交回 assets（public/ 下的静态站，含 404.html）。
// runWorkerFirst: false：命中资产的请求由 assets 直接回，不运行 Worker、不占调用配额。
// cache.enabled 开 Workers Cache：脚本返回且带 Cache-Control 的响应在边缘直接回。
import { bindings, defineConfig } from "cf/config";

export default defineConfig({
	worker: {
		name: "tree-edge",
		compatibilityDate: "2026-12-24",
		entrypoint: "src/index.js",
		cache: {
			enabled: true,
		},
		// 过渡期同时挂旧域名：已发布二进制的清单/工具镜像默认还指 update.tree.xcrong.me，
		// 等用户自动更新过一轮再从这里删掉（代码无需改动，只是少一个域名）。
		domains: ["tree.xcrong.me", "update.tree.xcrong.me"],
		assets: {
			htmlHandling: "auto-trailing-slash",
			notFoundHandling: "404-page",
			runWorkerFirst: false,
		},
		env: {
			// 静态站绑定：命中资产的请求 assets 直接回，未命中的进脚本后由 env.ASSETS.fetch 交回
			// （含 404.html）。不声明这条绑定 env.ASSETS 在运行期是 undefined。
			ASSETS: bindings.assets(),
			// secret 值不在配置里，由 `cf workers secrets update GITHUB_TOKEN` 单独设置。
			GITHUB_TOKEN: bindings.secret(),
		},
	},
});
