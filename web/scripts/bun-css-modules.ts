// bun test 预加载：把 *.module.css 映射成「驼峰键 → 原始 kebab 类名」的默认导出。
// 与 vite.config.ts 的 camelCaseOnly 同形（键一致），值不哈希——测试只断言可读的原始类名，哈希只发生在
// vite build 产物里。没有这层，bun 运行时 import css module 是空对象，组件 className 会变 undefined。
import { readFileSync } from "node:fs";

Bun.plugin({
  name: "css-modules-test-shim",
  setup(build) {
    build.onLoad({ filter: /\.module\.css$/ }, ({ path }) => {
      const css = readFileSync(path, "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
      const map: Record<string, string> = {};
      for (const m of css.matchAll(/\.([a-zA-Z_][\w-]*)/g)) {
        const original = m[1];
        const key = original.toLowerCase().replace(/[^a-z0-9]+([a-z0-9])/g, (_, c: string) => c.toUpperCase());
        if (!(key in map)) map[key] = original;
      }
      return { contents: `export default ${JSON.stringify(map)};`, loader: "js" };
    });
  },
});
