// 英文译文 · 公共域（api/client·http·threads、utils、根标题、语言切换块等跨域共用文案）。
// 键 = 中文原文（t() 第一参），值 = 英文译文；插值占位符 {name} 两边必须一致。
const dict: Record<string, string> = {
  "TreeAgent — 自托管、浏览器里的编码 Agent 调度台": "TreeAgent — self-hosted, browser-based coding agent harness",
  "语言": "Language",
  "跟随系统": "Follow system",
  "默认跟随浏览器语言，可在这里固定为某一种。切换后界面立即生效。":
    "Follows the browser language by default; pick a language here to override it. Changes apply immediately.",
  "后端不可达": "Backend unreachable",
  "后端不可达：{detail}": "Backend unreachable: {detail}",
  "请求失败": "Request failed",
  "{method} {path} 请求超时": "{method} {path} timed out",
  "请求已取消：{path}": "Request cancelled: {path}",
  "后端返回非法 thread.kind，已拒绝该线程": "Backend returned an invalid thread.kind; thread rejected",
};

export default dict;
