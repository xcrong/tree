// wrangler.config.ts 是 cf 项目的「工具链配置」，只放 wrangler 专属项：
// 静态资产源目录 assetsDirectory（cloudflare.config.ts 的 worker.assets 只管路由行为：
// htmlHandling / notFoundHandling / runWorkerFirst，没有 directory 字段，目录由这里合并进去）。
import { defineWranglerConfig } from "wrangler/experimental-config";

export default defineWranglerConfig({ assetsDirectory: "./public" });
