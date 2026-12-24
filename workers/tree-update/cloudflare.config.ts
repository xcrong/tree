// cloudflare.config.ts 取代原 wrangler.jsonc（cf migrate 生成后补上 GITHUB_TOKEN 声明）。
// cache.enabled 开 Workers Cache：带 Cache-Control 的响应在边缘直接回，命中时不跑本 Worker。
// wrangler 仍是 devDependency：cf 的 build/dev/deploy 要委托给一个 Cloudflare dev server，
// 本 Worker 是纯 JS 无构建，走 wrangler（>=4.163）这个 legacy 委托即可，不必上 vite。
import { bindings, defineConfig } from "cf/config";

export default defineConfig({
	worker: {
		name: "tree-update",
		compatibilityDate: "2026-12-24",
		entrypoint: "src/index.js",
		cache: {
			enabled: true,
		},
		// update.tree.xcrong.me/latest（updater 清单）
		// update.tree.xcrong.me/install.sh（一行安装，脚本内下载走同域 /download/latest/<asset>）
		domains: ["update.tree.xcrong.me"],
		env: {
			// secret 值不在配置里，由 `cf workers secrets update GITHUB_TOKEN` 单独设置。
			GITHUB_TOKEN: bindings.secret(),
		},
	},
});
